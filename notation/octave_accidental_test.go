package notation

import (
	"strings"
	"testing"
)

func octaveAccidentalScore(body string) string {
	return "cicada 2\nkey c major\ntrack keys poly_keys {}\n" + body + "scene main { keys = p }\nsong { main }\n"
}

func octaveAccidentalDiagnostics(t *testing.T, body string) []Diagnostic {
	t.Helper()
	_, parsed := Parse([]byte(octaveAccidentalScore(body)))
	var found []Diagnostic
	for _, d := range parsed {
		if d.Severity == "error" {
			found = append(found, d)
		}
	}
	return found
}

// TestAccidentalAfterOctaveMarkIsRefused: 3'b used to parse as the step 3'
// and the step b, so it flattened nothing and added a note.
func TestAccidentalAfterOctaveMarkIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name, steps, want string
		line, column      int
	}{
		{"degree up", "1 3'b 5", `3'b: write the accidental before the octave mark: 3b'`, 5, 5},
		{"degree down", "1 3,b 5", `3,b: write the accidental before the octave mark: 3b,`, 5, 5},
		{"two marks", "1 3''b 5", `3''b: write the accidental before the octave mark: 3b''`, 5, 5},
		{"modifier after", "1 3'b^ 5", `3'b^: write the accidental before the octave mark: 3b'^`, 5, 5},
		{"letter", "c4 e'b g4", `e'b: write the accidental before the octave mark: eb'`, 5, 6},
		{"letter with octave", "c4 e4'b g4", `e4'b: write the accidental before the octave mark: eb4'`, 5, 6},
		{"b up", "c4 b'b g4", `b'b: write the accidental before the octave mark: bb'`, 5, 6},
		{"chord", "[1 3'b 5] - - -", `3'b: write the accidental before the octave mark: 3b'`, 5, 6},
		{"chord second pitch", "[1 3 5'b] - - -", `5'b: write the accidental before the octave mark: 5b'`, 5, 8},
		{"already flat", "1 3b'b 5", `3b'b: write the accidental before the octave mark`, 5, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			found := octaveAccidentalDiagnostics(t, "pattern p notes {\n  "+tc.steps+"\n}\n")
			if len(found) != 1 {
				t.Fatalf("got %d errors, want 1: %+v", len(found), found)
			}
			d := found[0]
			if d.Code != "CICADA-SYNTAX" || !strings.Contains(d.Message, tc.want) {
				t.Fatalf("got %s %q, want CICADA-SYNTAX containing %q", d.Code, d.Message, tc.want)
			}
			if d.Position.Line != 5 || d.Position.Column != tc.column {
				t.Fatalf("position %d:%d, want %d:%d", d.Position.Line, d.Position.Column, tc.line, tc.column)
			}
		})
	}
}

// TestAccidentalAfterOctaveMarkOtherFormsStay: the right order, a space, and
// real adjacent pitches keep their meaning.
func TestAccidentalAfterOctaveMarkOtherFormsStay(t *testing.T) {
	for _, steps := range []string{
		"1 3b' 5",         // the right order
		"1 3b'' 5",        // two marks
		"1 3' b 5",        // two steps, written apart
		"1 3'bb 5",        // 3' then Bb
		"1 c'b3 5",        // c' then B3
		"1 3'^b 5",        // a modifier between: 3'^ then b
		"1 3'| b 5",       // a bar line between
		"[1 3b' 5] - - -", // a chord in the right order
		"[1 3' b 5] - - -",
		"1 e' 5 -",
		"1 eb' 5 -",
	} {
		if found := octaveAccidentalDiagnostics(t, "pattern p notes {\n  "+steps+"\n}\n"); len(found) != 0 {
			t.Errorf("%q: unexpected errors %+v", steps, found)
		}
	}
}

// TestAccidentalAfterOctaveMarkInPhrase: a phrase is checked once, however
// often a pattern uses it, and so is a pattern that does not use it.
func TestAccidentalAfterOctaveMarkInPhrase(t *testing.T) {
	found := octaveAccidentalDiagnostics(t, "phrase hook {\n  1 3'b 5\n}\npattern p notes {\n  use hook\n  use hook +12\n}\n")
	if len(found) != 1 || found[0].Code != "CICADA-SYNTAX" || found[0].Position.Line != 5 {
		t.Fatalf("want one CICADA-SYNTAX on line 5, got %+v", found)
	}
}

// TestAccidentalAfterOctaveMarkSharpStaysASyntaxError: # has no step of its own, so
// 3'# was never read; it stays refused by the grammar.
func TestAccidentalAfterOctaveMarkSharpStaysASyntaxError(t *testing.T) {
	found := octaveAccidentalDiagnostics(t, "pattern p notes {\n  1 3'# 5\n}\n")
	if len(found) == 0 || found[0].Code != "CICADA-SYNTAX" {
		t.Fatalf("want CICADA-SYNTAX, got %+v", found)
	}
}
