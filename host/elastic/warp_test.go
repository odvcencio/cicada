package elastic

import (
	"context"
	"math"
	"slices"
	"testing"

	"m31labs.dev/cicada/internal/warp"
)

func TestWarpLocksStereoAttacks(t *testing.T) {
	const rate = 48000
	hits := []int64{0, 3072, 17011, 33170}
	pcm := make([]float32, rate)
	for _, i := range hits {
		pcm[i] = .8
	}
	read := func(_ context.Context, at int64, l, r []float32) error {
		for i := range l {
			r[i] = pcm[int(at)+i]
			l[i] = -r[i] * .5
		}
		return nil
	}
	got, err := Detect(context.Background(), rate, rate, read, len(hits))
	if err != nil || !slices.Equal(got, hits) {
		t.Fatal(got, err)
	}
	if _, err := Detect(context.Background(), rate, rate, read, 2); err == nil {
		t.Fatal("unbounded detection")
	}
	for _, text := range []string{"", "3072:4096,17011:15111,33170:40001,48000:52000", "48000:24000", "48000:96000"} {
		m, err := warp.Parse(text, rate)
		if err != nil {
			t.Fatal(err)
		}
		n := int64(0)
		var peaks []int64
		err = Warp(context.Background(), rate, m, read, func(_ context.Context, at int64, l, r []float32) error {
			if at != n {
				t.Fatal(at, n)
			}
			for i, v := range r {
				if l[i] != -v*.5 {
					t.Fatal("stereo phase changed")
				}
				if v != 0 {
					if v != .8 {
						t.Fatalf("smear at %d: %v", n, v)
					}
					peaks = append(peaks, n)
				}
				n++
			}
			return nil
		})
		if err != nil || n != m.Duration() || len(peaks) != len(hits) {
			t.Fatalf("warp %q: %d, peaks %v, %v", text, n, peaks, err)
		}
		for i, p := range peaks {
			if p != m.Frame(hits[i]) {
				t.Fatal(peaks)
			}
		}
		t.Logf("map %q, %d frames, attacks %v, zero extra peaks", text, n, peaks)
	}
}

func TestWarpStereoPitch(t *testing.T) {
	const rate = 44100
	read := func(_ context.Context, at int64, l, r []float32) error {
		for i := range l {
			r[i] = float32(.4 * math.Sin(2*math.Pi*440*float64(at+int64(i))/rate))
		}
		return nil
	}
	for _, text := range []string{"44100:22050", "22050:18000,44100:55000", "44100:88200"} {
		m, err := warp.Parse(text, rate)
		if err != nil {
			t.Fatal(err)
		}
		var prev float32
		crosses := 0
		err = Warp(context.Background(), rate, m, read, func(_ context.Context, _ int64, l, r []float32) error {
			for i, v := range r {
				if l[i] != 0 {
					t.Fatal("stereo leak")
				}
				if prev <= 0 && v > 0 {
					crosses++
				}
				prev = v
			}
			return nil
		})
		hz := float64(crosses) * rate / float64(m.Duration())
		if err != nil || math.Abs(hz-440) > 4 {
			t.Fatalf("%s: %v, pitch %g", text, err, hz)
		}
		t.Logf("%s: %.2f Hz", text, hz)
	}
}
