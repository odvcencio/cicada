package editlog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"m31labs.dev/cicada/edit"
)

// Terminal receipt outcomes stored in the request registry.
const (
	RequestOutcomeCommitted = "committed"
	RequestOutcomeUnchanged = "unchanged"
)

// RequestLookup kinds returned by LookupRequest.
const (
	RequestAbsent   = "absent"
	RequestReplay   = "replay"
	RequestConflict = "conflict"
)

// TransactionRequest is the request identity one publication carries:
// the client-chosen request ID, its fingerprint, the intended terminal
// receipt (opaque JSON bytes the caller supplies; replayed verbatim),
// and the before/after project generations. An empty TransactionRequest
// is the pre-request path: no receipt, no generation advance. When
// RequestID is set, RequestHash and Receipt are required, Outcome
// defaults to committed, and empty generations are filled from the
// project (before = current, after = before+1, or before itself for an
// unchanged write).
type TransactionRequest struct {
	RequestID        string
	RequestHash      string
	Receipt          json.RawMessage
	Outcome          string
	GenerationBefore string
	GenerationAfter  string
}

// RequestReceipt is one terminal record in .cicada/requests/.
type RequestReceipt struct {
	RequestID   string          `json:"request_id"`
	RequestHash string          `json:"request_hash"`
	Outcome     string          `json:"outcome"`
	Receipt     json.RawMessage `json:"receipt"`
}

// RequestLookup is what LookupRequest found for a request ID.
type RequestLookup struct {
	Kind    string
	Receipt RequestReceipt
}

// RequestConflictError reports that a request ID is already bound to a
// different request_hash (or a different receipt): the same ID with a
// different body never executes.
type RequestConflictError struct {
	RequestID     string
	ExistingHash  string
	RequestedHash string
	Detail        string
}

// Code classifies this refusal for the JSON outcome mapping.
func (e *RequestConflictError) Code() string { return "request_id_conflict" }

func (e *RequestConflictError) Error() string {
	if e.Detail != "" {
		return fmt.Sprintf("request_id %s conflict: %s", e.RequestID, e.Detail)
	}
	return fmt.Sprintf("request_id %s conflict: already bound to request_hash %s, not %s", e.RequestID, e.ExistingHash, e.RequestedHash)
}

// RequestReplayError reports that a request_id already has a terminal
// receipt for the same request_hash (and receipt and outcome): the
// write already happened, so Begin*WithRequest refuses and the caller
// replays the stored receipt (via LookupRequest) instead of writing
// again. It is a programming error in a caller that begins a write
// without doing the step-4 lookup under the lock first (CIC-24b3
// Finding 5), never a second execution.
type RequestReplayError struct {
	RequestID   string
	RequestHash string
	Outcome     string
	Receipt     json.RawMessage
}

// RequestAlreadyCommittedError is RequestReplayError under the name
// of the state it reports.
type RequestAlreadyCommittedError = RequestReplayError

// Code classifies this refusal for the JSON outcome mapping: the
// reply is a replay of the stored terminal receipt.
func (e *RequestReplayError) Code() string { return "request_replay" }

func (e *RequestReplayError) Error() string {
	return fmt.Sprintf("request_id %s already has a terminal receipt (outcome %s, request_hash %s); replay the stored receipt instead of writing again", e.RequestID, e.Outcome, e.RequestHash)
}

// CorruptRequestError reports that a request registry file cannot be
// read as a terminal receipt (torn, truncated or contradicting its
// filename). Lookup refuses with it; a corrupt receipt is never
// treated as absent.
type CorruptRequestError struct {
	Path      string
	RequestID string
	Detail    string
}

func (e *CorruptRequestError) Error() string {
	return fmt.Sprintf("corrupt request receipt %s (request_id %s): %s", e.Path, e.RequestID, e.Detail)
}

// RequestsDir is the project request registry folder.
func RequestsDir(scorePath string) string {
	return filepath.Join(ProjectMetadataDir(scorePath), "requests")
}

// RequestPath is the registry file for one request ID.
func RequestPath(scorePath, requestID string) string {
	return filepath.Join(RequestsDir(scorePath), requestID+".json")
}

func validRequestHash(hash string) bool {
	if len(hash) != 64 {
		return false
	}
	for i := 0; i < len(hash); i++ {
		c := hash[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// refuseTerminalRequest is the Begin*WithRequest guard against a
// request_id that already has a terminal receipt (CIC-24b3 Finding
// 5): with the same hash, receipt and outcome it returns a
// *RequestReplayError carrying the stored receipt; with a different
// hash (or a different receipt/outcome for the same hash) a
// *RequestConflictError. A corrupt registry record is returned as
// its *CorruptRequestError, never treated as absent. No record and
// no error means the request may begin.
func refuseTerminalRequest(scorePath string, resolved TransactionRequest) error {
	stored, found, err := lookupRequestRecord(scorePath, resolved.RequestID)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	if stored.RequestHash != resolved.RequestHash {
		return &RequestConflictError{RequestID: resolved.RequestID, ExistingHash: stored.RequestHash, RequestedHash: resolved.RequestHash}
	}
	if stored.Outcome != resolved.Outcome || !bytes.Equal(canonicalReceiptBytes(stored.Receipt), canonicalReceiptBytes(resolved.Receipt)) {
		return &RequestConflictError{RequestID: resolved.RequestID, ExistingHash: stored.RequestHash, RequestedHash: resolved.RequestHash, Detail: "a different receipt or outcome is already stored for this request_id and request_hash"}
	}
	return &RequestReplayError{RequestID: stored.RequestID, RequestHash: stored.RequestHash, Outcome: stored.Outcome, Receipt: stored.Receipt}
}

// resolveTransactionRequest validates req and fills its generations
// from the project's current generation when unset. has is false for
// the empty (pre-request) TransactionRequest.
func resolveTransactionRequest(scorePath string, req TransactionRequest) (TransactionRequest, bool, error) {
	if req.RequestID == "" {
		if req.RequestHash != "" || len(req.Receipt) > 0 || req.Outcome != "" || req.GenerationBefore != "" || req.GenerationAfter != "" {
			return req, false, fmt.Errorf("transaction request carries request details but no request_id")
		}
		return req, false, nil
	}
	if !edit.ValidRequestID(req.RequestID) {
		return req, false, fmt.Errorf("request_id %q is not 32 lowercase hexadecimal characters", req.RequestID)
	}
	if !validRequestHash(req.RequestHash) {
		return req, false, fmt.Errorf("request_hash for request_id %s is not 64 lowercase hexadecimal characters", req.RequestID)
	}
	if len(bytes.TrimSpace(req.Receipt)) == 0 || !json.Valid(req.Receipt) {
		return req, false, fmt.Errorf("request_id %s carries no valid JSON receipt", req.RequestID)
	}
	if req.Outcome == "" {
		req.Outcome = RequestOutcomeCommitted
	}
	if req.Outcome != RequestOutcomeCommitted && req.Outcome != RequestOutcomeUnchanged {
		return req, false, fmt.Errorf("request_id %s outcome %q is neither committed nor unchanged", req.RequestID, req.Outcome)
	}
	if req.GenerationBefore == "" {
		current, err := ReadGeneration(scorePath)
		if err != nil {
			return req, false, err
		}
		req.GenerationBefore = current
	}
	if !edit.ValidGeneration(req.GenerationBefore) {
		return req, false, &InvalidGenerationError{Generation: req.GenerationBefore}
	}
	wantAfter := req.GenerationBefore
	if req.Outcome == RequestOutcomeCommitted {
		next, err := IncrementGeneration(req.GenerationBefore)
		if err != nil {
			return req, false, err
		}
		wantAfter = next
	}
	if req.GenerationAfter == "" {
		req.GenerationAfter = wantAfter
	}
	if req.GenerationAfter != wantAfter {
		return req, false, fmt.Errorf("request_id %s generation_after %q does not follow generation %q for outcome %s (want %s)", req.RequestID, req.GenerationAfter, req.GenerationBefore, req.Outcome, wantAfter)
	}
	return req, true, nil
}

// applyTransactionRequest stamps the resolved request onto tx and its
// audit record.
func applyTransactionRequest(tx *PendingTransaction, req TransactionRequest) {
	tx.RequestID = req.RequestID
	tx.RequestHash = req.RequestHash
	tx.Receipt = req.Receipt
	tx.Outcome = req.Outcome
	tx.GenerationBefore = req.GenerationBefore
	tx.GenerationAfter = req.GenerationAfter
	if tx.Log != nil {
		tx.Log.RequestID = req.RequestID
		tx.Log.RequestHash = req.RequestHash
		tx.Log.Generation = req.GenerationBefore
		tx.Log.GenerationAfter = req.GenerationAfter
	}
}

func corruptRequest(path, id, detail string) *CorruptRequestError {
	return &CorruptRequestError{Path: path, RequestID: id, Detail: detail}
}

// lookupRequestRecord is the hash-agnostic registry read: it returns
// the stored receipt for requestID (found=false when absent) and
// never treats a corrupt file as absent. Only unexported callers that
// already know the expected hash (WriteRequestReceipt, receiptPresent)
// use it; the exported LookupRequest requires the hash explicitly
// (CIC-24b2 Finding 8).
func lookupRequestRecord(scorePath, requestID string) (RequestReceipt, bool, error) {
	path := RequestPath(scorePath, requestID)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return RequestReceipt{}, false, nil
	}
	if err != nil {
		return RequestReceipt{}, false, err
	}
	var rec RequestReceipt
	if err := json.Unmarshal(data, &rec); err != nil {
		return RequestReceipt{}, false, corruptRequest(path, requestID, err.Error())
	}
	switch {
	case rec.RequestID != requestID:
		return RequestReceipt{}, false, corruptRequest(path, requestID, fmt.Sprintf("record names request_id %q", rec.RequestID))
	case !validRequestHash(rec.RequestHash):
		return RequestReceipt{}, false, corruptRequest(path, requestID, fmt.Sprintf("record names request_hash %q", rec.RequestHash))
	case rec.Outcome != RequestOutcomeCommitted && rec.Outcome != RequestOutcomeUnchanged:
		return RequestReceipt{}, false, corruptRequest(path, requestID, fmt.Sprintf("record names outcome %q", rec.Outcome))
	case len(bytes.TrimSpace(rec.Receipt)) == 0 || !json.Valid(rec.Receipt):
		return RequestReceipt{}, false, corruptRequest(path, requestID, "record carries no valid JSON receipt")
	}
	return rec, true, nil
}

// LookupRequest reads the registry for requestID. requestHash is
// required and must be a valid 64-hex fingerprint: a matching stored
// fingerprint is a replay (the stored terminal receipt), a different
// fingerprint is a conflict, and no file is absent. With every error
// the returned lookup is the zero value (Kind ""), never a guess: a
// caller that checks Kind before err cannot mistake a refusal for
// absent (CIC-24b2 Finding 8). A torn or corrupt registry file is a
// CorruptRequestError, never absent.
func LookupRequest(scorePath, requestID, requestHash string) (RequestLookup, error) {
	if !edit.ValidRequestID(requestID) {
		return RequestLookup{}, fmt.Errorf("request_id %q is not 32 lowercase hexadecimal characters", requestID)
	}
	if !validRequestHash(requestHash) {
		return RequestLookup{}, fmt.Errorf("request_hash for request_id %s is not 64 lowercase hexadecimal characters", requestID)
	}
	rec, found, err := lookupRequestRecord(scorePath, requestID)
	if err != nil {
		return RequestLookup{}, err
	}
	if !found {
		return RequestLookup{Kind: RequestAbsent}, nil
	}
	if rec.RequestHash != requestHash {
		return RequestLookup{Kind: RequestConflict, Receipt: rec}, nil
	}
	return RequestLookup{Kind: RequestReplay, Receipt: rec}, nil
}

// WriteRequestReceipt stores one terminal receipt atomically (temp
// file, rename, fsync of file and folder). Writing the same record
// again is a no-op; a different hash or receipt for the same ID is a
// RequestConflictError.
func WriteRequestReceipt(scorePath string, rec RequestReceipt) error {
	if !edit.ValidRequestID(rec.RequestID) {
		return fmt.Errorf("request_id %q is not 32 lowercase hexadecimal characters", rec.RequestID)
	}
	if !validRequestHash(rec.RequestHash) {
		return fmt.Errorf("request_hash for request_id %s is not 64 lowercase hexadecimal characters", rec.RequestID)
	}
	if rec.Outcome != RequestOutcomeCommitted && rec.Outcome != RequestOutcomeUnchanged {
		return fmt.Errorf("request_id %s outcome %q is neither committed nor unchanged", rec.RequestID, rec.Outcome)
	}
	if len(bytes.TrimSpace(rec.Receipt)) == 0 || !json.Valid(rec.Receipt) {
		return fmt.Errorf("request_id %s carries no valid JSON receipt", rec.RequestID)
	}
	stored, found, err := lookupRequestRecord(scorePath, rec.RequestID)
	if err != nil {
		return err
	}
	if found {
		old := stored
		if old.RequestHash != rec.RequestHash {
			return &RequestConflictError{RequestID: rec.RequestID, ExistingHash: old.RequestHash, RequestedHash: rec.RequestHash}
		}
		if old.Outcome != rec.Outcome || !bytes.Equal(canonicalReceiptBytes(old.Receipt), canonicalReceiptBytes(rec.Receipt)) {
			return &RequestConflictError{RequestID: rec.RequestID, ExistingHash: old.RequestHash, RequestedHash: rec.RequestHash, Detail: "a different receipt is already stored for this request_id and request_hash"}
		}
		return nil
	}
	// Compact, so the receipt bytes stored are the caller's bytes
	// without indentation the file layout would add.
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	path := RequestPath(scorePath, rec.RequestID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := writeAtomic(path, append(data, '\n'), 0o600); err != nil {
		return err
	}
	syncDir(filepath.Dir(path))
	syncDir(filepath.Dir(filepath.Dir(path)))
	return nil
}

// canonicalReceiptBytes renders a receipt in one form for equality:
// the stored receipt is re-indented on write, so byte equality with
// the caller's compact bytes would never declare a rewrite idempotent.
func canonicalReceiptBytes(receipt json.RawMessage) []byte {
	decoder := json.NewDecoder(bytes.NewReader(receipt))
	decoder.UseNumber()
	var value interface{}
	if err := decoder.Decode(&value); err != nil {
		return bytes.TrimSpace(receipt)
	}
	data, err := json.Marshal(value)
	if err != nil {
		return bytes.TrimSpace(receipt)
	}
	return data
}

// WriteTransactionReceipt persists tx's intended receipt in the
// registry. A transaction without a request is a no-op.
func WriteTransactionReceipt(scorePath string, tx PendingTransaction) error {
	if tx.RequestID == "" {
		return nil
	}
	outcome := tx.Outcome
	if outcome == "" {
		outcome = RequestOutcomeCommitted
	}
	return WriteRequestReceipt(scorePath, RequestReceipt{
		RequestID:   tx.RequestID,
		RequestHash: tx.RequestHash,
		Outcome:     outcome,
		Receipt:     tx.Receipt,
	})
}

// AdvanceTransactionGeneration advances the project generation to tx's
// recorded after-generation, clears the pending pointer for tx, and
// records last_operation_id/last_generation_after/last_entry_score --
// all in ONE atomic write of publication.json (CIC-24b2 Finding 2:
// publication.json is the single project-wide authority). Repeating
// it is a no-op. A transaction without generations is a no-op.
//
// An unchanged transaction (GenerationBefore == GenerationAfter)
// has no generation precondition and never advances or records the
// generation (CIC-24b3 Finding 1).
//
// Recovery recognition: when the pointer no longer names tx (it was
// cleared by this very step, or a sibling publication has since been
// recorded) and tx's receipt is stored, the generation step is done
// whenever the generation stands at or past tx's after-generation:
// the chain of advances passed through it. That is what unsticks a
// per-score record left behind by a crash between the pointer clear
// and the pending-file removal, even after a sibling commit.
func AdvanceTransactionGeneration(scorePath string, tx PendingTransaction) error {
	if tx.GenerationBefore == "" || tx.GenerationAfter == "" {
		return nil
	}
	if !edit.ValidGeneration(tx.GenerationBefore) {
		return &InvalidGenerationError{Generation: tx.GenerationBefore}
	}
	if !edit.ValidGeneration(tx.GenerationAfter) {
		return &InvalidGenerationError{Generation: tx.GenerationAfter}
	}
	state, found, err := LoadPublication(scorePath)
	if err != nil {
		return err
	}
	if !found {
		state = PublicationState{Version: PublicationVersion, Generation: "0"}
	}
	// An unchanged write (before == after) has no generation
	// precondition (CIC-24b3 Finding 1): it never advanced the
	// generation, so whatever generation stands now -- including one
	// a sibling commit advanced past it while this record was
	// orphaned -- is not a mismatch. Clear only its own pointer and
	// leave Generation and last_operation_* alone, so an unchanged
	// write never overwrites the evidence of the last committed
	// advance.
	if tx.GenerationBefore == tx.GenerationAfter {
		if state.Pending != nil && tx.ID != "" && state.Pending.OperationID == tx.ID {
			state.Pending = nil
			return savePublication(scorePath, state)
		}
		return nil
	}
	pointerMine := state.Pending != nil && state.Pending.OperationID == tx.ID
	pointerOther := state.Pending != nil && state.Pending.OperationID != tx.ID && state.Pending.OperationID != ""
	// Already recorded by the one atomic write (possibly with a stale
	// pointer of ours still to clear, or a sibling's pointer now
	// recorded, which is not ours to touch).
	if state.LastOperationID == tx.ID && state.LastGenerationAfter == tx.GenerationAfter && state.Generation == tx.GenerationAfter {
		if pointerMine {
			state.Pending = nil
			return savePublication(scorePath, state)
		}
		return nil
	}
	// Pointer gone (or naming a sibling): receipt stored and the
	// generation has moved strictly past ours -- our advance already
	// happened and at least one more followed it.
	if !pointerMine && tx.RequestID != "" && tx.GenerationBefore != tx.GenerationAfter &&
		compareGeneration(state.Generation, tx.GenerationAfter) > 0 && tx.receiptPresent(scorePath) {
		return nil
	}
	if pointerOther {
		return &AmbiguousRecoveryError{OperationID: state.Pending.OperationID, Detail: fmt.Sprintf("publication.json names pending operation %s (entry score %s); transaction %s cannot advance the generation while it is pending", state.Pending.OperationID, state.Pending.EntryScore, tx.ID)}
	}
	switch state.Generation {
	case tx.GenerationBefore:
		// Advance in the one atomic write below.
	case tx.GenerationAfter:
		// At our after-generation without our last_operation record:
		// an interrupted advance (or a pre-CIC-24b2 two-step advance)
		// is finished by recording it below, but only behind a
		// stored receipt -- without one, another operation's advance
		// to the same value must not be claimed as ours.
		if tx.RequestID == "" || !tx.receiptPresent(scorePath) {
			return &GenerationMismatchError{OperationID: tx.ID, Current: state.Generation, Expected: tx.GenerationBefore, After: tx.GenerationAfter}
		}
	default:
		return &GenerationMismatchError{OperationID: tx.ID, Current: state.Generation, Expected: tx.GenerationBefore, After: tx.GenerationAfter}
	}
	state.Generation = tx.GenerationAfter
	state.LastOperationID = tx.ID
	state.LastGenerationAfter = tx.GenerationAfter
	state.LastEntryScore = entryScoreName(scorePath)
	if pointerMine {
		state.Pending = nil
	}
	return savePublication(scorePath, state)
}

// generationStepRecorded reports whether tx's generation step is
// already fully recorded in state (used for FinalizeOutcome).
func generationStepRecorded(state PublicationState, tx PendingTransaction) bool {
	if tx.GenerationAfter == "" {
		return false
	}
	if state.LastOperationID == tx.ID && state.LastGenerationAfter == tx.GenerationAfter && state.Generation == tx.GenerationAfter {
		return state.Pending == nil || state.Pending.OperationID != tx.ID
	}
	return false
}

// receiptPresent reports whether tx's receipt is already stored with
// tx's own request_hash.
func (tx PendingTransaction) receiptPresent(scorePath string) bool {
	if tx.RequestID == "" {
		return false
	}
	rec, found, err := lookupRequestRecord(scorePath, tx.RequestID)
	return err == nil && found && rec.RequestHash == tx.RequestHash
}
