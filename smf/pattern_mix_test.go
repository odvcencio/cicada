package smf

import (
	"bytes"
	"slices"
	"testing"

	"m31labs.dev/cicada/project"
)

// A pattern exports as a loop on its own track. Whatever the rest of the mix
// says about the tracks the loop leaves behind must not refuse the export or
// change its notes.
func TestPatternMIDIIgnoresTheMixOfOtherTracks(t *testing.T) {
	const song = `cicada 2
tempo 120
track bass acid {}
track lead fm_bass { LEAD }
track beat drums {}
pattern line { 1 . 5 1' }
pattern tune notes { c4 - e4 . }
pattern pulse drums { bd: x...; }
scene calm { bass = line lead = tune beat = pulse }
song { calm }
`
	source := func(lead, declarations string) []byte {
		return append(bytes.Replace([]byte(song), []byte("LEAD"), []byte(lead), 1), declarations...)
	}
	plain, err := FromPattern(placementMIDIProject(t, string(source("", ""))), "line")
	if err != nil || len(plain.Tracks) != 2 || len(plain.Tracks[1].Notes) == 0 {
		t.Fatalf("plain loop: %+v, %v", plain, err)
	}
	for _, mix := range []struct{ name, lead, declarations string }{
		{"insert on another track", "insert = swirl", "fx swirl phaser { rate = 0.5Hz }\n"},
		{"bus sidechain", "", "fx glue comp { sidechain = beat }\nbus music { insert = glue }\n"},
		{"macro", "", "live {\n  macro drift = 0.5\n  macro drift -> lead.pan -0.4..0.4\n}\n"},
		{"game states", "", "live {\n  state explore = calm\n}\n"},
		{"route", "", "lfo sweep { wave = sine rate = 1bar }\nmod sweep -> lead.pan depth = 0.5\n"},
		{"envelope", "", "envelope follow { attack = 5ms release = 120ms source = beat }\nmod follow -> lead.level depth = -4dB\n"},
		{"midi map", "", "midi {\n  port keys\n  keys ch 1 -> lead\n}\n"},
	} {
		t.Run(mix.name, func(t *testing.T) {
			p := placementMIDIProject(t, string(source(mix.lead, mix.declarations)))
			before, err := project.CanonicalJSON(p)
			if err != nil {
				t.Fatal(err)
			}
			loop, err := FromPattern(p, "line")
			if err != nil {
				t.Fatal(err)
			}
			if len(loop.Tracks) != 2 || !slices.Equal(loop.Tracks[1].Notes, plain.Tracks[1].Notes) {
				t.Fatalf("the mix changed the loop: %+v, want %+v", loop.Tracks, plain.Tracks)
			}
			after, err := project.CanonicalJSON(p)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("pattern export changed the song: %v", err)
			}
		})
	}
}
