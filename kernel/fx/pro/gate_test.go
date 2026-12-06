//go:build !tinygo

package pro

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/internal/bitdigest"
)

const gateRate = 48_000

// square returns a +-amp square wave of the given period in frames: its
// absolute value is constant, so the gate sees a steady level.
func square(i, period int, amp float32) float32 {
	if (i/(period/2))%2 == 0 {
		return amp
	}
	return -amp
}

func dbAmp(db float64) float32 { return float32(dbGain(db)) }

func mustGate(t *testing.T, p GateParams) *Gate {
	t.Helper()
	g, err := NewGate(gateRate, p)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

const gateDigest = "b29da40ede8577601de8dd87d1d73b2b439b6099528e8c456cfa9ce5064249f7"

func TestGateDigest(t *testing.T) {
	d := bitdigest.New()
	for i, p := range []GateParams{
		DefaultGateParams(),
		{ThresholdDB: -30, RangeDB: 40, Ratio: 2, HysteresisDB: 6, AttackMS: 0.5, HoldMS: 10, ReleaseMS: 60, LookaheadMS: 3},
		{ThresholdDB: -50, RangeDB: 90, Ratio: 8, HysteresisDB: 0, AttackMS: 20, HoldMS: 0, ReleaseMS: 5, KeyHighpassHz: 120, KeyLowpassHz: 8000},
	} {
		g, err := NewGate([]int{48_000, 44_100, 96_000}[i], p)
		if err != nil {
			t.Fatal(err)
		}
		// 2 seconds at 48 kHz, scaled by powers of two so the input is exact.
		feedProgram(d, g.Process, 96_000, uint32(i)+91, 1, func() []float64 { return []float64{g.gainDB, g.env} })
	}
	checkProDigest(t, "gate", d, gateDigest)
}

func TestGateOpenPassesInputBitForBitAfterLookahead(t *testing.T) {
	g := mustGate(t, GateParams{ThresholdDB: -40, RangeDB: 60, Ratio: 100, HysteresisDB: 3, AttackMS: 1, HoldMS: 50, ReleaseMS: 120, LookaheadMS: 2})
	d := g.LatencyFrames()
	if d != 96 {
		t.Fatalf("latency = %d, want 96", d)
	}
	n := 4800
	in := make([]float32, n)
	for i := range in {
		in[i] = square(i, 100, 0.25) * (1 + float32(i%7)/64)
	}
	for i := 0; i < n; i++ {
		l, r := g.Process(in[i], -in[i])
		if i >= d {
			if l != in[i-d] || r != -in[i-d] {
				t.Fatalf("frame %d: got %v,%v want %v", i, l, r, in[i-d])
			}
		}
	}
	if g.GainReductionDB() != 0 {
		t.Fatalf("an open gate cuts %v dB", g.GainReductionDB())
	}
}

func TestGateCutsSteadySignalBelowThreshold(t *testing.T) {
	for _, tc := range []struct {
		ratio, want float64
	}{{100, 60}, {2, 20}} {
		g := mustGate(t, GateParams{ThresholdDB: -40, RangeDB: 60, Ratio: tc.ratio, HysteresisDB: 3, AttackMS: 1, HoldMS: 50, ReleaseMS: 120})
		amp := dbAmp(-60)
		var l float32
		for i := 0; i < 2*gateRate; i++ {
			l, _ = g.Process(square(i, 96, amp), 0)
		}
		got := 20 * math.Log10(math.Abs(float64(l))/float64(amp))
		if math.Abs(got+tc.want) > 0.1 {
			t.Fatalf("ratio %v: cut %.3f dB, want %v dB", tc.ratio, -got, tc.want)
		}
	}
}

func TestGateHoldLastsStatedFrames(t *testing.T) {
	// The detector holds its window maximum and lets it fall before the gate sees
	// silence, so the cut starts detectLag frames after the input stops. The
	// hold adds its own frames on top of that lag.
	cutStart := func(holdMS float64) int {
		g := mustGate(t, GateParams{ThresholdDB: -40, RangeDB: 60, Ratio: 100, HysteresisDB: 3, AttackMS: 1, HoldMS: holdMS, ReleaseMS: 120})
		for i := 0; i < 4800; i++ {
			g.Process(square(i, 96, 0.5), 0)
		}
		for i := 0; i < 4*gateRate; i++ {
			g.Process(0, 0)
			if g.GainReductionDB() > 0 {
				return i
			}
		}
		t.Fatalf("hold %v ms: the gate never cut", holdMS)
		return -1
	}
	lag := cutStart(0)
	t.Logf("detector lag %d frames (%.1f ms)", lag, float64(lag)*1000/gateRate)
	if ms := float64(lag) * 1000 / gateRate; ms < 20 || ms > 70 {
		t.Fatalf("detector lag %d frames (%.1f ms), want 20 to 70 ms", lag, ms)
	}
	for _, holdMS := range []float64{10, 50} {
		want := int(holdMS * gateRate / 1000)
		if got := cutStart(holdMS) - lag; got < want-1 || got > want+1 {
			t.Fatalf("hold %v ms: cut starts %d frames after the hold-0 cut, want %d +-1", holdMS, got, want)
		}
	}
}

func TestGateHysteresisKeepsOpenGateOpen(t *testing.T) {
	run := func(hyst float64) float64 {
		g := mustGate(t, GateParams{ThresholdDB: -40, RangeDB: 60, Ratio: 100, HysteresisDB: hyst, AttackMS: 1, HoldMS: 0, ReleaseMS: 50})
		for i := 0; i < 4800; i++ {
			g.Process(square(i, 96, 0.5), 0)
		}
		for i := 0; i < gateRate; i++ {
			g.Process(square(i, 96, dbAmp(-43)), 0)
		}
		return g.GainReductionDB()
	}
	if got := run(6); got != 0 {
		t.Fatalf("hysteresis 6 dB: gate cut %v dB at -43 dB", got)
	}
	if got := run(0); got < 50 {
		t.Fatalf("hysteresis 0 dB: gate cut only %v dB at -43 dB", got)
	}
}

func TestGateLookaheadLetsFirstSampleOfBurstThrough(t *testing.T) {
	g := mustGate(t, GateParams{ThresholdDB: -40, RangeDB: 60, Ratio: 100, HysteresisDB: 3, AttackMS: 0.05, HoldMS: 0, ReleaseMS: 5, LookaheadMS: 5})
	for i := 0; i < gateRate; i++ {
		g.Process(0, 0)
	}
	if g.GainReductionDB() < 59 {
		t.Fatalf("gate did not close: %v dB", g.GainReductionDB())
	}
	d := g.LatencyFrames()
	for i := 0; i < 2*d; i++ {
		l, _ := g.Process(0.5, 0.5)
		if i == d && l != 0.5 {
			t.Fatalf("first sample of the burst came out as %v, want 0.5", l)
		}
	}
}

func TestGateKeyHighpassKeepsLowToneClosed(t *testing.T) {
	cut := func(hp float64) float64 {
		g := mustGate(t, GateParams{ThresholdDB: -40, RangeDB: 60, Ratio: 100, HysteresisDB: 3, AttackMS: 1, HoldMS: 50, ReleaseMS: 120, KeyHighpassHz: hp})
		for i := 0; i < 2*gateRate; i++ {
			x := float32(0.05 * math.Sin(2*math.Pi*60*float64(i)/gateRate))
			g.Process(x, x)
		}
		return g.GainReductionDB()
	}
	if got := cut(0); got != 0 {
		t.Fatalf("without a key filter the 60 Hz tone should open the gate, cut = %v", got)
	}
	if got := cut(150); got < 59 {
		t.Fatalf("key_highpass 150 Hz: 60 Hz tone cut only %v dB", got)
	}
}

func TestGateSidechainFollowsKeyNotInput(t *testing.T) {
	p := GateParams{ThresholdDB: -40, RangeDB: 60, Ratio: 100, HysteresisDB: 3, AttackMS: 1, HoldMS: 10, ReleaseMS: 50}
	g := mustGate(t, p)
	for i := 0; i < gateRate; i++ {
		g.ProcessSidechain(0.5, 0.5, 0, 0)
	}
	if g.GainReductionDB() < 59 {
		t.Fatalf("loud input with a silent key: cut %v dB, want 60", g.GainReductionDB())
	}
	for i := 0; i < 4800; i++ {
		g.ProcessSidechain(dbAmp(-70), dbAmp(-70), square(i, 96, 0.5), 0)
	}
	if g.GainReductionDB() != 0 {
		t.Fatalf("quiet input with a loud key: cut %v dB, want 0", g.GainReductionDB())
	}
}

func TestGateValidateRefusals(t *testing.T) {
	for name, mut := range map[string]func(*GateParams){
		"threshold high": func(p *GateParams) { p.ThresholdDB = 1 },
		"threshold low":  func(p *GateParams) { p.ThresholdDB = -81 },
		"range":          func(p *GateParams) { p.RangeDB = 91 },
		"ratio low":      func(p *GateParams) { p.Ratio = 0.5 },
		"ratio high":     func(p *GateParams) { p.Ratio = 101 },
		"hysteresis":     func(p *GateParams) { p.HysteresisDB = 13 },
		"attack":         func(p *GateParams) { p.AttackMS = 0.01 },
		"hold":           func(p *GateParams) { p.HoldMS = 2001 },
		"release":        func(p *GateParams) { p.ReleaseMS = 4 },
		"lookahead":      func(p *GateParams) { p.LookaheadMS = 11 },
		"highpass low":   func(p *GateParams) { p.KeyHighpassHz = 10 },
		"highpass high":  func(p *GateParams) { p.KeyHighpassHz = 2001 },
		"lowpass low":    func(p *GateParams) { p.KeyLowpassHz = 100 },
		"lowpass high":   func(p *GateParams) { p.KeyLowpassHz = 20001 },
		"nan":            func(p *GateParams) { p.RangeDB = math.NaN() },
	} {
		p := DefaultGateParams()
		mut(&p)
		if err := p.Validate(); err == nil {
			t.Errorf("%s: want a refusal", name)
		}
	}
	if err := DefaultGateParams().Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := NewGate(22050, DefaultGateParams()); err == nil {
		t.Fatal("want a sample-rate refusal")
	}
}

func TestGateFaultsOnNonFiniteInputAndResets(t *testing.T) {
	g := mustGate(t, DefaultGateParams())
	if l, r := g.Process(float32(math.NaN()), 0); l != 0 || r != 0 || !g.Fault() {
		t.Fatal("NaN did not set the fault")
	}
	g.Reset()
	if g.Fault() {
		t.Fatal("Reset did not clear the fault")
	}
}

func TestGateProcessDoesNotAllocate(t *testing.T) {
	g := mustGate(t, GateParams{ThresholdDB: -40, RangeDB: 60, Ratio: 100, HysteresisDB: 3, AttackMS: 1, HoldMS: 5, ReleaseMS: 50, LookaheadMS: 2, KeyHighpassHz: 100, KeyLowpassHz: 5000})
	i := 0
	if n := testing.AllocsPerRun(1000, func() { g.Process(float32(i%7)*0.01, 0.1); i++ }); n != 0 {
		t.Fatalf("Process allocates %v times per call", n)
	}
}

func sine(i int, hz float64, amp float32) float32 { return sineAt(i, hz, gateRate, amp) }

func sineAt(i int, hz float64, rate int, amp float32) float32 {
	return float32(float64(amp) * math.Sin(2*math.Pi*hz*float64(i)/float64(rate)))
}

func mustGateAt(t *testing.T, rate int, p GateParams) *Gate {
	t.Helper()
	g, err := NewGate(rate, p)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// Pitches whose periods are not whole numbers of samples at most rates: the
// old follower dipped on these.
var gateTestPitches = []float64{30, 40, 55, 70, 82.41, 110, 220}
var gateTestRates = []int{44_100, 48_000, 96_000}

// A sine 1.5 dB under the threshold, after the gate opened on a louder
// passage, keeps an open gate open when the hysteresis is 6 dB, and closes it
// when the hysteresis is 0. The old per-sample detector closed it in both.
// The same holds, with 3 dB of hysteresis, from 30 Hz to 220 Hz at three
// rates, whatever the period in samples.
func TestGateHysteresisHoldsOpenWithASine(t *testing.T) {
	run := func(rate int, hz, hyst float64) float64 {
		g := mustGateAt(t, rate, GateParams{ThresholdDB: -40, RangeDB: 60, Ratio: 100, HysteresisDB: hyst, AttackMS: 1, HoldMS: 0, ReleaseMS: 50})
		for i := 0; i < rate/5; i++ {
			g.Process(sineAt(i, hz, rate, dbAmp(-10)), 0)
		}
		for i := 0; i < 2*rate; i++ {
			g.Process(sineAt(i, hz, rate, dbAmp(-41.5)), 0)
		}
		return g.GainReductionDB()
	}
	for _, hyst := range []float64{6, 12} {
		if got := run(gateRate, 200, hyst); got != 0 {
			t.Fatalf("hysteresis %v dB: gate cut %v dB at -41.5 dB", hyst, got)
		}
	}
	if got := run(gateRate, 200, 0); got < 50 {
		t.Fatalf("hysteresis 0: gate cut only %v dB at -41.5 dB", got)
	}
	for _, rate := range gateTestRates {
		for _, hz := range gateTestPitches {
			if got := run(rate, hz, 3); got != 0 {
				t.Errorf("%v Hz at %d Hz rate, hysteresis 3 dB: gate cut %v dB at -41.5 dB", hz, rate, got)
			}
		}
	}
}

// A sine 10 dB over the threshold, with hold 0 and a 5 ms release, passes
// without a dip at its zero crossings, from 30 Hz upward, at any period in
// samples. The ripple left is the greatest cut seen in the last second.
func TestGateSineAboveThresholdHasNoZeroCrossingDip(t *testing.T) {
	for _, rate := range gateTestRates {
		for _, hz := range append([]float64{100, 50}, gateTestPitches...) {
			g := mustGateAt(t, rate, GateParams{ThresholdDB: -40, RangeDB: 60, Ratio: 100, HysteresisDB: 3, AttackMS: 1, HoldMS: 0, ReleaseMS: 5})
			worst, lowest := 0.0, math.Inf(1)
			for i := 0; i < 2*rate; i++ {
				g.Process(sineAt(i, hz, rate, dbAmp(-30)), 0)
				if i > rate {
					worst = math.Max(worst, g.GainReductionDB())
					lowest = math.Min(lowest, g.env)
				}
			}
			// The detector itself must read the peak level: within 0.01 dB.
			if dip := 20 * math.Log10(float64(dbAmp(-30))/lowest); dip > 0.01 {
				t.Errorf("%v Hz at %d Hz rate: detector dipped %.3f dB under the peak", hz, rate, dip)
			}
			if worst != 0 {
				t.Errorf("%v Hz at %d Hz rate: gate dipped %.4f dB at a zero crossing", hz, rate, worst)
			}
		}
	}
}

// A sine 10 dB over the threshold must not dip from 30 Hz upward. The
// detector holds a peak for 20 ms, then lets it fall 13 dB (to the closing
// level, 3 dB under the threshold) in about 12 ms. Around a zero crossing the
// window sees |sin| up to sin(2*pi*f*10 ms), so a dip needs f under about
// 4 Hz; 2 Hz must show the limit is real. Bound: 0.05 dB at 30 Hz. The
// measured cut is exactly 0 dB, so the bound only has to catch a window that
// shrinks below a half cycle of 30 Hz, which cuts by several dB.
func TestGateLowSineRippleIsBounded(t *testing.T) {
	ripple := func(hz float64) float64 {
		g := mustGate(t, GateParams{ThresholdDB: -40, RangeDB: 60, Ratio: 100, HysteresisDB: 3, AttackMS: 1, HoldMS: 0, ReleaseMS: 5})
		worst := 0.0
		for i := 0; i < 4*gateRate; i++ {
			g.Process(sine(i, hz, dbAmp(-30)), 0)
			if i > gateRate {
				worst = math.Max(worst, g.GainReductionDB())
			}
		}
		return worst
	}
	got30, got2 := ripple(30), ripple(2)
	t.Logf("sine 10 dB over the threshold, hold 0, release 5 ms: greatest cut %.4f dB at 30 Hz, %.2f dB at 2 Hz", got30, got2)
	if got30 > 0.05 {
		t.Errorf("30 Hz ripple %.4f dB exceeds 0.05 dB", got30)
	}
	if got2 < 0.5 {
		t.Errorf("2 Hz ripple %.4f dB: the window limit moved; update the manual", got2)
	}
}

// The cut left on the first sample of a burst is range x e^(-lookahead/attack):
// the manual's table. A burst after a closed gate, attack 1 ms, range 60 dB.
func TestGateLookaheadLeavesRangeTimesExpOfMinusRatio(t *testing.T) {
	for _, tc := range []struct{ lookMS, wantDB, tol float64 }{{1, 22.07, 0.5}, {2, 8.12, 0.3}, {5, 0.40, 0.1}, {10, 0, 0.01}} {
		g := mustGate(t, GateParams{ThresholdDB: -40, RangeDB: 60, Ratio: 100, HysteresisDB: 3, AttackMS: 1, HoldMS: 0, ReleaseMS: 5, LookaheadMS: tc.lookMS})
		for i := 0; i < gateRate; i++ {
			g.Process(0, 0)
		}
		d := g.LatencyFrames()
		var got float32
		for i := 0; i <= d; i++ {
			got, _ = g.Process(0.5, 0.5)
		}
		cut := -20 * math.Log10(float64(got)/0.5)
		if math.Abs(cut-tc.wantDB) > tc.tol {
			t.Errorf("lookahead %v ms: first sample cut %.2f dB, want %.2f +-%.2f", tc.lookMS, cut, tc.wantDB, tc.tol)
		}
	}
}
