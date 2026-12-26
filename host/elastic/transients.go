package elastic

import (
	"context"
	"fmt"
	"math"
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
	if read == nil || rate < 8000 || rate > 192000 || frames < 1 || limit < 1 {
		return nil, fmt.Errorf("invalid transient analysis input")
	}
	size := rate / 500
	left, right := make([]float32, 32*size), make([]float32, 32*size)
	hits := []int64{}
	next := int64(0)
	var env, edgeEnv float64
	var lastL, lastR float64
	edges := make([]float64, size)
	for base := int64(0); base < frames; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n := int(min(int64(len(left)), frames-base))
		if err := read(ctx, base, left[:n], right[:n]); err != nil {
			return nil, err
		}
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
				return nil, fmt.Errorf("non-finite transient input")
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
				} else {
					threshold := max(edge*.2, edgeEnv*1.75, env*.05)
					for i < end && edges[i-start] < threshold {
						i++
					}
				}
				frame := base + int64(i)
				if frame >= next && i < end {
					if len(hits) >= limit {
						return nil, fmt.Errorf("more than %d transients, select a shorter region", limit)
					}
					hits = append(hits, frame)
					next = frame + int64(rate/40)
				}
			}
			env = max(peak, float64(env*.94))
			edgeEnv = max(edge, float64(edgeEnv*.94))
		}
		base += int64(n)
	}
	return hits, nil
}
