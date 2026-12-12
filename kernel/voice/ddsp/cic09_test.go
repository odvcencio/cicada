package ddsp

import "testing"

// NextFloatOversampled must advance the synth exactly once per output-frame
// pair (preserving pitch and the 64-frame control clock), return the linear
// midpoint of the previous and current output-rate samples on substep 0,
// and the current sample on substep 1, ignoring substep-1 controls.
func TestCIC09OversampledInterpolationAdvancesOncePerFrame(t *testing.T) {
	for _, rate := range []int{44_100, 48_000, 96_000} {
		ref, err := New(rate)
		if err != nil {
			t.Fatal(err)
		}
		over, err := New(rate)
		if err != nil {
			t.Fatal(err)
		}
		var prev float32
		for i := 0; i < 1000; i++ {
			f0 := float32(220 + (i/100)*37)
			loud := float32(0.2 + float32(i/100)*0.09)
			curr := ref.NextFloat(f0, loud)
			mid := over.NextFloatOversampled(f0, loud, 0)
			delta := curr - prev
			wantMid := prev + float32(delta*0.5)
			if mid != wantMid {
				t.Fatalf("rate=%d frame=%d midpoint=%g want %g (prev=%g curr=%g)", rate, i, mid, wantMid, prev, curr)
			}
			if second := over.NextFloatOversampled(9999, 0, 1); second != curr {
				t.Fatalf("rate=%d frame=%d substep1=%g want current %g", rate, i, second, curr)
			}
			prev = curr
		}
		over.Reset()
		if got := over.NextFloatOversampled(440, 0, 0); got != 0 {
			t.Fatalf("rate=%d after reset midpoint=%g want 0", rate, got)
		}
		if got := over.NextFloatOversampled(440, 1, 1); got != 0 {
			t.Fatalf("rate=%d after reset substep1=%g want 0", rate, got)
		}
	}
}
