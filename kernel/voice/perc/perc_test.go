//go:build !tinygo

package perc

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

func isSubnormal64(x float64) bool {
	bits := math.Float64bits(x)
	return bits&0x7ff0000000000000 == 0 && bits&0x7fffffffffffffff != 0
}

func midiToHz(midi int) float64 {
	return 440.0 * detmath.Exp2((float64(midi)-69.0)/12.0)
}

func renderOrchMono(o *Orch, frames int) []float64 {
	out := make([]float64, frames)
	for i := range frames {
		l, r := o.NextStereo()
		out[i] = 0.5 * (float64(l) + float64(r))
	}
	return out
}

func rmsAndPeakOrch(o *Orch, frames int) (rms, peak float64) {
	var sumSq float64
	for range frames {
		l, r := o.NextStereo()
		fl, fr := float64(l), float64(r)
		m := 0.5 * (fl + fr)
		sumSq += m * m
		peak = max(peak, math.Abs(fl), math.Abs(fr))
	}
	return math.Sqrt(sumSq / float64(frames)), peak
}

func rmsAndPeakHand(h *HandPerc, frames int) (rms, peak float64) {
	var sumSq float64
	for range frames {
		l, r := h.NextStereo()
		fl, fr := float64(l), float64(r)
		m := 0.5 * (fl + fr)
		sumSq += m * m
		peak = max(peak, math.Abs(fl), math.Abs(fr))
	}
	return math.Sqrt(sumSq / float64(frames)), peak
}

// dftPeakNear measures the fundamental frequency peak within +/-30 cents of
// expectedHz using a Hann-windowed high-resolution DFT scan (0.25-cent grid).
func dftPeakNear(samples []float64, sr, expectedHz float64) float64 {
	n := len(samples)
	win := make([]float64, n)
	for i := range n {
		w := 0.5 * (1.0 - detmath.Cos(2*math.Pi*float64(i)/float64(n-1)))
		win[i] = samples[i] * w
	}
	bestHz := expectedHz
	bestMag := -1.0
	for step := -120; step <= 120; step++ {
		cents := float64(step) * 0.25
		hz := expectedHz * detmath.Exp2(cents/1200.0)
		w := 2 * math.Pi * hz / sr
		var re, im float64
		for i := range n {
			s, c := detmath.Sincos(w * float64(i))
			re += win[i] * c
			im -= win[i] * s
		}
		mag := re*re + im*im
		if mag > bestMag {
			bestMag = mag
			bestHz = hz
		}
	}
	return bestHz
}

// radix2FFT computes an exact in-place power-of-two FFT for test spectral analysis.
func radix2FFT(re, im []float64) {
	n := len(re)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			re[i], re[j] = re[j], re[i]
			im[i], im[j] = im[j], im[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		half := size >> 1
		step := -2 * math.Pi / float64(size)
		for start := 0; start < n; start += size {
			for k := range half {
				sn, cs := detmath.Sincos(step * float64(k))
				uRe, uIm := re[start+k], im[start+k]
				vRe, vIm := re[start+k+half], im[start+k+half]
				tRe := vRe*cs - vIm*sn
				tIm := vRe*sn + vIm*cs
				re[start+k] = uRe + tRe
				im[start+k] = uIm + tIm
				re[start+k+half] = uRe - tRe
				im[start+k+half] = uIm - tIm
			}
		}
	}
}

// spectralCentroid computes the exact power-weighted spectral centroid (Hz) over
// a Hann-windowed power-of-two buffer across [35 Hz, 0.45*sr].
func spectralCentroid(samples []float64, sr float64) float64 {
	n := 1
	for n<<1 <= len(samples) {
		n <<= 1
	}
	if n < 256 {
		return 0
	}
	re := make([]float64, n)
	im := make([]float64, n)
	for i := range n {
		w := 0.5 * (1.0 - detmath.Cos(2*math.Pi*float64(i)/float64(n-1)))
		re[i] = samples[i] * w
	}
	radix2FFT(re, im)
	maxBin := int(0.45 * float64(n))
	var num, den float64
	for k := 2; k <= maxBin; k++ {
		hz := float64(k) * sr / float64(n)
		if hz < 35 {
			continue
		}
		p := re[k]*re[k] + im[k]*im[k]
		num += hz * p
		den += p
	}
	if den <= 1e-30 {
		return 0
	}
	return num / den
}

func TestEnumsParsersAndValidation(t *testing.T) {
	if !Enabled {
		t.Fatal("expected Enabled=true on !tinygo build")
	}
	if OrchMaxVoices != 12 {
		t.Fatalf("OrchMaxVoices = %d, want 12", OrchMaxVoices)
	}
	if OrchModelCount != 5 {
		t.Fatalf("OrchModelCount = %d, want 5", OrchModelCount)
	}
	for i := range OrchModelCount {
		m := OrchModel(i)
		parsed, ok := ParseOrchModel(m.String())
		if !ok || parsed != m {
			t.Fatalf("ParseOrchModel(%q) = (%v, %v), want (%v, true)", m.String(), parsed, ok, m)
		}
	}
	if _, ok := ParseOrchModel("marimba_bad"); ok {
		t.Fatal("ParseOrchModel accepted unknown model")
	}
	if got := OrchModel(99).String(); got != "unknown" {
		t.Fatalf("unknown OrchModel.String() = %q", got)
	}

	if HandKitCount != 4 {
		t.Fatalf("HandKitCount = %d, want 4", HandKitCount)
	}
	for i := range HandKitCount {
		k := HandKit(i)
		parsed, ok := ParseHandKit(k.String())
		if !ok || parsed != k {
			t.Fatalf("ParseHandKit(%q) = (%v, %v), want (%v, true)", k.String(), parsed, ok, k)
		}
	}
	if _, ok := ParseHandKit("nonexistent"); ok {
		t.Fatal("ParseHandKit accepted unknown kit")
	}
	if got := HandKit(99).String(); got != "unknown" {
		t.Fatalf("unknown HandKit.String() = %q", got)
	}

	if err := DefaultOrchParams().Validate(); err != nil {
		t.Fatalf("DefaultOrchParams invalid: %v", err)
	}
	if err := DefaultHandParams().Validate(); err != nil {
		t.Fatalf("DefaultHandParams invalid: %v", err)
	}

	// Invalid sample rates.
	if _, err := NewOrch(4000, 1, DefaultOrchParams()); err == nil {
		t.Fatal("NewOrch accepted sample rate 4000")
	}
	if _, err := NewOrch(250000, 1, DefaultOrchParams()); err == nil {
		t.Fatal("NewOrch accepted sample rate 250000")
	}
	if _, err := NewHandPerc(4000, 1, DefaultHandParams()); err == nil {
		t.Fatal("NewHandPerc accepted sample rate 4000")
	}
	if _, err := NewHandPerc(250000, 1, DefaultHandParams()); err == nil {
		t.Fatal("NewHandPerc accepted sample rate 250000")
	}

	// Invalid OrchParams.
	orchBad := []func(*OrchParams){
		func(p *OrchParams) { p.Model = OrchModelCount },
		func(p *OrchParams) { p.Tone = -0.01 },
		func(p *OrchParams) { p.Tone = 1.01 },
		func(p *OrchParams) { p.Body = math.NaN() },
		func(p *OrchParams) { p.Decay = math.Inf(1) },
		func(p *OrchParams) { p.Width = -1.0 },
	}
	for i, mutate := range orchBad {
		p := DefaultOrchParams()
		mutate(&p)
		if err := p.Validate(); err == nil {
			t.Fatalf("orchBad[%d] accepted invalid params %+v", i, p)
		}
		if _, err := NewOrch(48000, 1, p); err == nil {
			t.Fatalf("orchBad[%d] NewOrch accepted invalid params %+v", i, p)
		}
	}

	// Invalid HandParams.
	handBad := []func(*HandParams){
		func(p *HandParams) { p.Kit = HandKitCount },
		func(p *HandParams) { p.Room = -0.1 },
		func(p *HandParams) { p.Tightness = 1.2 },
		func(p *HandParams) { p.Tone = math.NaN() },
		func(p *HandParams) { p.Width = math.Inf(-1) },
	}
	for i, mutate := range handBad {
		p := DefaultHandParams()
		mutate(&p)
		if err := p.Validate(); err == nil {
			t.Fatalf("handBad[%d] accepted invalid params %+v", i, p)
		}
		if _, err := NewHandPerc(48000, 1, p); err == nil {
			t.Fatalf("handBad[%d] NewHandPerc accepted invalid params %+v", i, p)
		}
	}
}

func TestOrchDeterminismResetHeadroomAndZeroAllocs(t *testing.T) {
	rates := []int{44100, 48000, 96000}
	modelNotes := [OrchModelCount]int{
		OrchHarp:         60, // C4
		OrchCelesta:      67, // G4
		OrchTimpani:      45, // A2
		OrchKalimba:      64, // E4
		OrchGlockenspiel: 76, // E5
	}

	for _, sr := range rates {
		frames := sr / 2 // 500 ms
		for i := range OrchModelCount {
			m := OrchModel(i)
			p := DefaultOrchParams()
			p.Model = m
			note := modelNotes[m]

			render := func() ([]float32, []float32, float64, float64) {
				o, err := NewOrch(sr, 0x13579bdf, p)
				if err != nil {
					t.Fatalf("NewOrch(%d, %s): %v", sr, m, err)
				}
				o.NoteOn(note, 100, false, false)
				bufL := make([]float32, frames)
				bufR := make([]float32, frames)
				var sumSq, peak float64
				for f := range frames {
					l, r := o.NextStereo()
					fl, fr := float64(l), float64(r)
					if math.IsNaN(fl) || math.IsInf(fl, 0) || math.IsNaN(fr) || math.IsInf(fr, 0) {
						t.Fatalf("sr=%d model=%s frame=%d nonfinite (%v,%v)", sr, m, f, l, r)
					}
					if subnormal.Is(l) || subnormal.Is(r) {
						t.Fatalf("sr=%d model=%s frame=%d subnormal (%v,%v)", sr, m, f, l, r)
					}
					bufL[f], bufR[f] = l, r
					mono := 0.5 * (fl + fr)
					sumSq += mono * mono
					peak = max(peak, math.Abs(fl), math.Abs(fr))
				}
				return bufL, bufR, math.Sqrt(sumSq / float64(frames)), peak
			}

			aL, aR, rms, peak := render()
			bL, bR, _, _ := render()
			for f := range frames {
				if math.Float32bits(aL[f]) != math.Float32bits(bL[f]) || math.Float32bits(aR[f]) != math.Float32bits(bR[f]) {
					t.Fatalf("sr=%d model=%s non-deterministic at frame %d", sr, m, f)
				}
			}

			// Verify Reset() restores bit-identical state.
			o, _ := NewOrch(sr, 0x13579bdf, p)
			o.NoteOn(note+7, 120, false, true)
			for range sr / 10 {
				o.NextStereo()
			}
			o.Reset()
			o.NoteOn(note, 100, false, false)
			for f := range frames {
				l, r := o.NextStereo()
				if math.Float32bits(l) != math.Float32bits(aL[f]) || math.Float32bits(r) != math.Float32bits(aR[f]) {
					t.Fatalf("sr=%d model=%s Reset() mismatch at frame %d", sr, m, f)
				}
			}

			if sr == 48000 {
				var dcSumL, dcSumR float64
				for f := range frames {
					dcSumL += float64(aL[f])
					dcSumR += float64(aR[f])
				}
				if dc := max(math.Abs(dcSumL/float64(frames)), math.Abs(dcSumR/float64(frames))); dc > 2e-3 {
					t.Fatalf("model %s DC offset too large: %g", m, dc)
				}
				rmsDB := 20 * math.Log10(rms)
				t.Logf("orch %-13s sr=%5d note=%2d rms=%.5f (%.2f dBFS) peak=%.4f", m, sr, note, rms, rmsDB, peak)
				if rmsDB < -22.5 || rmsDB > -17.5 {
					t.Errorf("model %s single-note RMS %.2f dBFS outside [-22.5, -17.5] dBFS target", m, rmsDB)
				}
				if peak >= 0.98 {
					t.Fatalf("model %s single-note peak %.4f >= 0.98", m, peak)
				}

				// Zero allocs across all hot methods.
				oAlloc, _ := NewOrch(sr, 7, p)
				oAlloc.NoteOn(note, 100, false, false)
				if a := testing.AllocsPerRun(500, func() { oAlloc.NextStereo() }); a != 0 {
					t.Fatalf("model %s NextStereo allocated %g", m, a)
				}
				if a := testing.AllocsPerRun(100, func() { oAlloc.NoteOn(note, 100, false, false) }); a != 0 {
					t.Fatalf("model %s NoteOn allocated %g", m, a)
				}
				if a := testing.AllocsPerRun(100, func() { oAlloc.NoteOff(note) }); a != 0 {
					t.Fatalf("model %s NoteOff allocated %g", m, a)
				}
				if a := testing.AllocsPerRun(100, func() { oAlloc.AllNotesOff() }); a != 0 {
					t.Fatalf("model %s AllNotesOff allocated %g", m, a)
				}
				if a := testing.AllocsPerRun(100, func() { _ = oAlloc.SetParams(p) }); a != 0 {
					t.Fatalf("model %s SetParams allocated %g", m, a)
				}
			}
		}
	}
}

func TestOrchPitchAccuracy(t *testing.T) {
	type pitchCase struct {
		model    OrchModel
		midi     int
		name     string
		maxCents float64
	}
	cases := []pitchCase{
		// Concert Harp: +/-3 cents across C2-C6.
		{OrchHarp, 36, "C2", 3.0},
		{OrchHarp, 48, "C3", 3.0},
		{OrchHarp, 60, "C4", 3.0},
		{OrchHarp, 72, "C5", 3.0},
		{OrchHarp, 84, "C6", 3.0},
		// Concert Timpani: +/-4 cents across D2-A3.
		{OrchTimpani, 38, "D2", 4.0},
		{OrchTimpani, 43, "G2", 4.0},
		{OrchTimpani, 50, "D3", 4.0},
		{OrchTimpani, 57, "A3", 4.0},
		// Celesta, Kalimba, Glockenspiel: <= 5 cents across musical range.
		{OrchCelesta, 60, "C4", 5.0},
		{OrchCelesta, 72, "C5", 5.0},
		{OrchCelesta, 84, "C6", 5.0},
		{OrchKalimba, 60, "C4", 5.0},
		{OrchKalimba, 69, "A4", 5.0},
		{OrchKalimba, 76, "E5", 5.0},
		{OrchGlockenspiel, 72, "C5", 5.0},
		{OrchGlockenspiel, 84, "C6", 5.0},
		{OrchGlockenspiel, 96, "C7", 5.0},
	}

	for _, sr := range []int{44100, 48000, 96000} {
		for _, tc := range cases {
			p := DefaultOrchParams()
			p.Model = tc.model
			o, err := NewOrch(sr, 42, p)
			if err != nil {
				t.Fatal(err)
			}
			o.NoteOn(tc.midi, 108, false, false)
			// Skip initial attack transient (70 ms), analyze steady ring (220 ms).
			skip := int(0.070 * float64(sr))
			winLen := int(0.220 * float64(sr))
			if winLen > 12000 {
				winLen = 12000
			}
			for range skip {
				o.NextStereo()
			}
			buf := renderOrchMono(o, winLen)
			wantHz := midiToHz(tc.midi)
			gotHz := dftPeakNear(buf, float64(sr), wantHz)
			cents := 1200.0 * detmath.Log2(gotHz/wantHz)
			if sr == 48000 {
				t.Logf("%-12s %s (MIDI %2d, %7.2f Hz) -> %7.2f Hz (%+.2f c)", tc.model, tc.name, tc.midi, wantHz, gotHz, cents)
			}
			if math.Abs(cents) > tc.maxCents {
				t.Errorf("sr=%d %s %s pitch error %+.2f cents exceeds +/-%.1f cents", sr, tc.model, tc.name, cents, tc.maxCents)
			}
		}
	}
}

func TestOrchSpectralAndDecayIdentities(t *testing.T) {
	const sr = 48000

	measure := func(m OrchModel, midi int) (centroidHz, earlyRMS, lateRMS float64) {
		p := DefaultOrchParams()
		p.Model = m
		o, err := NewOrch(sr, 99, p)
		if err != nil {
			t.Fatal(err)
		}
		o.NoteOn(midi, 105, false, false)
		buf := renderOrchMono(o, sr) // 1.0 s
		// Measure spectral centroid across attack+early sustain (first 4096 samples = ~85 ms).
		centroidHz = spectralCentroid(buf[:4096], sr)
		var eSq, lSq float64
		for i := 0; i < 4800; i++ {
			eSq += buf[i] * buf[i]
		}
		for i := sr / 2; i < sr; i++ {
			lSq += buf[i] * buf[i]
		}
		return centroidHz, math.Sqrt(eSq / 4800.0), math.Sqrt(lSq / float64(sr/2))
	}

	// 1. Strict spectral centroid ordering on the SAME pitch (C4 = MIDI 60):
	//    timpani < harp < kalimba < celesta < glockenspiel!
	var centroids [OrchModelCount]float64
	var decayRatio [OrchModelCount]float64
	for i := range OrchModelCount {
		m := OrchModel(i)
		c, eRMS, lRMS := measure(m, 60)
		centroids[m] = c
		decayRatio[m] = lRMS / (eRMS + 1e-12)
		t.Logf("C4 %-13s centroid=%7.1f Hz  late/early=%.3f", m, c, decayRatio[m])
	}
	if !(centroids[OrchTimpani] < centroids[OrchHarp] &&
		centroids[OrchHarp] < centroids[OrchKalimba] &&
		centroids[OrchKalimba] < centroids[OrchCelesta] &&
		centroids[OrchCelesta] < centroids[OrchGlockenspiel]) {
		t.Fatalf("C4 spectral ordering violated: timpani=%.1f harp=%.1f kalimba=%.1f celesta=%.1f glock=%.1f",
			centroids[OrchTimpani], centroids[OrchHarp], centroids[OrchKalimba], centroids[OrchCelesta], centroids[OrchGlockenspiel])
	}

	// 2. Also verify natural register ordering: timpani(A2) < harp(C4) < kalimba(E4) < celesta(C5) < glockenspiel(C6).
	natMidi := [OrchModelCount]int{
		OrchTimpani:      45,
		OrchHarp:         60,
		OrchKalimba:      64,
		OrchCelesta:      72,
		OrchGlockenspiel: 84,
	}
	var natC [OrchModelCount]float64
	for i := range OrchModelCount {
		m := OrchModel(i)
		c, _, _ := measure(m, natMidi[m])
		natC[m] = c
		t.Logf("Natural %-13s MIDI=%2d centroid=%7.1f Hz", m, natMidi[m], c)
	}
	if !(natC[OrchTimpani] < natC[OrchHarp] &&
		natC[OrchHarp] < natC[OrchKalimba] &&
		natC[OrchKalimba] < natC[OrchCelesta] &&
		natC[OrchCelesta] < natC[OrchGlockenspiel]) {
		t.Fatalf("natural-register spectral ordering violated: %+v", natC)
	}

	// 3. Distinct decay identities: kalimba decays noticeably faster than glockenspiel and harp,
	//    and harp rings smoothly through NoteOff (soft natural damping).
	if decayRatio[OrchKalimba] >= decayRatio[OrchGlockenspiel]*0.80 {
		t.Fatalf("expected kalimba (%.3f) to decay faster than glockenspiel (%.3f)",
			decayRatio[OrchKalimba], decayRatio[OrchGlockenspiel])
	}

	// Harp smooth ring through NoteOff: 120 ms after NoteOff should still carry warm audible ring,
	// yet decay cleanly by 1.5 s.
	pHarp := DefaultOrchParams()
	pHarp.Model = OrchHarp
	oHarp, _ := NewOrch(sr, 11, pHarp)
	oHarp.NoteOn(60, 108, false, false)
	for range sr / 10 { // 100 ms held
		oHarp.NextStereo()
	}
	oHarp.NoteOff(60)
	ringRMS, _ := rmsAndPeakOrch(oHarp, int(0.14*sr))
	for range int(1.8 * sr) {
		oHarp.NextStereo()
	}
	endRMS, _ := rmsAndPeakOrch(oHarp, 2048)
	t.Logf("Harp NoteOff smooth ring: post-140ms RMS=%.5f, post-2s RMS=%.7f", ringRMS, endRMS)
	if ringRMS < 0.015 {
		t.Fatalf("harp damped too abruptly on NoteOff: ringRMS=%.5f", ringRMS)
	}
	if endRMS > 1e-3 {
		t.Fatalf("harp failed to decay cleanly after NoteOff: endRMS=%.6f", endRMS)
	}
}

func TestOrchTimpaniMonoLowGlockAliasingChordsAndLiveSmoothing(t *testing.T) {
	const sr = 48000

	// 1. Timpani sub-140 Hz mono coherence even at Width=1.0.
	pTimp := DefaultOrchParams()
	pTimp.Model = OrchTimpani
	pTimp.Width = 1.0
	oTimp, _ := NewOrch(sr, 21, pTimp)
	oTimp.NoteOn(41, 118, false, true) // F2 = 87.3 Hz (well below 140 Hz)
	var midLP, sideLP float64
	lpAlp := onePoleAlpha64(130.0, sr)
	var subMidE, subSideE float64
	for range sr / 2 {
		l, r := oTimp.NextStereo()
		m := 0.5 * (float64(l) + float64(r))
		sd := 0.5 * (float64(l) - float64(r))
		midLP += lpAlp * (m - midLP)
		sideLP += lpAlp * (sd - sideLP)
		subMidE += midLP * midLP
		subSideE += sideLP * sideLP
	}
	subRatioDB := 10 * math.Log10((subSideE+1e-30)/(subMidE+1e-30))
	t.Logf("Timpani Width=1.0 sub-130Hz side/mid = %.1f dB", subRatioDB)
	if subRatioDB > -28.0 {
		t.Fatalf("timpani low-end not mono-coherent below 140 Hz: side/mid=%.1f dB", subRatioDB)
	}

	// 2. Glockenspiel high-register bandlimiting (< 0.40*fs) at 44.1 kHz: zero aliasing!
	pGlock := DefaultOrchParams()
	pGlock.Model = OrchGlockenspiel
	pGlock.Tone = 1.0
	oGlock, _ := NewOrch(44100, 31, pGlock)
	oGlock.NoteOn(96, 120, false, true) // C7 = 2093 Hz (5.404*f0 = 11310 Hz; 8.933*f0 = 18697 Hz > 0.40*44100 omitted!)
	for range 2200 {                    // skip 50 ms attack click
		oGlock.NextStereo()
	}
	bufG := renderOrchMono(oGlock, 4096)
	// Verify almost all sustained energy lies near 1.0*f0, 2.756*f0, and 5.404*f0 (no aliased foldback).
	f0 := midiToHz(96)
	win := make([]float64, len(bufG))
	for i := range bufG {
		w := 0.5 * (1.0 - detmath.Cos(2*math.Pi*float64(i)/float64(len(bufG)-1)))
		win[i] = bufG[i] * w
	}
	var partialE, otherE float64
	targets := []float64{f0, f0 * 2.756, f0 * 5.404}
	for k := 4; k < len(bufG)/2; k++ {
		hz := float64(k) * 44100.0 / float64(len(bufG))
		step := 2 * math.Pi * float64(k) / float64(len(bufG))
		var re, im float64
		for i := range bufG {
			s, c := detmath.Sincos(step * float64(i))
			re += win[i] * c
			im -= win[i] * s
		}
		p := re*re + im*im
		isPartial := false
		for _, tgt := range targets {
			if math.Abs(hz-tgt) < 95.0 {
				isPartial = true
				break
			}
		}
		if isPartial {
			partialE += p
		} else {
			otherE += p
		}
	}
	aliasDB := 10 * math.Log10((otherE+1e-30)/(partialE+1e-30))
	t.Logf("Glockenspiel C7 @44.1kHz off-partial/partial = %.1f dB", aliasDB)
	if aliasDB > -45.0 {
		t.Fatalf("glockenspiel C7 aliasing/off-partial energy too high: %.1f dB", aliasDB)
	}

	// 2b. Timpani velocity-responsive felt-to-wood mallet timbre + harp slide continuity + Body/Decay response.
	pTimpVel := DefaultOrchParams()
	pTimpVel.Model = OrchTimpani
	oSoft, _ := NewOrch(sr, 41, pTimpVel)
	oSoft.NoteOn(45, 42, false, false)
	cSoft := spectralCentroid(renderOrchMono(oSoft, 4096), sr)
	oHard, _ := NewOrch(sr, 41, pTimpVel)
	oHard.NoteOn(45, 122, false, true)
	cHard := spectralCentroid(renderOrchMono(oHard, 4096), sr)
	t.Logf("Timpani velocity timbre: vel=42 centroid=%.1f Hz, vel=122 accent centroid=%.1f Hz", cSoft, cHard)
	if cHard <= cSoft*1.08 {
		t.Fatalf("timpani velocity did not open felt-to-wood mallet timbre: soft=%.1f hard=%.1f", cSoft, cHard)
	}

	// Harp slide continuity and Body/Decay parameter response.
	pHarpSlide := DefaultOrchParams()
	pHarpSlide.Model = OrchHarp
	oSlide, _ := NewOrch(sr, 42, pHarpSlide)
	oSlide.NoteOn(55, 100, false, false)
	var sPrevL, sPrevR float32
	for range 4000 {
		sPrevL, sPrevR = oSlide.NextStereo()
	}
	oSlide.NoteOn(62, 100, true, false)
	slL, slR := oSlide.NextStereo()
	if step := max(math.Abs(float64(slL-sPrevL)), math.Abs(float64(slR-sPrevR))); step > 0.14 {
		t.Fatalf("harp legato slide produced click step %.4f", step)
	}
	pShort := pHarpSlide
	pShort.Decay = 0.1
	oShort, _ := NewOrch(sr, 43, pShort)
	oShort.NoteOn(60, 100, false, false)
	for range sr / 2 {
		oShort.NextStereo()
	}
	shortTail, _ := rmsAndPeakOrch(oShort, 4096)
	pLong := pHarpSlide
	pLong.Decay = 0.9
	oLong, _ := NewOrch(sr, 43, pLong)
	oLong.NoteOn(60, 100, false, false)
	for range sr / 2 {
		oLong.NextStereo()
	}
	longTail, _ := rmsAndPeakOrch(oLong, 4096)
	if longTail <= shortTail*1.5 {
		t.Fatalf("Orch Decay control did not lengthen sustain: short=%.5f long=%.5f", shortTail, longTail)
	}

	// 3. Dense 12-voice chord headroom (< 0.98) + click-free voice stealing + live SetParams smoothing.
	for i := range OrchModelCount {
		m := OrchModel(i)
		p := DefaultOrchParams()
		p.Model = m
		o, _ := NewOrch(sr, 77, p)
		chord := []int{48, 52, 55, 59, 62, 64, 67, 71, 74, 76, 79, 83}
		for _, n := range chord {
			o.NoteOn(n, 118, false, true)
		}
		var peak, maxSetStep float64
		var prevL, prevR float32
		for f := range 12000 {
			if f == 4000 {
				p2 := p
				p2.Tone = 0.92
				p2.Body = 0.88
				p2.Decay = 0.82
				p2.Width = 0.95
				if err := o.SetParams(p2); err != nil {
					t.Fatal(err)
				}
			}
			if f == 6000 {
				// Force voice steals beyond OrchMaxVoices.
				o.NoteOn(61, 115, false, false)
				o.NoteOn(66, 115, false, false)
			}
			l, r := o.NextStereo()
			peak = max(peak, math.Abs(float64(l)), math.Abs(float64(r)))
			if f == 4000 {
				maxSetStep = max(math.Abs(float64(l-prevL)), math.Abs(float64(r-prevR)))
			}
			prevL, prevR = l, r
		}
		t.Logf("12-voice chord %-13s peak=%.4f liveSetParamsStep=%.5f", m, peak, maxSetStep)
		if peak >= 0.98 {
			t.Fatalf("model %s 12-voice chord peak %.4f >= 0.98", m, peak)
		}
		if maxSetStep > 0.14 {
			t.Fatalf("model %s live SetParams click step %.4f", m, maxSetStep)
		}
	}

	// 4. Harp Width=0 produces strict mono, Width=0.8 produces stereo spread.
	pMono := DefaultOrchParams()
	pMono.Model = OrchHarp
	pMono.Width = 0
	oMono, _ := NewOrch(sr, 17, pMono)
	oMono.NoteOn(48, 100, false, false)
	oMono.NoteOn(67, 100, false, false)
	var diffSum float64
	for range 6000 {
		l, r := oMono.NextStereo()
		diffSum += math.Abs(float64(l) - float64(r))
	}
	if diffSum > 1e-6 {
		t.Fatalf("harp Width=0 had nonzero stereo diff: %g", diffSum)
	}
}

func TestOrchSubnormalFreeFourSecondTail(t *testing.T) {
	const sr = 48000
	tailFrames := 4 * sr // 4.0 seconds post-NoteOff

	for i := range OrchModelCount {
		m := OrchModel(i)
		p := DefaultOrchParams()
		p.Model = m
		o, err := NewOrch(sr, 55, p)
		if err != nil {
			t.Fatal(err)
		}
		o.NoteOn(55, 110, false, false)
		o.NoteOn(62, 105, false, false)
		for range sr / 8 {
			o.NextStereo()
		}
		// Glide continuous controls toward 0 during tail to stress control subnormal flushing!
		pZero := p
		pZero.Tone = 0
		pZero.Body = 0
		pZero.Decay = 0
		pZero.Width = 0
		_ = o.SetParams(pZero)
		o.NoteOff(-1)

		for f := range tailFrames {
			l, r := o.NextStereo()
			if subnormal.Is(l) || subnormal.Is(r) {
				t.Fatalf("model %s subnormal float32 output at tail frame %d: (%g, %g)", m, f, l, r)
			}
			if isSubnormal64(float64(l)) || isSubnormal64(float64(r)) {
				t.Fatalf("model %s subnormal float64 output at tail frame %d", m, f)
			}
		}
		// Check internal smoothed controls and DC blocker states are non-subnormal float64.
		for _, st := range []float64{
			o.toneSmooth, o.bodySmooth, o.decaySmooth, o.widthSmooth,
			o.dcOutL, o.dcOutR, o.tailL, o.tailR, o.monoSideLP1, o.airAPZ1,
		} {
			if isSubnormal64(st) {
				t.Fatalf("model %s internal float64 state leaked subnormal after 4s tail: %g", m, st)
			}
		}
	}
}

func TestHandPercAllKitsLanesDeterminismResetHeadroomAndZeroAllocs(t *testing.T) {
	rates := []int{44100, 48000, 96000}

	for _, sr := range rates {
		frames := sr / 4 // 250 ms
		for k := range HandKitCount {
			kit := HandKit(k)
			p := DefaultHandParams()
			p.Kit = kit

			// Verify every lane 0..10 produces finite, non-silent, deterministic audio.
			for lane := uint8(0); lane < handLaneCount; lane++ {
				if sr != 48000 && lane != 0 && lane != 2 && lane != 4 && lane != 10 {
					continue // full 11-lane sweep at 48 kHz + representative multi-rate sweep at 44.1/96 kHz
				}
				render := func() ([]float32, []float32, float64, float64) {
					h, err := NewHandPerc(sr, 0x2468ace1, p)
					if err != nil {
						t.Fatalf("NewHandPerc(%d, %s): %v", sr, kit, err)
					}
					h.Hit(lane, 110, false)
					bufL := make([]float32, frames)
					bufR := make([]float32, frames)
					var sumSq, peak float64
					for f := range frames {
						l, r := h.NextStereo()
						fl, fr := float64(l), float64(r)
						if math.IsNaN(fl) || math.IsInf(fl, 0) || math.IsNaN(fr) || math.IsInf(fr, 0) {
							t.Fatalf("sr=%d kit=%s lane=%d frame=%d nonfinite", sr, kit, lane, f)
						}
						if subnormal.Is(l) || subnormal.Is(r) {
							t.Fatalf("sr=%d kit=%s lane=%d frame=%d subnormal", sr, kit, lane, f)
						}
						bufL[f], bufR[f] = l, r
						m := 0.5 * (fl + fr)
						sumSq += m * m
						peak = max(peak, math.Abs(fl), math.Abs(fr))
					}
					return bufL, bufR, math.Sqrt(sumSq / float64(frames)), peak
				}

				aL, aR, rms, peak := render()
				bL, bR, _, _ := render()
				for f := range frames {
					if math.Float32bits(aL[f]) != math.Float32bits(bL[f]) || math.Float32bits(aR[f]) != math.Float32bits(bR[f]) {
						t.Fatalf("sr=%d kit=%s lane=%d non-deterministic at frame %d", sr, kit, lane, f)
					}
				}

				// Reset() bit-identity.
				h, _ := NewHandPerc(sr, 0x2468ace1, p)
				h.Hit((lane+3)%handLaneCount, 120, true)
				for range sr / 20 {
					h.NextStereo()
				}
				h.Reset()
				h.Hit(lane, 110, false)
				for f := range frames {
					l, r := h.NextStereo()
					if math.Float32bits(l) != math.Float32bits(aL[f]) || math.Float32bits(r) != math.Float32bits(aR[f]) {
						t.Fatalf("sr=%d kit=%s lane=%d Reset() mismatch at frame %d", sr, kit, lane, f)
					}
				}

				if rms < 0.015 {
					t.Errorf("sr=%d kit=%s lane=%d too quiet: rms=%.5f", sr, kit, lane, rms)
				}
				if peak >= 0.98 {
					t.Fatalf("sr=%d kit=%s lane=%d peak %.4f >= 0.98", sr, kit, lane, peak)
				}
				if sr == 48000 && kit == HandStudio {
					t.Logf("hand studio lane=%2d rms=%.5f (%.1f dBFS) peak=%.4f", lane, rms, 20*math.Log10(rms), peak)
				}
			}

			// Simultaneous all-11-lane hit headroom + zero allocs at 48 kHz.
			if sr == 48000 {
				hAll, _ := NewHandPerc(sr, 123, p)
				for lane := uint8(0); lane < handLaneCount; lane++ {
					hAll.Hit(lane, 127, true)
				}
				_, allPeak := rmsAndPeakHand(hAll, sr/2)
				t.Logf("hand kit=%-9s all-11-lanes peak=%.4f", kit, allPeak)
				if allPeak >= 0.98 {
					t.Fatalf("kit %s all-11-lanes peak %.4f >= 0.98", kit, allPeak)
				}

				if a := testing.AllocsPerRun(500, func() { hAll.NextStereo() }); a != 0 {
					t.Fatalf("kit %s NextStereo allocated %g", kit, a)
				}
				if a := testing.AllocsPerRun(100, func() { hAll.Hit(2, 100, false) }); a != 0 {
					t.Fatalf("kit %s Hit allocated %g", kit, a)
				}
				if a := testing.AllocsPerRun(100, func() { hAll.Release(3) }); a != 0 {
					t.Fatalf("kit %s Release allocated %g", kit, a)
				}
				if a := testing.AllocsPerRun(100, func() { _ = hAll.SetParams(p) }); a != 0 {
					t.Fatalf("kit %s SetParams allocated %g", kit, a)
				}
			}
		}
	}
}

func TestHandPercShakerAlternationChokeMicroVariationAndControls(t *testing.T) {
	const sr = 48000

	// 1. Forward/back shaker alternation on lane 2 (ch): even hits louder & brighter than odd hits!
	p := DefaultHandParams()
	p.Room = 0 // dry for clean stroke measurement
	h, _ := NewHandPerc(sr, 42, p)

	var fwdRMS, backRMS, fwdCent, backCent float64
	stepLen := int(0.120 * sr) // 120 ms per 16th-note test stroke
	for stroke := range 4 {
		h.Hit(2, 105, false)
		buf := make([]float64, stepLen)
		var sumSq float64
		for i := range stepLen {
			l, r := h.NextStereo()
			m := 0.5 * (float64(l) + float64(r))
			buf[i] = m
			sumSq += m * m
		}
		rms := math.Sqrt(sumSq / float64(stepLen))
		cent := spectralCentroid(buf[:2048], sr)
		t.Logf("shaker stroke %d (%s): rms=%.5f centroid=%.1f Hz",
			stroke, map[bool]string{false: "forward", true: "back"}[stroke%2 == 1], rms, cent)
		if stroke%2 == 0 {
			fwdRMS += rms
			fwdCent += cent
		} else {
			backRMS += rms
			backCent += cent
		}
	}
	fwdRMS *= 0.5
	backRMS *= 0.5
	fwdCent *= 0.5
	backCent *= 0.5
	if fwdRMS <= backRMS*1.15 {
		t.Fatalf("expected forward shaker strokes louder than back strokes: fwd=%.5f back=%.5f", fwdRMS, backRMS)
	}
	if fwdCent <= backCent*1.08 {
		t.Fatalf("expected forward shaker strokes brighter than back strokes: fwd=%.1f Hz back=%.1f Hz", fwdCent, backCent)
	}

	// 2. Lane 2 (ch) smoothly chokes Lane 3 (oh)!
	hOpen, _ := NewHandPerc(sr, 77, p)
	hOpen.Hit(3, 115, false)
	for range int(0.050 * sr) {
		hOpen.NextStereo()
	}
	openTailRMS, _ := rmsAndPeakHand(hOpen, int(0.180*sr))

	hChoked, _ := NewHandPerc(sr, 77, p)
	hChoked.Hit(3, 115, false)
	for range int(0.050 * sr) {
		hChoked.NextStereo()
	}
	// Trigger closed shaker (lane 2) at soft velocity so we hear oh choke away cleanly.
	hChoked.Hit(2, 1, false)
	for range int(0.025 * sr) { // let 12 ms choke ramp complete
		hChoked.NextStereo()
	}
	chokedTailRMS, _ := rmsAndPeakHand(hChoked, int(0.155*sr))
	t.Logf("oh choke by ch: unchoked tail RMS=%.5f, choked tail RMS=%.5f", openTailRMS, chokedTailRMS)
	if chokedTailRMS >= openTailRMS*0.20 {
		t.Fatalf("ch failed to choke oh cleanly: unchoked=%.5f choked=%.5f", openTailRMS, chokedTailRMS)
	}

	// 3. 4-way micro-variation: consecutive identical hits produce slightly distinct waveforms.
	hVar, _ := NewHandPerc(sr, 99, p)
	renderHit := func() []float32 {
		hVar.Hit(6, 105, false) // low conga
		out := make([]float32, 2048)
		for i := range out {
			l, _ := hVar.NextStereo()
			out[i] = l
		}
		for range 8000 { // wait for silence
			hVar.NextStereo()
		}
		return out
	}
	h0 := renderHit()
	h1 := renderHit()
	var diffCount int
	for i := range h0 {
		if math.Float32bits(h0[i]) != math.Float32bits(h1[i]) {
			diffCount++
		}
	}
	if diffCount < 500 {
		t.Fatalf("expected 4-way micro-variation between consecutive hits, only %d samples differed", diffCount)
	}

	// 4. Width=0 -> exact mono; Width=0.85 -> measurable stereo spread; live SetParams click-free.
	pMono := DefaultHandParams()
	pMono.Width = 0
	pMono.Room = 0.5
	hMono, _ := NewHandPerc(sr, 12, pMono)
	hMono.Hit(4, 110, false)  // tambourine
	hMono.Hit(6, 110, false)  // low conga
	hMono.Hit(10, 110, false) // chime
	var monoDiff float64
	for range 8000 {
		l, r := hMono.NextStereo()
		monoDiff += math.Abs(float64(l) - float64(r))
	}
	if monoDiff > 1e-6 {
		t.Fatalf("HandPerc Width=0 had nonzero L-R diff: %g", monoDiff)
	}

	// Live SetParams sweep mid-groove must remain click-free and finite.
	pLive := DefaultHandParams()
	hLive, _ := NewHandPerc(sr, 33, pLive)
	hLive.Hit(0, 110, false)
	hLive.Hit(4, 105, false)
	hLive.Hit(10, 100, false)
	var prevL, prevR float32
	for f := range 10000 {
		if f == 2000 {
			p2 := pLive
			p2.Room = 0.90
			p2.Tone = 0.95
			p2.Tightness = 0.90
			p2.Width = 0.95
			if err := hLive.SetParams(p2); err != nil {
				t.Fatal(err)
			}
		}
		l, r := hLive.NextStereo()
		if f == 2000 {
			step := max(math.Abs(float64(l-prevL)), math.Abs(float64(r-prevR)))
			if step > 0.14 {
				t.Fatalf("HandPerc live SetParams click step %.4f", step)
			}
		}
		prevL, prevR = l, r
	}

	// 5. Safe bounds: out-of-range lane and velocity=0 do not panic.
	hLive.Hit(99, 100, false)
	hLive.Hit(0, 0, false)
	hLive.Release(99)
	hLive.Release(10)

	// 6. Kit acoustic differentiation + Room / Tightness / Tone / Velocity timbre response.
	measureKitBD := func(kit HandKit) (cent, tailRMS float64) {
		pk := DefaultHandParams()
		pk.Kit = kit
		hk, _ := NewHandPerc(sr, 71, pk)
		hk.Hit(0, 110, false)
		buf := make([]float64, sr/2)
		for i := range buf {
			l, r := hk.NextStereo()
			buf[i] = 0.5 * (float64(l) + float64(r))
		}
		var sumSq float64
		for i := sr / 4; i < sr/2; i++ {
			sumSq += buf[i] * buf[i]
		}
		return spectralCentroid(buf[:4096], sr), math.Sqrt(sumSq / float64(sr/4))
	}
	studioBDC, studioBDTail := measureKitBD(HandStudio)
	cineBDC, cineBDTail := measureKitBD(HandCinematic)
	t.Logf("HandKit BD distinction: studio(cent=%.1f Hz, tail=%.5f) vs cinematic(cent=%.1f Hz, tail=%.5f)",
		studioBDC, studioBDTail, cineBDC, cineBDTail)
	if cineBDTail <= studioBDTail*1.4 {
		t.Fatalf("cinematic low frame drum should sustain longer than studio cajon: studio=%.5f cine=%.5f",
			studioBDTail, cineBDTail)
	}

	// Room=0 vs Room=0.9 increases studio ambience tail; Tightness=0 vs 1 shortens decay; Tone=0 vs 1 brightens.
	pDry := DefaultHandParams()
	pDry.Room = 0
	hDry, _ := NewHandPerc(sr, 72, pDry)
	hDry.Hit(5, 115, false) // clave
	for range int(0.10 * sr) {
		hDry.NextStereo()
	}
	dryTail, _ := rmsAndPeakHand(hDry, int(0.20*sr))

	pWet := pDry
	pWet.Room = 0.9
	hWet, _ := NewHandPerc(sr, 72, pWet)
	hWet.Hit(5, 115, false)
	for range int(0.10 * sr) {
		hWet.NextStereo()
	}
	wetTail, _ := rmsAndPeakHand(hWet, int(0.20*sr))
	t.Logf("HandPerc Room tail (clave 100..300ms): dry=%.6f wet=%.6f", dryTail, wetTail)
	if wetTail <= dryTail*2.0 {
		t.Fatalf("Room control did not add studio wood room tail: dry=%.6f wet=%.6f", dryTail, wetTail)
	}

	// Measure Tone high-shelf & strike brightness on both cajon snare (broadband) and tambourine.
	for _, lane := range []uint8{1, 4} {
		pDark := DefaultHandParams()
		pDark.Tone = 0.0
		hDark, _ := NewHandPerc(sr, 73, pDark)
		hDark.Hit(lane, 110, false)
		darkBuf := make([]float64, 4096)
		for i := range darkBuf {
			l, r := hDark.NextStereo()
			darkBuf[i] = 0.5 * (float64(l) + float64(r))
		}
		pBright := pDark
		pBright.Tone = 1.0
		hBright, _ := NewHandPerc(sr, 73, pBright)
		hBright.Hit(lane, 110, false)
		brightBuf := make([]float64, 4096)
		for i := range brightBuf {
			l, r := hBright.NextStereo()
			brightBuf[i] = 0.5 * (float64(l) + float64(r))
		}
		cDark := spectralCentroid(darkBuf, sr)
		cBright := spectralCentroid(brightBuf, sr)
		t.Logf("HandPerc Tone lane=%d: dark=%.1f Hz bright=%.1f Hz", lane, cDark, cBright)
		if cBright <= cDark*1.12 {
			t.Fatalf("HandPerc Tone did not brighten lane %d: dark=%.1f bright=%.1f", lane, cDark, cBright)
		}
	}

	// Verify DC removal on full 11-lane render across all 4 kits.
	for k := range HandKitCount {
		pk := DefaultHandParams()
		pk.Kit = HandKit(k)
		hk, _ := NewHandPerc(sr, 79, pk)
		for lane := uint8(0); lane < handLaneCount; lane++ {
			hk.Hit(lane, 110, false)
		}
		var sumL, sumR float64
		const nDC = 24000
		for range nDC {
			l, r := hk.NextStereo()
			sumL += float64(l)
			sumR += float64(r)
		}
		if dc := max(math.Abs(sumL/nDC), math.Abs(sumR/nDC)); dc > 2e-3 {
			t.Fatalf("HandKit %s DC offset too large: %g", pk.Kit, dc)
		}
	}

	pLoose := DefaultHandParams()
	pLoose.Tightness = 0.0
	pLoose.Room = 0.0
	hLoose, _ := NewHandPerc(sr, 74, pLoose)
	hLoose.Hit(6, 110, false) // low conga
	for range int(0.12 * sr) {
		hLoose.NextStereo()
	}
	looseTail, _ := rmsAndPeakHand(hLoose, int(0.15*sr))

	pTight := pLoose
	pTight.Tightness = 1.0
	hTight, _ := NewHandPerc(sr, 74, pTight)
	hTight.Hit(6, 110, false)
	for range int(0.12 * sr) {
		hTight.NextStereo()
	}
	tightTail, _ := rmsAndPeakHand(hTight, int(0.15*sr))
	t.Logf("HandPerc Tightness (conga 120..270ms): loose=%.5f tight=%.5f", looseTail, tightTail)
	if tightTail >= looseTail*0.65 {
		t.Fatalf("HandPerc Tightness did not shorten decay: loose=%.5f tight=%.5f", looseTail, tightTail)
	}
}

func TestHandPercSubnormalFreeFourSecondTail(t *testing.T) {
	const sr = 48000
	tailFrames := 4 * sr

	for k := range HandKitCount {
		kit := HandKit(k)
		p := DefaultHandParams()
		p.Kit = kit
		p.Room = 0.85
		h, err := NewHandPerc(sr, 88, p)
		if err != nil {
			t.Fatal(err)
		}
		for lane := uint8(0); lane < handLaneCount; lane++ {
			h.Hit(lane, 115, true)
		}
		for range sr / 10 {
			h.NextStereo()
		}
		// Sweep controls toward 0 to stress control subnormal flushing.
		pZero := p
		pZero.Room = 0
		pZero.Tightness = 1
		pZero.Tone = 0
		pZero.Width = 0
		_ = h.SetParams(pZero)

		for f := range tailFrames {
			l, r := h.NextStereo()
			if subnormal.Is(l) || subnormal.Is(r) {
				t.Fatalf("kit %s subnormal float32 output at tail frame %d: (%g, %g)", kit, f, l, r)
			}
			if isSubnormal64(float64(l)) || isSubnormal64(float64(r)) {
				t.Fatalf("kit %s subnormal float64 output at tail frame %d", kit, f)
			}
		}
		for _, st := range []float64{
			h.roomSmooth, h.tightSmooth, h.toneSmooth, h.widthSmooth,
			h.roomHPOutL, h.roomHPOutR, h.dcOutL, h.dcOutR,
			h.fdnLP[0], h.fdnLP[1], h.fdnLP[2], h.fdnLP[3],
		} {
			if isSubnormal64(st) {
				t.Fatalf("kit %s internal float64 state leaked subnormal after 4s tail: %g", kit, st)
			}
		}
	}
}
