package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Wire shapes are defined here, independently of the implementation types, so
// the tests pin the documented JSON contract:
// command  {id,revision,sourceRevision,imageID,action,args}
// result   {id,state,code,message,tick,take}

type browserCommandWire struct {
	ID             string          `json:"id"`
	Revision       string          `json:"revision,omitempty"`
	SourceRevision string          `json:"sourceRevision,omitempty"`
	ImageID        string          `json:"imageID,omitempty"`
	Action         string          `json:"action,omitempty"`
	Args           json.RawMessage `json:"args,omitempty"`
}

type browserResultWire struct {
	ID      string `json:"id"`
	State   string `json:"state"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	Tick    *int64 `json:"tick,omitempty"`
	Take    string `json:"take,omitempty"`
}

type browserSessionWire struct {
	Lease    string              `json:"lease,omitempty"`
	Attached bool                `json:"attached"`
	Consent  bool                `json:"consent"`
	Command  *browserCommandWire `json:"command,omitempty"`
	Result   *browserResultWire  `json:"result,omitempty"`
	Pending  int                 `json:"pending"`
}

type browserStatusWire struct {
	Attached bool   `json:"attached"`
	Consent  bool   `json:"consent"`
	Pending  int    `json:"pending"`
	ImageID  string `json:"imageID,omitempty"`
}

func browserCall(t *testing.T, handler http.Handler, method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var input bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&input).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &input)
	req.Host = "127.0.0.1:1234"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func browserCallDecode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %v: %v (body %s)", &out, err, rec.Body.String())
	}
	return out
}

// browserChildService reproduces the production wiring of studioCommand: the
// private child bearer at the outside, the child-identity marker inside it.
func browserChildService(t *testing.T, s *studio) (http.Handler, string) {
	t.Helper()
	handler, token, err := privateStudioService(withBrowserChildIdentity(s.domainRoutes()))
	if err != nil {
		t.Fatal(err)
	}
	return handler, token
}

func browserBearer(token string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + token}
}

func browserRevisionPair(t *testing.T, s *studio) (revision, sourceRevision, imageID string) {
	t.Helper()
	img := fetchBrowserImage(t, s.domainRoutes(), "rate=48000")
	return img.Header().Get("X-Cicada-Revision"), img.Header().Get("X-Cicada-Source-Revision"), img.Header().Get("X-Cicada-Image-ID")
}

func browserClaim(t *testing.T, handler http.Handler, token string, consent bool, imageID string) browserSessionWire {
	t.Helper()
	rec := browserCall(t, handler, http.MethodPost, "/api/browser/v1/session", map[string]any{
		"action": "claim", "consent": consent, "imageID": imageID,
	}, browserBearer(token))
	if rec.Code != http.StatusOK {
		t.Fatalf("claim = %d %s", rec.Code, rec.Body.String())
	}
	out := browserCallDecode[browserSessionWire](t, rec)
	if out.Lease == "" || !out.Attached {
		t.Fatalf("claim = %+v, want attached lease", out)
	}
	return out
}

func browserSessionPost(t *testing.T, handler http.Handler, token string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	return browserCall(t, handler, http.MethodPost, "/api/browser/v1/session", body, browserBearer(token))
}

// A service with no attached page refuses commands by name, and a command
// bound to a stale revision pair or image is refused even with a page.
func TestBrowserCommandNoAttachmentAndStaleRefusal(t *testing.T) {
	s, _ := browserPlanStudio(t, "cicada 2\n"+studioScore)
	handler, token := browserChildService(t, s)
	revision, sourceRevision, imageID := browserRevisionPair(t, s)

	good := browserCommandWire{ID: "cmd-1", Revision: revision, SourceRevision: sourceRevision, ImageID: imageID, Action: "transport", Args: json.RawMessage(`{"action":"play"}`)}
	rec := browserCall(t, handler, http.MethodPost, "/api/browser/v1/command", good, browserBearer(token))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "browser_not_attached") {
		t.Fatalf("no attachment = %d %s, want 409 browser_not_attached", rec.Code, rec.Body.String())
	}

	claim := browserClaim(t, handler, token, false, imageID)
	_ = claim

	stale := good
	stale.ID = "cmd-stale"
	stale.Revision = strings.Repeat("0", 64)
	rec = browserCall(t, handler, http.MethodPost, "/api/browser/v1/command", stale, browserBearer(token))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "stale_revision") {
		t.Fatalf("stale revision = %d %s, want 409 stale_revision", rec.Code, rec.Body.String())
	}

	staleImage := good
	staleImage.ID = "cmd-stale-image"
	staleImage.ImageID = strings.Repeat("ab", 32)
	rec = browserCall(t, handler, http.MethodPost, "/api/browser/v1/command", staleImage, browserBearer(token))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "stale_revision") {
		t.Fatalf("stale image = %d %s, want 409 stale_revision", rec.Code, rec.Body.String())
	}

	unsupported := good
	unsupported.ID = "cmd-bad-action"
	unsupported.Action = "delete-song"
	rec = browserCall(t, handler, http.MethodPost, "/api/browser/v1/command", unsupported, browserBearer(token))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "browser_command_action_unsupported") {
		t.Fatalf("unsupported action = %d %s, want 400 browser_command_action_unsupported", rec.Code, rec.Body.String())
	}
}

// Microphone actions need the page's visible local consent; a lease alone
// does not grant it. Non-microphone actions do not need consent.
func TestBrowserCommandConsentGate(t *testing.T) {
	s, _ := browserPlanStudio(t, "cicada 2\n"+studioScore)
	handler, token := browserChildService(t, s)
	revision, sourceRevision, imageID := browserRevisionPair(t, s)
	base := browserCommandWire{Revision: revision, SourceRevision: sourceRevision, ImageID: imageID}

	// Claimed without consent.
	first := browserClaim(t, handler, token, false, imageID)
	for _, tc := range []struct{ id, action string }{
		{"cmd-arm", "arm"}, {"cmd-start", "start"}, {"cmd-enumerate", "enumerate"},
	} {
		cmd := base
		cmd.ID, cmd.Action = tc.id, tc.action
		rec := browserCall(t, handler, http.MethodPost, "/api/browser/v1/command", cmd, browserBearer(token))
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "microphone_consent_required") {
			t.Fatalf("%s without consent = %d %s, want 403 microphone_consent_required", tc.action, rec.Code, rec.Body.String())
		}
	}
	// Transport needs no microphone consent.
	cmd := base
	cmd.ID, cmd.Action = "cmd-transport", "transport"
	if rec := browserCall(t, handler, http.MethodPost, "/api/browser/v1/command", cmd, browserBearer(token)); rec.Code != http.StatusAccepted {
		t.Fatalf("transport without consent = %d %s, want 202", rec.Code, rec.Body.String())
	}
	// Release, re-claim with visible consent: microphone actions now enqueue.
	lease := first.Lease
	rec := browserSessionPost(t, handler, token, map[string]any{"action": "release", "lease": lease})
	if rec.Code != http.StatusOK {
		t.Fatalf("release = %d %s", rec.Code, rec.Body.String())
	}
	claim := browserClaim(t, handler, token, true, imageID)
	if !claim.Consent {
		t.Fatalf("re-claim consent = %+v, want true", claim)
	}
	cmd = base
	cmd.ID, cmd.Action = "cmd-arm2", "arm"
	if rec := browserCall(t, handler, http.MethodPost, "/api/browser/v1/command", cmd, browserBearer(token)); rec.Code != http.StatusAccepted {
		t.Fatalf("arm with consent = %d %s, want 202", rec.Code, rec.Body.String())
	}
}

// Claim, duplicate enqueue, duplicate delivery before ack, ack, complete,
// status, wrong lease, fabricated lease and expiry of the one owner lease.
func TestBrowserCommandLeaseLifecycleDuplicateAndExpiry(t *testing.T) {
	s, _ := browserPlanStudio(t, "cicada 2\n"+studioScore)
	handler, token := browserChildService(t, s)
	revision, sourceRevision, imageID := browserRevisionPair(t, s)

	now := time.Unix(1_700_000_000, 0)
	s.browserChannel().now = func() time.Time { return now }

	claim := browserClaim(t, handler, token, true, imageID)
	lease := claim.Lease

	// A second owner cannot take the held lease, and a fabricated lease
	// authorizes nothing.
	rec := browserSessionPost(t, handler, token, map[string]any{"action": "claim", "consent": true})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "browser_lease_held") {
		t.Fatalf("second claim = %d %s, want 409 browser_lease_held", rec.Code, rec.Body.String())
	}
	rec = browserSessionPost(t, handler, token, map[string]any{"action": "poll", "lease": "fabricated-lease", "waitMs": 0})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "browser_lease_invalid") {
		t.Fatalf("fabricated lease poll = %d %s, want 403 browser_lease_invalid", rec.Code, rec.Body.String())
	}

	cmd := browserCommandWire{ID: "cmd-1", Revision: revision, SourceRevision: sourceRevision, ImageID: imageID, Action: "launch", Args: json.RawMessage(`{"scene":"main"}`)}
	rec = browserCall(t, handler, http.MethodPost, "/api/browser/v1/command", cmd, browserBearer(token))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("command = %d %s, want 202", rec.Code, rec.Body.String())
	}
	if got := browserCallDecode[browserResultWire](t, rec); got.ID != "cmd-1" || got.State != "queued" {
		t.Fatalf("command reply = %+v, want queued cmd-1", got)
	}
	// Duplicate delivery of the agent's POST: same record, no second enqueue.
	rec = browserCall(t, handler, http.MethodPost, "/api/browser/v1/command", cmd, browserBearer(token))
	if rec.Code != http.StatusOK || browserCallDecode[browserResultWire](t, rec).State != "queued" {
		t.Fatalf("duplicate command = %d %s, want 200 queued", rec.Code, rec.Body.String())
	}
	// The same ID with a different payload is a named refusal, not a replay.
	changed := cmd
	changed.Action = "slot"
	rec = browserCall(t, handler, http.MethodPost, "/api/browser/v1/command", changed, browserBearer(token))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "browser_command_id_reused") {
		t.Fatalf("reused id = %d %s, want 409 browser_command_id_reused", rec.Code, rec.Body.String())
	}

	// Poll delivers the head; polling again before ack redelivers the same
	// command (at-least-once) rather than a duplicate execution record.
	for i := 0; i < 2; i++ {
		rec = browserSessionPost(t, handler, token, map[string]any{"action": "poll", "lease": lease, "waitMs": 0})
		if rec.Code != http.StatusOK {
			t.Fatalf("poll %d = %d %s", i, rec.Code, rec.Body.String())
		}
		got := browserCallDecode[browserSessionWire](t, rec)
		if got.Command == nil || got.Command.ID != "cmd-1" || got.Command.Action != "launch" {
			t.Fatalf("poll %d command = %+v, want cmd-1 launch", i, got.Command)
		}
	}
	// Wrong lease cannot ack.
	rec = browserSessionPost(t, handler, token, map[string]any{"action": "ack", "lease": "wrong-lease", "id": "cmd-1"})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "browser_lease_invalid") {
		t.Fatalf("wrong-lease ack = %d %s, want 403 browser_lease_invalid", rec.Code, rec.Body.String())
	}
	rec = browserSessionPost(t, handler, token, map[string]any{"action": "ack", "lease": lease, "id": "cmd-1"})
	if rec.Code != http.StatusOK || browserCallDecode[browserSessionWire](t, rec).Result.State != "running" {
		t.Fatalf("ack = %d %s, want running", rec.Code, rec.Body.String())
	}
	// Duplicate ack is idempotent.
	rec = browserSessionPost(t, handler, token, map[string]any{"action": "ack", "lease": lease, "id": "cmd-1"})
	if rec.Code != http.StatusOK {
		t.Fatalf("duplicate ack = %d %s, want 200", rec.Code, rec.Body.String())
	}

	tick := int64(2880)
	rec = browserSessionPost(t, handler, token, map[string]any{
		"action": "complete", "lease": lease, "id": "cmd-1",
		"state": "completed", "tick": tick, "take": "take-7",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("complete = %d %s", rec.Code, rec.Body.String())
	}
	// Agent-visible status carries the landed result exactly once.
	rec = browserCall(t, handler, http.MethodGet, "/api/browser/v1/status?id=cmd-1", nil, browserBearer(token))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d %s", rec.Code, rec.Body.String())
	}
	res := browserCallDecode[browserResultWire](t, rec)
	if res.State != "completed" || res.Tick == nil || *res.Tick != 2880 || res.Take != "take-7" {
		t.Fatalf("status result = %+v, want completed tick 2880 take-7", res)
	}
	// Duplicate complete with the same lease returns the stored result.
	rec = browserSessionPost(t, handler, token, map[string]any{
		"action": "complete", "lease": lease, "id": "cmd-1", "state": "failed", "code": "late_failure",
	})
	if rec.Code != http.StatusOK || browserCallDecode[browserSessionWire](t, rec).Result.State != "completed" {
		t.Fatalf("duplicate complete = %d %s, want stored completed", rec.Code, rec.Body.String())
	}

	// Expiry: past the lease TTL the attachment and its consent are gone.
	now = now.Add(time.Hour)
	next := cmd
	next.ID = "cmd-after-expiry"
	rec = browserCall(t, handler, http.MethodPost, "/api/browser/v1/command", next, browserBearer(token))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "browser_not_attached") {
		t.Fatalf("command after expiry = %d %s, want 409 browser_not_attached", rec.Code, rec.Body.String())
	}
	rec = browserSessionPost(t, handler, token, map[string]any{"action": "poll", "lease": lease, "waitMs": 0})
	if rec.Code != http.StatusForbidden && rec.Code != http.StatusConflict {
		t.Fatalf("poll after expiry = %d %s, want named refusal", rec.Code, rec.Body.String())
	}
}

// Session operations require the child identity established at the private
// boundary: forged headers claiming child/lease prove nothing, anonymous
// callers reach neither command, status nor session, and the qualification
// mux does not mount any of it.
func TestBrowserCommandForgedChildIdentityAndHiddenMux(t *testing.T) {
	s, _ := browserPlanStudio(t, "cicada 2\n"+studioScore)
	revision, sourceRevision, imageID := browserRevisionPair(t, s)
	_ = revision
	_ = sourceRevision
	_ = imageID

	domain := s.domainRoutes()
	forged := map[string]string{
		"X-Cicada-Child": "1", "X-Cicada-Browser-Lease": "fabricated", "X-Cicada-Role": "child",
	}
	rec := browserCall(t, domain, http.MethodPost, "/api/browser/v1/session", map[string]any{"action": "claim", "consent": true, "lease": "fabricated"}, forged)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "browser_child_required") {
		t.Fatalf("forged child claim = %d %s, want 403 browser_child_required", rec.Code, rec.Body.String())
	}

	handler, token := browserChildService(t, s)
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/browser/v1/command", browserCommandWire{ID: "cmd-anon", Action: "transport"}},
		{http.MethodGet, "/api/browser/v1/status", nil},
		{http.MethodPost, "/api/browser/v1/session", map[string]any{"action": "claim"}},
	} {
		for _, auth := range []string{"", "Bearer wrong-token"} {
			headers := map[string]string{}
			if auth != "" {
				headers["Authorization"] = auth
			}
			rec := browserCall(t, handler, tc.method, tc.path, tc.body, headers)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("anonymous %s %s = %d %s, want 401", tc.method, tc.path, rec.Code, rec.Body.String())
			}
		}
	}
	// With the real child bearer the same session claim succeeds (control).
	rec = browserCall(t, handler, http.MethodPost, "/api/browser/v1/session", map[string]any{"action": "claim"}, browserBearer(token))
	if rec.Code != http.StatusOK {
		t.Fatalf("child claim = %d %s, want 200", rec.Code, rec.Body.String())
	}

	// The qualification mux hides the whole API.
	qualification := s.routes()
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/browser/v1/command", browserCommandWire{ID: "cmd-q", Action: "transport"}},
		{http.MethodGet, "/api/browser/v1/status", nil},
		{http.MethodPost, "/api/browser/v1/session", map[string]any{"action": "claim"}},
	} {
		rec := browserCall(t, qualification, tc.method, tc.path, tc.body, nil)
		// 404, or 405 from the mux's method patterns: either way the
		// browser command handler never runs on this mux.
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("qualification %s %s = %d, want 404 or 405", tc.method, tc.path, rec.Code)
		}
	}
}

// A long poll waits for work, delivery is ordered one-at-a-time, and the
// summary status reports attachment without leaking the lease.
func TestBrowserCommandLongPollOrderingAndStatus(t *testing.T) {
	s, _ := browserPlanStudio(t, "cicada 2\n"+studioScore)
	handler, token := browserChildService(t, s)
	revision, sourceRevision, imageID := browserRevisionPair(t, s)
	claim := browserClaim(t, handler, token, true, imageID)

	status := browserCallDecode[browserStatusWire](t, browserCall(t, handler, http.MethodGet, "/api/browser/v1/status", nil, browserBearer(token)))
	if !status.Attached || !status.Consent || status.ImageID != imageID {
		t.Fatalf("status = %+v, want attached consent image", status)
	}
	if strings.Contains(browserCall(t, handler, http.MethodGet, "/api/browser/v1/status", nil, browserBearer(token)).Body.String(), claim.Lease) {
		t.Fatal("status leaked the session lease to the command caller")
	}

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- browserSessionPost(t, handler, token, map[string]any{"action": "poll", "lease": claim.Lease, "waitMs": 5000})
	}()
	time.Sleep(50 * time.Millisecond)
	for _, id := range []string{"cmd-a", "cmd-b"} {
		cmd := browserCommandWire{ID: id, Revision: revision, SourceRevision: sourceRevision, ImageID: imageID, Action: "transport"}
		if rec := browserCall(t, handler, http.MethodPost, "/api/browser/v1/command", cmd, browserBearer(token)); rec.Code != http.StatusAccepted {
			t.Fatalf("command %s = %d %s", id, rec.Code, rec.Body.String())
		}
	}
	select {
	case rec := <-done:
		got := browserCallDecode[browserSessionWire](t, rec)
		if got.Command == nil || got.Command.ID != "cmd-a" {
			t.Fatalf("long poll command = %+v, want cmd-a first", got.Command)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("long poll did not deliver cmd-a")
	}
	// cmd-b is not delivered until cmd-a completes.
	rec := browserSessionPost(t, handler, token, map[string]any{"action": "poll", "lease": claim.Lease, "waitMs": 0})
	if browserCallDecode[browserSessionWire](t, rec).Command == nil {
		// cmd-a is delivered-but-unacked, so a re-poll may redeliver cmd-a;
		// it must never skip ahead to cmd-b.
		t.Fatal("poll returned no command while cmd-a is unacked")
	} else if got := browserCallDecode[browserSessionWire](t, rec); got.Command.ID != "cmd-a" {
		t.Fatalf("poll skipped ahead to %s, want redelivery of cmd-a", got.Command.ID)
	}
	rec = browserSessionPost(t, handler, token, map[string]any{"action": "complete", "lease": claim.Lease, "id": "cmd-a", "state": "completed"})
	if rec.Code != http.StatusOK {
		t.Fatalf("complete cmd-a = %d %s", rec.Code, rec.Body.String())
	}
	rec = browserSessionPost(t, handler, token, map[string]any{"action": "poll", "lease": claim.Lease, "waitMs": 0})
	if got := browserCallDecode[browserSessionWire](t, rec); got.Command == nil || got.Command.ID != "cmd-b" {
		t.Fatalf("poll after complete = %+v, want cmd-b", got.Command)
	}
}
