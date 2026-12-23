package main

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/clap"
)

func (b bindingSession) rackAction(action string) map[string]any {
	b.t.Helper()
	doc := b.rack()
	req := map[string]any{"action": action, "track": "bass", "revision": b.call("studio_status", map[string]any{})["revision"]}
	if saved := doc["saved_racks"].([]any); len(saved) > 0 {
		req["rack_id"] = saved[0].(map[string]any)["rack_id"]
	}
	if stages := doc["stages"].([]any); len(stages) > 0 {
		req["slot_generation"] = stages[0].(map[string]any)["slot_generation"]
	}
	return req
}

func (b bindingSession) refuse(req map[string]any, code string) {
	b.t.Helper()
	doc, failed := mcpDocument(b.t, "studio_sound", string(mustMarshal(req)))
	if !failed || doc["error"].(map[string]any)["code"] != code {
		b.t.Fatalf("expected %s for %v, got %v", code, req, doc)
	}
}

func checkRackParam(t *testing.T, slot *clap.Slot, id uint32, want float64) {
	t.Helper()
	values, err := slot.GetParams()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range values {
		if p.ID == id && math.Abs(p.Value-want) < 1e-5 {
			return
		}
	}
	t.Fatalf("parameter %d, want %g, got %+v", id, want, values)
}

func TestStudioRackSessions(t *testing.T) {
	src := makeBindingSong(t)
	effect, vst := bindingFixture(t)
	if !t.Run("build", func(t *testing.T) {
		b := openBindingSession(t)
		b.preview("enable", map[string]any{"mode": "effect", "plugin": effect})
		head, _, gen := studioPluginsFor(b.s).bridge.SlotWithGeneration("bass")
		// State-only edit to Drive. It isn't in the explicit parameter overrides.
		blob, err := head.SaveState()
		if err != nil || len(blob) != 8 {
			t.Fatal(len(blob), err)
		}
		binary.LittleEndian.PutUint32(blob[4:], math.Float32bits(.375))
		if err := head.LoadState(blob); err != nil {
			t.Fatal(err)
		}
		b.preview("set_param", map[string]any{"param_id": 0, "value": 1.5})
		b.preview("bypass", map[string]any{"bypass": true})
		b.preview("add_insert", map[string]any{"plugin": effect})
		ins := head.Inserts()[0].ID
		b.preview("set_automation", map[string]any{"slot_generation": gen, "insert_id": ins, "param_id": 1, "curve": "linear", "points": []map[string]any{{"beat": 0, "value": .25}, {"beat": 8, "value": .75}}})
		insReq := map[string]any{"plugin": effect}
		if vst != "" {
			insReq = map[string]any{"plugin": vst, "id": strings.Repeat("02", 16)}
		}
		b.preview("add_insert", insReq)
		b.preview("bypass", map[string]any{"insert_id": head.Inserts()[1].ID, "bypass": true})
		bind := b.control("bind", 0, 0)
		bind["from"], bind["to"] = .5, 2.
		b.call("studio_sound", bind)
		req := b.rackAction("save_rack")
		req["resume"] = true
		saved := b.call("studio_sound", req)["rack"].(map[string]any)
		if saved["resume"] != true || len(saved["stages"].([]any)) != 3 || strings.Contains(string(mustMarshal(saved)), filepath.Base(effect)) {
			t.Fatal(saved)
		}
		b.refuse(req, "rack_changed")
	}) {
		return
	}
	if !t.Run("auto_resume", func(t *testing.T) {
		b := openBindingSession(t)
		b.s.resumeRacks(t.Context())
		b.saved("active", 1)
		m := studioPluginsFor(b.s)
		head, _, ok := m.bridge.Slot("bass")
		if !ok || !m.bridge.Status()["bass"].Bypass {
			t.Fatal("head bypass lost")
		}
		inserts := head.Inserts()
		if len(inserts) != 2 || !inserts[1].Bypass || inserts[0].Bypass || len(inserts[0].Slot.Automation()) != 1 || inserts[0].Slot.Automation()[0].Points[1].Value != .75 {
			t.Fatal("insert order, bypass or automation changed")
		}
		if vst != "" && inserts[1].Slot.Info().PluginID != strings.Repeat("02", 16) {
			t.Fatal("wrong VST3 class")
		}
		checkRackParam(t, head, 1, .375)
		b.call("studio_sound", b.control("unbind", 0, 0))
		checkRackParam(t, head, 0, 1.5)
		b.refuse(b.rackAction("forget_rack"), "rack_conflict")
		b.call("studio_sound", b.rackAction("close_rack"))
		t.Log("reopened head and two inserts with state, bypass, automation and binding")
	}) {
		return
	}
	t.Run("closed_and_forgotten", func(t *testing.T) {
		b := openBindingSession(t)
		b.s.resumeRacks(t.Context())
		if len(b.rack()["stages"].([]any)) != 0 {
			t.Fatal("closed rack resumed")
		}
		b.call("studio_sound", b.rackAction("load_rack"))
		if len(b.rack()["stages"].([]any)) != 3 {
			t.Fatal("agent restore incomplete")
		}
		b.call("studio_sound", b.rackAction("close_rack"))
		b.call("studio_sound", b.rackAction("forget_rack"))
		if len(b.rack()["saved_racks"].([]any)) != 0 {
			t.Fatal("forgotten rack returned")
		}
		if data, err := os.ReadFile("mix.cicada"); err != nil || string(data) != src {
			t.Fatal("workspace edit changed score")
		}
	})
}

func TestStudioRackProtection(t *testing.T) {
	makeBindingSong(t)
	fx, _ := bindingFixture(t)
	b := openBindingSession(t)
	b.preview("enable", map[string]any{"mode": "effect", "plugin": fx})
	stale := b.rackAction("save_rack")
	stale["slot_generation"] = 999
	b.refuse(stale, "slot_changed")
	b.preview("set_param", map[string]any{"param_id": 1, "value": .375})
	b.call("studio_sound", b.rackAction("close_rack"))
	saved, err := b.s.trackRack("bass")
	if err != nil || saved == nil || saved.Stages[0].StateSHA == "" {
		t.Fatal(saved, err)
	}
	if err := os.WriteFile(saved.Stages[0].statePath, []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	req := b.rackAction("load_rack")
	b.refuse(req, "rack_failed")
	if len(b.rack()["stages"].([]any)) != 0 {
		t.Fatal("attached damaged chain")
	}
	req["revision"] = "stale"
	b.refuse(req, "revision_mismatch")
	b.call("studio_sound", b.rackAction("forget_rack"))
}
