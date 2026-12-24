package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/internal/production"
)

func resultFor(t *testing.T, args ...string) response {
	t.Helper()
	var out bytes.Buffer
	if err := run(args, &out); err != nil {
		t.Fatal(err)
	}
	var r response
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.Schema != schema || !r.OK {
		t.Fatalf("invalid response: %+v", r)
	}
	return r
}

func TestSessionPhraseAndMasterFlags(t *testing.T) {
	path := filepath.Join(t.TempDir(), "main.cicada")
	source := []byte("cicada 2\ntrack keys piano {}\npattern motif { c4 . }\nscene main { keys=motif }\nsong { main }\n")
	if err := os.WriteFile(path, source, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"-keepphrase", "-keepmaster"} {
		if err := run([]string{"-preset", "glass-taxi", "-mode", "new", "-track", "lead", flag}, &bytes.Buffer{}); err == nil {
			t.Fatalf("%s accepted without a destination score", flag)
		}
	}
	r := resultFor(t, "-preset", "glass-taxi", "-mode", "new", "-track", "lead", "-score", path, "-keepphrase", "-keepmaster")
	if r.Edit == nil || r.Edit.Revision != edit.Revision(source) || r.Edit.SourceRevision == "" {
		t.Fatalf("missing score preconditions: %+v", r.Edit)
	}
	kinds := map[string]int{}
	for _, intent := range r.Edit.Intents {
		kinds[intent.Kind()]++
	}
	if kinds["recordtake"] != 1 || kinds["appendsongentry"] != 1 || kinds["addeffect"] < 4 {
		t.Fatalf("missing phrase or master intents: %+v", kinds)
	}
	if err := os.WriteFile(path, []byte("cicada 2\nmeter 3/4\ntrack keys piano {}\npattern motif { c4 . }\nscene main { keys=motif }\nsong { main }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r = resultFor(t, "-preset", "glass-taxi", "-mode", "new", "-track", "lead", "-score", path, "-keepphrase")
	if r.Edit == nil {
		t.Fatal("3/4 phrase transfer did not produce an edit")
	}
	var length int64
	for _, intent := range r.Edit.Intents {
		if resize, ok := intent.(*edit.ResizePerformance); ok {
			length = resize.LengthTicks
		}
	}
	if length != 5760 {
		t.Fatalf("3/4 phrase length %d, want 5760 ticks", length)
	}
}

func TestProductionListAndPatch(t *testing.T) {
	list := resultFor(t, "-list")
	if list.Kind != "list" || len(list.Presets) == 0 || len(list.Chains) == 0 || len(list.Instruments) == 0 {
		t.Fatalf("incomplete catalog: %+v", list)
	}
	preset := list.Presets[0]
	r := resultFor(t, "-preset", preset.ID)
	if r.Kind != "patch" || r.Patch == nil || r.Patch.ID != preset.ID || !strings.Contains(r.Score, "cicada 2") || r.Artifact != nil {
		t.Fatalf("invalid preset response: %+v", r)
	}
	file := filepath.Join(t.TempDir(), "patch.json")
	data, err := json.Marshal(preset)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	custom := resultFor(t, "-patch", file)
	if custom.Score != r.Score || custom.Patch == nil || custom.Patch.ID != preset.ID {
		t.Fatalf("round-trip changed the patch: %+v", custom)
	}
}

func TestDesignerPatches(t *testing.T) {
	list := resultFor(t, "-list")
	if list.Blank == nil || list.Blank.Synth == nil || len(list.Stages) != len(production.StageSpecs) {
		t.Fatal("missing synth or stage controls")
	}
	for _, p := range append(production.Designs(), production.Blank()) {
		r := resultFor(t, "-preset", p.ID, "-share")
		if !strings.HasPrefix(r.Code, "cicada:patch:1:") || !strings.Contains(r.Score, "instrument desk_synth") {
			t.Fatal(p.ID)
		}
		f := filepath.Join(t.TempDir(), "code.txt")
		if err := os.WriteFile(f, []byte(r.Code+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		back := resultFor(t, "-patch", f, "-mode", "new", "-track", "custom")
		if back.Edit == nil || back.Score != r.Score {
			t.Fatalf("%s changed on import", p.ID)
		}
		mix := resultFor(t, "-preset", "glass-taxi", "-borrow", f, "-part", "rack")
		if mix.Patch.Instrument != "ember" || mix.Patch.ID != "glass-taxi" || len(mix.Patch.Rack) != len(p.Rack) {
			t.Fatalf("%s failed to transfer rack", p.ID)
		}
	}
}

func TestProductionArtifactsAndMasterCheck(t *testing.T) {
	if len(production.Presets) == 0 {
		t.Fatal("no production presets")
	}
	dir := t.TempDir()
	wavPath, zipPath := filepath.Join(dir, "preview.wav"), filepath.Join(dir, "project.zip")
	wav := resultFor(t, "-preset", production.Presets[0].ID, "-wav", wavPath)
	if wav.Artifact == nil || wav.Artifact.Path != wavPath || wav.Artifact.Bytes <= 44 || len(wav.Artifact.SHA256) != 64 {
		t.Fatalf("invalid WAV artifact: %+v", wav.Artifact)
	}
	check := resultFor(t, "-check", wavPath, "-target", "-16", "-ceiling", "-2")
	if check.Kind != "check" || check.Master == nil || check.Master.Schema != "cicada.mastercheck.v1" ||
		check.Master.TargetLUFS != -16 || check.Master.CeilingDBTP != -2 || check.Master.Silent {
		t.Fatalf("invalid master report: %+v", check.Master)
	}
	pair := resultFor(t, "-check", wavPath, "-reference", wavPath)
	if pair.Comparison == nil || pair.ReferenceInput != wavPath || len(pair.Reference.Bands) != 6 || *pair.Comparison.IntegratedLU != 0 || *pair.Comparison.MonoLossDB != 0 {
		t.Fatal("identical references must give zero deltas")
	}
	if err := run([]string{"-list", "-reference", wavPath}, &bytes.Buffer{}); err == nil {
		t.Fatal("reference without -check")
	}
	project := resultFor(t, "-preset", production.Presets[0].ID, "-zip", zipPath)
	if project.Artifact == nil || project.Artifact.Path != zipPath {
		t.Fatalf("invalid ZIP artifact: %+v", project.Artifact)
	}
	z, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	if len(z.File) == 0 {
		t.Fatal("project ZIP is empty")
	}
	original, err := os.ReadFile(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := createArtifact(zipPath, []byte("replacement")); err == nil {
		t.Fatal("existing artifact was overwritten")
	}
	got, err := os.ReadFile(zipPath)
	if err != nil || !bytes.Equal(got, original) {
		t.Fatal("existing artifact changed")
	}
}

func TestProductionRejectsInvalidOptions(t *testing.T) {
	cases := [][]string{
		nil,
		{"unexpected"},
		{"-list", "-preset", "x"},
		{"-list", "-target", "-14"},
		{"-preset", "x", "-patch", "x"},
		{"-preset", "x", "-wav", "x", "-zip", "y"},
		{"-preset", "x", "-target", "-16"},
		{"-preset", "missing-preset"},
		{"-list", "-share"},
		{"-preset", "blank", "-part", "rack"},
		{"-patch", "-", "-borrow", "-", "-part", "voice"},
		{"-preset", "blank", "-borrow", "file", "-part", "master"},
		{"-check", "x", "-preset", "x"},
		{"-check", ""},
		{"-preset", ""},
		{"-unknown"},
	}
	for _, args := range cases {
		var out bytes.Buffer
		if err := run(args, &out); err == nil || out.Len() != 0 {
			t.Errorf("%v: expected error without output, got %v and %q", args, err, out.String())
		}
	}
	if err := run([]string{"-h"}, &bytes.Buffer{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("help: %v", err)
	}
}

func TestReadPatchRequiresStrictJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "patch.json")
	cases := []string{
		`null`,
		`[]`,
		`{"unknown": 1}`,
		`{"id": "a", "id": "b"}`,
		`{"notes": [{"step": 0, "Step": 1}]}`,
		`{"id": "a"} {"id": "b"}`,
		`{"id":`,
		strings.Repeat(" ", (1<<20)+1),
	}
	for _, source := range cases {
		if err := os.WriteFile(path, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readPatch(path); err == nil {
			t.Errorf("accepted invalid patch %.60q", source)
		}
	}
}

func TestSessionPlansFromZIP(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sound.zip")
	p := resultFor(t, "-preset", "glass-taxi", "-zip", path)
	for _, mode := range []string{"new", "voice", "rack"} {
		r := resultFor(t, "-patch", path, "-mode", mode, "-track", "keys", "-prefix", "evening")
		if r.Kind != "edit" || r.Edit == nil || r.Edit.Version != 1 || len(r.Edit.Intents) == 0 || r.Score != p.Score {
			t.Fatalf("invalid %s plan", mode)
		}
		first := map[string]string{"new": "addinstrument", "voice": "settrackvoice", "rack": "addeffect"}[mode]
		if r.Edit.Intents[0].Kind() != first {
			t.Fatalf("wrong intent %s", r.Edit.Intents[0].Kind())
		}
	}
	for _, runargs := range [][]string{
		{"-mode", "new"},
		{"-track", "keys"},
		{"-prefix", "evening"},
		{"-mode", "new", "-track", "keys", "-zip", path},
		{"-mode", "new", "-track", "keys", "-dropparams"},
	} {
		if err := run(append([]string{"-preset", "glass-taxi"}, runargs...), &bytes.Buffer{}); err == nil {
			t.Errorf("accepted %s", runargs)
		}
	}
}
