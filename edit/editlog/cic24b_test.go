package editlog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func cic24bID(n int) string {
	return fmt.Sprintf("%032x", n)
}

func cic24bHash(n int) string {
	return fmt.Sprintf("%064x", n)
}

func cic24bRequest(id int, generation string) TransactionRequest {
	return TransactionRequest{
		RequestID:        cic24bID(id),
		RequestHash:      cic24bHash(id + 100),
		Receipt:          json.RawMessage(fmt.Sprintf(`{"ok":true,"request_id":%q}`, cic24bID(id))),
		GenerationBefore: generation,
		GenerationAfter:  "",
	}
}

func cic24bGeneration(t *testing.T, score string) string {
	t.Helper()
	g, err := ReadGeneration(score)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func cic24bFailAt(t *testing.T, stage string) {
	t.Helper()
	PublicationFailpoint = func(s string) error {
		if s == stage {
			return errors.New("injected " + s + " failure")
		}
		return nil
	}
	t.Cleanup(func() { PublicationFailpoint = nil })
}

func cic24bClearFailpoint() { PublicationFailpoint = nil }

// Reconcile twice must be a no-op the second time.
func cic24bRecoverTwice(t *testing.T, score string) {
	t.Helper()
	cic24bClearFailpoint()
	outcome, err := ReconcilePending(score)
	if err != nil {
		t.Fatalf("recovery reconcile: %v", err)
	}
	if outcome != "completed" && outcome != "discarded" {
		t.Fatalf("recovery outcome = %q", outcome)
	}
	outcome2, err := ReconcilePending(score)
	if err != nil || outcome2 != "" {
		t.Fatalf("second recovery = %q, %v", outcome2, err)
	}
	if cic24PendingExists(score) {
		t.Fatal("pending record survived recovery")
	}
}

func TestCIC24bGenerationDefaultsToZeroAndAdvancesOnce(t *testing.T) {
	score, _, _, _, _, _ := cic24Project(t)
	if g := cic24bGeneration(t, score); g != "0" {
		t.Fatalf("project with no publication.json generation = %q, want 0", g)
	}
	if err := AdvanceGeneration(score, "0", "1"); err != nil {
		t.Fatal(err)
	}
	if err := AdvanceGeneration(score, "0", "1"); err != nil {
		t.Fatalf("idempotent advance: %v", err)
	}
	if g := cic24bGeneration(t, score); g != "1" {
		t.Fatalf("generation = %q, want 1", g)
	}
	if err := AdvanceGeneration(score, "0", "2"); err == nil {
		t.Fatal("advance from neither-before-nor-after succeeded")
	}
	if next, err := IncrementGeneration("9"); err != nil || next != "10" {
		t.Fatalf("IncrementGeneration(9) = %q, %v", next, err)
	}
	if _, err := IncrementGeneration("-1"); err == nil {
		t.Fatal("IncrementGeneration(-1) succeeded")
	}
	// The generation lives at the project root, shared by sibling scores.
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "cicada.mod"), []byte("project p\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"a", "b"} {
		if err := os.MkdirAll(filepath.Join(root, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	sa := filepath.Join(root, "a", "x.cicada")
	got, err := ReadGeneration(sa)
	if err != nil || got != "0" {
		t.Fatalf("sibling generation = %q, %v", got, err)
	}
	if err := AdvanceGeneration(sa, "0", "1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".cicada", "publication.json")); err != nil {
		t.Fatalf("publication.json not at project root: %v", err)
	}
	if g, err := ReadGeneration(filepath.Join(root, "b", "y.cicada")); err != nil || g != "1" {
		t.Fatalf("sibling read generation = %q, %v", g, err)
	}
}

func TestCIC24bRequestLookupReplayConflictAbsent(t *testing.T) {
	score, _, _, _, _, _ := cic24Project(t)
	lookup, err := LookupRequest(score, cic24bID(1), cic24bHash(101))
	if err != nil || lookup.Kind != RequestAbsent {
		t.Fatalf("absent lookup = %+v, %v", lookup, err)
	}
	rec := RequestReceipt{RequestID: cic24bID(1), RequestHash: cic24bHash(101), Outcome: RequestOutcomeCommitted, Receipt: json.RawMessage(`{"ok":true}`)}
	if err := WriteRequestReceipt(score, rec); err != nil {
		t.Fatal(err)
	}
	if err := WriteRequestReceipt(score, rec); err != nil {
		t.Fatalf("idempotent receipt rewrite: %v", err)
	}
	lookup, err = LookupRequest(score, cic24bID(1), cic24bHash(101))
	if err != nil || lookup.Kind != RequestReplay || string(lookup.Receipt.Receipt) != `{"ok":true}` {
		t.Fatalf("replay lookup = %+v, %v", lookup, err)
	}
	lookup, err = LookupRequest(score, cic24bID(1), cic24bHash(999))
	if err != nil || lookup.Kind != RequestConflict {
		t.Fatalf("conflict lookup = %+v, %v", lookup, err)
	}
	conflicting := rec
	conflicting.RequestHash = cic24bHash(999)
	if err := WriteRequestReceipt(score, conflicting); !errors.As(err, new(*RequestConflictError)) {
		t.Fatalf("conflicting receipt write err = %v, want RequestConflictError", err)
	}
}

func TestCIC24bCorruptReceiptIsRefusedNeverAbsent(t *testing.T) {
	score, _, _, _, _, _ := cic24Project(t)
	path := RequestPath(score, cic24bID(2))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"request_id":"`+cic24bID(2)+`","request_hash":"tor`), 0o600); err != nil {
		t.Fatal(err)
	}
	lookup, err := LookupRequest(score, cic24bID(2), cic24bHash(102))
	var corrupt *CorruptRequestError
	if !errors.As(err, &corrupt) {
		t.Fatalf("corrupt receipt lookup = %+v, err %v, want CorruptRequestError", lookup, err)
	}
	if lookup.Kind == RequestAbsent {
		t.Fatal("corrupt receipt treated as absent")
	}
}

func TestCIC24bApplyWithRequestCompletesOnce(t *testing.T) {
	score, part, m0, m1, a0, a1 := cic24Project(t)
	record := Record{Revision: revisionHex(m1), Parent: revisionHex(m0), Author: "cli", Label: "edit", At: time.Now().UTC()}
	tx, err := BeginApplyTransactionWithRequest(score, m0, m1, []ChangedFile{{Path: part, Before: a0, After: a1}}, "edit", "cli", "", time.Now().UTC(), record, cic24bRequest(3, "0"))
	if err != nil {
		t.Fatal(err)
	}
	if tx.RequestID != cic24bID(3) || tx.GenerationBefore != "0" || tx.GenerationAfter != "1" {
		t.Fatalf("tx request fields: %+v", tx)
	}
	pub, found, err := LoadPublication(score)
	if err != nil || !found || pub.Pending == nil || pub.Pending.RequestID != cic24bID(3) || pub.Pending.OperationID != tx.ID {
		t.Fatalf("publication pending: %+v found=%v err=%v", pub, found, err)
	}
	if err := os.WriteFile(score, m1, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(part, a1, 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := CompleteTransaction(score, tx); err != nil {
			t.Fatalf("complete %d: %v", i, err)
		}
	}
	if g := cic24bGeneration(t, score); g != "1" {
		t.Fatalf("generation = %q, want 1", g)
	}
	records := cic24LogCount(t, score)
	if len(records) != 1 || records[0].RequestID != cic24bID(3) || records[0].RequestHash != cic24bHash(103) || records[0].Generation != "0" || records[0].GenerationAfter != "1" {
		t.Fatalf("audit record: %+v", records)
	}
	lookup, err := LookupRequest(score, cic24bID(3), cic24bHash(103))
	if err != nil || lookup.Kind != RequestReplay || lookup.Receipt.Outcome != RequestOutcomeCommitted {
		t.Fatalf("receipt lookup: %+v %v", lookup, err)
	}
	pub, found, err = LoadPublication(score)
	if err != nil || !found || pub.Pending != nil || pub.Generation != "1" {
		t.Fatalf("publication after complete: %+v found=%v err=%v", pub, found, err)
	}
}

var cic24bStages = []string{"before-history", "before-log", "before-receipt", "before-generation"}

// Every finalization failpoint of an apply (and of an auxiliary-only
// apply, judged by the auxiliary file): interruption keeps the pending
// record, then recovery run twice finishes exactly once.
func TestCIC24bApplyFailpointsRecoverTwice(t *testing.T) {
	for _, stage := range cic24bStages {
		t.Run("apply/"+stage, func(t *testing.T) {
			score, part, m0, m1, a0, a1 := cic24Project(t)
			record := Record{Revision: revisionHex(m1), Parent: revisionHex(m0), At: time.Now().UTC()}
			tx, err := BeginApplyTransactionWithRequest(score, m0, m1, []ChangedFile{{Path: part, Before: a0, After: a1}}, "edit", "cli", "", time.Now().UTC(), record, cic24bRequest(4, "0"))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(score, m1, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(part, a1, 0o644); err != nil {
				t.Fatal(err)
			}
			cic24bFailAt(t, stage)
			if err := CompleteTransaction(score, tx); err == nil {
				t.Fatal("complete succeeded at injected failpoint")
			}
			if !cic24PendingExists(score) {
				t.Fatal("interrupted publication discarded its pending record")
			}
			cic24bRecoverTwice(t, score)
			if g := cic24bGeneration(t, score); g != "1" {
				t.Fatalf("generation after recovery = %q, want 1", g)
			}
			if n := len(cic24LogCount(t, score)); n != 1 {
				t.Fatalf("audit records after recovery = %d, want 1", n)
			}
			if h := cic24History(t, score); len(h.Entries) != 1 || h.Cursor != 1 {
				t.Fatalf("history after recovery: %+v", h)
			}
			lookup, err := LookupRequest(score, cic24bID(4), cic24bHash(104))
			if err != nil || lookup.Kind != RequestReplay {
				t.Fatalf("receipt after recovery: %+v %v", lookup, err)
			}
			if got, _ := os.ReadFile(part); !bytes.Equal(got, a1) {
				t.Fatalf("aux = %q, want %q", got, a1)
			}
		})
		t.Run("auxonly/"+stage, func(t *testing.T) {
			score, part, m0, _, a0, a1 := cic24Project(t)
			record := Record{Revision: revisionHex(m0), Parent: revisionHex(m0), At: time.Now().UTC()}
			tx, err := BeginApplyTransactionWithRequest(score, m0, m0, []ChangedFile{{Path: part, Before: a0, After: a1}}, "edit", "cli", "", time.Now().UTC(), record, cic24bRequest(5, "0"))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(part, a1, 0o644); err != nil {
				t.Fatal(err)
			}
			cic24bFailAt(t, stage)
			if err := CompleteTransaction(score, tx); err == nil {
				t.Fatal("complete succeeded at injected failpoint")
			}
			cic24bRecoverTwice(t, score)
			if g := cic24bGeneration(t, score); g != "1" {
				t.Fatalf("generation after recovery = %q, want 1", g)
			}
			if got, _ := os.ReadFile(part); !bytes.Equal(got, a1) {
				t.Fatalf("aux after recovery = %q, want %q", got, a1)
			}
			if scoreData, _ := os.ReadFile(score); !bytes.Equal(scoreData, m0) {
				t.Fatalf("entry score changed by aux-only recovery: %q", scoreData)
			}
			if n := len(cic24LogCount(t, score)); n != 1 {
				t.Fatalf("audit records = %d, want 1", n)
			}
		})
	}
	// An unpublished aux-only transaction (entry before == after) is
	// discarded, judged by the auxiliary file still being at before.
	score, part, m0, _, a0, _ := cic24Project(t)
	record := Record{Revision: revisionHex(m0), Parent: revisionHex(m0), At: time.Now().UTC()}
	if _, err := BeginApplyTransactionWithRequest(score, m0, m0, []ChangedFile{{Path: part, Before: a0, After: []byte("a1\n")}}, "edit", "cli", "", time.Now().UTC(), record, cic24bRequest(6, "0")); err != nil {
		t.Fatal(err)
	}
	outcome, err := ReconcilePending(score)
	if err != nil || outcome != "discarded" {
		t.Fatalf("unpublished aux-only reconcile = %q, %v", outcome, err)
	}
	if g := cic24bGeneration(t, score); g != "0" {
		t.Fatalf("generation after discard = %q, want 0", g)
	}
}

// Receipt persisted, generation not yet advanced: recovery advances to
// the recorded after-generation exactly once.
func TestCIC24bReceiptWrittenGenerationNotAdvanced(t *testing.T) {
	score, _, m0, m1, _, _ := cic24Project(t)
	record := Record{Revision: revisionHex(m1), Parent: revisionHex(m0), At: time.Now().UTC()}
	tx, err := BeginApplyTransactionWithRequest(score, m0, m1, nil, "edit", "cli", "", time.Now().UTC(), record, cic24bRequest(7, "0"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(score, m1, 0o644); err != nil {
		t.Fatal(err)
	}
	cic24bFailAt(t, "before-generation")
	if err := CompleteTransaction(score, tx); err == nil {
		t.Fatal("complete succeeded at generation failpoint")
	}
	lookup, err := LookupRequest(score, cic24bID(7), cic24bHash(107))
	if err != nil || lookup.Kind != RequestReplay {
		t.Fatalf("receipt before recovery: %+v %v", lookup, err)
	}
	if g := cic24bGeneration(t, score); g != "0" {
		t.Fatalf("generation before recovery = %q, want 0", g)
	}
	cic24bRecoverTwice(t, score)
	if g := cic24bGeneration(t, score); g != "1" {
		t.Fatalf("generation after recovery = %q, want exactly 1", g)
	}
}

// A file at neither revision: recovery_conflict shape (ambiguous),
// pending kept, receipt not written, external bytes preserved.
func TestCIC24bNeitherRevisionKeepsPendingAndReceiptAbsent(t *testing.T) {
	score, part, m0, m1, a0, a1 := cic24Project(t)
	record := Record{Revision: revisionHex(m1), Parent: revisionHex(m0), At: time.Now().UTC()}
	if _, err := BeginApplyTransactionWithRequest(score, m0, m1, []ChangedFile{{Path: part, Before: a0, After: a1}}, "edit", "cli", "", time.Now().UTC(), record, cic24bRequest(8, "0")); err != nil {
		t.Fatal(err)
	}
	hand := []byte("hand edit\n")
	if err := os.WriteFile(part, hand, 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		_, err := ReconcilePending(score)
		var amb *AmbiguousRecoveryError
		if !errors.As(err, &amb) {
			t.Fatalf("reconcile %d err = %v, want AmbiguousRecoveryError", i, err)
		}
	}
	if !cic24PendingExists(score) {
		t.Fatal("pending discarded on recovery conflict")
	}
	if got, _ := os.ReadFile(part); !bytes.Equal(got, hand) {
		t.Fatal("external write overwritten")
	}
	lookup, err := LookupRequest(score, cic24bID(8), cic24bHash(108))
	if err != nil || lookup.Kind != RequestAbsent {
		t.Fatalf("receipt after conflict: %+v %v", lookup, err)
	}
	if g := cic24bGeneration(t, score); g != "0" {
		t.Fatalf("generation = %q, want 0", g)
	}
}

// Undo and redo failpoints recover twice; undo never deletes the undone
// apply's receipt, and a new apply truncating the redo branch keeps all
// receipts.
func TestCIC24bUndoRedoFailpointsAndReceiptRetention(t *testing.T) {
	for _, stage := range cic24bStages {
		t.Run("undo/"+stage, func(t *testing.T) {
			score, _, m0, m1, _, _ := cic24bCommittedApply(t)
			now := time.Now().UTC()
			record := Record{Revision: revisionHex(m0), Parent: revisionHex(m1), Label: "undo", At: now}
			tx, err := BeginCursorTransactionWithRequest(score, TxUndo, record, cic24bRequest(11, "1"))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(score, m0, 0o644); err != nil {
				t.Fatal(err)
			}
			cic24bFailAt(t, stage)
			if err := CompleteTransaction(score, tx); err == nil {
				t.Fatal("undo complete succeeded at failpoint")
			}
			if !cic24PendingExists(score) {
				t.Fatal("interrupted undo lost pending record")
			}
			cic24bRecoverTwice(t, score)
			if h := cic24History(t, score); h.Cursor != 0 {
				t.Fatalf("cursor after undo recovery = %d, want 0", h.Cursor)
			}
			if g := cic24bGeneration(t, score); g != "2" {
				t.Fatalf("generation = %q, want 2", g)
			}
			if n := len(cic24LogCount(t, score)); n != 2 {
				t.Fatalf("audit records = %d, want 2", n)
			}
			// The undone apply's receipt survives its undo.
			lookup, err := LookupRequest(score, cic24bID(10), cic24bHash(110))
			if err != nil || lookup.Kind != RequestReplay {
				t.Fatalf("apply receipt after undo: %+v %v", lookup, err)
			}
		})
	}
	// Redo, then a fresh apply that truncates the redo branch.
	score, _, m0, m1, _, _ := cic24bCommittedApply(t)
	now := time.Now().UTC()
	undoRec := Record{Revision: revisionHex(m0), Parent: revisionHex(m1), Label: "undo", At: now}
	utx, err := BeginCursorTransactionWithRequest(score, TxUndo, undoRec, cic24bRequest(12, "1"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(score, m0, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CompleteTransaction(score, utx); err != nil {
		t.Fatal(err)
	}
	redoRec := Record{Revision: revisionHex(m1), Parent: revisionHex(m0), Label: "redo", At: now}
	rtx, err := BeginCursorTransactionWithRequest(score, TxRedo, redoRec, cic24bRequest(13, "2"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(score, m1, 0o644); err != nil {
		t.Fatal(err)
	}
	cic24bFailAt(t, "before-receipt")
	if err := CompleteTransaction(score, rtx); err == nil {
		t.Fatal("redo complete succeeded at receipt failpoint")
	}
	cic24bRecoverTwice(t, score)
	if h := cic24History(t, score); h.Cursor != 1 {
		t.Fatalf("cursor after redo recovery = %d, want 1", h.Cursor)
	}
	if g := cic24bGeneration(t, score); g != "3" {
		t.Fatalf("generation = %q, want 3", g)
	}
	// Undo again and branch: the redo entry truncates, receipts remain.
	undo2 := Record{Revision: revisionHex(m0), Parent: revisionHex(m1), Label: "undo", At: now}
	utx2, err := BeginCursorTransactionWithRequest(score, TxUndo, undo2, cic24bRequest(14, "3"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(score, m0, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CompleteTransaction(score, utx2); err != nil {
		t.Fatal(err)
	}
	m2 := []byte("m2\n")
	rec := Record{Revision: revisionHex(m2), Parent: revisionHex(m0), At: now}
	atx, err := BeginApplyTransactionWithRequest(score, m0, m2, nil, "branch", "cli", "", now, rec, cic24bRequest(15, "4"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(score, m2, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CompleteTransaction(score, atx); err != nil {
		t.Fatal(err)
	}
	if h := cic24History(t, score); len(h.Entries) != 1 || h.Cursor != 1 || h.Entries[0].After != revisionHex(m2) {
		t.Fatalf("history after branch truncation: %+v", h)
	}
	for id, genHash := range map[int]int{10: 110, 12: 112, 13: 113, 14: 114, 15: 115} {
		lookup, err := LookupRequest(score, cic24bID(id), cic24bHash(genHash))
		if err != nil || lookup.Kind != RequestReplay {
			t.Fatalf("receipt %d after truncation: %+v %v", id, lookup, err)
		}
	}
}

// Redo at every finalization failpoint recovers twice, exactly once.
func TestCIC24bRedoFailpointsRecoverTwice(t *testing.T) {
	for _, stage := range cic24bStages {
		t.Run(stage, func(t *testing.T) {
			score, _, m0, m1, _, _ := cic24bCommittedApply(t)
			now := time.Now().UTC()
			utx, err := BeginCursorTransactionWithRequest(score, TxUndo, Record{Revision: revisionHex(m0), Parent: revisionHex(m1), Label: "undo", At: now}, cic24bRequest(30, "1"))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(score, m0, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := CompleteTransaction(score, utx); err != nil {
				t.Fatal(err)
			}
			rtx, err := BeginCursorTransactionWithRequest(score, TxRedo, Record{Revision: revisionHex(m1), Parent: revisionHex(m0), Label: "redo", At: now}, cic24bRequest(31, "2"))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(score, m1, 0o644); err != nil {
				t.Fatal(err)
			}
			cic24bFailAt(t, stage)
			if err := CompleteTransaction(score, rtx); err == nil {
				t.Fatal("redo complete succeeded at failpoint")
			}
			cic24bRecoverTwice(t, score)
			if h := cic24History(t, score); h.Cursor != 1 {
				t.Fatalf("cursor after redo recovery = %d, want 1", h.Cursor)
			}
			if g := cic24bGeneration(t, score); g != "3" {
				t.Fatalf("generation = %q, want 3", g)
			}
			if n := len(cic24LogCount(t, score)); n != 3 {
				t.Fatalf("audit records = %d, want 3", n)
			}
		})
	}
}

// A pending publication begun from one entry score reconciles from a
// sibling entry score through publication.json at the project root.
func TestCIC24bProjectPendingReconcilesFromSiblingScore(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "cicada.mod"), []byte("project p\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"a", "b"} {
		if err := os.MkdirAll(filepath.Join(root, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	scoreA := filepath.Join(root, "a", "x.cicada")
	scoreB := filepath.Join(root, "b", "y.cicada")
	m0, m1 := []byte("m0\n"), []byte("m1\n")
	if err := os.WriteFile(scoreA, m0, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(scoreB, m0, 0o644); err != nil {
		t.Fatal(err)
	}
	record := Record{Revision: revisionHex(m1), Parent: revisionHex(m0), At: time.Now().UTC()}
	tx, err := BeginApplyTransactionWithRequest(scoreA, m0, m1, nil, "edit", "cli", "", time.Now().UTC(), record, cic24bRequest(40, "0"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(scoreA, m1, 0o644); err != nil {
		t.Fatal(err)
	}
	rec, err := ReconcileProjectPending(scoreB)
	if err != nil {
		t.Fatalf("sibling reconcile: %v", err)
	}
	if rec.Outcome != "completed" || rec.OperationID != tx.ID || rec.RequestID != cic24bID(40) || !rec.ReceiptRecorded || !rec.GenerationAdvanced {
		t.Fatalf("sibling recovery: %+v (tx %s)", rec, tx.ID)
	}
	if g := cic24bGeneration(t, scoreB); g != "1" {
		t.Fatalf("generation via sibling = %q, want 1", g)
	}
	if lookup, err := LookupRequest(scoreB, cic24bID(40), cic24bHash(140)); err != nil || lookup.Kind != RequestReplay {
		t.Fatalf("receipt via sibling: %+v %v", lookup, err)
	}
	if cic24PendingExists(scoreA) {
		t.Fatal("sibling reconcile left the origin score pending")
	}
	// Discarding an unpublished request transaction clears the
	// publication pointer and writes no receipt.
	record = Record{Revision: revisionHex(m0), Parent: revisionHex(m1), At: time.Now().UTC()}
	tx2, err := BeginApplyTransactionWithRequest(scoreA, m1, m0, nil, "edit", "cli", "", time.Now().UTC(), record, cic24bRequest(41, "1"))
	if err != nil {
		t.Fatal(err)
	}
	if err := DiscardPendingTransaction(scoreA, tx2); err != nil {
		t.Fatal(err)
	}
	pub, found, err := LoadPublication(scoreA)
	if err != nil || !found || pub.Pending != nil || pub.Generation != "1" {
		t.Fatalf("publication after discard: %+v found=%v err=%v", pub, found, err)
	}
	if lookup, err := LookupRequest(scoreA, cic24bID(41), cic24bHash(141)); err != nil || lookup.Kind != RequestAbsent {
		t.Fatalf("discarded request receipt: %+v %v", lookup, err)
	}
}

func cic24bCommittedApply(t *testing.T) (score string, part string, m0, m1, a0, a1 []byte) {
	t.Helper()
	score, part, m0, m1, a0, a1 = cic24Project(t)
	record := Record{Revision: revisionHex(m1), Parent: revisionHex(m0), At: time.Now().UTC()}
	tx, err := BeginApplyTransactionWithRequest(score, m0, m1, nil, "edit", "cli", "", time.Now().UTC(), record, cic24bRequest(10, "0"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(score, m1, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CompleteTransaction(score, tx); err != nil {
		t.Fatal(err)
	}
	return score, part, m0, m1, a0, a1
}

func TestCIC24bUnchangedWriteGetsReceiptNoHistory(t *testing.T) {
	score, _, m0, _, _, _ := cic24Project(t)
	req := cic24bRequest(20, "0")
	req.Outcome = RequestOutcomeUnchanged
	tx, err := BeginUnchangedTransaction(score, m0, nil, req)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := CompleteTransaction(score, tx); err != nil {
			t.Fatalf("complete unchanged %d: %v", i, err)
		}
	}
	if g := cic24bGeneration(t, score); g != "0" {
		t.Fatalf("generation after unchanged = %q, want 0", g)
	}
	if h := cic24History(t, score); len(h.Entries) != 0 || h.Cursor != 0 {
		t.Fatalf("unchanged recorded history: %+v", h)
	}
	lookup, err := LookupRequest(score, cic24bID(20), cic24bHash(120))
	if err != nil || lookup.Kind != RequestReplay || lookup.Receipt.Outcome != RequestOutcomeUnchanged {
		t.Fatalf("unchanged receipt: %+v %v", lookup, err)
	}
	if cic24PendingExists(score) {
		t.Fatal("unchanged left pending record")
	}
}

// The lock folder with no passwd entry: derived from the uid, never
// from $HOME or $USER (CIC-24a4 Finding 7).
func TestCIC24bPublicationLockDirUsesUIDWithoutPasswdEntry(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "js" || runtime.GOOS == "wasip1" {
		t.Skip("unix uid fallback")
	}
	restorePasswd := passwdFilePath
	defer func() { passwdFilePath = restorePasswd }()
	passwdFilePath = filepath.Join(t.TempDir(), "no-passwd-file")
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", "")
	uid := strconv.Itoa(os.Getuid())
	t.Setenv("HOME", filepath.Join(t.TempDir(), "wrong-home"))
	t.Setenv("USER", "wrong-user")
	first, err := defaultPublicationLockDir()
	if err != nil {
		t.Fatalf("default lock dir without passwd entry: %v", err)
	}
	if !strings.Contains(first, uid) {
		t.Fatalf("lock dir %q does not use uid %s", first, uid)
	}
	if strings.Contains(first, "wrong-home") || strings.Contains(first, "wrong-user") {
		t.Fatalf("lock dir depends on HOME/USER: %q", first)
	}
	t.Setenv("HOME", filepath.Join(t.TempDir(), "other-home"))
	t.Setenv("USER", "other-user")
	second, err := defaultPublicationLockDir()
	if err != nil || second != first {
		t.Fatalf("lock dir changed with HOME/USER: %q vs %q (%v)", first, second, err)
	}
	direct, err := platformPublicationLockHomeDir()
	if err != nil || !strings.Contains(direct, uid) {
		t.Fatalf("platform home = %q, %v; want uid-based", direct, err)
	}
}
