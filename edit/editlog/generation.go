package editlog

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"m31labs.dev/cicada/edit"
)

// PublicationVersion is the version of .cicada/publication.json.
const PublicationVersion = 1

// PendingPublication is the pending-publication pointer inside
// publication.json: which entry score the pending transaction belongs
// to (project-relative, slash-separated, when it is inside the project)
// and the request it carries.
type PendingPublication struct {
	EntryScore       string `json:"entry_score"`
	OperationID      string `json:"operation_id"`
	Kind             string `json:"kind"`
	RequestID        string `json:"request_id,omitempty"`
	RequestHash      string `json:"request_hash,omitempty"`
	GenerationBefore string `json:"generation_before,omitempty"`
	GenerationAfter  string `json:"generation_after,omitempty"`
}

// PublicationState is .cicada/publication.json at the project root: the
// current project generation and any pending publication. A project
// with no file is at generation "0" with nothing pending.
type PublicationState struct {
	Version    int                 `json:"version"`
	Generation string              `json:"generation"`
	Pending    *PendingPublication `json:"pending,omitempty"`
	// LastOperationID, LastGenerationAfter and LastEntryScore record
	// the last generation advance in the same atomic write that
	// advanced the generation and cleared the pending pointer
	// (CIC-24b2 Finding 2): they are the project-wide evidence that
	// that operation's generation step already happened, and the
	// entry score a leftover per-score record of it belongs to.
	LastOperationID     string `json:"last_operation_id,omitempty"`
	LastGenerationAfter string `json:"last_generation_after,omitempty"`
	LastEntryScore      string `json:"last_entry_score,omitempty"`
}

// GenerationMismatchError reports that the project generation is not
// the one a write was staged against (a stale precondition). Its code
// is revision_mismatch: the write was refused and did not commit.
type GenerationMismatchError struct {
	OperationID string
	Current     string
	Expected    string
	After       string
}

func (e *GenerationMismatchError) Error() string {
	if e.OperationID != "" {
		return fmt.Sprintf("publication generation is %s, transaction %s was staged against %s; refusing", e.Current, e.OperationID, e.Expected)
	}
	return fmt.Sprintf("publication generation is %s, expected %s; refusing", e.Current, e.Expected)
}

// Code classifies this refusal for the JSON outcome mapping.
func (e *GenerationMismatchError) Code() string { return "revision_mismatch" }

// InvalidGenerationError reports a generation that is not an unsigned
// decimal string in canonical form. Its code is usage.
type InvalidGenerationError struct {
	Generation string
}

func (e *InvalidGenerationError) Error() string {
	return fmt.Sprintf("generation %q is not an unsigned decimal string", e.Generation)
}

// Code classifies this refusal for the JSON outcome mapping.
func (e *InvalidGenerationError) Code() string { return "usage" }

// entryScoreName is the project-relative (or absolute) entry-score path
// recorded in publication.json for a transaction begun from scorePath.
func entryScoreName(scorePath string) string {
	root := canonicalProjectRoot(scorePath)
	entry := scorePath
	if abs, absErr := filepath.Abs(scorePath); absErr == nil {
		if rel, relErr := filepath.Rel(root, abs); relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			entry = filepath.ToSlash(rel)
		} else {
			entry = filepath.ToSlash(abs)
		}
	}
	return entry
}

// publicationEntryPath resolves a recorded entry score to an absolute
// path (against the project root of scorePath when relative).
func publicationEntryPath(scorePath, entry string) string {
	if filepath.IsAbs(entry) {
		return filepath.FromSlash(entry)
	}
	return filepath.Join(canonicalProjectRoot(scorePath), filepath.FromSlash(entry))
}

// compareGeneration orders two canonical generations numerically
// (by length, then lexically): -1, 0 or 1.
func compareGeneration(a, b string) int {
	if len(a) != len(b) {
		if len(a) < len(b) {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}

// livePendingPointerError refuses when publication.json's pointer names
// a pending operation whose per-score record still exists (the pointer
// is the single project-wide authority, CIC-24b2 Finding 3). A stale
// pointer -- its entry score has no record with that operation ID --
// is not an error: the caller overwrites/clears it.
func livePendingPointerError(scorePath string, state PublicationState) error {
	if state.Pending == nil || state.Pending.OperationID == "" {
		return nil
	}
	entry := publicationEntryPath(scorePath, state.Pending.EntryScore)
	tx, found, err := LoadPendingTransaction(entry)
	if err != nil {
		return &AmbiguousRecoveryError{OperationID: state.Pending.OperationID, Detail: fmt.Sprintf("publication.json names pending operation %s (entry score %s) but its pending record cannot be read: %v", state.Pending.OperationID, state.Pending.EntryScore, err)}
	}
	if !found || tx.ID != state.Pending.OperationID {
		return nil // stale pointer: provably no record for that operation
	}
	detail := fmt.Sprintf("publication.json still names pending operation %s (entry score %s); reconcile it before beginning another publication", state.Pending.OperationID, state.Pending.EntryScore)
	if state.Pending.RequestID != "" {
		detail = fmt.Sprintf("publication.json still names pending operation %s (entry score %s, request_id %s); reconcile it before beginning another publication", state.Pending.OperationID, state.Pending.EntryScore, state.Pending.RequestID)
	}
	return &AmbiguousRecoveryError{OperationID: state.Pending.OperationID, Detail: detail}
}

// CorruptPublicationError reports that publication.json cannot be
// decoded or names an invalid generation. It is a named refusal, never
// a silent reset to "0".
type CorruptPublicationError struct {
	Path   string
	Detail string
}

func (e *CorruptPublicationError) Error() string {
	return fmt.Sprintf("corrupt publication record %s: %s", e.Path, e.Detail)
}

// ProjectMetadataDir is the project's .cicada folder: the canonical
// project root (the folder holding cicada.mod, or the entry score's
// folder) plus ".cicada". Generation and the request registry live
// there, shared by every entry score of the project.
func ProjectMetadataDir(scorePath string) string {
	return filepath.Join(canonicalProjectRoot(scorePath), ".cicada")
}

// PublicationPath is .cicada/publication.json at the project root.
func PublicationPath(scorePath string) string {
	return filepath.Join(ProjectMetadataDir(scorePath), "publication.json")
}

// LoadPublication reads publication.json. found is false when the
// project has none yet; a corrupt record is a CorruptPublicationError.
func LoadPublication(scorePath string) (PublicationState, bool, error) {
	path := PublicationPath(scorePath)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return PublicationState{}, false, nil
	}
	if err != nil {
		return PublicationState{}, false, err
	}
	var state PublicationState
	if err := json.Unmarshal(data, &state); err != nil {
		return PublicationState{}, false, &CorruptPublicationError{Path: path, Detail: err.Error()}
	}
	if state.Version != PublicationVersion {
		return PublicationState{}, false, &CorruptPublicationError{Path: path, Detail: fmt.Sprintf("version %d is not understood by this version (want %d)", state.Version, PublicationVersion)}
	}
	if !edit.ValidGeneration(state.Generation) {
		return PublicationState{}, false, &CorruptPublicationError{Path: path, Detail: fmt.Sprintf("generation %q is not an unsigned decimal string", state.Generation)}
	}
	return state, true, nil
}

func savePublication(scorePath string, state PublicationState) error {
	if state.Version == 0 {
		state.Version = PublicationVersion
	}
	if state.Generation == "" {
		state.Generation = "0"
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	path := PublicationPath(scorePath)
	if err := writeAtomic(path, append(data, '\n'), 0o600); err != nil {
		return err
	}
	syncDir(filepath.Dir(path))
	return nil
}

// ReadGeneration returns the project's current generation: "0" for a
// project with no publication.json. A corrupt record is an error.
func ReadGeneration(scorePath string) (string, error) {
	state, found, err := LoadPublication(scorePath)
	if err != nil || !found {
		if err != nil {
			return "", err
		}
		return "0", nil
	}
	return state.Generation, nil
}

// IncrementGeneration returns the unsigned decimal generation after
// generation, by decimal carry (no width limit, so JavaScript clients
// comparing strings never see precision loss here).
func IncrementGeneration(generation string) (string, error) {
	if !edit.ValidGeneration(generation) {
		return "", &InvalidGenerationError{Generation: generation}
	}
	digits := []byte(generation)
	for i := len(digits) - 1; ; i-- {
		if digits[i] < '9' {
			digits[i]++
			break
		}
		digits[i] = '0'
		if i == 0 {
			digits = append([]byte{'1'}, digits...)
			break
		}
	}
	trimmed := strings.TrimLeft(string(digits), "0")
	if trimmed == "" {
		return "0", nil
	}
	return trimmed, nil
}

// AdvanceGeneration moves the project generation from before to after,
// atomically. It is idempotent: a record already at after is success
// (recovery finishing a crashed publication), and a record at neither
// is a named refusal. The pending pointer is preserved; clearing it is
// ClearPublicationPending's step.
func AdvanceGeneration(scorePath, before, after string) error {
	if !edit.ValidGeneration(before) {
		return &InvalidGenerationError{Generation: before}
	}
	if !edit.ValidGeneration(after) {
		return &InvalidGenerationError{Generation: after}
	}
	state, found, err := LoadPublication(scorePath)
	if err != nil {
		return err
	}
	if !found {
		state = PublicationState{Version: PublicationVersion, Generation: "0"}
	}
	switch state.Generation {
	case after:
		return nil
	case before:
		// advance below
	default:
		return &GenerationMismatchError{Current: state.Generation, Expected: before, After: after}
	}
	state.Generation = after
	return savePublication(scorePath, state)
}

// setPublicationPending records tx as the project's pending publication
// (with its entry-score path), preserving the current generation. It
// refuses with a recovery_conflict when the pointer already names a
// different, still-pending operation (CIC-24b2 Finding 3: two
// publications must never stage against the same generation), and
// with a typed revision_mismatch when the generation has moved. A
// stale pointer (its entry score provably has no pending record with
// that ID) is overwritten.
func setPublicationPending(scorePath string, tx PendingTransaction) error {
	state, found, err := LoadPublication(scorePath)
	if err != nil {
		return err
	}
	if !found {
		state = PublicationState{Version: PublicationVersion, Generation: "0"}
	}
	// A pointer naming this same operation is our own (idempotent
	// re-record); any other live pointer blocks this publication.
	if state.Pending == nil || state.Pending.OperationID != tx.ID {
		if conflict := livePendingPointerError(scorePath, state); conflict != nil {
			return conflict
		}
	}
	if tx.GenerationBefore != "" {
		// The generation on disk must still be the one the transaction
		// was staged against; anything else means another writer ran.
		if state.Generation != tx.GenerationBefore {
			return &GenerationMismatchError{OperationID: tx.ID, Current: state.Generation, Expected: tx.GenerationBefore, After: tx.GenerationAfter}
		}
	}
	state.Pending = &PendingPublication{
		EntryScore:       entryScoreName(scorePath),
		OperationID:      tx.ID,
		Kind:             tx.Kind,
		RequestID:        tx.RequestID,
		RequestHash:      tx.RequestHash,
		GenerationBefore: tx.GenerationBefore,
		GenerationAfter:  tx.GenerationAfter,
	}
	return savePublication(scorePath, state)
}

// checkPublicationBegin refuses a Begin*WithRequest before any snapshot
// is written: a live pending pointer naming another operation is a
// recovery_conflict, and a generation other than the staged
// GenerationBefore is a typed revision_mismatch (CIC-24b2 Findings
// 3 and 7).
func checkPublicationBegin(scorePath string, resolved TransactionRequest) error {
	state, found, err := LoadPublication(scorePath)
	if err != nil {
		return err
	}
	generation := "0"
	if found {
		generation = state.Generation
		if conflict := livePendingPointerError(scorePath, state); conflict != nil {
			return conflict
		}
	}
	if resolved.GenerationBefore != "" && generation != resolved.GenerationBefore {
		return &GenerationMismatchError{Current: generation, Expected: resolved.GenerationBefore, After: resolved.GenerationAfter}
	}
	return nil
}

// ClearPublicationPending clears the pending pointer when it names
// operationID. A pointer naming a different operation is left alone.
func ClearPublicationPending(scorePath, operationID string) error {
	state, found, err := LoadPublication(scorePath)
	if err != nil || !found {
		return err
	}
	if state.Pending == nil || state.Pending.OperationID != operationID {
		return nil
	}
	state.Pending = nil
	return savePublication(scorePath, state)
}
