package main

import (
	"math"
	"testing"
	"time"
)

func mustHold(t *testing.T, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-9 {
		t.Errorf("hold = %v dB, want %v dB", got, want)
	}
}

// The brief's stall: a 0 dB peak, a frame at 0.1s and the next at 1.1s. The
// one-second hold expires at 1.0s, so only the 0.1s after the deadline decays
// (2 dB), not the whole 1s since the preceding frame (20 dB).
func TestMeterStateDecayCountsOnlyTimeAfterHoldDeadline(t *testing.T) {
	base := time.Unix(100, 0)
	var s meterState
	hold, _ := s.update(base, 0)
	mustHold(t, hold, 0)
	hold, _ = s.update(base.Add(100*time.Millisecond), -30)
	mustHold(t, hold, 0)
	hold, _ = s.update(base.Add(1100*time.Millisecond), -30)
	mustHold(t, hold, -2)
}

func TestMeterStateHoldThenIncrementalDecay(t *testing.T) {
	base := time.Unix(100, 0)
	var s meterState
	s.update(base, 0)
	for _, step := range []struct {
		at   time.Duration
		want float64
	}{
		{500 * time.Millisecond, 0},
		{time.Second, 0}, // exactly at the deadline: no decay yet
		{1250 * time.Millisecond, -5},
		{1500 * time.Millisecond, -10},
		{2 * time.Second, -20},
		{10 * time.Second, -30}, // decayed past the current peak: follows it
	} {
		hold, _ := s.update(base.Add(step.at), -30)
		mustHold(t, hold, step.want)
	}
}

func TestMeterStateRepeatedPeaksRenewHold(t *testing.T) {
	base := time.Unix(100, 0)
	var s meterState
	s.update(base, 0)
	// An equal peak renews the hold deadline from its own timestamp.
	hold, _ := s.update(base.Add(900*time.Millisecond), 0)
	mustHold(t, hold, 0)
	hold, _ = s.update(base.Add(1100*time.Millisecond), -30)
	mustHold(t, hold, 0) // still inside the renewed hold
	hold, _ = s.update(base.Add(2*time.Second), -30)
	mustHold(t, hold, -2) // 0.1s past the renewed deadline at 1.9s

	// A peak above the decayed hold snaps up and renews again.
	hold, _ = s.update(base.Add(2100*time.Millisecond), -1)
	mustHold(t, hold, -1)
	hold, _ = s.update(base.Add(3*time.Second), -30)
	mustHold(t, hold, -1)
}

func TestMeterStateClipExpiryAndExtension(t *testing.T) {
	base := time.Unix(100, 0)
	var s meterState
	_, clipped := s.update(base, -1)
	if clipped {
		t.Error("a peak below 0 dBFS must not light the clip lamp")
	}
	_, clipped = s.update(base.Add(time.Second), 0)
	if !clipped {
		t.Fatal("a 0 dBFS peak must light the clip lamp")
	}
	// Re-clipping extends the latch by three seconds from the later peak.
	_, clipped = s.update(base.Add(2*time.Second), 0)
	if !clipped {
		t.Fatal("the clip lamp stays lit during the latch")
	}
	_, clipped = s.update(base.Add(4900*time.Millisecond), -30)
	if !clipped {
		t.Error("the clip lamp must stay lit until the extended expiry")
	}
	_, clipped = s.update(base.Add(5*time.Second), -30)
	if clipped {
		t.Error("the clip lamp must expire three seconds after the last clip")
	}
}

func TestMeterStateResetDropsHoldAndClip(t *testing.T) {
	base := time.Unix(100, 0)
	var s meterState
	s.update(base, 0)
	hold, clipped := s.update(base.Add(100*time.Millisecond), -30)
	mustHold(t, hold, 0)
	if !clipped {
		t.Fatal("setup: the clip latch should be lit before the reset")
	}
	s.reset()
	hold, clipped = s.update(base.Add(200*time.Millisecond), -30)
	mustHold(t, hold, -30)
	if clipped {
		t.Error("reset must clear the clip latch")
	}
	// A channel still clipping on the frame after a reset lights again.
	_, clipped = s.update(base.Add(300*time.Millisecond), 0)
	if !clipped {
		t.Error("a peak at or over 0 dBFS after a reset must clip again")
	}
}

func TestMeterStateFirstFrameAndNonFinitePeak(t *testing.T) {
	base := time.Unix(100, 0)
	var s meterState
	hold, clipped := s.update(base, math.NaN())
	mustHold(t, hold, meterSilent)
	if clipped {
		t.Error("a non-finite peak reads as silence, not a clip")
	}
	hold, _ = s.update(base.Add(time.Second), -12)
	mustHold(t, hold, -12)
}

func TestMeterFractionClampsToTheScale(t *testing.T) {
	cases := map[float64]float64{
		meterFloor:        0,
		meterCeiling:      1,
		-12:               48.0 / 66.0,
		meterFloor - 10:   0,
		meterCeiling + 10: 1,
	}
	for db, want := range cases {
		if got := meterFraction(db); math.Abs(got-want) > 1e-12 {
			t.Errorf("meterFraction(%v) = %v, want %v", db, got, want)
		}
	}
}
