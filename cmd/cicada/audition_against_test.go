package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/scoreaudition"
	"m31labs.dev/cicada/render"
)

func TestAuditionAgainstCLIFlagAndJSON(t *testing.T) {
	dir := t.TempDir()
	scoreSrc := `cicada 2
title "Audition Against"
tempo 120
key a minor
track drums drums {}
track bass acid { cutoff = 700Hz }
pattern beat drums {
  bd: X... X... X... X...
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
	insp, err := inspectScore(scorePath)
	if err != nil {
		t.Fatal(err)
	}
	refWAV := filepath.Join(dir, "ref.wav")
	f, err := os.Create(refWAV)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := render.WAV(insp.score, render.Options{SampleRate: 48000, Bits: 24, Bars: 2, TailSec: 0}, f); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if err := auditionCommand([]string{scorePath, "--against", refWAV, "--no-bands", "--json"}, &stdout, &stderr); err != nil {
		t.Fatalf("audition --against --json failed: %v (stderr=%s)", err, stderr.String())
	}
	var report scoreaudition.Report
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("decode audition --json: %v\n%s", err, stdout.String())
	}
	if report.Reference == nil || len(report.Reference.Bands) != 7 {
		t.Fatalf("expected 7-band reference comparison in JSON, got %+v", report.Reference)
	}

	// Missing reference returns invalid_reference in --json mode.
	stdout.Reset()
	stderr.Reset()
	err = auditionCommand([]string{scorePath, "--against", filepath.Join(dir, "missing.wav"), "--json"}, &stdout, &stderr)
	if err == nil {
		t.Fatal("expected error for missing reference WAV")
	}
	var errDoc auditionErrorDocument
	if jsonErr := json.Unmarshal(stdout.Bytes(), &errDoc); jsonErr != nil {
		t.Fatalf("decode error JSON: %v", jsonErr)
	}
	if errDoc.Error.Code != "invalid_reference" || !strings.Contains(errDoc.Error.Message, "missing.wav") {
		t.Fatalf("unexpected error JSON: %+v", errDoc)
	}
}
