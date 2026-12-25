//go:build !tinygo

package solo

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

func isSubnormal64(x float64) bool {
	bits := math.Float64bits(x)
	return bits&0x7ff0000000000000 == 0 && bits&0x7fffffffffffffff != 0
}

func measureRMSAndPeak(lBuf, rBuf []float32) (rms, peak float64) {
	sumSq := 0.0
	for i := range lBuf {
		l, r := float64(lBuf[i]), float64(rBuf[i])
		sumSq += 0.5 * (l*l + r*r)
		if a := math.Abs(l); a > peak {
			peak = a
		}
		if a := math.Abs(r); a > peak {
			peak = a
		}
	}
	if len(lBuf) > 0 {
		rms = math.Sqrt(sumSq / float64(len(lBuf)))
	}
	return rms, peak
}

func renderMono(s *Synth, frames int) []float64 {
	out := make([]float64, frames)
	for i := range frames {
		l, r := s.NextStereo()
		out[i] = 0.5 * (float64(l) + float64(r))
	}
	return out
}

// estimatePitchDFT finds the Hann-windowed DFT peak near expectedHz to < 0.1 cents.
func estimatePitchDFT(mono []float64, sampleRate, expectedHz float64) float64 {
	n := len(mono)
	win := make([]float64, n)
	for i := range n {
		w := 0.5 * (1.0 - detmath.Cos(2*math.Pi*float64(i)/float64(n-1)))
		win[i] = mono[i] * w
	}
	evalPow := func(fHz float64) float64 {
		step := 2 * math.Pi * fHz / sampleRate
		re, im := 0.0, 0.0
		for i := range n {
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
		if p := evalPow(f); p > bestP {
			bestP = p
			bestHz = f
		}
	}
	center := bestHz
	for c := -2.5; c <= 2.5; c += 0.1 {
		f := center * detmath.Exp2(c/1200.0)
		if p := evalPow(f); p > bestP {
			bestP = p
			bestHz = f
		}
	}
	return bestHz
}

// estimatePitchAutocorr measures fundamental via normalized autocorrelation + parabolic refinement.
func estimatePitchAutocorr(mono []float64, sampleRate, expectedHz float64) float64 {
	n := len(mono)
	expLag := sampleRate / expectedHz
	minLag := max(4, int(math.Floor(expLag*0.85)))
	maxLag := min(n/2, int(math.Ceil(expLag*1.15)))

	bestLag := minLag
	bestCorr := -1e30
	corr := make([]float64, maxLag+2)
	for lag := minLag - 1; lag <= maxLag+1; lag++ {
		if lag < 1 || lag >= n {
			continue
		}
		var dot, e1, e2 float64
		limit := n - lag
		for i := range limit {
			a, b := mono[i], mono[i+lag]
			dot += a * b
			e1 += a * a
			e2 += b * b
		}
		c := 0.0
		if e1 > 1e-18 && e2 > 1e-18 {
			c = dot / math.Sqrt(e1*e2)
		}
		corr[lag] = c
		if lag >= minLag && lag <= maxLag && c > bestCorr {
			bestCorr = c
			bestLag = lag
		}
	}
	refined := float64(bestLag)
	if bestLag > minLag && bestLag < maxLag {
		y0, y1, y2 := corr[bestLag-1], corr[bestLag], corr[bestLag+1]
		denom := y0 - 2*y1 + y2
		if math.Abs(denom) > 1e-12 {
			delta := 0.5 * (y0 - y2) / denom
			if delta > -1 && delta < 1 {
				refined += delta
			}
		}
	}
	return sampleRate / refined
}

func spectralCentroidHz(mono []float64, sampleRate float64) (magCentroid, powCentroid float64) {
	n := len(mono)
	win := make([]float64, n)
	for i := range n {
		w := 0.5 * (1.0 - detmath.Cos(2*math.Pi*float64(i)/float64(n-1)))
		win[i] = mono[i] * w
	}
	var magNum, magDen, powNum, powDen float64
	kMin := max(1, int(55.0*float64(n)/sampleRate))
	kMax := min(n/2-1, int(10000.0*float64(n)/sampleRate))
	for k := kMin; k <= kMax; k += 2 {
		hz := float64(k) * sampleRate / float64(n)
		step := 2 * math.Pi * float64(k) / float64(n)
		re, im := 0.0, 0.0
		for i := 0; i < n; i += 2 {
			s, c := detmath.Sincos(step * float64(i))
			re += win[i] * c
			im -= win[i] * s
		}
		p := re*re + im*im
		m := math.Sqrt(p)
		magNum += hz * m
		magDen += m
		powNum += hz * p
		powDen += p
	}
	if magDen > 0 {
		magCentroid = magNum / magDen
	}
	if powDen > 0 {
		powCentroid = powNum / powDen
	}
	return magCentroid, powCentroid
}

func bandEnergy(mono []float64, sampleRate, loHz, hiHz float64) float64 {
	n := len(mono)
	win := make([]float64, n)
	for i := range n {
		w := 0.5 * (1.0 - detmath.Cos(2*math.Pi*float64(i)/float64(n-1)))
		win[i] = mono[i] * w
	}
	kMin := max(1, int(loHz*float64(n)/sampleRate))
	kMax := min(n/2-1, int(hiHz*float64(n)/sampleRate))
	energy := 0.0
	for k := kMin; k <= kMax; k++ {
		step := 2 * math.Pi * float64(k) / float64(n)
		re, im := 0.0, 0.0
		for i := 0; i < n; i += 2 {
			s, c := detmath.Sincos(step * float64(i))
			re += win[i] * c
			im -= win[i] * s
		}
		energy += re*re + im*im
	}
	return energy
}

func TestModelsNamesParsingAndValidation(t *testing.T) {
	if !Enabled {
		t.Fatal("expected Enabled=true on !tinygo build")
	}
	if MaxVoices != 8 {
		t.Fatalf("MaxVoices = %d, want 8", MaxVoices)
	}
	if ModelCount != 7 {
		t.Fatalf("ModelCount = %d, want 7", ModelCount)
	}
	wantNames := []string{"violin", "cello", "erhu", "mandolin", "koto", "oud", "sitar"}
	for i, want := range wantNames {
		m := Model(i)
		if got := m.String(); got != want {
			t.Fatalf("Model(%d).String() = %q, want %q", i, got, want)
		}
		if ModelNames[i] != want {
			t.Fatalf("ModelNames[%d] = %q, want %q", i, ModelNames[i], want)
		}
		parsed, ok := ParseModel(want)
		if !ok || parsed != m {
			t.Fatalf("ParseModel(%q) = (%v, %v), want (%v, true)", want, parsed, ok, m)
		}
	}
	if _, ok := ParseModel("banjo"); ok {
		t.Fatal("ParseModel accepted unknown model name")
	}
	if got := ModelCount.String(); got != "unknown" {
		t.Fatalf("out-of-range Model.String() = %q, want \"unknown\"", got)
	}

	def := DefaultParams()
	if def.Model != ModelViolin || def.Tone != 0.55 || def.Body != 0.55 || def.Vibrato != 0.45 ||
		def.Expression != 0.5 || def.Width != 0.35 || def.GlideMs != 35 {
		t.Fatalf("DefaultParams mismatch: %+v", def)
	}
	if err := def.Validate(); err != nil {
		t.Fatalf("DefaultParams().Validate() failed: %v", err)
	}

	if _, err := New(4000, 1, def); err == nil {
		t.Fatal("New accepted sampleRate=4000")
	}
	if _, err := New(250000, 1, def); err == nil {
		t.Fatal("New accepted sampleRate=250000")
	}

	badCases := []func(*Params){
		func(p *Params) { p.Model = ModelCount },
		func(p *Params) { p.Tone = -0.01 },
		func(p *Params) { p.Tone = 1.01 },
		func(p *Params) { p.Body = math.NaN() },
		func(p *Params) { p.Vibrato = math.Inf(1) },
		func(p *Params) { p.Expression = -0.5 },
		func(p *Params) { p.Width = 1.5 },
		func(p *Params) { p.GlideMs = -1 },
		func(p *Params) { p.GlideMs = 400.1 },
		func(p *Params) { p.GlideMs = math.NaN() },
	}
	s, err := New(48000, 1, def)
	if err != nil {
		t.Fatal(err)
	}
	for i, mutate := range badCases {
		p := DefaultParams()
		mutate(&p)
		if err := p.Validate(); err == nil {
			t.Fatalf("bad case %d validated unexpectedly: %+v", i, p)
		}
		if _, err := New(48000, 1, p); err == nil {
			t.Fatalf("bad case %d accepted by New: %+v", i, p)
		}
		if err := s.SetParams(p); err == nil {
			t.Fatalf("bad case %d accepted by SetParams: %+v", i, p)
		}
	}
}

func TestAllModelsDeterminismResetHeadroomAndZeroAllocs(t *testing.T) {
	const sr = 48000
	const totalFrames = 24000 // 500 ms

	repNotes := [ModelCount]int{
		ModelViolin:   69, // A4 (440 Hz)
		ModelCello:    48, // C3 (130.8 Hz)
		ModelErhu:     69, // A4 (440 Hz)
		ModelMandolin: 69, // A4 (440 Hz)
		ModelKoto:     60, // C4 (261.6 Hz)
		ModelOud:      50, // D3 (146.8 Hz)
		ModelSitar:    60, // C4 (261.6 Hz)
	}

	for m := Model(0); m < ModelCount; m++ {
		p := DefaultParams()
		p.Model = m
		note := repNotes[m]

		render := func(s *Synth) ([]float32, []float32, float64) {
			lBuf := make([]float32, totalFrames)
			rBuf := make([]float32, totalFrames)
			s.NoteOn(note, 100, false, false)
			var dcSum float64
			for i := range totalFrames {
				l, r := s.NextStereo()
				fl, fr := float64(l), float64(r)
				if math.IsNaN(fl) || math.IsInf(fl, 0) || math.IsNaN(fr) || math.IsInf(fr, 0) {
					t.Fatalf("model %s frame %d nonfinite (%v, %v)", m, i, l, r)
				}
				if subnormal.Enabled && (subnormal.Is(l) || subnormal.Is(r)) {
					t.Fatalf("model %s frame %d subnormal (%v, %v)", m, i, l, r)
				}
				lBuf[i], rBuf[i] = l, r
				dcSum += 0.5 * (fl + fr)
			}
			return lBuf, rBuf, math.Abs(dcSum / float64(totalFrames))
		}

		s1, err := New(sr, 0x13579bdf, p)
		if err != nil {
			t.Fatalf("New(%s): %v", m, err)
		}
		s2, err := New(sr, 0x13579bdf, p)
		if err != nil {
			t.Fatalf("New(%s): %v", m, err)
		}
		l1, r1, dcMean := render(s1)
		l2, r2, _ := render(s2)
		for i := range l1 {
			if math.Float32bits(l1[i]) != math.Float32bits(l2[i]) || math.Float32bits(r1[i]) != math.Float32bits(r2[i]) {
				t.Fatalf("model %s not bit-deterministic at frame %d", m, i)
			}
		}

		// Reset() after activity produces bit-identical replay.
		s1.NoteOn(note+4, 120, false, true)
		s1.SetPitchBend(150)
		s1.SetPressure(0.9)
		for range 4000 {
			s1.NextStereo()
		}
		s1.Reset()
		l3, r3, _ := render(s1)
		for i := range l1 {
			if math.Float32bits(l1[i]) != math.Float32bits(l3[i]) || math.Float32bits(r1[i]) != math.Float32bits(r3[i]) {
				t.Fatalf("model %s Reset() mismatch at frame %d", m, i)
			}
		}

		// Measure musical RMS headroom:
		// Bowed: steady sustain (150..500 ms); Plucked: full 0..500 ms body ring.
		start := 0
		if m.isBowed() {
			start = 7200
		}
		rms, peak := measureRMSAndPeak(l1[start:], r1[start:])
		db := dbfs(rms)
		t.Logf("model %-9s note=%2d RMS=%.2f dBFS peak=%.4f dcMean=%.6f", m, note, db, peak, dcMean)

		if db < -21.2 || db > -17.8 {
			t.Errorf("model %s single-note RMS %.2f dBFS outside target [-21.2, -17.8]", m, db)
		}
		if peak >= 0.90 {
			t.Errorf("model %s single-note peak %.4f >= 0.90", m, peak)
		}
		if dcMean > 1.5e-3 {
			t.Errorf("model %s DC offset %.6f > 1.5e-3", m, dcMean)
		}

		// Zero heap allocations on every hot-path method.
		sAlloc, _ := New(sr, 7, p)
		sAlloc.NoteOn(note, 96, false, false)
		if allocs := testing.AllocsPerRun(500, func() { sAlloc.NextStereo() }); allocs != 0 {
			t.Fatalf("model %s NextStereo allocated %g", m, allocs)
		}
		if allocs := testing.AllocsPerRun(100, func() { sAlloc.NoteOn(note, 96, false, false) }); allocs != 0 {
			t.Fatalf("model %s NoteOn allocated %g", m, allocs)
		}
		if allocs := testing.AllocsPerRun(100, func() { sAlloc.NoteOn(note+2, 96, true, false) }); allocs != 0 {
			t.Fatalf("model %s NoteOn(slide) allocated %g", m, allocs)
		}
		if allocs := testing.AllocsPerRun(100, func() { sAlloc.NoteOff(note + 2) }); allocs != 0 {
			t.Fatalf("model %s NoteOff allocated %g", m, allocs)
		}
		if allocs := testing.AllocsPerRun(100, func() { sAlloc.AllNotesOff() }); allocs != 0 {
			t.Fatalf("model %s AllNotesOff allocated %g", m, allocs)
		}
		if allocs := testing.AllocsPerRun(100, func() { _ = sAlloc.SetParams(p) }); allocs != 0 {
			t.Fatalf("model %s SetParams allocated %g", m, allocs)
		}
		if allocs := testing.AllocsPerRun(100, func() { sAlloc.SetPressure(0.7) }); allocs != 0 {
			t.Fatalf("model %s SetPressure allocated %g", m, allocs)
		}
		if allocs := testing.AllocsPerRun(100, func() { sAlloc.SetPitchBend(50) }); allocs != 0 {
			t.Fatalf("model %s SetPitchBend allocated %g", m, allocs)
		}
	}
}

func TestExactTuningAcrossRegistersAndSampleRates(t *testing.T) {
	type regCase struct {
		model Model
		notes []int
	}
	cases := []regCase{
		{ModelCello, []int{36, 43, 48, 57, 69}},      // C2..A4
		{ModelViolin, []int{55, 62, 69, 76, 84, 88}}, // G3..E6
		{ModelErhu, []int{62, 69, 74, 81}},           // D4..A5
		{ModelOud, []int{36, 43, 50, 57, 67}},        // C2..G4
		{ModelKoto, []int{48, 55, 60, 67, 72}},       // C3..C5
		{ModelSitar, []int{48, 55, 60, 67, 72}},      // C3..C5
		{ModelMandolin, []int{55, 62, 69, 76}},       // G3..E5
	}

	for _, sr := range []int{44100, 48000, 96000} {
		for _, tc := range cases {
			for _, midi := range tc.notes {
				p := DefaultParams()
				p.Model = tc.model
				p.Vibrato = 0.0
				p.Width = 0.0
				p.Expression = 0.35
				s, err := New(sr, 42, p)
				if err != nil {
					t.Fatalf("New(%d, %s): %v", sr, tc.model, err)
				}
				s.NoteOn(midi, 105, false, false)

				// Skip attack transient (~100 ms), then capture ~170 ms window.
				skip := int(0.100 * float64(sr))
				winLen := int(0.170 * float64(sr))
				for range skip {
					s.NextStereo()
				}
				mono := renderMono(s, winLen)
				wantHz := midiToHz(float64(midi))
				dftHz := estimatePitchDFT(mono, float64(sr), wantHz)
				dftCents := 1200.0 * detmath.Log2(dftHz/wantHz)

				// Also cross-check with autocorrelation on lower/mid notes at 48 kHz.
				if sr == 48000 && midi <= 76 {
					acHz := estimatePitchAutocorr(mono, float64(sr), wantHz)
					acCents := 1200.0 * detmath.Log2(acHz/wantHz)
					if math.Abs(acCents) > 2.5 {
						t.Errorf("sr=%d %-8s MIDI=%2d autocorr err=%+.2f cents (want <= 2.5)", sr, tc.model, midi, acCents)
					}
				}
				if math.Abs(dftCents) > 2.5 {
					t.Errorf("sr=%d %-8s MIDI=%2d (%.2f Hz): got %.2f Hz (%+.2f cents > +-2.5)",
						sr, tc.model, midi, wantHz, dftHz, dftCents)
				}
			}
		}
		t.Logf("sr=%d: all 7 models passed +-2.5 cent tuning across full musical registers", sr)
	}
}

func TestUpperRegisterAliasFree(t *testing.T) {
	const sr = 48000
	const winN = 4096

	for m := Model(0); m < ModelCount; m++ {
		notes := []int{72, 76, 81} // C5 (523 Hz), E5 (659 Hz), A5 (880 Hz)
		if m == ModelViolin {
			notes = append(notes, 88) // E6 (1318.5 Hz)
		}
		for _, note := range notes {
			p := DefaultParams()
			p.Model = m
			p.Tone = 1.0
			p.Expression = 1.0
			p.Vibrato = 0.0
			p.Width = 0.0
			s, err := New(sr, 707, p)
			if err != nil {
				t.Fatal(err)
			}
			s.SetPressure(1.0)
			s.NoteOn(note, 127, false, true)

			// Skip attack transient (bow bite / plectrum click): 180 ms for bowed, 60 ms for plucked.
			skip := int(0.180 * sr)
			if !m.isBowed() {
				skip = int(0.060 * sr)
			}
			for range skip {
				s.NextStereo()
			}
			win := make([]float64, winN)
			for i := range winN {
				l, r := s.NextStereo()
				h := 0.5 * (1.0 - detmath.Cos(2*math.Pi*float64(i)/float64(winN-1)))
				win[i] = 0.5 * (float64(l) + float64(r)) * h
			}

			f0 := midiToHz(float64(note))
			harmPow, aliasPow := 0.0, 0.0
			srF := float64(sr)
			kMin := int(100.0 * float64(winN) / srF)
			kMax := int(20000.0 * float64(winN) / srF)
			for k := kMin; k <= kMax; k++ {
				hz := float64(k) * srF / float64(winN)
				step := 2 * math.Pi * float64(k) / float64(winN)
				re, im := 0.0, 0.0
				for i := range winN {
					sn, cs := detmath.Sincos(step * float64(i))
					re += win[i] * cs
					im -= win[i] * sn
				}
				pow := re*re + im*im
				nearestHarm := math.Round(hz / f0)
				if nearestHarm >= 1 && math.Abs(hz-nearestHarm*f0) <= 55.0 {
					harmPow += pow
				} else {
					aliasPow += pow
				}
			}
			ratioDB := 10.0 * detmath.Log10((aliasPow+1e-24)/(harmPow+1e-24))
			t.Logf("model %-8s MIDI=%2d (%.0f Hz) hot alias/harm = %.1f dB", m, note, f0, ratioDB)
			if ratioDB > -48.0 {
				t.Fatalf("model %s MIDI=%d upper-register alias/harmonic %.1f dB > -48.0 dB", m, note, ratioDB)
			}
		}
	}
}

func TestAcousticCharacterBowedAndWorldModels(t *testing.T) {
	const sr = 48000

	renderSteady := func(m Model, note int, expr, body, pressure float64, skipMs int) []float64 {
		p := DefaultParams()
		p.Model = m
		p.Expression = expr
		p.Body = body
		p.Vibrato = 0.0
		p.Width = 0.0
		s, err := New(sr, 101, p)
		if err != nil {
			t.Fatal(err)
		}
		s.SetPressure(pressure)
		s.NoteOn(note, 104, false, false)
		for range int(float64(skipMs) * 0.001 * sr) {
			s.NextStereo()
		}
		return renderMono(s, 4096)
	}

	// 1. Bowed comparison at D4 (MIDI 62, 293.66 Hz):
	//    - Cello warmest (lowest centroid, highest 90-550 Hz body warmth).
	//    - Violin brighter Cremonese balance than Cello.
	//    - Erhu strongest snakeskin formant share at ~850 Hz (700-1050) + ~2.2 kHz (1850-2550).
	cello := renderSteady(ModelCello, 62, 0.5, 0.55, 0.55, 160)
	violin := renderSteady(ModelViolin, 62, 0.5, 0.55, 0.55, 160)
	erhu := renderSteady(ModelErhu, 62, 0.5, 0.55, 0.55, 160)

	cMag, _ := spectralCentroidHz(cello, sr)
	vMag, _ := spectralCentroidHz(violin, sr)
	eMag, _ := spectralCentroidHz(erhu, sr)

	snakeskinShare := func(buf []float64) float64 {
		form := bandEnergy(buf, sr, 700, 1080) + bandEnergy(buf, sr, 1850, 2600)
		tot := bandEnergy(buf, sr, 100, 6500) + 1e-18
		return form / tot
	}
	cSnake := snakeskinShare(cello)
	vSnake := snakeskinShare(violin)
	eSnake := snakeskinShare(erhu)

	t.Logf("Bowed D4 centroids: cello=%.0f Hz violin=%.0f Hz erhu=%.0f Hz", cMag, vMag, eMag)
	t.Logf("Bowed D4 erhu-formant (850+2.2k) share: cello=%.3f violin=%.3f erhu=%.3f", cSnake, vSnake, eSnake)

	if !(cMag < vMag*0.85) {
		t.Fatalf("expected cello (%.0f Hz) markedly warmer than violin (%.0f Hz)", cMag, vMag)
	}
	if !(eSnake > vSnake*1.35 && eSnake > cSnake*2.0 && eSnake > 0.35) {
		t.Fatalf("erhu snakeskin formant signature too weak: erhu=%.3f violin=%.3f cello=%.3f", eSnake, vSnake, cSnake)
	}

	// 2. Dynamic SetPressure crescendo on Violin: increases BOTH RMS and brightness.
	vSoft := renderSteady(ModelViolin, 69, 0.5, 0.55, 0.10, 180)
	vLoud := renderSteady(ModelViolin, 69, 0.5, 0.55, 0.95, 180)
	rmsOf := func(x []float64) float64 {
		s := 0.0
		for _, v := range x {
			s += v * v
		}
		return math.Sqrt(s / float64(len(x)))
	}
	vSoftRMS, vLoudRMS := rmsOf(vSoft), rmsOf(vLoud)
	vSoftC, _ := spectralCentroidHz(vSoft, sr)
	vLoudC, _ := spectralCentroidHz(vLoud, sr)
	t.Logf("Violin pressure crescendo: p=0.10 rms=%.4f cent=%.0f Hz | p=0.95 rms=%.4f cent=%.0f Hz", vSoftRMS, vSoftC, vLoudRMS, vLoudC)
	if !(vLoudRMS > vSoftRMS*2.1) {
		t.Fatalf("violin SetPressure did not create expressive crescendo: soft=%.4f loud=%.4f", vSoftRMS, vLoudRMS)
	}
	if !(vLoudC > vSoftC*1.18) {
		t.Fatalf("violin SetPressure did not open bow brilliance: soft=%.0f Hz loud=%.0f Hz", vSoftC, vLoudC)
	}

	// 3. Bowed Expression bow-bite attack transient on Violin.
	bowAttackRMS := func(expr float64) float64 {
		p := DefaultParams()
		p.Model = ModelViolin
		p.Expression = expr
		p.Width = 0
		s, _ := New(sr, 55, p)
		s.NoteOn(69, 115, false, true)
		buf := renderMono(s, int(0.030*sr)) // first 30 ms bow bite
		return rmsOf(buf)
	}
	bDry := bowAttackRMS(0.0)
	bBite := bowAttackRMS(1.0)
	t.Logf("Violin bow-bite 30ms attack RMS: expr=0=%.5f expr=1=%.5f", bDry, bBite)
	if !(bBite > bDry*1.08) {
		t.Fatalf("violin Expression did not strengthen bow-bite transient: dry=%.5f bite=%.5f", bDry, bBite)
	}

	// 4. World plucked comparison at G3 (MIDI 55, 196 Hz):
	//    - Oud warmest/darkest (lowest centroid).
	//    - Mandolin and Koto brighter than Oud.
	//    - Sitar jawari shimmer responds strongly to Expression in 1.5-4.5 kHz band.
	oud := renderSteady(ModelOud, 55, 0.5, 0.55, 0.5, 25)
	koto := renderSteady(ModelKoto, 55, 0.5, 0.55, 0.5, 25)
	mandolin := renderSteady(ModelMandolin, 55, 0.5, 0.55, 0.5, 25)

	oudC, _ := spectralCentroidHz(oud, sr)
	kotoC, _ := spectralCentroidHz(koto, sr)
	mandC, _ := spectralCentroidHz(mandolin, sr)
	t.Logf("World G3 centroids: oud=%.0f Hz koto=%.0f Hz mandolin=%.0f Hz", oudC, kotoC, mandC)
	if !(oudC < kotoC*0.78 && oudC < mandC*0.75) {
		t.Fatalf("expected oud (%.0f Hz) markedly warmer than koto (%.0f Hz) and mandolin (%.0f Hz)", oudC, kotoC, mandC)
	}

	// Sitar jawari harmonic shimmer vs Expression (on C3=48, 130.8 Hz and G3=55, 196 Hz).
	sitLow := renderSteady(ModelSitar, 55, 0.02, 0.55, 0.5, 35)
	sitHigh := renderSteady(ModelSitar, 55, 0.98, 0.55, 0.5, 35)
	jawLow := bandEnergy(sitLow, sr, 1400, 4800) / (bandEnergy(sitLow, sr, 120, 4800) + 1e-18)
	jawHigh := bandEnergy(sitHigh, sr, 1400, 4800) / (bandEnergy(sitHigh, sr, 120, 4800) + 1e-18)
	t.Logf("Sitar G3 jawari (1.4-4.8 kHz) share: expr=0.02=%.3f expr=0.98=%.3f", jawLow, jawHigh)
	if !(jawHigh > jawLow*1.35) {
		t.Fatalf("sitar Expression did not strongly boost jawari harmonic shimmer: low=%.3f high=%.3f", jawLow, jawHigh)
	}

	// Mandolin double-course chorus beating vs single-course Koto at E5 (659 Hz -> ~2.3 Hz pair beat).
	measureEnvelopeMod := func(m Model) float64 {
		p := DefaultParams()
		p.Model = m
		p.Vibrato = 0.0
		p.Width = 0.0
		s, _ := New(sr, 77, p)
		s.NoteOn(76, 108, false, false) // E5: 6 cents pair beat = ~2.29 Hz (~436 ms cycle)
		for range int(0.04 * sr) {
			s.NextStereo()
		}
		// Compute RMS across 24 consecutive 25 ms blocks (600 ms total) normalized by linear decay trend.
		const blocks = 24
		const bLen = int(0.025 * sr)
		env := make([]float64, blocks)
		for b := range blocks {
			buf := renderMono(s, bLen)
			env[b] = math.Log(rmsOf(buf) + 1e-9)
		}
		// Remove linear log-decay slope to isolate periodic beating modulation.
		slope := (env[blocks-1] - env[0]) / float64(blocks-1)
		var sumSq float64
		for b := range blocks {
			detrend := env[b] - (env[0] + slope*float64(b))
			sumSq += detrend * detrend
		}
		return math.Sqrt(sumSq / float64(blocks))
	}
	kotoMod := measureEnvelopeMod(ModelKoto)
	mandMod := measureEnvelopeMod(ModelMandolin)
	t.Logf("Double-course chorus envelope ripple at E5: koto=%.4f mandolin=%.4f", kotoMod, mandMod)
	if !(mandMod > kotoMod*2.5) {
		t.Fatalf("mandolin double-course chorus beating too weak vs single-course koto: koto=%.4f mandolin=%.4f", kotoMod, mandMod)
	}

	// Body resonance parameter sweep on Koto (hollow paulownia box).
	kotoBodyLow := rmsOf(renderSteady(ModelKoto, 55, 0.5, 0.0, 0.5, 15))
	kotoBodyHigh := rmsOf(renderSteady(ModelKoto, 55, 0.5, 1.0, 0.5, 15))
	t.Logf("Koto Body sweep: body=0 rms=%.5f body=1 rms=%.5f", kotoBodyLow, kotoBodyHigh)
	if !(kotoBodyHigh > kotoBodyLow*1.15) {
		t.Fatalf("Body control did not enrich koto paulownia resonance: low=%.5f high=%.5f", kotoBodyLow, kotoBodyHigh)
	}
}

func TestVibratoPortamentoMeendAndPitchBend(t *testing.T) {
	const sr = 48000

	// 1. Delayed human vibrato on Violin (silent during onset, rich after 420 ms) and Sitar finger vibrato.
	measureVibSwing := func(m Model, midi int, vib float64) (earlySwing, lateSwing float64) {
		p := DefaultParams()
		p.Model = m
		p.Vibrato = vib
		p.Width = 0.0
		p.Expression = 0.35
		s, _ := New(sr, 19, p)
		s.NoteOn(midi, 104, false, false)

		wantHz := midiToHz(float64(midi))
		measureBlock := func(windows int) float64 {
			const wLen = 1600 // 33 ms
			lo, hi := 1e9, 0.0
			for range windows {
				buf := renderMono(s, wLen)
				f := estimatePitchDFT(buf, sr, wantHz)
				if f < lo {
					lo = f
				}
				if f > hi {
					hi = f
				}
			}
			return 1200.0 * detmath.Log2(hi/lo)
		}

		// Early onset (35..135 ms): vibrato must still be delayed/clean.
		for range int(0.035 * sr) {
			s.NextStereo()
		}
		earlySwing = measureBlock(3)

		// Advance to 450 ms, then measure 12 windows (~400 ms > 2 vibrato cycles).
		for range int(0.315 * sr) {
			s.NextStereo()
		}
		lateSwing = measureBlock(12)
		return earlySwing, lateSwing
	}

	_, vOff := measureVibSwing(ModelViolin, 69, 0.0)
	vEarly, vOn := measureVibSwing(ModelViolin, 69, 0.85)
	t.Logf("Violin vibrato swing: off=%.2fc onEarly=%.2fc onLate=%.2fc", vOff, vEarly, vOn)
	if !(vOn > vOff+20.0) {
		t.Fatalf("violin vibrato swing too weak: off=%.2fc on=%.2fc", vOff, vOn)
	}
	if vEarly > 8.0 {
		t.Fatalf("violin vibrato did not delay onset cleanly: early=%.2fc", vEarly)
	}

	_, sOff := measureVibSwing(ModelSitar, 60, 0.0)
	_, sOn := measureVibSwing(ModelSitar, 60, 0.85)
	t.Logf("Sitar finger vibrato swing: off=%.2fc on=%.2fc", sOff, sOn)
	if !(sOn > sOff+12.0) {
		t.Fatalf("sitar finger vibrato too weak: off=%.2fc on=%.2fc", sOff, sOn)
	}

	// 2. Smooth portamento / meend legato slide on Violin, Erhu, Oud, and Sitar.
	for _, tc := range []struct {
		model    Model
		fromMidi int
		toMidi   int
	}{
		{ModelViolin, 67, 74}, // G4 -> D5
		{ModelErhu, 62, 69},   // D4 -> A4
		{ModelOud, 50, 57},    // D3 -> A3
		{ModelSitar, 60, 67},  // C4 -> G4 (meend)
	} {
		p := DefaultParams()
		p.Model = tc.model
		p.Vibrato = 0.0
		p.Width = 0.0
		p.GlideMs = 110
		s, err := New(sr, 23, p)
		if err != nil {
			t.Fatal(err)
		}
		s.NoteOn(tc.fromMidi, 104, false, false)
		var prevL, prevR float32
		for range int(0.160 * sr) {
			prevL, prevR = s.NextStereo()
		}
		s.NoteOn(tc.toMidi, 104, true, false)

		maxJump := 0.0
		const glideFrames = 14400 // 300 ms
		buf := make([]float64, glideFrames)
		for i := range glideFrames {
			l, r := s.NextStereo()
			if i < 64 {
				d := max(math.Abs(float64(l-prevL)), math.Abs(float64(r-prevR)))
				if d > maxJump {
					maxJump = d
				}
			}
			prevL, prevR = l, r
			buf[i] = 0.5 * (float64(l) + float64(r))
		}

		fromHz := midiToHz(float64(tc.fromMidi))
		toHz := midiToHz(float64(tc.toMidi))
		midHz := estimatePitchDFT(buf[int(0.015*sr):int(0.065*sr)], sr, math.Sqrt(fromHz*toHz))
		endHz := estimatePitchDFT(buf[int(0.180*sr):int(0.295*sr)], sr, toHz)
		endErr := math.Abs(1200.0 * detmath.Log2(endHz/toHz))
		t.Logf("%-7s slide %d->%d: maxJump=%.4f mid=%.1f Hz end=%.2f Hz (err=%.2fc)",
			tc.model, tc.fromMidi, tc.toMidi, maxJump, midHz, endHz, endErr)

		if maxJump > 0.12 {
			t.Fatalf("%s slide clicked: maxJump=%.4f", tc.model, maxJump)
		}
		if !(midHz > fromHz*1.04 && midHz < toHz*0.96) {
			t.Fatalf("%s slide did not pass smoothly through intermediate pitch: mid=%.1f Hz (from %.1f to %.1f)",
				tc.model, midHz, fromHz, toHz)
		}
		if endErr > 2.5 {
			t.Fatalf("%s slide settled err=%.2fc > 2.5c", tc.model, endErr)
		}
	}

	// 3. SetPitchBend accuracy (+200 cents and -200 cents) on Violin and Koto.
	for _, m := range []Model{ModelViolin, ModelKoto} {
		for _, bendCents := range []float64{+200.0, -200.0} {
			p := DefaultParams()
			p.Model = m
			p.Vibrato = 0.0
			p.Width = 0.0
			s, _ := New(sr, 31, p)
			s.NoteOn(62, 104, false, false) // D4
			for range int(0.080 * sr) {
				s.NextStereo()
			}
			s.SetPitchBend(bendCents)
			for range int(0.060 * sr) {
				s.NextStereo()
			}
			buf := renderMono(s, 6144)
			wantHz := midiToHz(62.0 + bendCents/100.0)
			gotHz := estimatePitchDFT(buf, sr, wantHz)
			errC := math.Abs(1200.0 * detmath.Log2(gotHz/wantHz))
			t.Logf("%-7s PitchBend %+.0fc: got=%.2f Hz want=%.2f Hz (err=%.2fc)", m, bendCents, gotHz, wantHz, errC)
			if errC > 2.5 {
				t.Fatalf("%s PitchBend %+.0fc error %.2fc > 2.5c", m, bendCents, errC)
			}
		}
	}
}

func TestStereoWidthPolyphonyHeadroomAndVoiceStealing(t *testing.T) {
	const sr = 48000

	// 1. Width == 0 must be strictly bit-identical mono (L == R) across ALL 7 models.
	for m := Model(0); m < ModelCount; m++ {
		p := DefaultParams()
		p.Model = m
		p.Width = 0.0
		s, err := New(sr, 44, p)
		if err != nil {
			t.Fatal(err)
		}
		s.NoteOn(60, 104, false, false)
		s.NoteOn(67, 100, false, false)
		for i := range 8000 {
			l, r := s.NextStereo()
			if math.Float32bits(l) != math.Float32bits(r) {
				t.Fatalf("model %s Width=0 frame %d not bit-identical mono: l=%g r=%g", m, i, l, r)
			}
		}

		// Width == 0.85 must produce natural stereo chamber width.
		p.Width = 0.85
		sw, _ := New(sr, 44, p)
		sw.NoteOn(60, 104, false, false)
		sw.NoteOn(67, 100, false, false)
		var midE, sideE float64
		for range 12000 {
			l, r := sw.NextStereo()
			md := 0.5 * (float64(l) + float64(r))
			sd := 0.5 * (float64(l) - float64(r))
			midE += md * md
			sideE += sd * sd
		}
		sideDB := 10.0 * detmath.Log10((sideE+1e-24)/(midE+1e-24))
		t.Logf("model %-8s Width=0.85 side/mid = %.1f dB", m, sideDB)
		if sideDB < -28.0 || sideDB > -4.0 {
			t.Fatalf("model %s stereo width out of range: %.1f dB", m, sideDB)
		}
	}

	// 2. Polyphonic 8-voice chords + 12-note stealing flood on bowed (Violin) and world plucked (Mandolin, Koto).
	for _, m := range []Model{ModelViolin, ModelMandolin, ModelKoto} {
		p := DefaultParams()
		p.Model = m
		p.Width = 0.5
		s, err := New(sr, 88, p)
		if err != nil {
			t.Fatal(err)
		}
		chord := []int{55, 59, 62, 67, 71, 74, 79, 83} // 8-voice lush chord
		for _, n := range chord {
			s.NoteOn(n, 127, false, true)
		}
		var peak, maxStealStep float64
		var prevL, prevR float32
		for range 8000 {
			l, r := s.NextStereo()
			peak = max(peak, math.Abs(float64(l)), math.Abs(float64(r)))
			prevL, prevR = l, r
		}
		if peak >= 0.96 {
			t.Fatalf("model %s 8-voice chord peak %.4f >= 0.96", m, peak)
		}

		// Flood 12 extra notes to force voice stealing cleanly without clicks.
		for i := range 12 {
			n := 57 + (i*3)%28
			s.NoteOn(n, 120, false, false)
			for f := range 400 {
				l, r := s.NextStereo()
				if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
					t.Fatalf("model %s nonfinite on voice steal %d", m, i)
				}
				peak = max(peak, math.Abs(float64(l)), math.Abs(float64(r)))
				if f == 0 {
					step := max(math.Abs(float64(l-prevL)), math.Abs(float64(r-prevR)))
					if step > maxStealStep {
						maxStealStep = step
					}
				}
				prevL, prevR = l, r
			}
		}
		t.Logf("model %-8s 8-voice chord + 12 steals: peak=%.4f maxStealStep=%.5f", m, peak, maxStealStep)
		if peak >= 0.96 {
			t.Fatalf("model %s polyphonic flood peak %.4f >= 0.96", m, peak)
		}
		if maxStealStep > 0.22 {
			t.Fatalf("model %s voice steal clicked: step=%.4f", m, maxStealStep)
		}

		// NoteOff(-1) releases all voices cleanly to silence.
		s.NoteOff(-1)
		for range sr * 2 {
			s.NextStereo()
		}
		l, r := s.NextStereo()
		if math.Abs(float64(l)) > 1e-3 || math.Abs(float64(r)) > 1e-3 {
			t.Fatalf("model %s NoteOff(-1) did not decay to silence: l=%g r=%g", m, l, r)
		}
	}
}

func TestLiveSetParamsClickFreeSmoothing(t *testing.T) {
	const sr = 48000

	for _, m := range []Model{ModelViolin, ModelErhu, ModelMandolin, ModelSitar} {
		// Jump all continuous params aggressively mid-sustain (including Width 0.85 -> 0.0 -> 0.90).
		p := DefaultParams()
		p.Model = m
		p.Tone = 0.15
		p.Body = 0.15
		p.Vibrato = 0.0
		p.Expression = 0.10
		p.Width = 0.85

		s, err := New(sr, 909, p)
		if err != nil {
			t.Fatal(err)
		}
		s.NoteOn(62, 108, false, false)
		var prevL, prevR float32
		skip := 8000
		if !m.isBowed() {
			skip = 3000
		}
		for range skip {
			prevL, prevR = s.NextStereo()
		}

		steadyDelta := 0.0
		for range 1024 {
			l, r := s.NextStereo()
			d := max(math.Abs(float64(l-prevL)), math.Abs(float64(r-prevR)))
			if d > steadyDelta {
				steadyDelta = d
			}
			prevL, prevR = l, r
		}

		p.Tone = 0.95
		p.Body = 0.95
		p.Vibrato = 0.90
		p.Expression = 0.95
		p.Width = 0.0
		if err := s.SetParams(p); err != nil {
			t.Fatal(err)
		}
		s.SetPressure(0.95)
		s.SetPitchBend(120)

		jumpDelta := 0.0
		for range 32 {
			l, r := s.NextStereo()
			d := max(math.Abs(float64(l-prevL)), math.Abs(float64(r-prevR)))
			if d > jumpDelta {
				jumpDelta = d
			}
			prevL, prevR = l, r
		}
		t.Logf("live SetParams jump %-8s: steadyMaxStep=%.5f boundaryMaxStep=%.5f", m, steadyDelta, jumpDelta)
		if jumpDelta > max(0.025, steadyDelta*2.0) {
			t.Fatalf("model %s live SetParams clicked: steady=%.5f boundary=%.5f", m, steadyDelta, jumpDelta)
		}

		// Also verify NaN/Inf on SetPressure & SetPitchBend and velocity=0 NoteOn as NoteOff.
		s.SetPressure(math.NaN())
		s.SetPitchBend(math.Inf(-1))
		s.NoteOn(62, 0, false, false)
		for range 2000 {
			l, r := s.NextStereo()
			if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
				t.Fatalf("model %s nonfinite after NaN/Inf control call", m)
			}
		}
	}

	// Verify live model switching across bowed <-> plucked families while voices are sounding.
	p := DefaultParams()
	p.Model = ModelMandolin
	s, err := New(sr, 919, p)
	if err != nil {
		t.Fatal(err)
	}
	for _, nextModel := range []Model{ModelViolin, ModelSitar, ModelCello, ModelOud, ModelErhu, ModelKoto, ModelMandolin} {
		s.NoteOn(60, 100, false, false)
		for range 1200 {
			l, r := s.NextStereo()
			if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
				t.Fatalf("nonfinite during model switch pre-%s", nextModel)
			}
		}
		p.Model = nextModel
		if err := s.SetParams(p); err != nil {
			t.Fatalf("SetParams(%s) failed: %v", nextModel, err)
		}
	}
}

func assertNoInternalSubnormals(t *testing.T, m Model, s *Synth) {
	t.Helper()
	check64 := func(name string, x float64) {
		if isSubnormal64(x) {
			t.Fatalf("model %s leaked float64 subnormal in %s: %g", m, name, x)
		}
	}
	check64("toneSmooth", s.toneSmooth)
	check64("bodySmooth", s.bodySmooth)
	check64("vibSmooth", s.vibSmooth)
	check64("exprSmooth", s.exprSmooth)
	check64("widthSmooth", s.widthSmooth)
	check64("pressSmooth", s.pressSmooth)
	check64("bendSmooth", s.bendSmooth)
	check64("bodyPrev1L", s.bodyPrev1L)
	check64("bodyPrev2L", s.bodyPrev2L)
	check64("bodyPrev1R", s.bodyPrev1R)
	check64("bodyPrev2R", s.bodyPrev2R)
	check64("bodyHPL.z1", s.bodyHPL.z1)
	check64("bodyHPL.z2", s.bodyHPL.z2)
	check64("bodyHPR.z1", s.bodyHPR.z1)
	check64("bodyHPR.z2", s.bodyHPR.z2)
	check64("outLPL", s.outLPL)
	check64("outLPR", s.outLPR)
	check64("sideHPPrev", s.sideHPPrev)
	check64("sideHPOut", s.sideHPOut)
	check64("tailL", s.tailL)
	check64("tailR", s.tailR)
	check64("dc.inL", s.dc.inL)
	check64("dc.inR", s.dc.inR)
	check64("dc.outL", s.dc.outL)
	check64("dc.outR", s.dc.outR)

	for i := range bodyModeCount {
		check64("bodyL.y1", s.bodyL[i].y1)
		check64("bodyL.y2", s.bodyL[i].y2)
		check64("bodyR.y1", s.bodyR[i].y1)
		check64("bodyR.y2", s.bodyR[i].y2)
	}
	for i := range s.roomBuf {
		check64("roomBuf", s.roomBuf[i])
	}
	for i := range s.voices {
		v := &s.voices[i]
		check64("v.panL", v.panL)
		check64("v.panR", v.panR)
		check64("v.lastL", v.lastL)
		check64("v.lastR", v.lastR)
		check64("v.bow.env", v.bow.env)
		check64("v.bow.biteEnv", v.bow.biteEnv)
		check64("v.bow.scoopCents", v.bow.scoopCents)
		check64("v.bow.driftVal", v.bow.driftVal)
		check64("v.bow.velAmp", v.bow.velAmp)
		check64("v.bow.asymDCIn", v.bow.asymDCIn)
		check64("v.bow.asymDCOut", v.bow.asymDCOut)
		check64("v.bow.biteBP.y1", v.bow.biteBP.y1)
		check64("v.bow.biteBP.y2", v.bow.biteBP.y2)
		check64("v.bow.rosinBP.y1", v.bow.rosinBP.y1)
		check64("v.bow.rosinBP.y2", v.bow.rosinBP.y2)
		check64("v.world.loopLPA", v.world.loopLPA)
		check64("v.world.loopLPB", v.world.loopLPB)
		check64("v.world.apX1A", v.world.apX1A)
		check64("v.world.apY1A", v.world.apY1A)
		check64("v.world.apX1B", v.world.apX1B)
		check64("v.world.apY1B", v.world.apY1B)
		check64("v.world.jawariLP1.z1", v.world.jawariLP1.z1)
		check64("v.world.jawariLP1.z2", v.world.jawariLP1.z2)
		check64("v.world.jawariLP2.z1", v.world.jawariLP2.z1)
		check64("v.world.jawariLP2.z2", v.world.jawariLP2.z2)
		check64("v.world.jawariBP1.y1", v.world.jawariBP1.y1)
		check64("v.world.jawariBP1.y2", v.world.jawariBP1.y2)
		check64("v.world.jawariBP2.y1", v.world.jawariBP2.y1)
		check64("v.world.jawariBP2.y2", v.world.jawariBP2.y2)
		check64("v.world.jawariDCIn", v.world.jawariDCIn)
		check64("v.world.jawariDCOut", v.world.jawariDCOut)
		check64("v.world.jawariEnv", v.world.jawariEnv)
		check64("v.world.envPeak", v.world.envPeak)
		for k := range v.world.strA {
			if subnormal.Is(v.world.strA[k]) {
				t.Fatalf("model %s voice %d strA[%d] leaked float32 subnormal: %g", m, i, k, v.world.strA[k])
			}
			if subnormal.Is(v.world.strB[k]) {
				t.Fatalf("model %s voice %d strB[%d] leaked float32 subnormal: %g", m, i, k, v.world.strB[k])
			}
		}
	}
}

func TestLongSilentTailZeroFloat32AndFloat64Subnormals(t *testing.T) {
	const sr = 48000
	// Multiple of subnormal.SweepFrames (256) covering >= 4 seconds post-NoteOff.
	const tailFrames = ((sr*4)/subnormal.SweepFrames + 1) * subnormal.SweepFrames

	for m := Model(0); m < ModelCount; m++ {
		p := DefaultParams()
		p.Model = m
		p.Width = 0.65
		s, err := New(sr, 404+uint32(m), p)
		if err != nil {
			t.Fatal(err)
		}
		s.NoteOn(60, 108, false, true)
		s.NoteOn(67, 96, false, false)
		for i := range sr / 4 {
			l, r := s.NextStereo()
			if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
				t.Fatalf("model %s active frame %d nonfinite: l=%g r=%g", m, i, l, r)
			}
			if subnormal.Enabled && (subnormal.Is(l) || subnormal.Is(r)) {
				t.Fatalf("model %s active frame %d emitted subnormal float32: l=%g r=%g", m, i, l, r)
			}
		}

		// Release all voices and drive continuous targets toward 0 to exercise control-smoother decay too.
		s.NoteOff(-1)
		s.SetPressure(0)
		s.SetPitchBend(0)
		pZero := p
		pZero.Tone = 0
		pZero.Body = 0
		pZero.Vibrato = 0
		pZero.Expression = 0
		pZero.Width = 0
		if err := s.SetParams(pZero); err != nil {
			t.Fatal(err)
		}

		// Align to exact SweepFrames boundary at the end of the 4-second silent tail.
		rem := int(subnormal.SweepFrames - (s.frames % subnormal.SweepFrames))
		totalTail := tailFrames + rem
		for i := range totalTail {
			l, r := s.NextStereo()
			if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
				t.Fatalf("model %s post-NoteOff tail frame %d nonfinite: l=%g r=%g", m, i, l, r)
			}
			if subnormal.Enabled && (subnormal.Is(l) || subnormal.Is(r)) {
				t.Fatalf("model %s post-NoteOff tail frame %d emitted subnormal float32: l=%g r=%g", m, i, l, r)
			}
		}

		// White-box check: 0 float64/float32 subnormals anywhere inside Synth or voice buffers.
		if subnormal.Enabled {
			assertNoInternalSubnormals(t, m, s)
		}
	}
}

func TestWidthZeroClearsRoomDiffuserNoGhostBurst(t *testing.T) {
	const sr = 48000

	for _, m := range []Model{ModelViolin, ModelSitar, ModelMandolin} {
		p := DefaultParams()
		p.Model = m
		p.Width = 1.0
		s, err := New(sr, 731, p)
		if err != nil {
			t.Fatal(err)
		}

		// Play a hot note with Width=1.0 so roomBuf & sideHP fill with live signal.
		s.NoteOn(69, 127, false, true)
		for range int(0.150 * sr) {
			s.NextStereo()
		}

		// Automate Width -> 0 while holding long enough for widthSmooth to cross 1e-7 (~250 ms).
		p.Width = 0.0
		if err := s.SetParams(p); err != nil {
			t.Fatal(err)
		}
		for range int(0.300 * sr) {
			s.NextStereo()
		}
		// Must now be strictly bit-identical mono (L == R) with diffuser cleared.
		for i := range 256 {
			l, r := s.NextStereo()
			if math.Float32bits(l) != math.Float32bits(r) {
				t.Fatalf("model %s after live Width->0 settle frame %d not exact mono: l=%g r=%g", m, i, l, r)
			}
		}

		// Release note and let output drain to complete silence (3 seconds).
		s.NoteOff(-1)
		for range sr * 3 {
			s.NextStereo()
		}
		// Confirm silence before re-opening Width.
		for i := range 64 {
			l, r := s.NextStereo()
			if math.Abs(float64(l)) > 1e-6 || math.Abs(float64(r)) > 1e-6 {
				t.Fatalf("model %s did not reach silence before Width reopen at frame %d: l=%g r=%g", m, i, l, r)
			}
		}

		// Re-raise Width to 1.0 during silence: must emit ZERO stale ghost audio!
		p.Width = 1.0
		if err := s.SetParams(p); err != nil {
			t.Fatal(err)
		}
		var ghostPeak float64
		for range int(0.100 * sr) {
			l, r := s.NextStereo()
			ghostPeak = max(ghostPeak, math.Abs(float64(l)), math.Abs(float64(r)))
		}
		t.Logf("model %-8s Width 1->0->silence->1 ghost peak = %g", m, ghostPeak)
		if ghostPeak > 1e-6 {
			t.Fatalf("model %s emitted ghost burst %.6g when re-opening Width during silence", m, ghostPeak)
		}
	}
}

func TestScoredPitchBendCombinesWithWheel(t *testing.T) {
	const sr = 48000
	for _, model := range []Model{ModelViolin, ModelKoto} {
		p := DefaultParams()
		p.Model, p.Vibrato, p.Width, p.PitchBend = model, 0, 0, 3
		s, err := New(sr, 31, p)
		if err != nil {
			t.Fatal(err)
		}
		s.NoteOn(62, 104, false, false)
		s.SetPitchBend(-100)
		renderMono(s, sr/8)
		want := midiToHz(64)
		got := estimatePitchDFT(renderMono(s, sr/8), sr, want)
		if cents := 1200 * math.Log2(got/want); !(math.Abs(cents) < 3) {
			t.Fatalf("%v combined bend error %.2f cents", model, cents)
		}
		p.PitchBend = 24
		if err := s.SetParams(p); err != nil {
			t.Fatal(err)
		}
		s.SetPitchBend(1200)
		renderMono(s, sr/5)
		if math.Abs(s.bendSmooth-2400) > 0.001 {
			t.Fatalf("pitch limit %g", s.bendSmooth)
		}
		s.Reset()
		if s.bendSmooth != 2400 || s.bendTarget != 0 {
			t.Fatal("reset lost the score bend or retained the wheel")
		}
		for _, value := range []float64{24.01, -24.01, math.Inf(1), math.NaN()} {
			p.PitchBend = value
			if s.SetParams(p) == nil {
				t.Fatalf("accepted pitch_bend %g", value)
			}
		}
	}
}

func TestLiveGlideChangesAnActiveSlide(t *testing.T) {
	for _, model := range []Model{ModelCello, ModelSitar} {
		p := DefaultParams()
		p.Model, p.GlideMs = model, 400
		s, err := New(48000, 13, p)
		if err != nil {
			t.Fatal(err)
		}
		s.NoteOn(60, 95, false, false)
		renderMono(s, 4800)
		s.NoteOn(67, 95, true, false)
		renderMono(s, 960)
		v := &s.voices[0]
		if !(v.currentMidi > 60 && v.currentMidi < 65) {
			t.Fatalf("%v no glide: %g", model, v.currentMidi)
		}
		p.GlideMs = 8
		if err := s.SetParams(p); err != nil {
			t.Fatal(err)
		}
		renderMono(s, 960)
		if math.Abs(v.currentMidi-67) > 0.01 {
			t.Fatalf("%v live glide did not settle: %g", model, v.currentMidi)
		}
	}
}
