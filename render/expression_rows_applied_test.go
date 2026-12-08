package render

import (
	"bytes"
	"testing"

	"m31labs.dev/cicada/notation"
)

// TestAcceptedExpressionRowsChangeTheRender is the other half of the rule that
// check refuses rows a voice ignores: each row check accepts must change the
// rendered bytes. Without this a voice could start ignoring a row and check
// would still pass it.
func TestAcceptedExpressionRowsChangeTheRender(t *testing.T) {
	mono := "instrument ins {\n  voice mono { out = saw(pitch) * env(gate, 300ms) * 0.2 * (0.5 + pressure * 0.5) * (1 - timbre * 0.5) }\n}\n"
	poly := "instrument ins {\n  voice poly { out = saw(pitch) * env(gate, 300ms) * 0.2 * (0.5 + pressure * 0.5) * (1 - timbre * 0.5) }\n}\n"
	notes, chords := "d3 e3 f3 g3", "[d3 f3] [e3 g3] [f3 a3] [g3 b3]"
	rows := map[string]string{
		"bend": "bend: 0ct -50ct 0ct +30ct", "vibrato": "vibrato: 0ct 30ct 10ct 0ct",
		"pressure": "pressure: 0 0.5 0.9 0.2", "timbre": "timbre: 0.5 0.9 0.1 0.5",
	}
	for _, test := range []struct {
		name, declaration, kind, notes string
		rows                           []string
	}{
		{"acid", "", "acid", notes, []string{"bend", "vibrato"}},
		{"voice mono", mono, "ins", notes, []string{"bend", "vibrato", "pressure", "timbre"}},
		{"voice poly with chords", poly, "ins", chords, []string{"bend", "vibrato", "pressure", "timbre"}},
	} {
		for _, row := range test.rows {
			t.Run(test.name+"/"+row, func(t *testing.T) {
				render := func(withRow bool) []byte {
					source := "cicada 2\ntempo 100\nkey d minor\n" + test.declaration + "track lead " + test.kind + " {}\npattern line { step = 1/4 " + test.notes
					if withRow {
						source += "\n  " + rows[row]
					}
					source += "\n}\nscene m { lead = line }\nsong { m }\n"
					score, diagnostics := notation.Parse([]byte(source))
					if len(diagnostics) != 0 {
						t.Fatalf("parse: %+v", diagnostics)
					}
					var out bytes.Buffer
					if _, err := WAV(score, Options{SampleRate: 44100, Bits: 24}, &out); err != nil {
						t.Fatal(err)
					}
					return out.Bytes()
				}
				if bytes.Equal(render(false), render(true)) {
					t.Fatalf("%s: a %s row passes check but the render is byte-identical without it", test.name, row)
				}
			})
		}
	}
}
