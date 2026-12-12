package edit_test

import (
	"encoding/json"
	"strings"
	"testing"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/project"
)

// TestCompKeySettingsTableMatchesTheCompiler checks the key filter rows of
// addeffect and setparam (edit/comp_key.go) against project.CompKeyFromValues.
func TestCompKeySettingsTableMatchesTheCompiler(t *testing.T) {
	for _, name := range []string{"key_highpass", "key_lowpass"} {
		d, ok := edits.CompKeyDescriptor(name)
		if !ok || !d.Off || d.Unit != "Hz" {
			t.Fatalf("%s descriptor %+v", name, d)
		}
		value := func(n float64) map[string]project.Value {
			return map[string]project.Value{name: {Unit: "hz", Number: &n}}
		}
		for _, n := range []float64{d.Min, d.Max} {
			if _, err := project.CompKeyFromValues(value(n)); err != nil {
				t.Errorf("%s = %g is in the table but the compiler refuses it: %v", name, n, err)
			}
		}
		for _, n := range []float64{d.Min - .01, d.Max + .01} {
			if _, err := project.CompKeyFromValues(value(n)); err == nil {
				t.Errorf("%s = %g is outside the table but the compiler accepts it", name, n)
			}
		}
	}
	if _, ok := edits.CompKeyDescriptor("key_bandpass"); ok {
		t.Error("an unknown key setting has a descriptor")
	}
}

const compEditScore = `cicada 2
tempo 120
key c major
fx duck comp { sidechain = kick threshold = -24dB }
track kick drums {}
track bass acid { insert = duck }
pattern beat drums { bd: x... }
pattern line { c3 . e3 . }
scene main { kick = beat bass = line }
song { main }
`

// setparam takes the native range of a written compressor setting, and the key
// filter, and refuses the values outside them.
func TestSetParamOnACompressorTakesTheNativeRange(t *testing.T) {
	for _, tc := range []struct{ entity, value, want string }{
		{"param:duck.threshold", `"-45dB"`, "threshold = -45dB"},
		{"param:duck.ratio", `100`, "ratio = 100"},
		{"param:duck.attack", `"0.01ms"`, "attack = 0.01ms"},
		{"param:duck.key_highpass", `"200Hz"`, "key_highpass = 200Hz"},
		{"param:duck.key_lowpass", `"9kHz"`, "key_lowpass = 9000Hz"},
	} {
		res, err := applyProjectIntents(t, compEditScore, &edits.SetParam{Entity: edits.EntityID(tc.entity), Value: json.RawMessage(tc.value)})
		if err != nil || !strings.Contains(string(res.Source), tc.want) {
			t.Errorf("%s = %s: %v", tc.entity, tc.value, err)
		}
	}
	for _, tc := range []struct{ entity, value string }{
		{"param:duck.threshold", `"-61dB"`},
		{"param:duck.ratio", `101`},
		{"param:duck.attack", `"0.005ms"`},
		{"param:duck.key_highpass", `"10Hz"`},
	} {
		if res, err := applyProjectIntents(t, compEditScore, &edits.SetParam{Entity: edits.EntityID(tc.entity), Value: json.RawMessage(tc.value)}); err == nil {
			t.Errorf("%s = %s was accepted:\n%s", tc.entity, tc.value, res.Source)
		}
	}
}

// A key filter on a compressor with no sidechain is refused after the edit, by
// the project check, and the score is not written.
func TestSetParamKeyFilterNeedsASidechain(t *testing.T) {
	src := strings.Replace(compEditScore, "sidechain = kick ", "", 1)
	if res, err := applyProjectIntents(t, src, &edits.SetParam{Entity: "param:duck.key_highpass", Value: json.RawMessage(`"200Hz"`)}); err == nil {
		t.Errorf("a key filter without a sidechain was accepted:\n%s", res.Source)
	}
}
