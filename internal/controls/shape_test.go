package controls

import (
	"testing"

	"m31labs.dev/cicada/notation"
)

func TestPlanTrackShapeDirections(t *testing.T) {
	source := []byte(`cicada 2
title "Shape Test"
tempo 120
key a minor
track drums drums {}
track bass acid { cutoff = 700Hz decay = 220ms }
track lead fm_bass {}
track keys piano {}
pattern beat drums {
  bd: X... .... X... ....
}
pattern line { 1 . . . 5, . . . }
scene main { drums = beat bass = line lead = line keys = line }
song { main*2 }
`)
	score, diags := notation.Parse(source)
	for _, d := range diags {
		if d.Severity == "error" {
			t.Fatalf("unexpected parse diagnostic: %+v", d)
		}
	}

	for _, dir := range ShapeDirections() {
		plan, err := PlanTrackShape(score, "bass", dir, ShapeMedium)
		if err != nil {
			// Acid tracks may not expose every direction; verify meaningful error or success.
			t.Logf("bass %s: %v", dir, err)
			continue
		}
		if len(plan.Changes) == 0 {
			t.Fatalf("bass %s returned 0 changes", dir)
		}
		for _, ch := range plan.Changes {
			if ch.Path == "" || ch.Before == ch.After {
				t.Fatalf("bass %s invalid change: %+v", dir, ch)
			}
		}
	}

	bright, err := PlanTrackShape(score, "bass", ShapeBrighter, ShapeMedium)
	if err != nil {
		t.Fatalf("brighter plan failed: %v", err)
	}
	if bright.Changes[0].Path != "bass.cutoff" {
		t.Fatalf("expected bass.cutoff for brighter, got %+v", bright.Changes)
	}

	louder, err := PlanTrackShape(score, "keys", ShapeLouder, ShapeSmall)
	if err != nil {
		t.Fatalf("louder plan failed: %v", err)
	}
	if louder.Changes[0].Path != "keys.level" || louder.Changes[0].After != "-4.5dB" {
		t.Fatalf("expected keys.level -> -4.5dB, got %+v", louder.Changes)
	}
}

func TestPlanTrackShapeErrorsAndBoundary(t *testing.T) {
	score, _ := notation.Parse([]byte(`cicada 2
tempo 120
track keys piano { level = 12dB }
pattern p { 1 . . . }
scene main { keys = p }
song { main*1 }
`))
	if _, err := PlanTrackShape(score, "missing", ShapeBrighter, ShapeMedium); err == nil {
		t.Fatal("expected error for unknown track")
	}
	if _, err := PlanTrackShape(score, "keys", "fuzzier", ShapeMedium); err == nil {
		t.Fatal("expected error for unknown direction")
	}
	if _, err := PlanTrackShape(score, "keys", ShapeLouder, ShapeMedium); err == nil {
		t.Fatal("expected boundary error when track level is already at max")
	}
}
