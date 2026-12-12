package editlog

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func cic24b2TwoScores(t *testing.T) (root, a, b string, m0, m1 []byte) {
	t.Helper()
	root = t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "cicada.mod"), []byte("project p\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"a", "b"} {
		if err := os.MkdirAll(filepath.Join(root, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	a = filepath.Join(root, "a", "x.cicada")
	b = filepath.Join(root, "b", "y.cicada")
	m0, m1 = []byte("m0\n"), []byte("m1\n")
	if err := os.WriteFile(a, m0, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, m0, 0o644); err != nil {
		t.Fatal(err)
	}
	return root, a, b, m0, m1
}

func cic24b2Record(m0, m1 []byte) Record {
	return Record{Revision: revisionHex(m1), Parent: revisionHex(m0), At: time.Now().UTC()}
}

// Finding 2: crash after the generation advance (and pointer clear) but
// before the per-score pending file is removed; a sibling then commits.
func TestCIC24b2CrashAfterPointerClearThenSiblingWrite(t *testing.T) {
	_, a, b, m0, m1 := cic24b2TwoScores(t)
	tx, err := BeginApplyTransactionWithRequest(a, m0, m1, nil, "e", "cli", "", time.Now().UTC(), cic24b2Record(m0, m1), cic24bRequest(1, ""))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a, m1, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := FinalizeHistory(a, tx); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendTransactionLog(a, tx); err != nil {
		t.Fatal(err)
	}
	if err := WriteTransactionReceipt(a, tx); err != nil {
		t.Fatal(err)
	}
	if err := AdvanceTransactionGeneration(a, tx); err != nil {
		t.Fatal(err)
	}
	// Crash here: the per-score pending file was never removed, but the
	// generation advance and pointer clear are one atomic write.
	pub, _, err := LoadPublication(a)
	if err != nil {
		t.Fatal(err)
	}
	if pub.Pending != nil || pub.Generation != "1" || pub.LastOperationID != tx.ID || pub.LastGenerationAfter != "1" {
		t.Fatalf("publication after advance: %+v (tx %s)", pub, tx.ID)
	}
	if !cic24PendingExists(a) {
		t.Fatal("probe setup: pending record should have survived the crash")
	}
	// Sibling reconcile settles the origin score before B writes.
	rec, err := ReconcileProjectPending(b)
	if err != nil {
		t.Fatalf("sibling reconcile from b: %v", err)
	}
	if rec.Outcome != "completed" || rec.OperationID != tx.ID {
		t.Fatalf("sibling reconcile outcome: %+v (tx %s)", rec, tx.ID)
	}
	if cic24PendingExists(a) {
		t.Fatal("sibling reconcile left A pending")
	}
	tx2, err := BeginApplyTransactionWithRequest(b, m0, m1, nil, "e", "cli", "", time.Now().UTC(), cic24b2Record(m0, m1), cic24bRequest(2, ""))
	if err != nil {
		t.Fatal(err)
	}
	if tx2.GenerationBefore != "1" || tx2.GenerationAfter != "2" {
		t.Fatalf("sibling tx generations: %+v", tx2)
	}
	if err := os.WriteFile(b, m1, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CompleteTransaction(b, tx2); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		rec, err = ReconcileProjectPending(a)
		if err != nil {
			t.Fatalf("reconcile A attempt %d: %v", i+1, err)
		}
		if rec.Outcome != "" {
			t.Fatalf("reconcile A attempt %d outcome %+v, want none pending", i+1, rec)
		}
	}
	if g := cic24bGeneration(t, a); g != "2" {
		t.Fatalf("generation after B commit = %s, want 2", g)
	}
}

// Finding 2 variant: A reconciles only after the sibling already
// committed (generation moved past A's recorded advance).
func TestCIC24b2OrphanReconcilesAfterSiblingCommit(t *testing.T) {
	_, a, b, m0, m1 := cic24b2TwoScores(t)
	tx, err := BeginApplyTransactionWithRequest(a, m0, m1, nil, "e", "cli", "", time.Now().UTC(), cic24b2Record(m0, m1), cic24bRequest(11, ""))
	if err != nil {
		t.Fatal(err)
	}
	// Capture the pending record bytes: restoring them after a full
	// finalize recreates the old crash window (generation advanced,
	// pointer cleared, per-score record still present).
	pendingBytes, err := os.ReadFile(PendingPath(a))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a, m1, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := FinalizeTransaction(a, tx); err != nil {
		t.Fatal(err)
	}
	if cic24PendingExists(a) {
		t.Fatal("finalize should have cleared pending")
	}
	if err := os.WriteFile(PendingPath(a), pendingBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	// B commits without ever reconciling A (its own steps only).
	txB, err := BeginApplyTransactionWithRequest(b, m0, m1, nil, "e", "cli", "", time.Now().UTC(), cic24b2Record(m0, m1), cic24bRequest(12, "1"))
	if err != nil {
		t.Fatalf("begin B: %v", err)
	}
	if err := os.WriteFile(b, m1, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := FinalizeTransaction(b, txB); err != nil {
		t.Fatal(err)
	}
	if g := cic24bGeneration(t, a); g != "2" {
		t.Fatalf("generation after B = %s, want 2", g)
	}
	// A's orphaned record now reconciles: its generation step already
	// happened (its receipt is stored and the generation moved past).
	rec, err := ReconcileProjectPending(a)
	if err != nil {
		t.Fatalf("orphan reconcile after sibling commit: %v", err)
	}
	if rec.Outcome != "completed" || rec.OperationID != tx.ID {
		t.Fatalf("orphan reconcile outcome %+v (tx %s)", rec, tx.ID)
	}
	if cic24PendingExists(a) {
		t.Fatal("orphan pending record survived")
	}
	if g := cic24bGeneration(t, a); g != "2" {
		t.Fatalf("generation after orphan reconcile = %s, want 2", g)
	}
	if n := len(cic24LogCount(t, a)); n != 1 {
		t.Fatalf("A audit records = %d, want 1", n)
	}
}

// Finding 3: a second Begin*WithRequest must refuse while the pointer
// names another pending operation; no double generation advance.
func TestCIC24b2PointerNamesOtherRefusesBegin(t *testing.T) {
	_, a, b, m0, m1 := cic24b2TwoScores(t)
	txA, err := BeginApplyTransactionWithRequest(a, m0, m1, nil, "e", "cli", "", time.Now().UTC(), cic24b2Record(m0, m1), cic24bRequest(21, ""))
	if err != nil {
		t.Fatal(err)
	}
	_, err = BeginApplyTransactionWithRequest(b, m0, m1, nil, "e", "cli", "", time.Now().UTC(), cic24b2Record(m0, m1), cic24bRequest(22, ""))
	if err == nil {
		t.Fatal("second Begin against the same generation succeeded while A was pending")
	}
	var amb *AmbiguousRecoveryError
	if !errors.As(err, &amb) || amb.Code() != "recovery_conflict" {
		t.Fatalf("second Begin err = %T %v, want AmbiguousRecoveryError recovery_conflict", err, err)
	}
	pub, _, _ := LoadPublication(a)
	if pub.Pending == nil || pub.Pending.OperationID != txA.ID {
		t.Fatalf("pointer after refused begin: %+v (A=%s)", pub.Pending, txA.ID)
	}
	if cic24PendingExists(b) {
		t.Fatal("refused begin left a pending record for B")
	}
	if err := os.WriteFile(a, m1, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CompleteTransaction(a, txA); err != nil {
		t.Fatal(err)
	}
	txB, err := BeginApplyTransactionWithRequest(b, m0, m1, nil, "e", "cli", "", time.Now().UTC(), cic24b2Record(m0, m1), cic24bRequest(22, "1"))
	if err != nil {
		t.Fatalf("begin B after A committed: %v", err)
	}
	if err := os.WriteFile(b, m1, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CompleteTransaction(b, txB); err != nil {
		t.Fatal(err)
	}
	if g := cic24bGeneration(t, a); g != "2" {
		t.Fatalf("generation after two commits = %s, want 2", g)
	}
}

// Finding 4: one finalization entry point; ClearPendingTransaction
// refuses a request transaction without a receipt; failpoint names
// say their position.
func TestCIC24b2FinalizeTransactionOneEntryPoint(t *testing.T) {
	score, _, m0, m1, _, _ := cic24Project(t)
	tx, err := BeginApplyTransactionWithRequest(score, m0, m1, nil, "e", "cli", "", time.Now().UTC(), cic24b2Record(m0, m1), cic24bRequest(31, "0"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(score, m1, 0o644); err != nil {
		t.Fatal(err)
	}
	// The old cmd-style sequence must now refuse at the clear.
	if err := FinalizeHistory(score, tx); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendTransactionLog(score, tx); err != nil {
		t.Fatal(err)
	}
	err = ClearPendingTransaction(score, tx)
	if err == nil {
		t.Fatal("ClearPendingTransaction cleared a request transaction with no receipt")
	}
	var amb *AmbiguousRecoveryError
	if !errors.As(err, &amb) || amb.Code() != "recovery_conflict" {
		t.Fatalf("clear refusal = %T %v, want recovery_conflict", err, err)
	}
	if !cic24PendingExists(score) {
		t.Fatal("refused clear removed the pending record")
	}
	out, err := FinalizeTransaction(score, tx)
	if err != nil {
		t.Fatalf("FinalizeTransaction: %v", err)
	}
	if out.History != FinalizeStepAlreadyDone || out.Log != FinalizeStepAlreadyDone || out.Receipt != FinalizeStepDone || out.Generation != FinalizeStepDone {
		t.Fatalf("finalize outcome: %+v", out)
	}
	if !out.PendingCleared {
		t.Fatalf("finalize outcome pending cleared = false: %+v", out)
	}
	if cic24PendingExists(score) {
		t.Fatal("finalize left pending record")
	}
	if g := cic24bGeneration(t, score); g != "1" {
		t.Fatalf("generation = %s, want 1", g)
	}
	// Repeating is all already-done and changes nothing.
	out, err = FinalizeTransaction(score, tx)
	if err != nil {
		t.Fatalf("second finalize: %v", err)
	}
	if out.History != FinalizeStepAlreadyDone || out.Log != FinalizeStepAlreadyDone || out.Receipt != FinalizeStepAlreadyDone || out.Generation != FinalizeStepAlreadyDone {
		t.Fatalf("second finalize outcome: %+v", out)
	}
	if n := len(cic24LogCount(t, score)); n != 1 {
		t.Fatalf("audit records = %d, want 1", n)
	}
}

func TestCIC24b2FinalizeFailpointsSayPosition(t *testing.T) {
	for _, stage := range []string{"before-history", "before-log", "before-receipt", "before-generation"} {
		t.Run(stage, func(t *testing.T) {
			score, _, m0, m1, _, _ := cic24Project(t)
			tx, err := BeginApplyTransactionWithRequest(score, m0, m1, nil, "e", "cli", "", time.Now().UTC(), cic24b2Record(m0, m1), cic24bRequest(32, "0"))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(score, m1, 0o644); err != nil {
				t.Fatal(err)
			}
			cic24bFailAt(t, stage)
			if _, err := FinalizeTransaction(score, tx); err == nil {
				t.Fatalf("finalize succeeded at failpoint %s", stage)
			}
			if !cic24PendingExists(score) {
				t.Fatal("interrupted finalize discarded its pending record")
			}
			cic24bClearFailpoint()
			if _, err := FinalizeTransaction(score, tx); err != nil {
				t.Fatalf("finalize after recovery: %v", err)
			}
			out, err := ReconcilePending(score)
			if err != nil || out != "" {
				t.Fatalf("reconcile after finalize = %q, %v", out, err)
			}
			if g := cic24bGeneration(t, score); g != "1" {
				t.Fatalf("generation = %s, want 1", g)
			}
			if n := len(cic24LogCount(t, score)); n != 1 {
				t.Fatalf("audit records = %d, want 1", n)
			}
			if lookup, err := LookupRequest(score, cic24bID(32), cic24bHash(132)); err != nil || lookup.Kind != RequestReplay {
				t.Fatalf("receipt: %+v %v", lookup, err)
			}
		})
	}
}

// Finding 4: the rollback discard is a separate function that proves
// every file is at its before revision.
func TestCIC24b2DiscardRequestTransactionRequiresBeforeFiles(t *testing.T) {
	score, _, m0, m1, _, _ := cic24Project(t)
	tx, err := BeginApplyTransactionWithRequest(score, m0, m1, nil, "e", "cli", "", time.Now().UTC(), cic24b2Record(m0, m1), cic24bRequest(33, "0"))
	if err != nil {
		t.Fatal(err)
	}
	// Files still at before: discard works and writes no receipt.
	if err := DiscardRequestTransaction(score, tx); err != nil {
		t.Fatalf("discard at before: %v", err)
	}
	if cic24PendingExists(score) {
		t.Fatal("discard left pending record")
	}
	tx2, err := BeginApplyTransactionWithRequest(score, m0, m1, nil, "e", "cli", "", time.Now().UTC(), cic24b2Record(m0, m1), cic24bRequest(34, "0"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(score, m1, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := DiscardRequestTransaction(score, tx2); err == nil {
		t.Fatal("discard with the file at its after revision succeeded")
	}
	if !cic24PendingExists(score) {
		t.Fatal("refused discard removed the pending record")
	}
	if _, err := FinalizeTransaction(score, tx2); err != nil {
		t.Fatal(err)
	}
}

// Finding 5: an interrupted unchanged write is not judged by the
// entry score's bytes.
func TestCIC24b2UnchangedRecoveryAfterHandEdit(t *testing.T) {
	score, _, m0, _, _, _ := cic24Project(t)
	req := cic24bRequest(41, "")
	req.Outcome = RequestOutcomeUnchanged
	if req.GenerationBefore != "" {
		t.Fatal("setup")
	}
	tx, err := BeginUnchangedTransaction(score, m0, nil, req)
	if err != nil {
		t.Fatal(err)
	}
	_ = tx
	if err := os.WriteFile(score, []byte("hand edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		out, err := ReconcileProjectPending(score)
		if err != nil {
			t.Fatalf("reconcile %d: %v", i+1, err)
		}
		if i == 0 && out.Outcome != "completed" {
			t.Fatalf("first reconcile outcome %+v, want completed", out)
		}
		if i == 1 && out.Outcome != "" {
			t.Fatalf("second reconcile outcome %+v, want none", out)
		}
	}
	if cic24PendingExists(score) {
		t.Fatal("unchanged pending record survived recovery")
	}
	if lookup, err := LookupRequest(score, cic24bID(41), cic24bHash(141)); err != nil || lookup.Kind != RequestReplay || lookup.Receipt.Outcome != RequestOutcomeUnchanged {
		t.Fatalf("unchanged receipt: %+v %v", lookup, err)
	}
	if data, _ := os.ReadFile(score); string(data) != "hand edit\n" {
		t.Fatalf("recovery overwrote the hand edit: %q", data)
	}
	if g := cic24bGeneration(t, score); g != "0" {
		t.Fatalf("generation = %s, want 0", g)
	}
}

// Finding 6: discarding a refused request write in a fresh project
// leaves no publication.json (and no .cicada folder) behind.
func TestCIC24b2DiscardLeavesNoPublicationJSON(t *testing.T) {
	for _, useRequestDiscard := range []bool{true, false} {
		dir := t.TempDir()
		s := filepath.Join(dir, "main.cicada")
		m0, m1 := []byte("m0\n"), []byte("m1\n")
		if err := os.WriteFile(s, m0, 0o644); err != nil {
			t.Fatal(err)
		}
		tx, err := BeginApplyTransactionWithRequest(s, m0, m1, nil, "e", "cli", "", time.Now().UTC(), cic24b2Record(m0, m1), cic24bRequest(51, ""))
		if err != nil {
			t.Fatal(err)
		}
		if useRequestDiscard {
			err = DiscardRequestTransaction(s, tx)
		} else {
			err = DiscardPendingTransaction(s, tx)
		}
		if err != nil {
			t.Fatalf("discard (requestDiscard=%v): %v", useRequestDiscard, err)
		}
		if _, statErr := os.Stat(filepath.Join(dir, ".cicada", "publication.json")); !os.IsNotExist(statErr) {
			t.Fatalf("discard left .cicada/publication.json (stat err=%v)", statErr)
		}
		if _, statErr := os.Stat(filepath.Join(dir, ".cicada")); !os.IsNotExist(statErr) {
			ents, _ := os.ReadDir(filepath.Join(dir, ".cicada"))
			var names []string
			for _, e := range ents {
				names = append(names, e.Name())
			}
			t.Fatalf("discard left .cicada folder containing %v", names)
		}
	}
}

// Finding 7: a stale generation at Begin is a typed revision_mismatch
// and leaves no snapshots behind.
func TestCIC24b2StaleGenerationTypedAndNoSnapshots(t *testing.T) {
	_, a, _, m0, m1 := cic24b2TwoScores(t)
	if err := AdvanceGeneration(a, "0", "1"); err != nil {
		t.Fatal(err)
	}
	_, err := BeginApplyTransactionWithRequest(a, m0, m1, nil, "e", "cli", "", time.Now().UTC(), cic24b2Record(m0, m1), cic24bRequest(61, "0"))
	if err == nil {
		t.Fatal("begin with stale generation succeeded")
	}
	var mismatch *GenerationMismatchError
	if !errors.As(err, &mismatch) {
		t.Fatalf("stale generation err = %T %v, want GenerationMismatchError", err, err)
	}
	if mismatch.Code() != "revision_mismatch" || mismatch.Current != "1" || mismatch.Expected != "0" {
		t.Fatalf("mismatch = %+v code %s", mismatch, mismatch.Code())
	}
	snaps, _ := os.ReadDir(filepath.Join(filepath.Dir(a), ".cicada", "snapshots"))
	if len(snaps) != 0 {
		t.Fatalf("refused begin left %d snapshot files", len(snaps))
	}
	if cic24PendingExists(a) {
		t.Fatal("refused begin left a pending record")
	}
	// AdvanceGeneration's neither-before-nor-after refusal is typed too.
	err = AdvanceGeneration(a, "0", "2")
	if !errors.As(err, &mismatch) {
		t.Fatalf("advance mismatch err = %T %v, want GenerationMismatchError", err, err)
	}
}

// Finding 8: LookupRequest requires a valid hash and returns a zero
// Kind with every error.
func TestCIC24b2LookupRequestRequiresHash(t *testing.T) {
	score, _, _, _, _, _ := cic24Project(t)
	rec := RequestReceipt{RequestID: cic24bID(71), RequestHash: cic24bHash(171), Outcome: RequestOutcomeCommitted, Receipt: json.RawMessage(`{"ok":true}`)}
	if err := WriteRequestReceipt(score, rec); err != nil {
		t.Fatal(err)
	}
	lookup, err := LookupRequest(score, cic24bID(71), "")
	if err == nil || lookup.Kind != "" {
		t.Fatalf("empty-hash lookup = %+v, err %v; want zero Kind with error", lookup, err)
	}
	lookup, err = LookupRequest(score, cic24bID(71), "not-hex")
	if err == nil || lookup.Kind != "" {
		t.Fatalf("malformed-hash lookup = %+v, err %v; want zero Kind with error", lookup, err)
	}
	lookup, err = LookupRequest(score, "bogus", cic24bHash(171))
	if err == nil || lookup.Kind != "" {
		t.Fatalf("malformed-id lookup = %+v, err %v; want zero Kind with error", lookup, err)
	}
	lookup, err = LookupRequest(score, cic24bID(71), cic24bHash(999))
	if err != nil || lookup.Kind != RequestConflict {
		t.Fatalf("conflict lookup = %+v, %v", lookup, err)
	}
	lookup, err = LookupRequest(score, cic24bID(71), cic24bHash(171))
	if err != nil || lookup.Kind != RequestReplay {
		t.Fatalf("replay lookup = %+v, %v", lookup, err)
	}
}

// Finding 1 probe entry point (see TestCIC24b2LockDirUnmappedUID).
func TestCIC24b2LockDirUnmappedUIDProbe(t *testing.T) {
	if os.Getenv("CIC24B2_LOCKPROBE") != "1" {
		return
	}
	dir, err := defaultPublicationLockDir()
	fmt.Printf("LOCKDIR:%s ERR:%v UID:%d\n", dir, err, os.Getuid())
	os.Exit(0)
}

// Finding 1: under CGO_ENABLED=0 with an unmapped uid the lock folder
// is the per-uid folder for every HOME/USER combination.
func TestCIC24b2LockDirUnmappedUID(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("unshare probe is linux-only")
	}
	unshare, err := exec.LookPath("unshare")
	if err != nil {
		t.Skipf("unshare unavailable: %v", err)
	}
	bin, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Skip(err)
	}
	run := func(home, usr string) string {
		cmd := exec.Command(unshare, "--user", "--map-user=54321", "--map-group=54321", bin, "-test.run", "^TestCIC24b2LockDirUnmappedUIDProbe$", "-test.v")
		cmd.Env = append(os.Environ(), "CIC24B2_LOCKPROBE=1", "HOME="+home, "USER="+usr)
		// The test binary must not consult the env override for its
		// lock dir in this probe.
		cmd.Env = append(cmd.Env, "CICADA_PUBLICATION_LOCK_DIR=")
		out, runErr := cmd.CombinedOutput()
		text := string(out)
		for _, line := range strings.Split(text, "\n") {
			if strings.HasPrefix(line, "LOCKDIR:") {
				return strings.TrimSpace(strings.TrimPrefix(line, "LOCKDIR:"))
			}
		}
		if runErr != nil && (strings.Contains(text, "operation not permitted") || strings.Contains(text, "unshare:")) {
			t.Skipf("user namespaces unavailable: %v\n%s", runErr, text)
		}
		t.Fatalf("unshare probe (HOME=%s USER=%s): %v\n%s", home, usr, runErr, text)
		return ""
	}
	want := "/tmp/cicada-locks-54321/.cache/cicada/locks"
	first := run("/srv/a", "alice")
	second := run("/srv/b", "bob")
	third := run("/srv/a", "")
	for _, got := range []string{first, second, third} {
		if !strings.HasPrefix(got, want+" ") && !strings.HasPrefix(got, want+"\t") && got != want && !strings.Contains(got, "ERR:<nil>") {
			t.Fatalf("unmapped-uid lock dir = %q, want %q", got, want)
		}
		if !strings.Contains(got, want) {
			t.Fatalf("unmapped-uid lock dir = %q, want containing %q", got, want)
		}
		if strings.Contains(got, "/srv/") {
			t.Fatalf("unmapped-uid lock dir depends on HOME: %q", got)
		}
	}
}

// Finding 10: a per-uid fallback folder that is not a real 0700 folder
// owned by this uid is refused by name; a correct one is created 0700.
func TestCIC24b2FallbackLockFolderValidated(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "js" || runtime.GOOS == "wasip1" {
		t.Skip("unix fallback folder")
	}
	uid := strconv.Itoa(os.Getuid())
	fallback := filepath.Join("/tmp", "cicada-locks-"+uid)
	_, statErr := os.Stat(fallback)
	created := os.IsNotExist(statErr)
	if created {
		if err := os.MkdirAll(fallback, 0o777); err != nil {
			t.Skipf("cannot prepare fallback folder probe: %v", err)
		}
		if err := os.Chmod(fallback, 0o777); err != nil {
			t.Fatal(err)
		}
	} else {
		if err := os.Chmod(fallback, 0o777); err != nil {
			t.Skipf("cannot prepare fallback folder probe: %v", err)
		}
	}
	defer func() {
		if created {
			_ = os.RemoveAll(fallback)
		} else {
			_ = os.Chmod(fallback, 0o700)
		}
	}()
	restorePasswd := passwdFilePath
	defer func() { passwdFilePath = restorePasswd }()
	passwdFilePath = filepath.Join(t.TempDir(), "no-passwd-file")
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", "")
	score := filepath.Join(t.TempDir(), "main.cicada")
	if _, err := AcquirePublicationLock(score); err == nil || !strings.Contains(err.Error(), fallback) {
		t.Fatalf("acquire with 0777 fallback err = %v, want refusal naming %s", err, fallback)
	}
	// Fix the mode: acquisition succeeds and every component is 0700.
	if err := os.Chmod(fallback, 0o700); err != nil {
		t.Fatal(err)
	}
	lock, err := AcquirePublicationLock(score)
	if err != nil {
		t.Fatalf("acquire with 0700 fallback: %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{fallback, filepath.Join(fallback, ".cache"), filepath.Join(fallback, ".cache", "cicada"), filepath.Join(fallback, ".cache", "cicada", "locks")} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("fallback component %s: %v", dir, err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Fatalf("fallback component %s mode = %o, want 700", dir, info.Mode().Perm())
		}
	}
	// A symlinked lock file is refused (O_NOFOLLOW), not followed.
	lockPath := filepath.Join(fallback, ".cache", "cicada", "locks", PublicationLockName(canonicalProjectRoot(score)))
	if err := os.Remove(lockPath); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, lockPath); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(lockPath)
	if _, err := AcquirePublicationLock(score); err == nil {
		t.Fatal("acquire followed a symlinked lock file")
	}
}
