package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/workstation/internal/takespool"
)

const browserSpoolProject = "demo-song"
const browserSpoolUnknownOrigin = "http://evil.example"

// browserSpoolApp serves a workspace whose revision pair is rev-1/src-1.
// With dir set it mirrors the desktop launch: a private state directory and
// the one-use local bootstrap path. It returns that startup path.
func browserSpoolApp(t *testing.T, dir string) (*httptest.Server, string) {
	t.Helper()
	audio := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/workspace":
			_ = json.NewEncoder(w).Encode(workspace{Revision: "rev-1", SourceRevision: "src-1", Filename: "main.cicada", Source: "title \"Demo\"\n", Valid: true, Project: &project.Project{Title: "Demo", TempoMilli: 120000, Key: project.Key{Scale: "minor"}, Tracks: []project.Track{{ID: "vocal", Kind: "audio"}}, Patterns: []project.Pattern{{ID: "verse", Kind: "acid", Steps: 16}}}})
		case "/api/params":
			_, _ = io.WriteString(w, `{"registry":[],"addresses":[]}`)
		case "/api/transport":
			_, _ = io.WriteString(w, `{"playing":false,"bar":1,"step":1}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(audio.Close)
	b, err := newBackend(audio.URL)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := newConfiguredApp(b, workspaceOptions{StateDir: dir, LocalBootstrap: dir != ""})
	if err != nil {
		t.Fatal(err)
	}
	startup := ""
	if h, ok := handler.(interface{ StartupPath() string }); ok {
		startup = h.StartupPath()
	}
	app := httptest.NewServer(handler)
	t.Cleanup(app.Close)
	return app, startup
}

func browserSpoolClient(t *testing.T) *http.Client {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// browserSpoolPageVisit establishes the real cookie session and returns a CSRF token.
func browserSpoolPageVisit(t *testing.T, client *http.Client, base string) string {
	t.Helper()
	return tokenFromPage(t, getPage(t, client, base+"/"))
}

// browserSpoolBootstrap performs the one-use local-owner bootstrap for a fresh
// browser session, then returns a CSRF token from a real page visit.
func browserSpoolBootstrap(t *testing.T, client *http.Client, base, startup string) string {
	t.Helper()
	if startup == "" {
		t.Fatal("app has no local bootstrap path")
	}
	resp, err := client.Get(base + startup)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("local bootstrap: status %d", resp.StatusCode)
	}
	return browserSpoolPageVisit(t, client, base)
}

func browserSpoolPost(t *testing.T, client *http.Client, base, op, csrf, origin string, payload map[string]any) (int, map[string]any, string) {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, base+"/__capture/"+op, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(data, &out)
	return resp.StatusCode, out, string(data)
}

func browserSpoolPCM(frames int, fill float32) string {
	b := make([]byte, frames*4)
	for i := 0; i < frames; i++ {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(fill))
	}
	return base64.StdEncoding.EncodeToString(b)
}

func browserSpoolChunkForTest(frames int, gap uint64, engine int64, fill float32) map[string]any {
	return map[string]any{
		"timing": capture.Block{
			EngineEpoch: 3, DeviceEpoch: 2, EngineFrame: engine,
			DeviceFrame: uint64(engine), SampleRate: 48000,
			Period: frames, Frames: frames, Layout: capture.LayoutMono,
			GapFrames: gap,
		},
		"pcm": browserSpoolPCM(frames, fill),
	}
}

func browserSpoolWantStatus(t *testing.T, op string, got, want int, body string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: status %d, want %d: %s", op, got, want, body)
	}
}

func TestBrowserSpoolRoutes(t *testing.T) {
	dir := t.TempDir()
	app, startup := browserSpoolApp(t, dir)
	owner := browserSpoolClient(t)
	csrf := browserSpoolBootstrap(t, owner, app.URL, startup)

	openPayload := map[string]any{
		"schema": "cicada.capture-spool.v1", "project": browserSpoolProject,
		"purpose": "voice-take", "revision": "rev-1", "sourceRevision": "src-1",
		"track": "vocal", "scene": "verse", "rate": 48000, "channels": 1,
	}

	// Missing CSRF and a foreign origin are denied before the spool is touched:
	// the first legitimate open below must still succeed (no leaked writer).
	status, _, body := browserSpoolPost(t, owner, app.URL, "open", "", app.URL, openPayload)
	browserSpoolWantStatus(t, "open without CSRF", status, http.StatusForbidden, body)
	status, _, body = browserSpoolPost(t, owner, app.URL, "open", csrf, browserSpoolUnknownOrigin, openPayload)
	browserSpoolWantStatus(t, "open from foreign origin", status, http.StatusForbidden, body)

	// A stale tab pinning an old revision cannot open a recording.
	stale := map[string]any{}
	for k, v := range openPayload {
		stale[k] = v
	}
	stale["revision"] = "rev-old"
	status, out, body := browserSpoolPost(t, owner, app.URL, "open", csrf, app.URL, stale)
	browserSpoolWantStatus(t, "open with stale revision", status, http.StatusConflict, body)
	if out["stopReason"] != "stale-revision" {
		t.Fatalf("stale open stopReason = %v, want stale-revision: %s", out["stopReason"], body)
	}

	status, out, body = browserSpoolPost(t, owner, app.URL, "open", csrf, app.URL, openPayload)
	browserSpoolWantStatus(t, "open", status, http.StatusOK, body)
	id, _ := out["id"].(string)
	writer1, _ := out["writer"].(string)
	if id == "" || writer1 == "" || out["nextSequence"] != float64(0) {
		t.Fatalf("open ack incomplete: %s", body)
	}
	if secs, _ := out["remainingSeconds"].(float64); secs <= 0 {
		t.Fatalf("open remainingSeconds = %v, want > 0: %s", out["remainingSeconds"], body)
	}

	// One writer per owner+project: a second open is refused by name.
	status, out, body = browserSpoolPost(t, owner, app.URL, "open", csrf, app.URL, openPayload)
	browserSpoolWantStatus(t, "second open while recording", status, http.StatusConflict, body)
	if out["stopReason"] != "writer-active" {
		t.Fatalf("second open stopReason = %v, want writer-active: %s", out["stopReason"], body)
	}

	common := func() map[string]any {
		return map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id, "writer": writer1}
	}

	// A wrong project is denied before spool access.
	wrong := common()
	wrong["project"] = "other-song"
	wrong["sequence"] = float64(0)
	wrong["chunks"] = []any{browserSpoolChunkForTest(4, 0, 100, 0.25)}
	status, out, body = browserSpoolPost(t, owner, app.URL, "append", csrf, app.URL, wrong)
	browserSpoolWantStatus(t, "append wrong project", status, http.StatusForbidden, body)
	if out["stopReason"] != "forbidden" {
		t.Fatalf("wrong-project stopReason = %v, want forbidden: %s", out["stopReason"], body)
	}

	// Batched append: two chunks, the second after a 10-frame silent gap.
	payload := common()
	payload["sequence"] = float64(0)
	payload["chunks"] = []any{browserSpoolChunkForTest(4, 0, 100, 0.25), browserSpoolChunkForTest(2, 10, 200, -0.5)}
	status, out, body = browserSpoolPost(t, owner, app.URL, "append", csrf, app.URL, payload)
	browserSpoolWantStatus(t, "append batch", status, http.StatusOK, body)
	if out["nextSequence"] != float64(2) || out["rawCursor"] != float64(16) || out["blocks"] != float64(2) {
		t.Fatalf("append ack = %s, want nextSequence 2 rawCursor 16 blocks 2", body)
	}

	// A skipped sequence is refused and the durable prefix is acked unchanged.
	payload = common()
	payload["sequence"] = float64(5)
	payload["chunks"] = []any{browserSpoolChunkForTest(2, 0, 300, 0.5)}
	status, out, body = browserSpoolPost(t, owner, app.URL, "append", csrf, app.URL, payload)
	browserSpoolWantStatus(t, "append sequence gap", status, http.StatusConflict, body)
	if out["stopReason"] != "sequence-gap" || out["nextSequence"] != float64(2) || out["rawCursor"] != float64(16) {
		t.Fatalf("gap ack = %s, want sequence-gap with prefix seq 2 cursor 16", body)
	}

	// Over-limit: a gap that alone crosses the raw-frame limit is refused by
	// name, writes nothing, and a legal retry at the same sequence succeeds.
	payload = common()
	payload["sequence"] = float64(2)
	payload["chunks"] = []any{browserSpoolChunkForTest(4, takespool.MaxRawFrames, 300, 0.5)}
	status, out, body = browserSpoolPost(t, owner, app.URL, "append", csrf, app.URL, payload)
	browserSpoolWantStatus(t, "append over limit", status, http.StatusRequestEntityTooLarge, body)
	if out["stopReason"] != "limit-frames" || out["nextSequence"] != float64(2) || out["rawCursor"] != float64(16) {
		t.Fatalf("over-limit ack = %s, want limit-frames with prefix seq 2 cursor 16", body)
	}
	if secs, _ := out["remainingSeconds"].(float64); secs <= 0 {
		t.Fatalf("over-limit remainingSeconds = %v, want > 0 (prefix retained): %s", out["remainingSeconds"], body)
	}
	payload = common()
	payload["sequence"] = float64(2)
	payload["chunks"] = []any{browserSpoolChunkForTest(4, 0, 300, 0.5)}
	status, out, body = browserSpoolPost(t, owner, app.URL, "append", csrf, app.URL, payload)
	browserSpoolWantStatus(t, "append after over-limit refusal", status, http.StatusOK, body)
	if out["nextSequence"] != float64(3) || out["rawCursor"] != float64(20) {
		t.Fatalf("append after refusal ack = %s, want seq 3 cursor 20", body)
	}

	// An oversized base64 batch is refused by name before spool access.
	big := common()
	big["sequence"] = float64(3)
	big["chunks"] = []any{map[string]any{"timing": browserSpoolChunkForTest(4, 0, 400, 0.5)["timing"], "pcm": strings.Repeat("A", 600<<10)}}
	status, out, body = browserSpoolPost(t, owner, app.URL, "append", csrf, app.URL, big)
	browserSpoolWantStatus(t, "append oversized batch", status, http.StatusRequestEntityTooLarge, body)
	if out["stopReason"] != "batch-too-large" {
		t.Fatalf("oversized stopReason = %v, want batch-too-large: %s", out["stopReason"], body)
	}

	// A different session is not the owner: it cannot recover the prefix.
	stranger := browserSpoolClient(t)
	strangerCSRF := browserSpoolPageVisit(t, stranger, app.URL)
	recoverPayload := map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id}
	status, out, body = browserSpoolPost(t, stranger, app.URL, "recover", strangerCSRF, app.URL, recoverPayload)
	browserSpoolWantStatus(t, "recover by non-owner", status, http.StatusForbidden, body)
	if out["stopReason"] != "forbidden" {
		t.Fatalf("non-owner recover stopReason = %v, want forbidden: %s", out["stopReason"], body)
	}

	// Restart: a fresh browser session that is not the authenticated local
	// owner still cannot recover; after the local bootstrap it can, and the
	// superseded writer token is stale.
	app.Close()
	app2, startup2 := browserSpoolApp(t, dir)
	owner2 := browserSpoolClient(t)
	csrf2 := browserSpoolPageVisit(t, owner2, app2.URL)
	status, out, body = browserSpoolPost(t, owner2, app2.URL, "recover", csrf2, app2.URL, recoverPayload)
	browserSpoolWantStatus(t, "recover after restart before bootstrap", status, http.StatusForbidden, body)
	if out["stopReason"] != "forbidden" {
		t.Fatalf("pre-bootstrap recover stopReason = %v, want forbidden: %s", out["stopReason"], body)
	}
	csrf2 = browserSpoolBootstrap(t, owner2, app2.URL, startup2)
	status, out, body = browserSpoolPost(t, owner2, app2.URL, "recover", csrf2, app2.URL, recoverPayload)
	browserSpoolWantStatus(t, "recover after restart by local owner", status, http.StatusOK, body)
	writer2, _ := out["writer"].(string)
	if writer2 == "" || writer2 == writer1 {
		t.Fatalf("recover writer = %q, want a fresh token distinct from the stale one: %s", writer2, body)
	}
	if out["nextSequence"] != float64(3) || out["rawCursor"] != float64(20) {
		t.Fatalf("recover ack = %s, want seq 3 cursor 20 (committed prefix retained)", body)
	}

	// The stale pre-restart writer token no longer appends.
	stalePayload := map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id, "writer": writer1}
	stalePayload["sequence"] = float64(3)
	stalePayload["chunks"] = []any{browserSpoolChunkForTest(2, 0, 500, 0.5)}
	status, out, body = browserSpoolPost(t, owner2, app2.URL, "append", csrf2, app2.URL, stalePayload)
	browserSpoolWantStatus(t, "append with stale writer", status, http.StatusForbidden, body)
	if out["stopReason"] != "not-writer" {
		t.Fatalf("stale writer stopReason = %v, want not-writer: %s", out["stopReason"], body)
	}

	// Recording resumes under the recovered writer.
	resume := map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id, "writer": writer2}
	resume["sequence"] = float64(3)
	resume["chunks"] = []any{browserSpoolChunkForTest(2, 0, 500, 0.5)}
	status, out, body = browserSpoolPost(t, owner2, app2.URL, "append", csrf2, app2.URL, resume)
	browserSpoolWantStatus(t, "append after recover", status, http.StatusOK, body)
	if out["nextSequence"] != float64(4) || out["rawCursor"] != float64(22) {
		t.Fatalf("resume ack = %s, want seq 4 cursor 22", body)
	}

	// Seal rechecks the frame limit server-side: an over-limit final gap is
	// refused and the entry stays open; a legal seal ends the writer.
	sealPayload := func(gap uint64) map[string]any {
		return map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id, "writer": writer2, "finalGapFrames": gap, "incomplete": false}
	}
	status, out, body = browserSpoolPost(t, owner2, app2.URL, "seal", csrf2, app2.URL, sealPayload(takespool.MaxRawFrames))
	browserSpoolWantStatus(t, "seal over limit", status, http.StatusRequestEntityTooLarge, body)
	if out["stopReason"] != "limit-frames" || out["sealed"] == true {
		t.Fatalf("seal over-limit ack = %s, want limit-frames and still open", body)
	}
	status, out, body = browserSpoolPost(t, owner2, app2.URL, "seal", csrf2, app2.URL, sealPayload(2))
	browserSpoolWantStatus(t, "seal", status, http.StatusOK, body)
	if out["sealed"] != true || out["rawCursor"] != float64(24) || out["stopReason"] != "sealed" {
		t.Fatalf("seal ack = %s, want sealed cursor 24 stopReason sealed", body)
	}
	if secs, _ := out["remainingSeconds"].(float64); secs != 0 {
		t.Fatalf("sealed remainingSeconds = %v, want 0: %s", out["remainingSeconds"], body)
	}

	// A sealed prefix reassociates to the local owner after recovery, then an
	// explicit discard is the only removal path.
	status, out, body = browserSpoolPost(t, owner2, app2.URL, "recover", csrf2, app2.URL, recoverPayload)
	browserSpoolWantStatus(t, "recover sealed", status, http.StatusOK, body)
	writer3, _ := out["writer"].(string)
	if out["sealed"] != true || writer3 == "" {
		t.Fatalf("recover sealed ack = %s, want sealed with a writer", body)
	}
	discardPayload := map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id, "writer": writer3}
	status, out, body = browserSpoolPost(t, owner2, app2.URL, "discard", csrf2, app2.URL, discardPayload)
	browserSpoolWantStatus(t, "discard", status, http.StatusOK, body)
	if out["discarded"] != true {
		t.Fatalf("discard ack = %s, want discarded true", body)
	}
	status, _, body = browserSpoolPost(t, owner2, app2.URL, "recover", csrf2, app2.URL, recoverPayload)
	browserSpoolWantStatus(t, "recover after discard", status, http.StatusNotFound, body)
}

func TestBrowserSpoolRefusesWithoutStateDir(t *testing.T) {
	address, client, _ := testApp(t)
	csrf := tokenFromPage(t, getPage(t, client, address+"/"))
	payload := map[string]any{
		"schema": "cicada.capture-spool.v1", "project": browserSpoolProject,
		"purpose": "voice-take", "revision": "current", "sourceRevision": "current-sources",
		"track": "vocal", "rate": 48000, "channels": 1,
	}
	status, out, body := browserSpoolPost(t, client, address, "open", csrf, address, payload)
	browserSpoolWantStatus(t, "open without state dir", status, http.StatusServiceUnavailable, body)
	if out["stopReason"] != "spool-unavailable" {
		t.Fatalf("no-state-dir stopReason = %v, want spool-unavailable: %s", out["stopReason"], body)
	}
}
