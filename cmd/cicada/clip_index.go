package main

import (
	"context"
	"math"
	"math/bits"
	"slices"
	"sync"

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/cicada/host/elastic"
	"m31labs.dev/cicada/host/sampleasset"
	"m31labs.dev/cicada/internal/warp"
)

// Keep a selected take and a draft group hot while switching between
// them. Reopen and verify the WAVs before using any cached data. Never
// hold the cache lock while scanning audio, rendering or writing a response.
type clipTimingCache struct {
	verified audioasset.PreviewPins
	mu       sync.Mutex
	recent   [2]*clipIndex
}

func (c *clipTimingCache) pins() *audioasset.PreviewPins {
	if c == nil {
		return nil
	}
	return &c.verified
}

type clipRegion struct {
	pin        string
	start, end int64
	reverse    bool
}

type clipIndex struct {
	regions []clipRegion
	index   *elastic.AttackIndex
	peaks   []float32
	points  warp.Map
	plan    *elastic.WarpPlan
}

func indexedRegion(in sampleasset.WarpInput) clipRegion {
	return clipRegion{in.Asset.SHA256, in.Clip.StartFrame, in.Clip.EndFrame, in.Clip.Reverse}
}

func (e *clipIndex) matches(inputs []sampleasset.WarpInput) bool {
	if e == nil || len(e.regions) != len(inputs) {
		return false
	}
	for i, in := range inputs {
		if e.regions[i] != indexedRegion(in) {
			return false
		}
	}
	return true
}

// A timing edit changes the map but leaves the transient index valid.
// Order matters because the first recording guides the phase search.
func (c *clipTimingCache) find(inputs []sampleasset.WarpInput) *clipIndex {
	for i, e := range c.recent {
		if e.matches(inputs) {
			c.recent[0], c.recent[i] = e, c.recent[0]
			return e
		}
	}
	return nil
}

func (c *clipTimingCache) prepare(inputs []sampleasset.WarpInput, points warp.Map) (*elastic.WarpPlan, error) {
	if c == nil || len(points) == 2 && points[1].Source == points[1].Target {
		// A/B playback of the original must keep the draft's checkpoints.
		return nil, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.find(inputs)
	if e == nil {
		return nil, nil
	}
	if !slices.Equal(e.points, points) {
		plan, err := e.index.Prepare(points)
		if err != nil {
			return nil, err
		}
		e.points, e.plan = slices.Clone(points), plan
	}
	return e.plan, nil
}

func (c *clipTimingCache) analyze(ctx context.Context, inputs []sampleasset.WarpInput, tracks []elastic.Track, bins int) ([]int64, []float32, error) {
	const limit = 1 << 17
	rate := inputs[0].Asset.RateHz
	frames := inputs[0].Clip.EndFrame - inputs[0].Clip.StartFrame
	if c == nil && bins == 0 {
		hits, err := elastic.DetectGroup(ctx, rate, frames, tracks, limit)
		return hits, nil, err
	}
	if c != nil {
		c.mu.Lock()
		e := c.find(inputs)
		c.mu.Unlock()
		if e != nil && len(e.peaks) == bins {
			return e.index.Attacks(), e.peaks, ctx.Err()
		}
	}
	peaks := make([]float32, bins)
	if bins > 0 {
		for i := range tracks {
			region := tracks[i].Read
			tracks[i].Read = func(ctx context.Context, at int64, l, r []float32) error {
				if err := region(ctx, at, l, r); err != nil {
					return err
				}
				clipPeaks(peaks, frames, at, l, r)
				return nil
			}
		}
	}
	a, err := elastic.IndexGroup(ctx, rate, frames, tracks, limit)
	if err != nil {
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if c != nil {
		e := &clipIndex{index: a, peaks: peaks, regions: make([]clipRegion, len(inputs))}
		for i, in := range inputs {
			e.regions[i] = indexedRegion(in)
		}
		c.mu.Lock()
		if old := c.find(inputs); old == nil {
			c.recent[1] = c.recent[0]
		} else {
			e.points, e.plan = old.points, old.plan
		}
		c.recent[0] = e
		c.mu.Unlock()
	}
	return a.Attacks(), peaks, nil
}

// The loudest sample on any microphone owns the bin. Advance at exact
// ceil(k*frames/bins) boundaries instead of dividing for each sample.
// Split the product so a long source cannot overflow an int64.
func clipPeaks(peaks []float32, frames, at int64, l, r []float32) {
	n := int64(len(peaks))
	hi, lo := bits.Mul64(uint64(at), uint64(n))
	first, _ := bits.Div64(hi, lo, uint64(frames))
	step, rem := frames/n, frames%n
	i := 0
	for k := int64(first); i < len(l); k++ {
		end := min(int64(len(l)), (k+1)*step+((k+1)*rem+n-1)/n-at)
		peak := peaks[k]
		for ; i < int(end); i++ {
			peak = max(peak, float32(math.Abs(float64(l[i]))), float32(math.Abs(float64(r[i]))))
		}
		peaks[k] = peak
	}
}
