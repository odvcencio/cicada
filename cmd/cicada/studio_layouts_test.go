package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"m31labs.dev/cicada/host/studiolayout"
)

func TestStudioDesktopLayoutsArePrivateProfilePreferences(t *testing.T) {
	profile := t.TempDir()
	t.Setenv("CICADA_STATE_DIR", profile)
	t.Setenv("CICADA_AUDIO_SETTINGS_DIR", "")
	paths := []string{filepath.Join(t.TempDir(), "first.cicada"), filepath.Join(t.TempDir(), "second.cicada")}
	source := []byte(studioScore)
	for _, path := range paths {
		if err := os.WriteFile(path, source, 0600); err != nil {
			t.Fatal(err)
		}
	}
	first := http.HandlerFunc((&studio{path: paths[0]}).studioLayouts)
	second := http.HandlerFunc((&studio{path: paths[1]}).studioLayouts)
	list := func(handler http.Handler) studiolayout.Library {
		t.Helper()
		r := studioCall(t, handler, "/api/studio-layouts", nil)
		var library studiolayout.Library
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &library) != nil || library.Version != 1 {
			t.Fatalf("list layouts: %d %s", r.Code, r.Body)
		}
		return library
	}
	if len(list(first).Entries) != 0 {
		t.Fatal("new profile starts empty")
	}
	save := studiolayout.Save{Version: 1, Name: "Night Edit",
		Layout: studiolayout.Layout{View: "arrange", Dock: "clip", LibraryTab: "samples",
			CodeOpen: true, DetailOpen: true, LibraryWidth: 288, CodeWidth: 432, DetailHeight: 488}}
	r := studioCall(t, first, "/api/studio-layouts", save)
	var created studiolayout.Entry
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &created) != nil {
		t.Fatalf("save layout: %d %s", r.Code, r.Body)
	}
	if library := list(second); len(library.Entries) != 1 || library.Entries[0] != created || created.Layout != save.Layout {
		t.Fatalf("saved layout should be visible to a different song: %+v", library)
	}
	save.Name, save.Layout.DetailHeight = " night EDIT ", 560
	save.Layout.CodeSplit = true
	save.Layout.View = "create"
	if r := studioCall(t, second, "/api/studio-layouts", save); r.Code != 409 {
		t.Fatalf("duplicate layout name: %d %s", r.Code, r.Body)
	}
	if list(first).Entries[0] != created {
		t.Fatal("duplicate save overwrote its namesake")
	}
	save.Name, save.Replace = "Night Edit", true
	if r := studioCall(t, second, "/api/studio-layouts", save); r.Code != 200 {
		t.Fatalf("update layout: %d %s", r.Code, r.Body)
	}
	if stored := list(first).Entries[0]; stored.ID != created.ID || stored.Layout != save.Layout {
		t.Fatalf("update changed layout identity or lost pane settings: %+v", stored)
	}
	if r := studioCall(t, first, "/api/studio-layouts", map[string]any{"version": 1, "name": "Other", "layout": save.Layout, "playhead": 200}); r.Code != 400 {
		t.Fatalf("layout accepted transport fields: %d %s", r.Code, r.Body)
	}
	save.Name = "Mix"
	if r := studioCall(t, first, "/api/studio-layouts", save); r.Code != 422 {
		t.Fatalf("built-in name replacement: %d %s", r.Code, r.Body)
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != string(source) {
			t.Fatalf("layout changed a score: %v", err)
		}
	}
}
