package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	gts "github.com/odvcencio/gotreesitter"
	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/internal/stagetime"
	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/mix"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/render"
)

// renderSchema names the format of cicada render --json and stems --json.
const renderSchema = "cicada.render.v1"

type renderDocument struct {
	Schema  string `json:"schema"`
	Command string `json:"command"`
	Score   string `json:"score"`
	OK      bool   `json:"ok"`
	FromBar int    `json:"from_bar,omitempty"`
	Bars    int    `json:"bars,omitempty"`
	// The lane report: jobs, lanes, lanes_peak, segments and the rest.
	*RenderLanesJSON
	Outputs   []renderOutputJSON   `json:"outputs"`
	// Provenance is the rendering binary and the roots it chose (see
	// render.BuildProvenance); Packs names each sampler pack the render
	// used, with its manifest hash, resolved root and licence. Absent
	// for a score without packs and for a document that never rendered.
	Provenance *render.BuildProvenance `json:"provenance,omitempty"`
	Packs      []render.PackProvenance `json:"packs,omitempty"`
	Levels     *renderLevelsJSON       `json:"levels,omitempty"`
	Loudness  *renderLoudnessJSON  `json:"loudness,omitempty"`
	TruePeak  *renderTruePeakJSON  `json:"true_peak,omitempty"`
	Normalize *renderNormalizeJSON `json:"normalize,omitempty"`
	// Export is the delivery gain the master stem of a stems run carries.
	Export      *render.StemExport      `json:"export,omitempty"`
	Warnings    []renderWarningJSON     `json:"warnings,omitempty"`
	Diagnostics []checkDiagnosticReport `json:"diagnostics,omitempty"`
	Error       *renderErrorJSON        `json:"error,omitempty"`
	// Delivery reports where a delivered file ended: published,
	// published_with_error (on disk, final bookkeeping failed),
	// unpublished (nothing new reached disk) or withheld: by policy,
	// nothing new was written; a file already at the path is left as it
	// was (for example a pass over its true-peak ceiling). It is
	// independent of Error: a loudness shortfall keeps its code here
	// while a delivery failure is reported beside it.
	Delivery *renderDeliveryJSON `json:"delivery,omitempty"`
}

// renderDeliveryJSON is the state of one output file's delivery. Stage is
// the failed step (flac_encode, metadata, rename or permission) and Error
// its message; both are absent for a published or withheld file.
type renderDeliveryJSON struct {
	Status string `json:"status"`
	Path   string `json:"path"`
	Stage  string `json:"stage,omitempty"`
	Error  string `json:"error,omitempty"`
}

// deliveryJSONFor builds the delivery report of a failed finish: the stage
// and error of the deliveryFailureError, or a bare unpublished report when
// the failure was not a delivery step.
func deliveryJSONFor(output string, err error) *renderDeliveryJSON {
	var failure *deliveryFailureError
	if errors.As(err, &failure) {
		return &renderDeliveryJSON{Status: failure.Status(), Path: jsonPath(output), Stage: failure.Stage, Error: failure.Err.Error()}
	}
	return &renderDeliveryJSON{Status: "unpublished", Path: jsonPath(output), Error: err.Error()}
}

// renderOutputJSON is one written WAV file, as its header describes it.
type renderOutputJSON struct {
	Path            string  `json:"path"`
	Role            string  `json:"role"`
	SampleRate      int     `json:"sample_rate"`
	BitDepth        int     `json:"bit_depth"`
	Encoding        string  `json:"encoding"`
	Channels        int     `json:"channels"`
	Frames          int64   `json:"frames"`
	DurationSeconds float64 `json:"duration_seconds"`
	// TailEndPeakDBFS is the sample peak of the file's last 100 ms in dBFS, or
	// null when they are digital silence (dither alone reads about -90 dBFS
	// at 16 bits): a value well above that says the tail was still sounding
	// where the file ends, so a longer --tail would keep more of it.
	TailEndPeakDBFS *float64 `json:"tail_end_peak_dbfs"`
	ClippedCount    *int64   `json:"clipped_count,omitempty"`
	// Format and Metadata describe a delivered file: "flac" or "wav" and the
	// --meta values it carries. Both are absent for a plain WAV render.
	Format   string            `json:"format,omitempty"`
	Metadata map[string]string `json:"metadata,omitempty"`
}

// renderLevelsJSON are the level facts of a render without a loudness target.
// Peaks are linear full-scale values, as the text summary prints them. The
// counts use the names of verify-wav --report. TruePeakDBTP, IntegratedLUFS
// and LoudnessRangeLU are measured from the written file; each is null when
// the file could not be measured or the signal has no such value (a silent
// render has no integrated loudness).
type renderLevelsJSON struct {
	PreLimiterPeak  float64  `json:"pre_limiter_peak"`
	PreLimiterOvers int64    `json:"pre_limiter_overs"`
	OutputPeak      float64  `json:"output_peak"`
	CeilingCount    int64    `json:"ceiling_count"`
	ClippedCount    int64    `json:"clipped_count"`
	TruePeakDBTP    *float64 `json:"true_peak_dbtp"`
	IntegratedLUFS  *float64 `json:"integrated_lufs"`
	LoudnessRangeLU *float64 `json:"loudness_range_lu"`
}

// newRenderLevels describes a plain render's levels; m is nil when the file
// could not be measured.
func newRenderLevels(report render.Report, m *render.VerifyReport) *renderLevelsJSON {
	levels := &renderLevelsJSON{PreLimiterPeak: float64(report.Peak), PreLimiterOvers: report.PreLimiterOvers, OutputPeak: float64(report.OutputPeak), CeilingCount: report.CeilingSamples, ClippedCount: report.ClippedSamples}
	if m != nil {
		levels.TruePeakDBTP, levels.IntegratedLUFS, levels.LoudnessRangeLU = finiteValue(m.TruePeakDBTP), finiteValue(m.IntegratedLUFS), finiteValue(m.LoudnessRange)
	}
	return levels
}

// renderTruePeakJSON is the result of a true-peak-only render (--true-peak-max
// without --loudness, or an export block with true_peak and no loudness).
// MeasuredDBTP is the true peak of the last pass, and null when it has no
// value. Met is false when the ceiling was not reached; no file is written
// then.
type renderTruePeakJSON struct {
	MaxDBTP       float64  `json:"max_dbtp"`
	MeasuredDBTP  *float64 `json:"measured_dbtp"`
	AppliedGainDB float64  `json:"applied_gain_db"`
	Passes        int      `json:"passes"`
	Met           bool     `json:"met"`
}

// safetyCeilingDB is the level in dBFS that the renderer's always-on safety
// limiter holds the samples to.
const safetyCeilingDB = mix.CeilingDB

// noLimiterCutDB is how far the loudness search, or a true-peak-only render,
// cuts the gain of a pass that broke the true-peak ceiling, when the score has
// no master limiter. peak is the pass's pre-limiter peak (linear), truePeak
// its measured true peak and ceiling the true-peak ceiling in dBTP; over is
// how far its loudness is above the target in LU (NaN when there is none).
//
// The safety limiter pins the output at safetyCeilingDB while it acts, so the
// true-peak excess alone shrinks slowly when the mix is hot. When the
// pre-limiter peak is above that ceiling the cut is the largest of the
// true-peak excess plus 0.05 dB, the loudness overage, and the pre-limiter
// peak over the lower of the two ceilings plus 0.05 dB. Otherwise the cut is
// the true-peak excess plus 0.05 dB.
func noLimiterCutDB(peak float32, truePeak, ceiling, over float64) float64 {
	cut := truePeak - ceiling + 0.05
	peakDB := math.Inf(-1)
	if peak > 0 {
		peakDB = 20 * detmath.Log10(float64(peak))
	}
	if peakDB > safetyCeilingDB {
		if over > cut {
			cut = over
		}
		if toCeiling := peakDB - math.Min(safetyCeilingDB, ceiling) + 0.05; toCeiling > cut {
			cut = toCeiling
		}
	}
	return cut
}

// Codes of the warnings of a render that wrote a file but that the reader
// should know about; docs/manual/agents.md lists them.
const (
	warnTruePeakOverFullScale = "true_peak_over_full_scale"
	warnSafetyLimiterEngaged  = "safety_limiter_engaged"
)

// renderWarningJSON is one warning of a render that succeeded.
type renderWarningJSON struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// renderWarnings lists what a written file shows that its reader should know:
// a true peak above full scale (0 dBTP), which clips on a converter or a lossy
// encode, and the always-on safety limiter acting on the mix. m is nil when
// the file could not be measured.
func renderWarnings(preLimiterOvers int64, m *render.VerifyReport) []renderWarningJSON {
	var warnings []renderWarningJSON
	if m != nil && m.TruePeakDBTP > 0 {
		warnings = append(warnings, renderWarningJSON{Code: warnTruePeakOverFullScale, Message: fmt.Sprintf("true peak %.2f dBTP is above 0 dBTP: the file can clip on a converter or a lossy encode; lower the master level, or render with --loudness and --true-peak-max", m.TruePeakDBTP)})
	}
	if preLimiterOvers > 0 {
		warnings = append(warnings, renderWarningJSON{Code: warnSafetyLimiterEngaged, Message: fmt.Sprintf("the safety limiter held %d samples at its ceiling of %.1f dBFS: the mix is too hot before the master, so lower the track or master levels", preLimiterOvers, safetyCeilingDB)})
	}
	return warnings
}

// renderLoudnessJSON is the result of a loudness target. A measurement is
// null when there is none: no pass finished, or the render is too short or
// too quiet to measure.
type renderLoudnessJSON struct {
	TargetLUFS      float64  `json:"target_lufs"`
	ToleranceLU     float64  `json:"tolerance_lu"`
	TruePeakMaxDBTP float64  `json:"true_peak_max_dbtp"`
	IntegratedLUFS  *float64 `json:"integrated_lufs"`
	TruePeakDBTP    *float64 `json:"true_peak_dbtp"`
	SamplePeakDBFS  *float64 `json:"sample_peak_dbfs"`
	AppliedGainDB   *float64 `json:"applied_gain_db"`
	TargetMet       bool     `json:"target_met"`
	Passes          int      `json:"passes"`
	// Syntheses, Replays and Repeats count how the passes got their audio:
	// rendered in full, replayed from the first pass's stored mix, or not
	// rendered because they would have written an earlier pass's audio. They
	// add up to Passes. PassLog has one entry per pass, in order.
	Syntheses                 int            `json:"syntheses"`
	Replays                   int            `json:"replays"`
	Repeats                   int            `json:"repeats"`
	PassLog                   []loudnessPass `json:"pass_log"`
	GainStage                 string         `json:"gain_stage,omitempty"`
	LastLimiterReductionDB    float64        `json:"last_limiter_reduction_db"`
	MasterLimiterReductionDB  float64        `json:"master_limiter_reduction_db"`
	LargestLimiterReductionDB float64        `json:"largest_limiter_reduction_db"`
	DCCorrectionLeftFS        float64        `json:"dc_correction_left_fs"`
	DCCorrectionRightFS       float64        `json:"dc_correction_right_fs"`
	Notes                     []string       `json:"notes,omitempty"`
}

// renderNormalizeJSON is the result of --normalize, present when it was
// requested. Applied is false when the range is silent (its output peak is
// below one 24-bit step): the file is then written at gain 1, Code is
// normalizeSkippedSilentRange and Reason says which bars. GainDB is the gain
// applied, 0 when skipped.
type renderNormalizeJSON struct {
	Applied bool    `json:"applied"`
	GainDB  float64 `json:"gain_db"`
	Code    string  `json:"code,omitempty"`
	Reason  string  `json:"reason,omitempty"`
}

// normalizeSkippedSilentRange is the code of a skipped peak normalization;
// docs/manual/agents.md documents it.
const normalizeSkippedSilentRange = "normalize_skipped_silent_range"

// normalizeJSON describes --normalize for a render's report, or nil when it
// was not requested.
func normalizeJSON(opts render.Options, report render.Report) *renderNormalizeJSON {
	if !opts.Normalize {
		return nil
	}
	if report.NormalizeSkipped != "" {
		return &renderNormalizeJSON{Code: normalizeSkippedSilentRange, Reason: report.NormalizeSkipped}
	}
	return &renderNormalizeJSON{Applied: true, GainDB: 20 * detmath.Log10(float64(report.NormalizeGain))}
}

// renderErrorJSON says why a render failed. Code is one of renderErrorCodes;
// the message is the text the command prints; remedy is the documented fix,
// when the cause has one.
type renderErrorJSON struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Remedy  *renderRemedyJSON `json:"remedy,omitempty"`
	// Flag, Value and Bound name the flag value outside its range
	// when Code is flag_out_of_range: --tail 61s crosses the maximum 60s.
	Flag  string `json:"flag,omitempty"`
	Value string `json:"value,omitempty"`
	Bound string `json:"bound,omitempty"`
	// Limit is the crossed flag bound or, for a loudness shortfall, the limit
	// that stopped the search, as a value with its unit (see shortfallLimit).
	Limit string `json:"limit,omitempty"`
	// Path names the folder that cannot be created when Code is
	// output_not_writable.
	Path string `json:"path,omitempty"`
	// ValidTracks lists the score's tracks for unknown_track.
	ValidTracks []string `json:"valid_tracks,omitempty"`
}

// renderRemedyJSON is a fix for a failed render. ScoreText is the exact text
// to put in the score: when Replaces is set, it replaces that text, which
// occurs exactly once in File at Revision (the declaration it changes);
// otherwise it is added at the end of File. Revision is File's revision when
// the render read it, in the form cicada apply uses: a remedy holds only
// while the file is at that revision. Intents, when present, make the same
// change through cicada apply on the score the render read, in an envelope
// with Revision; it is absent when no intent can.
type renderRemedyJSON struct {
	Summary   string            `json:"summary"`
	File      string            `json:"file"`
	Revision  string            `json:"revision"`
	Replaces  string            `json:"replaces,omitempty"`
	ScoreText string            `json:"score_text,omitempty"`
	Intents   []json.RawMessage `json:"intents,omitempty"`
}

// renderErrorCodes are the codes of render --json and stems --json errors;
// docs/manual/agents.md lists them and TestRenderErrorCodesAreDocumented
// keeps the lists equal.
var renderErrorCodes = []string{
	"usage", "flag_out_of_range", "unsupported_output_format", "unreadable_score", "invalid_score", "export_settings", "output_exists", "output_not_writable",
	"sampler_memory", "unknown_track", "no_live_block", "unknown_macro", "unknown_state", "macro_out_of_range", "state_requires_scenes",
	"render_failed", "true_peak_and_dc_unmet", "loudness_unmeasurable",
	"true_peak_over_ceiling", "limiter_reduction_over_maximum", "loudness_shortfall_at_limiter_maximum",
	"loudness_shortfall_at_input_gain_cap", "loudness_shortfall_at_true_peak_ceiling", "loudness_shortfall_at_gain_maximum",
	"loudness_target_missed_at_pass_limit", "loudness_target_missed", "internal_error",
}

// takeJSONFlag removes --json from a command's flags and reports whether it
// was there.
func takeJSONFlag(args []string) ([]string, bool) {
	kept := make([]string, 0, len(args))
	found := false
	for _, arg := range args {
		if arg == "--json" || arg == "--json=true" {
			found = true
			continue
		}
		kept = append(kept, arg)
	}
	return kept, found
}

// renderJSONMain runs cicada render or cicada stems when --json is among
// the arguments: every outcome, a usage error included, prints one document.
// It returns the exit status: 2 for a usage error, as the text command.
func renderJSONMain(command string, args []string, stdout, stderr io.Writer) int {
	emit := func(document renderDocument) {
		recordErrorCode(document.Error.Code)
		recordRenderResult(document)
		writeAgentJSON(stdout, document)
	}
	usageFailure := func(err error) int {
		fmt.Fprintln(stderr, err)
		emit(renderDocument{Schema: renderSchema, Command: command, Outputs: []renderOutputJSON{}, Error: &renderErrorJSON{Code: "usage", Message: err.Error()}})
		return 2
	}
	entry, ok := findCommandHelp(command)
	usage := fmt.Errorf("usage: %s", entry.usage)
	if !ok || len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return usageFailure(usage)
	}
	flags, _ := takeJSONFlag(args[1:])
	wantBits := 24
	if command == "stems" {
		wantBits = 32
	}
	flags, tags, err := takeMetaFlags(flags)
	if err == nil && command == "stems" && len(tags) > 0 {
		err = usage
	}
	var output string
	var opts render.Options
	var target *renderTargetOptions
	if err == nil {
		output, opts, target, err = parseRenderArgs(flags, wantBits, stderr)
	}
	if err == nil {
		if refusal := checkMetaForOutput(output, tags); refusal != nil {
			err = refusal
		}
	}
	var badRange *flagRangeError
	if errors.As(err, &badRange) {
		fmt.Fprintln(stderr, err)
		emit(renderDocument{Schema: renderSchema, Command: command, Score: jsonPath(args[0]), Outputs: []renderOutputJSON{}, Error: &renderErrorJSON{
			Code: "flag_out_of_range", Message: err.Error(), Flag: badRange.flag, Value: badRange.value, Bound: badRange.bound, Limit: badRange.limit,
		}})
		return 2
	}
	var badFormat *outputFormatError
	if errors.As(err, &badFormat) {
		fmt.Fprintln(stderr, err)
		emit(renderDocument{Schema: renderSchema, Command: command, Score: jsonPath(args[0]), Outputs: []renderOutputJSON{}, Error: &renderErrorJSON{
			Code: "unsupported_output_format", Message: err.Error(), Value: filepath.Ext(badFormat.path), Limit: ".wav, .flac",
		}})
		return 2
	}
	if err != nil {
		return usageFailure(err)
	}
	return renderJSONCommandDelivery(command, args[0], output, opts, target, deliveryRequest{Tags: tags}, stdout, stderr)
}

// renderJSONCommand runs cicada render or cicada stems with --json: the
// checks and the render are those of the text command, standard output gets
// one JSON document, and diagnostics and the error go to standard error. It
// returns the exit status.
func renderJSONCommand(command, path, output string, opts render.Options, target *renderTargetOptions, stdout, stderr io.Writer) int {
	return renderJSONCommandDelivery(command, path, output, opts, target, deliveryRequest{}, stdout, stderr)
}

// renderJSONCommandDelivery is renderJSONCommand with the delivery format and
// metadata of request (see deliveryPlan).
func renderJSONCommandDelivery(command, path, output string, opts render.Options, target *renderTargetOptions, request deliveryRequest, stdout, stderr io.Writer) int {
	document := renderDocument{Schema: renderSchema, Command: command, Score: jsonPath(path), Outputs: []renderOutputJSON{}}
	var inspection scoreInspection
	finish := func(err error) int {
		if command == "render" && output != "" && document.Delivery == nil {
			if err == nil {
				document.Delivery = &renderDeliveryJSON{Status: "published", Path: jsonPath(output)}
			} else {
				document.Delivery = &renderDeliveryJSON{Status: "unpublished", Path: jsonPath(output), Stage: "render"}
			}
		}
		if err != nil {
			document.Error = renderErrorFor(err, path, inspection)
			fmt.Fprintln(stderr, err)
		}
		document.OK = err == nil
		if document.Error != nil {
			recordErrorCode(document.Error.Code)
		}
		recordRenderResult(document)
		if writeErr := writeAgentJSON(stdout, document); writeErr != nil {
			fmt.Fprintln(stderr, writeErr)
			return 1
		}
		if err != nil {
			return 1
		}
		return 0
	}
	inspection, err := inspectScore(path)
	if err != nil {
		return finish(&renderFailure{reason: "unreadable_score", message: err.Error()})
	}
	opts.AssetDir = inspection.root(path)
	if target != nil && target.ExportName != "" {
		if err := applyExportTarget(inspection.semantic, &opts, target); err != nil {
			return finish(&renderFailure{reason: "export_settings", message: err.Error()})
		}
	}
	for _, d := range inspection.diagnostics {
		document.Diagnostics = append(document.Diagnostics, checkDiagnosticJSON(path, inspection.source, d, nil))
		if d.Position.File == "" {
			d.Position.File = path
		}
		fmt.Fprintln(stderr, d.Error())
	}
	if hasDiagnosticErrors(inspection.diagnostics) {
		return finish(&renderFailure{reason: "invalid_score", message: path + " has errors; run cicada check --json " + path})
	}
	opts.AssetRoot = inspection.root(path)
	if opts.PackRoot == "" {
		opts.PackRoot = opts.AssetRoot
	}
	document.Provenance = render.ProvenanceFor(opts)
	document.Packs = render.PackProvenanceFor(inspection.score, opts)
	if command == "stems" {
		if _, err := os.Stat(output); err == nil {
			return finish(&renderFailure{reason: "output_exists", message: "stem output directory already exists: " + output})
		}
		report, export, err := renderStemsDelivered(inspection.score, opts, target, output)
		if err != nil {
			return finish(err)
		}
		document.Export = export
		document.FromBar, document.Bars = report.From+1, report.Bars
		document.Normalize = normalizeJSON(opts, report)
		warnNormalizeSkipped(stderr, report)
		document.RenderLanesJSON = lanesJSON(report.LaneReport)
		recordLanes(report.LaneReport, report.LaneTimings)
		entries, err := os.ReadDir(output)
		if err != nil {
			return finish(err)
		}
		var names []string
		for _, entry := range entries {
			if !entry.IsDir() && filepath.Ext(entry.Name()) == ".wav" {
				names = append(names, entry.Name())
			}
		}
		sort.Strings(names)
		// One span for all the files: a score with many tracks would fill the
		// run line's limit of spans with one span per file.
		endDescribe := stagetime.Start("describe")
		for _, name := range names {
			described, err := describeWAV(filepath.Join(output, name), "stem:"+strings.TrimSuffix(name, ".wav"))
			if err != nil {
				endDescribe()
				return finish(err)
			}
			if count, ok := report.StemClippedCounts[name]; ok {
				described.ClippedCount = &count
			}
			document.Outputs = append(document.Outputs, described)
		}
		endDescribe()
		return finish(nil)
	}
	if err := ensureOutputFolder(output); err != nil {
		return finish(err)
	}
	plan, err := newDeliveryPlan(output, request)
	if err != nil {
		return finish(err)
	}
	defer plan.cleanup()
	// addMix describes the rendered WAV, then turns it into the output when
	// the delivery has work to do (a .flac name or --meta).
	addMix := func() error {
		endDescribe := stagetime.Start("describe")
		described, err := describeRenderedWAV(plan.work, "mix")
		endDescribe()
		if err != nil {
			status := "unpublished"
			if !plan.active {
				// A plain .wav was rendered straight to the output, so
				// the new file is already in place; only reading it back
				// failed.
				status = "published_with_error"
			}
			document.Delivery = &renderDeliveryJSON{Status: status, Path: jsonPath(output), Stage: "metadata", Error: err.Error()}
			return err
		}
		delivered, err := plan.finish()
		if err != nil {
			if plan.active {
				document.Delivery = deliveryJSONFor(output, err)
				var failure *deliveryFailureError
				if errors.As(err, &failure) && failure.Published {
					// The file reached disk and only its final
					// bookkeeping failed: list it, as the disk
					// shows it, beside the delivery error.
					described.Path = jsonPath(output)
					described.Format, described.Metadata = delivered.Format, delivered.Metadata
					document.Outputs = append(document.Outputs, described)
				}
			}
			return err
		}
		if plan.active {
			described.Path = jsonPath(output)
			described.Format, described.Metadata = delivered.Format, delivered.Metadata
		}
		document.Delivery = &renderDeliveryJSON{Status: "published", Path: jsonPath(output)}
		document.Outputs = append(document.Outputs, described)
		return nil
	}
	if target != nil && target.Loudness {
		report, err := renderLoudnessFileReport(inspection.score, plan.work, opts, *target, nil)
		loudness := &renderLoudnessJSON{TargetLUFS: target.LoudnessTarget, ToleranceLU: target.Tolerance, TruePeakMaxDBTP: target.TruePeakMaxDBTP, Passes: report.Passes, Syntheses: report.Syntheses, Replays: report.Replays, Repeats: report.Repeats, PassLog: report.PassLog, Notes: report.Notes}
		if loudness.PassLog == nil {
			loudness.PassLog = []loudnessPass{}
		}
		var shortfall *loudnessShortfallError
		written := err == nil || errors.As(err, &shortfall)
		fileWritten := err == nil || (shortfall != nil && !shortfall.noFile)
		if written {
			document.FromBar, document.Bars = report.From+1, report.Bars
			document.RenderLanesJSON = lanesJSON(report.Lanes)
			recordLanes(report.Lanes, report.LaneTimings)
			loudness.IntegratedLUFS = finiteValue(report.AchievedLUFS)
			loudness.TruePeakDBTP = finiteValue(report.TruePeakDBTP)
			loudness.SamplePeakDBFS = finiteValue(report.SamplePeakDBFS)
			loudness.AppliedGainDB = finiteValue(report.AppliedGainDB)
			loudness.GainStage = report.GainStage
			loudness.MasterLimiterReductionDB = report.MasterLimiterReductionDB
			loudness.LastLimiterReductionDB = report.LastLimiterReductionDB
			loudness.LargestLimiterReductionDB = report.LargestLimiterReductionDB
			loudness.DCCorrectionLeftFS, loudness.DCCorrectionRightFS = report.DCCorrection.LeftFS, report.DCCorrection.RightFS
			loudness.TargetMet = err == nil
			if fileWritten {
				if addErr := addMix(); addErr != nil {
					if err == nil {
						err = addErr
					} else {
						// The shortfall stays the primary error and
						// the delivery failure is reported beside
						// it in document.Delivery (set by addMix).
						err = &shortfallDeliveryError{shortfall: err, delivery: addErr}
					}
				}
				measured := &render.VerifyReport{TruePeakDBTP: report.TruePeakDBTP}
				document.Warnings = renderWarnings(report.PreLimiterOvers, measured)
			}
		}
		if shortfall != nil && shortfall.noFile {
			document.Delivery = &renderDeliveryJSON{Status: "withheld", Path: jsonPath(output)}
		}
		document.Loudness = loudness
		return finish(err)
	}
	var report render.Report
	var measurement *render.VerifyReport
	var lanes render.LaneReport
	var timings render.LaneTimings
	if target != nil && target.TruePeakOnly {
		result, err := renderTruePeakFile(inspection.score, plan.work, opts, *target)
		document.TruePeak = &renderTruePeakJSON{MaxDBTP: target.TruePeakMaxDBTP, MeasuredDBTP: finiteValue(result.MeasuredDBTP), AppliedGainDB: result.AppliedGainDB, Passes: result.Passes, Met: result.Met}
		if err != nil {
			var failure *renderFailure
			if errors.As(err, &failure) && failure.reason == "true_peak_over_ceiling" {
				document.Delivery = &renderDeliveryJSON{Status: "withheld", Path: jsonPath(output)}
			}
			return finish(err)
		}
		report, measurement = result.render, &result.measurement
		lanes, timings = result.firstLanes, result.firstTimings
	} else {
		var err error
		report, err = renderPlainFile(inspection.score, plan.work, opts)
		if err != nil {
			return finish(err)
		}
		measurement = measureRender(plan.work, report, opts, stderr)
		lanes, timings = report.LaneReport, report.LaneTimings
	}
	document.FromBar, document.Bars = report.From+1, report.Bars
	document.Normalize = normalizeJSON(opts, report)
	warnNormalizeSkipped(stderr, report)
	document.RenderLanesJSON = lanesJSON(report.LaneReport)
	recordLanes(lanes, timings)
	document.Levels = newRenderLevels(report, measurement)
	document.Warnings = renderWarnings(report.PreLimiterOvers, measurement)
	if err := addMix(); err != nil {
		return finish(err)
	}
	return finish(nil)
}

// renderErrorFor gives an error its stable code and, for a shortfall that a
// master limiter fixes, the structured remedy for this score.
func renderErrorFor(err error, path string, inspection scoreInspection) *renderErrorJSON {
	var shortfall *loudnessShortfallError
	if errors.As(err, &shortfall) {
		failure := &renderErrorJSON{Code: shortfall.reason, Message: shortfall.message, Limit: shortfall.limit}
		if shortfall.limiterCeiling != nil {
			maxInputGain := maxExportInputGainDB
			if shortfall.hasMaxInputGain {
				maxInputGain = shortfall.maxInputGainDB
			}
			failure.Remedy = limiterRemedyWithMaxGain(path, inspection, *shortfall.limiterCeiling, shortfall.neededGainDB, maxInputGain)
		}
		return failure
	}
	var notWritable *outputNotWritableError
	if errors.As(err, &notWritable) {
		return &renderErrorJSON{Code: "output_not_writable", Message: err.Error(), Path: jsonPath(notWritable.folder)}
	}
	var failure *renderFailure
	if errors.As(err, &failure) {
		return &renderErrorJSON{Code: failure.reason, Message: failure.message}
	}
	var memory *instrumentpack.ResidentPCMError
	if errors.As(err, &memory) {
		return &renderErrorJSON{Code: "sampler_memory", Message: err.Error()}
	}
	var unknown *render.UnknownTrackError
	if errors.As(err, &unknown) {
		return &renderErrorJSON{Code: "unknown_track", Message: err.Error(), ValidTracks: unknown.Valid}
	}
	var liveErr *render.LiveOptionError
	if errors.As(err, &liveErr) {
		return &renderErrorJSON{Code: liveErr.Code, Message: liveErr.Message}
	}
	var list *render.TrackListError
	if errors.As(err, &list) {
		return &renderErrorJSON{Code: "usage", Message: err.Error()}
	}
	if strings.Contains(err.Error(), "stem output directory already exists") {
		return &renderErrorJSON{Code: "output_exists", Message: err.Error()}
	}
	return &renderErrorJSON{Code: "render_failed", Message: err.Error()}
}

// limiterRemedy builds the score text that adds a limiter at ceiling dBTP as
// the last master insert: a new fx declaration, and the master declaration
// with that limiter at the end of its insert chain.
func limiterRemedy(path string, inspection scoreInspection, ceiling, neededGainDB float64) *renderRemedyJSON {
	return limiterRemedyWithMaxGain(path, inspection, ceiling, neededGainDB, maxExportInputGainDB)
}

func limiterRemedyWithMaxGain(path string, inspection scoreInspection, ceiling, neededGainDB, maxInputGainDB float64) *renderRemedyJSON {
	score := inspection.score
	if score == nil {
		score, _ = notation.Parse(inspection.source)
	}
	remedy := &renderRemedyJSON{Summary: limiterRemedySummaryForMaxGain(score, ceiling, neededGainDB, maxInputGainDB), File: jsonPath(path), Revision: edits.Revision(inspection.source)}
	if score != nil && len(masterInsertChain(score)) >= maxRemedyMasterInserts {
		// A 17th insert fails validation: the summary says what to remove
		// first, and no score text or intent is offered.
		return remedy
	}
	files := []notation.SourceFile{{Path: path, Source: inspection.source}}
	if inspection.sources != nil {
		files = inspection.sources.Files
	}
	names := notation.DeclarationNames(files)
	name := "ceiling"
	for i := 2; names[name]; i++ {
		name = fmt.Sprintf("ceiling-%d", i)
	}
	fx := fmt.Sprintf("fx %s limiter { ceiling = %sdBTP }", name, formatDBTP(ceiling))
	// The same change as intents: addeffect declares the limiter with the
	// ceiling and appends it to the master insert chain.
	envelope := edits.Envelope{Version: edits.EnvelopeVersion, Intents: []edits.Intent{&edits.AddEffect{
		Name: name, EffectKind: "limiter", InsertOn: "master",
		Settings: map[string]json.RawMessage{"ceiling": json.RawMessage(strconv.Quote(formatDBTP(ceiling) + "dBTP"))},
		// A mixer write upgrades an edition-1 score to edition 2; the
		// summary says so.
		ConfirmUpgrade: score != nil && score.Version == 1,
	}}}
	raw, rawErr := envelope.RawIntents()
	remedy.ScoreText = fx + "\nmaster { insert = " + name + " }"
	for _, file := range files {
		if file.Library != "" {
			continue
		}
		master, replaced, ok := masterWithInsert(file.Source, name)
		if !ok {
			continue
		}
		if strings.Count(string(file.Source), master) != 1 {
			// Replacing text that occurs twice would be ambiguous.
			return nil
		}
		remedy.File, remedy.Revision, remedy.Replaces, remedy.ScoreText = jsonPath(file.Path), edits.Revision(file.Source), master, fx+"\n"+replaced
		break
	}
	// cicada apply edits the score it is given, so the intents are offered
	// only when the change belongs to that file.
	if rawErr == nil && remedy.File == jsonPath(path) {
		remedy.Intents = raw
	}
	return remedy
}

// limiterRemedySummaryFor fits the summary to the score. A master chain that
// already holds 16 inserts takes no limiter until one is removed; an
// edition-1 score is upgraded to edition 2 by the addeffect intent, which
// carries the confirmation.
func limiterRemedySummaryFor(score *notation.Score, ceiling, neededGainDB float64) string {
	return limiterRemedySummaryForMaxGain(score, ceiling, neededGainDB, maxExportInputGainDB)
}

func limiterRemedySummaryForMaxGain(score *notation.Score, ceiling, neededGainDB, maxInputGainDB float64) string {
	if score != nil && len(masterInsertChain(score)) >= maxRemedyMasterInserts {
		return fmt.Sprintf("the master insert chain is full (%d inserts, the most it takes), so a limiter cannot be added as it is: remove a master insert first (setparam param:master.insert with a shorter chain, or removeeffect), then add a limiter with ceiling = %sdBTP, the export's true-peak ceiling, as the last master insert (docs/audio/mix-chain.md, Export loudness targets)", maxRemedyMasterInserts, formatDBTP(ceiling))
	}
	summary := limiterRemedySummary(ceiling)
	if score != nil && score.Version == 1 {
		summary += "; this score uses edition 1, and applying the intent upgrades it to edition 2 (the intent sets confirmupgrade), while the score text keeps edition 1"
	}
	if neededGainDB > maxInputGainDB {
		summary += fmt.Sprintf("; the limiter alone will not reach the target: the material needs about %+.1f dB of gain and the export adds at most +%s dB ahead of the limiter, so also raise the track or master levels by about %.1f dB, or choose a lower target", neededGainDB, strconv.FormatFloat(maxInputGainDB, 'f', -1, 64), neededGainDB-maxInputGainDB)
	}
	return summary
}

// maxRemedyMasterInserts is the most inserts a master chain takes.
const maxRemedyMasterInserts = 16

// masterInsertChain lists the master's inserts in order.
func masterInsertChain(score *notation.Score) []string {
	var chain []string
	for _, param := range score.Master {
		if param.Name != "insert" || strings.TrimSpace(param.Value) == "none" {
			continue
		}
		for _, name := range strings.Split(param.Value, "->") {
			if name = strings.TrimSpace(name); name != "" {
				chain = append(chain, name)
			}
		}
	}
	return chain
}

// masterWithInsert finds the master declaration of a source and returns its
// text and the same declaration with name appended to its insert chain.
func masterWithInsert(source []byte, name string) (string, string, bool) {
	root, walker, err := notation.ParseTree(source)
	if err != nil {
		return "", "", false
	}
	for i := 0; i < root.NamedChildCount(); i++ {
		node := root.NamedChild(i)
		if walker.Type(node) != "master_decl" {
			continue
		}
		text := walker.Text(node)
		start := int(node.StartByte())
		var insert *gts.Node
		var find func(*gts.Node)
		find = func(n *gts.Node) {
			for j := 0; j < n.NamedChildCount() && insert == nil; j++ {
				child := n.NamedChild(j)
				if walker.Type(child) == "param_decl" && walker.Text(walker.Field(child, "name")) == "insert" {
					insert = child
					return
				}
				find(child)
			}
		}
		find(node)
		if insert != nil {
			value := walker.Field(insert, "value")
			at := int(value.EndByte()) - start
			current := strings.TrimSpace(walker.Text(value))
			if current == "none" {
				from := int(value.StartByte()) - start
				return text, text[:from] + name + text[at:], true
			}
			return text, text[:at] + " -> " + name + text[at:], true
		}
		closing := strings.LastIndex(text, "}")
		return text, strings.TrimRight(text[:closing], " ") + " insert = " + name + " " + text[closing:], true
	}
	return "", "", false
}

func finiteValue(value float64) *float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	return &value
}

// describeWAV reads the format and length of a written WAV file from its
// header: the fmt chunk and the size of the data chunk.
// describeRenderedWAV describes the rendered mix; tests replace it to make
// reading the file back fail.
var describeRenderedWAV = describeWAV

func describeWAV(path, role string) (renderOutputJSON, error) {
	file, err := os.Open(path)
	if err != nil {
		return renderOutputJSON{}, err
	}
	defer file.Close()
	var riff [12]byte
	if _, err := io.ReadFull(file, riff[:]); err != nil || string(riff[:4]) != "RIFF" || string(riff[8:]) != "WAVE" {
		return renderOutputJSON{}, fmt.Errorf("%s: not a RIFF WAVE file", path)
	}
	described := renderOutputJSON{Path: jsonPath(path), Role: role}
	var blockAlign int
	for {
		var header [8]byte
		if _, err := io.ReadFull(file, header[:]); err != nil {
			return renderOutputJSON{}, fmt.Errorf("%s: no data chunk", path)
		}
		size := int64(binary.LittleEndian.Uint32(header[4:]))
		switch string(header[:4]) {
		case "fmt ":
			chunk := make([]byte, size)
			if _, err := io.ReadFull(file, chunk); err != nil || size < 16 {
				return renderOutputJSON{}, fmt.Errorf("%s: short fmt chunk", path)
			}
			format := binary.LittleEndian.Uint16(chunk[0:])
			if format == 0xfffe && size >= 26 {
				format = binary.LittleEndian.Uint16(chunk[24:])
			}
			described.Encoding = "pcm"
			if format == 3 {
				described.Encoding = "float"
			}
			described.Channels = int(binary.LittleEndian.Uint16(chunk[2:]))
			described.SampleRate = int(binary.LittleEndian.Uint32(chunk[4:]))
			blockAlign = int(binary.LittleEndian.Uint16(chunk[12:]))
			described.BitDepth = int(binary.LittleEndian.Uint16(chunk[14:]))
			if size%2 == 1 {
				file.Seek(1, io.SeekCurrent)
			}
		case "data":
			if blockAlign == 0 || described.SampleRate == 0 {
				return renderOutputJSON{}, fmt.Errorf("%s: data before fmt", path)
			}
			described.Frames = size / int64(blockAlign)
			described.DurationSeconds = math.Round(float64(described.Frames)/float64(described.SampleRate)*1e6) / 1e6
			peak, err := tailEndPeak(file, described, blockAlign)
			if err != nil {
				return renderOutputJSON{}, fmt.Errorf("%s: %w", path, err)
			}
			described.TailEndPeakDBFS = peak
			return described, nil
		default:
			if _, err := file.Seek(size+size%2, io.SeekCurrent); err != nil {
				return renderOutputJSON{}, err
			}
		}
	}
}

// tailEndPeak reads the last 100 ms of a WAV data chunk, which starts at the
// file's current offset, and returns their sample peak in dBFS, or nil when
// they are silent.
func tailEndPeak(file io.ReadSeeker, described renderOutputJSON, blockAlign int) (*float64, error) {
	frames := min(described.Frames, int64(described.SampleRate/10))
	if frames == 0 || described.Channels == 0 {
		return nil, nil
	}
	if _, err := file.Seek((described.Frames-frames)*int64(blockAlign), io.SeekCurrent); err != nil {
		return nil, err
	}
	data := make([]byte, frames*int64(blockAlign))
	if _, err := io.ReadFull(file, data); err != nil {
		return nil, fmt.Errorf("short data chunk")
	}
	width := described.BitDepth / 8
	peak := 0.0
	for at := 0; at+width <= len(data); at += width {
		var v float64
		switch {
		case described.Encoding == "float" && width == 4:
			v = float64(math.Float32frombits(binary.LittleEndian.Uint32(data[at:])))
		case width == 2:
			v = float64(int16(binary.LittleEndian.Uint16(data[at:]))) / 32768
		case width == 3:
			n := int32(data[at]) | int32(data[at+1])<<8 | int32(data[at+2])<<16
			v = float64(n<<8>>8) / 8388608
		case width == 4:
			v = float64(int32(binary.LittleEndian.Uint32(data[at:]))) / 2147483648
		}
		peak = math.Max(peak, math.Abs(v))
	}
	if peak == 0 {
		return nil, nil
	}
	db := 20 * detmath.Log10(peak)
	return &db, nil
}
