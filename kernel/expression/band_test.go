package expression

import (
	"math"
	"testing"
)

func TestArticulationBandValues(t *testing.T) {
	want := []struct {
		a    Articulation
		name string
		num  uint8
	}{
		{Sustain, "", 0}, {Legato, "legato", 1}, {Staccato, "staccato", 2},
		{Slur, "slur", 3}, {Tongue, "tongue", 4}, {Tenuto, "tenuto", 5},
		{Marcato, "marcato", 6}, {Breath, "breath", 7}, {Cutoff, "cutoff", 8},
	}
	for _, w := range want {
		if uint8(w.a) != w.num {
			t.Fatalf("articulation %v = %d, want %d", w.a, uint8(w.a), w.num)
		}
		if w.a.String() != w.name {
			t.Fatalf("articulation %d String = %q, want %q", w.num, w.a.String(), w.name)
		}
		name := w.name
		if name == "" {
			name = "sustain"
		}
		got, ok := ParseArticulation(name)
		if !ok || got != w.a {
			t.Fatalf("ParseArticulation(%q) = %v,%v, want %v,true", name, got, ok, w.a)
		}
	}
	if _, ok := ParseArticulation("wobble"); ok {
		t.Fatal("accepted unknown articulation")
	}
}

func runGesture(s *State, frames int) []float64 {
	out := make([]float64, 0, frames)
	for i := 0; i < frames; i++ {
		out = append(out, s.NextCents())
	}
	return out
}

func TestGestureDirectionsAndExactLanding(t *testing.T) {
	const dur = 4800 // 100 ms at 48 kHz
	cases := []struct {
		kind            GestureKind
		firstSign       float64
		monotonicUp     bool
	}{
		{GestureScoop, -1, true},
		{GestureRip, -1, true},
		{GestureFall, 1, false},
	}
	for _, c := range cases {
		var s State
		s.Reset()
		s.TriggerGesture(c.kind, 200, dur)
		out := runGesture(&s, dur+16)
		if math.Signbit(out[0]) != (c.firstSign < 0) || out[0] == 0 {
			t.Fatalf("kind %d first cents %g, want sign %g", c.kind, out[0], c.firstSign)
		}
		for i := 1; i < dur; i++ {
			if c.monotonicUp && out[i] < out[i-1]-1e-9 {
				t.Fatalf("kind %d not rising at %d: %g < %g", c.kind, i, out[i], out[i-1])
			}
			if !c.monotonicUp && out[i] > out[i-1]+1e-9 {
				t.Fatalf("kind %d not falling at %d: %g > %g", c.kind, i, out[i], out[i-1])
			}
		}
		for i := dur - 1; i < len(out); i++ {
			if out[i] != 0 {
				t.Fatalf("kind %d cents at %d = %g, want exact 0 landing", c.kind, i, out[i])
			}
		}
	}
	// Rip eases out faster than scoop's smoothstep at the quarter point.
	var scoop, rip State
	scoop.Reset()
	scoop.TriggerGesture(GestureScoop, 200, dur)
	rip.Reset()
	rip.TriggerGesture(GestureRip, 200, dur)
	so, ro := runGesture(&scoop, dur/4+1), runGesture(&rip, dur/4+1)
	if !(ro[dur/4] > so[dur/4]) {
		t.Fatalf("rip %g not ahead of scoop %g at quarter point", ro[dur/4], so[dur/4])
	}
}

func TestGestureResetClearsPitchCarryAndRatio(t *testing.T) {
	var s State
	s.Reset()
	s.TriggerGesture(GestureScoop, 1200, 4800)
	if got := s.NextRatio(); math.Abs(got-.5) > .01 {
		t.Fatalf("scoop first ratio %g, want near 0.5", got)
	}
	runGesture(&s, 100)
	s.Reset()
	for i := 0; i < 64; i++ {
		if got := s.NextCents(); got != 0 {
			t.Fatalf("cents after Reset = %g at %d, want exact 0 (no carry)", got, i)
		}
	}
	if got := s.NextRatio(); got != 1 {
		t.Fatalf("ratio after Reset = %g, want 1", got)
	}
	s.TriggerGesture(GestureFall, 300, 480)
	runGesture(&s, 480)
	if got := s.NextCents(); got != 0 {
		t.Fatalf("cents after completed fall = %g, want 0", got)
	}
	s.TriggerGesture(GestureNone, 300, 480)
	if got := s.NextCents(); got != 0 {
		t.Fatalf("cents after GestureNone = %g, want 0", got)
	}
}

func TestGestureReleaseFallDropsMonotonicallyAndClearsOnReset(t *testing.T) {
	const dur = 4800 // 100 ms at 48 kHz
	var s State
	s.Reset()
	s.TriggerGesture(GestureReleaseFall, 700, dur)
	out := runGesture(&s, dur+64)
	if out[0] != 0 {
		t.Fatalf("release fall first sample = %g, want 0", out[0])
	}
	for i := 1; i < len(out); i++ {
		if out[i] > out[i-1]+1e-9 {
			t.Fatalf("release fall rose at %d: %g > %g", i, out[i], out[i-1])
		}
	}
	for i := dur; i < len(out); i++ {
		if out[i] != -700 {
			t.Fatalf("release tail at %d = %g, want -700", i, out[i])
		}
	}
	s.Reset()
	for i := 0; i < 16; i++ {
		if got := s.NextCents(); got != 0 {
			t.Fatalf("cents after Reset = %g at %d, want 0", got, i)
		}
	}
	s.TriggerGesture(GestureReleaseFall, 500, dur)
	runGesture(&s, 200)
	s.TriggerGesture(GestureNone, 0, 0)
	if got := s.NextCents(); got != 0 {
		t.Fatalf("cents after TriggerGesture(GestureNone) = %g, want 0", got)
	}
}
