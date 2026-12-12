package main

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/delivery"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/render"
)

// CIC-25: each supplied delivery option resolves independently. An explicit
// tolerance, loudness target, ceiling or normalize=false wins over the score
// export, the built-in preset and the defaults; an option that was not
// supplied takes the preset's (or the default), whatever the others were.
func TestCIC25PresetOverridesResolveIndependently(t *testing.T) {
	for _, name := range delivery.PresetNames() {
		preset := delivery.Presets[name]
		t.Run(name+" explicit overrides", func(t *testing.T) {
			var warning bytes.Buffer
			_, opts, target, err := parseRenderArgs([]string{
				"-o", "out.wav", "--export", name,
				"--loudness", "-20", "--loudness-tolerance", "1.5", "--true-peak-max", "-3",
				"--rate", "48000", "--bits", "24",
			}, 24, &warning)
			if err != nil || target == nil {
				t.Fatalf("parse: err %v target %v warning %q", err, target, warning.String())
			}
			if err := applyExportTarget(&project.Project{}, &opts, target); err != nil {
				t.Fatal(err)
			}
			if !target.Loudness || target.LoudnessTarget != -20 {
				t.Errorf("loudness target = %v (loudness %v), want explicit -20", target.LoudnessTarget, target.Loudness)
			}
			if target.Tolerance != 1.5 {
				t.Errorf("tolerance = %v, want explicit 1.5", target.Tolerance)
			}
			if target.TruePeakMaxDBTP != -3 {
				t.Errorf("true peak = %v, want explicit -3", target.TruePeakMaxDBTP)
			}
			if opts.SampleRate != 48000 || opts.Bits != 24 {
				t.Errorf("rate/bits = %d/%d, want explicit 48000/24 (preset %v/%v)", opts.SampleRate, opts.Bits, preset.Rate, preset.Bits)
			}
		})
		t.Run(name+" preset fills the rest", func(t *testing.T) {
			var warning bytes.Buffer
			_, opts, target, err := parseRenderArgs([]string{"-o", "out.wav", "--export", name}, 24, &warning)
			if err != nil || target == nil {
				t.Fatalf("parse: err %v target %v", err, target)
			}
			if err := applyExportTarget(&project.Project{}, &opts, target); err != nil {
				t.Fatal(err)
			}
			wantTol := 0.5
			if preset.LoudnessLUFS != nil {
				wantTol = preset.ToleranceLU
				if !target.Loudness || target.LoudnessTarget != *preset.LoudnessLUFS {
					t.Errorf("loudness = %v/%v, want preset %v", target.LoudnessTarget, target.Loudness, *preset.LoudnessLUFS)
				}
			}
			if target.Tolerance != wantTol {
				t.Errorf("tolerance = %v, want %v", target.Tolerance, wantTol)
			}
			if target.TruePeakMaxDBTP != preset.TruePeakDBTP {
				t.Errorf("true peak = %v, want preset %v", target.TruePeakMaxDBTP, preset.TruePeakDBTP)
			}
			if preset.Rate != nil && opts.SampleRate != *preset.Rate {
				t.Errorf("rate = %d, want preset %d", opts.SampleRate, *preset.Rate)
			}
			if preset.Bits != nil && opts.Bits != *preset.Bits {
				t.Errorf("bits = %d, want preset %d", opts.Bits, *preset.Bits)
			}
		})
	}
}

// The reported case: an export-only target must not pin the tolerance at the
// flag default, and must not let that default block the preset's tolerance.
func TestCIC25ExportOnlyTolerance(t *testing.T) {
	parse := func(args ...string) (*renderTargetOptions, render.Options) {
		t.Helper()
		var warning bytes.Buffer
		_, opts, target, err := parseRenderArgs(append([]string{"-o", "out.wav"}, args...), 24, &warning)
		if err != nil || target == nil {
			t.Fatalf("%v: err %v target %v", args, err, target)
		}
		if target.ExportName != "" {
			if err := applyExportTarget(&project.Project{}, &opts, target); err != nil {
				t.Fatal(err)
			}
		}
		return target, opts
	}
	// ATSC with explicit 1.5 LU tolerance.
	if target, _ := parse("--export", "atsc-a85", "--loudness-tolerance", "1.5"); target.Tolerance != 1.5 {
		t.Errorf("atsc-a85 + tolerance 1.5: got %v, want 1.5", target.Tolerance)
	}
	// ATSC's own 2 LU when nothing was supplied.
	if target, _ := parse("--export", "atsc-a85"); target.Tolerance != 2 {
		t.Errorf("atsc-a85 alone: got %v, want preset 2", target.Tolerance)
	}
	// Explicit zero is preserved, not replaced by the preset or the default.
	if target, _ := parse("--export", "atsc-a85", "--loudness-tolerance", "0"); target.Tolerance != 0 {
		t.Errorf("atsc-a85 + tolerance 0: got %v, want explicit 0", target.Tolerance)
	}
	// Explicit loudness with a preset export: preset tolerance still applies.
	if target, _ := parse("--export", "atsc-a85", "--loudness", "-24"); target.Tolerance != 2 {
		t.Errorf("atsc-a85 + loudness -24: got %v, want preset 2", target.Tolerance)
	}
	// Explicit loudness alone keeps the 0.5 default.
	if target, _ := parse("--loudness", "-14"); target.Tolerance != 0.5 {
		t.Errorf("loudness -14 alone: got %v, want default 0.5", target.Tolerance)
	}
	// An invalid tolerance is refused even when no --loudness was supplied.
	var warning bytes.Buffer
	if _, _, _, err := parseRenderArgs([]string{"-o", "out.wav", "--export", "streaming", "--loudness-tolerance", "-1"}, 24, &warning); err == nil {
		t.Error("negative tolerance with --export was accepted")
	}
}

// Explicit normalize=false wins over a score export that normalizes, so the
// loudness+normalize refusal does not fire and the render is not normalized.
func TestCIC25ExplicitNormalizeFalseWinsOverScoreExport(t *testing.T) {
	on := true
	loud := -14.0
	proj := &project.Project{Exports: []project.Export{{
		ID:        "normx",
		Normalize: &on,
		Loudness:  &project.Value{Unit: "lufs", Number: &loud},
	}}}
	var warning bytes.Buffer
	_, opts, target, err := parseRenderArgs([]string{"-o", "out.wav", "--export", "normx", "--normalize=false"}, 24, &warning)
	if err != nil || target == nil {
		t.Fatalf("parse: %v %v", err, target)
	}
	if err := applyExportTarget(proj, &opts, target); err != nil {
		t.Fatalf("explicit normalize=false refused: %v", err)
	}
	if opts.Normalize {
		t.Error("export normalize=on overrode explicit --normalize=false")
	}
	// Without the explicit flag the same export is refused (loudness+normalize).
	_, opts2, target2, err := parseRenderArgs([]string{"-o", "out.wav", "--export", "normx"}, 24, &warning)
	if err != nil {
		t.Fatal(err)
	}
	if err := applyExportTarget(proj, &opts2, target2); err == nil || !strings.Contains(err.Error(), "cannot combine") {
		t.Errorf("without explicit false, want loudness+normalize refusal, got %v", err)
	}
}

// Measure: the preset tolerance applies independently of --lufs, and the
// effective tolerance is reported on the loudness check. A -23 LUFS tone is
// 1 LU from the ATSC -24 target: inside the preset's 2 LU, outside 0.5 LU.
func TestCIC25MeasurePresetToleranceIndependentOfLufs(t *testing.T) {
	path := measureTestWAV(t, "tone.wav", 48000, 2, 5, math.Pow(10, -23.0/20), 0)
	check := func(args ...string) (int, map[string]any) {
		t.Helper()
		code, doc, _ := runMeasure(t, args...)
		raw, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		var parsed struct {
			Files []struct {
				Checks []map[string]any `json:"checks"`
			} `json:"files"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.Files) != 1 || len(parsed.Files[0].Checks) == 0 {
			t.Fatalf("doc %+v err %v", parsed, err)
		}
		return code, parsed.Files[0].Checks[0]
	}
	code, c := check("--json", "--preset", "atsc-a85", "--lufs", "-24", path)
	if code != 0 || c["pass"] != true {
		t.Errorf("atsc-a85 with explicit --lufs -24: code %d check %v, want pass within preset 2 LU", code, c)
	}
	if c["tolerance"] != 2.0 {
		t.Errorf("effective tolerance = %v, want 2 reported on the check", c["tolerance"])
	}
	// An explicit tolerance wins over the preset's.
	code, c = check("--json", "--preset", "atsc-a85", "--lufs", "-24", "--lufs-tolerance", "0.5", path)
	if code != 1 || c["pass"] != false || c["tolerance"] != 0.5 {
		t.Errorf("explicit tolerance 0.5: code %d check %v, want fail at 0.5", code, c)
	}
	// Explicit zero tolerance is preserved and reported.
	// The tone measures -22.99 LUFS, a hair off -23: only an explicit 0
	// tolerance (not the preset's 2 or the 0.5 default) fails it.
	code, c = check("--json", "--preset", "atsc-a85", "--lufs", "-23", "--lufs-tolerance", "0", path)
	if code != 1 || c["tolerance"] != 0.0 || c["pass"] != false {
		t.Errorf("explicit tolerance 0: code %d check %v, want fail reported at tolerance 0", code, c)
	}
	// cd has no loudness tolerance of its own: an explicit --lufs keeps 0.5.
	code, c = check("--json", "--preset", "cd", "--lufs", "-23", path)
	if code != 1 || c["tolerance"] != 0.5 {
		t.Errorf("cd preset + explicit --lufs: code %d check %v, want tolerance 0.5 reported (cd format checks fail the file)", code, c)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	_ = filepath.Separator
}
