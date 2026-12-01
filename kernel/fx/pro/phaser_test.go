package pro

import (
	"math"
	"testing"
)

func TestPhaserParamsAndRates(t *testing.T) {
	p := DefaultPhaserParams()
	p.Enabled = true
	if err := p.Validate(); err != nil {
		t.Fatalf("default params invalid: %v", err)
	}
	if _, err := NewPhaser(0, p); err != ErrSampleRate {
		t.Fatalf("rate=0: got %v, want ErrSampleRate", err)
	}
	for _, stages := range []int{4, 6, 8} {
		q := p
		q.Stages = stages
		if _, err := NewPhaser(48000, q); err != nil {
			t.Fatalf("stages=%d rejected: %v", stages, err)
		}
	}
	for _, badStages := range []int{0, 2, 5, 10} {
		q := p
		q.Stages = badStages
		if _, err := NewPhaser(48000, q); err != ErrParams {
			t.Fatalf("stages=%d: got %v, want ErrParams", badStages, err)
		}
	}
	bad := p
	bad.Feedback = 0.95
	if _, err := NewPhaser(48000, bad); err != ErrParams {
		t.Fatalf("feedback=0.95: got %v, want ErrParams", err)
	}
}

func TestPhaserDisabledAndMixZeroBypass(t *testing.T) {
	p := DefaultPhaserParams()
	ph, err := NewPhaser(48000, p)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 64 {
		inL := float32(math.Sin(float64(i) * 0.13))
		inR := float32(math.Cos(float64(i) * 0.21))
		outL, outR := ph.Process(inL, inR)
		if outL != inL || outR != inR {
			t.Fatalf("disabled altered sample %d: (%v,%v) != (%v,%v)", i, outL, outR, inL, inR)
		}
	}

	p.Enabled = true
	p.Mix = 0
	ph, err = NewPhaser(48000, p)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 64 {
		inL := float32(math.Sin(float64(i) * 0.19))
		inR := float32(math.Cos(float64(i) * 0.11))
		outL, outR := ph.Process(inL, inR)
		if outL != inL || outR != inR {
			t.Fatalf("mix=0 altered sample %d: (%v,%v) != (%v,%v)", i, outL, outR, inL, inR)
		}
	}
}

func TestPhaserSweepNotchAndStereoWidth(t *testing.T) {
	p := DefaultPhaserParams()
	p.Enabled = true
	p.RateHz = 1.5
	p.Depth = 0.9
	p.CenterHz = 1000
	p.Feedback = 0.6
	p.Stereo = 1.0
	p.Mix = 1.0

	ph, err := NewPhaser(48000, p)
	if err != nil {
		t.Fatal(err)
	}
	var stereoDiff float64
	var minWindow, maxWindow float64 = math.MaxFloat64, 0
	var winEnergy float64
	w := 2 * math.Pi * 1000 / 48000
	for i := range 24000 {
		x := float32(0.5 * math.Sin(w*float64(i)))
		yL, yR := ph.Process(x, x)
		stereoDiff += math.Abs(float64(yL - yR))
		winEnergy += float64(yL) * float64(yL)
		if (i+1)%600 == 0 {
			if winEnergy < minWindow {
				minWindow = winEnergy
			}
			if winEnergy > maxWindow {
				maxWindow = winEnergy
			}
			winEnergy = 0
		}
	}
	if stereoDiff < 50 {
		t.Fatalf("expected strong stereo modulation difference on mono input, got %.2f", stereoDiff)
	}
	if maxWindow <= minWindow*3 {
		t.Fatalf("expected swept phaser notch modulation: minWindow=%.4f maxWindow=%.4f", minWindow, maxWindow)
	}
}

func TestPhaserZeroSubnormalsFaultAndDeterminism(t *testing.T) {
	p := DefaultPhaserParams()
	p.Enabled = true
	p.Stages = 8
	p.Feedback = -0.7

	run := func() [][2]uint32 {
		ph, err := NewPhaser(44100, p)
		if err != nil {
			t.Fatal(err)
		}
		out := make([][2]uint32, 1024)
		for i := range 512 {
			x := float32(0.5 * math.Sin(float64(i)*0.11))
			yL, yR := ph.Process(x, x*0.7)
			out[i] = [2]uint32{math.Float32bits(yL), math.Float32bits(yR)}
		}
		for i := 512; i < 1024; i++ {
			yL, yR := ph.Process(0, 0)
			if (yL != 0 && math.Abs(float64(yL)) < 1e-37) || (yR != 0 && math.Abs(float64(yR)) < 1e-37) {
				t.Fatalf("subnormal output at %d: %v, %v", i, yL, yR)
			}
			out[i] = [2]uint32{math.Float32bits(yL), math.Float32bits(yR)}
		}
		return out
	}
	a := run()
	b := run()
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("non-deterministic sample %d: %x vs %x", i, a[i], b[i])
		}
	}

	ph, err := NewPhaser(48000, p)
	if err != nil {
		t.Fatal(err)
	}
	yL, yR := ph.Process(float32(math.NaN()), 0)
	if !ph.Fault() || yL != 0 || yR != 0 {
		t.Fatalf("expected fault on NaN: fault=%v out=(%v,%v)", ph.Fault(), yL, yR)
	}
	ph.Reset()
	if ph.Fault() || !ph.Silent() {
		t.Fatalf("Reset did not clear fault/state: fault=%v silent=%v", ph.Fault(), ph.Silent())
	}
}
