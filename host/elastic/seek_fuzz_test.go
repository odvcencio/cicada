package elastic

import (
	"context"
	"math"
	"slices"
	"testing"

	"m31labs.dev/cicada/internal/warp"
)

// Compare the incremental detector, the index, and a resumed preview to
// an uninterrupted render. Exercise abrupt changes of slope, detector
// window boundaries and attacks that round to one frame.
func FuzzWarpSeek(f *testing.F) {
	f.Add(uint16(3000), uint16(1), uint16(3800), uint16(3000), uint16(12), uint16(120), uint16(3037))
	f.Add(uint16(1), uint16(8800), uint16(3), uint16(7200), uint16(1200), uint16(1), uint16(7890))
	f.Add(uint16(4000), uint16(6000), uint16(6000), uint16(7821), uint16(991), uint16(3999), uint16(5007))
	const rate, n = 8000, 8099
	tone := make([]float32, n)
	for i := range tone {
		tone[i] = float32(.05 * math.Sin(2*math.Pi*39*float64(i)/rate))
	}
	f.Fuzz(func(t *testing.T, x, y, z, seek, size, a, b uint16) {
		split := int64(1 + x%(n-1))
		ma, mb := int64(1+y%9000), int64(1+z%9000)
		m := warp.Map{{}, {Source: split, Target: ma}, {Source: n, Target: ma + mb}}
		from := int64(seek) % m.Duration()
		to := min(m.Duration(), from+int64(size%2048)+1)
		hits := make([]float32, n)
		hits[a%n], hits[b%n] = .8, -.7
		hits[min(n-1, int(a%n)+18)] = .2
		wave := tone
		if x%2 == 0 {
			wave = slices.Clone(tone)
			release := 40 + int(z%920)
			for i := 1; i <= release; i++ {
				wave[n-i] *= float32(i) / float32(release)
			}
		}
		want := groupAudio(t, rate, m, 0, m.Duration(), wave, hits)
		tracks := []Track{{Read: groupSamples(wave)}, {Read: groupSamples(hits)}}
		index, err := IndexGroup(t.Context(), rate, n, tracks, 100)
		if err != nil {
			t.Fatal(err)
		}
		p, err := index.Prepare(m)
		if err != nil {
			t.Fatal(err)
		}
		// Exercise a changing mix of cached and recomputed alignments.
		if len(p.choices) > 0 && a%2 == 0 {
			p.choices = p.choices[:1+int(b)%len(p.choices)]
		}
		for phase := range 5 {
			start, end := from, to
			if phase == 1 {
				start, end = 0, m.Duration()
			}
			written := [2]int64{start, start}
			for i := range tracks {
				tracks[i].Write = func(_ context.Context, at int64, l, r []float32) error {
					if at != written[i] {
						t.Fatalf("track %d jump from %d to %d", i, written[i], at)
					}
					for j, v := range l {
						if v != want[i][at+int64(j)] || r[j] != -.5*v {
							t.Fatalf("mode %d, %s, attacks %v, [%d,%d), track %d, frame %d: %g want %g", phase, m, index.Attacks(), start, end, i, at+int64(j), v, want[i][at+int64(j)])
						}
					}
					written[i] += int64(len(l))
					return nil
				}
			}
			switch phase {
			case 0:
				err = WarpGroupWindow(t.Context(), rate, m, start, end, tracks)
			case 3, 4:
				solo := phase - 3
				err = p.RenderSolo(t.Context(), start, end, tracks, solo)
				if written[1-solo] != start {
					t.Fatalf("unselected microphone received samples")
				}
				written[1-solo] = end
			default:
				err = p.Render(t.Context(), start, end, tracks)
			}
			if err != nil || written[0] != end || written[1] != end {
				t.Fatal(written, end, err)
			}
		}
	})
}
