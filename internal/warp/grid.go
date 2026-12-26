package warp

import (
	"fmt"
	"math"
	"slices"
	"sort"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/musictime"
)

// Divisions lists the straight, dotted and triplet note values supported by
// the timing editor. Use the score parser for the exact length of each.
var Divisions = []string{"1/1", "1/2.", "1/2", "1/2t", "1/4.", "1/4", "1/4t", "1/8.", "1/8", "1/8t", "1/16.", "1/16", "1/16t", "1/32.", "1/32", "1/32t", "1/64"}

func ValidateDivision(division string) error {
	if !slices.Contains(Divisions, division) {
		return fmt.Errorf("choose a grid from 1/1 to 1/64, or a dotted or triplet division from 1/2 to 1/32")
	}
	return nil
}

func gridStep(meter seq.MeterMap, division string) (int64, error) {
	if err := ValidateDivision(division); err != nil {
		return 0, err
	}
	return musictime.MusicalTicks(meter, division, false)
}

// Grid relates playback frames in one clip to the score ticks heard through
// one placement. With no placement, the clip starts at tick zero and the
// first tempo applies throughout. Clocks run at the asset rate so the grid,
// cuts and playback offsets agree even when the render rate differs.
type Grid struct {
	Clocks                     []seq.Clock
	Meter                      seq.Meter
	StartTick, EndTick, Offset int64
	FirstCut, LastCut          int64 // inclusive playback frame bounds for a saved placement
}

func (g Grid) Valid() bool {
	if len(g.Clocks) == 0 || g.StartTick < 0 || g.EndTick < g.StartTick || g.Offset < 0 || !seq.ValidMeter(g.Meter.Beats, g.Meter.Unit) {
		return false
	}
	for i, c := range g.Clocks {
		if c.SampleRate < 8000 || c.SampleRate > 192000 || c.BPMMilli < 20000 || c.BPMMilli > 300000 ||
			(i > 0 && (c.AnchorSample < g.Clocks[i-1].AnchorSample || c.AnchorTick < g.Clocks[i-1].AnchorTick)) {
			return false
		}
	}
	return true
}

func (g Grid) atTick(tick int64) seq.Clock {
	i := sort.Search(len(g.Clocks), func(i int) bool { return g.Clocks[i].AnchorTick > tick })
	return g.Clocks[max(0, i-1)]
}

func (g Grid) atSample(sample int64) seq.Clock {
	i := sort.Search(len(g.Clocks), func(i int) bool { return g.Clocks[i].AnchorSample > sample })
	return g.Clocks[max(0, i-1)]
}

func (g Grid) Tempo() int64 { return g.atTick(g.StartTick).BPMMilli }

func (g Grid) origin() int64 {
	return g.atTick(g.StartTick).SampleAtTick(g.StartTick) - g.Offset
}

func (g Grid) FrameAtTick(tick int64) int64 {
	return g.atTick(tick).SampleAtTick(tick) - g.origin()
}

func (g Grid) TickAtFrame(frame int64) int64 {
	sample := g.origin() + frame
	return g.atSample(sample).TickAtSample(sample)
}

// Beats counts quarter notes after the placement offset. Interpolate between
// actual tick boundaries so a duration displayed in Studio round-trips.
func (g Grid) Beats(frames int64) float64 {
	if frames <= g.Offset {
		return 0
	}
	tick := g.TickAtFrame(frames)
	a, b := g.FrameAtTick(tick), g.FrameAtTick(tick+1)
	return (float64(tick-g.StartTick) + float64(frames-a)/float64(b-a)) / float64(seq.PPQ)
}

func (g Grid) Frames(beats float64) (int64, error) {
	if !(beats > 0 && beats <= 1000000) {
		return 0, fmt.Errorf("enter a positive length up to 1000000 quarter notes")
	}
	// Round to a tick position before Modf subtracts the whole ticks.
	// Fusing those operations can move a half-frame edit by one sample.
	ticks := float64(beats * float64(seq.PPQ))
	whole, fraction := math.Modf(ticks)
	tick := g.StartTick + int64(whole)
	a, b := g.FrameAtTick(tick), g.FrameAtTick(tick+1)
	return a + int64(math.Round(fraction*float64(b-a))), nil
}

func (g Grid) contains(frame int64) bool {
	return frame >= g.Offset && (g.EndTick == 0 || frame < g.FrameAtTick(g.EndTick))
}

// LastCut is the latest safe playback frame to start a second placement.
// Offsetting into a fade-out would shorten it and restore full gain at the cut.
func LastCut(duration, fadeOut int64) int64 {
	return duration - max(1, fadeOut)
}

// Cut finds the last whole tick at or before a saved playback frame.
// Keep the attack on the right of the split. Test the rounded tick against
// both fades, since an attack can fall just after the fade-out starts.
func (g Grid) Cut(frame int64) (tick, lead int64, ok bool) {
	if g.EndTick == 0 || !g.contains(frame) || frame == g.Offset {
		return 0, 0, false
	}
	tick = g.TickAtFrame(frame)
	start := g.FrameAtTick(tick)
	if tick <= g.StartTick || start < g.FirstCut || start > g.LastCut {
		return 0, 0, false
	}
	return tick, frame - start, true
}

func (g Grid) meterMap() seq.MeterMap {
	m, _ := seq.NewMeterMap([]seq.MeterChange{{Meter: g.Meter}})
	return m
}

// Nearest is measured in samples. Never let a partial subdivision carry
// the following bar off the downbeat in an odd meter.
func (g Grid) nearest(meter seq.MeterMap, frame, step int64) int64 {
	tick := g.TickAtFrame(frame)
	bar, offset := meter.BarAt(tick)
	first := tick - offset%step
	a, b := g.FrameAtTick(first), g.FrameAtTick(min(first+step, meter.BarStart(bar+1)))
	if frame-a < b-frame {
		return a
	}
	return b
}

// Lines returns an overview of the audible grid. Thin dense subdivisions
// first, then show every Nth bar. Quantization always uses the full grid.
func (g Grid) Lines(from, duration int64, division string) []int64 {
	meter := g.meterMap()
	step, err := gridStep(meter, division)
	if err != nil || duration <= max(from, g.Offset) {
		return nil
	}
	end := g.TickAtFrame(duration)
	if g.EndTick != 0 {
		end = min(end, g.EndTick)
	}
	start := max(g.StartTick, g.TickAtFrame(from))
	if start > end {
		return nil
	}
	bar, _ := meter.BarAt(start)
	last, _ := meter.BarAt(end)
	for step < meter.BarTicks(bar) && (end-start)/step > 48 {
		step *= 2
	}
	stride := 1 + (last-bar)/48
	var lines []int64
	for ; bar <= last; bar += stride {
		for tick, stop := meter.BarStart(bar), meter.BarStart(bar+1); tick < stop && tick <= end; tick += step {
			if tick >= start && g.FrameAtTick(tick) >= from {
				lines = append(lines, g.FrameAtTick(tick))
			}
		}
	}
	return lines
}
