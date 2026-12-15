//go:build !tinygo || band

package brass

import "testing"

const sectionTestRate = 48000

func newTestSection(t *testing.T, cfg SectionConfig, seed uint64) *Section {
	t.Helper()
	s, err := NewSection(sectionTestRate, ProfileTrumpet, cfg, seed)
	if err != nil {
		t.Fatalf("NewSection: %v", err)
	}
	return s
}

func sectionTestSqrt(x float64) float64 {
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

func sectionTestAbs(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

// sectionTestPearson is the Pearson correlation of two equal-length series.
func sectionTestPearson(a, b []float64) float64 {
	n := len(a)
	if n == 0 || len(b) != n {
		return 0
	}
	var ma, mb float64
	for i := 0; i < n; i++ {
		ma += a[i]
		mb += b[i]
	}
	ma /= float64(n)
	mb /= float64(n)
	var cov, va, vb float64
	for i := 0; i < n; i++ {
		da := a[i] - ma
		db := b[i] - mb
		cov += da * db
		va += da * da
		vb += db * db
	}
	if va <= 0 || vb <= 0 {
		return 0
	}
	return cov / (sectionTestSqrt(va) * sectionTestSqrt(vb))
}

func TestSectionConfigDefaultsAndValidation(t *testing.T) {
	s := newTestSection(t, SectionConfig{}, 1)
	if s.cfg.Desks != 4 || s.cfg.Spread != 0.7 || s.cfg.CorrelationRho != 0.35 {
		t.Fatalf("zero config = %+v, want desks=4 spread=0.7 rho=0.35", s.cfg)
	}
	s2 := newTestSection(t, SectionConfig{Desks: 99, Spread: 2, CorrelationRho: -1}, 1)
	if s2.cfg.Desks != MaxSectionDesks || s2.cfg.Spread != 1 || s2.cfg.CorrelationRho != 0.35 {
		// CorrelationRho -1 clamps to 0 only after the zero-default check;
		// -1 is non-zero, so it must clamp to 0.
		if !(s2.cfg.Desks == MaxSectionDesks && s2.cfg.Spread == 1 && s2.cfg.CorrelationRho == 0) {
			t.Fatalf("clamped config = %+v, want desks=%d spread=1 rho=0", s2.cfg, MaxSectionDesks)
		}
	}
	if _, err := NewSection(0, ProfileTrumpet, SectionConfig{}, 1); err == nil {
		t.Fatal("NewSection(0, ...) succeeded, want error")
	}
	if _, err := NewSection(sectionTestRate, TotalProfileCount, SectionConfig{}, 1); err == nil {
		t.Fatal("NewSection with TotalProfileCount succeeded, want error")
	}
}

func TestSectionZeroAllocations(t *testing.T) {
	s := newTestSection(t, SectionConfig{Desks: 4, Spread: 0.7, CorrelationRho: 0.35}, 42)
	notes := []int{60, 64, 67}
	left := make([]float32, 128)
	right := make([]float32, 128)

	// Warm every path once before measuring.
	s.BeginChord(notes, 0.8)
	s.JoinChord(notes)
	s.SetExpression(DynamicMF, 0.5, 0.6, 0)
	s.ProcessStereo(left, right)

	cases := []struct {
		name string
		fn   func()
	}{
		{"BeginChord", func() { s.BeginChord(notes, 0.8) }},
		{"JoinChord", func() { s.JoinChord(notes) }},
		{"SetExpression", func() { s.SetExpression(DynamicF, 0.75, 0.7, 25) }},
		{"ProcessStereo", func() { s.ProcessStereo(left, right) }},
	}
	for _, tc := range cases {
		if n := testing.AllocsPerRun(100, tc.fn); n != 0 {
			t.Errorf("%s: %v allocations per run, want 0", tc.name, n)
		}
	}
}

func TestSectionDivisiVoiceRetention(t *testing.T) {
	s := newTestSection(t, SectionConfig{Desks: 4, Spread: 0.7, CorrelationRho: 0.35}, 7)
	s.BeginChord([]int{60, 64, 67}, 0.8)
	if got := s.ActiveDesks(); got != 4 {
		t.Fatalf("ActiveDesks = %d, want 4", got)
	}
	seen := map[int]int{}
	for i := 0; i < s.cfg.Desks; i++ {
		if s.desks[i].active {
			seen[s.desks[i].midiNote]++
		}
	}
	for _, pitch := range []int{60, 64, 67} {
		if seen[pitch] < 1 {
			t.Fatalf("pitch %d dropped from 3-note chord over 4 desks; desks=%v", pitch, seen)
		}
	}

	// 8 desks, 3 pitches: counts must be 3/3/2 in some order, none dropped,
	// and the bigger groups must not dwarf the smaller ones.
	s8 := newTestSection(t, SectionConfig{Desks: 8, Spread: 0.7, CorrelationRho: 0.35}, 7)
	s8.BeginChord([]int{55, 62, 69}, 0.8)
	seen8 := map[int]int{}
	for i := 0; i < s8.cfg.Desks; i++ {
		if s8.desks[i].active {
			seen8[s8.desks[i].midiNote]++
		}
	}
	if len(seen8) != 3 {
		t.Fatalf("8-desk 3-note chord kept %d pitches, want 3: %v", len(seen8), seen8)
	}
	for pitch, count := range seen8 {
		if count < 2 || count > 3 {
			t.Fatalf("pitch %d got %d desks, want 2 or 3: %v", pitch, count, seen8)
		}
	}

	// More distinct pitches than desks: the first Desks pitches survive.
	s3 := newTestSection(t, SectionConfig{Desks: 3, Spread: 0.7, CorrelationRho: 0.35}, 7)
	s3.BeginChord([]int{60, 64, 67, 71}, 0.8)
	if got := s3.ActiveDesks(); got != 3 {
		t.Fatalf("over-full chord ActiveDesks = %d, want 3", got)
	}
}

func TestSectionCommonTonePhaseContinuity(t *testing.T) {
	s := newTestSection(t, SectionConfig{Desks: 1, Spread: 0.001, CorrelationRho: 0.001}, 11)
	s.BeginChord([]int{60}, 0.85)
	s.SetExpression(DynamicMF, 0.5, 0.6, 0)
	left := make([]float32, 4096)
	right := make([]float32, 4096)
	s.ProcessStereo(left, right) // ~85 ms: attack settled, carrier running

	phaseBefore := s.desks[0].voice.phase
	s.JoinChord([]int{60})
	if phaseAfter := s.desks[0].voice.phase; phaseAfter != phaseBefore {
		t.Fatalf("JoinChord reset carrier phase: before %v after %v", phaseBefore, phaseAfter)
	}

	// The audio must not re-attack either: RMS over ~5 periods after the
	// join stays close to the RMS over the ~5 periods just before it.
	const win = 1024
	var preRMS, postRMS float64
	for i := len(left) - win; i < len(left); i++ {
		preRMS += float64(left[i]) * float64(left[i])
	}
	postL := make([]float32, win)
	postR := make([]float32, win)
	s.ProcessStereo(postL, postR)
	for i := range postL {
		postRMS += float64(postL[i]) * float64(postL[i])
	}
	preRMS = sectionTestSqrt(preRMS / win)
	postRMS = sectionTestSqrt(postRMS / win)
	if preRMS <= 0 {
		t.Fatalf("pre-join RMS = 0, expected a sounding desk")
	}
	if ratio := postRMS / preRMS; ratio < 0.6 || ratio > 1.5 {
		t.Fatalf("post-join/pre-join RMS ratio = %v (pre %v post %v), want envelope continuity", ratio, preRMS, postRMS)
	}

	// And the retained desk keeps its pitch when the chord changes around it.
	s3 := newTestSection(t, SectionConfig{Desks: 3, Spread: 0.7, CorrelationRho: 0.35}, 11)
	s3.BeginChord([]int{60, 64, 67}, 0.8)
	buf := make([]float32, 1024)
	s3.ProcessStereo(buf, buf)
	s3.JoinChord([]int{60, 65, 69})
	foundCommon := false
	for i := 0; i < s3.cfg.Desks; i++ {
		if s3.desks[i].active && s3.desks[i].midiNote == 60 {
			foundCommon = true
		}
	}
	if !foundCommon {
		t.Fatal("common tone 60 lost across JoinChord")
	}
}

func TestSectionDeterminism(t *testing.T) {
	run := func(seed uint64) ([]float32, []float32) {
		s := newTestSection(t, SectionConfig{Desks: 4, Spread: 0.8, CorrelationRho: 0.3}, seed)
		s.SetExpression(DynamicF, 0.75, 0.7, 10)
		s.BeginChord([]int{55, 60, 64, 67}, 0.8)
		left := make([]float32, sectionTestRate/2)
		right := make([]float32, sectionTestRate/2)
		half := len(left) / 2
		s.ProcessStereo(left[:half], right[:half])
		s.JoinChord([]int{57, 60, 64, 69})
		s.ProcessStereo(left[half:], right[half:])
		s.Retongue(0.9)
		tailL := make([]float32, 1024)
		tailR := make([]float32, 1024)
		s.ProcessStereo(tailL, tailR)
		left = append(left, tailL...)
		right = append(right, tailR...)
		return left, right
	}
	l1, r1 := run(1234)
	l2, r2 := run(1234)
	for i := range l1 {
		if l1[i] != l2[i] || r1[i] != r2[i] {
			t.Fatalf("identical seeds diverged at frame %d: (%v,%v) vs (%v,%v)", i, l1[i], r1[i], l2[i], r2[i])
		}
	}
	l3, r3 := run(999)
	same := true
	for i := range l1 {
		if l1[i] != l3[i] || r1[i] != r3[i] {
			same = false
			break
		}
	}
	if same {
		t.Fatal("different seeds produced identical audio")
	}

	// Reset replays bit-identically.
	s := newTestSection(t, SectionConfig{Desks: 2, Spread: 0.7, CorrelationRho: 0.35}, 77)
	render := func() []float32 {
		s.BeginChord([]int{60, 67}, 0.8)
		buf := make([]float32, 4096)
		s.ProcessStereo(buf, buf)
		return buf
	}
	first := render()
	s.Reset()
	second := render()
	for i := range first {
		if first[i] != second[i] {
			t.Fatalf("after Reset, frame %d diverged: %v vs %v", i, first[i], second[i])
		}
	}
}

func TestSectionPitchResidualCorrelation(t *testing.T) {
	const desks = 4
	s := newTestSection(t, SectionConfig{Desks: desks, Spread: 0.7, CorrelationRho: 0.35}, 2024)
	s.SetExpression(DynamicMF, 0.5, 0.6, 0)
	s.BeginPhrase(60, 0.8)
	if got := s.ActiveDesks(); got != desks {
		t.Fatalf("ActiveDesks = %d, want %d unison desks", got, desks)
	}

	const blockFrames = 512
	const blocks = sectionTestRate * 4 / blockFrames // 4-second hold
	series := make([][]float64, desks)
	for i := range series {
		series[i] = make([]float64, blocks)
	}
	left := make([]float32, blockFrames)
	right := make([]float32, blockFrames)
	residuals := make([]float32, desks)
	for b := 0; b < blocks; b++ {
		s.ProcessStereo(left, right)
		n := s.DeskPitchResiduals(residuals)
		if n != desks {
			t.Fatalf("block %d: DeskPitchResiduals wrote %d values, want %d", b, n, desks)
		}
		// Remove the shared (cross-desk mean) curve before correlating.
		var mean float64
		for d := 0; d < desks; d++ {
			mean += float64(residuals[d])
		}
		mean /= desks
		for d := 0; d < desks; d++ {
			series[d][b] = float64(residuals[d]) - mean
		}
		for i := range left {
			left[i], right[i] = 0, 0
		}
	}

	var correlations [6]float64
	k := 0
	for i := 0; i < desks; i++ {
		for j := i + 1; j < desks; j++ {
			correlations[k] = sectionTestAbs(sectionTestPearson(series[i], series[j]))
			k++
		}
	}
	// Median of the six absolute pairwise correlations (insertion sort).
	for i := 1; i < len(correlations); i++ {
		for j := i; j > 0 && correlations[j] < correlations[j-1]; j-- {
			correlations[j], correlations[j-1] = correlations[j-1], correlations[j]
		}
	}
	median := 0.5 * (correlations[2] + correlations[3])
	if median >= 0.40 {
		t.Fatalf("median absolute pairwise Pearson correlation = %v, want < 0.40 (sorted %v)", median, correlations)
	}
}

func TestSectionReleaseAndRetongue(t *testing.T) {
	s := newTestSection(t, SectionConfig{Desks: 2, Spread: 0.7, CorrelationRho: 0.35}, 5)
	s.BeginChord([]int{60, 64}, 0.8)
	buf := make([]float32, 2048)
	s.ProcessStereo(buf, buf)
	s.Retongue(0.9)
	if got := s.ActiveDesks(); got != 2 {
		t.Fatalf("after Retongue ActiveDesks = %d, want 2", got)
	}
	s.Release(false)
	if got := s.ActiveDesks(); got != 0 {
		t.Fatalf("after Release ActiveDesks = %d, want 0", got)
	}
	// After the release tail the section must go silent.
	tail := make([]float32, sectionTestRate/2)
	tailR := make([]float32, sectionTestRate/2)
	s.ProcessStereo(tail, tailR)
	var power float64
	for _, v := range tail[len(tail)-4096:] {
		power += float64(v) * float64(v)
	}
	if power > 1e-6 {
		t.Fatalf("release tail power in last 4096 frames = %v, want silence", power)
	}
}

func TestSectionReleaseStaggersPerDeskDelays(t *testing.T) {
	s := newTestSection(t, SectionConfig{Desks: 4, Spread: 0.7, CorrelationRho: 0.35}, 42)
	s.BeginChord([]int{60, 64, 67}, 0.8)
	buf := make([]float32, 4096)
	s.ProcessStereo(buf, buf) // raise per-desk gains so every desk is sounding

	s.Release(false)
	if got := s.ActiveDesks(); got != 0 {
		t.Fatalf("after Release ActiveDesks = %d, want 0 immediately", got)
	}
	// One desk releases at delay 0; the rest carry distinct seeded delays.
	pending := 0
	maxDelay := int(0.085*sectionTestRate) + 1
	var delays []int
	for i := 0; i < s.cfg.Desks; i++ {
		d := &s.desks[i]
		if d.releasePending {
			pending++
			if d.gain <= 0 {
				t.Fatalf("desk %d gain = %v while releasePending, want > 0 (tail must not be clipped)", i, d.gain)
			}
			delays = append(delays, d.releaseDelay)
			if d.releaseDelay < 1 || d.releaseDelay > maxDelay {
				t.Fatalf("desk %d releaseDelay = %d, want 1..%d", i, d.releaseDelay, maxDelay)
			}
		}
	}
	if pending != s.cfg.Desks-1 {
		t.Fatalf("pending releases = %d, want %d (one desk at delay 0)", pending, s.cfg.Desks-1)
	}
	staggered := false
	for i := 1; i < len(delays); i++ {
		if delays[i] != delays[0] {
			staggered = true
		}
	}
	if !staggered {
		t.Fatalf("release delays not staggered: %v", delays)
	}

	// Staggered release rendering stays allocation-free...
	left := make([]float32, 128)
	right := make([]float32, 128)
	s.ProcessStereo(left, right) // warm the release path
	for i := range left {
		left[i], right[i] = 0, 0
	}
	if n := testing.AllocsPerRun(20, func() { s.ProcessStereo(left, right) }); n != 0 {
		t.Fatalf("ProcessStereo during staggered release: %v allocs, want 0", n)
	}
	// ...and decays cleanly to silence well within 0.5 s.
	tail := make([]float32, sectionTestRate/2)
	tailR := make([]float32, sectionTestRate/2)
	s.ProcessStereo(tail, tailR)
	var power float64
	for _, v := range tail[len(tail)-4096:] {
		power += float64(v) * float64(v)
	}
	if power > 1e-6 {
		t.Fatalf("staggered release tail power = %v, want silence", power)
	}
}

func TestSectionDeskTimbreAndAttackStagger(t *testing.T) {
	s := newTestSection(t, SectionConfig{Desks: 4, Spread: 0.7, CorrelationRho: 0.35}, 99)
	// Per-desk timbre/edge variation seeded at construction.
	distinctFormant, distinctBell, distinctAttack, distinctEdge := false, false, false, false
	for i := 1; i < s.cfg.Desks; i++ {
		d0, di := &s.desks[0], &s.desks[i]
		if di.voice.formantScale != d0.voice.formantScale {
			distinctFormant = true
		}
		if di.voice.bellScale != d0.voice.bellScale {
			distinctBell = true
		}
		if di.voice.attackScale != d0.voice.attackScale {
			distinctAttack = true
		}
		if di.edgeBias != d0.edgeBias {
			distinctEdge = true
		}
	}
	if !distinctFormant || !distinctBell || !distinctAttack || !distinctEdge {
		t.Fatalf("per-desk timbre not distinct: formant=%v bell=%v attack=%v edge=%v", distinctFormant, distinctBell, distinctAttack, distinctEdge)
	}
	for i := 0; i < s.cfg.Desks; i++ {
		d := &s.desks[i]
		v := d.voice
		if v.formantScale < 0.86 || v.formantScale > 1.15 || v.bellScale < 0.84 || v.bellScale > 1.16 || v.attackScale < 0.78 || v.attackScale > 1.35 {
			t.Fatalf("desk %d timbre out of range: formant=%v bell=%v attack=%v", i, v.formantScale, v.bellScale, v.attackScale)
		}
		if i == 0 {
			if d.edgeBias < 0.04 || d.edgeBias > 0.12 {
				t.Fatalf("lead desk edgeBias = %v, want 0.04..0.12", d.edgeBias)
			}
		} else if d.edgeBias < -0.20 || d.edgeBias > 0.06 {
			t.Fatalf("desk %d edgeBias = %v, want -0.20..0.06", i, d.edgeBias)
		}
	}

	s.BeginPhrase(60, 0.8)
	if got := s.ActiveDesks(); got != 4 {
		t.Fatalf("ActiveDesks = %d, want 4 immediately", got)
	}
	// Slot 0 attacks immediately at strong velocity; below 0.85 it may
	// carry a 0..3.5 ms micro-offset (queued, then fired by rendering).
	if s.desks[0].attackPending {
		if s.desks[0].attackDelay < 0 || s.desks[0].attackDelay > int(0.0035*float64(sectionTestRate))+1 {
			t.Fatalf("desk 0 micro-offset = %d, want 0..3.5ms", s.desks[0].attackDelay)
		}
		if s.desks[0].attackNote != 60 {
			t.Fatalf("desk 0 queued attackNote = %d, want 60", s.desks[0].attackNote)
		}
	} else if !s.desks[0].voice.gate {
		t.Fatal("desk 0 voice gate = false, want immediate or micro-offset BeginPhrase")
	}
	minDelay := int(0.005 * float64(sectionTestRate))
	maxDelay := int(0.028*float64(sectionTestRate)) + 1
	var delays []int
	for i := 1; i < s.cfg.Desks; i++ {
		d := &s.desks[i]
		if !d.attackPending {
			t.Fatalf("desk %d attackPending = false, want staggered attack", i)
		}
		if d.attackDelay < minDelay || d.attackDelay > maxDelay {
			t.Fatalf("desk %d attackDelay = %d, want %d..%d", i, d.attackDelay, minDelay, maxDelay)
		}
		if d.attackNote != 60 {
			t.Fatalf("desk %d attackNote = %d, want 60", i, d.attackNote)
		}
		delays = append(delays, d.attackDelay)
	}
	staggered := false
	for i := 1; i < len(delays); i++ {
		if delays[i] != delays[0] {
			staggered = true
		}
	}
	if !staggered {
		t.Fatalf("attack delays not staggered: %v", delays)
	}

	// All staggered attacks fire within ~20 ms of rendering.
	buf := make([]float32, 2048)
	s.ProcessStereo(buf, buf)
	for i := 0; i < s.cfg.Desks; i++ {
		if s.desks[i].attackPending {
			t.Fatalf("desk %d still attackPending after 2048 frames", i)
		}
		if !s.desks[i].voice.gate {
			t.Fatalf("desk %d voice gate = false after staggered attack fired", i)
		}
	}

	// Retongue: first active desk immediate, others pending 1..6 ms,
	// ActiveDesks still reflects all assigned desks immediately.
	s.Retongue(0.9)
	if got := s.ActiveDesks(); got != 4 {
		t.Fatalf("after Retongue ActiveDesks = %d, want 4", got)
	}
	if s.desks[0].retonguePending {
		t.Fatal("desk 0 retonguePending, want immediate retongue")
	}
	pendingRetongue := 0
	for i := 1; i < s.cfg.Desks; i++ {
		if s.desks[i].retonguePending {
			pendingRetongue++
			if s.desks[i].retongueDelay < 1 || s.desks[i].retongueDelay > int(0.006*float64(sectionTestRate))+1 {
				t.Fatalf("desk %d retongueDelay = %d out of 1..6ms range", i, s.desks[i].retongueDelay)
			}
		}
	}
	if pendingRetongue != s.cfg.Desks-1 {
		t.Fatalf("pending retongues = %d, want %d", pendingRetongue, s.cfg.Desks-1)
	}

	// Zero allocations on the staggered paths (warm first).
	warmL := make([]float32, 1024)
	warmR := make([]float32, 1024)
	s.BeginPhrase(60, 0.8)
	s.ProcessStereo(warmL, warmR)
	s.Retongue(0.9)
	s.ProcessStereo(warmL, warmR)
	if n := testing.AllocsPerRun(20, func() { s.BeginPhrase(60, 0.8) }); n != 0 {
		t.Fatalf("BeginPhrase (staggered attack): %v allocs, want 0", n)
	}
	if n := testing.AllocsPerRun(20, func() { s.ProcessStereo(warmL, warmR) }); n != 0 {
		t.Fatalf("ProcessStereo (staggered attack fire): %v allocs, want 0", n)
	}
	if n := testing.AllocsPerRun(20, func() { s.Retongue(0.9) }); n != 0 {
		t.Fatalf("Retongue: %v allocs, want 0", n)
	}
	if n := testing.AllocsPerRun(20, func() { s.ProcessStereo(warmL, warmR) }); n != 0 {
		t.Fatalf("ProcessStereo (staggered retongue fire): %v allocs, want 0", n)
	}
}

func TestSectionEdgeWanderAndPhraseVariety(t *testing.T) {
	s := newTestSection(t, SectionConfig{Desks: 4, Spread: 0.7, CorrelationRho: 0.35}, 99)
	if s.releaseGainAlpha <= 0 || s.releaseGainAlpha >= s.gainAlpha {
		t.Fatalf("releaseGainAlpha=%v gainAlpha=%v, want 0<release<gain", s.releaseGainAlpha, s.gainAlpha)
	}
	s.BeginPhrase(60, 0.8)
	var tilts1 [MaxSectionDesks]float32
	for i := 0; i < s.cfg.Desks; i++ {
		tilts1[i] = s.desks[i].phraseEdgeTilt
		if tilts1[i] < -0.10 || tilts1[i] > 0.10 {
			t.Fatalf("desk %d phraseEdgeTilt=%v outside +-0.10", i, tilts1[i])
		}
		if s.desks[i].aEdgeWander <= 0 || s.desks[i].edgeWanderScale <= 0 {
			t.Fatalf("desk %d wander coeff/scale = %v/%v", i, s.desks[i].aEdgeWander, s.desks[i].edgeWanderScale)
		}
		if rs := s.desks[i].voice.ReleaseScale(); rs < 0.78 || rs > 1.28 {
			t.Fatalf("desk %d voice ReleaseScale=%v outside seeded 0.78..1.28", i, rs)
		}
	}
	// Per-desk wander is autonomous: over ~2 s each desk's effective
	// edge moves, and desks do not move together.
	bufL := make([]float32, 4096)
	bufR := make([]float32, 4096)
	var mn, mx [MaxSectionDesks]float32
	for i := 0; i < s.cfg.Desks; i++ {
		mn[i] = 1e9
	}
	for chunk := 0; chunk < 24; chunk++ {
		s.ProcessStereo(bufL, bufR)
		for i := 0; i < s.cfg.Desks; i++ {
			e := s.desks[i].voice.edge
			if e < mn[i] {
				mn[i] = e
			}
			if e > mx[i] {
				mx[i] = e
			}
		}
	}
	anyMove := false
	for i := 0; i < s.cfg.Desks; i++ {
		if mx[i]-mn[i] > 0.02 {
			anyMove = true
		}
	}
	if !anyMove {
		t.Fatalf("no desk edge wander moved: ranges mn=%v mx=%v", mn, mx)
	}
	if mn[0] == mn[1] && mx[0] == mx[1] && mn[1] == mn[2] && mx[1] == mx[2] {
		t.Fatalf("desk edge wander identical across desks: mn=%v mx=%v", mn, mx)
	}
	// Consecutive phrase never repeats the same tilt order.
	s.BeginPhrase(60, 0.8)
	differ := 0
	for i := 0; i < s.cfg.Desks; i++ {
		if s.desks[i].phraseEdgeTilt != tilts1[i] {
			differ++
		}
	}
	if differ == 0 {
		t.Fatalf("phraseEdgeTilt repeated identically across phrases: %v", tilts1)
	}
}

func TestSectionReleaseStratifiedBands(t *testing.T) {
	s := newTestSection(t, SectionConfig{Desks: 6, Spread: 0.7, CorrelationRho: 0.35}, 7)
	s.BeginChord([]int{60, 64, 67}, 0.8)
	buf := make([]float32, 4096)
	s.ProcessStereo(buf, buf)
	s.Release(false)
	var delays []int
	for i := 0; i < s.cfg.Desks; i++ {
		if s.desks[i].releasePending {
			delays = append(delays, s.desks[i].releaseDelay)
		}
	}
	if len(delays) != s.cfg.Desks-1 {
		t.Fatalf("pending = %d, want %d", len(delays), s.cfg.Desks-1)
	}
	// Insertion sort (test-local).
	for a := 1; a < len(delays); a++ {
		for b := a; b > 0 && delays[b] < delays[b-1]; b-- {
			delays[b], delays[b-1] = delays[b-1], delays[b]
		}
	}
	maxD := int(0.085*sectionTestRate) + 1
	for i, d := range delays {
		if d < 1 || d > maxD {
			t.Fatalf("delay[%d]=%d outside 1..%d", i, d, maxD)
		}
		if i > 0 && d <= delays[i-1] {
			t.Fatalf("stratified delays not strictly increasing: %v", delays)
		}
	}
	if n := testing.AllocsPerRun(20, func() { s.Release(false) }); n != 0 {
		t.Fatalf("Release: %v allocs, want 0", n)
	}
}

func TestSectionRepeatedPhrasesDifferAndResetDeterministically(t *testing.T) {
	s := newTestSection(t, SectionConfig{Desks: 4, Spread: 0.7, CorrelationRho: 0.35}, 919)
	chord := []int{60, 64, 67}
	renderOnce := func() []float32 {
		s.BeginChord(chord, 0.85)
		l := make([]float32, 4800)
		r := make([]float32, 4800)
		s.ProcessStereo(l, r)
		return l
	}
	p1 := renderOnce()
	s.Release(true)
	drain := make([]float32, 4800)
	s.ProcessStereo(drain, drain)
	p2 := renderOnce()
	maxDiff := 0.0
	for i := range p1 {
		d := float64(p1[i] - p2[i])
		if d < 0 {
			d = -d
		}
		if d > maxDiff {
			maxDiff = d
		}
	}
	if maxDiff < 1e-3 {
		t.Fatalf("consecutive identical BeginChord renders too similar: maxDiff=%g", maxDiff)
	}
	s.Reset()
	p1Again := renderOnce()
	for i := range p1 {
		if p1[i] != p1Again[i] {
			t.Fatalf("post-Reset render differed at %d: %g vs %g", i, p1[i], p1Again[i])
		}
	}
	var bl, br [128]float32
	if n := testing.AllocsPerRun(20, func() { s.BeginChord(chord, 0.85); s.ProcessStereo(bl[:], br[:]) }); n != 0 {
		t.Fatalf("BeginChord/ProcessStereo allocs = %v, want 0", n)
	}
}

func TestSectionConsecutivePunchesVaryNaturally(t *testing.T) {
	s := newTestSection(t, SectionConfig{Desks: 4, Spread: 0.7, CorrelationRho: 0.35}, 4242)
	lead := &s.desks[0]
	if lead.baseAttackScale < 0.78 || lead.baseAttackScale > 0.90 || lead.baseBellScale < 1.04 || lead.baseBellScale > 1.16 || lead.edgeBias < 0.04 || lead.edgeBias > 0.12 || lead.edgeRiseMS < 28 || lead.edgeRiseMS > 42 {
		t.Fatalf("lead desk traits out of range: attack=%v bell=%v edgeBias=%v edgeRise=%v", lead.baseAttackScale, lead.baseBellScale, lead.edgeBias, lead.edgeRiseMS)
	}
	for i := 1; i < s.cfg.Desks; i++ {
		d := &s.desks[i]
		if d.baseAttackScale < 0.90 || d.baseAttackScale > 1.35 || d.baseBellScale < 0.84 || d.baseBellScale > 1.08 || d.edgeBias < -0.20 || d.edgeBias > 0.06 || d.edgeRiseMS < 36 || d.edgeRiseMS > 88 {
			t.Fatalf("desk %d traits out of range: attack=%v bell=%v edgeBias=%v edgeRise=%v", i, d.baseAttackScale, d.baseBellScale, d.edgeBias, d.edgeRiseMS)
		}
		if d.baseFormantScale < 0.86 || d.baseFormantScale > 1.15 {
			t.Fatalf("desk %d formant base = %v, want 0.86..1.15", i, d.baseFormantScale)
		}
	}
	// Strong-accent stagger tightens; softer punches spread wider.
	for i := 0; i < s.cfg.Desks; i++ {
		if got := s.phraseStaggerSamplesForVel(i, sectionDomainAttackDelay, 0x61746b, 0.95); got < 3*sectionTestRate/1000 || got > 18*sectionTestRate/1000+1 {
			t.Fatalf("desk %d strong stagger = %d, want 3..18ms", i, got)
		}
		if got := s.phraseStaggerSamplesForVel(i, sectionDomainAttackDelay, 0x61746b, 0.50); got < 5*sectionTestRate/1000 || got > 28*sectionTestRate/1000+1 {
			t.Fatalf("desk %d soft stagger = %d, want 5..28ms", i, got)
		}
	}
	// Consecutive identical punches redraw per-desk velocity scales,
	// queued velocities, staggers and the energy arc.
	firstVel := s.desks[1].phraseVelScale
	varied := false
	for punch := 0; punch < 4; punch++ {
		s.BeginPhrase(60, 0.95)
		if s.phraseEnergyArc < 0.78 || s.phraseEnergyArc > 1.18 {
			t.Fatalf("punch %d phraseEnergyArc = %v, want 0.78..1.18", punch, s.phraseEnergyArc)
		}
		for i := 0; i < s.cfg.Desks; i++ {
			d := &s.desks[i]
			if d.phraseVelScale < 0.88 || d.phraseVelScale > 1.12 {
				t.Fatalf("punch %d desk %d phraseVelScale = %v, want 0.88..1.12", punch, i, d.phraseVelScale)
			}
			if d.attackPending && (d.attackVel <= 0 || d.attackVel > 1) {
				t.Fatalf("punch %d desk %d attackVel = %v, want scaled (0,1]", punch, i, d.attackVel)
			}
		}
		if punch > 0 && s.desks[1].phraseVelScale != firstVel {
			varied = true
		}
	}
	if !varied {
		t.Fatal("consecutive punches did not vary desk phraseVelScale")
	}
	// Soft punch: slot 0 carries at most a 3.5 ms micro-offset.
	s.BeginPhrase(60, 0.50)
	if lead.attackPending {
		if lead.attackDelay < 0 || lead.attackDelay > int(0.0035*float64(sectionTestRate))+1 || lead.attackNote != 60 {
			t.Fatalf("slot-0 micro-offset delay=%d note=%d, want <=3.5ms at 60", lead.attackDelay, lead.attackNote)
		}
	}
	var l, r [256]float32
	s.ProcessStereo(l[:], r[:])
	if n := testing.AllocsPerRun(20, func() { s.BeginPhrase(60, 0.95); s.ProcessStereo(l[:], r[:]) }); n != 0 {
		t.Fatalf("consecutive punches: %v allocs, want 0", n)
	}
}

func TestSectionControlLagAndPhraseArticulationVary(t *testing.T) {
	s := newTestSection(t, SectionConfig{Desks: 4, Spread: 0.7, CorrelationRho: 0.35}, 4242)
	// Distinct per-desk control lags: lead in 13..20 ms, others 24..84 ms.
	if got := s.desks[0].controlLagMS; got < 13 || got > 20 {
		t.Fatalf("lead controlLagMS = %v, want 13..20", got)
	}
	if got := s.desks[0].voice.controlLagMS; got != s.desks[0].controlLagMS {
		t.Fatalf("lead voice controlLagMS = %v, want desk %v", got, s.desks[0].controlLagMS)
	}
	seen := map[float32]bool{s.desks[0].controlLagMS: true}
	for i := 1; i < s.cfg.Desks; i++ {
		d := &s.desks[i]
		if d.controlLagMS < 24 || d.controlLagMS > 84 {
			t.Fatalf("desk %d controlLagMS = %v, want 24..84", i, d.controlLagMS)
		}
		if d.voice.controlLagMS != d.controlLagMS {
			t.Fatalf("desk %d voice controlLagMS = %v, want desk %v", i, d.voice.controlLagMS, d.controlLagMS)
		}
		if seen[d.controlLagMS] {
			t.Fatalf("desk %d controlLagMS %v duplicates an earlier desk", i, d.controlLagMS)
		}
		seen[d.controlLagMS] = true
	}
	lags := make([]float32, s.cfg.Desks)
	for i := range lags {
		lags[i] = s.desks[i].controlLagMS
	}

	// Consecutive identical punches vary atkBloomInit / phraseAttackMul.
	type articulation struct{ bloom, atk float32 }
	var first []articulation
	variedBloom, variedAtk := false, false
	for punch := 0; punch < 4; punch++ {
		s.BeginPhrase(60, 0.95)
		cur := make([]articulation, s.cfg.Desks)
		for i := 0; i < s.cfg.Desks; i++ {
			v := s.desks[i].voice
			cur[i] = articulation{v.atkBloomInit, v.phraseAttackMul}
			if punch == 0 && (cur[i].bloom < 0.01 || cur[i].bloom > 0.24 || cur[i].atk < 0.72 || cur[i].atk > 1.45) {
				t.Fatalf("punch 0 desk %d articulation bloom=%v atk=%v out of range", i, cur[i].bloom, cur[i].atk)
			}
		}
		if punch == 0 {
			first = cur
		} else {
			for i := 0; i < s.cfg.Desks; i++ {
				if cur[i].bloom != first[i].bloom {
					variedBloom = true
				}
				if cur[i].atk != first[i].atk {
					variedAtk = true
				}
			}
		}
	}
	if !variedBloom {
		t.Fatal("consecutive punches did not vary atkBloomInit")
	}
	if !variedAtk {
		t.Fatal("consecutive punches did not vary phraseAttackMul")
	}

	// Deterministic Reset: same lags and same first-punch articulation.
	s.Reset()
	for i := 0; i < s.cfg.Desks; i++ {
		if s.desks[i].controlLagMS != lags[i] {
			t.Fatalf("after Reset desk %d controlLagMS = %v, want %v", i, s.desks[i].controlLagMS, lags[i])
		}
		if s.desks[i].voice.controlLagMS != lags[i] {
			t.Fatalf("after Reset desk %d voice controlLagMS = %v, want %v", i, s.desks[i].voice.controlLagMS, lags[i])
		}
	}
	s.BeginPhrase(60, 0.95)
	for i := 0; i < s.cfg.Desks; i++ {
		v := s.desks[i].voice
		if v.atkBloomInit != first[i].bloom || v.phraseAttackMul != first[i].atk {
			t.Fatalf("after Reset desk %d articulation bloom=%v atk=%v, want %v/%v", i, v.atkBloomInit, v.phraseAttackMul, first[i].bloom, first[i].atk)
		}
	}

	var l, r [256]float32
	s.ProcessStereo(l[:], r[:])
	if n := testing.AllocsPerRun(20, func() { s.BeginPhrase(60, 0.95); s.ProcessStereo(l[:], r[:]) }); n != 0 {
		t.Fatalf("control lag / phrase articulation: %v allocs, want 0", n)
	}
}

func TestSectionPerChairSlurArcsAndPhraseContour(t *testing.T) {
	s := newTestSection(t, SectionConfig{Desks: 4, Spread: 0.7, CorrelationRho: 0.35}, 777)
	// Distinct per-chair slur arcs in their stratified ranges, and
	// the same values pushed onto each desk's Voice.
	lead := &s.desks[0]
	if lead.slurHoldMS < 0 || lead.slurHoldMS > 3 || lead.slurCatchBias < 0.35 || lead.slurCatchBias > 0.65 || lead.slurBloomDelayMS < 8 || lead.slurBloomDelayMS > 22 {
		t.Fatalf("lead chair arc hold=%v catch=%v bloom=%v, want 0..3/+0.35..+0.65/8..22", lead.slurHoldMS, lead.slurCatchBias, lead.slurBloomDelayMS)
	}
	for i := 0; i < s.cfg.Desks; i++ {
		d := &s.desks[i]
		if d.voice.slurHoldMS != d.slurHoldMS || d.voice.slurCatchBias != d.slurCatchBias || d.voice.slurBloomDelayMS != d.slurBloomDelayMS {
			t.Fatalf("desk %d voice arc (%v,%v,%v) != desk arc (%v,%v,%v)", i, d.voice.slurHoldMS, d.voice.slurCatchBias, d.voice.slurBloomDelayMS, d.slurHoldMS, d.slurCatchBias, d.slurBloomDelayMS)
		}
		if i > 0 && (d.slurHoldMS < 6 || d.slurHoldMS > 24 || d.slurCatchBias < -0.75 || d.slurCatchBias > 0.30 || d.slurBloomDelayMS < 25 || d.slurBloomDelayMS > 88) {
			t.Fatalf("desk %d arc hold=%v catch=%v bloom=%v, want 6..24/-0.75..+0.30/25..88", i, d.slurHoldMS, d.slurCatchBias, d.slurBloomDelayMS)
		}
		for j := i + 1; j < s.cfg.Desks; j++ {
			o := &s.desks[j]
			if d.slurHoldMS == o.slurHoldMS || d.slurCatchBias == o.slurCatchBias || d.slurBloomDelayMS == o.slurBloomDelayMS {
				t.Fatalf("desks %d/%d share arc values: hold %v/%v catch %v/%v bloom %v/%v", i, j, d.slurHoldMS, o.slurHoldMS, d.slurCatchBias, o.slurCatchBias, d.slurBloomDelayMS, o.slurBloomDelayMS)
			}
		}
	}
	// Distinct 4-phrase energy contour and per-phrase edge rise.
	wantRise := [4]float32{58, 42, 34, 27}
	var arcs [4]float32
	bufL := make([]float32, 256)
	bufR := make([]float32, 256)
	for punch := 0; punch < 4; punch++ {
		s.BeginChord([]int{60, 64, 67}, 0.8)
		arcs[punch] = s.phraseEnergyArc
		if arcs[punch] < 0.78 || arcs[punch] > 1.18 {
			t.Fatalf("punch %d phraseEnergyArc=%v, want 0.78..1.18", punch, arcs[punch])
		}
		if got := s.desks[0].voice.EdgeRiseMS(); got != wantRise[punch] {
			t.Fatalf("punch %d lead EdgeRiseMS=%v, want per-phrase %v", punch, got, wantRise[punch])
		}
		for q := 0; q < punch; q++ {
			if arcs[q] == arcs[punch] {
				t.Fatalf("phrases %d/%d share energy arc %v", q, punch, arcs[punch])
			}
		}
	}
	mn, mx := arcs[0], arcs[0]
	for _, a := range arcs {
		if a < mn {
			mn = a
		}
		if a > mx {
			mx = a
		}
	}
	if mx-mn < 0.15 {
		t.Fatalf("4-phrase contour spread = %v (%v), want >= 0.15", mx-mn, arcs)
	}
	// Zero allocations on the chord/render path (warm first).
	chord := []int{60, 64, 67}
	s.BeginChord(chord, 0.8)
	s.ProcessStereo(bufL, bufR)
	if n := testing.AllocsPerRun(20, func() {
		s.BeginChord(chord, 0.8)
		s.ProcessStereo(bufL, bufR)
	}); n != 0 {
		t.Fatalf("BeginChord/ProcessStereo: %v allocs, want 0", n)
	}
}

func TestSectionStaggeredUnisonSlursDifferAcrossDesks(t *testing.T) {
	s := newTestSection(t, SectionConfig{Desks: 4, Spread: 0.7, CorrelationRho: 0.35}, 1234)
	bufL := make([]float32, 4096)
	bufR := make([]float32, 4096)
	s.BeginChord([]int{60, 64, 67}, 0.8)
	s.ProcessStereo(bufL, bufR)

	// Common tone: the desk holding 60 keeps its exact carrier phase
	// across a JoinChord that changes the chord around it.
	commonIdx := -1
	for i := 0; i < s.cfg.Desks; i++ {
		if s.desks[i].active && s.desks[i].midiNote == 60 {
			commonIdx = i
			break
		}
	}
	if commonIdx < 0 {
		t.Fatal("no desk holds common tone 60")
	}
	phaseBefore := s.desks[commonIdx].voice.phase
	s.JoinChord([]int{60, 65, 69})
	if phaseAfter := s.desks[commonIdx].voice.phase; phaseAfter != phaseBefore {
		t.Fatalf("common-tone JoinChord reset carrier phase: before %v after %v", phaseBefore, phaseAfter)
	}
	for i := range bufL {
		bufL[i], bufR[i] = 0, 0
	}
	s.ProcessStereo(bufL, bufR) // let every staggered join land

	// Unison slur: every desk moves to 64. Exactly one lead mover joins
	// immediately; the rest queue staggered joins in 5..26 ms.
	unison := []int{64}
	s.JoinChord(unison)
	leadCount, pendingCount := 0, 0
	var delays [MaxSectionDesks]int
	for i := 0; i < s.cfg.Desks; i++ {
		d := &s.desks[i]
		if d.joinPending {
			pendingCount++
			delays[i] = d.joinDelay
			lo := int(0.005 * float64(sectionTestRate))
			hi := int(0.026*float64(sectionTestRate)) + 1
			if d.joinDelay < lo || d.joinDelay > hi {
				t.Fatalf("desk %d joinDelay = %d, want 5..26ms (%d..%d samples)", i, d.joinDelay, lo, hi)
			}
			if d.joinNote != 64 {
				t.Fatalf("desk %d joinNote = %d, want 64", i, d.joinNote)
			}
			if d.joinCents < -2.5 || d.joinCents > 2.5 {
				t.Fatalf("desk %d joinCents = %v, want -2.5..2.5", i, d.joinCents)
			}
		} else {
			leadCount++
		}
	}
	if leadCount != 1 || pendingCount != s.cfg.Desks-1 {
		t.Fatalf("unison JoinChord: %d immediate, %d pending, want 1 lead mover and %d staggered", leadCount, pendingCount, s.cfg.Desks-1)
	}
	distinctDelays := false
	for i := 1; i < s.cfg.Desks; i++ {
		if delays[i] != delays[0] {
			distinctDelays = true
		}
	}
	if !distinctDelays {
		t.Fatalf("join delays did not stagger across desks: %v", delays)
	}

	// Per-desk settling times (midiSmooth reaching 63.5) must differ.
	var settle [MaxSectionDesks]int
	for i := range settle {
		settle[i] = -1
	}
	oneL := make([]float32, 1)
	oneR := make([]float32, 1)
	const maxSamples = sectionTestRate / 2 // 500 ms
	for n := 0; n < maxSamples; n++ {
		s.ProcessStereo(oneL, oneR)
		allSettled := true
		for i := 0; i < s.cfg.Desks; i++ {
			if settle[i] < 0 {
				ms := s.desks[i].voice.midiSmooth
				if !s.desks[i].joinPending && ms >= 63.5 && ms <= 64.5 {
					settle[i] = n
				} else {
					allSettled = false
				}
			}
		}
		if allSettled {
			break
		}
	}
	minSettle, maxSettle := settle[0], settle[0]
	for i := 0; i < s.cfg.Desks; i++ {
		if settle[i] < 0 {
			t.Fatalf("desk %d never settled to 64 (midiSmooth %v)", i, s.desks[i].voice.midiSmooth)
		}
		if settle[i] < minSettle {
			minSettle = settle[i]
		}
		if settle[i] > maxSettle {
			maxSettle = settle[i]
		}
		if s.desks[i].joinPending {
			t.Fatalf("desk %d still has a pending join after settling", i)
		}
	}
	if maxSettle-minSettle < sectionTestRate/500 { // < 2 ms spread
		t.Fatalf("settle times did not differ across desks: %v", settle)
	}

	// Zero allocations on the staggered-join path (warm it first).
	s.JoinChord(unison)
	s.ProcessStereo(oneL, oneR)
	if n := testing.AllocsPerRun(20, func() {
		s.JoinChord(unison)
		s.ProcessStereo(oneL, oneR)
	}); n != 0 {
		t.Fatalf("staggered unison slur: %v allocs, want 0", n)
	}
}

func TestSectionV24AsymmetricSlurSpeedAndEdgeVariety(t *testing.T) {
	s := newTestSection(t, SectionConfig{Desks: 6, Spread: 0.7, CorrelationRho: 0.35}, 4242)
	lead := s.desks[0].slurSpeedScale
	if lead < 0.62 || lead > 0.76 {
		t.Fatalf("lead slurSpeedScale=%v, want 0.62..0.76", lead)
	}
	minSupp, maxSupp := float32(1e9), float32(0)
	for i := 1; i < s.cfg.Desks; i++ {
		v := s.desks[i].slurSpeedScale
		if v < 0.80 || v > 1.52 {
			t.Fatalf("desk %d slurSpeedScale=%v, want 0.80..1.52", i, v)
		}
		if !(v > lead) {
			t.Fatalf("desk %d slurSpeedScale=%v not above lead %v", i, v, lead)
		}
		if d := s.desks[i].voice.slurSpeedScaleOr1(); d != v {
			t.Fatalf("desk %d voice slurSpeed=%v != desk %v", i, d, v)
		}
		if v < minSupp {
			minSupp = v
		}
		if v > maxSupp {
			maxSupp = v
		}
		for j := i + 1; j < s.cfg.Desks; j++ {
			if s.desks[j].slurSpeedScale == v {
				t.Fatalf("desks %d/%d share slurSpeedScale %v", i, j, v)
			}
		}
	}
	if maxSupp-minSupp < 0.30 {
		t.Fatalf("supporting slurSpeed spread %v..%v, want >= 0.30", minSupp, maxSupp)
	}
	bufL := make([]float32, 4800)
	bufR := make([]float32, 4800)
	var tilts [4]float32
	for punch := 0; punch < 4; punch++ {
		s.BeginChord([]int{60, 64, 67}, 0.8)
		if s.arcMode != punch {
			t.Fatalf("punch %d arcMode=%d, want %d", punch, s.arcMode, punch)
		}
		if s.phraseEnergyArc < 0.78 || s.phraseEnergyArc > 1.18 {
			t.Fatalf("punch %d phraseEnergyArc=%v, want 0.78..1.18", punch, s.phraseEnergyArc)
		}
		s.ProcessStereo(bufL, bufR)
		s.ProcessStereo(bufL, bufR)
		tilts[punch] = s.phraseDynEdge
	}
	for i := 0; i < 4; i++ {
		for j := i + 1; j < 4; j++ {
			diff := tilts[i] - tilts[j]
			if diff < 0 {
				diff = -diff
			}
			if !(diff > 0.03) {
				t.Fatalf("figures %d/%d phraseDynEdge %v/%v too close", i, j, tilts[i], tilts[j])
			}
		}
	}
	if !(tilts[3] > tilts[0]) {
		t.Fatalf("figure 4 edge tilt %v not above figure 1 %v", tilts[3], tilts[0])
	}
	if !(tilts[0] < -0.12) {
		t.Fatalf("figure 1 early edge tilt=%v, want held back < -0.12", tilts[0])
	}
	fh, err := NewSection(sectionTestRate, ProfileFrenchHorn, SectionConfig{Desks: 6, Spread: 0.7, CorrelationRho: 0.35}, 4242)
	if err != nil {
		t.Fatalf("NewSection french_horn: %v", err)
	}
	fh.BeginChord([]int{53, 57, 60}, 0.8)
	fh.ProcessStereo(bufL, bufR)
	fh.Release(false)
	maxDelay := 0
	for i := 0; i < fh.cfg.Desks; i++ {
		if fh.desks[i].releasePending && fh.desks[i].releaseDelay > maxDelay {
			maxDelay = fh.desks[i].releaseDelay
		}
	}
	minHornDelay := int(68 * sectionTestRate / 1000)
	if !(maxDelay > minHornDelay) {
		t.Fatalf("french_horn max release delay=%d, want > trumpet-scale %d", maxDelay, minHornDelay)
	}
	if n := testing.AllocsPerRun(20, func() { s.ProcessStereo(bufL, bufR) }); n != 0 {
		t.Fatalf("ProcessStereo: %v allocs, want 0", n)
	}
}

func TestSectionV23BreathContinuityUnclippedArcAndSlurSpread(t *testing.T) {
	s := newTestSection(t, SectionConfig{Desks: 4, Spread: 0.7, CorrelationRho: 0.35}, 2024)

	// Widened per-chair spreads (task 3) within the exact invariants.
	lead := &s.desks[0]
	if lead.slurHoldMS < 0 || lead.slurHoldMS > 3 || lead.slurCatchBias < 0.35 || lead.slurCatchBias > 0.65 || lead.slurBloomDelayMS < 8 || lead.slurBloomDelayMS > 22 {
		t.Fatalf("lead arc hold=%v catch=%v bloom=%v", lead.slurHoldMS, lead.slurCatchBias, lead.slurBloomDelayMS)
	}
	if lead.controlLagMS < 13 || lead.controlLagMS > 20 {
		t.Fatalf("lead controlLagMS=%v, want 13..20", lead.controlLagMS)
	}
	for i := 0; i < s.cfg.Desks; i++ {
		d := &s.desks[i]
		if d.slurSpeedScale < 0.56 || d.slurSpeedScale > 1.52 {
			t.Fatalf("desk %d slurSpeedScale=%v, want 0.56..1.52", i, d.slurSpeedScale)
		}
		if d.staminaScale < 0.85 || d.staminaScale > 1.18 {
			t.Fatalf("desk %d staminaScale=%v, want 0.85..1.18", i, d.staminaScale)
		}
		if d.breathReserve != 1.0 {
			t.Fatalf("desk %d breathReserve=%v, want initial 1.0", i, d.breathReserve)
		}
		if i > 0 && (d.slurHoldMS < 6.5 || d.slurHoldMS > 23.8 || d.slurCatchBias < -0.74 || d.slurCatchBias > 0.29 || d.slurBloomDelayMS < 25.5 || d.slurBloomDelayMS > 87.5) {
			t.Fatalf("desk %d arc hold=%v catch=%v bloom=%v", i, d.slurHoldMS, d.slurCatchBias, d.slurBloomDelayMS)
		}
		if i > 0 && (d.controlLagMS < 24 || d.controlLagMS > 84) {
			t.Fatalf("desk %d controlLagMS=%v, want 24..84", i, d.controlLagMS)
		}
	}

	bufL := make([]float32, 8192)
	bufR := make([]float32, 8192)
	processChunks := func(chunks int) {
		for c := 0; c < chunks; c++ {
			s.ProcessStereo(bufL, bufR)
		}
	}

	// Unclipped 12-step phrase arch: at vel 0.95 the step-12
	// targetGain must exceed steps 1 and 4 (the build lives in
	// targetGain, not in a velocity clipped at 1.0).
	var gainStep1, gainStep4, gainStep12 float32
	for punch := 1; punch <= 12; punch++ {
		s.BeginChord([]int{60, 64, 67}, 0.95)
		if s.phraseEnergyArc < 0.78 || s.phraseEnergyArc > 1.18 {
			t.Fatalf("punch %d phraseEnergyArc=%v, want 0.78..1.18", punch, s.phraseEnergyArc)
		}
		for i := 0; i < s.cfg.Desks; i++ {
			if v := s.desks[i].attackVel; v < 0 || v > 1 {
				t.Fatalf("punch %d desk %d attackVel=%v, want bounded 0..1", punch, i, v)
			}
		}
		switch punch {
		case 1:
			gainStep1 = s.desks[0].targetGain
		case 4:
			gainStep4 = s.desks[0].targetGain
			if got := s.desks[0].voice.EdgeRiseMS(); got != 27 {
				t.Fatalf("step 4 EdgeRiseMS=%v, want 27 (table[3])", got)
			}
		case 12:
			gainStep12 = s.desks[0].targetGain
		}
	}
	if !(gainStep12 > gainStep1 && gainStep12 > gainStep4) {
		t.Fatalf("unclipped arch: step1=%v step4=%v step12=%v, want step12 largest", gainStep1, gainStep4, gainStep12)
	}

	// Cross-note breath: sustained playing at ff depletes the
	// reserve, rest/release recovers it toward 1.06.
	s.SetExpression(DynamicFF, 1.0, 0.8, 0)
	s.BeginChord([]int{60, 64, 67}, 0.95)
	processChunks(12) // ~2 s at 8192 frames/chunk
	depleted := make([]float32, s.cfg.Desks)
	for i := 0; i < s.cfg.Desks; i++ {
		depleted[i] = s.desks[i].breathReserve
		if !(depleted[i] < 0.99) {
			t.Fatalf("desk %d breathReserve after playing = %v, want depleted < 0.99", i, depleted[i])
		}
		if s.desks[i].restFrames != 0 {
			t.Fatalf("desk %d restFrames while active = %d, want 0", i, s.desks[i].restFrames)
		}
		if tilt := s.desks[i].phraseBreathTilt; tilt < -0.05 || tilt > 0.05 {
			t.Fatalf("desk %d phraseBreathTilt=%v, want -0.05..+0.05", i, tilt)
		}
	}
	s.Release(false)
	processChunks(6) // ~1 s of rest/recovery
	for i := 0; i < s.cfg.Desks; i++ {
		d := &s.desks[i]
		if !(d.breathReserve > depleted[i]+0.05) {
			t.Fatalf("desk %d breathReserve after rest = %v, want recovery above depleted %v", i, d.breathReserve, depleted[i])
		}
		if d.breathReserve > 1.06 {
			t.Fatalf("desk %d breathReserve=%v, want <= 1.06", i, d.breathReserve)
		}
		if d.restFrames <= 0 {
			t.Fatalf("desk %d restFrames at rest = %d, want > 0", i, d.restFrames)
		}
	}

	// joinDelay stays in 5..25.5 ms on a staggered unison slur.
	sj := newTestSection(t, SectionConfig{Desks: 4, Spread: 0.7, CorrelationRho: 0.35}, 1234)
	bL := make([]float32, 4096)
	bR := make([]float32, 4096)
	sj.BeginChord([]int{60, 64, 67}, 0.8)
	sj.ProcessStereo(bL, bR)
	sj.JoinChord([]int{64, 64, 64, 64})
	loJ := int(0.005 * float64(sectionTestRate))
	hiJ := int(0.0255*float64(sectionTestRate)) + 1
	pendingJ := 0
	for i := 0; i < sj.cfg.Desks; i++ {
		if sj.desks[i].joinPending {
			pendingJ++
			if sj.desks[i].joinDelay < loJ || sj.desks[i].joinDelay > hiJ {
				t.Fatalf("desk %d joinDelay=%d, want 5..25.5ms (%d..%d)", i, sj.desks[i].joinDelay, loJ, hiJ)
			}
		}
	}
	if pendingJ == 0 {
		t.Fatal("no pending staggered joins to check joinDelay")
	}

	// Post-Reset determinism (breath state fully restored).
	run := func() ([]float32, []float32) {
		for i := range bufL {
			bufL[i], bufR[i] = 0, 0
		}
		s.BeginChord([]int{60, 64, 67}, 0.9)
		s.ProcessStereo(bufL, bufR)
		s.Release(false)
		s.ProcessStereo(bufL, bufR)
		outL := make([]float32, len(bufL))
		outR := make([]float32, len(bufR))
		copy(outL, bufL)
		copy(outR, bufR)
		return outL, outR
	}
	wantL, wantR := func() ([]float32, []float32) {
		s.Reset()
		return run()
	}()
	s.Reset()
	if got := s.desks[0].breathReserve; got != 1.0 {
		t.Fatalf("after Reset breathReserve=%v, want 1.0", got)
	}
	gotL, gotR := run()
	for i := range wantL {
		if gotL[i] != wantL[i] || gotR[i] != wantR[i] {
			t.Fatalf("post-Reset replay differs at %d: (%v,%v) vs (%v,%v)", i, gotL[i], gotR[i], wantL[i], wantR[i])
		}
	}

	// Zero allocations on the chord/render path (warm first).
	chord := []int{60, 64, 67}
	s.BeginChord(chord, 0.8)
	s.ProcessStereo(bufL, bufR)
	if n := testing.AllocsPerRun(20, func() {
		s.BeginChord(chord, 0.8)
		s.ProcessStereo(bufL, bufR)
	}); n != 0 {
		t.Fatalf("BeginChord/ProcessStereo: %v allocs, want 0", n)
	}
}

func TestSectionV25DistinctFigureCrests(t *testing.T) {
	// Per-figure crest timing (v25): figures 1..4 crest at
	// distinct times relative to the downbeat (fig2 early,
	// fig3 mid after its deeper pullback, fig1 late, fig4
	// sustained lift to the end), with per-figure attack
	// stagger, while fig3 keeps the deepest pullback and
	// fig4 keeps its push above fig3's crest.
	s := newTestSection(t, SectionConfig{Desks: 4, Spread: 0.7, CorrelationRho: 0.35}, 777)
	const chunk = 480 // 10 ms at 48 kHz
	const steps = 70  // 0.70 s
	bufL := make([]float32, chunk)
	bufR := make([]float32, chunk)
	var env [4][steps]float32
	var atkScale [4]float32
	for fig := 0; fig < 4; fig++ {
		s.BeginChord([]int{60, 64, 67}, 0.8)
		if s.arcMode != fig {
			t.Fatalf("figure %d arcMode=%d, want %d", fig, s.arcMode, fig)
		}
		atkScale[fig] = s.desks[0].voice.PhraseAttackScale()
		for k := 0; k < steps; k++ {
			s.ProcessStereo(bufL, bufR)
			env[fig][k] = s.phraseDynEnv
		}
		s.Release(true)
		drain := make([]float32, 2400)
		s.ProcessStereo(drain, drain)
	}
	argmax := func(fig int) int {
		best, bi := float32(-1e9), 0
		for k := 0; k < steps; k++ {
			if env[fig][k] > best {
				best, bi = env[fig][k], k
			}
		}
		return bi
	}
	crestIdx := [4]int{argmax(0), argmax(1), argmax(2), argmax(3)}
	t.Logf("crest steps (10ms): fig1=%d fig2=%d fig3=%d fig4=%d atkScales=%v", crestIdx[0], crestIdx[1], crestIdx[2], crestIdx[3], atkScale)
	if !(crestIdx[1] < crestIdx[2]-5) {
		t.Fatalf("fig2 crest step %d not well before fig3 %d", crestIdx[1], crestIdx[2])
	}
	if !(crestIdx[2] < crestIdx[0]-5) {
		t.Fatalf("fig3 crest step %d not well before fig1 %d", crestIdx[2], crestIdx[0])
	}
	if !(crestIdx[3] >= steps-3) {
		t.Fatalf("fig4 crest step %d, want late-hold lift to window end", crestIdx[3])
	}
	if !(crestIdx[0] > crestIdx[3]-15) {
		t.Fatalf("fig1 crest step %d not late (fig4=%d)", crestIdx[0], crestIdx[3])
	}
	if !(env[1][20] > env[0][20]+0.08) {
		t.Fatalf("at 0.20s fig2 env=%v not above fig1 %v by 0.08", env[1][20], env[0][20])
	}
	minEarly := func(fig int) float32 {
		m := float32(1e9)
		for k := 5; k < 30; k++ {
			if env[fig][k] < m {
				m = env[fig][k]
			}
		}
		return m
	}
	if !(minEarly(2) < env[0][20]-0.02) {
		t.Fatalf("fig3 trough %v not below fig1@0.20s %v", minEarly(2), env[0][20])
	}
	if !(minEarly(2) < minEarly(1)-0.08) {
		t.Fatalf("fig3 trough %v not well below fig2 trough %v", minEarly(2), minEarly(1))
	}
	peak := func(fig int) float32 {
		m := float32(0)
		for k := 0; k < steps; k++ {
			if env[fig][k] > m {
				m = env[fig][k]
			}
		}
		return m
	}
	if ratio := float64(peak(3)) / float64(peak(2)); !(ratio > 1.18) {
		t.Fatalf("fig4/fig3 peak ratio = %v, want > 1.18 (~+1.7 dB push preserved)", ratio)
	}
	if !(env[2][steps-2] < peak(2)-0.008) {
		t.Fatalf("fig3 late env %v not tapered below its peak %v", env[2][steps-2], peak(2))
	}
	if !(env[3][steps-1] >= env[3][40]) {
		t.Fatalf("fig4 late env %v below its 0.40s env %v (no late lift)", env[3][steps-1], env[3][40])
	}
	if !(atkScale[0] > atkScale[3]+0.10) {
		t.Fatalf("attack scales fig1=%v fig4=%v, want fig1 well above fig4", atkScale[0], atkScale[3])
	}
	if n := testing.AllocsPerRun(20, func() { s.ProcessStereo(bufL, bufR) }); n != 0 {
		t.Fatalf("ProcessStereo allocs = %v, want 0", n)
	}
}

func TestSectionV26Figure3TaperVsFigure4LatePeak(t *testing.T) {
	// v26 over a 0.90 s window: fig3 crests mid-phrase
	// (<= 0.45 s) then tapers strongly by 0.80 s, while fig4
	// keeps building past 0.70 s and crests late (~0.80 s),
	// 300+ ms after fig3.
	s := newTestSection(t, SectionConfig{Desks: 4, Spread: 0.7, CorrelationRho: 0.35}, 777)
	const chunk = 480 // 10 ms at 48 kHz
	const steps = 90  // 0.90 s
	bufL := make([]float32, chunk)
	bufR := make([]float32, chunk)
	var env [4][steps]float32
	for fig := 0; fig < 4; fig++ {
		s.BeginChord([]int{60, 64, 67}, 0.8)
		if s.arcMode != fig {
			t.Fatalf("figure %d arcMode=%d, want %d", fig, s.arcMode, fig)
		}
		for k := 0; k < steps; k++ {
			s.ProcessStereo(bufL, bufR)
			env[fig][k] = s.phraseDynEnv
		}
		s.Release(true)
		drain := make([]float32, 2400)
		s.ProcessStereo(drain, drain)
	}
	argmax := func(fig int) int {
		best, bi := float32(-1e9), 0
		for k := 0; k < steps; k++ {
			if env[fig][k] > best {
				best, bi = env[fig][k], k
			}
		}
		return bi
	}
	peak := func(fig int) float32 {
		m := float32(0)
		for k := 0; k < steps; k++ {
			if env[fig][k] > m {
				m = env[fig][k]
			}
		}
		return m
	}
	crest3, crest4 := argmax(2), argmax(3)
	t.Logf("v26 crest steps (10ms): fig3=%d fig4=%d peaks=%.3f/%.3f env3@80=%.3f env4@70=%.3f env4@89=%.3f", crest3, crest4, peak(2), peak(3), env[2][80], env[3][70], env[3][89])
	if !(crest3 <= 45) {
		t.Fatalf("fig3 crest step %d, want <= 45 (<=0.45s)", crest3)
	}
	if !(crest4 >= 80) {
		t.Fatalf("fig4 crest step %d, want >= 80 (late peak ~0.80s, past 0.70s)", crest4)
	}
	if !(crest4 > crest3+30) {
		t.Fatalf("fig4 crest %d not 300+ms after fig3 crest %d", crest4, crest3)
	}
	if !(env[2][80] < peak(2)-0.08) {
		t.Fatalf("fig3 env@0.80s %v not tapered well below peak %v", env[2][80], peak(2))
	}
	if !(env[3][89] > env[3][70]+0.01) {
		t.Fatalf("fig4 env@0.89s %v not built past 0.70s env %v", env[3][89], env[3][70])
	}
	if !(env[3][steps-1] > env[3][40]) {
		t.Fatalf("fig4 late env %v below its 0.40s env %v (no late swell)", env[3][steps-1], env[3][40])
	}
	if ratio := float64(peak(3)) / float64(peak(2)); !(ratio > 1.25) {
		t.Fatalf("fig4/fig3 peak ratio = %v, want > 1.25", ratio)
	}
	if n := testing.AllocsPerRun(20, func() { s.ProcessStereo(bufL, bufR) }); n != 0 {
		t.Fatalf("ProcessStereo allocs = %v, want 0", n)
	}
}

func TestSectionV27PostCycleTonguedPunchTaperAndSlurPreservation(t *testing.T) {
	// v27: at phraseSeq==6 (arcMode 1, post-cycle figure-3 punch) a
	// tongued BeginChord on trumpet peaks by 0.11 s and tapers hard
	// by 0.24 s, while a JoinChord slur keeps the gentler sustain
	// curve and arcMode-3 phrases (seq 4 and 8) keep their late
	// crest. All contours read phraseDynEnv in 10 ms chunks.
	const chunk = 480 // 10 ms at 48 kHz
	bufL := make([]float32, chunk)
	bufR := make([]float32, chunk)
	chord := []int{60, 64, 67}
	capture := func(s *Section, steps int) ([90]float32, float32) {
		var env [90]float32
		edge260 := float32(0)
		for k := 0; k < steps; k++ {
			s.ProcessStereo(bufL, bufR)
			env[k] = s.phraseDynEnv
			if k == 25 { // chunk ending at 0.26 s
				edge260 = s.phraseDynEdge
			}
		}
		return env, edge260
	}
	argmax := func(env [90]float32, steps int) (int, float32) {
		best, bi := float32(-1e9), 0
		for k := 0; k < steps; k++ {
			if env[k] > best {
				best, bi = env[k], k
			}
		}
		return bi, best
	}
	cfg := SectionConfig{Desks: 4, Spread: 0.7, CorrelationRho: 0.35}

	// Tongued punch: phraseSeq==6 via BeginChord (!join).
	st := newTestSection(t, cfg, 777)
	for i := 0; i < 5; i++ {
		st.BeginChord(chord, 0.8)
	}
	st.BeginChord(chord, 0.8)
	if st.phraseSeq != 6 || st.arcMode != 1 || st.lastPhraseJoined {
		t.Fatalf("tongued setup seq=%d arcMode=%d joined=%v, want 6/1/false", st.phraseSeq, st.arcMode, st.lastPhraseJoined)
	}
	envT, edgeT260 := capture(st, 30)
	crestT, peakT := argmax(envT, 30)
	taperT := peakT - envT[25]
	t.Logf("v27 tongued crest step=%d peak=%.3f env@0.26s=%.3f taper=%.3f edge@0.26s=%.3f", crestT, peakT, envT[25], taperT, edgeT260)
	if !(crestT <= 16) {
		t.Fatalf("tongued punch crest step %d, want <= 16 (<=0.16 s)", crestT)
	}
	if !(taperT >= 0.25) {
		t.Fatalf("tongued punch taper by 0.26 s = %v, want >= 0.25", taperT)
	}
	if !(edgeT260 < -0.10) {
		t.Fatalf("tongued punch phraseDynEdge@0.26s = %v, want < -0.10", edgeT260)
	}

	// Slurred preservation: phraseSeq==6 via JoinChord (join).
	sj := newTestSection(t, cfg, 777)
	for i := 0; i < 5; i++ {
		sj.BeginChord(chord, 0.8)
	}
	sj.JoinChord(chord)
	if sj.phraseSeq != 6 || sj.arcMode != 1 || !sj.lastPhraseJoined {
		t.Fatalf("join setup seq=%d arcMode=%d joined=%v, want 6/1/true", sj.phraseSeq, sj.arcMode, sj.lastPhraseJoined)
	}
	envJ, edgeJ260 := capture(sj, 30)
	_, peakJ := argmax(envJ, 30)
	taperJ := peakJ - envJ[25]
	t.Logf("v27 join peak=%.3f env@0.26s=%.3f taper=%.3f edge@0.26s=%.3f", peakJ, envJ[25], taperJ, edgeJ260)
	if !(envJ[25] > envT[25]+0.08) {
		t.Fatalf("join env@0.26s %v not gentler-sustained above tongued %v by 0.08", envJ[25], envT[25])
	}
	if !(taperJ < taperT-0.08) {
		t.Fatalf("join taper %v not gentler than tongued taper %v by 0.08", taperJ, taperT)
	}
	if !(edgeJ260 > edgeT260+0.15) {
		t.Fatalf("join phraseDynEdge@0.26s %v not above tongued %v by 0.15 (slur preservation)", edgeJ260, edgeT260)
	}

	// arcMode==3 late crest preserved at phraseSeq 4 and 8.
	for _, seq := range []uint64{4, 8} {
		s4 := newTestSection(t, cfg, 777)
		for i := uint64(0); i < seq; i++ {
			s4.BeginChord(chord, 0.8)
		}
		if s4.phraseSeq != seq || s4.arcMode != 3 {
			t.Fatalf("late-crest setup seq=%d arcMode=%d, want %d/3", s4.phraseSeq, s4.arcMode, seq)
		}
		env4, _ := capture(s4, 90)
		crest4, _ := argmax(env4, 90)
		t.Logf("v27 seq %d arcMode3 crest step=%d env@0.40s=%.3f env@0.89s=%.3f", seq, crest4, env4[40], env4[89])
		if !(crest4 >= 80) {
			t.Fatalf("seq %d late crest step %d, want >= 80 (late crest ~0.82 s)", seq, crest4)
		}
		if !(env4[89] >= env4[40]) {
			t.Fatalf("seq %d env@0.89s %v below env@0.40s %v (late crest lost)", seq, env4[89], env4[40])
		}
	}

	// Restated arcMode==0 at phraseSeq==9: tongued crests ~0.30 s and tapers hard by 0.48 s; slurred keeps rising.
	st9 := newTestSection(t, cfg, 777)
	for i := 0; i < 8; i++ {
		st9.BeginChord(chord, 0.8)
	}
	st9.BeginChord(chord, 0.8)
	if st9.phraseSeq != 9 || st9.arcMode != 0 || st9.lastPhraseJoined {
		t.Fatalf("arcMode0 tongued setup seq=%d arcMode=%d joined=%v, want 9/0/false", st9.phraseSeq, st9.arcMode, st9.lastPhraseJoined)
	}
	var env9T [50]float32
	var edge9T float32
	for k := 0; k < 50; k++ {
		st9.ProcessStereo(bufL, bufR)
		env9T[k] = st9.phraseDynEnv
		// The upper harmonics should recede ahead of the breath. The
		// slurred control below must still rise through the same window.
		if k == 37 && st9.phraseDynEdge > -0.4 {
			t.Fatalf("tongued return still bright after 380 ms: edge=%v", st9.phraseDynEdge)
		}
		if k == 47 {
			edge9T = st9.phraseDynEdge
		}
	}
	crest9T, peak9T := 0, float32(-1e9)
	for k := 0; k < 50; k++ {
		if env9T[k] > peak9T {
			peak9T, crest9T = env9T[k], k
		}
	}
	t.Logf("v27 seq9 arcMode0 tongued crest step=%d peak=%.3f env@0.48s=%.3f taper=%.3f edge@0.48s=%.3f", crest9T, peak9T, env9T[47], peak9T-env9T[47], edge9T)
	if crest9T < 28 || crest9T > 35 {
		t.Fatalf("seq9 tongued crest step %d, want 28..35 (0.29..0.36 s)", crest9T)
	}
	if peak9T-env9T[47] < 0.28 {
		t.Fatalf("seq9 tongued taper peak-env@0.48s = %v, want >= 0.28", peak9T-env9T[47])
	}
	if edge9T >= -0.25 {
		t.Fatalf("seq9 tongued phraseDynEdge@0.48s = %v, want < -0.25", edge9T)
	}

	sj9 := newTestSection(t, cfg, 777)
	for i := 0; i < 8; i++ {
		sj9.BeginChord(chord, 0.8)
	}
	sj9.JoinChord(chord)
	if sj9.phraseSeq != 9 || sj9.arcMode != 0 || !sj9.lastPhraseJoined {
		t.Fatalf("arcMode0 join setup seq=%d arcMode=%d joined=%v, want 9/0/true", sj9.phraseSeq, sj9.arcMode, sj9.lastPhraseJoined)
	}
	var env9J [50]float32
	for k := 0; k < 50; k++ {
		sj9.ProcessStereo(bufL, bufR)
		env9J[k] = sj9.phraseDynEnv
	}
	if !(env9J[47] > env9J[29]) {
		t.Fatalf("seq9 join env@0.48s %v not above env@0.30s %v (slur rise lost)", env9J[47], env9J[29])
	}

	if n := testing.AllocsPerRun(20, func() { st.ProcessStereo(bufL, bufR) }); n != 0 {
		t.Fatalf("ProcessStereo allocs = %v, want 0", n)
	}
	if n := testing.AllocsPerRun(20, func() { st.BeginChord(chord, 0.8) }); n != 0 {
		t.Fatalf("BeginChord allocs = %v, want 0", n)
	}
	if n := testing.AllocsPerRun(20, func() { sj.JoinChord(chord) }); n != 0 {
		t.Fatalf("JoinChord allocs = %v, want 0", n)
	}
	if n := testing.AllocsPerRun(20, func() { st.Release(false) }); n != 0 {
		t.Fatalf("Release allocs = %v, want 0", n)
	}
}

func TestSectionV25EdgeRiseStaggerBeyondStep4(t *testing.T) {
	// The first four edge-rise values are unchanged
	// (58/42/34/27 ms, pinned by earlier tests); beyond
	// step 4 the per-figure multipliers separate figures
	// sharing the same 12-step position in later cycles.
	s := newTestSection(t, SectionConfig{Desks: 4, Spread: 0.7, CorrelationRho: 0.35}, 4242)
	wantFirst := [4]float32{58, 42, 34, 27}
	var riseStep5, riseStep8 float32
	for punch := 1; punch <= 8; punch++ {
		s.BeginChord([]int{60, 64, 67}, 0.8)
		got := s.desks[0].voice.EdgeRiseMS()
		if punch <= 4 && got != wantFirst[punch-1] {
			t.Fatalf("punch %d EdgeRiseMS=%v, want preserved %v", punch, got, wantFirst[punch-1])
		}
		switch punch {
		case 5: // arcIdx 4 (base 50), arcMode 0: 50*1.25
			riseStep5 = got
		case 8: // arcIdx 7 (base 36), arcMode 3: 36*0.78
			riseStep8 = got
		}
	}
	if !(riseStep5 > 55) {
		t.Fatalf("step5 (fig1) EdgeRiseMS=%v, want > 55 (50*1.25)", riseStep5)
	}
	if !(riseStep8 < 32 && riseStep8 >= 25) {
		t.Fatalf("step8 (fig4) EdgeRiseMS=%v, want ~28 (36*0.78)", riseStep8)
	}
	if !(riseStep5 > riseStep8+20) {
		t.Fatalf("edge-rise stagger step5=%v step8=%v too close", riseStep5, riseStep8)
	}
}
