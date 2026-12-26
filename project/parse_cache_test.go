package project

import (
	"bytes"
	"maps"
	"os"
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
		next := NewStateFromSources(path, entry, &previous, StateOptions{})
		if next.ReuseNotation(prev.Notation()) {
			t.Fatal("changed file, binding, edition or order reused a stale parse")
		}
		if _, _, err := next.Score(); err != nil {
			t.Fatal(err)
		}
		prev = next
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

// Reuse the parse, never a prior success or failure for the recorded media.
// The source file and manifest stay fixed during all three compiles.
func TestStateReusesNotationAndRechecksAssets(t *testing.T) {
	dir, text, _ := assetFixture(t)
	text = append([]byte("cicada 2\n"), text...)
	path := filepath.Join(dir, "main.cicada")
	if err := os.WriteFile(path, text, 0600); err != nil {
		t.Fatal(err)
	}
	checks := 0
	options := StateOptions{Rules: func(*Project, *Sources, EngineBuilder) error { checks++; return nil }}
	fresh := func() *State { return NewState(path, text, nil, options) }
	first := fresh()
	p, _, ds, err := first.Detailed(false)
	if err != nil || p == nil || checks != 1 {
		t.Fatal(err, ds, checks)
	}
	before, _, _ := first.Score()
	if first.SelfContained() || first.ReuseNotation(first.Notation()) {
		t.Fatal("audio state was eligible for a whole compile reuse")
	}
	asset := filepath.Join(dir, "vocal.wav")
	wav, err := os.ReadFile(asset)
	if err != nil {
		t.Fatal(err)
	}
	corrupt := bytes.Clone(wav)
	corrupt[len(corrupt)-1] ^= 1
	if err := os.WriteFile(asset, corrupt, 0600); err != nil {
		t.Fatal(err)
	}
	second := fresh()
	if !second.ReuseNotation(first.Kept().Notation()) {
		t.Fatal("unchanged score was parsed again")
	}
	if _, _, ds, err := second.Detailed(false); err == nil {
		t.Fatal("accepted a changed recording")
	} else {
		requireAssetDiagnostic(t, ds, "CICADA-ASSET-HASH")
	}
	if err := os.WriteFile(asset, wav, 0600); err != nil {
		t.Fatal(err)
	}
	third := fresh()
	if !third.ReuseNotation(second.Notation()) {
		t.Fatal("lost the original parse")
	}
	after, ds, err := third.Score()
	if err != nil || after != before || hasErrors(ds) {
		t.Fatal("the earlier media failure leaked into a new state", err, ds)
	}
	next, _, _, err := third.Detailed(false)
	if err != nil || next == nil || next == p || checks != 2 {
		t.Fatal("host checks were skipped", err, checks)
	}
	_, old, _ := second.Score()
	requireAssetDiagnostic(t, old, "CICADA-ASSET-HASH")
}
