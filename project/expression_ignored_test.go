package project

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
)

const ignoredRowGraph = `instrument ins {
  voice %s { out = saw(pitch) * env(gate, 300ms) * 0.2 }
}
`

func ignoredRowScore(kind, declaration, notes, row string) string {
	body := "{}"
	if kind == "guitar" {
		body = "{ experimental = on }"
	}
	return "cicada 2\ntempo 100\n" + declaration + "track lead " + kind + " " + body + "\npattern line { step = 1/4 " + notes + "\n  " + row + "\n}\nscene m { lead = line }\nsong { m }\n"
}

func checkIgnoredRowScore(t *testing.T, source string) []notation.Diagnostic {
	t.Helper()
	score, diagnostics := notation.Parse([]byte(source))
	if len(diagnostics) != 0 {
		t.Fatalf("parse: %+v\n%s", diagnostics, source)
	}
	_, diagnostics = FromScore(score)
	return diagnostics
}

// TestExpressionRowsOnVoicesThatIgnoreThem guards the rule that a row passes
// check only when the track's voice plays it. The refusal names the track, the
// voice and the voices that do play the row, and points at the row.
func TestExpressionRowsOnVoicesThatIgnoreThem(t *testing.T) {
	rows := map[string]string{
		"bend":     "bend: 0ct -50ct 0ct +30ct",
		"vibrato":  "vibrato: 0ct 30ct 10ct 0ct",
		"pressure": "pressure: 0 0.5 0.9 0.2",
		"timbre":   "timbre: 0.5 0.9 0.1 0.5",
	}
	notes := "d3 e3 f3 g3"
	chords := "[d3 f3] [e3 g3] [f3 a3] [g3 b3]"
	type voice struct {
		name, kind, declaration, notes string
		ignores                        []string // rows the voice ignores
		describes                      string   // text the refusal gives for the voice
	}
	all := []string{"bend", "vibrato", "pressure", "timbre"}
	for _, test := range []voice{
		{"guitar", "guitar", "", notes, all, "the guitar voice"},
		{"modeled marimba", "model_marimba", "", notes, all, "the modeled voice model_marimba"},
		{"modeled conga", "model_conga", "", notes, all, "the modeled voice model_conga"},
		{"modeled steelpan", "model_steelpan", "", notes, all, "the modeled voice model_steelpan"},
		{"acid", "acid", "", notes, []string{"pressure", "timbre"}, "the acid voice"},
		{"mono instrument", "ins", strings.Replace(ignoredRowGraph, "%s", "mono", 1), notes, nil, ""},
		{"poly instrument without chords", "ins", strings.Replace(ignoredRowGraph, "%s", "poly", 1), notes, all, "the voice poly instrument ins"},
		{"poly instrument with chords", "ins", strings.Replace(ignoredRowGraph, "%s", "poly", 1), chords, nil, ""},
	} {
		for _, name := range all {
			t.Run(test.name+"/"+name, func(t *testing.T) {
				source := ignoredRowScore(test.kind, test.declaration, test.notes, rows[name])
				diagnostics := checkIgnoredRowScore(t, source)
				ignored := false
				for _, row := range test.ignores {
					ignored = ignored || row == name
				}
				if !ignored {
					if len(diagnostics) != 0 {
						t.Fatalf("a row the voice plays was refused: %+v", diagnostics)
					}
					return
				}
				if len(diagnostics) != 1 || diagnostics[0].Code != "CICADA-UNSUPPORTED" {
					t.Fatalf("diagnostics = %+v, want one CICADA-UNSUPPORTED", diagnostics)
				}
				message := diagnostics[0].Message
				for _, want := range []string{"track lead", test.describes, name + ": rows", "acid tracks, voice mono instruments"} {
					if name != "bend" && name != "vibrato" && want == "acid tracks, voice mono instruments" {
						want = "voice mono instruments"
					}
					if !strings.Contains(message, want) {
						t.Fatalf("message %q lacks %q", message, want)
					}
				}
				// The row sits on the line after the notes, which is line 6 or 9
				// depending on the declaration; it is never the file's first line.
				if diagnostics[0].Position.Line < 4 || !strings.Contains(strings.Split(source, "\n")[diagnostics[0].Position.Line-1], name+":") {
					t.Fatalf("diagnostic at %+v does not point at the %s row\n%s", diagnostics[0].Position, name, source)
				}
			})
		}
	}
}

// A row whose every value is the neutral one asks for nothing, so every voice
// plays it as written.
func TestNeutralExpressionRowsPassOnAnyVoice(t *testing.T) {
	for _, kind := range []string{"guitar", "model_marimba", "acid"} {
		source := ignoredRowScore(kind, "", "d3 e3 f3 g3", "bend: 0ct . . 0ct\n  vibrato: 0ct . . .\n  pressure: 0 . . 0\n  timbre: 0.5 . . .")
		if diagnostics := checkIgnoredRowScore(t, source); len(diagnostics) != 0 {
			t.Errorf("%s: neutral rows refused: %+v", kind, diagnostics)
		}
	}
}
