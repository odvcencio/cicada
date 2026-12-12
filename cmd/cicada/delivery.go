package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"m31labs.dev/cicada/internal/delivery"
	"m31labs.dev/cicada/internal/stagetime"
	"m31labs.dev/cicada/internal/wavmeter"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/render"
)

// deliveryRequest is what render adds to a plain WAV: the --meta values. The
// output format comes from the output name (see isFLACPath).
type deliveryRequest struct {
	Tags delivery.Tags
}

// isFLACPath reports whether a render output name asks for FLAC.
func isFLACPath(path string) bool { return strings.EqualFold(filepath.Ext(path), ".flac") }

// builtinExport turns a built-in delivery preset into the export settings
// that a score would declare, plus the preset itself, so the caller resolves
// each option (tolerance included) through the shared preset resolution. A
// score's own export of the same name wins over it (see applyExportTarget).
func builtinExport(name string) (*project.Export, *delivery.Preset, bool) {
	preset, ok := delivery.Presets[name]
	if !ok {
		return nil, nil, false
	}
	selected := &project.Export{ID: preset.Name, Rate: preset.Rate, Bits: preset.Bits}
	if preset.LoudnessLUFS != nil {
		selected.Loudness = &project.Value{Unit: "lufs", Number: preset.LoudnessLUFS}
	}
	peak := preset.TruePeakDBTP
	selected.TruePeak = &project.Value{Unit: "dbtp", Number: &peak}
	p := preset
	return selected, &p, true
}

// builtinExportNames lists the built-in preset names for a message.
func builtinExportNames() string { return strings.Join(delivery.PresetNames(), ", ") }

// maxMetaValueBytes is the longest --meta value: a FLAC metadata block holds
// 16 MiB, but a tag longer than this is a pasted file, not a tag.
const maxMetaValueBytes = 4096

// takeMetaFlags removes every --meta key=value (also --meta=key=value) from
// args and returns the validated tags. A bad key or value is a *flagRangeError
// that names the key, so --json reports flag_out_of_range.
func takeMetaFlags(args []string) ([]string, delivery.Tags, error) {
	var tags delivery.Tags
	rest := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		var pair string
		switch {
		case arg == "--meta" || arg == "-meta":
			if i+1 >= len(args) {
				return nil, nil, errors.New("usage: --meta needs key=value")
			}
			i++
			pair = args[i]
		case strings.HasPrefix(arg, "--meta="):
			pair = strings.TrimPrefix(arg, "--meta=")
		case strings.HasPrefix(arg, "-meta="):
			pair = strings.TrimPrefix(arg, "-meta=")
		default:
			rest = append(rest, arg)
			continue
		}
		key, value, ok := strings.Cut(pair, "=")
		if !ok || key == "" {
			return nil, nil, errors.New("usage: --meta takes key=value, for example --meta isrc=USRC17607839")
		}
		if tags == nil {
			tags = delivery.Tags{}
		}
		if _, dup := tags[key]; dup {
			return nil, nil, &flagRangeError{flag: "--meta " + key, value: value, takes: "each key once"}
		}
		if err := checkMetaValue(key, value); err != nil {
			return nil, nil, err
		}
		tags[key] = value
	}
	return rest, tags, nil
}

// checkMetaValue validates one --meta value before any render starts.
func checkMetaValue(key, value string) *flagRangeError {
	known := false
	for _, k := range delivery.Keys {
		known = known || k == key
	}
	if !known {
		return &flagRangeError{flag: "--meta", value: key, takes: "one of " + strings.Join(delivery.Keys, ", ")}
	}
	fail := func(takes string) *flagRangeError {
		return &flagRangeError{flag: "--meta " + key, value: value, takes: takes}
	}
	if value == "" {
		return fail("a non-empty value")
	}
	if !utf8.ValidString(value) {
		return fail("valid UTF-8 text")
	}
	if strings.IndexByte(value, 0) >= 0 {
		return fail("text without NUL bytes")
	}
	if len(value) > maxMetaValueBytes {
		return fail(fmt.Sprintf("at most %d bytes", maxMetaValueBytes))
	}
	if err := (delivery.Tags{key: value}).Validate(); err != nil {
		switch key {
		case delivery.KeyISRC:
			return fail("12 characters without hyphens: two letters, three letters or digits, seven digits")
		case delivery.KeyTimeReference:
			return fail("a non-negative whole number of samples")
		}
		return fail(err.Error())
	}
	return nil
}

// checkMetaForOutput refuses a value the output format cannot hold, before the
// render starts: a .wav writes bext fields in printable ASCII with set limits.
func checkMetaForOutput(output string, tags delivery.Tags) *flagRangeError {
	if isFLACPath(output) {
		return nil
	}
	limits := map[string]int{delivery.KeyDescription: 256, delivery.KeyOriginator: 32, delivery.KeyOriginatorReference: 32}
	for _, key := range sortedTagKeys(tags) {
		limit, ok := limits[key]
		if !ok {
			continue
		}
		value := tags[key]
		takes := fmt.Sprintf("printable ASCII, at most %d characters, in a .wav file", limit)
		if len(value) > limit {
			return &flagRangeError{flag: "--meta " + key, value: value, bound: "maximum", limit: fmt.Sprintf("%d characters", limit), takes: takes}
		}
		for i := 0; i < len(value); i++ {
			if value[i] < 0x20 || value[i] > 0x7e {
				return &flagRangeError{flag: "--meta " + key, value: value, takes: takes}
			}
		}
	}
	return nil
}

func sortedTagKeys(tags delivery.Tags) []string {
	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Delivery stages, named in a deliveryFailureError and in the JSON
// delivery report. A rename failure is its own stage: the encode or
// metadata step wrote its temporary file but could not publish it.
const (
	deliveryStageFLACEncode = "flac_encode"
	deliveryStageMetadata   = "metadata"
	deliveryStageRename     = "rename"
	deliveryStagePermission = "permission"
)

// Seams for the delivery steps finish performs; tests replace them to fail
// the way a full disk, a bad tag and a refused chmod do.
var (
	deliveryTranscodeWAVToFLAC = delivery.TranscodeWAVToFLAC
	deliveryInsertBWF          = delivery.InsertBWF
	deliveryChmod              = os.Chmod
)

// deliveryFailureError is one failed delivery step. Published reports
// whether the output file reached disk anyway: a chmod refused after the
// encode or metadata step renamed its file over the output publishes the
// file and fails only the bookkeeping, while an encode, metadata or rename
// failure publishes nothing and leaves any old destination as it was.
type deliveryFailureError struct {
	Stage     string
	Path      string
	Err       error
	Published bool
}

func (e *deliveryFailureError) Error() string {
	return fmt.Sprintf("delivery of %s failed at %s (%s): %v", e.Path, e.Stage, e.Status(), e.Err)
}

func (e *deliveryFailureError) Unwrap() error { return e.Err }

// Status is the delivery state an agent reports beside the error.
func (e *deliveryFailureError) Status() string {
	if e.Published {
		return "published_with_error"
	}
	return "unpublished"
}

// deliveryStageFor names the stage of err, or the step's own stage when the
// failure is not a refused rename.
func deliveryStageFor(err error, stage string) string {
	var link *os.LinkError
	if errors.As(err, &link) && link.Op == "rename" {
		return deliveryStageRename
	}
	return stage
}

// shortfallDeliveryError joins a loudness shortfall with the failure to
// deliver its best pass, so neither error replaces the other: the shortfall
// stays the primary code and the delivery failure is reported beside it.
type shortfallDeliveryError struct {
	shortfall error
	delivery  error
}

func (e *shortfallDeliveryError) Error() string {
	return e.shortfall.Error() + "; " + e.delivery.Error()
}

func (e *shortfallDeliveryError) Unwrap() []error { return []error{e.shortfall, e.delivery} }

// deliveryPlan carries one render through its delivery step. With no .flac
// name and no --meta it does nothing: work is the output itself and the render
// is the one it always was. Otherwise the render writes a temporary WAV beside
// the output (work), and finish turns it into the output atomically; the
// output is not touched before that, so a failed render leaves no partial
// .flac and no temporary WAV.
type deliveryPlan struct {
	output  string
	work    string
	flac    bool
	tags    delivery.Tags
	active  bool
	release func()
}

func newDeliveryPlan(output string, request deliveryRequest) (*deliveryPlan, error) {
	plan := &deliveryPlan{output: output, work: output, flac: isFLACPath(output), tags: request.Tags}
	plan.active = plan.flac || len(request.Tags) > 0
	if !plan.active {
		return plan, nil
	}
	file, err := os.CreateTemp(filepath.Dir(output), ".cicada-render-delivery-*.wav")
	if err != nil {
		return nil, err
	}
	plan.work = file.Name()
	plan.release = removeOnInterrupt(plan.work)
	if err := file.Close(); err != nil {
		plan.cleanup()
		return nil, err
	}
	return plan, nil
}

// cleanup removes the temporary WAV. It is safe to call after finish.
func (p *deliveryPlan) cleanup() {
	if p == nil || !p.active {
		return
	}
	os.Remove(p.work)
	if p.release != nil {
		p.release()
		p.release = nil
	}
}

// finish writes the output from the rendered work WAV and returns what it
// holds for the JSON outputs: the format and the metadata. Without delivery
// work it returns an empty description.
func (p *deliveryPlan) finish() (deliveredFile, error) {
	if !p.active {
		return deliveredFile{}, nil
	}
	defer stagetime.Start("deliver")()
	mode := renderedFileMode
	if info, err := os.Stat(p.output); err == nil {
		mode = info.Mode().Perm()
	}
	result := deliveredFile{Format: "wav", Metadata: p.tags}
	if p.flac {
		result.Format = "flac"
		if err := deliveryTranscodeWAVToFLAC(p.work, p.output, p.tags); err != nil {
			return result, &deliveryFailureError{Stage: deliveryStageFor(err, deliveryStageFLACEncode), Path: p.output, Err: fmt.Errorf("writing %s: %w", p.output, err)}
		}
	} else {
		meta, err := delivery.BWFFromTags(p.tags)
		if err != nil {
			return result, &deliveryFailureError{Stage: deliveryStageMetadata, Path: p.output, Err: err}
		}
		// The bext loudness fields come from the rendered file itself.
		if measured, err := wavmeter.MeasureFile(p.work); err == nil {
			meta.LoudnessValue = measured.IntegratedLUFS
			meta.LoudnessRange = measured.LoudnessRangeLU
			meta.MaxTruePeakLevel = measured.TruePeakDBTP
			meta.MaxMomentaryLUFS = measured.MaxMomentaryLUFS
			meta.MaxShortTermLUFS = measured.MaxShortTermLUFS
		}
		if err := deliveryInsertBWF(p.work, p.output, meta); err != nil {
			return result, &deliveryFailureError{Stage: deliveryStageFor(err, deliveryStageMetadata), Path: p.output, Err: fmt.Errorf("writing %s: %w", p.output, err)}
		}
	}
	if err := deliveryChmod(p.output, mode); err != nil {
		failure := &deliveryFailureError{Stage: deliveryStagePermission, Path: p.output, Err: err}
		if _, statErr := os.Stat(p.output); statErr == nil {
			failure.Published = true
		}
		return result, failure
	}
	p.cleanup()
	if len(result.Metadata) == 0 {
		result.Metadata = nil
	}
	return result, nil
}

// deliveredFile is the format and metadata of a delivered output, for the
// JSON outputs entry. Both are absent for a plain WAV.
type deliveredFile struct {
	Format   string
	Metadata delivery.Tags
}

// stemsGain is the delivery gain of a stems run: what the loudness search or
// the true-peak search of render applied, and what it measured.
type stemsGain struct {
	GainDB         float64
	BiasL, BiasR   float32
	GainStage      string
	IntegratedLUFS *float64
	TruePeakDBTP   *float64
	TargetLUFS     *float64
	TruePeakMax    float64
}

// stemsExportFor runs the search that render runs, into a temporary WAV beside
// the stem folder, and returns its gain and DC correction. The WAV is removed.
// A search that does not meet its target is an error, and no stems are
// written: a master stem that missed the delivered level is not a delivery.
func stemsExportFor(score *notation.Score, opts render.Options, target renderTargetOptions, dir string) (stemsGain, error) {
	var gain stemsGain
	parent := filepath.Dir(filepath.Clean(dir))
	if err := ensureOutputFolder(filepath.Join(parent, "x")); err != nil {
		return gain, err
	}
	file, err := os.CreateTemp(parent, ".cicada-render-stems-*.wav")
	if err != nil {
		return gain, err
	}
	probe := file.Name()
	defer os.Remove(probe)
	defer removeOnInterrupt(probe)()
	if err := file.Close(); err != nil {
		return gain, err
	}
	// The search runs at the stems' own bit depth, float included, so the
	// gain it finds is the gain of a render with the same --bits and master.wav
	// holds the samples of that render.
	search := opts
	if search.Bits == 0 {
		search.Bits = 32
	}
	search.StemTracks, search.StemBuses, search.Normalize = nil, false, false
	search.MasterGainDB, search.MasterBiasL, search.MasterBiasR = 0, 0, 0
	gain.TruePeakMax = target.TruePeakMaxDBTP
	switch {
	case target.Loudness:
		report, err := renderLoudnessFileReport(score, probe, search, target, nil)
		if err != nil {
			return gain, err
		}
		gain.GainDB, gain.BiasL, gain.BiasR = report.AppliedGainDB, float32(report.DCCorrection.LeftFS), float32(report.DCCorrection.RightFS)
		gain.GainStage = report.GainStage
		gain.IntegratedLUFS, gain.TruePeakDBTP = finiteValue(report.AchievedLUFS), finiteValue(report.TruePeakDBTP)
		target := target.LoudnessTarget
		gain.TargetLUFS = &target
	case target.TruePeakOnly:
		result, err := renderTruePeakFile(score, probe, search, target)
		if err != nil {
			return gain, err
		}
		gain.GainDB = result.AppliedGainDB
		gain.TruePeakDBTP = finiteValue(result.MeasuredDBTP)
		gain.IntegratedLUFS = finiteValue(result.measurement.IntegratedLUFS)
	}
	return gain, nil
}

// renderStemsDelivered renders stems; with a target the master stem carries
// the delivery gain that render would apply, and the manifest records it.
func renderStemsDelivered(score *notation.Score, opts render.Options, target *renderTargetOptions, dir string) (render.Report, *render.StemExport, error) {
	defer stagetime.Start("render.stems")()
	if target == nil || (!target.Loudness && !target.TruePeakOnly) {
		report, err := render.Stems(score, opts, dir)
		return report, nil, err
	}
	// Refuse an existing folder before the search, as the JSON path does.
	if _, err := os.Stat(dir); err == nil {
		return render.Report{}, nil, &renderFailure{reason: "output_exists", message: "stem output directory already exists: " + dir}
	}
	gain, err := stemsExportFor(score, opts, *target, dir)
	if err != nil {
		return render.Report{}, nil, err
	}
	opts.MasterGainDB, opts.MasterBiasL, opts.MasterBiasR = gain.GainDB, gain.BiasL, gain.BiasR
	// Stems writes the export record with the rest of the manifest, before the
	// set is committed, so a set never exists without it.
	info := render.StemExport{Name: target.ExportName, TargetLUFS: gain.TargetLUFS, TruePeakMaxDBTP: &gain.TruePeakMax, AppliedGainDB: gain.GainDB, GainStage: gain.GainStage, IntegratedLUFS: gain.IntegratedLUFS, TruePeakDBTP: gain.TruePeakDBTP}
	opts.StemExport, opts.StemMasterAsRender = &info, true
	report, err := render.Stems(score, opts, dir)
	if err != nil {
		return report, nil, err
	}
	return report, &info, nil
}

func init() {
	// An interrupt removes the temporary file that a FLAC or BWF write has
	// open beside its output, as it removes the render's other temporary files.
	delivery.TempFileHook = removeOnInterrupt
}
