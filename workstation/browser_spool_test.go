package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	closeAfterTest(t, handler)
	startup := handler.StartupPath()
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
	wrong["chunks"] = []any{browserSpoolChunkForTest(128, 0, 100, 0.25)}
	status, out, body = browserSpoolPost(t, owner, app.URL, "append", csrf, app.URL, wrong)
	browserSpoolWantStatus(t, "append wrong project", status, http.StatusForbidden, body)
	if out["stopReason"] != "forbidden" {
		t.Fatalf("wrong-project stopReason = %v, want forbidden: %s", out["stopReason"], body)
	}

	// Batched append: two chunks, the second after a 10-frame silent gap.
	payload := common()
	payload["sequence"] = float64(0)
	payload["chunks"] = []any{browserSpoolChunkForTest(128, 0, 100, 0.25), browserSpoolChunkForTest(128, 10, 200, -0.5)}
	status, out, body = browserSpoolPost(t, owner, app.URL, "append", csrf, app.URL, payload)
	browserSpoolWantStatus(t, "append batch", status, http.StatusOK, body)
	if out["nextSequence"] != float64(2) || out["rawCursor"] != float64(266) || out["blocks"] != float64(2) {
		t.Fatalf("append ack = %s, want nextSequence 2 rawCursor 266 blocks 2", body)
	}

	// A skipped sequence is refused and the durable prefix is acked unchanged.
	payload = common()
	payload["sequence"] = float64(5)
	payload["chunks"] = []any{browserSpoolChunkForTest(128, 0, 300, 0.5)}
	status, out, body = browserSpoolPost(t, owner, app.URL, "append", csrf, app.URL, payload)
	browserSpoolWantStatus(t, "append sequence gap", status, http.StatusConflict, body)
	if out["stopReason"] != "sequence-gap" || out["nextSequence"] != float64(2) || out["rawCursor"] != float64(266) {
		t.Fatalf("gap ack = %s, want sequence-gap with prefix seq 2 cursor 266", body)
	}

	// Over-limit: a gap that alone crosses the raw-frame limit is refused by
	// name, writes nothing, and a legal retry at the same sequence succeeds.
	payload = common()
	payload["sequence"] = float64(2)
	payload["chunks"] = []any{browserSpoolChunkForTest(128, takespool.MaxRawFrames, 300, 0.5)}
	status, out, body = browserSpoolPost(t, owner, app.URL, "append", csrf, app.URL, payload)
	browserSpoolWantStatus(t, "append over limit", status, http.StatusRequestEntityTooLarge, body)
	if out["stopReason"] != "limit-frames" || out["nextSequence"] != float64(2) || out["rawCursor"] != float64(266) {
		t.Fatalf("over-limit ack = %s, want limit-frames with prefix seq 2 cursor 266", body)
	}
	if secs, _ := out["remainingSeconds"].(float64); secs <= 0 {
		t.Fatalf("over-limit remainingSeconds = %v, want > 0 (prefix retained): %s", out["remainingSeconds"], body)
	}
	payload = common()
	payload["sequence"] = float64(2)
	payload["chunks"] = []any{browserSpoolChunkForTest(128, 0, 300, 0.5)}
	status, out, body = browserSpoolPost(t, owner, app.URL, "append", csrf, app.URL, payload)
	browserSpoolWantStatus(t, "append after over-limit refusal", status, http.StatusOK, body)
	if out["nextSequence"] != float64(3) || out["rawCursor"] != float64(394) {
		t.Fatalf("append after refusal ack = %s, want seq 3 cursor 394", body)
	}

	// An oversized base64 batch is refused by name before spool access.
	big := common()
	big["sequence"] = float64(3)
	big["chunks"] = []any{map[string]any{"timing": browserSpoolChunkForTest(128, 0, 400, 0.5)["timing"], "pcm": strings.Repeat("A", 600<<10)}}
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
	if out["stopReason"] != "viewer" {
		t.Fatalf("non-owner recover stopReason = %v, want viewer: %s", out["stopReason"], body)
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
	if out["stopReason"] != "viewer" {
		t.Fatalf("pre-bootstrap recover stopReason = %v, want viewer: %s", out["stopReason"], body)
	}
	csrf2 = browserSpoolBootstrap(t, owner2, app2.URL, startup2)
	status, out, body = browserSpoolPost(t, owner2, app2.URL, "recover", csrf2, app2.URL, recoverPayload)
	browserSpoolWantStatus(t, "recover after restart by local owner", status, http.StatusOK, body)
	writer2, _ := out["writer"].(string)
	if writer2 == "" || writer2 == writer1 {
		t.Fatalf("recover writer = %q, want a fresh token distinct from the stale one: %s", writer2, body)
	}
	if out["nextSequence"] != float64(3) || out["rawCursor"] != float64(394) {
		t.Fatalf("recover ack = %s, want seq 3 cursor 394 (committed prefix retained)", body)
	}

	// The stale pre-restart writer token no longer appends.
	stalePayload := map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id, "writer": writer1}
	stalePayload["sequence"] = float64(3)
	stalePayload["chunks"] = []any{browserSpoolChunkForTest(128, 0, 500, 0.5)}
	status, out, body = browserSpoolPost(t, owner2, app2.URL, "append", csrf2, app2.URL, stalePayload)
	browserSpoolWantStatus(t, "append with stale writer", status, http.StatusForbidden, body)
	if out["stopReason"] != "not-writer" {
		t.Fatalf("stale writer stopReason = %v, want not-writer: %s", out["stopReason"], body)
	}

	// Recording resumes under the recovered writer.
	resume := map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id, "writer": writer2}
	resume["sequence"] = float64(3)
	resume["chunks"] = []any{browserSpoolChunkForTest(128, 0, 500, 0.5)}
	status, out, body = browserSpoolPost(t, owner2, app2.URL, "append", csrf2, app2.URL, resume)
	browserSpoolWantStatus(t, "append after recover", status, http.StatusOK, body)
	if out["nextSequence"] != float64(4) || out["rawCursor"] != float64(522) {
		t.Fatalf("resume ack = %s, want seq 4 cursor 522", body)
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
	if out["sealed"] != true || out["rawCursor"] != float64(524) || out["stopReason"] != "sealed" {
		t.Fatalf("seal ack = %s, want sealed cursor 524 stopReason sealed", body)
	}
	if secs, _ := out["remainingSeconds"].(float64); secs != 0 {
		t.Fatalf("sealed remainingSeconds = %v, want 0: %s", out["remainingSeconds"], body)
	}

	// A sealed prefix reassociates to the local owner after recovery, then an
	// explicit discard is the only removal path.
	status, out, body = browserSpoolPost(t, owner2, app2.URL, "recover", csrf2, app2.URL, recoverPayload)
	browserSpoolWantStatus(t, "recover sealed", status, http.StatusOK, body)
	writer3, _ := out["writer"].(string)
	if out["sealed"] != true || writer3 != "" {
		t.Fatalf("recover sealed ack = %s, want sealed with no writer (a sealed entry never has a writer)", body)
	}
	discardPayload := map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id}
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

func spoolOpenPayload(purpose string) map[string]any {
	return map[string]any{
		"schema": "cicada.capture-spool.v1", "project": browserSpoolProject,
		"purpose": purpose, "revision": "rev-1", "sourceRevision": "src-1",
		"track": "vocal", "scene": "verse", "rate": 48000, "channels": 1,
	}
}

// TestBrowserSpoolViewerAndEditorRoles proves a fresh page-visit (viewer)
// session cannot use any spool route or publish, even for an entry with its
// own ID, while a granted editor is admitted.
func TestBrowserSpoolViewerAndEditorRoles(t *testing.T) {
	dir := t.TempDir()
	app, startup := browserSpoolApp(t, dir)
	owner := browserSpoolClient(t)
	ownerCSRF := browserSpoolBootstrap(t, owner, app.URL, startup)

	status, out, body := browserSpoolPost(t, owner, app.URL, "open", ownerCSRF, app.URL, spoolOpenPayload("voice-take"))
	browserSpoolWantStatus(t, "owner open", status, http.StatusOK, body)
	id, _ := out["id"].(string)
	writer, _ := out["writer"].(string)
	appendPayload := map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id, "writer": writer, "sequence": float64(0), "chunks": []any{browserSpoolChunkForTest(128, 0, 100, 0.25)}}
	status, _, body = browserSpoolPost(t, owner, app.URL, "append", ownerCSRF, app.URL, appendPayload)
	browserSpoolWantStatus(t, "owner append", status, http.StatusOK, body)
	status, _, body = browserSpoolPost(t, owner, app.URL, "seal", ownerCSRF, app.URL, map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id, "writer": writer})
	browserSpoolWantStatus(t, "owner seal", status, http.StatusOK, body)

	viewer := browserSpoolClient(t)
	viewerCSRF := browserSpoolPageVisit(t, viewer, app.URL)
	base := map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id, "writer": writer, "revision": "rev-1", "sourceRevision": "src-1"}
	for _, tc := range []struct {
		op      string
		payload map[string]any
	}{
		{"open", spoolOpenPayload("voice-take")},
		{"append", appendPayload},
		{"seal", base},
		{"recover", base},
		{"discard", base},
		{"list", base},
		{"publish", base},
	} {
		status, out, body = browserSpoolPost(t, viewer, app.URL, tc.op, viewerCSRF, app.URL, tc.payload)
		browserSpoolWantStatus(t, "viewer "+tc.op, status, http.StatusForbidden, body)
		if out["stopReason"] != "viewer" {
			t.Fatalf("viewer %s stopReason = %v, want viewer: %s", tc.op, out["stopReason"], body)
		}
	}
	fake := map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": strings.Repeat("a", 32), "revision": "rev-1", "sourceRevision": "src-1"}
	status, out, body = browserSpoolPost(t, viewer, app.URL, "publish", viewerCSRF, app.URL, fake)
	browserSpoolWantStatus(t, "viewer publish own id", status, http.StatusForbidden, body)
	if out["stopReason"] != "viewer" {
		t.Fatalf("viewer publish stopReason = %v, want viewer: %s", out["stopReason"], body)
	}

	editor := browserSpoolClient(t)
	editorCSRF := tokenFromPage(t, getPage(t, editor, app.URL+"/?panel=collaboration"))
	sharedGrant(t, app.URL, owner, ownerCSRF, editor, editorCSRF, "editor")
	status, out, body = browserSpoolPost(t, editor, app.URL, "open", editorCSRF, app.URL, spoolOpenPayload("voice-take"))
	browserSpoolWantStatus(t, "editor open", status, http.StatusOK, body)
	editorID, _ := out["id"].(string)
	editorWriter, _ := out["writer"].(string)
	if editorID == "" || editorWriter == "" {
		t.Fatalf("editor open ack incomplete: %s", body)
	}
	status, out, body = browserSpoolPost(t, editor, app.URL, "list", editorCSRF, app.URL, map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject})
	browserSpoolWantStatus(t, "editor list", status, http.StatusOK, body)
	if entries, _ := out["entries"].([]any); len(entries) != 1 {
		t.Fatalf("editor list entries = %v, want its one entry: %s", out["entries"], body)
	}
}

// TestBrowserSpoolOpenValidation proves open refuses an unknown purpose and
// a publication open without the revision pair before recording starts.
func TestBrowserSpoolOpenValidation(t *testing.T) {
	dir := t.TempDir()
	app, startup := browserSpoolApp(t, dir)
	owner := browserSpoolClient(t)
	csrf := browserSpoolBootstrap(t, owner, app.URL, startup)

	bad := spoolOpenPayload("voice_take")
	status, out, body := browserSpoolPost(t, owner, app.URL, "open", csrf, app.URL, bad)
	browserSpoolWantStatus(t, "open bad purpose", status, http.StatusBadRequest, body)
	if out["stopReason"] != "purpose" {
		t.Fatalf("bad purpose stopReason = %v, want purpose: %s", out["stopReason"], body)
	}

	noRev := spoolOpenPayload("voice-take")
	delete(noRev, "revision")
	delete(noRev, "sourceRevision")
	status, out, body = browserSpoolPost(t, owner, app.URL, "open", csrf, app.URL, noRev)
	browserSpoolWantStatus(t, "open voice-take without revisions", status, http.StatusBadRequest, body)
	if out["stopReason"] != "missing-revision" {
		t.Fatalf("missing revision stopReason = %v, want missing-revision: %s", out["stopReason"], body)
	}

	analysis := spoolOpenPayload("transcription")
	delete(analysis, "revision")
	delete(analysis, "sourceRevision")
	status, out, body = browserSpoolPost(t, owner, app.URL, "open", csrf, app.URL, analysis)
	browserSpoolWantStatus(t, "open transcription without revisions", status, http.StatusOK, body)
	id, _ := out["id"].(string)
	writer, _ := out["writer"].(string)
	status, _, body = browserSpoolPost(t, owner, app.URL, "discard", csrf, app.URL, map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id, "writer": writer})
	browserSpoolWantStatus(t, "discard analysis entry", status, http.StatusOK, body)
}

// TestBrowserSpoolSealAndDiscardRetries proves a seal retried after a lost
// reply returns the sealed ack, and a repeated discard reports discarded.
func TestBrowserSpoolSealAndDiscardRetries(t *testing.T) {
	dir := t.TempDir()
	app, startup := browserSpoolApp(t, dir)
	owner := browserSpoolClient(t)
	csrf := browserSpoolBootstrap(t, owner, app.URL, startup)

	status, out, body := browserSpoolPost(t, owner, app.URL, "open", csrf, app.URL, spoolOpenPayload("voice-take"))
	browserSpoolWantStatus(t, "open", status, http.StatusOK, body)
	id, _ := out["id"].(string)
	writer, _ := out["writer"].(string)
	appendPayload := map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id, "writer": writer, "sequence": float64(0), "chunks": []any{browserSpoolChunkForTest(128, 0, 100, 0.25)}}
	status, _, body = browserSpoolPost(t, owner, app.URL, "append", csrf, app.URL, appendPayload)
	browserSpoolWantStatus(t, "append", status, http.StatusOK, body)

	sealPayload := map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id, "writer": writer, "finalGapFrames": float64(4)}
	status, out, body = browserSpoolPost(t, owner, app.URL, "seal", csrf, app.URL, sealPayload)
	browserSpoolWantStatus(t, "seal", status, http.StatusOK, body)
	if out["sealed"] != true {
		t.Fatalf("seal ack not sealed: %s", body)
	}
	status, out, body = browserSpoolPost(t, owner, app.URL, "seal", csrf, app.URL, sealPayload)
	browserSpoolWantStatus(t, "seal retry", status, http.StatusOK, body)
	if out["sealed"] != true || out["stopReason"] != "sealed" {
		t.Fatalf("seal retry ack = %s, want sealed ack", body)
	}

	discardPayload := map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id}
	status, out, body = browserSpoolPost(t, owner, app.URL, "discard", csrf, app.URL, discardPayload)
	browserSpoolWantStatus(t, "discard", status, http.StatusOK, body)
	if out["discarded"] != true {
		t.Fatalf("discard ack = %s, want discarded true", body)
	}
	status, out, body = browserSpoolPost(t, owner, app.URL, "discard", csrf, app.URL, discardPayload)
	browserSpoolWantStatus(t, "discard retry", status, http.StatusOK, body)
	if out["discarded"] != true {
		t.Fatalf("discard retry ack = %s, want discarded true", body)
	}
}

// TestBrowserSpoolListAndWriterActiveID proves list returns the caller's
// entries and the writer-active refusal carries the active entry ID.
func TestBrowserSpoolListAndWriterActiveID(t *testing.T) {
	dir := t.TempDir()
	app, startup := browserSpoolApp(t, dir)
	owner := browserSpoolClient(t)
	csrf := browserSpoolBootstrap(t, owner, app.URL, startup)

	status, out, body := browserSpoolPost(t, owner, app.URL, "open", csrf, app.URL, spoolOpenPayload("voice-take"))
	browserSpoolWantStatus(t, "open", status, http.StatusOK, body)
	id, _ := out["id"].(string)

	status, out, body = browserSpoolPost(t, owner, app.URL, "open", csrf, app.URL, spoolOpenPayload("voice-take"))
	browserSpoolWantStatus(t, "second open", status, http.StatusConflict, body)
	if out["stopReason"] != "writer-active" || out["id"] != id {
		t.Fatalf("writer-active ack = %s, want stopReason writer-active with id %s", body, id)
	}

	status, out, body = browserSpoolPost(t, owner, app.URL, "list", csrf, app.URL, map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject})
	browserSpoolWantStatus(t, "list", status, http.StatusOK, body)
	entries, _ := out["entries"].([]any)
	if len(entries) != 1 {
		t.Fatalf("list entries = %v, want one: %s", out["entries"], body)
	}
	entry, _ := entries[0].(map[string]any)
	if entry["id"] != id || entry["state"] != "open" || entry["sealed"] == true {
		t.Fatalf("list entry = %v, want open entry %s", entry, id)
	}
}

// TestBrowserSpoolShortBlocksSeal proves capture blocks below 128 frames
// are accepted: real processors split a lead into a 128-frame chunk and a
// short remainder, send a short first chunk, and end a take mid-quantum.
// A zero-frame block is still refused as invalid.
func TestBrowserSpoolShortBlocksSeal(t *testing.T) {
	dir := t.TempDir()
	app, startup := browserSpoolApp(t, dir)
	owner := browserSpoolClient(t)
	csrf := browserSpoolBootstrap(t, owner, app.URL, startup)

	status, out, body := browserSpoolPost(t, owner, app.URL, "open", csrf, app.URL, spoolOpenPayload("voice-take"))
	browserSpoolWantStatus(t, "open", status, http.StatusOK, body)
	id, _ := out["id"].(string)
	writer, _ := out["writer"].(string)
	common := func() map[string]any {
		return map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id, "writer": writer}
	}
	payload := common()
	payload["chunks"] = []any{browserSpoolChunkForTest(0, 0, 100, 0.25)}
	status, out, body = browserSpoolPost(t, owner, app.URL, "append", csrf, app.URL, payload)
	browserSpoolWantStatus(t, "append zero-frame block", status, http.StatusBadRequest, body)
	if out["nextSequence"] != float64(0) {
		t.Fatalf("zero-frame ack = %s, want empty prefix", body)
	}

	payload = common()
	payload["chunks"] = []any{
		browserSpoolChunkForTest(128, 0, 100, 0.25),
		browserSpoolChunkForTest(72, 0, 228, 0.25),
		browserSpoolChunkForTest(56, 0, 300, -0.5),
		browserSpoolChunkForTest(1, 0, 356, 0.5),
	}
	status, out, body = browserSpoolPost(t, owner, app.URL, "append", csrf, app.URL, payload)
	browserSpoolWantStatus(t, "append short blocks", status, http.StatusOK, body)
	if out["nextSequence"] != float64(4) || out["rawCursor"] != float64(257) {
		t.Fatalf("short-blocks ack = %s, want 4 blocks / 257 raw frames", body)
	}
	payload = common()
	status, out, body = browserSpoolPost(t, owner, app.URL, "seal", csrf, app.URL, payload)
	browserSpoolWantStatus(t, "seal short-block entry", status, http.StatusOK, body)
	if out["sealed"] != true || out["blocks"] != float64(4) {
		t.Fatalf("seal ack = %s, want sealed with 4 blocks", body)
	}
}

// TestBrowserSpoolLiveEntryCap proves open past the live-entry cap is
// refused as spool-full and lists the entries to publish or discard.
func TestBrowserSpoolLiveEntryCap(t *testing.T) {
	dir := t.TempDir()
	var firstID string
	for i := 0; i < takespool.MaxLiveEntriesPerOwner+1; i++ {
		app, startup := browserSpoolApp(t, dir)
		owner := browserSpoolClient(t)
		csrf := browserSpoolBootstrap(t, owner, app.URL, startup)
		status, out, body := browserSpoolPost(t, owner, app.URL, "open", csrf, app.URL, spoolOpenPayload("voice-take"))
		if i < takespool.MaxLiveEntriesPerOwner {
			browserSpoolWantStatus(t, "open under cap", status, http.StatusOK, body)
			if i == 0 {
				firstID, _ = out["id"].(string)
			}
		} else {
			browserSpoolWantStatus(t, "open past cap", status, http.StatusConflict, body)
			if out["stopReason"] != "spool-full" {
				t.Fatalf("past-cap stopReason = %v, want spool-full: %s", out["stopReason"], body)
			}
			if !strings.Contains(body, firstID) {
				t.Fatalf("spool-full refusal does not list entry %s: %s", firstID, body)
			}
		}
		app.Close()
	}
}

// blockRecoverAfterReservation installs the recover-in-flight hook so the
// test can act while the reservation (empty token) is installed, then
// releases the recover. It returns channels signalling entry and release.
func blockRecoverAfterReservation(t *testing.T) (<-chan struct{}, chan<- struct{}) {
	t.Helper()
	entered := make(chan struct{})
	release := make(chan struct{})
	spoolRecoverInFlightHook = func() {
		close(entered)
		<-release
	}
	t.Cleanup(func() { spoolRecoverInFlightHook = nil })
	return entered, release
}

// TestBrowserSpoolReservedSlotRefusesEmptyWriter proves that while a
// recover reservation (empty token) is in flight, seal/discard/append with
// no writer field cannot slip through the empty-token match; the recover
// itself then completes normally.
func TestBrowserSpoolReservedSlotRefusesEmptyWriter(t *testing.T) {
	dir := t.TempDir()
	app, startup := browserSpoolApp(t, dir)
	owner := browserSpoolClient(t)
	csrf := browserSpoolBootstrap(t, owner, app.URL, startup)
	status, out, body := browserSpoolPost(t, owner, app.URL, "open", csrf, app.URL, spoolOpenPayload("voice-take"))
	browserSpoolWantStatus(t, "open", status, http.StatusOK, body)
	id, _ := out["id"].(string)

	entered, release := blockRecoverAfterReservation(t)
	type recoverResult struct {
		status int
		body   string
	}
	recovered := make(chan recoverResult, 1)
	go func() {
		st, _, b := browserSpoolPost(t, owner, app.URL, "recover", csrf, app.URL, map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id})
		recovered <- recoverResult{st, b}
	}()
	<-entered

	for _, op := range []string{"seal", "discard"} {
		payload := map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id}
		status, out, body = browserSpoolPost(t, owner, app.URL, op, csrf, app.URL, payload)
		browserSpoolWantStatus(t, op+" during recover", status, http.StatusConflict, body)
		if out["stopReason"] != "recovering" {
			t.Fatalf("%s during recover ack = %s, want stopReason recovering", op, body)
		}
	}
	payload := map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id, "sequence": float64(0), "chunks": []any{browserSpoolChunkForTest(128, 0, 100, 0.25)}}
	status, out, body = browserSpoolPost(t, owner, app.URL, "append", csrf, app.URL, payload)
	browserSpoolWantStatus(t, "append during recover", status, http.StatusConflict, body)
	if out["stopReason"] != "recovering" {
		t.Fatalf("append during recover ack = %s, want stopReason recovering", body)
	}

	close(release)
	res := <-recovered
	if res.status != http.StatusOK {
		t.Fatalf("recover after released reservation: status %d body %s, want 200", res.status, res.body)
	}
}

// TestBrowserSpoolFailedRecoverRestoresWriter proves a recover that fails
// (here: wrong project label) does not revoke the established writer.
func TestBrowserSpoolFailedRecoverRestoresWriter(t *testing.T) {
	dir := t.TempDir()
	app, startup := browserSpoolApp(t, dir)
	owner := browserSpoolClient(t)
	csrf := browserSpoolBootstrap(t, owner, app.URL, startup)
	status, out, body := browserSpoolPost(t, owner, app.URL, "open", csrf, app.URL, spoolOpenPayload("voice-take"))
	browserSpoolWantStatus(t, "open", status, http.StatusOK, body)
	id, _ := out["id"].(string)
	writer, _ := out["writer"].(string)
	payload := map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id, "writer": writer, "sequence": float64(0), "chunks": []any{browserSpoolChunkForTest(128, 0, 100, 0.25)}}
	status, _, body = browserSpoolPost(t, owner, app.URL, "append", csrf, app.URL, payload)
	browserSpoolWantStatus(t, "append 0", status, http.StatusOK, body)

	status, out, body = browserSpoolPost(t, owner, app.URL, "recover", csrf, app.URL, map[string]any{"schema": "cicada.capture-spool.v1", "project": "other-song", "id": id})
	browserSpoolWantStatus(t, "recover wrong project", status, http.StatusForbidden, body)
	if out["stopReason"] != "forbidden" {
		t.Fatalf("failed recover ack = %s, want forbidden", body)
	}
	payload["sequence"] = float64(1)
	payload["chunks"] = []any{browserSpoolChunkForTest(128, 0, 200, 0.5)}
	status, out, body = browserSpoolPost(t, owner, app.URL, "append", csrf, app.URL, payload)
	browserSpoolWantStatus(t, "append after failed recover", status, http.StatusOK, body)
	if out["nextSequence"] != float64(2) {
		t.Fatalf("append after failed recover ack = %s, want nextSequence 2", body)
	}
}

// TestBrowserSpoolRecoverRacesOpen proves a recover reservation blocks a
// racing open deterministically (no sleeps): the in-flight hook holds the
// recover after its reservation is installed, an open in that window is
// refused as writer-active naming the entry, and the recover then wins.
func TestBrowserSpoolRecoverRacesOpen(t *testing.T) {
	dir := t.TempDir()
	app, startup := browserSpoolApp(t, dir)
	owner := browserSpoolClient(t)
	csrf := browserSpoolBootstrap(t, owner, app.URL, startup)
	status, out, body := browserSpoolPost(t, owner, app.URL, "open", csrf, app.URL, spoolOpenPayload("voice-take"))
	browserSpoolWantStatus(t, "open", status, http.StatusOK, body)
	id, _ := out["id"].(string)
	writer, _ := out["writer"].(string)
	app.Close()

	app2, startup2 := browserSpoolApp(t, dir)
	owner2 := browserSpoolClient(t)
	csrf2 := browserSpoolBootstrap(t, owner2, app2.URL, startup2)

	entered, release := blockRecoverAfterReservation(t)
	type recoverResult struct {
		status int
		out    map[string]any
		body   string
	}
	recovered := make(chan recoverResult, 1)
	go func() {
		st, o, b := browserSpoolPost(t, owner2, app2.URL, "recover", csrf2, app2.URL, map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id})
		recovered <- recoverResult{st, o, b}
	}()
	<-entered

	status, out, body = browserSpoolPost(t, owner2, app2.URL, "open", csrf2, app2.URL, spoolOpenPayload("voice-take"))
	browserSpoolWantStatus(t, "open during recover reservation", status, http.StatusConflict, body)
	if out["stopReason"] != "writer-active" || out["id"] != id {
		t.Fatalf("open during reservation ack = %s, want writer-active naming %s", body, id)
	}
	status, _, body = browserSpoolPost(t, owner2, app2.URL, "recover", csrf2, app2.URL, map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id})
	browserSpoolWantStatus(t, "second recover during reservation", status, http.StatusConflict, body)

	close(release)
	res := <-recovered
	if res.status != http.StatusOK {
		t.Fatalf("recover status = %d body %s, want 200", res.status, res.body)
	}
	if newWriter, _ := res.out["writer"].(string); newWriter == "" || newWriter == writer {
		t.Fatalf("recover ack = %s, want a fresh writer token", res.body)
	}
}

// TestBrowserSpoolFailedRecoverDoesNotResurrectDeletedWriter proves a
// failed recover whose reservation slot was deleted while it was in
// flight (a seal, discard or publish purge ending the entry) does not
// restore the superseded writer as a ghost: the owner can open again.
func TestBrowserSpoolFailedRecoverDoesNotResurrectDeletedWriter(t *testing.T) {
	st, err := takespool.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	closeAfterTest(t, st)
	s := &studioApp{spool: st, spoolWriters: map[string]browserSpoolWriter{}}
	caller := takespool.Caller{Project: "demo-song", Owner: "alice"}
	m, err := st.Create(takespool.Spec{Project: caller.Project, Owner: caller.Owner, Purpose: "voice-take", Revision: "r", SourceRevision: "src", Track: "vocal", Rate: 48000, Channels: 1})
	if err != nil {
		t.Fatal(err)
	}
	s.spoolWriters[m.ID] = browserSpoolWriter{project: caller.Project, owner: caller.Owner, token: "W"}
	spoolRecoverInFlightHook = func() {
		// The tail of a discard that had already passed its writer
		// check: the entry is gone and its slot is deleted.
		if err := st.Discard(caller, m.ID); err != nil {
			t.Fatal(err)
		}
		s.spoolMu.Lock()
		delete(s.spoolWriters, m.ID)
		s.spoolMu.Unlock()
	}
	t.Cleanup(func() { spoolRecoverInFlightHook = nil })
	rec := httptest.NewRecorder()
	s.browserSpoolRecover(rec, httptest.NewRequest(http.MethodPost, "/__capture/recover", nil), caller, browserSpoolRequest{Schema: browserSpoolSchema, Project: caller.Project, ID: m.ID})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("recover of discarded entry: status %d body %s, want 404", rec.Code, rec.Body.String())
	}
	spoolRecoverInFlightHook = nil
	s.spoolMu.Lock()
	_, present := s.spoolWriters[m.ID]
	s.spoolMu.Unlock()
	if present {
		t.Fatal("failed recover resurrected the superseded writer slot")
	}
	rec = httptest.NewRecorder()
	s.browserSpoolOpen(rec, httptest.NewRequest(http.MethodPost, "/__capture/open", nil), caller, browserSpoolRequest{Schema: browserSpoolSchema, Project: caller.Project, Purpose: "voice-take", Revision: "r", SourceRevision: "src", Track: "vocal", Rate: 48000, Channels: 1})
	if rec.Code != http.StatusOK {
		t.Fatalf("open after failed recover of discarded entry: status %d body %s, want 200 (no ghost writer)", rec.Code, rec.Body.String())
	}
}

// spoolRaceApp builds a direct studioApp over a fresh store with one
// entry held by writer W, for handler-level race tests.
func spoolRaceApp(t *testing.T) (*studioApp, *takespool.Store, takespool.Caller, takespool.Manifest) {
	t.Helper()
	st, err := takespool.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	closeAfterTest(t, st)
	s := &studioApp{spool: st, spoolWriters: map[string]browserSpoolWriter{}}
	caller := takespool.Caller{Project: "demo-song", Owner: "alice"}
	m, err := st.Create(takespool.Spec{Project: caller.Project, Owner: caller.Owner, Purpose: "voice-take", Revision: "r", SourceRevision: "src", Track: "vocal", Rate: 48000, Channels: 1})
	if err != nil {
		t.Fatal(err)
	}
	s.spoolWriters[m.ID] = browserSpoolWriter{project: caller.Project, owner: caller.Owner, token: "W"}
	return s, st, caller, m
}

func spoolWriterOf(t *testing.T, s *studioApp, id string) string {
	t.Helper()
	s.spoolMu.Lock()
	defer s.spoolMu.Unlock()
	return s.spoolWriters[id].token
}

// TestBrowserSpoolSealDropsRecoveredWriterSlot proves a sealed entry
// never has a writer: a recover that registered a new token while the
// seal (holding the old token W) was in flight loses its slot when the
// seal lands, and a direct store append is refused by name as sealed.
func TestBrowserSpoolSealDropsRecoveredWriterSlot(t *testing.T) {
	s, st, caller, m := spoolRaceApp(t)
	var recoveredToken string
	spoolSealInFlightHook = func() {
		rec := httptest.NewRecorder()
		s.browserSpoolRecover(rec, httptest.NewRequest(http.MethodPost, "/__capture/recover", nil), caller, browserSpoolRequest{Schema: browserSpoolSchema, Project: caller.Project, ID: m.ID})
		if rec.Code != http.StatusOK {
			t.Fatalf("recover inside seal race: status %d body %s", rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		recoveredToken, _ = out["writer"].(string)
	}
	t.Cleanup(func() { spoolSealInFlightHook = nil })
	rec := httptest.NewRecorder()
	s.browserSpoolSeal(rec, httptest.NewRequest(http.MethodPost, "/__capture/seal", nil), caller, browserSpoolRequest{Schema: browserSpoolSchema, Project: caller.Project, ID: m.ID, Writer: "W"})
	spoolSealInFlightHook = nil
	if rec.Code != http.StatusOK {
		t.Fatalf("seal holding W: status %d body %s, want 200", rec.Code, rec.Body.String())
	}
	if recoveredToken == "" || recoveredToken == "W" {
		t.Fatalf("recover inside seal race issued token %q", recoveredToken)
	}
	if got := spoolWriterOf(t, s, m.ID); got != "" {
		t.Fatalf("writer slot after seal = %q, want no slot (seal ends every writer)", got)
	}
	timing := capture.Block{EngineEpoch: 1, DeviceEpoch: 1, EngineFrame: 0, DeviceFrame: 0, SampleRate: 48000, Period: 128, Frames: 128, Layout: capture.LayoutMono}
	if _, err := st.Append(caller, m.ID, 0, timing, make([]byte, 512)); err == nil || !strings.Contains(err.Error(), "sealed") {
		t.Fatalf("append with recovered token on sealed entry: %v, want sealed refusal", err)
	}
}

// TestBrowserSpoolDiscardDropsRecoveredWriter proves that once discard
// removes the entry, no writer slot may survive for it: a recover that
// registered a new token while the discard (holding W) was in flight
// loses its slot too (append is refused by name as not-found), and the
// owner can open again instead of getting writer-active for a deleted
// entry.
func TestBrowserSpoolDiscardDropsRecoveredWriter(t *testing.T) {
	s, st, caller, m := spoolRaceApp(t)
	var recoveredToken string
	spoolDiscardInFlightHook = func() {
		rec := httptest.NewRecorder()
		s.browserSpoolRecover(rec, httptest.NewRequest(http.MethodPost, "/__capture/recover", nil), caller, browserSpoolRequest{Schema: browserSpoolSchema, Project: caller.Project, ID: m.ID})
		if rec.Code != http.StatusOK {
			t.Fatalf("recover inside discard race: status %d body %s", rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		recoveredToken, _ = out["writer"].(string)
	}
	t.Cleanup(func() { spoolDiscardInFlightHook = nil })
	rec := httptest.NewRecorder()
	s.browserSpoolDiscard(rec, httptest.NewRequest(http.MethodPost, "/__capture/discard", nil), caller, browserSpoolRequest{Schema: browserSpoolSchema, Project: caller.Project, ID: m.ID, Writer: "W"})
	spoolDiscardInFlightHook = nil
	if rec.Code != http.StatusOK {
		t.Fatalf("discard holding W: status %d body %s, want 200", rec.Code, rec.Body.String())
	}
	if recoveredToken == "" || recoveredToken == "W" {
		t.Fatalf("recover inside discard race issued token %q", recoveredToken)
	}
	if got := spoolWriterOf(t, s, m.ID); got != "" {
		t.Fatalf("writer slot after discard = %q, want no slot for a discarded entry", got)
	}
	timing := capture.Block{EngineEpoch: 1, DeviceEpoch: 1, EngineFrame: 0, DeviceFrame: 0, SampleRate: 48000, Period: 128, Frames: 128, Layout: capture.LayoutMono}
	if _, err := st.Append(caller, m.ID, 0, timing, make([]byte, 512)); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("append with recovered token on discarded entry: %v, want not-found refusal", err)
	}
	// A second recover answers 404 and must not resurrect the token.
	rec = httptest.NewRecorder()
	s.browserSpoolRecover(rec, httptest.NewRequest(http.MethodPost, "/__capture/recover", nil), caller, browserSpoolRequest{Schema: browserSpoolSchema, Project: caller.Project, ID: m.ID})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("recover again after discard: status %d body %s, want 404", rec.Code, rec.Body.String())
	}
	if got := spoolWriterOf(t, s, m.ID); got != "" {
		t.Fatalf("writer slot after re-recover = %q, want no slot", got)
	}
	rec = httptest.NewRecorder()
	s.browserSpoolOpen(rec, httptest.NewRequest(http.MethodPost, "/__capture/open", nil), caller, browserSpoolRequest{Schema: browserSpoolSchema, Project: caller.Project, Purpose: "voice-take", Revision: "r", SourceRevision: "src", Track: "vocal", Rate: 48000, Channels: 1})
	if rec.Code != http.StatusOK {
		t.Fatalf("open after discard race: status %d body %s, want 200 (no ghost writer)", rec.Code, rec.Body.String())
	}
}

// TestBrowserSpoolRealDiscardThenFailedRecover proves Finding 1 through
// the real handlers: a recover that reserves the slot (superseding W)
// while the real discard (holding W) is in flight, then fails with
// not-found, must not resurrect W for the discarded entry.
func TestBrowserSpoolRealDiscardThenFailedRecover(t *testing.T) {
	s, _, caller, m := spoolRaceApp(t)
	reserved := make(chan struct{})
	proceed := make(chan struct{})
	done := make(chan *httptest.ResponseRecorder, 1)
	spoolRecoverInFlightHook = func() { close(reserved); <-proceed }
	spoolDiscardInFlightHook = func() {
		go func() {
			rec := httptest.NewRecorder()
			s.browserSpoolRecover(rec, httptest.NewRequest(http.MethodPost, "/__capture/recover", nil), caller, browserSpoolRequest{Schema: browserSpoolSchema, Project: caller.Project, ID: m.ID})
			done <- rec
		}()
		<-reserved
	}
	t.Cleanup(func() { spoolRecoverInFlightHook = nil; spoolDiscardInFlightHook = nil })
	rec := httptest.NewRecorder()
	s.browserSpoolDiscard(rec, httptest.NewRequest(http.MethodPost, "/__capture/discard", nil), caller, browserSpoolRequest{Schema: browserSpoolSchema, Project: caller.Project, ID: m.ID, Writer: "W"})
	if rec.Code != http.StatusOK {
		t.Fatalf("discard holding W: status %d body %s, want 200", rec.Code, rec.Body.String())
	}
	close(proceed)
	rr := <-done
	if rr.Code != http.StatusNotFound {
		t.Fatalf("recover of discarded entry: status %d body %s, want 404", rr.Code, rr.Body.String())
	}
	spoolRecoverInFlightHook = nil
	spoolDiscardInFlightHook = nil
	if got := spoolWriterOf(t, s, m.ID); got != "" {
		t.Fatalf("writer slot after failed recover = %q, want no ghost writer", got)
	}
	rec = httptest.NewRecorder()
	s.browserSpoolOpen(rec, httptest.NewRequest(http.MethodPost, "/__capture/open", nil), caller, browserSpoolRequest{Schema: browserSpoolSchema, Project: caller.Project, Purpose: "voice-take", Revision: "r", SourceRevision: "src", Track: "vocal", Rate: 48000, Channels: 1})
	if rec.Code != http.StatusOK {
		t.Fatalf("open after failed recover of discarded entry: status %d body %s, want 200 (no ghost writer)", rec.Code, rec.Body.String())
	}
}

// TestBrowserSpoolRealSealThenFailedRecover is Finding 1's seal variant
// through the real handlers: a recover with a wrong project label
// reserves the slot while the real seal (holding W) is in flight, the
// seal succeeds, the recover fails forbidden, and no writer for the
// sealed entry may survive.
func TestBrowserSpoolRealSealThenFailedRecover(t *testing.T) {
	s, _, caller, m := spoolRaceApp(t)
	reserved := make(chan struct{})
	proceed := make(chan struct{})
	done := make(chan *httptest.ResponseRecorder, 1)
	spoolRecoverInFlightHook = func() { close(reserved); <-proceed }
	other := takespool.Caller{Project: "other-song", Owner: caller.Owner}
	spoolSealInFlightHook = func() {
		go func() {
			rec := httptest.NewRecorder()
			s.browserSpoolRecover(rec, httptest.NewRequest(http.MethodPost, "/__capture/recover", nil), other, browserSpoolRequest{Schema: browserSpoolSchema, Project: other.Project, ID: m.ID})
			done <- rec
		}()
		<-reserved
	}
	t.Cleanup(func() { spoolRecoverInFlightHook = nil; spoolSealInFlightHook = nil })
	rec := httptest.NewRecorder()
	s.browserSpoolSeal(rec, httptest.NewRequest(http.MethodPost, "/__capture/seal", nil), caller, browserSpoolRequest{Schema: browserSpoolSchema, Project: caller.Project, ID: m.ID, Writer: "W"})
	if rec.Code != http.StatusOK {
		t.Fatalf("seal holding W: status %d body %s, want 200", rec.Code, rec.Body.String())
	}
	close(proceed)
	rr := <-done
	if rr.Code != http.StatusForbidden {
		t.Fatalf("recover with wrong project: status %d body %s, want 403", rr.Code, rr.Body.String())
	}
	spoolRecoverInFlightHook = nil
	spoolSealInFlightHook = nil
	if got := spoolWriterOf(t, s, m.ID); got != "" {
		t.Fatalf("writer slot after failed recover = %q, want no ghost writer for sealed entry", got)
	}
	rec = httptest.NewRecorder()
	s.browserSpoolOpen(rec, httptest.NewRequest(http.MethodPost, "/__capture/open", nil), caller, browserSpoolRequest{Schema: browserSpoolSchema, Project: caller.Project, Purpose: "voice-take", Revision: "r", SourceRevision: "src", Track: "vocal", Rate: 48000, Channels: 1})
	if rec.Code != http.StatusOK {
		t.Fatalf("open after failed recover of sealed entry: status %d body %s, want 200 (no ghost writer)", rec.Code, rec.Body.String())
	}
}

// TestBrowserSpoolWriterlessSealRetryUsesSummary proves the writerless
// seal retry (the retry after a lost seal reply, when seal already
// removed the writer slot) is answered from the sealed summary, not by
// OpenSealed's full read+hash: corrupting one sealed PCM byte on disk
// (which OpenSealed's digest verification would refuse) does not stop
// the retry from answering sealed.
func TestBrowserSpoolWriterlessSealRetryUsesSummary(t *testing.T) {
	dir := t.TempDir()
	st, err := takespool.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	closeAfterTest(t, st)
	s := &studioApp{spool: st, spoolWriters: map[string]browserSpoolWriter{}}
	caller := takespool.Caller{Project: "demo-song", Owner: "alice"}
	m, err := st.Create(takespool.Spec{Project: caller.Project, Owner: caller.Owner, Purpose: "voice-take", Revision: "r", SourceRevision: "src", Track: "vocal", Rate: 48000, Channels: 1})
	if err != nil {
		t.Fatal(err)
	}
	timing := capture.Block{EngineEpoch: 1, DeviceEpoch: 1, EngineFrame: 0, DeviceFrame: 0, SampleRate: 48000, Period: 128, Frames: 128, Layout: capture.LayoutMono}
	if _, err := st.Append(caller, m.ID, 0, timing, make([]byte, 512)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Seal(caller, m.ID, takespool.SealOptions{}); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(dir+"/"+m.ID+"/pcm.bin", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte{0xff}, 0); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	s.browserSpoolSeal(rec, httptest.NewRequest(http.MethodPost, "/__capture/seal", nil), caller, browserSpoolRequest{Schema: browserSpoolSchema, Project: caller.Project, ID: m.ID, Writer: "stale"})
	if rec.Code != http.StatusOK {
		t.Fatalf("writerless seal retry: status %d body %s, want 200 sealed from summary", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["state"] != "sealed" {
		t.Fatalf("writerless seal retry ack = %s, want state sealed", rec.Body.String())
	}
	m2, err := st.Create(takespool.Spec{Project: caller.Project, Owner: caller.Owner, Purpose: "voice-take", Revision: "r", SourceRevision: "src", Track: "vocal", Rate: 48000, Channels: 1})
	if err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	s.browserSpoolSeal(rec, httptest.NewRequest(http.MethodPost, "/__capture/seal", nil), caller, browserSpoolRequest{Schema: browserSpoolSchema, Project: caller.Project, ID: m2.ID, Writer: "stale"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("writerless seal of unsealed entry: status %d body %s, want 403 not-writer", rec.Code, rec.Body.String())
	}
}

// TestBrowserSpoolOpenPassesPublishLimit proves open hands the core
// publish-body limit to the spool for publication purposes (and no
// budget for analysis), in place of the old constant-false open guard.
func TestBrowserSpoolOpenPassesPublishLimit(t *testing.T) {
	st, err := takespool.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	closeAfterTest(t, st)
	s := &studioApp{spool: st, spoolWriters: map[string]browserSpoolWriter{}}
	caller := takespool.Caller{Project: "demo-song", Owner: "alice"}
	for _, tc := range []struct {
		purpose string
		want    int64
	}{
		{"voice-take", coreTakeRequestLimit},
		{"transcription", 0},
	} {
		rec := httptest.NewRecorder()
		s.browserSpoolOpen(rec, httptest.NewRequest(http.MethodPost, "/__capture/open", nil), caller, browserSpoolRequest{Schema: browserSpoolSchema, Project: caller.Project, Purpose: tc.purpose, Revision: "r", SourceRevision: "src", Track: "vocal", Rate: 48000, Channels: 2})
		if rec.Code != http.StatusOK {
			t.Fatalf("open %s: status %d body %s, want 200", tc.purpose, rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		id, _ := out["id"].(string)
		md, err := st.Metadata(caller, id)
		if err != nil {
			t.Fatal(err)
		}
		if md.PublishBodyLimit != tc.want {
			t.Fatalf("open %s publish limit = %d, want %d", tc.purpose, md.PublishBodyLimit, tc.want)
		}
		if err := st.Discard(caller, id); err != nil {
			t.Fatal(err)
		}
		s.spoolMu.Lock()
		delete(s.spoolWriters, id)
		s.spoolMu.Unlock()
	}
}

// spoolHandlerDo runs one spool handler directly and decodes its JSON ack.
func spoolHandlerDo(s *studioApp, fn func(http.ResponseWriter, *http.Request, takespool.Caller, browserSpoolRequest), caller takespool.Caller, req browserSpoolRequest) (int, map[string]any) {
	rec := httptest.NewRecorder()
	req.Schema = browserSpoolSchema
	req.Project = caller.Project
	fn(rec, httptest.NewRequest(http.MethodPost, "/__capture/x", nil), caller, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func spoolOpenRequest() browserSpoolRequest {
	return browserSpoolRequest{Purpose: "voice-take", Revision: "r", SourceRevision: "s", Track: "vocal", Rate: 48000, Channels: 1}
}

// TestBrowserSpoolRecoverSealedIssuesNoWriter proves the sequential path:
// sealing then recovering the sealed entry answers state=sealed with no
// writer token and leaves no slot, so the owner's next open succeeds and a
// writerless discard of the sealed entry works.
func TestBrowserSpoolRecoverSealedIssuesNoWriter(t *testing.T) {
	s, _, caller, m := spoolRaceApp(t)
	code, out := spoolHandlerDo(s, s.browserSpoolSeal, caller, browserSpoolRequest{ID: m.ID, Writer: "W"})
	if code != http.StatusOK || out["state"] != "sealed" {
		t.Fatalf("seal: %d %v, want 200 sealed", code, out)
	}
	code, out = spoolHandlerDo(s, s.browserSpoolRecover, caller, browserSpoolRequest{ID: m.ID})
	if code != http.StatusOK || out["state"] != "sealed" || out["writer"] != nil {
		t.Fatalf("recover sealed: %d %v, want 200 sealed with no writer token", code, out)
	}
	if got := spoolWriterOf(t, s, m.ID); got != "" {
		t.Fatalf("writer slot on sealed entry after recover = %q, want none", got)
	}
	code, out = spoolHandlerDo(s, s.browserSpoolDiscard, caller, browserSpoolRequest{ID: m.ID})
	if code != http.StatusOK {
		t.Fatalf("writerless discard of sealed entry: %d %v, want 200", code, out)
	}
	code, out = spoolHandlerDo(s, s.browserSpoolOpen, caller, spoolOpenRequest())
	if code != http.StatusOK {
		t.Fatalf("open after recover of sealed: %d %v, want 200", code, out)
	}
}

// TestBrowserSpoolSealEndsRecoveredWriter proves the race path: a recover
// that runs to completion inside the seal window (registering token T
// while the entry is still unsealed) loses its slot when the seal lands,
// so appending with T is refused by name and the owner can open again.
func TestBrowserSpoolSealEndsRecoveredWriter(t *testing.T) {
	s, _, caller, m := spoolRaceApp(t)
	var recoveredToken string
	spoolSealInFlightHook = func() {
		code, out := spoolHandlerDo(s, s.browserSpoolRecover, caller, browserSpoolRequest{ID: m.ID})
		if code != http.StatusOK {
			t.Fatalf("recover inside seal window: %d %v", code, out)
		}
		recoveredToken, _ = out["writer"].(string)
	}
	t.Cleanup(func() { spoolSealInFlightHook = nil })
	code, out := spoolHandlerDo(s, s.browserSpoolSeal, caller, browserSpoolRequest{ID: m.ID, Writer: "W"})
	spoolSealInFlightHook = nil
	if code != http.StatusOK || out["state"] != "sealed" {
		t.Fatalf("seal holding W: %d %v, want 200 sealed", code, out)
	}
	if recoveredToken == "" || recoveredToken == "W" {
		t.Fatalf("recover inside seal window issued token %q", recoveredToken)
	}
	if got := spoolWriterOf(t, s, m.ID); got != "" {
		t.Fatalf("writer slot after seal = %q, want none (seal ends every writer)", got)
	}
	code, out = spoolHandlerDo(s, s.browserSpoolAppend, caller, browserSpoolRequest{ID: m.ID, Writer: recoveredToken, Chunks: []browserSpoolChunk{{PCM: ""}}})
	if code == http.StatusOK {
		t.Fatalf("append with ended token T: %d %v, want refusal by name", code, out)
	}
	code, out = spoolHandlerDo(s, s.browserSpoolOpen, caller, spoolOpenRequest())
	if code != http.StatusOK {
		t.Fatalf("open after seal ended recovered writer: %d %v, want 200", code, out)
	}
}

// TestBrowserSpoolSealRecoverTripleNoWriterOnSealed proves the triple:
// the seal validates W, a recover reserves and waits, the seal finishes,
// then the recover succeeds on the sealed entry with no writer token and
// no slot, and the owner can open again.
func TestBrowserSpoolSealRecoverTripleNoWriterOnSealed(t *testing.T) {
	s, _, caller, m := spoolRaceApp(t)
	reserved := make(chan struct{})
	proceed := make(chan struct{})
	type result struct {
		code int
		out  map[string]any
	}
	done := make(chan result, 1)
	spoolRecoverInFlightHook = func() { close(reserved); <-proceed }
	spoolSealInFlightHook = func() {
		go func() {
			code, out := spoolHandlerDo(s, s.browserSpoolRecover, caller, browserSpoolRequest{ID: m.ID})
			done <- result{code, out}
		}()
		<-reserved
	}
	t.Cleanup(func() { spoolRecoverInFlightHook = nil; spoolSealInFlightHook = nil })
	code, out := spoolHandlerDo(s, s.browserSpoolSeal, caller, browserSpoolRequest{ID: m.ID, Writer: "W"})
	close(proceed)
	r := <-done
	spoolRecoverInFlightHook = nil
	spoolSealInFlightHook = nil
	if code != http.StatusOK {
		t.Fatalf("seal: %d %v, want 200", code, out)
	}
	if r.code != http.StatusOK || r.out["state"] != "sealed" || r.out["writer"] != nil {
		t.Fatalf("recover after seal: %d %v, want 200 sealed with no writer token", r.code, r.out)
	}
	if got := spoolWriterOf(t, s, m.ID); got != "" {
		t.Fatalf("writer slot on sealed entry after triple = %q, want none", got)
	}
	code, out = spoolHandlerDo(s, s.browserSpoolOpen, caller, spoolOpenRequest())
	if code != http.StatusOK {
		t.Fatalf("open after seal+recover triple: %d %v, want 200", code, out)
	}
}

// TestBrowserSpoolOpenPrunesSealedSlot proves open prunes a writer slot
// whose entry was sealed behind the handlers' back.
func TestBrowserSpoolOpenPrunesSealedSlot(t *testing.T) {
	s, st, caller, m := spoolRaceApp(t)
	if _, err := st.Seal(caller, m.ID, takespool.SealOptions{}); err != nil {
		t.Fatal(err)
	}
	code, out := spoolHandlerDo(s, s.browserSpoolOpen, caller, spoolOpenRequest())
	if code != http.StatusOK {
		t.Fatalf("open with slot on sealed entry: %d %v, want 200 (pruned)", code, out)
	}
	if got := spoolWriterOf(t, s, m.ID); got != "" {
		t.Fatalf("sealed slot after open = %q, want pruned", got)
	}
}

// TestReviewListUnsealNeverReserves: the review list never repairs or
// reserves. Before any load a bad-digest seal still lists as sealed;
// after a load un-seals it, it stays visible as open with no writer
// slot, and only a registered writer's entry is hidden from the panel.
func TestReviewListUnsealNeverReserves(t *testing.T) {
	dir := t.TempDir()
	st, err := takespool.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	closeAfterTest(t, st)
	s := &studioApp{spool: st, spoolDir: dir, spoolWriters: map[string]browserSpoolWriter{}}
	caller := takespool.Caller{Project: "demo-song", Owner: "bob"}
	m, err := st.Create(takespool.Spec{Project: caller.Project, Owner: caller.Owner, Purpose: "voice-take", Revision: "r", SourceRevision: "src", Track: "vocal", Rate: 48000, Channels: 1})
	if err != nil {
		t.Fatal(err)
	}
	timing := capture.Block{EngineEpoch: 3, DeviceEpoch: 2, EngineFrame: 0, DeviceFrame: 0, SampleRate: 48000, Period: 128, Frames: 128, Layout: capture.LayoutMono}
	pcm := make([]byte, 128*4)
	if _, err := st.Append(caller, m.ID, 0, timing, pcm); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Seal(caller, m.ID, takespool.SealOptions{}); err != nil {
		t.Fatal(err)
	}
	sealPath := filepath.Join(dir, m.ID, "seal.json")
	raw, err := os.ReadFile(sealPath)
	if err != nil {
		t.Fatal(err)
	}
	var rec map[string]any
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatal(err)
	}
	digest, _ := rec["digest"].(string)
	if len(digest) < 2 {
		t.Fatalf("seal digest %q", digest)
	}
	rec["digest"] = "00" + digest[2:]
	raw, _ = json.Marshal(rec)
	if err := os.WriteFile(sealPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	// Before any load the non-repairing listing still shows the sealed
	// summary: listing alone never verifies the seal digest.
	entries := s.browserReviewEntriesForOwner("bob")
	if len(entries) != 1 {
		t.Fatalf("review list shows %d entries, want 1: %+v", len(entries), entries)
	}
	if !entries[0].Sealed || entries[0].State != "sealed" {
		t.Fatalf("review entry before load: state=%q sealed=%v, want sealed (listing must not repair)", entries[0].State, entries[0].Sealed)
	}
	// A load discovers the bad digest and un-seals the summary; the
	// entry must stay visible in the panel as open.
	if _, err := st.OpenSealed(caller, m.ID); err == nil {
		t.Fatal("OpenSealed on a bad-digest seal succeeded, want error")
	}
	entries = s.browserReviewEntriesForOwner("bob")
	if len(entries) != 1 {
		t.Fatalf("review list after un-seal shows %d entries, want 1 (un-sealed entry must stay visible): %+v", len(entries), entries)
	}
	if entries[0].Sealed || entries[0].State != "open" {
		t.Fatalf("review entry after un-seal: state=%q sealed=%v, want open", entries[0].State, entries[0].Sealed)
	}
	if _, slot := s.spoolWriters[m.ID]; slot {
		t.Fatal("review list left a writer slot for the un-sealed entry")
	}
	// A sealed entry's headroom is 0, so compare against the cap: a
	// reserved full take would leave MaxSpoolPCMBytes minus a whole
	// take's allowance, not merely minus the committed PCM.
	after, err := st.Headroom(caller, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := takespool.MaxSpoolPCMBytes - entries[0].PCMBytes; after.RemainingSpoolPCMBytes != want {
		t.Fatalf("spool headroom after review list = %d, want %d (cap minus committed only; Recover must not reserve)", after.RemainingSpoolPCMBytes, want)
	}
	// Only an entry with a registered writer is hidden from the panel;
	// an abandoned open entry (no writer) stays listed as open.
	m2, err := st.Create(takespool.Spec{Project: caller.Project, Owner: caller.Owner, Purpose: "voice-take", Revision: "r", SourceRevision: "src", Track: "vocal", Rate: 48000, Channels: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Append(caller, m2.ID, 0, timing, pcm); err != nil {
		t.Fatal(err)
	}
	s.spoolMu.Lock()
	s.spoolWriters[m2.ID] = browserSpoolWriter{project: caller.Project, owner: caller.Owner, token: "W"}
	s.spoolMu.Unlock()
	entries = s.browserReviewEntriesForOwner("bob")
	for _, e := range entries {
		if e.ID == m2.ID {
			t.Fatalf("panel list shows writer-registered entry %s; only it may be hidden: %+v", m2.ID, entries)
		}
		if e.ID == m.ID && e.State != "open" {
			t.Fatalf("abandoned un-sealed entry state=%q, want open: %+v", e.State, entries)
		}
	}
}

// TestIdleWritersExpireWhenFull proves Finding 1: writer slots carry
// last activity (open, recover, append); when Create or Reserve would
// refuse spool-full, slots idle past the bound are pruned for every
// owner and their reservations released, the refusal names the idle
// expiry, a fresh slot survives, and a pruned owner who returns
// recovers through the Reserve fit check with a new token.
func TestIdleWritersExpireWhenFull(t *testing.T) {
	oldBound := takespool.SpoolWriterIdleBound
	takespool.SpoolWriterIdleBound = time.Minute
	defer func() { takespool.SpoolWriterIdleBound = oldBound }()
	st, err := takespool.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	closeAfterTest(t, st)
	s := &studioApp{spool: st, spoolWriters: map[string]browserSpoolWriter{}}
	ids := make([]string, 0, 32)
	tokens := map[string]string{}
	for i := 0; i < 32; i++ {
		caller := takespool.Caller{Project: "demo-song", Owner: fmt.Sprintf("editor-%02d", i)}
		code, out := spoolHandlerDo(s, s.browserSpoolOpen, caller, spoolOpenRequest())
		if code != http.StatusOK {
			t.Fatalf("open editor-%02d: %d %v, want 200", i, code, out)
		}
		id, _ := out["id"].(string)
		token, _ := out["writer"].(string)
		if id == "" || token == "" {
			t.Fatalf("open editor-%02d: id=%q writer=%q", i, id, token)
		}
		ids = append(ids, id)
		tokens[id] = token
	}
	freshID := ids[0]
	late := takespool.Caller{Project: "demo-song", Owner: "local-owner"}
	code, out := spoolHandlerDo(s, s.browserSpoolOpen, late, spoolOpenRequest())
	if code != http.StatusConflict {
		t.Fatalf("33rd open on full spool: %d %v, want 409", code, out)
	}
	if msg, _ := out["error"].(string); !strings.Contains(msg, "idle") || !strings.Contains(msg, "expire after") {
		t.Fatalf("spool-full refusal does not name idle expiry: %v", out)
	}
	// Backdate every slot but the first past the bound.
	s.spoolMu.Lock()
	for id, w := range s.spoolWriters {
		if id != freshID {
			w.lastActivity = time.Now().Add(-2 * time.Minute)
			s.spoolWriters[id] = w
		}
	}
	s.spoolMu.Unlock()
	code, out = spoolHandlerDo(s, s.browserSpoolOpen, late, spoolOpenRequest())
	if code != http.StatusOK {
		t.Fatalf("open after idle expiry: %d %v, want 200 (idle slots pruned, Create retried)", code, out)
	}
	if got := spoolWriterOf(t, s, freshID); got != tokens[freshID] {
		t.Fatalf("fresh writer slot = %q, want untouched %q", got, tokens[freshID])
	}
	if got := spoolWriterOf(t, s, ids[1]); got != "" {
		t.Fatalf("idle writer slot still present with token %q, want pruned", got)
	}
	// The pruned owner returns: recover re-runs Reserve's fit check and
	// issues a new token; its old token is no longer the writer.
	returning := takespool.Caller{Project: "demo-song", Owner: "editor-01"}
	code, out = spoolHandlerDo(s, s.browserSpoolRecover, returning, browserSpoolRequest{ID: ids[1]})
	if code != http.StatusOK {
		t.Fatalf("recover of pruned entry: %d %v, want 200", code, out)
	}
	newToken, _ := out["writer"].(string)
	if newToken == "" || newToken == tokens[ids[1]] {
		t.Fatalf("recover issued writer %q, want a fresh token", newToken)
	}
	code, _ = spoolHandlerDo(s, s.browserSpoolAppend, returning, browserSpoolRequest{ID: ids[1], Writer: tokens[ids[1]], Chunks: []browserSpoolChunk{{PCM: ""}}})
	if code == http.StatusOK {
		t.Fatal("append with pruned owner's old token: 200, want refusal")
	}
	// Fill the spool again, backdate one filler slot, and prove the
	// Reserve path (recover) prunes idle slots the same way.
	var fillerID string
	for i := 0; i < 29; i++ {
		caller := takespool.Caller{Project: "demo-song", Owner: fmt.Sprintf("filler-%02d", i)}
		code, out = spoolHandlerDo(s, s.browserSpoolOpen, caller, spoolOpenRequest())
		if code != http.StatusOK {
			t.Fatalf("filler open %02d: %d %v, want 200", i, code, out)
		}
		fillerID, _ = out["id"].(string)
	}
	s.spoolMu.Lock()
	w := s.spoolWriters[fillerID]
	w.lastActivity = time.Now().Add(-2 * time.Minute)
	s.spoolWriters[fillerID] = w
	s.spoolMu.Unlock()
	code, out = spoolHandlerDo(s, s.browserSpoolRecover, takespool.Caller{Project: "demo-song", Owner: "editor-02"}, browserSpoolRequest{ID: ids[2]})
	if code != http.StatusOK {
		t.Fatalf("recover past full spool: %d %v, want 200 (idle slot pruned, Reserve retried)", code, out)
	}
	if got := spoolWriterOf(t, s, fillerID); got != "" {
		t.Fatalf("idle filler slot still present with token %q, want pruned by Reserve retry", got)
	}
}

// Finding 5: listing an unsealed entry after a store reopen builds the
// row from the summary alone. Corrupting the PCM must not shrink the
// listed summary on a second listing (a loading Headroom would verify
// the blocks, find the prefix torn, and refresh the summary to it).
func TestReviewListUnsealedNeverLoadsPCM(t *testing.T) {
	dir := t.TempDir()
	st, err := takespool.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	closeAfterTest(t, st)
	caller := takespool.Caller{Project: "demo-song", Owner: "bob"}
	m, err := st.Create(takespool.Spec{Project: caller.Project, Owner: caller.Owner, Purpose: "voice-take", Revision: "r", SourceRevision: "src", Track: "vocal", Rate: 48000, Channels: 1})
	if err != nil {
		t.Fatal(err)
	}
	timing := capture.Block{EngineEpoch: 3, DeviceEpoch: 2, EngineFrame: 0, DeviceFrame: 0, SampleRate: 48000, Period: 128, Frames: 128, Layout: capture.LayoutMono}
	pcm := make([]byte, 128*4)
	if _, err := st.Append(caller, m.ID, 0, timing, pcm); err != nil {
		t.Fatal(err)
	}
	// The entry stays unsealed (an abandoned open prefix). Reopen the
	// store so nothing is cached, then corrupt the PCM.
	fresh, err := takespool.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	closeAfterTest(t, fresh)
	pcmPath := filepath.Join(dir, m.ID, "pcm.bin")
	raw, err := os.ReadFile(pcmPath)
	if err != nil || len(raw) == 0 {
		t.Fatalf("read pcm: %v (%d bytes)", err, len(raw))
	}
	raw[0] ^= 0xff
	if err := os.WriteFile(pcmPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	s := &studioApp{spool: fresh, spoolDir: dir, spoolWriters: map[string]browserSpoolWriter{}}
	for attempt := 0; attempt < 2; attempt++ {
		entries := s.browserReviewEntriesForOwner("bob")
		if len(entries) != 1 {
			t.Fatalf("attempt %d: panel list shows %d entries, want the abandoned open entry: %+v", attempt, len(entries), entries)
		}
		if entries[0].Sealed || entries[0].State != "open" || entries[0].Blocks != 1 || entries[0].PCMBytes != int64(len(pcm)) {
			t.Fatalf("attempt %d: listed entry=%+v, want open summary with 1 block / %d PCM bytes (listing must not load PCM)", attempt, entries[0], len(pcm))
		}
	}
}

// Finding 7: discarding through the spool route deletes the review
// state, and refuses while a review action is in flight.
func TestBrowserSpoolDiscardDeletesReviewState(t *testing.T) {
	dir := t.TempDir()
	st, err := takespool.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	closeAfterTest(t, st)
	caller := takespool.Caller{Project: "demo-song", Owner: "bob"}
	mkSealed := func() string {
		m, err := st.Create(takespool.Spec{Project: caller.Project, Owner: caller.Owner, Purpose: "transcription", Revision: "r", SourceRevision: "src", Track: "vocal", Rate: 48000, Channels: 1})
		if err != nil {
			t.Fatal(err)
		}
		timing := capture.Block{EngineEpoch: 3, DeviceEpoch: 2, EngineFrame: 0, DeviceFrame: 0, SampleRate: 48000, Period: 128, Frames: 128, Layout: capture.LayoutMono}
		if _, err := st.Append(caller, m.ID, 0, timing, make([]byte, 128*4)); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Seal(caller, m.ID, takespool.SealOptions{}); err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	s := &studioApp{spool: st, spoolDir: dir, spoolWriters: map[string]browserSpoolWriter{},
		reviews: map[string]*browserReviewState{}}
	id := mkSealed()
	s.reviews[id] = &browserReviewState{ID: id, Project: caller.Project, Owner: caller.Owner, Purpose: "transcription", Revision: "r"}
	code, out := spoolHandlerDo(s, s.browserSpoolDiscard, caller, browserSpoolRequest{ID: id})
	if code != http.StatusOK {
		t.Fatalf("spool discard: %d %v, want 200", code, out)
	}
	if _, ok := s.reviews[id]; ok {
		t.Fatalf("review state for discarded entry %s survived the spool discard", id)
	}
	// An in-flight review refuses the spool discard and keeps both the
	// entry and its state for the in-flight action to resolve.
	id2 := mkSealed()
	s.reviews[id2] = &browserReviewState{ID: id2, Project: caller.Project, Owner: caller.Owner, Purpose: "transcription", Revision: "r", InFlight: "analyze"}
	code, out = spoolHandlerDo(s, s.browserSpoolDiscard, caller, browserSpoolRequest{ID: id2})
	if code != http.StatusConflict {
		t.Fatalf("spool discard in-flight: %d %v, want 409 review-in-progress", code, out)
	}
	if _, ok := s.reviews[id2]; !ok {
		t.Fatalf("in-flight review state for %s was deleted by a refused discard", id2)
	}
	if listed, err := st.List(caller); err != nil || len(listed) != 1 || listed[0].ID != id2 {
		t.Fatalf("entry after refused discard: err=%v listed=%+v, want only %s", err, listed, id2)
	}
}
