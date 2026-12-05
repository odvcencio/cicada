package editlog

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHistoryUndoRedoByteExactAndMismatch(t *testing.T) {
	dir := t.TempDir()
	score := filepath.Join(dir, "main.cicada")

	v0 := []byte("cicada 2\n// original comment\ntempo 120\n")
	v1 := []byte("cicada 2\n// original comment\ntempo 128\n")
	v2 := []byte("cicada 2\n// original comment\ntempo 134\n")

	if _, _, err := PeekUndo(score, v0); !errors.Is(err, ErrNothingToUndo) {
		t.Fatalf("empty undo got %v, want ErrNothingToUndo", err)
	}
	now := time.Now().UTC()
	if err := RecordApply(score, v0, v1, "set tempo 128", "cli", "", now); err != nil {
		t.Fatal(err)
	}
	if err := RecordApply(score, v1, v2, "set tempo 134", "cli", "", now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}

	// External modification must trigger HistoryMismatchError.
	var mismatch *HistoryMismatchError
	if _, _, err := PeekUndo(score, []byte("cicada 2\ntempo 999\n")); !errors.As(err, &mismatch) {
		t.Fatalf("expected HistoryMismatchError, got %v", err)
	}

	entry, backToV1, err := PeekUndo(score, v2)
	if err != nil || entry.Label != "set tempo 134" || !bytes.Equal(backToV1, v1) {
		t.Fatalf("PeekUndo v2->v1: entry=%+v err=%v", entry, err)
	}
	if err := CommitUndo(score); err != nil {
		t.Fatal(err)
	}

	_, backToV0, err := PeekUndo(score, v1)
	if err != nil || !bytes.Equal(backToV0, v0) {
		t.Fatalf("PeekUndo v1->v0: err=%v", err)
	}
	if err := CommitUndo(score); err != nil {
		t.Fatal(err)
	}
	if _, _, err := PeekUndo(score, v0); !errors.Is(err, ErrNothingToUndo) {
		t.Fatalf("expected ErrNothingToUndo at cursor 0, got %v", err)
	}

	_, redoToV1, err := PeekRedo(score, v0)
	if err != nil || !bytes.Equal(redoToV1, v1) {
		t.Fatalf("PeekRedo v0->v1: err=%v", err)
	}
	if err := CommitRedo(score); err != nil {
		t.Fatal(err)
	}

	// Recording a new edit from v1 clears the v2 redo branch.
	v1b := []byte("cicada 2\n// original comment\ntempo 140\n")
	if err := RecordApply(score, v1, v1b, "set tempo 140", "cli", "", now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := PeekRedo(score, v1b); !errors.Is(err, ErrNothingToRedo) {
		t.Fatalf("expected ErrNothingToRedo after branching edit, got %v", err)
	}
}

func TestHistoryFilesVerifyEveryFileBeforeRestoring(t *testing.T) {
	dir := t.TempDir()
	score := filepath.Join(dir, "main.cicada")
	part := filepath.Join(dir, "parts", "a.cicada")
	if err := os.MkdirAll(filepath.Dir(part), 0o755); err != nil {
		t.Fatal(err)
	}
	m0, m1 := []byte("m0\n"), []byte("m1\n")
	a0, a1 := []byte("a0\n"), []byte("a1\n")
	if err := os.WriteFile(part, a1, 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := RecordApplyFiles(score, m0, m1, []ChangedFile{{Path: part, Before: a0, After: a1}}, "both", "cli", "", now); err != nil {
		t.Fatal(err)
	}
	h, err := loadHistory(score)
	if err != nil || len(h.Entries[0].Files) != 1 || h.Entries[0].Files[0].Path != "parts/a.cicada" {
		t.Fatalf("history files: %+v %v", h, err)
	}
	// A hand edit of the auxiliary file is a mismatch that names the file.
	if err := os.WriteFile(part, []byte("hand\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var mismatch *HistoryMismatchError
	if _, _, _, err := PeekUndoFiles(score, m1); !errors.As(err, &mismatch) || mismatch.File != "parts/a.cicada" {
		t.Fatalf("want mismatch on parts/a.cicada, got %v", err)
	}
	if err := os.WriteFile(part, a1, 0o644); err != nil {
		t.Fatal(err)
	}
	_, target, files, err := PeekUndoFiles(score, m1)
	if err != nil || !bytes.Equal(target, m0) || len(files) != 1 || !bytes.Equal(files[0].Data, a0) {
		t.Fatalf("PeekUndoFiles: %q %+v %v", target, files, err)
	}
	if err := os.WriteFile(part, a0, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CommitUndo(score); err != nil {
		t.Fatal(err)
	}
	_, target, files, err = PeekRedoFiles(score, m0)
	if err != nil || !bytes.Equal(target, m1) || len(files) != 1 || !bytes.Equal(files[0].Data, a1) {
		t.Fatalf("PeekRedoFiles: %q %+v %v", target, files, err)
	}
}
