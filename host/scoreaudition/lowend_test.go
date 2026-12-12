package scoreaudition

import (
	"encoding/json"
	"math"
	"testing"
)

// lowEndSine builds a sine with the given signed amplitudes per channel.
func lowEndSine(rate int, seconds float64, hz, leftAmp, rightAmp float64) stereo {
	n := int(seconds * float64(rate))
	s := stereo{L: make([]float32, n), R: make([]float32, n)}
	for i := range n {
		v := math.Sin(2 * math.Pi * hz * float64(i) / float64(rate))
		s.L[i] = float32(leftAmp * v)
		s.R[i] = float32(rightAmp * v)
	}
	return s
}

func hasLowEndAdvice(advice []Advice) bool {
	for _, a := range advice {
		if a.Code == "low_end_not_mono" {
			return true
		}
	}
	return false
}

// ampForRMS returns the sine amplitude whose RMS is dbFS dBFS.
func ampForRMS(dbFS float64) float64 {
	return math.Sqrt2 * math.Pow(10, dbFS/20)
}

// A 55 Hz anti-phase pair at -57 dBFS RMS per side cancels in the mid, so
// the old -70 dBFS gate on the low mid alone hid the warning entirely.
// The gate must be on the combined low level, and exact cancellation must
// give a finite capped value, never Inf in the JSON. The in-phase control
// and silence must not warn.
func TestLowEndAntiPhaseQuietWarns(t *testing.T) {
	const rate = 48000
	amp := ampForRMS(-57)

	anti := measureStereoMix(lowEndSine(rate, 3, 55, amp, -amp), rate)
	if anti == nil || anti.LowSideVsMidDB == nil {
		t.Fatalf("anti-phase -57 dBFS per side: %+v, want a low_side_vs_mid_db", anti)
	}
	v := *anti.LowSideVsMidDB
	if math.IsNaN(v) || math.IsInf(v, 0) {
		t.Fatalf("exact cancellation gave non-finite %v", v)
	}
	if v <= -20 {
		t.Errorf("anti-phase low_side_vs_mid_db = %.1f, want above -20", v)
	}
	if v > 120 {
		t.Errorf("anti-phase low_side_vs_mid_db = %.1f, want capped at +120", v)
	}
	if b, err := json.Marshal(anti); err != nil {
		t.Errorf("stereo mix does not marshal to JSON: %v (%s)", err, b)
	}
	if adv := buildAdvice(&Report{StereoMix: anti}, nil); !hasLowEndAdvice(adv) {
		t.Errorf("anti-phase -57 dBFS per side did not warn low_end_not_mono: %v", codesOf(adv))
	}

	// In-phase control at the same level: the side is silent, so no measure
	// and no warning.
	inPhase := measureStereoMix(lowEndSine(rate, 3, 55, amp, amp), rate)
	if inPhase != nil && inPhase.LowSideVsMidDB != nil {
		t.Errorf("in-phase control: low_side_vs_mid_db = %v, want absent", *inPhase.LowSideVsMidDB)
	}
	if inPhase != nil {
		if adv := buildAdvice(&Report{StereoMix: inPhase}, nil); hasLowEndAdvice(adv) {
			t.Errorf("in-phase control warned low_end_not_mono: %v", codesOf(adv))
		}
	}

	// Silence: combined low level is under the floor, so no measure.
	silent := measureStereoMix(stereo{L: make([]float32, rate), R: make([]float32, rate)}, rate)
	if silent != nil && silent.LowSideVsMidDB != nil {
		t.Errorf("silence: low_side_vs_mid_db = %v, want absent", *silent.LowSideVsMidDB)
	}
	if silent != nil {
		if adv := buildAdvice(&Report{StereoMix: silent}, nil); hasLowEndAdvice(adv) {
			t.Errorf("silence warned low_end_not_mono: %v", codesOf(adv))
		}
	}
}

// Partial cancellation like the wavetable example: the low mid sits under
// -70 dBFS while the low side does not, and the reported ratio is unchanged.
func TestLowEndPartialCancellationQuiet(t *testing.T) {
	const rate = 48000
	midAmp := ampForRMS(-71)
	sideAmp := ampForRMS(-57)
	mix := measureStereoMix(lowEndSine(rate, 3, 55, midAmp+sideAmp, midAmp-sideAmp), rate)
	if mix == nil || mix.LowSideVsMidDB == nil {
		t.Fatalf("partial cancellation (mid -71, side -57 dBFS): %+v, want a value", mix)
	}
	v := *mix.LowSideVsMidDB
	if math.Abs(v-14) > 0.5 {
		t.Errorf("low_side_vs_mid_db = %.1f, want about +14", v)
	}
	if adv := buildAdvice(&Report{StereoMix: mix}, nil); !hasLowEndAdvice(adv) {
		t.Errorf("partial cancellation did not warn low_end_not_mono: %v", codesOf(adv))
	}

	// A quiet anti-phase pair whose combined level is under -70 dBFS stays
	// absent: the new gate still floors silence-level lows.
	quietAmp := ampForRMS(-80)
	quiet := measureStereoMix(lowEndSine(rate, 3, 55, quietAmp, -quietAmp), rate)
	if quiet != nil && quiet.LowSideVsMidDB != nil {
		t.Errorf("quiet anti-phase -80 dBFS per side: low_side_vs_mid_db = %v, want absent", *quiet.LowSideVsMidDB)
	}
}
