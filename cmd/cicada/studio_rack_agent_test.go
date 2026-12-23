package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/claphost"
)

func (b bindingSession) module(path, class string) string {
	b.t.Helper()
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	found := b.call("studio_sound", map[string]any{"action": "plugins", "query": name})
	if strings.Contains(string(mustMarshal(found)), filepath.Dir(path)) {
		b.t.Fatal("catalog exposed plugin path")
	}
	for _, item := range found["plugins"].([]any) {
		key := item.(map[string]any)["plugin_key"].(string)
		p, ok := studioPluginsFor(b.s).catalogPlugin(key)
		if !ok || p.Bundle != path && p.Path != path {
			continue
		}
		spec := b.call("studio_sound", map[string]any{"action": "inspect_plugin", "plugin_key": key, "plugin_id": class})
		if len(spec["classes"].([]any)) == 0 || strings.Contains(string(mustMarshal(spec)), filepath.Dir(path)) {
			b.t.Fatal("invalid class catalog")
		}
		return key
	}
	b.t.Fatalf("module %s missing from discovery", name)
	return ""
}

func (b bindingSession) manage(action string, fields map[string]any) map[string]any {
	b.t.Helper()
	req := b.rackAction(action)
	for k, v := range fields {
		req[k] = v
	}
	reply := b.call("studio_sound", req)
	if reply["rack_error"] != nil {
		b.t.Fatal(reply)
	}
	return reply
}

// Set CICADA_TEST_RACK_INSERT to test a second installed plugin alongside
// the opt-in device. For a synth, also set CICADA_TEST_RACK_MODE=instrument.
// The ordinary suite uses isolated fixtures.
func TestStudioRackAgent(t *testing.T) {
	src := makeBindingSong(t)
	plugin, other := os.Getenv("CICADA_TEST_BINDING_PLUGIN"), os.Getenv("CICADA_TEST_RACK_INSERT")
	class, name := os.Getenv("CICADA_TEST_BINDING_ID"), os.Getenv("CICADA_TEST_BINDING_PARAM")
	if plugin == "" {
		plugin, _ = bindingFixture(t)
		name, class, other = "Gain", "", plugin
	} else if !filepath.IsAbs(plugin) || !filepath.IsAbs(other) {
		t.Skip("set absolute CICADA_TEST_BINDING_PLUGIN and CICADA_TEST_RACK_INSERT for the external rack")
	}
	mode := "effect"
	if os.Getenv("CICADA_TEST_BINDING_PLUGIN") != "" && os.Getenv("CICADA_TEST_RACK_MODE") == "instrument" {
		mode = "instrument"
	}
	t.Setenv("CICADA_CLAP_DIR", strings.Join([]string{filepath.Dir(plugin), filepath.Dir(other)}, string(os.PathListSeparator)))
	var control claphost.ParameterInfo
	var manual float64
	if !t.Run("discover_and_build", func(t *testing.T) {
		b := openBindingSession(t)
		key, insert := b.module(plugin, class), b.module(other, "")
		spec := b.rackAction("load_plugin")
		spec["plugin_key"] = plugin
		b.refuse(spec, "plugin_changed")
		b.manage("load_plugin", map[string]any{"plugin_key": key, "plugin_id": class, "mode": mode})
		stage := soundStages(studioPluginsFor(b.s), "bass")[0]
		i := slices.IndexFunc(stage.Parameters, func(p claphost.ParameterInfo) bool { return strings.EqualFold(p.Name, name) })
		if i < 0 {
			t.Fatal("missing control", name)
		}
		control = stage.Parameters[i]
		manual = control.Min + .625*(control.Max-control.Min)
		stale := b.rackAction("bypass")
		stale["bypass"] = true
		b.manage("set_param", map[string]any{"param_id": control.ID, "value": manual})
		b.refuse(stale, "rack_changed")
		invalid := b.rackAction("set_param")
		invalid["param_id"], invalid["value"] = control.ID, control.Max+1
		b.refuse(invalid, "rack_edit_failed")
		insertID := b.manage("add_insert", map[string]any{"plugin_key": insert})["insert_id"]
		b.manage("bypass", map[string]any{"insert_id": insertID, "bypass": true})
		b.manage("save_preset", map[string]any{"preset": "AgentRack"})
		bind := b.control("bind", 0, int(control.ID))
		bind["from"], bind["to"] = control.Min, control.Max
		b.call("studio_sound", bind)
		b.manage("save_rack", nil)
		t.Logf("saved %s → %s, %s %g", filepath.Base(plugin), filepath.Base(other), name, manual)
	}) {
		return
	}
	t.Run("restore_and_edit", func(t *testing.T) {
		b := openBindingSession(t)
		b.s.resumeRacks(t.Context())
		b.saved("offline", 1)
		b.manage("load_rack", nil)
		b.saved("active", 1)
		head, restoredMode, ok := studioPluginsFor(b.s).bridge.Slot("bass")
		if !ok || restoredMode.String() != mode {
			t.Fatal("rack mode changed after restart")
		}
		if len(head.Inserts()) != 1 || !head.Inserts()[0].Bypass {
			t.Fatal("lost insert or bypass")
		}
		if mode == "instrument" {
			if !head.Info().HasNoteIn {
				t.Fatal("restored instrument has no note input")
			}
			b.call("studio_transport", map[string]any{"action": "play"})
			waitForBindingValue(t, head, control, .25)
			b.call("studio_transport", map[string]any{"action": "macro", "macro": "sway", "value": .75, "revision": b.call("studio_status", map[string]any{})["revision"]})
			waitForBindingValue(t, head, control, .75)
			b.call("studio_transport", map[string]any{"action": "stop"})
		}
		b.call("studio_sound", b.control("unbind", 0, int(control.ID)))
		checkRackParam(t, head, control.ID, manual)
		first := head.Inserts()[0].ID
		second := b.manage("add_insert", map[string]any{"plugin_key": b.module(other, "")})["insert_id"]
		b.manage("move_insert", map[string]any{"insert_id": second, "step": -1})
		if head.Inserts()[1].ID != first {
			t.Fatal("failed to reorder")
		}
		b.manage("remove_insert", map[string]any{"insert_id": first})
		if len(head.Inserts()) != 1 || head.Inserts()[0].Bypass {
			t.Fatal("removed wrong insert")
		}
		b.manage("close_rack", nil)
		conflict := b.rackAction("load_preset")
		conflict["preset"] = "AgentRack"
		b.refuse(conflict, "rack_conflict")
		b.manage("load_preset", map[string]any{"preset": "AgentRack", "replace": true})
		head, _, _ = studioPluginsFor(b.s).bridge.Slot("bass")
		if !head.Inserts()[0].Bypass {
			t.Fatal("named preset did not restore")
		}
		checkRackParam(t, head, control.ID, manual)
		if data, err := os.ReadFile("mix.cicada"); err != nil || string(data) != src {
			t.Fatal("rack modified score")
		}
		t.Log("recalled state, macro base and bypass, reordered and removed inserts, loaded named preset")
	})
}
