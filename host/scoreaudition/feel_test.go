package scoreaudition

import (
	"os"
	"path/filepath"
	"testing"
)

// The hats of examples/feel/lane-swing.cicada swing at 74% on top of a 9-tick
// shift, while the rest of the kit swings at 57%. Their odd sixteenths must
// read as present in the rhythm profile, which looks where the lane puts them.
func TestRhythmFollowsLaneFeel(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "..", "examples", "feel", "lane-swing.cicada"))
	if err != nil {
		t.Fatal(err)
	}
	a := analyze(t, string(source))
	drums := track(t, a, "drums")
	for s := 1; s < 16; s += 2 {
		if drums.Rhythm[s] < 0.25 {
			t.Errorf("odd sixteenth %d reads %.3f, want the hat present: %v", s+1, drums.Rhythm[s], drums.Rhythm)
		}
	}
	var sawSnare, sawHats, sawLine bool
	for _, fact := range a.Report.Score.Feel {
		switch {
		case fact.Pattern == "beat" && fact.Lane == "sd" && fact.NudgeTicks != nil && *fact.NudgeTicks == 12:
			sawSnare = true
		case fact.Pattern == "beat" && fact.Lane == "ch" && fact.SwingPercent == 74:
			sawHats = true
		case fact.Pattern == "line" && fact.Lane == "" && fact.NudgeTicks != nil && *fact.NudgeTicks == -9:
			sawLine = true
		}
	}
	if !sawSnare || !sawHats || !sawLine {
		t.Errorf("feel facts %+v lack the snare nudge, the hat swing or the line nudge", a.Report.Score.Feel)
	}
}
