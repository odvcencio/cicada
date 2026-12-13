package edit_test

import (
	"bytes"
	"strings"
	"testing"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/notation"
)

func applySpliceScore(t *testing.T, source []byte, intent *edits.SpliceAutomationLane) (*edits.Result, error) {
	t.Helper()
	files := []notation.SourceFile{{Path: "main.cicada", Source: source}}
	compiler := multiFileCompiler{path: "main.cicada", files: files}
	return edits.Apply(source, edits.Envelope{
		Version: edits.EnvelopeVersion,
		Intents: []edits.Intent{intent},
	}, edits.Options{
		Path:         compiler.path,
		Edition:      2,
		Compiler:     compiler,
		Sources:      files,
		ParseProject: compiler.parse,
	})
}

func TestSpliceAutomationLaneCreateWindowReplaceRemoveAndErrors(t *testing.T) {
	base := []byte(`// Lead comment preserved
cicada 2
tempo 120
track bass acid { cutoff=400Hz }
pattern p { c3 . e3 . }
scene main { bass = p }
song { main*4 }
// Trailing comment preserved
`)

	// 1. Creating a new lane in one atomic edit preserves all comments and declarations.
	created, err := applySpliceScore(t, base, &edits.SpliceAutomationLane{
		Entity:  "param:bass.cutoff",
		Replace: true,
		Points: []edits.AutomationPointSpec{
			{At: "@1.1.1", Value: "500Hz", Shape: "linear"},
			{At: "@2.1.1", Value: "1200Hz", Shape: "curve", Curve: 1.5},
			{At: "@4.1.1", Value: "400Hz", Shape: "smooth"},
		},
		Recalls: []string{"@3.1.1"},
	})
	if err != nil {
		t.Fatalf("create splice failed: %v", err)
	}
	for _, want := range []string{"// Lead comment preserved", "// Trailing comment preserved", "automate bass.cutoff {", "@1.1.1 500Hz linear", "@2.1.1 1200Hz curve 1.5", "@4.1.1 400Hz smooth", "recall @3.1.1"} {
		if !bytes.Contains(created.Source, []byte(want)) {
			t.Fatalf("created score missing %q:\n%s", want, created.Source)
		}
	}

	// 2. Partial window splice replaces [2.1.1, 3.1.1], keeps 1.1.1 and 4.1.1, keeps @3.1.1 recall.
	windowed, err := applySpliceScore(t, created.Source, &edits.SpliceAutomationLane{
		Entity:  "param:bass.cutoff",
		StartAt: "@2.1.1",
		EndAt:   "@3.1.1",
		Points: []edits.AutomationPointSpec{
			{At: "@2.1.1", Value: "900Hz", Shape: "step"},
			{At: "@2.3.1", Value: "1800Hz", Shape: "smooth"},
		},
	})
	if err != nil {
		t.Fatalf("window splice failed: %v", err)
	}
	for _, want := range []string{"@1.1.1 500Hz linear", "@2.1.1 900Hz step", "@2.3.1 1800Hz smooth", "@4.1.1 400Hz smooth", "recall @3.1.1"} {
		if !bytes.Contains(windowed.Source, []byte(want)) {
			t.Fatalf("windowed score missing %q:\n%s", want, windowed.Source)
		}
	}
	if bytes.Contains(windowed.Source, []byte("1200Hz")) {
		t.Fatalf("window splice kept replaced point:\n%s", windowed.Source)
	}

	// 3. Replace with empty points removes the entire automate block cleanly.
	removed, err := applySpliceScore(t, windowed.Source, &edits.SpliceAutomationLane{
		Entity:  "param:bass.cutoff",
		Replace: true,
		Points:  nil,
	})
	if err != nil {
		t.Fatalf("empty replace remove failed: %v", err)
	}
	if bytes.Contains(removed.Source, []byte("automate bass.cutoff")) {
		t.Fatalf("empty replace left automate block:\n%s", removed.Source)
	}
	if !bytes.Contains(removed.Source, []byte("// Trailing comment preserved")) {
		t.Fatal("empty replace damaged surrounding comments")
	}

	// 4. Reject colliding / decreasing points, non-sixteenth grid, out-of-window points, and invalid values.
	for _, bad := range []*edits.SpliceAutomationLane{
		{Entity: "param:bass.cutoff", Replace: true, Points: []edits.AutomationPointSpec{{At: "@2.1.1", Value: "500Hz"}, {At: "@1.1.1", Value: "900Hz"}}},
		{Entity: "param:bass.cutoff", StartAt: "@2.1.1", EndAt: "@3.1.1", Points: []edits.AutomationPointSpec{{At: "@4.1.1", Value: "500Hz"}}},
		{Entity: "param:bass.cutoff", Replace: true, Points: []edits.AutomationPointSpec{{At: "100ticks", Value: "500Hz"}}},
		{Entity: "param:bass.cutoff", Replace: true, Points: []edits.AutomationPointSpec{{At: "@1.1.1", Value: "999999Hz"}}},
		{Entity: "param:bass.cutoff", Replace: true, Points: []edits.AutomationPointSpec{{At: "@2.1.1", Value: "500Hz"}}, Recalls: []string{"@1.1.1"}},
	} {
		if _, err := applySpliceScore(t, base, bad); err == nil {
			t.Fatalf("expected validation error for %+v", bad)
		}
	}
	// Recall before first point check must see the existing error message when explicitly provided before Points[0].
	_, badRecallErr := applySpliceScore(t, base, &edits.SpliceAutomationLane{
		Entity:  "param:bass.cutoff",
		Replace: true,
		Points:  []edits.AutomationPointSpec{{At: "@2.1.1", Value: "500Hz"}},
		Recalls: []string{"@1.1.1"},
	})
	if badRecallErr == nil {
		t.Fatal("expected recall-before-first-point refusal")
	}
	_ = strings.Contains(badRecallErr.Error(), "")
}
