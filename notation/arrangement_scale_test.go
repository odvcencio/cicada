package notation

import (
	"fmt"
	"math"
	"reflect"
	"strconv"
	"testing"

	"m31labs.dev/cicada/kernel/seq"
)

// Keep the original pairwise predicate as an oracle, including invalid
// times. Overlap diagnostics must not depend on the order of declarations.
func checkPlacementOverlaps(t *testing.T, ps []Placement) {
	t.Helper()
	flags := placementOverlaps(ps)
	for i, p := range ps {
		want := false
		for _, other := range ps {
			if p.Name != other.Name && p.Track == other.Track && p.AtTick < other.AtTick+other.LengthTicks && other.AtTick < p.AtTick+p.LengthTicks {
				want = true
				break
			}
		}
		if got := flags != nil && flags[i]; got != want {
			t.Fatalf("placement %d overlap = %v, want %v in %+v", i, got, want, ps)
		}
	}
}

func TestPlacementOverlapBoundaries(t *testing.T) {
	for _, ps := range [][]Placement{
		{{Name: "a", LengthTicks: 10}, {Name: "b", AtTick: 10, LengthTicks: 8}, {Name: "c", Track: "other", LengthTicks: 30}},
		{{Name: "a", AtTick: 4, LengthTicks: 2}, {Name: "a", AtTick: 1, LengthTicks: 20}, {Name: "b", AtTick: 6, LengthTicks: 8}},
		{{Name: "a", LengthTicks: 10}, {Name: "b", AtTick: 20, LengthTicks: -21}, {Name: "c", AtTick: 5, LengthTicks: 3}},
		{{Name: "a", AtTick: math.MaxInt64 - 1, LengthTicks: 8}, {Name: "b", AtTick: math.MinInt64, LengthTicks: math.MaxInt64}},
	} {
		checkPlacementOverlaps(t, ps)
	}
}

func FuzzPlacementOverlaps(f *testing.F) {
	f.Add([]byte{1, 0, 100, 1, 20, 30, 5, 35, 2, 6, 20, 80})
	f.Add([]byte{2, 10, 20, 8, 9, 60, 10, 45, 55, 6, 30, 55})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 768 {
			t.Skip()
		}
		ps := make([]Placement, len(data)/3)
		for i := range ps {
			key := data[3*i]
			ps[i] = Placement{
				Name: strconv.Itoa(int(key >> 2)), Track: strconv.Itoa(int(key & 3)),
				AtTick: int64(int8(data[3*i+1])), LengthTicks: int64(int8(data[3*i+2])),
			}
		}
		checkPlacementOverlaps(t, ps)
	})
}

func TestPlacementOverlapDiagnosticsStayInSourceOrder(t *testing.T) {
	s := &Score{Version: 2, Tracks: []Track{{Name: "bass", Kind: "acid"}}, Patterns: []Pattern{{Name: "pulse", Kind: "acid"}}, Arrange: &Arrangement{}}
	for i, tick := range []int64{480, 2400, 0, 960, 1440} {
		s.Arrange.Placements = append(s.Arrange.Placements, Placement{
			Name: fmt.Sprintf("p%d", i), Track: "bass", Content: "pulse",
			AtTick: tick, LengthTicks: 960, Position: Position{Line: i + 1},
			Params: []Param{{Name: "at", Value: fmt.Sprint(tick, "ticks")}, {Name: "length", Value: "960ticks"}},
		})
	}
	var lines []int
	for _, d := range ValidateArrangement(s) {
		if d.Code != "CICADA-UNSUPPORTED" || d.Message != "overlapping step patterns on track bass" {
			t.Fatal(d)
		}
		lines = append(lines, d.Position.Line)
	}
	if !reflect.DeepEqual(lines, []int{1, 3, 4, 5}) {
		t.Fatalf("overlap lines %v", lines)
	}
}

func BenchmarkValidateArrangement(b *testing.B) {
	for _, n := range []int{8, 1024, 4096, 16384} {
		for _, kind := range []string{"acid", "audio"} {
			b.Run(fmt.Sprintf("%s/%d", kind, n), func(b *testing.B) {
				s := &Score{Version: 2, Tracks: []Track{{Name: "bass", Kind: kind}}, Arrange: &Arrangement{}}
				if kind == "audio" {
					s.Assets = []Asset{{Name: "take", Frames: int64(n) * 6000, RateHz: 48000, Channels: 1}}
				} else {
					s.Patterns = []Pattern{{Name: "pulse", Kind: "acid"}}
				}
				for i := range n {
					at := int64(i) * seq.TicksPerStep
					p := Placement{Name: "p" + strconv.Itoa(i), Content: "pulse", Track: "bass", AtTick: at, LengthTicks: seq.TicksPerStep,
						Params: []Param{{Name: "at", Value: fmt.Sprint(at, "ticks")}, {Name: "length", Value: fmt.Sprint(seq.TicksPerStep, "ticks")}}}
					if kind == "audio" {
						p.Content = "c" + strconv.Itoa(i)
						start := int64(i) * 6000
						s.Clips = append(s.Clips, Clip{Name: p.Content, Asset: "take", StartFrame: start, EndFrame: start + 6000})
					}
					s.Arrange.Placements = append(s.Arrange.Placements, p)
				}
				b.ReportAllocs()
				for b.Loop() {
					if ds := ValidateArrangement(s); len(ds) != 0 {
						b.Fatal(ds[0])
					}
				}
			})
		}
	}
}
