package editlog

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// PendingVersion is the version of the pending-transaction metadata written
// beside a score's history. Older Cicada versions ignore the file; a newer
// version refusing it is what AmbiguousRecoveryError reports.
const PendingVersion = 1

// Pending kinds.
const (
	TxApply = "apply"
	TxUndo  = "undo"
	TxRedo  = "redo"
	// TxUnchanged is a write that changed nothing: it carries a pending
	// record and a terminal receipt but no history entry.
	TxUnchanged = "unchanged"
)

// AmbiguousRecoveryError reports that a pending publication cannot be
// reconciled safely: a file is at neither the expected nor the destination
// revision (someone else wrote it), the pending record is corrupt, or the
// history/log state contradicts the files on disk. Recovery refuses and
// changes nothing; the pending record stays for a human. File is the
// project-relative path that disagrees (empty when the record itself is the
// problem); Expected names the revisions recovery would accept.
type AmbiguousRecoveryError struct {
	OperationID string
	File        string
	Expected    string
	Actual      string
	Detail      string
	// RolledForward names the files a reconcile already rolled forward
	// before it failed (project-relative paths, in roll order). It is
	// empty only when nothing was changed, which is the only case in
	// which Error says so.
	RolledForward []string
}

// Code classifies this refusal for the JSON outcome mapping: an
// ambiguous recovery is a recovery_conflict (stop and read it).
func (e *AmbiguousRecoveryError) Code() string { return "recovery_conflict" }

func (e *AmbiguousRecoveryError) Error() string {
	tail := "nothing was changed and the pending record was kept"
	if len(e.RolledForward) > 0 {
		tail = fmt.Sprintf("files already rolled forward: %s; the pending record was kept", strings.Join(e.RolledForward, ", "))
	}
	switch {
	case e.File != "" && e.Expected != "":
		msg := fmt.Sprintf("pending publication %s cannot be recovered: %s is at revision %s, expected %s", e.OperationID, e.File, orAbsent(e.Actual), e.Expected)
		if e.Detail != "" {
			msg += ": " + e.Detail
		}
		return msg + "; " + tail
	case e.File != "":
		msg := fmt.Sprintf("pending publication %s cannot be recovered: %s could not be recovered as expected", e.OperationID, e.File)
		if e.Detail != "" {
			msg += ": " + e.Detail
		}
		return msg + "; " + tail
	case e.Detail != "":
		return fmt.Sprintf("pending publication %s cannot be recovered: %s; %s", e.OperationID, e.Detail, tail)
	default:
		return fmt.Sprintf("pending publication %s cannot be recovered; %s", e.OperationID, tail)
	}
}

// expectedRevisions names the revisions a pending file may be at, for an
// AmbiguousRecoveryError about that file.
func expectedRevisions(before, after string) string {
	if before == after {
		return orAbsent(before)
	}
	return orAbsent(before) + " or " + orAbsent(after)
}

func orAbsent(rev string) string {
	if rev == "" {
		return "(file absent)"
	}
	return rev
}

// PendingFile is one auxiliary file of a pending publication. Before is the
// revision expected on disk when the transaction begins, After the revision
// it publishes; an empty revision means the file is absent on that side.
type PendingFile struct {
	Path   string `json:"path"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// PendingTransaction is the recoverable record of one publication: the
// verified snapshots are written (content-addressed, under .cicada/
// snapshots) and this record is persisted before any score file is
// exchanged, so an interruption at any later step can be reconciled by
// hashing the files on disk. Entry (apply only) is the history entry to
// append and Log the edit-log record to append; both carry the transaction
// ID as their Op, which makes finalizing them idempotent.
type PendingTransaction struct {
	Version      int           `json:"version"`
	ID           string        `json:"id"`
	Kind         string        `json:"kind"`
	At           time.Time     `json:"at"`
	ScoreBefore  string        `json:"score_before"`
	ScoreAfter   string        `json:"score_after"`
	Files        []PendingFile `json:"files,omitempty"`
	CursorBefore int           `json:"cursor_before"`
	CursorAfter  int           `json:"cursor_after"`
	Entry        *HistoryEntry `json:"entry,omitempty"`
	Log          *Record       `json:"log,omitempty"`
	// Request identity and generations (requests.go/generation.go);
	// empty for publications begun without a request.
	RequestID        string          `json:"request_id,omitempty"`
	RequestHash      string          `json:"request_hash,omitempty"`
	Receipt          json.RawMessage `json:"receipt,omitempty"`
	Outcome          string          `json:"outcome,omitempty"`
	GenerationBefore string          `json:"generation_before,omitempty"`
	GenerationAfter  string          `json:"generation_after,omitempty"`
}

// PublicationFailpoint, when set, is consulted before each finalization
// step of FinalizeTransaction/CompleteTransaction ("before-history"
// before the history finalize, "before-log" before the audit append,
// "before-receipt" before the request receipt, "before-generation"
// before the generation advance). The names say their position: unlike
// cmd/cicada's applyFailpoint stages of the same suffixes, these fire
// BEFORE their step (CIC-24b2 Finding 4). Failing a step leaves the
// pending record for recovery. It is a test seam; production code
// never sets it.
var PublicationFailpoint func(stage string) error

func publicationHook(stage string) error {
	if PublicationFailpoint == nil {
		return nil
	}
	if err := PublicationFailpoint(stage); err != nil {
		return fmt.Errorf("publication failpoint %s: %w", stage, err)
	}
	return nil
}

// NewOperationID returns a fresh publication operation ID.
func NewOperationID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// A crypto/rand failure must not reuse an ID; fall back to time
		// and pid, still hashed, so the record stays unique enough.
		sum := revisionHex([]byte(fmt.Sprintf("%d-%d", time.Now().UnixNano(), os.Getpid())))
		return sum[:32]
	}
	return hex.EncodeToString(b[:])
}

// PendingPath returns the pending-transaction file for scorePath, beside
// its history file.
func PendingPath(scorePath string) string {
	return HistoryPath(scorePath) + ".pending.json"
}

// LoadPendingTransaction reads the pending record for scorePath. found is
// false when none exists; a corrupt record is an error.
func LoadPendingTransaction(scorePath string) (tx PendingTransaction, found bool, err error) {
	data, readErr := os.ReadFile(PendingPath(scorePath))
	if errors.Is(readErr, os.ErrNotExist) {
		return PendingTransaction{}, false, nil
	}
	if readErr != nil {
		return PendingTransaction{}, false, readErr
	}
	if jsonErr := json.Unmarshal(data, &tx); jsonErr != nil {
		return PendingTransaction{}, true, fmt.Errorf("decode pending transaction %s: %w", PendingPath(scorePath), jsonErr)
	}
	return tx, true, nil
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

// writePending persists tx with O_EXCL: an existing pending record refuses,
// which serializes publication per score. The caller reconciles any pending
// record first.
func writePending(scorePath string, tx PendingTransaction) error {
	if err := os.MkdirAll(filepath.Dir(PendingPath(scorePath)), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(tx, "", "  ")
	if err != nil {
		return err
	}
	file, err := os.OpenFile(PendingPath(scorePath), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			if current, found, loadErr := LoadPendingTransaction(scorePath); loadErr == nil && found {
				return ambiguous(current, "", "", "", "another publication is pending for this score; the next writing apply, undo or redo (--write) reconciles it first")
			}
		}
		return err
	}
	if _, err := file.Write(append(data, '\n')); err != nil {
		_ = file.Close()
		_ = os.Remove(PendingPath(scorePath))
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(PendingPath(scorePath))
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	syncDir(filepath.Dir(PendingPath(scorePath)))
	return nil
}

func refuseIfPending(scorePath string) error {
	tx, found, err := LoadPendingTransaction(scorePath)
	if err != nil {
		return &AmbiguousRecoveryError{Detail: err.Error()}
	}
	if found {
		return &AmbiguousRecoveryError{OperationID: tx.ID, Detail: "another publication is pending for this score; the next writing apply, undo or redo (--write) reconciles it first"}
	}
	return nil
}

// beginArtifacts tracks what one Begin call created (snapshot files that
// did not exist before, and .cicada folders it created) so a publication
// refused before anything was exchanged can remove exactly those artifacts
// and leave the project tree as it was. Registration is in-process only:
// a killed publisher's snapshots are content-addressed cache and stay.
type beginArtifacts struct {
	snapshots []string
	dirs      []string
	// publicationExisted records whether .cicada/publication.json
	// already existed before this Begin (CIC-24b2 Finding 6): a
	// discarded Begin that created it removes it again.
	publicationExisted bool
}

var beginArtifactsMu sync.Mutex
var beginArtifactsByID = map[string]beginArtifacts{}

func newBeginArtifacts(scorePath string) *beginArtifacts {
	art := &beginArtifacts{}
	base := filepath.Join(filepath.Dir(scorePath), ".cicada")
	meta := ProjectMetadataDir(scorePath)
	seen := map[string]bool{}
	for _, dir := range []string{base, filepath.Join(base, "snapshots"), filepath.Join(base, "history"), meta} {
		if seen[dir] {
			continue
		}
		seen[dir] = true
		if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
			art.dirs = append(art.dirs, dir)
		}
	}
	if _, err := os.Stat(PublicationPath(scorePath)); err == nil {
		art.publicationExisted = true
	}
	return art
}

// removePublicationCreatedByBegin removes publication.json when this
// Begin created it and it still holds generation "0" with no pending
// entry and no recorded last operation (CIC-24b2 Finding 6), then
// tries to remove the project .cicada folder while it is empty.
func removePublicationCreatedByBegin(scorePath string, art *beginArtifacts) {
	if art == nil || art.publicationExisted {
		return
	}
	state, found, err := LoadPublication(scorePath)
	if err != nil || !found {
		return
	}
	if state.Generation != "0" || state.Pending != nil || state.LastOperationID != "" {
		return
	}
	_ = os.Remove(PublicationPath(scorePath))
	_ = os.Remove(ProjectMetadataDir(scorePath)) // only succeeds while empty
}

// discardBeginArtifacts removes the snapshots this Begin created when
// nothing references them, then the folders it created while they are
// empty, and a publication.json it created that is back to its empty
// initial state. Used by the discard paths and by every Begin error
// after its snapshots were written (CIC-24b2 Finding 7).
func discardBeginArtifacts(scorePath string, art *beginArtifacts) {
	if art == nil {
		return
	}
	if refs, err := referencedSnapshotRevs(scorePath); err == nil {
		for _, rev := range art.snapshots {
			if !refs[rev] {
				_ = os.Remove(filepath.Join(snapshotDir(scorePath), rev))
			}
		}
	}
	removePublicationCreatedByBegin(scorePath, art)
	dirs := append([]string(nil), art.dirs...)
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, dir := range dirs {
		_ = os.Remove(dir) // only succeeds while empty
	}
}

func (a *beginArtifacts) noteData(scorePath string, data []byte) {
	if data == nil {
		return
	}
	rev := revisionHex(data)
	if _, err := os.Stat(filepath.Join(snapshotDir(scorePath), rev)); errors.Is(err, os.ErrNotExist) {
		a.snapshots = append(a.snapshots, rev)
	}
}

func registerBeginArtifacts(id string, art *beginArtifacts) {
	if art == nil || id == "" {
		return
	}
	beginArtifactsMu.Lock()
	beginArtifactsByID[id] = *art
	beginArtifactsMu.Unlock()
}

func takeBeginArtifacts(id string) (beginArtifacts, bool) {
	beginArtifactsMu.Lock()
	defer beginArtifactsMu.Unlock()
	art, ok := beginArtifactsByID[id]
	if ok {
		delete(beginArtifactsByID, id)
	}
	return art, ok
}

// referencedSnapshotRevs collects every snapshot revision named by any
// history file or pending record beside scorePath. An error means the scan
// could not prove a snapshot unreferenced, and cleanup keeps everything.
func referencedSnapshotRevs(scorePath string) (map[string]bool, error) {
	refs := map[string]bool{}
	add := func(rev string) {
		if rev != "" {
			refs[rev] = true
		}
	}
	h, err := loadHistory(scorePath)
	if err != nil {
		return nil, err
	}
	for _, entry := range h.Entries {
		add(entry.Before)
		add(entry.After)
		for _, f := range entry.Files {
			add(f.Before)
			add(f.After)
		}
	}
	dir := filepath.Dir(HistoryPath(scorePath))
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return refs, nil
	}
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		if strings.HasSuffix(name, ".pending.json") {
			var tx PendingTransaction
			if err := json.Unmarshal(data, &tx); err != nil {
				return nil, err
			}
			add(tx.ScoreBefore)
			add(tx.ScoreAfter)
			for _, f := range tx.Files {
				add(f.Before)
				add(f.After)
			}
			if tx.Entry != nil {
				add(tx.Entry.Before)
				add(tx.Entry.After)
				for _, f := range tx.Entry.Files {
					add(f.Before)
					add(f.After)
				}
			}
			continue
		}
		var other History
		if err := json.Unmarshal(data, &other); err != nil {
			return nil, err
		}
		for _, e := range other.Entries {
			add(e.Before)
			add(e.After)
			for _, f := range e.Files {
				add(f.Before)
				add(f.After)
			}
		}
	}
	return refs, nil
}

// verifyFilesAtBefore proves every file of tx (entry score and
// auxiliary files) stands at its before revision. It is the discard
// path's proof that nothing was published (CIC-24b2 Finding 4).
func verifyFilesAtBefore(scorePath string, tx PendingTransaction) error {
	targets := []pendingTarget{{rel: filepath.Base(scorePath), abs: scorePath, before: tx.ScoreBefore, after: tx.ScoreAfter}}
	for _, f := range tx.Files {
		abs, err := absoluteOf(scorePath, f.Path)
		if err != nil {
			return ambiguous(tx, f.Path, "", "", err.Error())
		}
		targets = append(targets, pendingTarget{rel: f.Path, abs: abs, before: f.Before, after: f.After})
	}
	for _, target := range targets {
		actual := pendingFileRevision(target.abs)
		if actual != target.before {
			return ambiguous(tx, target.rel, expectedRevisions(target.before, target.before), actual, "refusing to discard a transaction whose files are not at their before revisions")
		}
	}
	return nil
}

// DiscardPendingTransaction clears tx's pending record and removes the
// snapshot files and .cicada folders this process's Begin created for it,
// when nothing else references them. It is for a publication proven to
// have written nothing (refused before the exchange): it verifies that
// proof itself -- every file must stand at its before revision -- and
// removes a publication.json its Begin created when that file is back
// to generation "0" with no pending entry. Other writers' files,
// existing snapshots, history/pending references and Studio's recovery
// candidate (kept outside the project) are never touched. For a
// request-carrying transaction the cmd lane calls
// DiscardRequestTransaction (the rollback branch); this remains the
// pre-request path and also accepts a request transaction whose files
// are proven at their before revisions.
func DiscardPendingTransaction(scorePath string, tx PendingTransaction) error {
	return discardPendingTransaction(scorePath, tx)
}

// DiscardRequestTransaction is the discard path for a request-carrying
// transaction (CIC-24b2 Finding 4): the rollback branch of a publish
// whose files are proven back at their before revisions. It requires
// tx to carry a request_id -- a transaction begun without one uses
// DiscardPendingTransaction -- verifies every file stands at its
// before revision, clears the pending pointer and record, and removes
// the artifacts its Begin created (including a publication.json it
// created that is back to generation "0" with no pending entry). It
// writes no receipt and advances no generation: the same request may
// be retried.
func DiscardRequestTransaction(scorePath string, tx PendingTransaction) error {
	if tx.RequestID == "" {
		return fmt.Errorf("DiscardRequestTransaction: transaction %s carries no request_id; use DiscardPendingTransaction", tx.ID)
	}
	return discardPendingTransaction(scorePath, tx)
}

func discardPendingTransaction(scorePath string, tx PendingTransaction) error {
	art, registered := takeBeginArtifacts(tx.ID)
	fail := func(err error) error {
		if registered {
			registerBeginArtifacts(tx.ID, &art)
		}
		return err
	}
	effective := tx
	current, found, err := LoadPendingTransaction(scorePath)
	if err != nil {
		return fail(err)
	}
	if found {
		if current.ID != tx.ID {
			return fail(ambiguous(tx, "", "", "", "a different operation is pending for this score"))
		}
		effective = current
	}
	if err := verifyFilesAtBefore(scorePath, effective); err != nil {
		return fail(err)
	}
	// Refuse to discard once any finalization step has recorded this
	// operation (CIC-24b3 Finding 2): the same guard ReconcilePending
	// applies. Discarding then would leave a committed receipt, a
	// history entry or a log record for a change the caller rolled
	// back. An unchanged write records no history entry, so its
	// vacuously-finalized history is not evidence either way.
	if effective.receiptPresent(scorePath) {
		return fail(ambiguous(effective, "", "", "", "the files are at their before revisions but a committed receipt is already stored for this operation; refusing to discard it"))
	}
	if effective.Kind != TxUnchanged && effective.Outcome != RequestOutcomeUnchanged {
		h, herr := loadHistory(scorePath)
		if herr != nil {
			return fail(ambiguous(effective, "", "", "", herr.Error()))
		}
		if effective.historyFinalized(h) {
			return fail(ambiguous(effective, "", "", "", "the files are at their before revisions but history already recorded this operation; refusing to discard it"))
		}
	}
	if effective.logPresent(scorePath) {
		return fail(ambiguous(effective, "", "", "", "the files are at their before revisions but the edit log already recorded this operation; refusing to discard it"))
	}
	if err := clearPendingRecord(scorePath, effective); err != nil {
		return fail(err)
	}
	if !registered {
		return nil
	}
	discardBeginArtifacts(scorePath, &art)
	return nil
}

// BeginApplyTransaction snapshots before and after (and every changed
// auxiliary file), builds the history entry and persists the pending
// record. Nothing is published yet; the caller exchanges the files next.
func BeginApplyTransaction(scorePath string, before, after []byte, files []ChangedFile, label, author, session string, at time.Time, log Record) (PendingTransaction, error) {
	return BeginApplyTransactionWithRequest(scorePath, before, after, files, label, author, session, at, log, TransactionRequest{})
}

// BeginApplyTransactionWithRequest is BeginApplyTransaction carrying a
// request (requests.go): the pending record holds the request ID, its
// fingerprint, the intended receipt and the before/after generations,
// and publication.json points at it. An unchanged outcome belongs to
// BeginUnchangedTransaction (no history entry), not here.
func BeginApplyTransactionWithRequest(scorePath string, before, after []byte, files []ChangedFile, label, author, session string, at time.Time, log Record, req TransactionRequest) (PendingTransaction, error) {
	resolved, hasRequest, err := resolveTransactionRequest(scorePath, req)
	if err != nil {
		return PendingTransaction{}, err
	}
	if hasRequest && resolved.Outcome == RequestOutcomeUnchanged {
		return PendingTransaction{}, fmt.Errorf("request_id %s is unchanged; use BeginUnchangedTransaction so no history entry is recorded", resolved.RequestID)
	}
	if hasRequest {
		if err := refuseTerminalRequest(scorePath, resolved); err != nil {
			return PendingTransaction{}, err
		}
	}
	if err := refuseIfPending(scorePath); err != nil {
		return PendingTransaction{}, err
	}
	if hasRequest {
		if err := checkPublicationBegin(scorePath, resolved); err != nil {
			return PendingTransaction{}, err
		}
	}
	art := newBeginArtifacts(scorePath)
	began := false
	defer func() {
		if !began {
			discardBeginArtifacts(scorePath, art)
		}
	}()
	art.noteData(scorePath, before)
	art.noteData(scorePath, after)
	for _, file := range files {
		art.noteData(scorePath, file.Before)
		art.noteData(scorePath, file.After)
	}
	beforeRev, err := writeSnapshot(scorePath, before)
	if err != nil {
		return PendingTransaction{}, err
	}
	afterRev, err := writeSnapshot(scorePath, after)
	if err != nil {
		return PendingTransaction{}, err
	}
	var pendingFiles []PendingFile
	var recorded []HistoryFile
	for _, file := range files {
		rel, err := relativeTo(scorePath, file.Path)
		if err != nil {
			return PendingTransaction{}, err
		}
		b, err := snapshotRevision(scorePath, rel, file.Before)
		if err != nil {
			return PendingTransaction{}, err
		}
		a, err := snapshotRevision(scorePath, rel, file.After)
		if err != nil {
			return PendingTransaction{}, err
		}
		recorded = append(recorded, HistoryFile{Path: rel, Before: b, After: a})
		pendingFiles = append(pendingFiles, PendingFile{Path: rel, Before: b, After: a})
	}
	h, err := loadHistory(scorePath)
	if err != nil {
		return PendingTransaction{}, err
	}
	id := NewOperationID()
	entry := HistoryEntry{
		Before:  beforeRev,
		After:   afterRev,
		Files:   recorded,
		Journal: JournalComplete,
		Label:   label,
		Author:  author,
		Session: session,
		At:      at,
		Op:      id,
	}
	log.Op = id
	tx := PendingTransaction{
		Version:      PendingVersion,
		ID:           id,
		Kind:         TxApply,
		At:           at,
		ScoreBefore:  beforeRev,
		ScoreAfter:   afterRev,
		Files:        pendingFiles,
		CursorBefore: h.Cursor,
		CursorAfter:  h.Cursor + 1,
		Entry:        &entry,
		Log:          &log,
	}
	if hasRequest {
		applyTransactionRequest(&tx, resolved)
	}
	if err := writePending(scorePath, tx); err != nil {
		return PendingTransaction{}, err
	}
	if hasRequest {
		if err := setPublicationPending(scorePath, tx); err != nil {
			_ = os.Remove(PendingPath(scorePath))
			return PendingTransaction{}, err
		}
	}
	began = true
	registerBeginArtifacts(tx.ID, art)
	return tx, nil
}

// BeginCursorTransaction persists the pending record for an undo or redo:
// the entry the cursor moves over is already snapshotted and verified by
// the caller's peek, so this only records the expected and destination
// revisions and the cursor movement.
func BeginCursorTransaction(scorePath, kind string, log Record) (PendingTransaction, error) {
	return BeginCursorTransactionWithRequest(scorePath, kind, log, TransactionRequest{})
}

// BeginCursorTransactionWithRequest is BeginCursorTransaction carrying
// a request (requests.go), as BeginApplyTransactionWithRequest is to
// BeginApplyTransaction.
func BeginCursorTransactionWithRequest(scorePath, kind string, log Record, req TransactionRequest) (PendingTransaction, error) {
	resolved, hasRequest, err := resolveTransactionRequest(scorePath, req)
	if err != nil {
		return PendingTransaction{}, err
	}
	if hasRequest && resolved.Outcome == RequestOutcomeUnchanged {
		return PendingTransaction{}, fmt.Errorf("request_id %s is unchanged; a cursor transaction always moves the cursor, use BeginUnchangedTransaction", resolved.RequestID)
	}
	if kind != TxUndo && kind != TxRedo {
		return PendingTransaction{}, fmt.Errorf("unknown cursor transaction kind %q", kind)
	}
	if hasRequest {
		if err := refuseTerminalRequest(scorePath, resolved); err != nil {
			return PendingTransaction{}, err
		}
	}
	if err := refuseIfPending(scorePath); err != nil {
		return PendingTransaction{}, err
	}
	if hasRequest {
		if err := checkPublicationBegin(scorePath, resolved); err != nil {
			return PendingTransaction{}, err
		}
	}
	art := newBeginArtifacts(scorePath)
	began := false
	defer func() {
		if !began {
			discardBeginArtifacts(scorePath, art)
		}
	}()
	h, err := loadHistory(scorePath)
	if err != nil {
		return PendingTransaction{}, err
	}
	var entry HistoryEntry
	var cursorAfter int
	var pendingFiles []PendingFile
	if kind == TxUndo {
		if h.Cursor <= 0 {
			return PendingTransaction{}, ErrNothingToUndo
		}
		entry = h.Entries[h.Cursor-1]
		cursorAfter = h.Cursor - 1
		for _, f := range entry.Files {
			pendingFiles = append(pendingFiles, PendingFile{Path: f.Path, Before: f.After, After: f.Before})
		}
	} else {
		if h.Cursor >= len(h.Entries) {
			return PendingTransaction{}, ErrNothingToRedo
		}
		entry = h.Entries[h.Cursor]
		cursorAfter = h.Cursor + 1
		for _, f := range entry.Files {
			pendingFiles = append(pendingFiles, PendingFile{Path: f.Path, Before: f.Before, After: f.After})
		}
	}
	id := NewOperationID()
	log.Op = id
	tx := PendingTransaction{
		Version:      PendingVersion,
		ID:           id,
		Kind:         kind,
		At:           time.Now().UTC(),
		ScoreBefore:  entry.After,
		ScoreAfter:   entry.Before,
		Files:        pendingFiles,
		CursorBefore: h.Cursor,
		CursorAfter:  cursorAfter,
		Log:          &log,
	}
	if kind == TxRedo {
		tx.ScoreBefore, tx.ScoreAfter = entry.Before, entry.After
	}
	if hasRequest {
		applyTransactionRequest(&tx, resolved)
	}
	if err := writePending(scorePath, tx); err != nil {
		return PendingTransaction{}, err
	}
	if hasRequest {
		if err := setPublicationPending(scorePath, tx); err != nil {
			_ = os.Remove(PendingPath(scorePath))
			return PendingTransaction{}, err
		}
	}
	began = true
	registerBeginArtifacts(tx.ID, art)
	return tx, nil
}

// BeginUnchangedTransaction persists the pending record for a write
// that changed nothing. It carries a terminal receipt with outcome
// unchanged and no history entry: finalizing it writes the receipt
// (and any audit record the caller supplied in log, which may be nil),
// leaves the generation where it was, and clears the pending record.
// The entry score is snapshotted so recovery can verify it stands.
func BeginUnchangedTransaction(scorePath string, before []byte, log *Record, req TransactionRequest) (PendingTransaction, error) {
	resolved, hasRequest, err := resolveTransactionRequest(scorePath, req)
	if err != nil {
		return PendingTransaction{}, err
	}
	if !hasRequest {
		return PendingTransaction{}, fmt.Errorf("unchanged transaction requires a request_id, request_hash and receipt")
	}
	if resolved.Outcome != RequestOutcomeUnchanged {
		return PendingTransaction{}, fmt.Errorf("request_id %s outcome %q is not unchanged; BeginUnchangedTransaction records a no-op write", resolved.RequestID, resolved.Outcome)
	}
	if err := refuseTerminalRequest(scorePath, resolved); err != nil {
		return PendingTransaction{}, err
	}
	if err := refuseIfPending(scorePath); err != nil {
		return PendingTransaction{}, err
	}
	if hasRequest {
		if err := checkPublicationBegin(scorePath, resolved); err != nil {
			return PendingTransaction{}, err
		}
	}
	art := newBeginArtifacts(scorePath)
	began := false
	defer func() {
		if !began {
			discardBeginArtifacts(scorePath, art)
		}
	}()
	art.noteData(scorePath, before)
	rev, err := writeSnapshot(scorePath, before)
	if err != nil {
		return PendingTransaction{}, err
	}
	h, err := loadHistory(scorePath)
	if err != nil {
		return PendingTransaction{}, err
	}
	id := NewOperationID()
	tx := PendingTransaction{
		Version:      PendingVersion,
		ID:           id,
		Kind:         TxUnchanged,
		At:           time.Now().UTC(),
		ScoreBefore:  rev,
		ScoreAfter:   rev,
		CursorBefore: h.Cursor,
		CursorAfter:  h.Cursor,
	}
	if log != nil {
		record := *log
		record.Op = id
		tx.Log = &record
	}
	applyTransactionRequest(&tx, resolved)
	if err := writePending(scorePath, tx); err != nil {
		return PendingTransaction{}, err
	}
	if err := setPublicationPending(scorePath, tx); err != nil {
		_ = os.Remove(PendingPath(scorePath))
		return PendingTransaction{}, err
	}
	began = true
	registerBeginArtifacts(tx.ID, art)
	return tx, nil
}

func ambiguous(tx PendingTransaction, file, expected, actual, detail string) *AmbiguousRecoveryError {
	return &AmbiguousRecoveryError{OperationID: tx.ID, File: file, Expected: expected, Actual: actual, Detail: detail}
}

// FinalizeHistory records the cursor movement of tx in the history file.
// It is idempotent: finalizing twice (or finalizing a transaction whose
// entry an earlier attempt already recorded) changes nothing the second
// time. A cursor at neither the expected nor the destination position is
// ambiguous and refuses.
func FinalizeHistory(scorePath string, tx PendingTransaction) error {
	h, err := loadHistory(scorePath)
	if err != nil {
		return err
	}
	if tx.Kind == TxUnchanged || tx.Outcome == RequestOutcomeUnchanged {
		return nil // an unchanged write records no history entry
	}
	switch tx.Kind {
	case TxApply:
		if tx.Entry == nil {
			return ambiguous(tx, "", "", "", "apply transaction carries no history entry")
		}
		for i, entry := range h.Entries {
			if entry.Op != tx.ID {
				continue
			}
			if entry.Before != tx.Entry.Before || entry.After != tx.Entry.After {
				return ambiguous(tx, "", "", "", "history already holds a different entry for this operation")
			}
			if h.Cursor == tx.CursorAfter && i == tx.CursorAfter-1 {
				return nil
			}
			if i == tx.CursorBefore {
				h.Entries = h.Entries[:i+1]
				h.Cursor = i + 1
				return saveHistory(scorePath, h)
			}
			return ambiguous(tx, "", "", "", "history entry for this operation is not at the expected position")
		}
		if h.Cursor != tx.CursorBefore {
			return ambiguous(tx, "", "", "", fmt.Sprintf("history cursor is %d, expected %d before this operation or %d after it", h.Cursor, tx.CursorBefore, tx.CursorAfter))
		}
		h.Entries = append(h.Entries[:h.Cursor], *tx.Entry)
		h.Cursor = len(h.Entries)
		return saveHistory(scorePath, h)
	case TxUndo, TxRedo:
		if h.Cursor == tx.CursorAfter {
			return nil
		}
		if h.Cursor != tx.CursorBefore {
			return ambiguous(tx, "", "", "", fmt.Sprintf("history cursor is %d, expected %d before this operation or %d after it", h.Cursor, tx.CursorBefore, tx.CursorAfter))
		}
		if tx.Kind == TxUndo {
			h.Cursor--
		} else {
			h.Cursor++
		}
		return saveHistory(scorePath, h)
	default:
		return ambiguous(tx, "", "", "", fmt.Sprintf("unknown transaction kind %q", tx.Kind))
	}
}

// AppendTransactionLog appends tx's record to the edit log unless a record
// for this operation is already there. It reports whether it appended.
func AppendTransactionLog(scorePath string, tx PendingTransaction) (bool, error) {
	if tx.Log == nil {
		return false, nil
	}
	records, _, err := ReadLog(Path(scorePath))
	if err != nil {
		return false, err
	}
	for _, record := range records {
		if record.Op == tx.ID && tx.ID != "" {
			return false, nil
		}
	}
	return true, AppendCommit(Path(scorePath), *tx.Log)
}

// clearPendingRecord removes tx's per-score pending record and the
// publication pointer naming it (only when it names tx), and drops
// tx's begin artifacts from the registry. It performs no receipt or
// generation check: callers are FinalizeTransaction (receipt already
// written), the discard paths (files proven at their before revisions)
// and recovery's discarded branch (same proof). A record for a
// different operation is refused.
func clearPendingRecord(scorePath string, tx PendingTransaction) error {
	current, found, err := LoadPendingTransaction(scorePath)
	if err != nil {
		return err
	}
	if found && current.ID != tx.ID {
		return ambiguous(tx, "", "", "", "a different operation is pending for this score")
	}
	if err := ClearPublicationPending(scorePath, tx.ID); err != nil {
		return err
	}
	if !found {
		return nil
	}
	if err := os.Remove(PendingPath(scorePath)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	_, _ = takeBeginArtifacts(tx.ID)
	syncDir(filepath.Dir(PendingPath(scorePath)))
	return nil
}

// ClearPendingTransaction removes tx's pending record. A missing record is
// fine (already cleared); a record for a different operation is refused.
// A request-carrying transaction is refused while its receipt is not
// stored (CIC-24b2 Finding 4): clearing it would finish the publication
// with no replay protection and no generation advance -- exactly what
// the old cmd-style FinalizeHistory+AppendTransactionLog+
// ClearPendingTransaction sequence did. FinalizeTransaction is the
// one entry point that writes the receipt and advances the generation
// before clearing; DiscardRequestTransaction/DiscardPendingTransaction
// are the only other way to clear a request transaction, and they
// prove every file stands at its before revision first.
func ClearPendingTransaction(scorePath string, tx PendingTransaction) error {
	current, found, err := LoadPendingTransaction(scorePath)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	if current.ID != tx.ID {
		return ambiguous(tx, "", "", "", "a different operation is pending for this score")
	}
	if current.RequestID != "" && !current.receiptPresent(scorePath) {
		return &AmbiguousRecoveryError{OperationID: current.ID, Detail: "request-carrying transaction has no stored receipt; refusing to clear it without one -- finalize it with FinalizeTransaction, or discard it only when every file is proven at its before revision (DiscardRequestTransaction)"}
	}
	return clearPendingRecord(scorePath, current)
}

// FinalizeStepOutcome is one finalization step's result in a
// FinalizeOutcome: done by this call, already done by an earlier
// (interrupted) attempt, or not applicable to this transaction.
type FinalizeStepOutcome string

const (
	FinalizeStepDone        FinalizeStepOutcome = "done"
	FinalizeStepAlreadyDone FinalizeStepOutcome = "already_done"
	FinalizeStepSkipped     FinalizeStepOutcome = "skipped"
)

// FinalizeOutcome reports, per step, what FinalizeTransaction did, so
// a caller that reports progress step by step (cmd/cicada) does not
// need to call the individual steps -- and cannot accidentally skip
// the receipt or generation step (CIC-24b2 Finding 4).
type FinalizeOutcome struct {
	History        FinalizeStepOutcome
	Log            FinalizeStepOutcome
	Receipt        FinalizeStepOutcome
	Generation     FinalizeStepOutcome
	PendingCleared bool
}

// FinalizeTransaction is the ONE finalization entry point for a
// publication, called by the writing commands and by recovery alike
// (CIC-24b2 Finding 4): history, audit record, request receipt,
// generation advance (one atomic publication.json write recording
// last_operation_id), then the pending record clears. Every step
// tolerates repetition, and the outcome says per step whether this
// call did it or an interrupted earlier attempt had. A transaction
// begun without a request skips the receipt and generation steps.
// On error the outcome carries the steps completed before the failure.
func FinalizeTransaction(scorePath string, tx PendingTransaction) (FinalizeOutcome, error) {
	out := FinalizeOutcome{
		History:    FinalizeStepSkipped,
		Log:        FinalizeStepSkipped,
		Receipt:    FinalizeStepSkipped,
		Generation: FinalizeStepSkipped,
	}
	if err := publicationHook("before-history"); err != nil {
		return out, err
	}
	historyBefore := false
	if h, herr := loadHistory(scorePath); herr == nil {
		historyBefore = tx.historyFinalized(h)
	}
	if err := FinalizeHistory(scorePath, tx); err != nil {
		return out, err
	}
	if tx.Kind != TxUnchanged && tx.Outcome != RequestOutcomeUnchanged {
		if historyBefore {
			out.History = FinalizeStepAlreadyDone
		} else {
			out.History = FinalizeStepDone
		}
	}
	if err := publicationHook("before-log"); err != nil {
		return out, err
	}
	if tx.Log != nil {
		logBefore := tx.logPresent(scorePath)
		if _, err := AppendTransactionLog(scorePath, tx); err != nil {
			return out, err
		}
		if logBefore {
			out.Log = FinalizeStepAlreadyDone
		} else {
			out.Log = FinalizeStepDone
		}
	}
	if tx.RequestID != "" {
		if err := publicationHook("before-receipt"); err != nil {
			return out, err
		}
		receiptBefore := tx.receiptPresent(scorePath)
		if err := WriteTransactionReceipt(scorePath, tx); err != nil {
			return out, err
		}
		if receiptBefore {
			out.Receipt = FinalizeStepAlreadyDone
		} else {
			out.Receipt = FinalizeStepDone
		}
		if err := publicationHook("before-generation"); err != nil {
			return out, err
		}
		generationBefore := false
		if state, found, serr := LoadPublication(scorePath); serr == nil && found {
			generationBefore = generationStepRecorded(state, tx)
		}
		if err := AdvanceTransactionGeneration(scorePath, tx); err != nil {
			return out, err
		}
		if generationBefore {
			out.Generation = FinalizeStepAlreadyDone
		} else {
			out.Generation = FinalizeStepDone
		}
	}
	if err := clearPendingRecord(scorePath, tx); err != nil {
		return out, err
	}
	out.PendingCleared = true
	return out, nil
}

// CompleteTransaction finalizes one publication via
// FinalizeTransaction (see its documentation): the same steps in the
// same order, discarding the per-step outcome.
func CompleteTransaction(scorePath string, tx PendingTransaction) error {
	_, err := FinalizeTransaction(scorePath, tx)
	return err
}

func (tx PendingTransaction) historyFinalized(h History) bool {
	switch tx.Kind {
	case TxUnchanged:
		return true
	case TxApply:
		for _, entry := range h.Entries {
			if entry.Op == tx.ID && tx.ID != "" {
				return true
			}
		}
		return false
	default:
		return h.Cursor == tx.CursorAfter
	}
}

func (tx PendingTransaction) logPresent(scorePath string) bool {
	if tx.Log == nil {
		return false
	}
	records, _, err := ReadLog(Path(scorePath))
	if err != nil {
		return false
	}
	for _, record := range records {
		if record.Op == tx.ID && tx.ID != "" {
			return true
		}
	}
	return false
}

type pendingTarget struct {
	rel    string
	abs    string
	before string
	after  string
}

// ReconcilePending resolves a pending transaction left by an interrupted
// publication. It returns "discarded" when nothing was published (the
// complete old state stands, history and log untouched), "completed" when
// the files on disk are the complete new state — rolling a mixed state
// forward from the verified snapshots first — or "" when no transaction is
// pending. A file at neither revision, a corrupt record, or history/log
// state contradicting the files refuses with AmbiguousRecoveryError and
// changes nothing.
// PendingRecovery reports what one ReconcilePendingOutcome call did:
// the outcome ("completed", "discarded", or "" when nothing was
// pending), the recovered operation, and what the reconcile itself
// changed -- the score and auxiliary files (FilesChanged, Published for
// the entry score), and whether it recorded the history entry/cursor
// movement and the edit-log record (HistoryRecorded, LogAppended). A
// step an interrupted publication had already taken before it stopped
// is not reported again.
type PendingRecovery struct {
	Outcome         string
	OperationID     string
	FilesChanged    bool
	Published       bool
	HistoryRecorded bool
	LogAppended     bool
	// RequestID is the recovered transaction's request (empty when it
	// was begun without one); ReceiptRecorded and GenerationAdvanced
	// report the receipt/generation steps this reconcile took, as
	// HistoryRecorded/LogAppended do for theirs.
	RequestID          string
	ReceiptRecorded    bool
	GenerationAdvanced bool
	// Settled is every operation this reconcile call settled, in the
	// order settled, including this one (CIC-24b3 Finding 3):
	// ReconcileProjectPending can settle the pointer's operation, the
	// last operation's leftover record and the caller's own record in
	// one call, and an edit never changes the music without saying
	// so -- a caller must report each entry, not only the first. The
	// top-level fields above remain the first settled operation, for
	// existing callers. Entries of Settled never carry their own
	// Settled list.
	Settled []PendingRecovery
}

// ReconcilePendingOutcome is ReconcilePending with its outcome reported
// in full (see PendingRecovery), so a writing command can stop after
// recovering an earlier operation and say what the recovery did instead
// of silently going on to its own work (CIC-24a2 Finding 1).
func ReconcilePendingOutcome(scorePath string) (PendingRecovery, error) {
	tx, found, err := LoadPendingTransaction(scorePath)
	if err != nil || !found {
		outcome, rerr := ReconcilePending(scorePath)
		return PendingRecovery{Outcome: outcome}, rerr
	}
	revisions := func() map[string]string {
		revs := map[string]string{scorePath: pendingFileRevision(scorePath)}
		for _, f := range tx.Files {
			if abs, aerr := absoluteOf(scorePath, f.Path); aerr == nil {
				revs[abs] = pendingFileRevision(abs)
			}
		}
		return revs
	}
	historyFinalizedNow := func() bool {
		h, herr := loadHistory(scorePath)
		return herr == nil && tx.historyFinalized(h)
	}
	before := revisions()
	historyBefore := historyFinalizedNow()
	logBefore := tx.logPresent(scorePath)
	receiptBefore := tx.receiptPresent(scorePath)
	generationBefore, _ := ReadGeneration(scorePath)
	outcome, err := ReconcilePending(scorePath)
	if err != nil {
		// A reconcile can roll files forward and then fail (CIC-24a3
		// Finding 2): still report what it changed, so the caller can
		// say the music changed even though recovery is incomplete.
		after := revisions()
		rec := PendingRecovery{Outcome: outcome, OperationID: tx.ID, RequestID: tx.RequestID}
		for path, rev := range before {
			if after[path] != rev {
				rec.FilesChanged = true
			}
		}
		rec.Published = before[scorePath] != after[scorePath]
		return rec, err
	}
	after := revisions()
	rec := PendingRecovery{Outcome: outcome, OperationID: tx.ID, RequestID: tx.RequestID}
	for path, rev := range before {
		if after[path] != rev {
			rec.FilesChanged = true
		}
	}
	if outcome == "completed" {
		rec.Published = before[scorePath] != after[scorePath]
		rec.HistoryRecorded = !historyBefore && historyFinalizedNow()
		rec.LogAppended = !logBefore && tx.logPresent(scorePath)
		rec.ReceiptRecorded = !receiptBefore && tx.receiptPresent(scorePath)
		if generationAfter, gerr := ReadGeneration(scorePath); gerr == nil {
			rec.GenerationAdvanced = generationAfter != generationBefore
		}
	}
	if outcome != "" {
		rec.Settled = []PendingRecovery{rec}
	}
	return rec, nil
}

// ReconcileProjectPending reconciles the project's pending publication
// (publication.json), including one begun from another entry score of
// the project; with no publication pointer it falls back to this
// score's own pending record. Writers call it under the project lock
// before looking up their request.
//
// publication.json is the single project-wide authority (CIC-24b2
// Findings 2 and 3), so this settles, in order: the operation the
// pending pointer names (a stale pointer -- its entry score provably
// has no record with that ID -- is cleared first); a leftover record
// of the last recorded operation (pointer gone, last_operation_id
// naming it, settled from its recorded entry score); and finally the
// caller's own per-score record. Settling the caller's own record in
// the same call is what unsticks a crash between the atomic pointer
// clear and the per-score pending removal without a second call.
// Settling up to three operations in one call reports every one of
// them, in order, in the result's Settled field (CIC-24b3 Finding
// 3); the top-level fields remain the first settled operation.
func ReconcileProjectPending(scorePath string) (PendingRecovery, error) {
	state, found, err := LoadPublication(scorePath)
	if err != nil {
		return PendingRecovery{}, err
	}
	visited := map[string]bool{}
	var primary PendingRecovery
	havePrimary := false
	// settled collects every operation this call settles, in order
	// (CIC-24b3 Finding 3), stripped of any Settled list of its own.
	var settled []PendingRecovery
	withSettled := func(rec PendingRecovery) PendingRecovery {
		out := rec
		out.Settled = nil
		if len(settled) > 0 {
			out.Settled = append([]PendingRecovery(nil), settled...)
		}
		return out
	}
	// fail reports a failed settle without losing operations an
	// earlier step of this same call already settled (Finding 3).
	fail := func(rec PendingRecovery, rerr error) (PendingRecovery, error) {
		if rec.OperationID != "" || rec.Outcome != "" {
			return withSettled(rec), rerr
		}
		if havePrimary {
			return withSettled(primary), rerr
		}
		return PendingRecovery{}, rerr
	}
	settle := func(entry string) (PendingRecovery, error) {
		abs, absErr := filepath.Abs(entry)
		key := entry
		if absErr == nil {
			key = abs
		}
		if visited[key] {
			return PendingRecovery{}, nil
		}
		visited[key] = true
		rec, rerr := ReconcilePendingOutcome(entry)
		if rerr != nil {
			return rec, rerr
		}
		if rec.Outcome != "" {
			clean := rec
			clean.Settled = nil
			settled = append(settled, clean)
			if !havePrimary {
				primary = clean
				havePrimary = true
			}
		}
		return rec, nil
	}
	if found && state.Pending != nil && state.Pending.OperationID != "" {
		opID := state.Pending.OperationID
		entry := publicationEntryPath(scorePath, state.Pending.EntryScore)
		// A stale pointer is cleared only after proving its entry
		// score has no pending record with that ID (Finding 3).
		entryTx, entryFound, entryErr := LoadPendingTransaction(entry)
		if entryErr == nil && (!entryFound || entryTx.ID != opID) {
			if err := ClearPublicationPending(scorePath, opID); err != nil {
				return PendingRecovery{}, err
			}
		}
		if rec, err := settle(entry); err != nil {
			return fail(rec, err)
		}
	}
	if found && state.LastOperationID != "" && state.LastEntryScore != "" {
		entry := publicationEntryPath(scorePath, state.LastEntryScore)
		if entryTx, entryFound, entryErr := LoadPendingTransaction(entry); entryErr == nil && entryFound && entryTx.ID == state.LastOperationID {
			if rec, err := settle(entry); err != nil {
				return fail(rec, err)
			}
		}
	}
	if rec, err := settle(scorePath); err != nil {
		return fail(rec, err)
	}
	return withSettled(primary), nil
}

func pendingFileRevision(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return revisionHex(data)
}

func ReconcilePending(scorePath string) (string, error) {
	tx, found, err := LoadPendingTransaction(scorePath)
	if err != nil {
		return "", &AmbiguousRecoveryError{Detail: err.Error()}
	}
	if !found {
		return "", nil
	}
	if tx.Version != PendingVersion {
		return "", ambiguous(tx, "", "", "", fmt.Sprintf("pending record version %d is not understood by this version (want %d)", tx.Version, PendingVersion))
	}
	if tx.Kind == TxUnchanged || tx.Outcome == RequestOutcomeUnchanged {
		// An unchanged write publishes nothing, so its record is not
		// judged by any file's revision (CIC-24b2 Finding 5): a hand
		// edit of the entry score after the crash must not strand
		// the whole project in recovery_conflict over a no-op.
		// Finishing it writes the receipt, records the (unchanged)
		// generation step, and clears the record.
		if err := CompleteTransaction(scorePath, tx); err != nil {
			return "", err
		}
		return "completed", nil
	}
	targets := []pendingTarget{{rel: filepath.Base(scorePath), abs: scorePath, before: tx.ScoreBefore, after: tx.ScoreAfter}}
	for _, f := range tx.Files {
		abs, err := absoluteOf(scorePath, f.Path)
		if err != nil {
			return "", ambiguous(tx, f.Path, "", "", err.Error())
		}
		if err := checkHistoryPath(scorePath, f.Path, abs); err != nil {
			return "", ambiguous(tx, f.Path, "", "", err.Error())
		}
		targets = append(targets, pendingTarget{rel: f.Path, abs: abs, before: f.Before, after: f.After})
	}
	allBefore := true
	type pendingWrite struct {
		target pendingTarget
		data   []byte // nil with after=="" removes the file
	}
	var rollForward []pendingWrite
	for _, target := range targets {
		current, readErr := os.ReadFile(target.abs)
		actual := ""
		if readErr == nil {
			actual = revisionHex(current)
		} else if !errors.Is(readErr, os.ErrNotExist) {
			return "", ambiguous(tx, target.rel, expectedRevisions(target.before, target.after), "", readErr.Error())
		}
		switch actual {
		case target.before:
			if target.before != target.after {
				rollForward = append(rollForward, pendingWrite{target: target})
			}
		case target.after:
			allBefore = false
		default:
			expected := orAbsent(target.before)
			if target.after != target.before {
				expected += " or " + orAbsent(target.after)
			}
			return "", ambiguous(tx, target.rel, expected, actual, "")
		}
	}
	h, err := loadHistory(scorePath)
	if err != nil {
		return "", ambiguous(tx, "", "", "", err.Error())
	}
	if allBefore {
		if tx.Kind == TxUnchanged {
			// A no-op write's files all stand at before == after by
			// definition; finishing it (receipt, generation held,
			// pending cleared) is idempotent.
			if err := CompleteTransaction(scorePath, tx); err != nil {
				return "", err
			}
			return "completed", nil
		}
		if tx.RequestID != "" {
			if _, lookupErr := LookupRequest(scorePath, tx.RequestID, tx.RequestHash); lookupErr != nil {
				return "", ambiguous(tx, "", "", "", lookupErr.Error())
			}
			if tx.receiptPresent(scorePath) {
				// Receipt persisted but the generation was not
				// advanced (or the pending record not cleared):
				// advance to the recorded after-generation once.
				if err := AdvanceTransactionGeneration(scorePath, tx); err != nil {
					return "", err
				}
				if err := ClearPendingTransaction(scorePath, tx); err != nil {
					return "", err
				}
				return "completed", nil
			}
		}
		if tx.historyFinalized(h) || tx.logPresent(scorePath) {
			return "", ambiguous(tx, "", "", "", "the files are at the old revisions but history or the edit log already recorded this operation")
		}
		if err := clearPendingRecord(scorePath, tx); err != nil {
			return "", err
		}
		return "discarded", nil
	}
	// Completing: verify every destination snapshot before writing any, so
	// a corrupt or missing snapshot refuses with nothing changed.
	for i := range rollForward {
		target := rollForward[i].target
		if target.after == "" {
			continue
		}
		data, err := readVerifiedSnapshot(scorePath, target.rel, target.after)
		if err != nil {
			return "", ambiguous(tx, target.rel, expectedRevisions(target.before, target.after), target.before, fmt.Sprintf("destination snapshot is not usable: %v", err))
		}
		rollForward[i].data = data
	}
	if tx.ScoreAfter != "" {
		if _, err := readVerifiedSnapshot(scorePath, filepath.Base(scorePath), tx.ScoreAfter); err != nil {
			return "", ambiguous(tx, filepath.Base(scorePath), expectedRevisions(tx.ScoreBefore, tx.ScoreAfter), tx.ScoreBefore, fmt.Sprintf("destination snapshot is not usable: %v", err))
		}
	}
	var rolled []string
	rollFailed := func(w pendingWrite, err error) error {
		amb := ambiguous(tx, w.target.rel, expectedRevisions(w.target.before, w.target.after), pendingFileRevision(w.target.abs), err.Error())
		amb.RolledForward = append([]string(nil), rolled...)
		return amb
	}
	for _, w := range rollForward {
		if w.target.after == "" {
			if err := os.Remove(w.target.abs); err != nil && !errors.Is(err, os.ErrNotExist) {
				return "", rollFailed(w, err)
			}
			rolled = append(rolled, w.target.rel)
			continue
		}
		mode := os.FileMode(0o644)
		if info, err := os.Stat(w.target.abs); err == nil {
			mode = info.Mode().Perm()
		}
		if err := writeAtomic(w.target.abs, w.data, mode); err != nil {
			return "", rollFailed(w, err)
		}
		rolled = append(rolled, w.target.rel)
	}
	if err := CompleteTransaction(scorePath, tx); err != nil {
		var amb *AmbiguousRecoveryError
		if errors.As(err, &amb) && len(rolled) > 0 {
			amb.RolledForward = append(append([]string(nil), rolled...), amb.RolledForward...)
		}
		return "", err
	}
	return "completed", nil
}
