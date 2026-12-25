//go:build !tinygo

package granular

import (
	"encoding/binary"
	"hash/fnv"
	"math"
	"math/cmplx"
	"testing"

	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

func isSubnormal64(v float64) bool {
	bits := math.Float64bits(v)
	return bits&0x7ff0000000000000 == 0 && bits&0x000fffffffffffff != 0
}

func TestStudioSourcesAndParamsValidation(t *testing.T) {
	if !StudioEnabled {
		t.Fatal("StudioEnabled must be true in native builds")
	}

	wantNames := [SourceCount]string{
		"shimmer", "choir", "glass", "warm", "air",
		"cloud", "tape_pad", "crystal", "sub_drone", "vocal_halo",
	}
	if SourceNames != wantNames {
		t.Fatalf("SourceNames = %v, want %v", SourceNames, wantNames)
	}
	for s := SourcePreset(0); s < SourceCount; s++ {
		name := s.String()
		got, ok := ParseSource(name)
		if !ok || got != s {
			t.Fatalf("ParseSource(%q) = (%v, %v), want (%v, true)", name, got, ok, s)
		}
	}
	if _, ok := ParseSource("nonexistent"); ok {
		t.Fatal("ParseSource accepted invalid preset name")
	}
	if got := SourceCount.String(); got != "unknown" {
		t.Fatalf("out-of-range SourcePreset.String() = %q, want unknown", got)
	}

	def := DefaultStudioParams()
	if !def.IsLegacy() {
		t.Fatalf("DefaultStudioParams().IsLegacy() = false: %+v", def)
	}
	if err := def.Validate(); err != nil {
		t.Fatalf("DefaultStudioParams().Validate() failed: %v", err)
	}

	validCases := []StudioParams{
		{Shimmer: 0.5},
		{Warmth: 0.6},
		{Width: 0.7},
		{Shimmer: 1, Warmth: 1, Width: 1},
	}
	for _, sp := range validCases {
		if sp.IsLegacy() {
			t.Fatalf("expected non-legacy for %+v", sp)
		}
		if err := sp.Validate(); err != nil {
			t.Fatalf("Validate(%+v) failed: %v", sp, err)
		}
	}

	badCases := []StudioParams{
		{Shimmer: -0.01},
		{Shimmer: 1.01},
		{Shimmer: math.NaN()},
		{Shimmer: math.Inf(1)},
		{Warmth: -0.01},
		{Warmth: 1.01},
		{Warmth: math.NaN()},
		{Warmth: math.Inf(-1)},
		{Width: -0.01},
		{Width: 1.01},
		{Width: math.NaN()},
		{Width: math.Inf(1)},
	}
	v, err := New(48000, DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	for i, sp := range badCases {
		if err := sp.Validate(); err == nil {
			t.Fatalf("bad case %d (%+v) unexpectedly passed Validate", i, sp)
		}
		if err := v.SetStudio(sp); err == nil {
			t.Fatalf("bad case %d (%+v) unexpectedly passed SetStudio", i, sp)
		}
	}
	if v.Studio() != DefaultStudioParams() {
		t.Fatalf("failed SetStudio mutated Studio() to %+v", v.Studio())
	}
}

// TestStudioLegacyGoldenBitIdentity verifies exact pre-change float32
// bit-identity across all 5 legacy presets and all 3 supported sample rates,
// both out-of-the-box and after enabling studio mode, reverting to legacy, and
// calling Reset().
func TestStudioLegacyGoldenBitIdentity(t *testing.T) {
	// Pinned FNV-1a 64-bit hashes captured directly from the pre-change
	// granular engine before adding studio presets and controls.
	goldens := []struct {
		rate   int
		source SourcePreset
		want   uint64
	}{
		{rate: 44100, source: SourceShimmer, want: 0x8be7f9ff4cc5e720},
		{rate: 44100, source: SourceChoir, want: 0x8aa322be229e9285},
		{rate: 44100, source: SourceGlass, want: 0x4ad17e42284d8930},
		{rate: 44100, source: SourceWarm, want: 0xf9209ac1cbd22211},
		{rate: 44100, source: SourceAir, want: 0x0d140163e5b0ff84},
		{rate: 48000, source: SourceShimmer, want: 0x898a385b98c32551},
		{rate: 48000, source: SourceChoir, want: 0x733fb88111c2990b},
		{rate: 48000, source: SourceGlass, want: 0x7509adebcb110c11},
		{rate: 48000, source: SourceWarm, want: 0x82697b60c970ac4c},
		{rate: 48000, source: SourceAir, want: 0xfcf1a375feeda50e},
		{rate: 96000, source: SourceShimmer, want: 0xfc2b3bc986f87863},
		{rate: 96000, source: SourceChoir, want: 0xcfdd36d0c9d70a3b},
		{rate: 96000, source: SourceGlass, want: 0xe1939e2d1aade063},
		{rate: 96000, source: SourceWarm, want: 0x91391cba5562d67f},
		{rate: 96000, source: SourceAir, want: 0x7fa18578e412d6d6},
	}

	runFixture := func(v *Voice, p Params) uint64 {
		_ = v.NoteOn(60, 108, false)
		h := fnv.New64a()
		var buf [8]byte
		for i := 0; i < 6400; i++ {
			if i == 600 {
				_ = v.NoteOn(67, 94, false)
			}
			if i == 1800 {
				p2 := p
				p2.Position = 0.68
				p2.Pitch = 5
				p2.Spread = 0.45
				_ = v.SetParamsTarget(p2, 0.004)
			}
			if i == 3600 {
				v.AllNotesOff()
			}
			l, r := v.NextStereo()
			binary.LittleEndian.PutUint32(buf[0:4], math.Float32bits(l))
			binary.LittleEndian.PutUint32(buf[4:8], math.Float32bits(r))
			_, _ = h.Write(buf[:])
		}
		return h.Sum64()
	}

	for _, g := range goldens {
		p := DefaultParams()
		p.Source = g.source
		p.Density = 20
		p.GrainMS = 85
		p.Position = 0.37
		p.Spray = 0.30
		p.Spread = 0.70
		p.Attack = 0.02
		p.Decay = 0.25
		p.Sustain = 0.8
		p.Release = 0.08

		// 1. Fresh default voice.
		v1, err := New(g.rate, p)
		if err != nil {
			t.Fatal(err)
		}
		if got := runFixture(v1, p); got != g.want {
			t.Fatalf("rate=%d source=%s fresh legacy hash = 0x%016x, want 0x%016x", g.rate, g.source, got, g.want)
		}

		// 2. Voice that ran full studio mode, reverted to DefaultStudioParams, and reset.
		v2, err := New(g.rate, p)
		if err != nil {
			t.Fatal(err)
		}
		if err := v2.SetStudio(StudioParams{Shimmer: 0.85, Warmth: 0.75, Width: 0.9}); err != nil {
			t.Fatal(err)
		}
		_ = v2.NoteOn(64, 110, false)
		for i := 0; i < 1500; i++ {
			v2.NextStereo()
		}
		if err := v2.SetStudio(DefaultStudioParams()); err != nil {
			t.Fatal(err)
		}
		_ = v2.SetParams(p)
		v2.Reset()
		if got := runFixture(v2, p); got != g.want {
			t.Fatalf("rate=%d source=%s reverted-studio legacy hash = 0x%016x, want 0x%016x", g.rate, g.source, got, g.want)
		}
	}
}

func TestStudioSourcesPitchAccuracyAndSeamlessWrap(t *testing.T) {
	newSources := []SourcePreset{
		SourceCloud,
		SourceTapePad,
		SourceCrystal,
		SourceSubDrone,
		SourceVocalHalo,
	}

	bank := getSourceBank()
	for _, src := range newSources {
		// Check seamless periodic wrap and near-zero buffer DC offset.
		buf := &bank.sources[src]
		var sum float64
		for i := 0; i < sourceSamples; i++ {
			sum += float64(buf[i])
		}
		dc := math.Abs(sum / float64(sourceSamples))
		if dc > 1e-5 {
			t.Fatalf("source %s buffer DC too high: %.3e", src, dc)
		}
		seamJump := math.Abs(float64(buf[0] - buf[sourceSamples-1]))
		if seamJump > 0.15 {
			t.Fatalf("source %s has wrap seam discontinuity: %.4f", src, seamJump)
		}

		// Pitch accuracy within <= 4 cents across all 3 sample rates and 3 octaves.
		for _, rate := range tuningRates {
			for _, note := range []uint8{57, 69, 81} {
				got := renderFundamental(t, rate, note, src)
				nominal := 440.0 * math.Pow(2, float64(int(note)-69)/12.0)
				cents := 1200.0 * math.Log2(got/nominal)
				t.Logf("rate=%d source=%s note=%d: %.3f Hz (%+.2f cents)", rate, src, note, got, cents)
				if math.Abs(cents) > 4.0 {
					t.Errorf("rate=%d source=%s note=%d: %.2f cents off (%.3f Hz, want %.3f Hz)", rate, src, note, cents, got, nominal)
				}
			}
		}
	}
}

func spectralCentroidsHz(x []float64, rate float64) (magCentroid, powCentroid float64) {
	n := len(x)
	a := make([]complex128, n)
	for i, s := range x {
		w := 0.5 * (1.0 - math.Cos(2*math.Pi*float64(i)/float64(n-1)))
		a[i] = complex(s*w, 0)
	}
	fftInPlace(a)
	bin := rate / float64(n)
	var mNum, mDen, pNum, pDen float64
	for k := 1; k < n/2; k++ {
		f := float64(k) * bin
		m := cmplx.Abs(a[k])
		p := m * m
		mNum += f * m
		mDen += m
		pNum += f * p
		pDen += p
	}
	if mDen > 0 {
		magCentroid = mNum / mDen
	}
	if pDen > 0 {
		powCentroid = pNum / pDen
	}
	return magCentroid, powCentroid
}

func TestStudioSourcesDistinctSpectralCentroids(t *testing.T) {
	const rate = 48000
	const fftN = 1 << 15
	newSources := []SourcePreset{
		SourceSubDrone,
		SourceTapePad,
		SourceCloud,
		SourceVocalHalo,
		SourceCrystal,
	}
	magC := make(map[SourcePreset]float64, len(newSources))
	powC := make(map[SourcePreset]float64, len(newSources))
	for _, src := range newSources {
		p := DefaultParams()
		p.Source = src
		p.Density = 18
		p.GrainMS = 120
		p.Spray = 0.2
		p.Spread = 0
		p.Attack = 0.005
		p.Sustain = 1.0
		v, err := New(rate, p)
		if err != nil {
			t.Fatal(err)
		}
		_ = v.NoteOn(69, 110, false) // A4 = 440 Hz
		// Warm up past attack.
		for i := 0; i < 4096; i++ {
			v.NextStereo()
		}
		x := make([]float64, fftN)
		for i := 0; i < fftN; i++ {
			l, _ := v.NextStereo()
			x[i] = float64(l)
		}
		mc, pc := spectralCentroidsHz(x, rate)
		magC[src] = mc
		powC[src] = pc
		t.Logf("source %-10s powerCentroid = %.1f Hz (%.2fx f0) | magCentroid = %.1f Hz (%.2fx f0)",
			src, pc, pc/440.0, mc, mc/440.0)
	}

	// Verify clear monotonic progression and pairwise distinction in power
	// centroid across all 5 sources: sub_drone < tape_pad < cloud < vocal_halo < crystal.
	for i := 1; i < len(newSources); i++ {
		lo := newSources[i-1]
		hi := newSources[i]
		if powC[hi] <= powC[lo]*1.18 {
			t.Fatalf("expected %s power centroid (%.1f Hz) to be distinctly brighter than %s (%.1f Hz)",
				hi, powC[hi], lo, powC[lo])
		}
	}
	// Also verify every pair of sources is separated in magnitude centroid.
	for i := 0; i < len(newSources); i++ {
		for j := i + 1; j < len(newSources); j++ {
			a, b := newSources[i], newSources[j]
			ratio := math.Max(magC[a], magC[b]) / math.Max(1e-9, math.Min(magC[a], magC[b]))
			if ratio < 1.12 {
				t.Fatalf("sources %s (%.1f Hz) and %s (%.1f Hz) mag centroids too close (ratio=%.3f)",
					a, magC[a], b, magC[b], ratio)
			}
		}
	}
}

func bandEnergy(x []float64, rate, loHz, hiHz float64) float64 {
	n := len(x)
	a := make([]complex128, n)
	for i, s := range x {
		w := 0.5 * (1.0 - math.Cos(2*math.Pi*float64(i)/float64(n-1)))
		a[i] = complex(s*w, 0)
	}
	fftInPlace(a)
	bin := rate / float64(n)
	lo := int(math.Floor(loHz / bin))
	hi := int(math.Ceil(hiHz / bin))
	if lo < 1 {
		lo = 1
	}
	if hi >= n/2 {
		hi = n/2 - 1
	}
	var sum float64
	for k := lo; k <= hi; k++ {
		m := cmplx.Abs(a[k])
		sum += m * m
	}
	return sum
}

func TestStudioShimmerIncreasesOctaveAboveEnergy(t *testing.T) {
	const rate = 48000
	const fftN = 1 << 15
	measureOctaveRatio := func(shimmer float64) (octRatio, octEnergy float64) {
		p := DefaultParams()
		p.Source = SourceSubDrone // clean fundamental-dominant source so +12 st energy stands out cleanly
		p.Density = 18
		p.GrainMS = 110
		p.Spray = 0.25
		p.Spread = 0
		p.Attack = 0.005
		p.Sustain = 1.0
		v, err := New(rate, p)
		if err != nil {
			t.Fatal(err)
		}
		if err := v.SetStudio(StudioParams{Shimmer: shimmer}); err != nil {
			t.Fatal(err)
		}
		_ = v.NoteOn(69, 110, false) // A4 = 440 Hz -> octave above = 880 Hz
		for i := 0; i < 6000; i++ {
			v.NextStereo()
		}
		x := make([]float64, fftN)
		for i := 0; i < fftN; i++ {
			l, r := v.NextStereo()
			x[i] = 0.5 * float64(l+r)
		}
		fundE := bandEnergy(x, rate, 410, 470)
		octE := bandEnergy(x, rate, 840, 920)
		return octE / math.Max(1e-12, fundE), octE
	}

	r0, e0 := measureOctaveRatio(0.0)
	rMid, eMid := measureOctaveRatio(0.5)
	rFull, eFull := measureOctaveRatio(1.0)
	t.Logf("Shimmer octave/fund energy ratio: 0.0=%.4f (E=%.1f) | 0.5=%.4f (E=%.1f) | 1.0=%.4f (E=%.1f)",
		r0, e0, rMid, eMid, rFull, eFull)

	if rMid <= r0*1.6 {
		t.Fatalf("Shimmer=0.5 did not measurably raise +12 st energy: r0=%.4f rMid=%.4f", r0, rMid)
	}
	if rFull <= rMid*1.6 {
		t.Fatalf("Shimmer=1.0 did not further raise +12 st energy over 0.5: rMid=%.4f rFull=%.4f", rMid, rFull)
	}
}

func TestStudioWidthStereoDispersionAndMonoIdentityAtZero(t *testing.T) {
	const rate = 48000
	measureSideMid := func(spread, width, shimmer, warmth float64) (sideMidRatio, maxLRDiff float64) {
		p := DefaultParams()
		p.Source = SourceCloud
		p.Density = 20
		p.GrainMS = 95
		p.Spray = 0.3
		p.Spread = spread
		p.Attack = 0.01
		p.Sustain = 1.0
		v, err := New(rate, p)
		if err != nil {
			t.Fatal(err)
		}
		if err := v.SetStudio(StudioParams{Shimmer: shimmer, Warmth: warmth, Width: width}); err != nil {
			t.Fatal(err)
		}
		_ = v.NoteOn(60, 105, false)
		_ = v.NoteOn(67, 95, false)
		var midSq, sideSq float64
		for i := 0; i < 16000; i++ {
			l, r := v.NextStereo()
			d := math.Abs(float64(l - r))
			if d > maxLRDiff {
				maxLRDiff = d
			}
			if i >= 2000 {
				m := 0.5 * float64(l+r)
				s := 0.5 * float64(l-r)
				midSq += m * m
				sideSq += s * s
			}
		}
		return math.Sqrt(sideSq / math.Max(1e-12, midSq)), maxLRDiff
	}

	// Width=0 with Spread=0 stays exact mono-identical (even with Shimmer & Warmth active!).
	smMonoLegacy, diffMonoLegacy := measureSideMid(0, 0, 0, 0)
	smMonoStudio, diffMonoStudio := measureSideMid(0, 0, 0.7, 0.7)
	if diffMonoLegacy != 0 || smMonoLegacy != 0 {
		t.Fatalf("Spread=0 Width=0 legacy not mono-identical: sm=%g maxDiff=%g", smMonoLegacy, diffMonoLegacy)
	}
	if diffMonoStudio != 0 || smMonoStudio != 0 {
		t.Fatalf("Spread=0 Width=0 studio (Shimmer+Warmth) not mono-identical: sm=%g maxDiff=%g", smMonoStudio, diffMonoStudio)
	}

	// Width increases stereo Side/Mid ratio monotonically on both Spread=0 and default Spread=0.65.
	smW05, _ := measureSideMid(0, 0.5, 0, 0)
	smW10, _ := measureSideMid(0, 1.0, 0, 0)
	t.Logf("Spread=0 Side/Mid ratio: Width=0 -> %.4f | Width=0.5 -> %.4f | Width=1.0 -> %.4f", smMonoLegacy, smW05, smW10)
	if smW05 < 0.25 || smW10 <= smW05*1.25 {
		t.Fatalf("Width did not widen mono patch smoothly: w0=%.4f w0.5=%.4f w1.0=%.4f", smMonoLegacy, smW05, smW10)
	}

	smDef0, _ := measureSideMid(0.65, 0.0, 0, 0)
	smDef05, _ := measureSideMid(0.65, 0.5, 0, 0)
	smDef10, _ := measureSideMid(0.65, 1.0, 0, 0)
	t.Logf("Spread=0.65 Side/Mid ratio: Width=0 -> %.4f | Width=0.5 -> %.4f | Width=1.0 -> %.4f", smDef0, smDef05, smDef10)
	if smDef05 <= smDef0*1.20 || smDef10 <= smDef05*1.15 {
		t.Fatalf("Width did not widen stereo patch smoothly: w0=%.4f w0.5=%.4f w1.0=%.4f", smDef0, smDef05, smDef10)
	}
}

func TestStudioShimmerWidthLRBalance(t *testing.T) {
	const rate = 48000
	const fftN = 1 << 15
	cases := []struct {
		name    string
		src     SourcePreset
		spread  float64
		shimmer float64
		width   float64
	}{
		{"sub_drone spread=0 shim=1 width=1", SourceSubDrone, 0.0, 1.0, 1.0},
		{"sub_drone spread=0.65 shim=1 width=1", SourceSubDrone, 0.65, 1.0, 1.0},
		{"sub_drone spread=0 shim=0.8 width=0.8", SourceSubDrone, 0.0, 0.8, 0.8},
		{"cloud spread=0.65 shim=1 width=0.9", SourceCloud, 0.65, 1.0, 0.9},
		{"crystal spread=0.5 shim=0.6 width=1", SourceCrystal, 0.5, 0.6, 1.0},
	}

	for _, tc := range cases {
		p := DefaultParams()
		p.Source = tc.src
		p.Density = 24
		p.GrainMS = 100
		p.Spray = 0.25
		p.Spread = tc.spread
		p.Attack = 0.005
		p.Sustain = 1.0
		v, err := New(rate, p)
		if err != nil {
			t.Fatal(err)
		}
		if err := v.SetStudio(StudioParams{Shimmer: tc.shimmer, Width: tc.width}); err != nil {
			t.Fatal(err)
		}
		_ = v.NoteOn(69, 110, false) // A4 = 440 Hz, shimmer = 880 Hz
		for i := 0; i < 8000; i++ {
			v.NextStereo()
		}
		bufL := make([]float64, fftN)
		bufR := make([]float64, fftN)
		var sqL, sqR float64
		for i := 0; i < fftN; i++ {
			l, r := v.NextStereo()
			fl, fr := float64(l), float64(r)
			bufL[i], bufR[i] = fl, fr
			sqL += fl * fl
			sqR += fr * fr
		}
		rmsDB := 10 * math.Log10(math.Max(1e-18, sqL)/math.Max(1e-18, sqR))
		fundL := bandEnergy(bufL, rate, 410, 470)
		fundR := bandEnergy(bufR, rate, 410, 470)
		fundDB := 10 * math.Log10(math.Max(1e-18, fundL)/math.Max(1e-18, fundR))
		octL := bandEnergy(bufL, rate, 840, 920)
		octR := bandEnergy(bufR, rate, 840, 920)
		octDB := 10 * math.Log10(math.Max(1e-18, octL)/math.Max(1e-18, octR))

		t.Logf("%-38s L/R balance: total=%+.2fdB fund=%+.2fdB oct(+12)=%+.2fdB", tc.name, rmsDB, fundDB, octDB)
		if math.Abs(rmsDB) > 1.8 {
			t.Fatalf("%s total L/R imbalance %+.2f dB exceeds 1.8 dB", tc.name, rmsDB)
		}
		if math.Abs(fundDB) > 2.0 {
			t.Fatalf("%s fundamental L/R imbalance %+.2f dB exceeds 2.0 dB", tc.name, fundDB)
		}
		if math.Abs(octDB) > 2.2 {
			t.Fatalf("%s octave(+12) L/R imbalance %+.2f dB exceeds 2.2 dB", tc.name, octDB)
		}
	}
}

func TestStudioWarmthHarmonicsLowMidAndNegligibleDC(t *testing.T) {
	const rate = 48000
	const fftN = 1 << 15
	measure := func(warmth float64) (h1E, h2E, h3E, dc, rms float64) {
		p := DefaultParams()
		p.Source = SourceSubDrone
		p.Density = 16
		p.GrainMS = 120
		p.Spray = 0
		p.Spread = 0
		p.Attack = 0.005
		p.Sustain = 1.0
		p.Gain = 1.4
		v, err := New(rate, p)
		if err != nil {
			t.Fatal(err)
		}
		// Install a pure 240 Hz sine external buffer to measure Warmth harmonics
		// and DC rejection cleanly with zero source-harmonic ambiguity.
		buf := make([]float32, 4800)
		for i := range buf {
			buf[i] = float32(0.55 * math.Sin(2*math.Pi*240.0*float64(i)/rate))
		}
		if err := v.SetBuffer(buf, nil, rate, 60); err != nil {
			t.Fatal(err)
		}
		if err := v.SetStudio(StudioParams{Warmth: warmth}); err != nil {
			t.Fatal(err)
		}
		_ = v.NoteOn(60, 120, false)
		// Warm up past DC blocker transient.
		for i := 0; i < 24000; i++ {
			v.NextStereo()
		}
		x := make([]float64, fftN)
		var dcSum, sumSq float64
		const dcN = 24000 // exact 120 cycles of 240 Hz at 48 kHz
		for i := 0; i < fftN; i++ {
			l, _ := v.NextStereo()
			s := float64(l)
			x[i] = s
			if i < dcN {
				dcSum += s
			}
			sumSq += s * s
		}
		h1E = bandEnergy(x, rate, 220, 260)
		h2E = bandEnergy(x, rate, 460, 500)
		h3E = bandEnergy(x, rate, 700, 740)
		dc = math.Abs(dcSum / dcN)
		rms = math.Sqrt(sumSq / fftN)
		return
	}

	c1, c2, _, cDC, cRMS := measure(0.0)
	w1, w2, w3, wDC, wRMS := measure(1.0)
	cH2DB := 10 * math.Log10(math.Max(1e-18, c2)/c1)
	wH2DB := 10 * math.Log10(math.Max(1e-18, w2)/w1)
	wH3DB := 10 * math.Log10(math.Max(1e-18, w3)/w1)
	lowMidLiftDB := 10 * math.Log10(w1/c1)

	t.Logf("240Hz Warmth=0: H2=%.1fdBc DC=%.2e RMS=%.4f | Warmth=1: H2=%.1fdBc H3=%.1fdBc lowMidLift=%+.2fdB DC=%.2e RMS=%.4f",
		cH2DB, cDC, cRMS, wH2DB, wH3DB, lowMidLiftDB, wDC, wRMS)

	if wH2DB < -34 || wH2DB > -16 {
		t.Fatalf("Warmth=1.0 2nd harmonic out of musical range [-34, -16] dBc: %.1f dBc", wH2DB)
	}
	if wH2DB <= cH2DB+20 {
		t.Fatalf("Warmth=1.0 did not add clean 2nd-harmonic warmth: clean=%.1f warm=%.1f dBc", cH2DB, wH2DB)
	}
	if lowMidLiftDB < 1.2 || lowMidLiftDB > 4.0 {
		t.Fatalf("Warmth=1.0 low-mid fullness lift out of expected range [+1.2, +4.0] dB: %+.2f dB", lowMidLiftDB)
	}
	if wDC > 2e-4 {
		t.Fatalf("Warmth=1.0 DC offset too high: %.3e (want <= 2e-4)", wDC)
	}

	// Verify 15 Hz DC blocker suppresses an explicit +0.15 DC offset in input audio.
	biasBuf := make([]float32, 4800)
	for i := range biasBuf {
		biasBuf[i] = float32(0.15 + 0.35*math.Sin(2*math.Pi*240.0*float64(i)/rate))
	}
	pBias := DefaultParams()
	pBias.Density = 16
	pBias.GrainMS = 120
	pBias.Spray = 0
	pBias.Spread = 0
	pBias.Attack = 0.005
	pBias.Sustain = 1.0
	vb, _ := New(rate, pBias)
	_ = vb.SetBuffer(biasBuf, nil, rate, 60)
	_ = vb.SetStudio(StudioParams{Warmth: 0.6})
	_ = vb.NoteOn(60, 120, false)
	for i := 0; i < 24000; i++ {
		vb.NextStereo()
	}
	var dcBiasSum float64
	for i := 0; i < 24000; i++ {
		l, _ := vb.NextStereo()
		dcBiasSum += float64(l)
	}
	dcBias := math.Abs(dcBiasSum / 24000.0)
	t.Logf("Explicit +0.15 DC-biased buffer after Warmth=0.6 15Hz DC blocker: DC=%.2e", dcBias)
	if dcBias > 5e-4 {
		t.Fatalf("15Hz DC blocker failed to strip DC bias: %.3e", dcBias)
	}
}

func TestStudioUpperRegisterAliasingClean(t *testing.T) {
	// Verify full-spectrum alias cleanliness (<= -48 dB) across all 5 new studio
	// sources at 44.1 and 48 kHz for upper-register notes (E6, A6, and A5+12st)
	// with full studio Shimmer=1, Warmth=1, Width=0.75.
	const fftN = 1 << 15
	type regCase struct {
		label string
		note  uint8
		pitch float64
		f0    float64
	}
	regCases := []regCase{
		{"A5", 81, 0, 880.0},
		{"E6", 88, 0, 440.0 * math.Pow(2, 19.0/12.0)},
		{"A6", 93, 0, 1760.0},
		{"A5+12st", 81, 12, 1760.0},
	}

	for _, rate := range []int{44100, 48000} {
		nyq := float64(rate) * 0.5
		bin := float64(rate) / float64(fftN)
		for _, src := range []SourcePreset{SourceCloud, SourceTapePad, SourceCrystal, SourceSubDrone, SourceVocalHalo} {
			for _, rc := range regCases {
				p := DefaultParams()
				p.Source = src
				p.Density = 16
				p.GrainMS = 120
				p.Spray = 0
				p.Spread = 0
				p.Pitch = rc.pitch
				p.Attack = 0.005
				p.Sustain = 1.0
				v, err := New(rate, p)
				if err != nil {
					t.Fatal(err)
				}
				if err := v.SetStudio(StudioParams{Shimmer: 1.0, Warmth: 1.0, Width: 0.75}); err != nil {
					t.Fatal(err)
				}
				_ = v.NoteOn(rc.note, 110, false)
				for i := 0; i < 8000; i++ {
					v.NextStereo()
				}
				x := make([]float64, fftN)
				for i := 0; i < fftN; i++ {
					l, r := v.NextStereo()
					x[i] = 0.5 * float64(l+r)
				}
				a := make([]complex128, fftN)
				for i, s := range x {
					w := 0.5 * (1.0 - math.Cos(2*math.Pi*float64(i)/float64(fftN-1)))
					a[i] = complex(s*w, 0)
				}
				fftInPlace(a)

				// Classify every bin in [100 Hz .. nyq-100 Hz] as harmonic
				// (within +-60 Hz of k*f0) or non-harmonic (alias/spur).
				var peakFund, peakSpur, peakSpurHz, harmPow, nonHarmPow float64
				for k := int(100 / bin); k <= int((nyq-100)/bin); k++ {
					f := float64(k) * bin
					m := cmplx.Abs(a[k])
					if math.Abs(f-rc.f0) <= 60 {
						if m > peakFund {
							peakFund = m
						}
					}
					nearestH := math.Round(f / rc.f0)
					isHarm := nearestH >= 1 && math.Abs(f-nearestH*rc.f0) <= 60
					if isHarm {
						harmPow += m * m
					} else {
						nonHarmPow += m * m
						if m > peakSpur {
							peakSpur = m
							peakSpurHz = f
						}
					}
				}
				spurDB := 20 * math.Log10(math.Max(1e-12, peakSpur)/math.Max(1e-12, peakFund))
				nonHarmDB := 10 * math.Log10(math.Max(1e-18, nonHarmPow)/math.Max(1e-18, harmPow))
				t.Logf("rate=%d %-7s source=%-10s maxSpur=%.1fdBc@%.0fHz nonHarm/Harm=%.1fdB",
					rate, rc.label, src, spurDB, peakSpurHz, nonHarmDB)
				if spurDB > -48.0 {
					t.Fatalf("rate=%d %s source=%s full-spectrum spur %.1f dBc @ %.0f Hz exceeds -48 dBc",
						rate, rc.label, src, spurDB, peakSpurHz)
				}
				if nonHarmDB > -48.0 {
					t.Fatalf("rate=%d %s source=%s nonHarm/Harm %.1f dB exceeds -48 dB",
						rate, rc.label, src, nonHarmDB)
				}
			}
		}
	}

	// Direct 15 kHz external sine stress test with Warmth=1.0 to prove
	// band-limited saturation does not alias 2*15kHz -> 18kHz or 3*15kHz -> 3kHz.
	const rate = 48000
	buf := make([]float32, 4800)
	for i := range buf {
		buf[i] = float32(0.45 * math.Sin(2*math.Pi*15000.0*float64(i)/rate))
	}
	p := DefaultParams()
	p.Density = 12
	p.GrainMS = 160
	p.Spray = 0
	p.Spread = 0
	p.Attack = 0.002
	p.Sustain = 1.0
	v, _ := New(rate, p)
	_ = v.SetBuffer(buf, nil, rate, 69)
	_ = v.SetStudio(StudioParams{Warmth: 1.0})
	_ = v.NoteOn(69, 120, false)
	for i := 0; i < 8000; i++ {
		v.NextStereo()
	}
	x := make([]float64, fftN)
	for i := 0; i < fftN; i++ {
		l, _ := v.NextStereo()
		x[i] = float64(l)
	}
	fund15k := bandEnergy(x, rate, 14800, 15200)
	alias18k := bandEnergy(x, rate, 17800, 18200)
	alias3k := bandEnergy(x, rate, 2800, 3200)
	a2DB := 10 * math.Log10(math.Max(1e-18, alias18k)/fund15k)
	a3DB := 10 * math.Log10(math.Max(1e-18, alias3k)/fund15k)
	t.Logf("15kHz Warmth=1.0 alias check: 2nd(18kHz)=%.1fdBc 3rd(3kHz)=%.1fdBc", a2DB, a3DB)
	if a2DB > -48.0 || a3DB > -55.0 {
		t.Fatalf("15kHz Warmth=1.0 aliasing too high: 18kHz=%.1fdBc 3rd(3kHz)=%.1fdBc", a2DB, a3DB)
	}
}

func TestStudioLiveTransitionsClickFree(t *testing.T) {
	const rate = 48000
	p := DefaultParams()
	p.Source = SourceCloud
	p.Density = 20
	p.GrainMS = 100
	p.Attack = 0.01
	p.Sustain = 0.9
	v, err := New(rate, p)
	if err != nil {
		t.Fatal(err)
	}
	_ = v.NoteOn(60, 110, false)
	_ = v.NoteOn(67, 100, false)

	stages := []struct {
		src    SourcePreset
		gain   float64
		studio StudioParams
	}{
		{SourceCloud, 0.8, DefaultStudioParams()},
		{SourceCloud, 0.8, StudioParams{Shimmer: 0.9, Warmth: 0.8, Width: 0.9}},
		{SourceTapePad, 1.3, StudioParams{Shimmer: 0.2, Warmth: 1.0, Width: 0.4}},
		{SourceCrystal, 0.5, StudioParams{Shimmer: 1.0, Warmth: 0.0, Width: 1.0}},
		{SourceVocalHalo, 1.0, StudioParams{Shimmer: 0.5, Warmth: 0.6, Width: 0.7}},
		{SourceSubDrone, 0.8, DefaultStudioParams()},
	}

	var prevL, prevR, maxJump float64
	frame := 0
	for idx, st := range stages {
		pNext := p
		pNext.Source = st.src
		pNext.Gain = st.gain
		if err := v.SetParams(pNext); err != nil {
			t.Fatalf("stage %d SetParams: %v", idx, err)
		}
		if err := v.SetStudio(st.studio); err != nil {
			t.Fatalf("stage %d SetStudio: %v", idx, err)
		}
		if idx == 1 {
			// Verify live legacy -> studio glides smoothly rather than snapping.
			if v.studio.shimmer != 0 || v.studio.warmth != 0 || v.studio.width != 0 {
				t.Fatalf("live legacy->studio snapped instead of smoothing: %+v", v.studio)
			}
		}
		if v.Studio() != st.studio {
			t.Fatalf("stage %d Studio()=%+v, want %+v", idx, v.Studio(), st.studio)
		}
		for i := 0; i < 2400; i++ {
			l, r := v.NextStereo()
			if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
				t.Fatalf("stage %d frame %d non-finite (%v,%v)", idx, i, l, r)
			}
			if frame > 0 {
				jl := math.Abs(float64(l) - prevL)
				jr := math.Abs(float64(r) - prevR)
				if jl > maxJump {
					maxJump = jl
				}
				if jr > maxJump {
					maxJump = jr
				}
			}
			prevL, prevR = float64(l), float64(r)
			frame++
		}
	}
	// After stage 5 (DefaultStudioParams), continue sustaining long enough for
	// the 12 ms retiring glide to complete and auto-disable studio mode.
	for i := 0; i < 9600; i++ {
		v.NextStereo()
	}
	if v.studioActive() {
		t.Fatal("live studio -> legacy bypass did not cleanly retire after fade-out")
	}
	t.Logf("live SetStudio/SetParams transitions max sample-to-sample jump = %.4f", maxJump)
	if maxJump > 0.25 {
		t.Fatalf("live studio/param transitions clicked: maxJump=%.4f", maxJump)
	}
}

func TestStudioPostReleaseTailZeroSubnormals(t *testing.T) {
	checkStates := func(t *testing.T, v *Voice, rate, f int) {
		t.Helper()
		s := &v.studio
		checks := []struct {
			name string
			val  float64
		}{
			{"shimmer", s.shimmer},
			{"warmth", s.warmth},
			{"width", s.width},
			{"shimHP.z1[0]", s.shimHP.z1[0]},
			{"shimHP.z1[1]", s.shimHP.z1[1]},
			{"shimLP.z1[0]", s.shimLP.z1[0]},
			{"shimLP.z1[1]", s.shimLP.z1[1]},
			{"shimLP.z2[0]", s.shimLP.z2[0]},
			{"shimLP.z2[1]", s.shimLP.z2[1]},
			{"warmBPF.z1[0]", s.warmBPF.z1[0]},
			{"warmBPF.z1[1]", s.warmBPF.z1[1]},
			{"warmBPF.z2[0]", s.warmBPF.z2[0]},
			{"warmBPF.z2[1]", s.warmBPF.z2[1]},
			{"satLP.z1[0]", s.satLP.z1[0]},
			{"satLP.z1[1]", s.satLP.z1[1]},
			{"satLP.z2[0]", s.satLP.z2[0]},
			{"satLP.z2[1]", s.satLP.z2[1]},
			{"dcEst[0]", s.dcEst[0]},
			{"dcEst[1]", s.dcEst[1]},
		}
		for _, c := range checks {
			if isSubnormal64(c.val) {
				t.Fatalf("rate=%d frame=%d float64 subnormal in %s = %g", rate, f, c.name, c.val)
			}
		}
		for name, h := range map[string]*studioHilbert4{"hilbL": &s.hilbL, "hilbR": &s.hilbR, "hilbMid": &s.hilbMid} {
			if isSubnormal64(h.delay1) {
				t.Fatalf("rate=%d frame=%d float64 subnormal in %s.delay1", rate, f, name)
			}
			for i := 0; i < 4; i++ {
				if isSubnormal64(h.x1[i]) || isSubnormal64(h.x2[i]) || isSubnormal64(h.y1[i]) || isSubnormal64(h.y2[i]) {
					t.Fatalf("rate=%d frame=%d float64 subnormal in %s[%d]", rate, f, name, i)
				}
			}
		}
	}

	for _, rate := range tuningRates {
		for _, keepFullOn := range []bool{false, true} {
			p := DefaultParams()
			p.Source = SourceVocalHalo
			p.Density = 24
			p.GrainMS = 90
			p.Attack = 0.005
			p.Release = 0.08
			v, err := New(rate, p)
			if err != nil {
				t.Fatal(err)
			}
			if err := v.SetStudio(StudioParams{Shimmer: 0.9, Warmth: 1.0, Width: 0.9}); err != nil {
				t.Fatal(err)
			}
			_ = v.NoteOn(60, 115, false)
			_ = v.NoteOn(67, 105, false)

			// Play 0.25 s, then release and verify an 8.5 s post-release tail
			// (crossing even the 15 Hz DC estimator's float64 subnormal boundary)
			// has zero float32 AND zero float64 subnormals.
			holdFrames := rate / 4
			tailFrames := (rate * 17) / 2
			for f := 0; f < holdFrames+tailFrames; f++ {
				if f == holdFrames {
					v.AllNotesOff()
					if !keepFullOn {
						if err := v.SetStudio(StudioParams{Shimmer: 0.05, Warmth: 0, Width: 0}); err != nil {
							t.Fatal(err)
						}
					}
				}
				l, r := v.NextStereo()
				if math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
					t.Fatalf("rate=%d fullOn=%v frame=%d non-finite (%v,%v)", rate, keepFullOn, f, l, r)
				}
				if subnormal.Enabled && (subnormal.Is(l) || subnormal.Is(r)) {
					t.Fatalf("rate=%d fullOn=%v frame=%d emitted float32 subnormal (%g, %g)", rate, keepFullOn, f, l, r)
				}
				if subnormal.Enabled && v.flushCount == 0 {
					checkStates(t, v, rate, f)
				}
			}
			if v.Fault() {
				t.Fatalf("rate=%d fullOn=%v voice faulted", rate, keepFullOn)
			}
		}
	}
}

func TestStudioResetBitIdentityAndZeroAllocs(t *testing.T) {
	sp := StudioParams{Shimmer: 0.75, Warmth: 0.65, Width: 0.85}
	for _, rate := range tuningRates {
		p := DefaultParams()
		p.Source = SourceCrystal
		p.Density = 24
		p.GrainMS = 85
		p.Spray = 0.35
		p.Spread = 0.6
		p.Release = 0.08
		v, err := New(rate, p)
		if err != nil {
			t.Fatal(err)
		}
		if err := v.SetStudio(sp); err != nil {
			t.Fatal(err)
		}

		render := func() [8192]float32 {
			var out [8192]float32
			_ = v.NoteOn(60, 110, false)
			_ = v.NoteOn(67, 96, false)
			for i := 0; i < 4096; i++ {
				if i == 2400 {
					v.AllNotesOff()
				}
				l, r := v.NextStereo()
				out[i*2], out[i*2+1] = l, r
			}
			return out
		}

		first := render()
		// Pollute state with extra audio and different studio params, then restore + Reset().
		_ = v.SetStudio(StudioParams{Shimmer: 0.2, Warmth: 1.0, Width: 0.1})
		_ = v.NoteOn(72, 120, false)
		for i := 0; i < 2000; i++ {
			v.NextStereo()
		}
		if err := v.SetStudio(sp); err != nil {
			t.Fatal(err)
		}
		v.Reset()
		second := render()
		for i := range first {
			if math.Float32bits(first[i]) != math.Float32bits(second[i]) {
				t.Fatalf("rate=%d Reset() mismatch at sample %d: %x vs %x",
					rate, i, math.Float32bits(first[i]), math.Float32bits(second[i]))
			}
		}

		// Zero allocations on studio render and control paths.
		v.Reset()
		_ = v.NoteOn(60, 105, false)
		_ = v.NoteOn(67, 95, false)
		for i := 0; i < 2048; i++ {
			v.NextStereo()
		}
		if a := testing.AllocsPerRun(1000, func() { v.NextStereo() }); a != 0 {
			t.Fatalf("rate=%d studio NextStereo allocated %v/op", rate, a)
		}
		if a := testing.AllocsPerRun(500, func() { _ = v.SetStudio(sp) }); a != 0 {
			t.Fatalf("rate=%d SetStudio allocated %v/op", rate, a)
		}
		if a := testing.AllocsPerRun(500, func() { v.Reset() }); a != 0 {
			t.Fatalf("rate=%d studio Reset allocated %v/op", rate, a)
		}
	}
}
