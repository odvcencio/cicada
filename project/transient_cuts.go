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
			g.FirstCut = clip.FadeInFrames
			g.LastCut = warp.LastCut(clip.PlaybackFrames(), clip.FadeOutFrames)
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

// LinkedCutGrid intersects the safe cut ranges of the aligned placements.
// Leave the quantization grid and viewport of the selected clip alone.
func LinkedCutGrid(p *Project, c Clip, id string, g warp.Grid) (warp.Grid, []string, error) {
	if p == nil || p.Arrange == nil || c.WarpGuide == "" || g.EndTick == 0 {
		return warp.Grid{}, nil, fmt.Errorf("select a placement of a phase-locked group")
	}
	group := ClipWarpGroup(p, c)
	names := make([]string, len(group))
	for i, clip := range group {
		names[i] = clip.Name
	}
	aligned, err := warp.AlignedPlacements(names, id, p.Arrange.Placements, func(v *Placement) (string, string, int64, int64) {
		return v.ID, v.Content, v.AtTick, v.OffsetFrames
	})
	if err != nil {
		return warp.Grid{}, nil, err
	}
	for i, v := range aligned {
		names[i] = v.ID
		g.EndTick = min(g.EndTick, v.AtTick+v.LengthTicks)
		g.FirstCut = max(g.FirstCut, group[i].FadeInFrames)
		g.LastCut = min(g.LastCut, warp.LastCut(group[i].PlaybackFrames(), group[i].FadeOutFrames))
	}
	return g, names, nil
}

// TransientCuts uses the saved warp and placement offset, never a preview.
// A split can land on a whole tick only. Round down so the right clip keeps
// the attack. Skip cuts outside the placement or inside either fade.
func TransientCuts(p *Project, clip Clip, id string, rate int, hits []warp.Hit) ([]TransientCut, error) {
	g, err := ClipGrid(p, clip, id, rate)
	if err != nil {
		return nil, err
	}
	return CutsOnGrid(g, hits), nil
}

// CutsOnGrid selects distinct, legal cut ticks, optionally using the
// intersection of all microphones' fade and placement boundaries.
func CutsOnGrid(g warp.Grid, hits []warp.Hit) []TransientCut {
	end := g.FrameAtTick(g.EndTick)
	last := g.StartTick
	var cuts []TransientCut
	for _, hit := range hits {
		if hit.Current >= end {
			break
		}
		tick, lead, ok := g.Cut(hit.Current)
		if !ok || tick <= last {
			continue
		}
		cuts = append(cuts, TransientCut{hit.Source, tick, lead})
		last = tick
	}
	return cuts
}
