package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectFormatIsCheckedBeforeAnyScoreIsWritten(t *testing.T) {
	root := t.TempDir()
	score := filepath.Join(root, "a.cicada")
	original := []byte("title \"A\"\ntrack bass acid {}\npattern pulse {1 . 5 .}\nscene main {bass=pulse}\nsong {main}\n")
	if err := os.WriteFile(score, original, 0600); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(root, "z.cicada")
	if err := os.WriteFile(bad, []byte("pattern { !!!"), 0600); err != nil {
		t.Fatal(err)
	}
	var output, diagnostics bytes.Buffer
	if err := formatProject(root, false, &output, &diagnostics); err == nil || !strings.Contains(err.Error(), bad) {
		t.Fatalf("invalid score did not stop project format: %v", err)
	}
	if current, err := os.ReadFile(score); err != nil || !bytes.Equal(current, original) {
		t.Fatalf("valid score changed before all scores parsed: %q, %v", current, err)
	}
	if err := os.Remove(bad); err != nil {
		t.Fatal(err)
	}
	subdir := filepath.Join(root, "songs")
	if err := os.Mkdir(subdir, 0755); err != nil {
		t.Fatal(err)
	}
	subscore := filepath.Join(subdir, "second.cicada")
	if err := os.WriteFile(subscore, original, 0600); err != nil {
		t.Fatal(err)
	}
	hidden := filepath.Join(root, ".draft")
	if err := os.Mkdir(hidden, 0755); err != nil {
		t.Fatal(err)
	}
	hiddenScore := filepath.Join(hidden, "idea.cicada")
	if err := os.WriteFile(hiddenScore, original, 0600); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(root, "nested")
	if err := os.Mkdir(nested, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "cicada.mod"), []byte("project nested\ncicada 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	nestedScore := filepath.Join(nested, "own.cicada")
	if err := os.WriteFile(nestedScore, original, 0600); err != nil {
		t.Fatal(err)
	}
	output.Reset()
	diagnostics.Reset()
	if err := formatProject(root, true, &output, &diagnostics); err == nil || !strings.Contains(err.Error(), "3 score(s)") {
		t.Fatalf("check did not report format change: %v", err)
	}
	if current, err := os.ReadFile(score); err != nil || !bytes.Equal(current, original) {
		t.Fatalf("check wrote score: %q, %v", current, err)
	}
	if err := formatProject(root, false, &output, &diagnostics); err != nil {
		t.Fatal(err)
	}
	if current, err := os.ReadFile(score); err != nil || bytes.Equal(current, original) {
		t.Fatalf("project score was not formatted: %q, %v", current, err)
	}
	if current, err := os.ReadFile(subscore); err != nil || bytes.Equal(current, original) {
		t.Fatalf("score in project subdirectory was not formatted: %q, %v", current, err)
	}
	if current, err := os.ReadFile(hiddenScore); err != nil || bytes.Equal(current, original) {
		t.Fatalf("score in hidden project directory was not formatted: %q, %v", current, err)
	}
	if current, err := os.ReadFile(nestedScore); err != nil || !bytes.Equal(current, original) {
		t.Fatalf("nested project score changed: %q, %v", current, err)
	}
	if err := formatProject(root, true, &output, &diagnostics); err != nil {
		t.Fatalf("formatted project did not pass check: %v", err)
	}
}

// CIC-13: formatting a project must preserve identifiers that look like a
// number plus a unit, canonicalize real units beside them, and leave a
// project that passes again under --check (i.e. the output parses and is
// idempotent).
func TestProjectFormatPreservesIdentifiersThatLookLikeUnits(t *testing.T) {
	root := t.TempDir()
	score := filepath.Join(root, "main.cicada")
	source := []byte("track infdb acid { cutoff = 2khz level = -6db }\ntrack nanhz acid {}\ntrack infinitykhz acid {}\npattern infdb { 1 . }\npattern nanhz { 1 . }\npattern infinitykhz { 1 . }\nscene main { infdb=infdb nanhz=nanhz infinitykhz=infinitykhz }\nsong { main }\n")
	if err := os.WriteFile(score, source, 0600); err != nil {
		t.Fatal(err)
	}
	var output, diagnostics bytes.Buffer
	if err := formatProject(root, false, &output, &diagnostics); err != nil {
		t.Fatal(err)
	}
	current, err := os.ReadFile(score)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"track infdb ", "track nanhz ", "track infinitykhz ", "2kHz", "-6dB"} {
		if !strings.Contains(string(current), want) {
			t.Fatalf("formatted project lost %q:\n%s", want, current)
		}
	}
	for _, unwanted := range []string{"infdB", "nanHz", "infinitykHz"} {
		if strings.Contains(string(current), unwanted) {
			t.Fatalf("formatted project changed identifier into %q:\n%s", unwanted, current)
		}
	}
	if err := formatProject(root, true, &output, &diagnostics); err != nil {
		t.Fatalf("formatted project did not pass check: %v\n%s", err, current)
	}
}

// The semantic safeguard refuses a formatted candidate that changes the
// music when the complete project loads cleanly, and stays out of the way
// when no complete project context is available.
func TestCheckFormattedEquivalentRefusesSemanticChange(t *testing.T) {
	root := t.TempDir()
	score := filepath.Join(root, "main.cicada")
	source := []byte("track infdb acid { cutoff = 2khz level = -6db }\npattern riff { 1 . }\nscene main { infdb=riff }\nsong { main }\n")
	if err := os.WriteFile(score, source, 0600); err != nil {
		t.Fatal(err)
	}
	unchangedForm := []byte("track infdb acid {\n  level = -6dB\n  cutoff = 2kHz\n}\n\npattern riff {\n  1 .\n}\n\nscene main {\n  infdb = riff\n}\n\nsong {\n  main\n}\n")
	if err := checkFormattedEquivalent(score, map[string][]byte{score: unchangedForm}); err != nil {
		t.Fatalf("equivalent formatting refused: %v", err)
	}
	changed := bytes.ReplaceAll(unchangedForm, []byte("infdb"), []byte("other"))
	if err := checkFormattedEquivalent(score, map[string][]byte{score: changed}); err == nil {
		t.Fatal("semantic change in formatted candidate was accepted")
	} else if !strings.Contains(err.Error(), "not semantically equivalent") && !strings.Contains(err.Error(), "refused") {
		t.Fatalf("refusal did not name the failure: %v", err)
	}
	if err := checkFormattedEquivalent(filepath.Join(root, "missing.cicada"), map[string][]byte{}); err != nil {
		t.Fatalf("missing project context should skip the check, got: %v", err)
	}
}
