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

// A project that already fails to load is not made worse by a legacy partial
// restore, so undo goes ahead.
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
	if err != nil || document["ok"] != true {
		t.Fatalf("undo of an already broken project should go ahead: %v %v", err, document)
	}
	if readFileString(t, score) != oldMain {
		t.Fatal("undo did not restore the old score")
	}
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
