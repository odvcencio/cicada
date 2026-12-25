//go:build !tinygo

package pro

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
	"m31labs.dev/cicada/kernel/dsp/subnormal/subnormaltest"
)

func renderStudioLimiter(t *testing.T, rate int, p LimiterParams, sp LimiterStudioParams, left, right []float32) ([]float32, []float32, float64) {
	t.Helper()
	l, err := NewLimiter(rate, p)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.SetStudio(sp); err != nil {
		t.Fatal(err)
	}
	outL := make([]float32, len(left)+l.LatencyFrames())
	outR := make([]float32, len(left)+l.LatencyFrames())
	maxGR := 0.0
	for i := range outL {
		var a, b float32
		if i < len(left) {
			a, b = left[i], right[i]
		}
		outL[i], outR[i] = l.Process(a, b)
		if !finite(float64(outL[i])) || !finite(float64(outR[i])) {
			t.Fatalf("rate=%d mode=%s frame=%d nonfinite (%g,%g)", rate, sp.Mode, i, outL[i], outR[i])
		}
		if subnormal.Enabled && (subnormal.Is(outL[i]) || subnormal.Is(outR[i])) {
			t.Fatalf("rate=%d mode=%s frame=%d subnormal (%g,%g)", rate, sp.Mode, i, outL[i], outR[i])
		}
		gr := l.GainReductionDB()
		if !finite(gr) {
			t.Fatalf("rate=%d mode=%s frame=%d nonfinite GR=%g", rate, sp.Mode, i, gr)
		}
		if gr > maxGR {
			maxGR = gr
		}
	}
	if l.Fault() {
		t.Fatalf("rate=%d mode=%s limiter faulted on finite test signal", rate, sp.Mode)
	}
	return outL, outR, maxGR
}

func TestLimiterStudioEnumsAndValidation(t *testing.T) {
	if !LimiterStudioEnabled {
		t.Fatal("LimiterStudioEnabled should be true in native builds")
	}
	wantNames := [LimiterModeCount]string{"legacy", "transparent", "punch", "analog"}
	if LimiterModeNames != wantNames {
		t.Fatalf("LimiterModeNames = %v, want %v", LimiterModeNames, wantNames)
	}
	for m := LimiterMode(0); m < LimiterModeCount; m++ {
		name := m.String()
		got, ok := ParseLimiterMode(name)
		if !ok || got != m {
			t.Fatalf("ParseLimiterMode(%q) = (%v, %v), want (%v, true)", name, got, ok, m)
		}
	}
	if _, ok := ParseLimiterMode("invalid"); ok {
		t.Fatal("ParseLimiterMode accepted invalid name")
	}
	if got := LimiterModeCount.String(); got != "unknown" {
		t.Fatalf("out-of-range mode String() = %q, want unknown", got)
	}

	def := DefaultLimiterStudioParams()
	if !def.IsLegacy() {
		t.Fatalf("DefaultLimiterStudioParams().IsLegacy() = false: %+v", def)
	}
	if err := def.Validate(); err != nil {
		t.Fatalf("DefaultLimiterStudioParams().Validate() = %v", err)
	}

	nonLegacy := []LimiterStudioParams{
		{Mode: LimiterTransparent, Clip: 0, Link: 1},
		{Mode: LimiterPunch, Clip: 0, Link: 1},
		{Mode: LimiterAnalog, Clip: 0, Link: 1},
		{Mode: LimiterLegacy, Clip: 0.35, Link: 1},
		{Mode: LimiterLegacy, Clip: 0, Link: 0.5},
		{Mode: LimiterLegacy, Clip: 0, Link: 0},
		{Mode: LimiterPunch, Clip: 1, Link: 0},
		{Mode: LimiterAnalog, Clip: 0.75, Link: 0.5},
	}
	for _, p := range nonLegacy {
		if p.IsLegacy() {
			t.Fatalf("expected non-legacy for %+v", p)
		}
		if err := p.Validate(); err != nil {
			t.Fatalf("unexpected validation error for %+v: %v", p, err)
		}
	}

	bad := []LimiterStudioParams{
		{Mode: LimiterModeCount, Link: 1},
		{Mode: LimiterTransparent, Clip: -0.01, Link: 1},
		{Mode: LimiterTransparent, Clip: 1.01, Link: 1},
		{Mode: LimiterTransparent, Clip: math.NaN(), Link: 1},
		{Mode: LimiterTransparent, Clip: math.Inf(1), Link: 1},
		{Mode: LimiterTransparent, Clip: 0, Link: -0.01},
		{Mode: LimiterTransparent, Clip: 0, Link: 1.01},
		{Mode: LimiterTransparent, Clip: 0, Link: math.NaN()},
		{Mode: LimiterTransparent, Clip: 0, Link: math.Inf(-1)},
	}
	lim, err := NewLimiter(48_000, DefaultLimiterParams())
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range bad {
		if err := p.Validate(); err == nil {
			t.Fatalf("case %d: Validate() accepted invalid LimiterStudioParams %+v", i, p)
		}
		if err := lim.SetStudio(p); err == nil {
			t.Fatalf("case %d: SetStudio() accepted invalid LimiterStudioParams %+v", i, p)
		}
	}
	if lim.Studio() != DefaultLimiterStudioParams() {
		t.Fatalf("failed SetStudio mutated Studio() to %+v", lim.Studio())
	}
}

func TestLimiterStudioLegacyBitIdentity(t *testing.T) {
	for _, rate := range []int{44_100, 48_000, 96_000} {
		lp := DefaultLimiterParams()
		a, err := NewLimiter(rate, lp)
		if err != nil {
			t.Fatal(err)
		}
		b, err := NewLimiter(rate, lp)
		if err != nil {
			t.Fatal(err)
		}
		c, err := NewLimiter(rate, lp)
		if err != nil {
			t.Fatal(err)
		}

		if err := b.SetStudio(DefaultLimiterStudioParams()); err != nil {
			t.Fatal(err)
		}

		// Exercise c through hot studio modes, then revert to legacy and Reset.
		if err := c.SetStudio(LimiterStudioParams{Mode: LimiterAnalog, Clip: 0.85, Link: 0.35}); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 1500; i++ {
			c.Process(1.8, -1.3)
		}
		if err := c.SetStudio(LimiterStudioParams{Mode: LimiterPunch, Clip: 0.5, Link: 0.6}); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 800; i++ {
			c.Process(-1.5, 2.1)
		}
		if err := c.SetStudio(DefaultLimiterStudioParams()); err != nil {
			t.Fatal(err)
		}

		a.Reset()
		b.Reset()
		c.Reset()

		state := uint32(rate) ^ 0x31415926
		for i := 0; i < 12_000; i++ {
			var inL, inR float32
			if i < 4500 || i >= 6000 {
				inL = digestNoise(&state) * 2.5
				inR = digestNoise(&state) * 2.2
			}
			al, ar := a.Process(inL, inR)
			bl, br := b.Process(inL, inR)
			cl, cr := c.Process(inL, inR)
			if math.Float32bits(al) != math.Float32bits(bl) || math.Float32bits(ar) != math.Float32bits(br) {
				t.Fatalf("rate=%d frame=%d default-studio mismatch: (%x,%x) vs (%x,%x)",
					rate, i, math.Float32bits(al), math.Float32bits(ar), math.Float32bits(bl), math.Float32bits(br))
			}
			if math.Float32bits(al) != math.Float32bits(cl) || math.Float32bits(ar) != math.Float32bits(cr) {
				t.Fatalf("rate=%d frame=%d reverted-studio mismatch: (%x,%x) vs (%x,%x)",
					rate, i, math.Float32bits(al), math.Float32bits(ar), math.Float32bits(cl), math.Float32bits(cr))
			}
			if math.Float64bits(a.GainReductionDB()) != math.Float64bits(c.GainReductionDB()) {
				t.Fatalf("rate=%d frame=%d GR mismatch: %g vs %g", rate, i, a.GainReductionDB(), c.GainReductionDB())
			}
		}
	}
}

func TestLimiterStudioTruePeakCeilingAllModesAndHotInputs(t *testing.T) {
	configs := []LimiterStudioParams{
		{Mode: LimiterTransparent, Clip: 0, Link: 1},
		{Mode: LimiterTransparent, Clip: 0.7, Link: 0.5},
		{Mode: LimiterPunch, Clip: 0, Link: 1},
		{Mode: LimiterPunch, Clip: 1, Link: 0.5},
		{Mode: LimiterPunch, Clip: 0.8, Link: 0},
		{Mode: LimiterAnalog, Clip: 0, Link: 1},
		{Mode: LimiterAnalog, Clip: 1, Link: 0.4},
		{Mode: LimiterLegacy, Clip: 0.85, Link: 1},
		{Mode: LimiterLegacy, Clip: 0, Link: 0},
	}

	// 1. Demanding transient / inter-sample fixtures at shortest lookahead (1 ms).
	const n = 4096
	fixtures := []string{"impulses", "burst", "noise", "near-nyquist", "clipped", "quarter-rate"}
	for _, fixture := range fixtures {
		left, right := make([]float32, n), make([]float32, n)
		state := uint32(987654321)
		for i := range left {
			var x, y float64
			switch fixture {
			case "impulses":
				if i%557 == 0 {
					x = 4.0
				}
				if i%419 == 0 {
					y = -3.5
				}
			case "burst":
				if i%1000 > 320 && i%1000 < 450 {
					x = 3.2 * detmath.Sin(2*math.Pi*0.2937*float64(i))
					y = -2.4 * detmath.Sin(2*math.Pi*0.1813*float64(i))
				}
			case "noise":
				state = state*1664525 + 1013904223
				x = 3.0 * (2*float64(state)/math.MaxUint32 - 1)
				state = state*1664525 + 1013904223
				y = 2.5 * (2*float64(state)/math.MaxUint32 - 1)
				if i%800 < 300 {
					x *= 0.04
					y *= 0.04
				}
			case "near-nyquist":
				x = 2.4 * detmath.Sin(2*math.Pi*0.4893*float64(i)+0.733)
				y = -2.1 * detmath.Sin(2*math.Pi*0.4711*float64(i)+0.21)
			case "clipped":
				x = math.Max(-1.3, math.Min(1.3, 3.5*detmath.Sin(2*math.Pi*0.0777*float64(i))))
				y = math.Max(-1.1, math.Min(1.1, -2.8*detmath.Sin(2*math.Pi*0.1131*float64(i))))
			case "quarter-rate":
				// Analytic inter-sample peak is 1.5 while sample peak is 1.06.
				v := 1.5 * detmath.Sin(math.Pi*0.5*float64(i)+math.Pi*0.25)
				if i < 64 {
					v *= float64(i) / 64
				} else if i > n-65 {
					v *= float64(n-i-1) / 64
				}
				x, y = v, v*0.5
			}
			left[i], right[i] = float32(x), float32(y)
		}

		for _, sp := range configs {
			lp := LimiterParams{CeilingDBTP: -1, LookaheadMs: 1, ReleaseMs: 20}
			outL, outR, _ := renderStudioLimiter(t, 48_000, lp, sp, left, right)
			peak := oraclePeak(outL, outR)
			if peak > dbGain(lp.CeilingDBTP) {
				t.Fatalf("fixture=%s studio=%+v exceeded ceiling %.1f dBTP: got %.4f dBTP",
					fixture, sp, lp.CeilingDBTP, 20*math.Log10(peak))
			}
		}
	}

	// 2. Multi-rate & multi-ceiling strict verification (0, -1, -6, -12 dBTP across 44.1/48/96 kHz).
	hotL, hotR := make([]float32, 3072), make([]float32, 3072)
	st := uint32(0x13579bdf)
	for i := range hotL {
		st = st*1664525 + 1013904223
		nL := 2*float64(st)/math.MaxUint32 - 1
		st = st*1664525 + 1013904223
		nR := 2*float64(st)/math.MaxUint32 - 1
		hotL[i] = float32(2.8*nL + 1.5*detmath.Sin(2*math.Pi*0.25*float64(i)+0.785))
		hotR[i] = float32(2.4*nR - 1.2*detmath.Sin(2*math.Pi*0.19*float64(i)))
	}
	for _, rate := range []int{44_100, 48_000, 96_000} {
		for _, ceilDB := range []float64{0, -1, -6, -12} {
			lp := LimiterParams{CeilingDBTP: ceilDB, LookaheadMs: 3, ReleaseMs: 100}
			wantLatency := int(math.Ceil(0.003*float64(rate))) + limiterTaps
			for _, sp := range []LimiterStudioParams{
				{Mode: LimiterTransparent, Clip: 0, Link: 1},
				{Mode: LimiterPunch, Clip: 0.7, Link: 0.5},
				{Mode: LimiterAnalog, Clip: 0.8, Link: 0.3},
			} {
				lim, err := NewLimiter(rate, lp)
				if err != nil {
					t.Fatal(err)
				}
				if err := lim.SetStudio(sp); err != nil {
					t.Fatal(err)
				}
				if lim.LatencyFrames() != wantLatency {
					t.Fatalf("rate=%d mode=%s latency=%d, want %d", rate, sp.Mode, lim.LatencyFrames(), wantLatency)
				}
				outL, outR, _ := renderStudioLimiter(t, rate, lp, sp, hotL, hotR)
				peak := oraclePeak(outL, outR)
				if peak > dbGain(ceilDB) {
					t.Fatalf("rate=%d ceil=%.1f studio=%+v exceeded ceiling: got %.4f dBTP",
						rate, ceilDB, sp, 20*math.Log10(peak))
				}
			}
		}
	}

	// 3. Adversarial near-Nyquist sweep (0.45..0.499*fs) under maximum Clip=1 and Clip=0.8.
	for _, normFreq := range []float64{0.45, 0.47, 0.48, 0.4893, 0.495, 0.499} {
		nyqL, nyqR := make([]float32, 2048), make([]float32, 2048)
		for i := range nyqL {
			nyqL[i] = float32(3.5 * detmath.Sin(2*math.Pi*normFreq*float64(i)+0.733))
			nyqR[i] = float32(-3.0 * detmath.Sin(2*math.Pi*(normFreq-0.004)*float64(i)+0.19))
		}
		lp := LimiterParams{CeilingDBTP: -1, LookaheadMs: 1, ReleaseMs: 20}
		for _, sp := range []LimiterStudioParams{
			{Mode: LimiterTransparent, Clip: 1, Link: 0.5},
			{Mode: LimiterPunch, Clip: 1, Link: 0.5},
			{Mode: LimiterPunch, Clip: 0.8, Link: 0},
			{Mode: LimiterAnalog, Clip: 1, Link: 0.5},
		} {
			outL, outR, _ := renderStudioLimiter(t, 48_000, lp, sp, nyqL, nyqR)
			if peak := oraclePeak(outL, outR); peak > dbGain(lp.CeilingDBTP) {
				t.Fatalf("near-nyquist f=%.4f studio=%+v exceeded ceiling: got %.4f dBTP",
					normFreq, sp, 20*math.Log10(peak))
			}
		}
	}

	// 4. Seeded stereo burst/noise stress sweep across all studio modes & link settings.
	for seed := uint32(1); seed <= 24; seed++ {
		nL, nR := make([]float32, 2048), make([]float32, 2048)
		st := seed * 2654435761
		for i := range nL {
			st = st*1664525 + 1013904223
			a := 2*float64(st)/math.MaxUint32 - 1
			st = st*1664525 + 1013904223
			b := 2*float64(st)/math.MaxUint32 - 1
			level := 2.4
			if i%577 < 191 {
				level = 0.02
			}
			nL[i], nR[i] = float32(a*level), float32(b*level)
		}
		lp := LimiterParams{CeilingDBTP: -1, LookaheadMs: 1, ReleaseMs: 20}
		rate := []int{44_100, 48_000, 96_000}[seed%3]
		sp := configs[int(seed)%len(configs)]
		oL, oR, _ := renderStudioLimiter(t, rate, lp, sp, nL, nR)
		if peak := oraclePeak(oL, oR); peak > dbGain(lp.CeilingDBTP) {
			t.Fatalf("seed=%d rate=%d studio=%+v exceeded ceiling: got %.4f dBTP",
				seed, rate, sp, 20*math.Log10(peak))
		}
	}

	// 5. Exact stereo channel symmetry: swapping (L, R) yields bit-identical swapped (R, L).
	for _, sp := range []LimiterStudioParams{
		{Mode: LimiterTransparent, Clip: 0.4, Link: 0.5},
		{Mode: LimiterPunch, Clip: 0.8, Link: 0.0},
		{Mode: LimiterAnalog, Clip: 0.6, Link: 0.3},
	} {
		symA, _ := NewLimiter(48_000, DefaultLimiterParams())
		symB, _ := NewLimiter(48_000, DefaultLimiterParams())
		_ = symA.SetStudio(sp)
		_ = symB.SetStudio(sp)
		for i := 0; i < 1024; i++ {
			inL := float32(1.8 * detmath.Sin(2*math.Pi*220*float64(i)/48_000))
			inR := float32(1.3 * detmath.Sin(2*math.Pi*880*float64(i)/48_000))
			aL, aR := symA.Process(inL, inR)
			bL, bR := symB.Process(inR, inL)
			if math.Float32bits(aL) != math.Float32bits(bR) || math.Float32bits(aR) != math.Float32bits(bL) {
				t.Fatalf("stereo symmetry mismatch for %+v at frame %d: (%x,%x) vs (%x,%x)",
					sp, i, math.Float32bits(aL), math.Float32bits(aR), math.Float32bits(bL), math.Float32bits(bR))
			}
		}
	}
}

func TestLimiterStudioLinkStereoIndependenceAndImage(t *testing.T) {
	const rate = 48_000
	const n = 8192

	// 1. Link = 1.0 preserves exact stereo center/panning ratio on Transparent mode.
	imgL, imgR := make([]float32, n), make([]float32, n)
	for i := range imgL {
		x := 1.4 * detmath.Sin(math.Pi*0.5*float64(i)+math.Pi*0.25)
		if i < 128 {
			x *= float64(i) / 128
		} else if i > n-129 {
			x *= float64(n-i-1) / 128
		}
		imgL[i], imgR[i] = float32(x), float32(x*0.5)
	}
	outL, outR, _ := renderStudioLimiter(t, rate, DefaultLimiterParams(),
		LimiterStudioParams{Mode: LimiterTransparent, Clip: 0, Link: 1}, imgL, imgR)
	if peak := oraclePeak(outL, outR); peak > dbGain(-1) {
		t.Fatalf("Transparent Link=1 exceeded ceiling: %.4f dBTP", 20*math.Log10(peak))
	}
	for i := range outL {
		if outL[i] != outR[i]*2 {
			t.Fatalf("Link=1 moved stereo image at frame %d: L=%g R=%g", i, outL[i], outR[i])
		}
	}

	// 2. Asymmetric L/R transients: hot bursts on Left only, steady -12 dBFS pad on Right.
	asymL, asymR := make([]float32, rate/2), make([]float32, rate/2)
	for i := range asymL {
		// Steady Right pad well below ceiling.
		asymR[i] = float32(0.25 * detmath.Sin(2*math.Pi*440*float64(i)/rate))
		// Periodic +10 dB snare/percussion bursts on Left only.
		pos := i % 2400
		if pos >= 400 && pos < 700 {
			asymL[i] = float32(3.2 * detmath.Sin(2*math.Pi*1200*float64(i)/rate))
		}
	}

	measureRightRMS := func(link float64) float64 {
		oL, oR, _ := renderStudioLimiter(t, rate, DefaultLimiterParams(),
			LimiterStudioParams{Mode: LimiterTransparent, Clip: 0, Link: link}, asymL, asymR)
		if peak := oraclePeak(oL, oR); peak > dbGain(-1) {
			t.Fatalf("Link=%.2f exceeded ceiling: %.4f dBTP", link, 20*math.Log10(peak))
		}
		var sum float64
		for _, v := range oR {
			sum += float64(v) * float64(v)
		}
		return math.Sqrt(sum / float64(len(oR)))
	}

	rmsLink1 := measureRightRMS(1.0)
	rmsLink05 := measureRightRMS(0.5)
	rmsLink0 := measureRightRMS(0.0)
	t.Logf("Asymmetric L-spike / R-pad: Right RMS Link=1.0:%.5f Link=0.5:%.5f Link=0.0:%.5f",
		rmsLink1, rmsLink05, rmsLink0)

	if !(rmsLink0 > rmsLink05*1.04 && rmsLink05 > rmsLink1*1.08) {
		t.Fatalf("Link did not smoothly unlock stereo independence: Link1=%.5f Link0.5=%.5f Link0=%.5f",
			rmsLink1, rmsLink05, rmsLink0)
	}
}

func TestLimiterStudioTransparentAdaptiveRelease(t *testing.T) {
	const rate = 48_000
	lp := LimiterParams{CeilingDBTP: -1, LookaheadMs: 3, ReleaseMs: 100}

	// Measure frames after burst end until GainReductionDB() drops below 1.0 dB.
	measureRecoveryMs := func(sp LimiterStudioParams, burstMs int) float64 {
		lim, err := NewLimiter(rate, lp)
		if err != nil {
			t.Fatal(err)
		}
		if err := lim.SetStudio(sp); err != nil {
			t.Fatal(err)
		}
		burstFrames := burstMs * rate / 1000
		peakGR := 0.0
		for i := 0; i < burstFrames; i++ {
			x := float32(2.2 * detmath.Sin(2*math.Pi*1000*float64(i)/rate))
			lim.Process(x, x)
			if gr := lim.GainReductionDB(); gr > peakGR {
				peakGR = gr
			}
		}
		if peakGR < 5.0 {
			t.Fatalf("mode=%s burst=%dms unexpected low peak GR=%.2f dB", sp.Mode, burstMs, peakGR)
		}
		// Feed silence after burst; wait past lookahead latency, then measure recovery.
		recFrames := 0
		maxWait := rate // 1 second
		for i := 0; i < maxWait; i++ {
			lim.Process(0, 0)
			if i >= lim.LatencyFrames() && lim.GainReductionDB() < 1.0 {
				recFrames = i - lim.LatencyFrames()
				break
			}
		}
		if recFrames == 0 {
			t.Fatalf("mode=%s burst=%dms never recovered below 1 dB", sp.Mode, burstMs)
		}
		return float64(recFrames) * 1000.0 / float64(rate)
	}

	transShort := measureRecoveryMs(LimiterStudioParams{Mode: LimiterTransparent, Clip: 0, Link: 1}, 4)
	transLong := measureRecoveryMs(LimiterStudioParams{Mode: LimiterTransparent, Clip: 0, Link: 1}, 350)
	legShort := measureRecoveryMs(DefaultLimiterStudioParams(), 4)
	legLong := measureRecoveryMs(DefaultLimiterStudioParams(), 350)

	t.Logf("Recovery to <1dB GR: Transparent(4ms)=%.1fms Transparent(350ms)=%.1fms | Legacy(4ms)=%.1fms Legacy(350ms)=%.1fms",
		transShort, transLong, legShort, legLong)

	// Transparent must recover much faster on short drum transients than on
	// sustained loud passages, and faster than legacy on short transients.
	if transLong < transShort*2.5 {
		t.Fatalf("Transparent dual-stage adaptive release not distinct: short=%.1fms long=%.1fms", transShort, transLong)
	}
	if transShort >= legShort*0.65 {
		t.Fatalf("Transparent short-transient recovery not faster than legacy: trans=%.1fms leg=%.1fms", transShort, legShort)
	}
	if transLong <= legLong*1.3 {
		t.Fatalf("Transparent sustained release not smoother/slower than legacy: trans=%.1fms leg=%.1fms", transLong, legLong)
	}
}

func TestLimiterStudioPunchCrestAndLoudness(t *testing.T) {
	const rate = 48_000
	const n = rate // 1 second drum-transient + synth-body mix
	left, right := make([]float32, n), make([]float32, n)
	for i := range left {
		// Steady musical body around -10 dBFS.
		bodyL := 0.30 * detmath.Sin(2*math.Pi*110*float64(i)/rate)
		bodyR := 0.28 * detmath.Sin(2*math.Pi*220*float64(i)/rate)
		// Sharp drum hits every 125 ms peaking well above ceiling.
		pos := i % (rate / 8)
		var hit float64
		if pos < 160 {
			env := detmath.Exp(-float64(pos) / 45.0)
			hit = 2.6 * env * detmath.Sin(2*math.Pi*320*float64(pos)/rate)
		}
		left[i] = float32(bodyL + hit)
		right[i] = float32(bodyR + hit*0.95)
	}

	lp := DefaultLimiterParams()
	measure := func(sp LimiterStudioParams) (rmsDB, maxGR, truePeakDB float64) {
		oL, oR, gr := renderStudioLimiter(t, rate, lp, sp, left, right)
		tp := oraclePeak(oL, oR)
		if tp > dbGain(lp.CeilingDBTP) {
			t.Fatalf("studio=%+v exceeded ceiling %.1f dBTP: %.4f dBTP", sp, lp.CeilingDBTP, 20*math.Log10(tp))
		}
		var sum float64
		for i := range oL {
			sum += 0.5 * (float64(oL[i])*float64(oL[i]) + float64(oR[i])*float64(oR[i]))
		}
		rms := math.Sqrt(sum / float64(len(oL)))
		return 20 * math.Log10(rms), gr, 20 * math.Log10(tp)
	}

	legRMS, legGR, legTP := measure(DefaultLimiterStudioParams())
	punch0RMS, punch0GR, punch0TP := measure(LimiterStudioParams{Mode: LimiterPunch, Clip: 0, Link: 1})
	punch5RMS, punch5GR, punch5TP := measure(LimiterStudioParams{Mode: LimiterPunch, Clip: 0.5, Link: 1})
	punch10RMS, punch10GR, punch10TP := measure(LimiterStudioParams{Mode: LimiterPunch, Clip: 1.0, Link: 1})

	t.Logf("Drum+body mix: Legacy(RMS=%.2fdB maxGR=%.2fdB TP=%.2fdBTP) | Punch0(RMS=%.2fdB maxGR=%.2fdB TP=%.2fdBTP) | Punch0.5(RMS=%.2fdB maxGR=%.2fdB TP=%.2fdBTP) | Punch1.0(RMS=%.2fdB maxGR=%.2fdB TP=%.2fdBTP)",
		legRMS, legGR, legTP, punch0RMS, punch0GR, punch0TP, punch5RMS, punch5GR, punch5TP, punch10RMS, punch10GR, punch10TP)

	if punch0RMS <= legRMS+0.8 {
		t.Fatalf("Punch did not preserve noticeably more loudness/punch than Legacy: punch=%.2fdB vs legacy=%.2fdB", punch0RMS, legRMS)
	}
	if punch0GR >= legGR-1.5 {
		t.Fatalf("Punch pre-ceiling soft-clip did not shave transient GR: punchGR=%.2fdB vs legacyGR=%.2fdB", punch0GR, legGR)
	}
	if !(punch10GR < punch5GR && punch5GR < punch0GR) {
		t.Fatalf("Clip control did not monotonically reduce brickwall GR: Clip0=%.2f Clip0.5=%.2f Clip1=%.2f dB",
			punch0GR, punch5GR, punch10GR)
	}
	if !(punch10RMS > punch5RMS && punch5RMS > punch0RMS) {
		t.Fatalf("Clip control did not monotonically increase RMS punch: Clip0=%.2f Clip0.5=%.2f Clip1=%.2f dB",
			punch0RMS, punch5RMS, punch10RMS)
	}
}

func TestLimiterStudioAnalogWarmthHarmonicsAndAliasClean(t *testing.T) {
	const rate = 48_000
	lp := DefaultLimiterParams()

	measureHarmonics := func(sp LimiterStudioParams, freq, amp float64) (h1, h2, h3, dc float64) {
		lim, err := NewLimiter(rate, lp)
		if err != nil {
			t.Fatal(err)
		}
		if err := lim.SetStudio(sp); err != nil {
			t.Fatal(err)
		}
		lim.Reset()
		const warmup = 24_000
		const n = 24_000
		var re1, im1, re2, im2, re3, im3, sum float64
		for i := 0; i < warmup+n; i++ {
			in := float32(amp * detmath.Sin(2*math.Pi*freq*float64(i)/rate))
			out, _ := lim.Process(in, in)
			if i >= warmup {
				v := float64(out)
				sum += v
				k := float64(i - warmup)
				s1, c1 := detmath.Sincos(2 * math.Pi * freq * k / rate)
				s2, c2 := detmath.Sincos(2 * math.Pi * 2 * freq * k / rate)
				s3, c3 := detmath.Sincos(2 * math.Pi * 3 * freq * k / rate)
				re1 += v * c1
				im1 += v * s1
				re2 += v * c2
				im2 += v * s2
				re3 += v * c3
				im3 += v * s3
			}
		}
		h1 = 2 * math.Sqrt(re1*re1+im1*im1) / n
		h2 = 2 * math.Sqrt(re2*re2+im2*im2) / n
		h3 = 2 * math.Sqrt(re3*re3+im3*im3) / n
		dc = math.Abs(sum / n)
		return
	}

	// Drive a 480 Hz tone below the soft-clip knee (amp = 0.42 < 0.58*ceiling ≈ 0.47)
	// so we measure pure analog transformer 2nd-harmonic glue cleanly.
	const testFreq = 480.0
	const testAmp = 0.42

	t1, t2, _, _ := measureHarmonics(LimiterStudioParams{Mode: LimiterTransparent, Clip: 0, Link: 1}, testFreq, testAmp)
	a1, a2, a3, aDC := measureHarmonics(LimiterStudioParams{Mode: LimiterAnalog, Clip: 0, Link: 1}, testFreq, testAmp)
	ah1, ah2, ah3, ahDC := measureHarmonics(LimiterStudioParams{Mode: LimiterAnalog, Clip: 1, Link: 1}, testFreq, testAmp)

	transH2DB := 20 * math.Log10(math.Max(1e-12, t2)/t1)
	analogH2DB := 20 * math.Log10(a2/a1)
	analogH3DB := 20 * math.Log10(a3/a1)
	analogHiH2DB := 20 * math.Log10(ah2/ah1)
	analogHiH3DB := 20 * math.Log10(ah3/ah1)

	t.Logf("480Hz harmonics: Transparent H2=%.1fdBc | Analog(Clip=0) H2=%+.1fdBc H3=%+.1fdBc DC=%.2e | Analog(Clip=1) H2=%+.1fdBc H3=%+.1fdBc DC=%.2e",
		transH2DB, analogH2DB, analogH3DB, aDC, analogHiH2DB, analogHiH3DB, ahDC)

	if transH2DB > -75 {
		t.Fatalf("Transparent mode was not clean linear below ceiling: H2=%.1f dBc", transH2DB)
	}
	if analogH2DB < -36 || analogH2DB > -20 {
		t.Fatalf("Analog transformer 2nd-harmonic glue out of musical range [-36, -20] dBc: %+.1f dBc", analogH2DB)
	}
	if a2 <= a3*4 {
		t.Fatalf("Analog warmth not 2nd-harmonic dominant: H2=%+.1f dBc H3=%+.1f dBc", analogH2DB, analogH3DB)
	}
	if ah2 <= a2*1.2 {
		t.Fatalf("Analog Clip=1 did not increase transformer warmth over Clip=0: %.4f vs %.4f", ah2, a2)
	}
	if aDC > 2e-4 || ahDC > 2e-4 {
		t.Fatalf("Analog DC blocker leaked excessive DC: %.2e / %.2e", aDC, ahDC)
	}

	// Alias-clean upper-register check on 15 kHz tone at 48 kHz.
	lim, _ := NewLimiter(rate, lp)
	_ = lim.SetStudio(LimiterStudioParams{Mode: LimiterAnalog, Clip: 0, Link: 1})
	lim.Reset()
	const hiFreq = 15_000.0
	const alias2 = 18_000.0
	const alias3 = 3_000.0
	const warmup = 16_000
	const n = 16_000
	var reF, imF, reA2, imA2, reA3, imA3 float64
	for i := 0; i < warmup+n; i++ {
		in := float32(0.42 * detmath.Sin(2*math.Pi*hiFreq*float64(i)/rate))
		out, _ := lim.Process(in, in)
		if i >= warmup {
			v := float64(out)
			k := float64(i - warmup)
			sf, cf := detmath.Sincos(2 * math.Pi * hiFreq * k / rate)
			s2, c2 := detmath.Sincos(2 * math.Pi * alias2 * k / rate)
			s3, c3 := detmath.Sincos(2 * math.Pi * alias3 * k / rate)
			reF += v * cf
			imF += v * sf
			reA2 += v * c2
			imA2 += v * s2
			reA3 += v * c3
			imA3 += v * s3
		}
	}
	fund := 2 * math.Sqrt(reF*reF+imF*imF) / n
	a2DB := 20 * math.Log10(math.Max(1e-12, 2*math.Sqrt(reA2*reA2+imA2*imA2)/n)/fund)
	a3DB := 20 * math.Log10(math.Max(1e-12, 2*math.Sqrt(reA3*reA3+imA3*imA3)/n)/fund)
	t.Logf("15kHz upper-register aliasing (Analog): alias2(18kHz)=%+.1fdBc alias3(3kHz)=%+.1fdBc", a2DB, a3DB)
	if a2DB > -45 || a3DB > -55 {
		t.Fatalf("Analog upper-register aliasing too high: alias2=%+.1fdBc alias3=%+.1fdBc", a2DB, a3DB)
	}
}

func TestLimiterStudioDeterminismResetAllocsLiveAutomationAndSubnormals(t *testing.T) {
	configs := []LimiterStudioParams{
		{Mode: LimiterTransparent, Clip: 0, Link: 1},
		{Mode: LimiterTransparent, Clip: 0.5, Link: 0.5},
		{Mode: LimiterPunch, Clip: 0.6, Link: 0.8},
		{Mode: LimiterAnalog, Clip: 0.7, Link: 0.4},
	}

	// 1. Determinism & Reset() bit-identity across sample rates.
	for _, rate := range []int{44_100, 48_000, 96_000} {
		for _, sp := range configs {
			render := func(lim *Limiter) [2][2048]float32 {
				var out [2][2048]float32
				for i := range 2048 {
					var inL, inR float32
					if i < 1200 {
						inL = float32(1.8 * detmath.Sin(2*math.Pi*220*float64(i)/float64(rate)))
						inR = float32(1.4 * detmath.Sin(2*math.Pi*780*float64(i)/float64(rate)))
					}
					l, r := lim.Process(inL, inR)
					out[0][i], out[1][i] = l, r
				}
				return out
			}

			l1, err := NewLimiter(rate, DefaultLimiterParams())
			if err != nil {
				t.Fatal(err)
			}
			if err := l1.SetStudio(sp); err != nil {
				t.Fatal(err)
			}
			out1 := render(l1)
			l1.Reset()
			out2 := render(l1)
			for i := range 2048 {
				if math.Float32bits(out1[0][i]) != math.Float32bits(out2[0][i]) ||
					math.Float32bits(out1[1][i]) != math.Float32bits(out2[1][i]) {
					t.Fatalf("rate=%d mode=%s frame=%d Reset() nondeterministic", rate, sp.Mode, i)
				}
			}
		}
	}

	// 2. Zero allocations on audio and live-control paths.
	lim, err := NewLimiter(48_000, DefaultLimiterParams())
	if err != nil {
		t.Fatal(err)
	}
	sp := LimiterStudioParams{Mode: LimiterAnalog, Clip: 0.7, Link: 0.5}
	_ = lim.SetStudio(sp)
	lim.Reset()
	if allocs := testing.AllocsPerRun(1_000, func() { lim.Process(1.4, -1.2) }); allocs != 0 {
		t.Fatalf("studio Process allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { _ = lim.SetStudio(sp) }); allocs != 0 {
		t.Fatalf("SetStudio allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { lim.Reset() }); allocs != 0 {
		t.Fatalf("Reset allocated %g", allocs)
	}
	if allocs := testing.AllocsPerRun(500, func() { _ = lim.GainReductionDB() }); allocs != 0 {
		t.Fatalf("GainReductionDB allocated %g", allocs)
	}

	// 3. Live automation across Legacy <-> Transparent <-> Punch <-> Analog must
	// never fault, never click wildly, and ALWAYS honor CeilingDBTP.
	const rate = 48_000
	live, err := NewLimiter(rate, DefaultLimiterParams())
	if err != nil {
		t.Fatal(err)
	}
	seq := []LimiterStudioParams{
		DefaultLimiterStudioParams(),
		{Mode: LimiterTransparent, Clip: 0, Link: 1},
		{Mode: LimiterPunch, Clip: 0.8, Link: 0.4},
		{Mode: LimiterAnalog, Clip: 0.9, Link: 0.2},
		{Mode: LimiterTransparent, Clip: 0.1, Link: 0.9},
		DefaultLimiterStudioParams(),
		{Mode: LimiterAnalog, Clip: 0.5, Link: 1.0},
	}
	liveOutL := make([]float32, 0, len(seq)*1200+live.LatencyFrames())
	liveOutR := make([]float32, 0, len(seq)*1200+live.LatencyFrames())
	frame := 0
	for stage, cfg := range seq {
		if err := live.SetStudio(cfg); err != nil {
			t.Fatal(err)
		}
		if live.Studio() != cfg {
			t.Fatalf("stage %d: Studio()=%+v, want %+v", stage, live.Studio(), cfg)
		}
		for i := 0; i < 1200; i++ {
			inL := float32(1.9 * detmath.Sin(2*math.Pi*440*float64(frame)/rate))
			inR := float32(1.2 * detmath.Sin(2*math.Pi*330*float64(frame)/rate))
			l, r := live.Process(inL, inR)
			liveOutL = append(liveOutL, l)
			liveOutR = append(liveOutR, r)
			frame++
		}
	}
	for i := 0; i < live.LatencyFrames(); i++ {
		l, r := live.Process(0, 0)
		liveOutL = append(liveOutL, l)
		liveOutR = append(liveOutR, r)
	}
	if live.Fault() {
		t.Fatal("live automation faulted")
	}
	if peak := oraclePeak(liveOutL, liveOutR); peak > dbGain(-1) {
		t.Fatalf("live mode switching violated ceiling: %.4f dBTP", 20*math.Log10(peak))
	}

	// 4. Non-finite input faults cleanly and Reset() recovers.
	live.Reset()
	fl, fr := live.Process(float32(math.NaN()), 0)
	if !live.Fault() || fl != 0 || fr != 0 {
		t.Fatalf("non-finite input did not fault cleanly: fault=%v out=(%g,%g)", live.Fault(), fl, fr)
	}
	live.Reset()
	if live.Fault() {
		t.Fatal("Reset did not clear fault")
	}

	// 5. 10-second silent tail + parameter ramp-to-zero: zero float32 & float64 subnormals.
	for _, mode := range []LimiterMode{LimiterTransparent, LimiterPunch, LimiterAnalog} {
		subLim, err := NewLimiter(rate, DefaultLimiterParams())
		if err != nil {
			t.Fatal(err)
		}
		if err := subLim.SetStudio(LimiterStudioParams{Mode: mode, Clip: 1.0, Link: 1.0}); err != nil {
			t.Fatal(err)
		}
		subLim.Reset()

		const burstFrames = rate / 4
		const tailFrames = 10 * rate
		for f := 0; f < burstFrames+tailFrames; f++ {
			if f == burstFrames {
				// Glide Clip, Link, and Analog warmth toward 0 while staying in studio mode.
				if err := subLim.SetStudio(LimiterStudioParams{Mode: LimiterTransparent, Clip: 0, Link: 0}); err != nil {
					t.Fatal(err)
				}
			}
			var x float32
			if f < burstFrames {
				x = float32(1.6 * detmath.Sin(2*math.Pi*140*float64(f)/rate))
			}
			l, r := subLim.Process(x, -x)
			if !finite(float64(l)) || !finite(float64(r)) {
				t.Fatalf("mode=%s frame=%d nonfinite (%g,%g)", mode, f, l, r)
			}
			if subnormal.Enabled {
				if subnormal.Is(l) || subnormal.Is(r) {
					t.Fatalf("mode=%s frame=%d emitted subnormal float32 (%g,%g)", mode, f, l, r)
				}
				if subLim.studio.frames%(64*subnormal.SweepFrames) == 0 {
					if found := subnormaltest.Find(subLim, 8); len(found) > 0 {
						t.Fatalf("mode=%s frame=%d subnormal state leaked: %v", mode, f, found)
					}
				}
			}
		}
		if subnormal.Enabled {
			if found := subnormaltest.Find(subLim, 8); len(found) > 0 {
				t.Fatalf("mode=%s end-of-tail subnormal state leaked: %v", mode, found)
			}
			if subLim.studio.clipAmt != 0 || subLim.studio.warmK != 0 || subLim.studio.link != 0 {
				t.Fatalf("mode=%s smoothed controls did not flush to exact 0: clip=%g warm=%g link=%g",
					mode, subLim.studio.clipAmt, subLim.studio.warmK, subLim.studio.link)
			}
		}
	}
}
