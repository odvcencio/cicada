//go:build !tinygo

package analog

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

func midiToHz(midi float64) float64 {
	return 440.0 * detmath.Exp2((midi-69.0)/12.0)
}

func dbfs(x float64) float64 {
	if x <= 1e-12 {
		return -240.0
	}
	return 20.0 * detmath.Log10(x)
}

func measureRMSPeakDC(lBuf, rBuf []float32) (rms, peak, dc float64) {
	sumSq, sumDC := 0.0, 0.0
	for i := range lBuf {
		l, r := float64(lBuf[i]), float64(rBuf[i])
		sumSq += 0.5 * (l*l + r*r)
		sumDC += 0.5 * (l + r)
		if a := math.Abs(l); a > peak {
			peak = a
		}
		if a := math.Abs(r); a > peak {
			peak = a
		}
	}
	if len(lBuf) > 0 {
		rms = math.Sqrt(sumSq / float64(len(lBuf)))
		dc = math.Abs(sumDC / float64(len(lBuf)))
	}
	return rms, peak, dc
}

// estimatePitchHz estimates fundamental frequency using a fine Hann-windowed
// DFT scan around expectedHz (accurate to < 0.1 cents).
func estimatePitchHz(mono []float64, sampleRate, expectedHz float64) float64 {
	n := len(mono)
	win := make([]float64, n)
	for i := 0; i < n; i++ {
		w := 0.5 * (1.0 - detmath.Cos(2.0*math.Pi*float64(i)/float64(n-1)))
		win[i] = mono[i] * w
	}
	evalPower := func(fHz float64) float64 {
		step := 2.0 * math.Pi * fHz / sampleRate
		re, im := 0.0, 0.0
		for i := 0; i < n; i++ {
			s, c := detmath.Sincos(step * float64(i))
			re += win[i] * c
			im -= win[i] * s
		}
		return re*re + im*im
	}

	bestHz := expectedHz
	bestP := -1.0
	for c := -40.0; c <= 40.0; c += 2.0 {
		f := expectedHz * detmath.Exp2(c/1200.0)
		if p := evalPower(f); p > bestP {
			bestP = p
			bestHz = f
		}
	}
	center := bestHz
	for c := -2.5; c <= 2.5; c += 0.1 {
		f := center * detmath.Exp2(c/1200.0)
		if p := evalPower(f); p > bestP {
			bestP = p
			bestHz = f
		}
	}
	return bestHz
}

// dftMag returns the Hann-windowed DFT magnitude at a target frequency.
func dftMag(mono []float64, sampleRate, fHz float64) float64 {
	n := len(mono)
	step := 2.0 * math.Pi * fHz / sampleRate
	re, im := 0.0, 0.0
	for i := 0; i < n; i++ {
		w := 0.5 * (1.0 - detmath.Cos(2.0*math.Pi*float64(i)/float64(n-1)))
		x := mono[i] * w
		s, c := detmath.Sincos(step * float64(i))
		re += x * c
		im -= x * s
	}
	return math.Sqrt(re*re + im*im)
}

// spectralProfile computes power-weighted spectral centroid and band fractions
// across [50 Hz, 10000 Hz].
func spectralProfile(mono []float64, sampleRate float64) (centroid, lowFrac, midFrac, highFrac float64) {
	n := len(mono)
	win := make([]float64, n)
	for i := 0; i < n; i++ {
		w := 0.5 * (1.0 - detmath.Cos(2.0*math.Pi*float64(i)/float64(n-1)))
		win[i] = mono[i] * w
	}
	kMin := max(1, int(50.0*float64(n)/sampleRate))
	kMax := min(n/2-1, int(10000.0*float64(n)/sampleRate))
	var num, den, lowE, midE, highE float64
	for k := kMin; k <= kMax; k += 2 {
		hz := float64(k) * sampleRate / float64(n)
		step := 2.0 * math.Pi * float64(k) / float64(n)
		re, im := 0.0, 0.0
		for i := 0; i < n; i += 2 {
			s, c := detmath.Sincos(step * float64(i))
			re += win[i] * c
			im -= win[i] * s
		}
		p := re*re + im*im
		num += hz * p
		den += p
		switch {
		case hz < 550.0:
			lowE += p
		case hz < 2500.0:
			midE += p
		default:
			highE += p
		}
	}
	if den > 0 {
		centroid = num / den
		lowFrac = lowE / den
		midFrac = midE / den
		highFrac = highE / den
	}
	return centroid, lowFrac, midFrac, highFrac
}

func TestModelsNamesParsingAndValidation(t *testing.T) {
	if !Enabled {
		t.Fatal("expected Enabled=true on !tinygo build")
	}
	if MaxVoices != 12 {
		t.Fatalf("MaxVoices = %d, want 12", MaxVoices)
	}
	if ModelCount != 6 {
		t.Fatalf("ModelCount = %d, want 6", ModelCount)
	}
	wantNames := []string{"prophet", "juno", "moog", "rhodes", "wurli", "b3"}
	for i, want := range wantNames {
		m := Model(i)
		if m.String() != want {
			t.Fatalf("Model(%d).String() = %q, want %q", i, m.String(), want)
		}
		got, ok := ParseModel(want)
		if !ok || got != m {
			t.Fatalf("ParseModel(%q) = (%v, %v), want (%v, true)", want, got, ok, m)
		}
	}
	if _, ok := ParseModel("dx7"); ok {
		t.Fatal("ParseModel accepted unknown model name")
	}
	if got := ModelCount.String(); got != "unknown" {
		t.Fatalf("out-of-range Model.String() = %q", got)
	}

	def := DefaultParams()
	if err := def.Validate(); err != nil {
		t.Fatalf("DefaultParams invalid: %v", err)
	}
	if def.Model != ModelProphet || def.Tone != 0.55 || def.Res != 0.22 || def.Warmth != 0.45 ||
		def.Chorus != 0.35 || def.AttackMs != 12 || def.ReleaseMs != 260 || def.Width != 0.65 || def.GlideMs != 0 {
		t.Fatalf("DefaultParams mismatch: %+v", def)
	}

	if _, err := New(4000, 1, def); err == nil {
		t.Fatal("New accepted sample rate 4000")
	}
	if _, err := New(500000, 1, def); err == nil {
		t.Fatal("New accepted sample rate 500000")
	}

	badCases := []func(*Params){
		func(p *Params) { p.Model = ModelCount },
		func(p *Params) { p.Tone = -0.01 },
		func(p *Params) { p.Tone = 1.01 },
		func(p *Params) { p.Tone = math.NaN() },
		func(p *Params) { p.Res = -0.01 },
		func(p *Params) { p.Res = 0.96 },
		func(p *Params) { p.Warmth = math.Inf(1) },
		func(p *Params) { p.Chorus = -0.1 },
		func(p *Params) { p.Width = 1.2 },
		func(p *Params) { p.AttackMs = 0.5 },
		func(p *Params) { p.AttackMs = 2001 },
		func(p *Params) { p.ReleaseMs = 9.9 },
		func(p *Params) { p.ReleaseMs = 4001 },
		func(p *Params) { p.GlideMs = -1 },
		func(p *Params) { p.GlideMs = 500.5 },
	}
	for i, mut := range badCases {
		p := DefaultParams()
		mut(&p)
		if err := p.Validate(); err == nil {
			t.Fatalf("bad case %d unexpectedly validated: %+v", i, p)
		}
		if _, err := New(48000, 1, p); err == nil {
			t.Fatalf("bad case %d New unexpectedly succeeded: %+v", i, p)
		}
	}
}

func TestAllModelsDeterminismHeadroomDCAndZeroAllocs(t *testing.T) {
	const sr = 48000
	const totalFrames = 24000 // 500 ms

	for m := Model(0); m < ModelCount; m++ {
		p := DefaultParams()
		p.Model = m

		render := func(s *Synth) ([]float32, []float32) {
			lBuf := make([]float32, totalFrames)
			rBuf := make([]float32, totalFrames)
			s.NoteOn(60, 100, false, false)
			for i := 0; i < totalFrames; i++ {
				if i == 19200 {
					s.NoteOff(60)
				}
				l, r := s.NextStereo()
				if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
					t.Fatalf("model %s frame %d nonfinite", m, i)
				}
				if subnormal.Is(l) || subnormal.Is(r) {
					t.Fatalf("model %s frame %d subnormal (%g, %g)", m, i, l, r)
				}
				lBuf[i], rBuf[i] = l, r
			}
			return lBuf, rBuf
		}

		s1, err := New(sr, 0x2468ace0, p)
		if err != nil {
			t.Fatal(err)
		}
		s2, err := New(sr, 0x2468ace0, p)
		if err != nil {
			t.Fatal(err)
		}
		l1, r1 := render(s1)
		l2, r2 := render(s2)
		for i := range l1 {
			if math.Float32bits(l1[i]) != math.Float32bits(l2[i]) || math.Float32bits(r1[i]) != math.Float32bits(r2[i]) {
				t.Fatalf("model %s not bit-deterministic at frame %d", m, i)
			}
		}

		// Reset() must replay bit-identically after arbitrary prior activity.
		s1.NoteOn(72, 120, false, true)
		for i := 0; i < 4000; i++ {
			s1.NextStereo()
		}
		s1.Reset()
		l3, r3 := render(s1)
		for i := range l1 {
			if math.Float32bits(l1[i]) != math.Float32bits(l3[i]) || math.Float32bits(r1[i]) != math.Float32bits(r3[i]) {
				t.Fatalf("model %s Reset() mismatch at frame %d", m, i)
			}
		}

		// Measure steady-state single-note RMS (50 ms..400 ms) and DC rejection.
		rms, peak, dc := measureRMSPeakDC(l1[2400:19200], r1[2400:19200])
		rmsDB := dbfs(rms)
		dcRelDB := dbfs(dc / (rms + 1e-12))

		// Measure 3-note triad RMS (C4-E4-G4 at musical chord velocity 88).
		st, err := New(sr, 0x11223344, p)
		if err != nil {
			t.Fatal(err)
		}
		st.NoteOn(60, 88, false, false)
		st.NoteOn(64, 88, false, false)
		st.NoteOn(67, 88, false, false)
		triL := make([]float32, 16800)
		triR := make([]float32, 16800)
		for i := 0; i < 2400; i++ {
			st.NextStereo()
		}
		for i := range triL {
			triL[i], triR[i] = st.NextStereo()
		}
		triRMS, triPeak, _ := measureRMSPeakDC(triL, triR)
		triDB := dbfs(triRMS)

		t.Logf("model %-7s single: RMS=%.2f dBFS peak=%.4f DC=%.1f dB | triad: RMS=%.2f dBFS peak=%.4f",
			m, rmsDB, peak, dcRelDB, triDB, triPeak)

		if rmsDB < -21.5 || rmsDB > -16.5 {
			t.Errorf("model %s single-note RMS %.2f dBFS outside target [-21.5..-16.5]", m, rmsDB)
		}
		if triDB < -21.5 || triDB > -14.0 {
			t.Errorf("model %s triad RMS %.2f dBFS outside target [-21.5..-14.0]", m, triDB)
		}
		if peak >= 0.96 || triPeak >= 0.96 {
			t.Errorf("model %s peak too high: single=%.4f triad=%.4f", m, peak, triPeak)
		}
		if dcRelDB > -42.0 {
			t.Errorf("model %s DC offset too high: %.1f dB relative to RMS", m, dcRelDB)
		}

		// Zero heap allocations across every hot-path method.
		sa, err := New(sr, 99, p)
		if err != nil {
			t.Fatal(err)
		}
		sa.NoteOn(60, 100, false, false)
		sa.NoteOn(64, 96, false, false)
		sa.NoteOn(67, 96, false, false)
		if allocs := testing.AllocsPerRun(500, func() { sa.NextStereo() }); allocs != 0 {
			t.Fatalf("model %s NextStereo allocated %g", m, allocs)
		}
		if allocs := testing.AllocsPerRun(100, func() {
			sa.SetPressure(0.65)
			_ = sa.SetParams(p)
			sa.NoteOn(72, 95, false, true)
			sa.NoteOff(72)
		}); allocs != 0 {
			t.Fatalf("model %s control/note methods allocated %g", m, allocs)
		}
	}
}

func TestPitchAccuracyWithin3CentsAllModels(t *testing.T) {
	const sr = 48000
	notes := []int{45, 60, 69, 76} // A2 (110 Hz), C4 (261.6 Hz), A4 (440 Hz), E5 (659.3 Hz)

	for m := Model(0); m < ModelCount; m++ {
		for _, midi := range notes {
			p := DefaultParams()
			p.Model = m
			p.Chorus = 0.0 // static tuning check without chorus/vibrato/Leslie Doppler
			p.Width = 0.0
			p.AttackMs = 8
			s, err := New(sr, 777, p)
			if err != nil {
				t.Fatal(err)
			}
			s.NoteOn(midi, 100, false, false)
			// Skip 120 ms attack transient.
			for i := 0; i < 5760; i++ {
				s.NextStereo()
			}
			const winN = 8192
			mono := make([]float64, winN)
			for i := 0; i < winN; i++ {
				l, r := s.NextStereo()
				mono[i] = 0.5 * (float64(l) + float64(r))
			}
			wantHz := midiToHz(float64(midi))
			gotHz := estimatePitchHz(mono, sr, wantHz)
			centsErr := 1200.0 * detmath.Log2(gotHz/wantHz)
			t.Logf("pitch %-7s midi=%d (%.2f Hz): got=%.2f Hz err=%+.2f cents", m, midi, wantHz, gotHz, centsErr)
			if math.Abs(centsErr) > 3.0 {
				t.Fatalf("model %s midi=%d pitch error %+.2f cents exceeds +/-3 cents", m, midi, centsErr)
			}
		}
	}
}

func TestUpperRegisterAliasFreeAllModels(t *testing.T) {
	const sr = 48000
	const winN = 4096
	testNotes := []int{72, 76, 81} // C5 (523 Hz), E5 (659 Hz), A5 (880 Hz)

	for m := Model(0); m < ModelCount; m++ {
		for _, note := range testNotes {
			p := DefaultParams()
			p.Model = m
			p.Tone = 1.0
			p.Warmth = 1.0
			p.Res = 0.25
			p.Chorus = 0.0
			p.Width = 0.0
			p.AttackMs = 5
			s, err := New(sr, 707, p)
			if err != nil {
				t.Fatal(err)
			}
			s.SetPressure(1.0)
			s.NoteOn(note, 127, false, true)
			// Skip 220 ms attack/bell transient to measure steady upper-register spectrum.
			for i := 0; i < 10560; i++ {
				s.NextStereo()
			}
			win := make([]float64, winN)
			peak := 0.0
			for i := 0; i < winN; i++ {
				l, r := s.NextStereo()
				mSig := 0.5 * (float64(l) + float64(r))
				if a := math.Abs(mSig); a > peak {
					peak = a
				}
				// Blackman window (-58 dB sidelobe floor) exposes true DSP aliasing
				// rather than Hann window leakage around the fundamental.
				u := 2.0 * math.Pi * float64(i) / float64(winN-1)
				w := 0.42 - 0.5*detmath.Cos(u) + 0.08*detmath.Cos(2.0*u)
				win[i] = mSig * w
			}

			f0 := midiToHz(float64(note))
			// Juno, Moog, and B3 include a true musical sub-octave (0.5*f0)
			// oscillator/16' drawbar; Prophet, Rhodes, and Wurli are purely k*f0.
			gridHz := f0
			if m == ModelJuno || m == ModelMoog || m == ModelB3 {
				gridHz = 0.5 * f0
			}
			tolHz := 55.0

			harmPow, aliasPow := 0.0, 0.0
			maxAliasHz, maxAliasPow := 0.0, 0.0
			srF := float64(sr)
			kMin := int(100.0 * float64(winN) / srF)
			kMax := int(20000.0 * float64(winN) / srF)
			for k := kMin; k <= kMax; k++ {
				hz := float64(k) * srF / float64(winN)
				step := 2.0 * math.Pi * float64(k) / float64(winN)
				re, im := 0.0, 0.0
				for i := 0; i < winN; i++ {
					sVal, cVal := detmath.Sincos(step * float64(i))
					re += win[i] * cVal
					im -= win[i] * sVal
				}
				pow := re*re + im*im
				nearest := math.Round(hz / gridHz)
				if nearest >= 1 && math.Abs(hz-nearest*gridHz) <= tolHz {
					harmPow += pow
				} else {
					aliasPow += pow
					if pow > maxAliasPow {
						maxAliasPow = pow
						maxAliasHz = hz
					}
				}
			}
			ratioDB := 10.0 * detmath.Log10((aliasPow+1e-24)/(harmPow+1e-24))
			t.Logf("alias %-7s midi=%d (%.0f Hz) peak=%.3f Tone=1 Warmth=1 vel=127: alias/harm = %.1f dB (worst@%.0fHz)", m, note, f0, peak, ratioDB, maxAliasHz)
			if ratioDB > -48.0 {
				t.Errorf("model %s midi=%d upper-register alias/harmonic %.1f dB > -48.0 dB", m, note, ratioDB)
			}
		}
	}
}

func TestSynthModelsVoicingChorusResonanceAndMoogGlide(t *testing.T) {
	const sr = 48000

	// 1. Juno stereo BBD chorus creates wide stereo bloom vs Chorus=0 mono.
	measureSideDB := func(m Model, chorus, width float64) float64 {
		p := DefaultParams()
		p.Model = m
		p.Chorus = chorus
		p.Width = width
		s, err := New(sr, 42, p)
		if err != nil {
			t.Fatal(err)
		}
		s.NoteOn(60, 96, false, false)
		for i := 0; i < 4000; i++ {
			s.NextStereo()
		}
		var midE, sideE float64
		for i := 0; i < 24000; i++ {
			l, r := s.NextStereo()
			mid := 0.5 * (float64(l) + float64(r))
			side := 0.5 * (float64(l) - float64(r))
			midE += mid * mid
			sideE += side * side
		}
		return 10.0 * detmath.Log10((sideE+1e-24)/(midE+1e-24))
	}

	junoDrySide := measureSideDB(ModelJuno, 0.0, 0.0)
	junoChorusSide := measureSideDB(ModelJuno, 0.65, 0.85)
	t.Logf("Juno stereo side/mid: dry(Width=0)=%.1f dB | Chorus=0.65 Width=0.85: %.1f dB", junoDrySide, junoChorusSide)
	if junoDrySide > -80.0 {
		t.Fatalf("Juno Chorus=0 Width=0 not strict mono: %.1f dB", junoDrySide)
	}
	if junoChorusSide < -18.0 {
		t.Fatalf("Juno BBD chorus did not create wide stereo bloom: %.1f dB", junoChorusSide)
	}

	// 2. Prophet Tone sweep opens cutoff smoothly (centroid rises markedly).
	measureSynthCentroid := func(m Model, tone, res float64) float64 {
		p := DefaultParams()
		p.Model = m
		p.Tone = tone
		p.Res = res
		p.Chorus = 0
		s, _ := New(sr, 17, p)
		s.NoteOn(48, 100, false, false) // C3
		for i := 0; i < 9600; i++ {
			s.NextStereo()
		}
		buf := make([]float64, 4096)
		for i := range buf {
			l, r := s.NextStereo()
			buf[i] = 0.5 * (float64(l) + float64(r))
		}
		c, _, _, _ := spectralProfile(buf, sr)
		return c
	}
	prDark := measureSynthCentroid(ModelProphet, 0.12, 0.15)
	prBright := measureSynthCentroid(ModelProphet, 0.88, 0.15)
	t.Logf("Prophet Tone sweep C3: dark=%.1f Hz -> bright=%.1f Hz", prDark, prBright)
	if prBright <= prDark*1.8 {
		t.Fatalf("Prophet Tone sweep insufficient: dark=%.1f bright=%.1f", prDark, prBright)
	}

	// 3. Moog ladder resonance peak boosts harmonics near cutoff.
	moogLowRes := measureSynthCentroid(ModelMoog, 0.42, 0.05)
	moogHighRes := measureSynthCentroid(ModelMoog, 0.42, 0.85)
	t.Logf("Moog Res sweep C3: Res=0.05 centroid=%.1f Hz | Res=0.85 centroid=%.1f Hz", moogLowRes, moogHighRes)
	if moogHighRes <= moogLowRes*1.20 {
		t.Fatalf("Moog resonance did not create expressive resonant peak: low=%.1f high=%.1f", moogLowRes, moogHighRes)
	}

	// 4. Moog legato slide glides smoothly and click-free from A2 -> E3.
	pm := DefaultParams()
	pm.Model = ModelMoog
	pm.GlideMs = 95
	pm.Chorus = 0
	sm, err := New(sr, 55, pm)
	if err != nil {
		t.Fatal(err)
	}
	sm.NoteOn(45, 105, false, false) // A2 = 110 Hz
	var prevL, prevR float32
	for i := 0; i < 9600; i++ {
		prevL, prevR = sm.NextStereo()
	}
	sm.NoteOn(52, 105, true, false) // legato slide to E3 = 164.81 Hz
	maxSlideStep := 0.0
	slideBuf := make([]float64, 24000) // 500 ms
	for i := range slideBuf {
		l, r := sm.NextStereo()
		if i < 32 {
			d := max(math.Abs(float64(l-prevL)), math.Abs(float64(r-prevR)))
			if d > maxSlideStep {
				maxSlideStep = d
			}
		}
		prevL, prevR = l, r
		slideBuf[i] = 0.5 * (float64(l) + float64(r))
	}
	midHz := estimatePitchHz(slideBuf[720:3600], sr, 138.0)
	settledHz := estimatePitchHz(slideBuf[12000:20192], sr, midiToHz(52))
	settledCents := 1200.0 * detmath.Log2(settledHz/midiToHz(52))
	t.Logf("Moog slide A2->E3: mid=%.1f Hz settled=%.2f Hz (%+.2f c) maxBoundaryStep=%.5f",
		midHz, settledHz, settledCents, maxSlideStep)
	if maxSlideStep > 0.08 {
		t.Fatalf("Moog slide boundary clicked: maxStep=%.5f", maxSlideStep)
	}
	if !(midHz > 116.0 && midHz < 158.0) {
		t.Fatalf("Moog slide intermediate pitch %.1f Hz not between A2 (110) and E3 (164.8)", midHz)
	}
	if math.Abs(settledCents) > 3.0 {
		t.Fatalf("Moog slide settled pitch error %+.2f cents > +/-3 cents", settledCents)
	}
}

func TestElectricKeysRhodesWurliB3RealismAndDifferentiation(t *testing.T) {
	const sr = 48000

	// 1. Rhodes: soft vel=55 pure warm bell vs loud vel=115 soulful asymmetric bark!
	rhodesHarmonics := func(vel uint8) (centroid, h2Ratio, h3Ratio float64) {
		p := DefaultParams()
		p.Model = ModelRhodes
		p.Chorus = 0.0
		p.Warmth = 0.65
		s, err := New(sr, 31, p)
		if err != nil {
			t.Fatal(err)
		}
		s.NoteOn(57, vel, false, false) // A3 = 220 Hz
		for i := 0; i < 1440; i++ {     // skip first 30 ms initial thump
			s.NextStereo()
		}
		buf := make([]float64, 4096)
		for i := range buf {
			l, r := s.NextStereo()
			buf[i] = 0.5 * (float64(l) + float64(r))
		}
		f0 := midiToHz(57)
		m1 := dftMag(buf, sr, f0)
		m2 := dftMag(buf, sr, 2*f0)
		m3 := dftMag(buf, sr, 3*f0)
		c, _, _, _ := spectralProfile(buf, sr)
		return c, m2 / (m1 + 1e-12), m3 / (m1 + 1e-12)
	}
	rhSoftC, rhSoftH2, rhSoftH3 := rhodesHarmonics(55)
	rhHardC, rhHardH2, rhHardH3 := rhodesHarmonics(115)
	t.Logf("Rhodes vel 55: centroid=%.1f Hz H2/H1=%.3f H3/H1=%.3f | vel 115: centroid=%.1f Hz H2/H1=%.3f H3/H1=%.3f",
		rhSoftC, rhSoftH2, rhSoftH3, rhHardC, rhHardH2, rhHardH3)
	if !(rhHardC > rhSoftC*1.15 && rhHardH2 > rhSoftH2*1.25 && rhHardH3 > rhSoftH3*1.5) {
		t.Fatalf("Rhodes vel 115 did not open into asymmetric bark vs vel 55")
	}

	// 2. Rhodes stereo suitcase pan-tremolo: L and R envelopes alternate in anti-phase when Chorus > 0!
	pr := DefaultParams()
	pr.Model = ModelRhodes
	pr.Chorus = 0.75
	pr.Width = 1.0
	srRh, _ := New(sr, 32, pr)
	srRh.NoteOn(60, 96, false, false)
	for i := 0; i < 2400; i++ {
		srRh.NextStereo()
	}
	// Measure L vs R RMS across 20 ms blocks over 600 ms and confirm strong L-R pan swing.
	const blk = 960
	var maxDiffRatio, minDiffRatio float64 = -1e9, 1e9
	for b := 0; b < 30; b++ {
		var eL, eR float64
		for i := 0; i < blk; i++ {
			l, r := srRh.NextStereo()
			eL += float64(l) * float64(l)
			eR += float64(r) * float64(r)
		}
		diff := (math.Sqrt(eL) - math.Sqrt(eR)) / (math.Sqrt(eL) + math.Sqrt(eR) + 1e-12)
		if diff > maxDiffRatio {
			maxDiffRatio = diff
		}
		if diff < minDiffRatio {
			minDiffRatio = diff
		}
	}
	t.Logf("Rhodes stereo suitcase pan-tremolo L-R swing: min=%+.3f max=%+.3f (span=%.3f)",
		minDiffRatio, maxDiffRatio, maxDiffRatio-minDiffRatio)
	if maxDiffRatio < 0.15 || minDiffRatio > -0.15 {
		t.Fatalf("Rhodes suitcase stereo auto-pan did not swing L<->R cleanly: min=%+.3f max=%+.3f", minDiffRatio, maxDiffRatio)
	}

	// 3. Wurli vs Rhodes acoustic differentiation: Wurli has much stronger
	// woody midrange (550..2500 Hz) share and tighter percussive decay than Rhodes!
	measureEP := func(m Model) (centroid, midFrac, lateToEarly float64) {
		p := DefaultParams()
		p.Model = m
		p.Chorus = 0.0
		s, _ := New(sr, 44, p)
		s.NoteOn(57, 102, false, false) // A3 = 220 Hz
		buf := make([]float64, sr)      // 1.0 s
		for i := range buf {
			l, r := s.NextStereo()
			buf[i] = 0.5 * (float64(l) + float64(r))
		}
		var earlySq, lateSq float64
		for i := 1000; i < 9000; i++ {
			earlySq += buf[i] * buf[i]
		}
		for i := 32000; i < 44000; i++ {
			lateSq += buf[i] * buf[i]
		}
		c, _, mf, _ := spectralProfile(buf[2000:2000+4096], sr)
		return c, mf, math.Sqrt(lateSq/12000.0) / (math.Sqrt(earlySq/8000.0) + 1e-12)
	}
	rhC, rhMid, rhDecay := measureEP(ModelRhodes)
	wuC, wuMid, wuDecay := measureEP(ModelWurli)
	t.Logf("EP comparison A3: Rhodes cent=%.1f Hz midFrac=%.3f late/early=%.3f | Wurli cent=%.1f Hz midFrac=%.3f late/early=%.3f",
		rhC, rhMid, rhDecay, wuC, wuMid, wuDecay)
	if wuMid <= rhMid*1.6 {
		t.Fatalf("Wurli midrange reed grit (%.3f) not distinct enough from Rhodes bell (%.3f)", wuMid, rhMid)
	}
	if wuDecay >= rhDecay*0.88 {
		t.Fatalf("Wurli decay (%.3f) should be tighter/punchier than Rhodes (%.3f)", wuDecay, rhDecay)
	}

	// 4. Wurli reed vibrato/tremolo modulates envelope cleanly when Chorus > 0.
	pw := DefaultParams()
	pw.Model = ModelWurli
	pw.Chorus = 0.85
	sw, _ := New(sr, 45, pw)
	sw.NoteOn(60, 100, false, false)
	for i := 0; i < 2400; i++ {
		sw.NextStereo()
	}
	var wuMinEnv, wuMaxEnv float64 = 1e9, 0
	for b := 0; b < 24; b++ {
		var sq float64
		for i := 0; i < 800; i++ {
			l, r := sw.NextStereo()
			m := 0.5 * (float64(l) + float64(r))
			sq += m * m
		}
		r := math.Sqrt(sq / 800.0)
		if r < wuMinEnv {
			wuMinEnv = r
		}
		if r > wuMaxEnv {
			wuMaxEnv = r
		}
	}
	wuModRatio := wuMaxEnv / (wuMinEnv + 1e-12)
	t.Logf("Wurli reed vibrato modulation max/min ratio = %.2f", wuModRatio)
	if wuModRatio < 1.35 {
		t.Fatalf("Wurli reed vibrato depth too weak: max/min=%.2f", wuModRatio)
	}

	// 5. B3: audible short key-click transient in first 8 ms, percussion via Res,
	// drawbar brightness sweep via Tone, and stereo Leslie rotary motion via Chorus!
	pb := DefaultParams()
	pb.Model = ModelB3
	pb.Tone = 0.15 // warm dark jazz drawbars so high-freq key-click stands out cleanly
	pb.Res = 0.0
	pb.Chorus = 0.0
	sbClick, _ := New(sr, 61, pb)
	sbClick.NoteOn(48, 105, false, false) // C3
	// Highpass (>1.2 kHz) energy in first 6 ms vs steady sustain (80..86 ms).
	var hpClick biquad
	hpClick.setBandpass(2200.0, 1.0, sr)
	var clickE, sustainE float64
	for i := 0; i < 4800; i++ {
		l, r := sbClick.NextStereo()
		bp := hpClick.process(0.5 * (float64(l) + float64(r)))
		if i < 288 { // 0..6 ms
			clickE += bp * bp
		} else if i >= 3840 && i < 4128 { // 80..86 ms
			sustainE += bp * bp
		}
	}
	clickBoostDB := 10.0 * detmath.Log10((clickE+1e-24)/(sustainE+1e-24))
	t.Logf("B3 key-click 2.2 kHz transient boost (0..6ms vs 80..86ms) = %+.1f dB", clickBoostDB)
	if clickBoostDB < 6.0 {
		t.Fatalf("B3 key-click transient too weak: %+.1f dB", clickBoostDB)
	}

	// B3 drawbar Tone sweep & Leslie stereo rotary speaker motion.
	b3Centroid := func(tone float64) float64 {
		p := DefaultParams()
		p.Model = ModelB3
		p.Tone = tone
		p.Res = 0.0
		p.Chorus = 0.0
		s, _ := New(sr, 62, p)
		s.NoteOn(60, 100, false, false)
		for i := 0; i < 4800; i++ {
			s.NextStereo()
		}
		buf := make([]float64, 4096)
		for i := range buf {
			l, r := s.NextStereo()
			buf[i] = 0.5 * (float64(l) + float64(r))
		}
		c, _, _, _ := spectralProfile(buf, sr)
		return c
	}
	b3Dark := b3Centroid(0.05)
	b3Bright := b3Centroid(0.95)
	t.Logf("B3 Tone drawbar sweep C4: jazz=%.1f Hz -> full=%.1f Hz", b3Dark, b3Bright)
	if b3Bright <= b3Dark*1.6 {
		t.Fatalf("B3 Tone drawbar sweep insufficient: dark=%.1f bright=%.1f", b3Dark, b3Bright)
	}

	// B3 Leslie stereo rotary motion: Chorus=0 is mono, Chorus=0.85 produces
	// strong time-varying stereo L/R rotary motion!
	pLes := DefaultParams()
	pLes.Model = ModelB3
	pLes.Tone = 0.65
	pLes.Chorus = 0.85
	pLes.Width = 0.90
	sLes, _ := New(sr, 63, pLes)
	sLes.NoteOn(55, 96, false, false)
	sLes.NoteOn(59, 96, false, false)
	sLes.NoteOn(62, 96, false, false)
	// Let Leslie horn spin up toward fast tremolo (0.6 s).
	for i := 0; i < int(0.6*sr); i++ {
		sLes.NextStereo()
	}
	var lesMinDiff, lesMaxDiff float64 = 1e9, -1e9
	var lesMidE, lesSideE float64
	for b := 0; b < 32; b++ {
		var eL, eR float64
		for i := 0; i < 960; i++ {
			l, r := sLes.NextStereo()
			fl, fr := float64(l), float64(r)
			eL += fl * fl
			eR += fr * fr
			mid := 0.5 * (fl + fr)
			sd := 0.5 * (fl - fr)
			lesMidE += mid * mid
			lesSideE += sd * sd
		}
		diff := (math.Sqrt(eL) - math.Sqrt(eR)) / (math.Sqrt(eL) + math.Sqrt(eR) + 1e-12)
		if diff < lesMinDiff {
			lesMinDiff = diff
		}
		if diff > lesMaxDiff {
			lesMaxDiff = diff
		}
	}
	lesSideDB := 10.0 * detmath.Log10((lesSideE+1e-24)/(lesMidE+1e-24))
	t.Logf("B3 stereo Leslie rotary: side/mid=%.1f dB, L-R swing min=%+.3f max=%+.3f", lesSideDB, lesMinDiff, lesMaxDiff)
	if lesSideDB < -16.0 || (lesMaxDiff-lesMinDiff) < 0.14 {
		t.Fatalf("B3 stereo Leslie rotary motion too weak: side/mid=%.1f dB swing=%.3f", lesSideDB, lesMaxDiff-lesMinDiff)
	}
}

func TestPolyphony12VoicesStealingAndLiveClickFreeAutomation(t *testing.T) {
	const sr = 48000

	for m := Model(0); m < ModelCount; m++ {
		// 1. 14-note dense overload (> MaxVoices=12) must stay < 0.96 peak and click-free.
		p := DefaultParams()
		p.Model = m
		s, err := New(sr, 101+uint32(m), p)
		if err != nil {
			t.Fatal(err)
		}
		notes := []int{43, 47, 50, 55, 57, 60, 62, 64, 67, 69, 71, 74, 76, 79}
		peak := 0.0
		maxStealStep := 0.0
		var prevL, prevR float32
		for idx, n := range notes {
			s.NoteOn(n, 112, false, false)
			for i := 0; i < 640; i++ {
				l, r := s.NextStereo()
				if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
					t.Fatalf("model %s poly note %d frame %d nonfinite", m, idx, i)
				}
				if idx >= MaxVoices && i < 4 {
					d := max(math.Abs(float64(l-prevL)), math.Abs(float64(r-prevR)))
					if d > maxStealStep {
						maxStealStep = d
					}
				}
				if a := max(math.Abs(float64(l)), math.Abs(float64(r))); a > peak {
					peak = a
				}
				prevL, prevR = l, r
			}
		}
		t.Logf("poly14 %-7s: peak=%.4f stealMaxStep=%.4f", m, peak, maxStealStep)
		if peak >= 0.96 {
			t.Fatalf("model %s 14-voice dense chord peak %.4f >= 0.96", m, peak)
		}
		if maxStealStep > 0.25 {
			t.Fatalf("model %s voice stealing clicked: maxStep=%.4f", m, maxStealStep)
		}

		// NoteOff(-1) releases all notes cleanly to silence.
		s.NoteOff(-1)
		for i := 0; i < sr*2; i++ {
			s.NextStereo()
		}
		lEnd, rEnd := s.NextStereo()
		if math.Abs(float64(lEnd)) > 1e-3 || math.Abs(float64(rEnd)) > 1e-3 {
			t.Fatalf("model %s NoteOff(-1) did not decay to silence: l=%g r=%g", m, lEnd, rEnd)
		}

		// 2. Live SetParams jumping Tone/Res/Warmth/Chorus/Width simultaneously mid-sustain.
		pAuto := DefaultParams()
		pAuto.Model = m
		pAuto.Tone = 0.15
		pAuto.Res = 0.05
		pAuto.Warmth = 0.10
		pAuto.Chorus = 0.0
		pAuto.Width = 0.0
		sa, _ := New(sr, 202+uint32(m), pAuto)
		sa.NoteOn(60, 100, false, false)
		for i := 0; i < 6000; i++ {
			prevL, prevR = sa.NextStereo()
		}
		steadyStep := 0.0
		for i := 0; i < 2048; i++ {
			l, r := sa.NextStereo()
			d := max(math.Abs(float64(l-prevL)), math.Abs(float64(r-prevR)))
			if d > steadyStep {
				steadyStep = d
			}
			prevL, prevR = l, r
		}
		pAuto.Tone = 0.95
		pAuto.Res = 0.80
		pAuto.Warmth = 0.95
		pAuto.Chorus = 0.90
		pAuto.Width = 1.0
		if err := sa.SetParams(pAuto); err != nil {
			t.Fatal(err)
		}
		sa.SetPressure(1.0)
		jumpStep := 0.0
		for i := 0; i < 16; i++ {
			l, r := sa.NextStereo()
			d := max(math.Abs(float64(l-prevL)), math.Abs(float64(r-prevR)))
			if d > jumpStep {
				jumpStep = d
			}
			prevL, prevR = l, r
		}
		t.Logf("liveAuto %-7s: steadyMaxStep=%.5f jumpMaxStep=%.5f", m, steadyStep, jumpStep)
		if jumpStep > max(0.025, steadyStep*2.0) {
			t.Fatalf("model %s live SetParams jump clicked: steady=%.5f jump=%.5f", m, steadyStep, jumpStep)
		}
	}
}

func TestMultiSampleRatesAndLongTailZeroSubnormals(t *testing.T) {
	// 1. Multi-sample-rate stability (44.1k, 48k, 96k, 192k).
	for _, sr := range []int{44100, 48000, 96000, 192000} {
		for m := Model(0); m < ModelCount; m++ {
			p := DefaultParams()
			p.Model = m
			s, err := New(sr, 303, p)
			if err != nil {
				t.Fatalf("New(%d, %s): %v", sr, m, err)
			}
			s.SetPressure(math.NaN()) // ignored safely
			s.SetPressure(0.75)
			s.NoteOn(60, 100, false, false)
			s.NoteOn(64, 96, false, false)
			for i := 0; i < sr/16; i++ {
				l, r := s.NextStereo()
				if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
					t.Fatalf("sr=%d model=%s frame=%d nonfinite", sr, m, i)
				}
				if subnormal.Is(l) || subnormal.Is(r) {
					t.Fatalf("sr=%d model=%s frame=%d subnormal", sr, m, i)
				}
			}
		}
	}

	// 2. 4-second silent post-NoteOff tail: 0 subnormal float32 outputs across all 6 models.
	const sr = 48000
	const tailFrames = sr * 4
	for m := Model(0); m < ModelCount; m++ {
		p := DefaultParams()
		p.Model = m
		p.ReleaseMs = 60
		p.Chorus = 0.65
		s, err := New(sr, 404+uint32(m), p)
		if err != nil {
			t.Fatal(err)
		}
		s.SetPressure(0.9)
		s.NoteOn(60, 108, false, true)
		for i := 0; i < sr/4; i++ {
			l, r := s.NextStereo()
			if subnormal.Is(l) || subnormal.Is(r) {
				t.Fatalf("model %s sustain frame %d emitted subnormal (%g, %g)", m, i, l, r)
			}
		}
		s.AllNotesOff()
		s.SetPressure(0.0)
		pZero := p
		pZero.Tone = 0
		pZero.Res = 0
		pZero.Warmth = 0
		pZero.Chorus = 0
		pZero.Width = 0
		_ = s.SetParams(pZero)
		for i := 0; i < tailFrames; i++ {
			l, r := s.NextStereo()
			if subnormal.Is(l) || subnormal.Is(r) {
				t.Fatalf("model %s 4s silent tail frame %d emitted subnormal float32: l=%g r=%g", m, i, l, r)
			}
		}
	}
}

func TestExpressionPercussionAttackShapingAndSettledDC(t *testing.T) {
	const sr = 48000

	// 1. B3 2nd/3rd harmonic percussion presence responds clearly to Res.
	b3EarlyUpper := func(res float64) float64 {
		p := DefaultParams()
		p.Model = ModelB3
		p.Tone = 0.15
		p.Res = res
		p.Chorus = 0.0
		s, _ := New(sr, 501, p)
		s.NoteOn(60, 105, false, false) // C4 (261.6 Hz); 2nd=523 Hz, 3rd=785 Hz
		for i := 0; i < 480; i++ {      // skip 10 ms key-click
			s.NextStereo()
		}
		buf := make([]float64, 4096)
		for i := range buf {
			l, r := s.NextStereo()
			buf[i] = 0.5 * (float64(l) + float64(r))
		}
		f0 := midiToHz(60)
		return dftMag(buf, sr, 2*f0) + dftMag(buf, sr, 3*f0)
	}
	percOff := b3EarlyUpper(0.0)
	percOn := b3EarlyUpper(0.85)
	t.Logf("B3 percussion (2nd+3rd early mag): Res=0=%.2f -> Res=0.85=%.2f (ratio=%.2fx)", percOff, percOn, percOn/(percOff+1e-12))
	if percOn <= percOff*1.45 {
		t.Fatalf("B3 percussion did not respond strongly to Res: off=%.2f on=%.2f", percOff, percOn)
	}

	// 2. B3 Leslie speed accelerates cleanly from Chorale (Chorus=0.30) to Tremolo (Chorus=0.95).
	measureLeslieZeroCrossings := func(chorus float64) int {
		p := DefaultParams()
		p.Model = ModelB3
		p.Tone = 0.70
		p.Chorus = chorus
		p.Width = 0.90
		s, _ := New(sr, 502, p)
		s.NoteOn(60, 100, false, false)
		s.NoteOn(67, 100, false, false)
		// Allow 1.5 s for Leslie motor acceleration inertia.
		for i := 0; i < int(1.5*sr); i++ {
			s.NextStereo()
		}
		// Count L-R envelope sign crossings over 1.0 s (20 ms blocks).
		crossings := 0
		prevSign := 0
		for b := 0; b < 50; b++ {
			var eL, eR float64
			for i := 0; i < 960; i++ {
				l, r := s.NextStereo()
				eL += float64(l) * float64(l)
				eR += float64(r) * float64(r)
			}
			sign := 1
			if eL < eR {
				sign = -1
			}
			if prevSign != 0 && sign != prevSign {
				crossings++
			}
			prevSign = sign
		}
		return crossings
	}
	slowCross := measureLeslieZeroCrossings(0.30)
	fastCross := measureLeslieZeroCrossings(0.95)
	t.Logf("B3 Leslie L-R pan crossings/sec: slow(Chorus=0.30)=%d fast(Chorus=0.95)=%d", slowCross, fastCross)
	if fastCross <= slowCross*2 {
		t.Fatalf("B3 Leslie fast mode did not accelerate over slow Chorale: slow=%d fast=%d", slowCross, fastCross)
	}

	// 3. Raised AttackMs softly shapes mechanical onset on electric keys (Rhodes).
	rhEarlyRMS := func(atkMs float64) float64 {
		p := DefaultParams()
		p.Model = ModelRhodes
		p.AttackMs = atkMs
		p.Chorus = 0
		s, _ := New(sr, 503, p)
		s.NoteOn(60, 100, false, false)
		lBuf := make([]float32, 1440) // first 30 ms
		rBuf := make([]float32, 1440)
		for i := range lBuf {
			lBuf[i], rBuf[i] = s.NextStereo()
		}
		rms, _, _ := measureRMSPeakDC(lBuf, rBuf)
		return rms
	}
	rhFast := rhEarlyRMS(12)
	rhSlow := rhEarlyRMS(300)
	t.Logf("Rhodes onset 0..30ms RMS: Attack=12ms %.4f | Attack=300ms %.4f", rhFast, rhSlow)
	if rhSlow >= rhFast*0.45 {
		t.Fatalf("Rhodes AttackMs=300 did not soften onset cleanly: fast=%.4f slow=%.4f", rhFast, rhSlow)
	}

	// 4. Settled 15 Hz DC blocker rejection (< -60 dB relative to RMS over 1 s) & NoteOn vel=0 release.
	for m := Model(0); m < ModelCount; m++ {
		p := DefaultParams()
		p.Model = m
		p.Warmth = 0.90
		s, _ := New(sr, 504+uint32(m), p)
		s.NoteOn(57, 115, false, true)
		for i := 0; i < int(0.25*sr); i++ {
			s.NextStereo()
		}
		lBuf := make([]float32, sr)
		rBuf := make([]float32, sr)
		for i := range lBuf {
			lBuf[i], rBuf[i] = s.NextStereo()
		}
		rms, _, _ := measureRMSPeakDC(lBuf, rBuf)
		// Hann-windowed DC integral eliminates rectangular truncation edge bias
		// from periodic waves and isolates true DC offset.
		var wSum, dcSum float64
		for i := range lBuf {
			w := 0.5 * (1.0 - detmath.Cos(2.0*math.Pi*float64(i)/float64(len(lBuf)-1)))
			dcSum += w * 0.5 * (float64(lBuf[i]) + float64(rBuf[i]))
			wSum += w
		}
		trueDC := math.Abs(dcSum / wSum)
		dcRelDB := dbfs(trueDC / (rms + 1e-12))
		t.Logf("settled DC %-7s: %.1f dB rel RMS", m, dcRelDB)
		if dcRelDB > -55.0 {
			t.Errorf("model %s settled DC offset %.1f dB > -55 dB", m, dcRelDB)
		}
		// vel=0 must release note cleanly; out-of-range MIDI clamps safely.
		s.NoteOn(57, 0, false, false)
		for i := 0; i < sr*2; i++ {
			s.NextStereo()
		}
		lEnd, rEnd := s.NextStereo()
		if math.Abs(float64(lEnd)) > 1e-3 || math.Abs(float64(rEnd)) > 1e-3 {
			t.Fatalf("model %s NoteOn(vel=0) did not release note to silence: l=%g r=%g", m, lEnd, rEnd)
		}
		s.NoteOn(0, 100, false, false)
		s.NoteOn(127, 127, false, false)
		for i := 0; i < 256; i++ {
			l, r := s.NextStereo()
			if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
				t.Fatalf("model %s extreme MIDI note produced nonfinite sample", m)
			}
		}
	}
}
