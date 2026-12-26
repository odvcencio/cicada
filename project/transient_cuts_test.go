package project

import (
	"math"
	"slices"
	"testing"

	"m31labs.dev/cicada/internal/warp"
)

func TestTransientCutsFollowTempoAndOffset(t *testing.T) {
	p := &Project{TempoMilli: 120000, Arrange: &Arrangement{
		Placements: []Placement{{ID: "p", Content: "mic", AtTick: 2880, OffsetFrames: 100, LengthTicks: 1920}},
		Tempos:     []TempoChange{{Bar: 1, BPMMilli: 60000}},
	}}
	c := Clip{Name: "mic", EndFrame: 100000, FadeInFrames: 300}
	hits := []warp.Hit{{Current: 10}, {Current: 150}, {Source: 1999, Current: 2113}, {Source: 42424, Current: 44148}, {Current: 72100}}
	cuts, err := TransientCuts(p, c, "p", 48000, hits)
	if err != nil || len(cuts) != 2 || cuts[0] != (TransientCut{1999, 2960, 13}) || cuts[1] != (TransientCut{42424, 4240, 48}) {
		t.Fatal(cuts, err)
	}
}

func TestClipGridFollowsPlacement(t *testing.T) {
	p := &Project{TempoMilli: 120000, Meter: &Meter{Numerator: 7, Denominator: 8}, Arrange: &Arrangement{
		Placements: []Placement{{ID: "chorus", Content: "mic", AtTick: 2400, LengthTicks: 1920, OffsetFrames: 100}},
		Tempos:     []TempoChange{{Bar: 1, BPMMilli: 60000}},
	}}
	c := Clip{Name: "mic", EndFrame: 100000}
	g, err := ClipGrid(p, c, "chorus", 48000)
	if err != nil {
		t.Fatal(err)
	}
	m, _ := warp.Parse("", 100000)
	out, hits, err := g.Snap(m, []int64{15, 11600, 24011, 47000, 76000}, "1/8", 100)
	if err != nil || out.String() != "11600:12100,24011:24100,47000:48100,100000:100000" || hits[0].Status != "outside" || hits[4].Status != "outside" {
		t.Fatal(out, hits, err)
	}
	if lines := g.Lines(0, 100000, "1/8"); !slices.Equal(lines, []int64{100, 12100, 24100, 48100, 72100}) {
		t.Fatal(lines)
	}
	if lines := g.Lines(12101, 48100, "1/8"); !slices.Equal(lines, []int64{24100, 48100}) {
		t.Fatalf("zoomed across tempo step: %v", lines)
	}
	if lines := g.Lines(72101, 100000, "1/8"); len(lines) != 0 {
		t.Fatal("beyond placement", lines)
	}
	if end, err := g.Frames(2); err != nil || end != 72100 || g.Beats(end) != 2 {
		t.Fatal(end, err)
	}
	for _, rate := range []int{8000, 22050, 44100, 48000, 88200, 96000, 192000} {
		p.TempoMilli = 123450
		g, err := ClipGrid(p, c, "chorus", rate)
		if err != nil {
			t.Fatal(rate, err)
		}
		for _, n := range []int64{998, 2793, 64018, 89012} {
			beats := math.Round(g.Beats(n)*1e7) / 1e7
			if got, err := g.Frames(beats); err != nil || got != n {
				t.Errorf("%d Hz, %d -> %g beats -> %d", rate, n, beats, got)
			}
		}
	}
	if _, err := ClipGrid(p, c, "other", 48000); err == nil {
		t.Fatal("unrelated placement")
	}
}

func TestLinkedCutGrid(t *testing.T) {
	guide := Clip{Name: "near", EndFrame: 48000, WarpGuide: "near", Warp: "48000:72000", FadeInFrames: 410}
	room := Clip{Name: "room", EndFrame: 48000, WarpGuide: "near", Warp: guide.Warp, FadeOutFrames: 12000}
	p := &Project{TempoMilli: 120000, Clips: []Clip{room, guide}, Arrange: &Arrangement{Placements: []Placement{
		{ID: "ambient", Content: "room", AtTick: 500, LengthTicks: 2880},
		{ID: "take", Content: "near", AtTick: 500, LengthTicks: 2600},
		{ID: "repeat", Content: "near", AtTick: 4000, LengthTicks: 2600},
	}}}
	g, err := ClipGrid(p, room, "ambient", 48000)
	if err != nil {
		t.Fatal(err)
	}
	group, names, err := LinkedCutGrid(p, room, "ambient", g)
	if err != nil || !slices.Equal(names, []string{"take", "ambient"}) || group.FirstCut != 410 || group.LastCut != 60000 || group.EndTick != 3100 || g.EndTick != 3380 {
		t.Fatal(group, names, err)
	}
	hits := []warp.Hit{{Current: 400}, {Current: 433}, {Current: 60024}, {Current: 60025}, {Current: 66101}}
	cuts := CutsOnGrid(group, hits)
	if len(cuts) != 2 || cuts[0].Tick != 517 || cuts[0].LeadFrames != 8 || cuts[1].Tick != 2900 || cuts[1].LeadFrames != 24 {
		t.Fatal(cuts)
	}
	p.Arrange.Placements[1].OffsetFrames = 500
	if _, _, err := LinkedCutGrid(p, room, "ambient", g); err == nil {
		t.Fatal("unmatched offset")
	}
	p.Arrange.Placements[1].OffsetFrames = 0
	p.Arrange.Placements[2].AtTick = 500
	if _, _, err := LinkedCutGrid(p, room, "ambient", g); err == nil {
		t.Fatal("ambiguous group")
	}
}
