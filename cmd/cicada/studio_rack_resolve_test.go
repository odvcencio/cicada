package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func (b bindingSession) planFile(name string, choices map[int]rackChoice, ready bool, status ...string) map[string]any {
	b.t.Helper()
	req := b.rackAction("plan_import")
	req["preset"], req["resolve"] = name, choices
	plan := b.call("studio_sound", req)
	stages := plan["stages"].([]any)
	if plan["ready"] != ready || len(stages) != len(status) {
		b.t.Fatal(plan)
	}
	for i, s := range status {
		if stages[i].(map[string]any)["status"] != s {
			b.t.Fatal(plan)
		}
	}
	req["action"], req["plan_id"] = "import_rack", plan["plan_id"]
	return req
}

func TestStudioRackResolve(t *testing.T) {
	makeBindingSong(t)
	plugin, _ := bindingFixture(t)
	t.Setenv("CICADA_CLAP_DIR", filepath.Dir(plugin))
	b := openBindingSession(t)
	key := b.module(plugin, "")
	b.manage("load_plugin", map[string]any{"plugin_key": key, "mode": "effect"})
	b.manage("add_insert", map[string]any{"plugin_key": key})
	b.manage("add_insert", map[string]any{"plugin_key": key})
	bind := b.control("bind", 2, 1)
	bind["from"], bind["to"] = .1, .7
	b.call("studio_sound", bind)
	b.manage("close_rack", nil)
	b.manage("export_rack", map[string]any{"preset": "Source"})
	doc, err := b.s.readRackFile("Source", false)
	if err != nil {
		t.Fatal(err)
	}
	put := func() {
		data, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join("racks", "Transfer"+rackExtension), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	doc.Stages[0].Version = "0.8"
	doc.Stages[1].Module = "Absent"
	doc.Stages[2].Pin = strings.Repeat("1", 64)
	put()
	req := b.planFile("Transfer", nil, false, "version_mismatch", "missing", "binary_changed")
	b.refuse(req, "unresolved_plugins")
	req["action"] = "plan_import"
	req["resolve"] = map[int]rackChoice{0: {Policy: "skip"}}
	b.refuse(req, "invalid_resolution")
	req["resolve"] = map[int]rackChoice{0: {Policy: "accept", PluginKey: plugin}}
	if plan := b.call("studio_sound", req); plan["ready"] != false || plan["stages"].([]any)[0].(map[string]any)["status"] != "plugin_changed" {
		t.Fatal(plan)
	}
	choices := map[int]rackChoice{0: {PluginKey: key, Policy: "accept"}, 1: {Policy: "skip"}, 2: {PluginKey: key, Policy: "controls_only"}}
	req = b.planFile("Transfer", choices, true, "version_mismatch", "skipped", "binary_changed")
	b.refuse(req, "rack_conflict")
	req["replace"] = true
	old := req["rack_id"]
	doc.Stages[0].Bypass = true
	put()
	b.refuse(req, "plan_changed")
	doc.Stages[0].State = []byte{4}
	doc.Stages[0].StateSHA = rackSHA(doc.Stages[0].State)
	put()
	req = b.planFile("Transfer", choices, true, "version_mismatch", "skipped", "binary_changed")
	req["replace"] = true
	b.refuse(req, "import_failed")
	if b.rackAction("load_rack")["rack_id"] != old {
		t.Fatal("state refusal changed previous save")
	}
	b.saved("offline", 1)
	b.manage("load_rack", nil)
	b.saved("active", 1)
	b.manage("close_rack", nil)
	choices[0] = rackChoice{PluginKey: key, Policy: "controls_only"}
	req = b.planFile("Transfer", choices, true, "version_mismatch", "skipped", "binary_changed")
	req["replace"] = true
	b.call("studio_sound", req)
	b.manage("load_rack", nil)
	entry := b.saved("active", 1)[0].(map[string]any)
	if entry["stage"] != float64(1) || len(b.rack()["stages"].([]any)) != 2 {
		t.Fatal(entry)
	}
	b.manage("close_rack", nil)
	// A shared class ID alone does not license a state transfer.
	doc.Stages = doc.Stages[:1]
	doc.Stages[0].Name = "A different product"
	put()
	b.planFile("Transfer", map[int]rackChoice{0: {PluginKey: key, Policy: "accept"}}, false, "different_plugin")
	req = b.planFile("Transfer", map[int]rackChoice{0: {PluginKey: key, Policy: "reset"}}, true, "different_plugin")
	req["replace"] = true
	b.call("studio_sound", req)
	b.manage("load_rack", nil)
	b.saved("offline", 0)
}

func TestStudioRackRelinkLocal(t *testing.T) {
	makeBindingSong(t)
	plugin, _ := bindingFixture(t)
	t.Setenv("CICADA_CLAP_DIR", filepath.Dir(plugin))
	b := openBindingSession(t)
	key := b.module(plugin, "")
	b.manage("load_plugin", map[string]any{"plugin_key": key, "mode": "effect"})
	b.manage("close_rack", nil)
	root, err := b.s.rackRoot()
	if err != nil {
		t.Fatal(err)
	}
	r, err := b.s.trackRack("bass")
	if err != nil {
		t.Fatal(err)
	}
	r.Stages[0].Plugin = filepath.Join(t.TempDir(), "gone.clap")
	path := filepath.Join(root, bindingDigest("bass"), "rack.json")
	if err := os.WriteFile(path, mustMarshal(r), 0600); err != nil {
		t.Fatal(err)
	}
	b.refuse(b.rackAction("load_rack"), "rack_failed")
	b.planFile("", nil, false, "missing")
	req := b.planFile("", map[int]rackChoice{0: {PluginKey: key}}, true, "exact")
	req["replace"] = true
	b.call("studio_sound", req)
	b.manage("load_rack", nil)
}

func TestStudioRackLibraryProjects(t *testing.T) {
	makeBindingSong(t)
	plugin, _ := bindingFixture(t)
	t.Setenv("CICADA_CLAP_DIR", filepath.Dir(plugin))
	if !t.Run("export", func(t *testing.T) {
		b := openBindingSession(t)
		b.manage("load_plugin", map[string]any{"plugin_key": b.module(plugin, ""), "mode": "effect"})
		bind := b.control("bind", 0, 1)
		bind["from"], bind["to"] = .1, .7
		b.call("studio_sound", bind)
		b.manage("export_rack", map[string]any{"preset": "Library Rack", "library": true})
	}) {
		return
	}
	dest := t.TempDir()
	for name, body := range map[string]string{"cicada.mod": "project dest\ncicada 2\nentry \"mix.cicada\"\n", "mix.cicada": agentSong} {
		if err := os.WriteFile(filepath.Join(dest, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	startMCPIn(t, dest, false)
	b := openBindingSession(t)
	opts := map[string]any{"preset": "Library Rack", "library": true}
	plan := b.manage("plan_import", opts)
	if plan["missing_macros"].([]any)[0] != "sway" || plan["ready"] != true {
		t.Fatal(plan)
	}
	opts["plan_id"] = plan["plan_id"]
	b.manage("import_rack", opts)
	b.manage("load_rack", nil)
	b.saved("macro_missing", 1)
}
