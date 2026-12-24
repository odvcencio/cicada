package main

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
)

func TestPerformedRollReusesNoteGeometry(t *testing.T) {
	pat := project.Pattern{
		ID: "piano_perf",
		Performance: &project.Performance{
			LengthTicks: 1920,
			Notes: []project.PerformedNote{{
				Tick: 240, EndTick: 360, Note: 60, Velocity: 96,
			}},
		},
	}
	ws := workspace{Project: &project.Project{TempoMilli: 120000}}
	html := gosx.RenderHTML(performedRoll(ws, "csrf", pat, -1, "keys", "", "/studio", func(int) string {
		return "/studio?note=0"
	}))

	// The note and all three controller-lane proxies retain the same exact
	// geometry; velocity keeps its original left position and slider value.
	if got := strings.Count(html, `left:12.50000000%;width:6.25000000%`); got != 4 {
		t.Fatalf("note geometry occurrences = %d, want note plus three expression lanes", got)
	}
	if !strings.Contains(html, `left:12.50000000%;--velocity:96`) {
		t.Fatal("velocity cell geometry or value changed")
	}
}
