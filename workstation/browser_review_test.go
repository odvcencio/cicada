package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/host/transcription"
	"m31labs.dev/cicada/project"
)

// fakeReviewCore stands in for the private Tymbal service endpoints the
// capture review route uses: transcription and instrument analysis (which
// publish nothing), the single-edit accepts (/api/source for a reviewed
// transcription, /api/instrument-build for reviewed hits), and /api/undo.
type fakeReviewCore struct {
	mu              sync.Mutex
	transcribe      int
	instrument      int
	sourceCalls     int
	buildCalls      int
	buildTakeID     string
	failTranscribe  bool
	revision        string
	source          string
	history         []fakeReviewHistory
	url             string
	instrumentHits  int
	buildHits       []int
	builtPin        string
	closeAfterApply bool
	closeNoApply    bool
	dropReplies     bool
	failWorkspace   bool
	generation      string
	receipts        map[string]fakeWriteReceipt
	seenIDs         []string
	postBodies      []string
	holdBuild       bool
	holdEntered     chan struct{}
	holdRelease     chan struct{}
	holdOnce        bool
}

// fakeWriteReceipt is the fake core's durable terminal receipt for one
// request_id, per the write contract: a resend replays it (committed)
// instead of applying again, whatever the current revisions are.
type fakeWriteReceipt struct {
	revision        string
	generationAfter string
}

type fakeReviewHistory struct {
	revision string
	source   string
}

func newFakeReviewCore() *fakeReviewCore {
	return &fakeReviewCore{revision: "rev-1", source: "title \"Demo\"\n", generation: "0", receipts: map[string]fakeWriteReceipt{}}
}

func (f *fakeReviewCore) counts() (transcribe, instrument, source, build int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.transcribe, f.instrument, f.sourceCalls, f.buildCalls
}

func (f *fakeReviewCore) resetEdits() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revision, f.source, f.history, f.generation = "rev-1", "title \"Demo\"\n", nil, "0"
	f.buildTakeID = ""
	f.buildHits = nil
	f.builtPin = ""
	f.closeAfterApply = false
	f.closeNoApply = false
	f.dropReplies = false
	f.failWorkspace = false
	f.receipts = map[string]fakeWriteReceipt{}
	f.seenIDs = nil
	f.postBodies = nil
}

// seenRequestIDs returns the request_id of every write POST the fake core
// received on /api/source or /api/instrument-build, in order.
func (f *fakeReviewCore) seenRequestIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.seenIDs...)
}

func (f *fakeReviewCore) postBodyCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.postBodies)
}

// landSeenRequest simulates a slow first commit landing after its reply
// was lost: the seen request_id gets its terminal receipt at rev-2.
func (f *fakeReviewCore) landSeenRequest() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.source = "cicada 2\ntitle \"Demo\"\n"
	f.revision = "rev-2"
	f.sourceCalls++
	f.bumpGenerationLocked()
	if n := len(f.seenIDs); n > 0 && f.seenIDs[n-1] != "" {
		f.receipts[f.seenIDs[n-1]] = fakeWriteReceipt{revision: "rev-2", generationAfter: f.generation}
	}
}

func (f *fakeReviewCore) generationSnapshot() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.generation
}

func (f *fakeReviewCore) bumpGenerationLocked() {
	n, _ := strconv.Atoi(f.generation)
	f.generation = strconv.Itoa(n + 1)
}

func (f *fakeReviewCore) handler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/api/workspace":
		f.mu.Lock()
		fail := f.failWorkspace
		rev, src, gen := f.revision, f.source, f.generation
		f.mu.Unlock()
		if fail {
			http.Error(w, `{"error":"busy"}`, http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(workspace{Revision: rev, SourceRevision: "src-1", Generation: gen, Filename: "main.cicada", Source: src, Valid: true, Project: &project.Project{Title: "Demo", TempoMilli: 120000, Key: project.Key{Scale: "minor"}, Tracks: []project.Track{{ID: "vocal", Kind: "audio"}}, Patterns: []project.Pattern{{ID: "verse", Kind: "acid", Steps: 16}}}})
	case "/api/params":
		_, _ = io.WriteString(w, `{"registry":[],"addresses":[]}`)
	case "/api/transport":
		_, _ = io.WriteString(w, `{"playing":false,"bar":1,"step":1}`)
	case "/api/transcribe":
		_, _ = io.Copy(io.Discard, r.Body)
		f.mu.Lock()
		f.transcribe++
		fail := f.failTranscribe
		f.mu.Unlock()
		if fail {
			http.Error(w, `{"error":"transcription backend unavailable"}`, http.StatusBadGateway)
			return
		}
		_ = json.NewEncoder(w).Encode(transcription.Result{Source: "cicada 2\ntitle \"Demo\"\n", Tempo: 120, Meter: "4/4", Key: "C major"})
	case "/api/instrument-record":
		_, _ = io.Copy(io.Discard, r.Body)
		f.mu.Lock()
		f.instrument++
		n := f.instrumentHits
		f.mu.Unlock()
		if n <= 0 {
			n = 1
		}
		hits := make([]map[string]any, n)
		for i := range hits {
			hits[i] = map[string]any{"input": i, "start": i * 2, "end": i*2 + 2, "rate": 48000, "loudnessDB": -6.0, "peak": 0.5, "pitchHz": 440.0, "confidence": 0.9, "root": 60, "tuneCents": 0.0, "sourceSHA256": strings.Repeat("a", 64)}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sha256": "pack-pin", "kept": n, "manifest": map[string]any{"id": "recorded", "format": "cicada.instrument-pack/1"},
			"hits": hits,
		})
	case "/api/instrument-state":
		f.mu.Lock()
		sampled := f.builtPin
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"preview": nil, "recording": false, "sampled": sampled, "modeled": ""})
	case "/api/source", "/api/instrument-build":
		raw, _ := io.ReadAll(r.Body)
		var body struct {
			Revision       string `json:"revision"`
			SourceRevision string `json:"source_revision"`
			RequestID      string `json:"request_id"`
			Generation     string `json:"generation"`
			Source         string `json:"source"`
			TakeID         string `json:"takeId"`
			Hits           []int  `json:"hits"`
		}
		_ = json.Unmarshal(raw, &body)
		f.mu.Lock()
		f.seenIDs = append(f.seenIDs, body.RequestID)
		f.postBodies = append(f.postBodies, string(raw))
		if f.closeNoApply {
			f.mu.Unlock()
			hijackClose(w)
			return
		}
		if rec, ok := f.receipts[body.RequestID]; body.RequestID != "" && ok {
			dropAll := f.dropReplies
			f.mu.Unlock()
			if dropAll {
				hijackClose(w)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"outcome": "committed", "replayed": true, "written": false, "request_id": body.RequestID, "revision": rec.revision, "revision_after": rec.revision, "generation_after": rec.generationAfter})
			return
		}
		if body.Revision != f.revision {
			cur := f.revision
			f.mu.Unlock()
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "stale revision", "code": "revision_mismatch", "outcome": "refused", "revision": cur})
			return
		}
		f.history = append(f.history, fakeReviewHistory{revision: f.revision, source: f.source})
		if r.URL.Path == "/api/source" {
			f.sourceCalls++
			f.source = body.Source
		} else {
			f.buildCalls++
			f.buildTakeID = body.TakeID
			f.buildHits = append([]int(nil), body.Hits...)
			f.builtPin = "built-pin-0123456789abcdef"
			f.source += "\nsampler recorded {\n  pack = \"assets/recorded/recorded-built-pin-0123456789abcdef/manifest.json\"\n  sha256 = \"built-pin-0123456789abcdef\"\n}\n"
		}
		f.revision = "rev-2"
		f.bumpGenerationLocked()
		if body.RequestID != "" {
			if f.receipts == nil {
				f.receipts = map[string]fakeWriteReceipt{}
			}
			f.receipts[body.RequestID] = fakeWriteReceipt{revision: "rev-2", generationAfter: f.generation}
		}
		dropConn := f.closeAfterApply || f.dropReplies
		hold := f.holdBuild && r.URL.Path == "/api/instrument-build" && !f.holdOnce
		var entered, release chan struct{}
		if hold {
			f.holdOnce = true
			entered, release = f.holdEntered, f.holdRelease
		}
		f.mu.Unlock()
		if hold {
			close(entered)
			<-release
			hijackClose(w)
			return
		}
		if dropConn {
			hijackClose(w)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"outcome": "committed", "request_id": body.RequestID, "revision": "rev-2", "revision_after": "rev-2", "generation_after": f.generationSnapshot()})
	case "/api/undo":
		var body struct {
			Revision string `json:"revision"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.history) == 0 {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "nothing to undo"})
			return
		}
		prev := f.history[len(f.history)-1]
		f.history = f.history[:len(f.history)-1]
		f.source, f.revision = prev.source, "rev-undo"
		f.bumpGenerationLocked()
		_ = json.NewEncoder(w).Encode(map[string]string{"revision": "rev-undo"})
	default:
		if strings.HasPrefix(r.URL.Path, "/api/write-receipts/") {
			id := strings.TrimPrefix(r.URL.Path, "/api/write-receipts/")
			f.mu.Lock()
			rec, ok := f.receipts[id]
			f.mu.Unlock()
			if !ok {
				_ = json.NewEncoder(w).Encode(map[string]any{"outcome": "unknown", "request_id": id})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"outcome": "committed", "request_id": id, "revision": rec.revision, "revision_after": rec.revision, "generation_after": rec.generationAfter, "replayed": true})
			return
		}
		http.NotFound(w, r)
	}
}

func (f *fakeReviewCore) snapshot() (revision, source, buildTakeID string, history int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.revision, f.source, f.buildTakeID, len(f.history)
}

func hijackClose(w http.ResponseWriter) {
	if hj, ok := w.(http.Hijacker); ok {
		if conn, _, err := hj.Hijack(); err == nil {
			_ = conn.Close()
		}
	}
}

func (f *fakeReviewCore) buildHitsSnapshot() ([]int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.buildHits...), f.buildCalls
}

func reviewSetupAt(t *testing.T, core *fakeReviewCore, stateDir string) (string, *http.Client, string) {
	t.Helper()
	t.Setenv("CICADA_BACKEND_TOKEN", "child-secret")
	audio := httptest.NewServer(http.HandlerFunc(core.handler))
	core.url = audio.URL
	t.Cleanup(audio.Close)
	b, err := newBackend(audio.URL)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := newConfiguredApp(b, workspaceOptions{StateDir: stateDir, LocalBootstrap: true})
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
	return app.URL, owner, csrf
}

func reviewPost(t *testing.T, client *http.Client, base, csrf string, payload map[string]any) (int, map[string]any, string) {
	t.Helper()
	return browserSpoolPost(t, client, base, "review", csrf, base, payload)
}

func reviewSetup(t *testing.T, core *fakeReviewCore) (string, *http.Client, string) {
	t.Helper()
	return reviewSetupAt(t, core, t.TempDir())
}

func reviewPayload(id, action, purpose string) map[string]any {
	return map[string]any{
		"schema": "cicada.capture-review.v1", "project": browserSpoolProject,
		"id": id, "action": action, "purpose": purpose,
		"revision": "rev-1", "sourceRevision": "src-1", "acceptGaps": true,
	}
}

// reviewSealedEntry seals an entry with inter-block gaps but no final gap
// (a final gap seals incomplete in the spool, and incomplete entries stay
// unanalyzable), so it can go through analyze/audition/accept.
func reviewSealedEntry(t *testing.T, client *http.Client, base, csrf, purpose string) string {
	t.Helper()
	status, out, body := browserSpoolPost(t, client, base, "open", csrf, base, map[string]any{
		"schema": "cicada.capture-spool.v1", "project": browserSpoolProject,
		"purpose": purpose, "revision": "rev-1", "sourceRevision": "src-1",
		"track": "vocal", "scene": "verse", "rate": 48000, "channels": 1,
	})
	browserSpoolWantStatus(t, "review open", status, http.StatusOK, body)
	id, _ := out["id"].(string)
	writer, _ := out["writer"].(string)
	common := func() map[string]any {
		return map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id, "writer": writer}
	}
	payload := common()
	payload["chunks"] = []any{browserSpoolChunkForTest(4, 0, 100, 0.25), browserSpoolChunkForTest(2, 10, 200, -0.5)}
	status, _, body = browserSpoolPost(t, client, base, "append", csrf, base, payload)
	browserSpoolWantStatus(t, "review append 1", status, http.StatusOK, body)
	payload = common()
	payload["sequence"] = 2
	payload["chunks"] = []any{browserSpoolChunkForTest(3, 5, 300, 0.5)}
	status, _, body = browserSpoolPost(t, client, base, "append", csrf, base, payload)
	browserSpoolWantStatus(t, "review append 2", status, http.StatusOK, body)
	status, _, body = browserSpoolPost(t, client, base, "seal", csrf, base, common())
	browserSpoolWantStatus(t, "review seal", status, http.StatusOK, body)
	return id
}

func TestBrowserReview(t *testing.T) {
	core := newFakeReviewCore()
	base, owner, csrf := reviewSetup(t, core)
	id := reviewSealedEntry(t, owner, base, csrf, "transcription")

	// Swapped purpose and stale revision are refused before any analysis,
	// and a recording with gaps needs explicit acceptance of those gaps.
	payload := reviewPayload(id, "analyze", "instrument")
	status, out, body := reviewPost(t, owner, base, csrf, payload)
	browserSpoolWantStatus(t, "swapped purpose", status, http.StatusForbidden, body)
	if out["stopReason"] != "purpose" {
		t.Fatalf("swapped purpose stopReason=%v, want purpose: %s", out["stopReason"], body)
	}
	payload = reviewPayload(id, "analyze", "transcription")
	payload["revision"] = "rev-9"
	status, out, body = reviewPost(t, owner, base, csrf, payload)
	browserSpoolWantStatus(t, "stale revision", status, http.StatusConflict, body)
	if out["stopReason"] != "stale-revision" {
		t.Fatalf("stale revision stopReason=%v, want stale-revision: %s", out["stopReason"], body)
	}
	payload = reviewPayload(id, "analyze", "transcription")
	payload["acceptGaps"] = false
	status, out, body = reviewPost(t, owner, base, csrf, payload)
	browserSpoolWantStatus(t, "gaps unaccepted", status, http.StatusConflict, body)
	if out["stopReason"] != "gaps-unaccepted" {
		t.Fatalf("gaps stopReason=%v, want gaps-unaccepted: %s", out["stopReason"], body)
	}
	if transcribe, _, _, _ := core.counts(); transcribe != 0 {
		t.Fatalf("backend transcribe calls=%d, want 0 before acceptance", transcribe)
	}

	// A failed analysis names the failure and stays retryable; nothing is
	// accepted yet.
	core.mu.Lock()
	core.failTranscribe = true
	core.mu.Unlock()
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(id, "analyze", "transcription"))
	browserSpoolWantStatus(t, "analysis failure", status, http.StatusBadGateway, body)
	if out["stopReason"] != "analysis-failed" {
		t.Fatalf("analysis failure stopReason=%v, want analysis-failed: %s", out["stopReason"], body)
	}
	core.mu.Lock()
	core.failTranscribe = false
	core.mu.Unlock()

	// Retry analyzes once and returns a bounded waveform plus an
	// expiry-free reviewed state (no expires field anywhere).
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(id, "retry", "transcription"))
	browserSpoolWantStatus(t, "retry analyze", status, http.StatusOK, body)
	if out["state"] != "reviewed" || strings.Contains(body, "expires") {
		t.Fatalf("retry state=%v (expiry-free wanted): %s", out["state"], body)
	}
	if out["frames"] != float64(24) {
		t.Fatalf("review frames=%v, want 24 kept frames: %s", out["frames"], body)
	}
	waveform, _ := out["waveform"].(map[string]any)
	peaks, _ := waveform["peaks"].([]any)
	if len(peaks) == 0 || len(peaks) > 1024 {
		t.Fatalf("waveform peaks=%d, want bounded non-empty", len(peaks))
	}
	if first, _ := peaks[0].(float64); first != 0.25 {
		t.Fatalf("first waveform peak=%v, want 0.25 from the first block", first)
	}
	gaps, _ := out["gaps"].(map[string]any)
	if gaps["gapFrames"] != float64(15) || gaps["incomplete"] != false {
		t.Fatalf("review gaps=%v, want 15 inter-block gap frames, complete", gaps)
	}

	// A duplicate review returns the same reviewed state without calling
	// the backend again.
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(id, "analyze", "transcription"))
	browserSpoolWantStatus(t, "duplicate analyze", status, http.StatusOK, body)
	if out["state"] != "reviewed" {
		t.Fatalf("duplicate analyze state=%v, want reviewed: %s", out["state"], body)
	}
	if transcribe, _, _, _ := core.counts(); transcribe != 2 {
		t.Fatalf("backend transcribe calls=%d, want 2 (failure + retry, duplicate cached)", transcribe)
	}

	// Local audition requires the same gap acceptance and then streams a
	// validated WAV: preroll removed, gaps as silence.
	payload = reviewPayload(id, "audition", "transcription")
	payload["acceptGaps"] = false
	status, _, body = reviewPost(t, owner, base, csrf, payload)
	browserSpoolWantStatus(t, "audition gaps unaccepted", status, http.StatusConflict, body)
	req, err := http.NewRequest(http.MethodPost, base+"/__capture/review", bytes.NewReader(mustJSON(t, reviewPayload(id, "audition", "transcription"))))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", csrf)
	req.Header.Set("Origin", base)
	resp, err := owner.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	wavData, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "audio/wav" {
		t.Fatalf("audition status=%d content-type=%q, want 200 audio/wav", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	audio, err := recording.DecodeWAV(wavData)
	if err != nil {
		t.Fatalf("audition WAV does not decode: %v", err)
	}
	if len(audio.PCM) != 24 || audio.PCM[0] != 0.25 || audio.PCM[4] != 0 || audio.PCM[14] != -0.5 {
		t.Fatalf("audition PCM=%v, want 4 frames, 10-frame silence, then -0.5", audio.PCM[:16])
	}

	// Accept applies the reviewed transcription exactly once; a duplicate
	// accept is refused by name and writes nothing more. Undo then
	// restores the previous score through the core history.
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(id, "accept", "transcription"))
	browserSpoolWantStatus(t, "accept", status, http.StatusOK, body)
	if out["state"] != "accepted" || out["acceptedRevision"] != "rev-2" || out["purged"] != true {
		t.Fatalf("accept state/revision/purged=%v/%v/%v: %s", out["state"], out["acceptedRevision"], out["purged"], body)
	}
	// The sealed entry is purged after a verified accept, so a second
	// accept names not-found and writes nothing more.
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(id, "accept", "transcription"))
	browserSpoolWantStatus(t, "duplicate accept", status, http.StatusNotFound, body)
	if out["stopReason"] != "not-found" {
		t.Fatalf("duplicate accept stopReason=%v, want not-found: %s", out["stopReason"], body)
	}
	if _, _, sourceCalls, _ := core.counts(); sourceCalls != 1 {
		t.Fatalf("core source writes=%d, want exactly 1", sourceCalls)
	}
	undoResp, err := http.Post(coreURL(t, core)+"/api/undo", "application/json", strings.NewReader(`{"revision":"rev-2"}`))
	if err != nil {
		t.Fatal(err)
	}
	undoResp.Body.Close()
	if _, source, _, history := core.snapshot(); source != "title \"Demo\"\n" || history != 0 {
		t.Fatalf("after undo source=%q history=%d, want restored original with empty history", source, history)
	}

	// Instrument review: hits come back reviewed, and accept builds the
	// kept hits through the existing instrument build action exactly once.
	core.resetEdits()
	iid := reviewSealedEntry(t, owner, base, csrf, "instrument")
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(iid, "analyze", "instrument"))
	browserSpoolWantStatus(t, "instrument analyze", status, http.StatusOK, body)
	hits, _ := out["hits"].([]any)
	if len(hits) != 1 || out["pin"] != "pack-pin" {
		t.Fatalf("instrument review hits=%v pin=%v: %s", hits, out["pin"], body)
	}
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(iid, "accept", "instrument"))
	browserSpoolWantStatus(t, "instrument accept", status, http.StatusOK, body)
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(iid, "accept", "instrument"))
	browserSpoolWantStatus(t, "instrument duplicate accept", status, http.StatusNotFound, body)
	if _, _, _, buildCalls := core.counts(); buildCalls != 1 {
		t.Fatalf("instrument build calls=%d, want exactly 1", buildCalls)
	}
	if _, _, takeID, _ := core.snapshot(); takeID != "pack-pin" {
		t.Fatalf("instrument build takeId=%q, want pack-pin", takeID)
	}

	// List shows only this owner's entries for the project, with
	// headroom fields; the accepted instrument entry was purged above.
	// A viewer's list is refused as viewer before any spool access.
	core.resetEdits()
	listID := reviewSealedEntry(t, owner, base, csrf, "transcription")
	status, out, body = reviewPost(t, owner, base, csrf, map[string]any{
		"schema": "cicada.capture-review.v1", "project": browserSpoolProject, "action": "list",
	})
	browserSpoolWantStatus(t, "list", status, http.StatusOK, body)
	entries, _ := out["entries"].([]any)
	found := false
	for _, e := range entries {
		entry, _ := e.(map[string]any)
		if entry["id"] == iid {
			t.Fatalf("list still contains purged accepted entry %s: %s", iid, body)
		}
		if entry["id"] == listID {
			found = true
			if _, ok := entry["remainingSeconds"]; !ok {
				t.Fatalf("listed entry lacks remainingSeconds: %s", body)
			}
		}
	}
	if !found {
		t.Fatalf("list does not contain sealed entry %s: %s", listID, body)
	}
	stranger := browserSpoolClient(t)
	strangerCSRF := browserSpoolPageVisit(t, stranger, base)
	status, out, body = reviewPost(t, stranger, base, strangerCSRF, map[string]any{
		"schema": "cicada.capture-review.v1", "project": browserSpoolProject, "action": "list",
	})
	browserSpoolWantStatus(t, "stranger list", status, http.StatusForbidden, body)
	if out["stopReason"] != "viewer" {
		t.Fatalf("stranger list stopReason=%v, want viewer: %s", out["stopReason"], body)
	}
	status, out, body = reviewPost(t, stranger, base, strangerCSRF, reviewPayload(listID, "analyze", "transcription"))
	browserSpoolWantStatus(t, "stranger analyze", status, http.StatusForbidden, body)
	if out["stopReason"] != "viewer" {
		t.Fatalf("stranger analyze stopReason=%v, want viewer: %s", out["stopReason"], body)
	}

	// Discard is bound by purpose: a swapped purpose keeps the entry, the
	// right purpose deletes it, and later analysis names not-found.
	core.resetEdits()
	did := reviewSealedEntry(t, owner, base, csrf, "transcription")
	payload = reviewPayload(did, "discard", "instrument")
	status, out, body = reviewPost(t, owner, base, csrf, payload)
	browserSpoolWantStatus(t, "discard swapped purpose", status, http.StatusForbidden, body)
	if out["stopReason"] != "purpose" {
		t.Fatalf("discard swapped stopReason=%v, want purpose: %s", out["stopReason"], body)
	}
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(did, "discard", "transcription"))
	browserSpoolWantStatus(t, "discard", status, http.StatusOK, body)
	if out["discarded"] != true {
		t.Fatalf("discard discarded=%v: %s", out["discarded"], body)
	}
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(did, "analyze", "transcription"))
	browserSpoolWantStatus(t, "analyze discarded", status, http.StatusNotFound, body)
	if out["stopReason"] != "not-found" {
		t.Fatalf("analyze discarded stopReason=%v, want not-found: %s", out["stopReason"], body)
	}

	// An entry sealed with a final gap is incomplete (recovered audio): it
	// needs gap acceptance and then stays unanalyzable, reviewable only by
	// discard.
	incID := publishSealedEntry(t, owner, base, csrf, "transcription")
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(incID, "analyze", "transcription"))
	browserSpoolWantStatus(t, "incomplete analyze", status, http.StatusBadGateway, body)
	if !strings.Contains(body, "incomplete") {
		t.Fatalf("incomplete analyze does not name incomplete: %s", body)
	}
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(incID, "discard", "transcription"))
	browserSpoolWantStatus(t, "incomplete discard", status, http.StatusOK, body)
	if out["discarded"] != true {
		t.Fatalf("incomplete discard discarded=%v: %s", out["discarded"], body)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func coreURL(t *testing.T, core *fakeReviewCore) string {
	t.Helper()
	core.mu.Lock()
	defer core.mu.Unlock()
	if core.url == "" {
		t.Fatal("fake review core has no URL")
	}
	return core.url
}

func TestBrowserReviewViewerRefusedEveryAction(t *testing.T) {
	core := newFakeReviewCore()
	base, owner, csrf := reviewSetup(t, core)
	id := reviewSealedEntry(t, owner, base, csrf, "transcription")
	status, _, body := reviewPost(t, owner, base, csrf, reviewPayload(id, "analyze", "transcription"))
	browserSpoolWantStatus(t, "owner analyze", status, http.StatusOK, body)

	viewer := browserSpoolClient(t)
	viewerCSRF := browserSpoolPageVisit(t, viewer, base)
	cases := []map[string]any{
		{"schema": "cicada.capture-review.v1", "project": browserSpoolProject, "action": "list"},
		reviewPayload(id, "analyze", "transcription"),
		reviewPayload(id, "retry", "transcription"),
		reviewPayload(id, "audition", "transcription"),
		reviewPayload(id, "accept", "transcription"),
		reviewPayload(id, "discard", "transcription"),
	}
	for _, payload := range cases {
		status, out, body := reviewPost(t, viewer, base, viewerCSRF, payload)
		browserSpoolWantStatus(t, "viewer "+payload["action"].(string), status, http.StatusForbidden, body)
		if out["stopReason"] != "viewer" {
			t.Fatalf("viewer %s stopReason=%v, want viewer: %s", payload["action"], out["stopReason"], body)
		}
	}
	if _, _, sourceCalls, _ := core.counts(); sourceCalls != 0 {
		t.Fatalf("core source writes=%d, want 0 from viewer actions", sourceCalls)
	}
	// The entry survives every refused viewer action.
	status, out, body := reviewPost(t, owner, base, csrf, map[string]any{
		"schema": "cicada.capture-review.v1", "project": browserSpoolProject, "action": "list",
	})
	browserSpoolWantStatus(t, "owner list after viewer", status, http.StatusOK, body)
	found := false
	for _, e := range out["entries"].([]any) {
		if entry, _ := e.(map[string]any); entry["id"] == id {
			found = true
		}
	}
	if !found {
		t.Fatalf("entry %s gone after viewer actions: %s", id, body)
	}
}

func TestBrowserReviewDiscardWriterActive(t *testing.T) {
	core := newFakeReviewCore()
	base, owner, csrf := reviewSetup(t, core)
	status, out, body := browserSpoolPost(t, owner, base, "open", csrf, base, map[string]any{
		"schema": "cicada.capture-spool.v1", "project": browserSpoolProject,
		"purpose": "transcription", "revision": "rev-1", "sourceRevision": "src-1",
		"track": "vocal", "scene": "verse", "rate": 48000, "channels": 1,
	})
	browserSpoolWantStatus(t, "open live entry", status, http.StatusOK, body)
	id, _ := out["id"].(string)
	writer, _ := out["writer"].(string)
	payload := map[string]any{"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id, "writer": writer,
		"chunks": []any{browserSpoolChunkForTest(4, 0, 100, 0.25)}}
	status, _, body = browserSpoolPost(t, owner, base, "append", csrf, base, payload)
	browserSpoolWantStatus(t, "append live entry", status, http.StatusOK, body)

	// Review discard must refuse a live entry as writer-active and keep it.
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(id, "discard", "transcription"))
	browserSpoolWantStatus(t, "review discard live", status, http.StatusConflict, body)
	if out["stopReason"] != "writer-active" {
		t.Fatalf("review discard live stopReason=%v, want writer-active: %s", out["stopReason"], body)
	}
	// The writer's next append still works: nothing was deleted.
	payload["chunks"] = []any{browserSpoolChunkForTest(2, 10, 200, -0.5)}
	payload["sequence"] = 1
	status, _, body = browserSpoolPost(t, owner, base, "append", csrf, base, payload)
	browserSpoolWantStatus(t, "append after refused discard", status, http.StatusOK, body)

	// The open entry lists as open (never "sealed") with gaps not measured.
	status, out, body = reviewPost(t, owner, base, csrf, map[string]any{
		"schema": "cicada.capture-review.v1", "project": browserSpoolProject, "action": "list",
	})
	browserSpoolWantStatus(t, "list live entry", status, http.StatusOK, body)
	var live map[string]any
	for _, e := range out["entries"].([]any) {
		if entry, _ := e.(map[string]any); entry["id"] == id {
			live = entry
		}
	}
	if live == nil {
		t.Fatalf("live entry %s absent from list: %s", id, body)
	}
	if live["state"] != "open" || live["reviewState"] != "open" || live["sealed"] != false {
		t.Fatalf("live entry listed state/reviewState/sealed=%v/%v/%v, want open/open/false: %s", live["state"], live["reviewState"], live["sealed"], body)
	}
	gaps, _ := live["gaps"].(map[string]any)
	if gaps["measured"] != false {
		t.Fatalf("unanalyzed gaps measured=%v, want false (gapFrames must not report an unmeasured 0): %s", gaps["measured"], body)
	}
	if _, ok := gaps["gapFrames"]; ok {
		t.Fatalf("unanalyzed gaps report gapFrames %v instead of not measured: %s", gaps["gapFrames"], body)
	}

	// Sealed under its writer, review discard now succeeds.
	status, _, body = browserSpoolPost(t, owner, base, "seal", csrf, base, map[string]any{
		"schema": "cicada.capture-spool.v1", "project": browserSpoolProject, "id": id, "writer": writer,
	})
	browserSpoolWantStatus(t, "seal live entry", status, http.StatusOK, body)
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(id, "discard", "transcription"))
	browserSpoolWantStatus(t, "review discard sealed", status, http.StatusOK, body)
	if out["discarded"] != true {
		t.Fatalf("sealed discard discarded=%v: %s", out["discarded"], body)
	}
}

func TestBrowserReviewAcceptUncertain(t *testing.T) {
	core := newFakeReviewCore()
	base, owner, csrf := reviewSetup(t, core)
	id := reviewSealedEntry(t, owner, base, csrf, "transcription")
	status, _, body := reviewPost(t, owner, base, csrf, reviewPayload(id, "analyze", "transcription"))
	browserSpoolWantStatus(t, "analyze", status, http.StatusOK, body)

	// The core applies the edit, then the connection drops before any
	// reply: the identical resend replays the core's receipt, so the
	// accept reports accepted with exactly one core write.
	core.mu.Lock()
	core.closeAfterApply = true
	core.mu.Unlock()
	status, out, body := reviewPost(t, owner, base, csrf, reviewPayload(id, "accept", "transcription"))
	browserSpoolWantStatus(t, "accept replies lost after apply", status, http.StatusOK, body)
	if out["state"] != "accepted" || out["acceptedRevision"] != "rev-2" {
		t.Fatalf("uncertain accept state/revision=%v/%v, want accepted/rev-2 after replayed receipt: %s", out["state"], out["acceptedRevision"], body)
	}
	if _, _, sourceCalls, _ := core.counts(); sourceCalls != 1 {
		t.Fatalf("core source writes=%d, want exactly 1", sourceCalls)
	}

	// A lost reply where the core did NOT apply: accept-uncertain, no
	// claim that the score was unchanged, and the entry stays reviewable.
	core.resetEdits()
	id2 := reviewSealedEntry(t, owner, base, csrf, "transcription")
	status, _, body = reviewPost(t, owner, base, csrf, reviewPayload(id2, "analyze", "transcription"))
	browserSpoolWantStatus(t, "analyze 2", status, http.StatusOK, body)
	core.mu.Lock()
	core.closeNoApply = true
	core.mu.Unlock()
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(id2, "accept", "transcription"))
	browserSpoolWantStatus(t, "accept reply lost without applying", status, http.StatusBadGateway, body)
	if out["stopReason"] != "accept-uncertain" {
		t.Fatalf("lost accept stopReason=%v, want accept-uncertain: %s", out["stopReason"], body)
	}
	if strings.Contains(body, "was not changed") {
		t.Fatalf("uncertain accept claims the score was not changed: %s", body)
	}
	if _, _, sourceCalls, _ := core.counts(); sourceCalls != 1 {
		t.Fatalf("core source writes=%d, want still 1 (nothing applied)", sourceCalls)
	}
	core.mu.Lock()
	core.closeNoApply = false
	core.mu.Unlock()
	// While uncertain, a plain retry settles from the write receipt
	// or resends the identical saved request — never a rebuilt one
	// and never a new request_id. Here the core never applied, so
	// the resend applies exactly once and every POST carries the
	// one saved request_id.
	before := core.seenRequestIDs()
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(id2, "accept", "transcription"))
	browserSpoolWantStatus(t, "retry accept while uncertain resends saved request", status, http.StatusOK, body)
	if out["state"] != "accepted" || out["outcome"] != "committed" {
		t.Fatalf("retry accept state=%v outcome=%v, want accepted/committed: %s", out["state"], out["outcome"], body)
	}
	if _, _, sourceCalls, _ := core.counts(); sourceCalls != 2 {
		t.Fatalf("core source writes=%d after settled retry, want 2 cumulative (the resend applied once)", sourceCalls)
	}
	for _, rid := range core.seenRequestIDs()[len(before):] {
		if rid == "" || rid != before[len(before)-1] {
			t.Fatalf("retry posted request_id %q, want the saved %q", rid, before[len(before)-1])
		}
	}
	// reapply:true is retired: the field no longer exists on the
	// route, so a request carrying it is a decode error.
	payload := reviewPayload(id2, "accept", "transcription")
	payload["reapply"] = true
	status, out, body = reviewPost(t, owner, base, csrf, payload)
	browserSpoolWantStatus(t, "retired reapply field", status, http.StatusBadRequest, body)
	if out["stopReason"] != "invalid" {
		t.Fatalf("reapply request stopReason=%v, want invalid (decoding): %s", out["stopReason"], body)
	}
}

func TestBrowserReviewAcceptPurgesAndRestartRefuses(t *testing.T) {
	core := newFakeReviewCore()
	dir := t.TempDir()
	base, owner, csrf := reviewSetupAt(t, core, dir)
	id := reviewSealedEntry(t, owner, base, csrf, "transcription")
	status, _, body := reviewPost(t, owner, base, csrf, reviewPayload(id, "analyze", "transcription"))
	browserSpoolWantStatus(t, "analyze", status, http.StatusOK, body)
	status, out, body := reviewPost(t, owner, base, csrf, reviewPayload(id, "accept", "transcription"))
	browserSpoolWantStatus(t, "accept", status, http.StatusOK, body)
	if out["purged"] != true {
		t.Fatalf("accept purged=%v, want true: %s", out["purged"], body)
	}
	if _, err := os.Stat(filepath.Join(dir, "capture-spool", id)); !os.IsNotExist(err) {
		t.Fatalf("sealed entry still on disk after accept (stat err=%v)", err)
	}

	// Simulate Undo returning the score to rev-1 and a Studio restart
	// (a fresh app + session over the same spool directory): the purged
	// entry cannot be accepted a second time.
	core.resetEdits()
	base2, owner2, csrf2 := reviewSetupAt(t, core, dir)
	status, out, body = reviewPost(t, owner2, base2, csrf2, reviewPayload(id, "accept", "transcription"))
	if status == http.StatusOK {
		t.Fatalf("second accept after restart succeeded: %s", body)
	}
	if out["stopReason"] != "not-found" {
		t.Fatalf("second accept after restart stopReason=%v, want not-found: %s", out["stopReason"], body)
	}
	_, _, sourceCalls, _ := core.counts()
	if sourceCalls != 1 {
		t.Fatalf("core source writes=%d after restart accept, want 1 cumulative (no new write)", sourceCalls)
	}
	status, out, body = reviewPost(t, owner2, base2, csrf2, map[string]any{
		"schema": "cicada.capture-review.v1", "project": browserSpoolProject, "action": "list",
	})
	browserSpoolWantStatus(t, "list after restart", status, http.StatusOK, body)
	for _, e := range out["entries"].([]any) {
		if entry, _ := e.(map[string]any); entry["id"] == id {
			t.Fatalf("purged entry reappears after restart: %s", body)
		}
	}
}

func TestBrowserReviewInstrumentKeptHits(t *testing.T) {
	core := newFakeReviewCore()
	core.mu.Lock()
	core.instrumentHits = 3
	core.mu.Unlock()
	base, owner, csrf := reviewSetup(t, core)
	id := reviewSealedEntry(t, owner, base, csrf, "instrument")
	status, out, body := reviewPost(t, owner, base, csrf, reviewPayload(id, "analyze", "instrument"))
	browserSpoolWantStatus(t, "instrument analyze", status, http.StatusOK, body)
	if hits, _ := out["hits"].([]any); len(hits) != 3 {
		t.Fatalf("reviewed hits=%d, want 3: %s", len(hits), body)
	}
	// An out-of-range kept-hit index is refused by name before any build.
	bad := reviewPayload(id, "accept", "instrument")
	bad["hits"] = []any{0, 5}
	status, out, body = reviewPost(t, owner, base, csrf, bad)
	browserSpoolWantStatus(t, "accept bad hits", status, http.StatusBadRequest, body)
	if out["stopReason"] != "invalid-hits" {
		t.Fatalf("bad hits stopReason=%v, want invalid-hits: %s", out["stopReason"], body)
	}
	if _, builds := core.buildHitsSnapshot(); builds != 0 {
		t.Fatalf("core builds=%d, want 0 after bad hits", builds)
	}
	// Keeping hits 0 and 2 builds only those hits and reports them.
	payload := reviewPayload(id, "accept", "instrument")
	payload["hits"] = []any{0, 2}
	status, out, body = reviewPost(t, owner, base, csrf, payload)
	browserSpoolWantStatus(t, "instrument accept kept hits", status, http.StatusOK, body)
	kept, _ := out["keptHits"].([]any)
	if len(kept) != 2 || kept[0] != float64(0) || kept[1] != float64(2) {
		t.Fatalf("accept keptHits=%v, want [0 2]: %s", kept, body)
	}
	got, builds := core.buildHitsSnapshot()
	if builds != 1 || len(got) != 2 || got[0] != 0 || got[1] != 2 {
		t.Fatalf("core builds=%d hits=%v, want 1 build of [0 2]", builds, got)
	}
}

func TestBrowserReviewListIsNonRepairing(t *testing.T) {
	core := newFakeReviewCore()
	dir := t.TempDir()
	base, owner, csrf := reviewSetupAt(t, core, dir)
	id := reviewSealedEntry(t, owner, base, csrf, "transcription")
	pcmPath := filepath.Join(dir, "capture-spool", id, "pcm.bin")
	before, err := os.Stat(pcmPath)
	if err != nil {
		t.Fatal(err)
	}
	// Corrupt one PCM byte: a verifying/repairing listing (Recover) would
	// hash the PCM, truncate the prefix or damage the seal; the cheap
	// listing must leave every byte and the seal exactly as they are.
	raw, err := os.ReadFile(pcmPath)
	if err != nil || len(raw) == 0 {
		t.Fatalf("read sealed pcm: %v (%d bytes)", err, len(raw))
	}
	raw[0] ^= 0xff
	if err := os.WriteFile(pcmPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	status, out, body := reviewPost(t, owner, base, csrf, map[string]any{
		"schema": "cicada.capture-review.v1", "project": browserSpoolProject, "action": "list",
	})
	browserSpoolWantStatus(t, "owner list corrupted pcm", status, http.StatusOK, body)
	found := false
	for _, e := range out["entries"].([]any) {
		if entry, _ := e.(map[string]any); entry["id"] == id {
			found = true
		}
	}
	if !found {
		t.Fatalf("cheap list lost entry %s: %s", id, body)
	}
	after, err := os.Stat(pcmPath)
	if err != nil {
		t.Fatal(err)
	}
	if after.Size() != before.Size() {
		t.Fatalf("list changed pcm size %d -> %d (repairing listing)", before.Size(), after.Size())
	}
	if _, err := os.Stat(filepath.Join(dir, "capture-spool", id, "seal.json")); err != nil {
		t.Fatalf("list damaged the seal: %v", err)
	}
	// A viewer's list reads nothing: refused as viewer before spool access.
	viewer := browserSpoolClient(t)
	viewerCSRF := browserSpoolPageVisit(t, viewer, base)
	status, out, body = reviewPost(t, viewer, base, viewerCSRF, map[string]any{
		"schema": "cicada.capture-review.v1", "project": browserSpoolProject, "action": "list",
	})
	browserSpoolWantStatus(t, "viewer list", status, http.StatusForbidden, body)
	if out["stopReason"] != "viewer" {
		t.Fatalf("viewer list stopReason=%v, want viewer: %s", out["stopReason"], body)
	}
}

// TestBackendCommitPathsOutliveShortClientTimeout proves the accept
// commit paths carry their own 120 s client timeout: with the shared
// client timeout squeezed to 20 ms, a core that answers after 250 ms
// still completes both commits instead of timing out at the default.
func TestBackendCommitPathsOutliveShortClientTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		time.Sleep(250 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"request_id": req["request_id"], "outcome": "committed", "revision": "rev-2"})
	}))
	t.Cleanup(srv.Close)
	b, err := newBackend(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	b.client.Timeout = 20 * time.Millisecond
	for _, path := range []string{"/api/source", "/api/instrument-build"} {
		var reply struct {
			Revision string `json:"revision"`
		}
		if err := b.call(context.Background(), http.MethodPost, path, map[string]any{"revision": "rev-1", "source_revision": "src-1", "generation": "0"}, &reply); err != nil {
			t.Fatalf("POST %s with a slow commit: %v, want success under the commit timeout", path, err)
		}
		if reply.Revision != "rev-2" {
			t.Fatalf("POST %s revision=%q, want rev-2", path, reply.Revision)
		}
	}
}

func reviewListEntry(t *testing.T, out map[string]any, id string) map[string]any {
	t.Helper()
	for _, e := range out["entries"].([]any) {
		if entry, _ := e.(map[string]any); entry["id"] == id {
			return entry
		}
	}
	return nil
}

// Finding 1: a lost instrument build must not be counted applied just
// because an unrelated edit moved the workspace revision.
func TestBrowserReviewInstrumentLostBuildUncertain(t *testing.T) {
	core := newFakeReviewCore()
	base, owner, csrf := reviewSetup(t, core)
	id := reviewSealedEntry(t, owner, base, csrf, "instrument")
	status, out, body := reviewPost(t, owner, base, csrf, reviewPayload(id, "analyze", "instrument"))
	browserSpoolWantStatus(t, "analyze", status, http.StatusOK, body)
	core.mu.Lock()
	core.closeNoApply = true    // the build request is lost; nothing is built
	core.revision = "rev-other" // an unrelated edit lands meanwhile
	core.mu.Unlock()
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(id, "accept", "instrument"))
	browserSpoolWantStatus(t, "accept lost build", status, http.StatusBadGateway, body)
	if out["stopReason"] != "accept-uncertain" {
		t.Fatalf("lost build stopReason=%v, want accept-uncertain: %s", out["stopReason"], body)
	}
	if out["purged"] == true {
		t.Fatalf("lost build purged the entry: %s", body)
	}
	if _, builds := core.buildHitsSnapshot(); builds != 0 {
		t.Fatalf("core builds=%d, want 0", builds)
	}
	status, out, body = reviewPost(t, owner, base, csrf, map[string]any{
		"schema": "cicada.capture-review.v1", "project": browserSpoolProject, "action": "list",
	})
	browserSpoolWantStatus(t, "list after lost build", status, http.StatusOK, body)
	entry := reviewListEntry(t, out, id)
	if entry == nil {
		t.Fatalf("entry %s vanished after lost build: %s", id, body)
	}
	if entry["reviewState"] != "accept-uncertain" {
		t.Fatalf("entry reviewState=%v, want accept-uncertain: %s", entry["reviewState"], body)
	}
}

// A lost instrument build reply is never proof, even when the build
// really landed (the workspace shows its pack reference): only a
// committed receipt for the saved request proves an instrument
// accept. While every reply is lost the accept stays uncertain and
// the entry is retained; a retry then settles from the receipt with
// no second build.
func TestBrowserReviewInstrumentLostReplyUncertain(t *testing.T) {
	core := newFakeReviewCore()
	base, owner, csrf := reviewSetup(t, core)
	id := reviewSealedEntry(t, owner, base, csrf, "instrument")
	status, out, body := reviewPost(t, owner, base, csrf, reviewPayload(id, "analyze", "instrument"))
	browserSpoolWantStatus(t, "analyze", status, http.StatusOK, body)
	core.mu.Lock()
	core.dropReplies = true
	core.mu.Unlock()
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(id, "accept", "instrument"))
	browserSpoolWantStatus(t, "accept lost reply after build", status, http.StatusBadGateway, body)
	if out["stopReason"] != "accept-uncertain" || out["purged"] == true {
		t.Fatalf("lost instrument reply stopReason=%v purged=%v, want accept-uncertain/not purged: %s", out["stopReason"], out["purged"], body)
	}
	if _, builds := core.buildHitsSnapshot(); builds != 1 {
		t.Fatalf("core builds=%d, want exactly 1 (the build landed; its reply was lost)", builds)
	}
	status, out, body = reviewPost(t, owner, base, csrf, map[string]any{
		"schema": "cicada.capture-review.v1", "project": browserSpoolProject, "action": "list",
	})
	browserSpoolWantStatus(t, "list after lost instrument reply", status, http.StatusOK, body)
	if entry := reviewListEntry(t, out, id); entry == nil || entry["reviewState"] != "accept-uncertain" {
		t.Fatalf("entry after lost instrument reply=%v, want reviewState accept-uncertain: %s", entry, body)
	}
	core.mu.Lock()
	core.dropReplies = false
	core.mu.Unlock()
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(id, "accept", "instrument"))
	browserSpoolWantStatus(t, "retry settles from receipt", status, http.StatusOK, body)
	if out["state"] != "accepted" || out["outcome"] != "committed" || out["purged"] != true {
		t.Fatalf("retry state/outcome/purged=%v/%v/%v, want accepted/committed/true: %s", out["state"], out["outcome"], out["purged"], body)
	}
	if _, builds := core.buildHitsSnapshot(); builds != 1 {
		t.Fatalf("core builds=%d after receipt settle, want still exactly 1", builds)
	}
}

// Finding 2: an uncertain accept keeps its mark; when the first apply
// lands after the reply was lost, the retry reconciles against the
// workspace, answers accepted and purges without a second core write.
func TestBrowserReviewAcceptUncertainRetryReconciles(t *testing.T) {
	core := newFakeReviewCore()
	base, owner, csrf := reviewSetup(t, core)
	id := reviewSealedEntry(t, owner, base, csrf, "transcription")
	status, out, body := reviewPost(t, owner, base, csrf, reviewPayload(id, "analyze", "transcription"))
	browserSpoolWantStatus(t, "analyze", status, http.StatusOK, body)
	core.mu.Lock()
	core.closeNoApply = true
	core.mu.Unlock()
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(id, "accept", "transcription"))
	browserSpoolWantStatus(t, "accept reply lost", status, http.StatusBadGateway, body)
	if out["stopReason"] != "accept-uncertain" {
		t.Fatalf("lost accept stopReason=%v, want accept-uncertain: %s", out["stopReason"], body)
	}
	status, out, body = reviewPost(t, owner, base, csrf, map[string]any{
		"schema": "cicada.capture-review.v1", "project": browserSpoolProject, "action": "list",
	})
	browserSpoolWantStatus(t, "list after uncertain", status, http.StatusOK, body)
	if entry := reviewListEntry(t, out, id); entry == nil || entry["reviewState"] != "accept-uncertain" {
		t.Fatalf("entry after uncertain=%v, want reviewState accept-uncertain: %s", entry, body)
	}
	// The slow first commit lands after the lost reply, receipt and
	// all (landSeenRequest records the receipt for the saved id).
	core.mu.Lock()
	core.closeNoApply = false
	core.mu.Unlock()
	core.landSeenRequest()
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(id, "accept", "transcription"))
	browserSpoolWantStatus(t, "retry accept reconciles", status, http.StatusOK, body)
	if out["state"] != "accepted" || out["purged"] != true {
		t.Fatalf("retry state/purged=%v/%v, want accepted/true: %s", out["state"], out["purged"], body)
	}
	if _, _, sourceCalls, _ := core.counts(); sourceCalls != 1 {
		t.Fatalf("core source writes=%d, want 1 (only the landed slow commit; the retry settled from its receipt without re-posting)", sourceCalls)
	}
}

// A stale-revision refusal can follow an earlier apply, so its reply
// must never claim the score was not changed.
func TestBrowserReviewAcceptStaleRefusalWording(t *testing.T) {
	core := newFakeReviewCore()
	base, owner, csrf := reviewSetup(t, core)
	id := reviewSealedEntry(t, owner, base, csrf, "transcription")
	status, out, body := reviewPost(t, owner, base, csrf, reviewPayload(id, "analyze", "transcription"))
	browserSpoolWantStatus(t, "analyze", status, http.StatusOK, body)
	core.mu.Lock()
	core.revision = "rev-other"
	core.mu.Unlock()
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(id, "accept", "transcription"))
	browserSpoolWantStatus(t, "accept stale", status, http.StatusConflict, body)
	if out["stopReason"] != "accept-refused" {
		t.Fatalf("stale accept stopReason=%v, want accept-refused: %s", out["stopReason"], body)
	}
	if strings.Contains(body, "was not changed") {
		t.Fatalf("stale refusal claims the score was not changed: %s", body)
	}
	if !strings.Contains(body, "rev-1") || !strings.Contains(body, "rev-other") {
		t.Fatalf("stale refusal must name recorded rev-1 and current rev-other: %s", body)
	}
	status, out, body = reviewPost(t, owner, base, csrf, map[string]any{
		"schema": "cicada.capture-review.v1", "project": browserSpoolProject, "action": "list",
	})
	browserSpoolWantStatus(t, "list after stale refusal", status, http.StatusOK, body)
	if entry := reviewListEntry(t, out, id); entry == nil || entry["reviewState"] != "reviewed" {
		t.Fatalf("entry after plain refusal=%v, want reviewState reviewed (no uncertain mark): %s", entry, body)
	}
}

// Finding 3: hits are numbered from 0 in analyze and in accept's hits,
// so an agent keeping hits by the index values analyze showed builds
// exactly those hits.
func TestBrowserReviewInstrumentHitIndexesFromAnalyze(t *testing.T) {
	core := newFakeReviewCore()
	core.mu.Lock()
	core.instrumentHits = 3
	core.mu.Unlock()
	base, owner, csrf := reviewSetup(t, core)
	id := reviewSealedEntry(t, owner, base, csrf, "instrument")
	status, out, body := reviewPost(t, owner, base, csrf, reviewPayload(id, "analyze", "instrument"))
	browserSpoolWantStatus(t, "analyze", status, http.StatusOK, body)
	hits, _ := out["hits"].([]any)
	if len(hits) != 3 {
		t.Fatalf("reviewed hits=%d, want 3: %s", len(hits), body)
	}
	indexes := make([]int, len(hits))
	for i, h := range hits {
		hit, _ := h.(map[string]any)
		idx, _ := hit["index"].(float64)
		indexes[i] = int(idx)
	}
	if indexes[0] != 0 || indexes[1] != 1 || indexes[2] != 2 {
		t.Fatalf("analyze hit indexes=%v, want 0-based [0 1 2]: %s", indexes, body)
	}
	payload := reviewPayload(id, "accept", "instrument")
	payload["hits"] = []any{indexes[0], indexes[2]}
	status, out, body = reviewPost(t, owner, base, csrf, payload)
	browserSpoolWantStatus(t, "accept by analyze indexes", status, http.StatusOK, body)
	got, builds := core.buildHitsSnapshot()
	if builds != 1 || len(got) != 2 || got[0] != 0 || got[1] != 2 {
		t.Fatalf("core builds=%d hits=%v, want 1 build of [0 2]", builds, got)
	}
}

// Finding 6: the list action filters by the project it names.
func TestBrowserReviewListProjectFilter(t *testing.T) {
	core := newFakeReviewCore()
	base, owner, csrf := reviewSetup(t, core)
	id := reviewSealedEntry(t, owner, base, csrf, "transcription")
	status, out, body := reviewPost(t, owner, base, csrf, map[string]any{
		"schema": "cicada.capture-review.v1", "project": browserSpoolProject, "action": "list",
	})
	browserSpoolWantStatus(t, "list own project", status, http.StatusOK, body)
	if reviewListEntry(t, out, id) == nil {
		t.Fatalf("entry %s missing from its own project list: %s", id, body)
	}
	status, out, body = reviewPost(t, owner, base, csrf, map[string]any{
		"schema": "cicada.capture-review.v1", "project": "other-song", "action": "list",
	})
	browserSpoolWantStatus(t, "list other project", status, http.StatusOK, body)
	if entry := reviewListEntry(t, out, id); entry != nil {
		t.Fatalf("entry %s leaked into other-song list: %s", id, body)
	}
}

// reviewListVia is a small helper for the CW-17d regression tests.
func reviewListVia(t *testing.T, owner *http.Client, base, csrf string) map[string]any {
	t.Helper()
	status, out, body := reviewPost(t, owner, base, csrf, map[string]any{"schema": "cicada.capture-review.v1", "project": browserSpoolProject, "action": "list"})
	browserSpoolWantStatus(t, "list", status, http.StatusOK, body)
	return out
}

// CW-17d P4: an earlier default-named recorded instrument in the score
// is not proof this instrument accept was applied. A plain stale
// refusal (first attempt, not uncertain) names both revisions, sets no
// uncertain mark, and retains the entry.
func TestBrowserReviewInstrumentStaleWithPriorRecordedRef(t *testing.T) {
	core := newFakeReviewCore()
	base, owner, csrf := reviewSetup(t, core)
	id := reviewSealedEntry(t, owner, base, csrf, "instrument")
	status, _, body := reviewPost(t, owner, base, csrf, reviewPayload(id, "analyze", "instrument"))
	browserSpoolWantStatus(t, "analyze", status, http.StatusOK, body)
	core.mu.Lock()
	core.source += "\nsampler recorded {\n  pack = \"assets/recorded/recorded-oldpin0123456789ab/manifest.json\"\n}\n"
	core.revision = "rev-other"
	core.mu.Unlock()
	status, out, body := reviewPost(t, owner, base, csrf, reviewPayload(id, "accept", "instrument"))
	browserSpoolWantStatus(t, "accept stale with prior ref", status, http.StatusConflict, body)
	if out["stopReason"] != "accept-refused" || out["purged"] == true {
		t.Fatalf("P4 stopReason=%v purged=%v, want accept-refused/not purged: %s", out["stopReason"], out["purged"], body)
	}
	if strings.Contains(body, "was not changed") {
		t.Fatalf("P4 refusal must not say the score was not changed: %s", body)
	}
	if !strings.Contains(body, "rev-1") || !strings.Contains(body, "rev-other") {
		t.Fatalf("P4 refusal must name recorded rev-1 and current rev-other: %s", body)
	}
	if _, builds := core.buildHitsSnapshot(); builds != 0 {
		t.Fatalf("P4 builds=%d, want 0", builds)
	}
	entry := reviewListEntry(t, reviewListVia(t, owner, base, csrf), id)
	if entry == nil || entry["reviewState"] != "reviewed" {
		t.Fatalf("P4 entry=%v, want still listed as reviewed (no uncertain mark)", entry)
	}
}

// CW-17d P5: two instrument takes at the same revision. Accepting the
// second moves the revision; accepting the first is a plain refusal,
// never a false accepted/purged from the second take's asset reference.
func TestBrowserReviewInstrumentTwoTakesSecondFalseAccept(t *testing.T) {
	core := newFakeReviewCore()
	base, owner, csrf := reviewSetup(t, core)
	e1 := reviewSealedEntry(t, owner, base, csrf, "instrument")
	e2 := reviewSealedEntry(t, owner, base, csrf, "instrument")
	for _, id := range []string{e1, e2} {
		status, _, body := reviewPost(t, owner, base, csrf, reviewPayload(id, "analyze", "instrument"))
		browserSpoolWantStatus(t, "analyze", status, http.StatusOK, body)
	}
	status, out, body := reviewPost(t, owner, base, csrf, reviewPayload(e2, "accept", "instrument"))
	browserSpoolWantStatus(t, "accept E2", status, http.StatusOK, body)
	if out["state"] != "accepted" {
		t.Fatalf("P5 accept E2 state=%v, want accepted: %s", out["state"], body)
	}
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(e1, "accept", "instrument"))
	browserSpoolWantStatus(t, "accept E1 stale", status, http.StatusConflict, body)
	if out["stopReason"] != "accept-refused" || out["purged"] == true {
		t.Fatalf("P5 accept E1 stopReason=%v purged=%v, want accept-refused/not purged: %s", out["stopReason"], out["purged"], body)
	}
	if _, builds := core.buildHitsSnapshot(); builds != 1 {
		t.Fatalf("P5 builds=%d, want 1 (only E2 built)", builds)
	}
	entry := reviewListEntry(t, reviewListVia(t, owner, base, csrf), e1)
	if entry == nil || entry["reviewState"] != "reviewed" {
		t.Fatalf("P5 E1 entry=%v, want still listed as reviewed", entry)
	}
}

// CW-17d P6: instrument-state (an earlier sampled pack, no preview) is
// not proof this accept was applied.
func TestBrowserReviewInstrumentStateOnlyNotProof(t *testing.T) {
	core := newFakeReviewCore()
	base, owner, csrf := reviewSetup(t, core)
	id := reviewSealedEntry(t, owner, base, csrf, "instrument")
	status, _, body := reviewPost(t, owner, base, csrf, reviewPayload(id, "analyze", "instrument"))
	browserSpoolWantStatus(t, "analyze", status, http.StatusOK, body)
	core.mu.Lock()
	core.builtPin = "some-other-pack-pin"
	core.revision = "rev-other"
	core.mu.Unlock()
	status, out, body := reviewPost(t, owner, base, csrf, reviewPayload(id, "accept", "instrument"))
	browserSpoolWantStatus(t, "accept stale with other sampled pack", status, http.StatusConflict, body)
	if out["stopReason"] != "accept-refused" || out["purged"] == true {
		t.Fatalf("P6 stopReason=%v purged=%v, want accept-refused/not purged: %s", out["stopReason"], out["purged"], body)
	}
	if _, builds := core.buildHitsSnapshot(); builds != 0 {
		t.Fatalf("P6 builds=%d, want 0", builds)
	}
	entry := reviewListEntry(t, reviewListVia(t, owner, base, csrf), id)
	if entry == nil || entry["reviewState"] != "reviewed" {
		t.Fatalf("P6 entry=%v, want still listed as reviewed", entry)
	}
}

// CW-17e P7 (receipt design): an uncertain transcription accept that
// applied, then Undo returns the revision to rev-1. The retry settles
// from the matching receipt — the historical acceptance, reported
// without applying again — even though the revision matches again.
func TestBrowserReviewUncertainUndoRetryGated(t *testing.T) {
	core := newFakeReviewCore()
	base, owner, csrf := reviewSetup(t, core)
	id := reviewSealedEntry(t, owner, base, csrf, "transcription")
	status, _, body := reviewPost(t, owner, base, csrf, reviewPayload(id, "analyze", "transcription"))
	browserSpoolWantStatus(t, "analyze", status, http.StatusOK, body)
	core.mu.Lock()
	core.dropReplies = true
	core.mu.Unlock()
	status, out, body := reviewPost(t, owner, base, csrf, reviewPayload(id, "accept", "transcription"))
	browserSpoolWantStatus(t, "accept applied but every reply lost", status, http.StatusBadGateway, body)
	if out["stopReason"] != "accept-uncertain" || out["outcome"] != "unknown" {
		t.Fatalf("P7 first accept stopReason=%v outcome=%v, want accept-uncertain/unknown: %s", out["stopReason"], out["outcome"], body)
	}
	if _, _, sc, _ := core.counts(); sc != 1 {
		t.Fatalf("P7 sourceCalls=%d after first accept, want 1", sc)
	}
	// Undo with content-hash revision semantics: back to rev-1. The
	// core's receipt for the accept survives the Undo (contract).
	core.mu.Lock()
	core.dropReplies = false
	prev := core.history[len(core.history)-1]
	core.history = core.history[:len(core.history)-1]
	core.source, core.revision = prev.source, "rev-1"
	core.bumpGenerationLocked()
	core.mu.Unlock()
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(id, "accept", "transcription"))
	browserSpoolWantStatus(t, "retry after undo settles from receipt", status, http.StatusOK, body)
	if out["state"] != "accepted" || out["outcome"] != "committed" || out["purged"] != true {
		t.Fatalf("P7 retry state/outcome/purged=%v/%v/%v, want accepted/committed/true: %s", out["state"], out["outcome"], out["purged"], body)
	}
	if _, _, sc, _ := core.counts(); sc != 1 {
		t.Fatalf("P7 sourceCalls=%d after receipt settle, want 1 (no double apply after Undo)", sc)
	}
}

// CW-17d P8: the uncertain mark survives a Studio restart (a fresh app
// over the same spool dir). The entry lists accept-uncertain, re-analyze
// keeps the mark, and a retry settles from the saved request's
// receipt, answering accepted with no second post.
func TestBrowserReviewUncertainRestartKeepsMark(t *testing.T) {
	core := newFakeReviewCore()
	dir := t.TempDir()
	base, owner, csrf := reviewSetupAt(t, core, dir)
	id := reviewSealedEntry(t, owner, base, csrf, "transcription")
	status, _, body := reviewPost(t, owner, base, csrf, reviewPayload(id, "analyze", "transcription"))
	browserSpoolWantStatus(t, "analyze", status, http.StatusOK, body)
	core.mu.Lock()
	core.closeNoApply = true
	core.mu.Unlock()
	status, out, _ := reviewPost(t, owner, base, csrf, reviewPayload(id, "accept", "transcription"))
	if out["stopReason"] != "accept-uncertain" {
		t.Fatalf("P8 first accept stopReason=%v, want accept-uncertain", out["stopReason"])
	}
	// The slow first commit lands after the lost reply, receipt and all.
	core.mu.Lock()
	core.closeNoApply = false
	core.mu.Unlock()
	core.landSeenRequest()
	base2, owner2, csrf2 := reviewSetupAt(t, core, dir)
	entry := reviewListEntry(t, reviewListVia(t, owner2, base2, csrf2), id)
	if entry == nil || entry["reviewState"] != "accept-uncertain" {
		t.Fatalf("P8 after restart entry=%v, want reviewState accept-uncertain (mark survived)", entry)
	}
	status, _, body = reviewPost(t, owner2, base2, csrf2, reviewPayload(id, "analyze", "transcription"))
	browserSpoolWantStatus(t, "re-analyze after restart", status, http.StatusOK, body)
	status, out, body = reviewPost(t, owner2, base2, csrf2, reviewPayload(id, "accept", "transcription"))
	browserSpoolWantStatus(t, "accept after restart reconciles", status, http.StatusOK, body)
	if out["state"] != "accepted" || out["purged"] != true {
		t.Fatalf("P8 accept after restart state=%v purged=%v, want accepted/true: %s", out["state"], out["purged"], body)
	}
	if _, _, sc, _ := core.counts(); sc != 1 {
		t.Fatalf("P8 sourceCalls=%d, want 1 (no second post after restart)", sc)
	}
}

// CW-17d P9: a retry re-analysis keeps the accept-uncertain mark.
func TestBrowserReviewUncertainThenRetryKeepsMark(t *testing.T) {
	core := newFakeReviewCore()
	base, owner, csrf := reviewSetup(t, core)
	id := reviewSealedEntry(t, owner, base, csrf, "transcription")
	status, _, body := reviewPost(t, owner, base, csrf, reviewPayload(id, "analyze", "transcription"))
	browserSpoolWantStatus(t, "analyze", status, http.StatusOK, body)
	core.mu.Lock()
	core.closeNoApply = true
	core.mu.Unlock()
	status, out, _ := reviewPost(t, owner, base, csrf, reviewPayload(id, "accept", "transcription"))
	if out["stopReason"] != "accept-uncertain" {
		t.Fatalf("P9 first accept stopReason=%v, want accept-uncertain", out["stopReason"])
	}
	core.mu.Lock()
	core.closeNoApply = false
	core.mu.Unlock()
	before := reviewListEntry(t, reviewListVia(t, owner, base, csrf), id)
	status2, _, body2 := reviewPost(t, owner, base, csrf, reviewPayload(id, "retry", "transcription"))
	browserSpoolWantStatus(t, "retry analysis", status2, http.StatusOK, body2)
	after := reviewListEntry(t, reviewListVia(t, owner, base, csrf), id)
	if before == nil || before["reviewState"] != "accept-uncertain" {
		t.Fatalf("P9 before retry entry=%v, want accept-uncertain", before)
	}
	if after == nil || after["reviewState"] != "accept-uncertain" {
		t.Fatalf("P9 after retry entry=%v, want accept-uncertain (mark kept across retry)", after)
	}
	// The next accept settles the saved request: the core never
	// applied the first attempt, so the identical resend applies
	// exactly once under the one saved request_id.
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(id, "accept", "transcription"))
	browserSpoolWantStatus(t, "accept after retry resends saved request", status, http.StatusOK, body)
	if out["state"] != "accepted" {
		t.Fatalf("P9 accept state=%v, want accepted: %s", out["state"], body)
	}
	if _, _, sc, _ := core.counts(); sc != 1 {
		t.Fatalf("P9 sourceCalls=%d, want 1 (only the settled resend applied)", sc)
	}
	// Discard stays allowed while uncertain, and deletes the entry:
	// a second entry driven uncertain discards cleanly.
	core.resetEdits()
	id2 := reviewSealedEntry(t, owner, base, csrf, "transcription")
	status, _, body = reviewPost(t, owner, base, csrf, reviewPayload(id2, "analyze", "transcription"))
	browserSpoolWantStatus(t, "analyze discard entry", status, http.StatusOK, body)
	core.mu.Lock()
	core.closeNoApply = true
	core.mu.Unlock()
	status, out, _ = reviewPost(t, owner, base, csrf, reviewPayload(id2, "accept", "transcription"))
	if out["stopReason"] != "accept-uncertain" {
		t.Fatalf("P9 second uncertain stopReason=%v, want accept-uncertain", out["stopReason"])
	}
	status, out, body = reviewPost(t, owner, base, csrf, reviewPayload(id2, "discard", "transcription"))
	browserSpoolWantStatus(t, "discard while uncertain", status, http.StatusOK, body)
	if out["discarded"] != true {
		t.Fatalf("P9 discard discarded=%v, want true: %s", out["discarded"], body)
	}
	if entry := reviewListEntry(t, reviewListVia(t, owner, base, csrf), id2); entry != nil {
		t.Fatalf("P9 entry after discard=%v, want gone", entry)
	}
}

// A second writer can save exactly the same transcription. Only the
// receipt for this request can authorize purging the recording.
func TestBrowserReviewIdenticalScoreCannotProveAccept(t *testing.T) {
	core := newFakeReviewCore()
	base, owner, csrf := reviewSetup(t, core)
	id := reviewSealedEntry(t, owner, base, csrf, "transcription")
	status, _, body := reviewPost(t, owner, base, csrf, reviewPayload(id, "analyze", "transcription"))
	browserSpoolWantStatus(t, "analyze", status, http.StatusOK, body)
	core.mu.Lock()
	core.source = "cicada 2\ntitle \"Demo\"\n"
	core.revision = "rev-other"
	core.mu.Unlock()
	status, out, body := reviewPost(t, owner, base, csrf, reviewPayload(id, "accept", "transcription"))
	browserSpoolWantStatus(t, "accept", status, http.StatusConflict, body)
	if out["stopReason"] != "accept-refused" || out["purged"] == true {
		t.Fatalf("unconfirmed accept: %s", body)
	}
}
