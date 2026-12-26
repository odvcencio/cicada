package schedule

import (
	"context"
	"fmt"

	"m31labs.dev/cicada/host/sampleasset"
	"m31labs.dev/cicada/host/schedule/rules"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/project"
)

// prepareWarps realizes a clip once, including any reversal. A split, offset or
// gain override references the same PCM so it cannot change grain alignment.
func prepareWarps(cfg *engine.Config, p *project.Project, root string, resident int64, portable bool) (int64, error) {
	var warped map[string]uint16
	for _, clip := range p.Clips {
		if clip.Warp != "" {
			warped = map[string]uint16{}
			break
		}
	}
	if warped == nil {
		return resident, nil
	}
	plan, err := project.ClipPlan(p)
	if err != nil {
		return resident, err
	}
	if len(plan) != len(cfg.Clips) {
		return resident, fmt.Errorf("cannot match warped clips to the engine clip table")
	}
	assets := map[string]project.Asset{}
	for _, a := range p.Assets {
		assets[a.Name] = a
	}
	for _, c := range p.Clips {
		if c.Warp == "" {
			continue
		}
		a := assets[c.Asset]
		if len(cfg.Assets) >= 65535 {
			return resident, fmt.Errorf("too many assets to warp %s", c.Name)
		}
		index := uint16(len(cfg.Assets))
		frames := c.PlaybackFrames()
		bytes := frames * int64(4*a.Channels)
		pcm := engine.AudioAsset{SampleRate: a.RateHz}
		if !portable && (bytes > 1<<20 || bytes > rules.ResidentBudget-resident) {
			stream, ok := cfg.Streaming.(*sampleasset.StreamPlan)
			if !ok {
				stream = sampleasset.NewStreamPlan(root)
				cfg.Streaming = stream
			}
			pcm.StreamID = uint32(index) + 1
			pcm.Frames = frames
			stream.AddWarp(pcm.StreamID, a, c)
		} else {
			if bytes > rules.ResidentBudget-resident {
				return resident, rules.NewResidentBudgetError("warped clip "+c.Name, bytes, resident)
			}
			pcm.Left = make([]float32, frames)
			if a.Channels == 2 {
				pcm.Right = make([]float32, frames)
			}
			err := sampleasset.RenderWarp(root, a, c, func(_ context.Context, at int64, l, r []float32) error {
				copy(pcm.Left[at:], l)
				if pcm.Right != nil {
					copy(pcm.Right[at:], r)
				}
				return nil
			})
			if err != nil {
				return resident, fmt.Errorf("warp clip %s: %w", c.Name, err)
			}
			resident += bytes
		}
		cfg.Assets = append(cfg.Assets, pcm)
		warped[c.Name] = index
	}
	for i, c := range plan {
		if id, ok := warped[c.Clip]; ok {
			cfg.Clips[i].Asset = id
		}
	}
	return resident, nil
}
