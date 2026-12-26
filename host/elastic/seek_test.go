package elastic

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"m31labs.dev/cicada/internal/warp"
)

func seekSignals(rate int, percussive bool) []Track {
	one := make([]float32, rate)
	for i := range one {
		one[i] = float32(.05 * math.Sin(2*math.Pi*64*float64(i)/float64(rate)))
	}
	tracks := make([]Track, 2)
	for i := range tracks {
		pcm := slices.Clone(one)
		if percussive {
			for k := 19 + i*37; k < len(pcm); k += rate / 4 {
				pcm[k] = .9
			}
		}
		tracks[i] = Track{
			Read: func(_ context.Context, at int64, l, r []float32) error {
				x := int(at % int64(rate))
				for j := range l {
					l[j], r[j] = pcm[x], -.5*pcm[x]
					x++
					if x == rate {
						x = 0
					}
				}
				return nil
			},
			Write: func(context.Context, int64, []float32, []float32) error { return nil },
		}
	}
	return tracks
}

func TestWarpPlanSeeks(t *testing.T) {
	for _, rate := range []int{8000, 44100, 96000} {
		n := int64(3*rate + 13)
		sources := [][]float32{make([]float32, n), make([]float32, n)}
		for i := range sources[0] {
			sources[0][i] = float32(.07 * math.Sin(2*math.Pi*53*float64(i)/float64(rate)))
			sources[1][i] = float32(.04 * math.Sin(2*math.Pi*301*float64(i)/float64(rate)))
			if i > rate && i < 2*rate {
				sources[0][i] = 0
			}
		}
		for i, at := range []int64{0, n / 7, n/7 + 23, n/3 + 33, n*2/3 + 17, n - 4} {
			sources[i%2][at] = .8
		}
		tracks := []Track{{Read: groupSamples(sources[0])}, {Read: groupSamples(sources[1])}}
		index, err := IndexGroup(t.Context(), rate, n, tracks, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range []warp.Map{
			{{}, {Source: n, Target: n}},
			{{}, {Source: n, Target: n * 3}},
			{{}, {Source: n / 2, Target: 2}, {Source: n, Target: n + 1}},
			{{}, {Source: n / 5, Target: n / 2}, {Source: n / 2, Target: n/2 + 18}, {Source: n, Target: 3 * n / 4}},
			{{}, {Source: n, Target: 3}},
		} {
			full := groupAudio(t, rate, m, 0, m.Duration(), sources...)
			plan, err := index.Prepare(m)
			if err != nil {
				t.Fatal(err)
			}
			last := m.Duration()
			// Seek before warming the plan, including into a cluster of
			// attacks mapped to the same output frame. Repeat after warming.
			for _, from := range []int64{last - 2, 0, last / 2, last / 3, last - 1, last * 5 / 7, 1} {
				to := min(last, from+int64(rate/10+17))
				if from == 0 {
					to = last
				}
				written := make([]int64, len(tracks))
				for i := range tracks {
					at := from
					tracks[i].Write = func(_ context.Context, pos int64, l, r []float32) error {
						if pos != at {
							t.Fatalf("track %d: at %d want %d", i, pos, at)
						}
						for j, v := range l {
							if math.Float32bits(v) != math.Float32bits(full[i][pos+int64(j)]) || r[j] != -.5*v {
								t.Fatalf("%d Hz, %s, [%d,%d), track %d, frame %d: %.9f want %.9f", rate, m, from, to, i, pos+int64(j), v, full[i][pos+int64(j)])
							}
						}
						at += int64(len(l))
						written[i] = at
						return nil
					}
				}
				if err := plan.Render(t.Context(), from, to, tracks); err != nil {
					t.Fatal(err)
				}
				for i, end := range written {
					if end != to {
						t.Fatalf("track %d: ended at %d, want %d", i, end, to)
					}
				}
			}
		}
	}
}

func TestWarpPlanBounds(t *testing.T) {
	const rate, frames = 48000, 48000 * 5
	tracks := seekSignals(rate, false)
	index, err := IndexGroup(t.Context(), rate, frames, tracks, 20)
	if err != nil {
		t.Fatal(err)
	}
	if h := index.Attacks(); len(h) != 1 {
		t.Fatal(h)
	} else {
		h[0] = frames
	}
	if index.Attacks()[0] >= frames {
		t.Fatal("returned mutable index")
	}
	if _, err := index.Prepare(nil); err == nil {
		t.Error("accepted missing map")
	}
	if _, err := index.Prepare(warp.Map{{}, {Source: frames - 1, Target: frames}}); err == nil {
		t.Error("accepted changed trim")
	}
	m := warp.Map{{}, {Source: frames, Target: frames * 2}}
	p, err := index.Prepare(m)
	if err != nil {
		t.Fatal(err)
	}
	m[1].Target = 10
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := p.Render(ctx, 0, frames, tracks); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := p.Render(t.Context(), 0, frames, tracks[:1]); err == nil {
		t.Error("accepted missing microphone")
	}
	if err := p.Render(t.Context(), 0, frames*2+1, tracks); err == nil {
		t.Error("accepted out of bounds window")
	}
	if err := p.Render(t.Context(), 0, frames*2, tracks); err != nil {
		t.Fatal(err)
	}
	var first int64 = frames
	for i := range tracks {
		read := tracks[i].Read
		tracks[i].Read = func(ctx context.Context, at int64, l, r []float32) error {
			first = min(first, at)
			return read(ctx, at, l, r)
		}
	}
	if err := p.Render(t.Context(), frames*2-4096, frames*2, tracks); err != nil {
		t.Fatal(err)
	}
	if first < frames-rate/3 || first == frames {
		t.Fatalf("late seek started reading at %d of %d", first, frames)
	}
	large, err := index.Prepare(warp.Map{{}, {Source: frames, Target: warp.MaxFrames}})
	if err != nil || len(large.slots) > 16384 {
		t.Fatal("unbounded checkpoints", err)
	}
	if len(large.choices) != 1<<17 {
		t.Fatalf("alignment budget for longest clip: %d slots", len(large.choices))
	}
	for _, end := range []warp.Point{{Source: 1 << 32, Target: rate}, {Source: rate, Target: 1 << 32}} {
		index := AttackIndex{rate: rate, frames: end.Source}
		huge, err := index.Prepare(warp.Map{{}, end})
		if err != nil || len(huge.choices) != 0 || len(huge.slots) > 16384 {
			t.Fatal("long coordinates must use only sparse checkpoints", end, err)
		}
	}
	if len(p.slots) == 0 {
		t.Fatal("missing sustained checkpoints")
	}
	t.Logf("late sustained seek reads from %d of %d, %d slots at playback limit", first, frames, len(large.slots))
}

func TestWarpPlanChoiceWrap(t *testing.T) {
	const hop = 80
	p := &WarpPlan{choices: make([]atomic.Uint64, 3)}
	if _, ok := p.choice(0, hop); ok {
		t.Fatal("uninitialized choice")
	}
	p.rememberChoice(hop+17, hop, 19)
	p.rememberChoice(hop*4+31, hop, 0)
	for _, at := range []int64{hop + 17, hop*4 + 30, hop*4 + 32} {
		if _, ok := p.choice(at, hop); ok {
			t.Fatalf("stale alignment at %d", at)
		}
	}
	if pos, ok := p.choice(hop*4+31, hop); !ok || pos != 0 {
		t.Fatalf("lost wrapped position %d %v", pos, ok)
	}
}

func TestWarpPlanResumesAtWarmHop(t *testing.T) {
	const hop, start = 80, 39 // attack off the hop grid
	p := &WarpPlan{choices: make([]atomic.Uint64, 6), window: grainWindow(hop), interval: 25 * hop}
	at := int64(start + 15*hop)
	want := checkpoint{at, [3]int64{1340, 1413, 1500}}
	for i, pos := range want.last {
		p.rememberChoice(at-int64(3-i)*hop, hop, pos)
	}
	for _, distance := range []int64{0, 1, hop - 1} {
		if got := p.resume(start, at+distance); got != want {
			t.Fatalf("resume at offset %d: %+v, want %+v", distance, got, want)
		}
	}
	if got := p.resume(at-hop, at+17); got.at != 0 {
		t.Fatal("used contributions from before an attack", got)
	}
	p.rememberChoice(at+4*hop, hop, 1) // evict the middle contribution
	if got := p.resume(start, at+17); got.at != 0 {
		t.Fatal("used an incomplete overlap", got)
	}
}

func TestWarpPlanConcurrent(t *testing.T) {
	const rate, frames = 8000, 16000
	tracks := seekSignals(rate, false)
	index, err := IndexGroup(t.Context(), rate, frames, tracks, 100)
	if err != nil {
		t.Fatal(err)
	}
	p, err := index.Prepare(warp.Map{{}, {Source: frames, Target: frames * 2}})
	if err != nil {
		t.Fatal(err)
	}
	p.choices = p.choices[:13] // Force eviction while other readers are searching.
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Go(func() {
			if err := p.Render(t.Context(), int64(i*2450), int64(24000+i*1000), tracks); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}

func BenchmarkWarpSeek(b *testing.B) {
	const rate, frames = 48000, 30 * 48000
	m := warp.Map{{}, {Source: frames, Target: 45 * rate}}
	from, to := m.Duration()-4096, m.Duration()
	for _, percussive := range []bool{true, false} {
		tracks := seekSignals(rate, percussive)
		index, err := IndexGroup(b.Context(), rate, frames, tracks, 1000)
		if err != nil {
			b.Fatal(err)
		}
		p, err := index.Prepare(m)
		if err != nil {
			b.Fatal(err)
		}
		if err := p.Render(b.Context(), 0, to, tracks); err != nil {
			b.Fatal(err)
		}
		for _, cached := range []bool{false, true} {
			b.Run(fmt.Sprintf("hits=%d/indexed=%t", len(index.hits), cached), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					var err error
					if cached {
						err = p.Render(b.Context(), from, to, tracks)
					} else {
						err = WarpGroupWindow(b.Context(), rate, m, from, to, tracks)
					}
					if err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
