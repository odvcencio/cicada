package elastic

import (
	"context"
	"errors"
	"math"
	"testing"

	"m31labs.dev/cicada/internal/warp"
)

// Active mic, silent mic, and two different fallbacks. Choosing the solo
// mic as its own guide would produce a different waveform in every section.
func TestWarpSoloMatchesGroup(t *testing.T) {
	const rate, n = 16000, 3*16000 + 137
	sources := make([][]float32, 4)
	for i, hz := range []float64{53, 97, 311, 440} {
		sources[i] = make([]float32, n)
		for j := range sources[i] {
			v := .08 * math.Sin(2*math.Pi*float64(j)*hz/rate)
			if i == 0 && (j < rate/8 || j >= rate && j < 2*rate) || i == 1 && j > rate*3/2 {
				v = 0
			} else if i == 1 || i == 2 && j > rate*3/2 {
				v *= 2
			}
			sources[i][j] = float32(v)
		}
	}
	for k, at := range []int{119, rate - 573, rate*2 + 563, n - 41} {
		sources[k][at] = .94
	}
	tracks := make([]Track, len(sources))
	for i := range tracks {
		tracks[i].Read = groupSamples(sources[i])
	}
	index, err := IndexGroup(t.Context(), rate, n, tracks, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []warp.Map{
		{{}, {Source: n, Target: n}},
		{{}, {Source: n, Target: n * 2}},
		{{}, {Source: n / 3, Target: 31}, {Source: n / 2, Target: n - 17}, {Source: n, Target: n + 5513}},
		{{}, {Source: n, Target: 3}},
	} {
		full := groupAudio(t, rate, m, 0, m.Duration(), sources...)
		p, err := index.Prepare(m)
		if err != nil {
			t.Fatal(err)
		}
		end := m.Duration()
		for _, start := range []int64{end / 2, 0, end * 3 / 4, 1, end - 2} {
			to := min(end, start+rate/4+37)
			if start == 0 {
				to = end
			}
			for solo := len(tracks) - 1; solo >= 0; solo-- {
				for _, indexed := range []bool{true, false} {
					at := start
					tracks[solo].Write = func(_ context.Context, pos int64, l, r []float32) error {
						if pos != at {
							t.Fatalf("solo %d jumped from %d to %d", solo, at, pos)
						}
						for j, v := range l {
							if math.Float32bits(v) != math.Float32bits(full[solo][at]) || r[j] != -.5*v {
								t.Fatalf("indexed %v map %s solo %d at %d got %g want %g", indexed, m, solo, at, v, full[solo][at])
							}
							at++
						}
						return nil
					}
					if indexed {
						err = p.RenderSolo(t.Context(), start, to, tracks, solo)
					} else {
						err = WarpSoloWindow(t.Context(), rate, m, start, to, tracks, solo)
					}
					if err != nil || at != to {
						t.Fatalf("solo %d at %d of %d: %v", solo, at, to, err)
					}
					tracks[solo].Write = nil
				}
			}
		}
	}
}

func TestWarpSoloReads(t *testing.T) {
	const rate, n = 48000, 2 * 48000
	const solo = 6
	tracks := make([]Track, 8)
	base := seekSignals(rate, false)[0]
	reads := make([]int, len(tracks))
	for i := range tracks {
		tracks[i].Read = func(ctx context.Context, at int64, l, r []float32) error {
			reads[i]++
			return base.Read(ctx, at, l, r)
		}
	}
	tracks[solo].Write = base.Write
	index, err := IndexGroup(t.Context(), rate, n, tracks, 10)
	if err != nil {
		t.Fatal(err)
	}
	m := warp.Map{{}, {Source: n, Target: n * 2}}
	p, err := index.Prepare(m)
	if err != nil {
		t.Fatal(err)
	}
	clear(reads)
	if err = p.RenderSolo(t.Context(), 0, m.Duration(), tracks, solo); err != nil {
		t.Fatal(err)
	}
	for i, n := range reads {
		if (i == 0 || i == solo) != (n > 0) {
			t.Fatalf("unexpected first preview reads %v", reads)
		}
	}
	t.Logf("indexed solo reads per microphone %v", reads)
	clear(reads)
	if err = p.RenderSolo(t.Context(), 0, m.Duration(), tracks, solo); err != nil {
		t.Fatal(err)
	}
	for i, n := range reads {
		if (i == solo) != (n > 0) {
			t.Fatalf("warm solo read outside the selected microphone: %v", reads)
		}
	}
	t.Logf("replayed solo reads per microphone %v", reads)
	clear(reads)
	if err = WarpSoloWindow(t.Context(), rate, warp.Map{{}, {Source: n, Target: n}}, 33, n-19, tracks, solo); err != nil {
		t.Fatal(err)
	}
	for i, n := range reads {
		if (i == solo) != (n > 0) {
			t.Fatalf("dry reads %v", reads)
		}
	}
	for _, bad := range []int{-1, len(tracks), solo - 1} {
		if err = p.RenderSolo(t.Context(), 0, 123, tracks, bad); err == nil {
			t.Fatalf("accepted solo %d", bad)
		}
		if err = WarpSoloWindow(t.Context(), rate, m, 0, 123, tracks, bad); err == nil {
			t.Fatalf("accepted unindexed solo %d", bad)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err = p.RenderSolo(ctx, 0, 100, tracks, solo); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	blocked := errors.New("recording unavailable")
	tracks[solo].Read = func(context.Context, int64, []float32, []float32) error { return blocked }
	if err = p.RenderSolo(t.Context(), 900, 1000, tracks, solo); !errors.Is(err, blocked) {
		t.Fatal(err)
	}
}
