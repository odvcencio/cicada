package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const studioScore = "title \"Studio\"\ntrack bass acid {}\ntrack drums drums {}\npattern pulse acid steps=4 { 1 . 5 . }\npattern beat drums steps=4 { bd: x... sd: .... }\nscene main { bass=pulse drums=beat }\nsong { main }\n"

func studioTestHandler(t *testing.T) (http.Handler, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "score.cicada")
	if err := os.WriteFile(path, []byte(studioScore), 0600); err != nil {
		t.Fatal(err)
	}
	handler, err := studioHandler(path)
	if err != nil {
		t.Fatal(err)
	}
	return handler, path
}

func studioTestStudio(t *testing.T) (http.Handler, string, *studio) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "score.cicada")
	if err := os.WriteFile(path, []byte(studioScore), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	return s.routes(), path, s
}

// studioAdmittedPath reports whether path is a CIC-24c3 admitted
// write route whose bodies carry the four preconditions.
func studioAdmittedPath(path string) bool {
	if clean, _, _ := strings.Cut(path, "?"); strings.HasPrefix(clean, "/api/history/") && strings.HasSuffix(clean, "/revert") {
		return true
	}
	if clean, _, _ := strings.Cut(path, "?"); strings.HasPrefix(clean, "/api/proposals/") && strings.HasSuffix(clean, "/accept") {
		return true
	}
	switch path {
	case "/api/intents", "/api/source", "/api/files", "/api/takes", "/api/toggle",
		"/api/record", "/api/instrument-build", "/api/instrument-fit",
		"/api/song", "/api/arrange", "/api/pattern", "/api/project", "/api/clip",
		"/api/automation", "/api/automation/recording", "/api/instrument", "/api/mixer", "/api/sampler",
		"/api/undo", "/api/redo", "/api/library/insert", "/api/library/save",
		"/api/create/starter", "/api/create/shape", "/api/create/progression",
		"/api/create/polish", "/api/create/prompt",
		"/api/plugins/freeze", "/api/plugins/unfreeze":
		return true
	}
	return false
}

// studioFillRawBody fills missing preconditions in a raw JSON object
// body for an admitted route, leaving supplied fields untouched.
func studioFillRawBody(t *testing.T, handler http.Handler, path, body string) string {
	t.Helper()
	if !studioAdmittedPath(path) {
		return body
	}
	fields := map[string]json.RawMessage{}
	if json.Unmarshal([]byte(body), &fields) != nil || fields == nil {
		return body
	}
	if dry, _ := fields["dryRun"]; string(dry) == "true" {
		return body
	}
	if dry, _ := fields["dry_run"]; string(dry) == "true" {
		return body
	}
	if dry, _ := fields["dryrun"]; string(dry) == "true" {
		return body
	}
	if path == "/api/automation/recording" {
		action := ""
		if a, ok := fields["action"]; ok {
			_ = json.Unmarshal(a, &action)
		}
		if action != "keep" {
			return body
		}
	}
	wsReq := httptest.NewRequest(http.MethodGet, "/api/workspace", nil)
	wsReq.Host = "127.0.0.1:1234"
	wsRec := httptest.NewRecorder()
	handler.ServeHTTP(wsRec, wsReq)
	if wsRec.Code != http.StatusOK {
		return body
	}
	var ws map[string]any
	if json.Unmarshal(wsRec.Body.Bytes(), &ws) != nil {
		return body
	}
	setStr := func(key, value string) {
		if value == "" {
			return
		}
		if cur, ok := fields[key]; ok {
			var curStr string
			if json.Unmarshal(cur, &curStr) == nil && curStr != "" {
				return
			}
		}
		raw, _ := json.Marshal(value)
		fields[key] = raw
	}
	if strings.HasSuffix(path, "/accept") || path == "/api/instrument-fit" {
		if v, _ := ws["revision"].(string); v != "" {
			setStr("revision", v)
		}
	}
	setStr("request_id", cic24c1ID(t))
	if v, _ := ws["source_revision"].(string); v != "" {
		setStr("source_revision", v)
	}
	gen, _ := ws["generation"].(string)
	if gen == "" {
		gen = "0"
	}
	setStr("generation", gen)
	out, err := json.Marshal(fields)
	if err != nil {
		return body
	}
	return string(out)
}

// studioStripWriteReceiptFields removes the CIC-24c3 wrapper fields
// from a captured response body for legacy parity comparisons.
func studioStripWriteReceiptFields(body map[string]any) {
	for _, k := range []string{"request_id", "request_hash", "generation", "generation_after", "outcome", "written", "revision_before", "code"} {
		delete(body, k)
	}
}

// studioFillPreconditions fills any missing write precondition of an
// admitted-route body from the current workspace (a fresh request_id
// per call, the workspace source_revision and generation), leaving
// caller-supplied fields untouched so replay and stale-revision tests
// keep their exact bodies.
func studioFillPreconditions(t *testing.T, handler http.Handler, path string, body any) any {
	t.Helper()
	if body == nil || !studioAdmittedPath(path) {
		return body
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return body
	}
	fields := map[string]json.RawMessage{}
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return body
	}
	if dry, _ := fields["dryRun"]; string(dry) == "true" {
		return body
	}
	if dry, _ := fields["dry_run"]; string(dry) == "true" {
		return body
	}
	if dry, _ := fields["dryrun"]; string(dry) == "true" {
		return body
	}
	if path == "/api/automation/recording" {
		action := ""
		if a, ok := fields["action"]; ok {
			_ = json.Unmarshal(a, &action)
		}
		if action != "keep" {
			return body
		}
	}
	action := ""
	if a, ok := fields["action"]; ok {
		_ = json.Unmarshal(a, &action)
	}
	switch path {
	case "/api/files":
		if action == "check" {
			return body
		}
	case "/api/instrument-build":
		if action == "remove" {
			return body
		}
	case "/api/takes":
		if action != "select" && action != "comp" && action != "recover" && action != "import" {
			return body
		}
	case "/api/automation/recording":
		if action != "keep" {
			return body
		}
	case "/api/plugins/freeze", "/api/plugins/unfreeze":
		if w, ok := fields["write"]; string(w) != "true" && !ok {
			return body
		} else if string(w) != "true" {
			return body
		}
	}
	if _, ok := fields["request_id"]; ok {
		if _, haveSource := fields["source_revision"]; haveSource {
			if _, haveGen := fields["generation"]; haveGen {
				return body
			}
		}
	}
	wsReq := httptest.NewRequest(http.MethodGet, "/api/workspace", nil)
	wsReq.Host = "127.0.0.1:1234"
	wsRec := httptest.NewRecorder()
	handler.ServeHTTP(wsRec, wsReq)
	if wsRec.Code != http.StatusOK {
		return body
	}
	var ws map[string]any
	if json.Unmarshal(wsRec.Body.Bytes(), &ws) != nil {
		return body
	}
	setStr := func(key, value string) {
		if value == "" {
			return
		}
		if cur, ok := fields[key]; ok {
			var curStr string
			if json.Unmarshal(cur, &curStr) == nil && curStr != "" {
				return
			}
		}
		raw, _ := json.Marshal(value)
		fields[key] = raw
	}
	if strings.HasSuffix(path, "/accept") || path == "/api/instrument-fit" {
		if v, _ := ws["revision"].(string); v != "" {
			setStr("revision", v)
		}
	}
	setStr("request_id", cic24c1ID(t))
	if v, _ := ws["source_revision"].(string); v != "" {
		setStr("source_revision", v)
	}
	gen, _ := ws["generation"].(string)
	if gen == "" {
		gen = "0"
	}
	setStr("generation", gen)
	out, err := json.Marshal(fields)
	if err != nil {
		return body
	}
	return json.RawMessage(out)
}

func studioCall(t *testing.T, handler http.Handler, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	body = studioFillPreconditions(t, handler, path, body)
	var input bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&input).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	request := httptest.NewRequest(method, path, &input)
	request.Host = "127.0.0.1:1234"
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

type studioWorkspaceSnapshot struct {
	Valid   bool   `json:"valid"`
	Error   string `json:"error"`
	Source  string `json:"source"`
	Project *struct {
		Title  string `json:"title"`
		Tracks []struct {
			ID string `json:"id"`
		} `json:"tracks"`
		Patterns []struct {
			ID    string                     `json:"id"`
			Lanes map[string]json.RawMessage `json:"lanes"`
		} `json:"patterns"`
		Scenes []struct {
			ID       string            `json:"id"`
			Bindings map[string]string `json:"bindings"`
		} `json:"scenes"`
	} `json:"project"`
}

func studioWorkspace(t *testing.T, handler http.Handler) studioWorkspaceSnapshot {
	t.Helper()
	response := studioCall(t, handler, "/api/workspace", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("workspace: %d %s", response.Code, response.Body.String())
	}
	var snapshot studioWorkspaceSnapshot
	if err := json.Unmarshal(response.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func TestStudioProjectsAndTogglesSource(t *testing.T) {
	_, path, s := studioTestStudio(t)
	handler := s.domainRoutes()
	originalInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	workspace := studioWorkspace(t, handler)
	if !workspace.Valid || workspace.Project == nil || workspace.Project.Title != "Studio" {
		t.Fatalf("workspace projection: %+v", workspace)
	}
	foundTrack, foundLane, foundScene := false, false, false
	for _, track := range workspace.Project.Tracks {
		foundTrack = foundTrack || track.ID == "bass"
	}
	for _, pattern := range workspace.Project.Patterns {
		foundLane = foundLane || pattern.ID == "beat" && pattern.Lanes["bd"] != nil
	}
	for _, scene := range workspace.Project.Scenes {
		foundScene = foundScene || scene.ID == "main" && scene.Bindings["bass"] == "pulse" && scene.Bindings["drums"] == "beat"
	}
	if !foundTrack || !foundLane || !foundScene {
		t.Fatalf("workspace misses track/lane/scene: %+v", workspace.Project)
	}
	revision := studioRevision([]byte(studioScore))
	updated := studioCall(t, handler, "/api/toggle", studioEdit{SourceRevision: studioProjectReceipt(t, path), Revision: revision, Pattern: "pulse", Step: 0})
	if updated.Code != 200 {
		t.Fatalf("note toggle: %d %s", updated.Code, updated.Body.String())
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(content, []byte("{ . . 5 . }")) {
		t.Fatalf("note source unchanged: %s", content)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != originalInfo.Mode().Perm() {
		t.Fatalf("score mode: %v, %v", info, err)
	}
	stale := studioCall(t, handler, "/api/toggle", studioEdit{SourceRevision: studioProjectReceipt(t, path), Revision: revision, Pattern: "beat", Lane: "bd", Step: 0})
	if stale.Code != http.StatusConflict {
		t.Fatalf("stale edit accepted: %d", stale.Code)
	}
	revision = studioRevision(content)
	updated = studioCall(t, handler, "/api/toggle", studioEdit{SourceRevision: studioProjectReceipt(t, path), Revision: revision, Pattern: "beat", Lane: "bd", Step: 0})
	if updated.Code != 200 {
		t.Fatalf("drum toggle: %d %s", updated.Code, updated.Body.String())
	}
	content, err = os.ReadFile(path)
	if err != nil || !bytes.Contains(content, []byte("bd: ....")) {
		t.Fatalf("drum source unchanged: %s, %v", content, err)
	}
}

func TestStudioValidatesSourceAndKeepsLastGoodProjection(t *testing.T) {
	_, path, s := studioTestStudio(t)
	handler := s.domainRoutes()
	revision := studioRevision([]byte(studioScore))
	invalid := strings.Replace(studioScore, "1 . 5 .", "8 . 5 .", 1)
	response := studioCall(t, handler, "/api/source", studioEdit{Revision: revision, Source: invalid})
	if response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid source accepted: %d %s", response.Code, response.Body.String())
	}
	current, err := os.ReadFile(path)
	if err != nil || string(current) != studioScore {
		t.Fatalf("invalid source was written: %v", err)
	}
	valid := strings.Replace(studioScore, "Studio", "Night Studio", 1)
	response = studioCall(t, handler, "/api/source", studioEdit{Revision: revision, Source: valid})
	if response.Code != 200 {
		t.Fatalf("valid source rejected: %d %s", response.Code, response.Body.String())
	}
	if err := os.WriteFile(path, []byte(invalid), 0600); err != nil {
		t.Fatal(err)
	}
	state := studioCall(t, handler, "/api/state", nil)
	if state.Code != 200 || !strings.Contains(state.Body.String(), `"valid":false`) || !strings.Contains(state.Body.String(), `"source":`) {
		t.Fatalf("invalid disk state: %d %s", state.Code, state.Body.String())
	}
	var diskState struct {
		Valid           bool   `json:"valid"`
		PlayingRevision string `json:"playingRevision"`
		Source          string `json:"source"`
	}
	if err := json.Unmarshal(state.Body.Bytes(), &diskState); err != nil {
		t.Fatal(err)
	}
	if diskState.Valid || diskState.PlayingRevision != studioRevision([]byte(valid)) || diskState.Source != invalid {
		t.Fatalf("last-good state lost: %+v", diskState)
	}
	workspace := studioWorkspace(t, handler)
	if workspace.Valid || workspace.Error == "" || workspace.Source != invalid ||
		workspace.Project == nil || workspace.Project.Title != "Night Studio" {
		t.Fatalf("last good workspace projection lost: %+v", workspace)
	}
}

func TestStudioUnchangedSourceSaveDoesNotRecordEdit(t *testing.T) {
	handler, _ := studioTestHandler(t)
	response := studioCall(t, handler, "/api/source", studioEdit{Revision: studioRevision([]byte(studioScore)), Source: studioScore})
	if response.Code != http.StatusOK {
		t.Fatalf("unchanged source save: %d %s", response.Code, response.Body.String())
	}
	history := studioCall(t, handler, "/api/history", nil)
	if history.Code != http.StatusOK {
		t.Fatalf("history: %d %s", history.Code, history.Body.String())
	}
	var state studioHistorySnapshot
	if err := json.Unmarshal(history.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	if len(state.Edits) != 0 {
		t.Fatalf("unchanged save added a history edit: %+v", state.Edits)
	}
}

func TestStudioCommitRestoresExternalSaveDuringValidation(t *testing.T) {
	_, path := studioTestHandler(t)
	p, err := compileStudioSource(path, []byte(studioScore))
	if err != nil {
		t.Fatal(err)
	}
	s := &studio{path: path, lastGoodSource: []byte(studioScore), lastGoodProject: p}
	outside := strings.Replace(studioScore, "Studio", "Outside editor", 1)
	wanted := strings.Replace(studioScore, "Studio", "Studio edit", 1)
	recorder := httptest.NewRecorder()
	s.applyText(recorder, studioEdit{Revision: studioRevision([]byte(studioScore)), Source: wanted}, func([]byte) ([]byte, error) {
		return []byte(wanted), nil
	}, func() {
		staged := path + ".outside"
		if err := os.WriteFile(staged, []byte(outside), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(staged, path); err != nil {
			t.Fatal(err)
		}
	})
	if recorder.Code != http.StatusConflict {
		t.Fatalf("external save was overwritten: %d %s", recorder.Code, recorder.Body.String())
	}
	content, err := os.ReadFile(path)
	if err != nil || string(content) != outside {
		t.Fatalf("external score not restored: %q, %v", content, err)
	}
	var response struct {
		Preserved string `json:"preserved"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Preserved == "" {
		t.Fatal("conflict did not identify the retained version")
	}
	content, err = os.ReadFile(response.Preserved)
	if err != nil || string(content) != wanted {
		t.Fatalf("Studio draft not retained: %q, %v", content, err)
	}
	if err := studioRecoveryConflict(path); err != nil {
		t.Fatalf("unchanged recovery blocks saves: %v", err)
	}
}

func TestStudioEditsSymlinkTargetWithoutReplacingLink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.cicada")
	link := filepath.Join(dir, "linked.cicada")
	if err := os.WriteFile(target, []byte(studioScore), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	handler, err := studioHandler(link)
	if err != nil {
		t.Fatal(err)
	}
	updated := strings.Replace(studioScore, "Studio", "Linked Studio", 1)
	response := studioCall(t, handler, "/api/source", studioEdit{Revision: studioRevision([]byte(studioScore)), Source: updated})
	if response.Code != http.StatusOK {
		t.Fatalf("symlink edit: %d %s", response.Code, response.Body.String())
	}
	info, err := os.Lstat(link)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("score link replaced: %v, %v", info, err)
	}
	content, err := os.ReadFile(target)
	if err != nil || string(content) != updated {
		t.Fatalf("target not updated: %q, %v", content, err)
	}
}

func TestStudioEditorStartsWithInvalidScoreAndRecovers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "score.cicada")
	if err := os.WriteFile(path, []byte("title \"unfinished\"\npattern x {"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := newStudio(path); err == nil {
		t.Fatal("ordinary Studio accepted invalid startup score")
	}
	s, err := newStudioWithInvalid(path, true)
	if err != nil {
		t.Fatal(err)
	}
	handler := s.domainRoutes()
	workspace := studioWorkspace(t, handler)
	if workspace.Valid || workspace.Error == "" || workspace.Project != nil {
		t.Fatalf("invalid startup workspace: %+v", workspace)
	}
	if err := os.WriteFile(path, []byte(studioScore), 0600); err != nil {
		t.Fatal(err)
	}
	workspace = studioWorkspace(t, handler)
	if !workspace.Valid || workspace.Project == nil || workspace.Project.Title != "Studio" {
		t.Fatalf("recovered workspace: %+v", workspace)
	}
}

func TestStudioRejectsCrossOriginEdits(t *testing.T) {
	_, path, s := studioTestStudio(t)
	handler := s.domainRoutes()
	request := httptest.NewRequest(http.MethodPost, "/api/source", strings.NewReader(`{"revision":"bad","source":"x"}`))
	request.Host = "127.0.0.1:1234"
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "https://outside.example")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("cross-origin edit accepted: %d", recorder.Code)
	}
	current, err := os.ReadFile(path)
	if err != nil || string(current) != studioScore {
		t.Fatalf("score changed: %v", err)
	}
}

func TestStudioRejectsReboundHost(t *testing.T) {
	_, path, s := studioTestStudio(t)
	handler := s.domainRoutes()
	for _, route := range []string{"/api/state", "/api/workspace", "/api/source"} {
		method := http.MethodGet
		if route == "/api/source" {
			method = http.MethodPost
		}
		request := httptest.NewRequest(method, route, strings.NewReader(`{"revision":"bad","source":"x"}`))
		request.Host = "studio.attacker.example"
		request.Header.Set("Origin", "http://studio.attacker.example")
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusForbidden {
			t.Fatalf("rebound host reached %s: %d", route, recorder.Code)
		}
	}
	current, err := os.ReadFile(path)
	if err != nil || string(current) != studioScore {
		t.Fatalf("score changed: %v", err)
	}
}

func TestStudioGridEditFollowsSharedPhraseSource(t *testing.T) {
	source := "title \"Phrase\"\ntrack bass acid {}\nphrase hook { 1 . }\npattern pulse { use hook*2 }\nscene main { bass=pulse }\nsong { main }\n"
	updated, err := intentToggledSource(t, []byte(source), "pulse", "", 2)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(updated), "phrase hook { . . }") || !strings.Contains(string(updated), "use hook*2") {
		t.Fatalf("phrase source was not edited in place: %s", updated)
	}
}
