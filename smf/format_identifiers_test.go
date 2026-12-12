package smf

import (
	"bytes"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// CIC-13: MIDI track names that look like a number plus a unit (infdb,
// nanhz, infinitykhz) are imported as identifiers and then passed through
// the formatter. The generated source must keep those names, parse, compile
// to a project, and already be formatted.
func TestImportTrackNamesThatLookLikeUnitsStayIdentifiers(t *testing.T) {
	note := Note{Note: 60, Vel: 100, Dur: 480}
	f := File{Format: 1, PPQ: 960, Tracks: []TrackChunk{
		{Name: "Infdb", Notes: []Note{note}},
		{Name: "nanhz", Notes: []Note{note}},
		{Name: "Infinitykhz", Notes: []Note{note}},
	}}
	source, _, err := ImportSource(f, ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	text := string(source)
	for _, want := range []string{"track infdb ", "track nanhz ", "track infinitykhz "} {
		if !strings.Contains(text, want) {
			t.Fatalf("MIDI-generated source lost identifier %q:\n%s", want, text)
		}
	}
	for _, unwanted := range []string{"infdB", "nanHz", "infinitykHz"} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("MIDI-generated source changed identifier into %q:\n%s", unwanted, text)
		}
	}
	score, ds := notation.Parse(source)
	if score == nil || importErrors(ds) {
		t.Fatalf("MIDI-generated source did not parse: %+v\n%s", ds, text)
	}
	if p, more := project.FromScore(score); p == nil || importErrors(more) {
		t.Fatalf("MIDI-generated source did not compile: %+v\n%s", more, text)
	}
	document, err := notation.ParseDocument(source)
	if err != nil {
		t.Fatal(err)
	}
	formatted, err := notation.Format(document)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(source, formatted) {
		t.Fatalf("MIDI-generated source is not already formatted:\n%s\n---\n%s", text, formatted)
	}
}
