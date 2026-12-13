package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/edit/editlog"
)

func init() {
	editlog.PublicationFailpoint = applyFailpointAlias
}

// applyFailpoint, when set, is consulted at each publication stage of a
// recoverable publish ("staged", "entry", "auxiliary", "cursor", "log") and
// may fail that stage. It is a test seam for interrupting a publication at
// every step; production code never sets it.
var applyFailpoint func(stage string) error

func publicationHook(stage string) error {
	if applyFailpoint == nil {
		return nil
	}
	return applyFailpoint(stage)
}

// publicationOutcome reports, independently, what a recoverable publish
// actually did: the entry score reached its new bytes (Published), the
// history recorded the entry or moved the cursor (HistoryRecorded), and
// the edit log holds the operation's record (LogAppended). Written is true
// when any published file is away from its starting revision, which is
// what `written` in cicada.apply.v1 has always meant.
type publicationOutcome struct {
	Published       bool
	Written         bool
	HistoryRecorded bool
	LogAppended     bool
	RolledBack      bool
	Pending         bool
	OperationID     string
}

// publicationRequest is one recoverable publication: tx (already staged
// with its snapshots) plus the score and auxiliary writes. rollbackScore
// puts the entry score back; publishAux is expected to roll its own
// auxiliary files back on failure, and the outcome re-checks every file
// against its starting revision before trusting that.
type publicationRequest struct {
	scorePath string
	// subject prefixes outcomes: "score written" for apply, "score
	// restored" for undo/redo. auxLabel names the auxiliary failure:
	// "source" for apply, the verb for undo/redo.
	subject  string
	verb     string
	auxLabel string
	tx       editlog.PendingTransaction

	publishScore  func() error
	publishAux    func() error
	rollbackScore func() error

	// logSpan, when set, starts the apply.log telemetry span; it covers
	// FinalizeHistory and AppendTransactionLog inside publishRecoverable,
	// so the span measures the edit log again (CIC-24a item 8).
	logSpan func() func()
}

func (r publicationRequest) pendingMessageParts(head string, cause error) error {
	return fmt.Errorf("%s; %w; operation %s remains pending recovery: the next writing apply, undo or redo (--write) command for this score reconciles it against the file revisions and refuses if a file was changed outside history", head, cause, r.tx.ID)
}

// discardTransaction is the rollback discard of a request-carrying
// transaction (the only way a begun publication rolls back): it proves
// every file stands at its before revision first, and refuses (leaving
// the pending record for recovery) when history, the log or a receipt
// already recorded the operation.
func discardTransaction(scorePath string, tx editlog.PendingTransaction) error {
	if tx.RequestID != "" {
		return editlog.DiscardRequestTransaction(scorePath, tx)
	}
	return editlog.DiscardPendingTransaction(scorePath, tx)
}

// applyFailpointAlias maps editlog's finalization failpoints onto the
// cmd publication stages: "before-log" fires where the old "cursor"
// stage did (after history, before the log) and "before-receipt" where
// the old "log" stage did (after the log, before the receipt). The
// newer stage names are consulted first, so a test may fail either name.
func applyFailpointAlias(stage string) error {
	if err := publicationHook(stage); err != nil {
		return err
	}
	switch stage {
	case "before-log":
		return publicationHook("cursor")
	case "before-receipt":
		return publicationHook("log")
	}
	return nil
}

// filesAtBefore reports whether every file of the transaction is back at
// its starting revision (absent counting as the empty revision).
func (r publicationRequest) filesAtBefore() bool {
	targets := []struct{ abs, before string }{{r.scorePath, r.tx.ScoreBefore}}
	dir := filepath.Dir(r.scorePath)
	for _, f := range r.tx.Files {
		targets = append(targets, struct{ abs, before string }{filepath.Join(dir, filepath.FromSlash(f.Path)), f.Before})
	}
	for _, target := range targets {
		data, err := os.ReadFile(target.abs)
		actual := ""
		if err == nil {
			actual = edits.Revision(data)
		} else if !errors.Is(err, os.ErrNotExist) {
			return false
		}
		if actual != target.before {
			return false
		}
	}
	return true
}

func (r publicationRequest) scoreRevision() string {
	data, err := os.ReadFile(r.scorePath)
	if err != nil {
		return "\x00unreadable"
	}
	return edits.Revision(data)
}

// publishRecoverable runs one publication under its pending transaction:
// the caller has already staged snapshots and the pending record, this
// exchanges the score, writes the auxiliary files, then finalizes history
// and the edit log. A failure before the exchange leaves the complete old
// state (the pending record is discarded); a failure after it leaves the
// pending record for the next command to reconcile, and the returned
// outcome says truthfully how far it got. The score-exchange error itself
// is returned unwrapped when nothing was published, so callers can still
// map revision errors to their stage.
func publishRecoverable(req publicationRequest) (publicationOutcome, error) {
	out := publicationOutcome{OperationID: req.tx.ID, Pending: true}
	if err := publicationHook("staged"); err != nil {
		return out, fmt.Errorf("nothing was published; operation %s is pending and the next writing command (--write) for this score will discard it: %w", req.tx.ID, err)
	}
	if err := req.publishScore(); err != nil {
		switch req.scoreRevision() {
		case req.tx.ScoreAfter:
			out.Published, out.Written = true, true
			return out, req.pendingMessageParts(req.subject, err)
		case req.tx.ScoreBefore:
			// Proven clean veto: nothing was exchanged, so discard the
			// record and the snapshots/folders this Begin created. The
			// discard proves every file (entry and auxiliary alike, so
			// an auxiliary-only edit is not judged by the entry alone)
			// stands at its before revision; a refusal leaves the
			// pending record for recovery.
			if derr := discardTransaction(req.scorePath, req.tx); derr == nil {
				out.Pending = false
			}
		}
		return out, err
	}
	out.Published, out.Written = true, true
	if err := publicationHook("entry"); err != nil {
		return out, req.pendingMessageParts(req.subject, err)
	}
	if req.publishAux != nil {
		if err := req.publishAux(); err != nil {
			auxErr := fmt.Errorf("%s auxiliary write failed: %w", req.auxLabel, err)
			var rollbackErr error
			if req.rollbackScore != nil {
				rollbackErr = req.rollbackScore()
			}
			if rollbackErr == nil && req.filesAtBefore() {
				out.Published, out.Written, out.RolledBack = false, false, true
				if derr := discardTransaction(req.scorePath, req.tx); derr == nil {
					out.Pending = false
					return out, fmt.Errorf("%s; the score was restored and nothing was recorded", auxErr)
				} else {
					// History/log/a receipt already recorded it: leave
					// the pending record for recovery, do not clear it.
					out.Pending = true
				}
			}
			out.Published = req.scoreRevision() == req.tx.ScoreAfter
			parts := []string{auxErr.Error()}
			if rollbackErr != nil {
				parts = append(parts, fmt.Sprintf("source rollback failed: %v", rollbackErr))
			}
			parts = append(parts, fmt.Sprintf("operation %s remains pending recovery: the next writing apply, undo or redo (--write) command for this score reconciles it against the file revisions and refuses if a file was changed outside history", req.tx.ID))
			return out, errors.New(req.subject + "; " + strings.Join(parts, "; "))
		}
	}
	if err := publicationHook("auxiliary"); err != nil {
		return out, req.pendingMessageParts(req.subject, err)
	}
	endLog := func() {}
	if req.logSpan != nil {
		endLog = req.logSpan()
	}
	// One finalization entry point: history, audit record, request
	// receipt, generation advance, then the pending record clears.
	// The editlog failpoints are aliased onto the cmd stage names so a
	// test can still interrupt at "cursor" (after history) and "log"
	// (after the audit record) as well as at the receipt and generation
	// steps.
	fout, ferr := editlog.FinalizeTransaction(req.scorePath, req.tx)
	endLog()
	out.HistoryRecorded = fout.History == editlog.FinalizeStepDone || fout.History == editlog.FinalizeStepAlreadyDone
	out.LogAppended = fout.Log == editlog.FinalizeStepDone || fout.Log == editlog.FinalizeStepAlreadyDone
	if ferr != nil {
		out.Pending = !fout.PendingCleared
		return out, req.pendingMessageParts(req.subject+"; finalizing the publication failed", ferr)
	}
	out.Pending = false
	return out, nil
}

// acquirePublicationLock takes the project publication lock (see
// editlog.AcquirePublicationLock). A busy lock refuses with the
// publication_busy stage naming the project; callers hold the returned
// lock from reconcile through the log append and the pending clear.
func acquirePublicationLock(scorePath string) (*editlog.PublicationLock, error) {
	lock, err := editlog.AcquirePublicationLock(scorePath)
	if err != nil {
		if errors.Is(err, editlog.ErrPublicationBusy) {
			return nil, &applyFailure{stage: "publication_busy", err: err}
		}
		return nil, err
	}
	return lock, nil
}

// notePendingPreview is the preview/dry-run handling of a pending record
// (CIC-24a item 3): best-effort report it in the receipt and change
// nothing. Previews never reconcile, and a .cicada that cannot be read
// simply reports no record, so a preview never fails on it.
func notePendingPreview(result *applyResult, scorePath string) {
	tx, found, err := editlog.LoadPendingTransaction(scorePath)
	if err == nil && found {
		result.operationID = tx.ID
		result.recoveryPending = true
	}
}

// reconcilePending runs recovery before a write command reads the score
// and reports what it did (CIC-24a2 Finding 1). Callers invoke it only
// while holding the publication lock, on paths that write, so a record
// found here is provably orphaned. An ambiguous pending record refuses
// the command under the write stage, naming the operation (when known)
// in result's outcome fields via the returned error.
func reconcilePending(scorePath string) (editlog.PendingRecovery, error) {
	rec, err := editlog.ReconcileProjectPending(scorePath)
	if err != nil {
		var ambiguous *editlog.AmbiguousRecoveryError
		if errors.As(err, &ambiguous) && ambiguous.OperationID != "" {
			return rec, &pendingRecoveryError{operationID: ambiguous.OperationID, err: err}
		}
		return rec, err
	}
	return rec, nil
}

// recoveredFailure is the refusal a writing command returns after its
// reconcile completed or discarded an earlier operation (CIC-24a2
// Finding 1): the command stops before its own work, so one retried
// undo takes exactly one Undo step. The message states the one resend
// rule (CIC-24a4): resend unchanged with the same revision, and decide
// from revision_after on a revision_mismatch -- never from whose
// operation_id the recovery named.
func recoveredFailure(rec editlog.PendingRecovery) error {
	return fmt.Errorf("pending operation %s was %s by recovery; no further work was done: resend the identical request unchanged (same request_id and preconditions)", rec.OperationID, rec.Outcome)
}

type pendingRecoveryError struct {
	operationID string
	err         error
}

func (e *pendingRecoveryError) Error() string { return e.err.Error() }
func (e *pendingRecoveryError) Unwrap() error { return e.err }
