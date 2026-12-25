package scoreaudition

import "strings"

// This file lists the voices that cicada prove does not measure for pitch
// because they are percussion or effects, not notes.
//
// How to decide for a voice: play one note of it. If a listener hears a
// pitch that the written note names, the voice is pitched. If the sound is a
// hit, a noise or a sweep that has no pitch of its own to name (a shaker, a
// block, a riser, an impact), it is unpitched. A tuned drum such as the conga
// counts as unpitched: its pitch is not the written note. A voice goes into
// exactly one list, and TestEveryVoiceIsPitchedOrUnpitched fails when a
// built-in voice or a voice of std/transitions is in neither.

// pitchedBuiltinVoices are the built-in voices whose notes are measured. The
// keyboards (tine_ep, bell_keys, string_machine and the rest of keyboard.Names)
// and the model_ voices that play a bar or a plate are included by
// pitchedByName.
var pitchedBuiltinVoices = map[string]bool{
	"piano": true, "bowed": true, "brass": true, "bass": true, "pluck": true, "choir": true, "wind": true, "orch": true, "analog": true, "solo": true, "acid": true, "guitar": true, "wavetable": true, "granular": true,
	"model_steelpan": true, "model_marimba": true, "model_vibraphone": true,
}

// unpitchedBuiltinVoices are the built-in voices that model a drum, a shaker
// or an impact material (see docs/manual/modeled-percussion.md).
var unpitchedBuiltinVoices = map[string]bool{
	"model_conga": true, "model_shaker": true, "model_wood": true, "model_zinc": true,
	"model_felt": true, "model_marble": true,
}

// unmeasuredByKind are the built-in voices that pitchedKind already leaves out:
// the drum machine and an audio clip.
var unmeasuredByKind = map[string]bool{"drums": true, "handperc": true, "audio": true}

// unpitchedTransitionVoices are the voices of std/transitions: risers, falls,
// impacts and drops. pitchedTransitionVoices holds those that are notes.
var unpitchedTransitionVoices = map[string]bool{
	"riser": true, "downlifter": true, "impact": true, "sub-drop": true,
}

// swell is a note: it sounds its written pitch.
var pitchedTransitionVoices = map[string]bool{"swell": true}

// A track that uses a voice of std/transitions names it as the project model
// holds it: "std.transitions.riser" (the score writes transitions.riser).
const transitionsPrefix = "std.transitions."

// UnpitchedVoiceName reports whether a track's voice, as the project model names
// it (project.Track.Kind), is one the binary lists as percussion or as an effect.
func UnpitchedVoiceName(voice string) bool {
	if unpitchedBuiltinVoices[voice] {
		return true
	}
	if name, ok := strings.CutPrefix(voice, transitionsPrefix); ok {
		return unpitchedTransitionVoices[name]
	}
	return false
}
