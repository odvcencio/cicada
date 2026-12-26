package project

import (
	"fmt"

	"m31labs.dev/cicada/internal/warp"
	"m31labs.dev/cicada/kernel/seq"
)

// TransientCut is a legal arrangement split immediately before an attack.
// LeadFrames is the distance from the tick to the attack at the asset rate.
type TransientCut struct {
	Source     int64 `json:"source"`
	Tick       int64 `json:"at_tick"`
	LeadFrames int64 `json:"lead_frames"`
}

// ClipGrid uses the same source-rate clock as splitclip. Without a placement
// the grid starts at frame zero, independent of the arrangement.
func ClipGrid(p *Project, clip Clip, id string, rate int) (warp.Grid, error) {
	if p == nil {
		return warp.Grid{}, fmt.Errorf("no project for clip %s", clip.Name)
	}
	clock := seq.Clock{SampleRate: int64(rate), BPMMilli: int64(p.TempoMilli)}
	g := warp.Grid{Clocks: []seq.Clock{clock}, Meter: seq.Meter{Beats: 4, Unit: 4}}
	if p.Meter != nil {
		g.Meter = seq.Meter{Beats: int64(p.Meter.Numerator), Unit: int64(p.Meter.Denominator)}
	}
	if !g.Valid() {
		return warp.Grid{}, fmt.Errorf("invalid tempo, meter or source rate for clip %s", clip.Name)
	}
	if id == "" {
		return g, nil
	}
	if p.Arrange != nil {
		for _, place := range p.Arrange.Placements {
			if place.ID != id || place.Content != clip.Name {
				continue
			}
			g.StartTick, g.EndTick, g.Offset = place.AtTick, place.AtTick+place.LengthTicks, place.OffsetFrames
			meter := p.MeterMap()
			for _, step := range SongTempoChanges(p) {
				next, err := clock.Reanchor(meter.BarStart(int64(step.Bar)), int64(step.BPMMilli))
				if err != nil {
					return warp.Grid{}, err
				}
				g.Clocks = append(g.Clocks, next)
				clock = next
			}
			return g, nil
		}
	}
	return warp.Grid{}, fmt.Errorf("placement %q does not play clip %s", id, clip.Name)
}

// TransientCuts uses the saved warp and placement offset, never a preview.
// A split can land on a whole tick only. Round down so the right clip keeps
// the attack. Ignore hits outside the placement or within the fade-in.
func TransientCuts(p *Project, clip Clip, id string, rate int, hits []warp.Hit) ([]TransientCut, error) {
	g, err := ClipGrid(p, clip, id, rate)
	if err != nil {
		return nil, err
	}
	end := g.FrameAtTick(g.EndTick)
	last := g.StartTick
	var cuts []TransientCut
	for _, hit := range hits {
		if hit.Current <= g.Offset {
			continue
		}
		if hit.Current >= end {
			break
		}
		tick := g.TickAtFrame(hit.Current)
		frame := g.FrameAtTick(tick)
		if tick <= last || frame < clip.FadeInFrames {
			continue
		}
		cuts = append(cuts, TransientCut{hit.Source, tick, hit.Current - frame})
		last = tick
	}
	return cuts, nil
}
