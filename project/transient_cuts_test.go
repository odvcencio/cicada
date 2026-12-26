package project

import (
	"m31labs.dev/cicada/internal/warp"
	"testing"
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
