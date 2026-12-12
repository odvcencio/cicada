package editlog

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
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

func plantHistory(t *testing.T, score string, entry HistoryEntry) {
	t.Helper()
	data, err := json.Marshal(History{Cursor: 1, Entries: []HistoryEntry{entry}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(HistoryPath(score)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(HistoryPath(score), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestHistoryRefusesPathOutsideProject(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "song")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	score := filepath.Join(dir, "main.cicada")
	m1 := []byte("m1\n")
	if err := os.WriteFile(score, m1, 0o644); err != nil {
		t.Fatal(err)
	}
	snap, err := writeSnapshot(score, []byte("payload\n"))
	if err != nil {
		t.Fatal(err)
	}
	rev := revisionHex(m1)
	plantHistory(t, score, HistoryEntry{Before: rev, After: rev, Journal: JournalComplete,
		Files: []HistoryFile{{Path: "../outside", Before: snap, After: ""}}})
	_, _, files, err := PeekUndoFiles(score, m1)
	if err == nil || !strings.Contains(err.Error(), "../outside") {
		t.Fatalf("want refusal naming ../outside, got files=%+v err=%v", files, err)
	}
	if _, statErr := os.Stat(filepath.Join(base, "outside")); statErr == nil {
		t.Fatal("outside file exists")
	}
}

func TestHistoryRefusesSymlinkedFolderOutsideProject(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "song")
	out := filepath.Join(base, "elsewhere")
	for _, d := range []string{dir, out} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(out, filepath.Join(dir, "link")); err != nil {
		t.Skip("symlinks unavailable")
	}
	score := filepath.Join(dir, "main.cicada")
	m1 := []byte("m1\n")
	if err := os.WriteFile(score, m1, 0o644); err != nil {
		t.Fatal(err)
	}
	snap, _ := writeSnapshot(score, []byte("payload\n"))
	rev := revisionHex(m1)
	plantHistory(t, score, HistoryEntry{Before: rev, After: rev, Journal: JournalComplete,
		Files: []HistoryFile{{Path: "link/x", Before: snap, After: ""}}})
	if _, _, _, err := PeekUndoFiles(score, m1); err == nil || !strings.Contains(err.Error(), "link/x") {
		t.Fatalf("want refusal naming link/x, got %v", err)
	}
}

func TestHistoryRefusesBadSnapshotName(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "song")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	score := filepath.Join(dir, "main.cicada")
	m1 := []byte("m1\n")
	if err := os.WriteFile(score, m1, 0o644); err != nil {
		t.Fatal(err)
	}
	rev := revisionHex(m1)
	if err := os.WriteFile(filepath.Join(base, "x"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	plantHistory(t, score, HistoryEntry{Before: rev, After: rev, Journal: JournalComplete,
		Files: []HistoryFile{{Path: "a.cicada", Before: "../../x", After: ""}}})
	if _, _, _, err := PeekUndoFiles(score, m1); err == nil || !strings.Contains(err.Error(), "../../x") {
		t.Fatalf("want refusal naming ../../x, got %v", err)
	}
	plantHistory(t, score, HistoryEntry{Before: "../../x", After: rev, Journal: JournalComplete})
	if _, _, _, err := PeekUndoFiles(score, m1); err == nil || !strings.Contains(err.Error(), "../../x") {
		t.Fatalf("want refusal for entry before, got %v", err)
	}
}

// corruptSnapshotForTest replaces a snapshot's contents while keeping its
// digest-named filename.
func corruptSnapshotForTest(t *testing.T, score, rev string, data []byte) {
	t.Helper()
	path := filepath.Join(snapshotDir(score), rev)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// A snapshot whose contents no longer hash to its name must refuse the
// restore, naming the affected file and both digests, with the cursor and
// project files unchanged. A later record that would reuse it repairs it.
func TestHistoryRefusesCorruptSnapshots(t *testing.T) {
	setup := func(t *testing.T) (score, part string, m0, m1, a0, a1 []byte) {
		t.Helper()
		dir := t.TempDir()
		score = filepath.Join(dir, "main.cicada")
		part = filepath.Join(dir, "parts", "a.cicada")
		if err := os.MkdirAll(filepath.Dir(part), 0o755); err != nil {
			t.Fatal(err)
		}
		m0, m1 = []byte("m0\n"), []byte("m1\n")
		a0, a1 = []byte("a0\n"), []byte("a1\n")
		if err := os.WriteFile(score, m1, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(part, a1, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := RecordApplyFiles(score, m0, m1, []ChangedFile{{Path: part, Before: a0, After: a1}}, "both", "cli", "", time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		return score, part, m0, m1, a0, a1
	}
	corrupt := []byte("corrupt\n")
	wantActual := revisionHex(corrupt)
	checkRefusal := func(t *testing.T, score, part string, wantFile, wantExpected string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("corrupt snapshot was accepted")
		}
		for _, want := range []string{wantFile, wantExpected, wantActual} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("refusal %q does not name %q", err, want)
			}
		}
		var corruptErr *SnapshotMismatchError
		if !errors.As(err, &corruptErr) {
			t.Fatalf("want SnapshotMismatchError, got %T %v", err, err)
		}
		if corruptErr.File != wantFile || corruptErr.Expected != wantExpected || corruptErr.Actual != wantActual {
			t.Fatalf("typed refusal = %+v, want file %q expected %q actual %q", corruptErr, wantFile, wantExpected, wantActual)
		}
		h, loadErr := loadHistory(score)
		if loadErr != nil || h.Cursor != 1 || len(h.Entries) != 1 {
			t.Fatalf("cursor moved after refusal: %+v %v", h, loadErr)
		}
	}
	for _, tc := range []struct {
		name      string
		revOf     func(m0, m1, a0, a1 []byte) string
		wantFile  string
		wantBytes func(m0, m1, a0, a1 []byte) string
	}{
		{"undo entry target", func(m0, m1, a0, a1 []byte) string { return revisionHex(m0) }, "main.cicada", func(m0, m1, a0, a1 []byte) string { return revisionHex(m0) }},
		{"undo entry other side", func(m0, m1, a0, a1 []byte) string { return revisionHex(m1) }, "main.cicada", func(m0, m1, a0, a1 []byte) string { return revisionHex(m1) }},
		{"undo auxiliary target", func(m0, m1, a0, a1 []byte) string { return revisionHex(a0) }, "parts/a.cicada", func(m0, m1, a0, a1 []byte) string { return revisionHex(a0) }},
		{"undo auxiliary other side", func(m0, m1, a0, a1 []byte) string { return revisionHex(a1) }, "parts/a.cicada", func(m0, m1, a0, a1 []byte) string { return revisionHex(a1) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			score, part, m0, m1, a0, a1 := setup(t)
			expected := tc.wantBytes(m0, m1, a0, a1)
			corruptSnapshotForTest(t, score, tc.revOf(m0, m1, a0, a1), corrupt)
			_, _, _, err := PeekUndoFiles(score, m1)
			checkRefusal(t, score, part, tc.wantFile, expected, err)
			if got, readErr := os.ReadFile(score); readErr != nil || !bytes.Equal(got, m1) {
				t.Fatalf("score changed after refusal: %q %v", got, readErr)
			}
			if got, readErr := os.ReadFile(part); readErr != nil || !bytes.Equal(got, a1) {
				t.Fatalf("auxiliary changed after refusal: %q %v", got, readErr)
			}
		})
	}
	t.Run("redo auxiliary target", func(t *testing.T) {
		score, part, m0, _, a0, a1 := setup(t)
		if err := os.WriteFile(score, m0, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(part, a0, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := CommitUndo(score); err != nil {
			t.Fatal(err)
		}
		corruptSnapshotForTest(t, score, revisionHex(a1), corrupt)
		_, _, _, err := PeekRedoFiles(score, m0)
		if err == nil || !strings.Contains(err.Error(), "parts/a.cicada") {
			t.Fatalf("want refusal naming parts/a.cicada, got %v", err)
		}
		if h, loadErr := loadHistory(score); loadErr != nil || h.Cursor != 0 {
			t.Fatalf("redo cursor moved after refusal: %+v %v", h, loadErr)
		}
	})
	t.Run("record reuse repairs the snapshot", func(t *testing.T) {
		score, _, m0, _, _, _ := setup(t)
		corruptSnapshotForTest(t, score, revisionHex(m0), corrupt)
		if err := RecordApply(score, m0, []byte("m2\n"), "again", "cli", "", time.Now().UTC()); err != nil {
			t.Fatalf("record over a corrupt snapshot: %v", err)
		}
		data, err := readSnapshot(score, revisionHex(m0))
		if err != nil || !bytes.Equal(data, m0) {
			t.Fatalf("snapshot after repair: %q, %v; want %q", data, err, m0)
		}
	})
}
