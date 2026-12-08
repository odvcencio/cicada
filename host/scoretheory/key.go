package scoretheory

import (
	"fmt"
	"strings"

	"m31labs.dev/cicada/internal/musicmath"
)

// KeySpec is a key as a root pitch class (0 to 11, C = 0) and a scale name.
type KeySpec struct {
	Root  int
	Scale string
}

// parentMajorOffset is how many semitones above a scale's tonic the root of
// its parent major scale lies. This is the table of
// host/scoreaudition/keyreading.go, copied here because the reading may not
// import audition. majpent shares the notes of its parent major.
var parentMajorOffset = map[string]int{
	"major": 0, "majpent": 0,
	"minor": 3, "harmonic": 3, "melodic": 3, "pent": 3, "blues": 3,
	"dorian": 10, "phrygian": 8, "lydian": 7, "mixo": 5, "locrian": 1,
}

// scaleExtras lists, for a scale, the semitones above its tonic that the
// scale uses beyond the notes of its parent major scale: the raised degrees
// of harmonic and melodic minor. Every other scale adds nothing (the tables
// of pent and blues hold no note outside the parent).
var scaleExtras = map[string][]int{
	"harmonic": {11},
	"melodic":  {9, 11},
}

// Scales lists the scale names a key may use, in the order of the language's
// scale table.
var Scales = []string{"major", "minor", "dorian", "phrygian", "harmonic", "mixo", "pent", "blues", "lydian", "locrian", "melodic", "majpent"}

var rootNames = [12]string{"c", "c#", "d", "d#", "e", "f", "f#", "g", "g#", "a", "a#", "b"}

// RootName is the name of a pitch class with sharps, in lower case.
func RootName(pc int) string { return rootNames[((pc%12)+12)%12] }

// NoteName is the name of a MIDI pitch: 60 is c4, 75 is d#5.
func NoteName(midi int) string {
	return fmt.Sprintf("%s%d", RootName(midi), midi/12-1)
}

// ParseRoot reads a key root such as "a", "c#" or "bb" into a pitch class.
func ParseRoot(text string) (int, bool) {
	text = strings.ToLower(text)
	if text == "" || len(text) > 2 {
		return 0, false
	}
	base, ok := map[byte]int{'c': 0, 'd': 2, 'e': 4, 'f': 5, 'g': 7, 'a': 9, 'b': 11}[text[0]]
	if !ok {
		return 0, false
	}
	if len(text) == 2 {
		switch text[1] {
		case '#':
			base++
		case 'b':
			base--
		default:
			return 0, false
		}
	}
	return ((base % 12) + 12) % 12, true
}

// ParseKeySpec reads "<root>-<scale>", such as "c-major" or "f#-dorian".
func ParseKeySpec(text string) (KeySpec, bool) {
	root, scale, ok := strings.Cut(text, "-")
	if !ok {
		return KeySpec{}, false
	}
	pc, ok := ParseRoot(root)
	if !ok {
		return KeySpec{}, false
	}
	scale = strings.ToLower(scale)
	if _, known := parentMajorOffset[scale]; !known {
		return KeySpec{}, false
	}
	return KeySpec{Root: pc, Scale: scale}, true
}

// String is the "<root>-<scale>" form, such as "a-major".
func (k KeySpec) String() string { return RootName(k.Root) + "-" + k.Scale }

// PCs is the key's note set: the seven notes of its parent major scale plus
// the scale's own extra notes. ok is false for a scale name it does not know.
func (k KeySpec) PCs() (set musicmath.PCSet, ok bool) {
	offset, ok := parentMajorOffset[k.Scale]
	if !ok {
		return 0, false
	}
	parent := k.Root + offset
	for _, step := range []int{0, 2, 4, 5, 7, 9, 11} {
		set |= musicmath.PCSetOf(parent + step)
	}
	for _, step := range scaleExtras[k.Scale] {
		set |= musicmath.PCSetOf(k.Root + step)
	}
	return set, true
}
