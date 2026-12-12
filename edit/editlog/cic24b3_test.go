package editlog

import (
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

// Finding 1: an unchanged write whose record exists with no pointer,
// followed by a sibling commit, must still reconcile (twice), must
// not advance or claim the generation, and must not strand score a.
func TestCIC24b3UnchangedOrphanAfterSiblingCommit(t *testing.T) {
	_, a, b, m0, m1 := cic24b2TwoScores(t)
	req := cic24bRequest(1, "")
	req.Outcome = RequestOutcomeUnchanged
	tx, err := BeginUnchangedTransaction(a, m0, nil, req)
	if err != nil {
		t.Fatal(err)
	}
	// Crash between writing the record and writing its pointer.
	if err := os.Remove(PublicationPath(a)); err != nil {
		t.Fatal(err)
	}
	// Sibling commit on b moves the generation 0 -> 1.
	if _, err := ReconcileProjectPending(b); err != nil {
		t.Fatal(err)
	}
	sib, err := BeginApplyTransactionWithRequest(b, m0, m1, nil, "e", "cli", "", time.Now().UTC(), cic24b2Record(m0, m1), cic24bRequest(2, ""))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, m1, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := FinalizeTransaction(b, sib); err != nil {
		t.Fatal(err)
	}
	if g := cic24bGeneration(t, a); g != "1" {
		t.Fatalf("generation after sibling = %s, want 1", g)
	}
	// Reconcile a twice: first completes the unchanged write, second is a no-op.
	for i := 0; i < 2; i++ {
		rec, err := ReconcileProjectPending(a)
		if err != nil {
			t.Fatalf("reconcile a #%d: %T %v", i+1, err, err)
		}
		if i == 0 && (rec.Outcome != "completed" || rec.OperationID != tx.ID) {
			t.Fatalf("first reconcile = %+v (tx %s)", rec, tx.ID)
		}
		if i == 1 && rec.Outcome != "" {
			t.Fatalf("second reconcile = %+v, want none", rec)
		}
	}
	if cic24PendingExists(a) {
		t.Fatal("unchanged orphan pending record survived")
	}
	l, err := LookupRequest(a, tx.RequestID, tx.RequestHash)
	if err != nil || l.Kind != RequestReplay || l.Receipt.Outcome != RequestOutcomeUnchanged {
		t.Fatalf("unchanged receipt lookup = %+v, %v", l, err)
	}
	// The unchanged write never overwrote the sibling's generation evidence.
	pub, _, err := LoadPublication(a)
	if err != nil {
		t.Fatal(err)
	}
	if pub.Generation != "1" || pub.LastOperationID != sib.ID || pub.LastGenerationAfter != "1" || pub.Pending != nil {
		t.Fatalf("publication after unchanged reconcile = %+v (sibling %s)", pub, sib.ID)
	}
	// Score a is not stuck: a new write begins at generation 1.
	tx2, err := BeginApplyTransactionWithRequest(a, m0, m1, nil, "e", "cli", "", time.Now().UTC(), cic24b2Record(m0, m1), cic24bRequest(3, ""))
	if err != nil {
		t.Fatalf("begin on a after unchanged orphan reconcile: %v", err)
	}
	if tx2.GenerationBefore != "1" || tx2.GenerationAfter != "2" {
		t.Fatalf("tx2 generations = %q -> %q, want 1 -> 2", tx2.GenerationBefore, tx2.GenerationAfter)
	}
	if err := DiscardRequestTransaction(a, tx2); err != nil {
		t.Fatal(err)
	}
}

// Finding 2: discard must refuse once any finalization step (history,
// log, receipt) has recorded the operation, even when the caller has
// rolled every file back to its before revision.
func TestCIC24b3DiscardAfterPartialFinalize(t *testing.T) {
	for _, stage := range []string{"before-log", "before-receipt", "before-generation"} {
		t.Run(stage, func(t *testing.T) {
			_, a, _, m0, m1 := cic24b2TwoScores(t)
			tx, err := BeginApplyTransactionWithRequest(a, m0, m1, nil, "e", "cli", "", time.Now().UTC(), cic24b2Record(m0, m1), cic24bRequest(1, ""))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(a, m1, 0o644); err != nil {
				t.Fatal(err)
			}
			cic24bFailAt(t, stage)
			if _, err := FinalizeTransaction(a, tx); err == nil {
				t.Fatalf("failpoint %s did not fire", stage)
			}
			cic24bClearFailpoint()
			if err := os.WriteFile(a, m0, 0o644); err != nil { // caller rolls back
				t.Fatal(err)
			}
			err = DiscardRequestTransaction(a, tx)
			var amb *AmbiguousRecoveryError
			if !errors.As(err, &amb) {
				t.Fatalf("discard after %s partial finalize = %v, want AmbiguousRecoveryError", stage, err)
			}
			if !cic24PendingExists(a) {
				t.Fatal("refused discard removed the pending record")
			}
			// DiscardPendingTransaction applies the same guard.
			if err := DiscardPendingTransaction(a, tx); !errors.As(err, &amb) {
				t.Fatalf("DiscardPendingTransaction after %s = %v, want AmbiguousRecoveryError", stage, err)
			}
			if !cic24PendingExists(a) {
				t.Fatal("refused pending discard removed the pending record")
			}
		})
	}
}

// Finding 3: one ReconcileProjectPending call that settles two
// operations reports every settled operation, not only the first.
func TestCIC24b3ReconcileReportsEverySettledOperation(t *testing.T) {
	_, a, b, m0, m1 := cic24b2TwoScores(t)
	// Legacy (pre-request) publication on b: published, crashed before history.
	txB, err := BeginApplyTransaction(b, m0, m1, nil, "e", "cli", "", time.Now().UTC(), cic24b2Record(m0, m1))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, m1, 0o644); err != nil {
		t.Fatal(err)
	}
	// Request publication on a: published, crashed before history.
	txA, err := BeginApplyTransactionWithRequest(a, m0, m1, nil, "e", "cli", "", time.Now().UTC(), cic24b2Record(m0, m1), cic24bRequest(1, ""))
	if err != nil {
		t.Fatalf("begin A: %v", err)
	}
	if err := os.WriteFile(a, m1, 0o644); err != nil {
		t.Fatal(err)
	}
	rec, err := ReconcileProjectPending(b)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Outcome != "completed" {
		t.Fatalf("reconcile outcome = %+v, want completed", rec)
	}
	if len(rec.Settled) != 2 {
		t.Fatalf("settled operations = %+v (primary %+v), want both %s and %s", rec.Settled, rec, txA.ID, txB.ID)
	}
	seen := map[string]bool{}
	for _, s := range rec.Settled {
		if s.Outcome != "completed" {
			t.Errorf("settled entry %+v, want completed", s)
		}
		seen[s.OperationID] = true
	}
	if !seen[txA.ID] || !seen[txB.ID] {
		t.Fatalf("settled = %+v, want operations %s and %s", rec.Settled, txA.ID, txB.ID)
	}
	if rec.OperationID != rec.Settled[0].OperationID {
		t.Fatalf("primary operation %s is not the first settled %s", rec.OperationID, rec.Settled[0].OperationID)
	}
	if cic24PendingExists(a) || cic24PendingExists(b) {
		t.Fatalf("pending left a=%v b=%v", cic24PendingExists(a), cic24PendingExists(b))
	}
	if h := cic24History(t, a); len(h.Entries) != 1 {
		t.Fatalf("history A entries = %d, want 1", len(h.Entries))
	}
	if h := cic24History(t, b); len(h.Entries) != 1 {
		t.Fatalf("history B entries = %d, want 1", len(h.Entries))
	}
}

// Finding 5: Begin*WithRequest refuses a request_id that already has
// a terminal receipt: a replay error for the same hash, a conflict
// error for a different hash, and no second generation advance.
func TestCIC24b3BeginReusesCommittedRequestID(t *testing.T) {
	_, a, b, m0, m1 := cic24b2TwoScores(t)
	tx, err := BeginApplyTransactionWithRequest(a, m0, m1, nil, "e", "cli", "", time.Now().UTC(), cic24b2Record(m0, m1), cic24bRequest(1, "0"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a, m1, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := FinalizeTransaction(a, tx); err != nil {
		t.Fatal(err)
	}
	if g := cic24bGeneration(t, a); g != "1" {
		t.Fatalf("generation after commit = %s, want 1", g)
	}
	// Same id + hash + receipt on score b: replay refusal, even with a
	// stale explicit generation_before.
	_, err = BeginApplyTransactionWithRequest(b, m0, m1, nil, "e", "cli", "", time.Now().UTC(), cic24b2Record(m0, m1), cic24bRequest(1, "0"))
	var replay *RequestReplayError
	if !errors.As(err, &replay) {
		t.Fatalf("begin reusing committed request_id = %T %v, want *RequestReplayError", err, err)
	}
	if replay.Code() == "" || replay.RequestID != cic24bID(1) || string(replay.Receipt) == "" {
		t.Fatalf("replay error = %+v code %q", replay, replay.Code())
	}
	if cic24PendingExists(b) {
		t.Fatal("refused begin left a pending record on b")
	}
	if g := cic24bGeneration(t, a); g != "1" {
		t.Fatalf("generation after reused begin = %s, want 1", g)
	}
	// Same id, different hash: conflict refusal.
	other := cic24bRequest(1, "")
	other.RequestHash = cic24bHash(999)
	_, err = BeginApplyTransactionWithRequest(b, m0, m1, nil, "e", "cli", "", time.Now().UTC(), cic24b2Record(m0, m1), other)
	var conflict *RequestConflictError
	if !errors.As(err, &conflict) || conflict.Code() != "request_id_conflict" {
		t.Fatalf("begin reusing request_id with other hash = %T %v, want *RequestConflictError", err, err)
	}
	// Unchanged reuse: a committed unchanged request_id cannot begin again.
	ureq := cic24bRequest(5, "")
	ureq.Outcome = RequestOutcomeUnchanged
	utx, err := BeginUnchangedTransaction(b, m0, nil, ureq)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := FinalizeTransaction(b, utx); err != nil {
		t.Fatal(err)
	}
	_, err = BeginUnchangedTransaction(b, m0, nil, ureq)
	if !errors.As(err, &replay) {
		t.Fatalf("begin unchanged reusing committed request_id = %T %v, want *RequestReplayError", err, err)
	}
	// A corrupt registry record is refused, never treated as absent.
	badPath := RequestPath(b, cic24bID(7))
	if err := os.MkdirAll(filepath.Dir(badPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(badPath, []byte("torn"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = BeginApplyTransactionWithRequest(b, m0, m1, nil, "e", "cli", "", time.Now().UTC(), cic24b2Record(m0, m1), cic24bRequest(7, ""))
	var corrupt *CorruptRequestError
	if !errors.As(err, &corrupt) {
		t.Fatalf("begin with corrupt receipt = %T %v, want *CorruptRequestError", err, err)
	}
}

func cic24b3PasswdFile(t *testing.T, home string) string {
	t.Helper()
	uid := os.Getuid()
	path := filepath.Join(t.TempDir(), "passwd")
	line := fmt.Sprintf("cicada:x:%d:%d::%s:/bin/sh\n", uid, uid, home)
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func cic24b3SkipNonUnix(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" || runtime.GOOS == "wasip1" {
		t.Skip("unix passwd lock home")
	}
}

// Finding 4: an unreadable passwd file always yields the per-uid
// fallback, whatever HOME/USER say (no LookupId, no environment).
func TestCIC24b3LockHomeUnreadablePasswdUsesFallback(t *testing.T) {
	cic24b3SkipNonUnix(t)
	restore := passwdFilePath
	defer func() { passwdFilePath = restore }()
	passwdFilePath = filepath.Join(t.TempDir(), "no-passwd-file")
	want := filepath.Join("/tmp", "cicada-locks-"+strconv.Itoa(os.Getuid()))
	for _, env := range [][2]string{{"/srv/a", "alice"}, {"/srv/b", "bob"}, {"", ""}, {"/root", "root"}} {
		t.Setenv("HOME", env[0])
		t.Setenv("USER", env[1])
		home, err := platformPublicationLockHomeDir()
		if err != nil || home != want {
			t.Fatalf("HOME=%q USER=%q: lock home = %q, %v; want fallback %q", env[0], env[1], home, err, want)
		}
	}
}

// Finding 6 (+ the one lock-folder rule): a passwd home that is a
// conventional non-home, empty, or not creatable yields the fallback;
// an existing or creatable home is used; no entry yields the fallback.
func TestCIC24b3LockHomePasswdRule(t *testing.T) {
	cic24b3SkipNonUnix(t)
	restore := passwdFilePath
	defer func() { passwdFilePath = restore }()
	want := fallbackPublicationLockHome(os.Getuid())
	for _, home := range []string{"", "/", "/nonexistent", "/var/empty", "/dev/null"} {
		passwdFilePath = cic24b3PasswdFile(t, home)
		got, err := platformPublicationLockHomeDir()
		if err != nil || got != want {
			t.Fatalf("passwd home %q: lock home = %q, %v; want fallback %q", home, got, err, want)
		}
	}
	// Existing home and creatable home are used as-is.
	existing := t.TempDir()
	passwdFilePath = cic24b3PasswdFile(t, existing)
	if got, err := platformPublicationLockHomeDir(); err != nil || got != existing {
		t.Fatalf("existing passwd home: lock home = %q, %v; want %q", got, err, existing)
	}
	creatable := filepath.Join(t.TempDir(), "new-home")
	passwdFilePath = cic24b3PasswdFile(t, creatable)
	if got, err := platformPublicationLockHomeDir(); err != nil || got != creatable {
		t.Fatalf("creatable passwd home: lock home = %q, %v; want %q", got, err, creatable)
	}
	// A home that is a regular file cannot hold locks: fallback.
	fileHome := filepath.Join(t.TempDir(), "a-file")
	if err := os.WriteFile(fileHome, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	passwdFilePath = cic24b3PasswdFile(t, fileHome)
	if got, err := platformPublicationLockHomeDir(); err != nil || got != want {
		t.Fatalf("file passwd home: lock home = %q, %v; want fallback %q", got, err, want)
	}
	// No entry for this uid: fallback.
	otherUID := os.Getuid() + 424242
	path := filepath.Join(t.TempDir(), "passwd")
	if err := os.WriteFile(path, []byte(fmt.Sprintf("other:x:%d:%d::/tmp:/bin/sh\n", otherUID, otherUID)), 0o600); err != nil {
		t.Fatal(err)
	}
	passwdFilePath = path
	if got, err := platformPublicationLockHomeDir(); err != nil || got != want {
		t.Fatalf("no passwd entry: lock home = %q, %v; want fallback %q", got, err, want)
	}
	// The choice never depends on HOME/USER.
	t.Setenv("HOME", "/srv/elsewhere")
	t.Setenv("USER", "someoneelse")
	passwdFilePath = cic24b3PasswdFile(t, existing)
	got, _ := platformPublicationLockHomeDir()
	if got != existing || strings.Contains(got, "elsewhere") {
		t.Fatalf("passwd home changed with env: %q, want %q", got, existing)
	}
}
