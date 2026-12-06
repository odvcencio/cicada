package edit_test

import (
	"testing"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/project"
)

// TestGateSettingsTableMatchesTheCompiler checks the setting table of
// addeffect and setparam (edit/gate.go) against project.GateParamsFromValues:
// each bound is taken by both, and a value just past it is refused by both.
func TestGateSettingsTableMatchesTheCompiler(t *testing.T) {
	units := map[string]string{"dB": "db", "ms": "ms", "Hz": "hz", "": "unit"}
	for _, name := range edits.GateSettingNames() {
		d, ok := edits.GateSettingDescriptor(name)
		if !ok {
			t.Fatalf("%s has no descriptor", name)
		}
		if name == "sidechain" {
			continue
		}
		unit := units[d.Unit]
		value := func(n float64) map[string]project.Value {
			return map[string]project.Value{name: {Unit: unit, Number: &n}}
		}
		for _, n := range []float64{d.Min, d.Max} {
			if _, _, err := project.GateParamsFromValues(value(n)); err != nil {
				t.Errorf("%s = %g is in the table but the compiler refuses it: %v", name, n, err)
			}
		}
		for _, n := range []float64{d.Min - 0.01*(d.Max-d.Min)/100 - 1e-6, d.Max + 0.01*(d.Max-d.Min)/100 + 1e-6} {
			if d.Off && n < d.Min {
				continue // key filters take off, which is not a number below the range
			}
			if _, _, err := project.GateParamsFromValues(value(n)); err == nil {
				t.Errorf("%s = %g is outside the table but the compiler accepts it", name, n)
			}
		}
	}
}
