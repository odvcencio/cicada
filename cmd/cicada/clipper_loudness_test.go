package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/scoreaudition"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/render"
)

const clipperManualPath = "../../docs/audio/mix-chain.md"

// withoutMasterClipper is examples/fx/clipper.cicada with the master clipper
// taken out of the chain and its declaration removed.
func withoutMasterClipper(t *testing.T) string {
	t.Helper()
	text := clipperExample(t)
	if !strings.Contains(text, "insert = glue -> mclip -> ceiling") {
		t.Fatal("the example no longer has the master chain this test edits")
	}
	text = strings.Replace(text, "insert = glue -> mclip -> ceiling", "insert = glue -> ceiling", 1)
	return regexp.MustCompile(`(?s)fx mclip clipper \{.*?\n\}\n`).ReplaceAllString(text, "")
}

// withoutDrumClipper is the example with the drum clipper taken out.
func withoutDrumClipper(t *testing.T) string {
	t.Helper()
	text := strings.Replace(clipperExample(t), "  insert = peaks\n", "", 1)
	return regexp.MustCompile(`(?s)fx peaks clipper \{.*?\n\}\n`).ReplaceAllString(text, "")
}

func clipperExample(t *testing.T) string {
	t.Helper()
	source, err := os.ReadFile(filepath.Join("..", "..", "examples", "fx", "clipper.cicada"))
	if err != nil {
		t.Fatal(err)
	}
	return string(source)
}

func clipperManual(t *testing.T) string {
	t.Helper()
	text, err := os.ReadFile(clipperManualPath)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func loudnessRun(t *testing.T, source string, target float64) (loudnessFileReport, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "main.cicada")
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	inspection, err := inspectScore(path)
	if err != nil {
		t.Fatal(err)
	}
	// The command's own defaults: 48 kHz, 24 bits, a 3 s tail.
	opts := render.Options{SampleRate: 48000, Bits: 24, TailSec: 3}
	return renderLoudnessFileReport(inspection.score, filepath.Join(t.TempDir(), "out.wav"), opts,
		renderTargetOptions{LoudnessTarget: target, TruePeakMaxDBTP: -1, Tolerance: .5, Loudness: true}, nil)
}

// A clipper directly before the last limiter sees the export gain, so the
// limiter needs less reduction for the same loudness, and a target that fell
// short at the limiter's 6 dB maximum is reached. The figures in the manual's
// table are these; the test fails when the manual and the render part.
func TestLoudnessSearchDrivesClipper(t *testing.T) {
	with, without := clipperExample(t), withoutMasterClipper(t)
	manual := clipperManual(t)
	row := func(r loudnessFileReport, prefix string) string {
		return fmt.Sprintf("%s%.2f LUFS at %+.2f dB", prefix, r.AchievedLUFS, r.AppliedGainDB)
	}
	mustHave := func(text string) {
		t.Helper()
		if !strings.Contains(manual, text) {
			t.Errorf("the manual does not say %q", text)
		}
	}

	withReport, err := loudnessRun(t, with, -9)
	if err != nil {
		t.Fatalf("with the clipper at -9 LUFS: %v", err)
	}
	withoutReport, err := loudnessRun(t, without, -9)
	if err != nil {
		t.Fatalf("without the clipper at -9 LUFS: %v", err)
	}
	t.Logf("METRIC CLIPPER target -9 LUFS: last limiter reduction %.2f dB with the clipper, %.2f dB without; gain %+.2f dB with, %+.2f dB without; gain stage %s",
		withReport.LastLimiterReductionDB, withoutReport.LastLimiterReductionDB, withReport.AppliedGainDB, withoutReport.AppliedGainDB, withReport.GainStage)
	if withoutReport.LastLimiterReductionDB-withReport.LastLimiterReductionDB < .5 {
		t.Fatalf("the clipper lowered the last limiter's reduction from %.2f to %.2f dB, want at least 0.5 dB less", withoutReport.LastLimiterReductionDB, withReport.LastLimiterReductionDB)
	}
	if withReport.GainStage != "before_clipper" || withoutReport.GainStage != "before_last_limiter" {
		t.Fatalf("gain stages %q and %q", withReport.GainStage, withoutReport.GainStage)
	}
	mustHave(row(withoutReport, "") + fmt.Sprintf(" of input gain; the last limiter reduces %.2f dB", withoutReport.LastLimiterReductionDB))
	mustHave(row(withReport, "") + fmt.Sprintf("; the last limiter reduces %.2f dB", withReport.LastLimiterReductionDB))

	// -8 LUFS needs more than the limiter's 6 dB maximum without the clipper.
	short, err := loudnessRun(t, without, -8)
	if err == nil || !strings.Contains(err.Error(), "shortfall") {
		t.Fatalf("without the clipper, -8 LUFS error = %v, want a loudness shortfall", err)
	}
	mustHave(fmt.Sprintf("stops short at %.2f LUFS with the gain at its 12 dB cap and the limiter at %.2f dB", short.AchievedLUFS, short.LastLimiterReductionDB))
	reached, err := loudnessRun(t, with, -8)
	if err != nil {
		t.Fatalf("with the clipper, -8 LUFS: %v", err)
	}
	t.Logf("METRIC CLIPPER target -8 LUFS: reached %.2f LUFS with the clipper (last limiter reduction %.2f dB); without it %.2f LUFS and the render stops short", reached.AchievedLUFS, reached.LastLimiterReductionDB, short.AchievedLUFS)
	mustHave(row(reached, "reached: ") + fmt.Sprintf("; the last limiter reduces %.2f dB", reached.LastLimiterReductionDB))
	if reached.LastLimiterReductionDB > maxExportLimiterReductionDB {
		t.Fatalf("limiter reduction %.2f dB is over the %g dB maximum", reached.LastLimiterReductionDB, maxExportLimiterReductionDB)
	}
}

// auditionNumbers reads the loudness measures of a score through the audition.
func auditionNumbers(t *testing.T, source string) (crest, peak, plr, lufs float64) {
	t.Helper()
	score, diagnostics := notation.Parse([]byte(source))
	for _, d := range diagnostics {
		if d.Severity == "error" {
			t.Fatal(d)
		}
	}
	analysis, err := scoreaudition.Analyze(score, scoreaudition.Options{Peaks: -1, NoBands: true, TempDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	l := analysis.Report.Loudness
	if l == nil || l.CrestFactorDB == nil || l.PLRDB == nil || l.IntegratedLUFS == nil {
		t.Fatalf("no loudness in the audition: %+v", l)
	}
	return *l.CrestFactorDB, l.SamplePeakDBFS, *l.PLRDB, *l.IntegratedLUFS
}

// The drum recipe's snippet and table are on one page, and the table is what
// the audition says about the snippet at each ceiling. The example's own
// audition numbers are in the manual too.
func TestClipperManualDrumNumbers(t *testing.T) {
	manual := clipperManual(t)
	start := strings.Index(manual, "### Clipping a drum track")
	end := strings.Index(manual, "### On the master, before the last limiter")
	if start < 0 || end < start {
		t.Fatal("the manual has no drum recipe section")
	}
	section := manual[start:end]
	block := regexp.MustCompile("(?s)```cicada\n(.*?)```").FindStringSubmatch(section)
	if block == nil || !strings.Contains(block[1], "fx peaks clipper { ceiling = 0dB }") || !strings.Contains(block[1], "seed 4242") || !strings.Contains(block[1], "tempo 124") {
		t.Fatalf("the drum recipe has no complete snippet: %v", block)
	}
	rows := regexp.MustCompile(`(?m)^\| (-?\d+) dB \| (-?[0-9.]+) \| (-?[0-9.]+) \|$`).FindAllStringSubmatch(section, -1)
	if len(rows) != 4 {
		t.Fatalf("the table has %d rows, want 4", len(rows))
	}
	for _, row := range rows {
		source := strings.Replace(block[1], "ceiling = 0dB", "ceiling = "+row[1]+"dB", 1)
		crest, peak, _, _ := auditionNumbers(t, source)
		if got := strconv.FormatFloat(crest, 'f', 1, 64); got != row[2] {
			t.Errorf("ceiling %s dB: the manual says crest factor %s, the audition says %s", row[1], row[2], got)
		}
		if got := strconv.FormatFloat(peak, 'f', 1, 64); got != row[3] {
			t.Errorf("ceiling %s dB: the manual says sample peak %s, the audition says %s", row[1], row[3], got)
		}
	}

	crestOff, peakOff, plrOff, lufsOff := auditionNumbers(t, withoutDrumClipper(t))
	crestOn, peakOn, plrOn, lufsOn := auditionNumbers(t, clipperExample(t))
	want := fmt.Sprintf("crest factor %.1f dB and %.1f dB, PLR %.1f dB and %.1f dB, sample peak %.1f dBFS and %.1f dBFS, and integrated loudness %.1f LUFS both times", crestOff, crestOn, plrOff, plrOn, peakOff, peakOn, lufsOn)
	if lufsOff != lufsOn || !strings.Contains(manual, want) {
		t.Errorf("the manual does not say %q (integrated loudness off %.1f, on %.1f)", want, lufsOff, lufsOn)
	}
}
