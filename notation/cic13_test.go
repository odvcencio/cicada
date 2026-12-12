package notation

import (
	"bytes"
	"strings"
	"testing"
)

// CIC-13: unit canonicalization must apply only to grammar-valid decimal
// literals. Identifiers such as infdb, nanhz and infinitykhz are legal names,
// not numbers with a unit, so formatting must preserve them while still
// canonicalizing real units beside them.
func TestFormatPreservesIdentifiersThatLookLikeUnits(t *testing.T) {
	source := []byte("track infdb acid { cutoff = 2khz level = -6db }\ntrack nanhz acid {}\ntrack infinitykhz acid {}\npattern infdb { 1 . }\npattern nanhz { 1 . }\npattern infinitykhz { 1 . }\nscene main { infdb=infdb nanhz=nanhz infinitykhz=infinitykhz }\nsong { main }\n")
	doc, err := ParseDocument(source)
	if err != nil {
		t.Fatal(err)
	}
	formatted, err := Format(doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"track infdb ", "track nanhz ", "track infinitykhz ", "pattern infdb ", "pattern nanhz ", "pattern infinitykhz ", "infdb = infdb", "nanhz = nanhz", "infinitykhz = infinitykhz", "2kHz", "-6dB"} {
		if !strings.Contains(string(formatted), want) {
			t.Fatalf("formatted score lost %q:\n%s", want, formatted)
		}
	}
	for _, unwanted := range []string{"infdB", "nanHz", "infinitykHz"} {
		if strings.Contains(string(formatted), unwanted) {
			t.Fatalf("formatter changed identifier into %q:\n%s", unwanted, formatted)
		}
	}
	score, ds := Parse(formatted)
	if score == nil {
		t.Fatalf("formatted score did not parse: %+v\n%s", ds, formatted)
	}
	for _, diagnostic := range ds {
		if diagnostic.Severity == "error" {
			t.Fatalf("formatted score is invalid: %+v\n%s", ds, formatted)
		}
	}
	againDoc, err := ParseDocument(formatted)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Format(againDoc)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(formatted, again) {
		t.Fatalf("formatter is not idempotent:\n%s\n---\n%s", formatted, again)
	}
}

func TestCanonicalNumericUnitOnlyGrammarDecimals(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"infdb", "infdb"},
		{"nanhz", "nanhz"},
		{"infinitykhz", "infinitykhz"},
		{"inf", "inf"},
		{"nan", "nan"},
		{"1e3db", "1e3db"},
		{"0x10hz", "0x10hz"},
		{"2khz", "2kHz"},
		{"2kHz", "2kHz"},
		{"-6db", "-6dB"},
		{"2.5hz", "2.5Hz"},
		{"10dB", "10dB"},
		{"440hz", "440Hz"},
	} {
		if got := canonicalNumericUnit(tc.in); got != tc.want {
			t.Fatalf("canonicalNumericUnit(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
