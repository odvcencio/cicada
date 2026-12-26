package warp

import (
	"math"
	"slices"
	"testing"

	"m31labs.dev/cicada/kernel/seq"
)

func TestSnap(t *testing.T) {
	m, _ := Parse("26000:25500,48000:48000", 48000)
	for strength, want := range map[int]int64{50: 11900, 100: 12000} {
		g := Grid{Clocks: []seq.Clock{{SampleRate: 48000, BPMMilli: 120000}}, Meter: seq.Meter{Beats: 4, Unit: 4}}
		out, hits, err := g.Snap(m, []int64{0, 11800, 12000, 26000, 35900, 47900}, "1/8", strength)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Parse(out.String(), 48000); err != nil {
			t.Fatal(err)
		}
		if strength == 50 {
			want = (m.Frame(11800) + 12000 + 1) / 2
		}
		if hits[1].Target != want || hits[0].Status != "pinned" || (strength == 100 && hits[2].Status != "skipped") || (strength == 50 && hits[2].Status != "moved") || hits[3].Target != 25500 || hits[3].Status != "pinned" || out.Duration() != 48000 {
			t.Fatal(hits, out)
		}
	}
}

func TestWarpGridHalfFrame(t *testing.T) {
	g := Grid{Clocks: []seq.Clock{{SampleRate: 48000, BPMMilli: 120000}}, Meter: seq.Meter{Beats: 4, Unit: 4}}
	// At 25 frames per tick, one beat and half a tick is 24,012.5 frames.
	mid := 960.5 / float64(seq.PPQ)
	for _, tc := range []struct {
		beats float64
		want  int64
	}{{math.Nextafter(mid, 0), 24012}, {mid, 24013}, {math.Nextafter(mid, 2), 24013}} {
		if got, err := g.Frames(tc.beats); err != nil || got != tc.want {
			t.Fatalf("Frames(%.17g) = %d, %v, want %d", tc.beats, got, err, tc.want)
		}
	}
}

func TestWarpGridDivisions(t *testing.T) {
	for _, v := range Divisions {
		if step, err := gridStep(seq.MeterMap{}, v); err != nil || step < 1 {
			t.Fatal(v, err)
		}
	}
	g := Grid{Clocks: []seq.Clock{{SampleRate: 48000, BPMMilli: 120000}}, Meter: seq.Meter{Beats: 4, Unit: 4}}
	m, _ := Parse("", 48000)
	for division, want := range map[string]int64{"1/8t": 8000, "1/16.": 9000, "1/64": 9000} {
		_, hits, err := g.Snap(m, []int64{8800}, division, 100)
		if err != nil || hits[0].Target != want {
			t.Fatal(division, hits, err)
		}
	}
}

// A page shows only its hits but describes the edit of the entire take.
// Preserve earlier markers, the full map and whether off-page hits moved.
func TestSnapWindow(t *testing.T) {
	const rate = 48000
	g := Grid{Clocks: []seq.Clock{{SampleRate: rate, BPMMilli: 120000}}, Meter: seq.Meter{Beats: 4, Unit: 4}}
	src := make([]int64, 9000)
	for i := range src {
		src[i] = int64(i) * 8013
	}
	end := src[len(src)-1] + 100
	m := Map{{}, {Source: src[255], Target: src[255] + 1111}, {Source: end, Target: end}}
	for _, strength := range []int{0, 65, 100} {
		want, hits, err := g.Snap(m, src, "1/8", strength)
		if err != nil {
			t.Fatal(err)
		}
		var counts SnapStats
		for _, h := range hits {
			switch h.Status {
			case "moved":
				counts.Moved++
			case "skipped":
				counts.Skipped++
			}
		}
		for _, start := range []int{0, 1, 255, 256, len(src) - 1, len(src)} {
			stop := min(start+256, len(src))
			points, page, changed, err := g.SnapWindow(m, src, "1/8", strength, start, stop)
			if err != nil || !slices.Equal(page, hits[start:stop]) || !slices.Equal(points, want) || counts != changed {
				t.Fatalf("strength %d, [%d,%d), counts %v/%v: %v", strength, start, stop, counts, changed, err)
			}
			if cap(page) > 256 {
				t.Fatal("kept the full attack report", cap(page))
			}
		}
	}
	for _, bounds := range [][2]int{{-1, 3}, {5, 3}, {2, len(src) + 1}} {
		if _, _, _, err := g.SnapWindow(m, src, "1/8", 70, bounds[0], bounds[1]); err == nil {
			t.Fatal("invalid page", bounds)
		}
	}
	for _, bad := range []Map{{{Source: 1}, {Source: 2, Target: 4}}, {{}, {Source: 1, Target: 5}, {Source: 1, Target: 12}}} {
		if _, _, err := g.Snap(bad, []int64{0}, "1/8", 50); err == nil {
			t.Error("malformed timing map")
		}
	}
	src[len(src)-1] = 3
	if _, _, _, err := g.SnapWindow(m, src, "1/8", 70, 0, 1); err == nil {
		t.Fatal("unordered attacks after page")
	}
}

func BenchmarkGridSnap(b *testing.B) {
	g := Grid{Clocks: []seq.Clock{{SampleRate: 48000, BPMMilli: 120000}}, Meter: seq.Meter{Beats: 4, Unit: 4}}
	src := make([]int64, 1<<17)
	for i := range src {
		src[i] = int64(i)*3657 + 19
	}
	m := Map{{}, {Source: src[len(src)-1] + 2843, Target: src[len(src)-1] + 3025}}
	for _, tc := range []struct {
		name       string
		start, end int
	}{{"full", 0, len(src)}, {"page", len(src) - 256, len(src)}, {"studio", 0, 0}} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				points, hits, _, err := g.SnapWindow(m, src, "1/16", 83, tc.start, tc.end)
				if err != nil || len(points) != MaxPoints || len(hits) != tc.end-tc.start {
					b.Fatal(len(points), len(hits), err)
				}
			}
		})
	}
}
