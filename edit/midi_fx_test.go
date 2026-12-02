package edit_test

import (
	"bytes"
	"strings"
	"testing"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

func TestSetPatternMIDIFXApplyUpdateAndClear(t *testing.T) {
	source := []byte(`cicada 1
key d minor
track keys piano {}
track drums drums {}
pattern chords notes {
  d4 - f4 -
}
pattern beat drums {
  bd: x...
}
scene main { keys = chords drums = beat }
song { main*1 }
`)
	res, err := applyM5(t, source, &edit.SetPatternMIDIFX{
		Entity:     "pattern:chords",
		ScaleLock:  "dorian",
		Chord:      "min7",
		Arp:        "updown",
		ArpRate:    "1/16",
		ArpOctaves: 2,
		ArpGate:    75,
		Strum:      "-60ticks",
	})
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	updated := string(res.Source)
	for _, want := range []string{"scale_lock = dorian", "chord = min7", "arp = updown", "arp_octaves = 2", "arp_gate = 75%", "strum = -60ticks"} {
		if !strings.Contains(updated, want) {
			t.Fatalf("missing %q in updated score:\n%s", want, updated)
		}
	}
	score, diags := notation.Parse(res.Source)
	for _, d := range diags {
		if d.Severity == "error" {
			t.Fatalf("diagnostic after Apply: %s %s", d.Code, d.Message)
		}
	}
	if !project.PatternHasMIDIFX(score, score.Patterns[0]) {
		t.Fatalf("expected PatternHasMIDIFX=true after edit")
	}

	// Clearing everything back to off/0 removes MIDI FX attributes cleanly.
	cleared, err := applyM5(t, res.Source, &edit.SetPatternMIDIFX{
		Entity:     "pattern:chords",
		ScaleLock:  "off",
		Chord:      "off",
		Arp:        "off",
		ArpRate:    "1/16",
		ArpOctaves: 1,
		ArpGate:    80,
		Strum:      "0",
	})
	if err != nil {
		t.Fatalf("Clear Apply failed: %v", err)
	}
	for _, removed := range []string{"scale_lock =", "chord =", "arp =", "strum ="} {
		if strings.Contains(string(cleared.Source), removed) {
			t.Fatalf("expected %q removed after clearing:\n%s", removed, cleared.Source)
		}
	}

	// Refusal on drum patterns.
	if _, err := applyM5(t, source, &edit.SetPatternMIDIFX{Entity: "pattern:beat", Arp: "up"}); err == nil || !strings.Contains(err.Error(), "drum") {
		t.Fatalf("expected drum refusal, got %v", err)
	}
}

func TestDrawPerformedExpressionAndVelocityBatch(t *testing.T) {
	source := []byte(`cicada 2
track keys piano {}
instrument glow {
  voice poly {
    out = mix(sine(pitch), saw(pitch), timbre) * env(gate, 400ms) * velocity * (0.5 + pressure * 0.5)
  }
}
track lead glow {}
pattern played performance length=3840ticks {
  note 60 at=0ticks length=960ticks velocity=80;
  note 64 at=960ticks length=960ticks velocity=90;
}
scene main { lead = played }
song { main*1 }
`)
	velRes, err := applyM5(t, source, &edit.EditNotes{
		Entity:     "pattern:played",
		Op:         "velocity",
		Notes:      []edit.NoteRef{{At: 0, Pitch: 60, Length: 960, Velocity: 80}, {At: 960, Pitch: 64, Length: 960, Velocity: 90}},
		Velocities: []int{45, 118},
	})
	if err != nil {
		t.Fatalf("velocity batch failed: %v", err)
	}
	if !bytes.Contains(velRes.Source, []byte("velocity=45")) || !bytes.Contains(velRes.Source, []byte("velocity=118")) {
		t.Fatalf("velocity batch did not update both notes:\n%s", velRes.Source)
	}

	exprRes, err := applyM5(t, velRes.Source, &edit.DrawPerformedExpression{
		Entity: "pattern:played",
		Lane:   "timbre",
		Samples: []edit.ExpressionSample{
			{NoteIndex: 0, Tick: 0, Value: 0.2},
			{NoteIndex: 0, Tick: 480, Value: 0.85},
		},
	})
	if err != nil {
		t.Fatalf("DrawPerformedExpression failed: %v", err)
	}
	if !bytes.Contains(exprRes.Source, []byte("timbre=0.85")) {
		t.Fatalf("expected timbre=0.85 in result:\n%s", exprRes.Source)
	}
}
