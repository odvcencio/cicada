package project

import (
	"bytes"
	"encoding/json"
	"math"
	"path"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
)

func TestCanonicalSizeUpperBound(t *testing.T) {
	values := []any{
		nil, true, "", "a<>&\n\u2028", []any{}, map[string]any{},
		[]any{1, 0.0000001, 1e25, math.SmallestNonzeroFloat64, -0.25},
		map[string]any{"b": []any{map[string]any{"x": "quote \" and slash \\"}}, "a": 9007199254740999},
	}
	for _, value := range values {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		var decoded any
		if err := decoder.Decode(&decoded); err != nil {
			t.Fatal(err)
		}
		var output bytes.Buffer
		if err := writeCanonical(&output, decoded, 0); err != nil {
			t.Fatal(err)
		}
		output.WriteByte('\n')
		if bound := canonicalSizeUpperBound(raw); bound < int64(output.Len()) {
			t.Fatalf("%s: bound %d below canonical size %d", raw, bound, output.Len())
		}
	}
}

func TestEditPlanAuthoredNamesReuse(t *testing.T) {
	files := []notation.SourceFile{
		{Path: "main.cicada", Source: []byte("cicada 2\nimport \"std/fx\"\ntrack bass acid {}\npattern riff acid { c2 . }\nscene main { bass=riff }\nsong { main }\n")},
		{Path: "lib.cicada", Library: "demo/tones", Source: []byte("instrument reed { voice mono { out = sine(pitch) * env(gate, 90ms) } }\n")},
	}
	parsed := notation.ParseFilesDetailed(files, 2)
	if parsed.Score == nil || len(parsed.Outlines) != len(files) {
		t.Fatal("could not parse fixture")
	}
	plan := editPlan(&Project{}, files[0].Source, files, parsed.Outlines, parsed.Score)
	names := map[string]bool{}
	for _, file := range files {
		prefix := ""
		if file.Library != "" {
			prefix = strings.ReplaceAll(file.Library, "/", ".") + "."
		}
		symbols, imports := notation.SourceSymbols(file)
		for name := range symbols {
			names[prefix+strings.Join(strings.Fields(name), "")] = true
		}
		for _, imp := range imports {
			names[prefix+path.Base(imp.Path)] = true
		}
	}
	if len(names) != len(plan.Names) {
		t.Fatalf("symbols differ: %v, %v", names, plan.Names)
	}
	for name := range names {
		if !plan.Names[name] {
			t.Fatalf("missing %s in %v", name, plan.Names)
		}
	}
}

func TestAcidOnlyPatternsIndex(t *testing.T) {
	p := &Project{
		Tracks: []Track{{ID: "acid", Kind: "acid"}, {ID: "keys", Kind: "piano"}},
		Scenes: []Scene{
			{Bindings: map[string]string{"acid": "solo", "keys": "shared"}},
			{Bindings: map[string]string{"acid": "shared", "missing": "unused"}},
		},
		Arrange: &Arrangement{Placements: []Placement{{Track: "acid", Content: "placed"}, {Track: "keys", Content: "shared"}}},
	}
	index := acidOnlyPatterns(p)
	for pattern, want := range map[string]bool{"solo": true, "shared": false, "unused": false, "placed": true, "absent": false} {
		if got := index[pattern]; got != want {
			t.Errorf("%s: indexed %t, want %t", pattern, got, want)
		}
	}
}
