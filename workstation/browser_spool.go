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
	"os"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/workstation/internal/takespool"
	"m31labs.dev/gosx/session"
)

// Private browser capture spool routes: POST /__capture/{op} for op in
// open, append, seal, recover and discard. The browser writer batches
// capture blocks as versioned JSON with base64 PCM; the disk spool in
// takespool owns durability, and these routes own the caller binding.
//
// Every request runs behind the session middleware in app.go, so a wrong
// origin or a missing CSRF token is refused before this handler (and thus
// before any spool access). The handler additionally requires an
// established workspace-owner session, binds each entry to that owner and
// the client-supplied project, and enforces a single writer: open issues
// a writer token, recover (the reauthorization path for a sealed or
// abandoned prefix) supersedes it, and append/seal/discard must present
// the current token for the entry's project and owner. A token from a
// stale tab or a pre-restart session therefore stops working by name.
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

type browserSpoolWriter struct {
	project string
	owner   string
	token   string
}

type browserSpoolRequest struct {
	Schema         string              `json:"schema"`
	Project        string              `json:"project"`
	ID             string              `json:"id,omitempty"`
	Writer         string              `json:"writer,omitempty"`
	Purpose        string              `json:"purpose,omitempty"`
	Revision       string              `json:"revision,omitempty"`
	SourceRevision string              `json:"sourceRevision,omitempty"`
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
	Schema             string  `json:"schema"`
	OK                 bool    `json:"ok"`
	Error              string  `json:"error,omitempty"`
	StopReason         string  `json:"stopReason,omitempty"`
	ID                 string  `json:"id,omitempty"`
	Writer             string  `json:"writer,omitempty"`
	State              string  `json:"state,omitempty"`
	Sealed             bool    `json:"sealed,omitempty"`
	Discarded          bool    `json:"discarded,omitempty"`
	Blocks             int     `json:"blocks"`
	NextSequence       uint64  `json:"nextSequence"`
	RawCursor          uint64  `json:"rawCursor"`
	PCMBytes           int64   `json:"pcmBytes"`
	RemainingRawFrames uint64  `json:"remainingRawFrames"`
	RemainingPCMBytes  int64   `json:"remainingPcmBytes"`
	RemainingSeconds   float64 `json:"remainingSeconds"`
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
	case "open", "append", "seal", "recover", "discard":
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
	req, fail := s.decodeBrowserSpoolRequest(w, r)
	if fail {
		return
	}
	if req.Project == "" {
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
	}
}

// browserSpoolCaller resolves the spool owner for this session. The
// workspace-owner session identity is the owner; a session that is the
// authenticated local owner (restored by the one-use bootstrap) uses the
// stable local-owner identity instead, so its sealed or abandoned prefix
// can be reassociated after a restart. A session that merely presents
// the local identity without matching both stored fields is not promoted.
func (s *studioApp) browserSpoolCaller(w http.ResponseWriter, r *http.Request) (takespool.Caller, bool) {
	owner := ""
	actor := ""
	if store := session.Current(r); store != nil {
		owner = store.String("workspace-owner")
		actor = store.String("collaboration-user")
	}
	if owner == "" {
		s.writeBrowserSpoolError(w, http.StatusForbidden, "non-owner",
			"capture spool requires an established workspace owner session", "")
		return takespool.Caller{}, true
	}
	if s.notes != nil && actor != "" {
		// Read-only and unlocked: workspace access is published atomically,
		// and capture appends must not queue behind a checkpoint's file
		// lock. Promote only a session already matching both fields of
		// the stored local identity; never create one here.
		if root, err := os.OpenRoot(s.notes.dir); err == nil {
			access, err := loadWorkspaceAccess(root)
			root.Close()
			if err == nil && access.Local != nil &&
				actor == access.Local.Actor && owner == access.Local.NotesOwner {
				owner = access.Local.NotesOwner
			}
		}
	}
	return takespool.Caller{Owner: owner}, false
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

func (s *studioApp) browserSpoolOpen(w http.ResponseWriter, r *http.Request, caller takespool.Caller, req browserSpoolRequest) {
	// A new recording pins the current revision pair; a stale tab fails here.
	if s.backend != nil && (req.Revision != "" || req.SourceRevision != "") {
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
	}
	// Serialize the active-writer check, create and registration so two
	// concurrent opens cannot both become the writer for one project+owner.
	s.spoolMu.Lock()
	s.spoolWritersInitLocked()
	for activeID, active := range s.spoolWriters {
		if active.project == caller.Project && active.owner == caller.Owner {
			s.spoolMu.Unlock()
			s.writeBrowserSpoolError(w, http.StatusConflict, "writer-active",
				fmt.Sprintf("capture writer already active for this project and owner (entry %s); seal, recover or discard it first", activeID), "")
			return
		}
	}

	manifest, err := s.spool.Create(takespool.Spec{
		Project: caller.Project, Owner: caller.Owner, Purpose: req.Purpose,
		Revision: req.Revision, SourceRevision: req.SourceRevision,
		Track: req.Track, Scene: req.Scene, Rate: req.Rate, Channels: req.Channels,
	})
	if err != nil {
		s.spoolMu.Unlock()
		status, reason := browserSpoolErrorShape(err)
		s.writeBrowserSpoolError(w, status, reason, err.Error(), "")
		return
	}
	token, err := newSpoolWriterToken()
	if err != nil {
		_ = s.spool.Discard(caller, manifest.ID)
		s.spoolMu.Unlock()
		s.writeBrowserSpoolError(w, http.StatusInternalServerError, "writer-token", "mint capture writer token: "+err.Error(), manifest.ID)
		return
	}
	s.spoolWriters[manifest.ID] = browserSpoolWriter{project: caller.Project, owner: caller.Owner, token: token}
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
	if !s.browserSpoolRequireWriter(w, caller, req) {
		return
	}
	md, err := s.spool.Seal(caller, req.ID, takespool.SealOptions{FinalGapFrames: req.FinalGapFrames, Incomplete: req.Incomplete})
	if err != nil {
		status, reason := browserSpoolErrorShape(err)
		s.writeBrowserSpoolAckError(w, caller, req.ID, status, reason, err.Error())
		return
	}
	s.spoolMu.Lock()
	delete(s.spoolWriters, req.ID)
	s.spoolMu.Unlock()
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
	// One writer: reassociating a second live entry for the same
	// project+owner is refused; reassociating this entry supersedes any
	// stale writer token (the previous tab stops by name).
	s.spoolMu.Lock()
	s.spoolWritersInitLocked()
	for activeID, active := range s.spoolWriters {
		if activeID != req.ID && active.project == caller.Project && active.owner == caller.Owner {
			s.spoolMu.Unlock()
			s.writeBrowserSpoolError(w, http.StatusConflict, "writer-active",
				fmt.Sprintf("capture writer already active for this project and owner (entry %s); seal, recover or discard it first", activeID), req.ID)
			return
		}
	}
	s.spoolMu.Unlock()

	// The spool checks the caller against the manifest before repairing
	// anything, so a wrong project or non-owner learns nothing and the
	// retained prefix is untouched.
	md, err := s.spool.Recover(caller, req.ID)
	if err != nil {
		status, reason := browserSpoolErrorShape(err)
		s.writeBrowserSpoolError(w, status, reason, err.Error(), req.ID)
		return
	}
	token, err := newSpoolWriterToken()
	if err != nil {
		s.writeBrowserSpoolAckError(w, caller, req.ID, http.StatusInternalServerError, "writer-token", "mint capture writer token: "+err.Error())
		return
	}
	s.spoolMu.Lock()
	s.spoolWriters[req.ID] = browserSpoolWriter{project: caller.Project, owner: caller.Owner, token: token}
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
		if active.project != caller.Project || active.owner != caller.Owner ||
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
	if err := s.spool.Discard(caller, req.ID); err != nil {
		status, reason := browserSpoolErrorShape(err)
		s.writeBrowserSpoolError(w, status, reason, err.Error(), req.ID)
		return
	}
	s.spoolMu.Lock()
	delete(s.spoolWriters, req.ID)
	s.spoolMu.Unlock()
	resp := browserSpoolResponse{Schema: browserSpoolSchema, OK: true, ID: req.ID, Discarded: true}
	writeBrowserSpoolJSON(w, http.StatusOK, resp)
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
	if subtle.ConstantTimeCompare([]byte(req.Writer), []byte(active.token)) != 1 {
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
	resp.RemainingSeconds = a.headroom.RemainingSeconds
	if a.force != "" {
		resp.StopReason = a.force
	} else if !a.metadata.Sealed && resp.StopReason == "" {
		if a.headroom.RemainingRawFrames == 0 {
			resp.StopReason = "limit-frames"
		} else if a.headroom.RemainingPCMBytes < int64(a.metadata.Channels*4) && a.metadata.Channels > 0 {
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
		return http.StatusRequestEntityTooLarge, "limit-" + limit.Limit
	}
	switch {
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
