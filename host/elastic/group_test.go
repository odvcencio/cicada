package elastic

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"

	"m31labs.dev/cicada/internal/warp"
	"m31labs.dev/cicada/kernel/limits"
)

func groupSamples(src []float32) StereoReader {
	return func(_ context.Context, at int64, l, r []float32) error {
		for i, v := range src[at : at+int64(len(l))] {
			l[i], r[i] = v, -.5*v
		}
		return nil
	}
}

func groupAudio(t *testing.T, rate int, m warp.Map, from, to int64, input ...[]float32) [][]float32 {
	t.Helper()
	tracks := make([]Track, len(input))
	output := make([][]float32, len(tracks))
	for i, src := range input {
		tracks[i].Read = groupSamples(src)
		tracks[i].Write = func(_ context.Context, at int64, l, r []float32) error {
			if at != from+int64(len(output[i])) || len(l) == 0 || len(l) != len(r) {
				t.Fatalf("track %d: discontinuity at %d", i, at)
			}
			for j, v := range l {
				if r[j] != -.5*v {
					t.Fatalf("track %d: stereo polarity at %d", i, at+int64(j))
				}
			}
			output[i] = append(output[i], l...)
			return nil
		}
	}
	if err := WarpGroupWindow(t.Context(), rate, m, from, to, tracks); err != nil {
		t.Fatal(err)
	}
	for i, block := range output {
		if int64(len(block)) != to-from {
			t.Fatalf("track %d: %d frames", i, len(block))
		}
	}
	return output
}

// An independent stretch can keep its own stereo image and still destroy
// the phase relationship between mics. A recorded sum must null against the
// sum of the two separately stored signals after a shared warp.
func TestGroupPhaseNull(t *testing.T) {
	const rate = 48000
	a, b, sum := make([]float32, rate), make([]float32, rate), make([]float32, rate)
	for i := range a {
		a[i] = float32(int(2048*math.Sin(2*math.Pi*173*float64(i)/rate))) / 8192
		b[i] = float32(int(1024*math.Sin(2*math.Pi*67*float64(i)/rate))) / 8192
		if i == 12340 || i == 32000 {
			b[i] += .5
		}
		sum[i] = a[i] + b[i]
	}
	for _, spec := range []string{"", "48000:13041", "48000:120400", "13000:7000,22000:60201,48000:63123"} {
		m, err := warp.Parse(spec, rate)
		if err != nil {
			t.Fatal(err)
		}
		all := groupAudio(t, rate, m, 0, m.Duration(), a, b, sum)
		var residual float64
		for i, v := range all[2] {
			residual = max(residual, math.Abs(float64(v)-float64(all[0][i])-float64(all[1][i])))
		}
		if residual > 1e-7 {
			t.Fatalf("map %s: null residual %g", spec, residual)
		}
		t.Logf("map %q: peak residual %g", spec, residual)
		for _, span := range [][2]int64{{0, 100}, {m.Frame(12340) - 11, m.Frame(12340) + 7}, {m.Duration()/2 + 23, m.Duration() - 49}, {m.Duration() - 73, m.Duration()}} {
			part := groupAudio(t, rate, m, span[0], span[1], a, b, sum)
			for i, block := range part {
				if !slices.Equal(block, all[i][span[0]:span[1]]) {
					t.Fatalf("map %s: track %d range %v disagrees with full render", spec, i, span)
				}
			}
		}
		if spec == "48000:13041" {
			var independent float64
			x := groupAudio(t, rate, m, 0, m.Duration(), a)[0]
			y := groupAudio(t, rate, m, 0, m.Duration(), b)[0]
			z := groupAudio(t, rate, m, 0, m.Duration(), sum)[0]
			for i, v := range z {
				independent = max(independent, math.Abs(float64(v)-float64(x[i])-float64(y[i])))
			}
			if independent < .01 {
				t.Fatal("test signals did not distinguish independent timing")
			}
			t.Logf("independent timing: peak residual %g", independent)
		}
	}
}

func TestGroupAttackArrival(t *testing.T) {
	const rate = 48000
	a, b := make([]float32, rate), make([]float32, rate)
	// Include a pair split across two detector blocks and a quiet guide
	// while only the second microphone hears an attack.
	a[3000], b[3137], b[16263], a[34000], b[34137] = 1, -1, .5, .5, -.5
	hits, err := DetectGroup(t.Context(), rate, rate, []Track{{Read: groupSamples(a)}, {Read: groupSamples(b)}}, 3)
	if err != nil || !slices.Equal(hits, []int64{3000, 16263, 34000}) {
		t.Fatal(hits, err)
	}
	for _, spec := range []string{"48000:12000", "48000:71235", "48000:288000"} {
		m, err := warp.Parse(spec, rate)
		if err != nil {
			t.Fatal(err)
		}
		result := groupAudio(t, rate, m, 0, m.Duration(), a, b)
		for i, want := range []map[int64]float32{
			{m.Frame(3000): 1, m.Frame(34000): .5},
			{m.Frame(3000) + 137: -1, m.Frame(16263): .5, m.Frame(34000) + 137: -.5},
		} {
			for j, v := range result[i] {
				if v != want[int64(j)] {
					t.Fatalf("%s track %d frame %d: got %g, want %g", spec, i, j, v, want[int64(j)])
				}
			}
		}
	}
}

func TestGroupSilentGuide(t *testing.T) {
	const rate = 44100
	src := make([]float32, rate)
	for i := range src {
		src[i] = float32(math.Sin(2 * math.Pi * 147 * float64(i) / rate))
	}
	m := warp.Map{{}, {Source: rate, Target: rate * 3}}
	solo := groupAudio(t, rate, m, 0, m.Duration(), src)[0]
	group := groupAudio(t, rate, m, 0, m.Duration(), make([]float32, rate), src)
	if !slices.Equal(group[1], solo) {
		t.Fatal("active channel must take over for silent guide")
	}
}

func TestGroupStopsEarly(t *testing.T) {
	const rate = 48000
	empty := func(_ context.Context, _ int64, l, r []float32) error { clear(l); clear(r); return nil }
	sink := func(context.Context, int64, []float32, []float32) error { return nil }
	m := warp.Map{{}, {Source: rate * 60 * 60 * 4, Target: rate * 60 * 60 * 5}}
	test := func(ctx context.Context, tracks []Track) error {
		return WarpGroupWindow(ctx, rate, m, 0, m.Duration(), tracks)
	}
	for _, group := range [][]Track{nil, make([]Track, limits.NativeMaxTracks+1), {{Read: empty}}, {{Write: sink}}} {
		if err := test(t.Context(), group); err == nil {
			t.Fatal("accepted invalid group")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(test(ctx, []Track{{empty, sink}}), context.Canceled) {
		t.Fatal("missed cancellation")
	}
	fail := errors.New("input device error")
	if err := test(t.Context(), []Track{{empty, sink}, {func(context.Context, int64, []float32, []float32) error { return fail }, sink}}); !errors.Is(err, fail) {
		t.Fatal(err)
	}
	tracks := make([]Track, limits.NativeMaxTracks)
	var last int64
	for i := range tracks {
		tracks[i] = Track{func(ctx context.Context, at int64, l, r []float32) error {
			last = max(last, at+int64(len(l)))
			return empty(ctx, at, l, r)
		}, sink}
	}
	tracks[len(tracks)-1].Write = func(context.Context, int64, []float32, []float32) error { return fail }
	if err := test(t.Context(), tracks); !errors.Is(err, fail) || last > rate/5 {
		t.Fatal(err, last)
	}
	t.Logf("%d-track, five-hour render emitted the first block after reading through frame %d", len(tracks), last)
}

func BenchmarkWarpGroup(b *testing.B) {
	const rate = 48000
	m := warp.Map{{}, {Source: rate, Target: rate * 3 / 2}}
	for _, count := range []int{2, 8, 16, 32, 64} {
		b.Run(fmt.Sprintf("%d", count), func(b *testing.B) {
			tracks := make([]Track, count)
			for j := range tracks {
				src := make([]float32, rate)
				for i := range src {
					src[i] = float32(.45 * math.Sin(2*math.Pi*float64(120+17*j)*float64(i)/rate))
				}
				tracks[j].Read = func(_ context.Context, at int64, l, r []float32) error {
					copy(l, src[at:])
					copy(r, src[at:])
					return nil
				}
				tracks[j].Write = func(context.Context, int64, []float32, []float32) error { return nil }
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				if err := WarpGroupWindow(b.Context(), rate, m, 0, m.Duration(), tracks); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(b.N)*1.5/b.Elapsed().Seconds(), "x-realtime")
		})
	}
}
