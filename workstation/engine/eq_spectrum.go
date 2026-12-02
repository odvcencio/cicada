package main

import (
	"fmt"
	"math"
	"time"
)

type pair struct {
	Peak float64 `json:"peak"`
	RMS  float64 `json:"rms"`
}

type masterMeter struct {
	pair
	PrePeak   *float64 `json:"pre_peak"`
	CompGR    float64  `json:"comp_gr"`
	LimiterGR float64  `json:"limiter_gr"`
	Over      bool     `json:"over"`
}

type spectrumFrame struct {
	LowHz   float64   `json:"low_hz"`
	HighHz  float64   `json:"high_hz"`
	BandsDB []float64 `json:"bands_db"`
}

type analysisFrame struct {
	Correlation *float64       `json:"correlation"`
	Spectrum    *spectrumFrame `json:"spectrum"`
}

type meterFrame struct {
	Tracks   map[string]pair `json:"tracks"`
	Returns  map[string]pair `json:"returns"`
	Buses    map[string]pair `json:"buses"`
	Master   masterMeter     `json:"master"`
	Analysis analysisFrame   `json:"analysis"`
	Loudness struct {
		Momentary  *float64 `json:"momentary"`
		Short      *float64 `json:"short_term"`
		Integrated *float64 `json:"integrated"`
		Range      *float64 `json:"range"`
		TruePeak   *float64 `json:"true_peak"`
		Dropped    uint64   `json:"dropped_blocks"`
	} `json:"loudness"`
}

const (
	eqSpectrumWidth  = 320.0
	eqSpectrumHeight = 124.0
	eqPlotLeft       = 30.0
	eqPlotTop        = 10.0
	eqPlotWidth      = 280.0
	eqPlotHeight     = 96.0
	eqPlotMinHz      = 20.0
	eqPlotMaxHz      = 20000.0
	eqSpecMinDB      = -90.0
	eqSpecMaxDB      = 0.0
	eqSpecDecayDB    = 1.8

	grMeterMaxDB     = 24.0
	grHoldFor        = 1500 * time.Millisecond
	grHoldFallPerSec = 10.0
)

type eqSpectrumPoint struct {
	X float64
	Y float64
}

func eqSpectrumFreqX(hz float64) float64 {
	if math.IsNaN(hz) || math.IsInf(hz, 0) || hz <= eqPlotMinHz {
		return eqPlotLeft
	}
	clamped := math.Min(eqPlotMaxHz, math.Max(eqPlotMinHz, hz))
	return eqPlotLeft + eqPlotWidth*math.Log10(clamped/eqPlotMinHz)/math.Log10(eqPlotMaxHz/eqPlotMinHz)
}

func eqSpectrumDBY(db float64) float64 {
	if math.IsNaN(db) || math.IsInf(db, 0) {
		db = eqSpecMinDB
	}
	clamped := math.Max(eqSpecMinDB, math.Min(eqSpecMaxDB, db))
	return eqPlotTop + eqPlotHeight*(eqSpecMaxDB-clamped)/(eqSpecMaxDB-eqSpecMinDB)
}

func clampSpectrumDB(db float64) float64 {
	if math.IsNaN(db) || math.IsInf(db, 0) {
		return eqSpecMinDB
	}
	return math.Max(eqSpecMinDB, math.Min(eqSpecMaxDB, db))
}

// eqSpectrumSmooth applies peak-attack / controlled-release smoothing over the
// 64-band spectrum values in dBFS so live FFT traces remain readable.
func eqSpectrumSmooth(prev, current []float64) []float64 {
	if len(current) == 0 {
		return nil
	}
	out := make([]float64, len(current))
	for i, raw := range current {
		cur := clampSpectrumDB(raw)
		if i < len(prev) && !math.IsNaN(prev[i]) && !math.IsInf(prev[i], 0) && cur < prev[i] {
			out[i] = math.Max(cur, prev[i]-eqSpecDecayDB)
		} else {
			out[i] = cur
		}
	}
	return out
}

// eqSpectrumPoints maps log-spaced analyzer bands onto the 320x124 EQ SVG plot
// area (20 Hz..20 kHz, -90..0 dBFS) and returns both plot points and smoothed dB.
func eqSpectrumPoints(spec *spectrumFrame, smoothed []float64) ([]eqSpectrumPoint, []float64) {
	if spec == nil || len(spec.BandsDB) == 0 {
		return nil, nil
	}
	lowHz, highHz := spec.LowHz, spec.HighHz
	if math.IsNaN(lowHz) || math.IsInf(lowHz, 0) || lowHz <= 0 {
		lowHz = eqPlotMinHz
	}
	if math.IsNaN(highHz) || math.IsInf(highHz, 0) || highHz <= lowHz {
		highHz = eqPlotMaxHz
	}
	next := eqSpectrumSmooth(smoothed, spec.BandsDB)
	n := len(next)
	points := make([]eqSpectrumPoint, 0, n+2)
	ratio := highHz / lowHz
	firstY := eqSpectrumDBY(next[0])
	points = append(points, eqSpectrumPoint{X: eqPlotLeft, Y: firstY})
	for i, db := range next {
		centerFrac := 0.5
		if n > 1 {
			centerFrac = (float64(i) + 0.5) / float64(n)
		}
		hz := lowHz * math.Pow(ratio, centerFrac)
		points = append(points, eqSpectrumPoint{X: eqSpectrumFreqX(hz), Y: eqSpectrumDBY(db)})
	}
	lastY := eqSpectrumDBY(next[n-1])
	points = append(points, eqSpectrumPoint{X: eqPlotLeft + eqPlotWidth, Y: lastY})
	return points, next
}

func sanitizeGR(gr float64) float64 {
	if math.IsNaN(gr) || math.IsInf(gr, 0) || gr <= 0 {
		return 0
	}
	return gr
}

func masterGRFraction(gr float64) float64 {
	return math.Min(1, sanitizeGR(gr)/grMeterMaxDB)
}

func masterGRReadout(live, rolling float64) string {
	l, r := sanitizeGR(live), sanitizeGR(rolling)
	if l <= 0.05 && r <= 0.05 {
		return "0.0 dB"
	}
	if r > l+0.1 {
		return fmt.Sprintf("-%.1f dB (pk -%.1f)", l, r)
	}
	return fmt.Sprintf("-%.1f dB", l)
}

func masterGRCompactText(gr float64) string {
	v := sanitizeGR(gr)
	if v <= 0.05 {
		return "0.0"
	}
	return fmt.Sprintf("-%.1f", v)
}

func masterCorrelationMetrics(corr *float64) (frac float64, text string, warn bool) {
	if corr == nil || math.IsNaN(*corr) || math.IsInf(*corr, 0) {
		return 0.5, "—", false
	}
	v := math.Max(-1, math.Min(1, *corr))
	return (v + 1) * 0.5, fmt.Sprintf("%+.2f", v), v < 0
}

type rollingGRHold struct {
	compHold float64
	limHold  float64
	compAt   time.Time
	limAt    time.Time
	last     time.Time
}

func (r *rollingGRHold) update(compGR, limGR float64, now time.Time) (compLive, compRoll, limLive, limRoll float64) {
	dt := 0.0
	if !r.last.IsZero() && now.After(r.last) {
		dt = now.Sub(r.last).Seconds()
	}
	r.last = now
	compLive = updateSingleGR(compGR, &r.compHold, &r.compAt, dt, now)
	limLive = updateSingleGR(limGR, &r.limHold, &r.limAt, dt, now)
	return compLive, r.compHold, limLive, r.limHold
}

func (r *rollingGRHold) reset() {
	*r = rollingGRHold{}
}

func updateSingleGR(cur float64, hold *float64, at *time.Time, dt float64, now time.Time) float64 {
	live := sanitizeGR(cur)
	if live >= *hold {
		*hold = live
		*at = now
		return live
	}
	if !at.IsZero() && now.Sub(*at) > grHoldFor {
		*hold = math.Max(live, *hold-grHoldFallPerSec*dt)
	}
	return live
}
