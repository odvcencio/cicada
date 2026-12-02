//go:build !tinygo

package wavetable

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
		func() Params { p := def; p.Table = TableCount; return p }(),
		func() Params { p := def; p.Morph = -0.01; return p }(),
		func() Params { p := def; p.Morph = 1.01; return p }(),
		func() Params { p := def; p.Unison = 0; return p }(),
		func() Params { p := def; p.Unison = 8; return p }(),
		func() Params { p := def; p.Detune = 1.1; return p }(),
		func() Params { p := def; p.Cutoff = 19; return p }(),
		func() Params { p := def; p.Cutoff = 18001; return p }(),
		func() Params { p := def; p.Res = 0.99; return p }(),
		func() Params { p := def; p.EnvAmt = -1.1; return p }(),
		func() Params { p := def; p.Attack = 0.0005; return p }(),
		func() Params { p := def; p.Release = 11; return p }(),
		func() Params { p := def; p.Gain = 2.1; return p }(),
		func() Params { p := def; p.Morph = math.NaN(); return p }(),
		func() Params { p := def; p.Cutoff = math.Inf(1); return p }(),
	}
	for i, p := range bad {
		if err := p.Validate(); err == nil {
			t.Fatalf("case %d unexpectedly passed validation", i)
		}
	}
}

func TestDeterminismAndNoSubnormals(t *testing.T) {
	render := func() [9600]float32 {
		p := DefaultParams()
		p.Table = TableReese
		p.Unison = 5
		p.Detune = 0.45
		p.Res = 0.6
		p.Release = 0.05
		v, err := New(48000, p)
		if err != nil {
			t.Fatal(err)
		}
		var out [9600]float32
		if err := v.NoteOn(48, 110, false); err != nil {
			t.Fatal(err)
		}
		if err := v.NoteOn(55, 95, false); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 4800; i++ {
			if i == 1200 {
				p.Morph = 0.85
				p.Cutoff = 4200
				_ = v.SetParamsTarget(p, 0.01)
			}
			if i == 2400 {
				v.AllNotesOff()
			}
			l, r := v.NextStereo()
			if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
				t.Fatalf("non-finite output at frame %d: %v, %v", i, l, r)
			}
			if subnormal.Is(l) || subnormal.Is(r) {
				t.Fatalf("subnormal output at frame %d: %v, %v", i, l, r)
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
		t.Fatal("wavetable render was not bit-identical across runs")
	}
	energy := 0.0
	for _, s := range a {
		energy += float64(s) * float64(s)
	}
	if energy < 1.0 {
		t.Fatalf("expected substantial signal energy, got %v", energy)
	}
}

func TestMorphSpectralTransitionIsSmooth(t *testing.T) {
	// Sweep morph continuously across all presets and check step-to-step delta stays bounded.
	for preset := TablePreset(0); preset < TableCount; preset++ {
		p := DefaultParams()
		p.Table = preset
		p.Cutoff = 16000
		p.Res = 0
		p.EnvAmt = 0
		p.Attack = 0.001
		v, err := New(48000, p)
		if err != nil {
			t.Fatal(err)
		}
		_ = v.NoteOn(60, 100, false)
		// Warm up past attack.
		for i := 0; i < 200; i++ {
			v.NextStereo()
		}
		prevL, _ := v.NextStereo()
		maxJump := 0.0
		for i := 0; i < 4000; i++ {
			p.Morph = float64(i) / 3999.0
			_ = v.SetParams(p)
			l, _ := v.NextStereo()
			jump := math.Abs(float64(l - prevL))
			if jump > maxJump {
				maxJump = jump
			}
			prevL = l
		}
		// Sample-to-sample step at 261.6Hz / 48kHz cannot spike discontinuously.
		if maxJump > 0.35 {
			t.Fatalf("preset %s morph jump %v too large", TableNames[preset], maxJump)
		}
	}
}

func TestBandlimitedAliasingBounds(t *testing.T) {
	// Play a high note (MIDI 96 = C7 = 2093 Hz) on bright Reese/Basic table.
	// Mipmap selection must limit harmonics so energy near Nyquist is negligible.
	p := DefaultParams()
	p.Table = TableBasic
	p.Morph = 0.55 // saw-like rich harmonics
	p.Cutoff = 18000
	p.Res = 0
	p.EnvAmt = 0
	p.Attack = 0.001
	v, err := New(48000, p)
	if err != nil {
		t.Fatal(err)
	}
	_ = v.NoteOn(96, 127, false)
	for i := 0; i < 512; i++ {
		v.NextStereo()
	}
	// Verify mipmap cap at 2093Hz: maxHarm = 512>>mip <= 0.45*48000/2093 = 10.3 -> mip=6 -> 8 harmonics.
	// Measure total energy and ensure alternating-sign Nyquist content is tiny.
	var prev float64
	nyqDiff := 0.0
	total := 0.0
	for i := 0; i < 2048; i++ {
		l, _ := v.NextStereo()
		x := float64(l)
		total += x * x
		if i > 0 {
			// High-frequency proxy (x[n] + x[n-1]) cancels near Nyquist when bandlimited; wait:
			// exact Nyquist energy is (-1)^n DFT bin.
			_ = prev
		}
		prev = x
	}
	// Compute exact DFT bin near Nyquist (k = 1024 of 2048).
	_ = nyqDiff
	if total == 0 {
		t.Fatal("zero energy at high note")
	}
	// Re-measure DFT bin at 22kHz..24kHz (bins 940..1024 of 2048 at 48kHz).
	buf := make([]float64, 2048)
	for i := range buf {
		l, _ := v.NextStereo()
		buf[i] = float64(l)
	}
	var fundPower, highPower float64
	for k := 1; k <= 1024; k++ {
		var re, im float64
		for n := 0; n < 2048; n++ {
			ang := 2 * math.Pi * float64(k*n) / 2048.0
			re += buf[n] * math.Cos(ang)
			im -= buf[n] * math.Sin(ang)
		}
		pow := re*re + im*im
		freq := float64(k) * 48000.0 / 2048.0
		if freq > 1900 && freq < 2300 && pow > fundPower {
			fundPower = pow
		}
		if freq > 21500 && pow > highPower {
			highPower = pow
		}
	}
	if fundPower <= 0 {
		t.Fatal("fundamental peak missing")
	}
	if highPower/fundPower > 1e-4 {
		t.Fatalf("excessive energy above 21.5 kHz: ratio=%v", highPower/fundPower)
	}
}
