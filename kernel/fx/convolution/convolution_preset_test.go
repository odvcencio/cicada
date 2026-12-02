//go:build !tinygo

package convolution

import (
	"math"
	"testing"
)

func TestSynthesizePresetDeterministicAndClean(t *testing.T) {
	presets := PresetNames()
	if len(presets) != 5 {
		t.Fatalf("got %d presets, want 5: %v", len(presets), presets)
	}
	for _, name := range presets {
		if !ValidPreset(name) {
			t.Fatalf("ValidPreset(%q) = false", name)
		}
		for _, rate := range []int{44100, 48000, 96000} {
			l1, r1, err := SynthesizePreset(name, rate)
			if err != nil {
				t.Fatalf("%s @ %d: %v", name, rate, err)
			}
			l2, r2, err := SynthesizePreset(name, rate)
			if err != nil {
				t.Fatalf("%s @ %d repeat: %v", name, rate, err)
			}
			if len(l1) == 0 || len(l1) != len(r1) || len(l1) > MaxFrames {
				t.Fatalf("%s @ %d: invalid length %d/%d", name, rate, len(l1), len(r1))
			}
			var sumL, sumR float64
			diffLR := false
			for i := range l1 {
				if l1[i] != l2[i] || r1[i] != r2[i] {
					t.Fatalf("%s @ %d: non-deterministic at frame %d", name, rate, i)
				}
				if l1[i] != r1[i] {
					diffLR = true
				}
				for _, s := range []float32{l1[i], r1[i]} {
					f := float64(s)
					if math.IsNaN(f) || math.IsInf(f, 0) {
						t.Fatalf("%s @ %d: non-finite sample at frame %d", name, rate, i)
					}
					if f != 0 && math.Abs(f) < 1e-18 {
						t.Fatalf("%s @ %d: subnormal sample %g at frame %d", name, rate, f, i)
					}
				}
				sumL += float64(l1[i]) * float64(l1[i])
				sumR += float64(r1[i]) * float64(r1[i])
			}
			if !diffLR {
				t.Fatalf("%s @ %d: expected stereo decorrelation", name, rate)
			}
			if sumL <= 0 || sumR <= 0 || sumL > 1.0 || sumR > 1.0 {
				t.Fatalf("%s @ %d: unexpected energy L=%g R=%g", name, rate, sumL, sumR)
			}

			fx, err := New(rate, l1, r1, 256)
			if err != nil {
				t.Fatalf("%s @ %d convolution.New: %v", name, rate, err)
			}
			inL := make([]float32, 256)
			inR := make([]float32, 256)
			inL[0], inR[0] = 0.5, 0.5
			if allocs := testing.AllocsPerRun(5, func() {
				for i := range inL {
					inL[i], inR[i] = fx.Process(inL[i], inR[i])
				}
			}); allocs != 0 {
				t.Fatalf("%s @ %d Process allocs = %v, want 0", name, rate, allocs)
			}
			fx.Reset()
		}
	}
	if _, _, err := SynthesizePreset("cathedral", 48000); err == nil {
		t.Fatal("expected unknown preset to error")
	}
	if _, _, err := SynthesizePreset("hall", 1000); err == nil {
		t.Fatal("expected invalid sample rate to error")
	}
}
