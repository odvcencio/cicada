package scoreaudition

import (
	"math"
	"strings"
)

// KeyReading compares the written key to the key heard in the pitched stems.
// Relation is "same" (one tonic and one set of notes), "relative" (the same
// seven notes, another tonic) or "different". Agrees is true unless the
// relation is "different".
type KeyReading struct {
	Written  string `json:"written"`
	Heard    string `json:"heard"`
	Relation string `json:"relation"`
	Agrees   bool   `json:"agrees"`
	// InScaleShare is the share (0 to 1) of the pitched stems' chroma energy
	// that falls on the pitch classes of the written key.
	InScaleShare float64 `json:"in_scale_share"`
}

// minInScaleShare is the in_scale_share at or above which the audio agrees
// with the written key even when its top heard key is unrelated. A Cicada
// convention, chosen from measurements (docs/manual/audition-measures.md).
const minInScaleShare = 0.61

// warnInScaleShare is the in_scale_share under which key_different is a
// warning. From it up to minInScaleShare the advice is info: transition and
// percussion sounds can put that much energy outside a key that is right.
// A Cicada convention.
const warnInScaleShare = 0.50

// parentMajorOffset is how many semitones above a scale's tonic the root of
// its parent major scale lies. majpent shares the notes of its parent major.
var parentMajorOffset = map[string]int{
	"major": 0, "majpent": 0,
	"minor": 3, "harmonic": 3, "melodic": 3, "pent": 3, "blues": 3,
	"dorian": 10, "phrygian": 8, "lydian": 7, "mixo": 5, "locrian": 1,
}

// scaleExtraSemitones lists, for a scale, the semitones above its tonic that
// the scale uses beyond the notes of its parent major scale: the raised
// degrees of harmonic and melodic minor. Every other scale, pent and blues
// included (their tables hold no note outside the parent), adds nothing.
var scaleExtraSemitones = map[string][]int{
	"harmonic": {11},
	"melodic":  {9, 11},
}

// scalePitchClasses is the set of pitch classes (0 to 11) of a key: the seven
// notes of its parent major scale plus the scale's own extra notes.
func scalePitchClasses(tonic int, scale string) (set [12]bool, ok bool) {
	offset, ok := parentMajorOffset[scale]
	if !ok {
		return set, false
	}
	parent := (tonic + offset) % 12
	for _, step := range []int{0, 2, 4, 5, 7, 9, 11} {
		set[(parent+step)%12] = true
	}
	for _, step := range scaleExtraSemitones[scale] {
		set[(tonic+step)%12] = true
	}
	return set, true
}

var pitchClassOf = map[string]int{
	"c": 0, "c#": 1, "db": 1, "d": 2, "d#": 3, "eb": 3, "e": 4, "f": 5, "f#": 6, "gb": 6,
	"g": 7, "g#": 8, "ab": 8, "a": 9, "a#": 10, "bb": 10, "b": 11,
}

// parseKey reads "a minor" or "A minor" into its tonic and the root of its
// parent major scale.
func parseKey(text string) (tonic, parent int, ok bool) {
	fields := strings.Fields(strings.ToLower(text))
	if len(fields) != 2 {
		return 0, 0, false
	}
	tonic, ok = pitchClassOf[fields[0]]
	if !ok {
		return 0, 0, false
	}
	offset, ok := parentMajorOffset[fields[1]]
	if !ok {
		return 0, 0, false
	}
	return tonic, (tonic + offset) % 12, true
}

// relateKeys names how the written and the heard key relate; ok is false when
// either key does not parse.
func relateKeys(written, heard string) (relation string, ok bool) {
	wt, wp, ok1 := parseKey(written)
	ht, hp, ok2 := parseKey(heard)
	if !ok1 || !ok2 {
		return "", false
	}
	switch {
	case wp == hp && wt == ht:
		return "same", true
	case wp == hp:
		return "relative", true
	}
	return "different", true
}

// inScaleShare is the share of chroma energy on the pitch classes of the
// written key; ok is false when the key does not parse or the chroma is empty.
func inScaleShare(written string, chroma [12]float64) (share float64, ok bool) {
	fields := strings.Fields(strings.ToLower(written))
	if len(fields) != 2 {
		return 0, false
	}
	tonic, ok := pitchClassOf[fields[0]]
	if !ok {
		return 0, false
	}
	set, ok := scalePitchClasses(tonic, fields[1])
	if !ok {
		return 0, false
	}
	var in, total float64
	for pc, e := range chroma {
		if e < 0 || math.IsNaN(e) || math.IsInf(e, 0) {
			return 0, false
		}
		total += e
		if set[pc] {
			in += e
		}
	}
	if !(total > 0) {
		return 0, false
	}
	return math.Round(in/total*1000) / 1000, true
}

// readKey builds the key reading from the report's written key, its best
// heard key and the summed chroma of the pitched stems. It returns nil when
// the audio gave no key (no pitched sound, so every key scores 0) or a key
// does not parse. The audio agrees with the written key when the heard key
// is not unrelated to it, or when enough of its energy lies in the written
// key's notes.
func readKey(written string, heard []keyGuess, chroma [12]float64) *KeyReading {
	if len(heard) == 0 || !(heard[0].Score > 0) {
		return nil
	}
	relation, ok := relateKeys(written, heard[0].Key)
	if !ok {
		return nil
	}
	share, ok := inScaleShare(written, chroma)
	if !ok {
		return nil
	}
	return &KeyReading{Written: written, Heard: heard[0].Key, Relation: relation,
		Agrees: relation != "different" || share >= minInScaleShare, InScaleShare: share}
}
