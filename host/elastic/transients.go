package elastic

import (
	"context"
	"fmt"
	"math"
	"slices"
)

// StereoReader fills both planes. Mono sources duplicate the left channel.
type StereoReader func(context.Context, int64, []float32, []float32) error
type StereoWriter func(context.Context, int64, []float32, []float32) error

// Detect returns clip-relative onset frames in playback order. Measure peak
// amplitude per channel so a wide or polarity-inverted hit cannot cancel.
// Track level and first differences in 2 ms windows with a ~30 ms release.
// The second envelope catches a quiet attack over a louder sustained tone.
// Localize it within the window, then suppress retriggers for 25 ms.
func Detect(ctx context.Context, rate int, frames int64, read StereoReader, limit int) ([]int64, error) {
	return DetectGroup(ctx, rate, frames, []Track{{Read: read}}, limit)
}

// DetectGroup scans every track independently, merging close microphone
// arrivals at the earliest onset. Canceling polarities cannot hide a hit.
// Analysis and rendering use the same detector and merge rule.
func DetectGroup(ctx context.Context, rate int, frames int64, tracks []Track, limit int) ([]int64, error) {
	index, err := IndexGroup(ctx, rate, frames, tracks, limit)
	if err != nil {
		return nil, err
	}
	return index.hits, nil
}

type onsetState struct {
	next                       int64
	env, edgeEnv, lastL, lastR float64
}

// detector holds just one 64 ms block and one envelope per input. A long
// render can begin before the last attack in the recording has been read.
type detector struct {
	tracks              []Track
	states              []onsetState
	rate                int
	base, frames, allow int64
	left, right         []float32
	edges               []float64
	hits                []int64
	release             releasePeaks
	index               int
}

func newDetector(rate int, frames int64, tracks []Track) *detector {
	size := rate / 500
	planes := make([]float32, 64*size)
	return &detector{tracks: tracks, states: make([]onsetState, len(tracks)), rate: rate, frames: frames, left: planes[:32*size], right: planes[32*size:], edges: make([]float64, size), hits: make([]int64, 0, 3*len(tracks))}
}

func (d *detector) next(ctx context.Context, through int64) (int64, bool, error) {
	for {
		for d.index < len(d.hits) {
			frame := d.hits[d.index]
			d.index++
			if frame >= d.allow {
				d.allow = frame + int64(d.rate/80)
				return frame, true, nil
			}
		}
		if d.base >= min(through, d.frames) {
			return 0, false, nil
		}
		d.index = 0
		d.hits = d.hits[:0]
		n := int(min(int64(len(d.left)), d.frames-d.base))
		for i := range d.tracks {
			if err := ctx.Err(); err != nil {
				return 0, false, err
			}
			if err := d.scan(ctx, i, n); err != nil {
				return 0, false, err
			}
		}
		if len(d.tracks) > 1 {
			slices.Sort(d.hits)
		}
		d.base += int64(n)
	}
}

func (d *detector) scan(ctx context.Context, i, n int) error {
	base, rate := d.base, d.rate
	left, right, edges := d.left[:n], d.right[:n], d.edges
	size := len(edges)
	if err := d.tracks[i].Read(ctx, base, left, right); err != nil {
		return err
	}
	d.release.observe(size, d.frames-base-int64(n), left, right)
	s := &d.states[i]
	next, env, edgeEnv, lastL, lastR := s.next, s.env, s.edgeEnv, s.lastL, s.lastR
	if base == 0 {
		// A trimmed region need not start at zero. Its leading level
		// already counts as an onset, not a jump from a silent sample.
		lastL, lastR = float64(left[0]), float64(right[0])
	}
	for start := 0; start < n; start += size {
		peak, edge := 0.0, 0.0
		end := min(n, start+size)
		amp := func(i int) float64 { return max(math.Abs(float64(left[i])), math.Abs(float64(right[i]))) }
		for i := start; i < end; i++ {
			level := amp(i)
			peak = max(peak, level)
			l, r := float64(left[i]), float64(right[i])
			edges[i-start] = max(math.Abs(l-lastL), math.Abs(r-lastR))
			// A decay cut to silence has a large derivative. Test the
			// landing sample, since this window can still contain its tail.
			if level <= .001 {
				edges[i-start] = 0
			}
			edge = max(edge, edges[i-start])
			lastL, lastR = l, r
		}
		if math.IsInf(peak, 0) || math.IsNaN(peak) {
			return fmt.Errorf("non-finite transient input")
		}
		rise := peak > max(.001, env*2.5)
		// Require an audible edge and a local increase in high-frequency
		// content. Ignore a cut to silence and tiny recording noise.
		sharp := edge > max(.006, edgeEnv*3, env*.08) && peak > env*.2
		if (rise || sharp) && base+int64(end) > next {
			i := start
			if rise {
				threshold := max(peak*.12, env*1.5)
				for i < end && amp(i) < threshold {
					i++
				}
				// A smooth wave can start at a zero crossing, reaching
				// the threshold several samples into the first window.
				// Splitting there would stretch that prefix into a gap.
				// Retain an actual leading silence or a sharp first hit.
				if base == 0 && start == 0 && i > 0 && i+1 < end &&
					max(amp(0), amp(1)) > peak*.001 && amp(i+1) > amp(i) &&
					math.Abs(edges[i+1]-edges[i]) < threshold && float64(i)*edges[i] <= 2*amp(i) {
					i = 0
				}
			} else {
				threshold := max(edge*.2, edgeEnv*1.75, env*.05)
				for i < end && edges[i-start] < threshold {
					i++
				}
			}
			frame := base + int64(i)
			if frame >= next && i < end {
				d.hits = append(d.hits, frame)
				next = frame + int64(rate/40)
			}
		}
		env = max(peak, float64(env*.94))
		edgeEnv = max(edge, float64(edgeEnv*.94))
	}

	*s = onsetState{next, env, edgeEnv, lastL, lastR}
	return nil
}
