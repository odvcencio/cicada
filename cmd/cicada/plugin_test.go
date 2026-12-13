package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func compilePluginCLIFixtures(t *testing.T) (workerPath, instrumentCLAP, effectCLAP string) {
	t.Helper()
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler cc not found")
	}
	root := repositoryRoot()
	inc := os.Getenv("CLAP_INCLUDE")
	if inc == "" {
		inc = filepath.Join(root, "tools", "clap-freeze", "include")
	}
	if _, err := os.Stat(filepath.Join(inc, "clap", "clap.h")); err != nil {
		t.Skip("CLAP headers not found")
	}
	binDir := t.TempDir()
	compile := func(out string, args ...string) string {
		t.Helper()
		full := append([]string{"-std=c11", "-O2", "-Wall", "-Wextra", "-I" + inc}, args...)
		full = append(full, "-o", out)
		cmd := exec.Command(cc, full...)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("compile %s: %v\n%s", out, err, output)
		}
		return out
	}
	workerPath = compile(filepath.Join(binDir, "cicada-clap-worker"),
		filepath.Join(root, "tools", "clap-freeze", "worker.c"), "-ldl", "-lm")
	instrumentCLAP = compile(filepath.Join(binDir, "instrument.clap"),
		"-shared", "-fPIC", filepath.Join(root, "tools", "clap-freeze", "testdata", "instrument.c"))
	effectCLAP = compile(filepath.Join(binDir, "effect.clap"),
		"-shared", "-fPIC", filepath.Join(root, "tools", "clap-freeze", "testdata", "effect.c"), "-lm")
	t.Setenv("CICADA_CLAP_WORKER", workerPath)
	return workerPath, instrumentCLAP, effectCLAP
}

func TestPluginCLIDiscoverInspectFreezeUnfreeze(t *testing.T) {
	_, instrumentCLAP, effectCLAP := compilePluginCLIFixtures(t)

	// 1. plugin list --dir ... --json
	pluginDir := t.TempDir()
	for _, src := range []string{instrumentCLAP, effectCLAP} {
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pluginDir, filepath.Base(src)), data, 0755); err != nil {
			t.Fatal(err)
		}
	}
	var stdout, stderr bytes.Buffer
	if code := pluginCommand([]string{"list", "--dir", pluginDir, "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("plugin list failed (%d): %s", code, stderr.String())
	}
	var listDoc pluginDocument
	if err := json.Unmarshal(stdout.Bytes(), &listDoc); err != nil {
		t.Fatalf("plugin list JSON: %v\n%s", err, stdout.String())
	}
	if listDoc.Schema != pluginSchema || listDoc.Command != "list" || len(listDoc.Plugins) != 2 {
		t.Fatalf("unexpected plugin list doc: %+v", listDoc)
	}

	// 2. plugin inspect <effect.clap> --json
	stdout.Reset()
	stderr.Reset()
	if code := pluginCommand([]string{"inspect", effectCLAP, "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("plugin inspect failed (%d): %s", code, stderr.String())
	}
	var inspDoc pluginDocument
	if err := json.Unmarshal(stdout.Bytes(), &inspDoc); err != nil {
		t.Fatalf("plugin inspect JSON: %v\n%s", err, stdout.String())
	}
	if inspDoc.Schema != pluginSchema || inspDoc.Command != "inspect" || len(inspDoc.Parameters) != 2 {
		t.Fatalf("unexpected inspect doc: %+v", inspDoc)
	}
	if inspDoc.Parameters[0].Name != "Gain" || inspDoc.Parameters[1].Name != "Drive" {
		t.Fatalf("unexpected inspected parameters: %+v", inspDoc.Parameters)
	}

	// 3. plugin freeze (preview without --write, then --write) + unfreeze
	projDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(projDir, "cicada.mod"), []byte("project plugintest\ncicada 2\nentry \"main.cicada\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	origScore := "cicada 2\ntempo 120\ntrack bass fm_bass {}\npattern riff { c2 . g2 . }\nscene main { bass = riff }\nsong { main }\n"
	scorePath := filepath.Join(projDir, "main.cicada")
	if err := os.WriteFile(scorePath, []byte(origScore), 0644); err != nil {
		t.Fatal(err)
	}

	// Preview mode (no --write) must not modify scorePath.
	stdout.Reset()
	stderr.Reset()
	outDir := filepath.Join(projDir, "frozen")
	if code := pluginCommand([]string{"freeze", scorePath, "--track", "bass", "--plugin", effectCLAP, "--effect", "--param", "Gain=1.5", "--tail", "100ms", "--out", outDir, "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("plugin freeze preview failed (%d): %s", code, stderr.String())
	}
	var previewDoc pluginDocument
	if err := json.Unmarshal(stdout.Bytes(), &previewDoc); err != nil {
		t.Fatalf("plugin freeze JSON: %v\n%s", err, stdout.String())
	}
	if previewDoc.Mode != "effect" || previewDoc.ScoreWritten == nil || *previewDoc.ScoreWritten || previewDoc.Diff == "" {
		t.Fatalf("unexpected freeze preview doc: %+v", previewDoc)
	}
	currentBytes, _ := os.ReadFile(scorePath)
	if string(currentBytes) != origScore {
		t.Fatal("preview freeze modified score without --write")
	}

	// Write mode (--write) updates scorePath and checks cleanly.
	stdout.Reset()
	stderr.Reset()
	if code := pluginCommand([]string{"freeze", scorePath, "--track", "bass", "--plugin", instrumentCLAP, "--tail", "100ms", "--out", outDir, "--write", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("plugin freeze --write failed (%d): %s", code, stderr.String())
	}
	var freezeDoc pluginDocument
	if err := json.Unmarshal(stdout.Bytes(), &freezeDoc); err != nil {
		t.Fatalf("plugin freeze --write JSON: %v\n%s", err, stdout.String())
	}
	if freezeDoc.ScoreWritten == nil || !*freezeDoc.ScoreWritten || freezeDoc.FrozenTrack == "" || freezeDoc.AssetID == "" {
		t.Fatalf("unexpected freeze --write doc: %+v", freezeDoc)
	}
	frozenBytes, _ := os.ReadFile(scorePath)
	if !strings.Contains(string(frozenBytes), "mute = on") || !strings.Contains(string(frozenBytes), freezeDoc.FrozenTrack+" audio") {
		t.Fatalf("frozen score missing mute or audio track:\n%s", string(frozenBytes))
	}

	// Verify cicada check passes on frozen score.
	var checkOut, checkErr bytes.Buffer
	if err := checkCommand([]string{"--json", scorePath}, &checkOut, &checkErr); err != nil {
		t.Fatalf("cicada check on frozen score failed: %v\n%s\n%s", err, checkOut.String(), checkErr.String())
	}

	// Unfreeze restores original score.
	stdout.Reset()
	stderr.Reset()
	if code := pluginCommand([]string{"unfreeze", scorePath, "--track", "bass", "--write", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("plugin unfreeze failed (%d): %s", code, stderr.String())
	}
	var unfreezeDoc pluginDocument
	if err := json.Unmarshal(stdout.Bytes(), &unfreezeDoc); err != nil {
		t.Fatalf("plugin unfreeze JSON: %v\n%s", err, stdout.String())
	}
	if unfreezeDoc.ScoreWritten == nil || !*unfreezeDoc.ScoreWritten || unfreezeDoc.SourceTrack != "bass" {
		t.Fatalf("unexpected unfreeze doc: %+v", unfreezeDoc)
	}
	restoredBytes, _ := os.ReadFile(scorePath)
	if string(restoredBytes) != origScore {
		t.Fatalf("unfrozen score differs:\nwant:\n%s\ngot:\n%s", origScore, string(restoredBytes))
	}
}

func TestPluginCLIUsageAndErrors(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := pluginCommand([]string{"--json"}, &stdout, &stderr); code != 2 || !strings.Contains(stdout.String(), `"code": "usage"`) {
		t.Fatalf("expected usage error JSON, got code=%d out=%s", code, stdout.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := pluginCommand([]string{"list", "--dir", "/nonexistent/clap/dir/xyz", "--json"}, &stdout, &stderr); code != 1 || !strings.Contains(stdout.String(), `"code": "invalid_directory"`) {
		t.Fatalf("expected invalid_directory JSON, got code=%d out=%s", code, stdout.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := pluginCommand([]string{"freeze", "a.cicada", "--track", "t", "--plugin", "p.clap", "--param", "bad", "--json"}, &stdout, &stderr); code != 2 || !strings.Contains(stdout.String(), `"code": "invalid_param"`) {
		t.Fatalf("expected invalid_param JSON, got code=%d out=%s", code, stdout.String())
	}
}

func TestStudioPluginsEndpointsLivePreviewAndUndoSafety(t *testing.T) {
	_, instrumentCLAP, effectCLAP := compilePluginCLIFixtures(t)

	pluginDir := t.TempDir()
	for _, src := range []string{instrumentCLAP, effectCLAP} {
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pluginDir, filepath.Base(src)), data, 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CICADA_CLAP_DIR", pluginDir)

	projDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(projDir, "cicada.mod"), []byte("project studioplug\ncicada 2\nentry \"main.cicada\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	origScore := "cicada 2\ntempo 120\ntrack bass fm_bass {}\npattern riff { c2 . g2 . }\nscene main { bass = riff }\nsong { main }\n"
	scorePath := filepath.Join(projDir, "main.cicada")
	if err := os.WriteFile(scorePath, []byte(origScore), 0644); err != nil {
		t.Fatal(err)
	}

	s, err := newStudio(scorePath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		closeStudioPlugins(s)
		_ = s.shutdown()
	}()
	handler := s.routes()

	reqJSON := func(method, target, body string) *httptest.ResponseRecorder {
		t.Helper()
		if method == http.MethodPost {
			body = studioFillRawBody(t, handler, target, body)
		}
		req := httptest.NewRequest(method, "http://127.0.0.1"+target, strings.NewReader(body))
		req.Host = "127.0.0.1:8080"
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. GET /api/plugins lists discovered plugins.
	rec := reqJSON(http.MethodGet, "/api/plugins?dir="+pluginDir, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/plugins: %d %s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Plugins         []map[string]any `json:"plugins"`
		WorkerAvailable bool             `json:"worker_available"`
		Revision        string           `json:"revision"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if !listResp.WorkerAvailable || len(listResp.Plugins) != 2 || listResp.Revision == "" {
		t.Fatalf("unexpected /api/plugins response: %+v", listResp)
	}

	// 2. POST /api/plugins/inspect
	effectFile := filepath.Join(pluginDir, "effect.clap")
	instFile := filepath.Join(pluginDir, "instrument.clap")
	rec = reqJSON(http.MethodPost, "/api/plugins/inspect", `{"plugin":`+mustJSONString(t, effectFile)+`}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"Gain"`) {
		t.Fatalf("POST /api/plugins/inspect: %d %s", rec.Code, rec.Body.String())
	}

	// 3. Live preview enable -> set_param -> bypass -> disable
	rec = reqJSON(http.MethodPost, "/api/plugins/preview", `{"action":"enable","track":"bass","plugin":`+mustJSONString(t, effectFile)+`,"mode":"effect"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"active":true`) {
		t.Fatalf("preview enable: %d %s", rec.Code, rec.Body.String())
	}
	rec = reqJSON(http.MethodPost, "/api/plugins/preview", `{"action":"set_param","track":"bass","param_id":0,"value":2.0}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"value":2`) {
		t.Fatalf("preview set_param: %d %s", rec.Code, rec.Body.String())
	}
	rec = reqJSON(http.MethodPost, "/api/plugins/preview", `{"action":"bypass","track":"bass","bypass":true}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"bypass":true`) {
		t.Fatalf("preview bypass: %d %s", rec.Code, rec.Body.String())
	}

	// 4. Freeze preview (write=false) must not alter score.
	rec = reqJSON(http.MethodPost, "/api/plugins/freeze", `{"revision":`+mustJSONString(t, listResp.Revision)+`,"track":"bass","plugin":`+mustJSONString(t, effectFile)+`,"mode":"effect","tail_ms":100,"write":false}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"score_written":false`) {
		t.Fatalf("freeze preview: %d %s", rec.Code, rec.Body.String())
	}
	disk, _ := os.ReadFile(scorePath)
	if string(disk) != origScore {
		t.Fatal("freeze preview altered score on disk")
	}

	// 5. Freeze commit (write=true) updates score and records 1 Undo entry.
	rec = reqJSON(http.MethodPost, "/api/plugins/freeze", `{"revision":`+mustJSONString(t, listResp.Revision)+`,"track":"bass","plugin":`+mustJSONString(t, effectFile)+`,"mode":"effect","tail_ms":100,"write":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("freeze write: %d %s", rec.Code, rec.Body.String())
	}
	var freezeResp struct {
		Revision     string `json:"revision"`
		ScoreWritten bool   `json:"score_written"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &freezeResp); err != nil {
		t.Fatal(err)
	}
	if !freezeResp.ScoreWritten || freezeResp.Revision == "" || freezeResp.Revision == listResp.Revision {
		t.Fatalf("unexpected freeze write resp: %+v", freezeResp)
	}
	frozenDisk, _ := os.ReadFile(scorePath)
	if !strings.Contains(string(frozenDisk), "cicada-clap-freeze") {
		t.Fatalf("expected freeze provenance in score:\n%s", string(frozenDisk))
	}

	// 1-Undo restores original score cleanly.
	rec = reqJSON(http.MethodPost, "/api/undo", `{"revision":`+mustJSONString(t, freezeResp.Revision)+`}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("undo after freeze: %d %s", rec.Code, rec.Body.String())
	}
	undoneDisk, _ := os.ReadFile(scorePath)
	if string(undoneDisk) != origScore {
		t.Fatalf("1-Undo did not restore original score:\nwant:\n%s\ngot:\n%s", origScore, string(undoneDisk))
	}

	// Redo restores frozen score, then /api/plugins/unfreeze restores original score.
	var undoResp struct {
		Revision string `json:"revision"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &undoResp)
	rec = reqJSON(http.MethodPost, "/api/redo", `{"revision":`+mustJSONString(t, undoResp.Revision)+`}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("redo freeze: %d %s", rec.Code, rec.Body.String())
	}
	var redoResp struct {
		Revision string `json:"revision"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &redoResp)

	rec = reqJSON(http.MethodPost, "/api/plugins/unfreeze", `{"revision":`+mustJSONString(t, redoResp.Revision)+`,"track":"bass","write":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("unfreeze write: %d %s", rec.Code, rec.Body.String())
	}
	unfrozenDisk, _ := os.ReadFile(scorePath)
	if string(unfrozenDisk) != origScore {
		t.Fatalf("unfreeze did not restore score:\n%s", string(unfrozenDisk))
	}

	// 6. Instrument preview note check + lowercase error code checks.
	rec = reqJSON(http.MethodPost, "/api/plugins/preview", `{"action":"enable","track":"bass","plugin":`+mustJSONString(t, instFile)+`,"mode":"instrument"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("instrument enable: %d %s", rec.Code, rec.Body.String())
	}
	rec = reqJSON(http.MethodPost, "/api/plugins/preview", `{"action":"note","track":"bass","note":60,"velocity":100,"on":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("instrument note: %d %s", rec.Code, rec.Body.String())
	}
	rec = reqJSON(http.MethodPost, "/api/plugins/freeze", `{"revision":"stale-rev","track":"bass","plugin":`+mustJSONString(t, instFile)+`,"write":true}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"revision_conflict"`) {
		t.Fatalf("expected stale revision conflict with lowercase code, got %d %s", rec.Code, rec.Body.String())
	}
}

func mustJSONString(t *testing.T, v string) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
