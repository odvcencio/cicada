//go:build !tinygo

package plucked

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

func midiToHz(midi int) float64 {
	return 440.0 * detmath.Exp2((float64(midi)-69.0)/12.0)
}

func rmsAndPeak(s *Synth, frames int) (rms, peak float64) {
	var sumSq float64
	for range frames {
		l, r := s.NextStereo()
		fl, fr := float64(l), float64(r)
		m := 0.5 * (fl + fr)
		sumSq += m * m
		if a := math.Abs(fl); a > peak {
			peak = a
		}
		if a := math.Abs(fr); a > peak {
			peak = a
		}
	}
	return math.Sqrt(sumSq / float64(frames)), peak
}

func renderMono(s *Synth, frames int) []float64 {
	out := make([]float64, frames)
	for i := range frames {
		l, r := s.NextStereo()
		out[i] = 0.5 * (float64(l) + float64(r))
	}
	return out
}

// estimatePitchHz measures the fundamental frequency near expectedHz using
// normalized autocorrelation with parabolic peak interpolation, verified
// against a high-resolution DFT scan around the fundamental.
func estimatePitchHz(samples []float64, sr float64, expectedHz float64) float64 {
	n := len(samples)
	// Expected lag in samples; search +/- 18% around it.
	expLag := sr / expectedHz
	minLag := int(math.Floor(expLag * 0.82))
	maxLag := int(math.Ceil(expLag * 1.18))
	if minLag < 4 {
		minLag = 4
	}
	if maxLag > n/2 {
		maxLag = n / 2
	}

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
			a := samples[i]
			b := samples[i+lag]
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

	// Parabolic interpolation around bestLag for sub-sample precision.
	refinedLag := float64(bestLag)
	if bestLag > minLag && bestLag < maxLag {
		y0 := corr[bestLag-1]
		y1 := corr[bestLag]
		y2 := corr[bestLag+1]
		denom := y0 - 2*y1 + y2
		if math.Abs(denom) > 1e-12 {
			delta := 0.5 * (y0 - y2) / denom
			if delta > -1 && delta < 1 {
				refinedLag += delta
			}
		}
	}
	return sr / refinedLag
}

// dftPeakNear scans a Hann-windowed signal with fine frequency resolution
// (+/- 25 cents) to cross-check fundamental tuning.
func dftPeakNear(samples []float64, sr, expectedHz float64) float64 {
	n := len(samples)
	win := make([]float64, n)
	for i := range n {
		w := 0.5 * (1.0 - detmath.Cos(2*math.Pi*float64(i)/float64(n-1)))
		win[i] = samples[i] * w
	}
	bestHz := expectedHz
	bestMag := -1.0
	// Scan -25..+25 cents in 0.25-cent steps.
	for step := -100; step <= 100; step++ {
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

// spectralCentroidAndBands computes spectral centroid (Hz) and band energy
// fractions over a 4096-sample Hann-windowed buffer.
func spectralCentroidAndBands(samples []float64, sr float64) (centroidHz, lowFrac, midFrac, highFrac float64) {
	const nFFT = 4096
	if len(samples) < nFFT {
		return 0, 0, 0, 0
	}
	buf := make([]float64, nFFT)
	for i := range nFFT {
		w := 0.5 * (1.0 - detmath.Cos(2*math.Pi*float64(i)/float64(nFFT-1)))
		buf[i] = samples[i] * w
	}
	var num, den, lowE, midE, highE float64
	// Bins covering 35 Hz..10 kHz.
	maxBin := int(10000.0 * float64(nFFT) / sr)
	if maxBin > nFFT/2-1 {
		maxBin = nFFT/2 - 1
	}
	for k := 3; k <= maxBin; k++ {
		hz := float64(k) * sr / float64(nFFT)
		if hz < 35 {
			continue
		}
		var re, im float64
		step := 2 * math.Pi * float64(k) / float64(nFFT)
		for i := 0; i < nFFT; i += 2 {
			s, c := detmath.Sincos(step * float64(i))
			re += buf[i] * c
			im -= buf[i] * s
		}
		p := re*re + im*im
		num += hz * p
		den += p
		switch {
		case hz < 250:
			lowE += p
		case hz < 1100:
			midE += p
		default:
			highE += p
		}
	}
	if den > 0 {
		centroidHz = num / den
		lowFrac = lowE / den
		midFrac = midE / den
		highFrac = highE / den
	}
	return centroidHz, lowFrac, midFrac, highFrac
}

func TestProfilesNamesParsingAndValidation(t *testing.T) {
	if !Enabled {
		t.Fatal("expected Enabled=true on !tinygo build")
	}
	if MaxVoices != 12 {
		t.Fatalf("MaxVoices = %d, want 12", MaxVoices)
	}
	if ProfileCount != 10 {
		t.Fatalf("ProfileCount = %d, want 10", ProfileCount)
	}
	for i := range ProfileCount {
		p := Profile(i)
		name := p.String()
		parsed, ok := ParseProfile(name)
		if !ok || parsed != p {
			t.Fatalf("ParseProfile(%q) = (%v, %v), want (%v, true)", name, parsed, ok, p)
		}
		wantBass := i < 5
		if p.IsBass() != wantBass {
			t.Fatalf("profile %s IsBass()=%v, want %v", name, p.IsBass(), wantBass)
		}
	}
	if _, ok := ParseProfile("nonexistent"); ok {
		t.Fatal("ParseProfile accepted unknown name")
	}
	if got := Profile(99).String(); got != "unknown" {
		t.Fatalf("unknown profile String() = %q", got)
	}

	if err := DefaultBassParams().Validate(); err != nil {
		t.Fatalf("DefaultBassParams invalid: %v", err)
	}
	if err := DefaultGuitarParams().Validate(); err != nil {
		t.Fatalf("DefaultGuitarParams invalid: %v", err)
	}

	// Bad sample rates.
	if _, err := New(4000, 1, DefaultBassParams()); err == nil {
		t.Fatal("New accepted sample rate 4000")
	}
	if _, err := New(250000, 1, DefaultBassParams()); err == nil {
		t.Fatal("New accepted sample rate 250000")
	}

	// Bad parameter ranges.
	badCases := []func(*Params){
		func(p *Params) { p.Profile = ProfileCount },
		func(p *Params) { p.Tone = -0.01 },
		func(p *Params) { p.Tone = 1.01 },
		func(p *Params) { p.Body = math.NaN() },
		func(p *Params) { p.Pluck = math.Inf(1) },
		func(p *Params) { p.Damping = -1 },
		func(p *Params) { p.FretNoise = 1.5 },
		func(p *Params) { p.Width = -0.2 },
		func(p *Params) { p.GlideMs = -1 },
		func(p *Params) { p.GlideMs = 500.1 },
		func(p *Params) { p.GlideMs = math.NaN() },
	}
	for i, mutate := range badCases {
		p := DefaultGuitarParams()
		mutate(&p)
		if err := p.Validate(); err == nil {
			t.Fatalf("case %d accepted invalid params %+v", i, p)
		}
		if _, err := New(48000, 42, p); err == nil {
			t.Fatalf("case %d New accepted invalid params %+v", i, p)
		}
	}
}

func TestAllProfilesDeterminismFiniteHeadroomAndZeroAllocs(t *testing.T) {
	const sr = 48000
	const frames = 24000 // 500 ms

	for i := range ProfileCount {
		prof := Profile(i)
		p := DefaultGuitarParams()
		note := 57 // A3 (220 Hz)
		if prof.IsBass() {
			p = DefaultBassParams()
			note = 33 // A1 (55 Hz)
		}
		p.Profile = prof

		renderOnce := func() ([2][frames]float32, float64, float64) {
			s, err := New(sr, 0x13579bdf, p)
			if err != nil {
				t.Fatalf("New(%s): %v", prof, err)
			}
			s.NoteOn(note, 100, false, false)
			var out [2][frames]float32
			var sumSq, peak float64
			for f := range frames {
				l, r := s.NextStereo()
				fl, fr := float64(l), float64(r)
				if math.IsNaN(fl) || math.IsInf(fl, 0) || math.IsNaN(fr) || math.IsInf(fr, 0) {
					t.Fatalf("profile %s frame %d nonfinite (%v, %v)", prof, f, l, r)
				}
				if subnormal.Is(l) || subnormal.Is(r) {
					t.Fatalf("profile %s frame %d subnormal (%v, %v)", prof, f, l, r)
				}
				out[0][f], out[1][f] = l, r
				m := 0.5 * (fl + fr)
				sumSq += m * m
				peak = max(peak, math.Abs(fl), math.Abs(fr))
			}
			return out, math.Sqrt(sumSq / float64(frames)), peak
		}

		a, rms, peak := renderOnce()
		b, _, _ := renderOnce()
		if a != b {
			t.Fatalf("profile %s not bit-deterministic across identical runs", prof)
		}

		// Verify Reset() produces bit-identical output to a fresh Synth.
		s, err := New(sr, 0x13579bdf, p)
		if err != nil {
			t.Fatal(err)
		}
		s.NoteOn(note+5, 120, false, true)
		for range 4000 {
			s.NextStereo()
		}
		s.Reset()
		s.NoteOn(note, 100, false, false)
		for f := range frames {
			l, r := s.NextStereo()
			if math.Float32bits(l) != math.Float32bits(a[0][f]) || math.Float32bits(r) != math.Float32bits(a[1][f]) {
				t.Fatalf("profile %s Reset() mismatch at frame %d", prof, f)
			}
		}

		rmsDB := 20 * math.Log10(rms)
		t.Logf("profile %-10s note=%2d rms=%.5f (%.2f dBFS) peak=%.4f", prof, note, rms, rmsDB, peak)

		// Single-note RMS headroom check:
		// Sustained profiles target ~-18..-22 dBFS (allow -16..-24 dBFS margin);
		// palm-muted funk chop decays fast so allow slightly lower 500ms average (-16..-26 dBFS).
		minDB := -24.0
		if prof == ProfileMuted {
			minDB = -26.5
		}
		if rmsDB < minDB || rmsDB > -15.5 {
			t.Errorf("profile %s single-note RMS %.2f dBFS outside musical target [%.1f, -15.5]", prof, rmsDB, minDB)
		}
		if peak >= 0.98 {
			t.Fatalf("profile %s single-note peak %.4f >= 0.98", prof, peak)
		}

		// Zero allocations per run on NextStereo, NoteOn, NoteOff, SetParams, SetPitchBend.
		sAlloc, _ := New(sr, 7, p)
		sAlloc.NoteOn(note, 96, false, false)
		if allocs := testing.AllocsPerRun(500, func() { sAlloc.NextStereo() }); allocs != 0 {
			t.Fatalf("profile %s NextStereo allocated %g", prof, allocs)
		}
		if allocs := testing.AllocsPerRun(100, func() { sAlloc.NoteOn(note, 96, false, false) }); allocs != 0 {
			t.Fatalf("profile %s NoteOn allocated %g", prof, allocs)
		}
		if allocs := testing.AllocsPerRun(100, func() { sAlloc.NoteOff(note) }); allocs != 0 {
			t.Fatalf("profile %s NoteOff allocated %g", prof, allocs)
		}
		if allocs := testing.AllocsPerRun(100, func() { _ = sAlloc.SetParams(p) }); allocs != 0 {
			t.Fatalf("profile %s SetParams allocated %g", prof, allocs)
		}
		if allocs := testing.AllocsPerRun(100, func() { sAlloc.SetPitchBend(50) }); allocs != 0 {
			t.Fatalf("profile %s SetPitchBend allocated %g", prof, allocs)
		}
	}
}

func TestPitchAccuracyBassAndGuitar(t *testing.T) {
	const sr = 48000

	type pitchCase struct {
		prof Profile
		midi int
		name string
	}
	cases := []pitchCase{
		// Bass: E1 (28), A1 (33), D2 (38), G2 (43) across bass profiles.
		{ProfilePBass, 28, "E1"},
		{ProfilePBass, 33, "A1"},
		{ProfilePBass, 38, "D2"},
		{ProfileJBass, 28, "E1"},
		{ProfileJBass, 33, "A1"},
		{ProfileJBass, 38, "D2"},
		{ProfileUpright, 28, "E1"},
		{ProfileUpright, 33, "A1"},
		{ProfileUpright, 38, "D2"},
		{ProfileFretless, 28, "E1"},
		{ProfileFretless, 33, "A1"},
		{ProfilePickBass, 28, "E1"},
		{ProfilePickBass, 38, "D2"},
		// Guitar: E2 (40), A3 (57), E4 (64), E5 (76) across guitar profiles.
		{ProfileSteel, 40, "E2"},
		{ProfileSteel, 57, "A3"},
		{ProfileSteel, 64, "E4"},
		{ProfileSteel, 76, "E5"},
		{ProfileNylon, 40, "E2"},
		{ProfileNylon, 57, "A3"},
		{ProfileNylon, 64, "E4"},
		{ProfileClean, 40, "E2"},
		{ProfileClean, 57, "A3"},
		{ProfileClean, 64, "E4"},
		{ProfileJazz, 40, "E2"},
		{ProfileJazz, 57, "A3"},
		{ProfileJazz, 64, "E4"},
		{ProfileMuted, 40, "E2"},
		{ProfileMuted, 57, "A3"},
		{ProfileMuted, 64, "E4"},
	}

	for _, tc := range cases {
		p := DefaultGuitarParams()
		if tc.prof.IsBass() {
			p = DefaultBassParams()
		}
		p.Profile = tc.prof
		p.FretNoise = 0 // isolate string pitch cleanly
		s, err := New(sr, 42, p)
		if err != nil {
			t.Fatal(err)
		}
		s.NoteOn(tc.midi, 108, false, false)

		// Skip initial transient (80 ms, or 35 ms for short muted chop), then analyze steady ring.
		skip := int(0.080 * sr)
		winLen := 8192
		if tc.prof == ProfileMuted {
			skip = int(0.025 * sr)
			winLen = 4096
		}
		for range skip {
			s.NextStereo()
		}
		buf := renderMono(s, winLen)
		wantHz := midiToHz(tc.midi)
		acHz := estimatePitchHz(buf, sr, wantHz)
		acCents := 1200.0 * detmath.Log2(acHz/wantHz)
		dftHz := dftPeakNear(buf, sr, wantHz)
		dftCents := 1200.0 * detmath.Log2(dftHz/wantHz)

		t.Logf("%-9s %s (MIDI %2d, %.2f Hz): autocorr=%.2f Hz (%+.2f c) | dft=%.2f Hz (%+.2f c)",
			tc.prof, tc.name, tc.midi, wantHz, acHz, acCents, dftHz, dftCents)

		if math.Abs(acCents) > 6.0 {
			t.Errorf("%s %s autocorrelation pitch error %+.2f cents exceeds +/-6 cents", tc.prof, tc.name, acCents)
		}
		if math.Abs(dftCents) > 6.0 {
			t.Errorf("%s %s DFT pitch error %+.2f cents exceeds +/-6 cents", tc.prof, tc.name, dftCents)
		}
	}
}

func TestSpectralDistinctionBassAndGuitarProfiles(t *testing.T) {
	const sr = 48000

	measure := func(prof Profile, midi int) (centroid, lowF, midF, highF, earlyRMS, lateRMS float64) {
		p := DefaultGuitarParams()
		if prof.IsBass() {
			p = DefaultBassParams()
		}
		p.Profile = prof
		s, err := New(sr, 99, p)
		if err != nil {
			t.Fatal(err)
		}
		s.NoteOn(midi, 105, false, false)
		buf := renderMono(s, sr/2) // 500 ms

		// Early RMS (0..120 ms) vs late RMS (250..450 ms) for decay comparison.
		var eSum, lSum float64
		eN := int(0.120 * sr)
		lStart := int(0.250 * sr)
		lEnd := int(0.450 * sr)
		for i := range eN {
			eSum += buf[i] * buf[i]
		}
		for i := lStart; i < lEnd; i++ {
			lSum += buf[i] * buf[i]
		}
		earlyRMS = math.Sqrt(eSum / float64(eN))
		lateRMS = math.Sqrt(lSum / float64(lEnd-lStart))

		// Spectrum starting 15 ms in (capturing post-attack tone & body character).
		centroid, lowF, midF, highF = spectralCentroidAndBands(buf[720:720+4096], sr)
		return
	}

	// Bass comparison on A1 (MIDI 33, 55 Hz) and D2 (MIDI 38, 73.4 Hz).
	upC, upLow, upMid, upHi, _, _ := measure(ProfileUpright, 33)
	pbC, pbLow, pbMid, pbHi, _, _ := measure(ProfilePBass, 33)
	jbC, jbLow, jbMid, jbHi, _, _ := measure(ProfileJBass, 33)
	t.Logf("Bass A1 upright: cent=%.1f Hz (L=%.2f M=%.2f H=%.2f)", upC, upLow, upMid, upHi)
	t.Logf("Bass A1 pbass  : cent=%.1f Hz (L=%.2f M=%.2f H=%.2f)", pbC, pbLow, pbMid, pbHi)
	t.Logf("Bass A1 jbass  : cent=%.1f Hz (L=%.2f M=%.2f H=%.2f)", jbC, jbLow, jbMid, jbHi)

	// Upright should be warmest (lowest centroid, highest sub/low wood share);
	// P-bass warmer than J-bass; J-bass brightest with highest upper-mid/high growl.
	if !(upC < pbC && pbC < jbC) {
		t.Fatalf("expected bass centroid ordering upright (%.1f) < pbass (%.1f) < jbass (%.1f)", upC, pbC, jbC)
	}
	if upLow <= jbLow {
		t.Fatalf("expected upright low-band share (%.3f) > jbass (%.3f)", upLow, jbLow)
	}

	// Guitar comparison on A3 (MIDI 57, 220 Hz) and E3 (MIDI 52, 164.8 Hz).
	nyC, nyLow, nyMid, nyHi, nyEarly, nyLate := measure(ProfileNylon, 52)
	stC, stLow, stMid, stHi, stEarly, stLate := measure(ProfileSteel, 52)
	muC, muLow, muMid, muHi, muEarly, muLate := measure(ProfileMuted, 52)
	t.Logf("Guitar E3 nylon: cent=%.1f Hz (L=%.2f M=%.2f H=%.2f) decay=%.3f", nyC, nyLow, nyMid, nyHi, nyLate/nyEarly)
	t.Logf("Guitar E3 steel: cent=%.1f Hz (L=%.2f M=%.2f H=%.2f) decay=%.3f", stC, stLow, stMid, stHi, stLate/stEarly)
	t.Logf("Guitar E3 muted: cent=%.1f Hz (L=%.2f M=%.2f H=%.2f) decay=%.3f", muC, muLow, muMid, muHi, muLate/muEarly)

	// Steel must be markedly brighter than nylon.
	if stC <= nyC*1.25 {
		t.Fatalf("expected steel centroid (%.1f Hz) markedly brighter than nylon (%.1f Hz)", stC, nyC)
	}
	// Muted must decay dramatically faster than both steel and nylon.
	muRatio := muLate / muEarly
	stRatio := stLate / stEarly
	nyRatio := nyLate / nyEarly
	if !(muRatio < stRatio*0.45 && muRatio < nyRatio*0.55) {
		t.Fatalf("expected muted decay ratio (%.3f) much tighter than steel (%.3f) and nylon (%.3f)", muRatio, stRatio, nyRatio)
	}
}

func TestControlsTonePluckDampingAndBassMonoSub140Hz(t *testing.T) {
	const sr = 48000

	// 1. Tone control: low Tone -> darker centroid, high Tone -> brighter centroid.
	toneCentroid := func(tone float64) float64 {
		p := DefaultGuitarParams()
		p.Profile = ProfileSteel
		p.Tone = tone
		s, _ := New(sr, 11, p)
		s.NoteOn(52, 100, false, false)
		buf := renderMono(s, 6000)
		c, _, _, _ := spectralCentroidAndBands(buf[500:500+4096], sr)
		return c
	}
	cDark := toneCentroid(0.1)
	cBright := toneCentroid(0.95)
	t.Logf("Tone sweep (steel E3): dark=%.1f Hz, bright=%.1f Hz", cDark, cBright)
	if cBright <= cDark*1.4 {
		t.Fatalf("Tone had insufficient effect: dark=%.1f Hz, bright=%.1f Hz", cDark, cBright)
	}

	// 2. Pluck position control: Pluck=0 (neck, warm fundamental) vs Pluck=1 (bridge, bright upper harmonics).
	pluckCentroid := func(pluck float64) float64 {
		p := DefaultGuitarParams()
		p.Profile = ProfileClean
		p.Pluck = pluck
		s, _ := New(sr, 12, p)
		s.NoteOn(45, 100, false, false) // A2
		buf := renderMono(s, 6000)
		c, _, _, _ := spectralCentroidAndBands(buf[500:500+4096], sr)
		return c
	}
	cNeck := pluckCentroid(0.0)
	cBridge := pluckCentroid(1.0)
	t.Logf("Pluck sweep (clean A2): neck=%.1f Hz, bridge=%.1f Hz", cNeck, cBridge)
	if cBridge <= cNeck*1.2 {
		t.Fatalf("Pluck position did not brighten toward bridge: neck=%.1f Hz, bridge=%.1f Hz", cNeck, cBridge)
	}

	// 3. Damping control: low Damping sustains much longer than high Damping.
	dampTailRMS := func(damp float64) float64 {
		p := DefaultBassParams()
		p.Profile = ProfilePBass
		p.Damping = damp
		s, _ := New(sr, 13, p)
		s.NoteOn(38, 100, false, false) // D2
		for range sr / 2 {              // skip first 500 ms
			s.NextStereo()
		}
		rms, _ := rmsAndPeak(s, sr/2) // measure 500..1000 ms tail
		return rms
	}
	tailOpen := dampTailRMS(0.05)
	tailDamped := dampTailRMS(0.95)
	t.Logf("Damping sweep (pbass D2 0.5..1.0s tail): open=%.5f, damped=%.5f", tailOpen, tailDamped)
	if tailOpen <= tailDamped*3.0 {
		t.Fatalf("Damping did not shorten sustain cleanly: open=%.5f, damped=%.5f", tailOpen, tailDamped)
	}

	// 4. Sub-140 Hz mono phase-coherence on ALL 5 bass profiles even at Width=1.0!
	for _, prof := range []Profile{ProfilePBass, ProfileJBass, ProfileUpright, ProfileFretless, ProfilePickBass} {
		p := DefaultBassParams()
		p.Profile = prof
		p.Width = 1.0
		s, _ := New(sr, 21, p)
		s.NoteOn(28, 110, false, false) // E1 (41.2 Hz)
		s.NoteOn(35, 95, false, false)  // B1 (61.7 Hz)

		// Lowpass L and R at 135 Hz to inspect sub-140 Hz phase coherence.
		var lpL, lpR biquad
		lpL.setLowpass(135, 0.70710678, sr)
		lpR.setLowpass(135, 0.70710678, sr)
		var midE, sideE float64
		for range sr / 2 {
			l, r := s.NextStereo()
			ll := lpL.process(float64(l))
			rr := lpR.process(float64(r))
			m := 0.5 * (ll + rr)
			sd := 0.5 * (ll - rr)
			midE += m * m
			sideE += sd * sd
		}
		sideRatioDB := 10 * math.Log10((sideE+1e-24)/(midE+1e-24))
		t.Logf("Bass %-9s Width=1.0 sub-140Hz side/mid = %.1f dB", prof, sideRatioDB)
		if sideRatioDB > -28.0 {
			t.Fatalf("bass profile %s sub-140 Hz side energy too high: %.1f dB", prof, sideRatioDB)
		}
	}

	// 5. Guitar stereo width: Width=0 is strict mono, Width=0.8 produces measurable stereo image.
	pMono := DefaultGuitarParams()
	pMono.Profile = ProfileSteel
	pMono.Width = 0.0
	sMono, _ := New(sr, 33, pMono)
	sMono.NoteOn(52, 100, false, false)
	sMono.NoteOn(59, 100, false, false)
	var monoDiff float64
	for range 8000 {
		l, r := sMono.NextStereo()
		monoDiff += math.Abs(float64(l) - float64(r))
	}
	if monoDiff > 1e-5 {
		t.Fatalf("guitar Width=0 had nonzero L-R diff: %g", monoDiff)
	}

	pWide := pMono
	pWide.Width = 0.85
	sWide, _ := New(sr, 33, pWide)
	sWide.NoteOn(52, 100, false, false)
	sWide.NoteOn(59, 100, false, false)
	var wideMidE, wideSideE float64
	for range 12000 {
		l, r := sWide.NextStereo()
		m := 0.5 * (float64(l) + float64(r))
		sd := 0.5 * (float64(l) - float64(r))
		wideMidE += m * m
		wideSideE += sd * sd
	}
	wideSideDB := 10 * math.Log10((wideSideE+1e-24)/(wideMidE+1e-24))
	t.Logf("Guitar steel Width=0.85 side/mid = %.1f dB", wideSideDB)
	if wideSideDB < -26.0 || wideSideDB > -4.0 {
		t.Fatalf("guitar stereo width out of musical range: %.1f dB", wideSideDB)
	}
}

func TestGlideContinuityAndPitchBend(t *testing.T) {
	const sr = 48000
	p := DefaultBassParams()
	p.Profile = ProfileFretless
	p.GlideMs = 90
	p.FretNoise = 0.25
	s, err := New(sr, 55, p)
	if err != nil {
		t.Fatal(err)
	}

	// Start on A1 (MIDI 33, 55 Hz), hold 180 ms, then legato slide to E2 (MIDI 40, 82.41 Hz).
	s.NoteOn(33, 105, false, false)
	prevL, prevR := float32(0), float32(0)
	var maxStepBefore float64
	for range int(0.180 * sr) {
		l, r := s.NextStereo()
		maxStepBefore = max(maxStepBefore, math.Abs(float64(l-prevL)), math.Abs(float64(r-prevR)))
		prevL, prevR = l, r
	}

	s.NoteOn(40, 105, true, false)
	var maxStepAtSlide float64
	slideBuf := make([]float64, int(0.420*sr))
	for i := range slideBuf {
		l, r := s.NextStereo()
		if i < 64 {
			maxStepAtSlide = max(maxStepAtSlide, math.Abs(float64(l-prevL)), math.Abs(float64(r-prevR)))
		}
		prevL, prevR = l, r
		slideBuf[i] = 0.5 * (float64(l) + float64(r))
	}

	// Verify no hard click at the slide boundary.
	if maxStepAtSlide > 0.15 {
		t.Fatalf("click detected at slide transition: max sample step %.4f", maxStepAtSlide)
	}

	// Pitch mid-glide (~30..100 ms) should lie strictly between A1 (55 Hz) and E2 (82.4 Hz),
	// and settled pitch (~200..400 ms) should be within 6 cents of E2 (82.41 Hz).
	settledHz := estimatePitchHz(slideBuf[int(0.200*sr):int(0.380*sr)], sr, midiToHz(40))
	settledCents := 1200.0 * detmath.Log2(settledHz/midiToHz(40))
	midHz := estimatePitchHz(slideBuf[int(0.015*sr):int(0.080*sr)], sr, 67.0)
	t.Logf("Fretless slide A1->E2: mid=%.2f Hz, settled=%.2f Hz (%+.2f cents), maxStep=%.5f", midHz, settledHz, settledCents, maxStepAtSlide)
	if !(midHz > 57.0 && midHz < 79.0) {
		t.Fatalf("expected intermediate glide pitch between 57..79 Hz, got %.2f Hz", midHz)
	}
	if math.Abs(settledCents) > 6.0 {
		t.Fatalf("settled slide pitch error %+.2f cents exceeds +/-6 cents", settledCents)
	}

	// Pitch bend +200 cents (+2 semitones: E2 -> F#2, MIDI 42).
	s.SetPitchBend(200)
	for range int(0.060 * sr) {
		s.NextStereo()
	}
	bendBuf := renderMono(s, 8192)
	wantBendHz := midiToHz(42)
	gotBendHz := estimatePitchHz(bendBuf, sr, wantBendHz)
	bendCents := 1200.0 * detmath.Log2(gotBendHz/wantBendHz)
	t.Logf("PitchBend +200c (E2->F#2): got=%.2f Hz (want %.2f Hz, %+.2f cents)", gotBendHz, wantBendHz, bendCents)
	if math.Abs(bendCents) > 6.0 {
		t.Fatalf("pitch bend +200c error %+.2f cents exceeds +/-6 cents", bendCents)
	}
}

func TestPolyphonicChordHeadroomAndClickFreeVoiceStealing(t *testing.T) {
	const sr = 48000
	p := DefaultGuitarParams()
	p.Profile = ProfileSteel
	p.Width = 0.6
	s, err := New(sr, 777, p)
	if err != nil {
		t.Fatal(err)
	}

	// Play a dense 6-string guitar chord first and check chord peak < 0.98.
	chord := []int{40, 47, 52, 56, 59, 64} // E major open guitar chord
	for _, n := range chord {
		s.NoteOn(n, 118, false, true)
	}
	var peak, maxDelta float64
	prevL, prevR := float32(0), float32(0)
	for range 8000 {
		l, r := s.NextStereo()
		peak = max(peak, math.Abs(float64(l)), math.Abs(float64(r)))
		prevL, prevR = l, r
	}
	if peak >= 0.98 {
		t.Fatalf("6-string chord peak %.4f >= 0.98", peak)
	}

	// Flood beyond MaxVoices (18 more distinct notes) to force multiple voice steals
	// while measuring instantaneous sample-to-sample step at every steal boundary.
	for i := range 18 {
		note := 42 + (i*3)%32
		s.NoteOn(note, 110, false, false)
		for f := range 320 {
			l, r := s.NextStereo()
			if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
				t.Fatalf("nonfinite sample during voice steal %d", i)
			}
			peak = max(peak, math.Abs(float64(l)), math.Abs(float64(r)))
			if f == 0 {
				// First sample immediately after stealing: de-click tail must prevent hard jump.
				step := max(math.Abs(float64(l-prevL)), math.Abs(float64(r-prevR)))
				if step > maxDelta {
					maxDelta = step
				}
			}
			prevL, prevR = l, r
		}
	}
	t.Logf("Polyphonic chord + 18 steals: peak=%.4f, maxStealStep=%.5f", peak, maxDelta)
	if peak >= 0.98 {
		t.Fatalf("polyphonic flood peak %.4f >= 0.98", peak)
	}
	if maxDelta > 0.20 {
		t.Fatalf("voice steal produced click jump %.4f", maxDelta)
	}

	// NoteOff(-1) must release all voices cleanly to silence.
	s.NoteOff(-1)
	for range sr { // 1 second after release
		s.NextStereo()
	}
	tailRMS, _ := rmsAndPeak(s, 4096)
	if tailRMS > 1e-3 {
		t.Fatalf("NoteOff(-1) did not silence voices cleanly: tailRMS=%g", tailRMS)
	}
}

func TestBodyFretNoiseLiveSetParamsMultiRateAndDCBlock(t *testing.T) {
	// 1. Body parameter measurably increases wood-body resonance on upright & steel.
	bodyEnergy := func(prof Profile, midi int, body float64) float64 {
		p := DefaultGuitarParams()
		if prof.IsBass() {
			p = DefaultBassParams()
		}
		p.Profile = prof
		p.Body = body
		s, err := New(48000, 101, p)
		if err != nil {
			t.Fatal(err)
		}
		s.NoteOn(midi, 100, false, false)
		rms, _ := rmsAndPeak(s, 12000)
		return rms
	}
	upLowBody := bodyEnergy(ProfileUpright, 33, 0.0)
	upHighBody := bodyEnergy(ProfileUpright, 33, 1.0)
	t.Logf("Upright Body sweep: body=0 rms=%.5f, body=1 rms=%.5f", upLowBody, upHighBody)
	if upHighBody <= upLowBody*1.15 {
		t.Fatalf("Body did not measurably enrich upright body resonance: low=%.5f high=%.5f", upLowBody, upHighBody)
	}

	// 2. FretNoise parameter measurably adds attack transient energy.
	attackRMS := func(fret float64) float64 {
		p := DefaultGuitarParams()
		p.Profile = ProfileSteel
		p.FretNoise = fret
		s, _ := New(48000, 102, p)
		s.NoteOn(52, 115, false, true)
		rms, _ := rmsAndPeak(s, 480) // first 10 ms transient
		return rms
	}
	atkDry := attackRMS(0.0)
	atkFret := attackRMS(1.0)
	t.Logf("Steel FretNoise attack (10ms): dry=%.5f, fret=1.0=%.5f", atkDry, atkFret)
	if atkFret <= atkDry*1.03 {
		t.Fatalf("FretNoise did not measurably enhance attack transient: dry=%.5f fret=%.5f", atkDry, atkFret)
	}

	// 3. Live SetParams during sustain stays finite and click-free, and velocity=0 acts as NoteOff.
	p := DefaultGuitarParams()
	p.Profile = ProfileClean
	s, err := New(48000, 0, p) // also verifies seed=0 works deterministically
	if err != nil {
		t.Fatal(err)
	}
	s.NoteOn(57, 100, false, false)
	var prevL, prevR float32
	for i := range 24000 {
		if i == 4000 {
			p2 := p
			p2.Tone = 0.9
			p2.Pluck = 0.85
			p2.Body = 0.8
			p2.Width = 0.75
			if err := s.SetParams(p2); err != nil {
				t.Fatalf("live SetParams failed: %v", err)
			}
		}
		if i == 12000 {
			s.NoteOn(57, 0, false, false) // velocity=0 -> NoteOff
		}
		l, r := s.NextStereo()
		if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
			t.Fatalf("nonfinite sample during live SetParams at frame %d", i)
		}
		if i == 4000 {
			step := max(math.Abs(float64(l-prevL)), math.Abs(float64(r-prevR)))
			if step > 0.15 {
				t.Fatalf("click at live SetParams boundary: step=%.4f", step)
			}
		}
		prevL, prevR = l, r
	}
	velZeroTail, _ := rmsAndPeak(s, 4096)
	if velZeroTail > 0.015 {
		t.Fatalf("velocity=0 did not release note cleanly: tailRMS=%g", velZeroTail)
	}

	// 4. Multi-sample-rate pitch accuracy & DC removal (44.1 kHz, 48 kHz, 96 kHz).
	for _, sr := range []int{44100, 48000, 96000} {
		for _, tc := range []struct {
			prof Profile
			midi int
		}{
			{ProfilePBass, 28}, // E1 (41.2 Hz)
			{ProfileSteel, 64}, // E4 (329.6 Hz)
		} {
			pr := DefaultGuitarParams()
			if tc.prof.IsBass() {
				pr = DefaultBassParams()
			}
			pr.Profile = tc.prof
			pr.FretNoise = 0
			inst, err := New(sr, 42, pr)
			if err != nil {
				t.Fatalf("New(%d, %s): %v", sr, tc.prof, err)
			}
			inst.NoteOn(tc.midi, 105, false, false)
			// Measure DC average over full 0.5 s render.
			total := sr / 2
			buf := renderMono(inst, total)
			var sum float64
			for _, x := range buf {
				sum += x
			}
			dcMean := math.Abs(sum / float64(total))
			if dcMean > 2e-3 {
				t.Fatalf("sr=%d %s DC offset too large: %g", sr, tc.prof, dcMean)
			}
			// Measure steady-state pitch starting at 80 ms.
			skip := int(0.08 * float64(sr))
			win := int(0.18 * float64(sr))
			wantHz := midiToHz(tc.midi)
			gotHz := estimatePitchHz(buf[skip:skip+win], float64(sr), wantHz)
			cents := 1200.0 * detmath.Log2(gotHz/wantHz)
			t.Logf("sr=%5d %-6s MIDI=%2d pitch=%.2f Hz (%+.2f c) dcMean=%.6f", sr, tc.prof, tc.midi, gotHz, cents, dcMean)
			if math.Abs(cents) > 4.0 {
				t.Fatalf("sr=%d %s MIDI %d pitch error %+.2f cents exceeds +/-4 cents", sr, tc.prof, tc.midi, cents)
			}
		}
	}
}
