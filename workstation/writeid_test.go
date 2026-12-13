package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeWriteCore is a contract-faithful core for backend write tests: it
// keys applies by request_id, replays a committed receipt on a resend,
// and can drop replies to simulate a lost response.
type fakeWriteCore struct {
	mu        sync.Mutex
	posts     int
	applies   int
	bodies    []string
	receipts  map[string]string
	dropAll   bool
	dropFirst bool
	dropped   bool
}

func (f *fakeWriteCore) handler(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body struct {
		RequestID string `json:"request_id"`
		Revision  string `json:"revision"`
	}
	_ = json.Unmarshal(raw, &body)
	f.mu.Lock()
	f.posts++
	f.bodies = append(f.bodies, string(raw))
	if f.receipts == nil {
		f.receipts = map[string]string{}
	}
	if _, ok := f.receipts[body.RequestID]; ok && body.RequestID != "" {
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"outcome": "committed", "replayed": true, "written": false, "request_id": body.RequestID, "revision": "rev-2", "revision_after": "rev-2", "generation_after": "1"})
		return
	}
	if f.dropAll {
		f.mu.Unlock()
		hijackClose(w)
		return
	}
	f.applies++
	if body.RequestID != "" {
		f.receipts[body.RequestID] = "rev-2"
	}
	drop := f.dropFirst && !f.dropped
	f.dropped = true
	f.mu.Unlock()
	if drop {
		hijackClose(w)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"outcome": "committed", "request_id": body.RequestID, "revision": "rev-2", "revision_after": "rev-2", "generation_after": "1"})
}

func (f *fakeWriteCore) snapshot() (posts, applies int, bodies []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.posts, f.applies, append([]string(nil), f.bodies...)
}

func writeTestBackend(t *testing.T, core *fakeWriteCore) *backend {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(core.handler))
	t.Cleanup(srv.Close)
	b, err := newBackend(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A write missing a precondition never leaves backend.go: no POST reaches
// the core, and the refusal names the missing field.
func TestWriteMissingFieldNeverLeavesBackend(t *testing.T) {
	core := &fakeWriteCore{}
	b := writeTestBackend(t, core)
	var out map[string]any
	err := b.call(context.Background(), http.MethodPost, "/api/intents",
		map[string]any{"revision": "rev-1", "intents": []any{}}, &out)
	if err == nil || !strings.Contains(err.Error(), "source_revision") {
		t.Fatalf("missing source_revision: err=%v, want a refusal naming source_revision", err)
	}
	err = b.call(context.Background(), http.MethodPost, "/api/intents",
		map[string]any{"source_revision": "src-1", "generation": "0", "intents": []any{}}, &out)
	if err == nil || !strings.Contains(err.Error(), "revision") {
		t.Fatalf("missing revision: err=%v, want a refusal naming revision", err)
	}
	if posts, _, _ := core.snapshot(); posts != 0 {
		t.Fatalf("core received %d posts from refused writes, want 0", posts)
	}
}

// A lost reply on an ordinary edit action resends the identical request
// (same request_id, same body); the core replays its receipt instead of
// applying twice.
func TestWriteLostReplyResendsIdenticalRequest(t *testing.T) {
	core := &fakeWriteCore{dropFirst: true}
	b := writeTestBackend(t, core)
	var out struct {
		Outcome  string `json:"outcome"`
		Revision string `json:"revision"`
	}
	err := b.call(context.Background(), http.MethodPost, "/api/intents",
		map[string]any{"version": 1, "revision": "rev-1", "source_revision": "src-1", "generation": "0", "intents": []any{map[string]any{"kind": "togglestep"}}}, &out)
	if err != nil {
		t.Fatalf("write after lost reply: %v", err)
	}
	if out.Outcome != "committed" {
		t.Fatalf("outcome=%q, want committed", out.Outcome)
	}
	posts, applies, bodies := core.snapshot()
	if applies != 1 || posts != 2 {
		t.Fatalf("posts=%d applies=%d, want 2 posts and exactly 1 apply (replay)", posts, applies)
	}
	if bodies[0] != bodies[1] {
		t.Fatalf("resent body differs:\nfirst:  %s\nsecond: %s", bodies[0], bodies[1])
	}
	var sent struct {
		RequestID      string `json:"request_id"`
		SourceRevision string `json:"source_revision"`
		Generation     string `json:"generation"`
	}
	if err := json.Unmarshal([]byte(bodies[0]), &sent); err != nil {
		t.Fatal(err)
	}
	if len(sent.RequestID) != 32 {
		t.Fatalf("request_id %q is not 32 characters", sent.RequestID)
	}
	if sent.SourceRevision != "src-1" || sent.Generation != "0" {
		t.Fatalf("sent preconditions source_revision=%q generation=%q, want src-1/0", sent.SourceRevision, sent.Generation)
	}
}

// When every reply is lost, the write stops after the initial send plus
// three identical resends and reports its outcome as unknown, not
// confirmed yet.
func TestWriteOutcomeUnknownAfterRetries(t *testing.T) {
	core := &fakeWriteCore{dropAll: true}
	b := writeTestBackend(t, core)
	var out map[string]any
	err := b.call(context.Background(), http.MethodPost, "/api/intents",
		map[string]any{"revision": "rev-1", "source_revision": "src-1", "generation": "0", "intents": []any{}}, &out)
	if err == nil {
		t.Fatal("write with all replies lost: want an unknown-outcome error, got success")
	}
	if !strings.Contains(err.Error(), "not confirmed yet") {
		t.Fatalf("unknown-outcome error %q must say the outcome is not confirmed yet", err.Error())
	}
	posts, applies, bodies := core.snapshot()
	if posts != 4 || applies != 0 {
		t.Fatalf("posts=%d applies=%d, want 4 identical attempts and no apply", posts, applies)
	}
	for i := 1; i < len(bodies); i++ {
		if bodies[i] != bodies[0] {
			t.Fatalf("attempt %d body differs from the first: %s vs %s", i+1, bodies[i], bodies[0])
		}
	}
}

// An HTTP 200 reply is no confirmation on its own: with a mismatched
// request_id, or with outcome "unknown", on every attempt, backend.write
// resends the identical body (initial send plus three resends) and then
// reports writeUnknownError — never a false success. The explicitly
// supplied generation "7" is preserved on every send.
func TestWriteUnconfirmed200AfterRetries(t *testing.T) {
	cases := []struct {
		name     string
		mismatch bool
	}{
		{name: "mismatched request_id", mismatch: true},
		{name: "outcome unknown", mismatch: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			oldBackoff := writeRetryBackoff
			writeRetryBackoff = func(int) time.Duration { return 0 }
			t.Cleanup(func() { writeRetryBackoff = oldBackoff })

			var mu sync.Mutex
			var bodies []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				mu.Lock()
				bodies = append(bodies, string(raw))
				mu.Unlock()
				var sent struct {
					RequestID string `json:"request_id"`
				}
				_ = json.Unmarshal(raw, &sent)
				outcome := "unknown"
				responseID := sent.RequestID
				if tc.mismatch {
					outcome = "committed"
					responseID = strings.Repeat("0", 32)
					if sent.RequestID == responseID {
						responseID = strings.Repeat("1", 32)
					}
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"outcome": outcome, "request_id": responseID, "revision": "rev-2", "revision_after": "rev-2", "generation_after": "8"})
			}))
			t.Cleanup(srv.Close)
			b, err := newBackend(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			var out struct {
				Outcome   string `json:"outcome"`
				RequestID string `json:"request_id"`
				Revision  string `json:"revision"`
			}
			err = b.write(context.Background(), "/api/intents",
				map[string]any{"version": 1, "revision": "rev-1", "source_revision": "src-1", "generation": "7", "intents": []any{map[string]any{"kind": "togglestep"}}}, &out)
			if err == nil {
				t.Fatalf("HTTP 200 with %s on every attempt: got success (%+v), want writeUnknownError", tc.name, out)
			}
			var unknown *writeUnknownError
			if !errors.As(err, &unknown) {
				t.Fatalf("HTTP 200 with %s on every attempt: err=%T %v, want *writeUnknownError", tc.name, err, err)
			}
			if unknown.Path != "/api/intents" || len(unknown.RequestID) != 32 {
				t.Fatalf("writeUnknownError path=%q request_id=%q, want /api/intents and a 32-character id", unknown.Path, unknown.RequestID)
			}
			if !strings.Contains(err.Error(), "not confirmed yet") {
				t.Fatalf("unknown-outcome error %q must say the outcome is not confirmed yet", err.Error())
			}
			if out.Outcome != "" || out.RequestID != "" || out.Revision != "" {
				t.Fatalf("unconfirmed write populated success output: %+v, want the zero value", out)
			}
			mu.Lock()
			sentBodies := append([]string(nil), bodies...)
			mu.Unlock()
			if len(sentBodies) != 4 {
				t.Fatalf("posts=%d, want 4 identical sends (initial plus three resends)", len(sentBodies))
			}
			for i, body := range sentBodies {
				if i > 0 && body != sentBodies[0] {
					t.Fatalf("attempt %d body differs from the first:\nfirst:  %s\nthis:   %s", i+1, sentBodies[0], body)
				}
				var sent struct {
					RequestID      string `json:"request_id"`
					Revision       string `json:"revision"`
					SourceRevision string `json:"source_revision"`
					Generation     string `json:"generation"`
				}
				if err := json.Unmarshal([]byte(body), &sent); err != nil {
					t.Fatal(err)
				}
				if sent.RequestID != unknown.RequestID {
					t.Fatalf("attempt %d request_id=%q, want the one logical write id %q", i+1, sent.RequestID, unknown.RequestID)
				}
				if sent.Revision != "rev-1" || sent.SourceRevision != "src-1" {
					t.Fatalf("attempt %d preconditions revision=%q source_revision=%q, want rev-1/src-1", i+1, sent.Revision, sent.SourceRevision)
				}
				if sent.Generation != "7" {
					t.Fatalf("attempt %d generation=%q, want explicitly supplied generation 7 preserved: %s", i+1, sent.Generation, body)
				}
			}
		})
	}
}

// postReviewRaw posts one capture-review request without *testing.T, so
// it is safe inside goroutines.
func postReviewRaw(client *http.Client, base, csrf string, payload map[string]any) (int, string, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, "", err
	}
	req, err := http.NewRequest(http.MethodPost, base+"/__capture/review", bytes.NewReader(body))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	req.Header.Set("Origin", base)
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data), nil
}

// CW-17e P11: the accept request is durably saved (accept-pending mark
// and the exact request) before the first POST leaves. A restart while
// that POST is still in flight at the core settles from the matching
// write receipt — no second build, same request_id.
func TestBrowserReviewAcceptRestartWhilePostInFlight(t *testing.T) {
	core := newFakeReviewCore()
	core.mu.Lock()
	core.holdBuild = true
	core.holdEntered = make(chan struct{})
	core.holdRelease = make(chan struct{})
	core.mu.Unlock()
	var releaseOnce sync.Once
	releaseHold := func() { releaseOnce.Do(func() { close(core.holdRelease) }) }
	defer releaseHold()
	dir := t.TempDir()
	base, owner, csrf := reviewSetupAt(t, core, dir)
	id := reviewSealedEntry(t, owner, base, csrf, "instrument")
	status, _, body := reviewPost(t, owner, base, csrf, reviewPayload(id, "analyze", "instrument"))
	browserSpoolWantStatus(t, "analyze", status, http.StatusOK, body)

	type result struct {
		status int
		body   string
		err    error
	}
	first := make(chan result, 1)
	go func() {
		st, b, err := postReviewRaw(owner, base, csrf, reviewPayload(id, "accept", "instrument"))
		first <- result{st, b, err}
	}()
	select {
	case <-core.holdEntered:
	case <-time.After(15 * time.Second):
		t.Fatal("core never received the held instrument-build POST")
	}
	// While the POST is in flight, the pending mark and the saved exact
	// request must already be on disk beside the sealed entry.
	entryDir := filepath.Join(dir, "capture-spool", id)
	if _, err := os.Stat(filepath.Join(entryDir, "accept-pending")); err != nil {
		t.Fatalf("accept-pending mark missing while POST in flight: %v", err)
	}
	saved, err := os.ReadFile(filepath.Join(entryDir, "accept-request.json"))
	if err != nil {
		t.Fatalf("saved accept request missing while POST in flight: %v", err)
	}
	var savedDoc struct {
		RequestID string          `json:"requestId"`
		Purpose   string          `json:"purpose"`
		Body      json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(saved, &savedDoc); err != nil {
		t.Fatalf("decode saved accept request: %v (%s)", err, saved)
	}
	seen := core.seenRequestIDs()
	if len(seen) != 1 || seen[0] == "" || seen[0] != savedDoc.RequestID {
		t.Fatalf("core seen request_ids=%v, saved accept request_id=%q", seen, savedDoc.RequestID)
	}
	var savedBody struct {
		SourceRevision string `json:"source_revision"`
		Generation     string `json:"generation"`
	}
	if err := json.Unmarshal(savedDoc.Body, &savedBody); err != nil {
		t.Fatal(err)
	}
	if savedBody.SourceRevision != "src-1" || savedBody.Generation != "0" {
		t.Fatalf("saved accept body preconditions source_revision=%q generation=%q, want src-1/0", savedBody.SourceRevision, savedBody.Generation)
	}

	// Restart Studio over the same spool dir while the first POST is
	// still held: re-analyze, then accept settles from the receipt.
	base2, owner2, csrf2 := reviewSetupAt(t, core, dir)
	status, _, body = reviewPost(t, owner2, base2, csrf2, reviewPayload(id, "analyze", "instrument"))
	browserSpoolWantStatus(t, "re-analyze after restart", status, http.StatusOK, body)
	status, out, body := reviewPost(t, owner2, base2, csrf2, reviewPayload(id, "accept", "instrument"))
	browserSpoolWantStatus(t, "accept after restart settles from receipt", status, http.StatusOK, body)
	if out["state"] != "accepted" || out["outcome"] != "committed" {
		t.Fatalf("restart accept state=%v outcome=%v, want accepted/committed: %s", out["state"], out["outcome"], body)
	}
	if _, builds := core.buildHitsSnapshot(); builds != 1 {
		t.Fatalf("core builds=%d after restart settle, want exactly 1", builds)
	}

	// Release the held first POST: its reply is lost, the workstation
	// resends the identical request, and the core replays — still one
	// build in total.
	releaseHold()
	select {
	case res := <-first:
		if res.err != nil {
			t.Fatalf("first (pre-restart) accept errored: %v", res.err)
		}
		if res.status != http.StatusOK {
			t.Fatalf("first accept status=%d body=%s, want 200 via replayed receipt", res.status, res.body)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("first accept never finished after the held POST was released")
	}
	if _, builds := core.buildHitsSnapshot(); builds != 1 {
		t.Fatalf("core builds=%d at end, want exactly 1 (no second post applied)", builds)
	}
	for _, rid := range core.seenRequestIDs() {
		if rid != savedDoc.RequestID {
			t.Fatalf("a POST carried request_id %q, want only the saved %q", rid, savedDoc.RequestID)
		}
	}
}

// CW-17e P10: concurrent plain accepts on one entry produce at most
// one applied build, and every POST that reaches the core carries the
// one saved request_id.
func TestBrowserReviewConcurrentAcceptsSingleBuild(t *testing.T) {
	core := newFakeReviewCore()
	core.mu.Lock()
	core.holdBuild = true
	core.holdEntered = make(chan struct{})
	core.holdRelease = make(chan struct{})
	core.mu.Unlock()
	var releaseOnce sync.Once
	releaseHold := func() { releaseOnce.Do(func() { close(core.holdRelease) }) }
	defer releaseHold()
	base, owner, csrf := reviewSetup(t, core)
	id := reviewSealedEntry(t, owner, base, csrf, "instrument")
	status, _, body := reviewPost(t, owner, base, csrf, reviewPayload(id, "analyze", "instrument"))
	browserSpoolWantStatus(t, "analyze", status, http.StatusOK, body)

	const accepts = 8
	results := make(chan string, accepts)
	var wg sync.WaitGroup
	for i := 0; i < accepts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, b, err := postReviewRaw(owner, base, csrf, reviewPayload(id, "accept", "instrument"))
			if err != nil {
				results <- "err:" + err.Error()
				return
			}
			results <- strings.Repeat("", 0) + b + "|" + string(rune('0'+st/100))
		}()
	}
	select {
	case <-core.holdEntered:
	case <-time.After(15 * time.Second):
		t.Fatal("core never received the held build POST")
	}
	releaseHold()
	wg.Wait()
	close(results)
	accepted := 0
	for r := range results {
		if strings.Contains(r, `"accepted":true`) || strings.Contains(r, `"state":"accepted"`) {
			accepted++
		}
	}
	if accepted != 1 {
		t.Fatalf("accepted replies=%d, want exactly 1", accepted)
	}
	if _, builds := core.buildHitsSnapshot(); builds != 1 {
		t.Fatalf("core builds=%d, want exactly 1 under concurrent accepts", builds)
	}
	ids := core.seenRequestIDs()
	for _, rid := range ids[1:] {
		if rid != ids[0] {
			t.Fatalf("concurrent accepts posted more than one request_id: %v", ids)
		}
	}
}

func TestWriteReceiptMatchesSavedRequest(t *testing.T) {
	id := strings.Repeat("d", 32)
	for _, echo := range []string{id, "", strings.Repeat("e", 32)} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{"request_id": id, "outcome": "committed", "receipt": map[string]any{"outcome": "committed", "request_id": echo, "revision_after": "rev-2"}})
		}))
		b, err := newBackend(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		rec, err := b.writeReceipt(context.Background(), id)
		srv.Close()
		if echo == id {
			if err != nil || !rec.committed() || rec.acceptedRevision() != "rev-2" {
				t.Fatalf("matching receipt: %+v %v", rec, err)
			}
		} else if err == nil || rec.committed() {
			t.Fatalf("accepted mismatched receipt: %+v", rec)
		}
	}
}
