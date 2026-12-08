package edit_test

import (
	"fmt"
	"testing"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

func TestPatternStartersValidInEveryScale(t *testing.T) {
	for _, scale := range notation.ScaleNames() {
		for _, starter := range []string{"empty", "pulse", "arpeggio", "chords"} {
			t.Run(scale+"/"+starter, func(t *testing.T) {
				source := fmt.Sprintf("cicada 2\ntitle \"x\"\ntempo 120\nkey c %s\ninstrument tone { octave=2 voice poly { out=sine(pitch)*env(gate, 300ms)*0.1 } }\ntrack keys tone { octave=4 }\npattern original notes steps=4 { 1 . . . }\nscene main { keys=off }\nsong { main*4 }\n", scale)
				result := chordEdit(t, []byte(source), &edit.CreatePattern{Name: "idea", Track: "keys", Steps: 32, Scene: "main", Starter: starter})
				score, diagnostics := notation.Parse(result.Source)
				for _, d := range diagnostics {
					if d.Severity == "error" {
						t.Fatalf("validate: %+v\n%s", d, result.Source)
					}
				}
				if p, ds := project.FromScore(score); p == nil {
					t.Fatalf("project: %+v", ds)
				} else if _, err := project.CompileEngine(p, 48_000, 128); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}
