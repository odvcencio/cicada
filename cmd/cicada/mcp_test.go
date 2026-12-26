package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/internal/agentguide"
	"m31labs.dev/cicada/internal/mcpwire"
)

// TestMCPToolListBudget keeps the tool list small enough to sit in a model's
// context: names, descriptions and input schemas within 8,000 bytes, the whole
// list within 64,000, in a fixed order, and every description states the result
// cap.
func TestMCPToolListBudget(t *testing.T) {
	tools := mcpTools()
	readOnlySet := map[string]bool{"song": true, "check": true, "intents": true, "explain": true, "library": true, "params": true, "audition": true, "prove": true, "clip_timing": true, "studio_status": true, "studio_check_file": true, "studio_health": true, "studio_propose": true}
	brief, seen := 0, map[string]bool{}
	for _, tool := range tools {
		wantRO := readOnlySet[tool.Name]
		if seen[tool.Name] || tool.Annotations == nil || tool.Annotations.ReadOnlyHint != wantRO || tool.Annotations.DestructiveHint || tool.Annotations.OpenWorldHint {
			t.Errorf("tool %s: repeated or unexpected annotations %+v (want ReadOnly=%v)", tool.Name, tool.Annotations, wantRO)
		}
		if !strings.Contains(tool.Description, "256 KiB") || !strings.Contains(tool.Description, "too_large") {
			t.Errorf("tool %s: the description does not state the result cap", tool.Name)
		}
		seen[tool.Name] = true
		brief += len(tool.Name) + len(tool.Description) + len(tool.InputSchema)
	}
	whole, _ := json.Marshal(tools)
	t.Logf("tools/list: %d tools, %d bytes of names, descriptions and input schemas, %d bytes in all", len(tools), brief, len(whole))
	if brief > 8000 || len(whole) > 64000 {
		t.Fatalf("tool list is %d bytes brief, %d whole; budgets 8000 and 64000", brief, len(whole))
	}
	names := []string{}
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	if strings.Join(names, " ") != "song check intents explain library params new_song apply undo redo render audition prove clip_timing studio_status studio_check_file studio_propose studio_apply studio_health studio_transport studio_sound" {
		t.Fatalf("tools in order %v", names)
	}
}

func newMCPLiveStudioServer(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{
		"cicada.mod":  "project studio\ncicada 2\nentry \"main.cicada\"\n",
		"main.cicada": "cicada 2\ntitle \"Studio Bridge\"\ntempo 120\nkey a minor\n\ntrack bass acid { cutoff = 620Hz }\ntrack drums drums {}\n\npattern riff { a1 . c2 . e2 . a1 . }\npattern beat drums {\n  bd: x... x...\n  ch: ..x. ..x.\n}\nscene main { bass = riff drums = beat }\nsong { main }\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s, err := newStudio(filepath.Join(dir, "main.cicada"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.shutdown() })
	srv := httptest.NewServer(s.studioRoutes(false))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestMCPLiveStudioBridge(t *testing.T) {
	for _, bad := range []string{
		"http://example.com:8080",
		"http://169.254.169.254/latest",
		"http://10.0.0.1:8080",
		"ftp://127.0.0.1:8080",
		"http://127.0.0.1:8080/api/workspace",
	} {
		doc, isError := mcpDocument(t, "studio_status", `{"studio_url":`+string(mustMarshal(bad))+`}`)
		if !isError || documentError(doc) != "invalid_studio_url" {
			t.Fatalf("studio_status(%s): expected invalid_studio_url, got isError=%v doc=%v", bad, isError, doc)
		}
	}

	studioURL := newMCPLiveStudioServer(t)
	st, isError := mcpDocument(t, "studio_status", `{"studio_url":`+string(mustMarshal(studioURL))+`}`)
	if isError || st["schema"] != studioStatusSchema || st["valid"] != true || st["revision"] == "" {
		t.Fatalf("studio_status: isError=%v doc=%v", isError, st)
	}
	rev0, _ := st["revision"].(string)
	srcRev0, _ := st["source_revision"].(string)

	prop, isError := mcpDocument(t, "studio_propose", `{"studio_url":`+string(mustMarshal(studioURL))+`,"revision":`+string(mustMarshal(rev0))+`,"source_revision":`+string(mustMarshal(srcRev0))+`,"intents":[{"kind":"setparam","entity":"param:bass.level","value":"-4dB"}]}`)
	if isError || prop["schema"] != studioProposeSchema || prop["ok"] != true || prop["dry_run"] != true || !strings.Contains(prop["diff"].(string), "-4dB") {
		t.Fatalf("studio_propose: isError=%v doc=%v", isError, prop)
	}

	applied, isError := mcpDocument(t, "studio_apply", `{"studio_url":`+string(mustMarshal(studioURL))+`,"revision":`+string(mustMarshal(rev0))+`,"source_revision":`+string(mustMarshal(srcRev0))+`,"request_id":`+string(mustMarshal(cic24c1ID(t)))+`,"generation":"0","intents":[{"kind":"setparam","entity":"param:bass.level","value":"-4dB"}],"author":"agent"}`)
	if isError || applied["schema"] != studioApplySchema || applied["ok"] != true || applied["revision_after"] == "" || applied["revision_after"] == rev0 {
		t.Fatalf("studio_apply intents: isError=%v doc=%v", isError, applied)
	}
	rev1, _ := applied["revision_after"].(string)
	srcRev1, _ := applied["source_revision"].(string)

	shaped, isError := mcpDocument(t, "studio_apply", `{"studio_url":`+string(mustMarshal(studioURL))+`,"revision":`+string(mustMarshal(rev1))+`,"source_revision":`+string(mustMarshal(srcRev1))+`,"request_id":`+string(mustMarshal(cic24c1ID(t)))+`,"generation":"1","create_action":"shape","params":{"track":"bass","direction":"brighter"}}`)
	if isError || shaped["schema"] != studioApplySchema || shaped["ok"] != true || shaped["action"] != "create:shape" || shaped["revision_after"] == rev1 {
		t.Fatalf("studio_apply create_action: isError=%v doc=%v", isError, shaped)
	}
}

func TestMCPClosedLoopCreationAndUndoRedo(t *testing.T) {
	root := inTempWorkingDirectory(t)
	if err := newProject("demo", os.WriteFile); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CICADA_LIBRARY", t.TempDir())
	startMCPIn(t, filepath.Join(root, "demo"), false)

	created, isError := mcpDocument(t, "new_song", `{"path":"sketch.cicada","title":"MCP Sketch"}`)
	if isError || created["schema"] != newSongSchema || created["score"] != "sketch.cicada" || created["revision"] == "" {
		t.Fatalf("new_song: isError=%v doc=%v", isError, created)
	}
	rev0, _ := created["revision"].(string)

	// Duplicate new_song refuses without overwriting.
	dup, isError := mcpDocument(t, "new_song", `{"path":"sketch.cicada"}`)
	if !isError || documentError(dup) != "destination_exists" {
		t.Fatalf("duplicate new_song: isError=%v doc=%v", isError, dup)
	}

	// Templated new_song creates valid curated starter inside root, and unknown template refuses.
	tmplDoc, isError := mcpDocument(t, "new_song", `{"path":"jungle.cicada","title":"My Jungle","template":"liquid-jungle"}`)
	if isError || tmplDoc["schema"] != newSongSchema || tmplDoc["score"] != "jungle.cicada" || tmplDoc["revision"] == "" {
		t.Fatalf("templated new_song: isError=%v doc=%v", isError, tmplDoc)
	}
	tmplData, err := os.ReadFile("jungle.cicada")
	if err != nil || !strings.Contains(string(tmplData), `title "My Jungle"`) || !strings.Contains(string(tmplData), "tempo 170") {
		t.Fatalf("unexpected templated score:\n%s\nerr=%v", string(tmplData), err)
	}
	badTmpl, isError := mcpDocument(t, "new_song", `{"path":"bad.cicada","template":"nosuch-genre"}`)
	if !isError || documentError(badTmpl) != "unknown_template" {
		t.Fatalf("unknown template new_song: isError=%v doc=%v", isError, badTmpl)
	}

	// Path traversal out of root is refused on render and apply.
	badRender, isError := mcpDocument(t, "render", `{"score":"sketch.cicada","output":"../escape.wav"}`)
	if !isError || documentError(badRender) != "path_outside_root" {
		t.Fatalf("render outside root: isError=%v doc=%v", isError, badRender)
	}

	// Apply an edit via MCP with revision check.
	applyIntents := `,"intents":[{"kind":"setparam","entity":"param:bass.level","value":"-3dB"}]`
	applied, isError := mcpDocument(t, "apply", mcpKeyedWrite(t, "apply", "sketch.cicada", applyIntents, applyIntents+`,"author":"mcp-test"`))
	if isError || applied["schema"] != applySchema || applied["written"] != true || applied["changed"] != true {
		t.Fatalf("mcp apply: isError=%v doc=%v", isError, applied)
	}
	rev1, _ := applied["revision_after"].(string)

	// Audition and render inside root.
	aud, isError := mcpDocument(t, "audition", `{"score":"sketch.cicada","bars":2,"no_bands":true}`)
	if isError || aud["schema"] != "cicada.audition.v1" {
		t.Fatalf("mcp audition: isError=%v doc=%v", isError, aud)
	}
	ren, isError := mcpDocument(t, "render", `{"score":"sketch.cicada","output":"mix.wav","bars":2,"tail":"0s","loudness":-14}`)
	if isError || ren["schema"] != renderSchema || ren["ok"] != true {
		t.Fatalf("mcp render: isError=%v doc=%v", isError, ren)
	}

	// Undo & redo restore exact revisions.
	undone, isError := mcpDocument(t, "undo", mcpKeyedWrite(t, "undo", "sketch.cicada", "", ""))
	if isError || undone["written"] != true || undone["revision_after"] != rev0 {
		t.Fatalf("mcp undo: isError=%v doc=%v", isError, undone)
	}
	redone, isError := mcpDocument(t, "redo", mcpKeyedWrite(t, "redo", "sketch.cicada", "", ""))
	if isError || redone["written"] != true || redone["revision_after"] != rev1 {
		t.Fatalf("mcp redo: isError=%v doc=%v", isError, redone)
	}
}

func TestMCPMacroStateAndReferenceAudition(t *testing.T) {
	root := inTempWorkingDirectory(t)
	if err := newProject("demo", os.WriteFile); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CICADA_LIBRARY", t.TempDir())
	startMCPIn(t, filepath.Join(root, "demo"), false)

	liveScore := `cicada 2
title "Live MCP Parity"
tempo 120
key c minor
track bass acid { cutoff = 620Hz }
track drums drums {}
live {
  macro intensity = 0.25 smooth 100ms
  layers intensity {
    drums >= 0.1
    bass >= 0.6
  }
  state drive = alt
}
pattern bass_pat { 1^ . 5 . | 1 . 5 . }
pattern drum_pat drums {
  bd: X... x... X... x...
}
scene main { drums = drum_pat }
scene alt {
  drums = drum_pat
  bass = bass_pat
}
song { main*2 }
`
	if err := os.WriteFile("live.cicada", []byte(liveScore), 0o644); err != nil {
		t.Fatal(err)
	}

	// Render with macros + state matches CLI renderJSONMain --macro/--state.
	renDoc, isError := mcpDocument(t, "render", `{"score":"live.cicada","output":"ref.wav","bars":1,"tail":"0s","macros":{"intensity":0.9},"state":"drive"}`)
	wantRen := commandJSON(t, "render macro+state", func(w io.Writer) error {
		_ = renderJSONMain("render", []string{"live.cicada", "-o", "cli-ref.wav", "--bars", "1", "--tail", "0s", "--macro", "intensity=0.9", "--state", "drive"}, w, io.Discard)
		return nil
	}).(map[string]any)
	if isError || renDoc["ok"] != true {
		t.Fatalf("mcp render macro+state failed: isError=%v doc=%s", isError, mustMarshal(renDoc))
	}
	wantOutputs, _ := wantRen["outputs"].([]any)
	if len(wantOutputs) == 0 {
		t.Fatalf("cli render macro+state produced no outputs: %s", mustMarshal(wantRen))
	}
	wantOutputs[0].(map[string]any)["path"] = "ref.wav"
	// Every render that names an output reports its delivery, which names
	// the same path.
	if delivery, ok := wantRen["delivery"].(map[string]any); ok {
		delivery["path"] = "ref.wav"
	}
	if !bytes.Equal(mustMarshal(renDoc), mustMarshal(wantRen)) {
		t.Fatalf("mcp render macro+state differs:\ngot=%s\nwant=%s", mustMarshal(renDoc), mustMarshal(wantRen))
	}

	// Unknown macro & state return structured CLI error codes.
	if badMacro, bad := mcpDocument(t, "render", `{"score":"live.cicada","output":"bad.wav","macros":{"nosuch":0.5}}`); !bad || documentError(badMacro) != "unknown_macro" {
		t.Fatalf("unknown macro: isError=%v doc=%v", bad, badMacro)
	}
	if badState, bad := mcpDocument(t, "audition", `{"score":"live.cicada","bars":1,"no_bands":true,"state":"nosuch"}`); !bad || documentError(badState) != "unknown_state" {
		t.Fatalf("unknown state: isError=%v doc=%v", bad, badState)
	}

	// Audition with macros + state + against matches auditionCommand.
	audDoc, isError := mcpDocument(t, "audition", `{"score":"live.cicada","bars":1,"no_bands":true,"macros":{"intensity":0.9},"state":"drive","against":"ref.wav"}`)
	wantAud := commandJSON(t, "audition macro+state+against", func(w io.Writer) error {
		return auditionCommand([]string{"live.cicada", "--json", "--bars", "1", "--no-bands", "--macro", "intensity=0.9", "--state", "drive", "--against", "ref.wav"}, w, io.Discard)
	})
	if isError || !bytes.Equal(mustMarshal(audDoc), mustMarshal(wantAud)) {
		t.Fatalf("mcp audition macro+state+against: isError=%v\ngot=%s\nwant=%s", isError, mustMarshal(audDoc), mustMarshal(wantAud))
	}
	refObj, _ := audDoc["reference"].(map[string]any)
	bands, _ := refObj["bands"].([]any)
	if refObj == nil || refObj["path"] != "ref.wav" || refObj["integrated_lufs"] == nil || len(bands) != 7 {
		t.Fatalf("expected 7-band reference report, got %v", audDoc["reference"])
	}

	// Missing reference inside root -> invalid_reference; outside root -> path_outside_root.
	if missingRef, bad := mcpDocument(t, "audition", `{"score":"live.cicada","bars":1,"against":"missing.wav"}`); !bad || documentError(missingRef) != "invalid_reference" {
		t.Fatalf("missing reference: isError=%v doc=%v", bad, missingRef)
	}
	if escapeRef, bad := mcpDocument(t, "audition", `{"score":"live.cicada","bars":1,"against":"../escape.wav"}`); !bad || documentError(escapeRef) != "path_outside_root" {
		t.Fatalf("escape reference: isError=%v doc=%v", bad, escapeRef)
	}
}

// mcpDocument calls a tool in process and returns its document.
func mcpDocument(t *testing.T, name, arguments string) (map[string]any, bool) {
	t.Helper()
	result, err := mcpCall(name, json.RawMessage(arguments))
	if err != nil {
		t.Fatalf("%s %s: %v", name, arguments, err)
	}
	var document map[string]any
	if err := json.Unmarshal(result.Document, &document); err != nil {
		t.Fatalf("%s %s: %v", name, arguments, err)
	}
	return document, result.IsError
}

func documentError(document map[string]any) string {
	failure, _ := document["error"].(map[string]any)
	code, _ := failure["code"].(string)
	return code
}

// startMCPIn prepares the process as cicada mcp --root root does, and
// restores the working folder and CICADA_LIBRARY after the test.
func startMCPIn(t *testing.T, root string, allowUserLibrary bool) {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(wd)
	t.Setenv("CICADA_LIBRARY", os.Getenv("CICADA_LIBRARY"))
	cleanup, err := mcpStart(root, allowUserLibrary)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
}

// commandJSON runs a command's function and decodes the JSON it printed.
func commandJSON(t *testing.T, label string, run func(w io.Writer) error) any {
	t.Helper()
	var stdout bytes.Buffer
	_ = run(&stdout)
	var document any
	if err := json.Unmarshal(stdout.Bytes(), &document); err != nil {
		t.Fatalf("%s printed no JSON: %v %q", label, err, stdout.String())
	}
	return document
}

// TestMCPToolsReturnTheCommandDocuments calls every tool, refusals included,
// in a new project and requires, by value, the document its command prints in
// the same folder, and each resource to be the text its command prints, so
// the two cannot drift.
func TestMCPToolsReturnTheCommandDocuments(t *testing.T) {
	root := inTempWorkingDirectory(t)
	if err := newProject("demo", os.WriteFile); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CICADA_LIBRARY", t.TempDir())
	startMCPIn(t, filepath.Join(root, "demo"), false)
	if err := os.WriteFile("bad.cicada", []byte("cicada 2\ntrack bass acid {}\npattern riff { a1 . }\nscene main { bass = rif }\nsong { main }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	check := func(args ...string) func(io.Writer) error {
		return func(w io.Writer) error { return checkCommand(args, w, io.Discard) }
	}
	params := func(args ...string) func(io.Writer) error {
		return func(w io.Writer) error { return paramsCommand(args, w) }
	}
	for _, tc := range []struct {
		tool, arguments string
		isError         bool
		command         func(io.Writer) error
	}{
		{"song", `{}`, false, func(w io.Writer) error { return songCommand([]string{"--json"}, w) }},
		{"song", `{"score":"main.cicada"}`, false, func(w io.Writer) error { return songCommand([]string{"--json", "main.cicada"}, w) }},
		{"song", `{"score":"main.cicada","include":["source","symbols","structure"]}`, false, func(w io.Writer) error {
			return songCommand([]string{"--json", "--include", "source,symbols,structure", "main.cicada"}, w)
		}},
		{"song", `{"score":"missing.cicada"}`, true, func(w io.Writer) error { return songCommand([]string{"--json", "missing.cicada"}, w) }},
		{"check", `{}`, true, check("--json")},
		{"check", `{"score":"main.cicada"}`, false, check("--json", "main.cicada")},
		{"check", `{"score":"main.cicada","profile":"browser"}`, false, check("--json", "--profile", "browser", "main.cicada")},
		{"check", `{"score":"main.cicada","profile":"wam2"}`, false, check("--json", "--profile", "wam2", "main.cicada")},
		{"check", `{"score":"main.cicada","profile":"wam2","midi_track":"missing"}`, true, check("--json", "--profile", "wam2", "--midi-track", "missing", "main.cicada")},
		{"check", `{"score":"bad.cicada"}`, true, check("--json", "bad.cicada")},
		{"intents", `{}`, false, func(w io.Writer) error { return intentsCommand([]string{"--json", "--index"}, w) }},
		{"intents", `{"kinds":["setparam"]}`, false, func(w io.Writer) error { return intentsCommand([]string{"--json", "setparam"}, w) }},
		{"intents", `{"kinds":["nosuch"]}`, true, func(w io.Writer) error { return intentsCommand([]string{"--json", "nosuch"}, w) }},
		{"explain", `{"diagnostic":"CICADA-PARAM"}`, false, func(w io.Writer) error { return diagnosticsCommand([]string{"--json", "CICADA-PARAM"}, w) }},
		{"explain", `{"diagnostic":"param"}`, false, func(w io.Writer) error { return diagnosticsCommand([]string{"--json", "param"}, w) }},
		{"explain", `{"diagnostic":"CICADA-NOSUCH"}`, true, func(w io.Writer) error { return diagnosticsCommand([]string{"--json", "CICADA-NOSUCH"}, w) }},
		{"explain", `{"construct":"pattern"}`, false, func(w io.Writer) error { return explain(w, "pattern", true) }},
		{"explain", `{"construct":"track.mixer"}`, false, func(w io.Writer) error { return explain(w, "track.mixer", true) }},
		{"library", `{}`, false, func(w io.Writer) error { return libCommand([]string{"list", "--json"}, w) }},
		{"library", `{"path":"std/drums"}`, false, func(w io.Writer) error { return libCommand([]string{"show", "std/drums", "--json"}, w) }},
		{"library", `{"path":"nosuch/lib"}`, true, func(w io.Writer) error { return libCommand([]string{"show", "nosuch/lib", "--json"}, w) }},
		{"params", `{}`, false, params("--json", "--index")},
		{"params", `{"voice":"fm_bass"}`, false, params("--json", "--voice", "fm_bass")},
		{"params", `{"voice":"fm","scope":"patch","control":"fm_ep.op2"}`, false, params("--json", "--voice", "fm", "--scope", "patch", "fm_ep.op2")},
		{"params", `{"scope":"effect"}`, false, params("--json", "--scope", "effect")},
		{"params", `{"voice":"delay"}`, true, params("--json", "--voice", "delay")},
		{"params", `{"scope":"nosuch"}`, true, params("--json", "--scope", "nosuch")},
	} {
		document, isError := mcpDocument(t, tc.tool, tc.arguments)
		want := commandJSON(t, tc.tool+" "+tc.arguments, tc.command)
		if isError != tc.isError || !bytes.Equal(mustMarshal(document), mustMarshal(want)) {
			t.Errorf("%s %s (isError %v) differs from its command:\n%s\n%s", tc.tool, tc.arguments, isError, mustMarshal(document), mustMarshal(want))
		}
	}

	// intents with several kinds is the intents of each kind, in order, in one
	// document.
	document, isError := mcpDocument(t, "intents", `{"kinds":["setparam","togglestep"]}`)
	first := commandJSON(t, "intents setparam", func(w io.Writer) error { return intentsCommand([]string{"--json", "setparam"}, w) }).(map[string]any)
	second := commandJSON(t, "intents togglestep", func(w io.Writer) error { return intentsCommand([]string{"--json", "togglestep"}, w) }).(map[string]any)
	first["intents"] = append(first["intents"].([]any), second["intents"].([]any)...)
	if isError || !bytes.Equal(mustMarshal(document), mustMarshal(first)) {
		t.Errorf("intents of two kinds differs from the two documents of intents --json:\n%s", mustMarshal(document))
	}

	// params without arguments is the index; with a filter, the controls.
	if document, isError := mcpDocument(t, "params", `{}`); isError || document["schema"] != paramsIndexSchema {
		t.Errorf("params without arguments: %v %v", isError, document["schema"])
	}
	if document, isError := mcpDocument(t, "params", `{"voice":"fm_bass"}`); isError || document["schema"] != paramsSchema {
		t.Errorf("params with a voice: %v %v", isError, document["schema"])
	}

	// Each resource is the text its command prints.
	for _, tc := range []struct {
		uri  string
		args []string
	}{{mcpQuickStartURI, nil}, {mcpReferenceURI, []string{"reference"}}} {
		contents, err := mcpRead(tc.uri)
		var stdout bytes.Buffer
		if code := agentsCommand(tc.args, &stdout, io.Discard); err != nil || code != 0 || contents.Text != stdout.String() || contents.URI != tc.uri || contents.MimeType != "text/markdown" {
			t.Errorf("resource %s differs from cicada agents %v: %v", tc.uri, tc.args, err)
		}
	}
	listed := mcpResources()
	if len(listed) != 2 || listed[0].URI != mcpQuickStartURI || listed[0].Size != len(agentguide.QuickStart) || listed[1].Size != len(agentsReference()) {
		t.Errorf("resources/list: %+v", listed)
	}
	if _, err := mcpRead("cicada://guide/nosuch"); !errors.Is(err, mcpwire.ErrResourceNotFound) {
		t.Errorf("an unknown resource: %v", err)
	}

	// Refusals: a path out of the root, a field no tool takes, an unknown
	// tool, arguments that are not an object.
	for _, arguments := range []string{`{"score":"../x.cicada"}`, `{"score":"/abs.cicada"}`, `{"score":"main.txt"}`} {
		if document, isError := mcpDocument(t, "song", arguments); !isError || documentError(document) != "path_outside_root" || document["schema"] != songSchema {
			t.Fatalf("song %s: %v %v", arguments, isError, document)
		}
	}
	if document, isError := mcpDocument(t, "check", `{"scores":"main.cicada"}`); !isError || documentError(document) != "usage" {
		t.Fatalf("an unknown field: %v %v", isError, document)
	}
	if document, isError := mcpDocument(t, "params", `{"filter":"mix"}`); !isError || documentError(document) != "usage" {
		t.Fatalf("params with an argument: %v %v", isError, document)
	}
	var toolErr *mcpwire.ToolError
	if _, err := mcpCall("nosuch", json.RawMessage(`{}`)); !errors.As(err, &toolErr) || toolErr.Code != mcpwire.CodeInvalidParams {
		t.Fatalf("an unknown tool: %v", err)
	}
	if _, err := mcpCall("check", json.RawMessage(`[]`)); !errors.As(err, &toolErr) {
		t.Fatalf("arguments that are not an object: %v", err)
	}
}

// TestMCPRefusesFlagShapedArguments: no value an agent sends is read as a
// command-line flag, and intents describes at most eight kinds.
func TestMCPRefusesFlagShapedArguments(t *testing.T) {
	root := inTempWorkingDirectory(t)
	if err := newProject("demo", os.WriteFile); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CICADA_LIBRARY", t.TempDir())
	startMCPIn(t, filepath.Join(root, "demo"), false)
	for _, tc := range []struct{ tool, arguments, schema string }{
		{"intents", `{"kinds":["--json"]}`, intentsSchema},
		{"intents", `{"kinds":["--index"]}`, intentsSchema},
		{"intents", `{"kinds":["setparam","--json"]}`, intentsSchema},
		{"intents", `{"kinds":["a","b","c","d","e","f","g","h","i"]}`, intentsSchema},
		{"explain", `{"diagnostic":"--json"}`, explainSchema},
		{"explain", `{"construct":"-x"}`, explainSchema},
		{"library", `{"path":"--json"}`, librarySchema},
		{"song", `{"score":"main.cicada","include":["-x"]}`, songSchema},
		{"check", `{"score":"--json"}`, checkSchema},
	} {
		if document, isError := mcpDocument(t, tc.tool, tc.arguments); !isError || documentError(document) != "usage" || document["schema"] != tc.schema {
			t.Errorf("%s %s: %v %v", tc.tool, tc.arguments, isError, document)
		}
	}
}

// TestMCPResultCap refuses a result over 256 KiB with too_large, in the
// tool's own format, with a hint on narrowing the request.
func TestMCPResultCap(t *testing.T) {
	root := inTempWorkingDirectory(t)
	if err := newProject("demo", os.WriteFile); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CICADA_LIBRARY", t.TempDir())
	startMCPIn(t, filepath.Join(root, "demo"), false)
	if err := os.WriteFile("big.cicada", bytes.Repeat([]byte("// a long comment line\n"), 300<<10/23), 0o644); err != nil {
		t.Fatal(err)
	}
	document, isError := mcpDocument(t, "song", `{"score":"big.cicada"}`)
	failure, _ := document["error"].(map[string]any)
	message, _ := failure["message"].(string)
	if !isError || document["schema"] != songSchema || documentError(document) != "too_large" || !strings.Contains(message, "262144") || !strings.Contains(message, "ask for one score") {
		t.Fatalf("a result over the cap: %v %v", isError, document)
	}
	var eight []string
	for _, info := range edits.Catalog()[:mcpMaxKinds] {
		eight = append(eight, info.Kind)
	}
	if document, isError := mcpDocument(t, "intents", string(mustMarshal(map[string]any{"kinds": eight}))); isError {
		t.Fatalf("eight kinds fit under the cap: %v", document)
	}
}

// TestMCPRootConfinement: the root must be a project's own folder, and no tool
// reads or names a path outside it.
func TestMCPRootConfinement(t *testing.T) {
	root := inTempWorkingDirectory(t)
	if err := newProject("demo", os.WriteFile); err != nil {
		t.Fatal(err)
	}
	userLibrary := t.TempDir()
	t.Setenv("CICADA_LIBRARY", userLibrary)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.cicada"), []byte("cicada 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "demo", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := libNewCommand([]string{"demo/tone"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := newProject("linked", os.WriteFile); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "linked", "lib")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ root, want string }{
		{filepath.Join(root, "demo", "sub"), "inside the project"},
		{filepath.Join(userLibrary, "demo", "tone"), "is the library"},
		{filepath.Join(root, "linked"), "lib leaves the root through a symbolic link"},
		{filepath.Join(root, "nosuch"), "nosuch"},
	} {
		t.Chdir(root)
		cleanup, err := mcpStart(tc.root, false)
		if err == nil {
			cleanup()
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("mcpStart(%s): %v, want %q", tc.root, err, tc.want)
		}
	}

	t.Chdir(root)
	startMCPIn(t, filepath.Join(root, "demo"), false)
	if err := os.Symlink(filepath.Join(outside, "secret.cicada"), "escape.cicada"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, "away"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ tool, arguments, code string }{
		{"song", `{"score":"escape.cicada"}`, "path_outside_root"},
		{"check", `{"score":"escape.cicada"}`, "path_outside_root"},
		{"song", `{"score":"away/secret.cicada"}`, "path_outside_root"},
		{"library", `{"path":"../outside"}`, "unknown_library"},
		{"library", `{"path":"demo/tone"}`, "unknown_library"},
	} {
		if document, isError := mcpDocument(t, tc.tool, tc.arguments); !isError || documentError(document) != tc.code {
			t.Errorf("%s %s: %v %v", tc.tool, tc.arguments, isError, document)
		}
	}
	// Every path a result names is relative to the root, with forward slashes.
	for _, arguments := range []string{`{}`, `{"score":"main.cicada"}`} {
		for _, tool := range []string{"song", "check"} {
			document, _ := mcpDocument(t, tool, arguments)
			text := string(mustMarshal(document))
			if strings.Contains(text, root) || strings.Contains(text, outside) || strings.Contains(text, `\\`) || strings.Contains(text, "secret") {
				t.Errorf("%s %s names a path outside the root: %s", tool, arguments, text)
			}
		}
	}
}

// TestMCPUserLibraryIsOffByDefault: the server reads the user library only
// with --allow-user-library, and then does not name its folder.
func TestMCPUserLibraryIsOffByDefault(t *testing.T) {
	root := inTempWorkingDirectory(t)
	if err := newProject("demo", os.WriteFile); err != nil {
		t.Fatal(err)
	}
	userLibrary := t.TempDir()
	t.Setenv("CICADA_LIBRARY", userLibrary)
	if err := libNewCommand([]string{"demo/tone"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	listed := func() string {
		document, isError := mcpDocument(t, "library", `{}`)
		if isError {
			t.Fatalf("library: %v", document)
		}
		return string(mustMarshal(document))
	}

	startMCPIn(t, filepath.Join(root, "demo"), false)
	stand := os.Getenv("CICADA_LIBRARY")
	if stand == userLibrary || stand == "" {
		t.Fatalf("CICADA_LIBRARY is %q; the server must point it at an empty folder", stand)
	}
	if text := listed(); strings.Contains(text, "demo/tone") || !strings.Contains(text, "std/drums") {
		t.Fatalf("the user library was read by default: %s", text)
	}
	if document, isError := mcpDocument(t, "library", `{"path":"demo/tone"}`); !isError || documentError(document) != "unknown_library" {
		t.Fatalf("library demo/tone by default: %v %v", isError, document)
	}

	t.Setenv("CICADA_LIBRARY", userLibrary)
	t.Chdir(root)
	cleanup, err := mcpStart(filepath.Join(root, "demo"), true)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if text := listed(); !strings.Contains(text, `{"kind":"user","path":"demo/tone"}`) {
		t.Fatalf("--allow-user-library: %s", text)
	}
	document, isError := mcpDocument(t, "library", `{"path":"demo/tone"}`)
	shown, _ := document["library"].(map[string]any)
	if isError || shown["kind"] != "user" || shown["root"] != "" || shown["sha256"] == "" || strings.Contains(string(mustMarshal(document)), userLibrary) {
		t.Fatalf("library demo/tone with --allow-user-library: %v %v", isError, document)
	}
}

// TestMCPStartRemovesItsEmptyFolder: the stand-in for the user library is
// removed when the server stops.
func TestMCPStartRemovesItsEmptyFolder(t *testing.T) {
	root := inTempWorkingDirectory(t)
	if err := newProject("demo", os.WriteFile); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	t.Setenv("CICADA_LIBRARY", "")
	cleanup, err := mcpStart(filepath.Join(root, "demo"), false)
	if err != nil {
		t.Fatal(err)
	}
	stand := os.Getenv("CICADA_LIBRARY")
	if entries, err := os.ReadDir(stand); err != nil || len(entries) != 0 {
		t.Fatalf("the stand-in %s: %v %v", stand, entries, err)
	}
	cleanup()
	if _, err := os.Stat(stand); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the stand-in %s was not removed: %v", stand, err)
	}
}

// mustMarshal encodes a decoded document with sorted keys, so two documents
// compare by value.
func mustMarshal(v any) []byte {
	data, _ := json.Marshal(v)
	return data
}

// TestSongAndLibraryJSON covers song --json and lib list|show --json, and
// that explain --json names its format.
func TestSongAndLibraryJSON(t *testing.T) {
	root := inTempWorkingDirectory(t)
	if err := newProject("demo", os.WriteFile); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root + "/demo")
	t.Setenv("CICADA_LIBRARY", t.TempDir())
	var stdout bytes.Buffer
	if err := songCommand([]string{"--json", "main.cicada"}, &stdout); err != nil {
		t.Fatal(err)
	}
	var song songDocument
	source, _ := os.ReadFile("main.cicada")
	if err := json.Unmarshal(stdout.Bytes(), &song); err != nil || song.Schema != songSchema || song.File != "main.cicada" || song.Source == nil || *song.Source != string(source) || song.Revision == "" {
		t.Fatalf("song --json: %v %+v", err, song)
	}
	stdout.Reset()
	if err := songCommand([]string{"--json", "--include", "nosuch", "main.cicada"}, &stdout); err == nil || !strings.Contains(stdout.String(), `"code": "usage"`) {
		t.Fatalf("song --include nosuch: %v %s", err, stdout.String())
	}
	stdout.Reset()
	if err := songCommand([]string{"--json", "missing.cicada"}, &stdout); err == nil || !strings.Contains(stdout.String(), `"code": "unreadable_score"`) {
		t.Fatalf("song of a missing score: %v %s", err, stdout.String())
	}
	stdout.Reset()
	if err := libCommand([]string{"list", "--json"}, &stdout); err != nil || !strings.Contains(stdout.String(), `"schema": "cicada.library.v1"`) || !strings.Contains(stdout.String(), `"path": "std/drums"`) {
		t.Fatalf("lib list --json: %v %s", err, stdout.String())
	}
	stdout.Reset()
	if err := libCommand([]string{"show", "nosuch/lib", "--json"}, &stdout); err == nil || !strings.Contains(stdout.String(), `"code": "unknown_library"`) {
		t.Fatalf("lib show of an unknown library: %v %s", err, stdout.String())
	}
	stdout.Reset()
	if err := explain(&stdout, "pattern.steps", true); err != nil || !strings.Contains(stdout.String(), `"schema": "cicada.explain.v1"`) || !strings.Contains(stdout.String(), `"name": "steps"`) {
		t.Fatalf("explain pattern.steps --json: %v %s", err, stdout.String())
	}
}
