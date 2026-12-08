package edit_test

import (
	"encoding/json"
	"strings"
	"testing"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/project"
)

// TestBitcrushSettingsTableMatchesTheCompiler checks the setting table of
// addeffect and setparam (edit/bitcrush.go) against
// project.BitcrushParamsFromValues: each bound is taken by both, and a value
// just past it is refused by both.
func TestBitcrushSettingsTableMatchesTheCompiler(t *testing.T) {
	units := map[string]string{"Hz": "hz", "": "unit"}
	for _, name := range edits.BitcrushSettingNames() {
		d, ok := edits.BitcrushSettingDescriptor(name)
		if !ok {
			t.Fatalf("%s has no descriptor", name)
		}
		unit := units[d.Unit]
		value := func(n float64) map[string]project.Value {
			return map[string]project.Value{name: {Unit: unit, Number: &n}}
		}
		for _, n := range []float64{d.Min, d.Max} {
			if _, err := project.BitcrushParamsFromValues(value(n)); err != nil {
				t.Errorf("%s = %g is in the table but the compiler refuses it: %v", name, n, err)
			}
		}
		for _, n := range []float64{d.Min - 1, d.Max + 1} {
			if name == "mix" {
				n = map[bool]float64{true: -.01, false: 1.01}[n < d.Min]
			}
			if _, err := project.BitcrushParamsFromValues(value(n)); err == nil {
				t.Errorf("%s = %g is outside the table but the compiler accepts it", name, n)
			}
		}
	}
}

const bitcrushScore = `cicada 2
tempo 120
key c major
fx crush bitcrush { bits = 12 }
track drums drums { insert = crush }
pattern beat drums { bd: x... }
scene main { drums = beat }
song { main }
`

// A fractional bits value is refused by both intents with the sentence check
// prints, and nothing is written.
func TestBitcrushRefusesFractionalBits(t *testing.T) {
	const want = "bitcrush bits must be a whole number from 4 to 16"
	set := &edits.SetParam{Entity: "param:crush.bits", Value: json.RawMessage(`12.5`)}
	add := &edits.AddEffect{Name: "grit", EffectKind: "bitcrush", InsertOn: "drums", Settings: map[string]json.RawMessage{"bits": json.RawMessage(`12.5`)}}
	for name, intent := range map[string]edits.Intent{"setparam": set, "addeffect": add} {
		res, err := applyProjectIntents(t, bitcrushScore, intent)
		if err == nil || !strings.Contains(err.Error(), want) || res != nil && len(res.Source) != 0 && string(res.Source) != bitcrushScore {
			t.Errorf("%s: err = %v, want %q and no change", name, err, want)
		}
	}
	res, err := applyProjectIntents(t, bitcrushScore, &edits.SetParam{Entity: "param:crush.bits", Value: json.RawMessage(`10`)})
	if err != nil || !strings.Contains(string(res.Source), "bits = 10") {
		t.Fatalf("whole bits refused: %v", err)
	}
}
