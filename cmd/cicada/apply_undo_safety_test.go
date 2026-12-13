package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"m31labs.dev/cicada/edit/editlog"
)

// A project that already fails to load cannot supply a source_revision
// (its saved definitions cannot be captured), so a keyed undo write
// refuses with usage naming source_revision until a history-preview
// restore token exists (Astra section 4): no silent entry-only fallback.
// The preview itself still reports, and changes nothing.
func TestUndoPartialRestoreAllowedWhenProjectAlreadyBroken(t *testing.T) {
	_, score, parts := undoMultiProject(t)
	oldMain := strings.Replace(undoMultiMain, "bass = riff", "lowend = riff", 1)
	if err := editlog.RecordApply(score, []byte(oldMain), []byte(undoMultiMain), "rename", "cli", "", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	stripJournal(t, score)
	if err := os.Remove(parts); err != nil {
		t.Fatal(err)
	}
	document, err := applyUndoRedoJSON(t, score, "--undo")
	if err == nil || document["ok"] == true {
		t.Fatalf("undo of a project that cannot supply source_revision should refuse: %v %v", err, document)
	}
	if e, _ := document["error"].(map[string]any); e["code"] != "usage" {
		t.Fatalf("refusal code = %v, want usage naming source_revision: %v", e["code"], document)
	}
	if readFileString(t, score) != undoMultiMain {
		t.Fatal("refused undo changed the score")
	}
	// A made-up --source-revision must not slip past the missing capture:
	// the write refuses with source_unavailable (outcome refused) and changes nothing.
	preview := cic24c1UndoPreview(t, score)
	bogus, _ := cic24c1Run(t, score, "--undo", "--write", "--request-id", cic24c1ID(t), "--revision", preview.RevisionBefore, "--source-revision", "anything", "--generation", preview.Generation)
	if bogus.OK || bogus.Error == nil || bogus.Error.Code != "source_unavailable" || bogus.Outcome != "refused" {
		t.Fatalf("undo with bogus source_revision on broken project: ok=%v outcome=%q err=%+v, want source_unavailable/refused", bogus.OK, bogus.Outcome, bogus.Error)
	}
	if !strings.Contains(bogus.Error.Message, "this project cannot supply a source revision; repair the project, then preview again") {
		t.Fatalf("bogus-source refusal does not name the repair: %q", bogus.Error.Message)
	}
	if readFileString(t, score) != undoMultiMain {
		t.Fatal("bogus-source undo changed the score")
	}
	_ = oldMain
}

// A history entry that names a file outside the project, or a snapshot name
// that is not a revision hash, is refused before anything is written.
func TestUndoRefusesHistoryThatLeavesTheProject(t *testing.T) {
	for _, tc := range []struct{ name, path, before, want string }{
		{"path", "../../outside.cicada", "SNAP", "../../outside.cicada"},
		{"snapshot", "parts/new.cicada", "../../x", "../../x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, score, _ := undoMultiProject(t)
			snap, err := os.ReadFile(score)
			if err != nil {
				t.Fatal(err)
			}
			if err := editlog.RecordApply(score, snap, snap, "noop", "cli", "", time.Now().UTC()); err != nil {
				t.Fatal(err)
			}
			rev := ""
			entries, _ := os.ReadDir(filepath.Join(dir, ".cicada", "snapshots"))
			for _, e := range entries {
				rev = e.Name()
			}
			before := tc.before
			if before == "SNAP" {
				before = rev
			}
			hist := editlog.HistoryPath(score)
			data, _ := os.ReadFile(hist)
			var h map[string]any
			if err := json.Unmarshal(data, &h); err != nil {
				t.Fatal(err)
			}
			entry := h["entries"].([]any)[0].(map[string]any)
			entry["journal"] = 2
			entry["files"] = []any{map[string]any{"path": tc.path, "before": before, "after": ""}}
			data, _ = json.Marshal(h)
			if err := os.WriteFile(hist, data, 0o644); err != nil {
				t.Fatal(err)
			}
			outside := filepath.Join(filepath.Dir(dir), "outside.cicada")
			document, err := applyUndoRedoJSON(t, score, "--undo")
			if err == nil || document["ok"] == true || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want a refusal naming %s: %v %v", tc.want, err, document)
			}
			if _, statErr := os.Stat(outside); statErr == nil {
				t.Fatal("a file was created outside the project")
			}
		})
	}
}
