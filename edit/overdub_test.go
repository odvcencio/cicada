package edit_test

import (
	"bytes"
	"testing"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

func TestRecordOverdubKeepsBackingAndLoopOrigin(t *testing.T) {
	const backing = "pattern bed notes { c4 . e4 . } // keep the backing"
	source := []byte("cicada 2\ntrack keys piano { level = -12dB }\n" + backing + "\narrange { place verse keys bed { at = 0ticks length = 15360ticks } }\n")
	input := &edit.RecordOverdub{Track: "keys", Name: "keys-take-1", StartTick: 3840, LengthTicks: 7680,
		Notes: []edit.TakeNote{{Tick: 7680 + 17, EndTick: 7680 + 470, Note: 64, Velocity: 87}}}
	result, err := applyM5(t, source, input)
	if err != nil {
		t.Fatal(err)
	}
	for _, keep := range []string{backing, "track keys piano { level = -12dB }", "track keys-take-1 piano { level = -12dB }"} {
		if !bytes.Contains(result.Source, []byte(keep)) {
			t.Fatalf("source lost %q\n%s", keep, result.Source)
		}
	}
	score, _ := notation.Parse(result.Source)
	p, ds := project.FromScore(score)
	if p == nil {
		t.Fatal(ds)
	}
	note := p.Patterns[1].Performance.Notes[0]
	layer := p.Arrange.Placements[1]
	if layer.Track != "keys-take-1" || layer.AtTick != 3840 || layer.LengthTicks != 7680 ||
		note.Tick != 3857 || note.EndTick != 4310 || note.Note != 64 || note.Velocity != 87 {
		t.Fatalf("wrong layer or performed timing: %+v %+v", layer, note)
	}
	input.Notes[0].EndTick = 11521
	if _, err := applyM5(t, source, input); err == nil {
		t.Fatal("a take that crosses the loop boundary was accepted")
	}
}
