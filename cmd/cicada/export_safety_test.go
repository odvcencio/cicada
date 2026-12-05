package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/render"
)

// exportSafetyHotScore is a three-track mix at +6 dB with no master chain: its
// first pass peaks at +0.64 dBTP and the safety limiter acts on it. Before the
// export-safety work a loudness search on it ended at +0.24 dBTP and still
// wrote the file.
const exportSafetyHotScore = `cicada 2
title "Hot master stress"
tempo 120
key c minor
seed 7
instrument lead {
  octave = 5
  voice mono {
    let envelope = env(gate, 400ms)
    out = saw(pitch) * envelope * velocity
  }
}
track a lead {
  level = 6dB
  pan = -0.2
}
track b lead {
  octave = 6
  level = 6dB
  pan = 0.2
}
track drums drums {
  level = 6dB
}
pattern hi {
  c5 eb5 g5 bb5 c6 bb5 g5 eb5 | c5 eb5 g5 bb5 c6 bb5 g5 eb5
}
pattern hi2 {
  g5 . bb5 . c6 . eb6 . | g5 . bb5 . c6 . eb6 .
}
pattern beat drums {
  bd: X... X... X... X...
  sd: .... X... .... X...
  ch: xxxx xxxx xxxx xxxx
}
scene s {
  a = hi
  b = hi2
  drums = beat
}
song {
  s*4
}
`

// exportSafetyQuietPath is the punchy no-limiter fixture: a plain render
// peaks near -6 dBTP.
const exportSafetyQuietPath = "testdata/export-loudness/punchy-nolimiter.cicada"

// The hashes below are the output of the renderer before export-safety, taken
// from a binary built from the unchanged tree: a loudness search that
// converged, with every pass's pre-limiter peak under the safety ceiling, must
// keep its bytes.
const (
	// examples/pro-mix.cicada, render --loudness -14.
	exportSafetyProMixSHA256 = "3de98032843ea941570e1574871041124081f0092e13c5a8913cc504ed4fd1e5"
	// punchy-nolimiter.cicada, render --loudness -14 --bars 4 --tail 3s.
	exportSafetyPunchySHA256 = "d91511b7715bace843cc2ad94bf967c1b6432d682c55887d993c3e971b1ad148"
)

func writeSafetyScore(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hot.cicada")
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// safetyArgs parses render flags as the command does.
func safetyArgs(t *testing.T, args ...string) (string, render.Options, *renderTargetOptions) {
	t.Helper()
	output, opts, target, err := parseRenderArgs(args, 24, io.Discard)
	if err != nil {
		t.Fatalf("parse %v: %v", args, err)
	}
	return output, opts, target
}

func fileSHA256(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// measureSafetyFile reads a rendered file's levels as render --json does.
func measureSafetyFile(t *testing.T, path string, rate, bits int) render.VerifyReport {
	t.Helper()
	m, err := render.MeasureRenderedWAV(path, rate, bits)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestExportSafetyConvergingLoudnessRendersKeepTheirBytes(t *testing.T) {
	for _, tc := range []struct {
		name, score, want string
		args              []string
	}{
		{"pro-mix", filepath.Join("..", "..", "examples", "pro-mix.cicada"), exportSafetyProMixSHA256, []string{"--loudness", "-14"}},
		{"no-limiter fixture", exportSafetyQuietPath, exportSafetyPunchySHA256, []string{"--loudness", "-14", "--bars", "4", "--tail", "3s"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "mix.wav")
			_, opts, target := safetyArgs(t, append([]string{"-o", out}, tc.args...)...)
			inspection, err := inspectScore(tc.score)
			if err != nil {
				t.Fatal(err)
			}
			opts.AssetDir, opts.AssetRoot = inspection.root(tc.score), inspection.root(tc.score)
			if err := renderFile(inspection.score, out, opts, target); err != nil {
				t.Fatal(err)
			}
			if got := fileSHA256(t, out); got != tc.want {
				t.Fatalf("converging loudness render changed: sha256 %s, pinned %s", got, tc.want)
			}
		})
	}
}

func TestExportSafetyLoudnessSearchOnAHotMixMeetsBothTargetsOrWritesNothing(t *testing.T) {
	score := writeSafetyScore(t, exportSafetyHotScore)
	out := filepath.Join(t.TempDir(), "mix.wav")
	_, opts, target := safetyArgs(t, "-o", out, "--loudness", "-14", "--true-peak-max", "-1", "--bars", "4", "--tail", "1s")
	inspection, err := inspectScore(score)
	if err != nil {
		t.Fatal(err)
	}
	report, err := renderLoudnessFileReport(inspection.score, out, opts, *target, nil)
	if err != nil {
		if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
			t.Fatalf("the search failed (%v) and left a file at the output path: %v", err, statErr)
		}
		t.Fatalf("the hot mix should now reach both targets: %v", err)
	}
	if report.Passes > 4 {
		t.Fatalf("passes %d, want 4 or fewer", report.Passes)
	}
	m := measureSafetyFile(t, out, 48000, 24)
	if m.TruePeakDBTP > -1 || math.Abs(m.IntegratedLUFS+14) > 0.5 {
		t.Fatalf("measured %.2f LUFS and %.2f dBTP, want -14 +-0.5 LUFS and at most -1 dBTP", m.IntegratedLUFS, m.TruePeakDBTP)
	}
}

// ignoreGain makes every pass render at unity gain, so no gain cut lowers the
// true peak: the search cannot meet its ceiling.
func ignoreGain(t *testing.T) {
	t.Helper()
	previous := loudnessRenderPass
	loudnessRenderPass = func(score *notation.Score, opts render.Options, w io.Writer) (render.Report, error) {
		opts.MasterGainDB = 0
		return previous(score, opts, w)
	}
	t.Cleanup(func() { loudnessRenderPass = previous })
}

func TestExportSafetyAnOverCeilingSearchLeavesNoFile(t *testing.T) {
	ignoreGain(t)
	score := writeSafetyScore(t, exportSafetyHotScore)
	dir := t.TempDir()
	out := filepath.Join(dir, "mix.wav")
	_, opts, target := safetyArgs(t, "-o", out, "--loudness", "-14", "--true-peak-max", "-1", "--bars", "4", "--tail", "1s")
	var stdout, stderr bytes.Buffer
	code := renderJSONCommand("render", score, out, opts, target, &stdout, &stderr)
	if code == 0 {
		t.Fatalf("a search that cannot meet its ceiling succeeded: %s", stdout.String())
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("an over-ceiling file was left at the output path: %v", err)
	}
	var result struct {
		OK      bool              `json:"ok"`
		Outputs []json.RawMessage `json:"outputs"`
		Error   *renderErrorJSON  `json:"error"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.OK || result.Error == nil || result.Error.Code != "true_peak_over_ceiling" || !strings.Contains(result.Error.Message, "no file was written") || len(result.Outputs) != 0 {
		t.Fatalf("json: %+v\n%s", result, stdout.String())
	}
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		t.Errorf("left behind: %s", entry.Name())
	}
}

func TestExportSafetyTruePeakMaxAloneIsEnforced(t *testing.T) {
	score := writeSafetyScore(t, exportSafetyHotScore)
	out := filepath.Join(t.TempDir(), "mix.wav")
	_, opts, target := safetyArgs(t, "-o", out, "--true-peak-max", "-1", "--bars", "4", "--tail", "1s")
	if target == nil || !target.TruePeakOnly || target.Loudness {
		t.Fatalf("--true-peak-max alone built target %+v", target)
	}
	var stdout, stderr bytes.Buffer
	if code := renderJSONCommand("render", score, out, opts, target, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s %s", code, stdout.String(), stderr.String())
	}
	var result struct {
		TruePeak *struct {
			Max      float64  `json:"max_dbtp"`
			Measured *float64 `json:"measured_dbtp"`
			Gain     float64  `json:"applied_gain_db"`
			Passes   int      `json:"passes"`
			Met      bool     `json:"met"`
		} `json:"true_peak"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	tp := result.TruePeak
	if tp == nil || !tp.Met || tp.Max != -1 || tp.Measured == nil || *tp.Measured > -1 || tp.Gain >= 0 || tp.Passes < 2 || tp.Passes > 4 {
		t.Fatalf("true_peak: %+v\n%s", tp, stdout.String())
	}
	if m := measureSafetyFile(t, out, 48000, 24); m.TruePeakDBTP > -1 {
		t.Fatalf("file true peak %.3f dBTP is above -1", m.TruePeakDBTP)
	}
}

func TestExportSafetyQuietMixWithTruePeakMaxEqualsAPlainRender(t *testing.T) {
	dir := t.TempDir()
	plain, capped := filepath.Join(dir, "plain.wav"), filepath.Join(dir, "capped.wav")
	for _, run := range []struct {
		out  string
		args []string
	}{
		{plain, nil},
		{capped, []string{"--true-peak-max", "-1"}},
	} {
		_, opts, target := safetyArgs(t, append([]string{"-o", run.out, "--bars", "4", "--tail", "3s"}, run.args...)...)
		inspection, err := inspectScore(exportSafetyQuietPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := renderFile(inspection.score, run.out, opts, target); err != nil {
			t.Fatal(err)
		}
	}
	if fileSHA256(t, plain) != fileSHA256(t, capped) {
		t.Fatal("--true-peak-max -1 on a mix already under the ceiling changed the bytes of a plain render")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Fatalf("temporary files left behind: %v", entries)
	}
}

func TestExportSafetyTruePeakOnlyFailureLeavesNoFile(t *testing.T) {
	ignoreGain(t)
	score := writeSafetyScore(t, exportSafetyHotScore)
	dir := t.TempDir()
	out := filepath.Join(dir, "mix.wav")
	_, opts, target := safetyArgs(t, "-o", out, "--true-peak-max", "-1", "--bars", "4", "--tail", "1s")
	var stdout, stderr bytes.Buffer
	if code := renderJSONCommand("render", score, out, opts, target, &stdout, &stderr); code == 0 {
		t.Fatalf("a ceiling that no gain reaches succeeded: %s", stdout.String())
	}
	var result struct {
		TruePeak *struct {
			Passes int  `json:"passes"`
			Met    bool `json:"met"`
		} `json:"true_peak"`
		Error *renderErrorJSON `json:"error"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Error == nil || result.Error.Code != "true_peak_over_ceiling" || result.TruePeak == nil || result.TruePeak.Met || result.TruePeak.Passes != truePeakPassLimit {
		t.Fatalf("json: %s", stdout.String())
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("left behind: %v", entries)
	}
}

// The project checker still refuses an export block with only true_peak
// (project/validate.go), so the block is built by hand here.
func TestExportSafetyExportBlockWithTruePeakAloneIsEnforced(t *testing.T) {
	score := writeSafetyScore(t, exportSafetyHotScore)
	out := filepath.Join(t.TempDir(), "mix.wav")
	_, opts, target := safetyArgs(t, "-o", out, "--export", "safe", "--bars", "4", "--tail", "1s")
	ceiling := -1.0
	p := &project.Project{Exports: []project.Export{{ID: "safe", TruePeak: &project.Value{Unit: "dbtp", Number: &ceiling}}}}
	if err := applyExportTarget(p, &opts, target); err != nil {
		t.Fatalf("an export block with only true_peak is refused: %v", err)
	}
	if !target.TruePeakOnly || target.Loudness || target.TruePeakMaxDBTP != -1 {
		t.Fatalf("target %+v", target)
	}
	inspection, err := inspectScore(score)
	if err != nil {
		t.Fatal(err)
	}
	if err := renderFile(inspection.score, out, opts, target); err != nil {
		t.Fatal(err)
	}
	if m := measureSafetyFile(t, out, 48000, 24); m.TruePeakDBTP > -1 {
		t.Fatalf("file true peak %.3f dBTP is above the export's -1", m.TruePeakDBTP)
	}
}

func TestExportSafetyPlainRenderReportsLevelsAndWarnings(t *testing.T) {
	type renderResult struct {
		OK     bool `json:"ok"`
		Levels *struct {
			TruePeak       *float64 `json:"true_peak_dbtp"`
			Integrated     *float64 `json:"integrated_lufs"`
			Range          *float64 `json:"loudness_range_lu"`
			PreLimiterOver int64    `json:"pre_limiter_overs"`
		} `json:"levels"`
		Warnings []renderWarningJSON `json:"warnings"`
	}
	run := func(score string) renderResult {
		out := filepath.Join(t.TempDir(), "mix.wav")
		_, opts, target := safetyArgs(t, "-o", out, "--bars", "4", "--tail", "1s")
		var stdout, stderr bytes.Buffer
		if code := renderJSONCommand("render", score, out, opts, target, &stdout, &stderr); code != 0 {
			t.Fatalf("exit %d: %s", code, stdout.String())
		}
		var result renderResult
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.Levels == nil || result.Levels.TruePeak == nil || result.Levels.Integrated == nil || result.Levels.Range == nil {
			t.Fatalf("levels lack a measurement: %s", stdout.String())
		}
		return result
	}
	hot := run(writeSafetyScore(t, exportSafetyHotScore))
	codes := map[string]bool{}
	for _, w := range hot.Warnings {
		codes[w.Code] = true
		if w.Message == "" {
			t.Errorf("warning %s has no message", w.Code)
		}
	}
	// The hot mix measures above 0 dBTP on a plain render and the safety
	// limiter acts on it (pre_limiter_overs above 0).
	if !hot.OK || !codes["true_peak_over_full_scale"] || !codes["safety_limiter_engaged"] || *hot.Levels.TruePeak <= 0 || hot.Levels.PreLimiterOver == 0 {
		t.Fatalf("hot mix: %+v warnings %+v", hot.Levels, hot.Warnings)
	}
	quiet := run(exportSafetyQuietPath)
	if len(quiet.Warnings) != 0 || *quiet.Levels.TruePeak > -1 {
		t.Fatalf("quiet mix: %+v warnings %+v", quiet.Levels, quiet.Warnings)
	}
}

func TestExportSafetyRenderRefusesANonWAVOutputName(t *testing.T) {
	score := writeSafetyScore(t, exportSafetyHotScore)
	for _, name := range []string{"x.flac", "x.mp3", "mix"} {
		out := filepath.Join(t.TempDir(), name)
		var stdout, stderr bytes.Buffer
		if code := renderJSONMain("render", []string{score, "-o", out, "--json"}, &stdout, &stderr); code != 2 {
			t.Fatalf("%s: exit %d, want 2", name, code)
		}
		var result struct {
			Error *renderErrorJSON `json:"error"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.Error == nil || result.Error.Code != "unsupported_output_format" || !strings.Contains(result.Error.Message, ".wav") {
			t.Fatalf("%s: %s", name, stdout.String())
		}
		if _, err := os.Stat(out); !os.IsNotExist(err) {
			t.Fatalf("%s was written", name)
		}
	}
	// Stems name a folder, and a .WAV name in capitals is a WAV.
	if _, _, _, err := parseRenderArgs([]string{"-o", "stemfolder"}, 32, io.Discard); err != nil {
		t.Fatalf("stems output: %v", err)
	}
	if _, _, _, err := parseRenderArgs([]string{"-o", "MIX.WAV"}, 24, io.Discard); err != nil {
		t.Fatalf("capital extension: %v", err)
	}
	var format *outputFormatError
	if _, _, _, err := parseRenderArgs([]string{"-o", "x.flac"}, 24, io.Discard); !errors.As(err, &format) {
		t.Fatalf("text parse: %v", err)
	}
}

func TestExportSafetyBitsAndRateOutOfRangeAreFlagRangeErrors(t *testing.T) {
	score := writeSafetyScore(t, exportSafetyHotScore)
	for _, tc := range []struct {
		flag, value, bound string
	}{
		{"--bits", "8", "minimum"},
		{"--bits", "64", "maximum"},
		{"--bits", "20", ""},
		{"--rate", "22050", "minimum"},
		{"--rate", "192000", "maximum"},
		{"--rate", "50000", ""},
	} {
		var stdout, stderr bytes.Buffer
		out := filepath.Join(t.TempDir(), "x.wav")
		if code := renderJSONMain("render", []string{score, "-o", out, tc.flag, tc.value, "--json"}, &stdout, &stderr); code != 2 {
			t.Fatalf("%s %s: exit %d", tc.flag, tc.value, code)
		}
		var result struct {
			Error *renderErrorJSON `json:"error"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		e := result.Error
		if e == nil || e.Code != "flag_out_of_range" || e.Flag != tc.flag || e.Value != tc.value || e.Bound != tc.bound {
			t.Fatalf("%s %s: %s", tc.flag, tc.value, stdout.String())
		}
	}
}

func TestExportSafetyVerifyJSONPrintsNullForWhatItDidNotMeasure(t *testing.T) {
	capture := func(report render.VerifyReport) map[string]any {
		file, err := os.CreateTemp(t.TempDir(), "report")
		if err != nil {
			t.Fatal(err)
		}
		saved := os.Stderr
		os.Stderr = file
		err = writeVerifyJSON(report)
		os.Stderr = saved
		file.Close()
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(file.Name())
		if err != nil {
			t.Fatal(err)
		}
		var values map[string]any
		if err := json.Unmarshal(data, &values); err != nil {
			t.Fatal(err)
		}
		return values
	}
	for key, value := range capture(render.VerifyReport{}) {
		if value != nil {
			t.Errorf("unmeasured report: %s = %v, want null", key, value)
		}
	}
	// A report whose signal was read keeps its numbers, zeros included.
	measured := capture(render.VerifyReport{SampleRate: 48000, Bars: 2, Frames: 100, Measured: true, PeakDB: -3, TruePeakDBTP: -2, ClippedSamples: 0, CeilingSamples: 0})
	if measured["clipped_count"] != float64(0) || measured["ceiling_count"] != float64(0) || measured["true_peak_dbtp"] != float64(-2) || measured["frames"] != float64(100) || measured["from"] != float64(1) {
		t.Fatalf("measured report: %v", measured)
	}
}

func TestExportSafetyRenderedFilesAreReadableByEveryone(t *testing.T) {
	score := writeSafetyScore(t, exportSafetyHotScore)
	dir := t.TempDir()
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"plain.wav", nil},
		{"loud.wav", []string{"--loudness", "-14", "--true-peak-max", "-1"}},
		{"capped.wav", []string{"--true-peak-max", "-1"}},
	} {
		out := filepath.Join(dir, tc.name)
		_, opts, target := safetyArgs(t, append([]string{"-o", out, "--bars", "2", "--tail", "0s"}, tc.args...)...)
		inspection, err := inspectScore(score)
		if err != nil {
			t.Fatal(err)
		}
		if err := renderFile(inspection.score, out, opts, target); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(out)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o644 {
			t.Errorf("%s has mode %v, want 0644", tc.name, info.Mode().Perm())
		}
	}
	// A file that exists keeps its mode.
	kept := filepath.Join(dir, "kept.wav")
	if err := os.WriteFile(kept, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, opts, target := safetyArgs(t, "-o", kept, "--bars", "2", "--tail", "0s")
	inspection, err := inspectScore(score)
	if err != nil {
		t.Fatal(err)
	}
	if err := renderFile(inspection.score, kept, opts, target); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(kept); info.Mode().Perm() != 0o600 {
		t.Errorf("an existing file changed mode to %v", info.Mode().Perm())
	}
}

// MeasureRenderedWAV reads any stereo WAV in the 44-byte layout: no bar count,
// no timing chunk, and no 256-bar limit.
func TestExportSafetyMeasureRenderedWAVNeedsNoBarCount(t *testing.T) {
	const rate, frames = 48000, 48000
	data := make([]byte, 44+frames*4)
	copy(data, "RIFF")
	binary.LittleEndian.PutUint32(data[4:], uint32(len(data)-8))
	copy(data[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(data[16:], 16)
	binary.LittleEndian.PutUint16(data[20:], 1)
	binary.LittleEndian.PutUint16(data[22:], 2)
	binary.LittleEndian.PutUint32(data[24:], rate)
	binary.LittleEndian.PutUint32(data[28:], rate*4)
	binary.LittleEndian.PutUint16(data[32:], 4)
	binary.LittleEndian.PutUint16(data[34:], 16)
	copy(data[36:], "data")
	binary.LittleEndian.PutUint32(data[40:], frames*4)
	for i := 0; i < frames; i++ {
		v := int16(16384 * math.Sin(2*math.Pi*1000*float64(i)/rate))
		binary.LittleEndian.PutUint16(data[44+i*4:], uint16(v))
		binary.LittleEndian.PutUint16(data[46+i*4:], uint16(v))
	}
	path := filepath.Join(t.TempDir(), "tone.wav")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := render.MeasureRenderedWAV(path, rate, 16)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Measured || m.Frames != frames || math.Abs(m.TruePeakDBTP+6.02) > 0.2 || math.IsInf(m.IntegratedLUFS, 0) {
		t.Fatalf("measurement %+v", m)
	}
	if _, err := render.MeasureRenderedWAV(path, 44100, 16); err == nil {
		t.Fatal("a WAV at another rate was measured")
	}
}

func TestExportSafetyNoLimiterCutStepsPastTheTruePeakExcess(t *testing.T) {
	const peakAt = 2.468 // pre-limiter peak +7.85 dBFS, over the -0.3 dBFS safety ceiling
	// Under the safety ceiling the step is today's: the excess plus 0.05 dB.
	if got := noLimiterCutDB(0.9, 0.2, -1, -3); math.Abs(got-1.25) > 1e-9 {
		t.Errorf("peak under the ceiling: cut %.4f, want 1.25", got)
	}
	// Over it, the cut is the largest of the excess, the loudness overage and
	// the distance of the pre-limiter peak to the lower ceiling.
	toCeiling := 20*math.Log10(peakAt) + 1 + 0.05
	if got := noLimiterCutDB(peakAt, 0.64, -1, -3); math.Abs(got-toCeiling) > 1e-6 {
		t.Errorf("peak over the ceiling: cut %.4f, want %.4f", got, toCeiling)
	}
	if got := noLimiterCutDB(peakAt, 0.64, -1, 12.3); got != 12.3 {
		t.Errorf("loudness overage 12.3 LU: cut %.4f", got)
	}
	if got := noLimiterCutDB(peakAt, 0.64, -1, math.NaN()); math.Abs(got-toCeiling) > 1e-6 {
		t.Errorf("no loudness target: cut %.4f", got)
	}
}
