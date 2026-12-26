package schedule

import (
	"context"
	"fmt"
	"m31labs.dev/cicada/host/elastic"
	"m31labs.dev/cicada/host/sampleasset"
	"m31labs.dev/cicada/host/schedule/rules"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/project"
)

// Assign assets in score order. A split or a placement gain/offset uses
// the same rendered PCM, so it cannot change grain alignment.
func prepareWarps(cfg *engine.Config, p *project.Project, root string, resident int64, portable bool) (int64, error) {
	var warped map[string]uint16
	for _, c := range p.Clips {
		if c.Warp == "" {
			continue
		}
		if warped == nil {
			warped = make(map[string]uint16)
		}
		if len(cfg.Assets) >= 65535 {
			return resident, fmt.Errorf("too many assets to warp %s", c.Name)
		}
		warped[c.Name] = uint16(len(cfg.Assets))
		cfg.Assets = append(cfg.Assets, engine.AudioAsset{})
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
	assets := make(map[string]project.Asset, len(p.Assets))
	for _, a := range p.Assets {
		assets[a.Name] = a
	}
	for _, c := range p.Clips {
		if c.Warp == "" || c.WarpGuide != "" && c.WarpGuide != c.Name {
			continue
		}
		// Charge a linked group together. All its tracks either stream or
		// stay resident, and both paths run exactly one alignment search.
		group := project.ClipWarpGroup(p, c)
		inputs := make([]sampleasset.WarpInput, len(group))
		frames := c.PlaybackFrames()
		var bytes int64
		for i, member := range group {
			a, ok := assets[member.Asset]
			if !ok {
				return resident, fmt.Errorf("unknown asset %s for warp clip %s", member.Asset, member.Name)
			}
			if _, ok := warped[member.Name]; !ok || member.Warp != c.Warp {
				return resident, fmt.Errorf("warp clip %s disagrees with the guide map", member.Name)
			}
			inputs[i] = sampleasset.WarpInput{Asset: a, Clip: member}
			bytes += frames * int64(4*a.Channels)
		}
		if !portable && (bytes > 1<<20 || bytes > rules.ResidentBudget-resident) {
			stream, ok := cfg.Streaming.(*sampleasset.StreamPlan)
			if !ok {
				stream = sampleasset.NewStreamPlan(root)
				cfg.Streaming = stream
			}
			ids := make([]uint32, len(group))
			for i, in := range inputs {
				id := warped[in.Clip.Name]
				ids[i] = uint32(id) + 1
				cfg.Assets[id] = engine.AudioAsset{SampleRate: in.Asset.RateHz, StreamID: ids[i], Frames: frames}
			}
			stream.AddWarpGroup(ids, inputs)
			continue
		}
		if bytes > rules.ResidentBudget-resident {
			return resident, rules.NewResidentBudgetError("warped clip "+c.Name, bytes, resident)
		}
		writers := make([]elastic.StereoWriter, len(group))
		for i, in := range inputs {
			pcm := &cfg.Assets[warped[in.Clip.Name]]
			pcm.SampleRate = in.Asset.RateHz
			pcm.Left = make([]float32, frames)
			if in.Asset.Channels == 2 {
				pcm.Right = make([]float32, frames)
			}
			writers[i] = func(_ context.Context, at int64, l, r []float32) error {
				copy(pcm.Left[at:], l)
				if pcm.Right != nil {
					copy(pcm.Right[at:], r)
				}
				return nil
			}
		}
		if err := sampleasset.RenderWarpGroup(root, inputs, writers); err != nil {
			return resident, fmt.Errorf("warp clip %s: %w", c.Name, err)
		}
		resident += bytes
	}
	for i, c := range plan {
		if id, ok := warped[c.Clip]; ok {
			if cfg.Assets[id].SampleRate == 0 {
				return resident, fmt.Errorf("missing warp guide for %s", c.Clip)
			}
			cfg.Clips[i].Asset = id
		}
	}
	return resident, nil
}
