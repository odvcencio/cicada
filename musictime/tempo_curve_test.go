package musictime

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/seq"
)

func curveMeter(t *testing.T, beats, unit int64) seq.MeterMap {
	t.Helper()
	m, err := seq.NewMeterMap([]seq.MeterChange{{Bar: 0, Meter: seq.Meter{Beats: beats, Unit: unit}}})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func closeFloat(t *testing.T, what string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-9 {
		t.Errorf("%s: got %.12f want %.12f", what, got, want)
	}
}

func TestTempoCurveMeters(t *testing.T) {
	for _, tc := range []struct {
		name       string
		beats, uni int64
		barTicks   int64
		beatTicks  int64
		barSecs    float64 // at 120 BPM
	}{
		{"compound duple 6/8", 6, 8, 2880, 480, 1.5},
		{"true triple 3/4", 3, 4, 2880, 960, 1.5},
		{"asymmetric 7/8", 7, 8, 3360, 480, 1.75},
	} {
		c, err := NewTempoCurve(curveMeter(t, tc.beats, tc.uni), 0, 120000, nil, TempoStepped)
		if err != nil {
			t.Fatal(err)
		}
		if got := c.BarTicks(0); got != tc.barTicks {
			t.Errorf("%s BarTicks=%d want %d", tc.name, got, tc.barTicks)
		}
		if got := c.BeatTicks(0); got != tc.beatTicks {
			t.Errorf("%s BeatTicks=%d want %d", tc.name, got, tc.beatTicks)
		}
		if got := c.BeatsInBar(0); got != tc.beats {
			t.Errorf("%s BeatsInBar=%d want %d", tc.name, got, tc.beats)
		}
		closeFloat(t, tc.name+" bar seconds", c.SecondsAt(tc.barTicks), tc.barSecs)
		closeFloat(t, tc.name+" one beat seconds", c.SecondsAt(tc.beatTicks), 0.5*float64(tc.beatTicks)/960.0)
		if got := c.TicksForDuration(tc.barSecs); got != tc.barTicks {
			t.Errorf("%s TicksForDuration(bar)=%d want %d", tc.name, got, tc.barTicks)
		}
	}
}

func TestTempoCurvePickup(t *testing.T) {
	// 6/8 with a two-beat (480-tick beats) pickup.
	c, err := NewTempoCurve(curveMeter(t, 6, 8), 2, 120000, []TempoChange{{Bar: 1, BPMMilli: 60000}}, TempoStepped)
	if err != nil {
		t.Fatal(err)
	}
	if c.PickupTicks() != 960 || c.BarTicks(0) != 960 || c.BeatsInBar(0) != 2 {
		t.Fatalf("pickup shape: ticks=%d bar0=%d beats=%d", c.PickupTicks(), c.BarTicks(0), c.BeatsInBar(0))
	}
	if c.BarStart(1) != 960 || c.BarStart(2) != 960+2880 || c.BarTicks(1) != 2880 {
		t.Fatalf("pickup bar starts: %d %d ticks1=%d", c.BarStart(1), c.BarStart(2), c.BarTicks(1))
	}
	closeFloat(t, "pickup seconds", c.SecondsAt(960), 0.5)
	// The bar-1 step to 60 BPM applies from tick 960: one full 6/8 bar
	// at 60 BPM lasts 3 seconds.
	closeFloat(t, "pickup+bar seconds", c.SecondsAt(960+2880), 0.5+3.0)
	if got := c.BPMMilliAt(959); got != 120000 {
		t.Errorf("tempo before change %d", got)
	}
	if got := c.BPMMilliAt(960); got != 60000 {
		t.Errorf("tempo at change %d", got)
	}
}

func TestTempoCurveSteppedMatchesSecondsBetween(t *testing.T) {
	m := curveMeter(t, 4, 4)
	steps := []TempoChange{{Bar: 1, BPMMilli: 60000}, {Bar: 3, BPMMilli: 120000}}
	c, err := NewTempoCurve(m, 0, 120000, steps, TempoStepped)
	if err != nil {
		t.Fatal(err)
	}
	bar := c.BarTicks(0)
	for _, tc := range []struct{ start, end int64 }{
		{0, 4 * bar}, {bar, 4 * bar}, {2 * bar, 3 * bar}, {bar + 960, 2 * bar},
	} {
		want := SecondsBetween(m, 120000, steps, tc.start, tc.end)
		if got := c.SecondsBetweenTicks(tc.start, tc.end); math.Abs(got-want) > 1e-9 {
			t.Errorf("stepped %d..%d: got %v want %v", tc.start, tc.end, got, want)
		}
	}
}

func TestTempoCurveLinear(t *testing.T) {
	m := curveMeter(t, 4, 4)
	bar := m.BarTicks(0)
	c, err := NewTempoCurve(m, 0, 120000, []TempoChange{{Bar: 1, BPMMilli: 60000}}, TempoLinear)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.BPMMilliAt(bar / 2); got != 90000 {
		t.Errorf("linear midpoint tempo %d want 90000", got)
	}
	// Integral over the ramp: 4*ln(2) seconds.
	closeFloat(t, "linear bar seconds", c.SecondsAt(bar), 4*math.Log(2))
	closeFloat(t, "linear half seconds", c.SecondsAt(bar/2), 4*math.Log(4.0/3.0))
	// After the last knot the tempo holds at 60 BPM: one more bar = 4s.
	closeFloat(t, "linear hold seconds", c.SecondsAt(2*bar), 4*math.Log(2)+4)
	for _, tick := range []int64{0, 1, 960, bar / 2, bar - 1, bar, bar + 1234, 3 * bar} {
		secs := c.SecondsAt(tick)
		if got := c.TicksForDuration(secs); got != tick && (got-tick) > 1 || got < tick-1 {
			t.Errorf("linear roundtrip tick %d -> %v s -> %d ticks", tick, secs, got)
		}
	}
}

func TestTempoCurveSteppedRoundtrip(t *testing.T) {
	c, err := NewTempoCurve(curveMeter(t, 7, 8), 1, 96000, []TempoChange{{Bar: 2, BPMMilli: 152000}, {Bar: 4, BPMMilli: 80000}}, TempoStepped)
	if err != nil {
		t.Fatal(err)
	}
	for tick := int64(0); tick < 20000; tick += 337 {
		got := c.TicksForDuration(c.SecondsAt(tick))
		if d := got - tick; d > 1 || d < -1 {
			t.Errorf("stepped roundtrip %d -> %d", tick, got)
		}
	}
	if c.TicksForDuration(0) != 0 || c.TicksForDuration(-1) != 0 {
		t.Error("non-positive durations must map to tick 0")
	}
}

func TestTempoCurveValidation(t *testing.T) {
	m := curveMeter(t, 3, 4)
	cases := []TempoCurve{
		{Meter: m, BaseMilli: 30000, PickupBeats: 4},                                    // pickup exceeds a 3/4 bar
		{Meter: m, BaseMilli: 10000},                                                    // base too slow
		{Meter: m, BaseMilli: 120000, Shape: TempoCurveShape(9)},                        // unknown shape
		{Meter: m, BaseMilli: 120000, Changes: []TempoChange{{Bar: 2, BPMMilli: 120000}, {Bar: 1, BPMMilli: 120000}}}, // unordered
	}
	for i, tc := range cases {
		if err := tc.Validate(); err == nil {
			t.Errorf("case %d accepted invalid curve", i)
		}
	}
	if _, err := NewTempoCurve(m, 3, 120000, nil, TempoLinear); err != nil {
		t.Errorf("full-bar pickup rejected: %v", err)
	}
}
