package edit

import (
	"testing"

	"m31labs.dev/cicada/notation"
)

const (
	starterArpeggio = "1 . 3 . 5 . 7 . 1' . 7 . 5 . 3 . 1 . 3 . 5 . 7 . 1' . 7 . 5 . 3 ."
	starterChords   = "[1 3 5] - - - - - - - [3 5 7] - - - - - - - [1 3 5] - - - - - - - [3 5 7] - - - - - - -"
)

func TestPatternStarterTextPerScale(t *testing.T) {
	for _, scale := range notation.ScaleNames() {
		arp, err := patternStarter("arpeggio", "notes", scale, nil, 32)
		if err != nil {
			t.Fatal(err)
		}
		chords, err := patternStarter("chords", "notes", scale, nil, 32)
		if err != nil {
			t.Fatal(err)
		}
		wantArp, wantChords := starterArpeggio, starterChords
		if scale == "majpent" {
			wantArp = "1 . 3 . 5 . 6 . 1' . 6 . 5 . 3 . 1 . 3 . 5 . 6 . 1' . 6 . 5 . 3 ."
			wantChords = "[1 3 5] - - - - - - - [3 5 6] - - - - - - - [1 3 5] - - - - - - - [3 5 6] - - - - - - -"
		}
		if arp[""] != wantArp || chords[""] != wantChords {
			t.Fatalf("%s: arpeggio %q chords %q", scale, arp[""], chords[""])
		}
	}
}
