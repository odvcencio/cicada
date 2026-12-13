package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"m31labs.dev/cicada/edit/editlog"
)

func timeNowUTC() time.Time { return time.Now().UTC() }

// cic24c3Workspace reads the workspace document as a generic map.
func cic24c3Workspace(t *testing.T, handler http.Handler) map[string]any {
	t.Helper()
	resp := studioCall(t, handler, "/api/workspace", nil)
	if resp.Code != http.StatusOK {
		t.Fatalf("workspace: %d %s", resp.Code, resp.Body.String())
	}
	var doc map[string]any
	if err := json.Unmarshal(resp.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

// cic24c3Fields returns the four write preconditions for a fresh logical
// write against the current workspace state.
func cic24c3Fields(t *testing.T, handler http.Handler) map[string]any {
	t.Helper()
	ws := cic24c3Workspace(t, handler)
	gen, _ := ws["generation"].(string)
	if gen == "" {
		gen = "0"
	}
	return map[string]any{
		"request_id":      cic24c1ID(t),
		"revision":        ws["revision"],
		"source_revision": ws["source_revision"],
		"generation":      gen,
	}
}

// cic24c3CallRaw posts without studioCall's precondition filling, so
// missing-field refusals stay missing.
func cic24c3CallRaw(t *testing.T, handler http.Handler, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var input bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&input).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(http.MethodPost, path, &input)
	req.Host = "127.0.0.1:1234"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func cic24c3Decode(t *testing.T, resp *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(resp.Body.Bytes(), &doc); err != nil {
		t.Fatalf("response is not JSON (%d): %v: %s", resp.Code, err, resp.Body.String())
	}
	return doc
}

func cic24c3SetParamBody(t *testing.T, handler http.Handler, id string) map[string]any {
	t.Helper()
	fields := cic24c3Fields(t, handler)
	if id != "" {
		fields["request_id"] = id
	}
	fields["version"] = 1
	fields["intents"] = []any{map[string]any{"kind": "togglestep", "entity": "step:pulse/0"}}
	return fields
}

// Task 1/3: an admitted Studio route refuses a missing precondition with
// code usage naming the field, and the workspace reports generation.
func TestCIC24c3StudioIntentsMissingFieldRefuses(t *testing.T) {
	handler, _ := studioTestHandler(t)
	ws := cic24c3Workspace(t, handler)
	if gen, _ := ws["generation"].(string); gen == "" {
		t.Fatalf("workspace does not report generation: %v", ws["generation"])
	}
	full := cic24c3SetParamBody(t, handler, "")
	for _, missing := range []string{"request_id", "revision", "source_revision", "generation"} {
		body := map[string]any{}
		for k, v := range full {
			if k != missing {
				body[k] = v
			}
		}
		resp := cic24c3CallRaw(t, handler, "/api/intents", body)
		doc := cic24c3Decode(t, resp)
		if doc["code"] != "usage" || doc["outcome"] != "refused" {
			t.Fatalf("missing %s: code=%v outcome=%v body=%s", missing, doc["code"], doc["outcome"], resp.Body.String())
		}
		if msg, _ := doc["error"].(string); !strings.Contains(msg, missing) {
			t.Fatalf("missing %s: error %q does not name the field", missing, msg)
		}
	}
}

// The appendix ABA probe: studio_apply commits, another client undoes,
// and a resend of the identical request must replay, not write twice.
// A bogus generation must refuse as revision_mismatch.
func TestCIC24c3StudioApplyABAResendReplays(t *testing.T) {
	handler, path := studioTestHandler(t)
	id := cic24c1ID(t)
	body := cic24c3SetParamBody(t, handler, id)
	resp := cic24c3CallRaw(t, handler, "/api/intents", body)
	doc := cic24c3Decode(t, resp)
	if resp.Code != 200 || doc["outcome"] != "committed" || doc["request_id"] != id {
		t.Fatalf("first apply: %d %s", resp.Code, resp.Body.String())
	}
	if doc["generation_after"] != "1" {
		t.Fatalf("first apply generation_after = %v, want \"1\" (%s)", doc["generation_after"], resp.Body.String())
	}
	revAfterFirst := doc["revision"]
	// Another client undoes.
	undoFields := cic24c3Fields(t, handler)
	if undoResp := studioCall(t, handler, "/api/undo", undoFields); undoResp.Code != 200 {
		t.Fatalf("undo: %d %s", undoResp.Code, undoResp.Body.String())
	}
	// Resend the identical first request: replay, no second write.
	resp = studioCall(t, handler, "/api/intents", body)
	doc = cic24c3Decode(t, resp)
	if resp.Code != 200 || doc["outcome"] != "committed" || doc["replayed"] != true || doc["written"] == true {
		t.Fatalf("ABA resend should replay the receipt: %d %s", resp.Code, resp.Body.String())
	}
	if doc["revision"] != revAfterFirst {
		t.Fatalf("replay revision = %v, want stored %v", doc["revision"], revAfterFirst)
	}
	current, _ := os.ReadFile(path)
	if studioRevision(current) == fmt.Sprint(revAfterFirst) {
		t.Fatal("ABA resend wrote the edit a second time")
	}
	// Bogus generation refuses and writes nothing.
	bogus := cic24c3SetParamBody(t, handler, cic24c1ID(t))
	bogus["generation"] = "987654"
	resp = studioCall(t, handler, "/api/intents", bogus)
	doc = cic24c3Decode(t, resp)
	if doc["code"] != "revision_mismatch" || doc["outcome"] != "refused" {
		t.Fatalf("bogus generation: code=%v outcome=%v body=%s", doc["code"], doc["outcome"], resp.Body.String())
	}
}

// Task 2: Studio commits record into the shared edit-log history, a CLI
// undo moves that cursor, and a Studio redo moves it back.
func TestCIC24c3StudioAndCLIUndoShareCursor(t *testing.T) {
	handler, path := studioTestHandler(t)
	resp := studioCall(t, handler, "/api/intents", cic24c3SetParamBody(t, handler, cic24c1ID(t)))
	if resp.Code != 200 {
		t.Fatalf("studio apply: %d %s", resp.Code, resp.Body.String())
	}
	preview := cic24c1UndoPreview(t, path)
	pre := requestPreconditions{RequestID: cic24c1ID(t), Revision: preview.RevisionBefore, SourceRevision: preview.SourceRevision, Generation: preview.Generation}
	result, err := runUndoRedo(path, false, true, "", "", pre, nil)
	if err != nil || result.outcome != "committed" {
		t.Fatalf("CLI undo of Studio edit: %v outcome=%q", err, result.outcome)
	}
	afterCLIUndo, _ := os.ReadFile(path)
	if !bytes.Contains(afterCLIUndo, []byte(studioScore)) && studioRevision(afterCLIUndo) == preview.RevisionAfter {
		t.Fatal("CLI undo did not restore the pre-Studio score")
	}
	// Studio redo now shares the cursor.
	redoResp := studioCall(t, handler, "/api/redo", cic24c3Fields(t, handler))
	if redoResp.Code != 200 {
		t.Fatalf("studio redo after CLI undo: %d %s", redoResp.Code, redoResp.Body.String())
	}
	redoPreview := cic24c1UndoPreview(t, path)
	if redoPreview.RevisionBefore == studioRevision([]byte(studioScore)) {
		t.Fatal("studio redo did not move the shared cursor back to the Studio edit")
	}
}

// Task 4: the receipt endpoint reports committed with hash and receipt,
// and an unknown id as unknown.
func TestCIC24c3WriteReceiptEndpoint(t *testing.T) {
	handler, _ := studioTestHandler(t)
	id := cic24c1ID(t)
	resp := studioCall(t, handler, "/api/intents", cic24c3SetParamBody(t, handler, id))
	if resp.Code != 200 {
		t.Fatalf("apply: %d %s", resp.Code, resp.Body.String())
	}
	got := studioCall(t, handler, "/api/write-receipts/"+id, nil)
	doc := cic24c3Decode(t, got)
	if got.Code != 200 || doc["state"] != "committed" || doc["outcome"] != "committed" {
		t.Fatalf("receipt: %d %s", got.Code, got.Body.String())
	}
	if hash, _ := doc["request_hash"].(string); len(hash) != 64 {
		t.Fatalf("receipt request_hash = %q", hash)
	}
	if _, ok := doc["receipt"]; !ok {
		t.Fatalf("receipt document carries no stored receipt: %s", got.Body.String())
	}
	unknown := studioCall(t, handler, "/api/write-receipts/"+strings.Repeat("e", 32), nil)
	udoc := cic24c3Decode(t, unknown)
	if udoc["state"] != "unknown" {
		t.Fatalf("unknown receipt: %d %s", unknown.Code, unknown.Body.String())
	}
}

// A bridge params dryRun must be refused before Studio is called, an
// unchanged 200 maps to outcome unchanged, and a 200 that does not echo
// request_id never copies the input id into the reply.
func TestCIC24c3MCPStudioBridgeHonesty(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		id, _ := body["request_id"].(string)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"revision":"after","request_id":%q,"unchanged":true}`, id)
	}))
	defer srv.Close()
	id := strings.Repeat("a", 32)
	dry := fmt.Sprintf(`{"studio_url":%q,"request_id":%q,"revision":"r","source_revision":"s","generation":"0","create_action":"shape","params":{"track":"bass","direction":"brighter","dryRun":true}}`, srv.URL, id)
	doc, isErr := mcpDocument(t, "studio_apply", dry)
	if !isErr || documentError(doc) != "usage" {
		t.Fatalf("dryRun param should refuse usage: isError=%v doc=%v", isErr, doc)
	}
	if calls != 0 {
		t.Fatal("bridge called Studio for a refused dryRun param")
	}
	args := fmt.Sprintf(`{"studio_url":%q,"request_id":%q,"revision":"r","source_revision":"s","generation":"0","intents":[{"kind":"setparam","entity":"param:bass.level","value":"-3dB"}]}`, srv.URL, id)
	doc, isErr = mcpDocument(t, "studio_apply", args)
	if isErr || doc["outcome"] != "unchanged" {
		t.Fatalf("unchanged reply mapped wrong: isError=%v doc=%v", isErr, doc)
	}

	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"revision":"after"}`)
	}))
	defer srv2.Close()
	args2 := strings.Replace(args, srv.URL, srv2.URL, 1)
	doc, _ = mcpDocument(t, "studio_apply", args2)
	if doc["request_id"] != nil {
		t.Fatalf("bridge copied request_id Studio did not echo: %v", doc)
	}
	if doc["outcome"] != "unknown" {
		t.Fatalf("200 without echoed request_id outcome = %v, want unknown: %v", doc["outcome"], doc)
	}
}

// Task 1 table: every admitted route refuses a missing request_id with a
// coded usage refusal, and a refusal on an admitted route carries a code.
func TestCIC24c3EveryAdmittedRouteRefusesMissingField(t *testing.T) {
	handler, _ := studioTestHandler(t)
	routes := []string{
		"/api/intents", "/api/source", "/api/files", "/api/toggle",
		"/api/song", "/api/arrange", "/api/pattern", "/api/project",
		"/api/clip", "/api/automation", "/api/instrument", "/api/mixer",
		"/api/undo", "/api/redo", "/api/record", "/api/library/insert",
		"/api/create/starter", "/api/create/shape", "/api/create/progression",
		"/api/create/polish", "/api/instrument-build",
		"/api/proposals/some-id/accept",
	}
	for _, route := range routes {
		body := map[string]any{"revision": "whatever", "intents": []any{}}
		resp := cic24c3CallRaw(t, handler, route, body)
		doc := cic24c3Decode(t, resp)
		if doc["code"] != "usage" || doc["outcome"] != "refused" {
			t.Errorf("%s missing fields: code=%v outcome=%v body=%s", route, doc["code"], doc["outcome"], resp.Body.String())
		}
	}
}

// Task 6 (appendix finding 3): a broken project refuses undo with
// source_unavailable / refused, not read / unknown.
func TestCIC24c3BrokenProjectSourceUnavailable(t *testing.T) {
	_, score, parts := undoMultiProject(t)
	oldMain := strings.Replace(undoMultiMain, "bass = riff", "lowend = riff", 1)
	if err := editlog.RecordApply(score, []byte(oldMain), []byte(undoMultiMain), "rename", "cli", "", timeNowUTC()); err != nil {
		t.Fatal(err)
	}
	stripJournal(t, score)
	if err := os.Remove(parts); err != nil {
		t.Fatal(err)
	}
	preview := cic24c1UndoPreview(t, score)
	d, _ := cic24c1Run(t, score, "--undo", "--write", "--request-id", cic24c1ID(t), "--revision", preview.RevisionBefore, "--source-revision", "anything", "--generation", preview.Generation)
	if d.OK || d.Error == nil || d.Error.Code != "source_unavailable" || d.Outcome != "refused" {
		t.Fatalf("broken undo: ok=%v outcome=%q err=%+v, want source_unavailable/refused", d.OK, d.Outcome, d.Error)
	}
}

// Task 5: an instrument-build resend after a restart (draft gone)
// replays the receipt instead of needing the draft or building twice.
func TestCIC24c3InstrumentBuildReplayAfterRestart(t *testing.T) {
	path := copyStudioProject(t)
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	handler := s.routes()
	var body bytes.Buffer
	form := newInstrumentForm(t, &body, microphoneStereo(t), "analyze")
	req := httptest.NewRequest(http.MethodPost, "/api/instrument-record", &body)
	req.Host = "127.0.0.1:1234"
	req.Header.Set("Content-Type", form)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var preview struct {
		Pin string `json:"sha256"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &preview) != nil || preview.Pin == "" {
		t.Fatalf("analyze: %d %s", rec.Code, rec.Body.String())
	}
	buildBody := cic24c3Fields(t, handler)
	buildBody["takeId"] = preview.Pin
	buildBody["scene"] = "main"
	id, _ := buildBody["request_id"].(string)
	built := studioCall(t, handler, "/api/instrument-build", buildBody)
	if built.Code != 200 {
		t.Fatalf("build: %d %s", built.Code, built.Body.String())
	}
	packsBefore := countRecordedPacks(t, path)
	s.shutdown()

	restarted, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.shutdown()
	again := studioCall(t, restarted.routes(), "/api/instrument-build", buildBody)
	doc := cic24c3Decode(t, again)
	if again.Code != 200 || doc["replayed"] != true || doc["outcome"] != "committed" || doc["request_id"] != id {
		t.Fatalf("build replay after restart: %d %s", again.Code, again.Body.String())
	}
	if got := countRecordedPacks(t, path); got != packsBefore {
		t.Fatalf("replay built a second pack: before=%d after=%d", packsBefore, got)
	}
}

func countRecordedPacks(t *testing.T, scorePath string) int {
	t.Helper()
	root := filepath.Join(filepath.Dir(scorePath), "assets", "recorded")
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0
	}
	return len(entries)
}

func TestCIC24c3StudioInterruptedPublication(t *testing.T) {
	for _, stage := range []string{"before-history", "before-log", "before-receipt", "before-generation"} {
		t.Run(stage, func(t *testing.T) {
			handler, path := studioTestHandler(t)
			body := cic24c3SetParamBody(t, handler, "")
			old := editlog.PublicationFailpoint
			defer func() { editlog.PublicationFailpoint = old }()
			editlog.PublicationFailpoint = func(at string) error {
				if at == stage {
					return fmt.Errorf("interrupted at %s", at)
				}
				return nil
			}
			resp := cic24c3CallRaw(t, handler, "/api/intents", body)
			editlog.PublicationFailpoint = old
			if d := cic24c3Decode(t, resp); d["outcome"] != "unknown" || d["code"] != "write" {
				t.Fatalf("interrupted: %s", resp.Body)
			}
			tx, found, err := editlog.LoadPendingTransaction(path)
			if err != nil || !found || tx.RequestID != body["request_id"] {
				t.Fatalf("missing pending request: %v %v", found, err)
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			reopened, err := newStudio(path)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.shutdown()
			retry := cic24c3CallRaw(t, reopened.routes(), "/api/intents", body)
			doc := cic24c3Decode(t, retry)
			if doc["outcome"] != "committed" || doc["replayed"] != true || doc["written"] != false || doc["current_generation"] != "1" {
				t.Fatalf("retry: %s", retry.Body)
			}
			if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, after) {
				t.Fatalf("score changed on replay: %v", err)
			}
			audit, err := os.ReadFile(editlog.Path(path))
			if err != nil || bytes.Count(audit, []byte(tx.RequestID)) != 1 || !bytes.Contains(audit, []byte(tx.RequestHash)) {
				t.Fatalf("expected one audit entry with request identity: %v %s", err, audit)
			}
		})
	}
}

func TestCIC24c3PreviewFlagCannotBypassWrite(t *testing.T) {
	handler, _ := studioTestHandler(t)
	for _, path := range []string{"/api/source", "/api/undo", "/api/proposals/123/accept", "/api/instrument-build"} {
		resp := cic24c3CallRaw(t, handler, path, map[string]any{"dryRun": true})
		if d := cic24c3Decode(t, resp); d["code"] != "usage" {
			t.Fatalf("%s bypassed admission: %s", path, resp.Body)
		}
	}
}

func TestCIC24c3SharedUndoCursorAndPolishUnchangedAndPlaceAudioAdmission(t *testing.T) {
	handler, path := studioTestHandler(t)
	// First apply via CLI so editlog holds a durable entry.
	initial, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	res1, err := runApply(path, writeIntentFile(t, `{"version":1,"revision":`+fmt.Sprintf("%q", studioRevision(initial))+`,"source_revision":`+fmt.Sprintf("%q", studioProjectReceipt(t, path))+`,"generation":"0","request_id":`+fmt.Sprintf("%q", strings.Repeat("1", 32))+`,"intents":[{"kind":"togglestep","entity":"step:pulse/0"}]}`), true, "cli", "", requestPreconditions{}, nil)
	if err != nil || !res1.written {
		t.Fatalf("cli apply failed: %v %+v", err, res1)
	}
	// Trigger Studio history observation so in-memory history has an entry too,
	// then undo via Studio and verify it follows the shared editlog cursor.
	_ = cic24c3CallRaw(t, handler, "/api/history", nil)
	afterCLI, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	undoResp := cic24c3CallRaw(t, handler, "/api/undo", map[string]any{
		"revision":        studioRevision(afterCLI),
		"source_revision": studioProjectReceipt(t, path),
		"generation":      "1",
		"request_id":      strings.Repeat("2", 32),
	})
	if d := cic24c3Decode(t, undoResp); d["outcome"] != "committed" || d["generation_after"] != "2" {
		t.Fatalf("studio undo after CLI apply failed: %s", undoResp.Body)
	}
	if cur, _ := os.ReadFile(path); !bytes.Equal(cur, initial) {
		t.Fatalf("studio undo did not restore initial score")
	}

	// /api/arrange/place-audio must be admitted (reject missing request_id).
	placeRefused := cic24c3CallRaw(t, handler, "/api/arrange/place-audio", map[string]any{"revision": studioRevision(initial)})
	if d := cic24c3Decode(t, placeRefused); d["code"] != "usage" || d["outcome"] != "refused" {
		t.Fatalf("/api/arrange/place-audio missing fields: %s", placeRefused.Body)
	}
}

func writeIntentFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "intents.json")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}
