package elastic

import (
	"context"
	"fmt"
	"math"
	"slices"
	"testing"

	"m31labs.dev/cicada/internal/warp"
)

func TestWarpExtremeDurations(t *testing.T) {
	const rate = 48000
	hits := []int64{0, 3117, 7961, 17643, 40118}
	read := func(_ context.Context, at int64, l, r []float32) error {
		clear(l)
		clear(r)
		for _, hit := range hits {
			if i := hit - at; i >= 0 && i < int64(len(l)) {
				l[i], r[i] = .5, -.5
			}
		}
		return nil
	}
	for _, duration := range []int64{1, 2, 37, 1200, 6000, 192000, 384000, 768000} {
		m, err := warp.Parse(fmt.Sprintf("48000:%d", duration), rate)
		if err != nil {
			t.Fatal(err)
		}
		var peaks []int64
		var frames int64
		err = Warp(t.Context(), rate, m, read, func(_ context.Context, at int64, l, r []float32) error {
			if at != frames || len(l) == 0 {
				t.Fatalf("%d frames: discontinuity at %d, got %d samples", duration, at, len(l))
			}
			for i, v := range l {
				if v != -r[i] || v != 0 && v != .5 {
					t.Fatalf("attack smear at %d: %g", at+int64(i), v)
				}
				if v != 0 {
					peaks = append(peaks, at+int64(i))
				}
			}
			frames += int64(len(l))
			return nil
		})
		var want []int64
		for _, hit := range hits {
			if d := m.Frame(hit); d < duration {
				want = append(want, d)
			}
		}
		if err != nil || frames != duration || !slices.Equal(peaks, slices.Compact(want)) {
			t.Errorf("duration %d: got %d frames and attacks %v, want %v: %v", duration, frames, peaks, want, err)
		}
	}
}

func TestWarpExtremePitch(t *testing.T) {
	const rate = 48000
	for _, tc := range []struct{ source, target int64 }{{8 * rate, rate}, {4 * rate, rate}, {rate, 4 * rate}, {rate, 8 * rate}} {
		m := warp.Map{{}, {Source: tc.source, Target: tc.target}}
		for _, hz := range []float64{41.2034, 440} {
			pcm := make([]float32, tc.source)
			for i := range pcm {
				pcm[i] = float32(.4 * math.Sin(2*math.Pi*hz*float64(i)/rate))
			}
			read := func(_ context.Context, at int64, l, r []float32) error {
				copy(l, pcm[at:])
				copy(r, pcm[at:])
				return nil
			}
			var prev, first, last, power float64
			var n, crossings int
			err := Warp(t.Context(), rate, m, read, func(_ context.Context, at int64, l, r []float32) error {
				for i, v := range l {
					pos := at + int64(i)
					if pos >= rate/12 && pos < tc.target-rate/12 {
						if v != r[i] {
							t.Fatal("stereo drift")
						}
						if v > 0 && prev <= 0 {
							last = float64(pos-1) - prev/(float64(v)-prev)
							if crossings == 0 {
								first = last
							}
							crossings++
						}
						n++
						power += float64(v) * float64(v)
					}
					prev = float64(v)
				}
				return nil
			})
			if err != nil || crossings < 2 {
				t.Fatal(err, crossings)
			}
			ratio := float64(tc.target) / float64(tc.source)
			cents := 1200 * math.Log2(float64(crossings-1)*rate/(last-first)/hz)
			rms := math.Sqrt(power / float64(n))
			t.Logf("%gx %.4f Hz: %+.3f cents RMS %.4f", ratio, hz, cents, rms)
			if math.Abs(cents) > 4 || rms < .26 || rms > .31 {
				t.Errorf("%gx %.4f Hz: pitch or energy drift", ratio, hz)
			}
		}
	}
}
