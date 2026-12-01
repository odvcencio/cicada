package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func compilePluginCLIFixtures(t *testing.T) (workerPath, instrumentCLAP, effectCLAP string) {
	t.Helper()
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler cc not found")
	}
	root := repositoryRoot()
	inc := os.Getenv("CLAP_INCLUDE")
	if inc == "" {
		inc = filepath.Join(root, "tools", "clap-freeze", "include")
	}
	if _, err := os.Stat(filepath.Join(inc, "clap", "clap.h")); err != nil {
		t.Skip("CLAP headers not found")
	}
	binDir := t.TempDir()
	compile := func(out string, args ...string) string {
		t.Helper()
		full := append([]string{"-std=c11", "-O2", "-Wall", "-Wextra", "-I" + inc}, args...)
		full = append(full, "-o", out)
		cmd := exec.Command(cc, full...)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("compile %s: %v\n%s", out, err, output)
		}
		return out
	}
	workerPath = compile(filepath.Join(binDir, "cicada-clap-worker"),
		filepath.Join(root, "tools", "clap-freeze", "worker.c"), "-ldl", "-lm")
	instrumentCLAP = compile(filepath.Join(binDir, "instrument.clap"),
		"-shared", "-fPIC", filepath.Join(root, "tools", "clap-freeze", "testdata", "instrument.c"))
	effectCLAP = compile(filepath.Join(binDir, "effect.clap"),
		"-shared", "-fPIC", filepath.Join(root, "tools", "clap-freeze", "testdata", "effect.c"), "-lm")
	t.Setenv("CICADA_CLAP_WORKER", workerPath)
	return workerPath, instrumentCLAP, effectCLAP
}

func TestPluginCLIDiscoverInspectFreezeUnfreeze(t *testing.T) {
	_, instrumentCLAP, effectCLAP := compilePluginCLIFixtures(t)

	// 1. plugin list --dir ... --json
	pluginDir := t.TempDir()
	for _, src := range []string{instrumentCLAP, effectCLAP} {
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pluginDir, filepath.Base(src)), data, 0755); err != nil {
			t.Fatal(err)
		}
	}
	var stdout, stderr bytes.Buffer
	if code := pluginCommand([]string{"list", "--dir", pluginDir, "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("plugin list failed (%d): %s", code, stderr.String())
	}
	var listDoc pluginDocument
	if err := json.Unmarshal(stdout.Bytes(), &listDoc); err != nil {
		t.Fatalf("plugin list JSON: %v\n%s", err, stdout.String())
	}
	if listDoc.Schema != pluginSchema || listDoc.Command != "list" || len(listDoc.Plugins) != 2 {
		t.Fatalf("unexpected plugin list doc: %+v", listDoc)
	}

	// 2. plugin inspect <effect.clap> --json
	stdout.Reset()
	stderr.Reset()
	if code := pluginCommand([]string{"inspect", effectCLAP, "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("plugin inspect failed (%d): %s", code, stderr.String())
	}
	var inspDoc pluginDocument
	if err := json.Unmarshal(stdout.Bytes(), &inspDoc); err != nil {
		t.Fatalf("plugin inspect JSON: %v\n%s", err, stdout.String())
	}
	if inspDoc.Schema != pluginSchema || inspDoc.Command != "inspect" || len(inspDoc.Parameters) != 2 {
		t.Fatalf("unexpected inspect doc: %+v", inspDoc)
	}
	if inspDoc.Parameters[0].Name != "Gain" || inspDoc.Parameters[1].Name != "Drive" {
		t.Fatalf("unexpected inspected parameters: %+v", inspDoc.Parameters)
	}

	// 3. plugin freeze (preview without --write, then --write) + unfreeze
	projDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(projDir, "cicada.mod"), []byte("project plugintest\ncicada 2\nentry \"main.cicada\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	origScore := "cicada 2\ntempo 120\ntrack bass fm_bass {}\npattern riff { c2 . g2 . }\nscene main { bass = riff }\nsong { main }\n"
	scorePath := filepath.Join(projDir, "main.cicada")
	if err := os.WriteFile(scorePath, []byte(origScore), 0644); err != nil {
		t.Fatal(err)
	}

	// Preview mode (no --write) must not modify scorePath.
	stdout.Reset()
	stderr.Reset()
	outDir := filepath.Join(projDir, "frozen")
	if code := pluginCommand([]string{"freeze", scorePath, "--track", "bass", "--plugin", effectCLAP, "--effect", "--param", "Gain=1.5", "--tail", "100ms", "--out", outDir, "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("plugin freeze preview failed (%d): %s", code, stderr.String())
	}
	var previewDoc pluginDocument
	if err := json.Unmarshal(stdout.Bytes(), &previewDoc); err != nil {
		t.Fatalf("plugin freeze JSON: %v\n%s", err, stdout.String())
	}
	if previewDoc.Mode != "effect" || previewDoc.ScoreWritten == nil || *previewDoc.ScoreWritten || previewDoc.Diff == "" {
		t.Fatalf("unexpected freeze preview doc: %+v", previewDoc)
	}
	currentBytes, _ := os.ReadFile(scorePath)
	if string(currentBytes) != origScore {
		t.Fatal("preview freeze modified score without --write")
	}

	// Write mode (--write) updates scorePath and checks cleanly.
	stdout.Reset()
	stderr.Reset()
	if code := pluginCommand([]string{"freeze", scorePath, "--track", "bass", "--plugin", instrumentCLAP, "--tail", "100ms", "--out", outDir, "--write", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("plugin freeze --write failed (%d): %s", code, stderr.String())
	}
	var freezeDoc pluginDocument
	if err := json.Unmarshal(stdout.Bytes(), &freezeDoc); err != nil {
		t.Fatalf("plugin freeze --write JSON: %v\n%s", err, stdout.String())
	}
	if freezeDoc.ScoreWritten == nil || !*freezeDoc.ScoreWritten || freezeDoc.FrozenTrack == "" || freezeDoc.AssetID == "" {
		t.Fatalf("unexpected freeze --write doc: %+v", freezeDoc)
	}
	frozenBytes, _ := os.ReadFile(scorePath)
	if !strings.Contains(string(frozenBytes), "mute = on") || !strings.Contains(string(frozenBytes), freezeDoc.FrozenTrack+" audio") {
		t.Fatalf("frozen score missing mute or audio track:\n%s", string(frozenBytes))
	}

	// Verify cicada check passes on frozen score.
	var checkOut, checkErr bytes.Buffer
	if err := checkCommand([]string{"--json", scorePath}, &checkOut, &checkErr); err != nil {
		t.Fatalf("cicada check on frozen score failed: %v\n%s\n%s", err, checkOut.String(), checkErr.String())
	}

	// Unfreeze restores original score.
	stdout.Reset()
	stderr.Reset()
	if code := pluginCommand([]string{"unfreeze", scorePath, "--track", "bass", "--write", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("plugin unfreeze failed (%d): %s", code, stderr.String())
	}
	var unfreezeDoc pluginDocument
	if err := json.Unmarshal(stdout.Bytes(), &unfreezeDoc); err != nil {
		t.Fatalf("plugin unfreeze JSON: %v\n%s", err, stdout.String())
	}
	if unfreezeDoc.ScoreWritten == nil || !*unfreezeDoc.ScoreWritten || unfreezeDoc.SourceTrack != "bass" {
		t.Fatalf("unexpected unfreeze doc: %+v", unfreezeDoc)
	}
	restoredBytes, _ := os.ReadFile(scorePath)
	if string(restoredBytes) != origScore {
		t.Fatalf("unfrozen score differs:\nwant:\n%s\ngot:\n%s", origScore, string(restoredBytes))
	}
}

func TestPluginCLIUsageAndErrors(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := pluginCommand([]string{"--json"}, &stdout, &stderr); code != 2 || !strings.Contains(stdout.String(), `"code": "usage"`) {
		t.Fatalf("expected usage error JSON, got code=%d out=%s", code, stdout.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := pluginCommand([]string{"list", "--dir", "/nonexistent/clap/dir/xyz", "--json"}, &stdout, &stderr); code != 1 || !strings.Contains(stdout.String(), `"code": "invalid_directory"`) {
		t.Fatalf("expected invalid_directory JSON, got code=%d out=%s", code, stdout.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := pluginCommand([]string{"freeze", "a.cicada", "--track", "t", "--plugin", "p.clap", "--param", "bad", "--json"}, &stdout, &stderr); code != 2 || !strings.Contains(stdout.String(), `"code": "invalid_param"`) {
		t.Fatalf("expected invalid_param JSON, got code=%d out=%s", code, stdout.String())
	}
}
