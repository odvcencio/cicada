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
