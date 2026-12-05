package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/phrase"
	"m31labs.dev/cicada/render"
)

func TestProjectCLI(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "cicada")
	build := exec.Command("go", "build", "-o", bin, ".")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, output)
	}
	first := filepath.Join("..", "..", "examples", "first-acid.cicada")
	other := filepath.Join("..", "..", "examples", "glassbass.cicada")
	jsonPath := filepath.Join(t.TempDir(), "score.json")
	textPath := filepath.Join(t.TempDir(), "score.cicada")
	run := func(wantCode int, args ...string) string {
		t.Helper()
		command := exec.Command(bin, args...)
		output, err := command.CombinedOutput()
		if wantCode == 0 && err != nil {
			t.Fatalf("cicada %v: %v\n%s", args, err, output)
		}
		if wantCode != 0 {
			exit, ok := err.(*exec.ExitError)
			if !ok || exit.ExitCode() != wantCode {
				t.Fatalf("cicada %v: want exit %d, got %v\n%s", args, wantCode, err, output)
			}
		}
		return string(output)
	}
	generated := filepath.Join(t.TempDir(), "generated.cicada")
	var draws []phrase.Draw
	if err := json.Unmarshal([]byte(run(0, "gen", "--seed", "4242", "--key", "a", "--scale", "minor", "--trace", "-o", generated)), &draws); err != nil {
		t.Fatalf("generator trace is not JSON: %v", err)
	}
	if len(draws) == 0 || draws[0].Raw != 744572222 || draws[0].Pass != "rhythm" {
		t.Fatalf("generator trace lost the fixed stream vector: %+v", draws)
	}
	if output := run(0, "validate", generated); output != generated+"\n" {
		t.Fatalf("generated source failed validation: %q", output)
	}
	run(0, "fmt", "--check", generated)
	if output := run(1, "gen", "--density", "NaN", "-o", filepath.Join(t.TempDir(), "invalid.cicada")); !strings.Contains(output, "CICADA-PARAM") {
		t.Fatalf("invalid generator density was accepted: %q", output)
	}
	if output := run(0, "convert", first, "-o", jsonPath); output != jsonPath+"\n" {
		t.Fatalf("convert output: %q", output)
	}
	run(0, "fmt", jsonPath, "--check")
	run(0, "convert", jsonPath, "-o", textPath)
	if output := run(0, "compare", "--semantic", first, textPath); output != "equal\n" {
		t.Fatalf("compare output: %q", output)
	}
	if output := run(1, "compare", "--semantic", first, other); !strings.Contains(output, "different") {
		t.Fatalf("difference output: %q", output)
	}
	badPath := filepath.Join(t.TempDir(), "bad-parameter.cicada")
	badSource := "cicada 1\ntrack bass acid {\n  cutoff = 50ms\n}\npattern p acid steps=1 { 1 }\nscene main { bass=p }\nsong { main }\n"
	if err := os.WriteFile(badPath, []byte(badSource), 0644); err != nil {
		t.Fatal(err)
	}
	if output := run(1, "validate", badPath); !strings.Contains(output, badPath+":3:12: error CICADA-PARAM:") {
		t.Fatalf("validation did not point to the invalid value: %q", output)
	}
	unicodePath := filepath.Join(t.TempDir(), "unicode-column.cicada")
	unicodeSource := "cicada 1\ntitle \"🎵\" track bass acid { cutoff = 50ms }\npattern p acid steps=1 { 1 }\nscene main { bass=p }\nsong { main }\n"
	if err := os.WriteFile(unicodePath, []byte(unicodeSource), 0644); err != nil {
		t.Fatal(err)
	}
	if output := run(1, "validate", unicodePath); !strings.Contains(output, unicodePath+":2:38: error CICADA-PARAM:") {
		t.Fatalf("validation did not use a Unicode scalar column: %q", output)
	}
	voiceLimit := filepath.Join("..", "..", "testdata", "invalid", "over-256-voices.cicada")
	if output := run(1, "validate", voiceLimit); !strings.Contains(output, voiceLimit+":28:8: error CICADA-LIMIT:") {
		t.Fatalf("validation accepted a score above the voice ceiling: %q", output)
	}
	voiceWAV := filepath.Join(t.TempDir(), "over-256-voices.wav")
	if output := run(1, "render", voiceLimit, "-o", voiceWAV, "--bars", "1"); !strings.Contains(output, "CICADA-LIMIT") {
		t.Fatalf("render accepted a score above the voice ceiling: %q", output)
	}
	if _, err := os.Stat(voiceWAV); !os.IsNotExist(err) {
		t.Fatalf("invalid render left an output file: %v", err)
	}
	drumTranspose := filepath.Join("..", "..", "testdata", "invalid", "unsupported-drum-transpose.cicada")
	if output := run(1, "validate", drumTranspose); !strings.Contains(output, drumTranspose+":3:") || !strings.Contains(output, "CICADA-UNSUPPORTED") {
		t.Fatalf("validation accepted drum transpose: %q", output)
	}
	invalidScale := filepath.Join("..", "..", "testdata", "invalid", "invalid-scale-degree.cicada")
	if output := run(1, "validate", invalidScale); !strings.Contains(output, invalidScale+":4:") || !strings.Contains(output, "CICADA-SCALE-DEGREE") {
		t.Fatalf("invalid scale fixture did not report its degree: %q", output)
	}
	warningPath := filepath.Join("..", "..", "testdata", "warnings", "slide-into-rest.cicada")
	if output := run(0, "validate", warningPath); strings.Count(output, "CICADA-SLIDE-REST") != 1 {
		t.Fatalf("validation repeated a source warning: %q", output)
	}
	badWithWarning := filepath.Join(t.TempDir(), "warning-before-error.cicada")
	badWithWarningSource := "cicada 1\ntrack bass acid {}\npattern p acid steps=2 { 1~ . }\nscene main { ghost=p }\nsong { main }\n"
	if err := os.WriteFile(badWithWarning, []byte(badWithWarningSource), 0644); err != nil {
		t.Fatal(err)
	}
	if output := run(1, "convert", badWithWarning, "-o", filepath.Join(t.TempDir(), "bad.json")); !strings.Contains(output, badWithWarning+":4:14: error CICADA-REFERENCE:") || strings.Contains(output, "warning CICADA-SLIDE-REST") {
		t.Fatalf("conversion reported a warning instead of the error: %q", output)
	}
	var dense strings.Builder
	dense.WriteString("cicada 1\n")
	for track := 0; track < 16; track++ {
		fmt.Fprintf(&dense, "track t%d acid {}\n", track)
	}
	denseSteps := strings.TrimSpace(strings.Repeat("1 ", 64))
	for track := 0; track < 16; track++ {
		for slot := 0; slot < 16; slot++ {
			fmt.Fprintf(&dense, "pattern p%d_%d acid steps=64 slot=%d { %s }\n", track, slot, slot, denseSteps)
		}
	}
	for slot := 0; slot < 16; slot++ {
		fmt.Fprintf(&dense, "scene s%d {", slot)
		for track := 0; track < 16; track++ {
			fmt.Fprintf(&dense, " t%d=p%d_%d", track, track, slot)
		}
		dense.WriteString(" }\n")
	}
	dense.WriteString("song {")
	for slot := 0; slot < 16; slot++ {
		fmt.Fprintf(&dense, " s%d", slot)
	}
	dense.WriteString(" }\n")
	densePath := filepath.Join(t.TempDir(), "dense.cicada")
	if err := os.WriteFile(densePath, []byte(dense.String()), 0644); err != nil {
		t.Fatal(err)
	}
	// The 16-track, 64-step dense score used to exceed the 2 MiB cap; it is
	// valid now and converts to JSON that reads back.
	if output := run(0, "validate", densePath); output != densePath+"\n" {
		t.Fatalf("validation refused a dense score: %q", output)
	}
	denseJSON := filepath.Join(t.TempDir(), "dense.json")
	if output := run(0, "convert", densePath, "-o", denseJSON); output != denseJSON+"\n" {
		t.Fatalf("conversion refused a dense score: %q", output)
	}
	denseBack := filepath.Join(t.TempDir(), "dense-back.cicada")
	if output := run(0, "convert", denseJSON, "-o", denseBack); output != denseBack+"\n" {
		t.Fatalf("dense JSON did not read back: %q", output)
	}
	// A JSON body just over the 64 MiB cap is refused with the new text.
	denseBytes, err := os.ReadFile(denseJSON)
	if err != nil {
		t.Fatal(err)
	}
	overCap := filepath.Join(t.TempDir(), "over-cap.json")
	padded := append(denseBytes, bytes.Repeat([]byte(" "), 64<<20-len(denseBytes)+1)...)
	if err := os.WriteFile(overCap, padded, 0644); err != nil {
		t.Fatal(err)
	}
	if output := run(1, "convert", overCap, "-o", filepath.Join(t.TempDir(), "over.cicada")); !strings.Contains(output, "CICADA-LIMIT: project JSON exceeds 64 MiB") {
		t.Fatalf("validation accepted JSON above the cap: %q", output)
	}
	if output := run(2, "convert", first, jsonPath); !strings.Contains(output, "usage:") {
		t.Fatalf("usage output: %q", output)
	}
	data, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 {
		t.Fatal("empty conversion output")
	}
	duplicateJSON := filepath.Join(t.TempDir(), "duplicate.json")
	if err := os.WriteFile(duplicateJSON, []byte(`{"tracks":[{"id":"a","id":"b"}]}`), 0644); err != nil {
		t.Fatal(err)
	}
	if output := run(1, "convert", duplicateJSON, "-o", filepath.Join(t.TempDir(), "duplicate.cicada")); !strings.Contains(output, duplicateJSON+"#/tracks/0/id:1:22: error CICADA-DUPLICATE:") {
		t.Fatalf("duplicate JSON key lost its pointer and position: %q", output)
	}
	invalidVersion := filepath.Join(t.TempDir(), "future.json")
	if err := os.WriteFile(invalidVersion, []byte(strings.Replace(string(data), `"version": 1`, `"version": 2`, 1)), 0644); err != nil {
		t.Fatal(err)
	}
	if output := run(1, "convert", invalidVersion, "-o", filepath.Join(t.TempDir(), "future.cicada")); !strings.Contains(output, invalidVersion+"#/version:") || !strings.Contains(output, ":3: error CICADA-VERSION:") {
		t.Fatalf("future JSON version lost its diagnostic code: %q", output)
	}
	wavPath := filepath.Join(t.TempDir(), "first-acid.wav")
	if output := run(0, "render", first, "-o", wavPath, "--rate", "48000", "--bits", "24", "--bars", "16", "--tail", "3s"); !strings.Contains(output, "clipped samples") {
		t.Fatalf("render report omitted clipping count: %q", output)
	}
	if output := run(0, "verify-wav", wavPath, "--rate", "48000", "--bits", "24", "--bars", "16", "--tail", "3s", "--peak-max-db", "-0.3", "--dc-max-db", "-60"); !strings.Contains(output, "1479653 frames") {
		t.Fatalf("unexpected WAV verification: %q", output)
	}
	if output := run(1, "verify-wav", wavPath, "--rate", "48000", "--bits", "24", "--bars", "16", "--tail", "3s", "--peak-max-db", "-80", "--dc-max-db", "-60"); !strings.Contains(output, "exceeds") {
		t.Fatalf("strict peak ceiling was not enforced: %q", output)
	}
	stemDir := filepath.Join(t.TempDir(), "stems")
	if output := run(0, "stems", first, "-o", stemDir, "--bars", "1", "--tail", "0s"); !strings.Contains(output, "stems") {
		t.Fatalf("stem export: %q", output)
	}
	if output := run(0, "verify-stems", stemDir, "--tap", "pre-comp", "--residual-max-db", "-80"); !strings.Contains(output, "residual") {
		t.Fatalf("stem verification: %q", output)
	}
	midiPath := filepath.Join(t.TempDir(), "first-acid.mid")
	if output := run(0, "midi", first, "-o", midiPath); !strings.Contains(output, "552 notes") {
		t.Fatalf("MIDI export: %q", output)
	}
	if output := run(0, "verify-midi", midiPath, "--ppq", "960", "--type", "1"); !strings.Contains(output, "SMF type 1") {
		t.Fatalf("MIDI verification: %q", output)
	}
	if output := run(1, "verify-midi", midiPath, "--ppq", "480", "--type", "1"); !strings.Contains(output, "differs") {
		t.Fatalf("incorrect MIDI PPQ accepted: %q", output)
	}
	for _, bits := range []string{"16", "32"} {
		formatPath := filepath.Join(t.TempDir(), "first-acid-"+bits+".wav")
		run(0, "render", first, "-o", formatPath, "--bits", bits, "--bars", "1", "--tail", "0s")
		run(0, "verify-wav", formatPath, "--rate", "48000", "--bits", bits, "--bars", "1", "--tail", "0s", "--peak-max-db", "0", "--dc-max-db", "0")
	}
	rangedPath := filepath.Join(t.TempDir(), "first-acid-range.wav")
	if output := run(0, "render", first, "-o", rangedPath, "--from", "1", "--bars", "1", "--tail", "0s"); !strings.Contains(output, "from bar 1") {
		t.Fatalf("--from 1 did not name the first bar: %q", output)
	}
	if output := run(0, "verify-wav", rangedPath, "--from", "1", "--bars", "1", "--tail", "0s", "--peak-max-db", "0", "--dc-max-db", "0", "--report"); !strings.Contains(output, `"from": 1`) {
		t.Fatalf("verify-wav did not report one-based bar 1: %q", output)
	}
	legacyRangePath := filepath.Join(t.TempDir(), "first-acid-legacy-range.wav")
	if output := run(0, "render", first, "-o", legacyRangePath, "--from", "0", "--bars", "1", "--tail", "0s"); !strings.Contains(output, "deprecated") || !strings.Contains(output, "from bar 1") {
		t.Fatalf("legacy --from 0 did not warn and select bar 1: %q", output)
	}
	rangedSecondPath := filepath.Join(t.TempDir(), "first-acid-range-second.wav")
	if output := run(0, "render", first, "-o", rangedSecondPath, "--from", "2", "--bars", "1", "--tail", "0s"); !strings.Contains(output, "from bar 2") {
		t.Fatalf("--from 2 did not select bar 2: %q", output)
	}
	run(1, "render", first, "-o", wavPath, "--from", "17", "--bars", "1")
	run(2, "render", first, "-o", wavPath, "--bits", "8")
	exportSource := filepath.Join(t.TempDir(), "export.cicada")
	if err := os.WriteFile(exportSource, []byte("track bass acid {}\npattern p acid steps=1 { 1 }\nscene main { bass=p }\nsong { main }\nexport web { rate = 44100Hz bits = 16 tail = 0s }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	exportWAV := filepath.Join(t.TempDir(), "web.wav")
	run(0, "render", exportSource, "--export", "web", "-o", exportWAV, "--bars", "1")
	run(0, "verify-wav", exportWAV, "--rate", "44100", "--bits", "16", "--bars", "1", "--tail", "0s", "--peak-max-db", "0", "--dc-max-db", "0")
	if output := run(1, "render", exportSource, "--export", "missed", "-o", filepath.Join(t.TempDir(), "missing.wav"), "--bars", "1"); !strings.Contains(output, "unknown export missed") {
		t.Fatalf("missing export profile was accepted: %q", output)
	}
}

func TestFailedRenderPreservesOutput(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "..", "examples", "first-acid.cicada"))
	if err != nil {
		t.Fatal(err)
	}
	score, diagnostics := notation.Parse(source)
	if len(diagnostics) != 0 {
		t.Fatalf("parse: %+v", diagnostics)
	}
	score.Song = nil // exercise an error after the temporary output file is opened
	path := filepath.Join(t.TempDir(), "existing.wav")
	if err := os.WriteFile(path, []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := renderFile(score, path, render.Options{SampleRate: 48_000, TailSec: 3}, nil); err == nil {
		t.Fatal("expected missing arrangement error")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "keep" {
		t.Fatalf("render replaced existing output: %q, %v", data, err)
	}
}

// TestCheckDenseTwelveTrackScore is the audit's dense12 score: 12 tracks, 16
// patterns of 64 steps each. Its canonical JSON passed 2 MiB, so check refused
// it. It must now pass and finish quickly.
func TestCheckDenseTwelveTrackScore(t *testing.T) {
	var dense strings.Builder
	dense.WriteString("cicada 1\n")
	for track := 0; track < 12; track++ {
		fmt.Fprintf(&dense, "track t%d acid {}\n", track)
	}
	steps := strings.TrimSpace(strings.Repeat("1 ", 64))
	for track := 0; track < 12; track++ {
		for slot := 0; slot < 16; slot++ {
			fmt.Fprintf(&dense, "pattern p%d_%d acid steps=64 slot=%d { %s }\n", track, slot, slot, steps)
		}
	}
	for slot := 0; slot < 16; slot++ {
		fmt.Fprintf(&dense, "scene s%d {", slot)
		for track := 0; track < 12; track++ {
			fmt.Fprintf(&dense, " t%d=p%d_%d", track, track, slot)
		}
		dense.WriteString(" }\n")
	}
	dense.WriteString("song {")
	for slot := 0; slot < 16; slot++ {
		fmt.Fprintf(&dense, " s%d", slot)
	}
	dense.WriteString(" }\n")
	path := filepath.Join(t.TempDir(), "dense12.cicada")
	if err := os.WriteFile(path, []byte(dense.String()), 0644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	start := time.Now()
	err := checkCommand([]string{path}, &stdout, &stderr)
	elapsed := time.Since(start)
	t.Logf("check of %d bytes of source took %v", dense.Len(), elapsed)
	if err != nil {
		t.Fatalf("check refused the dense score: %v\n%s%s", err, stdout.String(), stderr.String())
	}
	if elapsed > 5*time.Second {
		t.Fatalf("check took %v, want under 5s", elapsed)
	}
}
