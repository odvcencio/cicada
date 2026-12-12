package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/render"
)

// A hot transient through a 10 ms, -12 dBTP master limiter must stay at or
// below that ceiling in the delivered file, not only in the search's own
// measurement of it (first review, finding 5 item 11).
//
// The punchy-limiter fixture at its +6 dB master level (the maximum the
// format allows) is driven by the export loudness search at 96 kHz with the
// limiter ceiling lowered to -12 dBTP, so the kick and bass peaks sit well
// over the ceiling and the limiter has to work. The -18 LUFS target is out
// of reach under a -12 dBTP ceiling: the search stops short at the limiter
// maximum, but the file it keeps is the loudest compliant render, and that
// delivered file is what is measured here, from disk, after the render.
func TestCIC26DeliveredFileStaysUnderLimiterCeiling(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("testdata", "export-loudness", "punchy-limiter.cicada"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(source)
	text = strings.Replace(text, "ceiling = -1dBTP lookahead = 3ms", "ceiling = -12dBTP lookahead = 10ms", 1)
	path := filepath.Join(t.TempDir(), "hot.cicada")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	inspection, err := inspectScore(path)
	if err != nil {
		t.Fatal(err)
	}
	opts := render.Options{SampleRate: 96000, Bits: 24, Bars: 4, TailSec: 3}
	target := renderTargetOptions{LoudnessTarget: -18, TruePeakMaxDBTP: -12, Tolerance: .5, Loudness: true}
	wav := filepath.Join(t.TempDir(), "hot.wav")
	result, err := renderLoudnessFileReport(inspection.score, wav, opts, target, nil)
	var shortfall *loudnessShortfallError
	if !errors.As(err, &shortfall) || shortfall.reason != "loudness_shortfall_at_limiter_maximum" {
		t.Fatalf("want the limiter-maximum shortfall at -18 LUFS under a -12 dBTP ceiling, got %v (%+v)", err, result)
	}
	if result.MasterLimiterReductionDB <= 1 {
		t.Fatalf("the limiter barely engaged (%.2f dB reduction); the fixture is not hot enough for this test", result.MasterLimiterReductionDB)
	}
	measured, err := render.MeasureRenderedWAV(wav, 96000, 24)
	if err != nil {
		t.Fatalf("measuring the delivered file: %v", err)
	}
	t.Logf("METRIC CIC26-DELIVERY lufs=%.3f gain=%+.2f master_reduction=%.2f measured_true_peak=%.3f result_true_peak=%.3f", measured.IntegratedLUFS, result.AppliedGainDB, result.MasterLimiterReductionDB, measured.TruePeakDBTP, result.TruePeakDBTP)
	if measured.TruePeakDBTP > -12 {
		t.Fatalf("delivered file's measured true peak %.3f dBTP is above the declared -12 dBTP ceiling", measured.TruePeakDBTP)
	}
	if result.TruePeakDBTP > -12 {
		t.Fatalf("the search's own measurement %.3f dBTP is above the declared -12 dBTP ceiling", result.TruePeakDBTP)
	}
}
