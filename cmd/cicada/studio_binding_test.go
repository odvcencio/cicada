package main

import (
	"fmt"
	"math"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"m31labs.dev/cicada/host/clap"
	"m31labs.dev/cicada/internal/plugintest"
)

func bindingFixture(t *testing.T) (string, string) {
	t.Helper()
	if dir := os.Getenv("CICADA_TEST_PLUGIN_FIXTURES"); dir != "" {
		dir, err := filepath.Abs(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("CICADA_CLAP_WORKER", filepath.Join(dir, plugintest.WorkerName()))
		return filepath.Join(dir, "check.clap"), filepath.Join(dir, "Proof.vst3")
	}
	_, _, fx := compilePluginCLIFixtures(t)
	return fx, ""
}

type bindingSession struct {
	t *testing.T
	s *studio
}

func openBindingSession(t *testing.T) bindingSession {
	s, _ := openAgentProject(t)
	t.Cleanup(func() { closeStudioPlugins(s) })
	return bindingSession{t, s}
}

func (b bindingSession) preview(action string, fields map[string]any) {
	b.t.Helper()
	if fields == nil {
		fields = map[string]any{}
	}
	fields["action"], fields["track"] = action, "bass"
	r := httptest.NewRequest("POST", "/api/plugins/preview", strings.NewReader(string(mustMarshal(fields))))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	b.s.pluginsPreview(w, r)
	if w.Code != 200 {
		b.t.Fatal(action, w.Code, w.Body.String())
	}
}

func (b bindingSession) call(tool string, args map[string]any) map[string]any {
	b.t.Helper()
	doc, failed := mcpDocument(b.t, tool, string(mustMarshal(args)))
	if failed {
		b.t.Fatal(args, doc)
	}
	if tool == "studio_sound" {
		return doc["result"].(map[string]any)
	}
	return doc
}

func (b bindingSession) rack() map[string]any {
	b.t.Helper()
	return b.call("studio_sound", map[string]any{"action": "rack", "track": "bass"})
}

func (b bindingSession) saved(status string, n int) []any {
	b.t.Helper()
	rack := b.rack()
	entries, ok := rack["saved_bindings"].([]any)
	if !ok || len(entries) != n {
		b.t.Fatal("expected saved count", n, rack)
	}
	for _, raw := range entries {
		if e := raw.(map[string]any); e["status"] != status || e["binding_id"] == "" {
			b.t.Fatal(status, e)
		}
	}
	return entries
}

func (b bindingSession) control(action string, stage int, id int) map[string]any {
	b.t.Helper()
	st := b.rack()["stages"].([]any)[stage].(map[string]any)
	return map[string]any{"action": action, "track": "bass", "macro": "sway", "slot_generation": st["slot_generation"], "insert_id": st["insert_id"], "param_id": id, "revision": b.call("studio_status", map[string]any{})["revision"]}
}

const bindingLive = `live { macro sway = 0.15 smooth 15ms }
automate macro.sway { @1.1.1 0.125 @1.1.2 0.25 }
`

func makeBindingSong(t *testing.T) string {
	t.Helper()
	agentProject(t)
	src := strings.Replace(agentSong, "pattern riff", bindingLive+"pattern riff", 1)
	if err := os.WriteFile("mix.cicada", []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	return src
}

func TestStudioBindingSessions(t *testing.T) {
	src := makeBindingSong(t)
	effect, vst := bindingFixture(t)
	insert := map[string]any{"plugin": effect}
	param := 1
	if vst != "" {
		insert = map[string]any{"plugin": vst, "id": strings.Repeat("02", 16)}
		param = 17
	}
	t.Logf("%s/%s CLAP head, insert parameter %d", runtime.GOOS, runtime.GOARCH, param)
	var firstID string
	if !t.Run("save", func(t *testing.T) {
		b := openBindingSession(t)
		b.preview("enable", map[string]any{"mode": "effect", "plugin": effect})
		b.preview("add_insert", insert)
		b.preview("save_preset", map[string]any{"preset": "Recall"})
		for i, id := range []int{0, param} {
			req := b.control("bind", i, id)
			req["from"], req["to"] = .25, 2.25
			if i == 1 {
				req["from"], req["to"], req["curve"] = 1., .0625, "exp"
			}
			if doc := b.call("studio_sound", req); doc["persisted"] != true {
				t.Fatal(doc)
			}
		}
		firstID = b.saved("active", 2)[0].(map[string]any)["binding_id"].(string)
		file, err := b.s.bindingFile()
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(file)
		if err != nil || strings.Contains(string(data), filepath.Base(effect)) || strings.Contains(string(data), "slot_generation") || strings.Contains(string(data), "insert_id") {
			t.Fatal("unsafe binding file", err, string(data))
		}
		t.Log("saved two controls without paths or runtime IDs")
	}) {
		return
	}
	if !t.Run("reopen", func(t *testing.T) {
		b := openBindingSession(t)
		if len(b.rack()["stages"].([]any)) != 0 {
			t.Fatal("a score opened executable code")
		}
		entries := b.saved("offline", 2)
		if entries[0].(map[string]any)["binding_id"] != firstID {
			t.Fatal("unstable binding ID")
		}
		b.preview("load_preset", map[string]any{"preset": "Recall"})
		b.saved("active", 2)
		wrong := b.control("restore_binding", 0, 0)
		wrong["binding_id"], wrong["slot_generation"] = firstID, 999
		if _, failed := mcpDocument(t, "studio_sound", string(mustMarshal(wrong))); !failed {
			t.Fatal("stale slot accepted")
		}
		b.call("studio_transport", map[string]any{"action": "play"})
		rev := b.call("studio_status", map[string]any{})["revision"]
		head, _, _ := studioPluginsFor(b.s).bridge.SlotWithGeneration("bass")
		fx := head.Inserts()[0].Slot
		check := func(x float64) {
			t.Helper()
			for end := time.Now().Add(4 * time.Second); ; {
				a, err := head.GetParams()
				c, err2 := fx.GetParams()
				if err != nil || err2 != nil {
					t.Fatal(err, err2)
				}
				var observed float64
				for _, item := range c {
					if item.ID == uint32(param) {
						observed = item.Value
					}
				}
				if len(a) > 0 && math.Abs(a[0].Value-(.25+2*x)) < 1e-4 && math.Abs(observed-math.Pow(.0625, x)) < 1e-4 {
					t.Logf("macro %.2f -> head %.4f / insert %.4f", x, a[0].Value, observed)
					return
				}
				if time.Now().After(end) {
					t.Fatal("wrong values after restart", x, a, c, head.LastError(), fx.LastError())
				}
				time.Sleep(25 * time.Millisecond)
			}
		}
		check(.25)
		b.call("studio_transport", map[string]any{"action": "macro", "macro": "sway", "value": .75, "revision": rev})
		check(.75)
		b.call("studio_transport", map[string]any{"action": "stop"})
		b.call("studio_sound", b.control("print", 1, param))
		b.saved("active", 1)
		b.call("studio_sound", b.control("unbind", 0, 0))
		b.saved("", 0)
	}) {
		return
	}
	t.Run("release_is_durable", func(t *testing.T) {
		b := openBindingSession(t)
		b.preview("load_preset", map[string]any{"preset": "Recall"})
		b.saved("", 0)
		head, _, _ := studioPluginsFor(b.s).bridge.SlotWithGeneration("bass")
		if hasSoundBindings(head) {
			t.Fatal("unbound or printed parameter resurrected")
		}
		if data, _ := os.ReadFile("mix.cicada"); string(data) != src {
			t.Fatal("score changed")
		}
	})
}

func TestStudioBindingRecovery(t *testing.T) {
	src := makeBindingSong(t)
	fx, _ := bindingFixture(t)
	b := openBindingSession(t)
	enable := func() { b.preview("enable", map[string]any{"plugin": fx, "mode": "effect"}) }
	enable()
	bind := func() {
		req := b.control("bind", 0, 0)
		req["from"], req["to"] = .1, .9
		b.call("studio_sound", req)
	}
	bind()
	id := b.saved("active", 1)[0].(map[string]any)["binding_id"]
	forget := map[string]any{"action": "forget", "binding_id": id, "track": "bass"}
	if _, failed := mcpDocument(t, "studio_sound", string(mustMarshal(forget))); !failed {
		t.Fatal("active binding forgotten without unbinding")
	}
	b.preview("disable", nil)
	if err := os.WriteFile("mix.cicada", []byte(agentSong), 0600); err != nil {
		t.Fatal(err)
	}
	enable()
	b.saved("macro_missing", 1)
	if err := os.WriteFile("mix.cicada", []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	b.saved("ready", 1)
	req := b.control("restore_binding", 0, 0)
	req["binding_id"] = id
	b.call("studio_sound", req)
	b.saved("active", 1)
	b.preview("disable", nil)
	b.call("studio_sound", forget)
	enable()
	b.saved("", 0)
	bind()
	path, _ := b.s.bindingFile()
	data, _ := os.ReadFile(path)
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, failed := mcpDocument(t, "studio_sound", string(mustMarshal(b.control("unbind", 0, 0)))); !failed {
		t.Fatal("damaged profile was overwritten")
	}
	head, _, _ := studioPluginsFor(b.s).bridge.SlotWithGeneration("bass")
	if !hasSoundBindings(head) || b.rack()["binding_error"] == nil {
		t.Fatal("live ownership changed on save failure")
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	b.saved("active", 1)
	other := &studio{path: filepath.Join(t.TempDir(), "mix.cicada")}
	if err := os.WriteFile(other.path, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	if d, err := other.savedBindings(); err != nil || len(d.Entries) != 0 {
		t.Fatal("leaked across scores", err, d)
	}
}

func TestStudioBindingMoves(t *testing.T) {
	makeBindingSong(t)
	fx, _ := bindingFixture(t)
	b := openBindingSession(t)
	b.preview("enable", map[string]any{"plugin": fx, "mode": "effect"})
	add := func() { b.preview("add_insert", map[string]any{"plugin": fx}) }
	add()
	add()
	req := b.control("bind", 1, 1)
	req["from"], req["to"] = .1, .9
	b.call("studio_sound", req)
	b.preview("move_insert", map[string]any{"insert_id": req["insert_id"], "step": 1})
	b.preview("disable", nil)
	b.preview("enable", map[string]any{"plugin": fx, "mode": "effect"})
	add()
	b.saved("offline", 1)
	add()
	if entry := b.saved("active", 1)[0].(map[string]any); fmt.Sprint(entry["stage"]) != "2" {
		t.Fatal(entry)
	}
	b.preview("remove_insert", map[string]any{"insert_id": b.control("bind", 1, 1)["insert_id"]})
	b.saved("active", 1)
	b.preview("remove_insert", map[string]any{"insert_id": b.control("bind", 1, 1)["insert_id"]})
	b.saved("", 0)
}

func TestStudioBindingDeviceIdentity(t *testing.T) {
	original := clap.SlotInfo{PluginPath: "Filter.vst3", PluginID: "bandpass", PluginSHA256: "pin1"}
	want := deviceKey(original, original)
	for _, changed := range []clap.SlotInfo{
		{PluginPath: "New/Filter.vst3", PluginID: "bandpass", PluginSHA256: "pin1"},
		{PluginPath: "Filter.vst3", PluginID: "highpass", PluginSHA256: "pin1"},
		{PluginPath: "Filter.vst3", PluginID: "bandpass", PluginSHA256: "pin2"},
	} {
		if deviceKey(original, changed) == want || deviceKey(changed, original) == want {
			t.Fatalf("would reconnect a different device or rack head: %+v", changed)
		}
	}
}

func TestStudioBindingConflicts(t *testing.T) {
	makeBindingSong(t)
	fx, _ := bindingFixture(t)
	b := openBindingSession(t)
	enable := func() { b.preview("enable", map[string]any{"plugin": fx, "mode": "effect"}) }
	enable()
	lane := func() map[string]any {
		return map[string]any{"slot_generation": b.rack()["stages"].([]any)[0].(map[string]any)["slot_generation"], "param_id": 0}
	}
	points := lane()
	points["curve"], points["points"] = "linear", []map[string]float64{{"beat": 0, "value": .2}, {"beat": 3, "value": 1.4}}
	b.preview("set_automation", points)
	b.preview("save_preset", map[string]any{"preset": "Automated"})
	b.preview("clear_automation", lane())
	bind := b.control("bind", 0, 0)
	bind["from"], bind["to"] = .1, .8
	b.call("studio_sound", bind)
	id := b.saved("active", 1)[0].(map[string]any)["binding_id"]
	b.preview("disable", nil)
	b.preview("load_preset", map[string]any{"preset": "Automated"})
	b.saved("automated", 1)
	req := b.control("restore_binding", 0, 0)
	req["binding_id"] = id
	if _, failed := mcpDocument(t, "studio_sound", string(mustMarshal(req))); !failed {
		t.Fatal("replaced a preset automation lane")
	}
	head, _, _ := studioPluginsFor(b.s).bridge.SlotWithGeneration("bass")
	if lanes := head.Automation(); len(lanes) != 1 || len(lanes[0].Points) != 2 || lanes[0].Points[1].Value != 1.4 || hasSoundBindings(head) {
		t.Fatal("changed preset automation", lanes)
	}
	b.preview("clear_automation", lane())
	b.saved("ready", 1)
	rev := req["revision"]
	req["revision"] = strings.Repeat("0", 64)
	if _, failed := mcpDocument(t, "studio_sound", string(mustMarshal(req))); !failed {
		t.Fatal("restored over a stale revision")
	}
	b.saved("ready", 1)
	req["revision"] = rev
	b.call("studio_sound", req)
	b.saved("active", 1)
	b.preview("disable", nil)

	// Simulate a previous installation at the same path with a different binary.
	if err := b.s.changeBindings(func(d *bindingStore) error {
		d.Entries[0].Device = strings.Repeat("0", 64)
		return nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	enable()
	changed := b.saved("device_changed", 1)[0].(map[string]any)
	req = b.control("restore_binding", 0, 0)
	req["binding_id"] = changed["binding_id"]
	if _, failed := mcpDocument(t, "studio_sound", string(mustMarshal(req))); !failed {
		t.Fatal("restored to a different device")
	}
	head, _, _ = studioPluginsFor(b.s).bridge.SlotWithGeneration("bass")
	if hasSoundBindings(head) {
		t.Fatal("a mismatched control became active")
	}
}

func TestStudioBindingRollback(t *testing.T) {
	makeBindingSong(t)
	fx, _ := bindingFixture(t)
	b := openBindingSession(t)
	b.preview("enable", map[string]any{"plugin": fx, "mode": "effect"})
	b.preview("set_param", map[string]any{"param_id": 0, "value": 1.25})
	req := b.control("bind", 0, 0)
	req["from"], req["to"] = .1, .8
	b.call("studio_sound", req)
	id := b.saved("active", 1)[0].(map[string]any)["binding_id"]
	stage := soundStages(studioPluginsFor(b.s), "bass")[0]
	// ReleaseMacro refuses a stale manual base even when all public fields
	// match. This forces a refusal after the new file has been published.
	live := stage.Bindings[0]
	stale := clap.MacroBinding{Macro: live.Macro, ParamID: live.ParamID, From: live.From, To: live.To, Curve: live.Curve}
	if err := b.s.releaseAndForget(stage, stale, nil); err == nil {
		t.Fatal("released a stale binding")
	}
	if b.saved("active", 1)[0].(map[string]any)["binding_id"] != id {
		t.Fatal("worker refusal lost the binding")
	}
}
