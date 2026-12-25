//go:build !tinygo

package pro

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

func isSubnormal64(v float64) bool {
	bits := math.Float64bits(v)
	return bits&0x7ff0000000000000 == 0 && bits&0x000fffffffffffff != 0
}

// measureEQGainDB measures the steady-state fundamental gain (in dB) of eq at
// frequency Hz using a low-level sine probe so nonlinear stages remain linear.
func measureEQGainDB(eq *EQ, rate int, freq float64) float64 {
	eq.Reset()
	const amp = 0.08
	warmup := rate / 4
	n := rate / 2
	var re, im float64
	for i := 0; i < warmup+n; i++ {
		ang := 2 * math.Pi * freq * float64(i) / float64(rate)
		s, c := detmath.Sincos(ang)
		x := float32(amp * s)
		y, _ := eq.Process(x, x)
		if i >= warmup {
			re += float64(y) * c
			im += float64(y) * s
		}
	}
	outAmp := 2 * math.Sqrt(re*re+im*im) / float64(n)
	return 20 * math.Log10(outAmp/amp)
}

func TestEQStudioEnumsAndValidation(t *testing.T) {
	if !EQStudioEnabled {
		t.Fatal("EQStudioEnabled should be true in native builds")
	}
	wantNames := [EQCharacterCount]string{"clean", "pultec", "neve", "ssl", "air"}
	if EQCharacterNames != wantNames {
		t.Fatalf("EQCharacterNames = %v, want %v", EQCharacterNames, wantNames)
	}
	for ch := EQCharacter(0); ch < EQCharacterCount; ch++ {
		name := ch.String()
		got, ok := ParseEQCharacter(name)
		if !ok || got != ch {
			t.Fatalf("ParseEQCharacter(%q) = (%v, %v), want (%v, true)", name, got, ok, ch)
		}
	}
	if _, ok := ParseEQCharacter("invalid"); ok {
		t.Fatal("ParseEQCharacter accepted invalid name")
	}
	if got := EQCharacterCount.String(); got != "unknown" {
		t.Fatalf("out-of-range character String() = %q, want unknown", got)
	}

	def := DefaultEQStudioParams()
	if !def.IsLegacy() {
		t.Fatalf("DefaultEQStudioParams().IsLegacy() = false: %+v", def)
	}
	if err := def.Validate(); err != nil {
		t.Fatalf("DefaultEQStudioParams().Validate() = %v", err)
	}

	nonLegacy := []EQStudioParams{
		{Character: EQPultec},
		{Character: EQNeve},
		{Character: EQSSL},
		{Character: EQAir},
		{Character: EQClean, Air: 0.35},
		{Character: EQClean, Punch: 0.5},
		{Character: EQClean, Warmth: 0.4},
		{Character: EQNeve, Air: 1, Punch: 1, Warmth: 1},
	}
	for _, p := range nonLegacy {
		if p.IsLegacy() {
			t.Fatalf("expected non-legacy for %+v", p)
		}
		if err := p.Validate(); err != nil {
			t.Fatalf("unexpected validation error for %+v: %v", p, err)
		}
	}

	bad := []EQStudioParams{
		{Character: EQCharacterCount},
		{Air: -0.01},
		{Air: 1.01},
		{Air: math.NaN()},
		{Air: math.Inf(1)},
		{Punch: -0.01},
		{Punch: 1.01},
		{Punch: math.NaN()},
		{Punch: math.Inf(-1)},
		{Warmth: -0.01},
		{Warmth: 1.01},
		{Warmth: math.NaN()},
		{Warmth: math.Inf(1)},
	}
	eq, err := NewEQ(48_000, [4]Band{})
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range bad {
		if err := p.Validate(); err == nil {
			t.Fatalf("case %d: Validate() accepted invalid EQStudioParams %+v", i, p)
		}
		if err := eq.SetStudio(p); err == nil {
			t.Fatalf("case %d: SetStudio() accepted invalid EQStudioParams %+v", i, p)
		}
	}
	if eq.Studio() != DefaultEQStudioParams() {
		t.Fatalf("failed SetStudio mutated Studio() to %+v", eq.Studio())
	}
}

func TestEQStudioLegacyBitIdentity(t *testing.T) {
	baseBands := [4]Band{
		{Enabled: true, Type: Highpass, FrequencyHz: 42, Q: 0.707},
		{Enabled: true, Type: LowShelf, FrequencyHz: 140, Q: 1, GainDB: 3.5},
		{Enabled: true, Type: Peak, FrequencyHz: 1450, Q: 1.8, GainDB: -4.2},
		{Enabled: true, Type: HighShelf, FrequencyHz: 7500, Q: 1, GainDB: 2.8},
	}
	movedBand := Band{Enabled: true, Type: Peak, FrequencyHz: 2400, Q: 2.2, GainDB: 5.5}

	for _, rate := range []int{44_100, 48_000, 96_000} {
		a, err := NewEQ(rate, baseBands)
		if err != nil {
			t.Fatal(err)
		}
		b, err := NewEQ(rate, baseBands)
		if err != nil {
			t.Fatal(err)
		}
		c, err := NewEQ(rate, baseBands)
		if err != nil {
			t.Fatal(err)
		}

		// b explicitly sets legacy defaults.
		if err := b.SetStudio(DefaultEQStudioParams()); err != nil {
			t.Fatal(err)
		}

		// c runs non-legacy studio modes, modifies a band, reverts to legacy,
		// restores the band, and resets.
		if err := c.SetStudio(EQStudioParams{Character: EQNeve, Air: 0.7, Punch: 0.6, Warmth: 0.8}); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 1024; i++ {
			c.Process(0.55, -0.42)
		}
		if err := c.SetBand(2, movedBand); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 512; i++ {
			c.Process(-0.35, 0.48)
		}
		if err := c.SetBand(2, baseBands[2]); err != nil {
			t.Fatal(err)
		}
		if err := c.SetStudio(DefaultEQStudioParams()); err != nil {
			t.Fatal(err)
		}

		a.Reset()
		b.Reset()
		c.Reset()

		state := uint32(rate) ^ 0x51a7b3c9
		for i := 0; i < 12_000; i++ {
			if i == 5_000 {
				_ = a.SetBand(2, movedBand)
				_ = b.SetBand(2, movedBand)
				_ = c.SetBand(2, movedBand)
			}
			var inL, inR float32
			if i < 4000 || i >= 5500 {
				inL = digestNoise(&state)
				inR = digestNoise(&state)
			}
			al, ar := a.Process(inL, inR)
			bl, br := b.Process(inL, inR)
			cl, cr := c.Process(inL, inR)
			if math.Float32bits(al) != math.Float32bits(bl) || math.Float32bits(ar) != math.Float32bits(br) {
				t.Fatalf("rate=%d frame=%d default-studio mismatch: (%x,%x) vs (%x,%x)",
					rate, i, math.Float32bits(al), math.Float32bits(ar), math.Float32bits(bl), math.Float32bits(br))
			}
			if math.Float32bits(al) != math.Float32bits(cl) || math.Float32bits(ar) != math.Float32bits(cr) {
				t.Fatalf("rate=%d frame=%d reverted-studio mismatch: (%x,%x) vs (%x,%x)",
					rate, i, math.Float32bits(al), math.Float32bits(ar), math.Float32bits(cl), math.Float32bits(cr))
			}
		}
	}
}

func TestEQStudioDeterminismResetOrderAllocsAndBounds(t *testing.T) {
	bands := [4]Band{
		{Enabled: true, Type: LowShelf, FrequencyHz: 110, Q: 1, GainDB: 3},
		{Enabled: true, Type: Peak, FrequencyHz: 900, Q: 1.4, GainDB: 6},
		{Enabled: true, Type: Peak, FrequencyHz: 3200, Q: 2.0, GainDB: -3.5},
		{Enabled: true, Type: HighShelf, FrequencyHz: 8000, Q: 1, GainDB: 2},
	}
	configs := []EQStudioParams{
		{Character: EQClean, Air: 0.6, Punch: 0.5, Warmth: 0.7},
		{Character: EQPultec, Air: 0.4, Punch: 0.8, Warmth: 0.6},
		{Character: EQNeve, Air: 0.5, Punch: 0.3, Warmth: 0.9},
		{Character: EQSSL, Air: 0.3, Punch: 0.4, Warmth: 0.5},
		{Character: EQAir, Air: 1.0, Punch: 0.2, Warmth: 0.4},
	}

	for _, rate := range []int{44_100, 48_000, 96_000} {
		for _, sp := range configs {
			render := func(eq *EQ) [2][2048]float32 {
				var out [2][2048]float32
				for i := range 2048 {
					var inL, inR float32
					if i < 1024 {
						inL = float32(0.5 * detmath.Sin(2*math.Pi*220*float64(i)/float64(rate)))
						inR = float32(0.45 * detmath.Sin(2*math.Pi*1760*float64(i)/float64(rate)))
					}
					l, r := eq.Process(inL, inR)
					if !finite(float64(l)) || !finite(float64(r)) {
						t.Fatalf("rate=%d char=%s frame=%d nonfinite (%g,%g)", rate, sp.Character, i, l, r)
					}
					if subnormal.Enabled && (subnormal.Is(l) || subnormal.Is(r)) {
						t.Fatalf("rate=%d char=%s frame=%d subnormal (%g,%g)", rate, sp.Character, i, l, r)
					}
					if math.Abs(float64(l)) > 4 || math.Abs(float64(r)) > 4 {
						t.Fatalf("rate=%d char=%s frame=%d peak exceeded bound (%g,%g)", rate, sp.Character, i, l, r)
					}
					out[0][i], out[1][i] = l, r
				}
				return out
			}

			e1, err := NewEQ(rate, bands)
			if err != nil {
				t.Fatal(err)
			}
			if err := e1.SetStudio(sp); err != nil {
				t.Fatal(err)
			}
			if e1.LatencyFrames() != 0 {
				t.Fatalf("rate=%d char=%s latency=%d, want 0", rate, sp.Character, e1.LatencyFrames())
			}

			// Reverse setup order on e2: SetStudio before SetBand, then Reset.
			e2, err := NewEQ(rate, [4]Band{})
			if err != nil {
				t.Fatal(err)
			}
			if err := e2.SetStudio(sp); err != nil {
				t.Fatal(err)
			}
			for i, b := range bands {
				if err := e2.SetBand(i, b); err != nil {
					t.Fatal(err)
				}
			}
			e1.Reset()
			e2.Reset()

			out1 := render(e1)
			out2 := render(e2)
			for i := range 2048 {
				if math.Float32bits(out1[0][i]) != math.Float32bits(out2[0][i]) ||
					math.Float32bits(out1[1][i]) != math.Float32bits(out2[1][i]) {
					t.Fatalf("rate=%d char=%s frame=%d order-dependent output", rate, sp.Character, i)
				}
			}

			// Reset determinism on same instance.
			e1.Reset()
			out3 := render(e1)
			for i := range 2048 {
				if math.Float32bits(out1[0][i]) != math.Float32bits(out3[0][i]) ||
					math.Float32bits(out1[1][i]) != math.Float32bits(out3[1][i]) {
					t.Fatalf("rate=%d char=%s frame=%d Reset() nondeterministic", rate, sp.Character, i)
				}
			}
		}
	}

	// Zero allocations on audio and live-control paths.
	eq, _ := NewEQ(48_000, bands)
	sp := EQStudioParams{Character: EQPultec, Air: 0.7, Punch: 0.8, Warmth: 0.6}
	_ = eq.SetStudio(sp)
	eq.Reset()
	if allocs := testing.AllocsPerRun(1_000, func() { eq.Process(0.35, -0.25) }); allocs != 0 {
		t.Fatalf("studio Process allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { _ = eq.SetStudio(sp) }); allocs != 0 {
		t.Fatalf("SetStudio allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { _ = eq.SetBand(1, bands[1]) }); allocs != 0 {
		t.Fatalf("SetBand in studio mode allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { eq.Reset() }); allocs != 0 {
		t.Fatalf("Reset in studio mode allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { _ = eq.Silent() }); allocs != 0 {
		t.Fatalf("Silent in studio mode allocated %g", allocs)
	}

	// Non-finite input produces safe silent output without poisoning filters.
	l, r := eq.Process(float32(math.NaN()), float32(math.Inf(1)))
	if l != 0 || r != 0 {
		t.Fatalf("non-finite input produced (%g,%g), want (0,0)", l, r)
	}
	l2, r2 := eq.Process(0.25, -0.25)
	if !finite(float64(l2)) || !finite(float64(r2)) {
		t.Fatalf("filter state poisoned after non-finite input: (%g,%g)", l2, r2)
	}
}

func TestEQStudioPultecLowBloomAndMudCarve(t *testing.T) {
	for _, rate := range []int{44_100, 48_000, 96_000} {
		// Out-of-the-box character = pultec (Punch=0 -> floor 0.45).
		eqDef, err := NewEQ(rate, [4]Band{})
		if err != nil {
			t.Fatal(err)
		}
		if err := eqDef.SetStudio(EQStudioParams{Character: EQPultec}); err != nil {
			t.Fatal(err)
		}
		g75Def := measureEQGainDB(eqDef, rate, 75)
		g220Def := measureEQGainDB(eqDef, rate, 220)
		g1kDef := measureEQGainDB(eqDef, rate, 1000)
		g14kDef := measureEQGainDB(eqDef, rate, 14000)

		// Full Punch = 1.0 on Pultec.
		eqMax, err := NewEQ(rate, [4]Band{})
		if err != nil {
			t.Fatal(err)
		}
		if err := eqMax.SetStudio(EQStudioParams{Character: EQPultec, Punch: 1.0}); err != nil {
			t.Fatal(err)
		}
		g75Max := measureEQGainDB(eqMax, rate, 75)
		g220Max := measureEQGainDB(eqMax, rate, 220)

		t.Logf("rate=%d Pultec(def): 75Hz=%+.2fdB 220Hz=%+.2fdB 1kHz=%+.2fdB 14kHz=%+.2fdB | Punch=1: 75Hz=%+.2fdB 220Hz=%+.2fdB",
			rate, g75Def, g220Def, g1kDef, g14kDef, g75Max, g220Max)

		if g75Def < 1.3 {
			t.Fatalf("rate=%d Pultec default 75 Hz boost too weak: %+.2f dB", rate, g75Def)
		}
		if g220Def > -1.0 {
			t.Fatalf("rate=%d Pultec default 220 Hz mud dip too shallow: %+.2f dB", rate, g220Def)
		}
		if math.Abs(g1kDef) > 0.4 {
			t.Fatalf("rate=%d Pultec 1 kHz mid shifted unexpectedly: %+.2f dB", rate, g1kDef)
		}
		if g14kDef < 0.5 {
			t.Fatalf("rate=%d Pultec silky high shelf too weak at 14 kHz: %+.2f dB", rate, g14kDef)
		}
		if g75Max < g75Def+1.5 || g220Max > g220Def-1.0 {
			t.Fatalf("rate=%d Pultec Punch=1.0 did not deepen trick: def=(%+.2f,%+.2f) max=(%+.2f,%+.2f)",
				rate, g75Def, g220Def, g75Max, g220Max)
		}
	}
}

func TestEQStudioAirBandLiftWithoutMidImpact(t *testing.T) {
	for _, rate := range []int{44_100, 48_000, 96_000} {
		// Out-of-the-box character = air (Air=0 -> floor 0.45).
		eqDef, err := NewEQ(rate, [4]Band{})
		if err != nil {
			t.Fatal(err)
		}
		if err := eqDef.SetStudio(EQStudioParams{Character: EQAir}); err != nil {
			t.Fatal(err)
		}
		g1kDef := measureEQGainDB(eqDef, rate, 1000)
		g5kDef := measureEQGainDB(eqDef, rate, 5000)
		g14kDef := measureEQGainDB(eqDef, rate, 14000)
		g16kDef := measureEQGainDB(eqDef, rate, 16000)
		g18kDef := measureEQGainDB(eqDef, rate, 18000)

		// Full Air = 1.0.
		eqMax, err := NewEQ(rate, [4]Band{})
		if err != nil {
			t.Fatal(err)
		}
		if err := eqMax.SetStudio(EQStudioParams{Character: EQAir, Air: 1.0}); err != nil {
			t.Fatal(err)
		}
		g1kMax := measureEQGainDB(eqMax, rate, 1000)
		g5kMax := measureEQGainDB(eqMax, rate, 5000)
		g14kMax := measureEQGainDB(eqMax, rate, 14000)
		g16kMax := measureEQGainDB(eqMax, rate, 16000)
		g18kMax := measureEQGainDB(eqMax, rate, 18000)

		t.Logf("rate=%d Air(def): 1k=%+.2f 5k=%+.2f 14k=%+.2f 16k=%+.2f 18k=%+.2f dB | Air=1: 1k=%+.2f 5k=%+.2f 14k=%+.2f 16k=%+.2f 18k=%+.2f dB",
			rate, g1kDef, g5kDef, g14kDef, g16kDef, g18kDef, g1kMax, g5kMax, g14kMax, g16kMax, g18kMax)

		if math.Abs(g1kDef) >= 0.8 || math.Abs(g1kMax) >= 0.8 {
			t.Fatalf("rate=%d Air impacted 1 kHz too much: def=%+.2f dB max=%+.2f dB (want < 0.8 dB)", rate, g1kDef, g1kMax)
		}
		if g14kDef < 1.1 || g16kDef < 1.3 || g18kDef < 1.5 {
			t.Fatalf("rate=%d EQAir default lift too weak at 14-18 kHz: (%+.2f, %+.2f, %+.2f) dB", rate, g14kDef, g16kDef, g18kDef)
		}
		if g14kMax < 2.8 || g16kMax < 3.3 || g18kMax < 3.6 {
			t.Fatalf("rate=%d Air=1.0 lift too weak at 14-18 kHz: (%+.2f, %+.2f, %+.2f) dB", rate, g14kMax, g16kMax, g18kMax)
		}
		if g18kMax > 5.3 {
			t.Fatalf("rate=%d Air=1.0 exceeded +5 dB ceiling: %+.2f dB", rate, g18kMax)
		}
		// Ensure Air remains smooth without harsh 5 kHz sibilance spike.
		if g5kMax > 1.2 || g5kMax >= g16kMax*0.35 {
			t.Fatalf("rate=%d Air=1.0 boosted 5 kHz sibilance region too much: 5k=%+.2f dB vs 16k=%+.2f dB", rate, g5kMax, g16kMax)
		}
	}
}

func TestEQStudioNeveProportionalQAndSSLCharacter(t *testing.T) {
	const rate = 48_000

	// Measure the half-gain (+GainDB/2) bandwidth around 1000 Hz by binary
	// search on the upper and lower skirts of a Peak band.
	measureHalfGainBW := func(ch EQCharacter, gainDB float64) float64 {
		eq, err := NewEQ(rate, [4]Band{{
			Enabled:     true,
			Type:        Peak,
			FrequencyHz: 1000,
			Q:           1.0,
			GainDB:      gainDB,
		}})
		if err != nil {
			t.Fatal(err)
		}
		if ch != EQClean {
			if err := eq.SetStudio(EQStudioParams{Character: ch}); err != nil {
				t.Fatal(err)
			}
		}
		peak := measureEQGainDB(eq, rate, 1000)
		// Half-gain point relative to flat baseline at 1 kHz.
		target := peak * 0.5

		// Binary search upper half-gain crossing in [1000, 5000] Hz.
		lo, hi := 1000.0, 5000.0
		for range 14 {
			mid := (lo + hi) * 0.5
			if measureEQGainDB(eq, rate, mid) > target {
				lo = mid
			} else {
				hi = mid
			}
		}
		fHigh := (lo + hi) * 0.5

		// Binary search lower half-gain crossing in [150, 1000] Hz.
		lo, hi = 150.0, 1000.0
		for range 14 {
			mid := (lo + hi) * 0.5
			if measureEQGainDB(eq, rate, mid) > target {
				hi = mid
			} else {
				lo = mid
			}
		}
		fLow := (lo + hi) * 0.5
		return fHigh - fLow
	}

	neveBW3 := measureHalfGainBW(EQNeve, 3)
	neveBW6 := measureHalfGainBW(EQNeve, 6)
	neveBW12 := measureHalfGainBW(EQNeve, 12)
	cleanBW12 := measureHalfGainBW(EQClean, 12)
	sslBW6 := measureHalfGainBW(EQSSL, 6)
	cleanBW6 := measureHalfGainBW(EQClean, 6)

	t.Logf("Half-gain BW @ 1kHz (Q=1): Neve(+3)=%.1fHz Neve(+6)=%.1fHz Neve(+12)=%.1fHz | Clean(+6)=%.1fHz Clean(+12)=%.1fHz | SSL(+6)=%.1fHz",
		neveBW3, neveBW6, neveBW12, cleanBW6, cleanBW12, sslBW6)

	// Neve proportional-Q: bandwidth strictly narrows on larger boosts.
	if !(neveBW3 > neveBW6*1.20 && neveBW6 > neveBW12*1.30) {
		t.Fatalf("Neve proportional-Q did not narrow smoothly: +3=%.1f +6=%.1f +12=%.1f Hz", neveBW3, neveBW6, neveBW12)
	}
	if neveBW12 >= cleanBW12*0.70 {
		t.Fatalf("Neve +12 dB should be noticeably tighter than Clean +12 dB: neve=%.1f vs clean=%.1f Hz", neveBW12, cleanBW12)
	}
	// SSL focused bell should be tighter than Clean at +6 dB.
	if sslBW6 >= cleanBW6*0.85 {
		t.Fatalf("SSL +6 dB should be tighter than Clean +6 dB: ssl=%.1f vs clean=%.1f Hz", sslBW6, cleanBW6)
	}

	// Neve silky 12 kHz sheen on flat bands.
	neveFlat, _ := NewEQ(rate, [4]Band{})
	_ = neveFlat.SetStudio(EQStudioParams{Character: EQNeve})
	neve12k := measureEQGainDB(neveFlat, rate, 12000)
	if neve12k < 0.7 {
		t.Fatalf("Neve 12 kHz sheen too weak: %+.2f dB", neve12k)
	}

	// SSL console focus: tight low-mid focus dip (~280 Hz) + high-mid clarity (~3.8 kHz).
	sslFlat, _ := NewEQ(rate, [4]Band{})
	_ = sslFlat.SetStudio(EQStudioParams{Character: EQSSL})
	ssl280 := measureEQGainDB(sslFlat, rate, 280)
	ssl3k8 := measureEQGainDB(sslFlat, rate, 3800)
	t.Logf("Neve 12kHz=%+.2fdB | SSL 280Hz=%+.2fdB 3.8kHz=%+.2fdB", neve12k, ssl280, ssl3k8)
	if ssl280 > -0.6 || ssl3k8 < 0.7 {
		t.Fatalf("SSL console focus curves out of range: 280Hz=%+.2fdB 3.8kHz=%+.2fdB", ssl280, ssl3k8)
	}
}

func TestEQStudioWarmthHarmonicsDCAndAliasClean(t *testing.T) {
	const rate = 48_000
	measureHarmonics := func(sp EQStudioParams, freq, amp float64) (h1, h2, h3, dc float64) {
		eq, err := NewEQ(rate, [4]Band{})
		if err != nil {
			t.Fatal(err)
		}
		if err := eq.SetStudio(sp); err != nil {
			t.Fatal(err)
		}
		eq.Reset()
		const warmup = 24_000
		const n = 24_000
		var re1, im1, re2, im2, re3, im3, sum float64
		for i := 0; i < warmup+n; i++ {
			in := float32(amp * detmath.Sin(2*math.Pi*freq*float64(i)/rate))
			out, _ := eq.Process(in, in)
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

	const testFreq = 480.0
	const testAmp = 0.45

	c1, c2, _, _ := measureHarmonics(DefaultEQStudioParams(), testFreq, testAmp)
	wLo1, wLo2, _, wLoDC := measureHarmonics(EQStudioParams{Character: EQClean, Warmth: 0.25}, testFreq, testAmp)
	wHi1, wHi2, wHi3, wHiDC := measureHarmonics(EQStudioParams{Character: EQClean, Warmth: 1.0}, testFreq, testAmp)
	neve1, neve2, neve3, neveDC := measureHarmonics(EQStudioParams{Character: EQNeve}, testFreq, testAmp)
	pultec1, pultec2, _, pultecDC := measureHarmonics(EQStudioParams{Character: EQPultec}, testFreq, testAmp)
	ssl1, ssl2, _, _ := measureHarmonics(EQStudioParams{Character: EQSSL}, testFreq, testAmp)

	h2LoDB := 20 * math.Log10(wLo2/wLo1)
	h2HiDB := 20 * math.Log10(wHi2/wHi1)
	h3HiDB := 20 * math.Log10(wHi3/wHi1)
	neveH2DB := 20 * math.Log10(neve2/neve1)
	pultecH2DB := 20 * math.Log10(pultec2/pultec1)
	sslH2DB := 20 * math.Log10(ssl2/ssl1)

	t.Logf("480Hz harmonics: Clean h2=%.2e | Warm(0.25) H2=%+.1fdBc DC=%.2e | Warm(1.0) H2=%+.1fdBc H3=%+.1fdBc DC=%.2e",
		c2, h2LoDB, wLoDC, h2HiDB, h3HiDB, wHiDC)
	t.Logf("Character warmth: Neve H2=%+.1fdBc H3=%+.1fdBc DC=%.2e | Pultec H2=%+.1fdBc DC=%.2e | SSL H2=%+.1fdBc",
		neveH2DB, 20*math.Log10(neve3/neve1), neveDC, pultecH2DB, pultecDC, sslH2DB)

	// Warmth=0.25..1.0 hits the musical -38..-24 dBc 2nd-harmonic target window.
	if h2LoDB < -40 || h2LoDB > -32 {
		t.Fatalf("Warmth=0.25 H2=%+.1f dBc outside musical range [-40, -32]", h2LoDB)
	}
	if h2HiDB < -27 || h2HiDB > -22 {
		t.Fatalf("Warmth=1.0 H2=%+.1f dBc outside musical range [-27, -22]", h2HiDB)
	}
	// Even-harmonic (2nd) dominance over 3rd harmonic.
	if wHi2 <= wHi3*5 {
		t.Fatalf("Warmth=1.0 not 2nd-harmonic dominant: H2=%.1fdBc H3=%.1fdBc", h2HiDB, h3HiDB)
	}
	// Level compensation: fundamental stays within 0.5 dB of linear clean path.
	if drift := math.Abs(20 * math.Log10(wHi1/c1)); drift > 0.5 {
		t.Fatalf("Warmth=1.0 fundamental level drift %.2f dB exceeds 0.5 dB", drift)
	}
	// 15 Hz DC blocker suppresses asymmetric DC offset cleanly.
	if wLoDC > 2e-4 || wHiDC > 2e-4 || neveDC > 2e-4 || pultecDC > 2e-4 {
		t.Fatalf("DC offset too high: wLo=%.2e wHi=%.2e neve=%.2e pultec=%.2e", wLoDC, wHiDC, neveDC, pultecDC)
	}
	// Character warmth hierarchy: Neve & Pultec warmer than SSL.
	if !(neveH2DB > -37 && pultecH2DB > -39 && sslH2DB < neveH2DB-6) {
		t.Fatalf("unexpected character warmth hierarchy: Neve=%+.1f Pultec=%+.1f SSL=%+.1f dBc", neveH2DB, pultecH2DB, sslH2DB)
	}

	// Alias-clean upper-register check: a 15 kHz tone at 48 kHz would alias
	// 2*15 kHz -> 18 kHz and 3*15 kHz -> 3 kHz without band-limiting.
	eq, _ := NewEQ(rate, [4]Band{})
	_ = eq.SetStudio(EQStudioParams{Character: EQNeve, Warmth: 1.0, Air: 0.8})
	eq.Reset()
	const hiFreq = 15_000.0
	const alias2 = 18_000.0 // 48000 - 2*15000
	const alias3 = 3_000.0  // 48000 - 3*15000
	const warmup = 16_000
	const n = 16_000
	var reF, imF, reA2, imA2, reA3, imA3 float64
	for i := 0; i < warmup+n; i++ {
		in := float32(0.45 * detmath.Sin(2*math.Pi*hiFreq*float64(i)/rate))
		out, _ := eq.Process(in, in)
		if i >= warmup {
			v := float64(out)
			k := float64(i - warmup)
			sf, cf := detmath.Sincos(2 * math.Pi * hiFreq * k / rate)
			s2, c2 := detmath.Sincos(2 * math.Pi * alias2 * k / rate)
			s3, c3 := detmath.Sincos(2 * math.Pi * alias3 * k / rate)
			reF += v * cf
			imF += v * sf
			reA2 += v * c2
			imA2 += v * s2
			reA3 += v * c3
			imA3 += v * s3
		}
	}
	fund := 2 * math.Sqrt(reF*reF+imF*imF) / n
	a2DB := 20 * math.Log10(math.Max(1e-12, 2*math.Sqrt(reA2*reA2+imA2*imA2)/n)/fund)
	a3DB := 20 * math.Log10(math.Max(1e-12, 2*math.Sqrt(reA3*reA3+imA3*imA3)/n)/fund)
	t.Logf("15kHz upper-register aliasing (Neve Warmth=1 Air=0.8): alias2(18kHz)=%+.1fdBc alias3(3kHz)=%+.1fdBc", a2DB, a3DB)
	if a2DB > -45 || a3DB > -55 {
		t.Fatalf("upper-register aliasing too high: alias2=%+.1fdBc alias3=%+.1fdBc", a2DB, a3DB)
	}
}

func TestEQStudioSmoothLiveAutomationClickFree(t *testing.T) {
	const rate = 48_000
	eq, err := NewEQ(rate, [4]Band{
		{Enabled: true, Type: Peak, FrequencyHz: 1000, Q: 1.0, GainDB: 6},
	})
	if err != nil {
		t.Fatal(err)
	}
	seq := []EQStudioParams{
		{Character: EQClean, Air: 0.05},
		{Character: EQAir, Air: 1.0, Warmth: 0.2},
		{Character: EQPultec, Air: 0.2, Punch: 1.0, Warmth: 0.9},
		{Character: EQNeve, Air: 0.6, Punch: 0.2, Warmth: 0.7},
		{Character: EQSSL, Air: 0.0, Punch: 0.0, Warmth: 0.0},
		{Character: EQClean, Air: 1.0, Punch: 1.0, Warmth: 1.0},
		{Character: EQClean, Air: 0.01, Punch: 0.0, Warmth: 0.0},
	}

	// Drive a continuous 440 Hz tone and switch studio parameters every 25 ms.
	var prevL, prevR float64
	var maxStep float64
	frame := 0
	for stage, sp := range seq {
		if err := eq.SetStudio(sp); err != nil {
			t.Fatal(err)
		}
		if eq.Studio() != sp {
			t.Fatalf("stage %d: Studio()=%+v, want %+v", stage, eq.Studio(), sp)
		}
		for i := 0; i < 1200; i++ {
			in := float32(0.35 * detmath.Sin(2*math.Pi*440*float64(frame)/rate))
			l, r := eq.Process(in, -in)
			if !finite(float64(l)) || !finite(float64(r)) {
				t.Fatalf("stage %d frame %d nonfinite", stage, i)
			}
			if frame > 0 {
				step := math.Max(math.Abs(float64(l)-prevL), math.Abs(float64(r)-prevR))
				if step > maxStep {
					maxStep = step
				}
			}
			prevL, prevR = float64(l), float64(r)
			frame++
		}
	}
	t.Logf("live automation max sample-to-sample step = %.5f", maxStep)
	// A 440 Hz tone at amp 0.35 with +6 dB peak has max natural derivative ~0.04/sample;
	// a click/pop from unsmoothed switches would exceed 0.15+.
	if maxStep > 0.12 {
		t.Fatalf("live studio parameter transitions clicked: maxStep=%.5f", maxStep)
	}
	// Live transition from active legacy EQ -> studio mode -> back to legacy
	// must stay finite, bounded, and click-free.
	live, err := NewEQ(rate, [4]Band{
		{Enabled: true, Type: Peak, FrequencyHz: 800, Q: 1.2, GainDB: 4},
	})
	if err != nil {
		t.Fatal(err)
	}
	var livePrevL, livePrevR, liveMaxStep float64
	for f := 0; f < 3600; f++ {
		if f == 1200 {
			if err := live.SetStudio(EQStudioParams{Character: EQPultec, Air: 0.7, Punch: 0.8, Warmth: 0.7}); err != nil {
				t.Fatal(err)
			}
		}
		if f == 2400 {
			if err := live.SetStudio(DefaultEQStudioParams()); err != nil {
				t.Fatal(err)
			}
		}
		in := float32(0.3 * detmath.Sin(2*math.Pi*330*float64(f)/rate))
		l, r := live.Process(in, -in)
		if !finite(float64(l)) || !finite(float64(r)) {
			t.Fatalf("live legacy<->studio frame %d nonfinite", f)
		}
		if f > 0 && f < 2400 {
			step := math.Max(math.Abs(float64(l)-livePrevL), math.Abs(float64(r)-livePrevR))
			if step > liveMaxStep {
				liveMaxStep = step
			}
		}
		livePrevL, livePrevR = float64(l), float64(r)
	}
	if liveMaxStep > 0.12 {
		t.Fatalf("live legacy->studio transition clicked: maxStep=%.5f", liveMaxStep)
	}

	// Stereo channel symmetry: swapping (L, R) produces bit-identical swapped outputs.
	symA, _ := NewEQ(rate, [4]Band{{Enabled: true, Type: Peak, FrequencyHz: 1100, Q: 1.3, GainDB: 5}})
	symB, _ := NewEQ(rate, [4]Band{{Enabled: true, Type: Peak, FrequencyHz: 1100, Q: 1.3, GainDB: 5}})
	spSym := EQStudioParams{Character: EQNeve, Air: 0.6, Punch: 0.5, Warmth: 0.8}
	_ = symA.SetStudio(spSym)
	_ = symB.SetStudio(spSym)
	for i := 0; i < 1024; i++ {
		inL := float32(0.45 * detmath.Sin(2*math.Pi*220*float64(i)/rate))
		inR := float32(0.35 * detmath.Sin(2*math.Pi*990*float64(i)/rate))
		al, ar := symA.Process(inL, inR)
		bl, br := symB.Process(inR, inL)
		if math.Float32bits(al) != math.Float32bits(br) || math.Float32bits(ar) != math.Float32bits(bl) {
			t.Fatalf("stereo symmetry mismatch at frame %d: (%x,%x) vs (%x,%x)",
				i, math.Float32bits(al), math.Float32bits(ar), math.Float32bits(br), math.Float32bits(bl))
		}
	}
}

func TestEQStudioSilentTailZeroSubnormals(t *testing.T) {
	const rate = 48_000
	bands := [4]Band{
		{Enabled: true, Type: LowShelf, FrequencyHz: 90, Q: 1, GainDB: 4},
		{Enabled: true, Type: Peak, FrequencyHz: 1200, Q: 1.5, GainDB: 6},
		{Enabled: true, Type: HighShelf, FrequencyHz: 8000, Q: 1, GainDB: 3},
	}

	// Run 10 seconds of silence after a 250 ms burst + control ramp-to-zero so
	// every biquad, 15 Hz DC blocker, and 12 ms control smoother crosses the
	// float32 and float64 subnormal thresholds and proves flush correctness.
	for _, ch := range []EQCharacter{EQClean, EQPultec, EQNeve, EQSSL, EQAir} {
		eq, err := NewEQ(rate, bands)
		if err != nil {
			t.Fatal(err)
		}
		if err := eq.SetStudio(EQStudioParams{Character: ch, Air: 1.0, Punch: 1.0, Warmth: 1.0}); err != nil {
			t.Fatal(err)
		}
		eq.Reset()
		if !eq.Silent() {
			t.Fatalf("char=%s fresh Reset() EQ did not report Silent()", ch)
		}

		const burstFrames = rate / 4
		const tailFrames = 10 * rate
		for frame := 0; frame < burstFrames+tailFrames; frame++ {
			if frame == burstFrames {
				// Glide non-floor studio controls toward 0 while staying in studio mode.
				next := EQStudioParams{Character: ch, Air: 0, Punch: 0, Warmth: 0}
				if ch == EQClean {
					// Keep studio active on EQClean via a tiny Air floor while Punch & Warmth glide to 0.
					next.Air = 0.05
				}
				if err := eq.SetStudio(next); err != nil {
					t.Fatal(err)
				}
			}
			var x float32
			if frame < burstFrames {
				x = float32(0.55 * detmath.Sin(2*math.Pi*110*float64(frame)/rate))
			}
			l, r := eq.Process(x, -x)
			if !finite(float64(l)) || !finite(float64(r)) {
				t.Fatalf("char=%s frame=%d nonfinite (%g,%g)", ch, frame, l, r)
			}
			if subnormal.Enabled && (subnormal.Is(l) || subnormal.Is(r)) {
				t.Fatalf("char=%s frame=%d emitted subnormal float32 (%g,%g)", ch, frame, l, r)
			}
			if subnormal.Enabled && eq.studio.frames%subnormal.SweepFrames == 0 {
				s := &eq.studio
				checks := []struct {
					name string
					val  float64
				}{
					{"airGain", s.airGain},
					{"punchBoost", s.punchBoost},
					{"punchDip", s.punchDip},
					{"sheenGain", s.sheenGain},
					{"sslLowCut", s.sslLowCut},
					{"sslHiBoost", s.sslHiBoost},
					{"warmK", s.warmK},
					{"warmBD", s.warmBD},
					{"bpf75.z1[0]", s.bpf75.z1[0]},
					{"bpf75.z1[1]", s.bpf75.z1[1]},
					{"bpf75.z2[0]", s.bpf75.z2[0]},
					{"bpf75.z2[1]", s.bpf75.z2[1]},
					{"bpf220.z1[0]", s.bpf220.z1[0]},
					{"bpf220.z1[1]", s.bpf220.z1[1]},
					{"bpf220.z2[0]", s.bpf220.z2[0]},
					{"bpf220.z2[1]", s.bpf220.z2[1]},
					{"sslLowMid.z1[0]", s.sslLowMid.z1[0]},
					{"sslLowMid.z1[1]", s.sslLowMid.z1[1]},
					{"sslHiMid.z1[0]", s.sslHiMid.z1[0]},
					{"sslHiMid.z1[1]", s.sslHiMid.z1[1]},
					{"sheenHP.z1[0]", s.sheenHP.z1[0]},
					{"sheenHP.z1[1]", s.sheenHP.z1[1]},
					{"airHP.z1[0]", s.airHP.z1[0]},
					{"airHP.z1[1]", s.airHP.z1[1]},
					{"satLP.z1[0]", s.satLP.z1[0]},
					{"satLP.z1[1]", s.satLP.z1[1]},
					{"satLP.z2[0]", s.satLP.z2[0]},
					{"satLP.z2[1]", s.satLP.z2[1]},
					{"dcIn[0]", s.dcIn[0]},
					{"dcIn[1]", s.dcIn[1]},
					{"dcOut[0]", s.dcOut[0]},
					{"dcOut[1]", s.dcOut[1]},
					{"userFilters[0].z1[0]", s.userFilters[0].z1[0]},
					{"userFilters[0].z1[1]", s.userFilters[0].z1[1]},
					{"userFilters[1].z1[0]", s.userFilters[1].z1[0]},
					{"userFilters[1].z1[1]", s.userFilters[1].z1[1]},
					{"userFilters[2].z1[0]", s.userFilters[2].z1[0]},
					{"userFilters[2].z1[1]", s.userFilters[2].z1[1]},
				}
				for _, ck := range checks {
					if isSubnormal64(ck.val) {
						t.Fatalf("char=%s frame=%d %s stalled as float64 subnormal: %g", ch, frame, ck.name, ck.val)
					}
				}
			}
		}

		if subnormal.Enabled {
			s := &eq.studio
			if ch == EQClean {
				if s.punchBoost != 0 || s.punchDip != 0 || s.warmK != 0 {
					t.Fatalf("char=clean smoothed controls did not flush to exact 0: punch=(%g,%g) warmK=%g",
						s.punchBoost, s.punchDip, s.warmK)
				}
			}
			if ch == EQAir && (s.punchBoost != 0 || s.punchDip != 0 || s.warmK != 0) {
				t.Fatalf("char=air smoothed controls did not flush to exact 0: punch=(%g,%g) warmK=%g",
					s.punchBoost, s.punchDip, s.warmK)
			}
			if !eq.Silent() {
				t.Fatalf("char=%s did not reach Silent() after 10 s silent tail", ch)
			}
		}
	}
}
