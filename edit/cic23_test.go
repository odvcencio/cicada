package edit_test

import (
	"math"
	"strings"
	"testing"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// CIC-23: a point's shape controls the incoming segment — the segment that
// ends at that point — not the segment that starts there. Setting step on
// the middle of three points must hold the first point's value up to the
// middle point and leave the middle-to-last segment ramping as it was.
func TestAutomationShapeControlsIncomingSegmentCIC23(t *testing.T) {
	const source = `cicada 2
tempo 120
track bass acid {}
pattern riff { c3 . c4 . }
automate bass.cutoff {
  @1.1.1 1kHz
  @2.1.1 2kHz
  @3.1.1 4kHz
}
scene main { bass = riff }
song { main*4 }
`
	laneAt := func(src string, tick int64) float64 {
		t.Helper()
		score, ds := notation.ParseEdition([]byte(src), 2)
		for _, d := range ds {
			if d.Severity == "error" {
				t.Fatalf("parse: %s", d.Message)
			}
		}
		p, ds := project.FromScore(score)
		for _, d := range ds {
			if d.Severity == "error" {
				t.Fatalf("compile: %s", d.Message)
			}
		}
		if len(p.Automation) != 1 {
			t.Fatalf("want one lane, got %d", len(p.Automation))
		}
		v, ok := project.AutomationValue(p, p.Automation[0], tick)
		if !ok {
			t.Fatalf("no automation value at tick %d", tick)
		}
		return v
	}

	// 960 PPQ in 4/4: bars start at ticks 0, 3840, 7680. cutoff is a
	// logarithmic parameter, so a linear midpoint is the geometric mean.
	const (
		incomingMid = 1920 // halfway @1.1.1 -> @2.1.1: sqrt(1000*2000)
		outgoingMid = 5760 // halfway @2.1.1 -> @3.1.1: sqrt(2000*4000)
	)
	wantIncomingLinear := math.Sqrt(1000 * 2000)
	wantOutgoing := math.Sqrt(2000 * 4000)
	if got := laneAt(source, incomingMid); math.Abs(got-wantIncomingLinear) > 0.01 {
		t.Fatalf("before: incoming midpoint = %v, want %v", got, wantIncomingLinear)
	}
	if got := laneAt(source, outgoingMid); math.Abs(got-wantOutgoing) > 0.01 {
		t.Fatalf("before: outgoing midpoint = %v, want %v", got, wantOutgoing)
	}

	result, err := applyMeterIntent(t, source, `{"kind":"setautomationpoint","entity":"param:bass.cutoff","at":"@2.1.1","value":"2kHz","shape":"step"}`)
	if err != nil {
		t.Fatalf("apply step to middle point: %v", err)
	}
	changed := string(result.Source)
	if !strings.Contains(changed, "@2.1.1 2000Hz step") {
		t.Fatalf("result should carry step on the middle point:\n%s", changed)
	}

	// Only the incoming segment changes: step holds the first point's
	// value until the middle point, while the outgoing segment still
	// ramps (in log space) from 2kHz to 4kHz.
	if got := laneAt(changed, incomingMid); math.Abs(got-1000) > 0.01 {
		t.Errorf("after: incoming midpoint = %v, want 1000 (step holds the previous point)", got)
	}
	if got := laneAt(changed, outgoingMid); math.Abs(got-wantOutgoing) > 0.01 {
		t.Errorf("after: outgoing midpoint = %v, want %v (unchanged)", got, wantOutgoing)
	}
}

// The generated intent catalog must describe shape as the incoming segment
// and show the three-point example, so an agent is not misled into changing
// the following ramp.
func TestAutomationShapeCatalogDescribesIncomingSegmentCIC23(t *testing.T) {
	info, ok := edits.DescribeIntent("setautomationpoint")
	if !ok {
		t.Fatal("setautomationpoint missing from catalog")
	}
	var shape *edits.IntentField
	for i := range info.Fields {
		if info.Fields[i].Name == "shape" {
			shape = &info.Fields[i]
		}
	}
	if shape == nil {
		t.Fatal("setautomationpoint has no shape field in catalog")
	}
	if !strings.Contains(shape.Meaning, "incoming") {
		t.Errorf("shape field = %q, want it to describe the incoming segment", shape.Meaning)
	}
	if strings.Contains(shape.Meaning, "from this point to the next") {
		t.Errorf("shape field = %q, still describes the outgoing segment", shape.Meaning)
	}
	if !strings.Contains(info.Notes, "incoming") {
		t.Errorf("notes = %q, want an explanation that shape controls the incoming segment", info.Notes)
	}
	for _, want := range []string{"@1.1.1", "@2.1.1", "@3.1.1"} {
		if !strings.Contains(info.Notes, want) {
			t.Errorf("notes = %q, want a three-point example mentioning %s", info.Notes, want)
		}
	}
}
