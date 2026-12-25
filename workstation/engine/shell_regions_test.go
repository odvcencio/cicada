package main

import "testing"

// Rule R1: a region's revision fields change only when the server rendered it
// at the new revision. New HTML patches it; an unchanged digest advances it;
// everything else is stale and keeps its fields.
func TestRuleR1(t *testing.T) {
	for _, c := range []struct {
		name                             string
		id                               string
		held, rendered, unchanged, write bool
		want                             int
	}{
		{"new HTML after a write", "dock-clip", false, true, false, true, regionPatch},
		{"new HTML from a read", "center-session", false, true, false, false, regionPatch},
		{"digest unchanged after a write", "actions", false, false, true, true, regionAdvance},
		{"digest unchanged from a read", "center-mixer", false, false, true, false, regionAdvance},
		{"not rendered by a write", "center-session", false, false, false, true, regionStale},
		{"not rendered by a read", "dialog-history", false, false, false, false, regionStale},
		{"revision-only region after a write", "transport", false, false, false, true, regionAdvance},
		{"revision-only region after a read", "transport", false, false, false, false, regionStale},
		{"held Code lens with new HTML", "code", true, true, false, true, regionStale},
		{"held Code lens reported unchanged", "code", true, false, true, true, regionStale},
		{"held Code lens with new HTML from a read", "code", true, true, false, false, regionStale},
		{"held Code lens reported unchanged from a read", "code", true, false, true, false, regionStale},
	} {
		if got := ruleR1(c.id, c.held, c.rendered, c.unchanged, c.write); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
}

func TestShellPatchOrderNamesEveryRegionOnce(t *testing.T) {
	seen := map[string]bool{}
	for _, id := range shellPatchOrder {
		if seen[id] {
			t.Errorf("%s appears twice", id)
		}
		seen[id] = true
	}
	if len(seen) != 22 || shellPatchOrder[0] != "dock-clip" {
		t.Errorf("patch order %v", shellPatchOrder)
	}
}

func TestClipProjectionKeepsOtherRegionsStale(t *testing.T) {
	immediate := make(map[string]bool)
	for _, id := range clipPatchOrder {
		if immediate[id] {
			t.Fatalf("duplicate immediate region %q", id)
		}
		immediate[id] = true
	}
	if clipPatchOrder[0] != "dock-clip" || !immediate["actions"] {
		t.Fatalf("clip and history controls must be available immediately: %v", clipPatchOrder)
	}
	for _, id := range []string{"center-arrange", "code", "browser-instruments"} {
		if immediate[id] || ruleR1(id, false, false, false, true) != regionStale {
			t.Fatalf("%s must wait for its own projection", id)
		}
	}
}

func TestClipHistoryOnlyFollowsTheConfirmedNoteEdit(t *testing.T) {
	const pattern, undo, redo = "/__actions/pattern", "/__actions/undo", "/__actions/redo"
	empty := clipHistory{}
	if empty.matches(undo, "", "") || empty.matches(redo, "", "r1") || empty.matches(pattern, "delete", "r1") {
		t.Fatal("an unknown history entry or structural change requires the full projection")
	}
	note := empty.recorded(pattern, "pitch", "r1", "r2")
	if !note.matches(undo, "", "r2") || note.matches(undo, "", "r1") || note.matches(undo, "", "outside") {
		t.Fatal("undo must start from the confirmed revision")
	}
	back := note.recorded(undo, "", "r2", "r1")
	if !back.matches(redo, "", "r1") || back.matches(undo, "", "r1") || back.recorded(redo, "", "r1", "r2") != note {
		t.Fatal("redo should follow the note, but a second undo must update every visible region")
	}
	if note.recorded(undo, "", "r2", "outside") != empty || note.recorded(pattern, "create", "r2", "r3") != empty {
		t.Fatal("a different result or structural operation must invalidate the clip history")
	}
}
