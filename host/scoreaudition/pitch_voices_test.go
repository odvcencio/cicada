package scoreaudition

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel/voice/keyboard"
	"m31labs.dev/cicada/kernel/voice/modal"
	"m31labs.dev/cicada/notation"
)

// listed counts the lists a built-in voice is in.
func listed(name string) int {
	n := 0
	for _, list := range []map[string]bool{pitchedBuiltinVoices, unpitchedBuiltinVoices, unmeasuredByKind} {
		if list[name] {
			n++
		}
	}
	return n
}

// Every built-in voice is in exactly one list: a new voice forces a decision
// about whether cicada prove measures its pitch.
func TestEveryVoiceIsPitchedOrUnpitched(t *testing.T) {
	// The catalog: every name the language accepts as a built-in voice among the
	// families of the parameter registry, the keyboards and the modal models.
	// No voice is named here: a new voice appears in the registry or in those
	// lists, and then must be placed in one of ours.
	candidates := map[string]bool{}
	for _, d := range paramdefs.Registry {
		if i := strings.Index(d.ID, "."); i > 0 {
			candidates[d.ID[:i]] = true
			candidates[d.ID[:i]+"s"] = true
		}
	}
	for _, name := range keyboard.Names {
		candidates[name] = true
	}
	for _, name := range modal.Names {
		candidates["model_"+name] = true
	}
	var builtins []string
	for name := range candidates {
		if notation.BuiltinVoice(2, name) {
			builtins = append(builtins, name)
		}
	}
	sort.Strings(builtins)
	if len(builtins) < 20 {
		t.Fatalf("the catalog holds %d built-in voices, want the keyboards, the models and the synths: %v", len(builtins), builtins)
	}
	// The other way: every listed name is a built-in voice.
	for _, list := range []map[string]bool{pitchedBuiltinVoices, unpitchedBuiltinVoices, unmeasuredByKind} {
		for name := range list {
			if !notation.BuiltinVoice(2, name) {
				t.Errorf("%s is listed but is not a built-in voice", name)
			}
		}
	}
	for _, name := range builtins {
		if keyboard.ID(name) != 0 {
			// The keyboards are measured as a family.
			if pitchedBuiltinVoices[name] || unpitchedBuiltinVoices[name] {
				t.Errorf("%s is a keyboard: it is pitched by family and must not be listed", name)
			}
			continue
		}
		if n := listed(name); n != 1 {
			t.Errorf("built-in voice %s is in %d of the pitched, unpitched and unmeasured lists, want 1", name, n)
		}
	}
	for name := range pitchedBuiltinVoices {
		if UnpitchedVoiceName(name) {
			t.Errorf("%s is listed as pitched and reads as unpitched", name)
		}
	}
	for name := range unpitchedBuiltinVoices {
		if !UnpitchedVoiceName(name) {
			t.Errorf("%s is listed as unpitched and reads as pitched", name)
		}
	}
	if UnpitchedVoiceName("model_vibraphone") || UnpitchedVoiceName("string_machine") || UnpitchedVoiceName("synth.warm-pluck") {
		t.Error("a pitched voice reads as unpitched")
	}
}

// Every voice of std/transitions is in the pitched or the unpitched list.
func TestEveryTransitionsVoiceIsDecided(t *testing.T) {
	data, err := os.ReadFile("../../project/std/transitions/transitions.cicada")
	if err != nil {
		t.Fatal(err)
	}
	names := regexp.MustCompile(`(?m)^instrument ([A-Za-z0-9_-]+)`).FindAllStringSubmatch(string(data), -1)
	if len(names) < 4 {
		t.Fatalf("found %d transitions voices, expected the library's riser, downlifter, impact, sub-drop and swell", len(names))
	}
	for _, m := range names {
		name := m[1]
		if unpitchedTransitionVoices[name] == pitchedTransitionVoices[name] {
			t.Errorf("transitions.%s is in neither the pitched nor the unpitched list, or in both", name)
			continue
		}
		if got := UnpitchedVoiceName("std.transitions." + name); got != unpitchedTransitionVoices[name] {
			t.Errorf("transitions.%s: UnpitchedVoiceName = %v", name, got)
		}
	}
	for name := range unpitchedTransitionVoices {
		found := false
		for _, m := range names {
			found = found || m[1] == name
		}
		if !found {
			t.Errorf("the list names transitions.%s, which the library does not define", name)
		}
	}
}
