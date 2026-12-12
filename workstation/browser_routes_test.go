package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// browserRouteFake is the private core stand-in for the browser route tests.
// It records what the workstation actually forwarded (including the child
// bearer, which must reach the core but never the browser) and can bend a
// route into the refusal shapes the real core produces.
type browserRouteFake struct {
	mu            sync.Mutex
	planHits      int
	sessionHits   int
	previewHits   int
	evilHits      int
	lastAuth      string
	lastSession   []byte
	lastPreview   []byte
	pollEntered   chan struct{}
	pollRelease   chan struct{}
	pollReleaseOn sync.Once
	redirectTo    string
	bigImage      bool
	previewDelay  time.Duration
}

func newBrowserRouteFake() *browserRouteFake {
	return &browserRouteFake{
		pollEntered: make(chan struct{}, 1),
		pollRelease: make(chan struct{}),
	}
}

func (f *browserRouteFake) counts() (plan, session, preview int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.planHits, f.sessionHits, f.previewHits
}

func (f *browserRouteFake) handler(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/workspace":
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"revision":"rev-1","source_revision":"src-1","filename":"main.cicada","source":"title \"Demo\"\n","valid":true}`)
	case "/api/browser/v1/plan":
		f.mu.Lock()
		f.planHits++
		f.mu.Unlock()
		id := r.URL.Query().Get("id")
		switch {
		case id == "redirect":
			w.Header().Set("Location", f.redirectTo)
			w.WriteHeader(http.StatusFound)
		case id == "big":
			// Chunked oversized body: no Content-Length to refuse on.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)
			chunk := bytes.Repeat([]byte("x"), 1<<20)
			for i := 0; i < 17; i++ {
				_, _ = w.Write(chunk)
				if flusher != nil {
					flusher.Flush()
				}
			}
		case r.URL.Query().Get("revision") == "stale":
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"error":"browser plan is stale","code":"browser_plan_stale"}`)
		default:
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("ETag", `"plan-etag"`)
			w.Header().Set("X-Cicada-Image-ID", "img-1")
			w.Header().Set("X-Cicada-Revision", "rev-1")
			w.Header().Set("X-Cicada-Source-Revision", "src-1")
			w.Header().Set("X-Cicada-Kernel-Flavor", "cicada-kernel.wasm")
			_, _ = io.WriteString(w, `{"schema":"cicada.browser-plan.v1","imageId":"img-1","revision":"rev-1"}`)
		}
	case "/api/browser/v1/session":
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.sessionHits++
		f.lastAuth = r.Header.Get("Authorization")
		f.lastSession = body
		f.mu.Unlock()
		var req struct {
			Action string `json:"action"`
			Lease  string `json:"lease"`
		}
		_ = json.Unmarshal(body, &req)
		if req.Action == "poll" && req.Lease == "lease-1" {
			select {
			case f.pollEntered <- struct{}{}:
			default:
			}
			<-f.pollRelease
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"lease":"lease-1","attached":true,"consent":false,"pending":0}`)
	case "/api/library/preview":
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.previewHits++
		f.lastPreview = body
		f.mu.Unlock()
		var req struct {
			Revision string `json:"revision"`
			Item     string `json:"item"`
		}
		_ = json.Unmarshal(body, &req)
		switch {
		case req.Revision == "stale-rev":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"error":"score changed; reload before previewing"}`)
		case req.Item == "slow":
			time.Sleep(f.previewDelay)
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(append([]byte("CIC1"), make([]byte, 44)...))
		case req.Item == "bad-item":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = io.WriteString(w, `{"error":"preview item does not compile"}`)
		default:
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Cicada-Image-ID", "preview-img-1")
			w.Header().Set("X-Cicada-Kernel-Flavor", "cicada-kernel.wasm")
			_, _ = w.Write(append([]byte("CIC1"), make([]byte, 44)...))
		}
	case "/api/audio/image":
		if f.bigImage {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)
			chunk := bytes.Repeat([]byte("y"), 1<<20)
			for i := 0; i < 17; i++ {
				_, _ = w.Write(chunk)
				if flusher != nil {
					flusher.Flush()
				}
			}
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Cicada-Image-ID", "img-1")
		w.Header().Set("X-Cicada-Source-Revision", "src-1")
		_, _ = w.Write(append([]byte("CIC1"), make([]byte, 44)...))
	default:
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{}`)
	}
}

// browserRoutesApp builds the real workstation (session+CSRF middleware and
// all) in front of the fake core, with a private state directory so the
// one-use local-owner bootstrap exists. It returns the app base URL, the
// bootstrap startup path and the backend (for its private token).
func browserRoutesApp(t *testing.T, fake *browserRouteFake) (string, string, *backend) {
	t.Helper()
	audio := httptest.NewServer(http.HandlerFunc(fake.handler))
	t.Cleanup(audio.Close)
	b, err := newBackend(audio.URL)
	if err != nil {
		t.Fatal(err)
	}
	b.token = "child-bearer-secret"
	handler, err := newConfiguredApp(b, workspaceOptions{StateDir: t.TempDir(), LocalBootstrap: true})
	if err != nil {
		t.Fatal(err)
	}
	startup := ""
	if h, ok := handler.(interface{ StartupPath() string }); ok {
		startup = h.StartupPath()
	}
	app := httptest.NewServer(handler)
	t.Cleanup(app.Close)
	return app.URL, startup, b
}

func browserRoutePost(t *testing.T, client *http.Client, base, path, csrf string, payload any) (int, http.Header, []byte) {
	t.Helper()
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequest(http.MethodPost, base+path, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", base)
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, data
}

func browserRouteGet(t *testing.T, client *http.Client, base, path string) (int, http.Header, []byte) {
	t.Helper()
	resp, err := client.Get(base + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, data
}

func TestBrowserRoutesPlanForwardsHeadersAndPreservesConflict(t *testing.T) {
	fake := newBrowserRouteFake()
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		fake.evilHits++
		fake.mu.Unlock()
		_, _ = w.Write([]byte("evil"))
	}))
	defer evil.Close()
	fake.redirectTo = evil.URL + "/stolen"
	base, _, _ := browserRoutesApp(t, fake)
	client := browserSpoolClient(t)

	status, header, body := browserRouteGet(t, client, base, "/__browser/plan?id=img-1&revision=rev-1&sourceRevision=src-1&rate=48000")
	if status != http.StatusOK {
		t.Fatalf("plan status = %d, want 200: %s", status, body)
	}
	if got := header.Get("X-Cicada-Image-ID"); got != "img-1" {
		t.Fatalf("plan X-Cicada-Image-ID = %q, want img-1", got)
	}
	if got := header.Get("X-Cicada-Source-Revision"); got != "src-1" {
		t.Fatalf("plan X-Cicada-Source-Revision = %q, want src-1", got)
	}
	if got := header.Get("X-Cicada-Kernel-Flavor"); got != "cicada-kernel.wasm" {
		t.Fatalf("plan flavor = %q, want cicada-kernel.wasm", got)
	}
	if got := header.Get("Cache-Control"); !strings.Contains(got, "no-store") {
		t.Fatalf("plan Cache-Control = %q, want no-store", got)
	}
	if !strings.Contains(string(body), `"imageId":"img-1"`) {
		t.Fatalf("plan body not forwarded: %s", body)
	}
	if strings.Contains(string(body), "child-bearer-secret") || header.Get("Authorization") != "" {
		t.Fatalf("plan response leaks backend credentials: headers=%v body=%s", header, body)
	}

	status, header, body = browserRouteGet(t, client, base, "/__browser/plan?id=img-1&revision=stale&rate=48000")
	if status != http.StatusConflict || !strings.Contains(string(body), "browser_plan_stale") {
		t.Fatalf("stale plan = %d %s, want preserved 409 browser_plan_stale", status, body)
	}
	if ct := header.Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("stale plan Content-Type = %q, want JSON preserved", ct)
	}

	// A redirected upstream is refused, never followed, and its Location
	// never reaches the browser.
	status, header, body = browserRouteGet(t, client, base, "/__browser/plan?id=redirect")
	if status != http.StatusBadGateway {
		t.Fatalf("redirected plan status = %d, want 502: %s", status, body)
	}
	if strings.Contains(header.Get("Location"), "evil") || strings.Contains(string(body), "evil") {
		t.Fatalf("redirect leaked to browser: location=%q body=%s", header.Get("Location"), body)
	}
	fake.mu.Lock()
	evilHits := fake.evilHits
	fake.mu.Unlock()
	if evilHits != 0 {
		t.Fatalf("workstation followed the upstream redirect %d times", evilHits)
	}

	// A chunked oversized plan is refused before any of it is forwarded:
	// the browser sees a short named refusal, not a truncated plan.
	status, _, body = browserRouteGet(t, client, base, "/__browser/plan?id=big")
	if status != http.StatusBadGateway || strings.Contains(string(body), "xxxx") {
		t.Fatalf("oversized plan = %d (%d bytes), want short 502 refusal", status, len(body))
	}
	if !strings.Contains(string(body), "too large") && !strings.Contains(string(body), "exceeds") {
		t.Fatalf("oversized plan refusal does not name the limit: %s", body)
	}
}

func TestBrowserRoutesSessionRequiresLocalOwnerAndOnePollPerLease(t *testing.T) {
	fake := newBrowserRouteFake()
	base, startup, _ := browserRoutesApp(t, fake)

	owner := browserSpoolClient(t)
	ownerCSRF := browserSpoolBootstrap(t, owner, base, startup)
	stranger := browserSpoolClient(t)
	strangerCSRF := browserSpoolPageVisit(t, stranger, base)

	claim := map[string]any{"action": "claim", "consent": true}

	// A page-visited stranger is not the local owner: refused before the
	// core session is touched.
	status, _, body := browserRoutePost(t, stranger, base, "/__browser/session", strangerCSRF, claim)
	if status != http.StatusForbidden {
		t.Fatalf("stranger session status = %d, want 403: %s", status, body)
	}
	if _, sessionHits, _ := fake.counts(); sessionHits != 0 {
		t.Fatalf("stranger session reached the core %d times, want 0", sessionHits)
	}

	// The owner without a CSRF token is refused by the session middleware.
	status, _, body = browserRoutePost(t, owner, base, "/__browser/session", "", claim)
	if status != http.StatusForbidden {
		t.Fatalf("owner session without CSRF status = %d, want 403: %s", status, body)
	}
	if _, sessionHits, _ := fake.counts(); sessionHits != 0 {
		t.Fatalf("CSRF-less session reached the core %d times, want 0", sessionHits)
	}

	// Unknown session fields are refused at the workstation allowlist.
	status, _, body = browserRoutePost(t, owner, base, "/__browser/session", ownerCSRF,
		map[string]any{"action": "claim", "bearer": "forged", "path": "/api/state"})
	if status != http.StatusBadRequest {
		t.Fatalf("session with unknown fields status = %d, want 400: %s", status, body)
	}
	if _, sessionHits, _ := fake.counts(); sessionHits != 0 {
		t.Fatalf("unknown-field session reached the core %d times, want 0", sessionHits)
	}

	// The owner's claim is forwarded with the child bearer; the bearer
	// itself never comes back.
	status, header, body := browserRoutePost(t, owner, base, "/__browser/session", ownerCSRF, claim)
	if status != http.StatusOK || !strings.Contains(string(body), `"lease":"lease-1"`) {
		t.Fatalf("owner session claim = %d %s, want 200 with lease", status, body)
	}
	if strings.Contains(string(body), "child-bearer-secret") || header.Get("Authorization") != "" {
		t.Fatalf("session response leaks the child bearer: %s", body)
	}
	fake.mu.Lock()
	auth, forwarded := fake.lastAuth, fake.lastSession
	fake.mu.Unlock()
	if auth != "Bearer child-bearer-secret" {
		t.Fatalf("core saw Authorization %q, want the child bearer", auth)
	}
	var wire struct {
		Action  string `json:"action"`
		Consent *bool  `json:"consent"`
	}
	if err := json.Unmarshal(forwarded, &wire); err != nil || wire.Action != "claim" || wire.Consent == nil || !*wire.Consent {
		t.Fatalf("forwarded session body = %s (err=%v), want claim+consent", forwarded, err)
	}

	// One poll per lease: a second concurrent poll for the same lease is
	// refused at the workstation instead of exhausting backend requests.
	type pollResult struct {
		status int
		body   []byte
	}
	first := make(chan pollResult, 1)
	go func() {
		status, _, body := browserRoutePost(t, owner, base, "/__browser/session", ownerCSRF,
			map[string]any{"action": "poll", "lease": "lease-1", "waitMs": 25000})
		first <- pollResult{status, body}
	}()
	select {
	case <-fake.pollEntered:
	case <-time.After(10 * time.Second):
		t.Fatal("first poll never reached the core")
	}
	status, _, body = browserRoutePost(t, owner, base, "/__browser/session", ownerCSRF,
		map[string]any{"action": "poll", "lease": "lease-1", "waitMs": 25000})
	if status != http.StatusConflict {
		t.Fatalf("concurrent second poll status = %d, want 409: %s", status, body)
	}
	fake.pollReleaseOn.Do(func() { close(fake.pollRelease) })
	select {
	case res := <-first:
		if res.status != http.StatusOK {
			t.Fatalf("first poll status = %d, want 200: %s", res.status, res.body)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("first poll never returned")
	}
	_, sessionHits, _ := fake.counts()
	if sessionHits != 2 { // the claim and the single admitted poll
		t.Fatalf("core session hits = %d, want 2 (claim + one poll)", sessionHits)
	}
}

func TestBrowserRoutesPreviewAllowlistPreservesBinaryAndErrors(t *testing.T) {
	fake := newBrowserRouteFake()
	base, startup, _ := browserRoutesApp(t, fake)
	owner := browserSpoolClient(t)
	ownerCSRF := browserSpoolBootstrap(t, owner, base, startup)

	valid := map[string]any{"revision": "rev-1", "path": "lib/piano", "item": "grand", "mode": "browser", "rate": 48000}

	// Fields outside the preview allowlist never reach the core.
	withExtra := map[string]any{}
	for k, v := range valid {
		withExtra[k] = v
	}
	withExtra["source"] = "cicada 2\nsong { main }\n"
	status, _, body := browserRoutePost(t, owner, base, "/__browser/preview", ownerCSRF, withExtra)
	if status != http.StatusBadRequest {
		t.Fatalf("preview with extra field status = %d, want 400: %s", status, body)
	}
	if _, _, previewHits := fake.counts(); previewHits != 0 {
		t.Fatalf("extra-field preview reached the core %d times, want 0", previewHits)
	}

	// A stranger cannot preview either.
	stranger := browserSpoolClient(t)
	strangerCSRF := browserSpoolPageVisit(t, stranger, base)
	status, _, body = browserRoutePost(t, stranger, base, "/__browser/preview", strangerCSRF, valid)
	if status != http.StatusForbidden {
		t.Fatalf("stranger preview status = %d, want 403: %s", status, body)
	}
	if _, _, previewHits := fake.counts(); previewHits != 0 {
		t.Fatalf("stranger preview reached the core %d times, want 0", previewHits)
	}

	// The valid preview forwards exactly the allowlisted fields and the
	// binary image (with image ID and flavor) comes back byte for byte.
	status, header, body := browserRoutePost(t, owner, base, "/__browser/preview", ownerCSRF, valid)
	if status != http.StatusOK {
		t.Fatalf("preview status = %d, want 200: %s", status, body)
	}
	want := append([]byte("CIC1"), make([]byte, 44)...)
	if !bytes.Equal(body, want) {
		t.Fatalf("preview bytes = %x, want the CIC1 image unchanged", body)
	}
	if got := header.Get("X-Cicada-Image-ID"); got != "preview-img-1" {
		t.Fatalf("preview X-Cicada-Image-ID = %q, want preview-img-1", got)
	}
	if got := header.Get("X-Cicada-Kernel-Flavor"); got != "cicada-kernel.wasm" {
		t.Fatalf("preview flavor = %q, want cicada-kernel.wasm", got)
	}
	if ct := header.Get("Content-Type"); ct != "application/octet-stream" {
		t.Fatalf("preview Content-Type = %q, want application/octet-stream", ct)
	}
	if cc := header.Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("preview Cache-Control = %q, want no-store", cc)
	}
	fake.mu.Lock()
	forwarded := fake.lastPreview
	fake.mu.Unlock()
	var fields map[string]any
	if err := json.Unmarshal(forwarded, &fields); err != nil {
		t.Fatalf("forwarded preview is not one JSON object: %v", err)
	}
	for _, key := range []string{"revision", "path", "item", "mode", "rate"} {
		if _, ok := fields[key]; !ok {
			t.Fatalf("forwarded preview missing %q: %s", key, forwarded)
		}
	}
	if len(fields) != 5 {
		t.Fatalf("forwarded preview fields = %s, want exactly the allowlist", forwarded)
	}

	// Core refusals keep their status: 409 stale revision, 422 bad item.
	stale := map[string]any{}
	for k, v := range valid {
		stale[k] = v
	}
	stale["revision"] = "stale-rev"
	status, _, body = browserRoutePost(t, owner, base, "/__browser/preview", ownerCSRF, stale)
	if status != http.StatusConflict {
		t.Fatalf("stale preview status = %d, want preserved 409: %s", status, body)
	}
	bad := map[string]any{}
	for k, v := range valid {
		bad[k] = v
	}
	bad["item"] = "bad-item"
	status, _, body = browserRoutePost(t, owner, base, "/__browser/preview", ownerCSRF, bad)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("bad-item preview status = %d, want preserved 422: %s", status, body)
	}
}

func TestBrowserRoutesImageRefusesOversizedChunkedResponse(t *testing.T) {
	fake := newBrowserRouteFake()
	fake.bigImage = true
	base, _, _ := browserRoutesApp(t, fake)
	client := browserSpoolClient(t)
	status, _, body := browserRouteGet(t, client, base, "/api/audio/image?rate=48000")
	if status != http.StatusBadGateway || strings.Contains(string(body), "yyyy") {
		t.Fatalf("oversized image = %d (%d bytes), want short 502 refusal, not a truncated copy", status, len(body))
	}
	if !strings.Contains(string(body), fmt.Sprintf("%d", 16<<20)) && !strings.Contains(string(body), "exceeds") && !strings.Contains(string(body), "too large") {
		t.Fatalf("oversized image refusal does not name the limit: %s", body)
	}
}

func TestBrowserRoutesPreviewClientTimeout(t *testing.T) {
	fake := newBrowserRouteFake()
	fake.previewDelay = 600 * time.Millisecond
	base, startup, _ := browserRoutesApp(t, fake)
	owner := browserSpoolClient(t)
	ownerCSRF := browserSpoolBootstrap(t, owner, base, startup)

	old := browserPreviewTimeout
	browserPreviewTimeout = 80 * time.Millisecond
	defer func() { browserPreviewTimeout = old }()

	start := time.Now()
	status, _, body := browserRoutePost(t, owner, base, "/__browser/preview", ownerCSRF,
		map[string]any{"revision": "rev-1", "path": "lib/piano", "item": "slow", "mode": "browser", "rate": 48000})
	if status != http.StatusGatewayTimeout {
		t.Fatalf("slow preview status = %d, want 504: %s", status, body)
	}
	if !strings.Contains(string(body), "timed out") {
		t.Fatalf("slow preview refusal does not name the timeout: %s", body)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("slow preview took %v; the client timeout did not bound it", elapsed)
	}
}
