package main

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/internal/wavmeter"
)

const clipUsage = "usage: cicada clip normalize <score.cicada> <clip> (--true-peak <dBTP> | --lufs <LUFS>) [--write] [--json]"

// clipNormalizeSchema names the format of cicada clip normalize --json.
const clipNormalizeSchema = "cicada.clipnormalize.v1"

// clipNormalizeMinSeconds is the shortest region an integrated loudness
// reading needs: one 400 ms block.
const clipNormalizeMinSeconds = 0.4

// clipNormalizeDocument is what cicada clip normalize --json prints: one
// document for a success and for every failure.
type clipNormalizeDocument struct {
	Schema         string              `json:"schema"`
	OK             bool                `json:"ok"`
	Written        bool                `json:"written"`
	Unchanged      bool                `json:"unchanged,omitempty"` // the clip's gain already equals the target
	Score          string              `json:"score,omitempty"`
	Clip           string              `json:"clip,omitempty"`
	Mode           string              `json:"mode,omitempty"`
	Target         *float64            `json:"target,omitempty"`
	Measured       *float64            `json:"measured,omitempty"`
	GainDB         *float64            `json:"gain_db,omitempty"`
	Revision       string              `json:"revision,omitempty"`
	RevisionBefore string              `json:"revision_before,omitempty"`
	Diff           string              `json:"diff,omitempty"`
	Error          *clipNormalizeError `json:"error,omitempty"`
}

type clipNormalizeError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Reason  string `json:"reason,omitempty"`
	Field   string `json:"field,omitempty"`
}

type clipNormalizeOptions struct {
	score, clip, mode string
	target            float64
	write, asJSON     bool
}

// clipCommand runs the clip subcommands. It returns 0 on success, 1 when the
// measurement or the edit is refused, and 2 for a usage error.
func clipCommand(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "preview" {
		return clipPreviewCommand(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "transients" {
		return clipTransientsCommand(args[1:], stdout, stderr)
	}
	asJSON := hasJSONFlag(args)
	usage := func(message string) int {
		if asJSON {
			_ = writeAgentJSON(stdout, clipNormalizeDocument{Schema: clipNormalizeSchema, Error: &clipNormalizeError{Code: "usage", Message: message}})
		} else {
			fmt.Fprintln(stderr, message)
			fmt.Fprintln(stderr, clipUsage)
		}
		return 2
	}
	if len(args) == 0 || args[0] != "normalize" {
		return usage("clip needs a subcommand: normalize, transients or preview")
	}
	opts, err := parseClipNormalizeArgs(args[1:])
	if err != nil {
		return usage(err.Error())
	}
	doc, code := runClipNormalize(opts)
	if opts.asJSON {
		if err := writeAgentJSON(stdout, doc); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return code
	}
	if doc.Error != nil {
		fmt.Fprintln(stderr, doc.Error.Message)
		return code
	}
	if doc.Unchanged {
		fmt.Fprintf(stdout, "clip %s is already at gain %g dB (measured %g, target %g %s); nothing changed\n", doc.Clip, *doc.GainDB, *doc.Measured, *doc.Target, clipModeUnit(doc.Mode))
		return 0
	}
	fmt.Fprint(stdout, doc.Diff)
	verb := "would set"
	if doc.Written {
		verb = "set"
	}
	fmt.Fprintf(stdout, "%s clip %s gain to %g dB (measured %g, target %g %s)\n", verb, doc.Clip, *doc.GainDB, *doc.Measured, *doc.Target, clipModeUnit(doc.Mode))
	if !doc.Written {
		fmt.Fprintln(stdout, "preview only: add --write to change the score")
	}
	return 0
}

func clipModeUnit(mode string) string {
	if mode == "lufs" {
		return "LUFS"
	}
	return "dBTP"
}

func parseClipNormalizeArgs(args []string) (clipNormalizeOptions, error) {
	opts := clipNormalizeOptions{}
	var positional []string
	haveTarget := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "--") {
			positional = append(positional, arg)
			continue
		}
		name, value, hasValue := strings.Cut(arg, "=")
		switch name {
		case "--write":
			opts.write = true
		case "--json":
			opts.asJSON = true
		case "--true-peak", "--lufs":
			if !hasValue {
				if i+1 >= len(args) {
					return opts, fmt.Errorf("%s needs a level", name)
				}
				i++
				value = args[i]
			}
			level, err := strconv.ParseFloat(value, 64)
			if err != nil || math.IsNaN(level) || math.IsInf(level, 0) {
				return opts, fmt.Errorf("%s needs a number, got %q", name, value)
			}
			if haveTarget {
				return opts, errors.New("give one of --true-peak and --lufs, not both")
			}
			haveTarget, opts.target = true, level
			opts.mode = "truepeak"
			if name == "--lufs" {
				opts.mode = "lufs"
			}
		default:
			return opts, fmt.Errorf("unknown clip normalize flag %q", name)
		}
	}
	if len(positional) != 2 {
		return opts, errors.New("clip normalize needs a score and a clip name")
	}
	if !haveTarget {
		return opts, errors.New("give a target: --true-peak <dBTP> or --lufs <LUFS>")
	}
	opts.score, opts.clip = positional[0], positional[1]
	return opts, nil
}

// runClipNormalize measures the clip's region in its source file and applies
// the normalizeclip intent with the result. The command measures; the intent
// only writes.
func runClipNormalize(opts clipNormalizeOptions) (clipNormalizeDocument, int) {
	target := opts.target
	doc := clipNormalizeDocument{Schema: clipNormalizeSchema, Score: jsonPath(opts.score), Clip: opts.clip, Mode: opts.mode, Target: &target}
	refuse := func(code string, err error) (clipNormalizeDocument, int) {
		doc.OK = false
		doc.Error = &clipNormalizeError{Code: code, Message: err.Error()}
		return doc, 1
	}
	before, err := os.ReadFile(opts.score)
	if err != nil {
		return refuse("read", fmt.Errorf("cannot read the score: %w", err))
	}
	inspection, err := inspectScore(opts.score)
	if err != nil || inspection.score == nil {
		if err == nil {
			err = errors.New("the score does not parse")
		}
		return refuse("invalid_score", fmt.Errorf("the score must check before a clip can be normalized: %w", err))
	}
	for _, d := range inspection.diagnostics {
		if d.Severity == "error" {
			return refuse("invalid_score", fmt.Errorf("the score has an error, so no clip is measured: %s %s", d.Code, d.Message))
		}
	}
	score := inspection.score
	clipFound := false
	var start, end int64
	var assetPath, assetRoot string
	for _, clip := range score.Clips {
		if clip.Name != opts.clip {
			continue
		}
		clipFound, start, end = true, clip.StartFrame, clip.EndFrame
		for _, asset := range score.Assets {
			if asset.Name == clip.Asset {
				assetPath, assetRoot = asset.Path, asset.Root
			}
		}
		if assetPath == "" {
			return refuse("unknown_asset", fmt.Errorf("clip %s uses asset %s, which the score does not declare", opts.clip, clip.Asset))
		}
	}
	if !clipFound {
		return refuse("unknown_clip", fmt.Errorf("the score has no clip %q", opts.clip))
	}
	if assetRoot == "" {
		assetRoot = inspection.root(opts.score)
	}
	file := filepath.Join(assetRoot, filepath.FromSlash(assetPath))
	report, err := wavmeter.MeasureRegion(file, start, end)
	if err != nil {
		var me *wavmeter.Error
		code := "measure_failed"
		if errors.As(err, &me) {
			code = me.Code
		}
		return refuse(code, fmt.Errorf("cannot measure %s frames %d to %d: %w", assetPath, start, end, err))
	}
	if opts.mode == "lufs" && float64(end-start) < clipNormalizeMinSeconds*float64(report.SampleRate) {
		return refuse("region_too_short", fmt.Errorf("clip %s is %d frames (%.0f ms) at %d Hz; a loudness reading needs at least 400 ms. Use --true-peak, or a longer region", opts.clip, end-start, 1000*float64(end-start)/float64(report.SampleRate), report.SampleRate))
	}
	measured := report.TruePeakDBTP
	if opts.mode == "lufs" {
		measured = report.IntegratedLUFS
	}
	if measured == nil {
		return refuse("silent_region", fmt.Errorf("clip %s has no %s reading: its region is silent", opts.clip, clipModeUnit(opts.mode)))
	}
	level := *measured
	doc.Measured = &level
	gain := math.Round(float64(opts.target-level)*100) / 100
	if gain == 0 {
		gain = 0
	}
	doc.GainDB = &gain
	intent := &edits.NormalizeClip{Entity: edits.EntityID("clip:" + opts.clip), Mode: opts.mode, Target: &target, Measured: &level}
	// Only a write fills the preconditions (which reads the generation);
	// a preview takes none and tolerates a corrupt publication record.
	env := edits.Envelope{Version: edits.EnvelopeVersion, Revision: edits.Revision(before), Intents: []edits.Intent{intent}}
	if opts.write {
		pre, perr := fillWritePreconditions(opts.score, before)
		if perr != nil {
			return refuse("read", perr)
		}
		env.RequestID, env.SourceRevision, env.Generation = pre.RequestID, pre.SourceRevision, pre.Generation
	}
	result, err := runApplyEnvelope(opts.score, env, opts.write, "", "", nil)
	applied := applyResultDocument(result, err)
	doc.Written, doc.Diff, doc.Unchanged = result.written, result.diff, err == nil && result.unchanged
	doc.RevisionBefore, doc.Revision = result.revisionBefore, result.revisionBefore
	if result.written && result.revisionAfter != "" {
		doc.Revision = result.revisionAfter // the revision the file has now
	}
	if err != nil {
		failure := &clipNormalizeError{Code: "intent_refused", Message: err.Error()}
		if applied.Error != nil {
			failure.Code, failure.Message, failure.Reason, failure.Field = applied.Error.Code, applied.Error.Message, applied.Error.Reason, applied.Error.Field
		}
		doc.Error = failure
		return doc, 1
	}
	doc.OK = true
	return doc, 0
}
