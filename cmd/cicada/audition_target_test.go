package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/scoreaudition"
)

func TestAuditionTargetCLIFlagAndJSON(t *testing.T) {
	dir := t.TempDir()
	scoreSrc := `cicada 2
title "Audition Target"
tempo 132
key g minor
track drums drums {}
track bass acid { cutoff = 700Hz }
pattern beat drums {
  bd: X... ..X. .... .X..
  sd: .... X... .... X...
}
pattern riff { 1 . . 1 5, . 1 . }
scene main { drums = beat bass = riff }
song { main*2 }
`
	scorePath := filepath.Join(dir, "main.cicada")
	if err := os.WriteFile(scorePath, []byte(scoreSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if err := auditionCommand([]string{scorePath, "--target", "ukg", "--no-bands", "--json"}, &stdout, &stderr); err != nil {
		t.Fatalf("audition --target ukg --json failed: %v (stderr=%s)", err, stderr.String())
	}
	var report scoreaudition.Report
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("decode audition --json: %v\n%s", err, stdout.String())
	}
	if report.Reference == nil || report.Reference.Path != "builtin:ukg" || len(report.Reference.Bands) != 7 || len(report.Reference.Notes) == 0 {
		t.Fatalf("expected builtin:ukg 7-band reference comparison in JSON, got %+v", report.Reference)
	}

	// Human text output includes target comparison alongside metrics and bands.
	stdout.Reset()
	stderr.Reset()
	if err := auditionCommand([]string{scorePath, "--target", "neosoul", "--no-bands"}, &stdout, &stderr); err != nil {
		t.Fatalf("audition --target neosoul failed: %v (stderr=%s)", err, stderr.String())
	}
	for _, want := range []string{"target comparison (neosoul — Neo-Soul / R&B):", "integrated:", "centroid:", "note:"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("text output missing %q:\n%s", want, stdout.String())
		}
	}

	// Unknown genre returns unknown_target with sorted valid genre list in --json mode.
	stdout.Reset()
	stderr.Reset()
	if err := auditionCommand([]string{scorePath, "--target", "nonesuch", "--json"}, &stdout, &stderr); err == nil {
		t.Fatal("expected error for unknown target genre")
	}
	var errDoc auditionErrorDocument
	if err := json.Unmarshal(stdout.Bytes(), &errDoc); err != nil {
		t.Fatalf("decode error JSON: %v\n%s", err, stdout.String())
	}
	if errDoc.Error.Code != "unknown_target" || !strings.Contains(errDoc.Error.Message, "acoustic, ambient, house, jungle, lofi, neosoul, synthpop, techno, trap, ukg") {
		t.Fatalf("unexpected error JSON for unknown target: %+v", errDoc)
	}

	// Mutual exclusion with --against returns usage error in --json mode.
	stdout.Reset()
	stderr.Reset()
	if err := auditionCommand([]string{scorePath, "--against", "ref.wav", "--target", "ukg", "--json"}, &stdout, &stderr); err == nil {
		t.Fatal("expected error when --against and --target are both set")
	}
	errDoc = auditionErrorDocument{}
	if err := json.Unmarshal(stdout.Bytes(), &errDoc); err != nil {
		t.Fatalf("decode mutual exclusion error JSON: %v\n%s", err, stdout.String())
	}
	if errDoc.Error.Code != "usage" {
		t.Fatalf("unexpected error JSON for mutual exclusion: %+v", errDoc)
	}

	// MCP audition tool accepts relative score paths and built-in target genres.
	t.Chdir(dir)
	rawArgs, _ := json.Marshal(map[string]any{"score": "main.cicada", "target": "house", "no_bands": true})
	res, isErr := mcpAudition(rawArgs)
	if isErr {
		t.Fatalf("mcpAudition(target=house) failed: %+v", res)
	}
	resBytes, _ := json.Marshal(res)
	var mcpReport scoreaudition.Report
	if err := json.Unmarshal(resBytes, &mcpReport); err != nil {
		t.Fatalf("decode mcpAudition result: %v", err)
	}
	if mcpReport.Reference == nil || mcpReport.Reference.Path != "builtin:house" {
		t.Fatalf("expected builtin:house from mcpAudition, got %+v", mcpReport.Reference)
	}
}
