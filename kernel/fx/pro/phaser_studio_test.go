//go:build !tinygo

package pro

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
	"m31labs.dev/cicada/kernel/dsp/subnormal/subnormaltest"
)

// measurePhaserGainDB measures the steady-state fundamental magnitude (in dB)
// of a frozen-LFO phaser (Depth=0) at frequency Hz using a low-level sine probe.
func measurePhaserGainDB(ph *Phaser, rate int, freq float64) float64 {
	ph.Reset()
	const amp = 0.08
	warmup := rate / 10
	n := rate / 10
	var re, im float64
	for i := 0; i < warmup+n; i++ {
		ang := 2 * math.Pi * freq * float64(i) / float64(rate)
		s, c := detmath.Sincos(ang)
		x := float32(amp * s)
		y, _ := ph.Process(x, x)
		if i >= warmup {
			re += float64(y) * c
			im += float64(y) * s
		}
	}
	outAmp := 2 * math.Sqrt(re*re+im*im) / float64(n)
	return 20 * math.Log10(math.Max(1e-12, outAmp/amp))
}

func TestPhaserStudioEnumsAndValidation(t *testing.T) {
	if !PhaserStudioEnabled {
		t.Fatal("PhaserStudioEnabled should be true in native builds")
	}
	wantNames := [PhaserModeCount]string{"legacy", "vintage4", "studio8", "biphase"}
	if PhaserModeNames != wantNames {
		t.Fatalf("PhaserModeNames = %v, want %v", PhaserModeNames, wantNames)
	}
	for m := PhaserMode(0); m < PhaserModeCount; m++ {
		name := m.String()
		got, ok := ParsePhaserMode(name)
		if !ok || got != m {
			t.Fatalf("ParsePhaserMode(%q) = (%v, %v), want (%v, true)", name, got, ok, m)
		}
	}
	if _, ok := ParsePhaserMode("invalid"); ok {
		t.Fatal("ParsePhaserMode accepted invalid name")
	}
	if got := PhaserModeCount.String(); got != "unknown" {
		t.Fatalf("out-of-range mode String() = %q, want unknown", got)
	}

	def := DefaultPhaserStudioParams()
	if !def.IsLegacy() {
		t.Fatalf("DefaultPhaserStudioParams().IsLegacy() = false: %+v", def)
	}
	if err := def.Validate(); err != nil {
		t.Fatalf("DefaultPhaserStudioParams().Validate() = %v", err)
	}

	nonLegacy := []PhaserStudioParams{
		{Mode: PhaserVintage4, Warmth: 0},
		{Mode: PhaserStudio8, Warmth: 0},
		{Mode: PhaserBiPhase, Warmth: 0},
		{Mode: PhaserLegacy, Warmth: 0.5},
		{Mode: PhaserBiPhase, Warmth: 1},
	}
	for _, sp := range nonLegacy {
		if sp.IsLegacy() {
			t.Fatalf("expected non-legacy for %+v", sp)
		}
		if err := sp.Validate(); err != nil {
			t.Fatalf("unexpected validation error for %+v: %v", sp, err)
		}
	}

	bad := []PhaserStudioParams{
		{Mode: PhaserModeCount},
		{Mode: PhaserVintage4, Warmth: -0.01},
		{Mode: PhaserVintage4, Warmth: 1.01},
		{Mode: PhaserStudio8, Warmth: math.NaN()},
		{Mode: PhaserBiPhase, Warmth: math.Inf(1)},
		{Mode: PhaserLegacy, Warmth: math.Inf(-1)},
	}
	p := DefaultPhaserParams()
	p.Enabled = true
	ph, err := NewPhaser(48_000, p)
	if err != nil {
		t.Fatal(err)
	}
	for i, sp := range bad {
		if err := sp.Validate(); err == nil {
			t.Fatalf("case %d: Validate() accepted invalid PhaserStudioParams %+v", i, sp)
		}
		if err := ph.SetStudio(sp); err == nil {
			t.Fatalf("case %d: SetStudio() accepted invalid PhaserStudioParams %+v", i, sp)
		}
	}
	if ph.Studio() != DefaultPhaserStudioParams() {
		t.Fatalf("failed SetStudio mutated Studio() to %+v", ph.Studio())
	}
}

func TestPhaserStudioLegacyBitIdentity(t *testing.T) {
	for _, rate := range []int{44_100, 48_000, 96_000} {
		for _, stages := range []int{4, 6, 8} {
			pp := DefaultPhaserParams()
			pp.Enabled = true
			pp.Stages = stages
			pp.RateHz = 1.2
			pp.Depth = 0.85
			pp.Feedback = 0.65
			pp.Stereo = 0.75
			pp.Mix = 0.7

			a, err := NewPhaser(rate, pp)
			if err != nil {
				t.Fatal(err)
			}
			b, err := NewPhaser(rate, pp)
			if err != nil {
				t.Fatal(err)
			}
			c, err := NewPhaser(rate, pp)
			if err != nil {
				t.Fatal(err)
			}

			if err := b.SetStudio(DefaultPhaserStudioParams()); err != nil {
				t.Fatal(err)
			}

			// Exercise c in studio modes, then revert to legacy and Reset.
			if err := c.SetStudio(PhaserStudioParams{Mode: PhaserBiPhase, Warmth: 0.9}); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 1200; i++ {
				c.Process(0.6, -0.5)
			}
			if err := c.SetStudio(PhaserStudioParams{Mode: PhaserVintage4, Warmth: 0.5}); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 600; i++ {
				c.Process(-0.4, 0.7)
			}
			if err := c.SetStudio(DefaultPhaserStudioParams()); err != nil {
				t.Fatal(err)
			}

			a.Reset()
			b.Reset()
			c.Reset()

			state := uint32(rate) ^ uint32(stages*0x9e3779b9)
			for i := 0; i < 10_000; i++ {
				var inL, inR float32
				if i < 4000 || i >= 5500 {
					inL = digestNoise(&state)
					inR = digestNoise(&state)
				}
				al, ar := a.Process(inL, inR)
				bl, br := b.Process(inL, inR)
				cl, cr := c.Process(inL, inR)
				if math.Float32bits(al) != math.Float32bits(bl) || math.Float32bits(ar) != math.Float32bits(br) {
					t.Fatalf("rate=%d stages=%d frame=%d default-studio mismatch: (%x,%x) vs (%x,%x)",
						rate, stages, i, math.Float32bits(al), math.Float32bits(ar), math.Float32bits(bl), math.Float32bits(br))
				}
				if math.Float32bits(al) != math.Float32bits(cl) || math.Float32bits(ar) != math.Float32bits(cr) {
					t.Fatalf("rate=%d stages=%d frame=%d reverted-studio mismatch: (%x,%x) vs (%x,%x)",
						rate, stages, i, math.Float32bits(al), math.Float32bits(ar), math.Float32bits(cl), math.Float32bits(cr))
				}
			}
		}
	}
}

func TestPhaserStudioStageNotchCounts(t *testing.T) {
	// With Depth=0, Feedback=0, Mix=1, an N-stage all-pass cascade produces
	// exactly N/2 deep spectral notches:
	//   Vintage4 (4 stages)  -> 2 notches
	//   Studio8  (8 stages)  -> 4 notches
	//   BiPhase  (12 stages) -> 6 notches
	cases := []struct {
		mode        PhaserMode
		wantNotches int
	}{
		{PhaserVintage4, 2},
		{PhaserStudio8, 4},
		{PhaserBiPhase, 6},
	}

	const numBins = 160
	const fMin = 80.0
	const fMax = 15_000.0
	logRatio := math.Log(fMax / fMin)

	for _, rate := range []int{44_100, 48_000, 96_000} {
		for _, tc := range cases {
			pp := PhaserParams{
				Enabled:  true,
				RateHz:   0.5,
				Depth:    0, // freeze sweep to inspect exact static notch spectrum
				CenterHz: 1000,
				Feedback: 0,
				Stages:   6, // deliberately different from 4/8/12 to prove mode controls stage topology
				Stereo:   0.5,
				Mix:      1.0,
			}
			ph, err := NewPhaser(rate, pp)
			if err != nil {
				t.Fatal(err)
			}
			if err := ph.SetStudio(PhaserStudioParams{Mode: tc.mode, Warmth: 0}); err != nil {
				t.Fatal(err)
			}

			gains := make([]float64, numBins)
			freqs := make([]float64, numBins)
			for b := range numBins {
				f := fMin * math.Exp(logRatio*float64(b)/float64(numBins-1))
				freqs[b] = f
				gains[b] = measurePhaserGainDB(ph, rate, f)
			}

			var notchFreqs []float64
			for b := 1; b < numBins-1; b++ {
				if gains[b] < gains[b-1] && gains[b] <= gains[b+1] && gains[b] < -10.0 {
					notchFreqs = append(notchFreqs, freqs[b])
				}
			}
			t.Logf("rate=%d mode=%s notches=%d freqs=%.0f", rate, tc.mode, len(notchFreqs), notchFreqs)
			if len(notchFreqs) != tc.wantNotches {
				t.Fatalf("rate=%d mode=%s found %d notches (%v), want %d",
					rate, tc.mode, len(notchFreqs), notchFreqs, tc.wantNotches)
			}
		}
	}
}

func TestPhaserStudioQuadratureStereoAndBiPhaseDualSweep(t *testing.T) {
	const rate = 48_000

	// 1. Studio8 quadrature 90-degree L/R LFO offset (even when Stereo=0 or 0.5).
	for _, stereoParam := range []float64{0.0, 0.5, 1.0} {
		pp := PhaserParams{
			Enabled:  true,
			RateHz:   2.0, // 0.5 s period -> 90 deg = 0.125 s = 6000 frames
			Depth:    0.85,
			CenterHz: 1000,
			Feedback: 0.45,
			Stages:   6,
			Stereo:   stereoParam,
			Mix:      1.0,
		}
		ph, err := NewPhaser(rate, pp)
		if err != nil {
			t.Fatal(err)
		}
		if err := ph.SetStudio(PhaserStudioParams{Mode: PhaserStudio8, Warmth: 0.2}); err != nil {
			t.Fatal(err)
		}

		// Record RMS envelopes in 5 ms windows (240 frames) over 1.5 seconds (3 LFO cycles).
		const win = 240 // 5 ms; 100 windows per LFO cycle; 25 windows = 90 degrees!
		const totalWins = 300
		envL := make([]float64, totalWins)
		envR := make([]float64, totalWins)
		var stereoDiff float64
		w := 2 * math.Pi * 1000.0 / rate
		for wi := range totalWins {
			var eL, eR float64
			for k := range win {
				i := wi*win + k
				x := float32(0.45 * detmath.Sin(w*float64(i)))
				yL, yR := ph.Process(x, x)
				eL += float64(yL) * float64(yL)
				eR += float64(yR) * float64(yR)
				stereoDiff += math.Abs(float64(yL - yR))
			}
			envL[wi] = math.Sqrt(eL / win)
			envR[wi] = math.Sqrt(eR / win)
		}

		// Compute normalized correlation between envL[t] and envR[t - lag] over steady cycle [100..250).
		corrAtLag := func(lag int) float64 {
			const start, count = 100, 150
			var mL, mR float64
			for i := 0; i < count; i++ {
				mL += envL[start+i]
				mR += envR[start+i-lag]
			}
			mL /= count
			mR /= count
			var num, dL, dR float64
			for i := 0; i < count; i++ {
				a := envL[start+i] - mL
				b := envR[start+i-lag] - mR
				num += a * b
				dL += a * a
				dR += b * b
			}
			if dL == 0 || dR == 0 {
				return 0
			}
			return num / math.Sqrt(dL*dR)
		}

		// R leads L by +0.25 cycle (phaseR = phaseL + 0.25), so envR[t] matches envL[t + 25],
		// i.e., envL[t] matches envR[t - 25] -> lag = +25 windows!
		c0 := corrAtLag(0)
		cQuad := corrAtLag(25)
		t.Logf("Studio8 (Stereo=%.1f): stereoDiff=%.1f corr(lag=0)=%.3f corr(lag=90deg)=%.3f",
			stereoParam, stereoDiff, c0, cQuad)

		if stereoDiff < 500 {
			t.Fatalf("Studio8 Stereo=%.1f weak stereo modulation: %.1f", stereoParam, stereoDiff)
		}
		if cQuad < 0.90 || cQuad <= math.Abs(c0)+0.35 {
			t.Fatalf("Studio8 Stereo=%.1f L/R envelopes not in 90-degree quadrature: corr(0)=%.3f corr(90deg)=%.3f",
				stereoParam, c0, cQuad)
		}
	}

	// 2. BiPhase dual-sweep evolution: because bank B sweeps at golden ratio
	// 0.618 * RateHz, cycle 2 of LFO A differs significantly from cycle 1,
	// whereas single-LFO Studio8 repeats cycle 1 closely.
	measureCycleDiff := func(mode PhaserMode) (cycleDiff, stereoDiff float64) {
		pp := PhaserParams{
			Enabled:  true,
			RateHz:   2.0, // 24000 frames per cycle of LFO A
			Depth:    0.8,
			CenterHz: 1000,
			Feedback: 0.5,
			Stages:   6,
			Stereo:   0.5,
			Mix:      1.0,
		}
		ph, err := NewPhaser(rate, pp)
		if err != nil {
			t.Fatal(err)
		}
		if err := ph.SetStudio(PhaserStudioParams{Mode: mode, Warmth: 0.3}); err != nil {
			t.Fatal(err)
		}
		const cycle = rate / 2 // 0.5 s = 24000 frames
		w := 2 * math.Pi * 1000.0 / rate
		// Warmup 1 cycle.
		for i := 0; i < cycle; i++ {
			x := float32(0.4 * detmath.Sin(w*float64(i)))
			ph.Process(x, x)
		}
		cyc1 := make([]float64, cycle)
		for i := 0; i < cycle; i++ {
			x := float32(0.4 * detmath.Sin(w*float64(i)))
			yL, yR := ph.Process(x, x)
			cyc1[i] = float64(yL)
			stereoDiff += math.Abs(float64(yL - yR))
		}
		var diffSum, energySum float64
		for i := 0; i < cycle; i++ {
			x := float32(0.4 * detmath.Sin(w*float64(i)))
			yL, _ := ph.Process(x, x)
			d := float64(yL) - cyc1[i]
			diffSum += d * d
			energySum += cyc1[i] * cyc1[i]
		}
		return math.Sqrt(diffSum / math.Max(1e-12, energySum)), stereoDiff
	}

	s8Diff, _ := measureCycleDiff(PhaserStudio8)
	bpDiff, bpStereo := measureCycleDiff(PhaserBiPhase)
	t.Logf("Cycle-to-cycle evolution: Studio8=%.4f | BiPhase=%.4f (stereoDiff=%.1f)", s8Diff, bpDiff, bpStereo)
	if s8Diff > 0.05 {
		t.Fatalf("single-LFO Studio8 unexpectedly failed to repeat after 1 LFO cycle: diff=%.4f", s8Diff)
	}
	if bpDiff < 0.25 {
		t.Fatalf("BiPhase dual-sweep did not evolve across LFO A cycles: diff=%.4f", bpDiff)
	}
	if bpStereo < 500 {
		t.Fatalf("BiPhase stereo modulation too weak: %.1f", bpStereo)
	}
}

func TestPhaserStudioWarmthHarmonicsAndHFPolish(t *testing.T) {
	const rate = 48_000

	// 1. Warmth adds warm 2nd-harmonic optical/JFET feedback saturation with tiny DC.
	measureHarmonics := func(sp PhaserStudioParams) (h1, h2, dc float64) {
		pp := PhaserParams{
			Enabled:  true,
			RateHz:   0.4,
			Depth:    0,
			CenterHz: 1000,
			Feedback: 0.65,
			Stages:   6,
			Stereo:   0.5,
			Mix:      1.0,
		}
		ph, err := NewPhaser(rate, pp)
		if err != nil {
			t.Fatal(err)
		}
		if err := ph.SetStudio(sp); err != nil {
			t.Fatal(err)
		}
		const freq = 480.0
		const warmup = 24_000
		const n = 24_000
		var re1, im1, re2, im2, sum float64
		for i := 0; i < warmup+n; i++ {
			in := float32(0.55 * detmath.Sin(2*math.Pi*freq*float64(i)/rate))
			out, _ := ph.Process(in, in)
			if i >= warmup {
				v := float64(out)
				sum += v
				k := float64(i - warmup)
				s1, c1 := detmath.Sincos(2 * math.Pi * freq * k / rate)
				s2, c2 := detmath.Sincos(2 * math.Pi * 2 * freq * k / rate)
				re1 += v * c1
				im1 += v * s1
				re2 += v * c2
				im2 += v * s2
			}
		}
		h1 = 2 * math.Sqrt(re1*re1+im1*im1) / n
		h2 = 2 * math.Sqrt(re2*re2+im2*im2) / n
		dc = math.Abs(sum / n)
		return
	}

	leg1, leg2, _ := measureHarmonics(DefaultPhaserStudioParams())
	v01, v02, v0DC := measureHarmonics(PhaserStudioParams{Mode: PhaserVintage4, Warmth: 0})
	v11, v12, v1DC := measureHarmonics(PhaserStudioParams{Mode: PhaserVintage4, Warmth: 1})

	legH2DB := 20 * math.Log10(math.Max(1e-12, leg2)/leg1)
	v0H2DB := 20 * math.Log10(math.Max(1e-12, v02)/v01)
	v1H2DB := 20 * math.Log10(math.Max(1e-12, v12)/v11)
	t.Logf("480Hz warmth harmonics: Legacy H2=%.1fdBc | Vintage4(W=0) H2=%+.1fdBc DC=%.2e | Vintage4(W=1) H2=%+.1fdBc DC=%.2e",
		legH2DB, v0H2DB, v0DC, v1H2DB, v1DC)

	if legH2DB > -75 {
		t.Fatalf("Legacy phaser unexpectedly generated harmonics: %.1f dBc", legH2DB)
	}
	if v0H2DB < -45 || v0H2DB > -16 {
		t.Fatalf("Vintage4(Warmth=0) optical saturation out of musical window: %+.1f dBc", v0H2DB)
	}
	if v1H2DB <= v0H2DB+3.0 {
		t.Fatalf("Warmth=1.0 did not increase harmonic warmth over Warmth=0: W0=%+.1f W1=%+.1f dBc", v0H2DB, v1H2DB)
	}
	if v0DC > 5e-4 || v1DC > 5e-4 {
		t.Fatalf("Phaser DC blocker leaked excessive DC: W0=%.2e W1=%.2e", v0DC, v1DC)
	}

	// 2. Gentle analog HF polish at 14 kHz when Warmth=1 vs Warmth=0.
	pp := PhaserParams{
		Enabled:  true,
		RateHz:   0.4,
		Depth:    0,
		CenterHz: 800,
		Feedback: 0,
		Stages:   8,
		Stereo:   0.5,
		Mix:      1.0,
	}
	phClean, _ := NewPhaser(rate, pp)
	_ = phClean.SetStudio(PhaserStudioParams{Mode: PhaserStudio8, Warmth: 0})
	phWarm, _ := NewPhaser(rate, pp)
	_ = phWarm.SetStudio(PhaserStudioParams{Mode: PhaserStudio8, Warmth: 1})

	g14Clean := measurePhaserGainDB(phClean, rate, 14_000)
	g14Warm := measurePhaserGainDB(phWarm, rate, 14_000)
	t.Logf("14kHz analog HF polish: Studio8(W=0)=%+.2fdB Studio8(W=1)=%+.2fdB (delta=%+.2fdB)",
		g14Clean, g14Warm, g14Warm-g14Clean)
	if g14Warm >= g14Clean-0.8 || g14Warm < g14Clean-6.0 {
		t.Fatalf("Warmth=1 analog HF polish at 14 kHz outside gentle range [-6, -0.8] dB: delta=%+.2f dB", g14Warm-g14Clean)
	}

	// 3. Alias-clean upper-register check on 15 kHz tone at 48 kHz (Warmth=1, Feedback=0.65).
	ppAlias := PhaserParams{
		Enabled:  true,
		RateHz:   0.4,
		Depth:    0,
		CenterHz: 1000,
		Feedback: 0.65,
		Stages:   6,
		Stereo:   0.5,
		Mix:      1.0,
	}
	phAlias, err := NewPhaser(rate, ppAlias)
	if err != nil {
		t.Fatal(err)
	}
	if err := phAlias.SetStudio(PhaserStudioParams{Mode: PhaserVintage4, Warmth: 1.0}); err != nil {
		t.Fatal(err)
	}
	const hiFreq = 15_000.0
	const alias2 = 18_000.0
	const alias3 = 3_000.0
	const warmup = 16_000
	const n = 16_000
	var reF, imF, reA2, imA2, reA3, imA3 float64
	for i := 0; i < warmup+n; i++ {
		in := float32(0.45 * detmath.Sin(2*math.Pi*hiFreq*float64(i)/rate))
		out, _ := phAlias.Process(in, in)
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
	t.Logf("15kHz upper-register aliasing (Vintage4 Warmth=1 FB=0.65): alias2(18kHz)=%+.1fdBc alias3(3kHz)=%+.1fdBc", a2DB, a3DB)
	if a2DB > -48 || a3DB > -55 {
		t.Fatalf("Vintage4 upper-register aliasing too high: alias2=%+.1fdBc alias3=%+.1fdBc", a2DB, a3DB)
	}

	// 4. Vintage4 mono symmetry when Stereo=0: identical mono input -> bit-identical L/R output.
	ppMono := PhaserParams{
		Enabled:  true,
		RateHz:   1.5,
		Depth:    0.8,
		CenterHz: 1000,
		Feedback: 0.6,
		Stages:   4,
		Stereo:   0,
		Mix:      0.8,
	}
	phMono, _ := NewPhaser(rate, ppMono)
	_ = phMono.SetStudio(PhaserStudioParams{Mode: PhaserVintage4, Warmth: 0.7})
	for i := 0; i < 1024; i++ {
		x := float32(0.45 * detmath.Sin(2*math.Pi*440*float64(i)/rate))
		yL, yR := phMono.Process(x, x)
		if math.Float32bits(yL) != math.Float32bits(yR) {
			t.Fatalf("Vintage4 Stereo=0 broke mono identity at frame %d: %x vs %x",
				i, math.Float32bits(yL), math.Float32bits(yR))
		}
	}
}

func TestPhaserStudioBoundedFeedbackStability(t *testing.T) {
	modes := []PhaserMode{PhaserLegacy, PhaserVintage4, PhaserStudio8, PhaserBiPhase}
	for _, rate := range []int{44_100, 48_000, 96_000} {
		for _, mode := range modes {
			for _, fb := range []float64{-0.9, 0.9} {
				for _, warmth := range []float64{0.0, 1.0} {
					if mode == PhaserLegacy && warmth == 0 {
						continue
					}
					pp := PhaserParams{
						Enabled:  true,
						RateHz:   4.5,
						Depth:    1.0,
						CenterHz: 900,
						Feedback: fb,
						Stages:   8,
						Stereo:   1.0,
						Mix:      1.0,
					}
					ph, err := NewPhaser(rate, pp)
					if err != nil {
						t.Fatal(err)
					}
					if err := ph.SetStudio(PhaserStudioParams{Mode: mode, Warmth: warmth}); err != nil {
						t.Fatal(err)
					}
					st := uint32(rate) ^ 0xabcdef01
					maxOut := 0.0
					for i := 0; i < 4096; i++ {
						var inL, inR float32
						if i < 2048 {
							inL = digestNoise(&st) * 2.0
							inR = digestNoise(&st) * 2.0
							if i == 100 || i == 500 {
								inL, inR = 2.5, -2.5
							}
						}
						l, r := ph.Process(inL, inR)
						if !finite(float64(l)) || !finite(float64(r)) {
							t.Fatalf("rate=%d mode=%s fb=%.1f w=%.1f frame=%d nonfinite (%g,%g)",
								rate, mode, fb, warmth, i, l, r)
						}
						peak := math.Max(math.Abs(float64(l)), math.Abs(float64(r)))
						if peak > maxOut {
							maxOut = peak
						}
						if peak > 8.0 {
							t.Fatalf("rate=%d mode=%s fb=%.1f w=%.1f frame=%d feedback runaway peak=%g",
								rate, mode, fb, warmth, i, peak)
						}
					}
					if ph.Fault() {
						t.Fatalf("rate=%d mode=%s fb=%.1f w=%.1f faulted", rate, mode, fb, warmth)
					}
					// Verify tail decays cleanly after input stops.
					var tailPeak float64
					for i := 0; i < 4096; i++ {
						l, r := ph.Process(0, 0)
						if i > 3500 {
							tailPeak = math.Max(tailPeak, math.Max(math.Abs(float64(l)), math.Abs(float64(r))))
						}
					}
					if tailPeak > 0.5 {
						t.Fatalf("rate=%d mode=%s fb=%.1f w=%.1f feedback stuck oscillating: tailPeak=%g",
							rate, mode, fb, warmth, tailPeak)
					}
				}
			}
		}
	}
}

func TestPhaserStudioDeterminismResetAllocsLiveAutomationAndSubnormals(t *testing.T) {
	configs := []PhaserStudioParams{
		{Mode: PhaserLegacy, Warmth: 0.6},
		{Mode: PhaserVintage4, Warmth: 0.5},
		{Mode: PhaserStudio8, Warmth: 0.7},
		{Mode: PhaserBiPhase, Warmth: 0.8},
	}

	// 1. Determinism & Reset() bit-identity across sample rates.
	for _, rate := range []int{44_100, 48_000, 96_000} {
		pp := DefaultPhaserParams()
		pp.Enabled = true
		pp.RateHz = 1.1
		pp.Depth = 0.85
		pp.Feedback = 0.55
		pp.Mix = 0.8

		for _, sp := range configs {
			render := func(ph *Phaser) [2][2048]float32 {
				var out [2][2048]float32
				for i := range 2048 {
					var inL, inR float32
					if i < 1024 {
						inL = float32(0.5 * detmath.Sin(2*math.Pi*330*float64(i)/float64(rate)))
						inR = float32(0.45 * detmath.Sin(2*math.Pi*880*float64(i)/float64(rate)))
					}
					l, r := ph.Process(inL, inR)
					if !finite(float64(l)) || !finite(float64(r)) {
						t.Fatalf("rate=%d mode=%s frame=%d nonfinite", rate, sp.Mode, i)
					}
					if subnormal.Enabled && (subnormal.Is(l) || subnormal.Is(r)) {
						t.Fatalf("rate=%d mode=%s frame=%d subnormal (%g,%g)", rate, sp.Mode, i, l, r)
					}
					out[0][i], out[1][i] = l, r
				}
				return out
			}

			ph, err := NewPhaser(rate, pp)
			if err != nil {
				t.Fatal(err)
			}
			if err := ph.SetStudio(sp); err != nil {
				t.Fatal(err)
			}
			if ph.LatencyFrames() != 0 {
				t.Fatalf("rate=%d mode=%s latency=%d, want 0", rate, sp.Mode, ph.LatencyFrames())
			}
			out1 := render(ph)
			ph.Reset()
			out2 := render(ph)
			for i := range 2048 {
				if math.Float32bits(out1[0][i]) != math.Float32bits(out2[0][i]) ||
					math.Float32bits(out1[1][i]) != math.Float32bits(out2[1][i]) {
					t.Fatalf("rate=%d mode=%s frame=%d Reset() nondeterministic", rate, sp.Mode, i)
				}
			}
		}
	}

	// 2. Disabled and Mix=0 bypass in studio mode.
	bypassP := DefaultPhaserParams()
	bypassP.Enabled = false
	phOff, _ := NewPhaser(48_000, bypassP)
	_ = phOff.SetStudio(PhaserStudioParams{Mode: PhaserBiPhase, Warmth: 0.8})
	for i := range 64 {
		inL, inR := float32(0.3*detmath.Sin(float64(i)*0.2)), float32(-0.2*detmath.Cos(float64(i)*0.3))
		oL, oR := phOff.Process(inL, inR)
		if oL != inL || oR != inR {
			t.Fatalf("disabled studio phaser altered sample %d", i)
		}
	}
	bypassP.Enabled = true
	bypassP.Mix = 0
	phDry, _ := NewPhaser(48_000, bypassP)
	_ = phDry.SetStudio(PhaserStudioParams{Mode: PhaserBiPhase, Warmth: 0.8})
	for i := range 64 {
		inL, inR := float32(0.3*detmath.Sin(float64(i)*0.2)), float32(-0.2*detmath.Cos(float64(i)*0.3))
		oL, oR := phDry.Process(inL, inR)
		if oL != inL || oR != inR {
			t.Fatalf("mix=0 studio phaser altered sample %d", i)
		}
	}

	// 3. Zero allocations on audio and live-control paths.
	pp := DefaultPhaserParams()
	pp.Enabled = true
	ph, _ := NewPhaser(48_000, pp)
	sp := PhaserStudioParams{Mode: PhaserBiPhase, Warmth: 0.7}
	_ = ph.SetStudio(sp)
	ph.Reset()
	if allocs := testing.AllocsPerRun(1_000, func() { ph.Process(0.35, -0.25) }); allocs != 0 {
		t.Fatalf("studio Process allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { _ = ph.SetStudio(sp) }); allocs != 0 {
		t.Fatalf("SetStudio allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { ph.Reset() }); allocs != 0 {
		t.Fatalf("Reset allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { _ = ph.Silent() }); allocs != 0 {
		t.Fatalf("Silent allocated %g", allocs)
	}

	// 4. Click-free live automation across modes & warmth.
	const rate = 48_000
	liveP := DefaultPhaserParams()
	liveP.Enabled = true
	liveP.Feedback = 0.5
	liveP.Mix = 0.8
	live, err := NewPhaser(rate, liveP)
	if err != nil {
		t.Fatal(err)
	}
	seq := []PhaserStudioParams{
		{Mode: PhaserLegacy, Warmth: 0.05},
		{Mode: PhaserVintage4, Warmth: 0.8},
		{Mode: PhaserStudio8, Warmth: 0.2},
		{Mode: PhaserBiPhase, Warmth: 1.0},
		{Mode: PhaserVintage4, Warmth: 0.0},
		{Mode: PhaserStudio8, Warmth: 0.5},
	}
	var prevL, prevR, maxStep float64
	frame := 0
	for stage, cfg := range seq {
		if err := live.SetStudio(cfg); err != nil {
			t.Fatal(err)
		}
		if live.Studio() != cfg {
			t.Fatalf("stage %d: Studio()=%+v, want %+v", stage, live.Studio(), cfg)
		}
		for i := 0; i < 1200; i++ {
			in := float32(0.35 * detmath.Sin(2*math.Pi*440*float64(frame)/rate))
			l, r := live.Process(in, -in)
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
	t.Logf("live phaser automation max sample-to-sample step = %.5f", maxStep)
	if maxStep > 0.12 {
		t.Fatalf("live studio phaser mode transitions clicked: maxStep=%.5f", maxStep)
	}

	// 5. Non-finite input sets Fault() and Reset() clears it.
	live.Reset()
	fl, fr := live.Process(float32(math.NaN()), 0)
	if !live.Fault() || fl != 0 || fr != 0 {
		t.Fatalf("non-finite input did not fault cleanly: fault=%v out=(%g,%g)", live.Fault(), fl, fr)
	}
	live.Reset()
	if live.Fault() || !live.Silent() {
		t.Fatalf("Reset did not clear fault/state: fault=%v silent=%v", live.Fault(), live.Silent())
	}

	// 6. 10-second silent tail + parameter ramp-to-zero: zero float32 & float64 subnormals.
	for _, mode := range []PhaserMode{PhaserLegacy, PhaserVintage4, PhaserStudio8, PhaserBiPhase} {
		subP := DefaultPhaserParams()
		subP.Enabled = true
		subP.Feedback = 0.65
		subP.Mix = 0.9
		subPh, err := NewPhaser(rate, subP)
		if err != nil {
			t.Fatal(err)
		}
		if err := subPh.SetStudio(PhaserStudioParams{Mode: mode, Warmth: 1.0}); err != nil {
			t.Fatal(err)
		}
		subPh.Reset()
		if !subPh.Silent() {
			t.Fatalf("mode=%s fresh Reset() phaser did not report Silent()", mode)
		}

		const burstFrames = rate / 4
		const tailFrames = 10 * rate
		for f := 0; f < burstFrames+tailFrames; f++ {
			if f == burstFrames {
				// Switch to Vintage4 (gliding w8/w12/biPhaseMix/warmth toward 0/lower values)
				// or Legacy with tiny warmth so all unused stage weights glide to 0.
				next := PhaserStudioParams{Mode: PhaserVintage4, Warmth: 0}
				if mode == PhaserVintage4 {
					next = PhaserStudioParams{Mode: PhaserLegacy, Warmth: 0.02}
				}
				if err := subPh.SetStudio(next); err != nil {
					t.Fatal(err)
				}
			}
			var x float32
			if f < burstFrames {
				x = float32(0.55 * detmath.Sin(2*math.Pi*220*float64(f)/rate))
			}
			l, r := subPh.Process(x, -x)
			if !finite(float64(l)) || !finite(float64(r)) {
				t.Fatalf("mode=%s frame=%d nonfinite (%g,%g)", mode, f, l, r)
			}
			if subnormal.Enabled {
				if subnormal.Is(l) || subnormal.Is(r) {
					t.Fatalf("mode=%s frame=%d emitted subnormal float32 (%g,%g)", mode, f, l, r)
				}
				if subPh.studio.frames%(64*subnormal.SweepFrames) == 0 {
					if found := subnormaltest.Find(subPh, 8); len(found) > 0 {
						t.Fatalf("mode=%s frame=%d subnormal state leaked: %v", mode, f, found)
					}
				}
			}
		}
		if subnormal.Enabled {
			if found := subnormaltest.Find(subPh, 8); len(found) > 0 {
				t.Fatalf("mode=%s end-of-tail subnormal state leaked: %v", mode, found)
			}
			if !subPh.Silent() {
				t.Fatalf("mode=%s did not reach Silent() after 10 s silent tail", mode)
			}
		}
	}
}
