package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStudioRackFile(t *testing.T) {
	makeBindingSong(t)
	plugin, _ := bindingFixture(t)
	b := openBindingSession(t)
	b.preview("enable", map[string]any{"mode": "effect", "plugin": plugin})
	b.preview("add_insert", map[string]any{"plugin": plugin})
	bind := b.control("bind", 1, 1)
	bind["from"], bind["to"] = .1, .9
	b.call("studio_sound", bind)
	reply := b.manage("export_rack", map[string]any{"preset": "Space Echo"})
	path := filepath.Join("racks", "Space Echo"+rackExtension)
	data, err := os.ReadFile(path)
	if err != nil || reply["sha256"] != rackSHA(data) || bytes.Contains(data, mustMarshal(filepath.Clean(plugin))) || bytes.Contains(data, []byte(`"resume"`)) || strings.Contains(string(mustMarshal(reply)), `"state":`) {
		t.Fatal("unexpected export", err, reply)
	}
	d, err := b.s.readRackFile("Space Echo", false)
	if err != nil || len(d.Stages) != 2 || len(d.Stages[1].Bindings) != 1 || d.Stages[1].Bindings[0].Macro != "sway" || len(d.Stages[0].State) != 8 || d.Stages[1].Controls[1] == "" {
		t.Fatal(err, d)
	}
	b.manage("close_rack", nil)
	b.manage("export_rack", map[string]any{"preset": "Private", "library": true})
	for _, library := range []bool{false, true} {
		list := b.call("studio_sound", map[string]any{"action": "rack_files", "library": library})
		if names := list["presets"].([]any); len(names) != 1 || (names[0] == "Private") != library {
			t.Fatal(list)
		}
	}
	for _, name := range []string{"Space Echo", "../escape", `C:\unsafe`, ".hidden", ""} {
		req := b.rackAction("export_rack")
		req["preset"] = name
		b.refuse(req, "rack_file")
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(data, got) {
		t.Fatal("overwrote rack file")
	}
	d.Stages[0].State[0] ^= 1
	bad, _ := json.Marshal(d)
	for _, payload := range [][]byte{bad, append(data, '{'), bytes.Replace(data, []byte(`"stages":`), []byte(`"plugin":"/evil","stages":`), 1)} {
		if err := os.WriteFile(path, payload, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := b.s.readRackFile("Space Echo", false); err == nil {
			t.Fatal("accepted invalid rack")
		}
	}
}

func TestStudioRackFileRejectsSymlink(t *testing.T) {
	s := &studio{path: filepath.Join(t.TempDir(), "song.cicada")}
	if err := os.Symlink(t.TempDir(), filepath.Join(filepath.Dir(s.path), "racks")); err != nil {
		t.Skip(err)
	}
	if _, err := s.writeRackFile("Escape", false, &rackFile{}); err == nil {
		t.Fatal("wrote outside the project")
	}
}

func TestStudioRackLegacyExport(t *testing.T) {
	makeBindingSong(t)
	plugin, _ := bindingFixture(t)
	b := openBindingSession(t)
	b.preview("enable", map[string]any{"mode": "effect", "plugin": plugin})
	b.preview("set_param", map[string]any{"param_id": 0, "value": 1.5})
	b.manage("close_rack", nil)
	r, err := b.s.trackRack("bass")
	if err != nil {
		t.Fatal(err)
	}
	old := &r.Stages[0]
	old.Vendor, old.Version, old.Controls = "", "", nil
	before := r.id()
	doc, err := portableRack(r, bindingStore{})
	if err != nil {
		t.Fatal(err)
	}
	fx := doc.Stages[0]
	if fx.Vendor == "" || fx.Version != "1" || fx.Controls[0] != "Gain" || r.id() != before {
		t.Fatal("failed to recover metadata without changing local save", fx)
	}
	old.Pin = strings.Repeat("1", 64)
	doc, err = portableRack(r, bindingStore{})
	if err != nil || doc.Stages[0].Version != "" || doc.Stages[0].Vendor != "" {
		t.Fatal("borrowed metadata from a different build", err)
	}
}
