//go:build !tinygo

package fx

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

func TestCompStudioEnumsAndValidation(t *testing.T) {
	if !CompStudioEnabled {
		t.Fatal("CompStudioEnabled should be true in native builds")
	}
	for ch := CompCharacter(0); ch < CompCharacterCount; ch++ {
		name := ch.String()
		got, ok := ParseCompCharacter(name)
		if !ok || got != ch {
			t.Fatalf("ParseCompCharacter(%q) = (%v, %v), want (%v, true)", name, got, ok, ch)
		}
	}
	if _, ok := ParseCompCharacter("invalid"); ok {
		t.Fatal("ParseCompCharacter accepted invalid name")
	}
	if got := CompCharacterCount.String(); got != "unknown" {
		t.Fatalf("out-of-range character String() = %q, want unknown", got)
	}

	def := DefaultCompStudioParams()
	if !def.IsLegacy() {
		t.Fatalf("DefaultCompStudioParams().IsLegacy() = false: %+v", def)
	}
	if err := def.Validate(); err != nil {
		t.Fatalf("DefaultCompStudioParams().Validate() = %v", err)
	}

	nonLegacy := []CompStudioParams{
		{Character: CompVCA},
		{Character: CompOpto},
		{Character: CompFET},
		{Character: CompClean, SCHighpassHz: 80},
		{Character: CompClean, Warmth: 0.25},
	}
	for _, p := range nonLegacy {
		if p.IsLegacy() {
			t.Fatalf("expected non-legacy for %+v", p)
		}
		if err := p.Validate(); err != nil {
			t.Fatalf("unexpected validation error for %+v: %v", p, err)
		}
	}

	bad := []CompStudioParams{
		{Character: CompCharacterCount},
		{SCHighpassHz: -0.1},
		{SCHighpassHz: 300.1},
		{SCHighpassHz: math.NaN()},
		{SCHighpassHz: math.Inf(1)},
		{Warmth: -0.01},
		{Warmth: 1.01},
		{Warmth: math.NaN()},
	}
	c, err := NewCompressor(48_000)
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range bad {
		if err := c.SetStudio(p); err == nil {
			t.Fatalf("case %d accepted invalid CompStudioParams %+v", i, p)
		}
	}
}

func TestCompStudioLegacyBitIdentity(t *testing.T) {
	for _, rate := range []int{44_100, 48_000, 96_000} {
		for _, detect := range []CompDetector{PeakDetector, RMSDetector} {
			for _, sidechain := range []bool{false, true} {
				a, err := NewCompressor(rate)
				if err != nil {
					t.Fatal(err)
				}
				b, err := NewCompressor(rate)
				if err != nil {
					t.Fatal(err)
				}
				c, err := NewCompressor(rate)
				if err != nil {
					t.Fatal(err)
				}

				p := DefaultCompParams()
				p.Detect = detect
				p.Threshold = -20
				p.Ratio = 5
				p.Knee = 6
				p.AttackMs = 5
				p.ReleaseMs = 80
				p.Mix = 0.85

				if err := a.SetParams(p); err != nil {
					t.Fatal(err)
				}
				if err := b.SetParams(p); err != nil {
					t.Fatal(err)
				}
				if err := c.SetParams(p); err != nil {
					t.Fatal(err)
				}

				// b explicitly sets legacy studio defaults.
				if err := b.SetStudio(DefaultCompStudioParams()); err != nil {
					t.Fatal(err)
				}
				// c enables studio, runs audio, then reverts to legacy and resets.
				if err := c.SetStudio(CompStudioParams{Character: CompVCA, SCHighpassHz: 120, Warmth: 0.6}); err != nil {
					t.Fatal(err)
				}
				for i := 0; i < 512; i++ {
					c.Process(0.5, -0.4)
				}
				if err := c.SetStudio(DefaultCompStudioParams()); err != nil {
					t.Fatal(err)
				}

				a.Reset()
				b.Reset()
				c.Reset()

				for i := 0; i < 12_000; i++ {
					if i == 6_000 {
						p2 := p
						p2.Threshold = -14
						p2.Ratio = 8
						p2.Mix = 0.6
						_ = a.SetParams(p2)
						_ = b.SetParams(p2)
						_ = c.SetParams(p2)
					}
					inL := float32(0.7 * detmath.Sin(2*math.Pi*110*float64(i)/float64(rate)))
					inR := float32(0.6 * detmath.Sin(2*math.Pi*165*float64(i)/float64(rate)))
					if i >= 4000 && i < 5000 {
						inL, inR = 0, 0
					}
					var al, ar, bl, br, cl, cr float32
					if sidechain {
						sL := float32(0.8 * detmath.Sin(2*math.Pi*220*float64(i)/float64(rate)))
						sR := -sL
						al, ar = a.ProcessSidechain(inL, inR, sL, sR)
						bl, br = b.ProcessSidechain(inL, inR, sL, sR)
						cl, cr = c.ProcessSidechain(inL, inR, sL, sR)
					} else {
						al, ar = a.Process(inL, inR)
						bl, br = b.Process(inL, inR)
						cl, cr = c.Process(inL, inR)
					}
					if math.Float32bits(al) != math.Float32bits(bl) || math.Float32bits(ar) != math.Float32bits(br) {
						t.Fatalf("rate=%d detect=%d sc=%v frame=%d default-studio mismatch: (%x,%x) vs (%x,%x)",
							rate, detect, sidechain, i, math.Float32bits(al), math.Float32bits(ar), math.Float32bits(bl), math.Float32bits(br))
					}
					if math.Float32bits(al) != math.Float32bits(cl) || math.Float32bits(ar) != math.Float32bits(cr) {
						t.Fatalf("rate=%d detect=%d sc=%v frame=%d reverted-studio mismatch: (%x,%x) vs (%x,%x)",
							rate, detect, sidechain, i, math.Float32bits(al), math.Float32bits(ar), math.Float32bits(cl), math.Float32bits(cr))
					}
				}
			}
		}
	}
}

func TestCompStudioCharactersFiniteAllocFreeAndResetDeterminism(t *testing.T) {
	configs := []CompStudioParams{
		{Character: CompClean, SCHighpassHz: 100, Warmth: 0.4},
		{Character: CompVCA, SCHighpassHz: 90, Warmth: 0.35},
		{Character: CompOpto, SCHighpassHz: 60, Warmth: 0.5},
		{Character: CompFET, SCHighpassHz: 120, Warmth: 0.7},
	}
	for _, rate := range []int{44_100, 48_000, 96_000} {
		for _, sp := range configs {
			render := func(c *Compressor) [2][4096]float32 {
				var out [2][4096]float32
				for i := range 4096 {
					var inL, inR float32
					if i < 2048 {
						inL = float32(0.75 * detmath.Sin(2*math.Pi*220*float64(i)/float64(rate)))
						inR = float32(0.65 * detmath.Sin(2*math.Pi*330*float64(i)/float64(rate)))
					}
					l, r := c.Process(inL, inR)
					if !finite(float64(l)) || !finite(float64(r)) {
						t.Fatalf("rate=%d char=%s frame=%d nonfinite (%g,%g)", rate, sp.Character, i, l, r)
					}
					if subnormal.Is(l) || subnormal.Is(r) {
						t.Fatalf("rate=%d char=%s frame=%d subnormal (%g,%g)", rate, sp.Character, i, l, r)
					}
					if math.Abs(float64(l)) > 4 || math.Abs(float64(r)) > 4 {
						t.Fatalf("rate=%d char=%s frame=%d out of bounds (%g,%g)", rate, sp.Character, i, l, r)
					}
					out[0][i], out[1][i] = l, r
				}
				if c.Fault() {
					t.Fatalf("rate=%d char=%s faulted", rate, sp.Character)
				}
				return out
			}

			c1, err := NewCompressor(rate)
			if err != nil {
				t.Fatal(err)
			}
			c2, err := NewCompressor(rate)
			if err != nil {
				t.Fatal(err)
			}
			p := DefaultCompParams()
			p.Threshold = -18
			p.Ratio = 4
			if err := c1.SetParams(p); err != nil {
				t.Fatal(err)
			}
			if err := c1.SetStudio(sp); err != nil {
				t.Fatal(err)
			}
			// Reverse setup order on c2 to prove order-independence after Reset.
			if err := c2.SetStudio(sp); err != nil {
				t.Fatal(err)
			}
			if err := c2.SetParams(p); err != nil {
				t.Fatal(err)
			}
			c1.Reset()
			c2.Reset()

			out1 := render(c1)
			out2 := render(c2)
			for i := range 4096 {
				if math.Float32bits(out1[0][i]) != math.Float32bits(out2[0][i]) ||
					math.Float32bits(out1[1][i]) != math.Float32bits(out2[1][i]) {
					t.Fatalf("rate=%d char=%s frame=%d nondeterministic across instances", rate, sp.Character, i)
				}
			}

			// Reset determinism on same instance.
			c1.Reset()
			out3 := render(c1)
			for i := range 4096 {
				if math.Float32bits(out1[0][i]) != math.Float32bits(out3[0][i]) ||
					math.Float32bits(out1[1][i]) != math.Float32bits(out3[1][i]) {
					t.Fatalf("rate=%d char=%s frame=%d Reset() nondeterministic", rate, sp.Character, i)
				}
			}
		}
	}

	// Zero allocations on hot audio & control paths.
	c, _ := NewCompressor(48_000)
	p := DefaultCompParams()
	sp := CompStudioParams{Character: CompOpto, SCHighpassHz: 110, Warmth: 0.6}
	_ = c.SetParams(p)
	_ = c.SetStudio(sp)
	c.Reset()
	if allocs := testing.AllocsPerRun(1_000, func() { c.Process(0.4, -0.35) }); allocs != 0 {
		t.Fatalf("studio Process allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(1_000, func() { c.ProcessSidechain(0.4, -0.35, 0.5, -0.5) }); allocs != 0 {
		t.Fatalf("studio ProcessSidechain allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { _ = c.SetStudio(sp) }); allocs != 0 {
		t.Fatalf("SetStudio allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { _ = c.SetParams(p) }); allocs != 0 {
		t.Fatalf("SetParams in studio mode allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { c.Reset() }); allocs != 0 {
		t.Fatalf("Reset in studio mode allocated %g", allocs)
	}
}

func TestCompStudioSidechainHPFReducesSubBassPumping(t *testing.T) {
	const rate = 48_000
	measure := func(hpHz float64) (avgGR, midAmp float64) {
		c, err := NewCompressor(rate)
		if err != nil {
			t.Fatal(err)
		}
		p := DefaultCompParams()
		p.Threshold = -20
		p.Ratio = 8
		p.Knee = 2
		p.AttackMs = 2
		p.ReleaseMs = 60
		p.MakeupAuto = false
		p.MakeupDB = 0
		if err := c.SetParams(p); err != nil {
			t.Fatal(err)
		}
		if err := c.SetStudio(CompStudioParams{Character: CompVCA, SCHighpassHz: hpHz, Warmth: 0}); err != nil {
			t.Fatal(err)
		}
		c.Reset()

		const total = 24_000
		const start = 12_000
		var grSum, re, im float64
		for i := 0; i < total; i++ {
			// Heavy 45 Hz sub-bass + quiet 1 kHz mid-range tone.
			sub := 0.72 * detmath.Sin(2*math.Pi*45*float64(i)/rate)
			mid := 0.08 * detmath.Sin(2*math.Pi*1000*float64(i)/rate)
			in := float32(sub + mid)
			outL, _ := c.Process(in, in)
			if i >= start {
				grSum += c.GainReductionDB()
				ang := 2 * math.Pi * 1000 * float64(i) / rate
				s, cs := detmath.Sincos(ang)
				re += float64(outL) * cs
				im += float64(outL) * s
			}
		}
		n := float64(total - start)
		return grSum / n, 2 * math.Sqrt(re*re+im*im) / n
	}

	gr0, mid0 := measure(0)
	gr90, mid90 := measure(90)
	gr180, mid180 := measure(180)
	t.Logf("sub-bass pumping: hp=0Hz GR=%.2fdB mid=%.4f | hp=90Hz GR=%.2fdB mid=%.4f | hp=180Hz GR=%.2fdB mid=%.4f",
		gr0, mid0, gr90, mid90, gr180, mid180)

	if gr0 < 8.0 {
		t.Fatalf("expected strong sub-bass compression without SC HPF, got %.2f dB", gr0)
	}
	if gr90 >= gr0-3.0 {
		t.Fatalf("90 Hz SC HPF did not reduce sub-bass GR enough: 0Hz=%.2f dB vs 90Hz=%.2f dB", gr0, gr90)
	}
	if gr180 >= gr90-2.0 || gr180 > 1.5 {
		t.Fatalf("180 Hz SC HPF did not eliminate sub-bass pumping: 90Hz=%.2f dB vs 180Hz=%.2f dB", gr90, gr180)
	}
	if mid180 <= mid0*1.8 {
		t.Fatalf("180 Hz SC HPF did not preserve mid-range level: mid0=%.4f vs mid180=%.4f", mid0, mid180)
	}

	// Confirm 1 kHz audio is still compressed normally with 120 Hz SC HPF.
	c, _ := NewCompressor(rate)
	p := DefaultCompParams()
	p.Threshold, p.Ratio, p.Knee, p.AttackMs, p.ReleaseMs, p.MakeupAuto = -18, 6, 0, 2, 60, false
	_ = c.SetParams(p)
	_ = c.SetStudio(CompStudioParams{Character: CompClean, SCHighpassHz: 120})
	c.Reset()
	for i := 0; i < 8_000; i++ {
		in := float32(0.6 * detmath.Sin(2*math.Pi*1000*float64(i)/rate))
		c.Process(in, in)
	}
	if c.GainReductionDB() < 8.0 {
		t.Fatalf("120 Hz SC HPF unexpectedly suppressed 1 kHz compression: GR=%.2f dB", c.GainReductionDB())
	}
}

func TestCompStudioDistinctCharacterEnvelopes(t *testing.T) {
	const rate = 48_000
	baseParams := CompParams{
		Detect:     PeakDetector,
		Threshold:  -20,
		Ratio:      6,
		Knee:       6,
		AttackMs:   10,
		ReleaseMs:  100,
		MakeupAuto: false,
		MakeupDB:   0,
		Mix:        1,
	}

	measureBurst := func(ch CompCharacter, burstMs int) (atk2ms, endGR, rel60ms, rel180ms, rel350ms float64) {
		c, err := NewCompressor(rate)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.SetParams(baseParams); err != nil {
			t.Fatal(err)
		}
		if err := c.SetStudio(CompStudioParams{Character: ch}); err != nil {
			t.Fatal(err)
		}
		c.Reset()

		burstFrames := burstMs * rate / 1000
		f2ms := 2 * rate / 1000
		for i := 0; i < burstFrames; i++ {
			in := float32(0.75 * detmath.Sin(2*math.Pi*500*float64(i)/rate))
			c.Process(in, in)
			if i == f2ms {
				atk2ms = c.GainReductionDB()
			}
		}
		endGR = c.GainReductionDB()

		f60 := 60 * rate / 1000
		f180 := 180 * rate / 1000
		f350 := 350 * rate / 1000
		for i := 1; i <= f350; i++ {
			c.Process(0, 0)
			switch i {
			case f60:
				rel60ms = c.GainReductionDB()
			case f180:
				rel180ms = c.GainReductionDB()
			case f350:
				rel350ms = c.GainReductionDB()
			}
		}
		return
	}

	fetAtk, fetEnd, fet60, fet180, fet350 := measureBurst(CompFET, 450)
	vcaAtk, vcaEnd, vca60, vca180, vca350 := measureBurst(CompVCA, 450)
	optAtk, optEnd, opt60, opt180, opt350 := measureBurst(CompOpto, 450)

	t.Logf("FET  (450ms): atk2ms=%.2f end=%.2f rel60=%.2f rel180=%.2f rel350=%.2f", fetAtk, fetEnd, fet60, fet180, fet350)
	t.Logf("VCA  (450ms): atk2ms=%.2f end=%.2f rel60=%.2f rel180=%.2f rel350=%.2f", vcaAtk, vcaEnd, vca60, vca180, vca350)
	t.Logf("Opto (450ms): atk2ms=%.2f end=%.2f rel60=%.2f rel180=%.2f rel350=%.2f", optAtk, optEnd, opt60, opt180, opt350)

	// 1. Attack grab ordering: FET grabs fastest, Opto gentlest.
	if !(fetAtk > vcaAtk*1.3 && vcaAtk > optAtk*1.2) {
		t.Fatalf("unexpected attack ordering at 2ms: FET=%.2f VCA=%.2f Opto=%.2f", fetAtk, vcaAtk, optAtk)
	}

	// 2. Release ordering after sustained burst: FET snaps back fastest;
	// Opto retains a long luminous 400-700 ms tail well past 350 ms.
	if fet180 >= 0.10*fetEnd {
		t.Fatalf("FET release not snappy enough at 180ms: %.2f / %.2f dB", fet180, fetEnd)
	}
	if opt350 <= fet350*5 || opt350 < 0.15*optEnd {
		t.Fatalf("Opto lacks slow 400-700ms optical tail at 350ms: Opto=%.2f (end=%.2f) FET=%.2f", opt350, optEnd, fet350)
	}

	// 3. Opto two-stage release curve: faster relative decay rate in 0..60 ms than in 180..350 ms.
	earlyRate := (optEnd - opt60) / (optEnd * 0.060)
	lateRate := (opt180 - opt350) / (opt180 * 0.170)
	if earlyRate <= lateRate*1.6 {
		t.Fatalf("Opto release is not two-stage (fast initial -> slow tail): earlyRate=%.2f/s lateRate=%.2f/s", earlyRate, lateRate)
	}

	// 4. VCA program-dependent dual release: short 12 ms transient recovers
	// much faster proportionally than a sustained 450 ms burst.
	_, vcaShortEnd, vcaShort60, vcaShort180, _ := measureBurst(CompVCA, 12)
	shortRem60 := vcaShort60 / vcaShortEnd
	longRem60 := vca60 / vcaEnd
	t.Logf("VCA program-dependent release: short12ms end=%.2f rem60=%.3f rem180=%.3f | long450ms end=%.2f rem60=%.3f",
		vcaShortEnd, shortRem60, vcaShort180/vcaShortEnd, vcaEnd, longRem60)
	if shortRem60 >= longRem60*0.65 {
		t.Fatalf("VCA dual release not program-dependent: shortRem60=%.3f vs longRem60=%.3f", shortRem60, longRem60)
	}
}

func TestCompStudioWarmthHarmonicsAndLevelCompensation(t *testing.T) {
	const rate = 48_000
	measureTone := func(sp CompStudioParams) (h1, h2, h3, dc float64) {
		c, err := NewCompressor(rate)
		if err != nil {
			t.Fatal(err)
		}
		p := DefaultCompParams()
		p.Threshold = 0
		p.Ratio = 1
		p.Knee = 0
		p.MakeupAuto = false
		p.MakeupDB = 0
		if err := c.SetParams(p); err != nil {
			t.Fatal(err)
		}
		if err := c.SetStudio(sp); err != nil {
			t.Fatal(err)
		}
		c.Reset()

		const freq = 480.0 // exact divisor of 48000 (100 samples/cycle)
		const warmup = 12_000
		const n = 12_000
		const amp = 0.45
		var re1, im1, re2, im2, re3, im3, sum float64
		for i := 0; i < warmup+n; i++ {
			in := float32(amp * detmath.Sin(2*math.Pi*freq*float64(i)/rate))
			out, _ := c.Process(in, in)
			if i >= warmup {
				v := float64(out)
				sum += v
				k := float64(i - warmup)
				s1, c1 := detmath.Sincos(2 * math.Pi * freq * k / rate)
				s2, c2 := detmath.Sincos(2 * math.Pi * 2 * freq * k / rate)
				s3, c3 := detmath.Sincos(2 * math.Pi * 3 * freq * k / rate)
				re1 += v * c1
				im1 += v * s1
				re2 += v * c2
				im2 += v * s2
				re3 += v * c3
				im3 += v * s3
			}
		}
		h1 = 2 * math.Sqrt(re1*re1+im1*im1) / n
		h2 = 2 * math.Sqrt(re2*re2+im2*im2) / n
		h3 = 2 * math.Sqrt(re3*re3+im3*im3) / n
		dc = math.Abs(sum / n)
		return
	}

	c1, c2, c3, cDC := measureTone(CompStudioParams{Character: CompClean, SCHighpassHz: 20, Warmth: 0})
	w1, w2, w3, wDC := measureTone(CompStudioParams{Character: CompClean, SCHighpassHz: 20, Warmth: 0.9})
	o1, o2, o3, oDC := measureTone(CompStudioParams{Character: CompOpto, Warmth: 0.4})

	t.Logf("Clean(w=0): h1=%.4f h2=%.6f h3=%.6f dc=%.2e", c1, c2, c3, cDC)
	t.Logf("Clean(w=.9): h1=%.4f h2=%.6f h3=%.6f dc=%.2e", w1, w2, w3, wDC)
	t.Logf("Opto(w=.4): h1=%.4f h2=%.6f h3=%.6f dc=%.2e", o1, o2, o3, oDC)

	if w2+w3 <= (c2+c3)*20+1e-4 {
		t.Fatalf("Warmth=0.9 did not add measurable harmonics: clean=(%g,%g) warm=(%g,%g)", c2, c3, w2, w3)
	}
	// Level compensation: fundamental stays close to linear input (within ~1.5 dB).
	if gainDB := math.Abs(20 * math.Log10(w1/c1)); gainDB > 1.5 {
		t.Fatalf("Warmth=0.9 level drift %.2f dB exceeds 1.5 dB", gainDB)
	}
	if wDC > 5e-4 || oDC > 5e-4 {
		t.Fatalf("DC blocker failed on warm compressor path: warmDC=%g optoDC=%g", wDC, oDC)
	}
	// Opto should exhibit warm even-harmonic character.
	if o2 < 5e-4 {
		t.Fatalf("Opto lacks even-harmonic warmth: h2=%g", o2)
	}
}

func TestCompStudioAutomationAndFaultRecovery(t *testing.T) {
	c, err := NewCompressor(48_000)
	if err != nil {
		t.Fatal(err)
	}
	seq := []CompStudioParams{
		{Character: CompVCA, SCHighpassHz: 80, Warmth: 0.2},
		{Character: CompOpto, SCHighpassHz: 150, Warmth: 0.6},
		{Character: CompFET, SCHighpassHz: 0, Warmth: 0.9},
		{Character: CompClean, SCHighpassHz: 250, Warmth: 0.1},
		DefaultCompStudioParams(),
	}
	for idx, sp := range seq {
		if err := c.SetStudio(sp); err != nil {
			t.Fatal(err)
		}
		if c.Studio() != sp {
			t.Fatalf("Studio() = %+v, want %+v", c.Studio(), sp)
		}
		for i := 0; i < 600; i++ {
			in := float32(0.5 * detmath.Sin(2*math.Pi*200*float64(idx*600+i)/48_000))
			l, r := c.Process(in, -in)
			if !finite(float64(l)) || !finite(float64(r)) {
				t.Fatalf("stage %d frame %d nonfinite", idx, i)
			}
		}
	}
	_ = c.SetStudio(CompStudioParams{Character: CompFET, Warmth: 0.5})
	c.Process(float32(math.NaN()), 0)
	if !c.Fault() {
		t.Fatal("studio compressor did not fault on NaN")
	}
	if l, r := c.Process(0.3, 0.3); l != 0 || r != 0 {
		t.Fatalf("faulted studio compressor emitted (%g, %g)", l, r)
	}
	c.Reset()
	if c.Fault() {
		t.Fatal("Reset did not clear fault")
	}
}

func TestCompStudioControlsAndReductionNeverSubnormal(t *testing.T) {
	if !subnormal.Enabled {
		t.Skip("subnormal flushing disabled")
	}
	const rate = 48_000
	for _, ch := range []CompCharacter{CompClean, CompVCA, CompOpto, CompFET} {
		c, err := NewCompressor(rate)
		if err != nil {
			t.Fatal(err)
		}
		p := DefaultCompParams()
		p.Threshold, p.Ratio, p.AttackMs, p.ReleaseMs = -24, 6, 2, 10
		p.MakeupAuto, p.MakeupDB, p.Mix = false, 6, 1
		if err := c.SetParams(p); err != nil {
			t.Fatal(err)
		}
		if err := c.SetStudio(CompStudioParams{Character: ch, SCHighpassHz: 120, Warmth: 0.8}); err != nil {
			t.Fatal(err)
		}
		c.Reset()

		for frame := 0; frame < 10*rate; frame++ {
			if frame == rate/4 {
				// Glide Warmth, MakeupDB, and (for analog characters) SCHighpassHz toward 0 while releasing compression.
				p.MakeupDB = 0
				if err := c.SetParams(p); err != nil {
					t.Fatal(err)
				}
				nextHP := 0.0
				if ch == CompClean {
					// Keep studio active on CompClean so studio flushing stays engaged.
					nextHP = 80.0
				}
				if err := c.SetStudio(CompStudioParams{Character: ch, SCHighpassHz: nextHP, Warmth: 0}); err != nil {
					t.Fatal(err)
				}
			}
			var x float32
			if frame < rate/4 {
				x = float32(0.6 * detmath.Sin(2*math.Pi*330*float64(frame)/rate))
			}
			l, r := c.Process(x, -x)
			if subnormal.Is(l) || subnormal.Is(r) {
				t.Fatalf("char=%s frame=%d emitted subnormal float32 (%g,%g)", ch, frame, l, r)
			}
			if c.frames%subnormal.SweepFrames == 0 {
				s := &c.studio
				checks := []struct {
					name string
					val  float64
				}{
					{"reduction", c.reduction},
					{"makeup", c.makeup},
					{"scHPMix", s.scHPMix},
					{"warmth", s.warmth},
					{"optoLevel", s.optoLevel},
					{"fetSlowLevel", s.fetSlowLevel},
					{"envFast", s.envFast},
					{"envSlow", s.envSlow},
					{"dcOut[0]", s.dcOut[0]},
					{"scHP.z1[0]", s.scHP.z1[0]},
					{"scHP.z2[0]", s.scHP.z2[0]},
				}
				for _, ck := range checks {
					if isSubnormal64(ck.val) {
						t.Fatalf("char=%s frame=%d %s stalled as float64 subnormal: %g", ch, frame, ck.name, ck.val)
					}
				}
			}
		}
		if c.makeup != 0 || c.studio.warmth != 0 || (ch != CompClean && c.studio.scHPMix != 0) {
			t.Fatalf("char=%s smoothed controls did not flush to exact 0: makeup=%g warmth=%g scHPMix=%g",
				ch, c.makeup, c.studio.warmth, c.studio.scHPMix)
		}
		if (ch == CompClean || ch == CompFET) && c.reduction != 0 {
			t.Fatalf("char=%s fast-releasing reduction did not flush to exact 0: %g", ch, c.reduction)
		}
	}
}
