package project

import (
	"fmt"

	"m31labs.dev/cicada/internal/warp"
)

// TransientCut is a legal arrangement split immediately before an attack.
// LeadFrames is the distance from the tick to the attack at the asset rate.
type TransientCut struct {
	Source     int64 `json:"source"`
	Tick       int64 `json:"at_tick"`
	LeadFrames int64 `json:"lead_frames"`
}

// TransientCuts uses the saved warp and placement offset, never a preview.
// A split can land on a whole tick only. Round down so the right clip keeps
// the attack. Ignore hits outside the placement or within the fade-in.
func TransientCuts(p *Project, clip Clip, id string, rate int, hits []warp.Hit) ([]TransientCut, error) {
	if p != nil && p.Arrange != nil {
		for _, place := range p.Arrange.Placements {
			if place.ID != id || place.Content != clip.Name {
				continue
			}
			clock, err := NewTempoMap(p.MeterMap(), rate, int64(p.TempoMilli), SongTempoChanges(p))
			if err != nil {
				return nil, err
			}
			first := clock.SampleAtTick(place.AtTick)
			end := clock.SampleAtTick(place.AtTick + place.LengthTicks)
			last := place.AtTick
			var cuts []TransientCut
			for _, hit := range hits {
				if hit.Current <= place.OffsetFrames {
					continue
				}
				at := first + (hit.Current - place.OffsetFrames)
				if at >= end {
					break
				}
				tick := clock.TickAtSample(at)
				frame := clock.SampleAtTick(tick)
				if tick <= last || frame-first+place.OffsetFrames < clip.FadeInFrames {
					continue
				}
				cuts = append(cuts, TransientCut{hit.Source, tick, at - frame})
				last = tick
			}
			return cuts, nil
		}
	}
	return nil, fmt.Errorf("placement %q does not play clip %s", id, clip.Name)
}
