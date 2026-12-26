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

// Count all crossings, including the beginning and end of the clip.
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

// TestWarpSteadyPitch measures settled tuning and energy independently.
func TestWarpSteadyPitch(t *testing.T) {
	const rate = 44100
	for _, tone := range []float64{20, 31, 41.2034, 55, 440} {
		read := func(_ context.Context, at int64, l, r []float32) error {
			for i := range l {
				r[i] = float32(.4 * math.Sin(2*math.Pi*tone*float64(at+int64(i))/rate))
			}
			return nil
		}
		for _, text := range []string{"44100:22050", "22050:18000,44100:55000", "44100:66150", "44100:88200"} {
			m, err := warp.Parse(text, rate)
			if err != nil {
				t.Fatal(err)
			}
			// Interpolate crossing times in the settled interior. Counting a
			// partial cycle as a whole one can hide drift or invent detuning.
			var prev, first, last, power float64
			crossings, n := 0, 0
			err = Warp(t.Context(), rate, m, read, func(_ context.Context, at int64, l, r []float32) error {
				for i, v := range r {
					if l[i] != 0 {
						t.Fatal("stereo leak")
					}
					pos := at + int64(i)
					if pos >= rate/16 && pos < m.Duration()-rate/16 {
						if prev <= 0 && v > 0 {
							last = float64(pos-1) - prev/(float64(v)-prev)
							if crossings == 0 {
								first = last
							}
							crossings++
						}
						power += float64(v) * float64(v)
						n++
					}
					prev = float64(v)
				}
				return nil
			})
			if err != nil || crossings < 2 {
				t.Fatalf("%g Hz, %s: %d crossings, %v", tone, text, crossings, err)
			}
			hz := float64(crossings-1) * rate / (last - first)
			cents := 1200 * math.Log2(hz/tone)
			rms := math.Sqrt(power / float64(n))
			if math.Abs(cents) > 3 || rms < .26 || rms > .31 {
				t.Errorf("%g Hz, %s: %g Hz (%+.2f cents), RMS %.3f", tone, text, hz, cents, rms)
			}
			t.Logf("%g Hz, %s: %.3f Hz (%+.2f cents), RMS %.3f", tone, text, hz, cents, rms)
		}
	}
}

func BenchmarkWarpStereo(b *testing.B) {
	const rate = 48000
	m, err := warp.Parse("48000:72000", rate)
	if err != nil {
		b.Fatal(err)
	}
	for _, test := range []struct {
		name string
		hz   float64
	}{{"bass", 31}, {"mid", 440}} {
		b.Run(test.name, func(b *testing.B) {
			input := make([]float32, rate)
			for i := range input {
				input[i] = float32(.4 * math.Sin(2*math.Pi*test.hz*float64(i)/rate))
			}
			read := func(_ context.Context, at int64, l, r []float32) error {
				copy(l, input[at:])
				copy(r, input[at:])
				return nil
			}
			write := func(context.Context, int64, []float32, []float32) error { return nil }
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				if err := Warp(b.Context(), rate, m, read, write); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(b.N)*1.5/b.Elapsed().Seconds(), "x-realtime")
		})
	}
}

func TestWarpWindowMatchesCompleteRender(t *testing.T) {
	const rate = 48000
	source := make([]float32, rate*2)
	for i := range source {
		source[i] = float32(.025 * math.Sin(float64(i)*.13))
	}
	for _, attack := range []int{0, 4560, 22000, 34560, 71801, 82000, 93212} {
		source[attack] = 1
	}
	through := int64(0)
	read := func(_ context.Context, at int64, l, r []float32) error {
		through = max(through, at+int64(len(l)))
		for i, v := range source[at : at+int64(len(l))] {
			l[i] = v
			r[i] = -v
		}
		return nil
	}
	for _, spec := range []string{"", "96000:12000", "96000:48000", "96000:192000", "96000:768000", "22000:25678,41000:37412,96000:101111", "22000:100000,41000:100017,96000:102000"} {
		m, err := warp.Parse(spec, int64(len(source)))
		if err != nil {
			t.Fatal(err)
		}
		var all []float32
		err = Warp(t.Context(), rate, m, read, func(_ context.Context, at int64, l, r []float32) error { all = append(all, l...); return nil })
		if err != nil {
			t.Fatal(err)
		}
		for _, span := range [][2]int64{{0, 5178}, {1223, 4801}, {m.Frame(22000), m.Frame(23000)}, {23891, 42108}, {m.Duration() - 37, m.Duration()}} {
			through = 0
			from, to := span[0], min(span[1], m.Duration())
			if from >= to {
				continue
			}
			n := from
			err = WarpWindow(t.Context(), rate, m, from, to, read, func(_ context.Context, at int64, l, r []float32) error {
				if at != n || !slices.Equal(l, all[n:n+int64(len(l))]) {
					t.Fatalf("%s at %d: different left", spec, at)
				}
				for i, v := range l {
					if r[i] != -v {
						t.Fatal("lost stereo alignment")
					}
				}
				n += int64(len(l))
				return nil
			})
			if err != nil || n != to {
				t.Fatal(span, n, err)
			}
			if from == 0 && through > m.Source(to)+rate/10+rate/500+2 {
				t.Fatal("scanned past preview", through)
			}
		}
		if WarpWindow(t.Context(), rate, m, 1, 1, read, func(context.Context, int64, []float32, []float32) error { return nil }) == nil {
			t.Fatal("invalid preview window")
		}
	}
}
