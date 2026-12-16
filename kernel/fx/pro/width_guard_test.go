package pro

import (
	"math"
	"testing"
)

func monoGuardWidth(t *testing.T, sampleRate int, guardDB float64) *Width {
	t.Helper()
	w, err := NewWidth(sampleRate, WidthParams{Enabled: true, Amount: 1, MonoGuardDB: guardDB})
	if err != nil {
		t.Fatalf("NewWidth(%d, MonoGuardDB %v): %v", sampleRate, guardDB, err)
	}
	return w
}

func TestWidthMonoGuardValidate(t *testing.T) {
	for _, guard := range []float64{0, 1, 6, 12} {
		p := WidthParams{Enabled: true, Amount: 1, MonoGuardDB: guard}
		if err := p.Validate(); err != nil {
			t.Errorf("MonoGuardDB %v: Validate = %v, want nil", guard, err)
		}
	}
	for _, guard := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -1, 0.5, 13} {
		p := WidthParams{Enabled: true, Amount: 1, MonoGuardDB: guard}
		if err := p.Validate(); err == nil {
			t.Errorf("MonoGuardDB %v: Validate = nil, want error", guard)
		}
		if _, err := NewWidth(48000, p); err == nil {
			t.Errorf("MonoGuardDB %v: NewWidth error = nil, want error", guard)
		}
	}
}

func TestWidthMonoGuardSettlesAndBypass(t *testing.T) {
	for _, sampleRate := range []int{44100, 48000, 96000} {
		bypass := monoGuardWidth(t, sampleRate, 0)
		if l, r := bypass.Process(0.75, -0.25); l != 0.75 || r != -0.25 {
			t.Errorf("%d Hz, MonoGuardDB 0: Process = (%v, %v), want (0.75, -0.25)", sampleRate, l, r)
		}
		w := monoGuardWidth(t, sampleRate, 3)
		var l, r float32
		for i := 0; i < sampleRate; i++ {
			l, r = w.Process(0.75, -0.25)
		}
		mid, side := float64((l+r)/2), float64((l-r)/2)
		if math.Abs(mid-0.25) > 1e-4 || math.Abs(side-0.25) > 0.01 {
			t.Errorf("%d Hz after 1s: mid = %v, side = %v, want mid near 0.25 and side within 0.01 of 0.25", sampleRate, mid, side)
		}
	}
}

func TestWidthMonoGuardFreshResetAllocs(t *testing.T) {
	for _, tc := range []struct {
		name string
		l, r float32
	}{{"centered", 0.5, 0.5}, {"narrow", 0.375, 0.125}} { // narrow: mid 0.25, side 0.125
		w := monoGuardWidth(t, 48000, 3)
		for i := 0; i < 48000; i++ {
			l, r := w.Process(tc.l, tc.r)
			if math.Abs(float64(l-tc.l)) > 1e-6 || math.Abs(float64(r-tc.r)) > 1e-6 {
				t.Errorf("%s fresh: Process = (%v, %v), want unchanged (%v, %v)", tc.name, l, r, tc.l, tc.r)
				break
			}
		}
	}
	w := monoGuardWidth(t, 48000, 3)
	for i := 0; i < 48000; i++ {
		w.Process(0.75, -0.25)
	}
	w.Reset()
	gotL, gotR := w.Process(0.75, -0.25)
	wantL, wantR := monoGuardWidth(t, 48000, 3).Process(0.75, -0.25)
	if math.Abs(float64(gotL-wantL)) > 1e-6 || math.Abs(float64(gotR-wantR)) > 1e-6 {
		t.Errorf("after Reset: Process = (%v, %v), want fresh (%v, %v)", gotL, gotR, wantL, wantR)
	}
	var l, r float32
	if allocs := testing.AllocsPerRun(100, func() { l, r = w.Process(0.75, -0.25) }); allocs != 0 {
		t.Errorf("Process allocations = %v, want 0 (last %v, %v)", allocs, l, r)
	}
}

// An anti-phase signal has no mid to recover. Don't mute it or let it
// leave subsequent narrow passages permanently narrowed.
func TestWidthMonoGuardFloorAndRecovery(t *testing.T) {
	w := monoGuardWidth(t, 48000, 2)
	prev := float32(1)
	for i := 0; i < 48000; i++ {
		l, r := w.Process(1, -1)
		if l != -r || l > prev || prev-l > .001 || l < .5 {
			t.Fatalf("frame %d, previous %v, got (%v, %v)", i, prev, l, r)
		}
		prev = l
	}
	if prev > .501 {
		t.Fatalf("side never settled: %v", prev)
	}
	for i := 0; i < 96000; i++ {
		w.Process(.5, .25)
	}
	if l, r := w.Process(.5, .25); math.Abs(float64(l-.5)) > .001 || math.Abs(float64(r-.25)) > .001 {
		t.Fatalf("width did not recover: %v, %v", l, r)
	}
}
