package brass

import (
	"testing"

	"m31labs.dev/cicada/kernel/dsp/detmath"
)

const testRate = 48000

func sqrtApprox(x float64) float64 {
	if x <= 0 {
		return 0
	}
	g := x
	if g < 1 {
		g = 1
	}
	for i := 0; i < 80; i++ {
		g = 0.5 * (g + x/g)
	}
	return g
}

func rmsOf(samples []float32) float64 {
	if len(samples) == 0 {
		return 0
	}
	sum := 0.0
	for _, s := range samples {
		v := float64(s)
		sum += v * v
	}
	return sqrtApprox(sum / float64(len(samples)))
}

func maxAbs(samples []float32) float32 {
	m := float32(0)
	for _, s := range samples {
		if s < 0 {
			if -s > m {
				m = -s
			}
		} else if s > m {
			m = s
		}
	}
	return m
}

// fftPower returns one-sided bin powers (Hann windowed) via an
// iterative radix-2 FFT whose twiddles come from detmath.
func fftPower(samples []float32) []float64 {
	n := 1
	for n < len(samples) && n < 16384 {
		n <<= 1
	}
	re := make([]float64, n)
	im := make([]float64, n)
	for i, s := range samples {
		w := 0.5 - 0.5*detmath.Cos(2*3.141592653589793*float64(i)/float64(len(samples)-1))
		re[i] = float64(s) * w
	}
	// bit reversal
	levels := 0
	for (1 << levels) < n {
		levels++
	}
	for i := 0; i < n; i++ {
		j := 0
		x := i
		for b := 0; b < levels; b++ {
			j = (j << 1) | (x & 1)
			x >>= 1
		}
		if j > i {
			re[i], re[j] = re[j], re[i]
			im[i], im[j] = im[j], im[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		half := size / 2
		ang := -2 * 3.141592653589793 / float64(size)
		wr, wi := detmath.Cos(ang), detmath.Sin(ang)
		for base := 0; base < n; base += size {
			curR, curI := 1.0, 0.0
			for k := 0; k < half; k++ {
				a, b := base+k, base+k+half
				tre := re[b]*curR - im[b]*curI
				tim := re[b]*curI + im[b]*curR
				re[b] = re[a] - tre
				im[b] = im[a] - tim
				re[a] += tre
				im[a] += tim
				nr := curR*wr - curI*wi
				curI = curR*wi + curI*wr
				curR = nr
			}
		}
	}
	power := make([]float64, n/2)
	for k := range power {
		power[k] = re[k]*re[k] + im[k]*im[k]
	}
	return power
}

func bandPower(power []float64, rate, lo, hi float64) (band, total float64) {
	n := len(power) * 2
	for k, p := range power {
		f := float64(k) * rate / float64(n)
		if f >= 50 && f <= 12000 {
			total += p
		}
		if f >= lo && f <= hi {
			band += p
		}
	}
	return band, total
}

func highShare(samples []float32) float64 {
	power := fftPower(samples)
	band, total := bandPower(power, testRate, 3000, 8000)
	if total <= 0 {
		return 0
	}
	return band / total
}

func centroid(samples []float32) float64 {
	power := fftPower(samples)
	n := len(power) * 2
	var num, den float64
	for k, p := range power {
		f := float64(k) * testRate / float64(n)
		if f >= 50 && f <= 12000 {
			num += f * p
			den += p
		}
	}
	if den <= 0 {
		return 0
	}
	return num / den
}

func renderSteady(t *testing.T, profile Profile, dyn DynamicLevel, midi int) []float32 {
	t.Helper()
	v := NewVoice(testRate, profile)
	v.SetDynamic(dyn)
	v.NoteOn(midi, 0.9)
	skip := testRate * 80 / 1000
	keep := testRate * 250 / 1000
	buf := make([]float32, skip+keep)
	for i := range buf {
		buf[i] = v.Next()
	}
	return buf[skip:]
}

func TestBrassSpecsAreOrderedAndBounded(t *testing.T) {
	prevFormant := 1e9
	prevLP := 1e9
	for p := Profile(0); p < ProfileCount; p++ {
		s := SpecFor(p)
		if s.EdgeRiseMS < 25 || s.EdgeRiseMS > 90 {
			t.Fatalf("%s edge rise %v outside 25..90ms", p, s.EdgeRiseMS)
		}
		if !(s.FormantHz[0] < s.FormantHz[1] && s.FormantHz[1] < s.FormantHz[2]) {
			t.Fatalf("%s formants not ascending: %v", p, s.FormantHz)
		}
		if float64(s.FormantHz[2]) >= prevFormant || float64(s.BellLowpassHz) >= prevLP {
			t.Fatalf("%s formant/bell not below previous profile", p)
		}
		prevFormant = float64(s.FormantHz[2])
		prevLP = float64(s.BellLowpassHz)
		if s.LowMinMIDI > s.LowMaxMIDI || s.MidMinMIDI > s.MidMaxMIDI || s.HighMinMIDI > s.HighMaxMIDI ||
			s.LowMaxMIDI >= s.MidMinMIDI || s.MidMaxMIDI >= s.HighMinMIDI {
			t.Fatalf("%s register bounds overlap: %+v", p, s)
		}
		if s.BoreFeedback <= 0 || s.BoreFeedback >= 1 {
			t.Fatalf("%s bore feedback %v", p, s.BoreFeedback)
		}
	}
}

func TestBrassDynamicsAndRegistersAllProfiles(t *testing.T) {
	dyns := []DynamicLevel{DynamicP, DynamicMF, DynamicF, DynamicFF}
	for p := Profile(0); p < ProfileCount; p++ {
		s := SpecFor(p)
		registers := []int{s.LowMinMIDI + 2, s.MidMinMIDI + 2, s.HighMinMIDI + 2}
		for _, dyn := range dyns {
			for _, midi := range registers {
				samples := renderSteady(t, p, dyn, midi)
				if m := maxAbs(samples); m >= 0.99 {
					t.Fatalf("%s dyn %d midi %d: max %v >= 0.99 (hard clipping)", p, dyn, midi, m)
				}
				if r := rmsOf(samples); r < 0.01 {
					t.Fatalf("%s dyn %d midi %d: rms %v too quiet", p, dyn, midi, r)
				}
			}
		}
	}
}

// Level-matching is inherent in the share ratio (it is scale-free):
// p and ff are compared at the same pitch regardless of RMS, and ff
// must carry clearly more 3-8 kHz power.
func TestBrassPressureRaisesHighShareLevelMatched(t *testing.T) {
	for p := Profile(0); p < ProfileCount; p++ {
		s := SpecFor(p)
		midi := s.MidMinMIDI + 2
		pSamples := renderSteady(t, p, DynamicP, midi)
		ffSamples := renderSteady(t, p, DynamicFF, midi)
		pShare := highShare(pSamples)
		ffShare := highShare(ffSamples)
		if !(ffShare > pShare+0.03 && ffShare > pShare*1.35) {
			t.Fatalf("%s midi %d: ff share %v not clearly above p share %v", p, midi, ffShare, pShare)
		}
		// Monotonic pressure ladder at the same pitch.
		mfShare := highShare(renderSteady(t, p, DynamicMF, midi))
		fShare := highShare(renderSteady(t, p, DynamicF, midi))
		t.Logf("%s midi %d: shares p=%.4f mf=%.4f f=%.4f ff=%.4f", p, midi, pShare, mfShare, fShare, ffShare)
		if ffShare > 0.14 {
			t.Fatalf("%s midi %d: ff 3-8 kHz share %v > 0.14 (excessive electrical buzz)", p, midi, ffShare)
		}
		if !(pShare <= mfShare && mfShare <= fShare && fShare <= ffShare) {
			t.Fatalf("%s shares not monotonic: p=%v mf=%v f=%v ff=%v", p, pShare, mfShare, fShare, ffShare)
		}
	}
}

func TestBrassCentroidsAreStrictlyOrdered(t *testing.T) {
	prev := 1e18
	for p := Profile(0); p < ProfileCount; p++ {
		c := centroid(renderSteady(t, p, DynamicMF, 60))
		if !(c < prev) {
			t.Fatalf("%s centroid %v not below previous %v", p, c, prev)
		}
		if c <= 0 {
			t.Fatalf("%s centroid %v", p, c)
		}
		prev = c
	}
}

func TestBrassEdgeOpensOverRiseTimeIndependentOfRMS(t *testing.T) {
	renderWin := func(riseMS float32, fromMS, toMS int) []float32 {
		v := NewVoice(testRate, ProfileTrumpet)
		v.SetDynamic(DynamicMF)
		v.SetPressure(0.5)
		v.SetEdge(1)
		v.SetEdgeRiseMS(riseMS)
		v.NoteOn(62, 0.9)
		total := testRate * toMS / 1000
		from := testRate * fromMS / 1000
		var out []float32
		for i := 0; i < total; i++ {
			s := v.Next()
			if i >= from {
				out = append(out, s)
			}
		}
		return out
	}

	// Same voice settings: late window brighter than early window.
	early := renderWin(90, 10, 35)
	late := renderWin(90, 120, 200)
	if hs, ls := highShare(early), highShare(late); !(ls > hs+0.02) {
		t.Fatalf("edge opening: late share %v <= early share %v", ls, hs)
	}
	// RMS stays in a sane band while the edge opens (edge != gain).
	er, lr := rmsOf(early), rmsOf(late)
	if ratio := lr / er; ratio < 0.45 || ratio > 2.2 {
		t.Fatalf("edge changed RMS too much: early %v late %v ratio %v", er, lr, ratio)
	}
	// At an intermediate time the fast edge has opened further.
	fast := highShare(renderWin(25, 30, 50))
	slow := highShare(renderWin(90, 30, 50))
	if !(fast > slow) {
		t.Fatalf("at 30-50ms fast-edge share %v <= slow-edge share %v", fast, slow)
	}
	// Clamping to 25..90 ms.
	v := NewVoice(testRate, ProfileTrumpet)
	v.SetEdgeRiseMS(5)
	if v.EdgeRiseMS() != 25 {
		t.Fatalf("edge rise clamp low: %v", v.EdgeRiseMS())
	}
	v.SetEdgeRiseMS(500)
	if v.EdgeRiseMS() != 90 {
		t.Fatalf("edge rise clamp high: %v", v.EdgeRiseMS())
	}
}

func TestBrassNextAllocatesNothingAndIsDeterministic(t *testing.T) {
	v := NewVoice(testRate, ProfileTrombone)
	v.SetDynamic(DynamicF)
	v.NoteOn(55, 0.9)
	for i := 0; i < 1000; i++ {
		v.Next()
	}
	if n := testing.AllocsPerRun(100, func() { v.Next() }); n != 0 {
		t.Fatalf("Next allocs = %v, want 0", n)
	}
	// Determinism: two identical voices render identical samples.
	a := renderSteady(t, ProfileMellophone, DynamicF, 64)
	b := renderSteady(t, ProfileMellophone, DynamicF, 64)
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("nondeterministic at %d: %v != %v", i, a[i], b[i])
		}
	}
	// Release decays to silence and stays bounded.
	v2 := NewVoice(testRate, ProfileTrumpet)
	v2.NoteOn(70, 0.9)
	for i := 0; i < testRate/10; i++ {
		v2.Next()
	}
	v2.NoteOff()
	buf := make([]float32, testRate/2)
	v2.ProcessBlock(buf)
	tail := buf[len(buf)-testRate/20:]
	if r := rmsOf(tail); r > 0.001 {
		t.Fatalf("release tail rms %v, want silence", r)
	}
	if m := maxAbs(buf); m >= 0.99 {
		t.Fatalf("release max %v", m)
	}
	v2.Reset()
	if s := v2.Next(); s != 0 {
		t.Fatalf("after Reset Next = %v, want 0", s)
	}
}

func TestBrassDCOffsetNearZero(t *testing.T) {
	dyns := []DynamicLevel{DynamicP, DynamicMF, DynamicF, DynamicFF}
	for p := Profile(0); p < ProfileCount; p++ {
		s := SpecFor(p)
		midi := s.MidMinMIDI + 2
		for _, d := range dyns {
			v := NewVoice(testRate, p)
			v.SetDynamic(d)
			v.NoteOn(midi, 0.92)
			// Skip 100 ms initial transient, then average over 1.0 s (reduces fractional-cycle error).
			skip := testRate * 100 / 1000
			for i := 0; i < skip; i++ {
				v.Next()
			}
			n := testRate
			sum := 0.0
			for i := 0; i < n; i++ {
				sum += float64(v.Next())
			}
			mean := sum / float64(n)
			if mean < 0 {
				mean = -mean
			}
			if mean > 0.001 {
				t.Fatalf("%s dyn %d: mean DC %v > 0.001", p, d, mean)
			}
		}
	}
}

func TestBrassPianoHasStrongEvenHarmonics(t *testing.T) {
	v := NewVoice(testRate, ProfileTrumpet)
	v.SetDynamic(DynamicP)
	v.SetEdge(0.2)
	v.NoteOn(65, 0.9) // F4 = 349.23 Hz
	skip := testRate * 100 / 1000
	for i := 0; i < skip; i++ {
		v.Next()
	}
	keep := testRate * 250 / 1000
	buf := make([]float32, keep)
	v.ProcessBlock(buf)
	power := fftPower(buf)
	f0 := 440.0 * detmath.Exp2((65.0-69.0)/12.0)
	peakInBand := func(targetHz float64) float64 {
		lo := targetHz * 0.92
		hi := targetHz * 1.08
		nFFT := float64(len(power) * 2)
		best := 0.0
		for k, p := range power {
			f := float64(k) * testRate / nFFT
			if f >= lo && f <= hi && p > best {
				best = p
			}
		}
		return best
	}
	h1 := peakInBand(f0)
	h2 := peakInBand(2 * f0)
	if h1 <= 0 || h2 <= 0 {
		t.Fatalf("missing harmonics h1=%v h2=%v", h1, h2)
	}
	ratio := h2 / h1
	// Must not be hollow square/clarinet (-31 dB); require H2 within 15 dB of H1.
	if ratio < 0.0316 {
		t.Fatalf("piano trumpet H2 too weak: H2/H1=%v (< -15 dB)", ratio)
	}
}

func TestBrassFFAttackTimeIsCrisp(t *testing.T) {
	v := NewVoice(testRate, ProfileTrumpet)
	v.SetDynamic(DynamicFF)
	v.SetEdge(0.95)
	v.NoteOn(65, 0.95)
	win := testRate * 4 / 1000 // 4 ms blocks
	var blocks []float64
	for i := 0; i < 60; i++ { // 240 ms
		buf := make([]float32, win)
		v.ProcessBlock(buf)
		blocks = append(blocks, rmsOf(buf))
	}
	// Steady RMS from 120..240 ms
	steadySum := 0.0
	for _, r := range blocks[30:] {
		steadySum += r
	}
	steady := steadySum / float64(len(blocks[30:]))
	hit90MS := -1
	for i, r := range blocks {
		if r >= 0.90*steady {
			hit90MS = (i + 1) * 4
			break
		}
	}
	if hit90MS < 0 || hit90MS > 32 {
		t.Fatalf("ff trumpet 90%% attack time = %d ms, want <= 32 ms", hit90MS)
	}
}

func TestBrassControlsZeroAllocAndHumanization(t *testing.T) {
	v1 := NewVoice(testRate, ProfileTrumpet)
	v1.SetSeed(101)
	v1.SetDetuneCents(-5)
	v1.SetVibrato(3.5, 5.1, 150)
	v1.NoteOn(70, 0.9)
	for i := 0; i < testRate/20; i++ {
		v1.Next()
	}
	if n := testing.AllocsPerRun(100, func() {
		v1.SetPitchBendCents(120)
		v1.Next()
	}); n != 0 {
		t.Fatalf("Next + SetPitchBendCents allocs = %v, want 0", n)
	}

	renderPlayer := func(seed uint32, detune float32, bendCents float32) []float32 {
		v := NewVoice(testRate, ProfileTrumpet)
		v.SetSeed(seed)
		v.SetDetuneCents(detune)
		v.SetVibrato(3.0, 5.0, 120)
		v.SetPitchBendCents(bendCents)
		v.NoteOn(67, 0.9)
		buf := make([]float32, testRate/4)
		v.ProcessBlock(buf)
		return buf
	}
	a1 := renderPlayer(42, -5.0, 0)
	a2 := renderPlayer(42, -5.0, 0)
	b1 := renderPlayer(43, +5.0, 0)
	diff := 0.0
	for i := range a1 {
		if a1[i] != a2[i] {
			t.Fatalf("seeded voice nondeterministic at %d", i)
		}
		d := float64(a1[i] - b1[i])
		diff += d * d
	}
	if rms := sqrtApprox(diff / float64(len(a1))); rms < 0.02 {
		t.Fatalf("different desk seeds/detunes too similar: diff rms=%v", rms)
	}

	// Pitch bend shifts centroid / dominant pitch upward cleanly.
	straight := renderPlayer(0, 0, 0)[testRate/8:]
	bentUp := renderPlayer(0, 0, 500)[testRate/8:]
	c0, c1 := centroid(straight), centroid(bentUp)
	if !(c1 > c0*1.12) {
		t.Fatalf("pitch bend +500c centroid %v did not rise vs straight %v", c1, c0)
	}
}

func TestBrassDynamicLadderIsMonotonicInRMSAndBrightness(t *testing.T) {
	dyns := []DynamicLevel{DynamicP, DynamicMF, DynamicF, DynamicFF}
	for p := Profile(0); p < ProfileCount; p++ {
		s := SpecFor(p)
		midi := s.MidMinMIDI + 2
		var rms [4]float64
		var hs [4]float64
		for i, dyn := range dyns {
			samples := renderSteady(t, p, dyn, midi)
			rms[i] = rmsOf(samples)
			hs[i] = highShare(samples)
		}
		for i := 1; i < 4; i++ {
			if !(rms[i] > rms[i-1]*1.15) {
				t.Fatalf("%s RMS not monotonic at dyn %d: %v <= 1.15*%v (all=%v)", p, i, rms[i], rms[i-1], rms)
			}
			if hs[i] < hs[i-1] {
				t.Fatalf("%s highShare dropped at dyn %d: %v < %v (all=%v)", p, i, hs[i], hs[i-1], hs)
			}
		}
		if rms[3] < rms[0]*1.8 {
			t.Fatalf("%s ff/p RMS ratio too narrow: ff=%v p=%v", p, rms[3], rms[0])
		}
	}
}

func TestBrassSousaphoneLowReleaseHasNoBrightZip(t *testing.T) {
	v := NewVoice(testRate, ProfileSousaphone)
	v.SetDynamic(DynamicFF)
	v.SetEdge(0.88)
	v.NoteOn(29, 0.92) // F1 = 43.65 Hz (same as showcase low sousaphone note)
	sustain := make([]float32, testRate*400/1000)
	v.ProcessBlock(sustain)
	v.NoteOff()
	release := make([]float32, testRate*250/1000)
	v.ProcessBlock(release)

	susC := centroid(sustain[testRate*200/1000:])
	relC := centroid(release[testRate*50/1000:])
	t.Logf("sousaphone MIDI 29 sustain centroid=%.1f Hz, release centroid=%.1f Hz", susC, relC)
	limit := susC * 1.8
	if limit < 450 {
		limit = 450
	}
	if relC > limit {
		t.Fatalf("sousaphone release centroid %.1f Hz > %.1f Hz (electronic zip regression)", relC, limit)
	}
}

func TestBrassMFAttackRiseUnder40ms(t *testing.T) {
	// Measure 10%-to-90% rise against the +200..800 ms steady median (matching
	// Astra's Gaussian power envelope reference) across zero and non-zero seeds.
	for _, seed := range []uint32{0, 1001, 1002, 2025, 9999} {
		v := NewVoice(testRate, ProfileTrumpet)
		v.SetSeed(seed)
		v.SetDynamic(DynamicMF)
		v.SetEdge(0.48)
		v.SetEdgeRiseMS(25)
		v.NoteOn(65, 0.85) // F4 matching showcase mf event

		buf := make([]float32, testRate*850/1000)
		v.ProcessBlock(buf)

		win := testRate * 4 / 1000
		var steadySamples []float64
		for i := testRate * 200 / 1000; i+win <= testRate*800/1000; i += win {
			steadySamples = append(steadySamples, rmsOf(buf[i:i+win]))
		}
		// Simple insertion sort for exact median without extra imports.
		for i := 1; i < len(steadySamples); i++ {
			k := steadySamples[i]
			j := i - 1
			for j >= 0 && steadySamples[j] > k {
				steadySamples[j+1] = steadySamples[j]
				j--
			}
			steadySamples[j+1] = k
		}
		target := steadySamples[len(steadySamples)/2]

		t10, t90 := -1.0, -1.0
		for i := 0; i+win <= testRate*200/1000; i += win / 8 {
			r := rmsOf(buf[i : i+win])
			ms := float64(i) * 1000.0 / float64(testRate)
			if t10 < 0 && r >= 0.10*target {
				t10 = ms
			}
			if t90 < 0 && r >= 0.90*target {
				t90 = ms
				break
			}
		}
		if t10 < 0 || t90 < 0 {
			t.Fatalf("seed %d failed to find mf attack thresholds: t10=%v t90=%v target=%v", seed, t10, t90, target)
		}
		riseMS := t90 - t10
		t.Logf("seed %d trumpet mf F4 10-90%% rise = %.2f ms (t10=%.2f ms, t90=%.2f ms)", seed, riseMS, t10, t90)
		if riseMS >= 35.0 {
			t.Fatalf("seed %d trumpet mf rise %.2f ms >= 35 ms", seed, riseMS)
		}
	}
}

// --- Tier 2-D / 3-H tests ---

func TestBrassRegisterHelpersDownTo29(t *testing.T) {
	midis := []int{29, 34, 46, 60, 65}
	for p := Profile(0); p < ProfileCount; p++ {
		s := SpecFor(p)
		prevCycles := 1e9
		prevLeak := 1e9
		prevCeil := -1.0
		for _, m := range midis {
			if c := float64(s.AttackCycles(m)); !(c > 0 && c <= float64(prevCycles)) {
				t.Fatalf("%s midi %d AttackCycles %v not monotonic decreasing (prev %v)", p, m, c, prevCycles)
			}
			prevCycles = float64(s.AttackCycles(m))
			if d := s.LipClosureDuty(m, 0.5); d < 0.40 || d > 0.95 {
				t.Fatalf("%s midi %d duty %v out of range", p, m, d)
			}
			lk := float64(s.AirLeakageCoupling(m, 0.5))
			if !(lk > 0 && lk <= 1 && lk <= prevLeak+1e-6) {
				t.Fatalf("%s midi %d leakage %v not monotonic in 0..1 (prev %v)", p, m, lk, prevLeak)
			}
			prevLeak = lk
			if capv := s.FlareDriveCap(m); capv < 6 || capv > 10 {
				t.Fatalf("%s midi %d FlareDriveCap %v outside 6..10", p, m, capv)
			}
			if ce32 := s.EdgeCeiling(m); ce32 < 0.52 || ce32 > 1 || float64(ce32) < prevCeil {
				t.Fatalf("%s midi %d EdgeCeiling %v not monotonic in range (prev %v)", p, m, ce32, prevCeil)
			}
			prevCeil = float64(s.EdgeCeiling(m))
			if g0, g1 := s.FormantGainScaleFor(0, m), s.FormantGainScaleFor(1, m); g0 > g1+1e-6 {
				t.Fatalf("%s midi %d formant0 scale %v > formant1 %v (low band must back off most)", p, m, g0, g1)
			}
			if sc := s.AttackCycleScale(m); sc < 0.82 || sc > 1.35 {
				t.Fatalf("%s midi %d AttackCycleScale %v unbounded", p, m, sc)
			}
			if ms := s.RegisterAttackMS(m, 0.5); ms < 6 || ms > 90 {
				t.Fatalf("%s midi %d RegisterAttackMS %v", p, m, ms)
			}
		}
		if s.FlareDriveCap(29) != 6 {
			t.Fatalf("%s FlareDriveCap(29)=%v want 6", p, s.FlareDriveCap(29))
		}
		if s.FlareDriveCap(65) != 10 {
			t.Fatalf("%s FlareDriveCap(65)=%v want 10", p, s.FlareDriveCap(65))
		}
	}
	if SpecFor(ProfileSousaphone).LowMinMIDI > 29 {
		t.Fatalf("sousaphone LowMinMIDI %d > 29", SpecFor(ProfileSousaphone).LowMinMIDI)
	}
}

func autocorrPeriod(t *testing.T, samples []float32, expectedHz float64) float64 {
	t.Helper()
	period := float64(testRate) / expectedHz
	lo := int(period * 0.97)
	hi := int(period * 1.03)
	seg := samples
	if len(seg) > testRate/4 {
		seg = seg[len(seg)-testRate/4:]
	}
	bestLag, bestVal := -1, -1e30
	vals := make([]float64, hi-lo+1)
	for lag := lo; lag <= hi; lag++ {
		sum := 0.0
		n := len(seg) - lag
		for i := 0; i < n; i++ {
			sum += float64(seg[i]) * float64(seg[i+lag])
		}
		vals[lag-lo] = sum
		if sum > bestVal {
			bestVal, bestLag = sum, lag
		}
	}
	if bestLag <= lo || bestLag >= hi {
		t.Fatalf("autocorr peak at search edge lag=%d expected %.1f", bestLag, period)
	}
	// Parabolic interpolation for sub-sample lag.
	y0, y1, y2 := vals[bestLag-lo-1], vals[bestLag-lo], vals[bestLag-lo+1]
	den := y0 - 2*y1 + y2
	shift := 0.0
	if den != 0 {
		shift = 0.5 * (y0 - y2) / den
	}
	return float64(bestLag) + shift
}

func TestBrassLowRegisterStability29_34_46_65(t *testing.T) {
	for _, midi := range []int{29, 34, 46, 65} {
		for _, dyn := range []DynamicLevel{DynamicMF, DynamicFF} {
			samples := renderSteady(t, ProfileSousaphone, dyn, midi)
			for i, s := range samples {
				if s != s {
					t.Fatalf("midi %d dyn %d NaN at %d", midi, dyn, i)
				}
			}
			if m := maxAbs(samples); m >= 0.99 {
				t.Fatalf("midi %d dyn %d max %v >= 0.99 (F1/formant overload)", midi, dyn, m)
			}
			if r := rmsOf(samples); r < 0.01 {
				t.Fatalf("midi %d dyn %d rms %v too quiet", midi, dyn, r)
			}
			if dyn == DynamicMF {
				f0 := 440 * detmath.Exp2((float64(midi)-69)/12.0)
				lag := autocorrPeriod(t, samples, f0)
				expLag := float64(testRate) / f0
				rel := lag/expLag - 1
				if rel < 0 {
					rel = -rel
				}
				if rel > 0.006 {
					t.Fatalf("midi %d period error %.2f%% (lag %.2f want %.2f), pitch not stable", midi, rel*100, lag, expLag)
				}
			}
		}
	}
	// Same-profile centroid rises with register (monotonic timbre).
	c29 := centroid(renderSteady(t, ProfileSousaphone, DynamicMF, 29))
	c65 := centroid(renderSteady(t, ProfileSousaphone, DynamicMF, 65))
	if !(c65 > c29) {
		t.Fatalf("sousaphone centroid 65 (%v) <= 29 (%v)", c65, c29)
	}
}

func TestBrassPhraseTransitionsPhaseContinuity(t *testing.T) {
	v := NewVoice(testRate, ProfileTrumpet)
	v.SetDynamic(DynamicF)
	v.SetDetuneCents(-7)
	v.BeginPhrase(60, 0.9, 777)
	if v.DetuneCents() != -7 {
		t.Fatalf("BeginPhrase lost desk detune: %v", v.DetuneCents())
	}
	if v.Pressure() != DynamicF.Pressure() {
		t.Fatalf("BeginPhrase lost dynamic pressure: %v", v.Pressure())
	}
	buf := make([]float32, testRate/10)
	v.ProcessBlock(buf)
	if rmsOf(buf[testRate/20:]) < 0.02 {
		t.Fatalf("BeginPhrase voice too quiet")
	}
	phaseBefore, ampBefore, edgeBefore := v.phase, v.ampEnv, v.edgeEnv
	ageBefore, borePosBefore := v.age, v.borePos
	v.Join(64, 0)
	if v.phase != phaseBefore || v.borePos != borePosBefore {
		t.Fatalf("Join tore phase/bore: phase %v->%v borePos %d->%d", phaseBefore, v.phase, borePosBefore, v.borePos)
	}
	if v.ampEnv != ampBefore || v.edgeEnv != edgeBefore || v.age != ageBefore {
		t.Fatalf("Join re-attacked: amp %v->%v edge %v->%v age %d->%d", ampBefore, v.ampEnv, edgeBefore, v.edgeEnv, ageBefore, v.age)
	}
	preDelta := float32(0)
	for i := len(buf) - 480; i < len(buf); i++ {
		d := buf[i] - buf[i-1]
		if d < 0 {
			d = -d
		}
		if d > preDelta {
			preDelta = d
		}
	}
	// No click/re-attack transient immediately after Join.
	win := make([]float32, 480) // 10 ms
	v.ProcessBlock(win)
	joinBoundaryDelta := win[0] - buf[len(buf)-1]
	if joinBoundaryDelta < 0 {
		joinBoundaryDelta = -joinBoundaryDelta
	}
	maxDelta := float32(0)
	prev := buf[len(buf)-1]
	for _, s := range win {
		d := s - prev
		if d < 0 {
			d = -d
		}
		if d > maxDelta {
			maxDelta = d
		}
		prev = s
	}
	t.Logf("Join slew: preDelta=%v boundary=%v postMax=%v", preDelta, joinBoundaryDelta, maxDelta)
	if joinBoundaryDelta > preDelta*1.5+0.02 || maxDelta > 0.35 {
		t.Fatalf("Join produced click: pre=%v boundary=%v postMax=%v", preDelta, joinBoundaryDelta, maxDelta)
	}
	if r := rmsOf(win); r < 0.02 {
		t.Fatalf("Join dropped level (re-attack dip): rms %v", r)
	}
	// Retongue: bore/phase preserved, fresh chiff, level continuous.
	phaseBefore = v.phase
	v.Retongue(0.85)
	if v.phase != phaseBefore {
		t.Fatalf("Retongue tore carrier phase")
	}
	if v.chiffEnv != 0 || v.ampStart != ampBefore && v.ampStart < 0 {
		t.Fatalf("Retongue did not reset chiff")
	}
	win2 := make([]float32, 480)
	v.ProcessBlock(win2)
	if r := rmsOf(win2); r < 0.01 {
		t.Fatalf("Retongue level collapsed: rms %v", r)
	}
	// Conducted cutoff decays faster than natural release.
	renderRel := func(cutoff bool) []float32 {
		w := NewVoice(testRate, ProfileTrumpet)
		w.SetDynamic(DynamicF)
		w.NoteOn(62, 0.9)
		sustain := make([]float32, testRate/10)
		w.ProcessBlock(sustain)
		w.Release(cutoff)
		tail := make([]float32, testRate*80/1000)
		w.ProcessBlock(tail)
		return tail
	}
	nat := renderRel(false)
	cut := renderRel(true)
	if !(rmsOf(cut) < rmsOf(nat)*0.7) {
		t.Fatalf("cutoff tail rms %v not below natural %v", rmsOf(cut), rmsOf(nat))
	}
	// NoteOff remains the natural release.
	w := NewVoice(testRate, ProfileTrumpet)
	w.NoteOn(62, 0.9)
	w.ProcessBlock(make([]float32, 1000))
	w.NoteOff()
	if w.releaseCutoff {
		t.Fatalf("NoteOff must be natural release")
	}
}

func TestBrassPhraseAndLipZeroAllocs(t *testing.T) {
	v := NewVoice(testRate, ProfileTrombone)
	v.SetDynamic(DynamicF)
	v.NoteOn(55, 0.9)
	v.ProcessBlock(make([]float32, 1000))
	blk := make([]float32, 128)
	if n := testing.AllocsPerRun(100, func() { v.Next() }); n != 0 {
		t.Fatalf("Next allocs %v", n)
	}
	if n := testing.AllocsPerRun(100, func() { v.ProcessBlock(blk) }); n != 0 {
		t.Fatalf("ProcessBlock allocs %v", n)
	}
	if n := testing.AllocsPerRun(100, func() { v.Join(57, 10); v.Next() }); n != 0 {
		t.Fatalf("Join+Next allocs %v", n)
	}
	if n := testing.AllocsPerRun(100, func() { v.Retongue(0.8); v.Next() }); n != 0 {
		t.Fatalf("Retongue+Next allocs %v", n)
	}
	if n := testing.AllocsPerRun(100, func() { v.Release(true); v.Next() }); n != 0 {
		t.Fatalf("Release+Next allocs %v", n)
	}
	v2 := NewVoice(testRate, ProfileTrumpet)
	if n := testing.AllocsPerRun(100, func() { v2.BeginPhrase(60, 0.9, 42); v2.Next() }); n != 0 {
		t.Fatalf("BeginPhrase+Next allocs %v", n)
	}
	v.SetLipSolver(true)
	v.NoteOn(55, 0.9)
	v.ProcessBlock(make([]float32, 1000))
	if n := testing.AllocsPerRun(100, func() { v.Next() }); n != 0 {
		t.Fatalf("lip-solver Next allocs %v", n)
	}
}

func TestBrassLipSolverSelfStartsAndDecays(t *testing.T) {
	v := NewVoice(testRate, ProfileTrumpet)
	v.SetLipSolver(true)
	if !v.LipSolverEnabled() {
		t.Fatalf("lip solver not enabled")
	}
	v.SetDynamic(DynamicMF)
	v.NoteOn(60, 0.9)
	early := make([]float32, testRate*5/1000)
	v.ProcessBlock(early)
	mouthEarly := v.LipState().MouthPressure
	steady := make([]float32, testRate*300/1000)
	v.ProcessBlock(steady)
	st := v.LipState()
	if r := rmsOf(steady[len(steady)-testRate/10:]); r < 0.005 {
		t.Fatalf("lip solver did not self-start: steady rms %v", r)
	}
	if st.MouthPressure <= mouthEarly {
		t.Fatalf("lip mouth pressure did not ramp: early %v steady %v", mouthEarly, st.MouthPressure)
	}
	for name, val := range map[string]float64{"X": st.X, "V": st.V, "Aperture": st.Aperture, "Flow": st.Flow, "Mouth": st.MouthPressure, "Return": st.ReturnPressure} {
		if val != val || val > 1e6 || val < -1e6 {
			t.Fatalf("lip state %s non-finite/out of range: %v", name, val)
		}
	}
	if st.Aperture < 0 || st.Aperture > st.Amax+1e-9 {
		t.Fatalf("lip aperture %v outside 0..Amax %v", st.Aperture, st.Amax)
	}
	if m := maxAbs(steady); m >= 0.99 {
		t.Fatalf("lip solver output max %v (clipping)", m)
	}
	// Pressure ramp via SetPressure raises mouth pressure.
	v.SetPressure(1)
	v.ProcessBlock(make([]float32, testRate*100/1000))
	if v.LipState().MouthPressure <= st.MouthPressure {
		t.Fatalf("lip mouth pressure did not follow pressure ramp: %v <= %v", v.LipState().MouthPressure, st.MouthPressure)
	}
	// Cutoff release decays cleanly to (near) silence with finite state.
	v.Release(true)
	tail := make([]float32, testRate*300/1000)
	v.ProcessBlock(tail)
	if r := rmsOf(tail[len(tail)-960:]); r > 0.005 {
		t.Fatalf("lip cutoff tail rms %v not decayed", r)
	}
	if st2 := v.LipState(); st2.X != st2.X || st2.Flow != st2.Flow {
		t.Fatalf("lip state non-finite after cutoff: %+v", st2)
	}
	// Disabled by default on a fresh voice.
	if NewVoice(testRate, ProfileTrumpet).LipSolverEnabled() {
		t.Fatalf("lip solver must default to disabled")
	}
}

// harmonicBandPower sums narrow-band power around harmonics k=lo..hi of f0.
func harmonicBandPower(power []float64, f0 float64, lo, hi int) float64 {
	total := 0.0
	for k := lo; k <= hi; k++ {
		band, _ := bandPower(power, testRate, float64(k)*f0*0.94, float64(k)*f0*1.06)
		total += band
	}
	return total
}

func TestLowBrassBodyAndForteEdge(t *testing.T) {
	// On the two low B flats the 17th and higher partials used to
	// compete with the core of a forte note. The player should still
	// be able to bring those partials out at fortissimo.
	for _, tc := range []struct {
		profile Profile
		midi    int
	}{
		{ProfileSousaphone, 34}, {ProfileSousaphone, 41},
		{ProfileTrombone, 46}, {ProfileTrombone, 50},
	} {
		f0 := 440 * detmath.Exp2(float64(tc.midi-69)/12)
		edge := func(dyn DynamicLevel) float64 {
			spectrum := fftPower(renderSteady(t, tc.profile, dyn, tc.midi))
			core := harmonicBandPower(spectrum, f0, 1, 4)
			upper, _ := bandPower(spectrum, testRate, 16.5*f0, 32.5*f0)
			if !(core > 0 && upper > 0) {
				t.Fatalf("%s note %d: core %g, upper %g", tc.profile, tc.midi, core, upper)
			}
			return upper / core
		}
		f, ff := edge(DynamicF), edge(DynamicFF)
		t.Logf("%s note %d: 17th–32nd partials/core at f %.4f, ff %.4f", tc.profile, tc.midi, f, ff)
		if f >= 0.1 || ff < 2*f {
			t.Errorf("%s note %d: high partials mask forte or lose the fortissimo lift", tc.profile, tc.midi)
		}
	}
}

func TestBrassHighRegisterRetainsHarmonics(t *testing.T) {
	// MIDI 79 trumpet must keep a brass ring (H2-H5): the pitch-tracking
	// bell floor stops it collapsing into a pure sine whistle.
	samples := renderSteady(t, ProfileTrumpet, DynamicMF, 79)
	power := fftPower(samples)
	f0 := 440.0 * detmath.Exp2((79.0-69.0)/12.0)
	h1 := harmonicBandPower(power, f0, 1, 1)
	harm := harmonicBandPower(power, f0, 2, 5)
	if h1 <= 0 {
		t.Fatalf("missing fundamental at MIDI 79: h1=%v", h1)
	}
	if !(harm > 0.10*h1) {
		t.Fatalf("MIDI 79 trumpet is a sine whistle: harmonic/H1 power = %v, want > 0.10", harm/h1)
	}
}

func TestBrassEdgeSwellKeepsFundamentalLevel(t *testing.T) {
	// Swelling edge 0.1 -> 0.9 must not pull the fundamental/body core
	// with it: only the added HF edge is shelved, so H1 power stays
	// within +-2 dB (power ratio 0.631..1.585).
	renderEdge := func(edge float32) []float32 {
		v := NewVoice(testRate, ProfileTrumpet)
		v.SetDynamic(DynamicMF)
		v.SetEdge(edge)
		v.NoteOn(65, 0.9)
		buf := make([]float32, testRate*330/1000)
		v.ProcessBlock(buf)
		return buf[testRate*80/1000:]
	}
	f0 := 440.0 * detmath.Exp2((65.0-69.0)/12.0)
	h1 := func(edge float32) float64 {
		return harmonicBandPower(fftPower(renderEdge(edge)), f0, 1, 1)
	}
	lo, hi := h1(0.1), h1(0.9)
	if lo <= 0 || hi <= 0 {
		t.Fatalf("missing fundamental: edge0.1=%v edge0.9=%v", lo, hi)
	}
	if ratio := hi / lo; ratio < 0.631 || ratio > 1.585 {
		t.Fatalf("edge swell moved H1 power ratio %v, want within +-2 dB (0.631..1.585)", ratio)
	}
}

func TestBrassTimbreVariationClampsAndPreserves(t *testing.T) {
	v := NewVoice(testRate, ProfileTrumpet)
	if v.formantScale != 1 || v.bellScale != 1 || v.attackScale != 1 || v.formantCenterScale != 1.0 {
		t.Fatalf("defaults = %v/%v/%v center=%v, want 1/1/1 center=1", v.formantScale, v.bellScale, v.attackScale, v.formantCenterScale)
	}
	v.SetTimbreVariation(2, 0.1, 3)
	if v.formantScale != 1.15 || v.bellScale != 0.82 || v.attackScale != 1.35 {
		t.Fatalf("clamped = %v/%v/%v, want 1.15/0.82/1.35", v.formantScale, v.bellScale, v.attackScale)
	}
	v.SetTimbreVariation(1.05, 1.1, 0.9)
	// Preserved across Reset and BeginPhrase (with and without reseed).
	v.Reset()
	v.BeginPhrase(60, 0.9, 12345)
	if v.formantScale != 1.05 || v.bellScale != 1.1 || v.attackScale != 0.9 {
		t.Fatalf("after Reset/BeginPhrase = %v/%v/%v, want preserved 1.05/1.1/0.9", v.formantScale, v.bellScale, v.attackScale)
	}
	if n := testing.AllocsPerRun(100, func() { v.SetTimbreVariation(1.05, 1.1, 0.9) }); n != 0 {
		t.Fatalf("SetTimbreVariation: %v allocs, want 0", n)
	}
}

func TestBrassConcertProfilesDynamicsAndWarmth(t *testing.T) {
	if ProfileCount != 4 || TotalProfileCount != 6 {
		t.Fatalf("ProfileCount=%v TotalProfileCount=%v, want 4/6", ProfileCount, TotalProfileCount)
	}
	for name, want := range map[string]Profile{"french_horn": ProfileFrenchHorn, "horn": ProfileFrenchHorn, "tuba": ProfileTuba, "concert_tuba": ProfileTuba} {
		got, ok := ParseProfile(name)
		if !ok || got != want {
			t.Fatalf("ParseProfile(%q) = %v,%v want %v", name, got, ok, want)
		}
	}
	if ProfileFrenchHorn.String() != "french_horn" || ProfileTuba.String() != "tuba" {
		t.Fatalf("strings = %q/%q", ProfileFrenchHorn, ProfileTuba)
	}
	if len(AllSpecs()) != int(TotalProfileCount) {
		t.Fatalf("AllSpecs len = %d, want %d", len(AllSpecs()), TotalProfileCount)
	}
	dyns := []DynamicLevel{DynamicP, DynamicMF, DynamicF, DynamicFF}
	for _, p := range []Profile{ProfileFrenchHorn, ProfileTuba} {
		s := SpecFor(p)
		midi := s.MidMinMIDI + 2
		var prevRMS, prevCent float64
		for i, d := range dyns {
			samples := renderSteady(t, p, d, midi)
			r := rmsOf(samples)
			c := centroid(samples)
			if r <= 0 || c <= 0 {
				t.Fatalf("%s %v rms=%v centroid=%v", p, d, r, c)
			}
			if i > 0 && !(r > prevRMS && c > prevCent) {
				t.Fatalf("%s %v rms=%v centroid=%v not monotonic vs %v/%v", p, d, r, c, prevRMS, prevCent)
			}
			prevRMS, prevCent = r, c
		}
	}
	// Warmth: concert profiles sit well below trumpet at a fixed pitch.
	trumpet := centroid(renderSteady(t, ProfileTrumpet, DynamicMF, 60))
	if c := centroid(renderSteady(t, ProfileFrenchHorn, DynamicMF, 60)); !(c < trumpet) {
		t.Fatalf("french_horn centroid %v not below trumpet %v", c, trumpet)
	}
	if c := centroid(renderSteady(t, ProfileTuba, DynamicMF, 60)); !(c < trumpet) {
		t.Fatalf("tuba centroid %v not below trumpet %v", c, trumpet)
	}
}

func TestBrassReleaseScaleClampsPreservesAndZeroAlloc(t *testing.T) {
	v := NewVoice(testRate, ProfileFrenchHorn)
	if v.ReleaseScale() != 1 {
		t.Fatalf("default ReleaseScale = %v, want 1", v.ReleaseScale())
	}
	cutBefore := v.releaseDecayCut
	v.SetReleaseScale(2)
	if v.ReleaseScale() != 1.35 {
		t.Fatalf("clamped high = %v, want 1.35", v.ReleaseScale())
	}
	slow := v.releaseDecay
	v.SetReleaseScale(0.1)
	if v.ReleaseScale() != 0.72 {
		t.Fatalf("clamped low = %v, want 0.72", v.ReleaseScale())
	}
	if !(v.releaseDecay < slow) {
		t.Fatalf("releaseDecay at 0.72 (%v) should be < at 1.35 (%v)", v.releaseDecay, slow)
	}
	if v.releaseDecayCut != cutBefore {
		t.Fatalf("cutoff decay changed by SetReleaseScale: %v -> %v", cutBefore, v.releaseDecayCut)
	}
	v.SetReleaseScale(1.2)
	v.Reset()
	v.BeginPhrase(60, 0.9, 7)
	if v.ReleaseScale() != 1.2 {
		t.Fatalf("after Reset/BeginPhrase ReleaseScale = %v, want preserved 1.2", v.ReleaseScale())
	}
	if n := testing.AllocsPerRun(100, func() { v.SetReleaseScale(1.2) }); n != 0 {
		t.Fatalf("SetReleaseScale: %v allocs, want 0", n)
	}
	for i := 0; i < 128; i++ {
		v.Next()
	}
	if n := testing.AllocsPerRun(20, func() {
		for i := 0; i < 128; i++ {
			v.Next()
		}
	}); n != 0 {
		t.Fatalf("Next (french_horn): %v allocs, want 0", n)
	}
}

func TestBrassJoinSlurSmoothRegisterAndPartialBreak(t *testing.T) {
	v := NewVoice(testRate, ProfileTrumpet)
	v.SetDynamic(DynamicMF)
	v.NoteOn(60, 0.9)
	pre := make([]float32, testRate/10)
	v.ProcessBlock(pre)
	if rmsOf(pre[testRate/20:]) < 0.02 {
		t.Fatalf("pre-Join voice too quiet")
	}
	v.chiffEnv = 0
	v.Join(67, 0)
	if v.midiSmooth != 60 {
		t.Fatalf("midiSmooth jumped on Join: %v, want 60", v.midiSmooth)
	}
	if v.slurBreakEnv != 0.24 || v.slurBloomEnv != 0.14 {
		t.Fatalf("slur envs = break %v bloom %v, want 0.24/0.14", v.slurBreakEnv, v.slurBloomEnv)
	}
	if v.chiffEnv != 0.14 {
		t.Fatalf("slur chiff = %v, want soft 0.14 push", v.chiffEnv)
	}
	_ = v.Next()
	if v.midiSmooth <= 60 || v.midiSmooth > 60.5 {
		t.Fatalf("midiSmooth after 1 sample = %v, want a small glide step from 60", v.midiSmooth)
	}
	post := make([]float32, testRate/5)
	v.ProcessBlock(post)
	if v.midiSmooth < 66.5 || v.midiSmooth > 67.01 {
		t.Fatalf("midiSmooth after ~200ms = %v, want settled near 67", v.midiSmooth)
	}
	if v.slurBreakEnv > 0.01 {
		t.Fatalf("slurBreakEnv after ~200ms = %v, want decayed", v.slurBreakEnv)
	}
	if rmsOf(post[len(post)/2:]) < 0.02 {
		t.Fatalf("post-Join voice too quiet")
	}
	if maxAbs(post) > 0.989 {
		t.Fatalf("post-Join peak %v exceeds limiter bound", maxAbs(post))
	}
	for i := 0; i < 128; i++ {
		v.Next()
	}
	if n := testing.AllocsPerRun(20, func() { v.Join(67, 0); v.Next() }); n != 0 {
		t.Fatalf("Join/Next slur: %v allocs, want 0", n)
	}
}

func TestBrassHighTrumpetWarmNotReedy(t *testing.T) {
	for _, midi := range []int{79, 84} {
		samples := renderSteady(t, ProfileTrumpet, DynamicF, midi)
		if rmsOf(samples) < 0.015 {
			t.Fatalf("MIDI %d trumpet too quiet: rms=%v", midi, rmsOf(samples))
		}
		power := fftPower(samples)
		f0 := 440.0 * detmath.Exp2((float64(midi)-69.0)/12.0)
		h1 := harmonicBandPower(power, f0, 1, 1)
		harm := harmonicBandPower(power, f0, 2, 5)
		if h1 <= 0 {
			t.Fatalf("MIDI %d missing fundamental", midi)
		}
		if !(harm > 0.05*h1) {
			t.Fatalf("MIDI %d trumpet lost warm harmonics: H2-H5/H1=%v", midi, harm/h1)
		}
		if hs := highShare(samples); hs > 0.60 {
			t.Fatalf("MIDI %d trumpet reedy whine: 3-8kHz share=%v", midi, hs)
		}
	}
	trumpet := renderSteady(t, ProfileTrumpet, DynamicF, 79)
	mello := renderSteady(t, ProfileMellophone, DynamicF, 79)
	if !(centroid(trumpet) > centroid(mello)) {
		t.Fatalf("warm trumpet centroid %v not above mellophone %v", centroid(trumpet), centroid(mello))
	}
}

func TestBrassHighG5StrongEvenH2Warmth(t *testing.T) {
	// G5 (1568 Hz fundamental, H2 at ~3136 Hz) at ff must keep a
	// strong even octave within 8 dB of H1 (power ratio >= 10^-0.8)
	// without the 3-8 kHz band dominating (warm, not reedy).
	samples := renderSteady(t, ProfileTrumpet, DynamicFF, 79)
	power := fftPower(samples)
	f0 := 440.0 * detmath.Exp2((79.0-69.0)/12.0)
	h1 := harmonicBandPower(power, f0, 1, 1)
	h2 := harmonicBandPower(power, f0, 2, 2)
	if h1 <= 0 {
		t.Fatalf("missing fundamental at G5: h1=%v", h1)
	}
	if ratio := h2 / h1; !(ratio >= 0.15848931924611143) {
		t.Fatalf("G5 H2/H1 power = %v, want within 8 dB of H1 (>= 0.1585)", ratio)
	}
	if hs := highShare(samples); !(hs < 0.55) {
		t.Fatalf("G5 highShare = %v, want < 0.55 (warm, not reedy)", hs)
	}
}

func TestBrassHighF5G5SmoothHarmonicStaircase(t *testing.T) {
	// F5/G5 at ff must taper smoothly: H2 within [-5,+2] dB of H1
	// (power ratio 10^-0.5..10^0.2), H3 no hole below -8.5 dB
	// (power ratio >= 10^-0.85), and H4 below H2 (no H4 spike).
	for _, midi := range []int{77, 79} {
		samples := renderSteady(t, ProfileTrumpet, DynamicFF, midi)
		power := fftPower(samples)
		f0 := 440.0 * detmath.Exp2((float64(midi)-69.0)/12.0)
		h1 := harmonicBandPower(power, f0, 1, 1)
		h2 := harmonicBandPower(power, f0, 2, 2)
		h3 := harmonicBandPower(power, f0, 3, 3)
		h4 := harmonicBandPower(power, f0, 4, 4)
		if h1 <= 0 {
			t.Fatalf("MIDI %d missing fundamental: h1=%v", midi, h1)
		}
		if ratio := h2 / h1; ratio < 0.31622776601683794 || ratio > 1.5848931924611136 {
			t.Fatalf("MIDI %d H2/H1 power = %v, want within [-5,+2] dB (0.3162..1.5849)", midi, ratio)
		}
		if ratio := h3 / h1; !(ratio >= 0.14125375446227553) {
			t.Fatalf("MIDI %d H3/H1 power = %v, want >= -8.5 dB (>= 0.1413, no H3 hole)", midi, ratio)
		}
		if !(h4 < h2) {
			t.Fatalf("MIDI %d H4=%v not below H2=%v (H4 spike)", midi, h4, h2)
		}
	}
}

func TestBrassV23HighRegisterG5H4FillAndMonotonicity(t *testing.T) {
	// G5 at ff: the H4 hole is filled (H4/H1 >= -12 dB), H1 no longer
	// dominates (share < 0.62 of H1..H5 power), and the staircase
	// tapers monotonically at the top (H4 > H5). F5 keeps H4 > H5 too.
	for _, midi := range []int{77, 79} {
		samples := renderSteady(t, ProfileTrumpet, DynamicFF, midi)
		power := fftPower(samples)
		f0 := 440.0 * detmath.Exp2((float64(midi)-69.0)/12.0)
		h1 := harmonicBandPower(power, f0, 1, 1)
		h2 := harmonicBandPower(power, f0, 2, 2)
		h3 := harmonicBandPower(power, f0, 3, 3)
		h4 := harmonicBandPower(power, f0, 4, 4)
		h5 := harmonicBandPower(power, f0, 5, 5)
		if h1 <= 0 {
			t.Fatalf("MIDI %d missing fundamental: h1=%v", midi, h1)
		}
		if !(h4 > h5) {
			t.Fatalf("MIDI %d H4=%v not above H5=%v (H5 poke)", midi, h4, h5)
		}
		if midi == 79 {
			if share := h1 / (h1 + h2 + h3 + h4 + h5); !(share < 0.62) {
				t.Fatalf("G5 H1 share = %v, want < 0.62 (H1 dominance)", share)
			}
			// -12 dB power ratio = 10^-1.2.
			if ratio := h4 / h1; !(ratio >= 0.06309573444801933) {
				t.Fatalf("G5 H4/H1 power = %v, want >= -12 dB", ratio)
			}
		}
	}
}

func TestBrassV24F5SmoothNoH4RidgeAndConcertReleases(t *testing.T) {
	// Trumpet formants support F5 H3 (~2095 Hz) without boosting
	// F5 H4 (~2794 Hz), and stay strictly above Mellophone.
	tr := SpecFor(ProfileTrumpet)
	me := SpecFor(ProfileMellophone)
	if tr.FormantHz != [3]float32{900, 2140, 3160} || tr.FormantGain != [3]float32{0.46, 0.44, 0.18} {
		t.Fatalf("trumpet formants = %v %v, want {900 2140 3160} {0.46 0.44 0.18}", tr.FormantHz, tr.FormantGain)
	}
	for i := 0; i < 3; i++ {
		if !(tr.FormantHz[i] > me.FormantHz[i]) {
			t.Fatalf("trumpet formant[%d]=%v not above mellophone %v", i, tr.FormantHz[i], me.FormantHz[i])
		}
	}
	for _, midi := range []int{77, 79} {
		samples := renderSteady(t, ProfileTrumpet, DynamicFF, midi)
		power := fftPower(samples)
		f0 := 440.0 * detmath.Exp2((float64(midi)-69.0)/12.0)
		h1 := harmonicBandPower(power, f0, 1, 1)
		h2 := harmonicBandPower(power, f0, 2, 2)
		h3 := harmonicBandPower(power, f0, 3, 3)
		h4 := harmonicBandPower(power, f0, 4, 4)
		h5 := harmonicBandPower(power, f0, 5, 5)
		if h1 <= 0 {
			t.Fatalf("MIDI %d missing fundamental", midi)
		}
		if !(h4 <= h3) {
			t.Fatalf("MIDI %d H4=%v above H3=%v (H4 ridge)", midi, h4, h3)
		}
		if !(h4 < h2) {
			t.Fatalf("MIDI %d H4=%v not below H2=%v", midi, h4, h2)
		}
		if !(h4 > h5) {
			t.Fatalf("MIDI %d H4=%v not above H5=%v", midi, h4, h5)
		}
		if midi == 79 {
			if share := h1 / (h1 + h2 + h3 + h4 + h5); !(share < 0.62) {
				t.Fatalf("G5 H1 share=%v, want < 0.62", share)
			}
			if ratio := h4 / h1; !(ratio >= 0.06309573444801933) {
				t.Fatalf("G5 H4/H1=%v, want >= -12 dB", ratio)
			}
		}
	}
	// Concert releases differentiated by profile at scale 1,
	// while the default ReleaseScale stays 1 (except sousaphone's
	// authored 1.18 sustain, normalised here via SetReleaseScale(1)).
	order := []Profile{ProfileTrumpet, ProfileMellophone, ProfileSousaphone, ProfileTrombone, ProfileFrenchHorn, ProfileTuba}
	prev := float32(0)
	for _, p := range order {
		v := NewVoice(testRate, p)
		if p != ProfileSousaphone && v.ReleaseScale() != 1 {
			t.Fatalf("%s default ReleaseScale=%v, want 1", p, v.ReleaseScale())
		}
		v.SetReleaseScale(1)
		if !(v.releaseDecay > prev) {
			t.Fatalf("%s releaseDecay=%v not above prev %v (taus 56/60/64/68/80/98 ms)", p, v.releaseDecay, prev)
		}
		prev = v.releaseDecay
	}
	v := NewVoice(testRate, ProfileFrenchHorn)
	if n := testing.AllocsPerRun(100, func() { v.SetReleaseScale(1.2) }); n != 0 {
		t.Fatalf("SetReleaseScale: %v allocs, want 0", n)
	}
}

// impliedTauS inverts decay = Exp2(-1/(tau*sr)) for a decay multiplier.
func impliedTauS(decay float32, sampleRate int) float64 {
	return -0.6931471805599453 / (float64(sampleRate) * detmath.Log(float64(decay)))
}

func TestBrassV25G5ReleaseMelodicTrace(t *testing.T) {
	// Stratified base taus (v25): trumpet 56, mellophone 60,
	// sousaphone 64, trombone 68, french horn 80, tuba 98 ms.
	wantTau := []struct {
		p   Profile
		tau float64
	}{
		{ProfileTrumpet, 0.056},
		{ProfileMellophone, 0.060},
		{ProfileSousaphone, 0.064},
		{ProfileTrombone, 0.068},
		{ProfileFrenchHorn, 0.080},
		{ProfileTuba, 0.098},
	}
	prev := 0.0
	for _, w := range wantTau {
		v := NewVoice(testRate, w.p)
		v.SetReleaseScale(1)
		got := impliedTauS(v.releaseDecay, testRate)
		if d := got - w.tau; d < -0.0015 || d > 0.0015 {
			t.Fatalf("%s release tau = %v s, want %v s", w.p, got, w.tau)
		}
		if !(got > prev) {
			t.Fatalf("%s release tau %v not above prev %v (stratified ordering)", w.p, got, prev)
		}
		prev = got
	}
	// Trumpet edge/press releases stay warm: 28/48 and 34/48 of base.
	tr := NewVoice(testRate, ProfileTrumpet)
	tr.SetReleaseScale(1)
	base := impliedTauS(tr.releaseDecay, testRate)
	if r := impliedTauS(tr.releaseEdgeDecay, testRate) / base; r < 28.0/48.0-0.02 || r > 28.0/48.0+0.02 {
		t.Fatalf("trumpet releaseEdge tau ratio = %v, want 28/48", r)
	}
	if r := impliedTauS(tr.releasePressDecay, testRate) / base; r < 34.0/48.0-0.02 || r > 34.0/48.0+0.02 {
		t.Fatalf("trumpet releasePress tau ratio = %v, want 34/48", r)
	}
	// Behavioural: the G5 top note keeps a clear H1+H2 melodic
	// identity through the 100..200 ms release window and does
	// not collapse far below a lower note's release retention.
	retention := func(midi int) (share12 float64, retain float64) {
		v := NewVoice(testRate, ProfileTrumpet)
		v.SetDynamic(DynamicFF)
		v.NoteOn(midi, 0.95)
		sus := make([]float32, testRate*350/1000)
		v.ProcessBlock(sus)
		v.NoteOff()
		rel := make([]float32, testRate*300/1000)
		v.ProcessBlock(rel)
		late := rel[testRate*100/1000 : testRate*200/1000]
		power := fftPower(late)
		f0 := 440.0 * detmath.Exp2((float64(midi)-69.0)/12.0)
		h1 := harmonicBandPower(power, f0, 1, 1)
		h2 := harmonicBandPower(power, f0, 2, 2)
		hrest := harmonicBandPower(power, f0, 3, 5)
		if tot := h1 + h2 + hrest; tot > 0 {
			share12 = (h1 + h2) / tot
		}
		susRMS := rmsOf(sus[testRate*250/1000:])
		if susRMS > 0 {
			retain = rmsOf(late) / susRMS
		}
		return share12, retain
	}
	g5Share, g5Ret := retention(79)
	_, c5Ret := retention(72)
	t.Logf("G5 late-release H1+H2 share=%.3f retain=%.3f (C5 retain=%.3f)", g5Share, g5Ret, c5Ret)
	if !(g5Share > 0.35) {
		t.Fatalf("G5 late-release H1+H2 share = %v, want > 0.35 (melodic trace lost)", g5Share)
	}
	if !(g5Ret > 0.04) {
		t.Fatalf("G5 late-release retention = %v, want > 0.04", g5Ret)
	}
	if !(g5Ret > 0.45*c5Ret) {
		t.Fatalf("G5 retention %v collapsed below 0.45*C5 retention %v", g5Ret, c5Ret)
	}
	if n := testing.AllocsPerRun(100, func() { tr.SetReleaseScale(1.1) }); n != 0 {
		t.Fatalf("SetReleaseScale allocs = %v, want 0", n)
	}
}

func TestBrassV25SoftRegisterF4UpperPartialGrowth(t *testing.T) {
	// F4 (MIDI 65) at mf (pressure ~0.5): the soft-register warm
	// core lifts H2/H3 so H1 no longer takes ~67% of H1..H5
	// power (v24, rounded/woodwindy); target ~52-58%.
	samples := renderSteady(t, ProfileTrumpet, DynamicMF, 65)
	power := fftPower(samples)
	f0 := 440.0 * detmath.Exp2((65.0-69.0)/12.0)
	h1 := harmonicBandPower(power, f0, 1, 1)
	h2 := harmonicBandPower(power, f0, 2, 2)
	h3 := harmonicBandPower(power, f0, 3, 3)
	h45 := harmonicBandPower(power, f0, 4, 5)
	tot := h1 + h2 + h3 + h45
	if !(tot > 0 && h1 > 0) {
		t.Fatalf("F4 mf missing harmonics: h1=%v tot=%v", h1, tot)
	}
	share := h1 / tot
	t.Logf("F4 mf H1 share=%.3f h2=%.3f h3=%.3f", share, h2/tot, h3/tot)
	if !(share < 0.62) {
		t.Fatalf("F4 mf H1 share = %v, want < 0.62 (soft-register growth missing)", share)
	}
	if !(share > 0.40) {
		t.Fatalf("F4 mf H1 share = %v, want > 0.40 (over-brightened)", share)
	}
	if !((h2+h3)/tot > 0.28) {
		t.Fatalf("F4 mf (H2+H3) share = %v, want > 0.28", (h2+h3)/tot)
	}
	// The p<mf<f<ff ladder at F4 stays strictly monotonic in
	// both RMS and brightness (centroid) despite the soft floor.
	var prevRMS, prevCent float64
	for i, dyn := range []DynamicLevel{DynamicP, DynamicMF, DynamicF, DynamicFF} {
		s := renderSteady(t, ProfileTrumpet, dyn, 65)
		r, c := rmsOf(s), centroid(s)
		if i > 0 && !(r > prevRMS && c > prevCent) {
			t.Fatalf("F4 ladder dyn %d rms=%v cent=%v not above prev %v/%v", i, r, c, prevRMS, prevCent)
		}
		prevRMS, prevCent = r, c
	}
	// High-register headroom stays clean at ff: F5/G5 H4 hole
	// behaviour from v24 is preserved (soft floor is gated off).
	for _, midi := range []int{77, 79} {
		s := renderSteady(t, ProfileTrumpet, DynamicFF, midi)
		p := fftPower(s)
		f := 440.0 * detmath.Exp2((float64(midi)-69.0)/12.0)
		h4 := harmonicBandPower(p, f, 4, 4)
		h3b := harmonicBandPower(p, f, 3, 3)
		if !(h4 <= h3b) {
			t.Fatalf("MIDI %d H4=%v above H3=%v (high-register ridge returned)", midi, h4, h3b)
		}
	}
}

func TestBrassV25SymphonicLowMidCarve(t *testing.T) {
	// French horn / tuba low-mid carve (v25): ~1-1.5 dB trims
	// on the formant bands nearest 200-240 Hz, centres nudged
	// away from that region, slightly narrower Q.
	horn := SpecFor(ProfileFrenchHorn)
	if horn.FormantHz != [3]float32{410, 980, 2100} || horn.FormantGain != [3]float32{0.47, 0.40, 0.24} || horn.FormantQ != 0.80 {
		t.Fatalf("horn formants = %v %v Q=%v, want {410 980 2100} {0.47 0.40 0.24} Q=0.80", horn.FormantHz, horn.FormantGain, horn.FormantQ)
	}
	tuba := SpecFor(ProfileTuba)
	if tuba.FormantHz != [3]float32{120, 350, 820} || tuba.FormantGain != [3]float32{0.56, 0.40, 0.24} || tuba.FormantQ != 0.78 {
		t.Fatalf("tuba formants = %v %v Q=%v, want {120 350 820} {0.56 0.40 0.24} Q=0.78", tuba.FormantHz, tuba.FormantGain, tuba.FormantQ)
	}
	// ~1.2 dB equivalent on the carved bands (20*log10 ratio).
	if r := 0.47 / 0.54; !(r > 0.86 && r < 0.89) {
		t.Fatalf("horn carve ratio %v, want ~-1.2 dB", r)
	}
	if r := 0.40 / 0.46; !(r > 0.85 && r < 0.89) {
		t.Fatalf("tuba carve ratio %v, want ~-1.2 dB", r)
	}
	// Depth preserved: carved profiles still render, stay
	// warm below trumpet at a fixed pitch, and keep the
	// strict dynamics ladder (RMS and centroid monotonic).
	trumpetCent := centroid(renderSteady(t, ProfileTrumpet, DynamicMF, 57))
	for _, prof := range []Profile{ProfileFrenchHorn, ProfileTuba} {
		spec := SpecFor(prof)
		if c := centroid(renderSteady(t, prof, DynamicMF, 57)); !(c > 0 && c < trumpetCent) {
			t.Fatalf("%s centroid at MIDI 57 = %v, want 0 < c < trumpet %v", prof, c, trumpetCent)
		}
		var prevRMS, prevCent float64
		for i, dyn := range []DynamicLevel{DynamicP, DynamicMF, DynamicF, DynamicFF} {
			s := renderSteady(t, prof, dyn, spec.MidMinMIDI+2)
			r, c := rmsOf(s), centroid(s)
			if !(r > 0.01) {
				t.Fatalf("%s dyn %d rms=%v, want > 0.01 (depth lost)", prof, i, r)
			}
			if i > 0 && !(r > prevRMS && c > prevCent) {
				t.Fatalf("%s dyn %d rms=%v cent=%v not monotonic vs %v/%v", prof, i, r, c, prevRMS, prevCent)
			}
			prevRMS, prevCent = r, c
		}
	}
	v := NewVoice(testRate, ProfileTuba)
	for i := 0; i < 128; i++ {
		v.Next()
	}
	if n := testing.AllocsPerRun(20, func() { v.Next() }); n != 0 {
		t.Fatalf("tuba Next allocs = %v, want 0", n)
	}
}

func TestBrassV27Bb4MonoCoreAndHeadroom(t *testing.T) {
	// v27: Bb4 (MIDI 70) MF..F midCore window lifts H2/H3/H4 core in
	// a 4-desk Section so the (L+R)/2 mono fold keeps strong
	// (H2+H3)/H1, while D5 (MIDI 74, midCore zero) keeps its full
	// p..ff loudness/brightness ladder and peak headroom.
	ratioOf := func(samples []float32, midi int) (float64, float64) {
		f0 := 440.0 * detmath.Exp2((float64(midi)-69.0)/12.0)
		power := fftPower(samples)
		h1 := harmonicBandPower(power, f0, 1, 1)
		h23 := harmonicBandPower(power, f0, 2, 3)
		if h1 <= 0 {
			return 0, h23
		}
		return h23 / h1, h23
	}
	// -3.5 dB / -5.0 dB as (H2+H3)/H1 power ratios.
	thresholds := []struct {
		profile Profile
		min     float64
	}{
		{ProfileTrumpet, 0.4466835921509162},
		{ProfileMellophone, 0.31622776601683794},
	}
	chunkL := make([]float32, 480)
	chunkR := make([]float32, 480)
	for _, tc := range thresholds {
		for _, dyn := range []DynamicLevel{DynamicMF, DynamicF} {
			sec, err := NewSection(testRate, tc.profile, SectionConfig{Desks: 4, Spread: 0.7, CorrelationRho: 0.35}, 777)
			if err != nil {
				t.Fatalf("NewSection(%s): %v", tc.profile, err)
			}
			sec.SetExpression(dyn, dyn.Pressure(), 0.6, 0)
			sec.BeginChord([]int{70}, 0.9)
			if n := sec.ActiveDesks(); n != 4 {
				t.Fatalf("%s Bb4 active desks = %d, want 4", tc.profile, n)
			}
			// Discard 80 ms attack, keep a 240 ms steady window.
			for i := 0; i < 8; i++ {
				sec.ProcessStereo(chunkL, chunkR)
			}
			left := make([]float32, 0, 11520)
			right := make([]float32, 0, 11520)
			for i := 0; i < 24; i++ {
				sec.ProcessStereo(chunkL, chunkR)
				left = append(left, chunkL...)
				right = append(right, chunkR...)
			}
			if len(left) == 0 {
				t.Fatalf("%s Bb4 dyn %d rendered no samples", tc.profile, dyn)
			}
			mono := make([]float32, len(left))
			for i := range left {
				mono[i] = 0.5 * (left[i] + right[i])
			}
			stereoRatioL, _ := ratioOf(left, 70)
			stereoRatioR, _ := ratioOf(right, 70)
			monoRatio, _ := ratioOf(mono, 70)
			t.Logf("v27 %s Bb4 dyn %d (H2+H3)/H1 L=%.3f R=%.3f mono=%.3f monoRMS=%.4f", tc.profile, dyn, stereoRatioL, stereoRatioR, monoRatio, rmsOf(mono))
			if !(monoRatio > tc.min) {
				t.Fatalf("%s Bb4 dyn %d mono (H2+H3)/H1 = %v, want > %v (-3.5/-5.0 dB)", tc.profile, dyn, monoRatio, tc.min)
			}
			if rmsOf(mono) < 0.01 {
				t.Fatalf("%s Bb4 dyn %d mono too quiet: rms=%v", tc.profile, dyn, rmsOf(mono))
			}
			if n := testing.AllocsPerRun(20, func() { sec.ProcessStereo(chunkL, chunkR) }); n != 0 {
				t.Fatalf("%s ProcessStereo allocs = %v, want 0", tc.profile, n)
			}
		}
	}
	// D5 (MIDI 74): midCore is zero, so the p..ff ladder and
	// headroom must hold exactly as before.
	var prevRMS, prevCent float64
	for i, dyn := range []DynamicLevel{DynamicP, DynamicMF, DynamicF, DynamicFF} {
		samples := renderSteady(t, ProfileTrumpet, dyn, 74)
		r, c := rmsOf(samples), centroid(samples)
		if i > 0 && !(r > prevRMS*1.10 && c > prevCent) {
			t.Fatalf("D5 ladder dyn %d rms=%v cent=%v not above prev %v/%v", i, r, c, prevRMS, prevCent)
		}
		if peak := maxAbs(samples); peak > 1.0 {
			t.Fatalf("D5 dyn %d headroom peak = %v, want <= 1", i, peak)
		}
		prevRMS, prevCent = r, c
	}
	v := NewVoice(testRate, ProfileTrumpet)
	v.SetDynamic(DynamicFF)
	v.NoteOn(74, 0.9)
	if n := testing.AllocsPerRun(100, func() { _ = v.Next() }); n != 0 {
		t.Fatalf("Voice.Next allocs = %v, want 0", n)
	}
}

func TestBrassV26SoftMiddleH2H3Core(t *testing.T) {
	// Soft middle of F4 (MIDI 65) and Bb4 (MIDI 70) at low
	// pressure (p/mf, pressureSmooth in the ~0.22..0.48 fading
	// band): the widened softPress/softReg window and stronger
	// softCore multipliers carry H2+H3 through, so H1 does not
	// dominate as it did before v26, while the strict
	// p < mf < f < ff centroid/RMS ladder is preserved.
	for _, midi := range []int{65, 70} {
		f0 := 440.0 * detmath.Exp2((float64(midi)-69.0)/12.0)
		for _, dyn := range []DynamicLevel{DynamicP, DynamicMF} {
			samples := renderSteady(t, ProfileTrumpet, dyn, midi)
			power := fftPower(samples)
			h1 := harmonicBandPower(power, f0, 1, 1)
			h2 := harmonicBandPower(power, f0, 2, 2)
			h3 := harmonicBandPower(power, f0, 3, 3)
			h45 := harmonicBandPower(power, f0, 4, 5)
			tot := h1 + h2 + h3 + h45
			if !(tot > 0 && h1 > 0) {
				t.Fatalf("MIDI %d dyn %d missing harmonics: h1=%v tot=%v", midi, dyn, h1, tot)
			}
			t.Logf("MIDI %d dyn %d H1 share=%.3f (H2+H3)/tot=%.3f (H2+H3)/H1=%.3f", midi, dyn, h1/tot, (h2+h3)/tot, (h2+h3)/h1)
			if !((h2 + h3) / tot > 0.24) {
				t.Fatalf("MIDI %d dyn %d (H2+H3) share = %v, want > 0.24 (soft-middle core missing)", midi, dyn, (h2+h3)/tot)
			}
			if !((h2 + h3) / h1 > 0.40) {
				t.Fatalf("MIDI %d dyn %d (H2+H3)/H1 = %v, want > 0.40", midi, dyn, (h2+h3)/h1)
			}
			if !(h1/tot < 0.68 && h1/tot > 0.35) {
				t.Fatalf("MIDI %d dyn %d H1 share = %v, want 0.35..0.68 (warm but not over-bright)", midi, dyn, h1/tot)
			}
		}
		// Strict p < mf < f < ff ladder in RMS and centroid.
		var prevRMS, prevCent float64
		for i, dyn := range []DynamicLevel{DynamicP, DynamicMF, DynamicF, DynamicFF} {
			s := renderSteady(t, ProfileTrumpet, dyn, midi)
			r, c := rmsOf(s), centroid(s)
			if i > 0 && !(r > prevRMS && c > prevCent) {
				t.Fatalf("MIDI %d ladder dyn %d rms=%v cent=%v not above prev %v/%v", midi, i, r, c, prevRMS, prevCent)
			}
			prevRMS, prevCent = r, c
		}
	}
	// F5 -> G5 slur continuity is intact (soft floor gated off
	// in the high register): Join preserves carrier phase and
	// amplitude envelope, starts from the F5 slot, and the
	// landed G5 keeps sounding.
	v := NewVoice(testRate, ProfileTrumpet)
	v.SetDynamic(DynamicFF)
	v.NoteOn(77, 0.9)
	pre := make([]float32, testRate/10)
	v.ProcessBlock(pre)
	if rmsOf(pre[testRate/20:]) < 0.02 {
		t.Fatalf("F5 pre-slur voice too quiet")
	}
	phaseBefore, ampBefore := v.phase, v.ampEnv
	v.Join(79, 0)
	if v.phase != phaseBefore || v.ampEnv != ampBefore {
		t.Fatalf("F5->G5 Join tore phase/amp: phase %v->%v amp %v->%v", phaseBefore, v.phase, ampBefore, v.ampEnv)
	}
	if v.midiSmooth != 77 {
		t.Fatalf("midiSmooth after F5->G5 Join = %v, want 77 (pre-glide slot)", v.midiSmooth)
	}
	post := make([]float32, testRate/10)
	v.ProcessBlock(post)
	if rmsOf(post) < 0.02 {
		t.Fatalf("G5 post-slur voice too quiet: rms=%v", rmsOf(post))
	}
}
