package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/host/scoreaudition"
	"m31labs.dev/cicada/host/scoretheory"
	"m31labs.dev/cicada/internal/stagetime"
	"m31labs.dev/cicada/internal/styles"
	"m31labs.dev/cicada/render"
)

// proveSchema is the schema name of the document cicada prove prints.
const proveSchema = "cicada.prove.v1"

const proveUsage = `usage: cicada prove <score.cicada> [--profile loop|voices|modal|none] [--style <id>]
           [--timeline <track>/<lane>=<timeline>] [--role <pattern>=timeline|ostinato|pedal|fill|free]
           [--scene-key <scene>=<root>-<scale>] [--bass <track>] [--unpitched <a,b>] [--unmeasured <a,b>] [--require-measured <a,b>] [--pitch-detail <track>] [--strict]
           [--cents <n>] [--fundamental-floor <dB>] [--partial-floor <dB>] [--share <percent>]
           [--partial-cents <n>] [--tail <ms>] [--kick-cents <n>]
           [--from <bar>] [--bars <n>] [--jobs auto|<n>] [--max-resident-pcm <size>] [--json]`

// The exit statuses of cicada prove besides 0 (proved) and 1 (the score could
// not be read or rendered).
const (
	proveExitUsage     = 2
	proveExitNotProved = 3 // the status cicada theory --fail-on uses
)

// proveThresholdRows are the thresholds a run can change: the flag, its
// default, its range and its unit. docs/manual/prove.md carries the same
// table; a test keeps the two equal.
var proveThresholdRows = []struct {
	Flag     string
	Default  float64
	Min, Max float64
	Unit     string
}{
	{"--cents", scoreaudition.DefaultPitchCents, 1, 100, "cents"},
	{"--fundamental-floor", scoreaudition.DefaultPitchFundamentalFloorDB, -40, 0, "dB"},
	{"--partial-floor", scoreaudition.DefaultPitchPartialFloorDB, -30, -3, "dB"},
	{"--share", 95, 50, 100, "percent"},
	{"--partial-cents", scoreaudition.DefaultPitchPartialCents, 10, 100, "cents"},
	{"--tail", scoreaudition.DefaultPitchTailMs, 0, 10000, "milliseconds"},
	{"--kick-cents", scoreaudition.DefaultKickCents, 5, 50, "cents"},
}

// The rows of proveThresholdRows by position.
const (
	rowCents = iota
	rowFundamentalFloor
	rowPartialFloor
	rowShare
	rowPartialCents
	rowTail
	rowKickCents
)

const (
	proveWitnessesJSON = 8
	proveWitnessesText = 3
)

// proveLimits are the sentences every document carries: what prove does not check.
var proveLimits = []string{
	"It does not measure the pitch of clips, or of drums other than the kick, or of a track named in --unpitched or left out by its voice (unpitched_by_voice); sample instruments are measured.",
	"A measured guarantee is taken on each track alone, before the buses and the master.",
	"Two notes closer than 150 cents in a short window are skipped, not judged.",
	"A note that ended within the tail explains a partial only when its own pitch is heard in the window (a peak within --cents of it, at most 30 dB under the loudest) and the partial is at most 6 dB over that peak.",
	"An echo that arrives later than the tail is not explained; raise --tail or put the echo on a send.",
	"A detuned copy closer to a note than 2 divided by the window length (5 Hz at 400 ms) merges with it; a copy 40 cents off is seen from about G3 (215 Hz) up and missed below.",
	"A note that dies away in the first tens of milliseconds (a 20 ms click) can fail although it is in tune; name its track in --unpitched.",
	"The render is the same on every machine; the measurement is floating-point analysis and its verdicts are taken on rounded numbers, so it is not pinned bit for bit across architectures.",
	"In a chord, or behind ringing notes, a note whose partials cannot be told apart from those of the other notes is skipped as shared and not proved; a track with fewer than a quarter of its judged and shared notes judged is not measured for that statement.",
	"A note doubled at the octave above another is shown present by a peak that the lower note also has.",
	"It proves the statements above for this revision of the score; it does not prove that a listener will like it.",
}

// proveNoneLimit is added when the profile is none: no rule makes a finding.
const proveNoneLimit = "With --profile none no rule makes a finding, so melody.key and harmony.rules hold because nothing was tested; use loop, voices or modal to test them."

// proveErrorBody is jsonError with, for unknown_track, the score's track names.
type proveErrorBody struct {
	Code        string   `json:"code"`
	Message     string   `json:"message"`
	ValidTracks []string `json:"valid_tracks,omitempty"`
}

// proveArgs is what the command line asked for.
type proveArgs struct {
	theory      theoryArgs
	unpitched   []string
	pitchDetail string
	// unmeasured names tracks whose notes the gate cannot measure.
	unmeasured      []string
	requireMeasured []string
	strict          bool
	opts            scoreaudition.PitchOptions
	share           float64
	jobs            int
	pcm             int64
	asJSON          bool
}

// proveTheoryValueFlags are the flags of cicada theory that prove passes on
// unchanged and that take a value.
var proveTheoryValueFlags = map[string]bool{
	"--profile": true, "--style": true, "--timeline": true, "--role": true,
	"--scene-key": true, "--bass": true, "--from": true, "--bars": true,
}

// proveRefusedTheoryFlags are the flags of cicada theory that prove does not take.
var proveRefusedTheoryFlags = map[string]bool{
	"--fix-plan": true, "--fail-on": true, "--timelines": true, "--codes": true,
}

// parseProveArgs reads the command line. The declarations of cicada theory go
// to parseTheoryArgs unchanged; the rest is read here.
func parseProveArgs(args []string) (proveArgs, error) {
	out := proveArgs{opts: scoreaudition.PitchOptions{Cents: scoreaudition.DefaultPitchCents, FundamentalFloorDB: scoreaudition.DefaultPitchFundamentalFloorDB, PartialFloorDB: scoreaudition.DefaultPitchPartialFloorDB}, share: proveThresholdRows[rowShare].Default}
	out.opts.PartialCents = proveThresholdRows[rowPartialCents].Default
	out.opts.TailMs = proveThresholdRows[rowTail].Default
	out.opts.KickCents = proveThresholdRows[rowKickCents].Default
	args, pcm, err := parseMaxResidentPCM(args)
	if err != nil {
		return out, err
	}
	out.pcm = pcm
	var theory []string
	number := func(name, value string, lo, hi float64) (float64, error) {
		n, err := strconv.ParseFloat(value, 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < lo || n > hi {
			return 0, fmt.Errorf("%s must be a number from %s to %s", name, strconv.FormatFloat(lo, 'f', -1, 64), strconv.FormatFloat(hi, 'f', -1, 64))
		}
		return n, nil
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name, value, hasValue := strings.Cut(arg, "=")
		switch {
		case !strings.HasPrefix(arg, "-"):
			theory = append(theory, arg)
		case proveRefusedTheoryFlags[name]:
			return out, fmt.Errorf("%s belongs to cicada theory; prove does not take it", name)
		case name == "--strict":
			on := true
			if hasValue {
				parsed, err := strconv.ParseBool(value)
				if err != nil {
					return out, fmt.Errorf("--strict takes no value, or true or false")
				}
				on = parsed
			}
			out.strict = on
		case name == "--require-measured", name == "--pitch-detail", name == "--unpitched", name == "--unmeasured", name == "--cents", name == "--fundamental-floor", name == "--partial-floor", name == "--share", name == "--partial-cents", name == "--tail", name == "--kick-cents", name == "--jobs":
			if !hasValue {
				if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") && !isNegativeNumber(args[i+1]) {
					return out, fmt.Errorf("%s needs a value", name)
				}
				i++
				value = args[i]
			}
			if value == "" {
				return out, fmt.Errorf("%s needs a value", name)
			}
			var err error
			switch name {
			case "--require-measured":
				out.requireMeasured = splitTrackList(value)
			case "--pitch-detail":
				out.pitchDetail = value
			case "--unpitched":
				out.unpitched = splitTrackList(value)
				out.opts.Unpitched = out.unpitched
			case "--unmeasured":
				out.unmeasured = splitTrackList(value)
				out.opts.Unmeasured = out.unmeasured
			case "--cents":
				out.opts.Cents, err = number(name, value, proveThresholdRows[rowCents].Min, proveThresholdRows[rowCents].Max)
			case "--fundamental-floor":
				out.opts.FundamentalFloorDB, err = number(name, value, proveThresholdRows[rowFundamentalFloor].Min, proveThresholdRows[rowFundamentalFloor].Max)
			case "--partial-floor":
				out.opts.PartialFloorDB, err = number(name, value, proveThresholdRows[rowPartialFloor].Min, proveThresholdRows[rowPartialFloor].Max)
			case "--share":
				out.share, err = number(name, value, proveThresholdRows[rowShare].Min, proveThresholdRows[rowShare].Max)
			case "--partial-cents":
				out.opts.PartialCents, err = number(name, value, proveThresholdRows[rowPartialCents].Min, proveThresholdRows[rowPartialCents].Max)
			case "--tail":
				out.opts.TailMs, err = number(name, value, proveThresholdRows[rowTail].Min, proveThresholdRows[rowTail].Max)
			case "--kick-cents":
				out.opts.KickCents, err = number(name, value, proveThresholdRows[rowKickCents].Min, proveThresholdRows[rowKickCents].Max)
			case "--jobs":
				out.jobs, err = parseJobs(value)
			}
			if err != nil {
				return out, err
			}
		case name == "--json":
			theory = append(theory, arg)
		default:
			theory = append(theory, arg)
			if proveTheoryValueFlags[name] && !hasValue && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				theory = append(theory, args[i])
			}
		}
	}
	parsed, err := parseTheoryArgs(theory)
	if err != nil {
		return out, err
	}
	out.theory, out.asJSON = parsed, parsed.asJSON
	if len(out.unpitched) > 0 {
		if err := render.CheckTrackNames(out.unpitched, out.unpitched); err != nil {
			return out, fmt.Errorf("--unpitched: %w", err)
		}
	}
	if len(out.unmeasured) > 0 {
		if err := render.CheckTrackNames(out.unmeasured, out.unmeasured); err != nil {
			return out, fmt.Errorf("--unmeasured: %w", err)
		}
	}
	if err := render.CheckTrackNames(out.requireMeasured, out.requireMeasured); err != nil {
		return out, fmt.Errorf("--require-measured: %w", err)
	}
	for _, track := range out.requireMeasured {
		if slices.Contains(out.unpitched, track) || slices.Contains(out.unmeasured, track) {
			return out, fmt.Errorf("--require-measured: %q cannot also be in --unpitched or --unmeasured", track)
		}
	}
	return out, nil
}

// isNegativeNumber reports whether text is a number that starts with "-", such as -6.
func isNegativeNumber(text string) bool {
	_, err := strconv.ParseFloat(text, 64)
	return err == nil && strings.HasPrefix(text, "-")
}

// ---- the document ----

// proveDocument is cicada.prove.v1.
type proveDocument struct {
	Schema     string           `json:"schema"`
	OK         bool             `json:"ok"`
	Proved     bool             `json:"proved"`
	Score      proveScore       `json:"score"`
	Declared   proveDeclared    `json:"declared"`
	Thresholds proveThresholds  `json:"thresholds"`
	Guarantees []proveGuarantee `json:"guarantees"`
	Noted      []proveNoted     `json:"noted"`
	Voices     []proveVoice     `json:"voices"`
	Kicks      []proveKick      `json:"kicks"`
	// UnpitchedByVoice lists the tracks left out because their voice is
	// percussion or an effect.
	UnpitchedByVoice []scoreaudition.UnpitchedVoice `json:"unpitched_by_voice"`
	Limits           []string                       `json:"limits"`
	PitchDetail      *provePitchDetail              `json:"pitch_detail,omitempty"`
	Error            *proveErrorBody                `json:"error,omitempty"`
}

type proveScore struct {
	Path       string `json:"path"`
	Revision   string `json:"revision"`
	Key        string `json:"key"`
	TempoMilli int    `json:"tempo_milli"`
	Meter      string `json:"meter"`
	FromBar    int    `json:"from_bar"`
	BarsRead   int    `json:"bars_read"`
}

// proveDeclared is cicada theory's declarations plus the tracks declared not to be notes.
type proveDeclared struct {
	scoretheory.Declared
	Unpitched       []string `json:"unpitched"`
	Unmeasured      []string `json:"unmeasured"`
	RequireMeasured []string `json:"require_measured,omitempty"`
}

type proveThresholds struct {
	Cents                float64 `json:"cents"`
	FundamentalFloorDB   float64 `json:"fundamental_floor_db"`
	PartialFloorDB       float64 `json:"partial_floor_db"`
	SharePercent         float64 `json:"share_percent"`
	PartialCents         float64 `json:"partial_cents"`
	TailMs               float64 `json:"tail_ms"`
	MinCycles            int     `json:"min_cycles"`
	SoloMinCycles        int     `json:"solo_min_cycles"`
	SoloStabilityCents   float64 `json:"solo_stability_cents"`
	PeriodMinCycles      int     `json:"period_min_cycles"`
	PeriodMinHarmonics   int     `json:"period_min_harmonics"`
	PeriodMinCorrelation float64 `json:"period_min_correlation"`
	KickCents            float64 `json:"kick_cents"`
	Strict               bool    `json:"strict"`
}

type proveGuarantee struct {
	ID              string          `json:"id"`
	Kind            string          `json:"kind"`
	Statement       string          `json:"statement"`
	Proved          bool            `json:"proved"`
	Checked         int             `json:"checked"`
	Failed          int             `json:"failed"`
	Skipped         int             `json:"skipped"`
	SkippedByReason map[string]int  `json:"skipped_by_reason"`
	Witnesses       []proveWitness  `json:"witnesses"`
	Tracks          []proveTrackRow `json:"tracks"`
	unit            string
	noun            string // what a measured guarantee measures: "notes" or "kick hits"
}

// proveTrackRow is one track's result for a measured guarantee. state is
// "measured", or "not_measured" when no note or hit of the track was measured;
// share_percent is null when no notes were judged.
type proveTrackRow struct {
	Track           string         `json:"track"`
	State           string         `json:"state"`
	Measured        int            `json:"measured"`
	ShortWindows    int            `json:"short_windows,omitempty"`
	PeriodWindows   int            `json:"period_windows,omitempty"`
	SkippedByReason map[string]int `json:"skipped_by_reason,omitempty"`
	Failed          int            `json:"failed"`
	Skipped         int            `json:"skipped"`
	Shared          int            `json:"shared"` // notes skipped as shared for this guarantee
	SharePercent    *float64       `json:"share_percent"`
	Proved          bool           `json:"proved"`
	// ExplainedByRinging counts the measured notes that have a peak only a
	// ringing note explains; it is on the rows of pitch.harmonic_partials.
	ExplainedByRinging *int           `json:"explained_by_ringing,omitempty"`
	Witnesses          []proveWitness `json:"witnesses"`
}

// proveKick is one drum track's kick summary.
type proveKick struct {
	Track       string   `json:"track"`
	Hits        int      `json:"hits"`
	Measured    int      `json:"measured"`
	HzMedian    *float64 `json:"hz_median"`
	Name        *string  `json:"name"`
	CentsMedian *float64 `json:"cents_median"`
	Degree      *int     `json:"degree"`
}

type proveNoted struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Count    int    `json:"count"`
}

type proveVoice struct {
	Track                    string   `json:"track"`
	Notes                    int      `json:"notes"`
	CentsMedian              *float64 `json:"cents_median"`
	WrittenVsLoudestDBMedian *float64 `json:"written_vs_loudest_db_median"`
	LoudestRatio             float64  `json:"loudest_ratio"`
}

// provePartial is one peak named in a witness.
type provePartial struct {
	Hz      float64 `json:"hz"`
	Ratio   float64 `json:"ratio"`
	Name    string  `json:"name"`
	Cents   float64 `json:"cents"`
	LevelDB float64 `json:"level_db"`
}

// proveWitness is one note, hit or finding that breaks a guarantee.
type proveWitness struct {
	SkipReason         string        `json:"skip_reason,omitempty"`
	Track              string        `json:"track"`
	Pattern            string        `json:"pattern,omitempty"`
	Bar                int           `json:"bar,omitempty"`
	Beat               float64       `json:"beat,omitempty"`
	Tick               *int64        `json:"tick,omitempty"`
	Step               *int          `json:"step,omitempty"`
	Note               string        `json:"note,omitempty"`
	WrittenHz          float64       `json:"written_hz,omitempty"`
	OffsetCents        *float64      `json:"offset_cents,omitempty"`
	WrittenVsLoudestDB *float64      `json:"written_vs_loudest_db,omitempty"`
	Loudest            *provePartial `json:"loudest,omitempty"`
	Stray              *provePartial `json:"stray,omitempty"`
	OwnLoudest         *provePartial `json:"own_loudest,omitempty"`
	WrittenVsOwnDB     *float64      `json:"written_vs_own_db,omitempty"`
	// The kick witnesses: where the kick settled and its scale degree (null when
	// the note is outside the scale).
	Hz      *float64        `json:"hz,omitempty"`
	Name    string          `json:"name,omitempty"`
	Cents   *float64        `json:"cents,omitempty"`
	Degree  json.RawMessage `json:"degree,omitempty"`
	Message string          `json:"message"`
}

// ---- the command ----

// proveCommand proves a score sound in rhythm, melody and sounding pitch. It
// returns 0 when every guarantee holds, 1 when the score could not be read or
// rendered, 2 on a usage error or an unknown name, and 3 when a guarantee
// fails.
func proveCommand(args []string, stdout, stderr io.Writer) int {
	asJSON := false
	for _, arg := range args {
		name, value, hasValue := strings.Cut(arg, "=")
		if name == "--json" {
			on := !hasValue
			if hasValue {
				parsed, err := strconv.ParseBool(value)
				on = err == nil && parsed
			}
			asJSON = on
		}
	}
	current, _ := parseProveArgs(nil) // the defaults, until the flags are read
	scorePath := ""
	fail := func(code, message string, valid []string, exit int) int {
		if asJSON {
			_ = writeAgentJSON(stdout, proveDocument{
				Schema: proveSchema, Score: proveScore{Path: scorePath},
				Declared:   emptyDeclared(current),
				Thresholds: thresholdsOf(current), Guarantees: emptyGuarantees(),
				Noted: []proveNoted{}, Voices: []proveVoice{}, Kicks: []proveKick{}, UnpitchedByVoice: []scoreaudition.UnpitchedVoice{}, Limits: append([]string{}, proveLimits...),
				Error: &proveErrorBody{Code: code, Message: message, ValidTracks: valid}})
		}
		fmt.Fprintln(stderr, message)
		if code == "usage" {
			fmt.Fprintln(stderr, proveUsage)
		}
		return exit
	}
	parsed, err := parseProveArgs(args)
	if err == nil {
		current = parsed // else the defaults stand: the flags could not be read
	}
	if err != nil {
		code, message := "usage", err.Error()
		if oe, ok := err.(*scoretheory.OptionError); ok {
			code = oe.Code
		}
		var unknown *render.UnknownTrackError
		if errors.As(err, &unknown) {
			code = "unknown_track"
		}
		return fail(code, message, nil, proveExitUsage)
	}
	asJSON = parsed.asJSON
	if parsed.theory.path == "" {
		return fail("usage", "prove needs a score", nil, proveExitUsage)
	}
	options := parsed.theory.options
	if err := scoretheory.ValidateOptions(options); err != nil {
		return fail(optionCode(err), err.Error(), nil, proveExitUsage)
	}
	if id := options.Style; id != "" {
		if _, ok := styles.Style(id); !ok {
			return fail("unknown_style", fmt.Sprintf("no style card is named %s", id), nil, proveExitUsage)
		}
	}
	path := parsed.theory.path
	scorePath = jsonPath(path)
	inspection, err := inspectScore(path)
	if err != nil {
		return fail("unreadable_score", err.Error(), nil, 1)
	}
	failed := false
	for _, d := range inspection.diagnostics {
		if d.Position.File == "" {
			d.Position.File = path
		}
		fmt.Fprintln(stderr, d.Error())
		failed = failed || d.Severity == "error"
	}
	if failed || inspection.semantic == nil {
		return fail("invalid_score", fmt.Sprintf("%s has errors", path), nil, 1)
	}
	endRead := stagetime.Start("theory.read")
	report, err := scoretheory.ReadProject(inspection.score, inspection.semantic, options)
	endRead()
	if err != nil {
		if oe, ok := err.(*scoretheory.OptionError); ok {
			return fail(oe.Code, oe.Message, nil, proveExitUsage)
		}
		return fail("unreadable_score", err.Error(), nil, 1)
	}
	source := inspection.source
	if source == nil {
		source, _ = os.ReadFile(path)
	}
	report.Score.Path = jsonPath(path)
	report.Score.Revision = edits.Revision(source)

	// The same range for the render as for the reading.
	from := max(options.From, 1) - 1
	analysis, err := scoreaudition.Analyze(inspection.score, scoreaudition.Options{
		From: from, Bars: options.Bars, AssetDir: inspection.root(path), MaxResidentPCM: parsed.pcm, Jobs: parsed.jobs,
		Peaks: -1, NoBands: true, Pitch: &parsed.opts,
	})
	if err != nil {
		var unknown *render.UnknownTrackError
		if errors.As(err, &unknown) {
			return fail("unknown_track", "--unpitched or --unmeasured: "+err.Error(), unknown.Valid, proveExitUsage)
		}
		var list *render.TrackListError
		if errors.As(err, &list) {
			return fail("usage", err.Error(), nil, proveExitUsage)
		}
		return fail("prove_failed", err.Error(), nil, 1)
	}

	if track := parsed.pitchDetail; track != "" {
		var tracks []string
		if analysis.Pitch != nil {
			tracks = analysis.Pitch.Tracks
		}
		if !slices.Contains(tracks, track) {
			return fail("unknown_track", fmt.Sprintf("--pitch-detail: %q is not a pitched track in this proof", track), tracks, proveExitUsage)
		}
	}

	if len(parsed.requireMeasured) > 0 {
		tracks := make([]string, 0, len(analysis.Report.Tracks))
		for _, t := range analysis.Report.Tracks {
			tracks = append(tracks, t.ID)
		}
		events := map[string]bool{}
		if pitch := analysis.Pitch; pitch != nil {
			for _, n := range pitch.Notes {
				events[n.Track] = true
			}
			for _, k := range pitch.Kicks {
				events[k.Track] = true
			}
		}
		if err := render.CheckTrackNames(parsed.requireMeasured, tracks); err != nil {
			return fail("unknown_track", "--require-measured: "+err.Error(), tracks, proveExitUsage)
		}
		for _, track := range parsed.requireMeasured {
			if !events[track] {
				return fail("nothing_to_measure", fmt.Sprintf("--require-measured: %q has no notes or kick hits in this range", track), nil, proveExitUsage)
			}
		}
	}

	endJudge := stagetime.Start("prove.judge")
	document := buildProveDocument(report, analysis.Pitch, parsed)
	endJudge()
	if code, message := unmeasuredRefusal(document, analysis.Pitch, parsed); code != "" {
		return fail(code, message, nil, proveExitUsage)
	}
	if asJSON {
		if err := writeAgentJSON(stdout, document); err != nil {
			return fail("prove_failed", err.Error(), nil, 1)
		}
	} else {
		writeProveText(stdout, document)
	}
	if !document.Proved {
		return proveExitNotProved
	}
	return 0
}

// ---- the guarantees ----

// failing reports whether a finding of this severity fails its guarantee.
func (a proveArgs) failing(severity string) bool {
	return severity == scoretheory.SeverityWarn || a.strict && severity == scoretheory.SeverityInfo
}

// proveGuaranteeRows are the ten guarantees in the order a document lists them.
var proveGuaranteeRows = []struct{ id, kind, statement, unit, noun string }{
	{"rhythm.explained", "exact", "Every note and hit is a written step of its pattern, or has a stated origin.", "notes and hits", ""},
	{"rhythm.order", "exact", "Swing, nudge and humanize never move a step past the midpoint to its neighbour.", "written steps", ""},
	{"rhythm.reasons", "exact", "Every drum hit has a stated reason, and no rhythm rule is broken.", "drum hits", ""},
	{"melody.key", "exact", "Every written pitch belongs to the key in force, or to a chord the reading accepts.", "notes", ""},
	{"melody.reasons", "exact", "Every pitched note has a stated reason.", "notes", ""},
	{"harmony.rules", "exact", "No harmony or voice-leading rule of the profile is broken.", "notes", ""},
	{"pitch.sounds_written", "measured", "Every pitched note sounds its written pitch.", "notes measured", "notes"},
	{"pitch.loudest_is_written", "measured", "The loudest octave of the written note is the loudest partial of its own harmonic series, or within 6 dB of it.", "notes measured", "notes"},
	{"pitch.harmonic_partials", "measured", "Every loud partial belongs to the harmonic series of a written note.", "notes measured", "notes"},
	{"pitch.kick_in_key", "measured", "Every kick drum settles on a note of the key.", "kick hits measured", "kick hits"},
}

// guaranteeRow finds the row of a guarantee by its id.
func guaranteeRow(id string) (kind, statement, unit, noun string) {
	for _, row := range proveGuaranteeRows {
		if row.id == id {
			return row.kind, row.statement, row.unit, row.noun
		}
	}
	return "", "", "", ""
}

func newGuarantee(id string) proveGuarantee {
	kind, statement, unit, noun := guaranteeRow(id)
	return proveGuarantee{ID: id, Kind: kind, Statement: statement, unit: unit, noun: noun, SkippedByReason: map[string]int{}, Witnesses: []proveWitness{}, Tracks: []proveTrackRow{}}
}

// emptyGuarantees are the ten guarantees of a document that proved nothing,
// as every error document carries them: not proved, nothing checked.
func emptyGuarantees() []proveGuarantee {
	out := make([]proveGuarantee, len(proveGuaranteeRows))
	for i, row := range proveGuaranteeRows {
		out[i] = newGuarantee(row.id)
	}
	return out
}

func (g *proveGuarantee) add(w proveWitness) {
	if len(g.Witnesses) < proveWitnessesJSON {
		g.Witnesses = append(g.Witnesses, w)
	}
}

func buildProveDocument(report *scoretheory.Report, pitch *scoreaudition.PitchReport, args proveArgs) proveDocument {
	document := proveDocument{
		Schema: proveSchema, OK: true,
		Score:      proveScore{Path: report.Score.Path, Revision: report.Score.Revision, Key: report.Score.Key, TempoMilli: report.Score.TempoMilli, Meter: report.Score.Meter, FromBar: report.Score.FromBar, BarsRead: report.Score.BarsRead},
		Declared:   proveDeclared{Declared: report.Declared, Unpitched: nonNilStrings(args.unpitched), Unmeasured: nonNilStrings(args.unmeasured), RequireMeasured: args.requireMeasured},
		Thresholds: thresholdsOf(args),
		Noted:      []proveNoted{}, Voices: []proveVoice{}, Kicks: []proveKick{}, UnpitchedByVoice: []scoreaudition.UnpitchedVoice{}, Limits: append([]string{}, proveLimits...),
	}
	if report.Profile == scoretheory.ProfileNone {
		document.Limits = append(document.Limits, proveNoneLimit)
	}
	document.Declared.Declared.Timelines = nonNilSlice(document.Declared.Declared.Timelines)
	document.Declared.Declared.Roles = nonNilSlice(document.Declared.Declared.Roles)
	document.Declared.Declared.SceneKeys = nonNilSlice(document.Declared.Declared.SceneKeys)

	exact := exactGuarantees(report, args)
	measured, voices, kicks := measuredGuarantees(report, pitch, args)
	document.Guarantees = append(exact, measured...)
	for i := range document.Guarantees {
		if document.Guarantees[i].ID == "pitch.loudest_is_written" {
			document.Guarantees[i].Statement = strings.Replace(document.Guarantees[i].Statement, "within 6 dB", "within "+trimFloat(0-args.opts.FundamentalFloorDB)+" dB", 1)
		}
	}
	document.Voices, document.Kicks = voices, kicks
	if pitch != nil {
		if args.pitchDetail != "" {
			document.PitchDetail = pitchDetailFor(args.pitchDetail, pitch.Notes)
		}
		document.UnpitchedByVoice = nonNilSlice(pitch.UnpitchedByVoice)
	}
	document.Noted = notedFindings(report, args)
	document.Proved = true
	for _, g := range document.Guarantees {
		document.Proved = document.Proved && g.Proved
	}
	return document
}

// thresholdsOf is the thresholds in force for the arguments.
func thresholdsOf(args proveArgs) proveThresholds {
	return proveThresholds{
		Cents: args.opts.Cents, FundamentalFloorDB: args.opts.FundamentalFloorDB, PartialFloorDB: args.opts.PartialFloorDB,
		SharePercent: args.share, PartialCents: args.opts.PartialCents, TailMs: args.opts.TailMs,
		MinCycles: scoreaudition.PitchMinCycles, SoloMinCycles: scoreaudition.PitchSoloMinCycles, SoloStabilityCents: scoreaudition.PitchSoloStabilityCents,
		PeriodMinCycles: scoreaudition.PitchPeriodMinCycles, PeriodMinHarmonics: scoreaudition.PitchPeriodMinHarmonics, PeriodMinCorrelation: scoreaudition.PitchPeriodMinCorrelation,
		KickCents: args.opts.KickCents, Strict: args.strict,
	}
}

// emptyDeclared is the declarations of a document of a score that was not read.
func emptyDeclared(args proveArgs) proveDeclared {
	d := proveDeclared{Unpitched: nonNilStrings(args.unpitched), Unmeasured: nonNilStrings(args.unmeasured), RequireMeasured: args.requireMeasured}
	d.Declared.Timelines = []scoretheory.TimelineDecl{}
	d.Declared.Roles = []scoretheory.RoleDecl{}
	d.Declared.SceneKeys = []scoretheory.SceneKeyDecl{}
	return d
}

func nonNilStrings(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

func nonNilSlice[T any](list []T) []T {
	if list == nil {
		return []T{}
	}
	return list
}

// eventBeat is the beat of an event within its bar, from 1, to 0.01.
func eventBeat(report *scoretheory.Report, e scoretheory.Event) float64 {
	if report.Meter.BeatTicks <= 0 {
		return 0
	}
	return math.Round(100*(1+float64(e.Offset)/float64(report.Meter.BeatTicks))) / 100
}

func formatBeat(beat float64) string {
	return strconv.FormatFloat(beat, 'f', -1, 64)
}

// eventWitness describes one event and says what is wrong with it.
func eventWitness(report *scoretheory.Report, e scoretheory.Event, what string) proveWitness {
	step := e.Step
	w := proveWitness{Track: e.TrackID, Pattern: e.Pattern, Bar: e.Bar, Beat: eventBeat(report, e), Message: ""}
	tick := e.Tick
	w.Tick = &tick
	where := fmt.Sprintf("%s, bar %d beat %s", e.TrackID, e.Bar, formatBeat(w.Beat))
	if e.Step >= 0 {
		w.Step = &step
		where += fmt.Sprintf(", pattern %s step %d", e.Pattern, e.Step+1)
	}
	if !e.Drum && len(e.Pitches) > 0 {
		w.Note = scoretheory.NoteName(e.Pitches[0])
		where += ", " + w.Note
		if e.Chord {
			where += " chord"
		}
	} else if e.Lane != "" {
		w.Note = e.Lane
		where += ", " + e.Lane
	}
	w.Message = where + ": " + what
	return w
}

// findingWitness describes one finding.
func findingWitness(f scoretheory.Finding) proveWitness {
	w := proveWitness{Track: f.Where.Track, Pattern: f.Where.Pattern, Bar: f.Where.Bar, Note: f.Where.Note}
	if f.Where.Step != nil {
		step := *f.Where.Step
		w.Step = &step
	}
	where := f.Where.Track
	if f.Where.Bar > 0 {
		where += fmt.Sprintf(", bar %d", f.Where.Bar)
	}
	w.Message = where + ": " + f.Code + ": " + f.Message
	return w
}

func exactGuarantees(report *scoretheory.Report, args proveArgs) []proveGuarantee {
	explained := newGuarantee("rhythm.explained")
	order := newGuarantee("rhythm.order")
	rhythmReasons := newGuarantee("rhythm.reasons")
	melodyKey := newGuarantee("melody.key")
	melodyReasons := newGuarantee("melody.reasons")
	harmony := newGuarantee("harmony.rules")

	skip := func(g *proveGuarantee, reason string) {
		g.Skipped++
		g.SkippedByReason[reason]++
	}
	pitchedTested := 0
	for i, e := range report.Events {
		explained.Checked++
		if !e.Explained() {
			explained.Failed++
			what := "a note"
			if e.Drum {
				what = "a hit"
			}
			explained.add(eventWitness(report, e, what+" that is no written step of its pattern and has no stated origin"))
		}
		switch {
		case e.Step < 0:
			skip(&order, "no_written_step")
		default:
			if limit, ok := report.StepTicks(e.Pattern); ok {
				order.Checked++
				moved := e.Tick - e.Nominal
				if moved < 0 {
					moved = -moved
				}
				// A hit exactly at the midpoint keeps its order: only more than
				// half a step is past it.
				if moved*2 > int64(limit) {
					order.Failed++
					order.add(eventWitness(report, e, fmt.Sprintf("playback moves it %d ticks from its written time; a step is %d ticks long, so a move may be at most %s ticks", moved, limit, formatBeat(float64(limit)/2))))
				}
			} else {
				skip(&order, "step_length_unknown")
			}
		}
		reason, tested := report.EventReason(i)
		if !tested {
			why := report.UntestedReason(i)
			if e.Drum {
				skip(&rhythmReasons, why)
			} else {
				skip(&melodyKey, why)
				skip(&melodyReasons, why)
				skip(&harmony, why)
			}
			continue
		}
		if e.Drum {
			rhythmReasons.Checked++
			if reason == scoretheory.ReasonNone {
				rhythmReasons.Failed++
				rhythmReasons.add(eventWitness(report, e, "a hit with no stated reason"))
			}
			continue
		}
		pitchedTested++
		if reason == scoretheory.ReasonNone {
			melodyReasons.Failed++
			melodyReasons.add(eventWitness(report, e, "a note with no stated reason"))
		}
	}
	melodyReasons.Checked = pitchedTested
	melodyKey.Checked, harmony.Checked = pitchedTested, pitchedTested
	for _, f := range report.Findings {
		count := f.Occurrences()
		switch {
		case f.Code == "note_outside_key" || f.Code == "note_outside_mode":
			melodyKey.Failed += count
			melodyKey.add(findingWitness(f))
		case f.Code == "hit_outside_cell":
			// Each hit it names is a hit of reason none, already counted above.
		case scoretheory.IsRhythmCode(f.Code):
			if args.failing(f.Severity) {
				rhythmReasons.Failed += count
				rhythmReasons.add(findingWitness(f))
			}
		default:
			if args.failing(f.Severity) {
				harmony.Failed += count
				harmony.add(findingWitness(f))
			}
		}
	}
	out := []proveGuarantee{explained, order, rhythmReasons, melodyKey, melodyReasons, harmony}
	for i := range out {
		out[i].Proved = out[i].Failed == 0
	}
	return out
}

// notedFindings lists the findings that do not fail a guarantee, with their counts.
func notedFindings(report *scoretheory.Report, args proveArgs) []proveNoted {
	out := []proveNoted{}
	index := map[string]int{}
	for _, f := range report.Findings {
		if f.Code == "note_outside_key" || f.Code == "note_outside_mode" || args.failing(f.Severity) {
			continue
		}
		key := f.Code + "|" + f.Severity
		i, ok := index[key]
		if !ok {
			i = len(out)
			index[key] = i
			out = append(out, proveNoted{Code: f.Code, Severity: f.Severity})
		}
		out[i].Count += f.Occurrences()
	}
	return out
}

// ---- the measured guarantees ----

type measuredSpec struct {
	id      string
	skip    func(n scoreaudition.PitchNote) string // why the note is not judged for this guarantee, or ""
	passes  func(n scoreaudition.PitchNote) bool
	witness func(n scoreaudition.PitchNote, args proveArgs) string
	own     bool // the witness carries the note's own loudest partial
}

func measuredSpecs(args proveArgs) []measuredSpec {
	return []measuredSpec{
		{
			id:     "pitch.sounds_written",
			skip:   func(n scoreaudition.PitchNote) string { return n.Skip },
			passes: func(n scoreaudition.PitchNote) bool { return n.SoundsWritten },
			witness: func(n scoreaudition.PitchNote, a proveArgs) string {
				if n.NoSound {
					return "no sound in the note's window"
				}
				if n.HasWritten {
					return fmt.Sprintf("no peak within %s cents of %s (%s Hz) or of an octave of it; the nearest peak is %s cents from %s, %s under the loudest partial", trimFloat(a.opts.Cents), n.Name, trimFloat(n.WrittenHz), signed(n.OffsetCents), n.OffsetName, dbText(n.WrittenVsLoudestDB))
				}
				return fmt.Sprintf("no peak within 100 cents of %s (%s Hz) or its octaves; the loudest partial is %s", n.Name, trimFloat(n.WrittenHz), partialText(n.Loudest))
			},
		},
		{
			id:     "pitch.loudest_is_written",
			skip:   func(n scoreaudition.PitchNote) string { return n.SkipLoudest },
			passes: func(n scoreaudition.PitchNote) bool { return n.LoudestIsWritten },
			own:    true,
			witness: func(n scoreaudition.PitchNote, a proveArgs) string {
				if n.OwnLoudest != nil {
					return fmt.Sprintf("the loudest partial of its own series is %s; the loudest octave of the written note is %s under it (the limit is %s)", partialText(*n.OwnLoudest), dbText(n.WrittenVsOwnDB), dbText(a.opts.FundamentalFloorDB))
				}
				return fmt.Sprintf("no peak within %s cents of %s (%s Hz) or its octaves to compare; the loudest partial is %s", trimFloat(a.opts.Cents), n.Name, trimFloat(n.WrittenHz), partialText(n.Loudest))
			},
		},
		{
			id:     "pitch.harmonic_partials",
			skip:   func(n scoreaudition.PitchNote) string { return n.SkipHarmonic },
			passes: func(n scoreaudition.PitchNote) bool { return n.HarmonicPartials },
			witness: func(n scoreaudition.PitchNote, a proveArgs) string {
				if n.Stray == nil {
					return "a loud partial belongs to no harmonic series of a sounding or ringing note"
				}
				if n.Stray.Hz == n.Loudest.Hz {
					return fmt.Sprintf("the loudest partial is %s, and it belongs to no harmonic series of a sounding or ringing note", partialText(*n.Stray))
				}
				return fmt.Sprintf("a partial at %s is %s under the loudest and belongs to no harmonic series of a sounding or ringing note", partialText(*n.Stray), dbText(n.Stray.LevelDB))
			},
		},
	}
}

func trimFloat(x float64) string { return strconv.FormatFloat(x, 'f', -1, 64) }

func signed(x float64) string { return fmt.Sprintf("%+.1f", x) }

// dbText prints a level without a sign when it is under the reference: "3.0 dB".
func dbText(x float64) string {
	if x <= 0 {
		return fmt.Sprintf("%.1f dB", 0-x)
	}
	return fmt.Sprintf("+%.1f dB", x)
}

// partialText names a peak as the sentence does: "B6 -9.0 cents (3.756 times the note)".
func partialText(p scoreaudition.Partial) string {
	return fmt.Sprintf("%s %s cents (%.3f times the note)", p.Name, signed(p.Cents), p.Ratio)
}

// measuredItem is one note or hit as a track row reads it.
type measuredItem struct {
	skip    string
	pass    bool
	witness func() proveWitness
}

// fillRow builds a track's row for one measured guarantee and adds its counts
// to the guarantee. A track is not_measured for the guarantee when none of its
// notes was measured, or when its judged notes are fewer than a quarter of its judged and shared notes; it
// has no share when none was measured. A track with no measured note fails
// unless every skip was silent (a muted track, or a note the same guarantee
// already failed as without sound), or the track is named in --unmeasured. A
// track with fewer than a quarter judged passes only when named
// in --unmeasured; if its measured notes fail the share, it fails whatever is
// named.
func fillRow(g *proveGuarantee, track string, items []measuredItem, share float64, accept bool, lowestHz float64) proveTrackRow {
	row := proveTrackRow{Track: track, State: "measured", Witnesses: []proveWitness{}}
	skips := map[string]int{}
	for _, it := range items {
		if it.skip != "" {
			row.Skipped++
			g.Skipped++
			g.SkippedByReason[it.skip]++
			skips[it.skip]++
			continue
		}
		row.Measured++
		if it.pass {
			continue
		}
		row.Failed++
		if len(row.Witnesses) < proveWitnessesJSON {
			row.Witnesses = append(row.Witnesses, it.witness())
		}
	}
	row.SkippedByReason = skips
	row.Shared = skips[scoreaudition.PitchSkipShared]
	reasonText := func() string {
		reasons := make([]string, 0, len(skips))
		for reason, count := range skips {
			reasons = append(reasons, fmt.Sprintf("%d %s", count, reason))
		}
		sort.Strings(reasons)
		return strings.Join(reasons, ", ")
	}
	if row.Measured == 0 {
		row.State = "not_measured"
		quiet := skips[scoreaudition.PitchSkipSilent] + skips[scoreaudition.PitchSkipNoSound]
		row.Proved = quiet == row.Skipped || accept
		if !row.Proved {
			row.Witnesses = append(row.Witnesses, proveWitness{Track: track, Message: notMeasuredMessage(track, row.Skipped, g.noun, g.ID, reasonText(), lowestHz)})
		}
	} else {
		percent := math.Round(1000*float64(row.Measured-row.Failed)/float64(row.Measured)) / 10
		row.SharePercent = &percent
		row.Proved = percent >= share
		if 4*row.Measured < row.Measured+row.Shared {
			row.State = "not_measured"
			if row.Proved {
				row.Proved = accept
				if !accept {
					row.Witnesses = append(row.Witnesses, proveWitness{Track: track, Message: sharedMajorityMessage(track, row.Measured, row.Shared, g.noun, lowestHz)})
				}
			}
		}
	}
	g.Checked += row.Measured
	g.Failed += row.Failed
	return row
}

// A coverage failure never counts a skipped note as a measured failure.
// Name the first gap instead of suggesting a waiver the caller ruled out.
func (r *proveTrackRow) requireCoverage(first proveWitness) {
	r.Proved = false
	first.Track = r.Track
	first.Message = fmt.Sprintf("%s, bar %d beat %s: skipped %d of %d events under --require-measured (first reason: %s)", r.Track, first.Bar, formatBeat(first.Beat), r.Skipped, r.Measured+r.Skipped, first.SkipReason)
	if r.Failed == 0 {
		r.Witnesses = nil
	}
	r.Witnesses = append([]proveWitness{first}, r.Witnesses[:min(len(r.Witnesses), proveWitnessesJSON-1)]...)
}

// sharedMajorityMessage says that fewer than a quarter of a track's notes could be judged.
func sharedMajorityMessage(track string, measured, shared int, noun string, lowestHz float64) string {
	return fmt.Sprintf("%s: only %d of its %d %s could be judged, fewer than a quarter (%d shared); play one note of this track alone for at least %d cycles, or name the track in --unmeasured", track, measured, measured+shared, noun, shared, scoreaudition.PitchMinCycles)
}

// finishGuarantee adds the track rows to a guarantee and settles whether it holds.
func finishGuarantee(g *proveGuarantee, rows []proveTrackRow) {
	g.Tracks = append(g.Tracks, rows...)
	g.Proved = true
	for _, row := range rows {
		g.Proved = g.Proved && row.Proved
		if !row.Proved {
			for _, w := range row.Witnesses {
				g.add(w)
			}
		}
	}
}

func measuredGuarantees(report *scoretheory.Report, pitch *scoreaudition.PitchReport, args proveArgs) ([]proveGuarantee, []proveVoice, []proveKick) {
	specs := measuredSpecs(args)
	out := make([]proveGuarantee, 0, len(specs)+1)
	for _, s := range specs {
		out = append(out, newGuarantee(s.id))
	}
	out = append(out, newGuarantee("pitch.kick_in_key"))
	if pitch == nil {
		for i := range out {
			out[i].Proved = true
		}
		return out, []proveVoice{}, []proveKick{}
	}
	byTrack := map[string][]scoreaudition.PitchNote{}
	for _, n := range pitch.Notes {
		byTrack[n.Track] = append(byTrack[n.Track], n)
	}
	for si, spec := range specs {
		g := &out[si]
		var rows []proveTrackRow
		for _, track := range pitch.Tracks {
			var items []measuredItem
			ringing, short, periods := 0, 0, 0
			for _, n := range byTrack[track] {
				if n.ShortWindow && spec.skip(n) == "" {
					short++
					if n.Period != nil {
						periods++
					}
				}
				n := n
				items = append(items, measuredItem{skip: spec.skip(n), pass: spec.passes(n), witness: func() proveWitness {
					return measuredWitness(n, spec.witness(n, args), spec.own)
				}})
				if n.Skip == "" && n.SkipHarmonic == "" && n.ExplainedByRinging {
					ringing++
				}
			}
			row := fillRow(g, track, items, args.share, slices.Contains(args.unmeasured, track), lowestWritten(byTrack[track]))
			if row.Skipped > 0 && slices.Contains(args.requireMeasured, track) {
				for _, n := range byTrack[track] {
					if reason := spec.skip(n); reason != "" {
						tick := n.Tick
						row.requireCoverage(proveWitness{Bar: n.Bar, Beat: n.Beat, Tick: &tick, Note: n.Name, WrittenHz: n.WrittenHz, SkipReason: reason})
						break
					}
				}
			}
			row.ShortWindows, row.PeriodWindows = short, periods
			if spec.id == "pitch.harmonic_partials" {
				row.ExplainedByRinging = &ringing
			}
			rows = append(rows, row)
		}
		finishGuarantee(g, rows)
	}
	kicks := kickGuarantee(&out[len(specs)], report, pitch, args)
	return out, voiceSummary(pitch, byTrack), kicks
}

// kickVerdict is a kick hit read against the key in force when it sounds.
type kickVerdict struct {
	inScale bool
	degree  int // from 1; 0 when outside the scale
	key     string
	pass    bool
}

func judgeKick(report *scoretheory.Report, k scoreaudition.KickHit, args proveArgs) kickVerdict {
	v := kickVerdict{}
	name, tonic, steps, ok := report.KeyAt(k.Tick)
	v.key = name
	if ok {
		interval := ((k.Pitch-tonic)%12 + 12) % 12
		for i, step := range steps {
			if step == interval {
				v.inScale, v.degree = true, i+1
			}
		}
	}
	v.pass = v.inScale && math.Abs(k.Cents) <= args.opts.KickCents
	return v
}

func kickWitness(k scoreaudition.KickHit, v kickVerdict, args proveArgs) proveWitness {
	tick, hz, cents := k.Tick, k.Hz, k.Cents
	w := proveWitness{Track: k.Track, Bar: k.Bar, Beat: k.Beat, Tick: &tick, Hz: &hz, Name: k.Name, Cents: &cents, Degree: json.RawMessage("null")}
	why := fmt.Sprintf("%s is not a note of %s", noteLetter(k.Name), v.key)
	if v.inScale {
		w.Degree = json.RawMessage(strconv.Itoa(v.degree))
		why = fmt.Sprintf("it is %s cents from the note, more than the %s cents allowed", trimFloat(math.Abs(k.Cents)), trimFloat(args.opts.KickCents))
	}
	w.Message = fmt.Sprintf("%s, bar %d beat %s: the kick settles at %s Hz, %s %s cents; %s", k.Track, k.Bar, formatBeat(k.Beat), trimFloat(k.Hz), k.Name, signed(k.Cents), why)
	return w
}

// noteLetter is the pitch class of a note name such as "F#1": the name without its octave.
func noteLetter(name string) string { return strings.TrimRight(name, "-0123456789") }

// kickGuarantee fills pitch.kick_in_key and returns the per-track kick list.
func kickGuarantee(g *proveGuarantee, report *scoretheory.Report, pitch *scoreaudition.PitchReport, args proveArgs) []proveKick {
	byTrack := map[string][]scoreaudition.KickHit{}
	for _, k := range pitch.Kicks {
		byTrack[k.Track] = append(byTrack[k.Track], k)
	}
	var rows []proveTrackRow
	list := []proveKick{}
	for _, track := range pitch.KickTracks {
		var items []measuredItem
		var hz, cents []float64
		var firstTick int64
		haveFirst := false
		for _, k := range byTrack[track] {
			k := k
			v := judgeKick(report, k, args)
			items = append(items, measuredItem{skip: k.Skip, pass: v.pass, witness: func() proveWitness { return kickWitness(k, v, args) }})
			if k.Skip != "" {
				continue
			}
			hz = append(hz, k.Hz)
			cents = append(cents, k.Cents)
			if !haveFirst {
				haveFirst, firstTick = true, k.Tick
			}
		}
		row := fillRow(g, track, items, args.share, slices.Contains(args.unmeasured, track), 0)
		if row.Skipped > 0 && slices.Contains(args.requireMeasured, track) {
			for _, k := range byTrack[track] {
				if k.Skip != "" {
					tick := k.Tick
					row.requireCoverage(proveWitness{Bar: k.Bar, Beat: k.Beat, Tick: &tick, SkipReason: k.Skip})
					break
				}
			}
		}
		rows = append(rows, row)
		entry := proveKick{Track: track, Hits: len(byTrack[track]), Measured: row.Measured}
		if len(hz) > 0 {
			mid := medianFloat(hz)
			midi, offset := scoreaudition.NearestMidi(mid)
			name := scoreaudition.NoteLabel(midi)
			hzRounded := math.Round(mid*100) / 100
			entry.HzMedian, entry.Name, entry.CentsMedian = &hzRounded, &name, &offset
			// The degree is that of the median note in the key at the first measured hit.
			if _, tonic, steps, ok := report.KeyAt(firstTick); ok {
				interval := ((midi-tonic)%12 + 12) % 12
				for i, step := range steps {
					if step == interval {
						d := i + 1
						entry.Degree = &d
					}
				}
			}
		}
		list = append(list, entry)
	}
	finishGuarantee(g, rows)
	return list
}

// medianFloat is the median of values, which it sorts.
func medianFloat(values []float64) float64 {
	sort.Float64s(values)
	if len(values)%2 == 1 {
		return values[len(values)/2]
	}
	return (values[len(values)/2-1] + values[len(values)/2]) / 2
}

func measuredWitness(n scoreaudition.PitchNote, sentence string, own bool) proveWitness {
	tick := n.Tick
	w := proveWitness{Track: n.Track, Bar: n.Bar, Beat: n.Beat, Tick: &tick, Note: n.Name, WrittenHz: n.WrittenHz}
	if !n.NoSound {
		loudest := provePartial(n.Loudest)
		w.Loudest = &loudest
	}
	if n.HasWritten {
		offset, level := n.OffsetCents, n.WrittenVsLoudestDB
		w.OffsetCents, w.WrittenVsLoudestDB = &offset, &level
	}
	if n.Stray != nil {
		stray := provePartial(*n.Stray)
		w.Stray = &stray
	}
	if own && n.OwnLoudest != nil {
		ownLoudest, diff := provePartial(*n.OwnLoudest), n.WrittenVsOwnDB
		w.OwnLoudest, w.WrittenVsOwnDB = &ownLoudest, &diff
	}
	w.Message = fmt.Sprintf("%s, bar %d beat %s, written %s: %s", n.Track, n.Bar, formatBeat(n.Beat), n.Name, sentence)
	return w
}

func median(values []float64) *float64 {
	if len(values) == 0 {
		return nil
	}
	m := math.Round(medianFloat(values)*10) / 10
	if m == 0 {
		m = 0
	}
	return &m
}

func voiceSummary(pitch *scoreaudition.PitchReport, byTrack map[string][]scoreaudition.PitchNote) []proveVoice {
	out := []proveVoice{}
	for _, track := range pitch.Tracks {
		var cents, levels []float64
		ratios := map[float64]int{}
		measured := 0
		for _, n := range byTrack[track] {
			if n.Skip != "" {
				continue
			}
			measured++
			if n.HasWritten {
				cents = append(cents, n.OffsetCents)
				levels = append(levels, n.WrittenVsLoudestDB)
			}
			ratios[math.Round(n.Loudest.Ratio*100)/100]++
		}
		if measured == 0 {
			continue
		}
		best, bestCount := 0.0, 0
		for ratio, count := range ratios {
			if count > bestCount || count == bestCount && ratio < best {
				best, bestCount = ratio, count
			}
		}
		out = append(out, proveVoice{Track: track, Notes: measured, CentsMedian: median(cents), WrittenVsLoudestDBMedian: median(levels), LoudestRatio: best})
	}
	return out
}

// ---- text ----

func writeProveText(w io.Writer, d proveDocument) {
	width := 0
	for _, g := range d.Guarantees {
		width = max(width, len(g.ID))
	}
	failing := 0
	for _, g := range d.Guarantees {
		status := "proved    "
		if !g.Proved {
			status = "NOT PROVED"
			failing++
		}
		fmt.Fprintf(w, "%s  %-*s  %s\n", status, width, g.ID, proveSummaryText(g))
		if g.Proved {
			continue
		}
		for i, wit := range g.Witnesses {
			if i == proveWitnessesText {
				break
			}
			fmt.Fprintf(w, "            %s\n", wit.Message)
		}
	}
	if d.PitchDetail != nil {
		d.PitchDetail.writeText(w)
	}
	revision := d.Score.Revision
	if len(revision) > 8 {
		revision = revision[:8]
	}
	name := d.Score.Path
	if d.Proved {
		fmt.Fprintf(w, "proved: all %d guarantees hold (%s, revision %s)\n", len(d.Guarantees), name, revision)
		return
	}
	fmt.Fprintf(w, "not proved: %d of %d guarantees fail (%s, revision %s)\n", failing, len(d.Guarantees), name, revision)
}

func proveSummaryText(g proveGuarantee) string {
	skipped := ""
	if g.Skipped > 0 {
		reasons := make([]string, 0, len(g.SkippedByReason))
		for reason, count := range g.SkippedByReason {
			reasons = append(reasons, fmt.Sprintf("%d %s", count, reason))
		}
		sort.Strings(reasons)
		skipped = fmt.Sprintf(", %d skipped (%s)", g.Skipped, strings.Join(reasons, ", "))
	}
	if g.Kind == "exact" {
		if g.Proved {
			return fmt.Sprintf("%d %s%s", g.Checked, g.unit, skipped)
		}
		return fmt.Sprintf("%d of %d %s fail%s", g.Failed, g.Checked, g.unit, skipped)
	}
	short := 0
	for _, row := range g.Tracks {
		short += row.ShortWindows
	}
	if short > 0 {
		skipped = fmt.Sprintf(", %d measured in short windows", short) + skipped
	}
	if g.Checked == 0 && len(g.Tracks) == 0 {
		if g.noun == "kick hits" {
			return "no kick drum hit to measure"
		}
		return "no pitched track to measure"
	}
	if g.Proved {
		noun := "tracks"
		if len(g.Tracks) == 1 {
			noun = "track"
		}
		return fmt.Sprintf("%d %s in %d %s%s", g.Checked, g.noun, len(g.Tracks), noun, skipped)
	}
	var bad []string
	for _, row := range g.Tracks {
		if !row.Proved {
			if len(row.Witnesses) > 0 && row.Witnesses[0].SkipReason != "" {
				bad = append(bad, fmt.Sprintf("%s %d of %d %s measured, %d failed", row.Track, row.Measured, row.Measured+row.Skipped, g.noun, row.Failed))
				continue
			}
			if row.State == "not_measured" && row.Measured == 0 {
				bad = append(bad, fmt.Sprintf("%s none measured", row.Track))
				continue
			}
			if row.State == "not_measured" && row.Failed == 0 {
				bad = append(bad, fmt.Sprintf("%s %d of %d %s shared", row.Track, row.Shared, row.Measured+row.Skipped, g.noun))
				continue
			}
			bad = append(bad, fmt.Sprintf("%s %d of %d %s", row.Track, row.Failed, row.Measured, g.noun))
		}
	}
	verb := "fails"
	if len(bad) != 1 {
		verb = "fail"
	}
	return fmt.Sprintf("%d of %d tracks %s: %s%s", len(bad), len(g.Tracks), verb, strings.Join(bad, ", "), skipped)
}

// notMeasuredMessage says why a track has no measured note and what to do.
func notMeasuredMessage(track string, skipped int, noun, id, reasons string, lowestHz float64) string {
	if id == "pitch.kick_in_key" && strings.Contains(reasons, scoreaudition.PitchSkipUnsettled) {
		return fmt.Sprintf("%s: none of its %d %s could be measured (%s); shorten the kick's sweep, or name the track in --unmeasured", track, skipped, noun, reasons)
	}
	if strings.Contains(reasons, scoreaudition.PitchSkipShared) {
		return fmt.Sprintf("%s: none of its %d %s could be judged for this statement (%s); play one note of this track alone for at least %d cycles, or name the track in --unmeasured", track, skipped, noun, reasons, scoreaudition.PitchMinCycles)
	}
	why := fmt.Sprintf("%s: none of its %d %s could be measured (%s); ", track, skipped, noun, reasons)
	if lowestHz <= 0 {
		return why + "name the track in --unpitched if it is not meant to be heard as " + noun
	}
	ms := scoreaudition.PitchHoldMillis(lowestHz)
	return why + fmt.Sprintf("hold one note of this track for at least %d cycles (%d ms at its lowest note), or name the track in --unmeasured (in --unpitched if it is an effect)", scoreaudition.PitchMinCycles, ms)
}

// lowestWritten is the lowest written frequency among a track's notes, or 0.
func lowestWritten(notes []scoreaudition.PitchNote) float64 {
	lowest := 0.0
	for _, n := range notes {
		if n.WrittenHz > 0 && (lowest == 0 || n.WrittenHz < lowest) {
			lowest = n.WrittenHz
		}
	}
	return lowest
}

// unmeasuredRefusal refuses --unmeasured for a track that was measured: the
// flag waives the statements for which a track is not_measured, and must not
// hide a track that was measured and found failing. A drum track is accepted
// only when it has kick hits and none was measured. A track with neither a
// pitched note nor a kick hit has nothing to measure.
func unmeasuredRefusal(document proveDocument, pitch *scoreaudition.PitchReport, args proveArgs) (code, message string) {
	if pitch == nil {
		return "", ""
	}
	for _, track := range args.unmeasured {
		pitched, kick := slices.Contains(pitch.Tracks, track), slices.Contains(pitch.KickTracks, track)
		if !pitched && !kick {
			return "nothing_to_measure", fmt.Sprintf("--unmeasured: track %q has no pitched note and no kick hit to measure", track)
		}
		measured, total, notes := 0, 0, 0
		for _, g := range document.Guarantees {
			if g.Kind == "exact" || (g.ID == "pitch.kick_in_key") != (kick && !pitched) {
				continue
			}
			for _, row := range g.Tracks {
				if row.Track == track {
					if g.ID == "pitch.sounds_written" {
						notes = row.Measured
					}
					total++
					if row.State == "measured" {
						measured++
					}
				}
			}
		}
		if total > 0 && measured == total {
			if kick && !pitched {
				return "measured_track", fmt.Sprintf("--unmeasured: track %q has measured kick hits; the flag is for a track none of whose hits can be measured, so it cannot hide a track that failed", track)
			}
			return "measured_track", fmt.Sprintf("--unmeasured: track %q has %d measured notes and is measured for all three note guarantees; the flag is for a track the gate cannot measure, so it cannot hide a track that failed", track, notes)
		}
	}
	return "", ""
}
