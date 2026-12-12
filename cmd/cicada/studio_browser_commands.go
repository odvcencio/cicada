package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"m31labs.dev/cicada/project"
)

// The browser command channel is the core-side queue for the actions that
// only a live browser page can perform (playback through the GoSX reactor,
// microphone capture, preview and analysis of page-held audio). The routes
// below exist only on the private child domain mux; no agent entry point
// reaches them yet (a later stage adds one), so no agent can drive the page
// through them today. The core owns the queue:
//
//	agent  --POST /api/browser/v1/command-->  core queue
//	page   --POST /api/browser/v1/session-->  claim / long-poll / ack /
//	                                          complete / release
//	agent  --GET  /api/browser/v1/status---->  queued result by id
//
// All three routes live only on the private child domain mux (see
// studioRoutes); in production the whole mux sits behind
// privateStudioService's child bearer. The session route additionally
// requires the child identity marked by withBrowserChildIdentity after that
// bearer check, so a caller who can merely reach the mux (or who forges
// child/lease headers) cannot claim a session, set consent, or poll another
// owner's work. The lease is returned only to the claiming child session;
// command and status never expose it, and the summary status omits it
// entirely.
//
// One page may hold the lease at a time. It expires after
// browserLeaseTTL of inactivity (every valid session operation renews it)
// and ends attachment, consent and any page-reported image. Commands are
// delivered one at a time in arrival order: a poll that finds the head
// delivers it, a re-poll before ack redelivers the same head, ack moves it
// to running, and complete stores the page's result. Agent request IDs are
// unique while remembered (bounded): a byte-identical retry returns the
// stored record, a reused ID with a different payload is refused, and no
// retry ever enqueues a second execution.

// browserCommandQueueMax bounds commands delivered or waiting. A new ID at
// the bound is refused by name rather than queued without limit.
const browserCommandQueueMax = 64

// browserCommandMemoryMax bounds the remembered request IDs (queued heads
// are never evicted; only completed records age out, oldest first).
const browserCommandMemoryMax = 128

// browserLeaseTTL is the sliding lifetime of the one owner lease.
const browserLeaseTTL = 30 * time.Second

// browserPollMaxWait bounds one long poll however long the page asks for.
const browserPollMaxWait = 25 * time.Second

// browserCommandBetweenSectionsHook is a test-only barrier invoked after
// the first locked section of browserCommandHandler and before the rest.
// It is nil in production. The racing-ID test sets it to hold both
// requests until each has passed the first section, so the second section
// (not timing) decides the race.
var browserCommandBetweenSectionsHook func()

const (
	browserCommandBodyMax = 256 << 10
	browserSessionBodyMax = 64 << 10
)

// browserCommandActions is the allowlist of page-executed actions an agent
// may request. Anything else is refused by name at submission: this channel
// is never a general proxy to the core API.
var browserCommandActions = map[string]bool{
	"transport":         true, // args carry the transport verb (play/stop/...)
	"launch":            true,
	"slot":              true,
	"playFrom":          true,
	"preview":           true,
	"stopPreview":       true,
	"enumerate":         true, // list microphone inputs in the page
	"arm":               true, // prepare a microphone recording
	"start":             true, // start the armed recording
	"stop":              true, // stop the recording (page keeps the audio)
	"recover":           true, // load a retained recording on the page
	"transcribe":        true, // analyze page-held audio; creates no take
	"analyzeInstrument": true, // analyze page-held audio; creates no take
}

// browserMicrophoneActions open or enumerate a microphone device in the
// page. Submitting one requires the page's visible local consent, reported
// on its session claim; the lease alone never grants device access.
var browserMicrophoneActions = map[string]bool{
	"enumerate": true,
	"arm":       true,
	"start":     true,
}

// browserCommandRequest is the agent's command envelope. Revision,
// sourceRevision and imageID bind it to the exact compiled image the page
// must be playing; empty members are unbound, a present member that does
// not match current state is a stale refusal.
type browserCommandRequest struct {
	ID             string          `json:"id"`
	Revision       string          `json:"revision,omitempty"`
	SourceRevision string          `json:"sourceRevision,omitempty"`
	ImageID        string          `json:"imageID,omitempty"`
	Action         string          `json:"action"`
	Args           json.RawMessage `json:"args,omitempty"`
}

// browserCommandResult is the stored outcome of one command, and the shape
// of replies from the command, status and session-complete routes.
type browserCommandResult struct {
	ID      string `json:"id"`
	State   string `json:"state"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	Tick    *int64 `json:"tick,omitempty"`
	Take    string `json:"take,omitempty"`
}

// browserSessionRequest is one page operation on its session. Claim creates
// or renews the lease; poll and heartbeat report the page's visible consent
// and active image when the pointer/slice members are present.
type browserSessionRequest struct {
	Action  string `json:"action"`
	Lease   string `json:"lease,omitempty"`
	Consent *bool  `json:"consent,omitempty"`
	ImageID string `json:"imageID,omitempty"`
	WaitMS  int    `json:"waitMs,omitempty"`
	// Completion members, for action "complete".
	ID      string `json:"id,omitempty"`
	State   string `json:"state,omitempty"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	Tick    *int64 `json:"tick,omitempty"`
	Take    string `json:"take,omitempty"`
}

type browserSessionResponse struct {
	Lease     string                 `json:"lease,omitempty"`
	ExpiresAt int64                  `json:"expiresAtMs,omitempty"`
	Attached  bool                   `json:"attached"`
	Consent   bool                   `json:"consent"`
	ImageID   string                 `json:"imageID,omitempty"`
	Command   *browserCommandRequest `json:"command,omitempty"`
	Result    *browserCommandResult  `json:"result,omitempty"`
	Pending   int                    `json:"pending"`
}

type browserCommandStatus struct {
	Attached  bool   `json:"attached"`
	Consent   bool   `json:"consent"`
	Pending   int    `json:"pending"`
	ImageID   string `json:"imageID,omitempty"`
	ExpiresAt int64  `json:"expiresAtMs,omitempty"`
}

type browserCommandRecord struct {
	cmd     browserCommandRequest
	state   string // queued, delivered, running, completed, failed
	code    string
	message string
	tick    *int64
	take    string
}

func (rec *browserCommandRecord) result() browserCommandResult {
	return browserCommandResult{
		ID: rec.cmd.ID, State: rec.state, Code: rec.code,
		Message: rec.message, Tick: rec.tick, Take: rec.take,
	}
}

func (rec *browserCommandRecord) completed() bool {
	return rec.state == "completed" || rec.state == "failed"
}

// browserCommandChannel is the core-side queue and session. All fields are
// guarded by mu; now is a test seam for lease expiry. notify is closed and
// replaced on every change so long polls wake without busy-waiting.
type browserCommandChannel struct {
	mu      sync.Mutex
	now     func() time.Time
	notify  chan struct{}
	lease   string
	expiry  time.Time
	consent bool
	imageID string // image the attached page reported playing, if any
	queue   []*browserCommandRecord
	byID    map[string]*browserCommandRecord
	order   []string // insertion order of byID, for bounded eviction
}

func newBrowserCommandChannel() *browserCommandChannel {
	return &browserCommandChannel{
		now: time.Now, notify: make(chan struct{}),
		byID: map[string]*browserCommandRecord{},
	}
}

func (s *studio) browserChannel() *browserCommandChannel {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.browserCommands == nil {
		s.browserCommands = newBrowserCommandChannel()
	}
	return s.browserCommands
}

func (ch *browserCommandChannel) broadcastLocked() {
	close(ch.notify)
	ch.notify = make(chan struct{})
}

// expireLocked drops an expired lease and everything attached to it: a
// delivered-but-unacked head returns to queued (it never ran, so the next
// page may deliver it again), while a running head is failed as
// session_lost rather than silently re-executed.
func (ch *browserCommandChannel) expireLocked(now time.Time) {
	if ch.lease == "" || now.Before(ch.expiry) {
		return
	}
	ch.lease, ch.consent, ch.imageID = "", false, ""
	if len(ch.queue) > 0 {
		head := ch.queue[0]
		switch head.state {
		case "delivered":
			head.state = "queued"
		case "running":
			head.state, head.code = "failed", "session_lost"
			head.message = "the attached browser page went away while the command was running"
			ch.queue = ch.queue[1:]
			ch.evictLocked()
		}
	}
	ch.broadcastLocked()
}

func (ch *browserCommandChannel) evictLocked() {
	for len(ch.byID) > browserCommandMemoryMax {
		evicted := false
		for i, id := range ch.order {
			if rec := ch.byID[id]; rec != nil && rec.completed() {
				delete(ch.byID, id)
				ch.order = append(ch.order[:i], ch.order[i+1:]...)
				evicted = true
				break
			}
		}
		if !evicted {
			return // everything remembered is still queued or running
		}
	}
}

// leaseErrorLocked names why a session operation may not proceed. attached
// reports whether a (possibly different) lease is currently held.
func (ch *browserCommandChannel) leaseErrorLocked(lease string) (status int, code, message string) {
	if ch.lease == "" {
		return http.StatusConflict, "browser_not_attached", "no browser page is attached"
	}
	if subtle.ConstantTimeCompare([]byte(lease), []byte(ch.lease)) != 1 {
		return http.StatusForbidden, "browser_lease_invalid", "the session lease is not the attached owner's lease"
	}
	return 0, "", ""
}

func (ch *browserCommandChannel) renewLocked() {
	ch.expiry = ch.now().Add(browserLeaseTTL)
}

func (ch *browserCommandChannel) sessionLocked(lease string) browserSessionResponse {
	resp := browserSessionResponse{
		Attached: ch.lease != "", Consent: ch.consent,
		ImageID: ch.imageID, Pending: len(ch.queue),
	}
	if resp.Attached {
		resp.Lease = lease
		resp.ExpiresAt = ch.expiry.UnixMilli()
	}
	return resp
}

// --- child identity -------------------------------------------------------

type browserChildContextKey struct{}

// withBrowserChildIdentity marks a request as child-authenticated. It is
// applied inside privateStudioService in studioCommand, so the mark exists
// only on requests that already passed the private child bearer check; no
// header or body field can forge it.
func withBrowserChildIdentity(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), browserChildContextKey{}, true)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func browserChildRequest(r *http.Request) bool {
	marked, _ := r.Context().Value(browserChildContextKey{}).(bool)
	return marked
}

// --- handlers -------------------------------------------------------------

func browserCommandError(w http.ResponseWriter, status int, code, message string) {
	studioJSON(w, status, map[string]string{"error": message, "code": code})
}

func decodeBrowserJSON(w http.ResponseWriter, r *http.Request, limit int64, dst any, code string) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		browserCommandError(w, http.StatusBadRequest, code, err.Error())
		return false
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		browserCommandError(w, http.StatusBadRequest, code, "request body must be one JSON value")
		return false
	}
	return true
}

func browserCommandIDValid(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, c := range id {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '-' || c == '_' || c == '.' || c == ':':
		default:
			return false
		}
	}
	return true
}

func browserImageIDValid(id string) bool {
	decoded, err := hex.DecodeString(id)
	return err == nil && len(decoded) == 32
}

// browserCommandRevisionPair returns the current revision pair exactly as
// the image and plan routes report it: both values derive from one read
// of the main file on disk, so an edit made outside Studio (which the
// image route sees but lastGoodSource does not) is the current revision
// here too, not a stale lastGoodSource revision.
func (s *studio) browserCommandRevisionPair() (revision, sourceRevision string, err error) {
	raw, err := readStudioSource(s.path)
	if err != nil {
		return "", "", err
	}
	revision = studioRevision(raw)
	abs, err := filepath.Abs(s.path)
	if err != nil {
		return "", "", err
	}
	sourceRevision, err = project.ReadScoreRevisionWithOverrides(s.path, map[string][]byte{abs: raw})
	return revision, sourceRevision, err
}

func sameBrowserCommand(a, b browserCommandRequest) bool {
	if a.Revision != b.Revision || a.SourceRevision != b.SourceRevision ||
		!strings.EqualFold(a.ImageID, b.ImageID) || a.Action != b.Action {
		return false
	}
	return compactJSON(a.Args) == compactJSON(b.Args)
}

func compactJSON(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var buf strings.Builder
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	enc := json.NewEncoder(&buf)
	var value any
	if err := dec.Decode(&value); err != nil {
		return string(raw)
	}
	// Re-encoding a decoded value normalizes key order only through a map's
	// sorted marshal, which is enough to equate reordered args objects.
	if err := enc.Encode(value); err != nil {
		return string(raw)
	}
	return strings.TrimSpace(buf.String())
}

// browserCommandHandler accepts one agent command for the attached page.
// Submission is synchronous only for validation and admission (202 queued);
// execution and its result happen on the page and are read back by status.
func (s *studio) browserCommandHandler(w http.ResponseWriter, r *http.Request) {
	var cmd browserCommandRequest
	if !decodeBrowserJSON(w, r, browserCommandBodyMax, &cmd, "browser_command_invalid") {
		return
	}
	if !browserCommandIDValid(cmd.ID) {
		browserCommandError(w, http.StatusBadRequest, "browser_command_id_required", "command id is required and must be at most 128 characters of letters, digits, '-', '_', '.' or ':'")
		return
	}
	if cmd.ImageID != "" {
		cmd.ImageID = strings.ToLower(cmd.ImageID)
		if !browserImageIDValid(cmd.ImageID) {
			browserCommandError(w, http.StatusBadRequest, "browser_command_image_unsupported", "command imageID must be the SHA-256 image id from the image response")
			return
		}
	}
	if !browserCommandActions[cmd.Action] {
		browserCommandError(w, http.StatusBadRequest, "browser_command_action_unsupported", "browser commands allow transport, launch, slot, playFrom, preview, stopPreview, enumerate, arm, start, stop, recover, transcribe and analyzeInstrument")
		return
	}
	if len(cmd.Args) > 0 && string(cmd.Args) != "null" && !strings.HasPrefix(strings.TrimSpace(string(cmd.Args)), "{") {
		browserCommandError(w, http.StatusBadRequest, "browser_command_args_unsupported", "command args must be a JSON object")
		return
	}

	ch := s.browserChannel()

	// A remembered ID answers the retry without enqueueing again. This is
	// checked before attachment and staleness so a lost reply can always be
	// recovered, and a reused ID carrying different data is refused by name.
	ch.mu.Lock()
	ch.expireLocked(ch.now())
	attached, consent, pageImage := ch.lease != "", ch.consent, ch.imageID
	if existing := ch.byID[cmd.ID]; existing != nil {
		result, same := existing.result(), sameBrowserCommand(existing.cmd, cmd)
		ch.mu.Unlock()
		if !same {
			browserCommandError(w, http.StatusConflict, "browser_command_id_reused", "command id was already used with different revision, image, action or args")
			return
		}
		studioJSON(w, http.StatusOK, result)
		return
	}
	ch.mu.Unlock()
	if hook := browserCommandBetweenSectionsHook; hook != nil {
		hook()
	}

	if !attached {
		browserCommandError(w, http.StatusConflict, "browser_not_attached", "no browser page is attached; open Studio in a browser before sending browser commands")
		return
	}

	revision, sourceRevision, err := s.browserCommandRevisionPair()
	if err != nil {
		browserCommandError(w, http.StatusInternalServerError, "browser_command_revision_failed", err.Error())
		return
	}
	if cmd.Revision != "" && cmd.Revision != revision {
		browserCommandError(w, http.StatusConflict, "stale_revision", fmt.Sprintf("command revision %s does not match the current revision %s; refresh the image and plan before sending browser commands", cmd.Revision, revision))
		return
	}
	if cmd.SourceRevision != "" && cmd.SourceRevision != sourceRevision {
		browserCommandError(w, http.StatusConflict, "stale_revision", fmt.Sprintf("command sourceRevision %s does not match the current source revision %s; refresh the image and plan before sending browser commands", cmd.SourceRevision, sourceRevision))
		return
	}
	if cmd.ImageID != "" && !s.browserCommandImageKnown(cmd.ImageID, pageImage, cmd, sourceRevision) {
		browserCommandError(w, http.StatusConflict, "stale_revision", fmt.Sprintf("command imageID %s is not the image the page is playing nor a snapshot for the current source revision; refresh the image and plan before sending browser commands", cmd.ImageID))
		return
	}

	if browserMicrophoneActions[cmd.Action] && !consent {
		browserCommandError(w, http.StatusForbidden, "microphone_consent_required", "the attached page has not reported visible local microphone consent; arm the microphone in the page first")
		return
	}

	ch.mu.Lock()
	defer ch.mu.Unlock()
	ch.expireLocked(ch.now())
	if ch.lease == "" {
		browserCommandError(w, http.StatusConflict, "browser_not_attached", "no browser page is attached; open Studio in a browser before sending browser commands")
		return
	}
	if existing := ch.byID[cmd.ID]; existing != nil {
		if !sameBrowserCommand(existing.cmd, cmd) {
			browserCommandError(w, http.StatusConflict, "browser_command_id_reused", "command id was already used with different revision, image, action or args")
			return
		}
		studioJSON(w, http.StatusOK, existing.result())
		return
	}
	if browserMicrophoneActions[cmd.Action] && !ch.consent {
		browserCommandError(w, http.StatusForbidden, "microphone_consent_required", "the attached page has not reported visible local microphone consent; arm the microphone in the page first")
		return
	}
	if len(ch.queue) >= browserCommandQueueMax {
		browserCommandError(w, http.StatusConflict, "browser_command_queue_full", "the browser command queue is full; wait for the attached page to finish pending commands")
		return
	}
	rec := &browserCommandRecord{cmd: cmd, state: "queued"}
	ch.queue = append(ch.queue, rec)
	ch.byID[cmd.ID] = rec
	ch.order = append(ch.order, cmd.ID)
	ch.broadcastLocked()
	studioJSON(w, http.StatusAccepted, rec.result())
}

// browserCommandImageKnown reports whether an image ID names the image the
// page says it is playing or a prepared snapshot for the current source
// revision. The current-source filter applies whatever revision members
// the command carries: revision hashes only the main file, so after an
// imported-file edit a command carrying only revision would still match
// an outdated cached snapshot whose revision is unchanged. (The handler
// has already refused any sourceRevision that differs from the current
// one, so filtering every snapshot on the current source revision loses
// no valid command.)
func (s *studio) browserCommandImageKnown(imageID, pageImage string, cmd browserCommandRequest, currentSourceRevision string) bool {
	if pageImage != "" && strings.EqualFold(pageImage, imageID) {
		return true
	}
	for _, snap := range s.browserSnapshots.byImageID(imageID) {
		if cmd.Revision != "" && snap.revision != cmd.Revision {
			continue
		}
		if snap.key.SourceRevision != currentSourceRevision {
			continue
		}
		return true
	}
	return false
}

// browserCommandStatusHandler yields one command's stored result by id, or
// the channel summary (with no lease material) when no id is given.
func (s *studio) browserCommandStatusHandler(w http.ResponseWriter, r *http.Request) {
	ch := s.browserChannel()
	ch.mu.Lock()
	defer ch.mu.Unlock()
	ch.expireLocked(ch.now())
	if id := r.URL.Query().Get("id"); id != "" {
		rec := ch.byID[id]
		if rec == nil {
			browserCommandError(w, http.StatusNotFound, "browser_command_not_found", "no browser command with that id has been submitted to this Studio")
			return
		}
		studioJSON(w, http.StatusOK, rec.result())
		return
	}
	status := browserCommandStatus{
		Attached: ch.lease != "", Consent: ch.consent,
		Pending: len(ch.queue), ImageID: ch.imageID,
	}
	if status.Attached {
		status.ExpiresAt = ch.expiry.UnixMilli()
	}
	studioJSON(w, http.StatusOK, status)
}

// browserSessionHandler is the attached page's only handle on the channel:
// claim, poll (long poll, bounded), ack, complete, heartbeat and release.
// It requires the child identity marked at the private bearer boundary.
func (s *studio) browserSessionHandler(w http.ResponseWriter, r *http.Request) {
	if !browserChildRequest(r) {
		browserCommandError(w, http.StatusForbidden, "browser_child_required", "browser session operations require the authenticated Studio child")
		return
	}
	var req browserSessionRequest
	if !decodeBrowserJSON(w, r, browserSessionBodyMax, &req, "browser_session_invalid") {
		return
	}
	if req.ImageID != "" {
		req.ImageID = strings.ToLower(req.ImageID)
		if !browserImageIDValid(req.ImageID) {
			browserCommandError(w, http.StatusBadRequest, "browser_session_image_unsupported", "session imageID must be the SHA-256 image id of the image the page is playing")
			return
		}
	}
	ch := s.browserChannel()
	switch req.Action {
	case "claim":
		s.browserSessionClaim(w, ch, req)
	case "poll", "heartbeat":
		s.browserSessionPoll(w, r, ch, req)
	case "ack":
		s.browserSessionAck(w, ch, req)
	case "complete":
		s.browserSessionComplete(w, ch, req)
	case "release":
		s.browserSessionRelease(w, ch, req)
	default:
		browserCommandError(w, http.StatusBadRequest, "browser_session_action_unsupported", "browser session actions are claim, poll, heartbeat, ack, complete and release")
	}
}

func (s *studio) browserSessionClaim(w http.ResponseWriter, ch *browserCommandChannel, req browserSessionRequest) {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		browserCommandError(w, http.StatusInternalServerError, "browser_session_failed", err.Error())
		return
	}
	ch.mu.Lock()
	defer ch.mu.Unlock()
	ch.expireLocked(ch.now())
	if ch.lease != "" && subtle.ConstantTimeCompare([]byte(req.Lease), []byte(ch.lease)) != 1 {
		browserCommandError(w, http.StatusConflict, "browser_lease_held", "another browser page already owns this Studio's browser session")
		return
	}
	if ch.lease == "" {
		ch.lease = hex.EncodeToString(secret[:])
		ch.consent = false
	}
	if req.Consent != nil {
		ch.consent = *req.Consent
	}
	if req.ImageID != "" {
		ch.imageID = req.ImageID
	}
	ch.renewLocked()
	ch.broadcastLocked()
	studioJSON(w, http.StatusOK, ch.sessionLocked(ch.lease))
}

func (s *studio) browserSessionPoll(w http.ResponseWriter, r *http.Request, ch *browserCommandChannel, req browserSessionRequest) {
	wait := time.Duration(req.WaitMS) * time.Millisecond
	if req.Action == "heartbeat" {
		wait = 0
	}
	if wait < 0 {
		wait = 0
	}
	if wait > browserPollMaxWait {
		wait = browserPollMaxWait
	}
	deadline := time.Now().Add(wait)
	for {
		ch.mu.Lock()
		ch.expireLocked(ch.now())
		if status, code, message := ch.leaseErrorLocked(req.Lease); status != 0 {
			ch.mu.Unlock()
			browserCommandError(w, status, code, message)
			return
		}
		if req.Consent != nil {
			ch.consent = *req.Consent
		}
		if req.ImageID != "" {
			ch.imageID = req.ImageID
		}
		ch.renewLocked()
		if len(ch.queue) > 0 && ch.queue[0].state != "running" {
			head := ch.queue[0]
			head.state = "delivered"
			cmd := head.cmd
			resp := ch.sessionLocked(ch.lease)
			resp.Command = &cmd
			ch.mu.Unlock()
			studioJSON(w, http.StatusOK, resp)
			return
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			resp := ch.sessionLocked(ch.lease)
			ch.mu.Unlock()
			studioJSON(w, http.StatusOK, resp)
			return
		}
		notify := ch.notify
		ch.mu.Unlock()
		timer := time.NewTimer(remaining)
		select {
		case <-notify:
			timer.Stop()
		case <-timer.C:
		case <-r.Context().Done():
			timer.Stop()
			return
		}
	}
}

func (s *studio) browserSessionAck(w http.ResponseWriter, ch *browserCommandChannel, req browserSessionRequest) {
	ch.mu.Lock()
	defer ch.mu.Unlock()
	ch.expireLocked(ch.now())
	if status, code, message := ch.leaseErrorLocked(req.Lease); status != 0 {
		browserCommandError(w, status, code, message)
		return
	}
	rec := ch.byID[req.ID]
	if rec == nil {
		browserCommandError(w, http.StatusNotFound, "browser_command_not_found", "no browser command with that id has been submitted to this Studio")
		return
	}
	if rec.completed() {
		ch.renewLocked()
		resp := ch.sessionLocked(ch.lease)
		result := rec.result()
		resp.Result = &result
		studioJSON(w, http.StatusOK, resp)
		return
	}
	if len(ch.queue) == 0 || ch.queue[0] != rec {
		browserCommandError(w, http.StatusConflict, "browser_command_out_of_order", "only the oldest outstanding browser command can be acknowledged")
		return
	}
	if rec.state == "queued" {
		browserCommandError(w, http.StatusConflict, "browser_command_not_delivered", "the command has not been delivered by a poll yet")
		return
	}
	rec.state = "running"
	ch.renewLocked()
	resp := ch.sessionLocked(ch.lease)
	result := rec.result()
	resp.Result = &result
	studioJSON(w, http.StatusOK, resp)
}

func (s *studio) browserSessionComplete(w http.ResponseWriter, ch *browserCommandChannel, req browserSessionRequest) {
	state := req.State
	if state == "" {
		state = "completed"
	}
	if state != "completed" && state != "failed" {
		browserCommandError(w, http.StatusBadRequest, "browser_session_state_unsupported", "a completion state must be completed or failed")
		return
	}
	ch.mu.Lock()
	defer ch.mu.Unlock()
	ch.expireLocked(ch.now())
	if status, code, message := ch.leaseErrorLocked(req.Lease); status != 0 {
		browserCommandError(w, status, code, message)
		return
	}
	rec := ch.byID[req.ID]
	if rec == nil {
		browserCommandError(w, http.StatusNotFound, "browser_command_not_found", "no browser command with that id has been submitted to this Studio")
		return
	}
	if rec.completed() {
		// Idempotent replay: the first completion stands.
		ch.renewLocked()
		resp := ch.sessionLocked(ch.lease)
		result := rec.result()
		resp.Result = &result
		studioJSON(w, http.StatusOK, resp)
		return
	}
	if len(ch.queue) == 0 || ch.queue[0] != rec {
		browserCommandError(w, http.StatusConflict, "browser_command_out_of_order", "only the oldest outstanding browser command can be completed")
		return
	}
	if rec.state == "queued" {
		browserCommandError(w, http.StatusConflict, "browser_command_not_delivered", "the command has not been delivered by a poll yet")
		return
	}
	rec.state, rec.code, rec.message, rec.tick, rec.take = state, req.Code, req.Message, req.Tick, req.Take
	ch.queue = ch.queue[1:]
	ch.evictLocked()
	ch.renewLocked()
	ch.broadcastLocked()
	resp := ch.sessionLocked(ch.lease)
	result := rec.result()
	resp.Result = &result
	studioJSON(w, http.StatusOK, resp)
}

func (s *studio) browserSessionRelease(w http.ResponseWriter, ch *browserCommandChannel, req browserSessionRequest) {
	ch.mu.Lock()
	defer ch.mu.Unlock()
	ch.expireLocked(ch.now())
	if status, code, message := ch.leaseErrorLocked(req.Lease); status != 0 {
		browserCommandError(w, status, code, message)
		return
	}
	headWasRunning := len(ch.queue) > 0 && ch.queue[0].state == "running"
	var head *browserCommandRecord
	if len(ch.queue) > 0 {
		head = ch.queue[0]
	}
	ch.lease, ch.consent, ch.imageID = "", false, ""
	if headWasRunning {
		head.state, head.code = "failed", "session_lost"
		head.message = "the attached browser page released its session while the command was running"
		ch.queue = ch.queue[1:]
		ch.evictLocked()
	} else if head != nil && head.state == "delivered" {
		head.state = "queued"
	}
	ch.broadcastLocked()
	studioJSON(w, http.StatusOK, ch.sessionLocked(""))
}

// readStudioSource is the plain file read used when a hand-built studio has
// no resident source. Production studios always carry lastGoodSource.
func readStudioSource(path string) ([]byte, error) {
	return os.ReadFile(path)
}
