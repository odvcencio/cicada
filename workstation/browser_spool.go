package main

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/workstation/internal/takespool"
	"m31labs.dev/gosx/session"
)

// Private browser capture spool routes: POST /__capture/{op} for op in
// open, append, seal, recover, discard and list. The browser writer batches
// capture blocks as versioned JSON with base64 PCM; the disk spool in
// takespool owns durability, and these routes own the caller binding.
//
// Every request runs behind the session middleware in app.go, so a wrong
// origin or a missing CSRF token is refused before this handler (and thus
// before any spool access). The handler additionally requires a
// collaboration owner or editor session (everyone else, viewers included,
// is refused as "viewer" before any spool access), and binds each entry
// to that session's workspace-owner identity and the client-supplied
// project label. The single-writer slot and the spool caps are keyed by
// the server-side owner identity, so a client-invented project string
// cannot multiply writers or entries: open issues a writer token,
// recover (the reauthorization path for a sealed or abandoned prefix)
// supersedes it under a reserved slot, and append/seal/discard must
// present the current token for the entry's project and owner. A token
// from a stale tab or a pre-restart session therefore stops working by
// name.
//
// Responses ack the durable committed prefix (nextSequence and rawCursor,
// the raw frame cursor including silent gaps) with the headroom left
// under both strict limits; a refusal mid-batch names a stop reason
// (limit-frames, limit-pcm, sequence-gap, ...) and carries the same ack
// for whatever prefix is durable.
const (
	browserSpoolSchema = "cicada.capture-spool.v1"
	browserSpoolBatch  = 512 << 10 // hard cap on one base64 batch request
)

// spoolRecoverInFlightHook, when set, runs after a recover reservation is
// installed and before the store re-reads the entry. Tests use it to act
// deterministically inside that window; it is nil in production.
var spoolRecoverInFlightHook func()

// spoolSealInFlightHook and spoolDiscardInFlightHook, when set, run after
// the handler has validated the writer token and before the store
// mutation. Tests use them to act deterministically inside that window;
// they are nil in production.
var spoolSealInFlightHook func()
var spoolDiscardInFlightHook func()

// endSpoolWriter ends every writer for id, whatever token it holds:
// a sealed entry never has a writer, and a discarded entry no longer
// exists, so no token can be valid for either. Any non-reserved slot
// is deleted whatever its token (a recover may have registered one
// while the seal/discard was in flight), and a reserved slot's
// superseded writer is cleared so a failed recover cannot resurrect
// a writer the seal/discard already ended.
func (s *studioApp) endSpoolWriter(id string) {
	s.spoolMu.Lock()
	if cur, ok := s.spoolWriters[id]; ok {
		if cur.reserved {
			cur.supersedes = nil
			s.spoolWriters[id] = cur
		} else {
			delete(s.spoolWriters, id)
		}
	}
	s.spoolMu.Unlock()
}

// pruneStaleSpoolWriters drops a non-reserved writer slot for owner
// whose entry no longer exists in the spool or is sealed: a writer
// slot may exist only for an existing, unsealed entry. It is a safety
// net behind the discard/seal cleanup: such a slot must never block
// the owner's next open with writer-active. Slots are only dropped
// while they still hold exactly the token/project/owner checked.
func (s *studioApp) pruneStaleSpoolWriters(owner string) {
	if s.spool == nil {
		return
	}
	type candidate struct {
		id     string
		writer browserSpoolWriter
	}
	s.spoolMu.Lock()
	var candidates []candidate
	for id, active := range s.spoolWriters {
		if active.owner == owner && !active.reserved && !strings.HasPrefix(id, pendingSpoolWriterPrefix) {
			candidates = append(candidates, candidate{id, active})
		}
	}
	s.spoolMu.Unlock()
	for _, cand := range candidates {
		caller := takespool.Caller{Project: cand.writer.project, Owner: cand.writer.owner}
		md, err := s.spool.Metadata(caller, cand.id)
		if err == nil && !md.Sealed {
			continue
		}
		if err != nil && !errors.Is(err, takespool.ErrNotFound) {
			continue
		}
		s.spoolMu.Lock()
		if cur, ok := s.spoolWriters[cand.id]; ok && !cur.reserved && cur == cand.writer {
			delete(s.spoolWriters, cand.id)
		}
		s.spoolMu.Unlock()
	}
}

// pruneIdleSpoolWriters drops every non-reserved writer slot, for
// every owner, whose last activity (open, recover, append) is older
// than takespool.SpoolWriterIdleBound, and releases each dropped
// slot's reservation in the store. It runs only when Create or
// Reserve would refuse spool-full, so an active writer is never
// disturbed: a slot that went idle past the bound belongs to a tab
// that is gone, and its owner returning through recover re-runs the
// fit check there. A slot is dropped only while it still holds
// exactly the writer checked. It returns how many slots it dropped.
func (s *studioApp) pruneIdleSpoolWriters() int {
	if s.spool == nil {
		return 0
	}
	now := time.Now()
	bound := takespool.SpoolWriterIdleBound
	type candidate struct {
		id     string
		writer browserSpoolWriter
	}
	s.spoolMu.Lock()
	var candidates []candidate
	for id, active := range s.spoolWriters {
		if active.reserved || strings.HasPrefix(id, pendingSpoolWriterPrefix) {
			continue
		}
		if active.lastActivity.IsZero() || now.Sub(active.lastActivity) > bound {
			candidates = append(candidates, candidate{id, active})
		}
	}
	s.spoolMu.Unlock()
	pruned := 0
	for _, cand := range candidates {
		s.spoolMu.Lock()
		if cur, ok := s.spoolWriters[cand.id]; ok && !cur.reserved && cur == cand.writer {
			delete(s.spoolWriters, cand.id)
			pruned++
		} else {
			s.spoolMu.Unlock()
			continue
		}
		s.spoolMu.Unlock()
		s.spool.Release(cand.id)
	}
	return pruned
}

// touchSpoolWriter records append activity on the writer slot, so a
// take still being recorded is never pruned as idle. It applies only
// while the slot still holds exactly this caller and token.
func (s *studioApp) touchSpoolWriter(id string, caller takespool.Caller, token string) {
	s.spoolMu.Lock()
	defer s.spoolMu.Unlock()
	active, registered := s.spoolWriters[id]
	if !registered || active.reserved || active.project != caller.Project || active.owner != caller.Owner ||
		token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(active.token)) != 1 {
		return
	}
	active.lastActivity = time.Now()
	s.spoolWriters[id] = active
}

// pendingSpoolWriterPrefix keys the placeholder slot an open holds while
// its entry is being created; it cannot collide with a 32-hex entry ID.
const pendingSpoolWriterPrefix = "\x00opening\x00"

type browserSpoolWriter struct {
	project string
	owner   string
	token   string
	// lastActivity is the last open, recover or append on this slot;
	// a slot idle past takespool.SpoolWriterIdleBound is pruned when
	// Create or Reserve would refuse spool-full.
	lastActivity time.Time
	reserved     bool // a recover is in flight; the slot is held but no token is live yet
	// supersedes is the established writer a recover reservation replaced,
	// kept in the reservation itself so seal/discard cleanup can clear it
	// while the recover is in flight; release restores it only if set.
	supersedes *browserSpoolWriter
}

type browserSpoolEntryView struct {
	ID             string    `json:"id"`
	State          string    `json:"state"`
	Sealed         bool      `json:"sealed"`
	Purpose        string    `json:"purpose"`
	Track          string    `json:"track"`
	Scene          string    `json:"scene,omitempty"`
	Revision       string    `json:"revision,omitempty"`
	SourceRevision string    `json:"sourceRevision,omitempty"`
	Generation     string    `json:"generation,omitempty"`
	Rate           int       `json:"rate"`
	Channels       int       `json:"channels"`
	Blocks         int       `json:"blocks"`
	NextSequence   uint64    `json:"nextSequence"`
	RawFrames      uint64    `json:"rawFrames"`
	PCMBytes       int64     `json:"pcmBytes"`
	CreatedAt      time.Time `json:"createdAt"`
}

type browserSpoolRequest struct {
	Schema         string              `json:"schema"`
	Project        string              `json:"project"`
	ID             string              `json:"id,omitempty"`
	Writer         string              `json:"writer,omitempty"`
	Purpose        string              `json:"purpose,omitempty"`
	Revision       string              `json:"revision,omitempty"`
	SourceRevision string              `json:"sourceRevision,omitempty"`
	Generation     string              `json:"generation,omitempty"`
	Track          string              `json:"track,omitempty"`
	Scene          string              `json:"scene,omitempty"`
	Rate           int                 `json:"rate,omitempty"`
	Channels       int                 `json:"channels,omitempty"`
	Sequence       uint64              `json:"sequence,omitempty"`
	Chunks         []browserSpoolChunk `json:"chunks,omitempty"`
	FinalGapFrames uint64              `json:"finalGapFrames,omitempty"`
	Incomplete     bool                `json:"incomplete,omitempty"`
}

type browserSpoolChunk struct {
	Timing capture.Block `json:"timing"`
	PCM    string        `json:"pcm"` // base64 float32 PCM
}

type browserSpoolResponse struct {
	Schema                    string                  `json:"schema"`
	OK                        bool                    `json:"ok"`
	Error                     string                  `json:"error,omitempty"`
	StopReason                string                  `json:"stopReason,omitempty"`
	ID                        string                  `json:"id,omitempty"`
	Writer                    string                  `json:"writer,omitempty"`
	State                     string                  `json:"state,omitempty"`
	Sealed                    bool                    `json:"sealed,omitempty"`
	Discarded                 bool                    `json:"discarded,omitempty"`
	Blocks                    int                     `json:"blocks"`
	NextSequence              uint64                  `json:"nextSequence"`
	RawCursor                 uint64                  `json:"rawCursor"`
	PCMBytes                  int64                   `json:"pcmBytes"`
	RemainingRawFrames        uint64                  `json:"remainingRawFrames"`
	RemainingPCMBytes         int64                   `json:"remainingPcmBytes"`
	RemainingBlocks           uint64                  `json:"remainingBlocks"`
	RemainingSpoolPCMBytes    int64                   `json:"remainingSpoolPcmBytes"`
	RemainingPublishBodyBytes int64                   `json:"remainingPublishBodyBytes"`
	RemainingSeconds          float64                 `json:"remainingSeconds"`
	Entries                   []browserSpoolEntryView `json:"entries,omitempty"`
}

func (s *studioApp) spoolWritersInitLocked() {
	if s.spoolWriters == nil {
		s.spoolWriters = map[string]browserSpoolWriter{}
	}
}

// serveBrowserSpool dispatches POST /__capture/{op}.
func (s *studioApp) serveBrowserSpool(w http.ResponseWriter, r *http.Request) {
	op := r.PathValue("op")
	switch op {
	case "open", "append", "seal", "recover", "discard", "list":
	default:
		s.writeBrowserSpoolError(w, http.StatusNotFound, "unknown-op", fmt.Sprintf("unknown capture operation %q", op), "")
		return
	}
	if s.spool == nil {
		s.writeBrowserSpoolError(w, http.StatusServiceUnavailable, "spool-unavailable",
			"capture spool unavailable: no private state directory is configured for this workspace", "")
		return
	}
	caller, fail := s.browserSpoolCaller(w, r)
	if fail {
		return
	}
	if !s.browserSpoolRequireRecorder(w, r) {
		return
	}
	req, fail := s.decodeBrowserSpoolRequest(w, r)
	if fail {
		return
	}
	if req.Project == "" && op != "list" {
		s.writeBrowserSpoolError(w, http.StatusBadRequest, "invalid", "capture project is required", req.ID)
		return
	}
	caller.Project = req.Project
	switch op {
	case "open":
		s.browserSpoolOpen(w, r, caller, req)
	case "append":
		s.browserSpoolAppend(w, r, caller, req)
	case "seal":
		s.browserSpoolSeal(w, r, caller, req)
	case "recover":
		s.browserSpoolRecover(w, r, caller, req)
	case "discard":
		s.browserSpoolDiscard(w, r, caller, req)
	case "list":
		s.browserSpoolList(w, r, caller, req)
	}
}

// browserSpoolCaller resolves the caller identity for this session: the
// workspace-owner value, a per-session draft identity used to bind
// entries, not an owner role (every page load sets one). A session
// restored by the one-use local bootstrap carries the stable local-owner
// identity in both stored fields, so its sealed or abandoned prefix can
// be reassociated after a restart; a session that merely presents that
// identity without matching both fields is not promoted. Recording
// (the spool routes) additionally requires an owner/editor role, see
// browserSpoolRequireRecorder; review routes bind every action to the
// manifest instead, so a viewer may list and sees none of another
// owner's entries.
func (s *studioApp) browserSpoolCaller(w http.ResponseWriter, r *http.Request) (takespool.Caller, bool) {
	owner := ""
	if store := session.Current(r); store != nil {
		owner = store.String("workspace-owner")
	}
	if owner == "" {
		s.writeBrowserSpoolError(w, http.StatusForbidden, "non-owner",
			"capture spool requires an established workspace session", "")
		return takespool.Caller{}, true
	}
	return takespool.Caller{Owner: owner}, false
}

// browserSpoolRequireRecorder refuses everyone who is not a collaboration
// owner or editor (a fresh page-visit viewer included) as "viewer",
// before any spool access. The publish route enforces the same rule with
// its own check and message.
func (s *studioApp) browserSpoolRequireRecorder(w http.ResponseWriter, r *http.Request) bool {
	if s.collaboration == nil {
		s.writeBrowserSpoolError(w, http.StatusForbidden, "viewer",
			"capture spool requires a collaboration owner or editor session", "")
		return false
	}
	if _, role := s.collaboration.member(r, false); role != "owner" && role != "editor" {
		s.writeBrowserSpoolError(w, http.StatusForbidden, "viewer",
			"capture spool requires a collaboration owner or editor session; viewers cannot record", "")
		return false
	}
	return true
}

func (s *studioApp) decodeBrowserSpoolRequest(w http.ResponseWriter, r *http.Request) (browserSpoolRequest, bool) {
	var req browserSpoolRequest
	if r.ContentLength > browserSpoolBatch {
		s.writeBrowserSpoolError(w, http.StatusRequestEntityTooLarge, "batch-too-large",
			fmt.Sprintf("capture batch exceeds %d bytes", browserSpoolBatch), "")
		return req, true
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, browserSpoolBatch+1))
	if err != nil {
		s.writeBrowserSpoolError(w, http.StatusBadRequest, "invalid", "read capture batch: "+err.Error(), "")
		return req, true
	}
	if int64(len(data)) > browserSpoolBatch {
		s.writeBrowserSpoolError(w, http.StatusRequestEntityTooLarge, "batch-too-large",
			fmt.Sprintf("capture batch exceeds %d bytes", browserSpoolBatch), "")
		return req, true
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		s.writeBrowserSpoolError(w, http.StatusBadRequest, "invalid", "decode capture request: "+err.Error(), "")
		return req, true
	}
	if req.Schema != browserSpoolSchema {
		s.writeBrowserSpoolError(w, http.StatusBadRequest, "invalid",
			fmt.Sprintf("capture request schema %q, want %q", req.Schema, browserSpoolSchema), req.ID)
		return req, true
	}
	return req, false
}

// writeBrowserSpoolWriterActive refuses an open/recover that lost the
// single-writer race, naming the active entry (a pending open has no
// entry ID yet, and its placeholder key is never shown).
func (s *studioApp) writeBrowserSpoolWriterActive(w http.ResponseWriter, activeID string) {
	if strings.HasPrefix(activeID, pendingSpoolWriterPrefix) {
		s.writeBrowserSpoolError(w, http.StatusConflict, "writer-active",
			"capture writer already active for this owner (an open is in flight); seal, recover or discard it first", "")
		return
	}
	s.writeBrowserSpoolError(w, http.StatusConflict, "writer-active",
		fmt.Sprintf("capture writer already active for this owner (entry %s); seal, recover or discard it first", activeID), activeID)
}

func (s *studioApp) browserSpoolOpen(w http.ResponseWriter, r *http.Request, caller takespool.Caller, req browserSpoolRequest) {
	// Refuse an unknown purpose and a publication open without the
	// revision pair here, before recording starts: either would only
	// surface at publish time, after the take was performed.
	publication := req.Purpose == "voice-take" || req.Purpose == "publish"
	switch req.Purpose {
	case "voice-take", "publish", "transcription", "instrument":
	default:
		s.writeBrowserSpoolError(w, http.StatusBadRequest, "purpose",
			fmt.Sprintf("capture purpose %q is not one of voice-take, publish, transcription, instrument", req.Purpose), "")
		return
	}
	if publication && (req.Revision == "" || req.SourceRevision == "") {
		s.writeBrowserSpoolError(w, http.StatusBadRequest, "missing-revision",
			"capture open for publication requires the revision pair the recording is made against", "")
		return
	}
	// A publication take carries the core limit into the spool as a
	// running publish-body budget: recording stops by name
	// (limit-publish) before the body would pass the core limit, so a
	// recorded take always publishes. Analysis entries never publish
	// and carry no budget.
	publishLimit := int64(0)
	if publication {
		publishLimit = coreTakeRequestLimit
	}
	// A new recording pins the current revision pair; a stale tab fails here.
	if s.backend != nil && (req.Revision != "" || req.SourceRevision != "" || req.Generation != "") {
		var view workspace
		if err := s.backend.call(r.Context(), http.MethodGet, "/api/workspace", nil, &view); err != nil {
			s.writeBrowserSpoolError(w, http.StatusBadGateway, "workspace-unavailable", "read current workspace: "+err.Error(), "")
			return
		}
		if req.Revision != "" && view.Revision != "" && req.Revision != view.Revision {
			s.writeBrowserSpoolError(w, http.StatusConflict, "stale-revision",
				fmt.Sprintf("capture revision %q is stale; current revision is %q", req.Revision, view.Revision), "")
			return
		}
		if req.SourceRevision != "" && view.SourceRevision != "" && req.SourceRevision != view.SourceRevision {
			s.writeBrowserSpoolError(w, http.StatusConflict, "stale-revision",
				fmt.Sprintf("capture source revision %q is stale; current source revision is %q", req.SourceRevision, view.SourceRevision), "")
			return
		}
		if req.Generation != "" && view.Generation != "" && req.Generation != view.Generation {
			s.writeBrowserSpoolError(w, http.StatusConflict, "stale-revision",
				fmt.Sprintf("capture generation %q is stale; current generation is %q", req.Generation, view.Generation), "")
			return
		}
		if req.Generation == "" {
			// The capture's generation is read with its revision
			// pair from the workspace this open already read.
			req.Generation = view.Generation
		}
	}
	if req.Generation == "" {
		// No workspace read named a generation: the project has
		// none yet, which the contract numbers "0".
		req.Generation = "0"
	}
	// Serialize the active-writer check and registration so two concurrent
	// opens cannot both become the writer for one owner, without holding
	// spoolMu across the store I/O below: a pending placeholder slot
	// (reserved, no token) claims the owner while Create runs, and is
	// replaced by the real writer slot on success. The slot is keyed by
	// the server-side owner identity, not the client-supplied project
	// label. The live-entry and total-entry caps are enforced by Create
	// from the store's running summaries, with no scan.
	pendingKey := pendingSpoolWriterPrefix + caller.Owner
	s.pruneStaleSpoolWriters(caller.Owner)
	s.spoolMu.Lock()
	s.spoolWritersInitLocked()
	for activeID, active := range s.spoolWriters {
		if active.owner == caller.Owner {
			s.spoolMu.Unlock()
			s.writeBrowserSpoolWriterActive(w, activeID)
			return
		}
	}
	s.spoolWriters[pendingKey] = browserSpoolWriter{project: caller.Project, owner: caller.Owner, reserved: true, lastActivity: time.Now()}
	s.spoolMu.Unlock()
	clearPending := func() {
		s.spoolMu.Lock()
		if cur, ok := s.spoolWriters[pendingKey]; ok && cur.reserved && cur.token == "" {
			delete(s.spoolWriters, pendingKey)
		}
		s.spoolMu.Unlock()
	}

	spec := takespool.Spec{
		Project: caller.Project, Owner: caller.Owner, Purpose: req.Purpose,
		Revision: req.Revision, SourceRevision: req.SourceRevision, Generation: req.Generation,
		Track: req.Track, Scene: req.Scene, Rate: req.Rate, Channels: req.Channels,
		PublishBodyLimit: publishLimit,
	}
	manifest, err := s.spool.Create(spec)
	if err != nil && errors.Is(err, takespool.ErrSpoolFull) && s.pruneIdleSpoolWriters() > 0 {
		// Idle takes of other owners may have freed a full take's
		// room; retry the fit check once before refusing.
		manifest, err = s.spool.Create(spec)
	}
	if err != nil {
		clearPending()
		status, reason := browserSpoolErrorShape(err)
		s.writeBrowserSpoolError(w, status, reason, err.Error(), "")
		return
	}
	token, err := newSpoolWriterToken()
	if err != nil {
		_ = s.spool.Discard(caller, manifest.ID)
		clearPending()
		s.writeBrowserSpoolError(w, http.StatusInternalServerError, "writer-token", "mint capture writer token: "+err.Error(), manifest.ID)
		return
	}
	s.spoolMu.Lock()
	delete(s.spoolWriters, pendingKey)
	s.spoolWriters[manifest.ID] = browserSpoolWriter{project: caller.Project, owner: caller.Owner, token: token, lastActivity: time.Now()}
	s.spoolMu.Unlock()
	head, _ := s.spool.Headroom(caller, manifest.ID)
	s.writeBrowserSpoolOK(w, manifest.ID, token, ackForMetadata(takespool.Metadata{Manifest: manifest, State: "open"}, head))
}

func (s *studioApp) browserSpoolAppend(w http.ResponseWriter, r *http.Request, caller takespool.Caller, req browserSpoolRequest) {
	if req.ID == "" {
		s.writeBrowserSpoolError(w, http.StatusBadRequest, "invalid", "capture append requires an entry id", "")
		return
	}
	if !s.browserSpoolRequireWriter(w, caller, req) {
		return
	}
	if len(req.Chunks) == 0 {
		s.writeBrowserSpoolError(w, http.StatusBadRequest, "invalid", "capture append requires at least one chunk", req.ID)
		return
	}
	// Bound the decoded batch as well as the encoded request body.
	decodedTotal := 0
	pcms := make([][]byte, len(req.Chunks))
	for i, chunk := range req.Chunks {
		pcm, err := base64.StdEncoding.DecodeString(chunk.PCM)
		if err != nil {
			s.writeBrowserSpoolAckError(w, caller, req.ID, http.StatusBadRequest, "invalid", "decode capture PCM: "+err.Error())
			return
		}
		decodedTotal += len(pcm)
		if decodedTotal > browserSpoolBatch {
			s.writeBrowserSpoolError(w, http.StatusRequestEntityTooLarge, "batch-too-large",
				fmt.Sprintf("decoded capture batch exceeds %d bytes", browserSpoolBatch), req.ID)
			return
		}
		pcms[i] = pcm
	}
	seq := req.Sequence
	for i, chunk := range req.Chunks {
		if !s.browserSpoolWriterCurrent(caller, req) {
			s.writeBrowserSpoolAckError(w, caller, req.ID, http.StatusForbidden, "not-writer",
				"capture writer token no longer matches the active writer for this entry")
			return
		}
		// Short blocks are legal: processors split leads into quanta plus
		// a short remainder and end takes mid-quantum. The spool enforces
		// the remaining shape bound (at least 1 frame) by name.
		if err := r.Context().Err(); err != nil {
			s.writeBrowserSpoolAckError(w, caller, req.ID, http.StatusRequestTimeout, "cancelled",
				"capture append cancelled; chunks already committed stay in the spool prefix")
			return
		}
		md, err := s.spool.Append(caller, req.ID, seq, chunk.Timing, pcms[i])
		if err != nil {
			status, reason := browserSpoolErrorShape(err)
			s.writeBrowserSpoolAckError(w, caller, req.ID, status, reason, err.Error())
			return
		}
		s.touchSpoolWriter(req.ID, caller, req.Writer)
		seq++
		if i == len(req.Chunks)-1 {
			head, _ := s.spool.Headroom(caller, req.ID)
			s.writeBrowserSpoolOK(w, req.ID, req.Writer, ackForMetadata(md, head))
			return
		}
	}
}

func (s *studioApp) browserSpoolSeal(w http.ResponseWriter, r *http.Request, caller takespool.Caller, req browserSpoolRequest) {
	if req.ID == "" {
		s.writeBrowserSpoolError(w, http.StatusBadRequest, "invalid", "capture seal requires an entry id", "")
		return
	}
	s.spoolMu.Lock()
	_, registered := s.spoolWriters[req.ID]
	s.spoolMu.Unlock()
	if registered {
		if !s.browserSpoolRequireWriter(w, caller, req) {
			return
		}
		if spoolSealInFlightHook != nil {
			spoolSealInFlightHook()
		}
	} else if md, err := s.spool.Metadata(caller, req.ID); err != nil || !md.Sealed {
		// No writer and not already sealed: a seal retried after a lost
		// reply (the entry is sealed, served cheaply from its summary
		// here) is the only writerless seal; anything else is a stale
		// tab. Metadata, not OpenSealed: the retry must not re-read and
		// re-hash the whole take under the store lock.
		s.writeBrowserSpoolError(w, http.StatusForbidden, "not-writer",
			"no active capture writer for this entry; recover it as its project owner first", req.ID)
		return
	}
	md, err := s.spool.Seal(caller, req.ID, takespool.SealOptions{FinalGapFrames: req.FinalGapFrames, Incomplete: req.Incomplete})
	if err != nil {
		status, reason := browserSpoolErrorShape(err)
		s.writeBrowserSpoolAckError(w, caller, req.ID, status, reason, err.Error())
		return
	}
	// A sealed entry never has a writer: end every writer slot for
	// this ID, including a token a recover registered while this
	// seal was in flight (its appends are refused by name instead of
	// leaving a slot on the sealed entry blocking the owner's next
	// open). A reserved slot keeps its reservation (the recover is
	// still in flight) but loses the superseded writer it could
	// restore; the recover then answers the sealed state with no
	// token (see browserSpoolRecover).
	s.endSpoolWriter(req.ID)
	head, _ := s.spool.Headroom(caller, req.ID)
	ack := ackForMetadata(md, head)
	ack.force = "sealed"
	s.writeBrowserSpoolOK(w, req.ID, "", ack)
}

func (s *studioApp) browserSpoolRecover(w http.ResponseWriter, r *http.Request, caller takespool.Caller, req browserSpoolRequest) {
	if req.ID == "" {
		s.writeBrowserSpoolError(w, http.StatusBadRequest, "invalid", "capture recover requires an entry id", "")
		return
	}
	// One writer per owner: reserve this owner's slot under spoolMu
	// before the (slow) store Recover runs, so a racing open or recover
	// cannot register a second writer while the prefix is re-read.
	// Reassociating this same entry supersedes an established writer
	// token (the previous tab stops by name), but never an in-flight
	// reservation. The reservation is released if Recover fails.
	s.pruneStaleSpoolWriters(caller.Owner)
	s.spoolMu.Lock()
	s.spoolWritersInitLocked()
	var previous browserSpoolWriter
	havePrevious := false
	for activeID, active := range s.spoolWriters {
		if active.owner != caller.Owner {
			continue
		}
		if activeID == req.ID && !active.reserved {
			// Reassociating this entry supersedes its established writer
			// on success; keep it so a failed recover revokes nobody.
			previous = active
			havePrevious = true
			continue
		}
		s.spoolMu.Unlock()
		s.writeBrowserSpoolWriterActive(w, activeID)
		return
	}
	reservation := browserSpoolWriter{project: caller.Project, owner: caller.Owner, reserved: true, lastActivity: time.Now()}
	if havePrevious {
		prev := previous
		reservation.supersedes = &prev
	}
	s.spoolWriters[req.ID] = reservation
	s.spoolMu.Unlock()
	// release abandons the reservation: it restores the established
	// writer it superseded, if there was one, instead of deleting the
	// slot and revoking a live writer for a failed recover.
	release := func() {
		s.spoolMu.Lock()
		// Restore the superseded writer only while this recover's own
		// reservation is still present and still carries it. A missing
		// slot means a seal, discard or publish purge deliberately
		// ended the writer while the recover was in flight; a cleared
		// supersedes field means the same via compare-and-delete while
		// this reservation held the slot. Resurrecting either way would
		// leave a ghost writer blocking every later open by the owner.
		if cur, ok := s.spoolWriters[req.ID]; ok && cur.reserved && cur.token == "" {
			if cur.supersedes != nil && cur.supersedes.token != "" {
				restored := *cur.supersedes
				restored.lastActivity = time.Now()
				s.spoolWriters[req.ID] = restored
			} else {
				delete(s.spoolWriters, req.ID)
			}
		}
		s.spoolMu.Unlock()
	}
	if spoolRecoverInFlightHook != nil {
		spoolRecoverInFlightHook()
	}

	// The spool checks the caller against the manifest before repairing
	// anything, so a wrong project or non-owner learns nothing and the
	// retained prefix is untouched.
	// dropReservation removes this recover's reservation without
	// restoring the superseded writer: used when the entry turns out
	// sealed (a sealed entry never has a writer, so restoring the
	// superseded token would strand a slot on it).
	dropReservation := func() {
		s.spoolMu.Lock()
		if cur, ok := s.spoolWriters[req.ID]; ok && cur.reserved && cur.token == "" {
			delete(s.spoolWriters, req.ID)
		}
		s.spoolMu.Unlock()
	}
	md, err := s.spool.Recover(caller, req.ID)
	if err != nil {
		// Restore the superseded writer only for a still-open entry;
		// a sealed entry is where no writer may be restored.
		if cur, merr := s.spool.Metadata(caller, req.ID); merr == nil && cur.Sealed {
			dropReservation()
		} else {
			release()
		}
		status, reason := browserSpoolErrorShape(err)
		s.writeBrowserSpoolError(w, status, reason, err.Error(), req.ID)
		return
	}
	if md.Sealed {
		// A sealed entry never has a writer: answer its state with
		// no token and no slot (writerless discard and the writerless
		// seal retry already cover a sealed entry).
		dropReservation()
		head, _ := s.spool.Headroom(caller, req.ID)
		s.writeBrowserSpoolOK(w, req.ID, "", ackForMetadata(md, head))
		return
	}
	// The writer slot this recover is about to register must hold a
	// full-take reservation in the store before any token is issued;
	// entries already in use in this process keep theirs.
	err = s.spool.Reserve(caller, req.ID)
	if err != nil && errors.Is(err, takespool.ErrSpoolFull) && s.pruneIdleSpoolWriters() > 0 {
		// Idle takes of other owners may have freed a full take's
		// room; retry the fit check once before refusing.
		err = s.spool.Reserve(caller, req.ID)
	}
	if err != nil {
		if errors.Is(err, takespool.ErrSealed) {
			dropReservation()
		} else {
			release()
		}
		status, reason := browserSpoolErrorShape(err)
		s.writeBrowserSpoolError(w, status, reason, err.Error(), req.ID)
		return
	}
	token, err := newSpoolWriterToken()
	if err != nil {
		release()
		s.writeBrowserSpoolAckError(w, caller, req.ID, http.StatusInternalServerError, "writer-token", "mint capture writer token: "+err.Error())
		return
	}
	s.spoolMu.Lock()
	cur, reserved := s.spoolWriters[req.ID]
	if !reserved || !cur.reserved || cur.token != "" {
		s.spoolMu.Unlock()
		s.writeBrowserSpoolAckError(w, caller, req.ID, http.StatusConflict, "writer-lost",
			"capture writer reservation was lost during recover; recover the entry again")
		return
	}
	s.spoolWriters[req.ID] = browserSpoolWriter{project: caller.Project, owner: caller.Owner, token: token, lastActivity: time.Now()}
	s.spoolMu.Unlock()
	head, _ := s.spool.Headroom(caller, req.ID)
	s.writeBrowserSpoolOK(w, req.ID, token, ackForMetadata(md, head))
}

func (s *studioApp) browserSpoolDiscard(w http.ResponseWriter, r *http.Request, caller takespool.Caller, req browserSpoolRequest) {
	if req.ID == "" {
		s.writeBrowserSpoolError(w, http.StatusBadRequest, "invalid", "capture discard requires an entry id", "")
		return
	}
	// While a writer is registered its token is required; with none
	// registered (after a restart or a seal) the manifest binding checked
	// by the spool is the authority, so an abandoned prefix can still be
	// discarded explicitly by its owner and project.
	s.spoolMu.Lock()
	active, registered := s.spoolWriters[req.ID]
	s.spoolMu.Unlock()
	if registered {
		if active.reserved {
			s.writeBrowserSpoolError(w, http.StatusConflict, "recovering",
				"capture writer is being recovered for this entry; retry discard when recover completes", req.ID)
			return
		}
		if active.project != caller.Project || active.owner != caller.Owner || req.Writer == "" ||
			subtle.ConstantTimeCompare([]byte(req.Writer), []byte(active.token)) != 1 {
			reason := "forbidden"
			msg := "capture entry belongs to another project or owner"
			if active.project == caller.Project && active.owner == caller.Owner {
				reason = "not-writer"
				msg = "capture writer token does not match the active writer for this entry"
			}
			s.writeBrowserSpoolError(w, http.StatusForbidden, reason, msg, req.ID)
			return
		}
	}
	// A review action in flight for this entry owns its state until it
	// resolves; discarding underneath it would strand that state.
	if state, ok := s.reviewState(caller, req.ID); ok && state.InFlight != "" {
		s.writeBrowserSpoolError(w, http.StatusConflict, "review-in-progress",
			fmt.Sprintf("capture entry %s already has a %s review in progress; retry discard when it finishes", req.ID, state.InFlight), req.ID)
		return
	}
	if registered {
		if spoolDiscardInFlightHook != nil {
			spoolDiscardInFlightHook()
		}
	}
	if err := s.spool.Discard(caller, req.ID); err != nil {
		if errors.Is(err, takespool.ErrNotFound) {
			// A discard retried after a lost reply: the entry is
			// already gone, which is the state the caller asked for.
			s.endSpoolWriter(req.ID)
			s.deleteReviewAcceptUncertainMark(req.ID)
			s.deleteReviewState(req.ID)
			resp := browserSpoolResponse{Schema: browserSpoolSchema, OK: true, ID: req.ID, Discarded: true, StopReason: "already-discarded"}
			writeBrowserSpoolJSON(w, http.StatusOK, resp)
			return
		}
		status, reason := browserSpoolErrorShape(err)
		s.writeBrowserSpoolError(w, status, reason, err.Error(), req.ID)
		return
	}
	s.endSpoolWriter(req.ID)
	s.deleteReviewAcceptUncertainMark(req.ID)
	s.deleteReviewState(req.ID)
	resp := browserSpoolResponse{Schema: browserSpoolSchema, OK: true, ID: req.ID, Discarded: true}
	writeBrowserSpoolJSON(w, http.StatusOK, resp)
}

// browserSpoolList returns the caller's retained spool entries with
// their state, so a take whose tab (and entry ID) was lost can still be
// recovered, published or discarded.
func (s *studioApp) browserSpoolList(w http.ResponseWriter, r *http.Request, caller takespool.Caller, req browserSpoolRequest) {
	listed, err := s.spool.List(caller)
	if err != nil {
		status, reason := browserSpoolErrorShape(err)
		s.writeBrowserSpoolError(w, status, reason, err.Error(), req.ID)
		return
	}
	resp := browserSpoolResponse{Schema: browserSpoolSchema, OK: true, Entries: []browserSpoolEntryView{}}
	for _, e := range listed {
		resp.Entries = append(resp.Entries, browserSpoolEntryView{
			ID: e.ID, State: e.State, Sealed: e.Sealed, Purpose: e.Purpose,
			Track: e.Track, Scene: e.Scene, Revision: e.Revision,
			SourceRevision: e.SourceRevision, Generation: e.Generation, Rate: e.Rate, Channels: e.Channels,
			Blocks: e.Blocks, NextSequence: e.NextSequence, RawFrames: e.RawFrames,
			PCMBytes: e.PCMBytes, CreatedAt: e.CreatedAt,
		})
	}
	writeBrowserSpoolJSON(w, http.StatusOK, resp)
}

// browserSpoolWriterCurrent reports whether req's writer token is still
// the registered one; append rechecks it per chunk so a recover that
// supersedes the token mid-batch stops the old tab's remaining chunks.
func (s *studioApp) browserSpoolWriterCurrent(caller takespool.Caller, req browserSpoolRequest) bool {
	s.spoolMu.Lock()
	active, registered := s.spoolWriters[req.ID]
	s.spoolMu.Unlock()
	return registered && !active.reserved && req.Writer != "" && active.project == caller.Project && active.owner == caller.Owner &&
		subtle.ConstantTimeCompare([]byte(req.Writer), []byte(active.token)) == 1
}

// browserSpoolRequireWriter enforces the single-writer token for append
// and seal, including its project+owner binding, before spool access.
func (s *studioApp) browserSpoolRequireWriter(w http.ResponseWriter, caller takespool.Caller, req browserSpoolRequest) bool {
	s.spoolMu.Lock()
	active, registered := s.spoolWriters[req.ID]
	s.spoolMu.Unlock()
	if !registered {
		s.writeBrowserSpoolError(w, http.StatusForbidden, "not-writer",
			"no active capture writer for this entry; recover it as its project owner first", req.ID)
		return false
	}
	if active.project != caller.Project || active.owner != caller.Owner {
		s.writeBrowserSpoolError(w, http.StatusForbidden, "forbidden",
			"capture entry belongs to another project or owner", req.ID)
		return false
	}
	if active.reserved {
		s.writeBrowserSpoolError(w, http.StatusConflict, "recovering",
			"capture writer is being recovered for this entry; retry when recover completes", req.ID)
		return false
	}
	if req.Writer == "" || subtle.ConstantTimeCompare([]byte(req.Writer), []byte(active.token)) != 1 {
		s.writeBrowserSpoolError(w, http.StatusForbidden, "not-writer",
			"capture writer token does not match the active writer for this entry", req.ID)
		return false
	}
	return true
}

func newSpoolWriterToken() (string, error) {
	return rand.Text(), nil
}

type browserSpoolAck struct {
	metadata takespool.Metadata
	headroom takespool.Headroom
	force    string // stop reason that overrides the headroom-derived one
}

func ackForMetadata(md takespool.Metadata, head takespool.Headroom) browserSpoolAck {
	return browserSpoolAck{metadata: md, headroom: head}
}

func (a browserSpoolAck) fill(resp *browserSpoolResponse) {
	resp.State = a.metadata.State
	resp.Sealed = a.metadata.Sealed
	resp.Blocks = a.metadata.Blocks
	resp.NextSequence = a.metadata.NextSequence
	resp.RawCursor = a.metadata.RawFrames
	resp.PCMBytes = a.metadata.PCMBytes
	resp.RemainingRawFrames = a.headroom.RemainingRawFrames
	resp.RemainingPCMBytes = a.headroom.RemainingPCMBytes
	resp.RemainingBlocks = a.headroom.RemainingBlocks
	resp.RemainingSpoolPCMBytes = a.headroom.RemainingSpoolPCMBytes
	resp.RemainingPublishBodyBytes = a.headroom.RemainingPublishBodyBytes
	resp.RemainingSeconds = a.headroom.RemainingSeconds
	if a.force != "" {
		resp.StopReason = a.force
	} else if !a.metadata.Sealed && resp.StopReason == "" {
		frameBytes := int64(a.metadata.Channels * 4)
		switch {
		case a.metadata.PublishBodyLimit > 0 && a.headroom.RemainingPublishBodyBytes == 0:
			resp.StopReason = "limit-publish"
		case a.headroom.RemainingBlocks == 0:
			resp.StopReason = "limit-blocks"
		case frameBytes > 0 && a.headroom.RemainingSpoolPCMBytes < frameBytes:
			resp.StopReason = "limit-spool-pcm"
		case a.headroom.RemainingRawFrames == 0:
			resp.StopReason = "limit-frames"
		case frameBytes > 0 && a.headroom.RemainingPCMBytes < frameBytes:
			resp.StopReason = "limit-pcm"
		}
	}
}

func (s *studioApp) writeBrowserSpoolOK(w http.ResponseWriter, id, writer string, ack browserSpoolAck) {
	resp := browserSpoolResponse{Schema: browserSpoolSchema, OK: true, ID: id, Writer: writer}
	ack.fill(&resp)
	writeBrowserSpoolJSON(w, http.StatusOK, resp)
}

// writeBrowserSpoolAckError returns the durable prefix ack alongside the
// named refusal, so a mid-batch failure never loses committed chunks.
func (s *studioApp) writeBrowserSpoolAckError(w http.ResponseWriter, caller takespool.Caller, id string, status int, reason, message string) {
	resp := browserSpoolResponse{Schema: browserSpoolSchema, OK: false, Error: message, StopReason: reason, ID: id}
	if md, err := s.spool.Metadata(caller, id); err == nil {
		head, _ := s.spool.Headroom(caller, id)
		ackForMetadata(md, head).fill(&resp)
		resp.StopReason = reason
	}
	writeBrowserSpoolJSON(w, status, resp)
}

func (s *studioApp) writeBrowserSpoolError(w http.ResponseWriter, status int, reason, message string, id string) {
	writeBrowserSpoolJSON(w, status, browserSpoolResponse{
		Schema: browserSpoolSchema, OK: false, Error: message, StopReason: reason, ID: id,
	})
}

func writeBrowserSpoolJSON(w http.ResponseWriter, status int, resp browserSpoolResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(resp)
}

// browserSpoolErrorShape maps spool refusals to HTTP status and a named
// stop reason. A limit refusal names which limit, from the LimitError.
func browserSpoolErrorShape(err error) (int, string) {
	var limit *takespool.LimitError
	if errors.As(err, &limit) {
		if limit.Limit == "publish-body" {
			return http.StatusRequestEntityTooLarge, "limit-publish"
		}
		return http.StatusRequestEntityTooLarge, "limit-" + limit.Limit
	}
	switch {
	case errors.Is(err, takespool.ErrSpoolFull):
		return http.StatusConflict, "spool-full"
	case errors.Is(err, takespool.ErrForbidden):
		return http.StatusForbidden, "forbidden"
	case errors.Is(err, takespool.ErrNotFound):
		return http.StatusNotFound, "not-found"
	case errors.Is(err, takespool.ErrSequenceGap):
		return http.StatusConflict, "sequence-gap"
	case errors.Is(err, takespool.ErrDuplicateSequence):
		return http.StatusConflict, "sequence-duplicate"
	case errors.Is(err, takespool.ErrSealed):
		return http.StatusConflict, "sealed"
	case errors.Is(err, takespool.ErrCorrupt):
		return http.StatusConflict, "corrupt"
	case errors.Is(err, takespool.ErrInvalid):
		return http.StatusBadRequest, "invalid"
	default:
		return http.StatusInternalServerError, "spool-error"
	}
}
