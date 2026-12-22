package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/plugintest"
)

func compileCLAPFixtures(t *testing.T) (workerPath, instrumentCLAP, effectCLAP string) {
	t.Helper()
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler cc not found")
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", ".."))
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
	workerPath = compile(filepath.Join(binDir, plugintest.WorkerName()), plugintest.WorkerArgs(root)...)
	instrumentCLAP = compile(filepath.Join(binDir, "instrument.clap"),
		"-shared", "-fPIC", filepath.Join(root, "tools", "clap-freeze", "testdata", "instrument.c"))
	effectCLAP = compile(filepath.Join(binDir, "effect.clap"),
		"-shared", "-fPIC", filepath.Join(root, "tools", "clap-freeze", "testdata", "effect.c"), "-lm")
	t.Setenv("CICADA_CLAP_WORKER", workerPath)
	return workerPath, instrumentCLAP, effectCLAP
}

func TestCicadaClapFreezeCLI(t *testing.T) {
	_, instrumentCLAP, effectCLAP := compileCLAPFixtures(t)

	// -list preserves exact JSON keys
	var listOut bytes.Buffer
	if err := run([]string{"-list", "-plugin", instrumentCLAP}, &listOut); err != nil {
		t.Fatalf("-list: %v", err)
	}
	var listDoc struct {
		Plugin       string `json:"plugin"`
		PluginSHA256 string `json:"plugin_sha256"`
		Plugins      []struct {
			ID string `json:"id"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal(listOut.Bytes(), &listDoc); err != nil || len(listDoc.Plugins) != 1 || listDoc.Plugins[0].ID != "dev.cicada.freeze-proof" {
		t.Fatalf("unexpected -list output: err=%v out=%s", err, listOut.String())
	}

	// -params lists parameters
	var paramsOut bytes.Buffer
	if err := run([]string{"-params", "-plugin", effectCLAP}, &paramsOut); err != nil {
		t.Fatalf("-params: %v", err)
	}
	if !strings.Contains(paramsOut.String(), `"Gain"`) || !strings.Contains(paramsOut.String(), `"Drive"`) {
		t.Fatalf("unexpected -params output: %s", paramsOut.String())
	}

	// Instrument freeze + existing output refusal
	dir := t.TempDir()
	scorePath := filepath.Join(dir, "main.cicada")
	if err := os.WriteFile(scorePath, []byte("cicada 2\ntempo 120\ntrack keys piano {}\npattern p { c4 . e4 . }\nscene m { keys = p }\nsong { m }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	outWAV := filepath.Join(dir, "frozen.wav")
	var freezeOut bytes.Buffer
	if err := run([]string{"-track", "keys", "-plugin", instrumentCLAP, "-o", outWAV, "-tail", "250ms", scorePath}, &freezeOut); err != nil {
		t.Fatalf("instrument freeze: %v", err)
	}
	if !strings.Contains(freezeOut.String(), `"note_dialect":"midi1"`) || !strings.Contains(freezeOut.String(), `"latency_frames":64`) {
		t.Fatalf("unexpected freeze output: %s", freezeOut.String())
	}
	if err := run([]string{"-track", "keys", "-plugin", instrumentCLAP, "-o", outWAV, scorePath}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected refusal when overwriting existing -o WAV")
	}

	// Effect freeze with -param
	fxWAV := filepath.Join(dir, "frozen-fx.wav")
	var fxOut bytes.Buffer
	if err := run([]string{"-effect", "-track", "keys", "-plugin", effectCLAP, "-param", "Gain=1.5", "-o", fxWAV, "-tail", "100ms", scorePath}, &fxOut); err != nil {
		t.Fatalf("effect freeze: %v", err)
	}
	if !strings.Contains(fxOut.String(), `"latency_frames":32`) {
		t.Fatalf("unexpected effect output: %s", fxOut.String())
	}
}
