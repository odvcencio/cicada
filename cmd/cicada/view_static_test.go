package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The static score view is the read-only contract `cicada view` freezes:
// escaped source and labels, visible chords and velocities, automation and
// master values, and no script or interactive controls. Interactive launch
// and master-tool behaviour is covered by the GoSX workstation fixtures and
// the real browser checks, not here.

func writeStaticScoreView(t *testing.T, input string) string {
	t.Helper()
	p, err := loadProject(input)
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile(input)
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := writeScoreView(&output, p, string(source), filepath.Base(input)); err != nil {
		t.Fatal(err)
	}
	return output.String()
}

func TestStaticScoreViewIsScriptFreeAndEscapesPayload(t *testing.T) {
	input := filepath.Join("..", "..", "examples", "first-acid.cicada")
	p, err := loadProject(input)
	if err != nil {
		t.Fatal(err)
	}
	p.Title = `<script>alert("score")</script>`
	source := "// <script>alert('source')</script>\n<img src=x onerror=alert(1)>\n" +
		string(mustReadViewTest(t, input))
	var output bytes.Buffer
	if err := writeScoreView(&output, p, source, filepath.Base(input)); err != nil {
		t.Fatal(err)
	}
	page := output.String()
	for _, expected := range []string{
		"&lt;script&gt;",
		"validated snapshot",
		"This export is read only.",
		"bass-a", "lead-a", "bd", "Step 1, note A2",
	} {
		if !strings.Contains(page, expected) {
			t.Errorf("static score view lacks %q", expected)
		}
	}
	for _, forbidden := range []string{
		"<script", "<button", `id="transport-button"`,
		"studio-workspace.js", "studio-audio.js", "Scene launch matrix",
	} {
		if strings.Contains(page, forbidden) {
			t.Errorf("static score view contains interactive markup %q", forbidden)
		}
	}
	bodyStart := strings.Index(page, "<body")
	if bodyStart < 0 {
		t.Fatal("static score view has no body tag")
	}
	bodyTag := page[bodyStart : strings.Index(page[bodyStart:], ">")+bodyStart]
	if strings.Contains(bodyTag, "data-studio") {
		t.Fatalf("static score view body carries the studio branch: %s", bodyTag)
	}
}

func TestStaticScoreViewShowsChordsPitchRowsAndVelocity(t *testing.T) {
	input := filepath.Join("..", "..", "examples", "experimental-chords.cicada")
	p, err := loadProject(input)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for patternIndex := range p.Patterns {
		if found {
			break
		}
		for _, step := range p.Patterns[patternIndex].Data {
			if step != nil && len(step.Notes) > 0 {
				step.Velocity = 73
				found = true
				break
			}
		}
	}
	if !found {
		t.Fatal("example has no chord step")
	}
	var output bytes.Buffer
	if err := writeScoreView(&output, p, string(mustReadViewTest(t, input)), filepath.Base(input)); err != nil {
		t.Fatal(err)
	}
	page := output.String()
	for _, expected := range []string{
		"harmony", "keys", "verse",
		`class="cell note chord`,
		"Step 1, chord D4, F4, A4",
		`aria-label="Step 1, D4"`, `aria-label="Step 1, F4"`, `aria-label="Step 1, A4"`,
		`aria-label="Velocity 73"`, ">73</span>",
	} {
		if !strings.Contains(page, expected) {
			t.Errorf("static score view lacks chord detail %q", expected)
		}
	}
	if strings.Contains(page, "<script") || strings.Contains(page, "<button") {
		t.Fatal("static chord view is not script- and control-free")
	}
}

func TestStaticScoreViewShowsMixedMeters(t *testing.T) {
	cases := []struct {
		file    string
		title   string
		pattern string
		meter   string
		steps   string
	}{
		{"meter-waltz.cicada", "Waltz", "oom", "3/4", "3 steps"},
		{"meter-jig.cicada", "Jig", "jig", "6/8", "6 steps"},
	}
	for _, tc := range cases {
		page := writeStaticScoreView(t, filepath.Join("..", "..", "examples", tc.file))
		for _, expected := range []string{tc.title, tc.pattern, tc.meter, tc.steps} {
			if !strings.Contains(page, expected) {
				t.Errorf("%s: static score view lacks %q", tc.file, expected)
			}
		}
		if strings.Contains(page, "<script") {
			t.Errorf("%s: static score view contains a script tag", tc.file)
		}
	}
}

func TestStaticScoreViewShowsMasterValues(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mastering.cicada")
	if err := os.WriteFile(path, acceptedMasterScore(t), 0600); err != nil {
		t.Fatal(err)
	}
	page := writeStaticScoreView(t, path)
	for _, expected := range []string{
		"Master chain", "glue · comp", "Safety limiter",
		"streaming", "-14 LUFS", "-1 dBTP",
	} {
		if !strings.Contains(page, expected) {
			t.Errorf("static score view lacks master value %q", expected)
		}
	}
}
