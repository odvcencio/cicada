package editlog

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// cic24Project makes a score and one auxiliary file in a temp project.
func cic24Project(t *testing.T) (score, part string, m0, m1, a0, a1 []byte) {
	t.Helper()
	dir := t.TempDir()
	score = filepath.Join(dir, "main.cicada")
	part = filepath.Join(dir, "parts", "a.cicada")
	if err := os.MkdirAll(filepath.Dir(part), 0o755); err != nil {
		t.Fatal(err)
	}
	m0, m1 = []byte("m0\n"), []byte("m1\n")
	a0, a1 = []byte("a0\n"), []byte("a1\n")
	if err := os.WriteFile(score, m0, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(part, a0, 0o644); err != nil {
		t.Fatal(err)
	}
	return score, part, m0, m1, a0, a1
}

func cic24History(t *testing.T, score string) History {
	t.Helper()
	h, err := loadHistory(score)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func cic24LogCount(t *testing.T, score string) []Record {
	t.Helper()
	records, _, err := ReadLog(Path(score))
	if err != nil {
		t.Fatal(err)
	}
	return records
}

func cic24PendingExists(score string) bool {
	_, err := os.Stat(PendingPath(score))
	return err == nil
}

// Interruption after staging (pending written, nothing published):
// reconcile discards the pending record and the old state stands.
func TestCIC24ReconcileDiscardsUnpublishedTransaction(t *testing.T) {
	score, part, m0, m1, a0, a1 := cic24Project(t)
	_ = part
	record := Record{Revision: revisionHex(m1), Parent: revisionHex(m0), Author: "cli", At: time.Now().UTC(), Intents: nil}
	tx, err := BeginApplyTransaction(score, m0, m1, []ChangedFile{{Path: part, Before: a0, After: a1}}, "edit", "cli", "", time.Now().UTC(), record)
	if err != nil {
		t.Fatal(err)
	}
	if tx.ID == "" || tx.CursorBefore != 0 || tx.CursorAfter != 1 || tx.ScoreBefore != revisionHex(m0) || tx.ScoreAfter != revisionHex(m1) {
		t.Fatalf("transaction identity: %+v", tx)
	}
	if !cic24PendingExists(score) {
		t.Fatal("pending transaction was not persisted before publication")
	}
	outcome, err := ReconcilePending(score)
	if err != nil || outcome != "discarded" {
		t.Fatalf("reconcile = %q, %v", outcome, err)
	}
	if cic24PendingExists(score) {
		t.Fatal("discarded transaction left a pending record")
	}
	h := cic24History(t, score)
	if len(h.Entries) != 0 || h.Cursor != 0 {
		t.Fatalf("discarded transaction recorded history: %+v", h)
	}
	if n := len(cic24LogCount(t, score)); n != 0 {
		t.Fatalf("discarded transaction appended %d log records", n)
	}
	// A second reconcile is a no-op.
	if outcome, err := ReconcilePending(score); err != nil || outcome != "" {
		t.Fatalf("second reconcile = %q, %v", outcome, err)
	}
}

// Interruption after every file was published but before history/log
// finalize: reconcile completes exactly once.
func TestCIC24ReconcileCompletesPublishedTransactionOnce(t *testing.T) {
	score, part, m0, m1, a0, a1 := cic24Project(t)
	record := Record{Revision: revisionHex(m1), Parent: revisionHex(m0), Author: "cli", Label: "edit", At: time.Now().UTC()}
	tx, err := BeginApplyTransaction(score, m0, m1, []ChangedFile{{Path: part, Before: a0, After: a1}}, "edit", "cli", "", time.Now().UTC(), record)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate the exchange: both files reach their destination bytes,
	// then the process dies before finalizing.
	if err := os.WriteFile(score, m1, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(part, a1, 0o644); err != nil {
		t.Fatal(err)
	}
	outcome, err := ReconcilePending(score)
	if err != nil || outcome != "completed" {
		t.Fatalf("reconcile = %q, %v", outcome, err)
	}
	h := cic24History(t, score)
	if len(h.Entries) != 1 || h.Cursor != 1 || h.Entries[0].Op != tx.ID {
		t.Fatalf("completed history: %+v", h)
	}
	records := cic24LogCount(t, score)
	if len(records) != 1 || records[0].Op != tx.ID {
		t.Fatalf("completed log: %+v", records)
	}
	if cic24PendingExists(score) {
		t.Fatal("completed transaction left a pending record")
	}
	// Idempotent: reconciling and finalizing again adds nothing.
	if outcome, err := ReconcilePending(score); err != nil || outcome != "" {
		t.Fatalf("second reconcile = %q, %v", outcome, err)
	}
	if err := CompleteTransaction(score, tx); err != nil {
		t.Fatalf("second complete: %v", err)
	}
	h = cic24History(t, score)
	if len(h.Entries) != 1 || h.Cursor != 1 {
		t.Fatalf("double finalize duplicated history: %+v", h)
	}
	if n := len(cic24LogCount(t, score)); n != 1 {
		t.Fatalf("double finalize duplicated the log: %d records", n)
	}
	// The completed entry is reversible.
	if _, back, err := PeekUndo(score, m1); err != nil || !bytes.Equal(back, m0) {
		t.Fatalf("undo after reconcile: %v %q", err, back)
	}
}

// Interruption between the entry exchange and the auxiliary write leaves a
// mixed state: reconcile rolls forward from the verified snapshots.
func TestCIC24ReconcileRollsForwardMixedState(t *testing.T) {
	score, part, m0, m1, a0, a1 := cic24Project(t)
	record := Record{Revision: revisionHex(m1), Parent: revisionHex(m0), Author: "cli", At: time.Now().UTC()}
	if _, err := BeginApplyTransaction(score, m0, m1, []ChangedFile{{Path: part, Before: a0, After: a1}}, "edit", "cli", "", time.Now().UTC(), record); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(score, m1, 0o644); err != nil { // entry exchanged, aux not yet
		t.Fatal(err)
	}
	if outcome, err := ReconcilePending(score); err != nil || outcome != "completed" {
		t.Fatalf("reconcile = %q, %v", outcome, err)
	}
	if got, _ := os.ReadFile(part); !bytes.Equal(got, a1) {
		t.Fatalf("auxiliary file after roll-forward = %q, want %q", got, a1)
	}
	if _, back, aux, err := PeekUndoFiles(score, m1); err != nil || !bytes.Equal(back, m0) || len(aux) != 1 || !bytes.Equal(aux[0].Data, a0) {
		t.Fatalf("undo after roll-forward: %v back=%q aux=%+v", err, back, aux)
	}
}

// A file at neither the expected nor the destination revision is an
// external write: reconcile refuses, preserves it and keeps the pending
// record for a human.
func TestCIC24ReconcileRefusesExternalWrite(t *testing.T) {
	score, part, m0, m1, a0, a1 := cic24Project(t)
	record := Record{Revision: revisionHex(m1), Parent: revisionHex(m0), Author: "cli", At: time.Now().UTC()}
	if _, err := BeginApplyTransaction(score, m0, m1, []ChangedFile{{Path: part, Before: a0, After: a1}}, "edit", "cli", "", time.Now().UTC(), record); err != nil {
		t.Fatal(err)
	}
	hand := []byte("hand edit\n")
	if err := os.WriteFile(part, hand, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := ReconcilePending(score)
	var ambiguous *AmbiguousRecoveryError
	if !errors.As(err, &ambiguous) {
		t.Fatalf("reconcile error = %v, want AmbiguousRecoveryError", err)
	}
	if ambiguous.File != "parts/a.cicada" || !strings.Contains(err.Error(), "parts/a.cicada") {
		t.Fatalf("ambiguous error does not name the file: %+v", ambiguous)
	}
	if got, _ := os.ReadFile(part); !bytes.Equal(got, hand) {
		t.Fatal("reconcile overwrote an external write")
	}
	if !cic24PendingExists(score) {
		t.Fatal("ambiguous recovery discarded the pending record")
	}
	h := cic24History(t, score)
	if len(h.Entries) != 0 {
		t.Fatalf("ambiguous recovery recorded history: %+v", h)
	}
}

// A second transaction cannot begin while one is pending: publication is
// serialized per score.
func TestCIC24BeginRefusesWhilePending(t *testing.T) {
	score, part, m0, m1, a0, a1 := cic24Project(t)
	record := Record{Revision: revisionHex(m1), Parent: revisionHex(m0), At: time.Now().UTC()}
	if _, err := BeginApplyTransaction(score, m0, m1, []ChangedFile{{Path: part, Before: a0, After: a1}}, "one", "cli", "", time.Now().UTC(), record); err != nil {
		t.Fatal(err)
	}
	if _, err := BeginApplyTransaction(score, m0, m1, nil, "two", "cli", "", time.Now().UTC(), record); err == nil {
		t.Fatal("second transaction began over a pending one")
	}
}

// Cursor transactions (undo/redo) finalize idempotently: moving the cursor
// twice is not two undos.
func TestCIC24CursorTransactionFinalizesOnce(t *testing.T) {
	score, _, m0, m1, _, _ := cic24Project(t)
	now := time.Now().UTC()
	if err := RecordApply(score, m0, m1, "edit", "cli", "", now); err != nil {
		t.Fatal(err)
	}
	record := Record{Revision: revisionHex(m0), Parent: revisionHex(m1), Label: "undo: edit", At: now}
	tx, err := BeginCursorTransaction(score, "undo", record)
	if err != nil {
		t.Fatal(err)
	}
	if tx.CursorBefore != 1 || tx.CursorAfter != 0 || tx.ScoreBefore != revisionHex(m1) || tx.ScoreAfter != revisionHex(m0) {
		t.Fatalf("undo transaction: %+v", tx)
	}
	for i := 0; i < 2; i++ {
		if err := CompleteTransaction(score, tx); err != nil {
			t.Fatal(err)
		}
	}
	h := cic24History(t, score)
	if h.Cursor != 0 || len(h.Entries) != 1 {
		t.Fatalf("cursor after double finalize: %+v", h)
	}
	if records := cic24LogCount(t, score); len(records) != 1 || records[0].Op != tx.ID {
		t.Fatalf("undo log after double finalize: %+v", records)
	}
	if _, fwd, err := PeekRedo(score, m0); err != nil || !bytes.Equal(fwd, m1) {
		t.Fatalf("redo after finalize: %v %q", err, fwd)
	}
}

// CIC-24a2 Finding 1: reconcile reports its outcome, operation and what it
// changed, so a writing command can stop and say what recovery did.
func TestCIC24a2ReconcilePendingOutcomeReportsWhatItDid(t *testing.T) {
	// Discarded: nothing published, nothing changes.
	score, part, m0, m1, a0, a1 := cic24Project(t)
	_ = part
	record := Record{Revision: revisionHex(m1), Parent: revisionHex(m0), Author: "cli", At: time.Now().UTC()}
	tx, err := BeginApplyTransaction(score, m0, m1, []ChangedFile{{Path: part, Before: a0, After: a1}}, "edit", "cli", "", time.Now().UTC(), record)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ReconcilePendingOutcome(score)
	if err != nil {
		t.Fatal(err)
	}
	if got.Outcome != "discarded" || got.OperationID != tx.ID || got.FilesChanged || got.Published || got.HistoryRecorded || got.LogAppended {
		t.Fatalf("discarded outcome: %+v (tx %s)", got, tx.ID)
	}

	// Completed from a mixed state: the score is already published, the
	// auxiliary file rolls forward, history and the log finalize.
	score, part, m0, m1, a0, a1 = cic24Project(t)
	record = Record{Revision: revisionHex(m1), Parent: revisionHex(m0), Author: "cli", Label: "edit", At: time.Now().UTC()}
	tx, err = BeginApplyTransaction(score, m0, m1, []ChangedFile{{Path: part, Before: a0, After: a1}}, "edit", "cli", "", time.Now().UTC(), record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(score, m1, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err = ReconcilePendingOutcome(score)
	if err != nil {
		t.Fatal(err)
	}
	if got.Outcome != "completed" || got.OperationID != tx.ID || !got.FilesChanged || got.Published || !got.HistoryRecorded || !got.LogAppended {
		t.Fatalf("completed outcome: %+v (tx %s)", got, tx.ID)
	}
	if data, err := os.ReadFile(part); err != nil || string(data) != string(a1) {
		t.Fatalf("auxiliary file not rolled forward: %q, %v", data, err)
	}
}
