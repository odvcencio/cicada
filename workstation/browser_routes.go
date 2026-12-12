package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	"m31labs.dev/gosx/session"
)

// Versioned browser routes: GET /__browser/plan (also mounted at the core's
// /api/browser/v1/plan path), POST /__browser/session and
// POST /__browser/preview. These are the only browser-facing forwards to the
// private core's versioned browser API and library preview; nothing here is
// a general proxy, and no upstream path or field beyond the allowlists below
// can be named by the page.
//
// Session and preview are bound to the local owner: the session middleware
// applies CSRF first, and the handlers additionally require the established
// local-owner session (the bootstrapped identity when a state directory
// exists, like the capture spool routes). Plan and image reads stay plain
// GETs behind the loopback middleware, like the existing image route.
//
// Every forwarded response is read in full under a byte limit before any
// header or byte reaches the page, so an oversized (including chunked)
// upstream body is refused by name instead of being silently truncated at a
// copy limit. Only an allowlist of headers crosses back — never the child
// bearer or any other upstream credential — and redirects from the private
// core are refused rather than followed.

const (
	// browserStreamResponseLimit caps every forwarded binary or plan body.
	// A CIC1 image or kernel WASM above it is refused, not truncated.
	browserStreamResponseLimit = 16 << 20
	// browserSessionResponseLimit caps one session reply (a delivered
	// command's args are bounded well below this by the core).
	browserSessionResponseLimit = 1 << 20
	browserSessionRequestLimit  = 64 << 10 // mirrors the core's session body cap
	browserPreviewRequestLimit  = 64 << 10 // allowlisted scalar fields only
	// browserPollMaxWait mirrors the core's long-poll bound.
	browserPollMaxWaitMS = 25_000
)

// browserPreviewTimeout bounds one preview forward. It is a variable so
// tests can shrink it; production previews compile one short image.
var browserPreviewTimeout = 15 * time.Second

// browserForwardHeaders is the only response-header allowlist crossing from
// the private core to the page: content metadata plus the image identity,
// revision pair and kernel flavor the browser controller binds to.
var browserForwardHeaders = []string{
	"Content-Type",
	"Cache-Control",
	"ETag",
	"X-Content-Type-Options",
	"Content-Length",
	"X-Cicada-Image-ID",
	"X-Cicada-Revision",
	"X-Cicada-Source-Revision",
	"X-Cicada-Count-In-Bars",
	"X-Cicada-Tempo-Milli",
	"X-Cicada-Required-Capabilities",
	"X-Cicada-Kernel-Flavor",
}

type browserUpstreamFailure struct {
	Status  int
	Code    string
	Message string
}

// browserSessionForward mirrors the core's session request fields. Decoding
// with DisallowUnknownFields makes this struct the allowlist: anything else
// (a path, a bearer, a stray field) is refused before forwarding.
type browserSessionForward struct {
	Action  string `json:"action"`
	Lease   string `json:"lease,omitempty"`
	Consent *bool  `json:"consent,omitempty"`
	ImageID string `json:"imageID,omitempty"`
	WaitMS  int    `json:"waitMs,omitempty"`
	ID      string `json:"id,omitempty"`
	State   string `json:"state,omitempty"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	Tick    *int64 `json:"tick,omitempty"`
	Take    string `json:"take,omitempty"`
}

// browserPreviewForward is the preview field allowlist: exactly the fields
// the core's library preview reads (mode, library path/item, the revision
// it was made against, the actual rate, and the stop action).
type browserPreviewForward struct {
	Action   string `json:"action,omitempty"`
	Mode     string `json:"mode,omitempty"`
	Path     string `json:"path,omitempty"`
	Item     string `json:"item,omitempty"`
	Revision string `json:"revision"`
	Rate     int    `json:"rate,omitempty"`
}

func writeBrowserRouteError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message, "code": code})
}

// browserRouteOwnerID resolves the local owner for session/preview. With a
// note store it requires the bootstrapped local-owner session (both stored
// fields matching, read-only like the spool caller — never creating one);
// without one the established workspace-owner session is the owner.
func (s *studioApp) browserRouteOwnerID(w http.ResponseWriter, r *http.Request) (string, bool) {
	owner, actor := "", ""
	if store := session.Current(r); store != nil {
		owner = store.String("workspace-owner")
		actor = store.String("collaboration-user")
	}
	if owner == "" {
		writeBrowserRouteError(w, http.StatusForbidden, "browser_owner_required",
			"browser session and preview routes require the local owner session; open Studio as the local owner")
		return "", false
	}
	if s.notes != nil {
		root, err := os.OpenRoot(s.notes.dir)
		if err != nil {
			writeBrowserRouteError(w, http.StatusForbidden, "browser_owner_required",
				"browser session and preview routes require the local owner session; open Studio as the local owner")
			return "", false
		}
		access, err := loadWorkspaceAccess(root)
		root.Close()
		if err != nil || access.Local == nil || actor != access.Local.Actor || owner != access.Local.NotesOwner {
			writeBrowserRouteError(w, http.StatusForbidden, "browser_owner_required",
				"browser session and preview routes require the local owner session; open Studio as the local owner")
			return "", false
		}
		return access.Local.NotesOwner, true
	}
	return owner, true
}

func decodeBrowserRouteJSON(w http.ResponseWriter, r *http.Request, limit int64, dst any, code string) bool {
	if r.ContentLength > limit {
		writeBrowserRouteError(w, http.StatusRequestEntityTooLarge, code,
			fmt.Sprintf("request exceeds %d bytes", limit))
		return false
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		writeBrowserRouteError(w, http.StatusBadRequest, code, "read request: "+err.Error())
		return false
	}
	if int64(len(data)) > limit {
		writeBrowserRouteError(w, http.StatusRequestEntityTooLarge, code,
			fmt.Sprintf("request exceeds %d bytes", limit))
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeBrowserRouteError(w, http.StatusBadRequest, code, "decode request: "+err.Error())
		return false
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		writeBrowserRouteError(w, http.StatusBadRequest, code, "expected one JSON request")
		return false
	}
	return true
}

// browserRouteRequest is the bounded backend call for these routes: the
// child bearer travels to the core here and nowhere else, redirects are
// never followed, and the caller's context plus client timeout bound the
// whole exchange including the response read.
func (b *backend) browserRouteRequest(ctx context.Context, method, path string, body []byte, timeout time.Duration) (*http.Response, error) {
	u := *b.url
	resource, err := url.ParseRequestURI(path)
	if err != nil || resource.IsAbs() || resource.Host != "" {
		return nil, fmt.Errorf("audio service resource must be a local path")
	}
	u.Path, u.RawPath, u.RawQuery = resource.Path, resource.RawPath, resource.RawQuery
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if b.token != "" {
		req.Header.Set("Authorization", "Bearer "+b.token)
	}
	client := &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Tymbal service is unavailable: %w", err)
	}
	return response, nil
}

// readLimitedUpstreamResponse buffers one upstream body under limit,
// refusing redirects and oversized bodies (declared or chunked) before a
// single byte is forwarded. HEAD replies carry no body to read.
func readLimitedUpstreamResponse(resp *http.Response, head bool, limit int64) ([]byte, *browserUpstreamFailure) {
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, &browserUpstreamFailure{Status: http.StatusBadGateway, Code: "browser_upstream_redirect",
			Message: "audio service redirected; redirects are refused"}
	}
	if !head && resp.ContentLength > limit {
		return nil, &browserUpstreamFailure{Status: http.StatusBadGateway, Code: "browser_response_too_large",
			Message: fmt.Sprintf("audio service response exceeds %d bytes", limit)}
	}
	if head {
		return nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, &browserUpstreamFailure{Status: http.StatusBadGateway, Code: "browser_response_unreadable",
			Message: "read audio service response: " + err.Error()}
	}
	if int64(len(data)) > limit {
		return nil, &browserUpstreamFailure{Status: http.StatusBadGateway, Code: "browser_response_too_large",
			Message: fmt.Sprintf("audio service response exceeds %d bytes", limit)}
	}
	return data, nil
}

// writeBrowserUpstreamResponse forwards a buffered upstream reply: only the
// header allowlist crosses, the status (409/422 refusals included) and the
// exact bytes are preserved, and Cache-Control is forced to no-store.
func writeBrowserUpstreamResponse(w http.ResponseWriter, r *http.Request, resp *http.Response, body []byte) {
	for _, key := range browserForwardHeaders {
		if key == "Content-Length" {
			continue
		}
		if value := resp.Header.Get(key); value != "" {
			w.Header().Set(key, value)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		if value := resp.Header.Get("Content-Length"); value != "" {
			w.Header().Set("Content-Length", value)
		}
	} else {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	}
	w.WriteHeader(resp.StatusCode)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

// forwardBrowserRoute runs one bounded upstream exchange and writes the
// reply, or one named JSON refusal. It returns false when it already
// refused, so callers apply no further handling.
func (s *studioApp) forwardBrowserRoute(w http.ResponseWriter, r *http.Request, method, upstreamPath string, body []byte, timeout time.Duration, limit int64) bool {
	if s.backend == nil {
		writeBrowserRouteError(w, http.StatusServiceUnavailable, "backend-unavailable",
			"browser route unavailable: no Tymbal service is configured for this workspace")
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	resp, err := s.backend.browserRouteRequest(ctx, method, upstreamPath, body, timeout)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			writeBrowserRouteError(w, http.StatusGatewayTimeout, "browser_upstream_timeout",
				"audio service timed out; the browser request was cancelled")
			return false
		}
		writeBrowserRouteError(w, http.StatusBadGateway, "browser_upstream_unavailable", err.Error())
		return false
	}
	defer resp.Body.Close()
	data, failure := readLimitedUpstreamResponse(resp, r.Method == http.MethodHead, limit)
	if failure != nil {
		writeBrowserRouteError(w, failure.Status, failure.Code, failure.Message)
		return false
	}
	writeBrowserUpstreamResponse(w, r, resp, data)
	return true
}

// serveBrowserPlan forwards GET /api/browser/v1/plan, carrying only the
// plan's own query allowlist (image id, revision pair, rate, capture mode)
// so the page cannot name any other core parameter.
func (s *studioApp) serveBrowserPlan(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	forwarded := url.Values{}
	for _, key := range []string{"id", "imageID", "revision", "sourceRevision", "rate", "capture"} {
		if values, ok := query[key]; ok && len(values) > 0 {
			forwarded[key] = values
		}
	}
	path := "/api/browser/v1/plan"
	if encoded := forwarded.Encode(); encoded != "" {
		path += "?" + encoded
	}
	s.forwardBrowserRoute(w, r, http.MethodGet, path, nil, 15*time.Second, browserStreamResponseLimit)
}

// serveBrowserSession relays one page session operation to the core.
// Long polls are bounded three ways: the wait is clamped to the core's own
// cap, the upstream call carries a deadline just past it, and only one poll
// per lease (per owner) may be in flight — a second is refused by name
// instead of exhausting backend requests.
func (s *studioApp) serveBrowserSession(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.browserRouteOwnerID(w, r)
	if !ok {
		return
	}
	var req browserSessionForward
	if !decodeBrowserRouteJSON(w, r, browserSessionRequestLimit, &req, "browser_session_invalid") {
		return
	}
	if req.WaitMS > browserPollMaxWaitMS {
		req.WaitMS = browserPollMaxWaitMS
	}
	if req.WaitMS < 0 {
		req.WaitMS = 0
	}
	timeout := 15 * time.Second
	if req.Action == "poll" {
		timeout = time.Duration(req.WaitMS)*time.Millisecond + 10*time.Second
	}
	body, err := json.Marshal(req)
	if err != nil {
		writeBrowserRouteError(w, http.StatusBadRequest, "browser_session_invalid", "encode session request: "+err.Error())
		return
	}

	releasePoll := func() {}
	if req.Action == "poll" && req.Lease != "" {
		key := owner + "\x00" + req.Lease
		s.browserPollMu.Lock()
		if s.browserPolls == nil {
			s.browserPolls = map[string]struct{}{}
		}
		if _, taken := s.browserPolls[key]; taken {
			s.browserPollMu.Unlock()
			writeBrowserRouteError(w, http.StatusConflict, "browser_poll_in_flight",
				"another poll for this browser lease is already in flight; wait for it to return")
			return
		}
		s.browserPolls[key] = struct{}{}
		s.browserPollMu.Unlock()
		releasePoll = func() {
			s.browserPollMu.Lock()
			delete(s.browserPolls, key)
			s.browserPollMu.Unlock()
		}
	}
	defer releasePoll()

	s.forwardBrowserRoute(w, r, http.MethodPost, "/api/browser/v1/session", body, timeout, browserSessionResponseLimit)
}

// serveBrowserPreview forwards one library preview request (browser CIC1
// image, native preview, or stop) under the field allowlist and a bounded
// client timeout.
func (s *studioApp) serveBrowserPreview(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.browserRouteOwnerID(w, r); !ok {
		return
	}
	var req browserPreviewForward
	if !decodeBrowserRouteJSON(w, r, browserPreviewRequestLimit, &req, "browser_preview_invalid") {
		return
	}
	body, err := json.Marshal(req)
	if err != nil {
		writeBrowserRouteError(w, http.StatusBadRequest, "browser_preview_invalid", "encode preview request: "+err.Error())
		return
	}
	s.forwardBrowserRoute(w, r, http.MethodPost, "/api/library/preview", body, browserPreviewTimeout, browserStreamResponseLimit)
}
