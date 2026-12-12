package project_test

import (
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// TestAccidentalBeforeOctaveMarkKeepsItsPitch: 3b' is Eb an octave up in C
// major, and the refused order 3'b never compiles, so no step gains a note.
func TestAccidentalBeforeOctaveMarkKeepsItsPitch(t *testing.T) {
	notes := func(steps string) ([]int, []notation.Diagnostic) {
		score, diagnostics := notation.Parse([]byte("cicada 2\nkey c major\ntrack keys poly_keys {}\npattern p notes {\n  " + steps + "\n}\nscene main { keys = p }\nsong { main }\n"))
		for _, d := range diagnostics {
			if d.Severity == "error" {
				return nil, diagnostics
			}
		}
		compiled, err := project.CompilePattern(score, score.Patterns[0], score.Tracks[0])
		if err != nil {
			t.Fatalf("%s: %v", steps, err)
		}
		var out []int
		for i := 0; i < int(compiled[0].Pattern.Len); i++ {
			if step, _ := seq.UnpackStep(compiled[0].Pattern.Steps[i]); step.Gate && !step.Tie {
				out = append(out, int(step.Note))
			}
		}
		return out, diagnostics
	}
	if got, _ := notes("1 3b' 5 -"); !reflect.DeepEqual(got, []int{36, 51, 43}) {
		t.Errorf("3b' plays %v, want [36 51 43]: C, Eb an octave up, G", got)
	}
	if got, _ := notes("1 3' 5 -"); !reflect.DeepEqual(got, []int{36, 52, 43}) {
		t.Errorf("3' plays %v, want [36 52 43]", got)
	}
	if got, _ := notes("c4 eb5 g4 -"); !reflect.DeepEqual(got, []int{60, 75, 67}) {
		t.Errorf("eb5 plays %v, want [60 75 67]", got)
	}
	got, diagnostics := notes("1 3'b 5 -")
	if got != nil {
		t.Errorf("3'b compiled to %v; it must be refused", got)
	}
	refused := false
	for _, d := range diagnostics {
		refused = refused || d.Severity == "error" && d.Code == "CICADA-SYNTAX" && strings.Contains(d.Message, "write the accidental before the octave mark: 3b'")
	}
	if !refused {
		t.Errorf("3'b: no refusal in %+v", diagnostics)
	}
}
