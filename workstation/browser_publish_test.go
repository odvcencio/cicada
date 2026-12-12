package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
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
	"m31labs.dev/cicada/workstation/internal/takespool"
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
		"track": body.Track, "scene": body.Scene, "rawFrames": body.Capture.RawFrames,
	}
	if mode == "wrongframes" {
		receipt["rawFrames"] = body.Capture.RawFrames + 1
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
	reply := map[string]any{
		"revision": "rev-2", "source": "title \"Demo\"\n", "take": journalID,
		"captureId": captureID, "captureReceipt": receipt,
	}
	if mode == "noreceipt" {
		delete(reply, "captureReceipt")
	}
	_ = json.NewEncoder(w).Encode(reply)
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
	payload["chunks"] = []any{browserSpoolChunkForTest(128, 0, 100, 0.25), browserSpoolChunkForTest(128, 10, 200, -0.5)}
	status, _, body = browserSpoolPost(t, client, base, "append", csrf, base, payload)
	browserSpoolWantStatus(t, "publish append 1", status, http.StatusOK, body)
	payload = common()
	payload["sequence"] = 2
	payload["chunks"] = []any{browserSpoolChunkForTest(128, 5, 300, 0.5)}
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
	}{{0.25, 128}, {-0.5, 128}, {0.5, 128}} {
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
	if capGot.CaptureID != id || capGot.ID != id || capGot.SampleRate != 48000 || capGot.Channels != 1 || capGot.RawFrames != 405 || !capGot.Incomplete {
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
	}{{0, 0, 512, 0, 128}, {138, 512, 512, 10, 128}, {271, 1024, 512, 5, 128}}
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

// TestBrowserPublishUnverifiedReceipts proves a success reply without a
// receipt, or with a receipt whose rawFrames do not match the sealed entry,
// never purges the spool entry.
func TestBrowserPublishUnverifiedReceipts(t *testing.T) {
	for _, mode := range []string{"noreceipt", "wrongframes"} {
		t.Run(mode, func(t *testing.T) {
			core := &fakePublishCore{mode: mode, journalID: "journal-1"}
			base, owner, csrf, dir := publishSetup(t, core)
			id := publishSealedEntry(t, owner, base, csrf, "voice-take")
			status, out, body := browserSpoolPost(t, owner, base, "publish", csrf, base, publishPayload(id))
			browserSpoolWantStatus(t, "publish unverified", status, http.StatusBadGateway, body)
			if out["stopReason"] != "publish-unverified" {
				t.Fatalf("stopReason = %v, want publish-unverified: %s", out["stopReason"], body)
			}
			if _, err := os.Stat(filepath.Join(dir, "capture-spool", id)); err != nil {
				t.Fatalf("spool entry purged after unverified receipt: %v", err)
			}
		})
	}
}

// TestPublishVerifiedRawFrames unit-tests the receipt contract: a receipt
// is required and its rawFrames must equal the sealed entry's raw frames.
func TestPublishVerifiedRawFrames(t *testing.T) {
	base := coreTakeReply{Take: "journal-1"}
	if publishVerified(base, "cap-1", 405) {
		t.Fatal("reply without receipt verified")
	}
	receipt := &captureReceiptView{CaptureID: "cap-1", JournalID: "journal-1", Status: "committed", RawFrames: 404}
	reply := base
	reply.CaptureReceipt = receipt
	if publishVerified(reply, "cap-1", 405) {
		t.Fatal("rawFrames mismatch verified")
	}
	receipt.RawFrames = 405
	if !publishVerified(reply, "cap-1", 405) {
		t.Fatal("matching receipt did not verify")
	}
}

// TestPublishBodyLengthTooLarge proves the exact body-length computation
// used before streaming detects an import over the core limit.
func TestPublishBodyLengthTooLarge(t *testing.T) {
	manifest := takespoolManifestForTest()
	blocks := make([]takespool.Block, 90000)
	for i := range blocks {
		blocks[i] = takespool.Block{Timing: capture.Block{
			EngineEpoch: 3, DeviceEpoch: 2, EngineFrame: int64(i) * 128,
			DeviceFrame: uint64(i) * 128, SampleRate: 48000, Period: 128,
			Frames: 128, Layout: capture.LayoutStereo, GapFrames: 0,
		}, RawFrame: uint64(i) * 128, Offset: i * 1024, Length: 1024}
	}
	meta := takespool.Metadata{Manifest: manifest, PCMBytes: 64 << 20, RawFrames: 90000 * 128, Blocks: len(blocks)}
	_, _, length, err := publishImportSizes(manifest, meta, blocks)
	if err != nil {
		t.Fatal(err)
	}
	if length <= coreTakeRequestLimit {
		t.Fatalf("body length = %d, want > core limit %d", length, coreTakeRequestLimit)
	}
}

func takespoolManifestForTest() takespool.Manifest {
	return takespool.Manifest{ID: "0123456789abcdef0123456789abcdef", Revision: "rev-1", SourceRevision: "src-1", Track: "vocal", Scene: "verse", Rate: 48000, Channels: 2}
}

// TestPublishImportBodyRoundTrips assembles the streamed body from the
// precomputed head and checks it decodes exactly like the core expects.
func TestPublishImportBodyRoundTrips(t *testing.T) {
	manifest := takespoolManifestForTest()
	blocks := []takespool.Block{{Timing: capture.Block{EngineEpoch: 3, DeviceEpoch: 2, EngineFrame: 100, DeviceFrame: 100, SampleRate: 48000, Period: 128, Frames: 128, Layout: capture.LayoutStereo}, RawFrame: 0, Offset: 0, Length: 1024}}
	meta := takespool.Metadata{Manifest: manifest, PCMBytes: 1024, RawFrames: 128, Blocks: 1, Incomplete: true}
	head, _, length, err := publishImportSizes(manifest, meta, blocks)
	if err != nil {
		t.Fatal(err)
	}
	pcm := make([]byte, 1024)
	body := head + base64.StdEncoding.EncodeToString(pcm) + `"}}`
	if int64(len(body)) != length {
		t.Fatalf("assembled body %d bytes, computed length %d", len(body), length)
	}
	var decoded publishImportBody
	if err := json.Unmarshal([]byte(body), &decoded); err != nil {
		t.Fatalf("body does not decode: %v\n%s", err, body[:200])
	}
	if decoded.Capture.RawFrames != 128 || len(decoded.Capture.Blocks) != 1 || len(decoded.Capture.PCM) != 1024 {
		t.Fatalf("decoded mismatch: %+v", decoded.Capture)
	}
}

// TestBrowserPublishShortBlocks proves a take recorded as 128/72/56/1-frame
// blocks seals and publishes with those exact blocks.
func TestBrowserPublishShortBlocks(t *testing.T) {
	core := &fakePublishCore{mode: "ok", journalID: "journal-short"}
	base, owner, csrf, _ := publishSetup(t, core)
	status, out, body := browserSpoolPost(t, owner, base, "open", csrf, base, map[string]any{
		"schema": "cicada.capture-spool.v1", "project": browserSpoolProject,
		"purpose": "voice-take", "revision": "rev-1", "sourceRevision": "src-1",
		"track": "vocal", "scene": "verse", "rate": 48000, "channels": 1,
	})
	browserSpoolWantStatus(t, "open", status, http.StatusOK, body)
	id, _ := out["id"].(string)
	writer, _ := out["writer"].(string)
	common := func() map[string]any {
		return map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id, "writer": writer}
	}
	payload := common()
	payload["chunks"] = []any{
		browserSpoolChunkForTest(128, 0, 0, 0.25),
		browserSpoolChunkForTest(72, 0, 128, 0.25),
		browserSpoolChunkForTest(56, 0, 200, -0.5),
		browserSpoolChunkForTest(1, 0, 256, 0.5),
	}
	status, _, body = browserSpoolPost(t, owner, base, "append", csrf, base, payload)
	browserSpoolWantStatus(t, "append short blocks", status, http.StatusOK, body)
	payload = common()
	status, out, body = browserSpoolPost(t, owner, base, "seal", csrf, base, payload)
	browserSpoolWantStatus(t, "seal", status, http.StatusOK, body)
	if out["sealed"] != true {
		t.Fatalf("seal ack not sealed: %s", body)
	}
	status, out, body = browserSpoolPost(t, owner, base, "publish", csrf, base, publishPayload(id))
	browserSpoolWantStatus(t, "publish", status, http.StatusOK, body)
	if out["journalId"] != "journal-short" || out["purged"] != true {
		t.Fatalf("publish receipt incomplete: %s", body)
	}
	calls := core.snapshot(t)
	if len(calls) != 1 {
		t.Fatalf("core calls = %d, want 1", len(calls))
	}
	got := calls[0].Body.Capture
	if got.RawFrames != 257 || len(got.Blocks) != 4 {
		t.Fatalf("published capture = rawFrames %d with %d blocks, want 257 with 4", got.RawFrames, len(got.Blocks))
	}
	wantFrames := []int{128, 72, 56, 1}
	for i, block := range got.Blocks {
		if block.Timing.Frames != wantFrames[i] {
			t.Fatalf("published block %d frames = %d, want %d", i, block.Timing.Frames, wantFrames[i])
		}
	}
}

// TestPublishBudgetRealisticShapeStopsAndPublishes proves that with
// the reviewer's realistic block shape (13-digit epochs, nonzero
// latency, stereo 48 kHz) recording stops at the publish-body budget
// by name (limit-publish) before the PCM/frame caps, and the take
// that was recorded publishes within the budget.
func TestPublishBudgetRealisticShapeStopsAndPublishes(t *testing.T) {
	st, err := takespool.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	caller := takespool.Caller{Project: browserSpoolProject, Owner: "alice"}
	webjs := func(frames int, raw uint64) capture.Block {
		return capture.Block{
			EngineEpoch: 1, DeviceEpoch: 1765500000000, EngineFrame: int64(raw), DeviceFrame: raw,
			InputPosition: capture.DevicePosition{Frequency: 48000}, OutputPosition: capture.DevicePosition{Frequency: 48000},
			SampleRate: 48000, Period: 128, Frames: frames, OutputLatencyNano: 21333333,
			Calibration: capture.Calibration{DeviceEpoch: 1765500000000}, Layout: capture.LayoutStereo,
		}
	}
	const n = 300
	template := takespoolManifestForTest()
	var wantBlocks []takespool.Block
	off := 0
	for i := 0; i < n; i++ {
		wantBlocks = append(wantBlocks, takespool.Block{Timing: webjs(128, uint64(i*128)), RawFrame: uint64(i * 128), Offset: off, Length: 1024})
		off += 1024
	}
	_, _, scaledLimit, err := publishImportSizes(template, takespool.Metadata{PCMBytes: int64(off), RawFrames: n * 128, Blocks: n}, wantBlocks)
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.Create(takespool.Spec{
		Project: caller.Project, Owner: caller.Owner, Purpose: "voice-take",
		Revision: template.Revision, SourceRevision: template.SourceRevision,
		Track: template.Track, Scene: template.Scene, Rate: 48000, Channels: 2,
		PublishBodyLimit: scaledLimit,
	})
	if err != nil {
		t.Fatal(err)
	}
	pcm := make([]byte, 1024)
	var stopErr error
	committed := 0
	for seq := uint64(0); ; seq++ {
		if _, err := st.Append(caller, m.ID, seq, webjs(128, seq*128), pcm); err != nil {
			stopErr = err
			break
		}
		committed++
		if committed > n {
			t.Fatalf("appended %d blocks, publish budget never fired", committed)
		}
	}
	status, reason := browserSpoolErrorShape(stopErr)
	if status != http.StatusRequestEntityTooLarge || reason != "limit-publish" {
		t.Fatalf("publish budget refusal = %d %q (err=%v), want 413 limit-publish", status, reason, stopErr)
	}
	if committed >= n {
		t.Fatalf("committed %d blocks, want fewer than %d", committed, n)
	}
	md, err := st.Metadata(caller, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if md.PCMBytes >= takespool.MaxPCMBytes || md.RawFrames >= takespool.MaxRawFrames {
		t.Fatalf("publish budget fired only at PCM/frame cap: %+v", md)
	}
	head, err := st.Headroom(caller, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if head.RemainingSeconds != 0 {
		t.Fatalf("headroom after publish stop = %+v, want RemainingSeconds 0", head)
	}
	if _, err := st.Seal(caller, m.ID, takespool.SealOptions{}); err != nil {
		t.Fatal(err)
	}
	sealed, err := st.OpenSealed(caller, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(sealed.Take().Blocks) != committed {
		t.Fatalf("sealed blocks = %d, want committed %d", len(sealed.Take().Blocks), committed)
	}
	_, _, bodyLength, err := publishImportSizes(sealed.Manifest(), sealed.Metadata(), sealed.Blocks())
	if err != nil {
		t.Fatal(err)
	}
	if bodyLength > scaledLimit || bodyLength > coreTakeRequestLimit {
		t.Fatalf("recorded take publish body = %d, want <= budget %d and core limit %d", bodyLength, scaledLimit, coreTakeRequestLimit)
	}
}
