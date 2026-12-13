package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"m31labs.dev/cicada/edit/editlog"
)

const (
	undoMultiMain  = "tempo 120\nfx grit drive {}\npattern riff { a1 . c2 . }\nscene main { bass = riff }\nsong { main*2 }\n"
	undoMultiParts = "track bass acid { insert = grit }\ntrack keys piano {}\nmaster { level = 0dB }\n"
)

func undoMultiProject(t *testing.T) (dir, score, parts string) {
	t.Helper()
	dir = writeProject(t, map[string]string{
		"cicada.mod":          "project mf\ncicada 2\nentry \"main.cicada\"\nsource \"main.cicada\"\nsource \"parts/tracks.cicada\"\n",
		"main.cicada":         undoMultiMain,
		"parts/tracks.cicada": undoMultiParts,
	})
	return dir, filepath.Join(dir, "main.cicada"), filepath.Join(dir, "parts", "tracks.cicada")
}

func applyUndoRedoJSON(t *testing.T, score string, flag string) (map[string]any, error) {
	t.Helper()
	var stdout bytes.Buffer
	err := applyCommandWithHooks(cic24c1AutofillArgs(t, []string{score, flag, "--write", "--json"}), &stdout, nil)
	var document map[string]any
	if jsonErr := json.Unmarshal(stdout.Bytes(), &document); jsonErr != nil {
		t.Fatalf("%s: %v\n%s", flag, jsonErr, stdout.String())
	}
	return document, err
}

func readFileString(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func requireValid(t *testing.T, score string) {
	t.Helper()
	if checked, err := runCheckJSON(t, score); err != nil || !checked.Valid {
		t.Fatalf("project is not valid: %v %+v", err, checked)
	}
}

// TestUndoRedoRestoreEveryFileOfAMultiFileEdit is audit defect D1: a rename
// across two files undoes and redoes as one step.
func TestUndoRedoRestoreEveryFileOfAMultiFileEdit(t *testing.T) {
	_, score, parts := undoMultiProject(t)
	result := applyIntents(t, score, `{"kind":"rename","entity":"track:bass","name":"sub"}`)
	if !result.OK || !result.Written {
		t.Fatalf("rename: %+v", result.Error)
	}
	renamedMain, renamedParts := readFileString(t, score), readFileString(t, parts)
	if renamedMain == undoMultiMain || renamedParts == undoMultiParts {
		t.Fatalf("rename changed too little:\n%s\n%s", renamedMain, renamedParts)
	}
	requireValid(t, score)

	undone, err := applyUndoRedoJSON(t, score, "--undo")
	if err != nil || undone["ok"] != true || undone["written"] != true {
		t.Fatalf("undo: %v %v", err, undone)
	}
	if got := readFileString(t, score); got != undoMultiMain {
		t.Fatalf("main after undo:\n%s", got)
	}
	if got := readFileString(t, parts); got != undoMultiParts {
		t.Fatalf("parts after undo:\n%s", got)
	}
	requireValid(t, score)
	files, _ := undone["files"].([]any)
	if len(files) != 1 || !strings.HasSuffix(files[0].(string), "parts/tracks.cicada") {
		t.Fatalf("undo files: %v", undone["files"])
	}
	if label, _ := undone["label"].(string); label == "" || !strings.Contains(label, "bass") {
		t.Fatalf("undo label: %v", undone["label"])
	}
	if !strings.Contains(undone["diff"].(string), "parts/tracks.cicada") {
		t.Fatalf("undo diff does not show the auxiliary file:\n%v", undone["diff"])
	}

	redone, err := applyUndoRedoJSON(t, score, "--redo")
	if err != nil || redone["ok"] != true || redone["written"] != true {
		t.Fatalf("redo: %v %v", err, redone)
	}
	if readFileString(t, score) != renamedMain || readFileString(t, parts) != renamedParts {
		t.Fatal("redo did not restore both renamed files")
	}
	requireValid(t, score)
}

// TestUndoRefusesWhenAnAuxiliaryFileChangedByHand writes nothing and names
// the file.
func TestUndoRefusesWhenAnAuxiliaryFileChangedByHand(t *testing.T) {
	_, score, parts := undoMultiProject(t)
	if result := applyIntents(t, score, `{"kind":"rename","entity":"track:bass","name":"sub"}`); !result.OK {
		t.Fatalf("rename: %+v", result.Error)
	}
	edited := readFileString(t, parts) + "// hand edit\n"
	if err := os.WriteFile(parts, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	mainBefore := readFileString(t, score)
	document, err := applyUndoRedoJSON(t, score, "--undo")
	if err == nil {
		t.Fatalf("undo should refuse: %v", document)
	}
	failure, _ := document["error"].(map[string]any)
	if failure["code"] != "revision_mismatch" || !strings.Contains(failure["message"].(string), "parts/tracks.cicada") {
		t.Fatalf("refusal: %v", failure)
	}
	if readFileString(t, score) != mainBefore || readFileString(t, parts) != edited {
		t.Fatal("a refused undo changed a file")
	}
}

// TestUndoRestoresAnInvalidEarlierStateExactly: an entry that records every
// file restores the earlier state byte for byte, even when that state did not
// compile (undoing a fix brings the error back).
func TestUndoRestoresAnInvalidEarlierStateExactly(t *testing.T) {
	_, score, parts := undoMultiProject(t)
	bad := "tempo 120\nscene main { ghost = nothing }\nsong { main }\n"
	badParts := "track bad {\n"
	now := time.Now().UTC()
	if err := editlog.RecordApplyFiles(score, []byte(bad), []byte(undoMultiMain),
		[]editlog.ChangedFile{{Path: parts, Before: []byte(badParts), After: []byte(undoMultiParts)}}, "fix", "cli", "", now); err != nil {
		t.Fatal(err)
	}
	if document, err := applyUndoRedoJSON(t, score, "--undo"); err != nil || document["ok"] != true {
		t.Fatalf("undo of a complete entry: %v %v", err, document)
	}
	if readFileString(t, score) != bad || readFileString(t, parts) != badParts {
		t.Fatal("undo did not restore the earlier state exactly")
	}
	if document, err := applyUndoRedoJSON(t, score, "--redo"); err != nil || document["ok"] != true {
		t.Fatalf("redo: %v %v", err, document)
	}
	if readFileString(t, score) != undoMultiMain || readFileString(t, parts) != undoMultiParts {
		t.Fatal("redo did not restore the later state")
	}
	requireValid(t, score)
}

// stripJournal rewrites the score's history as an older version wrote it:
// no "journal" key on any entry.
func stripJournal(t *testing.T, score string) {
	t.Helper()
	path := editlog.HistoryPath(score)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var history map[string]any
	if err := json.Unmarshal(data, &history); err != nil {
		t.Fatal(err)
	}
	entries, _ := history["entries"].([]any)
	for _, entry := range entries {
		if fields, ok := entry.(map[string]any); ok {
			delete(fields, "journal")
			delete(fields, "files")
		}
	}
	data, err = json.Marshal(history)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestUndoRefusesAPartialLegacyRestoreThatBreaksAValidProject: an entry
// written before undo recorded every file restores the entry score alone. When
// that would turn a valid project invalid, nothing is written.
func TestUndoRefusesAPartialLegacyRestoreThatBreaksAValidProject(t *testing.T) {
	_, score, parts := undoMultiProject(t)
	// The old main named a track that the edit renamed in parts/tracks.cicada.
	oldMain := strings.Replace(undoMultiMain, "bass = riff", "lowend = riff", 1)
	if err := editlog.RecordApply(score, []byte(oldMain), []byte(undoMultiMain), "rename", "cli", "", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	stripJournal(t, score)
	history, err := os.ReadFile(editlog.HistoryPath(score))
	if err != nil || bytes.Contains(history, []byte(`"journal"`)) {
		t.Fatalf("legacy history still has a journal key: %v\n%s", err, history)
	}
	document, err := applyUndoRedoJSON(t, score, "--undo")
	if err == nil {
		t.Fatalf("undo should refuse: %v", document)
	}
	failure, _ := document["error"].(map[string]any)
	if failure["code"] != "invalid_result" || !strings.Contains(failure["message"].(string), "before undo recorded every file") {
		t.Fatalf("refusal: %v", failure)
	}
	if readFileString(t, score) != undoMultiMain || readFileString(t, parts) != undoMultiParts {
		t.Fatal("a refused undo changed a file")
	}
}

// TestUndoOfAnOldSingleFileHistoryEntry: an entry written before history
// held files has no "files" key and still undoes and redoes.
func TestUndoOfAnOldSingleFileHistoryEntry(t *testing.T) {
	_, score, parts := undoMultiProject(t)
	v1 := strings.Replace(undoMultiMain, "tempo 120", "tempo 128", 1)
	if err := os.WriteFile(score, []byte(v1), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := editlog.RecordApply(score, []byte(undoMultiMain), []byte(v1), "set tempo", "cli", "", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	history, err := os.ReadFile(editlog.HistoryPath(score))
	if err != nil || bytes.Contains(history, []byte(`"files"`)) {
		t.Fatalf("old-format history should have no files key: %v\n%s", err, history)
	}
	if document, err := applyUndoRedoJSON(t, score, "--undo"); err != nil || document["ok"] != true {
		t.Fatalf("undo: %v %v", err, document)
	}
	if readFileString(t, score) != undoMultiMain || readFileString(t, parts) != undoMultiParts {
		t.Fatal("undo of an old entry restored the wrong files")
	}
	if document, err := applyUndoRedoJSON(t, score, "--redo"); err != nil || document["ok"] != true {
		t.Fatalf("redo: %v %v", err, document)
	}
	if readFileString(t, score) != v1 {
		t.Fatal("redo of an old entry restored the wrong file")
	}
}

// TestUndoRemovesAFileTheEditCreated covers an entry whose auxiliary file did
// not exist before the write.
func TestUndoRemovesAFileTheEditCreated(t *testing.T) {
	dir, score, _ := undoMultiProject(t)
	extra := filepath.Join(dir, "parts", "extra.cicada")
	if err := os.WriteFile(extra, []byte("// extra\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := editlog.RecordApplyFiles(score, []byte(undoMultiMain), []byte(undoMultiMain),
		[]editlog.ChangedFile{{Path: extra, Before: nil, After: []byte("// extra\n")}}, "add extra", "cli", "", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if document, err := applyUndoRedoJSON(t, score, "--undo"); err != nil || document["ok"] != true {
		t.Fatalf("undo: %v %v", err, document)
	}
	if _, err := os.Stat(extra); !os.IsNotExist(err) {
		t.Fatalf("undo left the created file: %v", err)
	}
	if document, err := applyUndoRedoJSON(t, score, "--redo"); err != nil || document["ok"] != true {
		t.Fatalf("redo: %v %v", err, document)
	}
	if readFileString(t, extra) != "// extra\n" {
		t.Fatal("redo did not recreate the file")
	}
}

// TestUndoRefusesACorruptSnapshot: a snapshot whose contents no longer hash
// to its filename refuses undo before anything is written, naming the
// affected file and both digests, with the cursor unchanged. Corrupting the
// entry snapshot and then an auxiliary snapshot are both refused.
func TestUndoRefusesACorruptSnapshot(t *testing.T) {
	dir, score, parts := undoMultiProject(t)
	if result := applyIntents(t, score, `{"kind":"rename","entity":"track:bass","name":"sub"}`); !result.OK {
		t.Fatalf("rename: %+v", result.Error)
	}
	renamedMain, renamedParts := readFileString(t, score), readFileString(t, parts)
	revOf := func(content string) string {
		sum := sha256.Sum256([]byte(content))
		return hex.EncodeToString(sum[:])
	}
	garbage := "not the recorded score\n"
	actual := revOf(garbage)
	cursor := func() int {
		t.Helper()
		data, err := os.ReadFile(editlog.HistoryPath(score))
		if err != nil {
			t.Fatal(err)
		}
		var history struct {
			Cursor int `json:"cursor"`
		}
		if err := json.Unmarshal(data, &history); err != nil {
			t.Fatal(err)
		}
		return history.Cursor
	}
	if got := cursor(); got != 1 {
		t.Fatalf("cursor after rename = %d, want 1", got)
	}
	refuseUndo := func(wantFile, wantExpected string) {
		t.Helper()
		document, err := applyUndoRedoJSON(t, score, "--undo")
		if err == nil || document["ok"] == true {
			t.Fatalf("undo of a corrupt snapshot should refuse: %v %v", err, document)
		}
		failure, _ := document["error"].(map[string]any)
		message, _ := failure["message"].(string)
		for _, want := range []string{wantFile, wantExpected, actual} {
			if !strings.Contains(message, want) {
				t.Fatalf("refusal %q does not name %q", message, want)
			}
		}
		if readFileString(t, score) != renamedMain || readFileString(t, parts) != renamedParts {
			t.Fatal("a refused undo changed a project file")
		}
		if got := cursor(); got != 1 {
			t.Fatalf("cursor after refused undo = %d, want 1", got)
		}
	}

	entryRev := revOf(undoMultiMain)
	entrySnap := filepath.Join(dir, ".cicada", "snapshots", entryRev)
	if err := os.WriteFile(entrySnap, []byte(garbage), 0o644); err != nil {
		t.Fatal(err)
	}
	refuseUndo("main.cicada", entryRev)

	if err := os.WriteFile(entrySnap, []byte(undoMultiMain), 0o644); err != nil {
		t.Fatal(err)
	}
	auxRev := revOf(undoMultiParts)
	if err := os.WriteFile(filepath.Join(dir, ".cicada", "snapshots", auxRev), []byte(garbage), 0o644); err != nil {
		t.Fatal(err)
	}
	refuseUndo("parts/tracks.cicada", auxRev)
}
