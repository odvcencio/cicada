package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/edit/editlog"
	"m31labs.dev/cicada/internal/agentguide"
)

type cic24Doc struct {
	OK                  bool   `json:"ok"`
	Outcome             string `json:"outcome"`
	RequestID           string `json:"request_id"`
	Replayed            bool   `json:"replayed"`
	Generation          string `json:"generation"`
	GenerationAfter     string `json:"generation_after"`
	CurrentGeneration   string `json:"current_generation"`
	Written             bool   `json:"written"`
	Published           bool   `json:"published"`
	HistoryRecorded     bool   `json:"history_recorded"`
	LogAppended         bool   `json:"log_appended"`
	OperationID         string `json:"operation_id"`
	RecoveryPending     bool   `json:"recovery_pending"`
	RevisionBefore      string `json:"revision_before"`
	RevisionAfter       string `json:"revision_after"`
	SourceRevision      string `json:"source_revision"`
	SourceRevisionAfter string `json:"source_revision_after"`
	Recovered           *struct {
		OperationID  string `json:"operation_id"`
		Outcome      string `json:"outcome"`
		FilesChanged bool   `json:"files_changed"`
	} `json:"recovered"`
	Diff  string   `json:"diff"`
	Files []string `json:"files"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func cic24Run(t *testing.T, args ...string) (cic24Doc, error) {
	t.Helper()
	var stdout bytes.Buffer
	err := applyCommandWithHooks(append(cic24c1AutofillArgs(t, args), "--json"), &stdout, nil)
	var doc cic24Doc
	if decErr := json.Unmarshal(stdout.Bytes(), &doc); decErr != nil {
		t.Fatalf("apply --json is not one JSON document: %v\n%s", decErr, stdout.String())
	}
	return doc, err
}

var errCIC24Injected = errors.New("injected failure")

// cic24FailAt makes the named publication stage fail once.
func cic24FailAt(t *testing.T, stage string) {
	t.Helper()
	applyFailpoint = func(s string) error {
		if s == stage {
			applyFailpoint = nil
			return errCIC24Injected
		}
		return nil
	}
	t.Cleanup(func() { applyFailpoint = nil })
}

func cic24State(t *testing.T, score string) (cursor, entries int, logOps []string) {
	t.Helper()
	data, err := os.ReadFile(editlog.HistoryPath(score))
	if err != nil {
		t.Fatal(err)
	}
	var h struct {
		Cursor  int `json:"cursor"`
		Entries []struct {
			Op string `json:"op"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(data, &h); err != nil {
		t.Fatal(err)
	}
	records, _, err := editlog.ReadLog(editlog.Path(score))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range records {
		logOps = append(logOps, r.Op)
	}
	return h.Cursor, len(h.Entries), logOps
}

// cic24EntryOp reads the operation ID recorded in the (single) history
// entry, for tests whose success receipt omits operation_id.
func cic24EntryOp(t *testing.T, score string) string {
	t.Helper()
	data, err := os.ReadFile(editlog.HistoryPath(score))
	if err != nil {
		t.Fatal(err)
	}
	var h struct {
		Entries []struct {
			Op string `json:"op"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(data, &h); err != nil {
		t.Fatal(err)
	}
	if len(h.Entries) != 1 {
		t.Fatalf("history entries = %d, want 1", len(h.Entries))
	}
	return h.Entries[0].Op
}

func cic24Pending(t *testing.T, score string) bool {
	t.Helper()
	_, err := os.Stat(editlog.PendingPath(score))
	if err == nil {
		return true
	}
	if !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return false
}

func cic24Envelope(t *testing.T, dir, intents string) string {
	t.Helper()
	path := filepath.Join(dir, "intents.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"intents":[`+intents+`]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

var cic24Rename = `{"kind":"rename","entity":"track:bass","name":"sub"}`

// A failure at each stage of a multi-file apply leaves either the complete
// old state or the complete new state once the next command reconciles the
// pending transaction, with exactly one reversible entry and one log line.
func TestCIC24ApplyFailureStagesRecover(t *testing.T) {
	for _, tc := range []struct {
		stage          string
		wantPublished  bool // what the failure receipt truthfully reports
		wantHistory    bool
		wantLog        bool
		wantNewAfterOK bool
	}{
		{"staged", false, false, false, true},   // nothing published; retry applies cleanly
		{"entry", true, false, false, true},     // score exchanged; reconcile rolls aux forward
		{"auxiliary", true, false, false, true}, // files published; reconcile finalizes
		{"cursor", true, true, false, true},     // history moved; reconcile appends the log
		{"log", true, true, true, true},         // log appended; reconcile only clears pending
	} {
		t.Run(tc.stage, func(t *testing.T) {
			dir, score, parts := undoMultiProject(t)
			env := cic24Envelope(t, dir, cic24Rename)

			cic24FailAt(t, tc.stage)
			doc, err := cic24Run(t, score, env, "--write")
			if err == nil || doc.OK {
				t.Fatalf("injected %s failure returned ok: %+v", tc.stage, doc)
			}
			if doc.Error == nil || doc.Error.Code != "write" {
				t.Fatalf("failure code: %+v", doc.Error)
			}
			if doc.Published != tc.wantPublished || doc.Written != tc.wantPublished ||
				doc.HistoryRecorded != tc.wantHistory || doc.LogAppended != tc.wantLog {
				t.Fatalf("receipt after %s: published=%v written=%v history=%v log=%v (want %v/%v/%v)",
					tc.stage, doc.Published, doc.Written, doc.HistoryRecorded, doc.LogAppended,
					tc.wantPublished, tc.wantHistory, tc.wantLog)
			}
			if doc.OperationID == "" {
				t.Fatalf("receipt carries no operation_id: %+v", doc)
			}
			if tc.stage != "staged" && !doc.RecoveryPending {
				t.Fatalf("receipt after %s should report recovery_pending: %+v", tc.stage, doc)
			}

			// Restart: the next *writing* command reconciles the pending
			// transaction before reading anything (previews never do).
			// Undoing then redoing the reconciled entry leaves the
			// complete new state and cursor 1, at the cost of their own
			// two log records.
			if tc.stage != "staged" {
				// The first writing command reconciles and stops: its
				// receipt names the recovered operation, and it must not
				// also undo (CIC-24a2 Finding 1).
				rec, err := cic24Run(t, score, "--undo", "--write")
				if err == nil || rec.OK || rec.Error == nil || rec.Error.Code != "recovered" || rec.Recovered == nil || rec.Recovered.OperationID != doc.OperationID || rec.Recovered.Outcome != "completed" {
					t.Fatalf("restart undo write after %s should stop with recovered: %v %+v recovered=%+v", tc.stage, err, rec.Error, rec.Recovered)
				}
				if doc2, err := cic24Run(t, score, "--undo", "--write"); err != nil || !doc2.OK {
					t.Fatalf("undo after recovery from %s: %v %+v", tc.stage, err, doc2)
				}
				if doc2, err := cic24Run(t, score, "--redo", "--write"); err != nil || !doc2.OK {
					t.Fatalf("restart redo write after %s: %v %+v", tc.stage, err, doc2)
				}
			}
			wantOp := doc.OperationID
			if tc.stage == "staged" {
				// Nothing was published: reconcile discards this same
				// request's staged operation, and the identical resend
				// executes in the same invocation (no receipt exists yet,
				// so there is nothing to replay). A further identical
				// resend replays instead of writing again.
				rec, err := cic24Run(t, score, env, "--write")
				if err != nil || !rec.OK || !rec.Written {
					t.Fatalf("re-apply after staged failure should execute after discarding its own operation: %v %+v err=%+v", err, rec, rec.Error)
				}
				re031, err := cic24Run(t, score, env, "--write")
				if err != nil || !re031.OK || !re031.Replayed || re031.Written {
					t.Fatalf("re-apply after staged execution should replay: %v %+v", err, re031.Error)
				}
				wantOp = cic24EntryOp(t, score)
			}
			if cic24Pending(t, score) {
				t.Fatal("pending transaction survived reconcile")
			}
			cursor, entries, logOps := cic24State(t, score)
			if cursor != 1 || entries != 1 {
				t.Fatalf("after %s recovery: cursor=%d entries=%d, want exactly one reversible entry", tc.stage, cursor, entries)
			}
			opCount := 0
			for _, op := range logOps {
				if op == wantOp {
					opCount++
				}
			}
			if opCount != 1 {
				t.Fatalf("after %s recovery: log ops %v, want exactly one %s", tc.stage, logOps, wantOp)
			}
			if tc.wantNewAfterOK {
				if readFileString(t, score) == undoMultiMain || readFileString(t, parts) == undoMultiParts {
					t.Fatalf("after %s recovery the project is not the complete new state", tc.stage)
				}
			}
			requireValid(t, score)

			// The one entry undoes the whole edit as one step.
			undone, err := cic24Run(t, score, "--undo", "--write")
			if err != nil || !undone.OK || !undone.Written || !undone.Published || !undone.HistoryRecorded || !undone.LogAppended {
				t.Fatalf("undo after %s recovery: %v %+v", tc.stage, err, undone)
			}
			if readFileString(t, score) != undoMultiMain || readFileString(t, parts) != undoMultiParts {
				t.Fatalf("undo after %s recovery did not restore both files", tc.stage)
			}
		})
	}
}

// The same stages during undo: the receipt reports the restored files
// truthfully (written:true) even when the cursor or log step fails, and
// reconcile leaves exactly the moved cursor and one log record.
func TestCIC24UndoFailureStagesRecover(t *testing.T) {
	for _, tc := range []struct {
		stage       string
		wantHistory bool
		wantLog     bool
	}{
		{"entry", false, false},
		{"cursor", true, false},
		{"log", true, true},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			_, score, parts := undoMultiProject(t)
			if result := applyIntents(t, score, cic24Rename); !result.OK || !result.Written {
				t.Fatalf("rename: %+v", result.Error)
			}
			renamedMain, renamedParts := readFileString(t, score), readFileString(t, parts)

			cic24FailAt(t, tc.stage)
			doc, err := cic24Run(t, score, "--undo", "--write")
			if err == nil || doc.OK {
				t.Fatalf("injected undo %s failure returned ok: %+v", tc.stage, doc)
			}
			if !doc.Published || !doc.Written {
				t.Fatalf("undo %s receipt hides the restored score: %+v", tc.stage, doc)
			}
			if doc.HistoryRecorded != tc.wantHistory || doc.LogAppended != tc.wantLog {
				t.Fatalf("undo %s receipt: history=%v log=%v, want %v/%v",
					tc.stage, doc.HistoryRecorded, doc.LogAppended, tc.wantHistory, tc.wantLog)
			}
			if !doc.RecoveryPending || doc.OperationID == "" {
				t.Fatalf("undo %s receipt should name the pending operation: %+v", tc.stage, doc)
			}

			// Restart with a write: reconcile runs before anything is
			// read and the command stops there with a recovered receipt
			// (CIC-24a2 Finding 1); it does not take a second undo step.
			rec, err := cic24Run(t, score, "--undo", "--write")
			if err == nil || rec.OK || rec.Error == nil || rec.Error.Code != "recovered" || rec.Recovered == nil || rec.Recovered.OperationID != doc.OperationID || rec.Recovered.Outcome != "completed" {
				t.Fatalf("restart write after undo %s should stop with recovered: %v %+v recovered=%+v", tc.stage, err, rec.Error, rec.Recovered)
			}
			if cic24Pending(t, score) {
				t.Fatal("pending undo survived reconcile")
			}
			if readFileString(t, score) != undoMultiMain {
				t.Fatal("undo recovery did not leave the restored main file")
			}
			if readFileString(t, parts) != undoMultiParts {
				t.Fatal("undo recovery did not leave the restored auxiliary file")
			}
			cursor, entries, logOps := cic24State(t, score)
			if cursor != 0 || entries != 1 {
				t.Fatalf("after undo %s recovery: cursor=%d entries=%d", tc.stage, cursor, entries)
			}
			undoLogs := 0
			for _, op := range logOps {
				if op == doc.OperationID {
					undoLogs++
				}
			}
			if undoLogs != 1 {
				t.Fatalf("undo %s log records for %s: %d (all %v)", tc.stage, doc.OperationID, undoLogs, logOps)
			}
			// Redo restores the renamed state as one step.
			redone, err := cic24Run(t, score, "--redo", "--write")
			if err != nil || !redone.OK {
				t.Fatalf("redo after undo %s recovery: %v %+v", tc.stage, err, redone.Error)
			}
			if readFileString(t, score) != renamedMain || readFileString(t, parts) != renamedParts {
				t.Fatalf("redo after undo %s recovery did not restore both files", tc.stage)
			}
		})
	}
}

// An external write between an interrupted publication and the next command
// makes recovery ambiguous: the command refuses with recovery_conflict,
// names the file, preserves the hand edit and keeps the pending record.
func TestCIC24AmbiguousRecoveryPreservesExternalWrite(t *testing.T) {
	dir, score, parts := undoMultiProject(t)
	env := cic24Envelope(t, dir, cic24Rename)
	cic24FailAt(t, "entry")
	doc, err := cic24Run(t, score, env, "--write")
	if err == nil || !doc.RecoveryPending {
		t.Fatalf("setup failure: %v %+v", err, doc)
	}
	hand := readFileString(t, parts) + "// hand edit\n"
	if err := os.WriteFile(parts, []byte(hand), 0o644); err != nil {
		t.Fatal(err)
	}
	mainAfterFailure := readFileString(t, score)

	refused, err := cic24Run(t, score, env, "--write")
	if err == nil || refused.OK || refused.Error == nil || refused.Error.Code != "recovery_conflict" || refused.Outcome != "conflict" {
		t.Fatalf("ambiguous recovery was not refused: %v %+v", err, refused)
	}
	if !strings.Contains(refused.Error.Message, "parts/tracks.cicada") || !strings.Contains(refused.Error.Message, doc.OperationID) {
		t.Fatalf("refusal does not name file and operation: %q", refused.Error.Message)
	}
	if refused.RecoveryPending != true {
		t.Fatalf("refusal should report recovery_pending: %+v", refused)
	}
	if readFileString(t, parts) != hand || readFileString(t, score) != mainAfterFailure {
		t.Fatal("ambiguous recovery touched an external write")
	}
	if !cic24Pending(t, score) {
		t.Fatal("ambiguous recovery discarded the pending record")
	}
}

// A clean apply reports all three outcomes and a second identical apply is
// unchanged and appends nothing.
func TestCIC24CleanApplyReportsOutcomesOnce(t *testing.T) {
	dir, score, _ := undoMultiProject(t)
	env := cic24Envelope(t, dir, cic24Rename)
	doc, err := cic24Run(t, score, env, "--write")
	if err != nil || !doc.OK || !doc.Written || !doc.Published || !doc.HistoryRecorded || !doc.LogAppended || doc.OperationID != "" || doc.RecoveryPending {
		t.Fatalf("clean apply receipt: %v %+v", err, doc)
	}
	if cic24Pending(t, score) {
		t.Fatal("clean apply left a pending record")
	}
	// A further preview reconciles nothing and appends nothing.
	if _, err := cic24Run(t, score, "--undo"); err != nil {
		t.Fatalf("undo preview after clean apply: %v", err)
	}
	cursor, entries, logOps := cic24State(t, score)
	if cursor != 1 || entries != 1 || len(logOps) != 1 || logOps[0] != cic24EntryOp(t, score) {
		t.Fatalf("repeat apply duplicated history/log: cursor=%d entries=%d ops=%v", cursor, entries, logOps)
	}
}

// cic24aTree snapshots every file under dir as relative path -> bytes.
func cic24aTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		out[rel] = string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// CIC-24a (R6/C3): a preview reports an existing pending record and
// changes no byte (including the record and any history/log), even though
// the interrupted publication is reconcilable.
func TestCIC24aPreviewReportsPendingAndWritesNothing(t *testing.T) {
	dir, score, _ := undoMultiProject(t)
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	env := cic24Envelope(t, dir, cic24Rename)
	cic24FailAt(t, "staged")
	doc, err := cic24Run(t, score, env, "--write")
	if err == nil || !doc.RecoveryPending || doc.OperationID == "" {
		t.Fatalf("setup interruption: %v %+v", err, doc)
	}
	before := cic24aTree(t, dir)

	preview, err := cic24Run(t, score, env)
	if err != nil {
		t.Fatalf("preview with pending record: %v", err)
	}
	if !preview.RecoveryPending || preview.OperationID != doc.OperationID || preview.Written || preview.Published {
		t.Fatalf("preview receipt does not report the pending record truthfully: %+v", preview)
	}
	after := cic24aTree(t, dir)
	if len(before) != len(after) {
		t.Fatalf("preview changed the file set")
	}
	for name, data := range before {
		if after[name] != data {
			t.Fatalf("preview changed %s", name)
		}
	}
	if !cic24Pending(t, score) {
		t.Fatal("preview reconciled (deleted) the pending record")
	}
}

// CIC-24a (R6/C3): a preview must not fail when .cicada cannot be read.
func TestCIC24aPreviewWithUnreadableCicadaStillPreviews(t *testing.T) {
	dir, score, _ := undoMultiProject(t)
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	if err := os.WriteFile(filepath.Join(dir, ".cicada"), []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := cic24Envelope(t, dir, cic24Rename)
	doc, err := cic24Run(t, score, env)
	if err != nil || !doc.OK || doc.Diff == "" || doc.RecoveryPending {
		t.Fatalf("preview with unreadable .cicada: %v %+v", err, doc)
	}
}

// CIC-24a (R1/C6): a second --write waits for the publication lock and
// then succeeds; a lock that stays busy past the wait refuses with
// publication_busy naming the project, touching nothing.
func TestCIC24aSecondWriteBusyThenWaits(t *testing.T) {
	dir, score, parts := undoMultiProject(t)
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	env := cic24Envelope(t, dir, cic24Rename)

	holder, err := editlog.AcquirePublicationLock(score)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CICADA_PUBLICATION_LOCK_WAIT_MS", "250")
	doc, err := cic24Run(t, score, env, "--write")
	if err == nil || doc.OK || doc.Error == nil || doc.Error.Code != "publication_busy" {
		t.Fatalf("busy second write: %v %+v", err, doc)
	}
	if !strings.Contains(doc.Error.Message, dir) && !strings.Contains(doc.Error.Message, score) {
		t.Fatalf("busy refusal does not name the project: %q", doc.Error.Message)
	}
	if cic24Pending(t, score) || readFileString(t, score) != undoMultiMain || readFileString(t, parts) != undoMultiParts {
		t.Fatal("busy second write touched the project")
	}
	t.Setenv("CICADA_PUBLICATION_LOCK_WAIT_MS", "5000")
	type outcome struct {
		doc cic24Doc
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		d, e := cic24Run(t, score, env, "--write")
		done <- outcome{d, e}
	}()
	select {
	case o := <-done:
		t.Fatalf("second write finished while lock held: %+v %v", o.doc, o.err)
	case <-time.After(300 * time.Millisecond):
	}
	if cic24Pending(t, score) {
		t.Fatal("waiting second write created a pending record before the lock")
	}
	if err := holder.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case o := <-done:
		if o.err != nil || !o.doc.OK || !o.doc.Written || o.doc.OperationID != "" || o.doc.RecoveryPending {
			t.Fatalf("second write after release: %v %+v", o.err, o.doc)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("second write never finished after lock release")
	}
	requireValid(t, score)
}

// Helper child holding the publication lock; see
// TestCIC24aKilledChildLeavesRecordNextWriterReconciles.
func TestCIC24aLockHelperProcess(t *testing.T) {
	score := os.Getenv("CIC24A_HOLD_LOCK_FOR")
	if score == "" {
		return
	}
	lock, err := editlog.AcquirePublicationLock(score)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if ready := os.Getenv("CIC24A_LOCK_READY"); ready != "" {
		if err := os.WriteFile(ready, []byte("ready"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(time.Minute)
}

// CIC-24a (R1/C6): a child killed while holding the lock releases it; the
// next writer reconciles the orphaned pending record (completing the
// mixed publication, then its own undo restores the old state).
func TestCIC24aKilledChildLeavesRecordNextWriterReconciles(t *testing.T) {
	dir, score, parts := undoMultiProject(t)
	lockDir := filepath.Join(t.TempDir(), "locks")
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", lockDir)
	env := cic24Envelope(t, dir, cic24Rename)

	cic24FailAt(t, "entry")
	doc, err := cic24Run(t, score, env, "--write")
	if err == nil || !doc.RecoveryPending {
		t.Fatalf("setup interruption: %v %+v", err, doc)
	}
	// A helper process now holds the lock, as the killed publisher did.
	ready := filepath.Join(t.TempDir(), "ready")
	t.Setenv("CIC24A_HOLD_LOCK_FOR", score)
	t.Setenv("CIC24A_LOCK_READY", ready)
	cmd := exec.Command(os.Args[0], "-test.run=^TestCIC24aLockHelperProcess$", "-test.v")
	cmd.Env = os.Environ()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("lock helper child never signalled readiness")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// A preview while the lock is held must not touch the record.
	before := cic24aTree(t, dir)
	// The receipt may refuse the mixed project; what matters is that the
	// preview touches nothing while the other holder owns the lock.
	_, _ = cic24Run(t, score, env)
	for name, data := range before {
		if now := cic24aTree(t, dir)[name]; now != data {
			t.Fatalf("preview while lock held changed %s", name)
		}
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("killed lock helper exited cleanly")
	}
	// Next writer: reconciles (completes) the orphaned publication and
	// stops with a recovered receipt; a further undo then takes the one
	// undo step (CIC-24a2 Finding 1).
	rec, err := cic24Run(t, score, "--undo", "--write")
	if err == nil || rec.OK || rec.Recovered == nil || rec.Recovered.OperationID != doc.OperationID || rec.Recovered.Outcome != "completed" {
		t.Fatalf("writer after kill should stop with recovered: %v %+v recovered=%+v", err, rec.Error, rec.Recovered)
	}
	undone, err := cic24Run(t, score, "--undo", "--write")
	if err != nil || !undone.OK || !undone.Written {
		t.Fatalf("undo after kill-reconcile: %v %+v", err, undone)
	}
	if cic24Pending(t, score) {
		t.Fatal("pending record survived reconcile after kill")
	}
	if readFileString(t, score) != undoMultiMain || readFileString(t, parts) != undoMultiParts {
		t.Fatal("undo after kill-reconcile did not restore both files")
	}
	requireValid(t, score)
}

// CIC-24a2 Finding 1: one retried undo after an interrupted undo takes
// exactly one Undo step. The retry reconciles the interrupted undo and
// stops with a recovered receipt naming it; only a further undo moves
// the cursor again.
func TestCIC24a2RetriedUndoTakesOneStep(t *testing.T) {
	dir, score, parts := undoMultiProject(t)
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	env1 := cic24Envelope(t, dir, cic24Rename)
	if doc, err := cic24Run(t, score, env1, "--write"); err != nil || !doc.OK {
		t.Fatalf("first apply: %v %+v", err, doc.Error)
	}
	env2 := cic24Envelope(t, dir, `{"kind":"rename","entity":"track:sub","name":"subby"}`)
	if doc, err := cic24Run(t, score, env2, "--write"); err != nil || !doc.OK {
		t.Fatalf("second apply: %v %+v", err, doc.Error)
	}
	if cursor, entries, _ := cic24State(t, score); cursor != 2 || entries != 2 {
		t.Fatalf("setup: cursor=%d entries=%d, want 2", cursor, entries)
	}
	cic24FailAt(t, "entry")
	doc, err := cic24Run(t, score, "--undo", "--write")
	if err == nil || !doc.RecoveryPending || doc.OperationID == "" {
		t.Fatalf("interrupted undo: %v %+v", err, doc)
	}
	op := doc.OperationID
	// The single retry: reconcile completes the interrupted undo and
	// stops. Cursor 1 (not 0) proves exactly one Undo step was taken.
	rec, err := cic24Run(t, score, "--undo", "--write")
	if err == nil || rec.OK || rec.Error == nil || rec.Error.Code != "recovered" || rec.Recovered == nil || rec.Recovered.OperationID != op || rec.Recovered.Outcome != "completed" || !rec.Recovered.FilesChanged {
		t.Fatalf("retried undo should stop with recovered/completed: %v %+v recovered=%+v", err, rec.Error, rec.Recovered)
	}
	if !rec.Written || !rec.HistoryRecorded || !rec.LogAppended {
		t.Fatalf("recovered receipt hides what reconcile did: %+v", rec)
	}
	if cursor, entries, _ := cic24State(t, score); cursor != 1 || entries != 2 {
		t.Fatalf("after one retry: cursor=%d entries=%d, want exactly one undo taken (cursor 1)", cursor, entries)
	}
	// A further undo is a new, deliberate step.
	if doc, err := cic24Run(t, score, "--undo", "--write"); err != nil || !doc.OK {
		t.Fatalf("deliberate second undo: %v %+v", err, doc.Error)
	}
	if cursor, _, _ := cic24State(t, score); cursor != 0 {
		t.Fatalf("after deliberate second undo: cursor=%d, want 0", cursor)
	}
	if readFileString(t, score) != undoMultiMain || readFileString(t, parts) != undoMultiParts {
		t.Fatal("two undos did not restore the original files")
	}
}

// CIC-24a2 Finding 1 (apply side): a retried apply whose reconcile rolls
// the earlier publication forward stops with a recovered receipt that
// truthfully reports the files, history and log it settled, instead of
// going on to its own work and reporting written:false.
func TestCIC24a2WriteAfterInterruptedApplyReportsRecovery(t *testing.T) {
	dir, score, parts := undoMultiProject(t)
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	env := cic24Envelope(t, dir, cic24Rename)
	cic24FailAt(t, "entry")
	doc, err := cic24Run(t, score, env, "--write")
	if err == nil || !doc.RecoveryPending {
		t.Fatalf("setup interruption: %v %+v", err, doc)
	}
	rec, err := cic24Run(t, score, env, "--write")
	// Reconcile completed this same request and stored its receipt, so
	// the identical resend replays that receipt (written:false) instead
	// of reporting a recovered stop.
	if err != nil || !rec.OK || !rec.Replayed || rec.Written || rec.Outcome != "committed" || rec.GenerationAfter != "1" {
		t.Fatalf("retried apply should replay the recovered receipt: %v %+v recovered=%+v", err, rec, rec.Recovered)
	}
	if rec.RecoveryPending {
		t.Fatalf("replayed receipt should not report recovery pending: %+v", rec)
	}
	if cic24Pending(t, score) {
		t.Fatal("pending record survived reconcile")
	}
	if cursor, entries, _ := cic24State(t, score); cursor != 1 || entries != 1 {
		t.Fatalf("after recovered apply: cursor=%d entries=%d, want the one recovered entry", cursor, entries)
	}
	if readFileString(t, score) == undoMultiMain || readFileString(t, parts) == undoMultiParts {
		t.Fatal("recovered apply did not leave the complete new state")
	}
	requireValid(t, score)
}

// CIC-24a2 Finding 5: a writer started while another process holds the
// publication lock mid-publication (a pending record is on disk) must
// refuse with publication_busy and reconcile nothing. This is the test
// the reconcile-before-lock mutant fails: moving reconcile above the
// lock would discard the record here, changing its bytes.
func TestCIC24a2BusyWriterDoesNotReconcilePending(t *testing.T) {
	dir, score, _ := undoMultiProject(t)
	lockDir := filepath.Join(t.TempDir(), "locks")
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", lockDir)
	t.Setenv("CICADA_PUBLICATION_LOCK_WAIT_MS", "250")
	env := cic24Envelope(t, dir, cic24Rename)

	cic24FailAt(t, "staged")
	doc, err := cic24Run(t, score, env, "--write")
	if err == nil || !doc.RecoveryPending {
		t.Fatalf("setup interruption: %v %+v", err, doc)
	}
	pendingPath := editlog.PendingPath(score)
	recordBefore, err := os.ReadFile(pendingPath)
	if err != nil {
		t.Fatal(err)
	}
	historyBefore, err := os.ReadFile(editlog.HistoryPath(score))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	treeBefore := cic24aTree(t, dir)

	// A helper process holds the lock, as a live publisher would.
	ready := filepath.Join(t.TempDir(), "ready")
	t.Setenv("CIC24A_HOLD_LOCK_FOR", score)
	t.Setenv("CIC24A_LOCK_READY", ready)
	cmd := exec.Command(os.Args[0], "-test.run=^TestCIC24aLockHelperProcess$", "-test.v")
	cmd.Env = os.Environ()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("lock helper child never signalled readiness")
		}
		time.Sleep(20 * time.Millisecond)
	}

	for _, args := range [][]string{{score, env, "--write"}, {score, "--undo", "--write"}} {
		busy, err := cic24Run(t, args...)
		if err == nil || busy.OK || busy.Error == nil || busy.Error.Code != "publication_busy" {
			t.Fatalf("write while lock held (%v) should refuse publication_busy: %v %+v", args[1], err, busy.Error)
		}
		recordAfter, rerr := os.ReadFile(pendingPath)
		if rerr != nil || string(recordAfter) != string(recordBefore) {
			t.Fatalf("busy writer changed the pending record (%v): %v", args[1], rerr)
		}
		historyAfter, herr := os.ReadFile(editlog.HistoryPath(score))
		if (herr == nil) != (historyBefore != nil) || string(historyAfter) != string(historyBefore) {
			t.Fatalf("busy writer changed history (%v)", args[1])
		}
		if after := cic24aTree(t, dir); len(after) != len(treeBefore) {
			t.Fatalf("busy writer changed the project tree (%v)", args[1])
		} else {
			for name, data := range treeBefore {
				if after[name] != data {
					t.Fatalf("busy writer changed %s (%v)", name, args[1])
				}
			}
		}
	}

	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("killed lock helper exited cleanly")
	}
	// The next writer reconciles the orphaned record (discarded: nothing
	// was published) -- it is this same request's staged operation, so
	// the identical resend executes in the same invocation, and the
	// following identical resend replays.
	rec, err := cic24Run(t, score, env, "--write")
	if err != nil || !rec.OK || !rec.Written || rec.Recovered != nil {
		t.Fatalf("writer after kill should discard its own staged operation and apply: %v %+v recovered=%+v", err, rec, rec.Recovered)
	}
	if cic24Pending(t, score) {
		t.Fatal("pending record survived reconcile after kill")
	}
	_ = doc
	if doc, err := cic24Run(t, score, env, "--write"); err != nil || !doc.OK || !doc.Replayed || doc.Written {
		t.Fatalf("apply after recovery should replay: %v %+v", err, doc.Error)
	}
	requireValid(t, score)
}

// CIC-24a2 Finding 5 (Studio): a Studio save while another process holds
// the publication lock refuses 409 publication_busy and reconciles
// nothing (the pending record is unchanged byte for byte).
func TestCIC24a2StudioBusySaveDoesNotReconcilePending(t *testing.T) {
	isolateState(t)
	_, handler, score := proposalFixture(t, studioMixerScore)
	dir := filepath.Dir(score)
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	t.Setenv("CICADA_PUBLICATION_LOCK_WAIT_MS", "250")
	env := cic24Envelope(t, dir, cic24Rename)
	cic24FailAt(t, "staged")
	doc, err := cic24Run(t, score, env, "--write")
	if err == nil || !doc.RecoveryPending {
		t.Fatalf("setup interruption: %v %+v", err, doc)
	}
	pendingPath := editlog.PendingPath(score)
	recordBefore, err := os.ReadFile(pendingPath)
	if err != nil {
		t.Fatal(err)
	}
	scoreBefore := readFileString(t, score)

	holder, err := editlog.AcquirePublicationLock(score)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()

	before, err := os.ReadFile(score)
	if err != nil {
		t.Fatal(err)
	}
	r := studioCall(t, handler, "/api/intents", edits.Envelope{
		Version: 1, Revision: studioRevision(before), Author: "tester", Session: "cic24a2-busy",
		Intents: []edits.Intent{&edits.SetParam{Entity: "param:bass.level", Value: json.RawMessage(`-3`)}},
	})
	if r.Code != 409 || !strings.Contains(r.Body.String(), "publication_busy") {
		t.Fatalf("Studio save while lock held: %d %s", r.Code, r.Body.String())
	}
	recordAfter, err := os.ReadFile(pendingPath)
	if err != nil || string(recordAfter) != string(recordBefore) {
		t.Fatalf("Studio busy save changed the pending record: %v", err)
	}
	if readFileString(t, score) != scoreBefore {
		t.Fatal("Studio busy save changed the score")
	}
}

// CIC-24a3 Finding 1: the documented loop after recovered. An agent whose
// own interrupted write is recovered as completed must not resend it; the
// quick start states that rule, and following it takes exactly one undo.
func TestCIC24a3DocumentedLoopAfterRecoveredUndoTakesOneStep(t *testing.T) {
	quick := strings.Join(strings.Fields(agentguide.QuickStart), " ")
	rule := []string{"Give each write a fresh `request_id` and save the full request.", "On no reply, `publication_busy`, `recovered`, `read` or `write`, retry unchanged up to three times with backoff.", "Count `committed` even after Undo, fix `refused` with a new ID and stop on any unresolved outcome."}
	for _, want := range rule {
		if !strings.Contains(quick, want) {
			t.Fatalf("quick start does not state the three-sentence rule (%q missing)", want)
		}
	}
	for _, stale := range []string{"Resend a write that did not return ok unchanged, with the same revision.", "Never put a new revision on a resend.", "revision_after your preview reported"} {
		if strings.Contains(quick, stale) {
			t.Fatalf("quick start still states the old resend rule (%q present)", stale)
		}
	}
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	dir, score, _ := undoMultiProject(t)
	for _, in := range []string{cic24Rename, `{"kind":"rename","entity":"track:sub","name":"subby"}`} {
		if d, err := cic24Run(t, score, cic24Envelope(t, dir, in), "--write"); err != nil || !d.OK {
			t.Fatalf("setup %v %+v", err, d.Error)
		}
	}
	preview, err := cic24Run(t, score, "--undo")
	if err != nil || !preview.OK {
		t.Fatalf("undo preview: %v %+v", err, preview.Error)
	}
	args := []string{"--undo", "--write", "--request-id", cic24c1ID(t), "--revision", preview.RevisionBefore, "--source-revision", preview.SourceRevision, "--generation", preview.Generation}
	cic24FailAt(t, "entry")
	interrupted, err := cic24Run(t, append([]string{score}, args...)...)
	if err == nil || !interrupted.RecoveryPending || interrupted.OperationID == "" {
		t.Fatalf("interrupted undo: %v %+v", err, interrupted)
	}
	cic24a4UndoLoop(t, score, preview, args...)
	cursor, entries, _ := cic24State(t, score)
	if entries != 2 || cursor != 1 {
		t.Fatalf("one intended undo must leave cursor 1 of 2 entries, got cursor %d of %d", cursor, entries)
	}
}

// CIC-24a3 Finding 2: a reconcile that rolled files forward and then
// failed says so: files changed (written), operation_id and
// recovery_pending are set while the pending record still exists.
func TestCIC24a3ReconcileFailsAfterRollForwardSaysSo(t *testing.T) {
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	dir, score, parts := undoMultiProject(t)
	env := cic24Envelope(t, dir, cic24Rename)
	cic24FailAt(t, "entry")
	doc, _ := cic24Run(t, score, env, "--write")
	if !doc.RecoveryPending || doc.OperationID == "" {
		t.Fatalf("interrupted: %+v", doc)
	}
	partsBefore := readFileString(t, parts)
	hdir := filepath.Dir(editlog.HistoryPath(score))
	if err := os.Chmod(hdir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(hdir, 0o755) })
	second, _ := cic24Run(t, score, env, "--write")
	_ = os.Chmod(hdir, 0o755)
	if readFileString(t, parts) == partsBefore {
		t.Fatal("reconcile did not roll parts forward")
	}
	if !second.Written || !second.RecoveryPending || second.OperationID != doc.OperationID {
		t.Fatalf("failed reconcile receipt must say files changed with operation_id and recovery_pending: %+v (want op %s)", second, doc.OperationID)
	}
	if !cic24Pending(t, score) {
		t.Fatal("pending record should still exist")
	}
}

// CIC-24a3 Finding 4: Studio answers a recovered save with 409 code
// recovered and the same recovered object as the CLI.
func TestCIC24a3StudioRecoveredSaveAnswers409WithCode(t *testing.T) {
	isolateState(t)
	_, handler, score := proposalFixture(t, studioMixerScore)
	dir := filepath.Dir(score)
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	env := cic24Envelope(t, dir, cic24Rename)
	cic24FailAt(t, "staged")
	doc, _ := cic24Run(t, score, env, "--write")
	if !doc.RecoveryPending || doc.OperationID == "" {
		t.Fatalf("setup interruption: %+v", doc)
	}
	before, err := os.ReadFile(score)
	if err != nil {
		t.Fatal(err)
	}
	r := studioCall(t, handler, "/api/intents", edits.Envelope{
		Version: 1, Revision: studioRevision(before), Author: "tester", Session: "cic24a3-recovered",
		Intents: []edits.Intent{&edits.SetParam{Entity: "param:bass.level", Value: json.RawMessage(`-3`)}},
	})
	body := r.Body.String()
	if r.Code != 409 || !strings.Contains(body, `"code":"recovered"`) || !strings.Contains(body, `"operation_id":"`+doc.OperationID+`"`) || !strings.Contains(body, `"outcome":"discarded"`) || !strings.Contains(body, `"files_changed":false`) {
		t.Fatalf("Studio recovered save: %d %s (want 409 code recovered op %s)", r.Code, body, doc.OperationID)
	}
}

// CIC-24a3 Finding 4 (ambiguous): Studio's 409 for an unrecoverable
// pending record carries a code and the operation_id.
func TestCIC24a3StudioAmbiguousSaveAnswers409WithCode(t *testing.T) {
	isolateState(t)
	_, handler, score := proposalFixture(t, studioMixerScore)
	dir := filepath.Dir(score)
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	env := cic24Envelope(t, dir, cic24Rename)
	cic24FailAt(t, "staged")
	doc, _ := cic24Run(t, score, env, "--write")
	if !doc.RecoveryPending || doc.OperationID == "" {
		t.Fatalf("setup interruption: %+v", doc)
	}
	beforeAmb, err := os.ReadFile(score)
	if err != nil {
		t.Fatal(err)
	}
	hand := []byte(strings.Replace(string(beforeAmb), `title "Mixer"`, `title "MixerX"`, 1))
	if err := os.WriteFile(score, hand, 0o644); err != nil {
		t.Fatal(err)
	}
	r := studioCall(t, handler, "/api/intents", edits.Envelope{
		Version: 1, Revision: studioRevision(hand), Author: "tester", Session: "cic24a3-ambiguous",
		Intents: []edits.Intent{&edits.SetParam{Entity: "param:bass.level", Value: json.RawMessage(`-3`)}},
	})
	body := r.Body.String()
	if r.Code != 409 || !strings.Contains(body, `"code":"recovery_conflict"`) || strings.Contains(body, "recovery_ambiguous") || !strings.Contains(body, `"recovery_pending":true`) || !strings.Contains(body, `"written":false`) || !strings.Contains(body, doc.OperationID) {
		t.Fatalf("Studio ambiguous save: %d %s (want 409 code recovery_conflict, recovery_pending, op %s)", r.Code, body, doc.OperationID)
	}
}

// CIC-24a4 helpers: an envelope carrying the entry revision and the
// project (source) revision, as the documented loop sends, and the loop
// itself read literally.
func cic24a4Envelope(t *testing.T, score, dir, intent string) (string, cic24Doc) {
	t.Helper()
	bare := cic24Envelope(t, dir, intent)
	preview, err := cic24Run(t, score, bare)
	if err != nil || !preview.OK {
		t.Fatalf("bare preview: %v %+v", err, preview.Error)
	}
	if preview.RevisionBefore == "" || preview.SourceRevision == "" {
		t.Fatalf("preview lacks revisions: %+v", preview)
	}
	env := fmt.Sprintf(`{"version":1,"request_id":%q,"revision":%q,"source_revision":%q,"generation":%q,"intents":[%s]}`, cic24c1ID(t), preview.RevisionBefore, preview.SourceRevision, preview.Generation, intent)
	path := filepath.Join(dir, "intents.json")
	if err := os.WriteFile(path, []byte(env), 0o644); err != nil {
		t.Fatal(err)
	}
	preview2, err := cic24Run(t, score, path)
	if err != nil || !preview2.OK {
		t.Fatalf("revisioned preview: %v %+v", err, preview2.Error)
	}
	return path, preview2
}

func cic24a4MatchesPreview(t *testing.T, score string, preview cic24Doc) bool {
	t.Helper()
	data, err := os.ReadFile(score)
	if err != nil {
		t.Fatal(err)
	}
	src, _ := capturedScoreRevision(score, nil)
	return edits.Revision(data) == preview.RevisionAfter && preview.SourceRevisionAfter != "" && src == preview.SourceRevisionAfter
}

func cic24a4ApplyLoop(t *testing.T, score, env string, preview cic24Doc, onMismatch func() (string, cic24Doc)) {
	t.Helper()
	for i := 0; i < 8; i++ {
		doc, _ := cic24Run(t, score, env, "--write")
		t.Logf("apply loop attempt %d: ok=%v code=%v recovered=%+v", i, doc.OK, doc.Error, doc.Recovered)
		if doc.OK {
			return
		}
		if doc.Error != nil && doc.Error.Code == "revision_mismatch" {
			if cic24a4MatchesPreview(t, score, preview) {
				return
			}
			if onMismatch == nil {
				t.Fatalf("revision_mismatch but current revision is not preview revision_after: %+v", doc.Error)
			}
			env, preview = onMismatch()
		}
	}
	t.Fatal("documented loop did not finish in 8 resends")
}

func cic24a4UndoLoop(t *testing.T, score string, preview cic24Doc, args ...string) {
	t.Helper()
	for i := 0; i < 8; i++ {
		doc, _ := cic24Run(t, append([]string{score}, args...)...)
		if doc.OK {
			return
		}
		if doc.Error != nil && doc.Error.Code == "revision_mismatch" {
			if cic24a4MatchesPreview(t, score, preview) {
				return
			}
			t.Fatalf("undo revision_mismatch but current is not preview revision_after: %+v", doc.Error)
		}
	}
	t.Fatal("documented undo loop did not finish in 8 resends")
}

func cic24RunArgs(t *testing.T, args ...string) cic24Doc {
	t.Helper()
	doc, _ := cic24Run(t, args...)
	return doc
}

func TestCIC24a4UndoRedoPreviewReportsRevisionAfter(t *testing.T) {
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	dir, score, _ := undoMultiProject(t)
	if d, err := cic24Run(t, score, cic24Envelope(t, dir, cic24Rename), "--write"); err != nil || !d.OK {
		t.Fatalf("setup: %v %+v", err, d.Error)
	}
	for _, flag := range []string{"--undo", "--redo"} {
		preview, err := cic24Run(t, score, flag)
		if err != nil || !preview.OK {
			t.Fatalf("%s preview: %v %+v", flag, err, preview.Error)
		}
		if preview.RevisionAfter == "" || preview.RevisionAfter == preview.RevisionBefore {
			t.Fatalf("%s preview revision_after = %q (before %q)", flag, preview.RevisionAfter, preview.RevisionBefore)
		}
		if preview.SourceRevisionAfter == "" || preview.SourceRevisionAfter == preview.SourceRevision {
			t.Fatalf("%s preview source_revision_after = %q (source %q)", flag, preview.SourceRevisionAfter, preview.SourceRevision)
		}
		if flag == "--undo" {
			if d, err := cic24Run(t, score, flag, "--write"); err != nil || !d.OK {
				t.Fatalf("undo write: %v %+v", err, d.Error)
			}
		}
	}
}

func TestCIC24a4UndoRevisionRefusesStaleAndResent(t *testing.T) {
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	dir, score, _ := undoMultiProject(t)
	for _, in := range []string{cic24Rename, `{"kind":"rename","entity":"track:sub","name":"subby"}`} {
		if d, err := cic24Run(t, score, cic24Envelope(t, dir, in), "--write"); err != nil || !d.OK {
			t.Fatalf("setup: %v %+v", err, d.Error)
		}
	}
	preview, err := cic24Run(t, score, "--undo")
	if err != nil || !preview.OK {
		t.Fatalf("undo preview: %v %+v", err, preview.Error)
	}
	stale := cic24RunArgs(t, score, "--undo", "--write", "--request-id", cic24c1ID(t), "--revision", preview.RevisionAfter, "--source-revision", preview.SourceRevision, "--generation", preview.Generation)
	if stale.Error == nil || stale.Error.Code != "revision_mismatch" {
		t.Fatalf("undo with revision_after as revision should refuse revision_mismatch: %+v", stale.Error)
	}
	if c, _, _ := cic24State(t, score); c != 2 {
		t.Fatalf("stale undo moved cursor to %d, want 2", c)
	}
	args := []string{"--undo", "--write", "--request-id", cic24c1ID(t), "--revision", preview.RevisionBefore, "--source-revision", preview.SourceRevision, "--generation", preview.Generation}
	if d, err := cic24Run(t, append([]string{score}, args...)...); err != nil || !d.OK {
		t.Fatalf("undo with previewed revisions: %v %+v", err, d.Error)
	}
	again := cic24RunArgs(t, append([]string{score}, args...)...)
	if again.Error != nil || !again.OK || !again.Replayed || again.Written {
		t.Fatalf("resent undo should replay its receipt, got %+v ok=%v", again.Error, again.OK)
	}
	if c, n, _ := cic24State(t, score); c != 1 || n != 2 {
		t.Fatalf("resent undo took a second step: cursor %d of %d, want 1 of 2", c, n)
	}
}

func TestCIC24a4DocumentedLoopOwnInterruptedApply(t *testing.T) {
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	dir, score, parts := undoMultiProject(t)
	env, preview := cic24a4Envelope(t, score, dir, cic24Rename)
	cic24FailAt(t, "entry")
	first, _ := cic24Run(t, score, env, "--write")
	if first.OK || first.Error == nil {
		t.Fatalf("interrupted apply should not return ok: %+v", first)
	}
	cic24a4ApplyLoop(t, score, env, preview, nil)
	if !strings.Contains(readFileString(t, parts), "track sub") {
		t.Fatal("rename bass->sub missing after documented loop")
	}
	if c, n, ops := cic24State(t, score); c != 1 || n != 1 || len(ops) != 1 {
		t.Fatalf("want exactly one entry/log record: cursor %d entries %d log %d", c, n, len(ops))
	}
}

func TestCIC24a4DocumentedLoopUndoThenStudioSave(t *testing.T) {
	isolateState(t)
	_, handler, score := proposalFixture(t, studioMixerScore)
	dir := filepath.Dir(score)
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	for _, in := range []string{`{"kind":"setparam","entity":"param:bass.level","value":-3}`, `{"kind":"setparam","entity":"param:bass.level","value":-4}`} {
		if d, err := cic24Run(t, score, cic24Envelope(t, dir, in), "--write"); err != nil || !d.OK {
			t.Fatalf("setup: %v %+v", err, d.Error)
		}
	}
	preview, err := cic24Run(t, score, "--undo")
	if err != nil || !preview.OK {
		t.Fatalf("undo preview: %v %+v", err, preview.Error)
	}
	args := []string{"--undo", "--write", "--request-id", cic24c1ID(t), "--revision", preview.RevisionBefore, "--source-revision", preview.SourceRevision, "--generation", preview.Generation}
	cic24FailAt(t, "entry")
	interrupted, _ := cic24Run(t, append([]string{score}, args...)...)
	if interrupted.OK || !interrupted.RecoveryPending {
		t.Fatalf("interrupted undo: %+v", interrupted)
	}
	cur, _ := os.ReadFile(score)
	r := studioCall(t, handler, "/api/intents", edits.Envelope{
		Version: 1, Revision: studioRevision(cur), Author: "user", Session: "studio",
		Intents: []edits.Intent{&edits.SetParam{Entity: "param:bass.level", Value: json.RawMessage(`-5`)}},
	})
	if r.Code != 409 || !strings.Contains(r.Body.String(), `"code":"recovered"`) {
		t.Fatalf("studio save should reconcile and answer recovered: %d %s", r.Code, r.Body.String())
	}
	if c, _, _ := cic24State(t, score); c != 1 {
		t.Fatalf("cursor after studio reconcile = %d, want 1", c)
	}
	cic24a4UndoLoop(t, score, preview, args...)
	if c, n, _ := cic24State(t, score); c != 1 || n != 2 {
		t.Fatalf("documented resend took a second undo step: cursor %d of %d, want 1 of 2", c, n)
	}
}

func TestCIC24a4DocumentedLoopOtherInterruptedFailedReconcile(t *testing.T) {
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	dir, score, parts := undoMultiProject(t)
	mineIntent := `{"kind":"rename","entity":"track:keys","name":"organ"}`
	env, preview := cic24a4Envelope(t, score, dir, mineIntent)
	// cic24Envelope writes intents.json in dir, which the other writer's
	// envelope would overwrite: keep the agent's envelope at its own path.
	mineBytes, err := os.ReadFile(env)
	if err != nil {
		t.Fatal(err)
	}
	env = filepath.Join(dir, "mine.json")
	if err := os.WriteFile(env, mineBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	other := cic24Envelope(t, dir, cic24Rename)
	cic24FailAt(t, "entry")
	otherDoc, _ := cic24Run(t, score, other, "--write")
	if otherDoc.OK || otherDoc.OperationID == "" {
		t.Fatalf("other interrupted write: %+v", otherDoc)
	}
	hdir := filepath.Dir(editlog.HistoryPath(score))
	if err := os.Chmod(hdir, 0o555); err != nil {
		t.Fatal(err)
	}
	m1, _ := cic24Run(t, score, env, "--write")
	_ = os.Chmod(hdir, 0o755)
	if m1.OK || m1.Error == nil || m1.Error.Code != "write" || !m1.RecoveryPending {
		t.Fatalf("my write against failed reconcile: %+v", m1)
	}
	fresh := func() (string, cic24Doc) {
		return cic24a4Envelope(t, score, dir, mineIntent)
	}
	cic24a4ApplyLoop(t, score, env, preview, fresh)
	content := readFileString(t, parts)
	if !strings.Contains(content, "track organ") {
		t.Fatalf("agent batch missing after documented loop: %s", content)
	}
	if !strings.Contains(content, "track sub") {
		t.Fatalf("other writer rename missing: %s", content)
	}
	if strings.Contains(content, "track keys") || strings.Contains(content, "track bass") {
		t.Fatalf("old names remain: %s", content)
	}
	if c, n, _ := cic24State(t, score); c != 2 || n != 2 {
		t.Fatalf("want other's and mine's entries only: cursor %d entries %d", c, n)
	}
	requireValid(t, score)
}

func TestCIC24a4AuxOnlyEditResentAfterTookEffect(t *testing.T) {
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	dir, score, parts := undoMultiProject(t)
	env, preview := cic24a4Envelope(t, score, dir, `{"kind":"rename","entity":"track:keys","name":"organ"}`)
	if preview.RevisionAfter != preview.RevisionBefore {
		t.Fatalf("setup: aux-only edit should not change entry revision: before %s after %s files %v", preview.RevisionBefore, preview.RevisionAfter, preview.Files)
	}
	cic24FailAt(t, "entry")
	first, _ := cic24Run(t, score, env, "--write")
	if first.OK {
		t.Fatalf("interrupted aux edit returned ok: %+v", first)
	}
	cic24a4ApplyLoop(t, score, env, preview, nil)
	if !strings.Contains(readFileString(t, parts), "track organ") {
		t.Fatalf("aux rename missing: %s", readFileString(t, parts))
	}
	if c, n, ops := cic24State(t, score); c != 1 || n != 1 || len(ops) != 1 {
		t.Fatalf("aux edit resent took extra steps: cursor %d entries %d log %d", c, n, len(ops))
	}
}

func TestCIC24a4KilledCommandMidWrite(t *testing.T) {
	if ready := os.Getenv("CIC24A4_KILL_READY"); ready != "" {
		applyFailpoint = func(stage string) error {
			if stage == "entry" {
				_ = os.WriteFile(ready, []byte("ready"), 0o600)
				time.Sleep(time.Minute)
			}
			return nil
		}
		_ = applyCommandWithHooks([]string{os.Getenv("CIC24A4_KILL_SCORE"), os.Getenv("CIC24A4_KILL_ENV"), "--write", "--json"}, io.Discard, nil)
		return
	}
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	dir, score, parts := undoMultiProject(t)
	env, preview := cic24a4Envelope(t, score, dir, cic24Rename)
	ready := filepath.Join(t.TempDir(), "ready")
	t.Setenv("CIC24A4_KILL_READY", ready)
	t.Setenv("CIC24A4_KILL_SCORE", score)
	t.Setenv("CIC24A4_KILL_ENV", env)
	cmd := exec.Command(os.Args[0], "-test.run=^TestCIC24a4KilledCommandMidWrite$", "-test.v")
	cmd.Env = os.Environ()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			t.Fatal("killed helper never reached entry stage")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("killed helper exited cleanly")
	}
	if !cic24Pending(t, score) {
		t.Fatal("killed write left no pending record")
	}
	cic24a4ApplyLoop(t, score, env, preview, nil)
	if !strings.Contains(readFileString(t, parts), "track sub") {
		t.Fatal("killed write's rename missing after documented loop")
	}
	if c, n, ops := cic24State(t, score); c != 1 || n != 1 || len(ops) != 1 {
		t.Fatalf("killed write took extra steps: cursor %d entries %d log %d", c, n, len(ops))
	}
}

func TestCIC24a4PartialRollForwardMessage(t *testing.T) {
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	dir := writeProject(t, map[string]string{
		"cicada.mod":          "project mf\ncicada 2\nentry \"main.cicada\"\nsource \"main.cicada\"\nsource \"parts/tracks.cicada\"\nsource \"zz/scenes.cicada\"\n",
		"main.cicada":         "tempo 120\nfx grit drive {}\npattern riff { a1 . c2 . }\nscene main { bass = riff }\nsong { main alt }\n",
		"parts/tracks.cicada": "track bass acid { insert = grit }\ntrack keys piano {}\nmaster { level = 0dB }\n",
		"zz/scenes.cicada":    "scene alt { bass = riff }\n",
	})
	score := filepath.Join(dir, "main.cicada")
	env := cic24Envelope(t, dir, cic24Rename)
	cic24FailAt(t, "entry")
	if d, _ := cic24Run(t, score, env, "--write"); d.OK {
		t.Fatalf("interrupted write returned ok: %+v", d)
	}
	scenes0 := readFileString(t, filepath.Join(dir, "zz/scenes.cicada"))
	if err := os.Chmod(filepath.Join(dir, "zz"), 0o555); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(filepath.Join(dir, "zz"), 0o755) }()
	d, _ := cic24Run(t, score, env, "--write")
	_ = os.Chmod(filepath.Join(dir, "zz"), 0o755)
	if d.Error == nil {
		t.Fatalf("failed reconcile returned no error: %+v", d)
	}
	msg := d.Error.Message
	if strings.Contains(msg, "(file absent)") || strings.Contains(msg, "nothing was changed") {
		t.Fatalf("false reconcile message: %s", msg)
	}
	if !strings.Contains(msg, "permission denied") || !strings.Contains(msg, "parts/tracks.cicada") {
		t.Fatalf("reconcile message must name the I/O cause and the rolled file: %s", msg)
	}
	if !d.Written || !d.RecoveryPending {
		t.Fatalf("receipt must say written with recovery pending: %+v", d)
	}
	if !strings.Contains(readFileString(t, filepath.Join(dir, "parts/tracks.cicada")), "track sub") {
		t.Fatal("parts was not rolled forward")
	}
	if readFileString(t, filepath.Join(dir, "zz/scenes.cicada")) != scenes0 {
		t.Fatal("zz/scenes.cicada changed despite the failed roll-forward")
	}
}

func TestCIC24a4StudioLockFailureHasCode(t *testing.T) {
	isolateState(t)
	_, handler, score := proposalFixture(t, studioMixerScore)
	lockFileAsDir := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(lockFileAsDir, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", lockFileAsDir)
	before, err := os.ReadFile(score)
	if err != nil {
		t.Fatal(err)
	}
	r := studioCall(t, handler, "/api/intents", edits.Envelope{
		Version: 1, Revision: studioRevision(before), Author: "tester", Session: "cic24a4-lock",
		Intents: []edits.Intent{&edits.SetParam{Entity: "param:bass.level", Value: json.RawMessage(`-3`)}},
	})
	body := r.Body.String()
	if !strings.Contains(body, `"code":"write"`) {
		t.Fatalf("studio lock failure must carry code write: %d %s", r.Code, body)
	}
}

func TestCIC24a4MCPUndoRedoRevision(t *testing.T) {
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	dir, score, _ := undoMultiProject(t)
	if d, err := cic24Run(t, score, cic24Envelope(t, dir, cic24Rename), "--write"); err != nil || !d.OK {
		t.Fatalf("setup: %v %+v", err, d.Error)
	}
	t.Chdir(dir)
	rel := "main.cicada"
	previewRaw, isErr := mcpUndoRedo(json.RawMessage(fmt.Sprintf(`{"score":%q,"write":false}`, rel)), false)
	if isErr {
		t.Fatalf("mcp undo preview refused: %v", previewRaw)
	}
	preview, ok := previewRaw.(applyDocument)
	if !ok || preview.RevisionBefore == "" || preview.RevisionAfter == "" {
		t.Fatalf("mcp undo preview lacks revisions: %+v", previewRaw)
	}
	call := func(revision, source string) (applyDocument, bool) {
		raw, isErr := mcpUndoRedo(json.RawMessage(fmt.Sprintf(`{"score":%q,"write":true,"request_id":%q,"revision":%q,"source_revision":%q,"generation":%q}`, rel, cic24c1ID(t), revision, source, preview.Generation)), false)
		doc, _ := raw.(applyDocument)
		return doc, isErr
	}
	if doc, isErr := call(preview.RevisionAfter, preview.SourceRevision); !isErr || doc.Error == nil || doc.Error.Code != "revision_mismatch" {
		t.Fatalf("mcp undo with stale revision: err=%v doc=%+v", isErr, doc.Error)
	}
	if doc, isErr := call(preview.RevisionBefore, preview.SourceRevision); isErr || !doc.OK {
		t.Fatalf("mcp undo with previewed revisions: err=%v doc=%+v", isErr, doc.Error)
	}
	if doc, isErr := call(preview.RevisionBefore, preview.SourceRevision); !isErr || doc.Error == nil || doc.Error.Code != "revision_mismatch" {
		t.Fatalf("mcp resent undo should refuse revision_mismatch: err=%v doc=%+v", isErr, doc.Error)
	}
	if c, n, _ := cic24State(t, score); c != 0 || n != 1 {
		t.Fatalf("mcp undo/resend cursor %d entries %d, want 0 of 1", c, n)
	}
}

func TestCIC24a4DocsStateOneResendRule(t *testing.T) {
	rule := []string{
		"Give each write a fresh `request_id` and save the full request.",
		"On no reply, `publication_busy`, `recovered`, `read` or `write`, retry unchanged up to three times with backoff.",
		"Count `committed` even after Undo, fix `refused` with a new ID and stop on any unresolved outcome.",
	}
	staleRule := []string{
		"Resend a write that did not return ok unchanged, with the same revision.",
		"Never put a new revision on a resend.",
		"if it equals the revision_after your preview reported, your edit is in",
	}
	docs := map[string]string{"quick start": agentguide.QuickStart}
	for name, path := range map[string]string{"agents.md": "../../docs/manual/agents.md", "editors.md": "../../docs/manual/editors.md"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		docs[name] = string(data)
	}
	for name, text := range docs {
		joined := strings.Join(strings.Fields(text), " ")
		for _, sentence := range rule {
			if !strings.Contains(joined, sentence) {
				t.Fatalf("%s does not state the resend rule %q", name, sentence)
			}
		}
		for _, sentence := range staleRule {
			if strings.Contains(joined, sentence) {
				t.Fatalf("%s still states the old resend rule %q", name, sentence)
			}
			if strings.Contains(joined, "infer success from revision_after") {
				t.Fatalf("%s still keys success on revision_after", name)
			}
		}
	}
	for name, path := range map[string]string{"agents.md": "../../docs/manual/agents.md", "editors.md": "../../docs/manual/editors.md"} {
		data, _ := os.ReadFile(path)
		text := strings.Join(strings.Fields(string(data)), " ")
		if strings.Contains(text, "retry it if still wanted") {
			t.Fatalf("%s still says 'retry it if still wanted' after recovered", name)
		}
		if strings.Contains(text, "Re-read the revision before retrying") || strings.Contains(text, "re-read the score revision before retrying") {
			t.Fatalf("%s still gives the old retry-after-recovered advice", name)
		}
	}
	quickJoined := strings.Join(strings.Fields(agentguide.QuickStart), " ")
	if strings.Contains(quickJoined, "recovered.operation_id") {
		t.Fatal("quick start still keys the recovery decision on operation_id")
	}
}
