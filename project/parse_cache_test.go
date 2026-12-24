package project

import (
	"bytes"
	"maps"
	"path/filepath"
	"testing"

	"m31labs.dev/cicada/notation"
)

func TestStateChecksAllNotationInputs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "main.cicada")
	s := &Sources{ManifestPath: "cicada.mod", Files: []notation.SourceFile{
		{Path: path, Source: []byte("tempo 120\ntrack bass acid {}\n")},
		{Path: "part.cicada", Source: []byte("pattern riff acid steps=1 { 1 }\nscene main { bass=riff }\nsong { main }\n")},
	}}
	s.Manifest.Edition = 2
	var prev *State
	check := func() {
		t.Helper()
		if prev != nil && prev.SameSources(s) {
			t.Fatal("changed inputs would reuse a stale score")
		}
		var entry []byte
		previous := *s
		previous.Files = append([]notation.SourceFile(nil), s.Files...)
		for i, file := range s.Files {
			if file.Path == path {
				entry = file.Source
			}
			previous.Files[i].Source = bytes.Clone(file.Source)
			previous.Files[i].Bindings = maps.Clone(file.Bindings)
			previous.Files[i].Declarations = maps.Clone(file.Declarations)
		}
		prev = NewStateFromSources(path, entry, &previous, StateOptions{})
		if prev == nil || !prev.SameSources(s) {
			t.Fatal("identical inputs did not match")
		}
	}
	check()
	s.Files[0].Source[8] = '5'
	check()
	s.Files[1].Path = "other.cicada"
	check()
	s.Files[0].Bindings = map[string]string{"alias": "one"}
	check()
	s.Files[0].Bindings["alias"] = "two"
	check()
	s.Files[0].Declarations = map[string]bool{"test": true}
	check()
	s.Files[0].Declarations["test"] = false
	check()
	s.Manifest.Edition = 1
	check()
	s.Files[0], s.Files[1] = s.Files[1], s.Files[0]
	check()
}
