package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"m31labs.dev/cicada/edit/editlog"
)

// Finding 1: a broken project that cannot supply a source revision must
// refuse a keyed undo/redo write with code source_unavailable (outcome refused) after
// admission, whatever non-empty --source-revision the client invented.
func TestCIC24c2BrokenProjectBogusSourceRevisionRefusesRead(t *testing.T) {
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	_, score, parts := undoMultiProject(t)
	oldMain := strings.Replace(undoMultiMain, "bass = riff", "lowend = riff", 1)
	if err := editlog.RecordApply(score, []byte(oldMain), []byte(undoMultiMain), "rename", "cli", "", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	stripJournal(t, score)
	if err := os.Remove(parts); err != nil {
		t.Fatal(err)
	}
	preview := cic24c1UndoPreview(t, score)
	if preview.SourceRevision != "" {
		t.Fatalf("setup: broken project preview source_revision = %q, want empty", preview.SourceRevision)
	}
	before := readFileString(t, score)
	for _, verb := range []string{"--undo", "--redo"} {
		args := []string{score, verb, "--write", "--request-id", cic24c1ID(t), "--revision", preview.RevisionBefore, "--source-revision", "anything", "--generation", preview.Generation}
		d, _ := cic24c1Run(t, args...)
		if d.OK || d.Error == nil || d.Error.Code != "source_unavailable" || d.Outcome != "refused" {
			t.Fatalf("%s with bogus source_revision: ok=%v outcome=%q err=%+v, want source_unavailable/refused refusal", verb, d.OK, d.Outcome, d.Error)
		}
		if !strings.Contains(d.Error.Message, "this project cannot supply a source revision; repair the project, then preview again") {
			t.Fatalf("%s refusal does not name the repair: %q", verb, d.Error.Message)
		}
		if readFileString(t, score) != before {
			t.Fatal("refused undo/redo changed the score")
		}
	}
}

// Finding 2: the score path is canonicalized like the project root before
// hashing, so the identical request through a symlinked project folder
// hashes the same and replays instead of conflicting.
func TestCIC24c2SymlinkedScorePathResendReplays(t *testing.T) {
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	dir, score, _ := undoMultiProject(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	linkScore := filepath.Join(link, "main.cicada")
	if got, want := projectTarget(linkScore), projectTarget(score); got != want {
		t.Fatalf("projectTarget via symlink = %q, via real path %q", got, want)
	}
	preview, _ := cic24c1Preview(t, score, cic24Rename)
	env := cic24c1WriteEnvelope(t, filepath.Dir(score), "a.json", cic24Rename, preview, "")
	if d, _ := cic24c1Run(t, score, env, "--write"); !d.OK {
		t.Fatal(d.Error)
	}
	d, _ := cic24c1Run(t, linkScore, env, "--write")
	if !d.OK || !d.Replayed || d.Outcome != "committed" {
		t.Fatalf("resend via symlink: ok=%v replayed=%v outcome=%q err=%+v, want committed replay", d.OK, d.Replayed, d.Outcome, d.Error)
	}
}

// Task 2: an identical MCP resend of a fully keyed write replays.
func TestCIC24c2MCPResendReplays(t *testing.T) {
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	dir, score, _ := cic24c1AuxProject(t)
	t.Chdir(dir)
	t.Setenv("CICADA_LIBRARY", t.TempDir())
	intent := `{"kind":"togglestep","entity":"step:riff/1"}`
	preview, _ := cic24c1Preview(t, score, intent)
	body := fmt.Sprintf(`{"score":"main.cicada","write":true,"request_id":%q,"revision":%q,"source_revision":%q,"generation":%q,"intents":[%s]}`,
		cic24c1ID(t), preview.RevisionBefore, preview.SourceRevision, preview.Generation, intent)
	first, isErr := mcpDocument(t, "apply", body)
	if isErr || first["ok"] != true || first["outcome"] != "committed" {
		t.Fatalf("first MCP apply: isError=%v doc=%v", isErr, first)
	}
	again, isErr := mcpDocument(t, "apply", body)
	if isErr || again["ok"] != true || again["outcome"] != "committed" || again["replayed"] != true || again["written"] == true {
		t.Fatalf("MCP resend should replay committed without writing: isError=%v doc=%v", isErr, again)
	}
}

// Task 2: an MCP write missing any field refuses with usage naming the
// missing field, and fills nothing server-side (so it cannot commit and
// a later correct request with a fresh id still works).
func TestCIC24c2MCPWriteMissingFieldRefusesUsage(t *testing.T) {
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	dir, score, _ := cic24c1AuxProject(t)
	t.Chdir(dir)
	t.Setenv("CICADA_LIBRARY", t.TempDir())
	intent := `{"kind":"togglestep","entity":"step:riff/1"}`
	preview, _ := cic24c1Preview(t, score, intent)
	full := map[string]string{
		"request_id":      cic24c1ID(t),
		"revision":        preview.RevisionBefore,
		"source_revision": preview.SourceRevision,
		"generation":      preview.Generation,
	}
	before := readFileString(t, filepath.Join(dir, "parts", "tracks.cicada"))
	for _, missing := range []string{"request_id", "revision", "source_revision", "generation"} {
		args := map[string]string{}
		for k, v := range full {
			if k != missing {
				args[k] = v
			}
		}
		// Fresh id per case when request_id is present, so cases stay independent.
		body := fmt.Sprintf(`{"score":"main.cicada","write":true,"intents":[%s]}`, intent)
		_ = body
		var sb strings.Builder
		sb.WriteString(`{"score":"main.cicada","write":true,"intents":[` + intent + `]`)
		for _, k := range []string{"request_id", "revision", "source_revision", "generation"} {
			if v, ok := args[k]; ok {
				fmt.Fprintf(&sb, `,%q:%q`, k, v)
			}
		}
		sb.WriteString(`}`)
		for _, tool := range []string{"apply"} {
			doc, isErr := mcpDocument(t, tool, sb.String())
			if !isErr || documentError(doc) != "usage" || doc["outcome"] != "refused" {
				t.Fatalf("%s missing %s: isError=%v doc=%v, want usage/refused", tool, missing, isErr, doc)
			}
			msg := doc["error"].(map[string]any)["message"].(string)
			if !strings.Contains(msg, missing) {
				t.Fatalf("%s missing %s: message %q does not name the field", tool, missing, msg)
			}
		}
		// undo/redo missing-field shape (omit generation here).
		if missing == "generation" {
			ub := fmt.Sprintf(`{"score":"main.cicada","write":true,"request_id":%q,"revision":%q,"source_revision":%q}`,
				cic24c1ID(t), preview.RevisionBefore, preview.SourceRevision)
			doc, isErr := mcpDocument(t, "undo", ub)
			if !isErr || documentError(doc) != "usage" || doc["outcome"] != "refused" || !strings.Contains(doc["error"].(map[string]any)["message"].(string), "generation") {
				t.Fatalf("undo missing generation: isError=%v doc=%v", isErr, doc)
			}
		}
	}
	if got := readFileString(t, filepath.Join(dir, "parts", "tracks.cicada")); got != before {
		t.Fatal("a refused MCP write changed the project")
	}
}

// Task 2: the four write fields are in the input schemas of apply, undo,
// redo, studio_apply and studio_sound, each with a short description.
func TestCIC24c2MCPWriteSchemasCarryFourFields(t *testing.T) {
	want := map[string]bool{"request_id": true, "revision": true, "source_revision": true, "generation": true}
	for _, tool := range mcpTools() {
		if tool.Name != "apply" && tool.Name != "undo" && tool.Name != "redo" && tool.Name != "studio_apply" && tool.Name != "studio_sound" {
			continue
		}
		var schema struct {
			Properties map[string]struct {
				Description string `json:"description"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
			t.Fatalf("%s input schema: %v", tool.Name, err)
		}
		for field := range want {
			prop, ok := schema.Properties[field]
			if !ok {
				t.Errorf("%s input schema lacks %s", tool.Name, field)
				continue
			}
			if strings.TrimSpace(prop.Description) == "" {
				t.Errorf("%s input schema %s has no description", tool.Name, field)
			}
		}
	}
}

type cic24c2Studio struct {
	mu     sync.Mutex
	bodies []map[string]any
	calls  int
	mode   string // "", "uncoded409", "invalid200"
}

func (s *cic24c2Studio) handler(w http.ResponseWriter, r *http.Request) {
	data, _ := json.Marshal(map[string]any{"ok": true})
	_ = data
	var body map[string]any
	dec := json.NewDecoder(r.Body)
	_ = dec.Decode(&body)
	s.mu.Lock()
	s.bodies = append(s.bodies, body)
	s.calls++
	n := s.calls
	s.mu.Unlock()
	switch s.mode {
	case "uncoded409":
		w.WriteHeader(http.StatusConflict)
		fmt.Fprint(w, `{"error":"score changed on disk; reload before saving"}`)
	case "invalid200":
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, `{torn`)
	default:
		resp := map[string]any{"revision": "after-rev", "outcome": "committed"}
		if id, _ := body["request_id"].(string); id != "" {
			resp["request_id"] = id
		}
		if n > 1 {
			resp["replayed"] = true
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
}

func cic24c2StudioApplyArgs(url string) string {
	return fmt.Sprintf(`{"studio_url":%q,"request_id":%q,"revision":"rev-before","source_revision":"src-before","generation":"7","intents":[{"kind":"setparam","entity":"param:bass.level","value":"-3dB"}]}`,
		url, strings.Repeat("a", 32))
}

// Task 3: studio_apply forwards all four fields; an identical resend
// replays through the bridge (Studio's receipt lookup is CIC-24c3, faked
// here at the HTTP boundary).
func TestCIC24c2MCPStudioApplyResendReplays(t *testing.T) {
	st := &cic24c2Studio{}
	srv := httptest.NewServer(http.HandlerFunc(st.handler))
	defer srv.Close()
	args := cic24c2StudioApplyArgs(srv.URL)
	first, isErr := mcpDocument(t, "studio_apply", args)
	if isErr || first["ok"] != true || first["outcome"] != "committed" {
		t.Fatalf("first studio_apply: isError=%v doc=%v", isErr, first)
	}
	again, isErr := mcpDocument(t, "studio_apply", args)
	if isErr || again["ok"] != true || again["outcome"] != "committed" || again["replayed"] != true {
		t.Fatalf("studio_apply resend should replay: isError=%v doc=%v", isErr, again)
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.bodies) != 2 {
		t.Fatalf("Studio calls = %d, want 2 (bridge forwards; receipt decides)", len(st.bodies))
	}
	for i, body := range st.bodies {
		for field, want := range map[string]string{"request_id": strings.Repeat("a", 32), "revision": "rev-before", "source_revision": "src-before", "generation": "7"} {
			if got, _ := body[field].(string); got != want {
				t.Fatalf("forwarded body %d field %s = %q, want %q (body %v)", i, field, got, want, body)
			}
		}
	}
}

// Task 3: classify by Studio's code, never assume an uncoded 409 is a
// revision mismatch; an unreachable Studio or invalid reply is unknown.
func TestCIC24c2MCPStudioApplyUncoded409IsNotRevisionMismatch(t *testing.T) {
	st := &cic24c2Studio{mode: "uncoded409"}
	srv := httptest.NewServer(http.HandlerFunc(st.handler))
	defer srv.Close()
	doc, isErr := mcpDocument(t, "studio_apply", cic24c2StudioApplyArgs(srv.URL))
	if !isErr {
		t.Fatalf("uncoded 409 should refuse: doc=%v", doc)
	}
	if code := documentError(doc); code == "revision_mismatch" {
		t.Fatalf("uncoded 409 reported as revision_mismatch: doc=%v", doc)
	}
	if doc["outcome"] != "unknown" {
		t.Fatalf("uncoded 409 outcome = %v, want unknown: doc=%v", doc["outcome"], doc)
	}

	st2 := &cic24c2Studio{mode: "invalid200"}
	srv2 := httptest.NewServer(http.HandlerFunc(st2.handler))
	defer srv2.Close()
	doc, isErr = mcpDocument(t, "studio_apply", cic24c2StudioApplyArgs(srv2.URL))
	if !isErr || doc["outcome"] != "unknown" {
		t.Fatalf("invalid Studio reply: isError=%v doc=%v, want unknown outcome", isErr, doc)
	}

	closed := httptest.NewServer(http.HandlerFunc(st.handler))
	deadURL := closed.URL
	closed.Close()
	doc, isErr = mcpDocument(t, "studio_apply", cic24c2StudioApplyArgs(deadURL))
	if !isErr || doc["outcome"] != "unknown" {
		t.Fatalf("unreachable Studio: isError=%v doc=%v, want unknown outcome", isErr, doc)
	}
}

// Task 3: a coded Studio refusal keeps its code and outcome.
func TestCIC24c2MCPStudioApplyCodedRefusalKeepsCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		fmt.Fprint(w, `{"error":"stale","code":"revision_mismatch","outcome":"refused"}`)
	}))
	defer srv.Close()
	doc, isErr := mcpDocument(t, "studio_apply", cic24c2StudioApplyArgs(srv.URL))
	if !isErr || documentError(doc) != "revision_mismatch" || doc["outcome"] != "refused" {
		t.Fatalf("coded refusal: isError=%v doc=%v", isErr, doc)
	}
	// Missing field names itself before any forward.
	doc, isErr = mcpDocument(t, "studio_apply", fmt.Sprintf(`{"studio_url":%q,"request_id":%q,"revision":"r","source_revision":"s","intents":[{"kind":"setparam"}]}`, srv.URL, strings.Repeat("b", 32)))
	if !isErr || documentError(doc) != "usage" || doc["outcome"] != "refused" || !strings.Contains(doc["error"].(map[string]any)["message"].(string), "generation") {
		t.Fatalf("studio_apply missing generation: isError=%v doc=%v", isErr, doc)
	}
}

// Finding 4: clip normalize and asset add previews never read the
// generation, so a corrupt publication.json cannot refuse them with read.
func TestCIC24c2ClipAndAssetPreviewsTolerateCorruptPublication(t *testing.T) {
	corrupt := func(t *testing.T, dir string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, ".cicada"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".cicada", "publication.json"), []byte("{torn"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("clip", func(t *testing.T) {
		dir, score := clipProject(t)
		corrupt(t, dir)
		doc, code, _ := runClip(t, score, "quiet", "--true-peak", "-1")
		if code != 0 || !doc.OK || doc.Written {
			t.Fatalf("clip preview with corrupt publication.json: code=%d doc=%+v", code, doc)
		}
	})
	t.Run("asset", func(t *testing.T) {
		dir, score, wav := assetProject(t)
		corrupt(t, dir)
		doc, code, _ := runAsset(t, wav, score, "--place", "--track", "gtr", "--at", "@3.1.1")
		if code != 0 || !doc.OK || doc.Written {
			t.Fatalf("asset preview with corrupt publication.json: code=%d doc=%+v err=%+v", code, doc, doc.Error)
		}
	})
}
