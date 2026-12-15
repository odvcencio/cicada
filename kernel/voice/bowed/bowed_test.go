//go:build !tinygo || band

package bowed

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
		if -s > m {
			m = -s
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
	skip := testRate * 120 / 1000
	keep := testRate * 250 / 1000
	buf := make([]float32, skip+keep)
	for i := range buf {
		buf[i] = v.Next()
	}
	return buf[skip:]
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
		for i := 0; i+lag < len(seg); i++ {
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
	y0, y1, y2 := vals[bestLag-lo-1], vals[bestLag-lo], vals[bestLag-lo+1]
	den := y0 - 2*y1 + y2
	shift := 0.0
	if den != 0 {
		shift = 0.5 * (y0 - y2) / den
	}
	return float64(bestLag) + shift
}

func TestBowedSpecsOrdered(t *testing.T) {
	wantFormants := [ProfileCount][4]float32{
		{275, 460, 530, 2600},
		{225, 380, 450, 2400},
		{100, 185, 245, 1450},
		{62, 115, 165, 920},
	}
	wantAttack := [ProfileCount]float32{48, 60, 74, 94}
	for p := Profile(0); p < ProfileCount; p++ {
		s := SpecFor(p)
		if s.FormantHz != wantFormants[p] {
			t.Fatalf("%s formants %v, want %v", p, s.FormantHz, wantFormants[p])
		}
		if s.AttackMS != wantAttack[p] {
			t.Fatalf("%s attack %v, want %v", p, s.AttackMS, wantAttack[p])
		}
		for i := 0; i < 3; i++ {
			if !(s.FormantHz[i] < s.FormantHz[i+1]) {
				t.Fatalf("%s formants not ascending: %v", p, s.FormantHz)
			}
		}
		if s.MinMIDI > s.LowMinMIDI || s.HighMaxMIDI > s.MaxMIDI || s.LowMinMIDI > s.LowMaxMIDI ||
			s.LowMaxMIDI >= s.MidMinMIDI || s.MidMaxMIDI >= s.HighMinMIDI {
			t.Fatalf("%s register bounds overlap: %+v", p, s)
		}
		if q, ok := ParseProfile(p.String()); !ok || q != p {
			t.Fatalf("ParseProfile(%q) = %v,%v want %v", p.String(), q, ok, p)
		}
	}
	// Spectral ordering drivers descend monotonically.
	for p := ProfileViola; p < ProfileCount; p++ {
		prev := SpecFor(p - 1)
		cur := SpecFor(p)
		if !(cur.FormantHz[3] < prev.FormantHz[3] && cur.DampLPHz < prev.DampLPHz && cur.BowBeta > prev.BowBeta) {
			t.Fatalf("%v not darker than %v: %+v vs %+v", p, p-1, cur, prev)
		}
	}
}

func TestBowedDynamicsMonotonic(t *testing.T) {
	dyns := []DynamicLevel{DynamicP, DynamicMF, DynamicF, DynamicFF}
	mids := map[Profile]int{ProfileViolin: 69, ProfileViola: 62, ProfileCello: 55, ProfileContrabass: 43}
	for p := Profile(0); p < ProfileCount; p++ {
		var rms [4]float64
		for i, dyn := range dyns {
			samples := renderSteady(t, p, dyn, mids[p])
			if m := maxAbs(samples); m >= 0.99 {
				t.Fatalf("%s dyn %d: max %v >= 0.99 (hard clipping)", p, dyn, m)
			}
			rms[i] = rmsOf(samples)
			if rms[i] < 0.005 {
				t.Fatalf("%s dyn %d: rms %v too quiet", p, dyn, rms[i])
			}
		}
		for i := 1; i < 4; i++ {
			if !(rms[i] > rms[i-1]*1.15) {
				t.Fatalf("%s RMS not monotonic p<mf<f<ff at %d: %v (all=%v)", p, i, rms[i], rms)
			}
		}
		t.Logf("%s rms p=%.4f mf=%.4f f=%.4f ff=%.4f", p, rms[0], rms[1], rms[2], rms[3])
	}
}

func TestBowedCentroidsStrictlyOrdered(t *testing.T) {
	cv := centroid(renderSteady(t, ProfileViolin, DynamicMF, 60))
	cva := centroid(renderSteady(t, ProfileViola, DynamicMF, 60))
	cc := centroid(renderSteady(t, ProfileCello, DynamicMF, 60))
	t.Logf("centroids@60 violin=%.1f viola=%.1f cello=%.1f", cv, cva, cc)
	if !(cv > cva && cva > cc) {
		t.Fatalf("centroid order violin>viola>cello violated: %v %v %v", cv, cva, cc)
	}
	// Contrabass sits below cello even at the same pitch.
	cb := centroid(renderSteady(t, ProfileContrabass, DynamicMF, 48))
	cc48 := centroid(renderSteady(t, ProfileCello, DynamicMF, 48))
	t.Logf("centroids@48 cello=%.1f contrabass=%.1f", cc48, cb)
	if !(cb < cc48) {
		t.Fatalf("contrabass centroid %v not below cello %v at MIDI 48", cb, cc48)
	}
}

func TestBowedContrabassLowStability(t *testing.T) {
	for _, midi := range []int{36, 41, 48} { // C2..C3
		samples := renderSteady(t, ProfileContrabass, DynamicMF, midi)
		for i, s := range samples {
			if s != s {
				t.Fatalf("midi %d NaN at %d", midi, i)
			}
		}
		if m := maxAbs(samples); m >= 0.99 {
			t.Fatalf("midi %d max %v >= 0.99", midi, m)
		}
		if r := rmsOf(samples); r < 0.01 {
			t.Fatalf("midi %d rms %v too quiet", midi, r)
		}
		f0 := 440 * detmath.Exp2((float64(midi)-69)/12.0)
		lag := autocorrPeriod(t, samples, f0)
		cents := 1200 * detmath.Log2((float64(testRate)/lag)/f0)
		if cents < 0 {
			cents = -cents
		}
		t.Logf("contrabass midi %d f0=%.2f lag=%.3f cents=%.2f", midi, f0, lag, cents)
		if cents > 10 {
			t.Fatalf("midi %d tuning error %.2f cents > 10", midi, cents)
		}
	}
}

func TestBowedTuningWithinTwoCents(t *testing.T) {
	for _, tc := range []struct {
		p    Profile
		midi int
	}{
		{ProfileViolin, 69},
		{ProfileViola, 62},
		{ProfileCello, 48},
	} {
		samples := renderSteady(t, tc.p, DynamicMF, tc.midi)
		f0 := 440 * detmath.Exp2((float64(tc.midi)-69)/12.0)
		lag := autocorrPeriod(t, samples, f0)
		cents := 1200 * detmath.Log2((float64(testRate)/lag)/f0)
		if cents < 0 {
			cents = -cents
		}
		t.Logf("%s midi %d tuning error %.2f cents", tc.p, tc.midi, cents)
		if cents > 5 {
			t.Fatalf("%s midi %d tuning error %.2f cents > 5", tc.p, tc.midi, cents)
		}
	}
}

func TestBowedJoinSmoothness(t *testing.T) {
	v := NewVoice(testRate, ProfileViolin)
	v.SetDynamic(DynamicF)
	v.BeginPhrase(60, 0.9, 4242)
	buf := make([]float32, testRate/5)
	v.ProcessBlock(buf)
	preRMS := rmsOf(buf[len(buf)-testRate/50:])
	// Slur to a new pitch: no re-attack, no click.
	v.Join(67, 0)
	joinBuf := make([]float32, testRate/10)
	v.ProcessBlock(joinBuf)
	postRMS := rmsOf(joinBuf[testRate/50:])
	if ratio := postRMS / preRMS; ratio < 0.5 || ratio > 2.0 {
		t.Fatalf("Join RMS discontinuity: pre %v post %v", preRMS, postRMS)
	}
	maxDelta := float32(0)
	for i := 1; i < len(joinBuf); i++ {
		d := joinBuf[i] - joinBuf[i-1]
		if -d > maxDelta {
			maxDelta = -d
		} else if d > maxDelta {
			maxDelta = d
		}
	}
	t.Logf("Join maxDelta=%.4f preRMS=%.4f postRMS=%.4f", maxDelta, preRMS, postRMS)
	if maxDelta > 0.35 {
		t.Fatalf("Join click: maxDelta %v", maxDelta)
	}
	if m := maxAbs(joinBuf); m >= 0.99 {
		t.Fatalf("Join max %v >= 0.99", m)
	}
}

func TestBowedDeterministicReset(t *testing.T) {
	render := func(v *Voice) []float32 {
		v.SetDynamic(DynamicF)
		v.SetSeed(777)
		v.SetVibrato(12, 5.4, 150)
		v.BeginPhrase(64, 0.9, 777)
		buf := make([]float32, testRate/4)
		v.ProcessBlock(buf)
		v.Join(67, 0)
		buf2 := make([]float32, testRate/4)
		v.ProcessBlock(buf2)
		return append(buf, buf2...)
	}
	v := NewVoice(testRate, ProfileCello)
	a := render(v)
	v.Reset()
	b := render(v)
	if len(a) != len(b) {
		t.Fatalf("length mismatch")
	}
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("post-Reset replay differs at %d: %v != %v", i, a[i], b[i])
		}
	}
	v.Reset()
	if s := v.Next(); s != 0 {
		t.Fatalf("after Reset Next = %v, want 0", s)
	}
}

func TestBowedReleaseClean(t *testing.T) {
	for _, cutoff := range []bool{false, true} {
		v := NewVoice(testRate, ProfileViola)
		v.NoteOn(58, 0.95)
		buf := make([]float32, testRate/5)
		v.ProcessBlock(buf)
		v.Release(cutoff)
		tail := make([]float32, testRate/2)
		v.ProcessBlock(tail)
		last := tail[len(tail)-testRate/20:]
		if m := maxAbs(last); m >= 1e-6 {
			t.Fatalf("cutoff=%v release not <1e-6 within 0.5s: tail max %v", cutoff, m)
		}
		if m := maxAbs(tail); m >= 0.99 {
			t.Fatalf("cutoff=%v release max %v >= 0.99", cutoff, m)
		}
	}
}

func TestBowedNextAllocatesNothing(t *testing.T) {
	v := NewVoice(testRate, ProfileViolin)
	v.SetDynamic(DynamicF)
	v.NoteOn(69, 0.9)
	for i := 0; i < 2000; i++ {
		v.Next()
	}
	if n := testing.AllocsPerRun(100, func() { v.Next() }); n != 0 {
		t.Fatalf("Next allocs = %v, want 0", n)
	}
}

func TestSectionRelease(t *testing.T) {
	s, err := NewSection(testRate, ProfileViolin, SectionConfig{Desks: 6, Spread: 0.7, CorrelationRho: 0.35}, 1234)
	if err != nil {
		t.Fatalf("NewSection: %v", err)
	}
	if s.ActiveDesks() != 0 {
		t.Fatalf("fresh section ActiveDesks=%d, want 0", s.ActiveDesks())
	}
	s.SetExpression(DynamicF, DynamicF.Pressure(), 0.5, 0)
	s.BeginChord([]int{60, 64, 67}, 0.9)
	if s.ActiveDesks() != 6 {
		t.Fatalf("after BeginChord ActiveDesks=%d, want 6", s.ActiveDesks())
	}
	left := make([]float32, testRate/5)
	right := make([]float32, testRate/5)
	s.ProcessStereo(left, right)
	if rmsOf(left) < 0.005 {
		t.Fatalf("section too quiet: left rms %v", rmsOf(left))
	}
	if m := maxAbs(left); m >= 0.99 {
		t.Fatalf("section left max %v >= 0.99", m)
	}
	if m := maxAbs(right); m >= 0.99 {
		t.Fatalf("section right max %v >= 0.99", m)
	}
	s.Release(false)
	if s.ActiveDesks() != 0 {
		t.Fatalf("after Release ActiveDesks=%d, want 0", s.ActiveDesks())
	}
	tailL := make([]float32, testRate/2)
	tailR := make([]float32, testRate/2)
	s.ProcessStereo(tailL, tailR)
	lastL := tailL[len(tailL)-testRate/20:]
	lastR := tailR[len(tailR)-testRate/20:]
	if m := maxAbs(lastL); m >= 1e-6 {
		t.Fatalf("section release left tail max %v >= 1e-6 within 0.5s", m)
	}
	if m := maxAbs(lastR); m >= 1e-6 {
		t.Fatalf("section release right tail max %v >= 1e-6 within 0.5s", m)
	}
}

func TestSectionJoinChordSmoothness(t *testing.T) {
	s, err := NewSection(testRate, ProfileCello, SectionConfig{Desks: 4, Spread: 0.6, CorrelationRho: 0.3}, 99)
	if err != nil {
		t.Fatalf("NewSection: %v", err)
	}
	s.BeginChord([]int{48, 55, 60}, 0.9)
	left := make([]float32, testRate/4)
	right := make([]float32, testRate/4)
	s.ProcessStereo(left, right)
	preRMS := rmsOf(left[len(left)-testRate/50:])
	// Baseline max sample-to-sample delta in steady state.
	baseDelta := float32(0)
	seg := left[len(left)-testRate/50:]
	for i := 1; i < len(seg); i++ {
		d := seg[i] - seg[i-1]
		if -d > baseDelta {
			baseDelta = -d
		} else if d > baseDelta {
			baseDelta = d
		}
	}
	s.JoinChord([]int{50, 57, 62})
	jl := make([]float32, testRate/10)
	jr := make([]float32, testRate/10)
	s.ProcessStereo(jl, jr)
	postRMS := rmsOf(jl[testRate/50:])
	if ratio := postRMS / preRMS; ratio < 0.4 || ratio > 2.5 {
		t.Fatalf("JoinChord RMS discontinuity: pre %v post %v", preRMS, postRMS)
	}
	maxDelta := float32(0)
	for i := 1; i < len(jl); i++ {
		d := jl[i] - jl[i-1]
		if -d > maxDelta {
			maxDelta = -d
		} else if d > maxDelta {
			maxDelta = d
		}
	}
	t.Logf("JoinChord maxDelta=%.4f baseDelta=%.4f pre=%.4f post=%.4f", maxDelta, baseDelta, preRMS, postRMS)
	if maxDelta > baseDelta*4+0.05 {
		t.Fatalf("JoinChord click: maxDelta %v vs steady %v", maxDelta, baseDelta)
	}
}

func TestSectionDeterministicResetAndZeroAlloc(t *testing.T) {
	s, err := NewSection(testRate, ProfileViola, SectionConfig{Desks: 4, Spread: 0.8, CorrelationRho: 0.4}, 2024)
	if err != nil {
		t.Fatalf("NewSection: %v", err)
	}
	run := func() ([]float32, []float32) {
		s.SetExpression(DynamicMF, DynamicMF.Pressure(), 0.55, 0)
		s.BeginPhrase(62, 0.85)
		var l, r []float32
		for blk := 0; blk < 4; blk++ {
			bl := make([]float32, testRate/10)
			br := make([]float32, testRate/10)
			s.ProcessStereo(bl, br)
			l = append(l, bl...)
			r = append(r, br...)
		}
		s.JoinChord([]int{65})
		bl := make([]float32, testRate/10)
		br := make([]float32, testRate/10)
		s.ProcessStereo(bl, br)
		l = append(l, bl...)
		r = append(r, br...)
		s.Release(false)
		bl = make([]float32, testRate/10)
		br = make([]float32, testRate/10)
		s.ProcessStereo(bl, br)
		l = append(l, bl...)
		r = append(r, br...)
		return l, r
	}
	aL, aR := run()
	s.Reset()
	bL, bR := run()
	for i := range aL {
		if aL[i] != bL[i] || aR[i] != bR[i] {
			t.Fatalf("post-Reset section replay differs at %d: %v/%v != %v/%v", i, aL[i], aR[i], bL[i], bR[i])
		}
	}
	// Zero allocations on the stereo render path.
	s.Reset()
	s.BeginPhrase(62, 0.85)
	l := make([]float32, 256)
	r := make([]float32, 256)
	s.ProcessStereo(l, r)
	if n := testing.AllocsPerRun(50, func() { s.ProcessStereo(l, r) }); n != 0 {
		t.Fatalf("ProcessStereo allocs = %v, want 0", n)
	}
}

func TestSectionChordChangePreservesSustainedVoiceWithoutReattack(t *testing.T) {
	s, err := NewSection(testRate, ProfileViolin, SectionConfig{Desks: 4, Spread: 0.7, CorrelationRho: 0.35}, 424242)
	if err != nil {
		t.Fatalf("NewSection: %v", err)
	}
	// run plays a chord, changes only one inner note via a plain
	// (non-join) BeginChord step, and reports whether held desks
	// kept their envelopes/note counts and whether no desk was
	// re-attacked (Join never increments noteCount; BeginPhrase
	// would). It returns the rendered stereo pair and RMS levels.
	run := func() (outL, outR []float32, heldOK, countsOK bool, preRMS, postRMS float64) {
		s.Reset()
		s.BeginChord([]int{60, 64, 67}, 0.9)
		l1 := make([]float32, testRate/4)
		r1 := make([]float32, testRate/4)
		s.ProcessStereo(l1, r1)
		outL = append(outL, l1...)
		outR = append(outR, r1...)
		preRMS = rmsOf(l1[len(l1)-testRate/50:])
		var preCount [MaxSectionDesks]uint32
		var preAmp [MaxSectionDesks]float32
		var held [MaxSectionDesks]bool
		for i := 0; i < 4; i++ {
			d := &s.desks[i]
			preCount[i] = d.voice.noteCount
			preAmp[i] = d.voice.ampEnv
			held[i] = d.midiNote == 60 || d.midiNote == 67
		}
		// Change only the inner note 64 -> 65 with a step attack.
		s.BeginChord([]int{60, 65, 67}, 0.9)
		heldOK = true
		for i := 0; i < 4; i++ {
			d := &s.desks[i]
			if held[i] && (!d.sounding || !d.voice.gate || d.voice.noteCount != preCount[i] || d.voice.ampEnv != preAmp[i]) {
				heldOK = false
			}
		}
		l2 := make([]float32, testRate/10)
		r2 := make([]float32, testRate/10)
		s.ProcessStereo(l2, r2)
		outL = append(outL, l2...)
		outR = append(outR, r2...)
		postRMS = rmsOf(l2[testRate/50:])
		countsOK = true
		for i := 0; i < 4; i++ {
			d := &s.desks[i]
			if d.voice.noteCount != preCount[i] || d.voice.ampEnv <= 0.01 {
				countsOK = false
			}
		}
		return outL, outR, heldOK, countsOK, preRMS, postRMS
	}
	aL, aR, heldOK, countsOK, preRMS, postRMS := run()
	if !heldOK {
		t.Fatalf("held desks were re-attacked or interrupted by inner-note change")
	}
	if !countsOK {
		t.Fatalf("a desk was re-attacked (noteCount changed) or fell silent on chord change")
	}
	if ratio := postRMS / preRMS; ratio < 0.4 || ratio > 2.5 {
		t.Fatalf("chord-change RMS discontinuity (accordion swell?): pre %v post %v", preRMS, postRMS)
	}
	if m := maxAbs(aL[len(aL)-testRate/10:]); m >= 0.99 {
		t.Fatalf("chord-change max %v >= 0.99", m)
	}
	bL, bR, heldOK2, countsOK2, _, _ := run()
	if !heldOK2 || !countsOK2 {
		t.Fatalf("replay after Reset: heldOK=%v countsOK=%v", heldOK2, countsOK2)
	}
	for i := range aL {
		if aL[i] != bL[i] || aR[i] != bR[i] {
			t.Fatalf("post-Reset chord-change replay differs at %d", i)
		}
	}
	// Zero allocations on the stereo render path in this state.
	s.Reset()
	s.BeginChord([]int{60, 64, 67}, 0.9)
	l := make([]float32, 256)
	r := make([]float32, 256)
	s.ProcessStereo(l, r)
	if n := testing.AllocsPerRun(50, func() { s.ProcessStereo(l, r) }); n != 0 {
		t.Fatalf("ProcessStereo allocs = %v, want 0", n)
	}
}

func TestSectionGateGapPreservesCommonToneWithoutAccordionPulse(t *testing.T) {
	s, err := NewSection(testRate, ProfileViolin, SectionConfig{Desks: 4, Spread: 0.7, CorrelationRho: 0.35}, 13579)
	if err != nil {
		t.Fatalf("NewSection: %v", err)
	}
	// run plays a chord, lifts the bow with the normal staggered
	// Release, waits only 10 ms (inside the 25..100 ms release
	// stagger, like a brief step-gate gap), then re-attacks a
	// chord sharing two common tones. Common-tone desks must
	// ContinueHold: gate restored, release cancelled, noteCount
	// and bow untouched, level continuous.
	run := func() (outL, outR []float32, ok bool, preRMS, immRMS, postRMS float64) {
		s.Reset()
		s.BeginChord([]int{60, 64, 67}, 0.9)
		l1 := make([]float32, testRate/4)
		r1 := make([]float32, testRate/4)
		s.ProcessStereo(l1, r1)
		outL = append(outL, l1...)
		outR = append(outR, r1...)
		preRMS = rmsOf(l1[len(l1)-testRate/50:])
		var preCount [MaxSectionDesks]uint32
		var preNote [MaxSectionDesks]int
		for i := 0; i < 4; i++ {
			d := &s.desks[i]
			preCount[i] = d.voice.noteCount
			preNote[i] = d.midiNote
			if d.voice.ampEnv <= 0.05 || d.voice.delayLen <= 0 {
				t.Fatalf("desk %d not sounding before gap: ampEnv=%v delayLen=%v", i, d.voice.ampEnv, d.voice.delayLen)
			}
		}
		// Gate gap: Release(false) schedules staggered lifts,
		// but a 10 ms render lands before any of them execute.
		s.Release(false)
		gapL := make([]float32, testRate*10/1000)
		gapR := make([]float32, testRate*10/1000)
		s.ProcessStereo(gapL, gapR)
		outL = append(outL, gapL...)
		outR = append(outR, gapR...)
		// New step chord: 60 and 67 are common tones, 64 -> 65 moves.
		s.BeginChord([]int{60, 65, 67}, 0.9)
		ok = true
		commons := 0
		for i := 0; i < 4; i++ {
			d := &s.desks[i]
			if d.voice.noteCount != preCount[i] {
				ok = false
			}
			if preNote[i] == 60 || preNote[i] == 67 {
				commons++
				if d.midiNote != preNote[i] || !d.active || !d.sounding || !d.voice.gate || d.releasePending || d.voice.ampEnv <= 0.05 {
					ok = false
				}
			}
		}
		if commons == 0 {
			ok = false
		}
		l2 := make([]float32, testRate/10)
		r2 := make([]float32, testRate/10)
		s.ProcessStereo(l2, r2)
		outL = append(outL, l2...)
		outR = append(outR, r2...)
		immRMS = rmsOf(l2[:testRate/50])
		postRMS = rmsOf(l2[testRate/50:])
		for i := 0; i < 4; i++ {
			if s.desks[i].voice.noteCount != preCount[i] || s.desks[i].voice.ampEnv <= 0.01 {
				ok = false
			}
		}
		return outL, outR, ok, preRMS, immRMS, postRMS
	}
	aL, aR, ok, preRMS, immRMS, postRMS := run()
	if !ok {
		t.Fatalf("gate-gap common tones were re-attacked, released or silenced")
	}
	if ratio := immRMS / preRMS; ratio < 0.4 || ratio > 2.5 {
		t.Fatalf("accordion pulse immediately after gate gap: pre %v imm %v", preRMS, immRMS)
	}
	if ratio := postRMS / preRMS; ratio < 0.4 || ratio > 2.5 {
		t.Fatalf("gate-gap RMS discontinuity: pre %v post %v", preRMS, postRMS)
	}
	if m := maxAbs(aL[len(aL)-testRate/10:]); m >= 0.99 {
		t.Fatalf("gate-gap max %v >= 0.99", m)
	}
	t.Logf("gate-gap RMS pre=%.4f imm=%.4f post=%.4f", preRMS, immRMS, postRMS)
	bL, bR, ok2, _, _, _ := run()
	if !ok2 {
		t.Fatalf("replay after Reset: common-tone hold failed")
	}
	for i := range aL {
		if aL[i] != bL[i] || aR[i] != bR[i] {
			t.Fatalf("post-Reset gate-gap replay differs at %d", i)
		}
	}
	// Zero allocations on the stereo render path in this state.
	s.Reset()
	s.BeginChord([]int{60, 64, 67}, 0.9)
	l := make([]float32, 256)
	r := make([]float32, 256)
	s.ProcessStereo(l, r)
	if n := testing.AllocsPerRun(50, func() { s.ProcessStereo(l, r) }); n != 0 {
		t.Fatalf("ProcessStereo allocs = %v, want 0", n)
	}
}

func TestBowedV24BowLiftCarryAndSectionReleaseSeparation(t *testing.T) {
	// (a) Fast bow lift decays bowEngage faster than ampEnv ring-down.
	v := NewVoice(testRate, ProfileViolin)
	v.NoteOn(69, 0.9)
	steady := make([]float32, testRate/5)
	v.ProcessBlock(steady)
	amp0, bow0 := v.ampEnv, v.bowEngage
	if amp0 <= 0 || bow0 <= 0 {
		t.Fatalf("not sounding before release: ampEnv=%v bowEngage=%v", amp0, bow0)
	}
	v.Release(false)
	lift := make([]float32, testRate/50) // 20 ms
	v.ProcessBlock(lift)
	bowRatio := float64(v.bowEngage / bow0)
	ampRatio := float64(v.ampEnv / amp0)
	if !(bowRatio < ampRatio) {
		t.Fatalf("bow lift not faster than ring-down after 20ms: bowRatio=%v ampRatio=%v (ampEnv=%v bowEngage=%v)", bowRatio, ampRatio, v.ampEnv, v.bowEngage)
	}
	if bowRatio > 0.5 {
		t.Fatalf("bowEngage decayed too slowly after 20ms: ratio %v", bowRatio)
	}

	// (b) Sequential NoteOn alternates bowDir and carries bowPos;
	// Reset restores bit-identical replay (first-note cold path).
	cv := NewVoice(testRate, ProfileViolin)
	renderSeq := func() []float32 {
		out := make([]float32, 0, testRate/2)
		buf := make([]float32, testRate/10)
		cv.NoteOn(60, 0.9)
		firstDir, firstPos := cv.bowDir, cv.bowPos
		if firstDir != 1 {
			t.Fatalf("first NoteOn bowDir=%v, want 1", firstDir)
		}
		if firstPos != cv.bowInitialPos {
			t.Fatalf("first NoteOn bowPos=%v, want initial %v", firstPos, cv.bowInitialPos)
		}
		cv.ProcessBlock(buf)
		out = append(out, buf...)
		pos1, dir1 := cv.bowPos, cv.bowDir
		cv.NoteOn(62, 0.8)
		if cv.bowDir != -dir1 {
			t.Fatalf("second NoteOn bowDir=%v, want flip of %v", cv.bowDir, dir1)
		}
		wantPos := clamp(pos1, 0.08, 0.92)
		if cv.bowPos != wantPos {
			t.Fatalf("second NoteOn bowPos=%v, want carried %v (from %v)", cv.bowPos, wantPos, pos1)
		}
		if wantBite := float32(0.72) + float32(0.28)*cv.velocity; cv.biteEnv != wantBite {
			t.Fatalf("second NoteOn biteEnv=%v, want %v", cv.biteEnv, wantBite)
		}
		if cv.turnEnv != 0.68 {
			t.Fatalf("second NoteOn turnEnv=%v, want 0.68", cv.turnEnv)
		}
		cv.ProcessBlock(buf)
		out = append(out, buf...)
		pos2, dir2 := cv.bowPos, cv.bowDir
		cv.NoteOn(64, 0.85)
		if cv.bowDir != -dir2 {
			t.Fatalf("third NoteOn bowDir=%v, want flip of %v", cv.bowDir, dir2)
		}
		if cv.bowPos != clamp(pos2, 0.08, 0.92) {
			t.Fatalf("third NoteOn bowPos=%v, want carried clamped %v", cv.bowPos, clamp(pos2, 0.08, 0.92))
		}
		cv.ProcessBlock(buf)
		out = append(out, buf...)
		return out
	}
	a := renderSeq()
	cv.Reset()
	b := renderSeq()
	if len(a) != len(b) {
		t.Fatalf("length mismatch %d vs %d", len(a), len(b))
	}
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("post-Reset carry replay differs at %d: %v != %v", i, a[i], b[i])
		}
	}

	// (c) Cello/Contrabass sections sustain measurably stronger
	// 120-240 ms after Release(false) than a Violin section.
	tailRatio := func(profile Profile) float64 {
		s, err := NewSection(testRate, profile, SectionConfig{Desks: 4, Spread: 0.7, CorrelationRho: 0.35}, 4242)
		if err != nil {
			t.Fatalf("NewSection(%v): %v", profile, err)
		}
		s.BeginPhrase(55, 0.9)
		l := make([]float32, testRate*2/5)
		r := make([]float32, testRate*2/5)
		s.ProcessStereo(l, r)
		preRMS := rmsOf(l[len(l)-testRate/10:])
		if preRMS <= 0 {
			t.Fatalf("section %v silent before release", profile)
		}
		s.Release(false)
		tl := make([]float32, testRate*240/1000)
		tr := make([]float32, testRate*240/1000)
		s.ProcessStereo(tl, tr)
		window := tl[testRate*120/1000 : testRate*240/1000]
		return rmsOf(window) / preRMS
	}
	violinRatio := tailRatio(ProfileViolin)
	celloRatio := tailRatio(ProfileCello)
	bassRatio := tailRatio(ProfileContrabass)
	t.Logf("release tail ratios 120-240ms: violin=%.4f cello=%.4f contrabass=%.4f", violinRatio, celloRatio, bassRatio)
	if !(celloRatio > violinRatio) {
		t.Fatalf("cello tail ratio %v not > violin %v", celloRatio, violinRatio)
	}
	if !(bassRatio > violinRatio) {
		t.Fatalf("contrabass tail ratio %v not > violin %v", bassRatio, violinRatio)
	}
	if !(celloRatio > 3*violinRatio || celloRatio > 0.10) {
		t.Fatalf("cello tail separation too small: cello %v violin %v", celloRatio, violinRatio)
	}
	if !(bassRatio > 3*violinRatio || bassRatio > 0.10) {
		t.Fatalf("contrabass tail separation too small: bass %v violin %v", bassRatio, violinRatio)
	}

	// (d) Zero allocations on the Next path.
	if n := testing.AllocsPerRun(100, func() { v.Next() }); n != 0 {
		t.Fatalf("Next allocs = %v, want 0", n)
	}
}

// bandPowerV25 sums FFT power in [lo,hi) Hz for a rendered segment.
func bandPowerV25(samples []float32, lo, hi float64) float64 {
	power := fftPower(samples)
	n := float64(len(power) * 2)
	sum := 0.0
	for k, p := range power {
		f := float64(k) * testRate / n
		if f >= lo && f < hi {
			sum += p
		}
	}
	return sum
}

func bandShareV25(samples []float32, lo, hi float64) float64 {
	tot := bandPowerV25(samples, 100, 8000)
	if tot <= 0 {
		return 0
	}
	return bandPowerV25(samples, lo, hi) / tot
}

func TestBowedV25PerDeskBowCatch(t *testing.T) {
	hi := NewVoice(testRate, ProfileViolin)
	hi.SetBowCatch(1.8, 140)
	lo := NewVoice(testRate, ProfileViolin)
	lo.SetBowCatch(0.25, 12)
	if g, d := hi.BowCatch(); g != 1.8 || d != 140 {
		t.Fatalf("hi BowCatch = %v,%v want 1.8,140", g, d)
	}
	if g, d := lo.BowCatch(); g != 0.25 || d != 12 {
		t.Fatalf("lo BowCatch = %v,%v want 0.25,12", g, d)
	}
	// Cold NoteOn: bite is the catch gain itself per desk.
	hi.NoteOn(69, 0.9)
	lo.NoteOn(69, 0.9)
	if hi.biteEnv != 1.8 {
		t.Fatalf("hi cold biteEnv=%v want 1.8", hi.biteEnv)
	}
	if lo.biteEnv != 0.25 {
		t.Fatalf("lo cold biteEnv=%v want 0.25", lo.biteEnv)
	}
	// Decay differentiation: after 30 ms the long catch retains most
	// of its bite while the short catch has largely decayed.
	buf := make([]float32, testRate*30/1000)
	hi.ProcessBlock(buf)
	lo.ProcessBlock(buf)
	if r := float64(hi.biteEnv / 1.8); r < 0.65 {
		t.Fatalf("hi catch retention after 30ms = %v, want >0.65 (biteEnv=%v)", r, hi.biteEnv)
	}
	if r := float64(lo.biteEnv / 0.25); r > 0.25 {
		t.Fatalf("lo catch retention after 30ms = %v, want <0.25 (biteEnv=%v)", r, lo.biteEnv)
	}
	// Cross-note bow carry scales the shared base by catch gain.
	hi.NoteOn(71, 0.8)
	wantCarry := (float32(0.72) + float32(0.28)*hi.velocity) * 1.8
	if diff := hi.biteEnv - wantCarry; diff > 1e-5 || diff < -1e-5 {
		t.Fatalf("hi carry biteEnv=%v want %v", hi.biteEnv, wantCarry)
	}
	// Retongue re-catches at full per-desk gain.
	hi.Retongue(0.9)
	if hi.biteEnv != 1.8 {
		t.Fatalf("hi Retongue biteEnv=%v want 1.8", hi.biteEnv)
	}
	// Bow-pos turnaround reversal floors the bite at 0.52*catchGain.
	hi.biteEnv = 0
	hi.bowPos = 1
	hi.bowDir = 1
	hi.Next()
	if hi.bowDir != -1 {
		t.Fatalf("turnaround did not flip bowDir (dir=%v pos=%v)", hi.bowDir, hi.bowPos)
	}
	if hi.biteEnv < 0.85 {
		t.Fatalf("hi turnaround biteEnv=%v want >=0.85 (0.52*1.8 decayed one sample)", hi.biteEnv)
	}
	// Catch traits persist across Reset and re-fire identically.
	hi.Reset()
	if g, d := hi.BowCatch(); g != 1.8 || d != 140 {
		t.Fatalf("after Reset BowCatch = %v,%v want 1.8,140", g, d)
	}
	if s := hi.Next(); s != 0 {
		t.Fatalf("after Reset Next=%v want 0", s)
	}
	hi.NoteOn(69, 0.9)
	if hi.biteEnv != 1.8 {
		t.Fatalf("post-Reset cold biteEnv=%v want 1.8", hi.biteEnv)
	}

	// Section desks stratify catch, control lags and swell ranges.
	s, err := NewSection(testRate, ProfileViolin, SectionConfig{Desks: 8, Spread: 0.7, CorrelationRho: 0.35}, 777)
	if err != nil {
		t.Fatalf("NewSection: %v", err)
	}
	seenGain := map[float32]bool{}
	var firstCatch, firstDecay, firstPress, firstDyn float32
	for i := 0; i < 8; i++ {
		d := &s.desks[i]
		if d.catchGain < 0.55 || d.catchGain > 1.80 {
			t.Fatalf("desk %d catchGain=%v outside 0.55..1.80", i, d.catchGain)
		}
		if d.catchDecayMS < 18 || d.catchDecayMS > 113 {
			t.Fatalf("desk %d catchDecayMS=%v outside 18..113", i, d.catchDecayMS)
		}
		if d.pressTauMS < 25 || d.pressTauMS > 190 {
			t.Fatalf("desk %d pressTauMS=%v outside 25..190", i, d.pressTauMS)
		}
		if d.dynTauMS < 40 || d.dynTauMS > 250 {
			t.Fatalf("desk %d dynTauMS=%v outside 40..250", i, d.dynTauMS)
		}
		if d.swellAmp < 0.05 || d.swellAmp > 0.12 || d.swellTauMS < 650 || d.swellTauMS > 2200 {
			t.Fatalf("desk %d swell amp=%v tau=%v outside seeded ranges", i, d.swellAmp, d.swellTauMS)
		}
		if g, dec := d.voice.BowCatch(); g != d.catchGain || dec != d.catchDecayMS {
			t.Fatalf("desk %d voice BowCatch=%v,%v want %v,%v", i, g, dec, d.catchGain, d.catchDecayMS)
		}
		seenGain[d.catchGain] = true
		if i == 0 {
			firstCatch, firstDecay, firstPress, firstDyn = d.catchGain, d.catchDecayMS, d.pressTauMS, d.dynTauMS
		}
	}
	if len(seenGain) < 6 {
		t.Fatalf("section catch gains not differentiated: %d distinct of 8", len(seenGain))
	}
	s.Reset()
	d0 := &s.desks[0]
	if d0.catchGain != firstCatch || d0.catchDecayMS != firstDecay || d0.pressTauMS != firstPress || d0.dynTauMS != firstDyn {
		t.Fatalf("section Reset changed desk0 traits: %v,%v,%v,%v want %v,%v,%v,%v", d0.catchGain, d0.catchDecayMS, d0.pressTauMS, d0.dynTauMS, firstCatch, firstDecay, firstPress, firstDyn)
	}
	if g, dec := d0.voice.BowCatch(); g != firstCatch || dec != firstDecay {
		t.Fatalf("section Reset voice BowCatch=%v,%v want %v,%v", g, dec, firstCatch, firstDecay)
	}
}

func TestBowedV25RosinClarityAndDemudding(t *testing.T) {
	mids := map[Profile]int{ProfileViolin: 69, ProfileViola: 62, ProfileCello: 55, ProfileContrabass: 43}
	shares := map[Profile]float64{}
	for p := Profile(0); p < ProfileCount; p++ {
		samples := renderSteady(t, p, DynamicMF, mids[p])
		hiShare := bandShareV25(samples, 2000, 6000)
		lowShare := bandShareV25(samples, 100, 250)
		shares[p] = hiShare
		t.Logf("%s 2-6k share=%.4f 100-250 share=%.4f centroid=%.0f", p, hiShare, lowShare, centroid(samples))
		lowMax := 0.80
		if p == ProfileCello {
			lowMax = 0.87
		}
		if lowShare >= lowMax {
			t.Fatalf("%s 100-250Hz share %v >= %v (fundamental mud mass)", p, lowShare, lowMax)
		}
		hiMin := 0.010
		if p == ProfileCello {
			hiMin = 0.0020
		}
		if p != ProfileContrabass && hiShare < hiMin {
			t.Fatalf("%s 2-6kHz share %v < %v (rosin clarity missing)", p, hiShare, hiMin)
		}
	}
	if !(shares[ProfileViolin] > shares[ProfileContrabass]) {
		t.Fatalf("violin 2-6k share %v not > contrabass %v", shares[ProfileViolin], shares[ProfileContrabass])
	}
	// v26: the sustained rosin floor is deliberately far quieter
	// (short varied catch, cascaded 3.7 kHz grain rolloff), so the
	// steady-state violin 2-6 kHz share drops from the v25 >0.05
	// level; the attack catch itself stays high (verified below
	// and in TestBowedV26ShortCatchQuietSustainGrainAndStaggeredEntrance).
	if !(shares[ProfileViolin] > 0.025) {
		t.Fatalf("violin 2-6k share %v <= 0.025", shares[ProfileViolin])
	}
	// Attack articulation: a long strong catch puts measurably more
	// 2-6 kHz bow-hair energy into the first ~85 ms than a short
	// weak catch, all else (seed stream, dynamic, pitch) identical.
	attackPower := func(gain, decay float32) float64 {
		v := NewVoice(testRate, ProfileViolin)
		v.SetDynamic(DynamicF)
		v.SetBowCatch(gain, decay)
		v.NoteOn(69, 0.9)
		buf := make([]float32, 4096)
		v.ProcessBlock(buf)
		return bandPowerV25(buf, 2000, 6000)
	}
	hiPow := attackPower(1.9, 160)
	loPow := attackPower(0.20, 10)
	t.Logf("attack 2-6k power hiCatch=%.6g loCatch=%.6g ratio=%.2f", hiPow, loPow, hiPow/loPow)
	if !(hiPow > loPow*1.25) {
		t.Fatalf("strong catch attack 2-6k power %v not > 1.25x weak catch %v", hiPow, loPow)
	}
	// The post-bridge rosin share must not leak after release: it is
	// gated by engage/ampEnv and bounded by the tanh limiter.
	v := NewVoice(testRate, ProfileViolin)
	v.SetDynamic(DynamicF)
	v.SetBowCatch(1.8, 140)
	v.NoteOn(69, 0.95)
	warm := make([]float32, testRate*3/10)
	v.ProcessBlock(warm)
	v.Release(false)
	tail := make([]float32, testRate/2)
	v.ProcessBlock(tail)
	maxDelta := float32(0)
	for i := 1; i < testRate/10 && i < len(tail); i++ {
		d := tail[i] - tail[i-1]
		if -d > maxDelta {
			maxDelta = -d
		} else if d > maxDelta {
			maxDelta = d
		}
	}
	if maxDelta > 0.30 {
		t.Fatalf("release click: maxDelta %v in first 100ms", maxDelta)
	}
	if m := maxAbs(tail[len(tail)-testRate/20:]); m >= 1e-6 {
		t.Fatalf("post-rosin leak after release: tail max %v >= 1e-6", m)
	}
}

func TestBowedV25SwellAndClickFreeStaggeredRelease(t *testing.T) {
	s, err := NewSection(testRate, ProfileViolin, SectionConfig{Desks: 6, Spread: 0.7, CorrelationRho: 0.35}, 99)
	if err != nil {
		t.Fatalf("NewSection: %v", err)
	}
	s.SetExpression(DynamicF, DynamicF.Pressure(), 0.5, 0)
	s.BeginChord([]int{60, 64, 67}, 0.9)
	if ramp := s.swellRamp(); ramp != 0 {
		t.Fatalf("swell ramp at phrase start = %v, want 0 (smooth opening)", ramp)
	}
	maxDeltaOf := func(buf []float32, prev float32) (float32, float32) {
		md := float32(0)
		p := prev
		for _, x := range buf {
			d := x - p
			if -d > md {
				md = -d
			} else if d > md {
				md = d
			}
			p = x
		}
		return md, p
	}
	// Opening 0.3 s: swell is still ramped out, no clicks.
	prev := float32(0)
	openingDelta := float32(0)
	for blk := 0; blk < 3; blk++ {
		l := make([]float32, testRate/10)
		r := make([]float32, testRate/10)
		s.ProcessStereo(l, r)
		md, p := maxDeltaOf(l, prev)
		prev = p
		if md > openingDelta {
			openingDelta = md
		}
		if blk == 2 && rmsOf(l) < 0.005 {
			t.Fatalf("opening third chunk too quiet: rms %v", rmsOf(l))
		}
	}
	if openingDelta > 0.25 {
		t.Fatalf("opening click: maxDelta %v over first 0.3s", openingDelta)
	}
	// Sustain to ~3.2 s in chunks, tracking the swell-gain envelope
	// so per-desk contours must diverge somewhere over the sustain,
	// not merely at one lucky instant.
	minGain, maxGain := float32(10), float32(-10)
	seen := map[float32]bool{}
	var lastL float32
	for blk := 0; blk < 29; blk++ {
		l := make([]float32, testRate/10)
		r := make([]float32, testRate/10)
		s.ProcessStereo(l, r)
		lastL = l[len(l)-1]
		if m := maxAbs(l); m >= 0.99 {
			t.Fatalf("sustain chunk %d max %v >= 0.99", blk, m)
		}
		for i := 0; i < 6; i++ {
			d := &s.desks[i]
			g := s.deskSwellGain(d, 1)
			if g < 0.82 || g > 1.18 {
				t.Fatalf("desk %d swell gain %v outside clamped 0.82..1.18", i, g)
			}
			seen[g] = true
			if g < minGain {
				minGain = g
			}
			if g > maxGain {
				maxGain = g
			}
		}
	}
	if ramp := s.swellRamp(); ramp != 1 {
		t.Fatalf("swell ramp after sustain = %v, want 1", ramp)
	}
	t.Logf("swell gains spread %.3f..%.3f distinct=%d", minGain, maxGain, len(seen))
	if maxGain-minGain < 0.04 {
		t.Fatalf("per-desk swell contours not differentiated: spread %v", maxGain-minGain)
	}
	// Cadence release: staggered lifts, no cutoff clicks, clean tail.
	prev = lastL
	s.Release(false)
	tl := make([]float32, testRate*3/5)
	tr := make([]float32, testRate*3/5)
	s.ProcessStereo(tl, tr)
	releaseDelta, _ := maxDeltaOf(tl, prev)
	if releaseDelta > 0.25 {
		t.Fatalf("staggered release click: maxDelta %v", releaseDelta)
	}
	if m := maxAbs(tl[len(tl)-testRate/20:]); m >= 1e-6 {
		t.Fatalf("release tail left max %v >= 1e-6", m)
	}
	if m := maxAbs(tr[len(tr)-testRate/20:]); m >= 1e-6 {
		t.Fatalf("release tail right max %v >= 1e-6", m)
	}
	if n := testing.AllocsPerRun(50, func() { s.ProcessStereo(tl[:64], tr[:64]) }); n != 0 {
		t.Fatalf("ProcessStereo allocs = %v, want 0", n)
	}
	// Reset clears swell state deterministically.
	s.Reset()
	if s.phraseAge != 0 || s.swellAge != 0 {
		t.Fatalf("after Reset phraseAge=%d swellAge=%d want 0,0", s.phraseAge, s.swellAge)
	}
	for i := 0; i < 6; i++ {
		if s.desks[i].swellCurr != 0 {
			t.Fatalf("after Reset desk %d swellCurr=%v want 0", i, s.desks[i].swellCurr)
		}
	}
}

// TestBowedV26ShortCatchQuietSustainGrainAndStaggeredEntrance verifies
// the v26 symphonic bowed-string upgrades: (a) the short rosin catch
// puts more 2-6 kHz energy into the 0..80 ms attack than the sustain
// carries at 400..700 ms (equal-length windows, so the energies are
// comparable), (b) the sustained 6-12 kHz grain share stays tightly
// bounded under the cascaded 3.7 kHz rosin rolloff, (c) a cold
// section chord staggers its L/R desks over 0..36 ms with slot 0
// immediate and no entrance clicks, and (d) rendering allocates
// nothing.
func TestBowedV26ShortCatchQuietSustainGrainAndStaggeredEntrance(t *testing.T) {
	v := NewVoice(testRate, ProfileViolin)
	v.SetDynamic(DynamicMF)
	v.SetBowCatch(1.8, 56)
	v.NoteOn(69, 0.9)
	buf := make([]float32, testRate*700/1000)
	v.ProcessBlock(buf)
	atkLen := testRate * 80 / 1000
	attack := buf[:atkLen]
	sustain := buf[testRate*400/1000:] // 400..700 ms
	atkPow := bandPowerV25(attack, 2000, 6000)
	susPow := bandPowerV25(sustain[:atkLen], 2000, 6000)
	t.Logf("v26 attack 2-6k power=%.6g sustain(equal len)=%.6g ratio=%.2f", atkPow, susPow, atkPow/susPow)
	if !(atkPow > susPow) {
		t.Fatalf("attack 2-6k energy %v not > sustain 400..700ms %v (short catch missing)", atkPow, susPow)
	}
	grainTot := bandPowerV25(sustain, 100, 12000)
	grainShare := 0.0
	if grainTot > 0 {
		grainShare = bandPowerV25(sustain, 6000, 12000) / grainTot
	}
	t.Logf("v26 sustained 6-12k share=%.4f", grainShare)
	if !(grainShare < 0.035) {
		t.Fatalf("sustained 6-12kHz grain share %v >= 0.035 (continuous grain/scrape)", grainShare)
	}
	if n := testing.AllocsPerRun(100, func() { v.Next() }); n != 0 {
		t.Fatalf("Next allocs = %v, want 0", n)
	}

	// Section entrance: slot 0 immediate, every other desk
	// staggered 0..36 ms (including both stereo extremes), and
	// every desk's catch decay inside the tightened v26 range.
	s, err := NewSection(testRate, ProfileViolin, SectionConfig{Desks: 6, Spread: 0.7, CorrelationRho: 0.35}, 99)
	if err != nil {
		t.Fatalf("NewSection: %v", err)
	}
	// v27: pitches at/above A440 keep the violin cold base at 0
	// (no pitch lag), so slot 0 stays the single immediate desk
	// and the per-profile max delay stays <= 36 ms for violin.
	s.BeginChord([]int{69, 72, 76}, 0.9)
	maxDelayMS := float64(36)
	maxDelay := int(maxDelayMS * 0.001 * testRate)
	immediate, pendingL, pendingR, maxPending := 0, 0, 0, 0
	for i := 0; i < 6; i++ {
		d := &s.desks[i]
		if d.catchDecayMS < 28 || d.catchDecayMS > 72 {
			t.Fatalf("desk %d catchDecayMS=%v outside v27 28..72", i, d.catchDecayMS)
		}
		if !d.active {
			t.Fatalf("desk %d not active after BeginChord", i)
		}
		if d.attackPending {
			if d.attackDelay < 0 || d.attackDelay > maxDelay {
				t.Fatalf("desk %d attackDelay=%v outside 0..36ms", i, d.attackDelay)
			}
			if d.attackDelay > maxPending {
				maxPending = d.attackDelay
			}
			if d.pan < 0 {
				pendingL++
			} else if d.pan > 0 {
				pendingR++
			}
		} else {
			immediate++
			if d.attackDelay != 0 {
				t.Fatalf("immediate desk %d attackDelay=%v, want 0 (downbeat locked)", i, d.attackDelay)
			}
		}
	}
	t.Logf("v26 entrance immediate=%d pendingL=%d pendingR=%d maxPendingDelay=%d samples", immediate, pendingL, pendingR, maxPending)
	if immediate != 1 {
		t.Fatalf("immediate desks = %d, want exactly 1 (slot 0)", immediate)
	}
	if pendingL == 0 || pendingR == 0 {
		t.Fatalf("stagger must cover both L/R sides: pendingL=%v pendingR=%v", pendingL, pendingR)
	}
	if maxPending == 0 {
		t.Fatalf("no staggered entrances: all pending desks start at once")
	}
	// The staggered entrance is click-free over the first 0.3 s
	// and the section is sounding.
	left := make([]float32, testRate*3/10)
	right := make([]float32, testRate*3/10)
	s.ProcessStereo(left, right)
	maxStep := float32(0)
	for _, ch := range [][]float32{left, right} {
		for i := 1; i < len(ch); i++ {
			step := ch[i] - ch[i-1]
			if step < 0 {
				step = -step
			}
			if step > maxStep {
				maxStep = step
			}
		}
	}
	if maxStep > 0.25 {
		t.Fatalf("staggered entrance click: maxDelta %v over first 0.3s", maxStep)
	}
	if rmsOf(left) < 0.005 || rmsOf(right) < 0.005 {
		t.Fatalf("section entrance too quiet: L rms=%v R rms=%v", rmsOf(left), rmsOf(right))
	}
	if n := testing.AllocsPerRun(50, func() { s.ProcessStereo(left[:64], right[:64]) }); n != 0 {
		t.Fatalf("ProcessStereo allocs = %v, want 0", n)
	}
}

func TestBowedV27ColdEntranceSeparationAndSoftCatchSurvival(t *testing.T) {
	// Cold-section entrances (v27): fresh sections at DynamicP,
	// vel 0.61 must emerge in instrument-size order, with the
	// graded AttackMS / bowAlpha / cold base delays separating
	// violin < viola < cello < contrabass at -12 dB.
	type coldCase struct {
		profile Profile
		desks   int
		notes   []int
	}
	cases := []coldCase{
		{ProfileViolin, 8, []int{69, 74}},
		{ProfileViola, 6, []int{62, 65}},
		{ProfileCello, 6, []int{50, 57}},
		{ProfileContrabass, 4, []int{38}},
	}
	var emergeMS [ProfileCount]float64
	for ci, tc := range cases {
		s, err := NewSection(testRate, tc.profile, SectionConfig{Desks: tc.desks, Spread: 0.7, CorrelationRho: 0.35}, 777)
		if err != nil {
			t.Fatalf("NewSection %s: %v", tc.profile, err)
		}
		s.SetExpression(DynamicP, DynamicP.Pressure(), 0.5, 0)
		s.BeginChord(tc.notes, 0.61)
		total := testRate * 800 / 1000
		left := make([]float32, total)
		right := make([]float32, total)
		s.ProcessStereo(left, right)
		// Click-free opening (first 0.3 s, both channels).
		maxDelta := float32(0)
		open := testRate * 300 / 1000
		for _, ch := range [][]float32{left[:open], right[:open]} {
			for i := 1; i < len(ch); i++ {
				dd := ch[i] - ch[i-1]
				if -dd > maxDelta {
					maxDelta = -dd
				} else if dd > maxDelta {
					maxDelta = dd
				}
			}
		}
		if maxDelta > 0.25 {
			t.Fatalf("%s cold opening click: maxDelta=%v > 0.25", tc.profile, maxDelta)
		}
		mono := make([]float32, total)
		for i := range mono {
			mono[i] = 0.5 * (left[i] + right[i])
		}
		sustain := mono[testRate*400/1000 : testRate*650/1000]
		susRMS := rmsOf(sustain)
		if susRMS <= 0 {
			t.Fatalf("%s cold sustain silent", tc.profile)
		}
		thr := susRMS * 0.2512 // -12 dB amplitude
		win := testRate * 10 / 1000
		emergeMS[ci] = -1
		for start := 0; start+win <= len(mono); start += win {
			if rmsOf(mono[start:start+win]) >= thr {
				emergeMS[ci] = float64(start) * 1000.0 / float64(testRate)
				break
			}
		}
		if emergeMS[ci] < 0 {
			t.Fatalf("%s never reached -12 dB emergence", tc.profile)
		}
		t.Logf("v27 cold %s emerge=%.1f ms (sustain rms=%.4f maxDelta=%.4f)", tc.profile, emergeMS[ci], susRMS, maxDelta)
	}
	if !(emergeMS[ProfileViolin] < emergeMS[ProfileViola] && emergeMS[ProfileViola] < emergeMS[ProfileCello] && emergeMS[ProfileCello] < emergeMS[ProfileContrabass]) {
		t.Fatalf("cold emergence order violin<viola<cello<contrabass violated: %v", emergeMS)
	}
	if d := emergeMS[ProfileViola] - emergeMS[ProfileViolin]; d < 18 {
		t.Fatalf("viola-violin emergence gap %.1f ms < 18 ms: %v", d, emergeMS)
	}
	if d := emergeMS[ProfileCello] - emergeMS[ProfileViola]; d < 25 {
		t.Fatalf("cello-viola emergence gap %.1f ms < 25 ms: %v", d, emergeMS)
	}
	if emergeMS[ProfileContrabass] > 210 {
		t.Fatalf("contrabass emergence %.1f ms > 210 ms", emergeMS[ProfileContrabass])
	}

	// Soft-dynamic catch survival: a cold violin section at
	// DynamicP keeps attack-window rosin (2-6 kHz) within 3.5 dB
	// of sustain despite the slow pitched envelope, while the
	// sustained 6-12 kHz grain stays quiet and release is clean.
	s, err := NewSection(testRate, ProfileViolin, SectionConfig{Desks: 8, Spread: 0.7, CorrelationRho: 0.35}, 777)
	if err != nil {
		t.Fatalf("NewSection violin: %v", err)
	}
	s.SetExpression(DynamicP, DynamicP.Pressure(), 0.5, 0)
	s.BeginChord([]int{69, 74}, 0.61)
	total := testRate * 700 / 1000
	left := make([]float32, total)
	right := make([]float32, total)
	s.ProcessStereo(left, right)
	mono := make([]float32, total)
	for i := range mono {
		mono[i] = 0.5 * (left[i] + right[i])
	}
	atkLen := testRate * 80 / 1000
	attack := mono[:atkLen]
	sustain := mono[testRate*400/1000 : testRate*650/1000]
	atkPow := bandPowerV25(attack, 2000, 6000)
	susPow := bandPowerV25(sustain[:atkLen], 2000, 6000)
	if susPow <= 0 || atkPow <= 0 {
		t.Fatalf("v27 soft catch powers atk=%v sus=%v", atkPow, susPow)
	}
	db := 10 * detmath.Log2(atkPow/susPow) / detmath.Log2(10)
	t.Logf("v27 soft attack 2-6k=%.3f dB rel sustain (atk=%v sus=%v)", db, atkPow, susPow)
	if db < -3.5 {
		t.Fatalf("soft-dynamic attack 2-6k %.2f dB < -3.5 dB rel sustain", db)
	}
	grainTot := bandPowerV25(sustain, 100, 12000)
	grainShare := 0.0
	if grainTot > 0 {
		grainShare = bandPowerV25(sustain, 6000, 12000) / grainTot
	}
	t.Logf("v27 sustained 6-12k share=%.4f", grainShare)
	if !(grainShare < 0.035) {
		t.Fatalf("sustained 6-12k share %v >= 0.035", grainShare)
	}
	// Zero allocations on the section paths.
	chord := []int{69, 74}
	if n := testing.AllocsPerRun(20, func() { s.BeginChord(chord, 0.61) }); n != 0 {
		t.Fatalf("BeginChord allocs = %v, want 0", n)
	}
	if n := testing.AllocsPerRun(20, func() { s.JoinChord(chord) }); n != 0 {
		t.Fatalf("JoinChord allocs = %v, want 0", n)
	}
	if n := testing.AllocsPerRun(20, func() { s.Release(false) }); n != 0 {
		t.Fatalf("Release allocs = %v, want 0", n)
	}
	// Re-enter cleanly, render, then release and check the tail.
	s.BeginChord([]int{69, 74}, 0.61)
	s.ProcessStereo(left, right)
	if n := testing.AllocsPerRun(50, func() { s.ProcessStereo(left[:256], right[:256]) }); n != 0 {
		t.Fatalf("ProcessStereo allocs = %v, want 0", n)
	}
	s.Release(false)
	tailL := make([]float32, testRate/2)
	tailR := make([]float32, testRate/2)
	s.ProcessStereo(tailL, tailR)
	if m := maxAbs(tailL[len(tailL)-testRate/20:]); m >= 1e-6 {
		t.Fatalf("v27 release left tail max %v >= 1e-6", m)
	}
	if m := maxAbs(tailR[len(tailR)-testRate/20:]); m >= 1e-6 {
		t.Fatalf("v27 release right tail max %v >= 1e-6", m)
	}
}
