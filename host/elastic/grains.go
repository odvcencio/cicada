package elastic

import (
	"context"
	"fmt"
	"math"

	"m31labs.dev/cicada/kernel/limits"
)

// A track only needs its accumulator when it is audible or might guide
// the next search. The four-hop window forgets every contribution before
// the last three positions. Replay at most those three, in order, to wake
// a track without changing a single overlap sum.
type grainSum struct {
	left, right []float64
	done        int64
}

type grainGroup struct {
	tracks     []Track
	sums       [limits.NativeMaxTracks]grainSum
	window     []float64
	lastSize   [3]int
	tail       []float64
	tailSize   int
	l, r       []float32
	first, end int64
	last       [3]int64
	steps      int64
}

func (g *grainGroup) init(tracks []Track, window []float64, l, r []float32, solo int) {
	g.tracks, g.window = tracks, window
	n := len(window)
	g.l, g.r = l, r
	if solo < 0 {
		// One allocation, including both planes, for a full render.
		data := make([]float64, 2*n*len(tracks))
		for i := range tracks {
			g.sums[i].left, g.sums[i].right = data[:n], data[n:2*n]
			data = data[2*n:]
		}
	}
}

func (g *grainGroup) reset() {
	g.steps = 0
	for i := range g.tracks {
		s := &g.sums[i]
		s.done = 0
		clear(s.left)
		clear(s.right)
	}
}

func (g *grainGroup) size(pos int64) int {
	n := len(g.window)
	if g.end-pos >= int64(n) {
		return n
	}
	return max(n/4, int(g.end-pos))
}

// Scale the smooth window to the samples that actually exist. Merely
// truncating it can drop a large contribution on a single frame.
func (g *grainGroup) weights(size int) []float64 {
	if size == len(g.window) {
		return g.window
	}
	if g.tailSize != size {
		if g.tail == nil {
			g.tail = make([]float64, len(g.window))
		}
		// Sample the center of each bin, floor((i+1/2)*n/size).
		// Carry the integer remainder to avoid a divide per sample.
		n := len(g.window)
		step, rem := n/size, n%size
		at, fraction := (n/2)/size, (n/2)%size
		for i := range size {
			g.tail[i] = g.window[at]
			at += step
			fraction += rem
			if fraction >= size {
				at++
				fraction -= size
			}
		}
		clear(g.tail[size:])
		g.tailSize = size
	}
	return g.tail
}

func (g *grainGroup) add(ctx context.Context, i int, pos int64, size int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	l, r := g.l[:len(g.window)], g.r[:len(g.window)]
	end := pos + int64(len(l))
	lo, hi := max(g.first, pos), min(g.end, end)
	if lo > pos || hi < end {
		clear(l)
		clear(r)
	}
	if hi > lo {
		if err := g.tracks[i].Read(ctx, lo, l[lo-pos:hi-pos], r[lo-pos:hi-pos]); err != nil {
			return err
		}
	}
	s := &g.sums[i]
	w := g.weights(size)
	if !overlap(s.left, l, w) || !overlap(s.right, r, w) {
		return fmt.Errorf("elastic source contains non-finite PCM")
	}
	s.done++
	return nil
}

func (g *grainGroup) restore(ctx context.Context, i int) error {
	s := &g.sums[i]
	if s.left == nil {
		n := len(g.window)
		data := make([]float64, 2*n)
		s.left, s.right = data[:n], data[n:]
	}
	if s.done < g.steps {
		missing := min(g.steps-s.done, int64(len(g.last)))
		s.done = g.steps - missing
		for j := len(g.last) - int(missing); j < len(g.last); j++ {
			if err := g.add(ctx, i, g.last[j], g.lastSize[j]); err != nil {
				return err
			}
		}
	}
	return nil
}

// Prefer the chosen guide whenever audible. Otherwise compare every
// microphone, including those muted in the preview, in recording order.
func (g *grainGroup) guide(ctx context.Context) (int, error) {
	best, level := 0, 0.0
	for i := range g.tracks {
		if err := g.restore(ctx, i); err != nil {
			return 0, err
		}
		if len(g.tracks) == 1 || g.steps == 0 {
			return 0, nil
		}
		s := &g.sums[i]
		peak := 0.0
		for j := 0; j < len(s.left)*3/4; j += max(1, len(s.left)/128) {
			peak = max(peak, math.Abs(s.left[j]), math.Abs(s.right[j]))
		}
		if i == 0 {
			if peak > 1e-4 {
				return 0, nil
			}
			// During a stretched tail the entire overlap can be padding.
			// No microphone has a sample left to guide this search.
			hop := int64(len(g.window) / 4)
			if (g.steps < 1 || g.last[2]+hop >= g.end) &&
				(g.steps < 2 || g.last[1]+2*hop >= g.end) &&
				(g.steps < 3 || g.last[0]+3*hop >= g.end) {
				return 0, nil
			}
		}
		if peak > level {
			level, best = peak, i
		}
	}
	return best, nil
}
