package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/edit/editlog"
)

// requestPreconditions are the four fields every write carries (the
// writeid contract): request_id, revision, source_revision, generation.
type requestPreconditions struct {
	RequestID      string
	Revision       string
	SourceRevision string
	Generation     string
}

func (p requestPreconditions) envelope() edits.Envelope {
	return edits.Envelope{RequestID: p.RequestID, Revision: p.Revision, SourceRevision: p.SourceRevision, Generation: p.Generation}
}

// missingPrecondition names the first missing or malformed precondition in
// contract order, or "" when all four are present and well formed.
func missingPrecondition(p requestPreconditions) string {
	switch {
	case !edits.ValidRequestID(p.RequestID):
		return "request_id"
	case p.Revision == "":
		return "revision"
	case p.SourceRevision == "":
		return "source_revision"
	case !edits.ValidGeneration(p.Generation):
		return "generation"
	}
	return ""
}

func missingPreconditionError(field string) error {
	return fmt.Errorf("write requires request_id, revision, source_revision and generation; %s is missing or malformed", field)
}

// freshRequestID returns a new client-chosen request ID: 128 random bits
// as 32 lowercase hex characters. Internal callers (asset, clip, MCP)
// generate one per logical write; CLI callers supply their own.
func freshRequestID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// fillWritePreconditions reads the current preconditions of the project at
// scorePath (whose saved entry bytes are before): both revisions, the
// current generation, and a fresh request ID. Internal callers that read
// the project themselves (asset add, clip normalize, the MCP bridge) build
// a full request this way so the mandatory write path accepts them.
func fillWritePreconditions(scorePath string, before []byte) (requestPreconditions, error) {
	source, err := capturedScoreRevision(scorePath, before)
	if err != nil {
		return requestPreconditions{}, err
	}
	generation, err := editlog.ReadGeneration(scorePath)
	if err != nil {
		return requestPreconditions{}, err
	}
	id, err := freshRequestID()
	if err != nil {
		return requestPreconditions{}, err
	}
	return requestPreconditions{
		RequestID:      id,
		Revision:       edits.Revision(before),
		SourceRevision: source,
		Generation:     generation,
	}, nil
}

// projectTarget is the canonical project-relative target a request_hash
// binds: the entry score's path from the project root (the folder holding
// .cicada), slash-separated. Two entry scores of one project hash their
// own targets; the same logical write hashes the same in every process.
func projectTarget(scorePath string) string {
	root := filepath.Dir(editlog.ProjectMetadataDir(scorePath))
	abs, err := filepath.Abs(scorePath)
	if err != nil {
		abs = scorePath
	}
	// Canonicalize the score path like the root: resolve symlinks in its
	// folder, then join the base name, so the same score hashes the same
	// however its folder was spelled (a symlinked project folder, macOS
	// /var -> /private/var, ...).
	if resolved, rerr := filepath.EvalSymlinks(filepath.Dir(abs)); rerr == nil {
		abs = filepath.Join(resolved, filepath.Base(abs))
	}
	if resolved, rerr := filepath.EvalSymlinks(root); rerr == nil {
		root = resolved
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(abs)
	}
	return filepath.ToSlash(rel)
}

// typedErrorCode classifies an editlog error by its type (never by message
// text) into the reply code of the outcome table. It returns "" for errors
// with no typed classification (the caller then uses its stage).
func typedErrorCode(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, editlog.ErrPublicationBusy) {
		return "publication_busy"
	}
	var replay *editlog.RequestReplayError
	if errors.As(err, &replay) {
		return "request_replay"
	}
	var conflict *editlog.RequestConflictError
	if errors.As(err, &conflict) {
		return "request_id_conflict"
	}
	var ambiguous *editlog.AmbiguousRecoveryError
	if errors.As(err, &ambiguous) {
		return "recovery_conflict"
	}
	var generation *editlog.GenerationMismatchError
	if errors.As(err, &generation) {
		return "revision_mismatch"
	}
	var invalid *editlog.InvalidGenerationError
	if errors.As(err, &invalid) {
		return "usage"
	}
	var corrupt *editlog.CorruptRequestError
	if errors.As(err, &corrupt) {
		return "recovery_conflict"
	}
	var corruptPublication *editlog.CorruptPublicationError
	if errors.As(err, &corruptPublication) {
		return "recovery_conflict"
	}
	return ""
}

// outcomeForCode maps a refusal code to its outcome (the contract table).
// Success outcomes ("committed", "unchanged") are not codes and never
// reach this function.
func outcomeForCode(code string) string {
	switch code {
	case "request_id_conflict", "recovery_conflict":
		return "conflict"
	case "publication_busy", "recovered", "read", "write":
		return "unknown"
	case "usage", "decode", "intent_refused", "invalid_result",
		"nothing_to_undo", "nothing_to_redo", "revision_mismatch", "source_unavailable":
		return "refused"
	}
	return ""
}

// writeAdmission is one admitted write request (project_request.go is the
// one admission and publication path for CLI writes): the lock is held
// from admission until the caller returns, reconcile has run, and the
// request has been looked up. Exactly one of replay, recovered or a plain
// admission (none of them) describes the outcome; err carries a refusal
// classified by typedErrorCode.
type writeAdmission struct {
	studioTx   *editlog.PendingTransaction
	lock       *editlog.PublicationLock
	pre        requestPreconditions
	hash       string
	generation    string // project generation after reconcile, under the lock
	replayDoc     *applyDocument
	replayRaw     json.RawMessage
	replayOutcome string
	recovered     *editlog.PendingRecovery
	reconcile  editlog.PendingRecovery
}

func (a *writeAdmission) close() {
	if a != nil && a.lock != nil {
		_ = a.lock.Close()
		a.lock = nil
	}
}

// readGenerationBestEffort reads the project generation for a preview or
// refusal reply without creating anything: "" when it cannot be read (a
// preview then shows its diff but cannot supply a write precondition).
func readGenerationBestEffort(scorePath string) string {
	generation, err := editlog.ReadGeneration(scorePath)
	if err != nil {
		return ""
	}
	return generation
}

// admitWriteRequest is steps 2-5 of the publication order: take the
// project lock, reconcile any pending publication (project-wide), look
// up the request_id before any revision, cursor or draft check, and
// finally report a recovery that settled another operation. The caller
// holds the returned lock (close it) through preparation and publication.
// A non-nil err is a refusal or a replay signal to act on; code is its
// typed classification ("" means the caller's stage applies).
func admitWriteRequest(scorePath string, pre requestPreconditions, hash string) (*writeAdmission, string, error) {
	adm := &writeAdmission{pre: pre, hash: hash}
	lock, err := editlog.AcquirePublicationLock(scorePath)
	if err != nil {
		if code := typedErrorCode(err); code != "" {
			return adm, code, err
		}
		return adm, "write", err
	}
	adm.lock = lock
	rec, err := editlog.ReconcileProjectPending(scorePath)
	adm.reconcile = rec
	if err != nil {
		code := typedErrorCode(err)
		if code == "" {
			code = "write"
		}
		return adm, code, err
	}
	generation, err := editlog.ReadGeneration(scorePath)
	if err != nil {
		return adm, "recovery_conflict", err
	}
	adm.generation = generation
	lookup, err := editlog.LookupRequest(scorePath, pre.RequestID, hash)
	if err != nil {
		code := typedErrorCode(err)
		if code == "" {
			code = "recovery_conflict"
		}
		return adm, code, err
	}
	switch lookup.Kind {
	case editlog.RequestReplay:
		doc, derr := decodeStoredReceipt(lookup.Receipt.Receipt)
		if derr != nil {
			return adm, "recovery_conflict", derr
		}
		if lookup.Receipt.Outcome != "" {
			doc.Outcome = lookup.Receipt.Outcome
		}
		adm.replayDoc = doc
		adm.replayRaw = lookup.Receipt.Receipt
		adm.replayOutcome = lookup.Receipt.Outcome
		return adm, "request_replay", nil
	case editlog.RequestConflict:
		return adm, "request_id_conflict", &editlog.RequestConflictError{
			RequestID: pre.RequestID, ExistingHash: lookup.Receipt.RequestHash, RequestedHash: hash,
		}
	}
	// Recovery settled another operation: this invocation did no work of
	// its own, so it stops with recovered and the identical resend runs.
	// A settled operation carrying this same request_id was discarded
	// (a completed one would have replayed above), so this request may
	// still run.
	for _, settled := range settledEntries(rec) {
		if settled.RequestID != pre.RequestID {
			recovered := rec
			adm.recovered = &recovered
			return adm, "recovered", recoveredFailure(rec)
		}
	}
	return adm, "", nil
}

func settledEntries(rec editlog.PendingRecovery) []editlog.PendingRecovery {
	if len(rec.Settled) > 0 {
		return rec.Settled
	}
	if rec.Outcome != "" {
		return []editlog.PendingRecovery{rec}
	}
	return nil
}

// decodeStoredReceipt decodes a stored terminal receipt (an applyDocument
// this binary wrote) for a replay reply.
func decodeStoredReceipt(receipt []byte) (*applyDocument, error) {
	var doc applyDocument
	if err := json.Unmarshal(receipt, &doc); err != nil {
		return nil, fmt.Errorf("corrupt stored receipt: %w", err)
	}
	return &doc, nil
}

// beginErrorCode classifies a Begin*WithRequest failure by type: a replay
// signal, a conflict, a recovery conflict, a stale generation, or usage
// for a malformed generation; "" leaves the caller's write stage.
func beginErrorCode(err error) string {
	return typedErrorCode(err)
}

// transactionRequestFor builds the editlog.TransactionRequest for a write
// whose intended receipt is the success document of result (already
// carrying request_id, generation, generation_after and outcome).
func transactionRequestFor(result *applyResult, adm *writeAdmission, outcome string) (editlog.TransactionRequest, error) {
	res := *result
	if outcome == editlog.RequestOutcomeCommitted {
		res.written = true
		res.published = true
		res.historyRecorded = true
		res.logAppended = true
	}
	doc := applyResultDocument(res, nil)
	receipt, err := json.Marshal(doc)
	if err != nil {
		return editlog.TransactionRequest{}, err
	}
	return editlog.TransactionRequest{
		RequestID:        adm.pre.RequestID,
		RequestHash:      adm.hash,
		Receipt:          receipt,
		Outcome:          outcome,
		GenerationBefore: adm.pre.Generation,
		GenerationAfter:  result.generationAfter,
	}, nil
}

// noteAdmissionReplay copies a replay admission into result.
func (r *applyResult) noteAdmissionReplay(adm *writeAdmission) {
	r.replayed = true
	r.replayDoc = adm.replayDoc
	r.requestID = adm.pre.RequestID
	r.generation = adm.generation
	r.currentGeneration = adm.generation
	if adm.replayDoc != nil {
		r.generationAfter = adm.replayDoc.GenerationAfter
		r.outcome = adm.replayDoc.Outcome
		r.revisionBefore = adm.replayDoc.RevisionBefore
		r.revisionAfter = adm.replayDoc.RevisionAfter
		r.sourceRevision = adm.replayDoc.SourceRevision
		r.sourceRevisionAfter = adm.replayDoc.SourceRevisionAfter
		r.label = adm.replayDoc.Label
		r.files = append([]string(nil), adm.replayDoc.Files...)
	}
}

// noteAdmission copies admission facts (generation, request) into result.
func (r *applyResult) noteAdmission(adm *writeAdmission) {
	if adm == nil {
		return
	}
	r.requestID = adm.pre.RequestID
	if adm.generation != "" {
		r.generation = adm.generation
	}
}

// setCommittedFields marks result as a committed write: outcome committed
// and generation_after one past the requested generation.
func (r *applyResult) setCommittedFields(pre requestPreconditions) error {
	after, err := editlog.IncrementGeneration(pre.Generation)
	if err != nil {
		return err
	}
	r.outcome = editlog.RequestOutcomeCommitted
	r.requestID = pre.RequestID
	r.generation = pre.Generation
	r.generationAfter = after
	return nil
}

// setUnchangedFields marks result as an unchanged write: it still gets a
// terminal receipt, but the generation does not move.
func (r *applyResult) setUnchangedFields(pre requestPreconditions) {
	r.outcome = editlog.RequestOutcomeUnchanged
	r.requestID = pre.RequestID
	r.generation = pre.Generation
	r.generationAfter = pre.Generation
}
