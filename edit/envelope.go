package edit

import (
	"bytes"
	"encoding/json"
	"fmt"
)

const EnvelopeVersion = 1

// Envelope is the versioned, attributed carrier of intents (spec 7.1, 7.6).
type Envelope struct {
	Version  int
	Revision string // revision the intents were computed against; "" skips the check in Apply (cicada apply fills it)
	// SourceRevision is the project revision the intents were computed
	// against: project.Sources.ScoreRevision() over the score files, the
	// manifest and the imported library definitions (sample payloads
	// excluded). "" checks none. cicada apply and Studio refuse the batch
	// when the saved definitions have changed since.
	SourceRevision string
	// RequestID is the client-chosen identity of one logical write: 32
	// lowercase hex characters (128 random bits). A resend carrying the
	// same ID replays its terminal receipt instead of writing again.
	RequestID string
	// Generation is the project generation the write was computed
	// against, an unsigned decimal string; "0" for a project that has
	// none yet. See editlog.ReadGeneration.
	Generation string
	Author     string
	Session    string
	DryRun     bool
	Intents    []Intent
	// rawIntents carries the client's original intent JSON bytes,
	// captured at decode time (Finding 9): RequestHash hashes these
	// (after canonicalization), never this binary's re-encoding of the
	// decoded structs, so a later release that changes a struct's
	// encoding cannot turn a stored receipt into a false conflict.
	// It is nil for programmatically built envelopes, and stale when
	// Intents is replaced wholesale (RequestHash then re-encodes).
	rawIntents []json.RawMessage
	// Revisions names, for other source files of the project, the revision
	// each was at when the intents were computed (cicada apply --json reports
	// them as file_revisions). The host refuses the batch when a listed file
	// has changed since; nil checks none.
	Revisions []FileRevision
}

// FileRevision is a source file's revision, by its path as cicada apply
// --json writes paths.
type FileRevision struct {
	Path     string `json:"path"`
	Revision string `json:"revision"`
}

type envelopeWire struct {
	Version        int               `json:"version"`
	Revision       string            `json:"revision,omitempty"`
	SourceRevision string            `json:"source_revision,omitempty"`
	RequestID      string            `json:"request_id,omitempty"`
	Generation     string            `json:"generation,omitempty"`
	Author         string            `json:"author,omitempty"`
	Session        string            `json:"session,omitempty"`
	DryRun         bool              `json:"dryrun,omitempty"`
	Revisions      []FileRevision    `json:"revisions,omitempty"`
	Intents        []json.RawMessage `json:"intents"`
}

// ValidRequestID reports whether id is exactly 32 lowercase hexadecimal
// characters, the form of a client-chosen request ID.
func ValidRequestID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// ValidGeneration reports whether generation is an unsigned decimal
// string ("0", "1", ...), the form of a project generation.
func ValidGeneration(generation string) bool {
	if generation == "" {
		return false
	}
	// One canonical form: no leading zeros except "0" itself, so a
	// generation compares equal exactly when it is the same number.
	if len(generation) > 1 && generation[0] == '0' {
		return false
	}
	for i := 0; i < len(generation); i++ {
		if generation[i] < '0' || generation[i] > '9' {
			return false
		}
	}
	return true
}

// MissingWritePrecondition names the first write precondition a write
// envelope is missing or carries malformed, in contract order
// (request_id, revision, source_revision, generation), or "" when all
// four are present and well formed. Writes refuse on a non-empty result
// naming the field; previews and reads take none of them.
func (e Envelope) MissingWritePrecondition() string {
	switch {
	case !ValidRequestID(e.RequestID):
		return "request_id"
	case e.Revision == "":
		return "revision"
	case e.SourceRevision == "":
		return "source_revision"
	case !ValidGeneration(e.Generation):
		return "generation"
	}
	return ""
}

func (e Envelope) MarshalJSON() ([]byte, error) {
	raw, err := e.RawIntents()
	if err != nil {
		return nil, err
	}
	return json.Marshal(envelopeWire{Version: e.Version, Revision: e.Revision, SourceRevision: e.SourceRevision, RequestID: e.RequestID, Generation: e.Generation, Author: e.Author, Session: e.Session, DryRun: e.DryRun, Revisions: e.Revisions, Intents: raw})
}

func (e *Envelope) UnmarshalJSON(data []byte) error {
	var wire envelopeWire
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&wire); err != nil {
		return err
	}
	if wire.Version != EnvelopeVersion {
		return fmt.Errorf("unsupported envelope version %d", wire.Version)
	}
	intents := make([]Intent, 0, len(wire.Intents))
	rawIntents := make([]json.RawMessage, 0, len(wire.Intents))
	for index, raw := range wire.Intents {
		rawIntents = append(rawIntents, append(json.RawMessage(nil), raw...))
		intent, err := decodeIntent(raw)
		if err != nil {
			var kind struct {
				Kind string `json:"kind"`
			}
			json.Unmarshal(raw, &kind)
			if _, known := registry[kind.Kind]; !known {
				kind.Kind = ""
			}
			return intentError(index, kind.Kind, err)
		}
		intents = append(intents, intent)
	}
	*e = Envelope{Version: wire.Version, Revision: wire.Revision, SourceRevision: wire.SourceRevision, RequestID: wire.RequestID, Generation: wire.Generation, Author: wire.Author, Session: wire.Session, DryRun: wire.DryRun, Revisions: wire.Revisions, Intents: intents, rawIntents: rawIntents}
	return nil
}

// RawIntents encodes the intents for the edit log.
func (e Envelope) RawIntents() ([]json.RawMessage, error) {
	raw := make([]json.RawMessage, 0, len(e.Intents))
	for _, intent := range e.Intents {
		body, err := encodeIntent(intent)
		if err != nil {
			return nil, err
		}
		raw = append(raw, body)
	}
	return raw, nil
}
