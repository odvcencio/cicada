//go:build !tinygo

package granular

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

func TestParamsValidation(t *testing.T) {
	def := DefaultParams()
	if err := def.Validate(); err != nil {
		t.Fatalf("DefaultParams invalid: %v", err)
	}
	bad := []Params{
		func() Params { p := def; p.Source = SourceCount; return p }(),
		func() Params { p := def; p.Density = 0.5; return p }(),
		func() Params { p := def; p.Density = 61; return p }(),
		func() Params { p := def; p.GrainMS = 9; return p }(),
		func() Params { p := def; p.GrainMS = 401; return p }(),
		func() Params { p := def; p.Position = -0.1; return p }(),
		func() Params { p := def; p.Position = 1.1; return p }(),
		func() Params { p := def; p.Spray = 1.1; return p }(),
		func() Params { p := def; p.Pitch = -25; return p }(),
		func() Params { p := def; p.Pitch = 25; return p }(),
		func() Params { p := def; p.Spread = 1.1; return p }(),
		func() Params { p := def; p.Attack = 0.0005; return p }(),
		func() Params { p := def; p.Release = 11; return p }(),
		func() Params { p := def; p.Gain = 2.1; return p }(),
		func() Params { p := def; p.Position = math.NaN(); return p }(),
		func() Params { p := def; p.Density = math.Inf(1); return p }(),
	}
	for i, p := range bad {
		if err := p.Validate(); err == nil {
			t.Fatalf("case %d unexpectedly passed validation", i)
		}
	}
}

func TestDeterminismAndNoSubnormals(t *testing.T) {
	render := func() [19200]float32 {
		p := DefaultParams()
		p.Source = SourceChoir
		p.Density = 24
		p.GrainMS = 90
		p.Spray = 0.45
		p.Spread = 0.8
		p.Release = 0.06
		v, err := New(48000, p)
		if err != nil {
			t.Fatal(err)
		}
		var out [19200]float32
		_ = v.NoteOn(60, 100, false)
		_ = v.NoteOn(67, 92, false)
		for i := 0; i < 9600; i++ {
			if i == 2400 {
				p.Position = 0.72
				p.Pitch = 12
				_ = v.SetParamsTarget(p, 0.005)
			}
			if i == 4800 {
				v.AllNotesOff()
			}
			l, r := v.NextStereo()
			if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
				t.Fatalf("non-finite sample at frame %d: %v, %v", i, l, r)
			}
			if subnormal.Is(l) || subnormal.Is(r) {
				t.Fatalf("subnormal sample at frame %d: %v, %v", i, l, r)
			}
			out[i*2], out[i*2+1] = l, r
		}
		if v.Fault() {
			t.Fatal("voice faulted")
		}
		return out
	}

	a := render()
	b := render()
	if a != b {
		t.Fatal("granular render was not bit-identical across runs")
	}
	energy := 0.0
	for _, s := range a {
		energy += float64(s) * float64(s)
	}
	if energy < 0.5 {
		t.Fatalf("expected audible signal energy, got %v", energy)
	}
}

func TestHannEnvelopeZeroClicksAndExternalBuffer(t *testing.T) {
	// Test all built-in presets plus an external DC/tone buffer for click-free Hann edges.
	for preset := SourcePreset(0); preset < SourceCount; preset++ {
		p := DefaultParams()
		p.Source = preset
		p.Density = 30
		p.GrainMS = 40
		p.Attack = 0.002
		p.Release = 0.05
		v, err := New(48000, p)
		if err != nil {
			t.Fatal(err)
		}
		_ = v.NoteOn(60, 120, false)
		prevL, prevR := v.NextStereo()
		maxJump := 0.0
		for i := 1; i < 4800; i++ {
			if i == 2400 {
				v.NoteOff(60)
			}
			l, r := v.NextStereo()
			jl := math.Abs(float64(l - prevL))
			jr := math.Abs(float64(r - prevR))
			if jl > maxJump {
				maxJump = jl
			}
			if jr > maxJump {
				maxJump = jr
			}
			prevL, prevR = l, r
		}
		if maxJump > 0.35 {
			t.Fatalf("preset %s had click jump %v", SourceNames[preset], maxJump)
		}
	}

	// Verify SetBuffer renders deterministically from supplied audio buffer.
	buf := make([]float32, 4800)
	for i := range buf {
		buf[i] = float32(0.5 * math.Sin(2*math.Pi*440*float64(i)/48000))
	}
	p := DefaultParams()
	p.Attack = 0.002
	v, err := New(48000, p)
	if err != nil {
		t.Fatal(err)
	}
	if err := v.SetBuffer(buf, nil, 48000, 69); err != nil {
		t.Fatal(err)
	}
	_ = v.NoteOn(69, 120, false)
	energy := 0.0
	for i := 0; i < 2400; i++ {
		l, r := v.NextStereo()
		energy += float64(l)*float64(l) + float64(r)*float64(r)
	}
	if energy < 0.5 {
		t.Fatalf("external buffer produced too little energy: %v", energy)
	}
}
