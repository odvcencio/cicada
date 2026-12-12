package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
)

type planCompiler struct{}

func (planCompiler) Compile(source []byte, _ map[string][]byte) (*edit.Plan, error) {
	score, ds := notation.Parse(source)
	for _, d := range ds {
		if d.Severity == "error" {
			return nil, fmt.Errorf("%s", d.Message)
		}
	}
	p, ds := project.FromScore(score)
	if p == nil {
		return nil, fmt.Errorf("%v", ds)
	}
	return project.EditPlan(p, source), nil
}

func selectedOption(t *testing.T, html string) string {
	t.Helper()
	m := regexp.MustCompile(`<option value="([^"]*)" selected`).FindStringSubmatch(html)
	if m == nil {
		t.Fatalf("no selected option in %s", html)
	}
	return m[1]
}

func TestProjectScaleSelectListsEveryScale(t *testing.T) {
	if !slices.Equal(projectScales, notation.ScaleNames()) {
		t.Fatalf("projectScales = %v, want %v", projectScales, notation.ScaleNames())
	}
	// The generator converts a position in phraseScales into a phrase.Scale: it keeps its eight names.
	if len(phraseScales) != 8 || phraseScales[7] != "blues" {
		t.Fatalf("phraseScales changed: %v", phraseScales)
	}
}

func TestProjectSettingsSaveKeepsNewScaleKey(t *testing.T) {
	for _, scale := range []string{"lydian", "locrian", "melodic", "majpent"} {
		source := []byte("cicada 2\ntitle \"Old\"\ntempo 120\nkey f " + scale + "\ntrack bass acid {}\npattern p acid steps=1 { 1 }\nscene s { bass=p }\nsong { s }\n")
		// The form posts the selected option; a save that changes only the title sends it back.
		posted := selectedOption(t, gosx.RenderHTML(selectInput("scale", scale, projectScales)))
		result, err := edit.Apply(source, edit.Envelope{Version: 1, Revision: edit.Revision(source), Intents: []edit.Intent{&edit.SetProjectSettings{Title: "New", TempoMilli: 120000, Root: "f", Scale: posted}}}, edit.Options{Compiler: planCompiler{}})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(result.Source), "key f "+scale+"\n") || !strings.Contains(string(result.Source), `title "New"`) {
			t.Fatalf("save changed the key:\n%s", result.Source)
		}
	}
}

func TestScaleLockChoicesMatchValidator(t *testing.T) {
	for _, name := range scaleLockChoices {
		if !notation.IsValidPatternScaleLock(name) {
			t.Errorf("form offers %s, which the validator refuses", name)
		}
	}
	// Every name the validator accepts is offered: the key scales (mixo is mixolydian) and the fixed words.
	want := []string{"off", "on", "harmonic_minor", "mixolydian"}
	for _, name := range notation.ScaleNames() {
		if name != "mixo" && name != "harmonic" {
			want = append(want, name)
		}
	}
	for _, name := range want {
		if !slices.Contains(scaleLockChoices, name) {
			t.Errorf("form lacks %s", name)
		}
	}
	if len(scaleLockChoices) != len(want) {
		t.Errorf("form offers %d names, validator accepts %d", len(scaleLockChoices), len(want))
	}
	for _, name := range []string{"locrian", "melodic", "majpent"} {
		if got := selectedOption(t, gosx.RenderHTML(selectInput("scale_lock", name, scaleLockChoices))); got != name {
			t.Fatalf("scale_lock = %s posts %s", name, got)
		}
	}
}
