//go:build !tinygo

package fx

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
	"m31labs.dev/cicada/kernel/dsp/subnormal/subnormaltest"
)

func TestDelayStudioEnumsAndValidation(t *testing.T) {
	if !DelayStudioEnabled {
		t.Fatal("DelayStudioEnabled should be true in native builds")
	}
	for m := DelayMode(0); m < DelayModeCount; m++ {
		name := m.String()
		got, ok := ParseDelayMode(name)
		if !ok || got != m {
			t.Fatalf("ParseDelayMode(%q) = (%v, %v), want (%v, true)", name, got, ok, m)
		}
	}
	if _, ok := ParseDelayMode("invalid"); ok {
		t.Fatal("ParseDelayMode accepted invalid name")
	}
	if got := DelayModeCount.String(); got != "unknown" {
		t.Fatalf("out-of-range mode String() = %q, want unknown", got)
	}

	def := DefaultDelayStudioParams()
	if !def.IsLegacy() {
		t.Fatalf("DefaultDelayStudioParams().IsLegacy() = false: %+v", def)
	}
	if err := def.Validate(); err != nil {
		t.Fatalf("DefaultDelayStudioParams().Validate() = %v", err)
	}

	nonLegacy := []DelayStudioParams{
		{Mode: DelayTape, Width: 0.7},
		{Mode: DelayBBD, Width: 0.7},
		{Mode: DelayDuck, Width: 0.7},
		{Mode: DelayShimmer, Width: 0.7},
		{Mode: DelayLegacy, Mod: 0.3, Width: 0.7},
		{Mode: DelayLegacy, Duck: 0.4, Width: 0.7},
		{Mode: DelayLegacy, Drive: 0.25, Width: 0.7},
		{Mode: DelayLegacy, Width: 0.0},
		{Mode: DelayLegacy, Width: 1.0},
	}
	for _, p := range nonLegacy {
		if p.IsLegacy() {
			t.Fatalf("expected non-legacy for %+v", p)
		}
		if err := p.Validate(); err != nil {
			t.Fatalf("unexpected validation error for %+v: %v", p, err)
		}
	}

	bad := []DelayStudioParams{
		{Mode: DelayModeCount, Width: 0.7},
		{Mode: DelayTape, Mod: -0.01, Width: 0.7},
		{Mode: DelayTape, Mod: 1.01, Width: 0.7},
		{Mode: DelayTape, Duck: -0.01, Width: 0.7},
		{Mode: DelayTape, Duck: 1.01, Width: 0.7},
		{Mode: DelayTape, Drive: -0.01, Width: 0.7},
		{Mode: DelayTape, Drive: 1.01, Width: 0.7},
		{Mode: DelayTape, Width: -0.01},
		{Mode: DelayTape, Width: 1.01},
		{Mode: DelayTape, Mod: math.NaN(), Width: 0.7},
		{Mode: DelayTape, Duck: math.Inf(1), Width: 0.7},
		{Mode: DelayTape, Drive: math.Inf(-1), Width: 0.7},
	}
	d, err := NewDelay(48_000, 120_000)
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range bad {
		if err := d.SetStudio(p); err == nil {
			t.Fatalf("case %d accepted invalid DelayStudioParams %+v", i, p)
		}
	}
}

func TestDelayStudioLegacyBitIdentity(t *testing.T) {
	for _, rate := range []int{44_100, 48_000, 96_000} {
		for _, pingPong := range []bool{false, true} {
			a, err := NewDelay(rate, 120_000)
			if err != nil {
				t.Fatal(err)
			}
			b, err := NewDelay(rate, 120_000)
			if err != nil {
				t.Fatal(err)
			}
			c, err := NewDelay(rate, 120_000)
			if err != nil {
				t.Fatal(err)
			}

			p := DelayParams{
				Division:   FreeDelay,
				TimeMs:     37.5,
				Feedback:   0.65,
				DampHz:     5_500,
				PingPong:   pingPong,
				Width:      0.85,
				Mix:        0.7,
				HighpassHz: 140,
			}
			for _, d := range []*Delay{a, b, c} {
				if err := d.SetParams(p); err != nil {
					t.Fatal(err)
				}
			}

			if err := b.SetStudio(DefaultDelayStudioParams()); err != nil {
				t.Fatal(err)
			}
			// Engage studio shimmer+tape on c, process frames, then revert to legacy.
			if err := c.SetStudio(DelayStudioParams{Mode: DelayShimmer, Mod: 0.8, Duck: 0.6, Drive: 0.7, Width: 0.9}); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 1024; i++ {
				c.Process(0.5, -0.4)
			}
			if err := c.SetStudio(DefaultDelayStudioParams()); err != nil {
				t.Fatal(err)
			}

			a.Reset()
			b.Reset()
			c.Reset()

			for i := 0; i < 8_000; i++ {
				if i == 4_000 {
					p2 := p
					p2.Division = Eighth
					p2.TimeMs = 0
					p2.Feedback = 0.5
					p2.Mix = 0.55
					_ = a.SetParams(p2)
					_ = b.SetParams(p2)
					_ = c.SetParams(p2)
					_ = a.SetTempo(96_000)
					_ = b.SetTempo(96_000)
					_ = c.SetTempo(96_000)
				}
				var inL, inR float32
				if i < 2_500 || (i >= 3_200 && i < 5_000) {
					inL = float32(0.55 * detmath.Sin(2*math.Pi*330*float64(i)/float64(rate)))
					inR = float32(0.45 * detmath.Sin(2*math.Pi*495*float64(i)/float64(rate)))
				}
				al, ar := a.Process(inL, inR)
				bl, br := b.Process(inL, inR)
				cl, cr := c.Process(inL, inR)
				if math.Float32bits(al) != math.Float32bits(bl) || math.Float32bits(ar) != math.Float32bits(br) {
					t.Fatalf("rate=%d pp=%v frame=%d default-studio mismatch: (%x,%x) vs (%x,%x)",
						rate, pingPong, i, math.Float32bits(al), math.Float32bits(ar), math.Float32bits(bl), math.Float32bits(br))
				}
				if math.Float32bits(al) != math.Float32bits(cl) || math.Float32bits(ar) != math.Float32bits(cr) {
					t.Fatalf("rate=%d pp=%v frame=%d reverted-studio mismatch: (%x,%x) vs (%x,%x)",
						rate, pingPong, i, math.Float32bits(al), math.Float32bits(ar), math.Float32bits(cl), math.Float32bits(cr))
				}
			}
		}
	}
}

func TestDelayStudioModesFiniteAllocFreeResetAndDeterminism(t *testing.T) {
	configs := []DelayStudioParams{
		{Mode: DelayTape, Mod: 0.4, Duck: 0.0, Drive: 0.5, Width: 0.75},
		{Mode: DelayBBD, Mod: 0.35, Duck: 0.2, Drive: 0.4, Width: 0.8},
		{Mode: DelayDuck, Mod: 0.2, Duck: 0.0, Drive: 0.2, Width: 0.7},
		{Mode: DelayShimmer, Mod: 0.5, Duck: 0.1, Drive: 0.3, Width: 0.85},
		{Mode: DelayLegacy, Mod: 0.4, Duck: 0.3, Drive: 0.3, Width: 0.9},
	}
	for _, rate := range []int{44_100, 48_000, 96_000} {
		for _, sp := range configs {
			render := func(d *Delay) [2][3072]float32 {
				var out [2][3072]float32
				for i := range 3072 {
					var inL, inR float32
					if i < 1500 {
						inL = float32(0.5 * detmath.Sin(2*math.Pi*260*float64(i)/float64(rate)))
						inR = float32(0.4 * detmath.Sin(2*math.Pi*390*float64(i)/float64(rate)))
					}
					l, r := d.Process(inL, inR)
					if !finite(float64(l)) || !finite(float64(r)) {
						t.Fatalf("rate=%d mode=%s frame=%d nonfinite (%g,%g)", rate, sp.Mode, i, l, r)
					}
					if subnormal.Enabled && (subnormal.Is(l) || subnormal.Is(r)) {
						t.Fatalf("rate=%d mode=%s frame=%d subnormal (%g,%g)", rate, sp.Mode, i, l, r)
					}
					if math.Abs(float64(l)) > 6 || math.Abs(float64(r)) > 6 {
						t.Fatalf("rate=%d mode=%s frame=%d out of bounds (%g,%g)", rate, sp.Mode, i, l, r)
					}
					out[0][i], out[1][i] = l, r
				}
				if d.Fault() {
					t.Fatalf("rate=%d mode=%s faulted", rate, sp.Mode)
				}
				return out
			}

			d1, _ := NewDelay(rate, 120_000)
			d2, _ := NewDelay(rate, 120_000)
			p := DelayParams{Division: FreeDelay, TimeMs: 28, Feedback: 0.65, DampHz: 7_000, Width: 1, Mix: 0.85, HighpassHz: 80}
			_ = d1.SetParams(p)
			_ = d1.SetStudio(sp)
			// Reverse setup order on d2.
			_ = d2.SetStudio(sp)
			_ = d2.SetParams(p)
			d1.Reset()
			d2.Reset()

			if !d1.Silent() {
				t.Fatalf("rate=%d mode=%s not silent after Reset", rate, sp.Mode)
			}
			if d1.LatencyFrames() != 0 {
				t.Fatalf("latency = %d, want 0", d1.LatencyFrames())
			}

			out1 := render(d1)
			out2 := render(d2)
			if d1.Silent() {
				t.Fatalf("rate=%d mode=%s stayed silent after audio", rate, sp.Mode)
			}
			for i := range 3072 {
				if math.Float32bits(out1[0][i]) != math.Float32bits(out2[0][i]) ||
					math.Float32bits(out1[1][i]) != math.Float32bits(out2[1][i]) {
					t.Fatalf("rate=%d mode=%s frame=%d nondeterministic across instances", rate, sp.Mode, i)
				}
			}

			d1.Reset()
			if !d1.Silent() {
				t.Fatalf("rate=%d mode=%s not silent after second Reset", rate, sp.Mode)
			}
			out3 := render(d1)
			for i := range 3072 {
				if math.Float32bits(out1[0][i]) != math.Float32bits(out3[0][i]) ||
					math.Float32bits(out1[1][i]) != math.Float32bits(out3[1][i]) {
					t.Fatalf("rate=%d mode=%s frame=%d Reset() nondeterministic", rate, sp.Mode, i)
				}
			}
		}
	}

	// Zero heap allocations on all hot audio & control paths.
	d, _ := NewDelay(48_000, 120_000)
	p := DelayParams{Division: Eighth, Feedback: 0.6, DampHz: 6_000, Width: 1, Mix: 0.8}
	sp := DelayStudioParams{Mode: DelayShimmer, Mod: 0.5, Duck: 0.4, Drive: 0.5, Width: 0.8}
	_ = d.SetParams(p)
	_ = d.SetStudio(sp)
	d.Reset()
	if allocs := testing.AllocsPerRun(1_000, func() { d.Process(0.3, -0.25) }); allocs != 0 {
		t.Fatalf("studio Delay.Process allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { _ = d.SetStudio(sp) }); allocs != 0 {
		t.Fatalf("Delay.SetStudio allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { _ = d.SetParams(p) }); allocs != 0 {
		t.Fatalf("Delay.SetParams in studio mode allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { _ = d.SetTempo(110_000) }); allocs != 0 {
		t.Fatalf("Delay.SetTempo in studio mode allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { d.Reset() }); allocs != 0 {
		t.Fatalf("Delay.Reset in studio mode allocated %g", allocs)
	}
}

func TestDelayStudioDuckingAttenuationAndSilenceBloom(t *testing.T) {
	const rate = 48_000
	base := DelayParams{
		Division: FreeDelay,
		TimeMs:   250,
		Feedback: 0.82,
		DampHz:   10_000,
		Width:    1,
		Mix:      1, // pure wet send so we measure wet echo ducking & bloom directly
	}

	run := func(sp DelayStudioParams) (duringBurstRMS, gapBloomRMS float64, trace []float32) {
		d, err := NewDelay(rate, 120_000)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.SetParams(base); err != nil {
			t.Fatal(err)
		}
		if err := d.SetStudio(sp); err != nil {
			t.Fatal(err)
		}
		d.Reset()

		burstEnd := (750 * rate) / 1000 // 750 ms phrase
		measBurstStart := (500 * rate) / 1000
		measGapStart := (1050 * rate) / 1000
		measGapEnd := (1400 * rate) / 1000
		total := (1600 * rate) / 1000

		trace = make([]float32, total)
		var burstPow, gapPow float64
		var burstN, gapN int
		noise := subnormaltest.Noise(91)
		for i := 0; i < total; i++ {
			var in float32
			if i < burstEnd {
				// Broadband phrase signal avoids pure-tone comb aliasing against TimeMs.
				in = float32(0.55 * noise())
			}
			l, r := d.Process(in, in)
			trace[i] = l
			e := 0.5 * (float64(l)*float64(l) + float64(r)*float64(r))
			if i >= measBurstStart && i < burstEnd {
				burstPow += e
				burstN++
			}
			if i >= measGapStart && i < measGapEnd {
				gapPow += e
				gapN++
			}
		}
		return math.Sqrt(burstPow / float64(burstN)), math.Sqrt(gapPow / float64(gapN)), trace
	}

	// 1. Mode == DelayDuck with Duck == 0 uses built-in floor max(Duck, 0.55).
	duckDefBurst, duckDefGap, traceDef := run(DelayStudioParams{Mode: DelayDuck, Duck: 0, Width: 0.7})
	_, _, traceFloor := run(DelayStudioParams{Mode: DelayDuck, Duck: 0.55, Width: 0.7})
	for i := range traceDef {
		if math.Float32bits(traceDef[i]) != math.Float32bits(traceFloor[i]) {
			t.Fatalf("DelayDuck Duck=0 differed from Duck=0.55 at frame %d", i)
		}
	}

	// 2. Compare against unducked reference with matching studio stereo geometry.
	refBurst, refGap, _ := run(DelayStudioParams{Mode: DelayLegacy, Duck: 0, Width: 0.7})
	duckHardBurst, duckHardGap, _ := run(DelayStudioParams{Mode: DelayDuck, Duck: 1.0, Width: 0.7})
	tapeDuckBurst, tapeDuckGap, _ := run(DelayStudioParams{Mode: DelayTape, Duck: 0.85, Width: 0.7})
	tapeDryBurst, _, _ := run(DelayStudioParams{Mode: DelayTape, Duck: 0, Width: 0.7})

	attDB := 20 * math.Log10(refBurst/duckDefBurst)
	bloomDB := 20 * math.Log10(duckDefGap/duckDefBurst)
	gapRecovery := duckDefGap / refGap

	t.Logf("Duck(default 0.55): burst=%.4f (%.1f dB ducked vs ref=%.4f), gap=%.4f (+%.1f dB bloom, %.2fx refGap=%.4f)",
		duckDefBurst, attDB, refBurst, duckDefGap, bloomDB, gapRecovery, refGap)
	t.Logf("Duck(1.0): burst=%.4f gap=%.4f | TapeDuck(0.85): burst=%.4f (vs Tape %.4f) gap=%.4f",
		duckHardBurst, duckHardGap, tapeDuckBurst, tapeDryBurst, tapeDuckGap)

	if attDB < 10.0 {
		t.Fatalf("DelayDuck attenuation during dry burst too weak: %.2f dB (want >= 10 dB)", attDB)
	}
	if bloomDB < 4.0 {
		t.Fatalf("DelayDuck echoes did not bloom in silence gap: %+.2f dB (want >= +4 dB)", bloomDB)
	}
	if gapRecovery < 0.70 {
		t.Fatalf("DelayDuck gap recovery too low: %.2f of unducked ref", gapRecovery)
	}
	if duckHardBurst >= duckDefBurst*0.75 {
		t.Fatalf("Duck=1.0 did not duck deeper than default 0.55 floor: %.4f vs %.4f", duckHardBurst, duckDefBurst)
	}
	if tapeDuckBurst >= tapeDryBurst*0.35 || tapeDuckGap <= tapeDuckBurst*1.5 {
		t.Fatalf("Duck=0.85 on DelayTape ineffective: burst=%.4f (ref %.4f), gap=%.4f", tapeDuckBurst, tapeDryBurst, tapeDuckGap)
	}
}

func TestDelayStudioShimmerOctaveEnergyAndSpread(t *testing.T) {
	const rate = 48_000
	const f0 = 440.0

	measureBands := func(sp DelayStudioParams) (fund, oct, sideRatio, maxStep float64) {
		d, err := NewDelay(rate, 120_000)
		if err != nil {
			t.Fatal(err)
		}
		p := DelayParams{
			Division: FreeDelay,
			TimeMs:   90,
			Feedback: 0.68,
			DampHz:   10_000,
			Width:    1,
			Mix:      1,
		}
		if err := d.SetParams(p); err != nil {
			t.Fatal(err)
		}
		if err := d.SetStudio(sp); err != nil {
			t.Fatal(err)
		}
		d.Reset()

		burstEnd := rate / 2
		measStart := rate / 2
		measEnd := (3 * rate) / 2
		// Integrate DFT energy across narrow bands around f0 (440 Hz) and +12 st
		// (880 Hz) so lush wow modulation sidebands are captured cleanly.
		const halfBins = 8
		var reF, imF [2*halfBins + 1]float64
		var reO, imO [2*halfBins + 1]float64
		var midPow, sidePow float64
		var prevL float64
		for i := 0; i < measEnd; i++ {
			var in float32
			if i < burstEnd {
				in = float32(0.45 * detmath.Sin(2*math.Pi*f0*float64(i)/rate))
			}
			l, r := d.Process(in, in)
			fl, fr := float64(l), float64(r)
			if i >= measStart {
				if i > measStart {
					step := math.Abs(fl - prevL)
					if step > maxStep {
						maxStep = step
					}
				}
				prevL = fl
				m := 0.5 * (fl + fr)
				s := 0.5 * (fl - fr)
				midPow += m * m
				sidePow += s * s

				k := float64(i - measStart)
				for b := -halfBins; b <= halfBins; b++ {
					idx := b + halfBins
					sf, cf := detmath.Sincos(2 * math.Pi * (f0 + float64(b)) * k / rate)
					so, co := detmath.Sincos(2 * math.Pi * (2*f0 + float64(b)) * k / rate)
					reF[idx] += m * cf
					imF[idx] += m * sf
					reO[idx] += m * co
					imO[idx] += m * so
				}
			}
		}
		n := float64(measEnd - measStart)
		var fPow, oPow float64
		for idx := range reF {
			af := 2 * math.Hypot(reF[idx], imF[idx]) / n
			ao := 2 * math.Hypot(reO[idx], imO[idx]) / n
			fPow += af * af
			oPow += ao * ao
		}
		fund = math.Sqrt(fPow)
		oct = math.Sqrt(oPow)
		sideRatio = math.Sqrt(sidePow / (midPow + 1e-18))
		return
	}

	legFund, legOct, _, _ := measureBands(DefaultDelayStudioParams())
	shimFund, shimOct, shimSide, shimStep := measureBands(DelayStudioParams{Mode: DelayShimmer, Mod: 0.2, Width: 0.85})
	monoFund, monoOct, monoSide, _ := measureBands(DelayStudioParams{Mode: DelayShimmer, Mod: 0.2, Width: 0.0})

	t.Logf("Legacy:  f0=%.5f +12st=%.6f", legFund, legOct)
	t.Logf("Shimmer: f0=%.5f +12st=%.6f side/mid=%.3f maxStep=%.4f", shimFund, shimOct, shimSide, shimStep)
	t.Logf("Shimmer(Width=0): f0=%.5f +12st=%.6f side/mid=%.6f", monoFund, monoOct, monoSide)

	if shimOct < 0.015 || shimOct < legOct*20+0.01 {
		t.Fatalf("DelayShimmer lacks +12 st octave energy: shimmer=%.6f legacy=%.6f", shimOct, legOct)
	}
	if shimStep > 0.15 {
		t.Fatalf("DelayShimmer tail had click/discontinuity: maxStep=%.4f", shimStep)
	}
	if shimSide < 0.12 {
		t.Fatalf("DelayShimmer lacks stereo shimmer spread at Width=0.85: side/mid=%.4f", shimSide)
	}
	if monoSide > 1e-6 {
		t.Fatalf("DelayShimmer Width=0 not mono: side/mid=%.6f", monoSide)
	}
}

func TestDelayStudioBBDAndTapeCharacter(t *testing.T) {
	const rate = 48_000
	measureToneRMS := func(sp DelayStudioParams, freqHz, amp float64) float64 {
		d, err := NewDelay(rate, 120_000)
		if err != nil {
			t.Fatal(err)
		}
		p := DelayParams{
			Division: FreeDelay,
			TimeMs:   40,
			Feedback: 0.65,
			DampHz:   12_000,
			Width:    1,
			Mix:      1,
		}
		_ = d.SetParams(p)
		_ = d.SetStudio(sp)
		d.Reset()
		const warmup = 16_000
		const n = 12_000
		var pow float64
		for i := 0; i < warmup+n; i++ {
			in := float32(amp * detmath.Sin(2*math.Pi*freqHz*float64(i)/rate))
			l, r := d.Process(in, in)
			if i >= warmup {
				pow += 0.5 * (float64(l)*float64(l) + float64(r)*float64(r))
			}
		}
		return math.Sqrt(pow / n)
	}

	// 1. BBD (2-pole ~3.8 kHz anti-image LPF) is significantly darker at 7.5 kHz
	// than both legacy and tape.
	legHF := measureToneRMS(DefaultDelayStudioParams(), 7_500, 0.2)
	tapeHF := measureToneRMS(DelayStudioParams{Mode: DelayTape, Width: 0.7}, 7_500, 0.2)
	bbdHF := measureToneRMS(DelayStudioParams{Mode: DelayBBD, Width: 0.7}, 7_500, 0.2)
	t.Logf("7.5 kHz wet RMS: legacy=%.4f tape=%.4f bbd=%.4f", legHF, tapeHF, bbdHF)
	if !(bbdHF < tapeHF*0.55 && bbdHF < legHF*0.40) {
		t.Fatalf("DelayBBD not darker than legacy/tape at 7.5 kHz: legacy=%.4f tape=%.4f bbd=%.4f", legHF, tapeHF, bbdHF)
	}
	if tapeHF >= legHF*0.92 {
		t.Fatalf("DelayTape lacks gentle progressive HF rolloff vs legacy: legacy=%.4f tape=%.4f", legHF, tapeHF)
	}

	// 2. Tape 90 Hz head-bump boosts 90 Hz relative to 1 kHz on the wet tap
	// (measured at Feedback=0 to isolate pure EQ transfer without comb resonance).
	measureTapEQ := func(sp DelayStudioParams, freqHz float64) float64 {
		d, _ := NewDelay(rate, 120_000)
		_ = d.SetParams(DelayParams{Division: FreeDelay, TimeMs: 40, Feedback: 0, DampHz: 16_000, Width: 1, Mix: 1})
		_ = d.SetStudio(sp)
		d.Reset()
		const warmup = 8_000
		const n = 12_000
		var pow float64
		for i := 0; i < warmup+n; i++ {
			in := float32(0.12 * detmath.Sin(2*math.Pi*freqHz*float64(i)/rate))
			l, r := d.Process(in, in)
			if i >= warmup {
				pow += 0.5 * (float64(l)*float64(l) + float64(r)*float64(r))
			}
		}
		return math.Sqrt(pow / n)
	}
	tape90 := measureTapEQ(DelayStudioParams{Mode: DelayTape, Width: 0.0}, 90)
	tape1k := measureTapEQ(DelayStudioParams{Mode: DelayTape, Width: 0.0}, 1000)
	flat90 := measureTapEQ(DelayStudioParams{Mode: DelayLegacy, Width: 0.0}, 90)
	flat1k := measureTapEQ(DelayStudioParams{Mode: DelayLegacy, Width: 0.0}, 1000)
	bumpDB := 20 * math.Log10((tape90/tape1k)/(flat90/flat1k))
	t.Logf("Tape 90 Hz head-bump vs 1 kHz: %+.2f dB", bumpDB)
	if bumpDB < 2.2 || bumpDB > 4.5 {
		t.Fatalf("DelayTape 90 Hz head-bump out of range: %+.2f dB", bumpDB)
	}

	// 3. Drive adds warm harmonics while keeping DC blocked.
	measureHarmonics := func(drive float64) (h1, h2, h3, dc float64) {
		d, _ := NewDelay(rate, 120_000)
		_ = d.SetParams(DelayParams{Division: FreeDelay, TimeMs: 25, Feedback: 0.55, DampHz: 14_000, Width: 1, Mix: 1})
		_ = d.SetStudio(DelayStudioParams{Mode: DelayTape, Mod: 0, Drive: drive, Width: 0.0})
		d.Reset()
		const freq = 480.0
		const warmup = 16_000
		const n = 12_000
		var re1, im1, re2, im2, re3, im3, sum float64
		for i := 0; i < warmup+n; i++ {
			in := float32(0.45 * detmath.Sin(2*math.Pi*freq*float64(i)/rate))
			l, _ := d.Process(in, in)
			if i >= warmup {
				v := float64(l)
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
	c1, c2, c3, cDC := measureHarmonics(0)
	d1, d2, d3, dDC := measureHarmonics(1.0)
	t.Logf("Tape Drive=0: h1=%.4f thd=%.4f dc=%.2e | Drive=1: h1=%.4f thd=%.4f dc=%.2e",
		c1, math.Hypot(c2, c3)/c1, cDC, d1, math.Hypot(d2, d3)/d1, dDC)
	if math.Hypot(d2, d3)/d1 <= math.Hypot(c2, c3)/c1*1.4 {
		t.Fatalf("Drive=1.0 did not increase analog harmonic saturation")
	}
	if dDC > 1e-3 || cDC > 1e-3 {
		t.Fatalf("Tape DC blocker failed: drive0=%g drive1=%g", cDC, dDC)
	}
}

func TestDelayStudioBoundedStabilityAutomationAndFault(t *testing.T) {
	const rate = 48_000
	for _, mode := range []DelayMode{DelayTape, DelayBBD, DelayDuck, DelayShimmer} {
		d, err := NewDelay(rate, 120_000)
		if err != nil {
			t.Fatal(err)
		}
		p := DelayParams{Division: FreeDelay, TimeMs: 13, Feedback: 0.95, DampHz: 16_000, PingPong: true, Width: 1, Mix: 1}
		if err := d.SetParams(p); err != nil {
			t.Fatal(err)
		}
		if err := d.SetStudio(DelayStudioParams{Mode: mode, Mod: 1.0, Duck: 0.0, Drive: 1.0, Width: 1.0}); err != nil {
			t.Fatal(err)
		}
		d.Reset()
		for i := 0; i < 60_000; i++ {
			inL := float32(0.95 * detmath.Sin(2*math.Pi*90*float64(i)/rate))
			inR := float32(-0.95 * detmath.Sin(2*math.Pi*135*float64(i)/rate))
			l, r := d.Process(inL, inR)
			if !finite(float64(l)) || !finite(float64(r)) || math.Abs(float64(l)) > 5 || math.Abs(float64(r)) > 5 {
				t.Fatalf("mode=%s unstable at frame %d: (%g,%g)", mode, i, l, r)
			}
		}
		if d.Fault() {
			t.Fatalf("mode=%s faulted during max feedback/drive stress", mode)
		}
	}

	// Live automation & mode switching should remain smooth and click-free.
	d, _ := NewDelay(rate, 120_000)
	_ = d.SetParams(DelayParams{Division: Eighth, Feedback: 0.55, DampHz: 8_000, Width: 1, Mix: 0.65})
	d.Reset()
	seq := []DelayStudioParams{
		{Mode: DelayTape, Mod: 0.3, Drive: 0.4, Width: 0.7},
		{Mode: DelayBBD, Mod: 0.5, Drive: 0.6, Width: 0.8},
		{Mode: DelayDuck, Mod: 0.1, Duck: 0.7, Width: 0.6},
		{Mode: DelayShimmer, Mod: 0.4, Drive: 0.3, Width: 0.9},
		DefaultDelayStudioParams(),
	}
	var prevL, prevR float32
	for stage, sp := range seq {
		if err := d.SetStudio(sp); err != nil {
			t.Fatal(err)
		}
		if d.Studio() != sp {
			t.Fatalf("Studio() = %+v, want %+v", d.Studio(), sp)
		}
		for i := 0; i < 1200; i++ {
			idx := stage*1200 + i
			in := float32(0.35 * detmath.Sin(2*math.Pi*220*float64(idx)/rate))
			l, r := d.Process(in, in)
			if !finite(float64(l)) || !finite(float64(r)) {
				t.Fatalf("stage %d frame %d nonfinite", stage, i)
			}
			if idx > 0 && stage < len(seq)-1 {
				if math.Abs(float64(l-prevL)) > 0.35 || math.Abs(float64(r-prevR)) > 0.35 {
					t.Fatalf("stage %d frame %d click spike: (%g,%g) -> (%g,%g)", stage, i, prevL, prevR, l, r)
				}
			}
			prevL, prevR = l, r
		}
	}

	// NaN fault & Reset recovery.
	_ = d.SetStudio(DelayStudioParams{Mode: DelayTape, Drive: 0.5, Width: 0.7})
	d.Process(float32(math.NaN()), 0)
	if !d.Fault() {
		t.Fatal("studio delay did not fault on NaN")
	}
	if l, r := d.Process(0.3, 0.3); l != 0 || r != 0 {
		t.Fatalf("faulted studio delay emitted (%g,%g)", l, r)
	}
	d.Reset()
	if d.Fault() {
		t.Fatal("Reset did not clear fault")
	}
}

func TestDelayStudioZeroSubnormalsAcrossLongSilentTails(t *testing.T) {
	const rate = 48_000
	for _, mode := range []DelayMode{DelayTape, DelayBBD, DelayDuck, DelayShimmer} {
		d, err := NewDelay(rate, 120_000)
		if err != nil {
			t.Fatal(err)
		}
		p := DelayParams{
			Division:   FreeDelay,
			TimeMs:     12,
			Feedback:   0.65,
			DampHz:     2_000,
			PingPong:   true,
			Width:      1,
			Mix:        1,
			HighpassHz: 120,
		}
		if err := d.SetParams(p); err != nil {
			t.Fatal(err)
		}
		if err := d.SetStudio(DelayStudioParams{Mode: mode, Mod: 0.7, Duck: 0.6, Drive: 0.6, Width: 0.9}); err != nil {
			t.Fatal(err)
		}
		d.Reset()

		noise := subnormaltest.Noise(31 + uint32(mode))
		const totalFrames = 6 * rate
		for frame := 0; frame < totalFrames; frame++ {
			if frame == rate/4 {
				// Glide controls toward zero while audio enters long silence.
				p.Feedback, p.Width, p.Mix, p.PingPong, p.HighpassHz = 0, 0, 0, false, 0
				if err := d.SetParams(p); err != nil {
					t.Fatal(err)
				}
				if err := d.SetStudio(DelayStudioParams{Mode: mode, Mod: 0, Duck: 0, Drive: 0, Width: 0}); err != nil {
					t.Fatal(err)
				}
			}
			var inL, inR float32
			if frame < rate/4 {
				inL = float32(noise() * 0.4)
				inR = float32(noise() * 0.4)
			}
			l, r := d.Process(inL, inR)
			if !finite(float64(l)) || !finite(float64(r)) {
				t.Fatalf("mode=%s frame=%d nonfinite (%g,%g)", mode, frame, l, r)
			}
			if subnormal.Enabled {
				if subnormal.Is(l) || subnormal.Is(r) {
					t.Fatalf("mode=%s frame=%d emitted float32 subnormal (%g,%g)", mode, frame, l, r)
				}
				if d.frames%(64*subnormal.SweepFrames) == 0 {
					if found := subnormaltest.Find(d, 8); len(found) > 0 {
						t.Fatalf("mode=%s frame=%d holds subnormals after sweep: %v", mode, frame, found)
					}
				}
			}
		}
	}
}
