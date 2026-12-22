package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/plugintest"
	"m31labs.dev/cicada/project"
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
	workerPath = compile(filepath.Join(binDir, plugintest.WorkerName()), plugintest.WorkerArgs(root)...)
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
	if listDoc.Schema != pluginSchema || listDoc.Command != "list" || len(listDoc.Plugins) != 2 ||
		listDoc.Plugins[0].Format != "clap" || listDoc.Plugins[1].Format != "clap" {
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
	if inspDoc.Schema != pluginSchema || inspDoc.Command != "inspect" || inspDoc.Format != "clap" || len(inspDoc.Parameters) != 2 {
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
	t.Setenv("CICADA_STATE_DIR", t.TempDir())
	t.Setenv("CICADA_AUDIO_SETTINGS_DIR", "")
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
	rec = reqJSON(http.MethodPost, "/api/plugins/preview", `{"action":"enable","track":"bass","plugin":`+mustJSONString(t, effectFile)+`,"mode":"effect","params":[{"id":0,"value":1.75}]}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"active":true`) || !strings.Contains(rec.Body.String(), `"value":1.75`) {
		t.Fatalf("preview enable: %d %s", rec.Code, rec.Body.String())
	}
	rec = reqJSON(http.MethodPost, "/api/plugins/preview", `{"action":"enable","track":"bass","plugin":`+mustJSONString(t, effectFile)+`,"mode":"effect","params":[{"id":0,"value":9}]}`)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"invalid_param"`) {
		t.Fatalf("invalid preview override: %d %s", rec.Code, rec.Body.String())
	}
	// A failed replacement must leave the first preview usable.
	rec = reqJSON(http.MethodPost, "/api/plugins/preview", `{"action":"set_param","track":"bass","param_id":0,"value":2.0}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"value":2`) {
		t.Fatalf("preview set_param: %d %s", rec.Code, rec.Body.String())
	}
	rec = reqJSON(http.MethodPost, "/api/plugins/preview", `{"action":"bypass","track":"bass","bypass":true}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"bypass":true`) {
		t.Fatalf("preview bypass: %d %s", rec.Code, rec.Body.String())
	}

	// Preserve two instances, their independent controls and bypass state.
	preview := func(action string, fields map[string]any, want int) studioLiveSlotView {
		t.Helper()
		fields["action"], fields["track"] = action, "bass"
		b, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		resp := reqJSON(http.MethodPost, "/api/plugins/preview", string(b))
		if resp.Code != want {
			t.Fatalf("%s: %d %s", action, resp.Code, resp.Body.String())
		}
		var view struct {
			Schema string                        `json:"schema"`
			Slots  map[string]studioLiveSlotView `json:"live_slots"`
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &view); err != nil || (want == 200 && view.Schema != pluginPreviewSchema) {
			t.Fatalf("%s: %s %v", action, resp.Body.String(), err)
		}
		return view.Slots["bass"]
	}
	preview("add_insert", map[string]any{"plugin": instFile}, 422)
	fx := preview("add_insert", map[string]any{"plugin": effectFile}, 200)
	if len(fx.Inserts) != 1 {
		t.Fatal("no insert")
	}
	id := fx.Inserts[0].ID
	points := []map[string]float64{{"beat": 0, "value": .1}, {"beat": 2.5, "value": .7}}
	preview("set_automation", map[string]any{"param_id": 1, "points": points, "curve": "linear"}, 409)
	preview("set_automation", map[string]any{"slot_generation": fx.Generation, "param_id": 1, "points": points, "curve": "linear"}, 200)
	preview("set_automation", map[string]any{"slot_generation": fx.Generation, "insert_id": id, "param_id": 1, "points": points, "curve": "hold"}, 200)
	preview("set_automation", map[string]any{"slot_generation": fx.Generation, "insert_id": id, "param_id": 1, "points": points, "curve": "unknown"}, 422)
	preview("set_param", map[string]any{"insert_id": id, "param_id": 1, "value": .9}, 422)
	preview("set_param", map[string]any{"insert_id": id, "param_id": 0, "value": 1.25}, 200)
	fx = preview("add_insert", map[string]any{"plugin": effectFile}, 200)
	if len(fx.Inserts) != 2 {
		t.Fatal("no second insert")
	}
	last := fx.Inserts[1].ID
	preview("move_insert", map[string]any{"insert_id": last, "step": -1}, 200)
	fx = preview("bypass", map[string]any{"insert_id": last, "bypass": true}, 200)
	if fx.LatencyFrames != 64 || fx.Inserts[0].ID != last || fx.Inserts[1].ID != id {
		t.Fatalf("insert order: %+v", fx)
	}
	preview("save_preset", map[string]any{"preset": "../escape"}, 422)
	preview("save_preset", map[string]any{"preset": "Two instances"}, 200)
	preview("save_preset", map[string]any{"preset": "Two instances"}, 422)
	loaded := preview("load_preset", map[string]any{"preset": "Two instances"}, 200)
	if len(loaded.Inserts) != 2 || !loaded.Inserts[0].Bypass || loaded.Inserts[1].Parameters[0].Value != 1.25 || loaded.Generation == fx.Generation {
		t.Fatalf("bad recall: %+v", loaded)
	}
	if len(loaded.Automation) != 1 || loaded.Automation[0].Curve != "linear" || len(loaded.Inserts[1].Automation) != 1 || loaded.Inserts[1].Automation[0].Curve != "hold" || loaded.Inserts[1].Automation[0].Points[1].Beat != 2.5 {
		t.Fatalf("preset lost automation: %+v", loaded)
	}
	preview("clear_automation", map[string]any{"slot_generation": fx.Generation, "param_id": 1}, 409)
	cleared := preview("clear_automation", map[string]any{"slot_generation": loaded.Generation, "param_id": 1}, 200)
	if len(cleared.Automation) != 0 || len(cleared.Inserts[1].Automation) != 1 {
		t.Fatal("cleared wrong lane")
	}
	preview("remove_insert", map[string]any{"insert_id": id}, 422)
	preview("add_insert", map[string]any{"slot_generation": fx.Generation, "plugin": effectFile}, 409)
	dir, err := presetDirectory("Two instances")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(presetStateFile(dir, 2), []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	preview("load_preset", map[string]any{"preset": "Two instances"}, 422)
	if _, _, gen := studioPluginsFor(s).bridge.SlotWithGeneration("bass"); gen != loaded.Generation {
		t.Fatal("failed load replaced live chain")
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

	// A rejected commit must keep the preview alive and leave no assets.
	slot, _, live := studioPluginsFor(s).bridge.Slot("bass")
	if !live {
		t.Fatal("live effect missing before freeze")
	}
	func() {
		previous := studioCompile
		defer func() { studioCompile = previous }()
		studioCompile = func(path string, source []byte, overrides map[string][]byte) (*project.Project, error) {
			if bytes.Contains(source, []byte("cicada-clap-freeze")) {
				return nil, errors.New("injected compile failure")
			}
			return previous(path, source, overrides)
		}
		rec = reqJSON(http.MethodPost, "/api/plugins/freeze", `{"revision":`+mustJSONString(t, listResp.Revision)+`,"track":"bass","plugin":`+mustJSONString(t, effectFile)+`,"mode":"effect","tail_ms":100,"write":true}`)
	}()
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "injected compile failure") {
		t.Fatalf("failed freeze: %d %s", rec.Code, rec.Body.String())
	}
	if now, _, ok := studioPluginsFor(s).bridge.Slot("bass"); !ok || now != slot {
		t.Fatal("failed freeze detached preview")
	}
	if data, err := os.ReadFile(scorePath); err != nil || string(data) != origScore {
		t.Fatalf("failed freeze changed score: %v", err)
	}
	if entries, err := os.ReadDir(filepath.Join(projDir, "audio", "clap-freeze")); len(entries) > 0 || (err != nil && !os.IsNotExist(err)) {
		t.Fatalf("failed freeze left files %v: %v", entries, err)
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
	if frozen := readFrozenTracksFromScore(frozenDisk)["bass"]; len(frozen.Inserts) != 1 || len(frozen.Inserts[0].Automation) != 1 || len(frozen.Automation) != 0 || frozen.Inserts[0].Params[0].Value != 1.25 || frozen.Inserts[0].StateSHA256 == "" {
		t.Fatalf("frozen chain does not match active effects: %+v", frozen)
	}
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

func TestCaptureFreezeState(t *testing.T) {
	for _, save := range []func() ([]byte, error){
		func() ([]byte, error) { return nil, errors.New("state unavailable") },
		func() ([]byte, error) { return nil, nil },
	} {
		if path, err := captureFreezeState(save); err == nil || path != "" {
			t.Fatalf("accepted invalid snapshot %q: %v", path, err)
		}
	}
	save := func() ([]byte, error) { return []byte("live"), nil }
	t.Setenv("TMPDIR", t.TempDir())
	path, err := captureFreezeState(save)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "live" {
		t.Fatalf("capture: %q %v", data, err)
	}
	t.Setenv("TMPDIR", path)
	if _, err := captureFreezeState(save); err == nil {
		t.Fatal("ignored state file failure")
	}
}

func TestPluginInsertFreezeOrderAndRollback(t *testing.T) {
	_, instrument, effect := compilePluginCLIFixtures(t)
	dir := t.TempDir()
	score := filepath.Join(dir, "main.cicada")
	original := "cicada 2\ntempo 120\ntrack bass fm_bass {}\npattern riff { c2 . g2 . }\nscene main { bass = riff }\nsong { main }\n"
	if err := os.WriteFile(score, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}
	run := func(out string, want int, args ...string) pluginDocument {
		t.Helper()
		var stdout, stderr bytes.Buffer
		base := []string{"freeze", score, "--track", "bass", "--plugin", instrument, "--tail", "100ms", "--out", filepath.Join(dir, out), "--json"}
		if code := pluginCommand(append(base, args...), &stdout, &stderr); code != want {
			t.Fatalf("exit %d: %s %s", code, stderr.String(), stdout.String())
		}
		var result pluginDocument
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	single := run("single", 0)
	automated := run("automated", 0, "--insert", effect, "--automate", "Gain=hold@0:0,0.001:1")
	if len(automated.Inserts) != 1 || len(automated.Inserts[0].Automation) != 1 || automated.Inserts[0].Automation[0].ParamID != 0 {
		t.Fatal("missing automation in freeze metadata")
	}
	wav, err := os.ReadFile(automated.WAV)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i <= 24; i++ {
		v := math.Float32frombits(binary.LittleEndian.Uint32(wav[44+i*8:]))
		if (i == 24) != (v != 0) {
			t.Fatalf("unexpected offline gain at %d: %g", i, v)
		}
	}
	t.Log("named CLAP insert opens at frame 24 after compensating for 32 samples of delay")
	run("bad-order", 2, "--insert", effect, "--automate", "Gain=0:1,0:2")
	run("bad-value", 1, "--insert", effect, "--automate", "0=0:5", "--write")
	run("bad-id", 1, "--insert", effect, "--automate", "Missing=0:2")
	run("duplicate", 1, "--insert", effect, "--automate", "0=0:1", "--automate", "Gain=0:2")
	first := run("first", 0, "--insert", effect, "--param", "Gain=2", "--insert", effect, "--param", "Drive=1")
	second := run("second", 0, "--insert", effect, "--param", "Drive=1", "--insert", effect, "--param", "Gain=2")
	if first.WAVSHA256 == second.WAVSHA256 || first.Frames != single.Frames || first.LatencyFrames != single.LatencyFrames+64 || len(first.Inserts) != 2 {
		t.Fatalf("chain order, duration or latency: %+v", first)
	}
	for _, fx := range first.Inserts {
		if fx.Format != "clap" || fx.StateSHA256 == "" || fx.PluginSHA256 == "" || fx.LatencyFrames != 32 || len(fx.Params) != 1 {
			t.Fatalf("incomplete provenance: %+v", fx)
		}
	}
	if first.Inserts[0].State == first.Inserts[1].State {
		t.Fatal("duplicate instances share state")
	}
	recalled := run("recall", 0, "--insert", effect, "--state", first.Inserts[0].State, "--insert", effect, "--state", first.Inserts[1].State)
	if recalled.WAVSHA256 != first.WAVSHA256 {
		t.Fatal("recalled chain changed audio")
	}
	run("rejected", 1, "--insert", effect, "--insert", effect, "--param", "Gain=999", "--write")
	if files, err := os.ReadDir(filepath.Join(dir, "rejected")); err != nil || len(files) != 0 {
		t.Fatalf("failed chain left files: %v %v", files, err)
	}
	if data, err := os.ReadFile(score); err != nil || string(data) != original {
		t.Fatalf("chain preview or failure changed original: %v", err)
	}
}
