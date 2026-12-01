package pro

import (
	"math"
	"testing"
)

func TestMultibandParamsAndRates(t *testing.T) {
	p := DefaultMultibandParams()
	p.Enabled = true
	if err := p.Validate(); err != nil {
		t.Fatalf("default params invalid: %v", err)
	}
	if _, err := NewMultiband(0, p); err != ErrSampleRate {
		t.Fatalf("rate=0: got %v, want ErrSampleRate", err)
	}
	if _, err := NewMultiband(48000, MultibandParams{
		LowXover: 2000, HighXover: 1500, Ratio: 4, AttackMs: 5, ReleaseMs: 100, Mix: 1,
	}); err != ErrParams {
		t.Fatalf("low_xover >= high_xover: got %v, want ErrParams", err)
	}
	bad := p
	bad.Ratio = math.NaN()
	if _, err := NewMultiband(48000, bad); err != ErrParams {
		t.Fatalf("NaN ratio: got %v, want ErrParams", err)
	}
}

func TestMultibandDisabledAndMixZeroBypass(t *testing.T) {
	p := DefaultMultibandParams()
	m, err := NewMultiband(48000, p)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 64 {
		inL := float32(math.Sin(float64(i) * 0.13))
		inR := float32(math.Cos(float64(i) * 0.21))
		outL, outR := m.Process(inL, inR)
		if outL != inL || outR != inR {
			t.Fatalf("disabled altered sample %d: (%v,%v) != (%v,%v)", i, outL, outR, inL, inR)
		}
	}

	p.Enabled = true
	p.Mix = 0
	m, err = NewMultiband(48000, p)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 64 {
		inL := float32(math.Sin(float64(i) * 0.17))
		inR := float32(math.Cos(float64(i) * 0.09))
		outL, outR := m.Process(inL, inR)
		if outL != inL || outR != inR {
			t.Fatalf("mix=0 altered sample %d: (%v,%v) != (%v,%v)", i, outL, outR, inL, inR)
		}
	}
}

func TestMultibandLR4UnityCrossoverMagnitude(t *testing.T) {
	p := DefaultMultibandParams()
	p.Enabled = true
	p.Ratio = 1
	p.Upward = 0
	p.Mix = 1

	const rate = 48000
	freqs := []float64{30, 90, 180, 450, 1000, 2800, 6000, 12000}
	for _, f := range freqs {
		m, err := NewMultiband(rate, p)
		if err != nil {
			t.Fatal(err)
		}
		var inEnergy, outEnergy float64
		const total = 4800
		const measureStart = 2400
		w := 2 * math.Pi * f / rate
		for i := range total {
			x := float32(0.5 * math.Sin(w*float64(i)))
			yL, yR := m.Process(x, -x)
			if math.Abs(float64(yL+yR)) > 1e-5 {
				t.Fatalf("freq=%.1f symmetric L/R mismatch: yL=%v yR=%v", f, yL, yR)
			}
			if i >= measureStart {
				inEnergy += float64(x) * float64(x)
				outEnergy += float64(yL) * float64(yL)
			}
		}
		gainDB := 10 * math.Log10(outEnergy/inEnergy)
		if math.Abs(gainDB) > 0.05 {
			t.Fatalf("crossover not unity at %.1f Hz: gain=%.4f dB", f, gainDB)
		}
	}
}

func TestMultibandDownwardAndUpwardOTT(t *testing.T) {
	const rate = 48000
	// Downward compression on loud mid tone.
	p := DefaultMultibandParams()
	p.Enabled = true
	p.MidThresh = -20
	p.Ratio = 8
	p.Upward = 0
	p.AttackMs = 1
	p.ReleaseMs = 50
	mDown, err := NewMultiband(rate, p)
	if err != nil {
		t.Fatal(err)
	}
	var inPeak, outPeak float64
	w := 2 * math.Pi * 1000 / rate
	for i := range 2400 {
		x := float32(0.8 * math.Sin(w*float64(i)))
		yL, _ := mDown.Process(x, x)
		if i >= 1200 {
			if a := math.Abs(float64(x)); a > inPeak {
				inPeak = a
			}
			if a := math.Abs(float64(yL)); a > outPeak {
				outPeak = a
			}
		}
	}
	if outPeak >= inPeak*0.5 {
		t.Fatalf("expected strong downward compression: inPeak=%.4f outPeak=%.4f", inPeak, outPeak)
	}

	// Upward boost on quiet mid tone (around -40 dB = 0.01 amplitude).
	pUp := p
	pUp.MidThresh = -18
	pUp.Ratio = 4
	pUp.Upward = 1
	mUp, err := NewMultiband(rate, pUp)
	if err != nil {
		t.Fatal(err)
	}
	var quietIn, quietOut float64
	for i := range 2400 {
		x := float32(0.01 * math.Sin(w*float64(i)))
		yL, _ := mUp.Process(x, x)
		if i >= 1200 {
			quietIn += float64(x) * float64(x)
			quietOut += float64(yL) * float64(yL)
		}
	}
	boostDB := 10 * math.Log10(quietOut/quietIn)
	if boostDB < 6.0 {
		t.Fatalf("expected upward OTT boost >= 6 dB on -40dB tone, got %.2f dB", boostDB)
	}
}

func TestMultibandZeroSubnormalsFaultAndDeterminism(t *testing.T) {
	p := DefaultMultibandParams()
	p.Enabled = true
	p.LowGain = 3
	p.HighGain = 2

	run := func() [][2]uint32 {
		m, err := NewMultiband(44100, p)
		if err != nil {
			t.Fatal(err)
		}
		out := make([][2]uint32, 1024)
		for i := range 512 {
			x := float32(0.4*math.Sin(float64(i)*0.07) + 0.2*math.Sin(float64(i)*0.45))
			yL, yR := m.Process(x, -0.5*x)
			out[i] = [2]uint32{math.Float32bits(yL), math.Float32bits(yR)}
		}
		for i := 512; i < 1024; i++ {
			yL, yR := m.Process(0, 0)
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

	m, err := NewMultiband(48000, p)
	if err != nil {
		t.Fatal(err)
	}
	yL, yR := m.Process(float32(math.NaN()), 0)
	if !m.Fault() || yL != 0 || yR != 0 {
		t.Fatalf("expected fault on NaN: fault=%v out=(%v,%v)", m.Fault(), yL, yR)
	}
	m.Reset()
	if m.Fault() || !m.Silent() {
		t.Fatalf("Reset did not clear fault/state: fault=%v silent=%v", m.Fault(), m.Silent())
	}
}
