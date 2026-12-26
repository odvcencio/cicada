package elastic

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"sync"
	"sync/atomic"

	"m31labs.dev/cicada/internal/warp"
)

// AttackIndex is the reusable result of scanning a fixed set of immutable,
// ordered source regions. Changing a trim, direction or microphone requires
// another index. Changing the timing map only needs another WarpPlan.
type AttackIndex struct {
	rate, tracks int
	frames       int64
	hits         []int64
	release      releasePeaks
}

func IndexGroup(ctx context.Context, rate int, frames int64, tracks []Track, limit int) (*AttackIndex, error) {
	if err := validateTracks(tracks, false); err != nil {
		return nil, err
	}
	if rate < 8000 || rate > 192000 || frames < 1 || limit < 1 {
		return nil, fmt.Errorf("invalid transient analysis input")
	}
	d := newDetector(rate, frames, tracks)
	hits := []int64{}
	for {
		frame, ok, err := d.next(ctx, frames)
		if err != nil {
			return nil, err
		}
		if !ok {
			return &AttackIndex{rate: rate, tracks: len(tracks), frames: frames, hits: hits, release: d.release}, nil
		}
		if len(hits) >= limit {
			return nil, fmt.Errorf("more than %d transients, select a shorter region", limit)
		}
		hits = append(hits, frame)
	}
}

// Attacks returns a copy in source-frame order.
func (a *AttackIndex) Attacks() []int64 { return slices.Clone(a.hits) }

// WarpPlan is safe for concurrent previews. Each preview supplies its own
// readers of the same material and its own writers. No PCM is retained.
type WarpPlan struct {
	index    *AttackIndex
	points   warp.Map
	config   Config
	identity bool
	interval int64
	mu       sync.Mutex
	slots    []checkpoint
	choices  []atomic.Uint64
	window   []float64
}

// With a four-hop window exactly three grains still contribute at a hop
// boundary. Replaying just those three in their original order restores the
// accumulators, including their rounding, on all tracks.
type checkpoint struct {
	at   int64
	last [3]int64
}

func (a *AttackIndex) Prepare(points warp.Map) (*WarpPlan, error) {
	c, identity, err := warpConfig(a.rate, points)
	if err != nil {
		return nil, err
	}
	if a.frames != c.SourceFrames {
		return nil, fmt.Errorf("warp map has %d source frames, analyzed %d", c.SourceFrames, a.frames)
	}
	p := &WarpPlan{index: a, config: c, points: slices.Clone(points), identity: identity}
	if !identity {
		// One slot per quarter second for ordinary takes. Keep even an
		// hours-long plan under 512 KiB of checkpoints, shared by all mics.
		const maxSlots = 16384
		hop := int64(c.hop())
		p.window = grainWindow(int(hop))
		p.interval = max(25, c.TargetFrames/hop/maxSlots+1) * hop
		p.slots = make([]checkpoint, c.TargetFrames/p.interval)
		// Retain the alignment of a little over 21 minutes of audio at
		// 100 hops per second, at most 1 MiB per plan across all mics.
		// Longer coordinates keep the sparse checkpoints alone.
		if c.TargetFrames <= math.MaxUint32 && c.SourceFrames <= math.MaxUint32 {
			p.choices = make([]atomic.Uint64, min(1<<17, (c.TargetFrames-1)/hop))
		}
	}
	return p, nil
}

// Only hops after the first grain of an attack need a search. These are
// at least one hop apart, even when an attack resets the clock. Tag each
// position with its absolute playback frame in one atomic word so readers
// racing a wrap or another preview either get an exact match or recompute.
// A zero word is empty as a searched hop always starts after frame zero.
func (p *WarpPlan) choice(at, hop int64) (int64, bool) {
	if p == nil || len(p.choices) == 0 {
		return 0, false
	}
	entry := p.choices[(at/hop)%int64(len(p.choices))].Load()
	return int64(uint32(entry)), entry != 0 && int64(entry>>32) == at
}

func (p *WarpPlan) rememberChoice(at, hop, pos int64) {
	if p != nil && len(p.choices) != 0 {
		p.choices[(at/hop)%int64(len(p.choices))].Store(uint64(at)<<32 | uint64(pos))
	}
}

// Render writes [from,to) in absolute playback frames.
func (p *WarpPlan) Render(ctx context.Context, from, to int64, tracks []Track) error {
	return p.render(ctx, from, to, tracks, -1)
}

// RenderSolo uses the group's analysis and grain choices but writes only
// the selected zero-based track. Pass the original readers in index order.
func (p *WarpPlan) RenderSolo(ctx context.Context, from, to int64, tracks []Track, solo int) error {
	if solo < 0 {
		return fmt.Errorf("choose a recording in the group")
	}
	return p.render(ctx, from, to, tracks, solo)
}

func (p *WarpPlan) render(ctx context.Context, from, to int64, tracks []Track, solo int) error {
	if err := validateOutput(tracks, solo); err != nil {
		return err
	}
	if len(tracks) != p.index.tracks {
		return fmt.Errorf("preview has %d tracks, analyzed %d", len(tracks), p.index.tracks)
	}
	if from < 0 || to <= from || to > p.config.TargetFrames {
		return fmt.Errorf("choose a preview window inside the warped clip")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.identity {
		return copyTracks(ctx, tracks, from, to, solo)
	}
	cursor := attackCursor{plan: p, points: p.points}
	return render(ctx, p.config, tracks, &cursor, from, to, solo)
}

// The first hit mapped to each playback frame owns it. Skip all its
// coincident arrivals, including hits rounded to the implicit start.
func (c *attackCursor) seekIndex(from int64) Anchor {
	hits := c.plan.index.hits
	c.next = sort.Search(len(hits), func(i int) bool { return c.points.Frame(hits[i]) > from })
	if c.next == 0 {
		return Anchor{}
	}
	c.previous = c.points.Frame(hits[c.next-1])
	if c.previous == 0 {
		return Anchor{}
	}
	first := sort.Search(c.next, func(i int) bool { return c.points.Frame(hits[i]) >= c.previous })
	return Anchor{hits[first], c.previous}
}

// Checkpoints occur on multiples of interval from each attack. That spaces
// successive writes at least interval apart even when an attack resets the
// hop clock. A seek may race an earlier preview or find a partially filled
// table after cancellation. Only resume inside the current attack.
func (p *WarpPlan) resume(start, from int64) checkpoint {
	// A repeated scrub usually still has all three contributions to the
	// requested hop. A tag miss or a concurrent eviction falls through
	// to the sparse checkpoints, never to a partial overlap.
	hop := int64(len(p.window) / 4)
	if from-start >= 4*hop && len(p.choices) > 0 {
		c := checkpoint{at: from - (from-start)%hop}
		for i := range c.last {
			pos, ok := p.choice(c.at-int64(3-i)*hop, hop)
			if !ok {
				break
			}
			c.last[i] = pos
			if i == len(c.last)-1 {
				return c
			}
		}
	}
	if from-start < p.interval {
		return checkpoint{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := from / p.interval; i > start/p.interval; i-- {
		if c := p.slots[i-1]; c.at > start && c.at <= from {
			return c
		}
	}
	return checkpoint{}
}

func (p *WarpPlan) remember(at int64, last [3]int64) {
	p.mu.Lock()
	p.slots[at/p.interval-1] = checkpoint{at, last}
	p.mu.Unlock()
}
