package format

import (
	"strconv"

	"m31labs.dev/cicada/kernel/fx/vocoder"
)

var VocoderChords = []string{"Single", "Octave", "Fifth", "Minor", "Major", "Minor 7", "Major 7"}
var VocoderWaves = []string{"Saw", "Pulse", "Ensemble", "Noise"}

// VocoderRoots lists note names from MIDI 24 (C1) to MIDI 84 (C6).
func VocoderRoots() []string {
	names := [...]string{"C", "C♯", "D", "D♯", "E", "F", "F♯", "G", "G♯", "A", "A♯", "B"}
	notes := make([]string, 84-24+1)
	for i := range notes {
		n := i + 24
		notes[i] = names[n%12] + strconv.Itoa(n/12-1) + " · " + strconv.Itoa(n)
	}
	return notes
}

// VocoderPresets are starting points. Store the actual settings on a cue so
// later preset changes cannot alter an existing performance.
var VocoderPresets = []struct {
	Name     string
	Settings vocoder.Settings
}{
	{"Midnight choir", vocoder.Default()},
	{"Robot", vocoder.Settings{Root: 45, Chord: 0, Wave: 1, Mix: 100, Attack: 2, Release: 40, Brightness: 65, Clarity: 52}},
	{"Glass fifths", vocoder.Settings{Root: 52, Chord: 2, Wave: 0, Mix: 92, Attack: 4, Release: 86, Brightness: 72, Clarity: 57}},
	{"Neon seventh", vocoder.Settings{Root: 50, Chord: 6, Wave: 2, Mix: 88, Attack: 12, Release: 160, Brightness: 48, Clarity: 38}},
	{"Whisper", vocoder.Settings{Root: 48, Wave: 3, Mix: 85, Attack: 3, Release: 55, Brightness: 45, Clarity: 65}},
}
