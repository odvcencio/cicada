//go:build !tinygo

package fx

import (
	"math"
	"testing"
)

func TestCompRangeNative(t *testing.T) {
	valid := func(mutate func(*CompParams)) bool {
		p := DefaultCompParams()
		mutate(&p)
		return p.Validate() == nil
	}
	for name, c := range map[string]struct {
		in, out func(*CompParams)
	}{
		"threshold": {func(p *CompParams) { p.Threshold = -60 }, func(p *CompParams) { p.Threshold = -60.1 }},
		"ratio":     {func(p *CompParams) { p.Ratio = 100 }, func(p *CompParams) { p.Ratio = 100.1 }},
		"attack":    {func(p *CompParams) { p.AttackMs = .01 }, func(p *CompParams) { p.AttackMs = .009 }},
	} {
		if !valid(c.in) {
			t.Errorf("%s at its native limit is refused", name)
		}
		if valid(c.out) {
			t.Errorf("%s just outside its native limit is accepted", name)
		}
	}
	// The other limits did not move.
	for name, mutate := range map[string]func(*CompParams){
		"threshold above 0": func(p *CompParams) { p.Threshold = .1 },
		"ratio under 1":     func(p *CompParams) { p.Ratio = .99 },
		"attack over 100":   func(p *CompParams) { p.AttackMs = 100.1 },
	} {
		if valid(mutate) {
			t.Errorf("%s is accepted", name)
		}
	}
	lo, hi, attack := CompLimits()
	if lo != -60 || hi != 100 || attack != .01 || compThresholdMin != -60 || compRatioMax != 100 || compAttackMinMs != float64(float32(.01)) {
		t.Fatal("native limits are not -60 dB, 100 and 0.01 ms")
	}
}

// steadyReduction feeds a 1 kHz sine of the given peak level (dBFS) through a
// hard-knee peak-detector compressor and returns the settled gain reduction.
// The one-millisecond peak hold spans a whole period of 1 kHz, so the detector
// reads the sine's peak.
func steadyReduction(t *testing.T, thresholdDB, ratio, peakDB float64) float64 {
	t.Helper()
	c, err := NewCompressor(48_000)
	if err != nil {
		t.Fatal(err)
	}
	p := DefaultCompParams()
	p.Threshold, p.Ratio, p.Knee = thresholdDB, ratio, 0
	p.AttackMs, p.ReleaseMs, p.MakeupAuto, p.MakeupDB = .01, 10, false, 0
	if err := c.SetParams(p); err != nil {
		t.Fatal(err)
	}
	c.Reset()
	amp := math.Pow(10, peakDB/20)
	var sum float64
	var n int
	for i := 0; i < 48_000; i++ {
		x := float32(amp * math.Sin(2*math.Pi*1000*float64(i)/48_000))
		c.Process(x, x)
		if i >= 24_000 {
			sum += c.GainReductionDB()
			n++
		}
	}
	return sum / float64(n)
}

func TestCompSteadyReductionAtMinus45(t *testing.T) {
	// 39 dB over the threshold at 12:1 reduces 39 * (1 - 1/12) = 35.75 dB.
	if got := steadyReduction(t, -45, 12, -6); math.Abs(got-35.75) > .1 {
		t.Fatalf("reduction %.3f dB, want 35.75 within 0.1", got)
	}
}

func TestCompRatio100(t *testing.T) {
	// 39 dB over the threshold at 100:1 reduces 39 * 0.99 = 38.61 dB.
	if got := steadyReduction(t, -45, 100, -6); math.Abs(got-38.61) > .1 {
		t.Fatalf("reduction %.3f dB, want 38.61 within 0.1", got)
	}
}

func TestCompInstantAttackSettles(t *testing.T) {
	// 24 dB over at 20:1 is 22.8 dB. After four frames (83 us) a 0.01 ms
	// attack has covered 99.98% of it; a 0.1 ms attack, 36%.
	reduction := func(attackMs float64) float64 {
		c, _ := NewCompressor(48_000)
		p := DefaultCompParams()
		p.Threshold, p.Ratio, p.Knee, p.AttackMs, p.MakeupAuto = -30, 20, 0, attackMs, false
		if err := c.SetParams(p); err != nil {
			t.Fatal(err)
		}
		c.Reset()
		x := float32(math.Pow(10, -6.0/20))
		for i := 0; i < 4; i++ {
			c.Process(x, x)
		}
		return c.GainReductionDB()
	}
	if got := reduction(.01); math.Abs(got-22.8) > .5 {
		t.Fatalf("0.01 ms attack: reduction after 4 frames = %.3f dB, want 22.8 within 0.5", got)
	}
	if got := reduction(.1); got > 22.8*.7 {
		t.Fatalf("0.1 ms attack: reduction after 4 frames = %.3f dB, want under 16 (a slower attack)", got)
	}
}

func TestCompPortableLimitsAreTheOldOnes(t *testing.T) {
	if CompPortableThresholdMinDB != -40 || CompPortableRatioMax != 20 || CompPortableAttackMinMs != .1 {
		t.Fatal("portable limits are not -40 dB, 20 and 0.1 ms")
	}
}

// Automatic makeup is capped at 24 dB, the limit of a written makeup: at
// -60 dB and 100:1 the formula gives 29.7 dB. The old ranges top out at 19 dB
// (-40 dB, 20:1), which the cap leaves alone.
func TestAutoMakeupIsCappedAt24dB(t *testing.T) {
	for _, tc := range []struct{ threshold, ratio, want float64 }{
		{-60, 100, 24}, {-60, 20, 24}, {-50, 100, 24}, {-40, 20, 19}, {-18, 4, 6.75}, {-45, 12, 20.625},
	} {
		c, _ := NewCompressor(48_000)
		p := DefaultCompParams()
		p.Threshold, p.Ratio, p.MakeupAuto = tc.threshold, tc.ratio, true
		if err := c.SetParams(p); err != nil {
			t.Fatal(err)
		}
		if got := c.targetMakeup; math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("threshold %g, ratio %g: automatic makeup %g dB, want %g", tc.threshold, tc.ratio, got, tc.want)
		}
	}
	// A -66 dBFS signal under that compressor comes out at most 24 dB louder.
	c, _ := NewCompressor(48_000)
	p := DefaultCompParams()
	p.Threshold, p.Ratio, p.Knee, p.MakeupAuto = -60, 100, 0, true
	c.SetParams(p)
	c.Reset()
	in := float32(math.Pow(10, -66.0/20))
	var out float32
	for i := 0; i < 4800; i++ {
		out, _ = c.Process(in, in)
	}
	if gain := 20 * math.Log10(float64(out/in)); gain > 24.05 {
		t.Errorf("a quiet signal gained %.2f dB, want at most 24", gain)
	}
}
