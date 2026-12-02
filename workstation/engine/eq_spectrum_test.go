package main

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

func TestMeterFrameDecodesMasteringAndSpectrum(t *testing.T) {
	payload := `{
		"master": {"peak": -1.2, "rms": -8.4, "pre_peak": 0.4, "comp_gr": 3.5, "limiter_gr": 1.8, "over": true},
		"analysis": {
			"correlation": 0.72,
			"spectrum": {"low_hz": 20, "high_hz": 20000, "bands_db": [-60, -30, -12, -90]}
		},
		"loudness": {"momentary": -14.2, "short_term": -13.9, "integrated": -14.0, "range": 5.1, "true_peak": -1.0, "dropped_blocks": 0}
	}`
	var frame meterFrame
	if err := json.Unmarshal([]byte(payload), &frame); err != nil {
		t.Fatalf("decode meterFrame: %v", err)
	}
	if frame.Master.Peak != -1.2 || frame.Master.RMS != -8.4 || !frame.Master.Over {
		t.Fatalf("unexpected master levels: %+v", frame.Master)
	}
	if frame.Master.PrePeak == nil || *frame.Master.PrePeak != 0.4 {
		t.Fatalf("unexpected pre_peak: %v", frame.Master.PrePeak)
	}
	if frame.Master.CompGR != 3.5 || frame.Master.LimiterGR != 1.8 {
		t.Fatalf("unexpected GR fields: comp=%v lim=%v", frame.Master.CompGR, frame.Master.LimiterGR)
	}
	if frame.Analysis.Correlation == nil || math.Abs(*frame.Analysis.Correlation-0.72) > 1e-6 {
		t.Fatalf("unexpected correlation: %v", frame.Analysis.Correlation)
	}
	if frame.Analysis.Spectrum == nil || len(frame.Analysis.Spectrum.BandsDB) != 4 {
		t.Fatalf("unexpected spectrum: %+v", frame.Analysis.Spectrum)
	}
}

func TestEQSpectrumCoordinateMappingAndSmoothing(t *testing.T) {
	if got := eqSpectrumFreqX(20); math.Abs(got-eqPlotLeft) > 1e-6 {
		t.Fatalf("20 Hz X = %v, want %v", got, eqPlotLeft)
	}
	if got := eqSpectrumFreqX(20000); math.Abs(got-(eqPlotLeft+eqPlotWidth)) > 1e-6 {
		t.Fatalf("20 kHz X = %v, want %v", got, eqPlotLeft+eqPlotWidth)
	}
	// Two decades out of three from 20 Hz -> 2000 Hz = padL + 2/3*plotW.
	if got, want := eqSpectrumFreqX(2000), eqPlotLeft+eqPlotWidth*(2.0/3.0); math.Abs(got-want) > 1e-6 {
		t.Fatalf("2 kHz X = %v, want %v", got, want)
	}

	if got := eqSpectrumDBY(0); math.Abs(got-eqPlotTop) > 1e-6 {
		t.Fatalf("0 dBFS Y = %v, want %v", got, eqPlotTop)
	}
	if got := eqSpectrumDBY(-90); math.Abs(got-(eqPlotTop+eqPlotHeight)) > 1e-6 {
		t.Fatalf("-90 dBFS Y = %v, want %v", got, eqPlotTop+eqPlotHeight)
	}
	if got := eqSpectrumDBY(math.NaN()); math.Abs(got-(eqPlotTop+eqPlotHeight)) > 1e-6 {
		t.Fatalf("NaN dBFS Y = %v, want floor %v", got, eqPlotTop+eqPlotHeight)
	}

	bands := make([]float64, 64)
	for i := range bands {
		bands[i] = -24
	}
	pts, smoothed := eqSpectrumPoints(&spectrumFrame{LowHz: 20, HighHz: 20000, BandsDB: bands}, nil)
	if len(pts) != 66 || len(smoothed) != 64 {
		t.Fatalf("got %d points and %d smoothed bands, want 66 and 64", len(pts), len(smoothed))
	}
	if pts[0].X != eqPlotLeft || pts[len(pts)-1].X != eqPlotLeft+eqPlotWidth {
		t.Fatalf("spectrum endpoints (%v .. %v) must align to plot box", pts[0].X, pts[len(pts)-1].X)
	}
	for i := 1; i < len(pts); i++ {
		if pts[i].X < pts[i-1].X {
			t.Fatalf("non-monotonic spectrum X at %d: %v < %v", i, pts[i].X, pts[i-1].X)
		}
	}

	// Silence frame decays smoothly by eqSpecDecayDB instead of dropping instantly.
	for i := range bands {
		bands[i] = -90
	}
	_, released := eqSpectrumPoints(&spectrumFrame{LowHz: 20, HighHz: 20000, BandsDB: bands}, smoothed)
	if want := -24.0 - eqSpecDecayDB; math.Abs(released[0]-want) > 1e-6 {
		t.Fatalf("released band[0] = %v, want %v", released[0], want)
	}
}

func TestProMasteringGRHoldAndCorrelation(t *testing.T) {
	var hold rollingGRHold
	t0 := time.Unix(1000, 0)
	live, roll, limLive, limRoll := hold.update(6.0, 2.0, t0)
	if live != 6.0 || roll != 6.0 || limLive != 2.0 || limRoll != 2.0 {
		t.Fatalf("initial hold mismatch: (%v,%v,%v,%v)", live, roll, limLive, limRoll)
	}
	// Within hold window, rolling peak persists while live GR drops.
	live, roll, _, _ = hold.update(1.0, 0.0, t0.Add(500*time.Millisecond))
	if live != 1.0 || roll != 6.0 {
		t.Fatalf("held rolling peak mismatch: live=%v roll=%v", live, roll)
	}
	if got := masterGRReadout(live, roll); got != "-1.0 dB (pk -6.0)" {
		t.Fatalf("unexpected GR readout: %q", got)
	}
	// After hold window expires, rolling peak decays toward live level.
	_, roll, _, _ = hold.update(1.0, 0.0, t0.Add(2000*time.Millisecond))
	if roll >= 6.0 || roll < 1.0 {
		t.Fatalf("expected rolling peak decay between 1.0 and 6.0, got %v", roll)
	}

	if f, text, warn := masterCorrelationMetrics(nil); f != 0.5 || text != "—" || warn {
		t.Fatalf("nil correlation = (%v, %q, %v)", f, text, warn)
	}
	neg := -0.42
	if f, text, warn := masterCorrelationMetrics(&neg); math.Abs(f-0.29) > 1e-6 || text != "-0.42" || !warn {
		t.Fatalf("negative correlation = (%v, %q, %v)", f, text, warn)
	}
	pos := 0.85
	if f, text, warn := masterCorrelationMetrics(&pos); math.Abs(f-0.925) > 1e-6 || text != "+0.85" || warn {
		t.Fatalf("positive correlation = (%v, %q, %v)", f, text, warn)
	}
}
