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

// Name collisions are common in unfinished source. Placements keep using
// the first declaration until the user resolves the duplicate diagnostics.
func TestPlacementMediaFirstDeclaration(t *testing.T) {
	s := &Score{Version: 2,
		Assets: []Asset{{Name: "mic", RateHz: 48000}, {Name: "mic", RateHz: 44100}},
		Clips:  []Clip{{Name: "cut", Asset: "mic", GainDB: 23, EndFrame: 480}, {Name: "cut", Asset: "mic", EndFrame: 1}},
		Tracks: []Track{{Name: "vox", Kind: "audio"}, {Name: "vox", Kind: "acid"}},
		Arrange: &Arrangement{Placements: []Placement{{
			Name: "chorus", Track: "vox", Content: "cut",
			Params: []Param{{Name: "at", Value: "0ticks"}, {Name: "length", Value: "1/4"},
				{Name: "gain", Value: "2dB", ValuePosition: Position{Line: 21}},
				{Name: "offset", Value: "1ms"}},
		}}},
	}
	resolveArrangementTicks(s)
	p := &s.Arrange.Placements[0]
	if p.GainDB != nil || p.OffsetFrames != 48 {
		t.Fatalf("first clip and sample rate did not win: %+v", p)
	}
	ds := ValidateArrangement(s)
	if len(ds) != 1 || ds[0].Code != "CICADA-CLIP-RANGE" || ds[0].Position.Line != 21 ||
		ds[0].Message != "clip gain 23dB plus placement gain 2dB is not in -60..24dB" {
		t.Fatalf("wrong gain error: %+v", ds)
	}
	// Editing the first declaration must immediately change the result.
	s.Clips[0].GainDB = 1
	s.Assets[0].RateHz = 96000
	resolveArrangementTicks(s)
	if p.GainDB == nil || *p.GainDB != 2 || p.OffsetFrames != 96 {
		t.Fatalf("stale media after edit: %+v", p)
	}
	if ds := ValidateArrangement(s); len(ds) != 0 {
		t.Fatalf("stale diagnostics: %+v", ds)
	}
}

func TestPlacementPatternKinds(t *testing.T) {
	s := &Score{Version: 2,
		Tracks:   []Track{{Name: "t", Kind: "handperc"}},
		Patterns: []Pattern{{Name: "hits", Kind: "drums"}, {Name: "hits", Kind: "acid"}},
		Arrange: &Arrangement{Placements: []Placement{{
			Name: "intro", Track: "t", Content: "hits",
			Params: []Param{{Name: "at", Value: "0ticks"}, {Name: "length", Value: "1bar"}},
		}}},
	}
	resolveArrangementTicks(s)
	check := func(wantDrums bool) {
		t.Helper()
		ds := ValidateArrangement(s)
		if wantDrums && len(ds) != 0 || !wantDrums && (len(ds) != 1 || ds[0].Message != "placement pattern kind differs from track") {
			t.Fatalf("want drums=%t, got %+v", wantDrums, ds)
		}
	}
	check(true)
	s.Samplers = []Sampler{{Name: "handperc"}}
	check(false)
	s.Samplers = nil
	s.Instruments = []Instrument{{Name: "handperc"}}
	check(false)
	s.Kits = []Kit{{Name: "handperc"}, {Name: "custom"}}
	check(true)
	s.Tracks[0].Kind = "custom"
	check(true)

	s.Clips = []Clip{{Name: "hits", Position: Position{Line: 51}}}
	var conflicts []int
	for _, d := range ValidateAudio(s) {
		if d.Code == "CICADA-DUPLICATE" && d.Expected == "distinct clip and pattern names" {
			conflicts = append(conflicts, d.Position.Line)
		}
	}
	if !reflect.DeepEqual(conflicts, []int{51, 51}) {
		t.Fatalf("missing duplicate diagnostics: %v", conflicts)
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
