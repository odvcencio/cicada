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
// A 2 ms peak envelope has fast attack and a ~30 ms release. Localize the
// leading edge inside the window, then suppress retriggers for 25 ms.
func Detect(ctx context.Context, rate int, frames int64, read StereoReader, limit int) ([]int64, error) {
	if read == nil || rate < 8000 || rate > 192000 || frames < 1 || limit < 1 {
		return nil, fmt.Errorf("invalid transient analysis input")
	}
	size := rate / 500
	left, right := make([]float32, 32*size), make([]float32, 32*size)
	hits := []int64{}
	next := int64(0)
	var env float64
	for base := int64(0); base < frames; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n := int(min(int64(len(left)), frames-base))
		if err := read(ctx, base, left[:n], right[:n]); err != nil {
			return nil, err
		}
		for start := 0; start < n; start += size {
			peak := 0.0
			end := min(n, start+size)
			amp := func(i int) float64 { return max(math.Abs(float64(left[i])), math.Abs(float64(right[i]))) }
			for i := start; i < end; i++ {
				peak = max(peak, amp(i))
			}
			if math.IsInf(peak, 0) || math.IsNaN(peak) {
				return nil, fmt.Errorf("non-finite transient input")
			}
			if peak > max(0.001, env*2.5) && base+int64(end) > next {
				threshold := max(peak*.12, env*1.5)
				i := start
				for i < end && amp(i) < threshold {
					i++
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
		}
		base += int64(n)
	}
	return hits, nil
}
