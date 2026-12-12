package edit

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"strings"
)

// RequestHashVersion versions the canonical encoding RequestHash hashes.
// Bump it only with a stated reason: every stored request fingerprint
// changes meaning with it.
const RequestHashVersion = 1

// RequestHashInput is everything request_hash is computed from: the
// logical request only. It takes the operation (apply, undo, redo,
// revert, source, instrument-build, ...), the canonical project-relative
// target, the write preconditions minus request_id (revision,
// source_revision, generation), and the ordered intents or the
// route payload (for an instrument build: Payload carries takeId, and
// Scene and KeptHits name the scene and kept hit indices). Transport
// details, timestamps, operation IDs and server defaults never enter:
// the same logical request hashes the same in every process.
type RequestHashInput struct {
	Operation      string
	Target         string
	Revision       string
	SourceRevision string
	Generation     string
	Scene          string
	KeptHits       []int
	Intents        []json.RawMessage
	Payload        json.RawMessage
}

type requestHashDoc struct {
	Version        int               `json:"version"`
	Operation      string            `json:"operation"`
	Target         string            `json:"target"`
	Revision       string            `json:"revision"`
	SourceRevision string            `json:"source_revision"`
	Generation     string            `json:"generation"`
	Scene          string            `json:"scene,omitempty"`
	KeptHits       []int             `json:"kept_hits,omitempty"`
	Intents        []json.RawMessage `json:"intents"`
	Payload        json.RawMessage   `json:"payload,omitempty"`
}

// canonicalJSONValue decodes raw and re-encodes it with sorted object
// keys (encoding/json maps marshal in key order), so whitespace and key
// order in the source encoding never change the hash.
func canonicalJSONValue(raw json.RawMessage) (json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value interface{}
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

// canonicalTarget puts a project-relative target path in the one form
// the hash uses: slash-separated, cleaned, without a leading "./".
func canonicalTarget(target string) string {
	target = strings.ReplaceAll(target, "\\", "/")
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}
	cleaned := path.Clean(target)
	if cleaned == "." {
		return ""
	}
	return strings.TrimPrefix(cleaned, "./")
}

// RequestHash returns the SHA-256 (lowercase hex) of the canonical,
// versioned encoding of in. Any change to the operation, target, a
// precondition, an intent, the scene, a kept hit or the payload changes
// it; nothing else does.
func RequestHash(in RequestHashInput) (string, error) {
	doc := requestHashDoc{
		Version:        RequestHashVersion,
		Operation:      strings.TrimSpace(in.Operation),
		Target:         canonicalTarget(in.Target),
		Revision:       in.Revision,
		SourceRevision: in.SourceRevision,
		Generation:     in.Generation,
		Scene:          in.Scene,
		KeptHits:       append([]int(nil), in.KeptHits...),
		Intents:        make([]json.RawMessage, 0, len(in.Intents)),
	}
	for _, raw := range in.Intents {
		canonical, err := canonicalJSONValue(raw)
		if err != nil {
			return "", fmt.Errorf("request_hash: intent is not valid JSON: %w", err)
		}
		doc.Intents = append(doc.Intents, canonical)
	}
	if len(in.Payload) > 0 {
		canonical, err := canonicalJSONValue(in.Payload)
		if err != nil {
			return "", fmt.Errorf("request_hash: payload is not valid JSON: %w", err)
		}
		doc.Payload = canonical
	}
	data, err := json.Marshal(doc)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// RequestHash computes the envelope's request_hash for operation on
// target (a canonical project-relative path): the envelope's
// preconditions minus request_id, plus its ordered intents. Author,
// session and dry-run are attribution/transport, never hashed.
func (e Envelope) RequestHash(operation, target string) (string, error) {
	// Hash the client's original intent bytes when this envelope was
	// decoded from them (see Envelope.rawIntents); a programmatically
	// built (or wholesale replaced) intent list is encoded instead.
	raw := e.rawIntents
	if len(raw) != len(e.Intents) {
		encoded, err := e.RawIntents()
		if err != nil {
			return "", err
		}
		raw = encoded
	}
	return RequestHash(RequestHashInput{
		Operation:      operation,
		Target:         target,
		Revision:       e.Revision,
		SourceRevision: e.SourceRevision,
		Generation:     e.Generation,
		Intents:        raw,
	})
}
