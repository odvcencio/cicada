package project

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
)

// The whole-project validator reports a failure without a span. FromScore must
// give each such diagnostic the position of the declaration or setting the
// message names, not line 1, column 1.

func firstProjectError(t *testing.T, source string) notation.Diagnostic {
	t.Helper()
	score, diagnostics := notation.Parse([]byte(source))
	if len(diagnostics) != 0 {
		t.Fatalf("parse: %+v", diagnostics)
	}
	p, diagnostics := FromScore(score)
	if p != nil {
		t.Fatalf("score was accepted:\n%s", source)
	}
	for _, d := range diagnostics {
		if d.Severity == "error" {
			return d
		}
	}
	t.Fatalf("no error in %+v", diagnostics)
	return notation.Diagnostic{}
}

func lineOf(source, text string) int {
	for i, line := range strings.Split(source, "\n") {
		if strings.Contains(line, text) {
			return i + 1
		}
	}
	return 0
}

func TestProjectValidationErrorsPointAtTheDeclarationTheyName(t *testing.T) {
	const tail = "track bass acid {}\npattern line { 1 . 3 . }\nscene main { bass = line }\nsong { main }\n"
	for _, test := range []struct {
		name, source, at string
		message          string
	}{
		{"compressor declared and never inserted", "cicada 2\ntempo 120\nfx hall reverb { decay = 2s }\nfx glue comp { ratio = 2 }\n" + tail, "fx glue", "compressor glue must be inserted"},
		{"width declared and never inserted", "cicada 2\ntempo 120\nfx wide width { amount = 1.2 }\n" + tail, "fx wide", "effect wide must be inserted"},
		{"compressor shared by music and master", "cicada 2\ntempo 120\nfx c comp { ratio = 2 }\nbus music { insert = c }\nmaster { insert = c }\n" + tail, "fx c comp", "compressor c cannot be shared"},
		{"performed notes on a modeled voice", "cicada 2\ntempo 100\ntrack bars model_marimba { octave = 4 }\npattern free performance length = 3840ticks {\n  note 62 at = 0ticks length = 860ticks velocity = 96 {\n    gesture at = 0ticks bend = -50ct pressure = 0 timbre = 0.5;\n  }\n}\nscene m { bars = free }\nsong { m }\n", "track bars", "performed notes need a pitched instrument on track bars"},
		{"performed expression on a keyboard", "cicada 2\ntempo 60\ntrack keys tine_ep { octave = 3 }\npattern rubato performance length = 3840ticks {\n  note 62 at = 0ticks length = 1500ticks velocity = 70 {\n    gesture at = 0ticks bend = -50ct pressure = 0 timbre = 0.5;\n  }\n}\nscene m { keys = rubato }\nsong { m }\n", "track keys", "performed expression needs an acid or authored synth voice on track keys"},
		{"export that asks for two things", "cicada 2\ntempo 120\nexport x { loudness = -14LUFS normalize = on }\n" + tail, "normalize = on", "cannot combine loudness targeting and normalize"},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := firstProjectError(t, test.source)
			if !strings.Contains(d.Message, test.message) {
				t.Fatalf("message %q lacks %q", d.Message, test.message)
			}
			want := lineOf(test.source, test.at)
			if want == 0 || d.Position.Line != want {
				t.Fatalf("diagnostic at %d:%d, want line %d (%q)\n%s", d.Position.Line, d.Position.Column, want, test.at, d.Message)
			}
		})
	}
}

// TestLocateErrorNarrowsToTheSetting reads the message the way FromScore does:
// the first "noun id" the score declares wins, and a setting of that entity
// named by its value or its name narrows the position to the setting.
func TestLocateErrorNarrowsToTheSetting(t *testing.T) {
	score, diagnostics := notation.Parse([]byte("cicada 2\ntempo 120\nfx glue comp { ratio = 2 }\ntrack bass acid {\n  level = -3dB\n  insert = glue\n}\npattern line { 1 . 3 . }\nscene main { bass = line }\nsong { main }\n"))
	if len(diagnostics) != 0 {
		t.Fatalf("parse: %+v", diagnostics)
	}
	for _, test := range []struct {
		message string
		line    int
	}{
		{"track bass effect glue: ratio out of range", 6}, // the insert's value names glue
		{"track bass level is out of range", 5},           // the setting named level
		{"track bass has an invalid thing", 4},            // no setting named: the declaration
		{"effect glue must be inserted", 3},
		{"compressor glue cannot be shared", 3},
	} {
		position, ok := LocateError(score, test.message)
		if !ok || position.Line != test.line {
			t.Errorf("LocateError(%q) = %+v, %v; want line %d", test.message, position, ok, test.line)
		}
	}
	for _, message := range []string{"project arrays must be explicit", "track nosuch has an invalid send", "effect nosuch must be inserted"} {
		if position, ok := LocateError(score, message); ok {
			t.Errorf("LocateError(%q) = %+v; a message that names nothing declared must stay unlocated", message, position)
		}
	}
	if _, ok := LocateError(nil, "track bass"); ok {
		t.Error("a nil score located a position")
	}
}
