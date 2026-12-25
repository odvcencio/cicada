//go:build !tinygo

package chorus

import (
	"math"
	"testing"
	"unsafe"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
	"m31labs.dev/cicada/kernel/dsp/subnormal/subnormaltest"
)

func TestChorusStudioEnumsAndValidation(t *testing.T) {
	if !StudioEnabled {
		t.Fatal("StudioEnabled should be true in native builds")
	}
	for m := StudioMode(0); m < ModeCount; m++ {
		name := m.String()
		got, ok := ParseStudioMode(name)
		if !ok || got != m {
			t.Fatalf("ParseStudioMode(%q) = (%v, %v), want (%v, true)", name, got, ok, m)
		}
	}
	if _, ok := ParseStudioMode("invalid"); ok {
		t.Fatal("ParseStudioMode accepted invalid name")
	}
	if got := ModeCount.String(); got != "unknown" {
		t.Fatalf("out-of-range mode String() = %q, want unknown", got)
	}

	def := DefaultStudioParams()
	if !def.IsLegacy() {
		t.Fatalf("DefaultStudioParams().IsLegacy() = false: %+v", def)
	}
	if err := def.Validate(); err != nil {
		t.Fatalf("DefaultStudioParams().Validate() = %v", err)
	}

	nonLegacy := []StudioParams{
		{Mode: ModeJuno},
		{Mode: ModeDimension},
		{Mode: ModeEnsemble},
		{Mode: ModeFlanger},
		{Mode: ModeLegacy, Warmth: 0.4},
		{Mode: ModeLegacy, Feedback: 0.35},
		{Mode: ModeFlanger, Warmth: 1.0, Feedback: 0.85},
	}
	for _, s := range nonLegacy {
		if s.IsLegacy() {
			t.Fatalf("expected non-legacy for %+v", s)
		}
		if err := s.Validate(); err != nil {
			t.Fatalf("unexpected validation error for %+v: %v", s, err)
		}
	}

	bad := []StudioParams{
		{Mode: ModeCount},
		{Mode: ModeJuno, Warmth: -0.01},
		{Mode: ModeJuno, Warmth: 1.01},
		{Mode: ModeFlanger, Feedback: -0.01},
		{Mode: ModeFlanger, Feedback: 0.86},
		{Mode: ModeFlanger, Warmth: math.NaN()},
		{Mode: ModeFlanger, Feedback: math.Inf(1)},
	}
	p, err := New(48_000, DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	for i, sp := range bad {
		if err := p.SetStudio(sp); err == nil {
			t.Fatalf("case %d accepted invalid StudioParams %+v", i, sp)
		}
	}
}

func TestChorusStudioLegacyBitIdentity(t *testing.T) {
	for _, rate := range []int{44_100, 48_000, 96_000} {
		for voices := 1; voices <= 3; voices++ {
			params := Params{Voices: voices, Rate: 1.3, Depth: 4.5, Spread: 0.75, Mix: 0.6}
			a, err := New(rate, params)
			if err != nil {
				t.Fatal(err)
			}
			b, err := New(rate, params)
			if err != nil {
				t.Fatal(err)
			}
			c, err := New(rate, params)
			if err != nil {
				t.Fatal(err)
			}

			if err := b.SetStudio(DefaultStudioParams()); err != nil {
				t.Fatal(err)
			}
			if err := c.SetStudio(StudioParams{Mode: ModeFlanger, Warmth: 0.7, Feedback: 0.75}); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 512; i++ {
				c.Process(0.45, -0.35)
			}
			if err := c.SetStudio(DefaultStudioParams()); err != nil {
				t.Fatal(err)
			}

			a.Reset()
			b.Reset()
			c.Reset()

			for i := 0; i < 6_000; i++ {
				if i == 3_000 {
					next := params
					next.Rate = 0.45
					next.Depth = 2.0
					next.Spread = 0.4
					next.Mix = 0.8
					_ = a.SetParams(next)
					_ = b.SetParams(next)
					_ = c.SetParams(next)
				}
				inL := float32(0.45 * detmath.Sin(2*math.Pi*260*float64(i)/float64(rate)))
				inR := float32(0.35 * detmath.Sin(2*math.Pi*390*float64(i)/float64(rate)))
				if i >= 2000 && i < 2400 {
					inL, inR = 0, 0
				}
				al, ar := a.Process(inL, inR)
				bl, br := b.Process(inL, inR)
				cl, cr := c.Process(inL, inR)
				if math.Float32bits(al) != math.Float32bits(bl) || math.Float32bits(ar) != math.Float32bits(br) {
					t.Fatalf("rate=%d voices=%d frame=%d default-studio mismatch: (%x,%x) vs (%x,%x)",
						rate, voices, i, math.Float32bits(al), math.Float32bits(ar), math.Float32bits(bl), math.Float32bits(br))
				}
				if math.Float32bits(al) != math.Float32bits(cl) || math.Float32bits(ar) != math.Float32bits(cr) {
					t.Fatalf("rate=%d voices=%d frame=%d reverted-studio mismatch: (%x,%x) vs (%x,%x)",
						rate, voices, i, math.Float32bits(al), math.Float32bits(ar), math.Float32bits(cl), math.Float32bits(cr))
				}
			}
		}
	}
}

func TestChorusStudioModesFiniteAllocFreeResetAndDeterminism(t *testing.T) {
	configs := []StudioParams{
		{Mode: ModeJuno, Warmth: 0.3, Feedback: 0.1},
		{Mode: ModeDimension, Warmth: 0.2, Feedback: 0.0},
		{Mode: ModeEnsemble, Warmth: 0.4, Feedback: 0.15},
		{Mode: ModeFlanger, Warmth: 0.2, Feedback: 0.65},
		{Mode: ModeLegacy, Warmth: 0.5, Feedback: 0.3},
	}
	for _, rate := range []int{44_100, 48_000, 96_000} {
		for _, sp := range configs {
			render := func(p *Processor) [2][2048]float32 {
				var out [2][2048]float32
				for i := range 2048 {
					var inL, inR float32
					if i < 1200 {
						inL = float32(0.45 * detmath.Sin(2*math.Pi*330*float64(i)/float64(rate)))
						inR = float32(0.40 * detmath.Sin(2*math.Pi*440*float64(i)/float64(rate)))
					}
					l, r := p.Process(inL, inR)
					if !finite32(l) || !finite32(r) {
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
				if p.Fault() {
					t.Fatalf("rate=%d mode=%s faulted", rate, sp.Mode)
				}
				return out
			}

			params := Params{Voices: 3, Rate: 0.8, Depth: 3.5, Spread: 0.9, Mix: 0.65}
			p1, _ := New(rate, DefaultParams())
			p2, _ := New(rate, DefaultParams())
			if unsafe.Sizeof(*p1) > 1024 {
				t.Fatalf("Processor struct grew past 1024-byte bound: %d bytes", unsafe.Sizeof(*p1))
			}

			_ = p1.SetParams(params)
			_ = p1.SetStudio(sp)
			// Reverse setup order on p2.
			_ = p2.SetStudio(sp)
			_ = p2.SetParams(params)
			p1.Reset()
			p2.Reset()

			out1 := render(p1)
			out2 := render(p2)
			for i := range 2048 {
				if math.Float32bits(out1[0][i]) != math.Float32bits(out2[0][i]) ||
					math.Float32bits(out1[1][i]) != math.Float32bits(out2[1][i]) {
					t.Fatalf("rate=%d mode=%s frame=%d nondeterministic across instances", rate, sp.Mode, i)
				}
			}

			p1.Reset()
			out3 := render(p1)
			for i := range 2048 {
				if math.Float32bits(out1[0][i]) != math.Float32bits(out3[0][i]) ||
					math.Float32bits(out1[1][i]) != math.Float32bits(out3[1][i]) {
					t.Fatalf("rate=%d mode=%s frame=%d Reset() nondeterministic", rate, sp.Mode, i)
				}
			}
		}
	}

	// Dry Mix=0 preserves bit-exact input while keeping delay history warm.
	p, _ := New(48_000, Params{Voices: 3, Rate: 0.6, Depth: 3, Spread: 1, Mix: 0})
	_ = p.SetStudio(StudioParams{Mode: ModeJuno, Warmth: 0.3})
	p.Reset()
	for i := 0; i < 600; i++ {
		in := float32(0.35 * detmath.Sin(2*math.Pi*400*float64(i)/48_000))
		l, r := p.Process(in, -in)
		if l != in || r != -in {
			t.Fatalf("studio dry bypass altered signal at %d: (%g,%g) vs (%g,%g)", i, l, r, in, -in)
		}
	}
	_ = p.SetParamsImmediate(Params{Voices: 3, Rate: 0.6, Depth: 3, Spread: 1, Mix: 1})
	var tailEnergy float64
	for i := 0; i < 400; i++ {
		l, r := p.Process(0, 0)
		tailEnergy += float64(l)*float64(l) + float64(r)*float64(r)
	}
	if tailEnergy < 0.1 {
		t.Fatalf("studio dry bypass did not preserve delay history: tailEnergy=%g", tailEnergy)
	}

	// Zero heap allocations on all hot audio & control paths.
	sp := StudioParams{Mode: ModeEnsemble, Warmth: 0.4, Feedback: 0.35}
	params := Params{Voices: 3, Rate: 0.7, Depth: 3, Spread: 1, Mix: 0.6}
	_ = p.SetParams(params)
	_ = p.SetStudio(sp)
	p.Reset()
	if allocs := testing.AllocsPerRun(1_000, func() { p.Process(0.3, -0.25) }); allocs != 0 {
		t.Fatalf("studio chorus Process allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { _ = p.SetStudio(sp) }); allocs != 0 {
		t.Fatalf("chorus SetStudio allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { _ = p.SetParams(params) }); allocs != 0 {
		t.Fatalf("chorus SetParams in studio mode allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { _ = p.SetParamsImmediate(params) }); allocs != 0 {
		t.Fatalf("chorus SetParamsImmediate in studio mode allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { p.Reset() }); allocs != 0 {
		t.Fatalf("chorus Reset in studio mode allocated %g", allocs)
	}
}

func TestChorusStudioDistinctStereoPitchAndCombResponses(t *testing.T) {
	const rate = 48_000

	// 1. Pairwise distinct outputs across Juno, Dimension, Ensemble, Flanger.
	modes := []StudioMode{ModeJuno, ModeDimension, ModeEnsemble, ModeFlanger}
	renders := make([][2][]float32, len(modes))
	const nCmp = 16_000
	for idx, mode := range modes {
		p, _ := New(rate, Params{Voices: 3, Rate: 0.7, Depth: 3.5, Spread: 1, Mix: 0.5})
		_ = p.SetStudio(StudioParams{Mode: mode, Warmth: 0.2, Feedback: 0.35})
		p.Reset()
		renders[idx][0] = make([]float32, nCmp)
		renders[idx][1] = make([]float32, nCmp)
		for i := 0; i < nCmp; i++ {
			in := float32(0.35*detmath.Sin(2*math.Pi*440*float64(i)/rate) + 0.2*detmath.Sin(2*math.Pi*1320*float64(i)/rate))
			renders[idx][0][i], renders[idx][1][i] = p.Process(in, in)
		}
	}
	for i := range modes {
		for j := i + 1; j < len(modes); j++ {
			var diff float64
			for k := 2000; k < nCmp; k++ {
				dl := float64(renders[i][0][k] - renders[j][0][k])
				dr := float64(renders[i][1][k] - renders[j][1][k])
				diff += dl*dl + dr*dr
			}
			rmsDiff := math.Sqrt(diff / (2 * (nCmp - 2000)))
			if rmsDiff < 0.03 {
				t.Fatalf("modes %s and %s too similar: rmsDiff=%.5f", modes[i], modes[j], rmsDiff)
			}
		}
	}

	// 2. Dimension-D: rich stereo halo + clean mono collapse + much lower pitch
	// sideband wobble than Ensemble on a mono 440 Hz tone.
	measureModulation := func(mode StudioMode) (sideRatio, monoPreserve, fastSideband float64) {
		p, _ := New(rate, Params{Voices: 3, Rate: 0.6, Depth: 3.5, Spread: 1, Mix: 0.5})
		_ = p.SetStudio(StudioParams{Mode: mode, Warmth: 0.1, Feedback: 0})
		p.Reset()
		const warmup = 8_000
		const n = 48_000 // 1 s -> exact 1 Hz DFT bins!
		const f0 = 440.0
		var midPow, sidePow, dryPow float64
		var reF0, imF0, reSideP, imSideP, reSideM, imSideM float64
		for i := 0; i < warmup+n; i++ {
			in := float32(0.4 * detmath.Sin(2*math.Pi*f0*float64(i)/rate))
			l, r := p.Process(in, in)
			if i >= warmup {
				fl, fr := float64(l), float64(r)
				m := 0.5 * (fl + fr)
				s := 0.5 * (fl - fr)
				midPow += m * m
				sidePow += s * s
				dryPow += float64(in) * float64(in)

				k := float64(i - warmup)
				s0, c0 := detmath.Sincos(2 * math.Pi * f0 * k / rate)
				sp, cp := detmath.Sincos(2 * math.Pi * (f0 + 6.0) * k / rate)
				sm, cm := detmath.Sincos(2 * math.Pi * (f0 - 6.0) * k / rate)
				reF0 += fl * c0
				imF0 += fl * s0
				reSideP += fl * cp
				imSideP += fl * sp
				reSideM += fl * cm
				imSideM += fl * sm
			}
		}
		sideRatio = math.Sqrt(sidePow / (midPow + 1e-18))
		monoPreserve = math.Sqrt(midPow / (dryPow + 1e-18))
		carrier := math.Hypot(reF0, imF0)
		sideband := 0.5 * (math.Hypot(reSideP, imSideP) + math.Hypot(reSideM, imSideM))
		fastSideband = sideband / (carrier + 1e-18)
		return
	}

	junoSide, junoMono, junoSB := measureModulation(ModeJuno)
	dimSide, dimMono, dimSB := measureModulation(ModeDimension)
	ensSide, ensMono, ensSB := measureModulation(ModeEnsemble)
	t.Logf("Juno:      side/mid=%.3f mono=%.3f 6HzSB=%.4f", junoSide, junoMono, junoSB)
	t.Logf("Dimension: side/mid=%.3f mono=%.3f 6HzSB=%.4f", dimSide, dimMono, dimSB)
	t.Logf("Ensemble:  side/mid=%.3f mono=%.3f 6HzSB=%.4f", ensSide, ensMono, ensSB)

	if junoSide < 0.20 {
		t.Fatalf("ModeJuno lacks wide stereo spread: side/mid=%.3f", junoSide)
	}
	if dimSide < 0.25 {
		t.Fatalf("ModeDimension lacks stereo halo: side/mid=%.3f", dimSide)
	}
	if dimMono < 0.85 {
		t.Fatalf("ModeDimension mono collapse degraded too much: mono=%.3f (want >= 0.85)", dimMono)
	}
	if ensSB < 0.04 || ensSB <= dimSB*4.0 || ensSB <= junoSB*3.0 {
		t.Fatalf("ModeEnsemble lacks 6 Hz Solina shimmer sidebands: ens=%.4f dim=%.4f juno=%.4f", ensSB, dimSB, junoSB)
	}

	// 3. ModeFlanger comb response:
	// (a) At Mix=0.5, Depth=0 (stationary 0.4 ms delay), dry+wet creates deep
	//     FIR comb notches around 1250 Hz and peaks around 2500 Hz.
	// (b) At Mix=1.0, Feedback=0.75 builds strong IIR comb resonance peaks vs
	//     troughs (compared to flat wet response at Feedback=0).
	measureFlangerTone := func(mix, feedback, freqHz float64) float64 {
		p, _ := New(rate, Params{Voices: 3, Rate: 0.5, Depth: 0, Spread: 0, Mix: mix})
		_ = p.SetStudio(StudioParams{Mode: ModeFlanger, Warmth: 0, Feedback: feedback})
		p.Reset()
		const warmup = 4_000
		const n = 4_000
		var pow float64
		for i := 0; i < warmup+n; i++ {
			in := float32(0.10 * detmath.Sin(2*math.Pi*freqHz*float64(i)/rate))
			l, _ := p.Process(in, in)
			if i >= warmup {
				pow += float64(l) * float64(l)
			}
		}
		return math.Sqrt(pow / n)
	}
	firPeak := measureFlangerTone(0.5, 0, 2_500)
	firNotch := measureFlangerTone(0.5, 0, 1_250)
	firRatio := firPeak / (firNotch + 1e-12)
	// Scan 2000..2600 Hz and 1000..1350 Hz at Mix=1 to capture the exact IIR
	// loop resonance peak (including BBD LPF + 1-sample feedback register delay).
	var iirPeak0, iirPeakFB float64
	iirTroughFB := math.Inf(1)
	for f := 2_000.0; f <= 2_600.0; f += 50 {
		if v := measureFlangerTone(1.0, 0, f); v > iirPeak0 {
			iirPeak0 = v
		}
		if v := measureFlangerTone(1.0, 0.75, f); v > iirPeakFB {
			iirPeakFB = v
		}
	}
	for f := 1_000.0; f <= 1_350.0; f += 50 {
		if v := measureFlangerTone(1.0, 0.75, f); v < iirTroughFB {
			iirTroughFB = v
		}
	}
	iirRatio := iirPeakFB / (iirTroughFB + 1e-12)
	t.Logf("Flanger 0.4ms comb: FIR(mix=0.5,fb=0) peak=%.4f notch=%.4f (%.1fx) | IIR(mix=1,fb=0.75) peak=%.4f (vs fb=0 %.4f) trough=%.4f (%.1fx)",
		firPeak, firNotch, firRatio, iirPeakFB, iirPeak0, iirTroughFB, iirRatio)
	if firRatio < 8.0 {
		t.Fatalf("ModeFlanger lacks FIR comb peak/notch contrast at fb=0: %.2fx", firRatio)
	}
	if iirPeakFB <= iirPeak0*2.5 || iirRatio < 4.5 {
		t.Fatalf("ModeFlanger Feedback=0.75 did not build strong IIR comb resonance: peakFB=%.4f peak0=%.4f ratio=%.2fx", iirPeakFB, iirPeak0, iirRatio)
	}

	// 4. Warmth & Juno ~7.5 kHz BBD LPF darken 11 kHz high frequencies.
	measureHF := func(mode StudioMode, warmth float64) float64 {
		p, _ := New(rate, Params{Voices: 3, Rate: 0.5, Depth: 0.5, Spread: 1, Mix: 1})
		_ = p.SetStudio(StudioParams{Mode: mode, Warmth: warmth, Feedback: 0})
		p.Reset()
		const warmup = 4_000
		const n = 4_000
		var pow float64
		for i := 0; i < warmup+n; i++ {
			in := float32(0.2 * detmath.Sin(2*math.Pi*11_000*float64(i)/rate))
			l, r := p.Process(in, in)
			if i >= warmup {
				pow += 0.5 * (float64(l)*float64(l) + float64(r)*float64(r))
			}
		}
		return math.Sqrt(pow / n)
	}
	flangerBright := measureHF(ModeFlanger, 0)
	junoWarm0 := measureHF(ModeJuno, 0)
	junoWarm1 := measureHF(ModeJuno, 1.0)
	t.Logf("11 kHz wet RMS: flanger(w=0)=%.4f juno(w=0)=%.4f juno(w=1)=%.4f", flangerBright, junoWarm0, junoWarm1)
	if !(junoWarm0 < flangerBright*0.55 && junoWarm1 < junoWarm0*0.45) {
		t.Fatalf("BBD LPF / Warmth HF smoothing ineffective: flanger=%.4f juno0=%.4f juno1=%.4f", flangerBright, junoWarm0, junoWarm1)
	}
}

func TestChorusStudioBoundedStabilityAutomationAndFault(t *testing.T) {
	const rate = 48_000
	for _, mode := range []StudioMode{ModeJuno, ModeDimension, ModeEnsemble, ModeFlanger} {
		p, err := New(rate, Params{Voices: 3, Rate: 5.0, Depth: 8.0, Spread: 1, Mix: 1})
		if err != nil {
			t.Fatal(err)
		}
		if err := p.SetStudio(StudioParams{Mode: mode, Warmth: 1.0, Feedback: 0.85}); err != nil {
			t.Fatal(err)
		}
		p.Reset()
		for i := 0; i < 60_000; i++ {
			inL := float32(0.95 * detmath.Sin(2*math.Pi*2_500*float64(i)/rate))
			inR := float32(-0.95 * detmath.Sin(2*math.Pi*1_800*float64(i)/rate))
			l, r := p.Process(inL, inR)
			if !finite32(l) || !finite32(r) || math.Abs(float64(l)) > 6 || math.Abs(float64(r)) > 6 {
				t.Fatalf("mode=%s unstable at frame %d: (%g,%g)", mode, i, l, r)
			}
		}
		if p.Fault() {
			t.Fatalf("mode=%s faulted under max feedback/warmth stress", mode)
		}
	}

	// Live mode switching & automation should remain smooth (no clicks).
	p, _ := New(rate, Params{Voices: 3, Rate: 0.6, Depth: 3.0, Spread: 1, Mix: 0.55})
	seq := []StudioParams{
		{Mode: ModeJuno, Warmth: 0.2, Feedback: 0.15},
		{Mode: ModeDimension, Warmth: 0.3, Feedback: 0.0},
		{Mode: ModeEnsemble, Warmth: 0.5, Feedback: 0.25},
		{Mode: ModeFlanger, Warmth: 0.1, Feedback: 0.70},
		DefaultStudioParams(),
	}
	var prevL, prevR float32
	for stage, sp := range seq {
		if err := p.SetStudio(sp); err != nil {
			t.Fatal(err)
		}
		if p.Studio() != sp {
			t.Fatalf("Studio() = %+v, want %+v", p.Studio(), sp)
		}
		for i := 0; i < 1200; i++ {
			idx := stage*1200 + i
			in := float32(0.35 * detmath.Sin(2*math.Pi*220*float64(idx)/rate))
			l, r := p.Process(in, in)
			if !finite32(l) || !finite32(r) {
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
	_ = p.SetStudio(StudioParams{Mode: ModeFlanger, Feedback: 0.5})
	p.Process(float32(math.NaN()), 0)
	if !p.Fault() {
		t.Fatal("studio chorus did not fault on NaN")
	}
	if l, r := p.Process(0.3, 0.3); l != 0 || r != 0 {
		t.Fatalf("faulted studio chorus emitted (%g,%g)", l, r)
	}
	p.Reset()
	if p.Fault() {
		t.Fatal("Reset did not clear fault")
	}
}

func TestChorusStudioZeroSubnormalsAcrossLongSilentTails(t *testing.T) {
	const rate = 96_000
	for _, mode := range []StudioMode{ModeJuno, ModeDimension, ModeEnsemble, ModeFlanger} {
		params := Params{Voices: 3, Rate: 0.7, Depth: 3.5, Spread: 1.0, Mix: 0.8}
		p, err := New(rate, params)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.SetStudio(StudioParams{Mode: mode, Warmth: 0.85, Feedback: 0.8}); err != nil {
			t.Fatal(err)
		}
		p.Reset()

		noise := subnormaltest.Noise(41 + uint32(mode))
		const totalFrames = 6 * rate
		for frame := 0; frame < totalFrames; frame++ {
			if frame == rate/4 {
				// Glide all studio and legacy controls toward zero during silence.
				params.Depth, params.Spread, params.Mix = 0, 0, 0
				if err := p.SetParams(params); err != nil {
					t.Fatal(err)
				}
				if err := p.SetStudio(StudioParams{Mode: mode, Warmth: 0, Feedback: 0}); err != nil {
					t.Fatal(err)
				}
			}
			var inL, inR float32
			if frame < rate/4 {
				inL = float32(noise() * 0.4)
				inR = float32(noise() * 0.4)
			}
			l, r := p.Process(inL, inR)
			if !finite32(l) || !finite32(r) {
				t.Fatalf("mode=%s frame=%d nonfinite (%g,%g)", mode, frame, l, r)
			}
			if subnormal.Enabled {
				if subnormal.Is(l) || subnormal.Is(r) {
					t.Fatalf("mode=%s frame=%d emitted float32 subnormal (%g,%g)", mode, frame, l, r)
				}
				if p.frames%(64*subnormal.SweepFrames) == 0 {
					if found := subnormaltest.Find(p, 8); len(found) > 0 {
						t.Fatalf("mode=%s frame=%d holds subnormals after sweep: %v", mode, frame, found)
					}
				}
			}
		}
	}
}
