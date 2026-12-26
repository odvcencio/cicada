package warpview

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"m31labs.dev/cicada/internal/warp"
	"m31labs.dev/cicada/kernel/seq"
)

type Cut struct {
	Source, Tick int64
	Label        string
}

// SplitList is the exact set shown in the picker, in increasing order.
// A short window with fewer than two cuts only needs the single-cut action.
func SplitList(cuts []Cut) (label, value string) {
	if len(cuts) < 2 {
		return "", ""
	}
	var ticks strings.Builder
	for i, cut := range cuts {
		if i > 0 {
			ticks.WriteByte(',')
		}
		ticks.WriteString(strconv.FormatInt(cut.Tick, 10))
	}
	return fmt.Sprintf("Split at %d listed attacks", len(cuts)), ticks.String()
}

// Cuts returns one bounded menu of saved attacks. Find the first usable
// source by binary search even if the placement skips most of the clip.
func (w Window) Cuts(g warp.Grid, saved warp.Map, hits []int64) []Cut {
	if g.EndTick <= g.StartTick || len(hits) == 0 || g.LastCut < g.Offset {
		return nil
	}
	start := max(w.Start, g.FirstCut, g.FrameAtTick(g.StartTick+1))
	// Include hits up to the next tick after the last legal cut.
	stop := min(w.End, g.FrameAtTick(min(g.EndTick, g.TickAtFrame(g.LastCut)+1))-1)
	if start > stop {
		return nil
	}
	meter, err := seq.NewMeterMap([]seq.MeterChange{{Meter: g.Meter}})
	if err != nil {
		return nil
	}
	lo := sort.Search(len(hits), func(i int) bool { return saved.Frame(hits[i]) >= start })
	last := g.StartTick
	var options []Cut
	for i := lo; i < len(hits) && len(options) < MaxHandles; i++ {
		pos := saved.Frame(hits[i])
		if pos > stop {
			break
		}
		tick, lead, ok := g.Cut(pos)
		if !ok || tick <= last {
			continue
		}
		last = tick
		position := fmt.Sprintf("%d ticks", tick)
		if tick%seq.TicksPerStep == 0 {
			bar, beat, step, _ := meter.Position(tick)
			position = fmt.Sprintf("@%d.%d.%d", bar, beat, step)
		}
		index := i + 1
		if hits[0] == 0 {
			index--
		}
		label := fmt.Sprintf("%d · %s · on hit", index, position)
		if lead > 0 {
			label = fmt.Sprintf("%d · %s · %d frames before hit", index, position, lead)
		}
		options = append(options, Cut{hits[i], tick, label})
	}
	return options
}
