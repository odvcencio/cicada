package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/project"
)

// fakePublishCore stands in for the core's POST /api/takes import. It records
// every request (auth, source header, decoded import) and answers like the
// CW-11 core: a committed receipt on success, a retained 409 on conflict.
type fakePublishCore struct {
	mu        sync.Mutex
	calls     []publishCallRecord
	mode      string // "ok", "conflict"
	dropFirst bool
	journalID string
	violation string
	wantPCM   []byte
}

type publishCallRecord struct {
	Authorization string
	SourceHeader  string
	Body          publishImportBody
}

type publishImportBody struct {
	Action         string `json:"action"`
	Revision       string `json:"revision"`
	SourceRevision string `json:"source_revision"`
	Track          string `json:"track"`
	Scene          string `json:"scene"`
	Capture        struct {
		CaptureID  string `json:"captureId"`
		ID         string `json:"id"`
		SampleRate int    `json:"sampleRate"`
		Channels   int    `json:"channels"`
		RawFrames  uint64 `json:"rawFrames"`
		Incomplete bool   `json:"incomplete"`
		Blocks     []struct {
			Timing   capture.Block `json:"timing"`
			RawFrame uint64        `json:"rawFrame"`
			Offset   int           `json:"offset"`
			Length   int           `json:"length"`
		} `json:"blocks"`
		PCM []byte `json:"pcm"`
	} `json:"capture"`
}

func (f *fakePublishCore) handler(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/takes" {
		http.NotFound(w, r)
		return
	}
	data, err := io.ReadAll(r.Body)
	if err != nil {
		f.setViolation("read import body: " + err.Error())
		return
	}
	var body publishImportBody
	if err := json.Unmarshal(data, &body); err != nil {
		f.setViolation("decode import body: " + err.Error())
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.calls = append(f.calls, publishCallRecord{Authorization: r.Header.Get("Authorization"), SourceHeader: r.Header.Get("X-Cicada-Source-Revision"), Body: body})
	callNumber := len(f.calls)
	mode, dropFirst, journalID := f.mode, f.dropFirst, f.journalID
	f.mu.Unlock()

	if dropFirst && callNumber == 1 {
		// The core committed but the reply was lost on the wire.
		hj, ok := w.(http.Hijacker)
		if !ok {
			f.setViolation("server cannot hijack connections")
			return
		}
		conn, _, err := hj.Hijack()
		if err == nil {
			conn.Close()
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	captureID := body.Capture.CaptureID
	if captureID == "" {
		captureID = body.Capture.ID
	}
	receipt := map[string]any{
		"schema": "cicada.capture_receipt.v1", "captureId": captureID, "journalId": journalID,
		"status": "committed", "revision": body.Revision, "sourceRevision": body.SourceRevision,
		"track": body.Track, "scene": body.Scene,
	}
	if mode == "conflict" {
		receipt["status"] = "conflict"
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": "score changed during recording; take retained", "take": journalID,
			"retained": true, "captureId": captureID, "captureReceipt": receipt,
		})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"revision": "rev-2", "source": "title \"Demo\"\n", "take": journalID,
		"captureId": captureID, "captureReceipt": receipt,
	})
}

func (f *fakePublishCore) setViolation(msg string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.violation == "" {
		f.violation = msg
	}
}

func (f *fakePublishCore) snapshot(t *testing.T) []publishCallRecord {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.violation != "" {
		t.Fatalf("core saw a malformed import: %s", f.violation)
	}
	return append([]publishCallRecord(nil), f.calls...)
}

// publishSetup builds the workstation app over a fake core, with a private
// state dir, and returns the bootstrapped owner client and its CSRF token.
func publishSetup(t *testing.T, core *fakePublishCore) (string, *http.Client, string, string) {
	t.Helper()
	t.Setenv("CICADA_BACKEND_TOKEN", "child-secret")
	audio := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/takes":
			core.handler(w, r)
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
	dir := t.TempDir()
	handler, err := newConfiguredApp(b, workspaceOptions{StateDir: dir, LocalBootstrap: true})
	if err != nil {
		t.Fatal(err)
	}
	startup := ""
	if h, ok := handler.(interface{ StartupPath() string }); ok {
		startup = h.StartupPath()
	}
	app := httptest.NewServer(handler)
	t.Cleanup(app.Close)
	owner := browserSpoolClient(t)
	csrf := browserSpoolBootstrap(t, owner, app.URL, startup)
	return app.URL, owner, csrf, dir
}

func publishSealedEntry(t *testing.T, client *http.Client, base, csrf, purpose string) string {
	t.Helper()
	status, out, body := browserSpoolPost(t, client, base, "open", csrf, base, map[string]any{
		"schema": "cicada.capture-spool.v1", "project": browserSpoolProject,
		"purpose": purpose, "revision": "rev-1", "sourceRevision": "src-1",
		"track": "vocal", "scene": "verse", "rate": 48000, "channels": 1,
	})
	browserSpoolWantStatus(t, "publish open", status, http.StatusOK, body)
	id, _ := out["id"].(string)
	writer, _ := out["writer"].(string)
	common := func() map[string]any {
		return map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id, "writer": writer}
	}
	// Batch 1: 4 frames, then a 10-frame gap and 2 frames. Batch 2 (a
	// separate append, sequence 2): a 5-frame gap and 3 frames.
	payload := common()
	payload["chunks"] = []any{browserSpoolChunkForTest(4, 0, 100, 0.25), browserSpoolChunkForTest(2, 10, 200, -0.5)}
	status, _, body = browserSpoolPost(t, client, base, "append", csrf, base, payload)
	browserSpoolWantStatus(t, "publish append 1", status, http.StatusOK, body)
	payload = common()
	payload["sequence"] = 2
	payload["chunks"] = []any{browserSpoolChunkForTest(3, 5, 300, 0.5)}
	status, _, body = browserSpoolPost(t, client, base, "append", csrf, base, payload)
	browserSpoolWantStatus(t, "publish append 2", status, http.StatusOK, body)
	payload = common()
	payload["finalGapFrames"] = 6
	status, out, body = browserSpoolPost(t, client, base, "seal", csrf, base, payload)
	browserSpoolWantStatus(t, "publish seal", status, http.StatusOK, body)
	if out["sealed"] != true {
		t.Fatalf("seal ack not sealed: %s", body)
	}
	return id
}

func publishPayload(id string) map[string]any {
	return map[string]any{
		"schema": "cicada.capture-spool.v1", "project": browserSpoolProject,
		"id": id, "revision": "rev-1", "sourceRevision": "src-1",
	}
}

func expectedPublishPCM() []byte {
	var b bytes.Buffer
	for _, fill := range []struct {
		value  float32
		frames int
	}{{0.25, 4}, {-0.5, 2}, {0.5, 3}} {
		for i := 0; i < fill.frames; i++ {
			var word [4]byte
			binary.LittleEndian.PutUint32(word[:], math.Float32bits(fill.value))
			b.Write(word[:])
		}
	}
	return b.Bytes()
}

func TestBrowserPublishStreamsSealedTake(t *testing.T) {
	core := &fakePublishCore{mode: "ok", journalID: "journal-1"}
	base, owner, csrf, dir := publishSetup(t, core)
	id := publishSealedEntry(t, owner, base, csrf, "voice-take")

	// CSRF protection comes from the session middleware, before the handler.
	status, _, body := browserSpoolPost(t, owner, base, "publish", "", base, publishPayload(id))
	browserSpoolWantStatus(t, "publish without CSRF", status, http.StatusForbidden, body)
	if n := len(core.snapshot(t)); n != 0 {
		t.Fatalf("core called %d times after CSRF refusal, want 0", n)
	}

	status, out, body := browserSpoolPost(t, owner, base, "publish", csrf, base, publishPayload(id))
	browserSpoolWantStatus(t, "publish", status, http.StatusOK, body)
	if out["captureId"] != id || out["journalId"] != "journal-1" || out["take"] != "journal-1" || out["purged"] != true {
		t.Fatalf("publish receipt incomplete: %s", body)
	}
	if receipt, ok := out["captureReceipt"].(map[string]any); !ok || receipt["status"] != "committed" || receipt["journalId"] != "journal-1" {
		t.Fatalf("publish receipt not passed through: %s", body)
	}

	calls := core.snapshot(t)
	if len(calls) != 1 {
		t.Fatalf("core calls = %d, want 1", len(calls))
	}
	call := calls[0]
	if call.Authorization != "Bearer child-secret" {
		t.Fatalf("core authorization = %q, want the child bearer", call.Authorization)
	}
	if call.SourceHeader != "src-1" {
		t.Fatalf("core source header = %q, want src-1", call.SourceHeader)
	}
	got := call.Body
	if got.Action != "import" || got.Revision != "rev-1" || got.SourceRevision != "src-1" || got.Track != "vocal" || got.Scene != "verse" {
		t.Fatalf("import envelope mismatch: %+v", got)
	}
	capGot := got.Capture
	// A sealed final gap marks the take incomplete, exactly as the spool
	// recorded it; the gap itself is part of rawFrames above.
	if capGot.CaptureID != id || capGot.ID != id || capGot.SampleRate != 48000 || capGot.Channels != 1 || capGot.RawFrames != 30 || !capGot.Incomplete {
		t.Fatalf("capture header mismatch: %+v", capGot)
	}
	// Exact byte and gap positions across the two append batches plus the
	// sealed final gap: raw frames include gaps, byte offsets exclude them.
	wantBlocks := []struct {
		rawFrame uint64
		offset   int
		length   int
		gap      uint64
		frames   int
	}{{0, 0, 16, 0, 4}, {14, 16, 8, 10, 2}, {21, 24, 12, 5, 3}}
	if len(capGot.Blocks) != len(wantBlocks) {
		t.Fatalf("blocks = %d, want %d", len(capGot.Blocks), len(wantBlocks))
	}
	for i, want := range wantBlocks {
		block := capGot.Blocks[i]
		if block.RawFrame != want.rawFrame || block.Offset != want.offset || block.Length != want.length || block.Timing.GapFrames != want.gap || block.Timing.Frames != want.frames {
			t.Fatalf("block %d = raw %d off %d len %d gap %d frames %d, want %+v", i, block.RawFrame, block.Offset, block.Length, block.Timing.GapFrames, block.Timing.Frames, want)
		}
	}
	wantPCM := expectedPublishPCM()
	if !bytes.Equal(capGot.PCM, wantPCM) {
		t.Fatalf("pcm mismatch: got %x, want %x", capGot.PCM, wantPCM)
	}
	wantHash := sha256.Sum256(wantPCM)
	if gotHash := sha256.Sum256(capGot.PCM); gotHash != wantHash {
		t.Fatalf("pcm checksum = %s, want %s", hex.EncodeToString(gotHash[:]), hex.EncodeToString(wantHash[:]))
	}

	// Verified success purges the local duplicate.
	if _, err := os.Stat(filepath.Join(dir, "capture-spool", id)); !os.IsNotExist(err) {
		t.Fatalf("sealed spool entry still present after verified publish (stat err = %v)", err)
	}
}

func TestBrowserPublishRefusalsKeepSpool(t *testing.T) {
	core := &fakePublishCore{mode: "ok", journalID: "journal-1"}
	base, owner, csrf, _ := publishSetup(t, core)
	id := publishSealedEntry(t, owner, base, csrf, "voice-take")

	// A non-owner session never reaches the spool or the core.
	stranger := browserSpoolClient(t)
	strangerCSRF := browserSpoolPageVisit(t, stranger, base)
	status, _, body := browserSpoolPost(t, stranger, base, "publish", strangerCSRF, base, publishPayload(id))
	browserSpoolWantStatus(t, "publish non-owner", status, http.StatusForbidden, body)

	// Another project is refused by the spool binding.
	wrong := publishPayload(id)
	wrong["project"] = "other-song"
	status, out, body := browserSpoolPost(t, owner, base, "publish", csrf, base, wrong)
	browserSpoolWantStatus(t, "publish wrong project", status, http.StatusForbidden, body)
	if out["stopReason"] != "forbidden" {
		t.Fatalf("wrong project stopReason = %v: %s", out["stopReason"], body)
	}

	// A stale source set (the pair does not match the sealed manifest) is
	// refused locally; the core is never asked to import against it.
	stale := publishPayload(id)
	stale["sourceRevision"] = "src-old"
	status, out, body = browserSpoolPost(t, owner, base, "publish", csrf, base, stale)
	browserSpoolWantStatus(t, "publish stale source set", status, http.StatusConflict, body)
	if out["stopReason"] != "stale-source-revision" {
		t.Fatalf("stale source stopReason = %v, want stale-source-revision: %s", out["stopReason"], body)
	}
	stale = publishPayload(id)
	stale["revision"] = "rev-old"
	status, out, body = browserSpoolPost(t, owner, base, "publish", csrf, base, stale)
	browserSpoolWantStatus(t, "publish stale revision", status, http.StatusConflict, body)
	if out["stopReason"] != "stale-revision" {
		t.Fatalf("stale revision stopReason = %v, want stale-revision: %s", out["stopReason"], body)
	}

	if n := len(core.snapshot(t)); n != 0 {
		t.Fatalf("core called %d times after local refusals, want 0", n)
	}

	// An analysis-purpose entry is refused by name: only entries opened for
	// publication may publish.
	analysisID := publishSealedEntry(t, owner, base, csrf, "transcription")
	status, out, body = browserSpoolPost(t, owner, base, "publish", csrf, base, publishPayload(analysisID))
	browserSpoolWantStatus(t, "publish analysis purpose", status, http.StatusForbidden, body)
	if out["stopReason"] != "purpose" || !strings.Contains(body, "transcription") {
		t.Fatalf("purpose refusal = %v / %s, want named purpose refusal", out["stopReason"], body)
	}
	if n := len(core.snapshot(t)); n != 0 {
		t.Fatalf("core called %d times after purpose refusal, want 0", n)
	}

	// The publication entry survived every refusal and still publishes.
	status, out, body = browserSpoolPost(t, owner, base, "publish", csrf, base, publishPayload(id))
	browserSpoolWantStatus(t, "publish after refusals", status, http.StatusOK, body)
	if out["journalId"] != "journal-1" {
		t.Fatalf("publish after refusals journalId = %v: %s", out["journalId"], body)
	}
}

func TestBrowserPublishRetryAfterLostReply(t *testing.T) {
	core := &fakePublishCore{mode: "ok", journalID: "journal-1", dropFirst: true}
	base, owner, csrf, dir := publishSetup(t, core)
	id := publishSealedEntry(t, owner, base, csrf, "voice-take")

	status, out, body := browserSpoolPost(t, owner, base, "publish", csrf, base, publishPayload(id))
	browserSpoolWantStatus(t, "publish lost reply", status, http.StatusBadGateway, body)
	if out["stopReason"] != "publish-uncertain" {
		t.Fatalf("lost reply stopReason = %v, want publish-uncertain: %s", out["stopReason"], body)
	}
	if _, err := os.Stat(filepath.Join(dir, "capture-spool", id)); err != nil {
		t.Fatalf("spool purged after uncertain delivery: %v", err)
	}

	// The retry presents the same capture ID, so the core reconciles to the
	// same journal take instead of beginning a second one.
	status, out, body = browserSpoolPost(t, owner, base, "publish", csrf, base, publishPayload(id))
	browserSpoolWantStatus(t, "publish retry", status, http.StatusOK, body)
	if out["journalId"] != "journal-1" || out["purged"] != true {
		t.Fatalf("retry receipt = %s", body)
	}
	calls := core.snapshot(t)
	if len(calls) != 2 {
		t.Fatalf("core calls = %d, want 2 (first + reconciling retry)", len(calls))
	}
	for i, call := range calls {
		if call.Body.Capture.CaptureID != id {
			t.Fatalf("call %d captureId = %q, want the same spool id %q", i, call.Body.Capture.CaptureID, id)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "capture-spool", id)); !os.IsNotExist(err) {
		t.Fatalf("spool still present after reconciled publish (stat err = %v)", err)
	}
}

func TestBrowserPublishRetainedConflict(t *testing.T) {
	core := &fakePublishCore{mode: "conflict", journalID: "journal-9"}
	base, owner, csrf, dir := publishSetup(t, core)
	id := publishSealedEntry(t, owner, base, csrf, "voice-take")

	status, out, body := browserSpoolPost(t, owner, base, "publish", csrf, base, publishPayload(id))
	browserSpoolWantStatus(t, "publish retained conflict", status, http.StatusConflict, body)
	if out["journalId"] != "journal-9" || out["take"] != "journal-9" || out["retained"] != true || out["purged"] == true {
		t.Fatalf("409 receipt must carry the retained journal id without purging: %s", body)
	}
	if _, err := os.Stat(filepath.Join(dir, "capture-spool", id)); err != nil {
		t.Fatalf("spool purged after retained conflict: %v", err)
	}
	// A retained conflict is never resubmitted as a fresh recording by this
	// handler: exactly one core call, under the same capture ID.
	calls := core.snapshot(t)
	if len(calls) != 1 || calls[0].Body.Capture.CaptureID != id {
		t.Fatalf("core calls = %+v, want one call with captureId %q", calls, id)
	}
}
