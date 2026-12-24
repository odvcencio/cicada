package musictime

import (
	"fmt"

	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/seq"
)

// TempoCurveShape selects how tempo changes join up.
type TempoCurveShape int

const (
	// TempoStepped holds each tempo until the next change (the existing
	// TempoChange behaviour of SecondsBetween).
	TempoStepped TempoCurveShape = iota
	// TempoLinear interpolates BPM linearly in ticks between change
	// points; after the last point the last tempo holds.
	TempoLinear
)

func (s TempoCurveShape) String() string {
	if s == TempoLinear {
		return "linear"
	}
	return "stepped"
}

// TempoCurve is a tempo map over a meter map. It follows the existing
// musictime conventions: tempos are milli-BPM (20000..300000), changes
// step at bar lines, one beat is a denominator note (PPQ ticks per
// quarter), and seconds per tick is 60000/(bpmMilli*PPQ).
//
// Meter handling is the MeterMap's: compound duple (6/8: six beats of
// 480 ticks), true triple (3/4: three beats of 960) and asymmetric
// (7/8: seven beats of 480) bars all measure through BeatTicks/BarTicks.
//
// PickupBeats is the length, in beats, of an incomplete first bar
// (anacrusis): bar 0 spans PickupBeats beats, and every later bar is a
// full meter bar starting right after it. PickupBeats==0 means bar 0
// is a full bar. A tempo change at bar N takes effect at BarStart(N).
type TempoCurve struct {
	Meter       seq.MeterMap
	PickupBeats int
	BaseMilli   int64
	Changes     []TempoChange
	Shape       TempoCurveShape
}

// NewTempoCurve validates and builds a curve.
func NewTempoCurve(meter seq.MeterMap, pickupBeats int, baseMilli int64, changes []TempoChange, shape TempoCurveShape) (TempoCurve, error) {
	c := TempoCurve{Meter: meter, PickupBeats: pickupBeats, BaseMilli: baseMilli, Changes: append([]TempoChange(nil), changes...), Shape: shape}
	if err := c.Validate(); err != nil {
		return TempoCurve{}, err
	}
	return c, nil
}

func (c TempoCurve) Validate() error {
	if c.BaseMilli < 20000 || c.BaseMilli > 300000 {
		return fmt.Errorf("tempo curve: base tempo must stay within 20 to 300 BPM")
	}
	if err := ValidateTempoChanges(c.Changes); err != nil {
		return fmt.Errorf("tempo curve: %w", err)
	}
	if c.Shape != TempoStepped && c.Shape != TempoLinear {
		return fmt.Errorf("tempo curve: unknown shape %d", int(c.Shape))
	}
	if c.PickupBeats < 0 || int64(c.PickupBeats) > c.Meter.BeatsInBar(0) {
		return fmt.Errorf("tempo curve: pickup beats must be between 0 and the first bar's beat count")
	}
	return nil
}

// BeatTicks returns the beat length in bar (one denominator note).
func (c TempoCurve) BeatTicks(bar int64) int64 { return c.Meter.BeatTicks(bar) }

// BeatsInBar returns the beat count of bar: the pickup count for a
// pickup bar 0, else the meter's numerator.
func (c TempoCurve) BeatsInBar(bar int64) int64 {
	if bar == 0 && c.PickupBeats > 0 {
		return int64(c.PickupBeats)
	}
	return c.Meter.BeatsInBar(bar)
}

// PickupTicks is the length in ticks of the pickup bar (0 when none).
func (c TempoCurve) PickupTicks() int64 {
	if c.PickupBeats <= 0 {
		return 0
	}
	return int64(c.PickupTicksBeats()) * c.Meter.BeatTicks(0)
}

func (c TempoCurve) PickupTicksBeats() int { return c.PickupBeats }

// BarTicks returns the effective length of bar: a pickup bar is short.
func (c TempoCurve) BarTicks(bar int64) int64 {
	if bar == 0 && c.PickupBeats > 0 {
		return c.PickupTicks()
	}
	return c.Meter.BarTicks(bar)
}

// BarStart returns the effective tick where zero-based bar begins.
// With a pickup, bar 0 is [0,PickupTicks) and bar N>=1 starts at
// PickupTicks + Meter.BarStart(N-1).
func (c TempoCurve) BarStart(bar int64) int64 {
	if bar <= 0 {
		return 0
	}
	if c.PickupBeats > 0 {
		return c.PickupTicks() + c.Meter.BarStart(bar-1)
	}
	return c.Meter.BarStart(bar)
}

// point is one (tick, milli-BPM) knot of the curve.
type tempoPoint struct {
	tick  int64
	milli float64
}

func (c TempoCurve) points() []tempoPoint {
	pts := make([]tempoPoint, 0, len(c.Changes)+1)
	base := int64(c.BaseMilli)
	if len(c.Changes) > 0 && c.Changes[0].Bar == 0 {
		base = int64(c.Changes[0].BPMMilli)
	}
	pts = append(pts, tempoPoint{tick: 0, milli: float64(base)})
	for _, ch := range c.Changes {
		t := c.BarStart(int64(ch.Bar))
		if t == 0 {
			continue // already the base knot
		}
		pts = append(pts, tempoPoint{tick: t, milli: float64(ch.BPMMilli)})
	}
	return pts
}

// BPMMilliAt returns the tempo in effect at tick (the interpolated value,
// rounded to the nearest milli-BPM, for a linear curve).
func (c TempoCurve) BPMMilliAt(tick int64) int64 {
	if tick < 0 {
		tick = 0
	}
	pts := c.points()
	if len(pts) == 0 {
		return c.BaseMilli
	}
	v := c.bpmAt(pts, tick)
	return int64(v + 0.5)
}

func (c TempoCurve) bpmAt(pts []tempoPoint, tick int64) float64 {
	if tick <= pts[0].tick {
		return pts[0].milli
	}
	last := pts[len(pts)-1]
	if tick >= last.tick {
		if c.Shape == TempoLinear && len(pts) >= 2 && tick == last.tick {
			return last.milli
		}
		return last.milli
	}
	for i := 1; i < len(pts); i++ {
		if tick < pts[i].tick {
			if c.Shape == TempoStepped {
				return pts[i-1].milli
			}
			a, b := pts[i-1], pts[i]
			frac := float64(float64(tick-a.tick) / float64(b.tick-a.tick))
			return a.milli + float64((b.milli-a.milli)*frac)
		}
	}
	return last.milli
}

// secondsPerTickAtRate is 60000/(milli*PPQ); factored so products are
// rounded through explicit float64 conversions (no fused multiply-add).
func secPerTick(milli float64) float64 {
	return float64(60000.0 / float64(milli*float64(seq.PPQ)))
}

// SecondsAt returns elapsed seconds from tick 0 to tick. Negative ticks
// extrapolate backwards at the starting tempo. It matches
// SecondsBetween for a stepped curve without a pickup.
func (c TempoCurve) SecondsAt(tick int64) float64 {
	if tick == 0 {
		return 0
	}
	pts := c.points()
	if len(pts) == 0 {
		return float64(tick) * secPerTick(float64(c.BaseMilli))
	}
	if tick < 0 {
		return float64(tick) * secPerTick(pts[0].milli)
	}
	var secs float64
	// Walk segments between knots.
	for i := 0; i < len(pts); i++ {
		start := pts[i].tick
		if tick <= start {
			break
		}
		var end int64
		var endMilli float64
		isLast := i == len(pts)-1
		if isLast {
			end = tick
			endMilli = pts[i].milli
		} else {
			end = pts[i+1].tick
			if end > tick {
				end = tick
			}
			endMilli = pts[i+1].milli
		}
		if end <= start {
			continue
		}
		segEndMilli := endMilli
		if c.Shape == TempoLinear && !isLast {
			// A segment cut short at `tick` only reaches the tempo
			// interpolated at that tick, not the next knot's tempo.
			segEndMilli = c.bpmAt(pts, end)
		}
		secs += c.segmentSeconds(pts[i].milli, segEndMilli, end-start)
		if end == tick {
			break
		}
	}
	return secs
}

func (c TempoCurve) segmentSeconds(startMilli, endMilli float64, ticks int64) float64 {
	if ticks <= 0 {
		return 0
	}
	if c.Shape == TempoStepped || startMilli == endMilli {
		return float64(ticks) * secPerTick(startMilli)
	}
	// BPM varies linearly startMilli -> endMilli over this segment
	// (which may be a prefix of the full knot interval only when it
	// ends at the next knot; callers pass the end knot's tempo, and
	// a final partial segment to `tick` interpolates proportionally
	// via the caller using bpmAt -- see SecondsAtPrefix handling).
	// Integral of secPerTick(B(t)) dt with B linear over `ticks`:
	//   ticks * (60000/PPQ) * ln(end/start) / (end-start)
	return integralLinear(startMilli, endMilli, float64(ticks))
}

// integralLinear integrates seconds when BPM goes linearly from a to b
// (milli-BPM) over n ticks, reaching b at the end of those n ticks.
func integralLinear(a, b, n float64) float64 {
	if a == b {
		return n * secPerTick(a)
	}
	// (60000/PPQ) * n * ln(b/a) / (b-a)
	k := float64(60000.0 / float64(seq.PPQ))
	num := float64(n * detmath.Log(float64(b/a)))
	den := float64(b - a)
	return float64(k*num) / den
}

// SecondsBetweenTicks returns elapsed seconds between two ticks.
func (c TempoCurve) SecondsBetweenTicks(start, end int64) float64 {
	if end <= start {
		return 0
	}
	return c.SecondsAt(end) - c.SecondsAt(start)
}

// TicksForDuration returns the tick offset whose elapsed time from
// tick 0 is seconds (the inverse of SecondsAt), rounded to the nearest
// tick. A non-positive duration yields 0.
func (c TempoCurve) TicksForDuration(seconds float64) int64 {
	if seconds <= 0 || seconds != seconds { // NaN
		return 0
	}
	pts := c.points()
	if len(pts) == 0 {
		v := seconds / secPerTick(float64(c.BaseMilli))
		return int64(v + 0.5)
	}
	remaining := seconds
	var tick int64
	for i := 0; i < len(pts); i++ {
		start := pts[i].tick
		isLast := i == len(pts)-1
		var segTicks int64
		var endMilli float64
		if isLast {
			endMilli = pts[i].milli
			// Constant tempo from here on.
			v := remaining / secPerTick(pts[i].milli)
			return start + int64(v+0.5)
		}
		segTicks = pts[i+1].tick - start
		endMilli = pts[i+1].milli
		segSecs := c.segmentSeconds(pts[i].milli, endMilli, segTicks)
		if remaining > segSecs {
			remaining -= segSecs
			tick = pts[i+1].tick
			continue
		}
		// Invert within this segment.
		if c.Shape == TempoStepped || pts[i].milli == endMilli {
			v := remaining / secPerTick(pts[i].milli)
			return start + int64(v+0.5)
		}
		// Linear: elapsed(s ticks in) = K * s * ln(B(s)/a)/(B(s)-a)
		// with B(s)=a+(b-a)*s/segTicks. Equivalent closed form:
		// B(s) = a * exp(remaining*(b-a)/(K*segTicks)) ... derive by
		// integral from 0..s = (K*segTicks/(b-a))*ln(B(s)/a).
		k := float64(60000.0 / float64(seq.PPQ))
		a, b := pts[i].milli, endMilli
		exponent := float64(remaining * float64(b-a)) / float64(k*float64(segTicks))
		bs := float64(a * detmath.Exp(exponent))
		s := float64(segTicks) * float64(bs-a) / float64(b-a)
		if s < 0 {
			s = 0
		}
		if s > float64(segTicks) {
			s = float64(segTicks)
		}
		return start + int64(s+0.5)
	}
	return tick
}
