//go:build !tinygo

package vocalwind

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

func midiToHz(midi float64) float64 {
	return 440.0 * detmath.Exp2((midi-69.0)/12.0)
}

func measureRMSAndPeak(samplesL, samplesR []float32) (rms, peak float64) {
	sumSq := 0.0
	for i := range samplesL {
		l, r := float64(samplesL[i]), float64(samplesR[i])
		sumSq += 0.5 * (l*l + r*r)
		if a := math.Abs(l); a > peak {
			peak = a
		}
		if a := math.Abs(r); a > peak {
			peak = a
		}
	}
	if len(samplesL) > 0 {
		rms = math.Sqrt(sumSq / float64(len(samplesL)))
	}
	return rms, peak
}

func dbfs(x float64) float64 {
	if x <= 1e-12 {
		return -240
	}
	return 20.0 * detmath.Log10(x)
}

// estimatePitchHz estimates fundamental frequency using fine-grid Goertzel/DFT peak
// search around the expected fundamental frequency (accurate to < 0.1 cents).
func estimatePitchHz(mono []float64, sampleRate, expectedHz float64) float64 {
	n := len(mono)
	// Apply Hann window.
	win := make([]float64, n)
	for i := 0; i < n; i++ {
		w := 0.5 * (1.0 - detmath.Cos(2*math.Pi*float64(i)/float64(n-1)))
		win[i] = mono[i] * w
	}
	evalMag := func(fHz float64) float64 {
		step := 2 * math.Pi * fHz / sampleRate
		re, im := 0.0, 0.0
		for i := 0; i < n; i++ {
			s, c := detmath.Sincos(step * float64(i))
			re += win[i] * c
			im -= win[i] * s
		}
		return re*re + im*im
	}

	// Coarse scan +-50 cents in 2-cent steps, then refine in 0.1-cent steps.
	bestHz := expectedHz
	bestP := -1.0
	for c := -50.0; c <= 50.0; c += 2.0 {
		f := expectedHz * detmath.Exp2(c/1200.0)
		if p := evalMag(f); p > bestP {
			bestP = p
			bestHz = f
		}
	}
	center := bestHz
	for c := -3.0; c <= 3.0; c += 0.1 {
		f := center * detmath.Exp2(c/1200.0)
		if p := evalMag(f); p > bestP {
			bestP = p
			bestHz = f
		}
	}
	return bestHz
}

// dftMag returns the Hann-windowed DFT magnitude at a specific frequency in Hz.
func dftMag(mono []float64, sampleRate, fHz float64) float64 {
	n := len(mono)
	step := 2 * math.Pi * fHz / sampleRate
	re, im := 0.0, 0.0
	for i := 0; i < n; i++ {
		w := 0.5 * (1.0 - detmath.Cos(2*math.Pi*float64(i)/float64(n-1)))
		x := mono[i] * w
		s, c := detmath.Sincos(step * float64(i))
		re += x * c
		im -= x * s
	}
	return math.Sqrt(re*re + im*im)
}

// spectralCentroidHz computes both magnitude-weighted and power-weighted spectral
// centroids over [60 Hz, 10000 Hz].
func spectralCentroidHz(mono []float64, sampleRate float64) (magCentroid, powCentroid float64) {
	n := len(mono)
	win := make([]float64, n)
	for i := 0; i < n; i++ {
		w := 0.5 * (1.0 - detmath.Cos(2*math.Pi*float64(i)/float64(n-1)))
		win[i] = mono[i] * w
	}
	magNum, magDen := 0.0, 0.0
	powNum, powDen := 0.0, 0.0
	kMin := max(1, int(60.0*float64(n)/sampleRate))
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

// bandEnergy computes total Hann-windowed DFT power in [loHz, hiHz].
func bandEnergy(mono []float64, sampleRate, loHz, hiHz float64) float64 {
	n := len(mono)
	win := make([]float64, n)
	for i := 0; i < n; i++ {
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

func TestEnumParsingAndValidation(t *testing.T) {
	if !Enabled {
		t.Fatal("expected Enabled=true on !tinygo build")
	}
	for i := ChoirSection(0); i < ChoirSectionCount; i++ {
		name := i.String()
		got, ok := ParseChoirSection(name)
		if !ok || got != i {
			t.Fatalf("ParseChoirSection(%q) = (%v, %v), want (%v, true)", name, got, ok, i)
		}
	}
	if _, ok := ParseChoirSection("invalid"); ok {
		t.Fatal("ParseChoirSection accepted invalid name")
	}
	if ChoirSectionCount.String() != "unknown" {
		t.Fatalf("out-of-range ChoirSection.String() = %q", ChoirSectionCount.String())
	}

	for i := ChoirVowel(0); i < ChoirVowelCount; i++ {
		name := i.String()
		got, ok := ParseChoirVowel(name)
		if !ok || got != i {
			t.Fatalf("ParseChoirVowel(%q) = (%v, %v), want (%v, true)", name, got, ok, i)
		}
	}
	if _, ok := ParseChoirVowel("zzz"); ok {
		t.Fatal("ParseChoirVowel accepted invalid name")
	}

	for i := WindModel(0); i < WindModelCount; i++ {
		name := i.String()
		got, ok := ParseWindModel(name)
		if !ok || got != i {
			t.Fatalf("ParseWindModel(%q) = (%v, %v), want (%v, true)", name, got, ok, i)
		}
	}
	if _, ok := ParseWindModel("tuba"); ok {
		t.Fatal("ParseWindModel accepted invalid name")
	}

	badChoir := []func(*ChoirParams){
		func(p *ChoirParams) { p.Section = ChoirSectionCount },
		func(p *ChoirParams) { p.Vowel = ChoirVowelCount },
		func(p *ChoirParams) { p.Desks = 0 },
		func(p *ChoirParams) { p.Desks = 9 },
		func(p *ChoirParams) { p.Breath = -0.01 },
		func(p *ChoirParams) { p.Vibrato = 1.01 },
		func(p *ChoirParams) { p.Warmth = math.NaN() },
		func(p *ChoirParams) { p.Spread = math.Inf(1) },
		func(p *ChoirParams) { p.AttackMs = 9.9 },
		func(p *ChoirParams) { p.AttackMs = 1500.1 },
		func(p *ChoirParams) { p.ReleaseMs = 29.9 },
		func(p *ChoirParams) { p.ReleaseMs = 2500.1 },
	}
	for i, mut := range badChoir {
		p := DefaultChoirParams()
		mut(&p)
		if err := p.Validate(); err == nil {
			t.Fatalf("choir bad case %d unexpectedly validated: %+v", i, p)
		}
	}
	if _, err := NewChoir(0, 1, DefaultChoirParams()); err == nil {
		t.Fatal("NewChoir accepted sampleRate=0")
	}

	badWind := []func(*WindParams){
		func(p *WindParams) { p.Model = WindModelCount },
		func(p *WindParams) { p.Breath = -0.1 },
		func(p *WindParams) { p.Vibrato = 1.1 },
		func(p *WindParams) { p.Brightness = math.NaN() },
		func(p *WindParams) { p.GlideMs = -1 },
		func(p *WindParams) { p.GlideMs = 301 },
		func(p *WindParams) { p.Spread = 1.2 },
	}
	for i, mut := range badWind {
		p := DefaultWindParams()
		mut(&p)
		if err := p.Validate(); err == nil {
			t.Fatalf("wind bad case %d unexpectedly validated: %+v", i, p)
		}
	}
	if _, err := NewWind(0, 1, DefaultWindParams()); err == nil {
		t.Fatal("NewWind accepted sampleRate=0")
	}
}

func TestChoirSectionsAndVowelsFiniteDeterministicHeadroomAndZeroAlloc(t *testing.T) {
	const sr = 48000
	const totalFrames = 24000 // 500 ms

	for sec := ChoirSection(0); sec < ChoirSectionCount; sec++ {
		for vow := ChoirVowel(0); vow < ChoirVowelCount; vow++ {
			p := DefaultChoirParams()
			p.Section = sec
			p.Vowel = vow

			render := func(c *Choir) ([]float32, []float32) {
				lBuf := make([]float32, totalFrames)
				rBuf := make([]float32, totalFrames)
				c.NoteOn(60, 100, false, false)
				for i := 0; i < totalFrames; i++ {
					if i == 18000 {
						c.NoteOff(60)
					}
					l, r := c.NextStereo()
					if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
						t.Fatalf("choir %s/%s frame %d nonfinite", sec, vow, i)
					}
					if subnormal.Is(l) || subnormal.Is(r) {
						t.Fatalf("choir %s/%s frame %d subnormal", sec, vow, i)
					}
					lBuf[i], rBuf[i] = l, r
				}
				return lBuf, rBuf
			}

			c1, err := NewChoir(sr, 42, p)
			if err != nil {
				t.Fatal(err)
			}
			c2, err := NewChoir(sr, 42, p)
			if err != nil {
				t.Fatal(err)
			}
			l1, r1 := render(c1)
			l2, r2 := render(c2)
			for i := range l1 {
				if math.Float32bits(l1[i]) != math.Float32bits(l2[i]) || math.Float32bits(r1[i]) != math.Float32bits(r2[i]) {
					t.Fatalf("choir %s/%s not deterministic at frame %d", sec, vow, i)
				}
			}

			// Reset() must produce exact bit-identical replay.
			c1.Reset()
			l3, r3 := render(c1)
			for i := range l1 {
				if math.Float32bits(l1[i]) != math.Float32bits(l3[i]) || math.Float32bits(r1[i]) != math.Float32bits(r3[i]) {
					t.Fatalf("choir %s/%s Reset() mismatch at frame %d", sec, vow, i)
				}
			}

			// Measure steady-state RMS (after attack, before release: frames 8000..17500).
			rms, peak := measureRMSAndPeak(l1[8000:17500], r1[8000:17500])
			db := dbfs(rms)
			if db < -26.0 || db > -13.0 {
				t.Errorf("choir %s/%s RMS %.2f dBFS out of expected studio range [-26..-13]", sec, vow, db)
			}
			if peak >= 0.98 {
				t.Errorf("choir %s/%s peak %.4f >= 0.98", sec, vow, peak)
			}
			if sec == ChoirMixed || vow == VowelAah {
				t.Logf("choir %-7s/%-5s: RMS=%.2f dBFS peak=%.4f", sec, vow, db, peak)
			}
		}
	}

	// Zero heap allocations on NextStereo, NoteOn, NoteOff, SetPressure.
	p := DefaultChoirParams()
	p.Desks = 8
	c, err := NewChoir(sr, 7, p)
	if err != nil {
		t.Fatal(err)
	}
	c.NoteOn(60, 100, false, false)
	c.NoteOn(64, 96, false, false)
	c.NoteOn(67, 96, false, false)
	if allocs := testing.AllocsPerRun(500, func() { c.NextStereo() }); allocs != 0 {
		t.Fatalf("Choir.NextStereo allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(100, func() {
		c.SetPressure(0.75)
		c.NoteOn(72, 90, false, true)
		c.NoteOff(72)
	}); allocs != 0 {
		t.Fatalf("Choir NoteOn/NoteOff/SetPressure allocated %g", allocs)
	}
}

func TestChoirPitchAccuracy(t *testing.T) {
	const sr = 48000
	notes := []struct {
		sec  ChoirSection
		midi int
	}{
		{ChoirBass, 45},    // A2 = 110 Hz
		{ChoirTenor, 57},   // A3 = 220 Hz
		{ChoirMixed, 60},   // C4 = 261.63 Hz
		{ChoirAlto, 64},    // E4 = 329.63 Hz
		{ChoirSoprano, 72}, // C5 = 523.25 Hz
	}
	for _, tc := range notes {
		p := DefaultChoirParams()
		p.Section = tc.sec
		p.Vowel = VowelOoh // pure fundamental clarity for precise pitch measurement
		p.Vibrato = 0.0    // disable vibrato for static tuning accuracy check
		p.Breath = 0.08
		p.AttackMs = 40
		c, err := NewChoir(sr, 123, p)
		if err != nil {
			t.Fatal(err)
		}
		c.NoteOn(tc.midi, 100, false, false)
		// Skip attack settle (200 ms), then capture 8192 samples.
		for i := 0; i < 9600; i++ {
			c.NextStereo()
		}
		const winN = 8192
		mono := make([]float64, winN)
		for i := 0; i < winN; i++ {
			l, r := c.NextStereo()
			mono[i] = 0.5 * (float64(l) + float64(r))
		}
		wantHz := midiToHz(float64(tc.midi))
		gotHz := estimatePitchHz(mono, sr, wantHz)
		centsErr := 1200.0 * detmath.Log2(gotHz/wantHz)
		t.Logf("choir %s midi=%d: want=%.2f Hz got=%.2f Hz err=%.2f cents", tc.sec, tc.midi, wantHz, gotHz, centsErr)
		if math.Abs(centsErr) > 6.0 {
			t.Fatalf("choir %s midi=%d pitch error %.2f cents exceeds 6 cents", tc.sec, tc.midi, centsErr)
		}
	}
}

func TestChoirVowelSpectralCentroidAndSwellMorph(t *testing.T) {
	const sr = 48000
	measureVowel := func(v ChoirVowel, pressure float64) (magC, powC float64) {
		p := DefaultChoirParams()
		p.Section = ChoirMixed
		p.Vowel = v
		p.AttackMs = 60
		p.Vibrato = 0.2
		c, err := NewChoir(sr, 99, p)
		if err != nil {
			t.Fatal(err)
		}
		c.SetPressure(pressure)
		c.NoteOn(60, 100, false, false)
		for i := 0; i < 12000; i++ {
			c.NextStereo()
		}
		const winN = 4096
		mono := make([]float64, winN)
		for i := 0; i < winN; i++ {
			l, r := c.NextStereo()
			mono[i] = 0.5 * (float64(l) + float64(r))
		}
		return spectralCentroidHz(mono, sr)
	}

	oohMag, oohPow := measureVowel(VowelOoh, 0.5)
	aahMag, aahPow := measureVowel(VowelAah, 0.5)
	eehMag, eehPow := measureVowel(VowelEeh, 0.5)
	mmmMag, mmmPow := measureVowel(VowelMmm, 0.5)

	t.Logf("vowel centroids (mag/pow Hz): mmm=%.0f/%.0f ooh=%.0f/%.0f aah=%.0f/%.0f eeh=%.0f/%.0f",
		mmmMag, mmmPow, oohMag, oohPow, aahMag, aahPow, eehMag, eehPow)

	if !(oohMag < aahMag && aahMag < eehMag) {
		t.Fatalf("vowel magnitude centroids not ordered ooh < aah < eeh: ooh=%.1f aah=%.1f eeh=%.1f", oohMag, aahMag, eehMag)
	}
	if !(oohPow < aahPow && aahPow < eehPow) {
		t.Fatalf("vowel power centroids not ordered ooh < aah < eeh: ooh=%.1f aah=%.1f eeh=%.1f", oohPow, aahPow, eehPow)
	}

	swLowMag, swLowPow := measureVowel(VowelSwell, 0.10)
	swMidMag, swMidPow := measureVowel(VowelSwell, 0.50)
	swHighMag, swHighPow := measureVowel(VowelSwell, 0.95)
	t.Logf("swell centroids (mag/pow Hz): p=0.10: %.0f/%.0f | p=0.50: %.0f/%.0f | p=0.95: %.0f/%.0f",
		swLowMag, swLowPow, swMidMag, swMidPow, swHighMag, swHighPow)

	if !(swLowMag < swMidMag && swMidMag < swHighMag) {
		t.Fatalf("swell vowel did not brighten monotonically with pressure (mag): %.1f, %.1f, %.1f", swLowMag, swMidMag, swHighMag)
	}
	if !(swLowPow < swMidPow && swMidPow < swHighPow) {
		t.Fatalf("swell vowel did not brighten monotonically with pressure (pow): %.1f, %.1f, %.1f", swLowPow, swMidPow, swHighPow)
	}
}

func TestChoirPolyphony12VoicesAndClickFreeStealing(t *testing.T) {
	const sr = 48000
	p := DefaultChoirParams()
	p.Desks = 4
	p.AttackMs = 50
	c, err := NewChoir(sr, 55, p)
	if err != nil {
		t.Fatal(err)
	}
	notes := []int{48, 52, 55, 59, 60, 64, 67, 71, 72, 74, 76, 79, 81, 83} // 14 notes > ChoirMaxVoices(12)
	maxStealDelta := 0.0
	peak := 0.0
	var prevL, prevR float32
	for idx, n := range notes {
		c.NoteOn(n, 108, false, false)
		for i := 0; i < 1200; i++ {
			l, r := c.NextStereo()
			if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
				t.Fatalf("nonfinite polyphonic choir sample at note %d frame %d", idx, i)
			}
			// Measure exact discontinuity at NoteOn / voice-steal boundaries.
			if idx >= ChoirMaxVoices && i < 4 {
				dl := math.Abs(float64(l - prevL))
				dr := math.Abs(float64(r - prevR))
				if dl > maxStealDelta {
					maxStealDelta = dl
				}
				if dr > maxStealDelta {
					maxStealDelta = dr
				}
			}
			if a := max(math.Abs(float64(l)), math.Abs(float64(r))); a > peak {
				peak = a
			}
			prevL, prevR = l, r
		}
	}
	t.Logf("choir 14-note overload/steal: peak=%.4f stealBoundaryMaxStep=%.4f", peak, maxStealDelta)
	if peak >= 0.98 {
		t.Fatalf("choir 14-note peak %.4f >= 0.98", peak)
	}
	if maxStealDelta > 0.20 {
		t.Fatalf("choir voice stealing produced click: stealBoundaryMaxStep=%.4f", maxStealDelta)
	}
	// NoteOff(-1) must release all notes cleanly to silence.
	c.NoteOff(-1)
	for i := 0; i < sr*3; i++ {
		c.NextStereo()
	}
	l, r := c.NextStereo()
	if math.Abs(float64(l)) > 1e-3 || math.Abs(float64(r)) > 1e-3 {
		t.Fatalf("choir NoteOff(-1) did not decay to silence: l=%g r=%g", l, r)
	}
}

func TestWindModelsFiniteDeterministicHeadroomAndZeroAlloc(t *testing.T) {
	const sr = 48000
	const totalFrames = 24000

	for m := WindModel(0); m < WindModelCount; m++ {
		p := DefaultWindParams()
		p.Model = m

		render := func(w *Wind) ([]float32, []float32) {
			lBuf := make([]float32, totalFrames)
			rBuf := make([]float32, totalFrames)
			note := 64 // E4
			if m == WindTenorSax {
				note = 55 // G3
			}
			w.NoteOn(note, 100, false, false)
			for i := 0; i < totalFrames; i++ {
				if i == 18000 {
					w.NoteOff(note)
				}
				l, r := w.NextStereo()
				if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
					t.Fatalf("wind %s frame %d nonfinite", m, i)
				}
				if subnormal.Is(l) || subnormal.Is(r) {
					t.Fatalf("wind %s frame %d subnormal", m, i)
				}
				lBuf[i], rBuf[i] = l, r
			}
			return lBuf, rBuf
		}

		w1, err := NewWind(sr, 77, p)
		if err != nil {
			t.Fatal(err)
		}
		w2, err := NewWind(sr, 77, p)
		if err != nil {
			t.Fatal(err)
		}
		l1, r1 := render(w1)
		l2, r2 := render(w2)
		for i := range l1 {
			if math.Float32bits(l1[i]) != math.Float32bits(l2[i]) || math.Float32bits(r1[i]) != math.Float32bits(r2[i]) {
				t.Fatalf("wind %s not deterministic at frame %d", m, i)
			}
		}

		// Reset() determinism.
		w1.Reset()
		l3, r3 := render(w1)
		for i := range l1 {
			if math.Float32bits(l1[i]) != math.Float32bits(l3[i]) || math.Float32bits(r1[i]) != math.Float32bits(r3[i]) {
				t.Fatalf("wind %s Reset() mismatch at frame %d", m, i)
			}
		}

		rms, peak := measureRMSAndPeak(l1[5000:17500], r1[5000:17500])
		db := dbfs(rms)
		t.Logf("wind %-9s: RMS=%.2f dBFS peak=%.4f", m, db, peak)
		if db < -26.0 || db > -13.0 {
			t.Errorf("wind %s RMS %.2f dBFS out of range [-26..-13]", m, db)
		}
		if peak >= 0.98 {
			t.Errorf("wind %s peak %.4f >= 0.98", m, peak)
		}

		// Zero allocations during hot path.
		wAlloc, _ := NewWind(sr, 77, p)
		wAlloc.NoteOn(64, 100, false, false)
		if allocs := testing.AllocsPerRun(500, func() { wAlloc.NextStereo() }); allocs != 0 {
			t.Fatalf("Wind(%s).NextStereo allocated %g", m, allocs)
		}
		if allocs := testing.AllocsPerRun(100, func() {
			wAlloc.SetPressure(0.8)
			wAlloc.NoteOn(67, 95, true, false)
			wAlloc.NoteOff(67)
		}); allocs != 0 {
			t.Fatalf("Wind(%s) NoteOn/NoteOff/SetPressure allocated %g", m, allocs)
		}
	}
}

func TestWindPitchAccuracy(t *testing.T) {
	const sr = 48000
	cases := []struct {
		model WindModel
		midi  int
	}{
		{WindFlute, 72},    // C5 = 523.25 Hz
		{WindClarinet, 60}, // C4 = 261.63 Hz
		{WindOboe, 69},     // A4 = 440.00 Hz
		{WindAltoSax, 64},  // E4 = 329.63 Hz
		{WindTenorSax, 53}, // F3 = 174.61 Hz
	}
	for _, tc := range cases {
		p := DefaultWindParams()
		p.Model = tc.model
		p.Vibrato = 0.0
		p.Breath = 0.10
		w, err := NewWind(sr, 33, p)
		if err != nil {
			t.Fatal(err)
		}
		w.NoteOn(tc.midi, 100, false, false)
		for i := 0; i < 6000; i++ {
			w.NextStereo()
		}
		const winN = 8192
		mono := make([]float64, winN)
		for i := 0; i < winN; i++ {
			l, r := w.NextStereo()
			mono[i] = 0.5 * (float64(l) + float64(r))
		}
		wantHz := midiToHz(float64(tc.midi))
		gotHz := estimatePitchHz(mono, sr, wantHz)
		centsErr := 1200.0 * detmath.Log2(gotHz/wantHz)
		t.Logf("wind %-9s midi=%d: want=%.2f Hz got=%.2f Hz err=%.2f cents", tc.model, tc.midi, wantHz, gotHz, centsErr)
		if math.Abs(centsErr) > 6.0 {
			t.Fatalf("wind %s midi=%d pitch error %.2f cents exceeds 6 cents", tc.model, tc.midi, centsErr)
		}
	}
}

func TestWindAcousticIdentityClarinetOddFlutePureOboeNasalAndPressure(t *testing.T) {
	const sr = 48000
	const note = 60 // C4 = 261.6256 Hz (chalumeau/mid clarinet, rich harmonics for oboe/flute)
	f0 := midiToHz(float64(note))

	renderSteady := func(m WindModel, vel uint8, pressure float64) []float64 {
		p := DefaultWindParams()
		p.Model = m
		p.Vibrato = 0.0
		p.Breath = 0.25
		w, err := NewWind(sr, 101, p)
		if err != nil {
			t.Fatal(err)
		}
		w.SetPressure(pressure)
		w.NoteOn(note, vel, false, false)
		for i := 0; i < 8000; i++ {
			w.NextStereo()
		}
		const winN = 8192
		mono := make([]float64, winN)
		for i := 0; i < winN; i++ {
			l, r := w.NextStereo()
			mono[i] = 0.5 * (float64(l) + float64(r))
		}
		return mono
	}

	// 1. Flute: pure fundamental dominance.
	flute := renderSteady(WindFlute, 96, 0.5)
	flH1 := dftMag(flute, sr, f0)
	flH2 := dftMag(flute, sr, 2*f0)
	flH3 := dftMag(flute, sr, 3*f0)
	flFundShare := (flH1 * flH1) / (flH1*flH1 + flH2*flH2 + flH3*flH3 + 1e-18)
	t.Logf("flute C4: H1=%.3f H2=%.3f H3=%.3f fundShare=%.3f", flH1, flH2, flH3, flFundShare)
	if flFundShare < 0.78 {
		t.Fatalf("flute fundamental purity too low: fundShare=%.3f (want >= 0.78)", flFundShare)
	}

	// 2. Clarinet: cylindrical closed-pipe odd-harmonic dominance (H3 >> H2, odd energy >> even).
	clar := renderSteady(WindClarinet, 100, 0.55)
	clH1 := dftMag(clar, sr, f0)
	clH2 := dftMag(clar, sr, 2*f0)
	clH3 := dftMag(clar, sr, 3*f0)
	clH4 := dftMag(clar, sr, 4*f0)
	clH5 := dftMag(clar, sr, 5*f0)
	oddPow := clH1*clH1 + clH3*clH3 + clH5*clH5
	evenPow := clH2*clH2 + clH4*clH4
	h3OverH2DB := 20.0 * detmath.Log10((clH3+1e-9)/(clH2+1e-9))
	t.Logf("clarinet C4: H1=%.3f H2=%.3f H3=%.3f H4=%.3f H5=%.3f H3/H2=+%.1f dB oddRatio=%.3f",
		clH1, clH2, clH3, clH4, clH5, h3OverH2DB, oddPow/(oddPow+evenPow+1e-18))
	if h3OverH2DB < 10.0 {
		t.Fatalf("clarinet H3/H2 dominance too weak: +%.1f dB (want >= +10 dB)", h3OverH2DB)
	}
	if oddPow/(oddPow+evenPow+1e-18) < 0.90 {
		t.Fatalf("clarinet odd-harmonic ratio too low: %.3f", oddPow/(oddPow+evenPow+1e-18))
	}

	// Clarinet upper register (C5=72, G5=79) should naturally open even harmonics relative to C4.
	pUpper := DefaultWindParams()
	pUpper.Model = WindClarinet
	pUpper.Vibrato = 0
	wUp, _ := NewWind(sr, 101, pUpper)
	wUp.NoteOn(76, 100, false, false) // E5
	for i := 0; i < 8000; i++ {
		wUp.NextStereo()
	}
	clUp := make([]float64, 8192)
	for i := range clUp {
		l, r := wUp.NextStereo()
		clUp[i] = 0.5 * (float64(l) + float64(r))
	}
	fUp := midiToHz(76)
	upEvenRatio := dftMag(clUp, sr, 2*fUp) / (dftMag(clUp, sr, fUp) + 1e-9)
	loEvenRatio := clH2 / (clH1 + 1e-9)
	t.Logf("clarinet even/H1 ratio: chalumeau C4=%.3f clarion E5=%.3f", loEvenRatio, upEvenRatio)
	if upEvenRatio <= loEvenRatio*1.5 {
		t.Fatalf("clarinet upper register did not open even harmonics: low=%.3f high=%.3f", loEvenRatio, upEvenRatio)
	}

	// 3. Oboe: strong nasal formant energy around ~1.1 kHz & ~2.7 kHz compared to flute & clarinet.
	oboe := renderSteady(WindOboe, 100, 0.55)
	obNasal := bandEnergy(oboe, sr, 900, 1400) + bandEnergy(oboe, sr, 2350, 3100)
	obTotal := bandEnergy(oboe, sr, 100, 6000) + 1e-18
	obNasalShare := obNasal / obTotal

	flNasal := bandEnergy(flute, sr, 900, 1400) + bandEnergy(flute, sr, 2350, 3100)
	flTotal := bandEnergy(flute, sr, 100, 6000) + 1e-18
	flNasalShare := flNasal / flTotal

	clNasal := bandEnergy(clar, sr, 900, 1400) + bandEnergy(clar, sr, 2350, 3100)
	clTotal := bandEnergy(clar, sr, 100, 6000) + 1e-18
	clNasalShare := clNasal / clTotal

	t.Logf("nasal formant (1.1k+2.7k) share: oboe=%.3f clarinet=%.3f flute=%.3f", obNasalShare, clNasalShare, flNasalShare)
	if obNasalShare <= flNasalShare*3.0 || obNasalShare <= clNasalShare*1.6 || obNasalShare < 0.35 {
		t.Fatalf("oboe nasal formant presence too weak: oboe=%.3f clarinet=%.3f flute=%.3f", obNasalShare, clNasalShare, flNasalShare)
	}

	// 4. Alto Sax vs Tenor Sax distinct formant centroid + expressive pressure (amplitude & brilliance).
	altoLow := renderSteady(WindAltoSax, 80, 0.15)
	altoHigh := renderSteady(WindAltoSax, 110, 0.92)
	tenorMid := renderSteady(WindTenorSax, 96, 0.55)
	altoMid := renderSteady(WindAltoSax, 96, 0.55)

	aLowMag, _ := spectralCentroidHz(altoLow, sr)
	aHighMag, _ := spectralCentroidHz(altoHigh, sr)
	aMidMag, _ := spectralCentroidHz(altoMid, sr)
	tMidMag, _ := spectralCentroidHz(tenorMid, sr)

	rmsOf := func(x []float64) float64 {
		s := 0.0
		for _, v := range x {
			s += v * v
		}
		return math.Sqrt(s / float64(len(x)))
	}
	rmsLow := rmsOf(altoLow)
	rmsHigh := rmsOf(altoHigh)
	t.Logf("alto_sax pressure: p=0.15 centroid=%.0f Hz rms=%.4f | p=0.92 centroid=%.0f Hz rms=%.4f", aLowMag, rmsLow, aHighMag, rmsHigh)
	t.Logf("sax distinction at C4: tenor=%.0f Hz alto=%.0f Hz", tMidMag, aMidMag)

	if !(rmsHigh > rmsLow*1.5) {
		t.Fatalf("wind SetPressure did not increase amplitude clearly: low=%.4f high=%.4f", rmsLow, rmsHigh)
	}
	if !(aHighMag > aLowMag*1.25) {
		t.Fatalf("wind SetPressure did not brighten spectrum clearly: low=%.0f Hz high=%.0f Hz", aLowMag, aHighMag)
	}
	if !(tMidMag < aMidMag) {
		t.Fatalf("tenor_sax (%.0f Hz) should be warmer/deeper than alto_sax (%.0f Hz)", tMidMag, aMidMag)
	}
}

func TestVibratoModulationAndGlideContinuity(t *testing.T) {
	const sr = 48000

	// 1. Choir vibrato modulation: after vibrato onset (>450 ms), instantaneous pitch/AM
	// varies measurably when Vibrato=0.85 compared to Vibrato=0.0.
	measureChoirVibVariance := func(vib float64) float64 {
		p := DefaultChoirParams()
		p.Desks = 1 // single singer makes vibrato pitch oscillation directly measurable
		p.Vowel = VowelOoh
		p.Vibrato = vib
		p.Breath = 0.02
		p.AttackMs = 40
		c, _ := NewChoir(sr, 17, p)
		c.NoteOn(60, 100, false, false)
		// Skip 450 ms so vibrato onset delay (~200 ms) + ramp completes.
		for i := 0; i < int(0.45*sr); i++ {
			c.NextStereo()
		}
		// Measure pitch across 12 short 35 ms windows (~420 ms > 2 vibrato cycles).
		const wLen = 1680
		wantHz := midiToHz(60)
		pitches := make([]float64, 12)
		for k := range pitches {
			buf := make([]float64, wLen)
			for i := range buf {
				l, r := c.NextStereo()
				buf[i] = 0.5 * (float64(l) + float64(r))
			}
			pitches[k] = estimatePitchHz(buf, sr, wantHz)
		}
		lo, hi := pitches[0], pitches[0]
		for _, f := range pitches[1:] {
			if f < lo {
				lo = f
			}
			if f > hi {
				hi = f
			}
		}
		return 1200.0 * detmath.Log2(hi/lo)
	}
	cVibOff := measureChoirVibVariance(0.0)
	cVibOn := measureChoirVibVariance(0.85)
	t.Logf("choir vibrato pitch swing: off=%.2f cents on=%.2f cents", cVibOff, cVibOn)
	if !(cVibOn > cVibOff+12.0) {
		t.Fatalf("choir vibrato modulation too weak: off=%.2f on=%.2f cents", cVibOff, cVibOn)
	}

	// 2. Wind vibrato modulation (flute).
	measureWindVibVariance := func(vib float64) float64 {
		p := DefaultWindParams()
		p.Model = WindFlute
		p.Vibrato = vib
		p.Breath = 0.05
		w, _ := NewWind(sr, 19, p)
		w.NoteOn(72, 100, false, false)
		for i := 0; i < int(0.45*sr); i++ {
			w.NextStereo()
		}
		const wLen = 1680
		wantHz := midiToHz(72)
		pitches := make([]float64, 12)
		for k := range pitches {
			buf := make([]float64, wLen)
			for i := range buf {
				l, r := w.NextStereo()
				buf[i] = 0.5 * (float64(l) + float64(r))
			}
			pitches[k] = estimatePitchHz(buf, sr, wantHz)
		}
		lo, hi := pitches[0], pitches[0]
		for _, f := range pitches[1:] {
			if f < lo {
				lo = f
			}
			if f > hi {
				hi = f
			}
		}
		return 1200.0 * detmath.Log2(hi/lo)
	}
	wVibOff := measureWindVibVariance(0.0)
	wVibOn := measureWindVibVariance(0.85)
	t.Logf("flute vibrato pitch swing: off=%.2f cents on=%.2f cents", wVibOff, wVibOn)
	if !(wVibOn > wVibOff+15.0) {
		t.Fatalf("flute vibrato modulation too weak: off=%.2f on=%.2f cents", wVibOff, wVibOn)
	}

	// 3. Wind legato pitch glide continuity on slide=true (no click, monotonic pitch transition).
	p := DefaultWindParams()
	p.Model = WindFlute
	p.Vibrato = 0.0
	p.Breath = 0.05
	p.GlideMs = 120
	w, err := NewWind(sr, 23, p)
	if err != nil {
		t.Fatal(err)
	}
	w.NoteOn(60, 100, false, false) // C4 = 261.63 Hz
	var prevL, prevR float32
	for i := 0; i < 6000; i++ {
		prevL, prevR = w.NextStereo()
	}
	// Trigger legato slide up a fifth to G4 (67 = 392.00 Hz).
	w.NoteOn(67, 100, true, false)
	maxJump := 0.0
	const glideSamples = 12000 // 250 ms
	glideMono := make([]float64, glideSamples)
	for i := 0; i < glideSamples; i++ {
		l, r := w.NextStereo()
		dl := math.Abs(float64(l - prevL))
		dr := math.Abs(float64(r - prevR))
		if i < 64 && max(dl, dr) > maxJump {
			maxJump = max(dl, dr)
		}
		prevL, prevR = l, r
		glideMono[i] = 0.5 * (float64(l) + float64(r))
	}
	// Check pitch at early glide (midway between C4 and G4) and settled end (G4).
	midHz := estimatePitchHz(glideMono[800:2800], sr, 325.0)
	endHz := estimatePitchHz(glideMono[7500:11500], sr, midiToHz(67))
	endErr := math.Abs(1200.0 * detmath.Log2(endHz/midiToHz(67)))
	t.Logf("wind legato glide C4->G4: boundaryMaxJump=%.4f midHz=%.1f endHz=%.2f (err=%.2f cents)", maxJump, midHz, endHz, endErr)
	if maxJump > 0.12 {
		t.Fatalf("wind legato glide clicked at transition: maxJump=%.4f", maxJump)
	}
	if !(midHz > midiToHz(60)+15.0 && midHz < midiToHz(67)-10.0) {
		t.Fatalf("wind glide did not pass smoothly through intermediate pitch: midHz=%.1f", midHz)
	}
	if endErr > 6.0 {
		t.Fatalf("wind glide did not settle accurately on G4: endHz=%.2f err=%.2f cents", endHz, endErr)
	}
}

func TestMultiSampleRateLiveSetParamsAndControls(t *testing.T) {
	for _, sr := range []int{44100, 48000, 96000} {
		// Choir multi-rate stability & live SetParams (including expanding Desks).
		cp := DefaultChoirParams()
		cp.Desks = 2
		c, err := NewChoir(sr, 321, cp)
		if err != nil {
			t.Fatalf("NewChoir(%d): %v", sr, err)
		}
		c.NoteOn(60, 96, false, false)
		c.NoteOn(64, 96, false, true)
		for i := 0; i < sr/8; i++ {
			l, r := c.NextStereo()
			if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
				t.Fatalf("choir sr=%d frame=%d nonfinite", sr, i)
			}
		}
		// Reject invalid live SetParams without disrupting state.
		badC := cp
		badC.Desks = 99
		if err := c.SetParams(badC); err == nil {
			t.Fatal("Choir.SetParams accepted invalid Desks=99")
		}
		// Expand desks & switch vowel live without clicks or non-finites.
		cp.Desks = 6
		cp.Vowel = VowelSwell
		cp.Section = ChoirAir
		if err := c.SetParams(cp); err != nil {
			t.Fatalf("Choir.SetParams valid update failed: %v", err)
		}
		c.SetPressure(math.NaN()) // ignored safely
		c.SetPressure(0.85)
		c.NoteOn(67, 100, true, false) // legato slide on choir
		for i := 0; i < sr/8; i++ {
			l, r := c.NextStereo()
			if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
				t.Fatalf("choir live update sr=%d frame=%d nonfinite", sr, i)
			}
		}
		c.AllNotesOff()

		// Wind multi-rate stability, Spread=0 pure mono, and NoteOff(-1).
		wp := DefaultWindParams()
		wp.Model = WindClarinet
		wp.Spread = 0
		w, err := NewWind(sr, 654, wp)
		if err != nil {
			t.Fatalf("NewWind(%d): %v", sr, err)
		}
		w.NoteOn(60, 100, false, false)
		for i := 0; i < sr/8; i++ {
			l, r := w.NextStereo()
			if l != r {
				t.Fatalf("wind Spread=0 sr=%d frame=%d not mono: l=%g r=%g", sr, i, l, r)
			}
			if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) {
				t.Fatalf("wind sr=%d frame=%d nonfinite", sr, i)
			}
		}
		// Live model switch + spread > 0 + polyphony up to 4 voices + NoteOff(-1).
		badW := wp
		badW.GlideMs = 500
		if err := w.SetParams(badW); err == nil {
			t.Fatal("Wind.SetParams accepted invalid GlideMs=500")
		}
		wp.Model = WindAltoSax
		wp.Spread = 0.5
		if err := w.SetParams(wp); err != nil {
			t.Fatalf("Wind.SetParams valid update failed: %v", err)
		}
		w.SetPressure(math.Inf(1)) // ignored safely
		w.SetPressure(0.8)
		for _, n := range []int{64, 67, 71, 74} {
			w.NoteOn(n, 92, false, false)
		}
		for i := 0; i < sr/8; i++ {
			l, r := w.NextStereo()
			if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
				t.Fatalf("wind poly sr=%d frame=%d nonfinite", sr, i)
			}
		}
		w.NoteOff(-1)
		for i := 0; i < sr; i++ {
			w.NextStereo()
		}
		l, r := w.NextStereo()
		if math.Abs(float64(l)) > 1e-3 || math.Abs(float64(r)) > 1e-3 {
			t.Fatalf("wind NoteOff(-1) sr=%d did not decay to silence: l=%g r=%g", sr, l, r)
		}
	}
}

func TestLongPostNoteOffTailZeroSubnormals(t *testing.T) {
	const sr = 48000
	const tailFrames = sr * 4 // 4 seconds after NoteOff to traverse full float32 subnormal decay band

	cp := DefaultChoirParams()
	cp.ReleaseMs = 80
	c, err := NewChoir(sr, 404, cp)
	if err != nil {
		t.Fatal(err)
	}
	c.NoteOn(60, 100, false, false)
	for i := 0; i < sr/4; i++ {
		l, r := c.NextStereo()
		if subnormal.Is(l) || subnormal.Is(r) {
			t.Fatalf("choir attack/sustain frame %d subnormal: %g %g", i, l, r)
		}
	}
	c.NoteOff(60)
	c.SetPressure(0)
	for i := 0; i < tailFrames; i++ {
		l, r := c.NextStereo()
		if subnormal.Is(l) || subnormal.Is(r) {
			t.Fatalf("choir post-NoteOff tail frame %d emitted subnormal float32: l=%g r=%g", i, l, r)
		}
	}

	wp := DefaultWindParams()
	wp.Model = WindAltoSax
	w, err := NewWind(sr, 505, wp)
	if err != nil {
		t.Fatal(err)
	}
	w.NoteOn(64, 100, false, false)
	for i := 0; i < sr/4; i++ {
		l, r := w.NextStereo()
		if subnormal.Is(l) || subnormal.Is(r) {
			t.Fatalf("wind attack/sustain frame %d subnormal: %g %g", i, l, r)
		}
	}
	w.NoteOff(64)
	w.SetPressure(0)
	for i := 0; i < tailFrames; i++ {
		l, r := w.NextStereo()
		if subnormal.Is(l) || subnormal.Is(r) {
			t.Fatalf("wind post-NoteOff tail frame %d emitted subnormal float32: l=%g r=%g", i, l, r)
		}
	}
}

func TestWindUpperRegisterAliasFree(t *testing.T) {
	const sr = 48000
	const winN = 4096
	testNotes := []int{72, 76, 81} // C5 (523 Hz), E5 (659 Hz), A5 (880 Hz)

	for m := WindModel(0); m < WindModelCount; m++ {
		for _, note := range testNotes {
			p := DefaultWindParams()
			p.Model = m
			p.Brightness = 1.0
			p.Breath = 0.0
			p.Vibrato = 0.0
			p.Spread = 0.0
			w, err := NewWind(sr, 707, p)
			if err != nil {
				t.Fatal(err)
			}
			w.SetPressure(1.0)
			w.NoteOn(note, 127, false, true)
			// Skip 200 ms attack settle.
			for i := 0; i < 9600; i++ {
				w.NextStereo()
			}
			win := make([]float64, winN)
			for i := 0; i < winN; i++ {
				l, r := w.NextStereo()
				h := 0.5 * (1.0 - detmath.Cos(2*math.Pi*float64(i)/float64(winN-1)))
				win[i] = 0.5 * (float64(l) + float64(r)) * h
			}

			f0 := midiToHz(float64(note))
			// Direct DFT across [100 Hz, 20000 Hz]: classify each bin within +-45 Hz
			// of any true harmonic k*f0 as harmonic power, all else as alias/noise power.
			harmPow, aliasPow := 0.0, 0.0
			srF := float64(sr)
			kMin := int(100.0 * float64(winN) / srF)
			kMax := int(20000.0 * float64(winN) / srF)
			for k := kMin; k <= kMax; k++ {
				hz := float64(k) * sr / float64(winN)
				step := 2 * math.Pi * float64(k) / float64(winN)
				re, im := 0.0, 0.0
				for i := 0; i < winN; i++ {
					s, c := detmath.Sincos(step * float64(i))
					re += win[i] * c
					im -= win[i] * s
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
			t.Logf("wind %-9s midi=%d (%.0f Hz) ff bright=1 alias/harm = %.1f dB", m, note, f0, ratioDB)
			if ratioDB > -48.0 {
				t.Fatalf("wind %s midi=%d upper-register alias/harmonic %.1f dB > -48.0 dB", m, note, ratioDB)
			}
		}
	}
}

func TestLiveSetParamsClickFreeSmoothing(t *testing.T) {
	const sr = 48000

	// 1. Choir live SetParams jumping Spread, Warmth, Breath, Vibrato mid-sustain.
	cp := DefaultChoirParams()
	cp.Spread = 0.0
	cp.Warmth = 0.1
	cp.Breath = 0.0
	cp.Vibrato = 0.0
	c, err := NewChoir(sr, 808, cp)
	if err != nil {
		t.Fatal(err)
	}
	c.NoteOn(60, 100, false, false)
	var prevL, prevR float32
	for i := 0; i < 12000; i++ {
		prevL, prevR = c.NextStereo()
	}
	// Measure normal steady max delta first, then jump all continuous params at once.
	steadyDelta := 0.0
	for i := 0; i < 2048; i++ {
		l, r := c.NextStereo()
		d := max(math.Abs(float64(l-prevL)), math.Abs(float64(r-prevR)))
		if d > steadyDelta {
			steadyDelta = d
		}
		prevL, prevR = l, r
	}
	cp.Spread = 1.0
	cp.Warmth = 1.0
	cp.Breath = 0.9
	cp.Vibrato = 0.9
	if err := c.SetParams(cp); err != nil {
		t.Fatal(err)
	}
	jumpDelta := 0.0
	for i := 0; i < 16; i++ {
		l, r := c.NextStereo()
		d := max(math.Abs(float64(l-prevL)), math.Abs(float64(r-prevR)))
		if d > jumpDelta {
			jumpDelta = d
		}
		prevL, prevR = l, r
	}
	t.Logf("choir live SetParams jump: steadyMaxStep=%.5f boundaryMaxStep=%.5f", steadyDelta, jumpDelta)
	if jumpDelta > max(0.015, steadyDelta*1.8) {
		t.Fatalf("choir live SetParams clicked: steady=%.5f boundary=%.5f", steadyDelta, jumpDelta)
	}

	// 2. Wind live SetParams dropping Spread 0.85 -> 0.0 and jumping Brightness/Breath/Vibrato.
	wp := DefaultWindParams()
	wp.Model = WindAltoSax
	wp.Spread = 0.85
	wp.Brightness = 0.15
	wp.Breath = 0.1
	wp.Vibrato = 0.0
	w, err := NewWind(sr, 909, wp)
	if err != nil {
		t.Fatal(err)
	}
	w.NoteOn(64, 100, false, false)
	for i := 0; i < 8000; i++ {
		prevL, prevR = w.NextStereo()
	}
	steadyDelta = 0.0
	for i := 0; i < 2048; i++ {
		l, r := w.NextStereo()
		d := max(math.Abs(float64(l-prevL)), math.Abs(float64(r-prevR)))
		if d > steadyDelta {
			steadyDelta = d
		}
		prevL, prevR = l, r
	}
	wp.Spread = 0.0
	wp.Brightness = 0.95
	wp.Breath = 0.85
	wp.Vibrato = 0.85
	if err := w.SetParams(wp); err != nil {
		t.Fatal(err)
	}
	jumpDelta = 0.0
	for i := 0; i < 16; i++ {
		l, r := w.NextStereo()
		d := max(math.Abs(float64(l-prevL)), math.Abs(float64(r-prevR)))
		if d > jumpDelta {
			jumpDelta = d
		}
		prevL, prevR = l, r
	}
	t.Logf("wind live SetParams jump (Spread 0.85->0): steadyMaxStep=%.5f boundaryMaxStep=%.5f", steadyDelta, jumpDelta)
	if jumpDelta > max(0.018, steadyDelta*1.8) {
		t.Fatalf("wind live SetParams clicked: steady=%.5f boundary=%.5f", steadyDelta, jumpDelta)
	}
}


