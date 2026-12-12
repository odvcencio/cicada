package pro

import (
	"math"
	"testing"
)

// cic26SamplePeak is the largest absolute output sample on either channel.
func cic26SamplePeak(left, right []float32) float64 {
	peak := 0.0
	for i := range left {
		peak = math.Max(peak, math.Abs(float64(left[i])))
		peak = math.Max(peak, math.Abs(float64(right[i])))
	}
	return peak
}

// The ENGINE-05 counterexample: a hot impulse that the five-time-constant
// attack cannot attenuate in time at 96 kHz / 10 ms / -12 dBTP, swept over
// rate, lookahead (1, 3, 5 and 10 ms), ceiling, amplitude and placement
// (including the first samples). Sample peaks must meet the internal
// ceiling (0.8 dB below the requested one); the 32-phase oracle on the
// gate fixtures is pinned in TestCIC26LimiterCounterexampleOracle.
func TestCIC26LimiterDeadlineSweep(t *testing.T) {
	for _, rate := range []int{44100, 48000, 96000} {
		for _, lookaheadMs := range []float64{1, 3, 5, 10} {
			for _, ceilingDB := range []float64{-12, -6, -1, 0} {
				for _, amp := range []float32{4, 64, 512} {
					for _, at := range []int{0, 3, 100} {
						const n = 2048
						left, right := make([]float32, n), make([]float32, n)
						left[at], right[at] = amp, -amp*.3
						p := LimiterParams{CeilingDBTP: ceilingDB, LookaheadMs: lookaheadMs, ReleaseMs: 100}
						l, r := renderLimiter(t, rate, p, left, right)
						internal := dbGain(ceilingDB - limiterMarginDB)
						if peak := cic26SamplePeak(l, r); peak > internal*(1+math.Ldexp(1, -23)) {
							t.Fatalf("rate=%d lookahead=%g ceiling=%g amp=%g at=%d sample peak=%g (%.3f dBTP) exceeds internal ceiling %g",
								rate, lookaheadMs, ceilingDB, amp, at, peak, 20*math.Log10(peak), internal)
						}
					}
				}
			}
		}
	}
}

func TestCIC26LimiterCounterexampleOracle(t *testing.T) {
	const n = 8192
	cases := []struct {
		name string
		rate int
		p    LimiterParams
		at   []int
		amp  []float32
	}{
		{"counterexample", 96000, LimiterParams{CeilingDBTP: -12, LookaheadMs: 10, ReleaseMs: 100}, []int{4096}, []float32{64}},
		{"counterexample-right", 96000, LimiterParams{CeilingDBTP: -12, LookaheadMs: 10, ReleaseMs: 20}, []int{4096}, []float32{-64}},
		{"earlier-moderate-later-huge", 96000, LimiterParams{CeilingDBTP: -12, LookaheadMs: 10, ReleaseMs: 100},
			[]int{3000, 3500, 3570, 7000}, []float32{2, 100, 64, 16}},
		{"short-lookahead-hot", 44100, LimiterParams{CeilingDBTP: -12, LookaheadMs: 1, ReleaseMs: 20},
			[]int{1000, 1010, 1020, 3000}, []float32{64, 64, 64, 512}},
		{"zero-ceiling-hot", 48000, LimiterParams{CeilingDBTP: 0, LookaheadMs: 1, ReleaseMs: 1000},
			[]int{2000, 5000}, []float32{512, 4}},
	}
	for _, tc := range cases {
		left, right := make([]float32, n), make([]float32, n)
		for i, at := range tc.at {
			left[at] = tc.amp[i]
			right[at] = -tc.amp[i] * .3
			if tc.name == "counterexample-right" {
				left[at], right[at] = -tc.amp[i]*.3, tc.amp[i]
			}
		}
		l, r := renderLimiter(t, tc.rate, tc.p, left, right)
		internal := dbGain(tc.p.CeilingDBTP - limiterMarginDB)
		if peak := cic26SamplePeak(l, r); peak > internal*(1+math.Ldexp(1, -23)) {
			t.Fatalf("%s: sample peak %g (%.3f dBTP) exceeds internal ceiling %g", tc.name, peak, 20*math.Log10(peak), internal)
		}
		if peak := oraclePeak(l, r); peak > dbGain(tc.p.CeilingDBTP) {
			t.Fatalf("%s: oracle peak %g (%.3f dBTP) exceeds ceiling %g dBTP", tc.name, peak, 20*math.Log10(peak), tc.p.CeilingDBTP)
		}
		// Linked gain, aligned by the latency: output frame i+d carries
		// input frame i, so the stereo image of every input sample must
		// be preserved there (comparing unaligned frames checks nothing,
		// since the output is zero where these impulses are nonzero).
		d := cic26LookaheadFrames(tc.rate, tc.p.LookaheadMs) + 64
		for i := range left {
			if float64(l[i+d])*float64(right[i]) != float64(r[i+d])*float64(left[i]) {
				if left[i] != 0 && right[i] != 0 && math.Abs(float64(l[i+d]/left[i])-float64(r[i+d]/right[i])) > 1e-6 {
					t.Fatalf("%s: linked gain moved at input %d", tc.name, i)
				}
			}
		}
	}
}

// Successive transients in a denser train, and a loud tone burst edge: the
// gain reached for the first transient must not be traded away for a later,
// larger one, and the release after each must stay click-free.
func TestCIC26LimiterSuccessiveTransientsAndClicks(t *testing.T) {
	for _, rate := range []int{44100, 96000} {
		const n = 16384
		left, right := make([]float32, n), make([]float32, n)
		at := []int{1000, 1100, 1200, 1300, 5000, 5010, 5020, 5030, 9000}
		amps := []float32{2, 4, 16, 64, 64, 4, 2, 512, 16}
		for i, a := range at {
			left[a], right[a] = amps[i], -amps[i]*.7
		}
		for i := 7000; i < 7600; i++ { // burst edge into a hot tone
			left[i] = float32(8 * math.Sin(2*math.Pi*.31*float64(i)))
			right[i] = float32(8 * math.Sin(2*math.Pi*.31*float64(i)+.4))
		}
		p := LimiterParams{CeilingDBTP: -12, LookaheadMs: 10, ReleaseMs: 20}
		lim, err := NewLimiter(rate, p)
		if err != nil {
			t.Fatal(err)
		}
		lookahead := cic26LookaheadFrames(rate, p.LookaheadMs)
		releaseCoeff := 1 - math.Exp(-1/(p.ReleaseMs*.001*float64(rate)))
		// No downward step may exceed 1/L (one fixed-length attack step);
		// an upward step is at most the release coefficient times a
		// target-gain gap of at most unity.
		maxDown := (1 + 1e-9) / float64(lookahead)
		maxUp := releaseCoeff * (1 + 1e-9)
		prev := lim.gain
		var outL, outR []float32
		for i := 0; i < n+lim.LatencyFrames(); i++ {
			a, b := float32(0), float32(0)
			if i < n {
				a, b = left[i], right[i]
			}
			ol, or_ := lim.Process(a, b)
			outL, outR = append(outL, ol), append(outR, or_)
			if step := prev - lim.gain; step > maxDown+1e-12 {
				t.Fatalf("rate=%d frame=%d downward gain step %g exceeds %g", rate, i, step, maxDown)
			} else if step := lim.gain - prev; step > maxUp+1e-12 {
				t.Fatalf("rate=%d frame=%d upward gain step %g exceeds %g", rate, i, step, maxUp)
			}
			prev = lim.gain
		}
		internal := dbGain(p.CeilingDBTP - limiterMarginDB)
		if peak := cic26SamplePeak(outL, outR); peak > internal*(1+math.Ldexp(1, -23)) {
			t.Fatalf("rate=%d sample peak %g (%.3f dBTP) exceeds internal ceiling %g", rate, peak, 20*math.Log10(peak), internal)
		}
		if peak := oraclePeak(outL, outR); peak > dbGain(p.CeilingDBTP) {
			t.Fatalf("rate=%d oracle peak %g (%.3f dBTP) exceeds ceiling %g dBTP", rate, peak, 20*math.Log10(peak), p.CeilingDBTP)
		}
	}
}

func BenchmarkLimiter(b *testing.B) {
	l, err := NewLimiter(96000, LimiterParams{CeilingDBTP: -12, LookaheadMs: 10, ReleaseMs: 100})
	if err != nil {
		b.Fatal(err)
	}
	seed := uint32(12345)
	next := func() float32 {
		seed = seed*1664525 + 1013904223
		return float32(int32(seed)) / (1 << 31) * 64 // hot: detector never idle
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		l.Process(next(), next())
	}
}

// cic26LookaheadFrames is L = ceil(lookaheadMs * sampleRate / 1000).
func cic26LookaheadFrames(rate int, ms float64) int {
	return int(math.Ceil(ms * float64(rate) / 1000))
}

// cic26Drive feeds left/right (then silence flush) through a limiter,
// recording the gain applied by each Process call and, from a second
// limiter used only as a detector, the required gain r[c] for every
// detector centre c (index f holds centre f-limiterHalf).
func cic26Drive(t *testing.T, rate int, p LimiterParams, left, right []float32) (outL, outR []float32, gains, req []float64) {
	t.Helper()
	lim, err := NewLimiter(rate, p)
	if err != nil {
		t.Fatal(err)
	}
	probe, err := NewLimiter(rate, p)
	if err != nil {
		t.Fatal(err)
	}
	frames := len(left) + lim.LatencyFrames()
	outL, outR = make([]float32, frames), make([]float32, frames)
	gains, req = make([]float64, 0, frames), make([]float64, 0, frames)
	for i := 0; i < frames; i++ {
		a, b := float32(0), float32(0)
		if i < len(left) {
			a, b = left[i], right[i]
		}
		probe.frames = int64(i)
		required := 1.0
		if peak := probe.detector(float64(a), float64(b)); peak > probe.ceiling {
			required = probe.ceiling / peak
		}
		req = append(req, required)
		outL[i], outR[i] = lim.Process(a, b)
		gains = append(gains, lim.gain)
	}
	if lim.Fault() {
		t.Fatal("limiter faulted on finite test signal")
	}
	return outL, outR, gains, req
}

// cic26ReferenceGains is an independent, naive implementation of the
// fixed-length attack envelope: m[o] is the minimum requirement over
// [o-H, o+H+W] and a[o] the mean of m[o-W..o-1] (unity before the first
// output), followed by the asymmetric exponential release.
func cic26ReferenceGains(req []float64, lookahead, delay, frames int, releaseCoeff float64) []float64 {
	w := int64(lookahead)
	rAt := func(c int64) float64 {
		idx := c + limiterHalf
		if idx < 0 || idx >= int64(len(req)) {
			return 1
		}
		return req[idx]
	}
	firstO := int64(-delay) - w
	lastO := int64(frames - 1 - delay)
	m := make([]float64, lastO-firstO+1)
	for i := range m {
		o := firstO + int64(i)
		v := 1.0
		for c := o - limiterHalf; c <= o+limiterHalf+w; c++ {
			v = math.Min(v, rAt(c))
		}
		m[i] = v
	}
	gains := make([]float64, frames)
	gain := 1.0
	for f := 0; f < frames; f++ {
		o := int64(f - delay)
		sum := 0.0
		for k := int64(1); k <= w; k++ {
			sum += m[o-int64(k)-firstO]
		}
		target := sum / float64(w)
		if target > 1 {
			target = 1
		}
		if target < 0 {
			target = 0
		}
		if target < gain {
			gain = target
		} else {
			gain += float64((target - gain) * releaseCoeff)
		}
		gains[f] = gain
	}
	return gains
}

// The staged ramp reaches a light reduction in a depth-dependent number
// of frames; the fixed-length attack must take about L frames whatever
// the depth. Steps are counted to within 0.01 dB of the floor (the
// detector's own onset smear adds at most limiterTaps frames).
func TestCIC26LimiterFixedLengthAttack(t *testing.T) {
	const rate = 48000
	p := LimiterParams{CeilingDBTP: -1, LookaheadMs: 3, ReleaseMs: 100}
	lookahead := cic26LookaheadFrames(rate, p.LookaheadMs)
	probe, err := NewLimiter(rate, p)
	if err != nil {
		t.Fatal(err)
	}
	for _, reductionDB := range []float64{0.5, 1, 6, 12} {
		const n = 8192
		const start = 2000
		amp := probe.ceiling * dbGain(reductionDB)
		left, right := make([]float32, n), make([]float32, n)
		for i := start; i < start+4000; i++ {
			x := amp * math.Cos(2*math.Pi*1000*float64(i-start)/rate)
			left[i], right[i] = float32(x), float32(x*.5)
		}
		_, _, gains, _ := cic26Drive(t, rate, p, left, right)
		floor := 1.0
		for _, g := range gains {
			floor = math.Min(floor, g)
		}
		firstDrop, firstFull := -1, -1
		for i, g := range gains {
			if firstDrop < 0 && g < 1-1e-12 {
				firstDrop = i
			}
			if firstFull < 0 && g <= floor*dbGain(.01) {
				firstFull = i
			}
			if i > 0 && gains[i-1]-g > (1+1e-9)/float64(lookahead) {
				t.Fatalf("%gdB over: downward step %g at %d exceeds 1/L=%g",
					reductionDB, gains[i-1]-g, i, 1/float64(lookahead))
			}
		}
		if firstDrop < 0 || firstFull < 0 {
			t.Fatalf("%gdB over: gain never fell to floor %g (drop=%d full=%d)",
				reductionDB, floor, firstDrop, firstFull)
		}
		steps := firstFull - firstDrop + 1
		if steps < lookahead-int(0.1*float64(lookahead)) || steps > lookahead+limiterTaps {
			t.Fatalf("%gdB over: attack took %d steps (floor %g), want about L=%d",
				reductionDB, steps, floor, lookahead)
		}
	}
}

// The applied gain must match the independent fixed-length reference
// envelope (hence meet every requirement in [o-32, o+32]) at every rate
// and lookahead, including the first frame.
func TestCIC26LimiterMatchesReferenceEnvelope(t *testing.T) {
	for _, rate := range []int{44100, 48000, 96000} {
		for _, lookaheadMs := range []float64{1, 3, 5, 10} {
			releaseMs := 100.0
			if lookaheadMs == 10 {
				releaseMs = 20
			}
			p := LimiterParams{CeilingDBTP: -6, LookaheadMs: lookaheadMs, ReleaseMs: releaseMs}
			lookahead := cic26LookaheadFrames(rate, lookaheadMs)
			const n = 2048
			left, right := make([]float32, n), make([]float32, n)
			left[0], right[0] = 64, -19.2
			left[17], right[17] = -32, 9.6
			for i := 500; i < 1500; i++ {
				left[i] = float32(4 * math.Sin(2*math.Pi*1000*float64(i)/float64(rate)))
				right[i] = float32(4 * math.Sin(2*math.Pi*1000*float64(i)/float64(rate)+.7))
			}
			left[1800], right[1800] = 128, -38.4
			l, err := NewLimiter(rate, p)
			if err != nil {
				t.Fatal(err)
			}
			if l.LatencyFrames() != lookahead+64 {
				t.Fatalf("rate=%d lookahead=%g latency=%d want %d", rate, lookaheadMs, l.LatencyFrames(), lookahead+64)
			}
			_, _, gains, req := cic26Drive(t, rate, p, left, right)
			releaseCoeff := 1 - math.Exp(-1/(releaseMs*.001*float64(rate)))
			ref := cic26ReferenceGains(req, lookahead, l.LatencyFrames(), len(gains), releaseCoeff)
			rAt := func(c int64) float64 {
				idx := c + limiterHalf
				if idx < 0 || idx >= int64(len(req)) {
					return 1
				}
				return req[idx]
			}
			for f := 0; f < len(gains); f++ {
				if math.Abs(gains[f]-ref[f]) > 1e-9 {
					t.Fatalf("rate=%d lookahead=%g frame=%d gain=%g reference=%g", rate, lookaheadMs, f, gains[f], ref[f])
				}
				o := int64(f - l.LatencyFrames())
				need := 1.0
				for c := o - limiterHalf; c <= o+limiterHalf; c++ {
					need = math.Min(need, rAt(c))
				}
				if gains[f] > need+1e-9 {
					t.Fatalf("rate=%d lookahead=%g frame=%d gain=%g exceeds requirement %g at output %d", rate, lookaheadMs, f, gains[f], need, o)
				}
			}
		}
	}
}

// cic26AssertReference drives a limiter and its detector probe over the
// signal and asserts the applied gain matches the independent reference
// envelope and meets every requirement in [o-32, o+32].
func cic26AssertReference(t *testing.T, rate int, p LimiterParams, left, right []float32) ([]float32, []float32, []float64) {
	t.Helper()
	outL, outR, gains, req := cic26Drive(t, rate, p, left, right)
	lookahead := cic26LookaheadFrames(rate, p.LookaheadMs)
	delay := lookahead + 64
	releaseCoeff := 1 - math.Exp(-1/(p.ReleaseMs*.001*float64(rate)))
	ref := cic26ReferenceGains(req, lookahead, delay, len(gains), releaseCoeff)
	rAt := func(c int64) float64 {
		idx := c + limiterHalf
		if idx < 0 || idx >= int64(len(req)) {
			return 1
		}
		return req[idx]
	}
	for f := range gains {
		if math.Abs(gains[f]-ref[f]) > 1e-9 {
			t.Fatalf("rate=%d lookahead=%g frame=%d gain=%g reference=%g", rate, p.LookaheadMs, f, gains[f], ref[f])
		}
		o := int64(f - delay)
		need := 1.0
		for c := o - limiterHalf; c <= o+limiterHalf; c++ {
			need = math.Min(need, rAt(c))
		}
		if gains[f] > need+1e-9 {
			t.Fatalf("rate=%d lookahead=%g frame=%d gain=%g exceeds requirement %g at output %d", rate, p.LookaheadMs, f, gains[f], need, o)
		}
	}
	return outL, outR, gains
}

// An isolated synthetic requirement must attack in exactly W steps at
// every depth, with no downward step above 1/W, and recover without a
// second dip. This drives envelopeTarget directly; the public-path
// tests above pin the same envelope through the detector.
func TestCIC26LimiterSyntheticAttackExactSteps(t *testing.T) {
	for _, tc := range []struct {
		rate        int
		lookaheadMs float64
	}{
		{44100, 1}, {48000, 3}, {48000, 5}, {96000, 10},
	} {
		lookahead := cic26LookaheadFrames(tc.rate, tc.lookaheadMs)
		for _, reductionDB := range []float64{0.5, 1, 6, 12} {
			target := dbGain(-reductionDB)
			lim, err := NewLimiter(tc.rate, LimiterParams{CeilingDBTP: -1, LookaheadMs: tc.lookaheadMs, ReleaseMs: 100})
			if err != nil {
				t.Fatal(err)
			}
			const cIso = 300
			delay := int64(lim.LatencyFrames())
			frames := cIso + int(delay) + 2*lookahead + 200
			targets := make([]float64, frames)
			for f := 0; f < frames; f++ {
				centre := int64(f - limiterHalf)
				required := 1.0
				if centre == cIso {
					required = target
				}
				targets[f] = lim.envelopeTarget(required, centre, int64(f)-delay)
			}
			at := func(o int64) float64 { return targets[o+delay] }
			first := int64(cIso - limiterHalf - lookahead + 1)
			full := int64(cIso - limiterHalf)
			steps := 0
			for o := first - 2; o < full+int64(lookahead); o++ {
				if at(o) < at(o-1)-1e-12 {
					steps++
				}
				if at(o-1)-at(o) > (1+1e-9)/float64(lookahead) {
					t.Fatalf("rate=%d lookahead=%g %gdB: downward step %g at output %d exceeds 1/W", tc.rate, tc.lookaheadMs, reductionDB, at(o-1)-at(o), o)
				}
			}
			if steps != lookahead {
				t.Fatalf("rate=%d lookahead=%g %gdB: %d downward steps, want exactly %d", tc.rate, tc.lookaheadMs, reductionDB, steps, lookahead)
			}
			if at(first-1) != 1 {
				t.Fatalf("rate=%d lookahead=%g %gdB: target %g before first step at output %d, want 1", tc.rate, tc.lookaheadMs, reductionDB, at(first-1), first-1)
			}
			if math.Abs(at(full)-target) > 1e-12 {
				t.Fatalf("rate=%d lookahead=%g %gdB: target %g at full output %d, want %g", tc.rate, tc.lookaheadMs, reductionDB, at(full), full, target)
			}
			// Recovery is separate and monotone: no second dip.
			for o := full + 1; o < full+int64(lookahead)+64; o++ {
				if at(o) < at(o-1)-1e-12 {
					t.Fatalf("rate=%d lookahead=%g %gdB: second dip at output %d: %g after %g", tc.rate, tc.lookaheadMs, reductionDB, o, at(o), at(o-1))
				}
			}
		}
	}
}

// Paired impulses at every listed spacing (including L/2, L and L+1 at
// L=144) must still meet the reference envelope and the internal ceiling.
func TestCIC26LimiterPairedImpulseSpacings(t *testing.T) {
	const rate = 48000
	p := LimiterParams{CeilingDBTP: -6, LookaheadMs: 3, ReleaseMs: 20}
	internal := dbGain(p.CeilingDBTP - limiterMarginDB)
	for _, spacing := range []int{1, 2, 3, 4, 5, 8, 16, 31, 32, 33, 63, 64, 65, 72, 144, 145} {
		const n = 1024
		left, right := make([]float32, n), make([]float32, n)
		left[200], right[200] = 64, -19.2
		left[200+spacing], right[200+spacing] = 128, -38.4
		outL, outR, _ := cic26AssertReference(t, rate, p, left, right)
		if peak := cic26SamplePeak(outL, outR); peak > internal*(1+math.Ldexp(1, -23)) {
			t.Fatalf("spacing=%d sample peak %g exceeds internal ceiling %g", spacing, peak, internal)
		}
	}
}

// Every block offset 0..255 (several wraparounds of the 64-tap detector
// ring, the 113-frame audio ring and the 128-entry minimum deque at
// this configuration), first frame included.
func TestCIC26LimiterEveryBlockOffset(t *testing.T) {
	const rate = 48000
	p := LimiterParams{CeilingDBTP: -12, LookaheadMs: 1, ReleaseMs: 20}
	internal := dbGain(p.CeilingDBTP - limiterMarginDB)
	for at := 0; at < 256; at++ {
		const n = 1024
		left, right := make([]float32, n), make([]float32, n)
		left[at], right[at] = 64, -64
		l, r := renderLimiter(t, rate, p, left, right)
		if peak := cic26SamplePeak(l, r); peak > internal*(1+math.Ldexp(1, -23)) {
			t.Fatalf("at=%d sample peak %g exceeds internal ceiling %g", at, peak, internal)
		}
	}
}

// 45-degree Fs/4 bursts across the rate/lookahead sweep: the linked
// gain must keep R = L/2 exact (right is exactly left/2), and the
// whole-output 32-phase oracle must meet the requested ceiling + 0.01 dB.
func TestCIC26LimiterQuarterRateBurstSweep(t *testing.T) {
	const n = 2048
	for _, rate := range []int{44100, 48000, 96000} {
		for _, lookaheadMs := range []float64{1, 3, 5, 10} {
			left, right := make([]float32, n), make([]float32, n)
			for i := range left {
				x := 2 * math.Sin(math.Pi*.5*float64(i)+math.Pi*.25)
				if i < 128 {
					x *= float64(i) / 128
				} else if i > n-129 {
					x *= float64(n-i-1) / 128
				}
				left[i] = float32(x)
				right[i] = float32(float64(left[i]) * .5)
			}
			p := LimiterParams{CeilingDBTP: -1, LookaheadMs: lookaheadMs, ReleaseMs: 100}
			l, r := renderLimiter(t, rate, p, left, right)
			for i := range l {
				if l[i] != r[i]*2 {
					t.Fatalf("rate=%d lookahead=%g frame=%d: R != L/2 (%g vs %g)", rate, lookaheadMs, i, r[i], l[i])
				}
			}
			if peak := oraclePeak(l, r); peak > dbGain(-1+0.01) {
				t.Fatalf("rate=%d lookahead=%g oracle peak %g (%.3f dBTP) exceeds -1 dBTP + 0.01 dB", rate, lookaheadMs, peak, 20*math.Log10(peak))
			}
		}
	}
}

// An isolated impulse's gain falls to one trough, recovers monotonically
// (no unprovoked second dip) and returns to unity in silence.
func TestCIC26LimiterIsolatedImpulseRecovery(t *testing.T) {
	const rate = 48000
	p := LimiterParams{CeilingDBTP: -6, LookaheadMs: 3, ReleaseMs: 20}
	const n = 16384
	left, right := make([]float32, n), make([]float32, n)
	left[1000], right[1000] = 128, -38.4
	_, _, gains := cic26AssertReference(t, rate, p, left, right)
	lastFloor := 0
	for i, g := range gains {
		if g <= gains[lastFloor] {
			lastFloor = i
		}
	}
	for i := lastFloor + 1; i < len(gains); i++ {
		if gains[i] < gains[i-1]-1e-12 {
			t.Fatalf("second gain dip at %d: %g after %g", i, gains[i], gains[i-1])
		}
	}
	if gains[len(gains)-1] < 0.999 {
		t.Fatalf("gain did not recover in silence: final %g", gains[len(gains)-1])
	}
}

// Runtime: zero allocations in Process and Reset, Reset identical to
// fresh construction (bit-exact outputs and gains over a programme
// longer than every ring), power-of-two deque sizes, and running-sum
// stability over a simulated 10 minutes of alternating silence and
// full attenuation driven through the envelope.
func TestCIC26LimiterRuntimeResetAndLongRun(t *testing.T) {
	lim, err := NewLimiter(96000, LimiterParams{CeilingDBTP: -12, LookaheadMs: 10, ReleaseMs: 100})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 1000; i++ {
		lim.Process(4, -4)
	}
	if allocs := testing.AllocsPerRun(1000, func() { lim.Process(4, -4) }); allocs != 0 {
		t.Fatalf("Process allocated %g times per call, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(100, func() { lim.Reset() }); allocs != 0 {
		t.Fatalf("Reset allocated %g times per call, want 0", allocs)
	}

	// Deque sizes: next power of two at or above L+66.
	for _, tc := range []struct {
		rate        int
		lookaheadMs float64
		want        int
	}{
		{44100, 1, 128}, {48000, 3, 256}, {48000, 5, 512}, {96000, 10, 2048},
	} {
		l, err := NewLimiter(tc.rate, LimiterParams{CeilingDBTP: -1, LookaheadMs: tc.lookaheadMs, ReleaseMs: 100})
		if err != nil {
			t.Fatal(err)
		}
		lookahead := cic26LookaheadFrames(tc.rate, tc.lookaheadMs)
		if len(l.mQueue) != tc.want || len(l.mQueue) < lookahead+66 {
			t.Fatalf("rate=%d lookahead=%g deque size=%d, want %d (>= L+66=%d)", tc.rate, tc.lookaheadMs, len(l.mQueue), tc.want, lookahead+66)
		}
		if len(l.avg) != lookahead {
			t.Fatalf("rate=%d lookahead=%g averaging ring=%d, want %d", tc.rate, tc.lookaheadMs, len(l.avg), lookahead)
		}
	}

	// Reset equals fresh construction, bit for bit, over a hot
	// programme that wraps every ring more than once.
	p := LimiterParams{CeilingDBTP: -6, LookaheadMs: 10, ReleaseMs: 20}
	const rate = 96000
	const n = 5000
	progL, progR := make([]float32, n), make([]float32, n)
	state := uint32(12345)
	for i := range progL {
		state = state*1664525 + 1013904223
		progL[i] = float32(int32(state)) / (1 << 31) * 64
		state = state*1664525 + 1013904223
		progR[i] = float32(int32(state)) / (1 << 31) * 64
	}
	run := func(l *Limiter) ([]float32, []float32, []float64) {
		outsL, outsR := make([]float32, n), make([]float32, n)
		gains := make([]float64, n)
		for i := range progL {
			outsL[i], outsR[i] = l.Process(progL[i], progR[i])
			gains[i] = l.gain
		}
		return outsL, outsR, gains
	}
	a, err := NewLimiter(rate, p)
	if err != nil {
		t.Fatal(err)
	}
	aL, aR, aG := run(a)
	a.Reset()
	bL, bR, bG := run(a)
	fresh, err := NewLimiter(rate, p)
	if err != nil {
		t.Fatal(err)
	}
	fL, fR, fG := run(fresh)
	for i := range aL {
		if bL[i] != aL[i] || bR[i] != aR[i] || bG[i] != aG[i] || fL[i] != aL[i] || fR[i] != aR[i] || fG[i] != aG[i] {
			t.Fatalf("frame %d after Reset differs from fresh/first run: (%g,%g,%g) vs (%g,%g,%g) vs (%g,%g,%g)",
				i, bL[i], bR[i], bG[i], fL[i], fR[i], fG[i], aL[i], aR[i], aG[i])
		}
	}

	// Ten simulated minutes at 48 kHz through the envelope with
	// requirements that are not exactly representable and swing in
	// magnitude: blocks of 1, 1e-12, 0.1 and 1/3. Every frame the
	// target must meet the relative deadline bound
	// target <= need*(1+1e-12), where need is the smallest
	// requirement in [o-H, o+H]; sampled frames also check the
	// running sum against a compensated sum of the ring, which a
	// drifting sum (e.g. with the W-frame recompute removed) breaks.
	// Afterwards the target settles at unity.
	env, err := NewLimiter(48000, LimiterParams{CeilingDBTP: -1, LookaheadMs: 3, ReleaseMs: 100})
	if err != nil {
		t.Fatal(err)
	}
	blockValues := []float64{1, 1e-12, 0.1, 1.0 / 3.0}
	reqAt := func(c int64) float64 {
		if c < -limiterHalf {
			return 1 // centres before the first driven frame are unity
		}
		return blockValues[(c/4800)%4]
	}
	delay := int64(env.LatencyFrames())
	win := make([]peakEntry, 128)
	winHead, winCount := 0, 0
	const total = 10 * 60 * 48000
	maxDrift := 0.0
	for f := 0; f < total; f++ {
		centre := int64(f - limiterHalf)
		out := int64(f) - delay
		target := env.envelopeTarget(reqAt(centre), centre, out)
		if target < 0 || target > 1 {
			t.Fatalf("frame=%d target=%g outside [0,1]", f, target)
		}
		pushMin(win, &winHead, &winCount, peakEntry{frame: out + limiterHalf, value: reqAt(out + limiterHalf)})
		expireMin(win, &winHead, &winCount, out-limiterHalf)
		need := win[winHead].value
		if target > need*(1+1e-12) {
			t.Fatalf("frame=%d target=%g exceeds requirement %g by more than 1e-12 relative after long alternating run", f, target, need)
		}
		if f%997 == 0 {
			s, c := 0.0, 0.0
			for _, v := range env.avg {
				t2 := s + v
				if math.Abs(s) >= math.Abs(v) {
					c += (s - t2) + v
				} else {
					c += (v - t2) + s
				}
				s = t2
			}
			drift := math.Abs((env.avgSum + env.avgComp) - (s + c))
			maxDrift = math.Max(maxDrift, drift)
			if bound := 1e-13; drift > bound {
				t.Fatalf("frame=%d running sum drift %g exceeds bound %g", f, drift, bound)
			}
		}
	}
	t.Logf("long-run running-sum drift max %g (bound %g)", maxDrift, 1e-13)
	for f := 0; f < 3*env.lookahead+64; f++ {
		centre := int64(total + f - limiterHalf)
		env.envelopeTarget(1, centre, int64(total+f)-delay)
	}
	centre := int64(total + 3*env.lookahead + 64 - limiterHalf)
	if target := env.envelopeTarget(1, centre, int64(total+3*env.lookahead+64)-delay); math.Abs(target-1) > 1e-12 {
		t.Fatalf("target=%g after settling at unity, want 1 within recomputed-sum rounding", target)
	}
}

// Characterisation of the known near-Nyquist detector limit: at
// 44.1 kHz / 1 ms / -1 dBTP a 0.495*fs tone 3 dB over the internal
// ceiling overshoots the requested ceiling on the whole-output
// oracle. This pins the worst phase of this fixture (n=2400, 20 ms
// release, right=-x, phases 0, 0.7 and 1.9), measured on the whole
// output: the worst phase reads about +0.44 dB. Pin the measured
// maximum with the brief's 0.1 dB window so a move larger than that
// in either direction is noticed; this is not a guarantee.
func TestCIC26LimiterNearNyquistCharacterisation(t *testing.T) {
	const rate = 44100
	p := LimiterParams{CeilingDBTP: -1, LookaheadMs: 1, ReleaseMs: 20}
	const n = 2400
	amp := dbGain(-1 - limiterMarginDB + 3)
	worst := math.Inf(-1)
	for _, phase := range []float64{0, .7, 1.9} {
		left, right := make([]float32, n), make([]float32, n)
		for i := range left {
			x := amp * math.Sin(2*math.Pi*0.495*float64(i)+phase)
			left[i], right[i] = float32(x), float32(-x)
		}
		l, r := renderLimiter(t, rate, p, left, right)
		overDB := 20 * math.Log10(oraclePeak(l, r)/dbGain(-1))
		t.Logf("phase %g near-Nyquist whole-output oracle overshoot: %+.3f dB over requested ceiling", phase, overDB)
		worst = math.Max(worst, overDB)
	}
	const want = 0.43
	if math.Abs(worst-want) > 0.1 {
		t.Fatalf("near-Nyquist worst-phase overshoot %+.3f dB moved more than 0.1 dB from pinned %+.2f dB", worst, want)
	}
}

// An isolated deep requirement must meet its relative deadline bound
// at every phase relative to the W-frame recompute of the running
// sum: at output c-H the averaging ring holds only that requirement,
// so the target must neither exceed it nor fall below it by more
// than 1e-12 relative, whatever the depth.
func TestCIC26dLimiterIsolatedDeepRequirementPhases(t *testing.T) {
	const rate = 48000
	p := LimiterParams{CeilingDBTP: -1, LookaheadMs: 3, ReleaseMs: 100}
	lookahead := cic26LookaheadFrames(rate, p.LookaheadMs)
	for _, deep := range []float64{1e-12, 1e-14, 3e-16, 1e-17, 1e-20, 1e-30} {
		for phase := 0; phase < lookahead; phase++ {
			env, err := NewLimiter(rate, p)
			if err != nil {
				t.Fatal(err)
			}
			delay := int64(env.LatencyFrames())
			c0 := int64(1000 + phase)
			deadline := c0 - limiterHalf
			found := false
			for f := int64(0); f < deadline+delay+2; f++ {
				centre := f - limiterHalf
				required := 1.0
				if centre == c0 {
					required = deep
				}
				out := f - delay
				target := env.envelopeTarget(required, centre, out)
				if out == deadline {
					found = true
					if target > deep*(1+1e-12) {
						t.Fatalf("deep=%g phase=%d target=%g at deadline output %d exceeds requirement by more than 1e-12 relative", deep, phase, target, out)
					}
					if target < deep*(1-1e-12) {
						t.Fatalf("deep=%g phase=%d target=%g at deadline output %d falls below requirement by more than 1e-12 relative", deep, phase, target, out)
					}
				}
			}
			if !found {
				t.Fatalf("deep=%g phase=%d deadline output %d never driven", deep, phase, deadline)
			}
		}
	}
}

// Hot impulses from 1e3 to 1e30 through Process: at every frame the
// applied gain must meet the relative deadline bound against the
// smallest requirement in its constrained window, the sample peak
// must meet the internal ceiling, and GainReductionDB must stay
// finite (a gain of exactly 0 must not report +Inf).
func TestCIC26dLimiterHotImpulseSweep(t *testing.T) {
	// A gain of exactly 0 must report a finite reduction, not +Inf.
	zero, err := NewLimiter(48000, DefaultLimiterParams())
	if err != nil {
		t.Fatal(err)
	}
	zero.gain = 0
	if red := zero.GainReductionDB(); math.IsInf(red, 0) || math.IsNaN(red) || red < 6000 {
		t.Fatalf("gain 0 GainReductionDB=%g, want finite reduction of the smallest nonzero float64 gain (about 6466 dB)", red)
	}
	for _, cfg := range []struct {
		rate        int
		lookaheadMs float64
	}{{48000, 5}, {96000, 10}, {44100, 1}} {
		p := LimiterParams{CeilingDBTP: -1, LookaheadMs: cfg.lookaheadMs, ReleaseMs: 100}
		internal := dbGain(p.CeilingDBTP - limiterMarginDB)
		for _, amp := range []float32{1e3, 1e6, 1e9, 1e12, 1e15, 1e18, 1e21, 1e24, 1e27, 1e30} {
			const at = 1000
			const n = 4096
			lim, err := NewLimiter(cfg.rate, p)
			if err != nil {
				t.Fatal(err)
			}
			probe, err := NewLimiter(cfg.rate, p)
			if err != nil {
				t.Fatal(err)
			}
			frames := n + lim.LatencyFrames()
			outL, outR := make([]float32, 0, frames), make([]float32, 0, frames)
			gains, req := make([]float64, 0, frames), make([]float64, 0, frames)
			for i := 0; i < frames; i++ {
				a, b := float32(0), float32(0)
				if i == at {
					a, b = amp, -amp*.3
				}
				probe.frames = int64(i)
				required := 1.0
				if peak := probe.detector(float64(a), float64(b)); peak > probe.ceiling {
					required = probe.ceiling / peak
				}
				req = append(req, required)
				ol, or_ := lim.Process(a, b)
				outL, outR = append(outL, ol), append(outR, or_)
				if red := lim.GainReductionDB(); math.IsInf(red, 0) || math.IsNaN(red) {
					t.Fatalf("rate=%d lookahead=%g amp=%g frame=%d gain=%g GainReductionDB=%g is not finite", cfg.rate, cfg.lookaheadMs, amp, i, lim.gain, red)
				}
				gains = append(gains, lim.gain)
			}
			if peak := cic26SamplePeak(outL, outR); peak > internal*(1+math.Ldexp(1, -23)) {
				t.Fatalf("rate=%d lookahead=%g amp=%g sample peak %g (%.3f dBTP) exceeds internal ceiling %g", cfg.rate, cfg.lookaheadMs, amp, peak, 20*math.Log10(peak), internal)
			}
			delay := int64(lim.LatencyFrames())
			for f, g := range gains {
				o := int64(f) - delay
				need := 1.0
				for c := o - limiterHalf; c <= o+limiterHalf; c++ {
					if idx := c + limiterHalf; idx >= 0 && idx < int64(len(req)) {
						need = math.Min(need, req[idx])
					}
				}
				if g > need*(1+1e-12) {
					t.Fatalf("rate=%d lookahead=%g amp=%g frame=%d gain=%g exceeds requirement %g by more than 1e-12 relative", cfg.rate, cfg.lookaheadMs, amp, f, g, need)
				}
			}
		}
	}
}

// The minimum deque peaks at L+66 entries inside a call (push before
// expire), L+65 after it returns. Choose lookaheads whose L+65 is
// exactly a power of two so reserving only L+65 entries provably
// overflows: L=63 (44.1 kHz, 1.42 ms) and L=959 (96 kHz, 9.98 ms).
// A strictly increasing requirement never pops the deque from the
// back, so it fills to capacity; the deque head must equal the
// brute-force window minimum at every frame.
func TestCIC26dLimiterMinimumDequeCapacity(t *testing.T) {
	for _, tc := range []struct {
		rate        int
		lookaheadMs float64
		wantSize    int
	}{{44100, 1.42, 256}, {96000, 9.98, 2048}} {
		p := LimiterParams{CeilingDBTP: -6, LookaheadMs: tc.lookaheadMs, ReleaseMs: 100}
		l, err := NewLimiter(tc.rate, p)
		if err != nil {
			t.Fatal(err)
		}
		lookahead := cic26LookaheadFrames(tc.rate, tc.lookaheadMs)
		if len(l.mQueue) != tc.wantSize || len(l.mQueue) < lookahead+66 {
			t.Fatalf("rate=%d lookahead=%g deque size=%d, want %d (>= L+66=%d)", tc.rate, tc.lookaheadMs, len(l.mQueue), tc.wantSize, lookahead+66)
		}
		if len(l.xQueue) < lookahead+1 {
			t.Fatalf("rate=%d lookahead=%g ring-maximum deque size=%d, want >= L+1=%d", tc.rate, tc.lookaheadMs, len(l.xQueue), lookahead+1)
		}
		if len(l.yQueue) < lookahead+1 {
			t.Fatalf("rate=%d lookahead=%g ring-minimum deque size=%d, want >= L+1=%d", tc.rate, tc.lookaheadMs, len(l.yQueue), lookahead+1)
		}
		reqAt := func(c int64) float64 { return 0.02 + float64(c+10000)*1e-6 }
		delay := int64(l.LatencyFrames())
		maxCount := 0
		for f := 0; f < 3*(lookahead+200); f++ {
			centre := int64(f - limiterHalf)
			out := int64(f) - delay
			l.envelopeTarget(reqAt(centre), centre, out)
			maxCount = max(maxCount, l.mCount)
			brute := reqAt(centre)
			lo := out - limiterHalf
			if lo < -limiterHalf {
				lo = -limiterHalf // centres before the first driven frame were never fed
			}
			for c := lo; c < centre; c++ {
				brute = math.Min(brute, reqAt(c))
			}
			if got := l.mQueue[l.mHead].value; got != brute {
				t.Fatalf("rate=%d lookahead=%g frame=%d deque head %g, brute-force minimum %g", tc.rate, tc.lookaheadMs, f, got, brute)
			}
		}
		if maxCount != lookahead+65 {
			t.Fatalf("rate=%d lookahead=%g deque peak after calls %d entries, want L+65=%d", tc.rate, tc.lookaheadMs, maxCount, lookahead+65)
		}
	}
}

// CIC-26e: the Neumaier branch for |x| > |sum| must preserve the small
// sum in the compensation; always taking the other branch loses it.
func TestCIC26eCompensatedAddPreservesSmallOperand(t *testing.T) {
	cases := []struct{ sum, comp, x, wantSum, wantComp float64 }{
		{1e-20, 0, 1, 1, 1e-20},
		{1, 0, 1e-20, 1, 1e-20},
		{0, 0, 1, 1, 0},
		{144, 0, -1, 143, 0},
	}
	for _, tc := range cases {
		sum, comp := compensatedAdd(tc.sum, tc.comp, tc.x)
		if sum != tc.wantSum || comp != tc.wantComp {
			t.Fatalf("compensatedAdd(%g,%g,%g) = (%g,%g), want (%g,%g)", tc.sum, tc.comp, tc.x, sum, comp, tc.wantSum, tc.wantComp)
		}
	}
}

// CIC-26e: through Process, impulses of 1e17 and 1e20 (and a float32-max
// impulse) must report the reduction the impulse actually needs,
// 20*log10(amp/internal ceiling), within 0.01 dB, and the gain must
// never be exactly 0 for finite input.
func TestCIC26eLimiterExtremeImpulseReduction(t *testing.T) {
	for _, cfg := range []struct {
		rate        int
		lookaheadMs float64
	}{{48000, 3}, {96000, 10}} {
		p := LimiterParams{CeilingDBTP: -1, LookaheadMs: cfg.lookaheadMs, ReleaseMs: 100}
		internal := dbGain(p.CeilingDBTP - limiterMarginDB)
		for _, amp := range []float32{1e17, 1e20, 3e38} {
			lim, err := NewLimiter(cfg.rate, p)
			if err != nil {
				t.Fatal(err)
			}
			const at = 1000
			const n = 6000
			minGain, maxRed := 1.0, 0.0
			for i := 0; i < n+lim.LatencyFrames(); i++ {
				a, b := float32(0), float32(0)
				if i == at {
					a, b = amp, -amp*.3
				}
				lim.Process(a, b)
				if lim.gain == 0 {
					t.Fatalf("rate=%d lookahead=%g amp=%g frame=%d gain is exactly 0", cfg.rate, cfg.lookaheadMs, amp, i)
				}
				minGain = math.Min(minGain, lim.gain)
				maxRed = math.Max(maxRed, lim.GainReductionDB())
			}
			need := 20 * math.Log10(float64(amp)/internal)
			if math.Abs(maxRed-need) > 0.01 {
				t.Fatalf("rate=%d lookahead=%g amp=%g max reduction %.4f dB, want %.4f dB within 0.01 dB (min gain %g)", cfg.rate, cfg.lookaheadMs, amp, maxRed, need, minGain)
			}
			t.Logf("rate=%d lookahead=%g amp=%g max reduction %.4f dB need %.4f dB min gain %g", cfg.rate, cfg.lookaheadMs, amp, maxRed, need, minGain)
		}
	}
}

// CIC-26e: at power-of-two lookaheads W=64 and W=128 the ring-maximum
// and ring-minimum deque heads must equal brute-force extrema of the
// averaging ring every frame over 20,000 frames of strictly
// decreasing, strictly increasing and near-zero runs, including after
// Reset. Those increasing runs are only W+10 centres long and are
// masked by the near-zero run, so the extended minima never rise for
// W+1 frames and they do not fill the minimum deque. A second phase
// therefore drives a requirement that rises steadily over 5,000-frame
// runs (more than 2W+66 centres): the extended minima then rise for
// W+1 frames and fill the minimum deque. Both deques must reach
// W+1 entries, the largest count either can hold between calls.
func TestCIC26eLimiterAvgDequeMatchesRing(t *testing.T) {
	for _, cfg := range []struct {
		rate        int
		lookaheadMs float64
		wantW       int
	}{{44100, 1.45, 64}, {96000, 1.3333, 128}} {
		env, err := NewLimiter(cfg.rate, LimiterParams{CeilingDBTP: -1, LookaheadMs: cfg.lookaheadMs, ReleaseMs: 100})
		if err != nil {
			t.Fatal(err)
		}
		if env.lookahead != cfg.wantW {
			t.Fatalf("rate=%d lookahead=%g W=%d, want %d", cfg.rate, cfg.lookaheadMs, env.lookahead, cfg.wantW)
		}
		W := int64(cfg.wantW)
		delay := int64(env.LatencyFrames())
		reqAt := func(f int64) float64 {
			run := W + 10
			pos := f % (3 * run)
			switch {
			case pos < run:
				return math.Exp(-0.001 * float64(pos))
			case pos < 2*run:
				return 0.05 + 0.85*float64(pos-run)/float64(run)
			default:
				return 1e-18
			}
		}
		var base int64
		maxXCount, maxYCount := 0, 0
		for f := int64(0); f < 20000; f++ {
			if f == 10000 {
				env.Reset()
				base = f
			}
			g := f - base
			ringMax := math.Inf(-1)
			ringMin := math.Inf(1)
			for _, v := range env.avg {
				ringMax = math.Max(ringMax, v)
				ringMin = math.Min(ringMin, v)
			}
			h, c := env.xHead, env.xCount
			expireMin(env.xQueue, &h, &c, env.avgSeq-W)
			if c == 0 {
				t.Fatalf("W=%d frame=%d max deque empty, ring max %g (not seeded?)", W, f, ringMax)
			}
			if got := env.xQueue[h].value; got != ringMax {
				t.Fatalf("W=%d frame=%d deque max %g, brute-force ring max %g", W, f, got, ringMax)
			}
			hy, cy := env.yHead, env.yCount
			expireMin(env.yQueue, &hy, &cy, env.avgSeq-W)
			if cy == 0 {
				t.Fatalf("W=%d frame=%d min deque empty, ring min %g (not seeded?)", W, f, ringMin)
			}
			if got := env.yQueue[hy].value; got != ringMin {
				t.Fatalf("W=%d frame=%d deque min %g, brute-force ring min %g", W, f, got, ringMin)
			}
			centre := g - limiterHalf
			out := g - delay
			env.envelopeTarget(reqAt(g), centre, out)
			maxXCount = max(maxXCount, env.xCount)
			maxYCount = max(maxYCount, env.yCount)
		}
		// Rising-requirement phase: a decaying hot signal, whose
		// requirement rises steadily, so the extended minima rise
		// steadily too and fill the ring-minimum deque (the
		// maximum deque stays at one entry here). 20,000 frames in
		// 5,000-frame rising runs, far more than the 2W+66 centres
		// needed for the minima to start rising and fill it.
		for f := int64(0); f < 20000; f++ {
			if f == 0 {
				env.Reset()
			}
			ringMax := math.Inf(-1)
			ringMin := math.Inf(1)
			for _, v := range env.avg {
				ringMax = math.Max(ringMax, v)
				ringMin = math.Min(ringMin, v)
			}
			h, c := env.xHead, env.xCount
			expireMin(env.xQueue, &h, &c, env.avgSeq-W)
			if c == 0 {
				t.Fatalf("W=%d frame=%d max deque empty, ring max %g (not seeded?)", W, 20000+f, ringMax)
			}
			if got := env.xQueue[h].value; got != ringMax {
				t.Fatalf("W=%d frame=%d deque max %g, brute-force ring max %g", W, 20000+f, got, ringMax)
			}
			hy, cy := env.yHead, env.yCount
			expireMin(env.yQueue, &hy, &cy, env.avgSeq-W)
			if cy == 0 {
				t.Fatalf("W=%d frame=%d min deque empty, ring min %g (not seeded?)", W, 20000+f, ringMin)
			}
			if got := env.yQueue[hy].value; got != ringMin {
				t.Fatalf("W=%d frame=%d deque min %g, brute-force ring min %g", W, 20000+f, got, ringMin)
			}
			req := 1e-3 * math.Exp(1e-4*float64(f%5000))
			env.envelopeTarget(req, f-limiterHalf, f-delay)
			maxXCount = max(maxXCount, env.xCount)
			maxYCount = max(maxYCount, env.yCount)
		}
		if maxXCount != cfg.wantW+1 {
			t.Fatalf("W=%d largest ring-maximum deque count %d, want W+1=%d", W, maxXCount, cfg.wantW+1)
		}
		if maxYCount != cfg.wantW+1 {
			t.Fatalf("W=%d largest ring-minimum deque count %d, want W+1=%d", W, maxYCount, cfg.wantW+1)
		}
	}
}

// CIC-26e: the target must be formed from the compensated sum
// (avgSum+avgComp)/W, clamped to the ring maximum and floored at
// the ring minimum, every frame; a
// target built from avgSum alone drifts from that value whenever the
// compensation is nonzero and the clamp is not masking it.
func TestCIC26eLimiterTargetUsesCompensatedSum(t *testing.T) {
	env, err := NewLimiter(48000, LimiterParams{CeilingDBTP: -1, LookaheadMs: 3, ReleaseMs: 100})
	if err != nil {
		t.Fatal(err)
	}
	W := int64(env.lookahead)
	delay := int64(env.LatencyFrames())
	blocks := []float64{1, 1e-12, 0.1, 1.0 / 3.0, 1e-18, 0.7}
	sawComp := false
	for f := int64(0); f < 30000; f++ {
		ringMax := math.Inf(-1)
		ringMin := math.Inf(1)
		for _, v := range env.avg {
			ringMax = math.Max(ringMax, v)
			ringMin = math.Min(ringMin, v)
		}
		want := (env.avgSum + env.avgComp) / float64(W)
		if env.avgComp != 0 {
			sawComp = true
		}
		if want > ringMax {
			want = ringMax
		}
		if want < ringMin {
			want = ringMin
		}
		if want > 1 {
			want = 1
		}
		if want < 0 {
			want = 0
		}
		centre := f - limiterHalf
		out := f - delay
		// Alternate blocks by centre so the extended minima swing.
		c := centre
		if c < 0 {
			c = 0
		}
		req := blocks[(c/4800)%int64(len(blocks))]
		got := env.envelopeTarget(req, centre, out)
		if got != want {
			t.Fatalf("frame=%d target %g, want compensated-sum target %g (avgSum=%g avgComp=%g ringMax=%g)", f, got, want, env.avgSum, env.avgComp, ringMax)
		}
	}
	if !sawComp {
		t.Fatalf("compensation was never nonzero; test would not catch dropping it")
	}
}

// CIC-26e: seeding. A first-frame deep requirement (as from a ~1e19
// first-sample impulse) enters the averaging ring while the ring still
// holds most of its initial unity entries, so the true average is
// still near unity and the target must stay near that average. If the
// initial unity entries are not seeded into the ring deques, the
// maximum clamp spuriously drops the target to the deep entry. The
// same must hold after Reset. Through Process, a 1e19 impulse on the
// very first sample likewise must not drop the gain prematurely.
func TestCIC26eLimiterSeeding(t *testing.T) {
	const deep = 1e-12
	runSeeded := func(t *testing.T, env *Limiter) {
		t.Helper()
		delay := int64(env.LatencyFrames())
		for f := int64(0); f < 4*int64(env.lookahead); f++ {
			sum := 0.0
			for _, v := range env.avg {
				sum += v
			}
			exactAvg := sum / float64(env.lookahead)
			centre := f - limiterHalf
			out := f - delay
			target := env.envelopeTarget(deep, centre, out)
			if target < exactAvg*(1-1e-9) || target > exactAvg*(1+1e-9) {
				t.Fatalf("frame=%d target=%g, ring average=%g (initial unity entries not seeded?)", f, target, exactAvg)
			}
		}
	}
	fresh, err := NewLimiter(48000, LimiterParams{CeilingDBTP: -1, LookaheadMs: 3, ReleaseMs: 100})
	if err != nil {
		t.Fatal(err)
	}
	t.Run("construction", func(t *testing.T) { runSeeded(t, fresh) })

	used, err := NewLimiter(48000, LimiterParams{CeilingDBTP: -1, LookaheadMs: 3, ReleaseMs: 100})
	if err != nil {
		t.Fatal(err)
	}
	for f := int64(0); f < 5000; f++ {
		used.envelopeTarget(1, f-limiterHalf, f-int64(used.LatencyFrames()))
	}
	used.Reset()
	t.Run("after-reset", func(t *testing.T) { runSeeded(t, used) })

	t.Run("process-first-sample", func(t *testing.T) {
		lim, err := NewLimiter(48000, LimiterParams{CeilingDBTP: -1, LookaheadMs: 3, ReleaseMs: 100})
		if err != nil {
			t.Fatal(err)
		}
		delay := lim.LatencyFrames()
		// Frame whose output is -100 (before the first audible frame):
		// the gain there must still be following the ring average,
		// not a spurious clamp to the deep entry.
		probeFrame := delay - 100
		var gainAtProbe float64
		for i := 0; i < delay+1000; i++ {
			a := float32(0)
			if i == 0 {
				a = 1e19
			}
			lim.Process(a, 0)
			if i == probeFrame {
				gainAtProbe = lim.gain
			}
		}
		t.Logf("first-sample 1e19 impulse: gain at output -100 = %g", gainAtProbe)
		if gainAtProbe < 0.1 {
			t.Fatalf("gain at output -100 = %g after first-sample impulse, want > 0.1 (premature drop from unseeded deque)", gainAtProbe)
		}
	})
}

// CIC-26e: the compensated running sum must track a compensated sum
// recomputed from the averaging ring throughout a transition from
// unity to a deep requirement (relative drift at most 1e-9), and at
// every W-frame rebuild boundary it must be exactly that recomputed
// sum. The deep requirement starts 10 frames in, so the ring becomes
// all-deep between rebuild boundaries: a running sum that folds
// m-old into one plain difference loses every deep m replacing a
// unity entry and ends that window at 0 instead of W*deep, and a
// limiter with the rebuild removed never reproduces the recomputed
// (sum, comp) pair at the boundary even when the totals agree.
func TestCIC26eLimiterRunningSumMatchesRing(t *testing.T) {
	env, err := NewLimiter(48000, LimiterParams{CeilingDBTP: -1, LookaheadMs: 3, ReleaseMs: 100})
	if err != nil {
		t.Fatal(err)
	}
	W := int64(env.lookahead)
	delay := int64(env.LatencyFrames())
	recompute := func() (float64, float64) {
		sum, comp := 0.0, 0.0
		for _, v := range env.avg {
			sum, comp = compensatedAdd(sum, comp, v)
		}
		return sum, comp
	}
	for f := int64(0); f < 3*W; f++ {
		rs, rc := recompute()
		total := rs + rc
		running := env.avgSum + env.avgComp
		if math.Abs(running-total) > 1e-9*math.Abs(total) {
			t.Fatalf("frame=%d running sum %g, recomputed ring sum %g (relative drift exceeds 1e-9)", f, running, total)
		}
		req := 1.0
		if f >= 10 {
			req = 1e-20
		}
		centre := f - limiterHalf
		env.envelopeTarget(req, centre, f-delay)
		if (f+1)%W == 0 {
			rs, rc := recompute()
			if env.avgSum != rs || env.avgComp != rc {
				t.Fatalf("frame=%d after rebuild-boundary call running sum=(%g,%g), recomputed=(%g,%g)", f, env.avgSum, env.avgComp, rs, rc)
			}
		}
	}
}
