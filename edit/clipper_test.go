package edit_test

import (
	"encoding/json"
	"strings"
	"testing"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/project"
)

// TestClipperSettingsTableMatchesTheCompiler checks the setting table of
// addeffect and setparam (edit/clipper.go) against
// project.ClipperParamsFromValues: each numeric bound is taken by both, a
// value just past it is refused by both, and the two refuse it in one
// sentence.
func TestClipperSettingsTableMatchesTheCompiler(t *testing.T) {
	for _, name := range edits.ClipperSettingNames() {
		d, ok := edits.ClipperSettingDescriptor(name)
		if !ok {
			t.Fatalf("%s has no descriptor", name)
		}
		if d.Curve == "enum" {
			for _, v := range d.Values {
				if _, err := project.ClipperParamsFromValues(map[string]project.Value{name: {Unit: "enum", Text: v}}); err != nil {
					t.Errorf("%s = %s is in the table but the compiler refuses it: %v", name, v, err)
				}
				if _, err := edits.CanonicalMixerLiteral(d, json.RawMessage(`"`+v+`"`)); err != nil {
					t.Errorf("%s = %s is in the table but the edit refuses it: %v", name, v, err)
				}
			}
			_, compileErr := project.ClipperParamsFromValues(map[string]project.Value{name: {Unit: "enum", Text: "nonsense"}})
			_, editErr := edits.CanonicalMixerLiteral(d, json.RawMessage(`"nonsense"`))
			if compileErr == nil || editErr == nil || !strings.HasSuffix(compileErr.Error(), editErr.Error()) {
				t.Errorf("%s = nonsense: check says %v, apply says %v", name, compileErr, editErr)
			}
			continue
		}
		unit := map[string]string{"dB": "db", "": "unit"}[d.Unit]
		value := func(n float64) map[string]project.Value {
			return map[string]project.Value{name: {Unit: unit, Number: &n}}
		}
		suffix := map[string]string{"dB": "dB", "": ""}[d.Unit]
		for _, n := range []float64{d.Min, d.Max} {
			if _, err := project.ClipperParamsFromValues(value(n)); err != nil {
				t.Errorf("%s = %g is in the table but the compiler refuses it: %v", name, n, err)
			}
			literal, err := json.Marshal(n)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := edits.CanonicalMixerLiteral(d, literal); err != nil {
				t.Errorf("%s = %g is in the table but the edit refuses it: %v", name, n, err)
			}
		}
		for _, n := range []float64{d.Min - .01, d.Max + .01} {
			_, compileErr := project.ClipperParamsFromValues(value(n))
			literal, _ := json.Marshal(n)
			_, editErr := edits.CanonicalMixerLiteral(d, literal)
			if compileErr == nil || editErr == nil {
				t.Errorf("%s = %g%s is outside the table: check says %v, apply says %v", name, n, suffix, compileErr, editErr)
				continue
			}
			if !strings.HasSuffix(compileErr.Error(), editErr.Error()) {
				t.Errorf("%s = %g%s: check says %q, apply says %q", name, n, suffix, compileErr, editErr)
			}
		}
	}
}

const clipperScore = `cicada 2
tempo 120
key c major
fx peaks clipper { ceiling = -4dB }
fx ceiling limiter { ceiling = -1dBTP }
track drums drums { insert = peaks }
pattern beat drums { bd: x... }
scene main { drums = beat }
song { main }
master { insert = ceiling }
`

// apply refuses what check refuses, in the sentence check prints, and writes
// nothing; a wrong unit gets its own sentence.
func TestClipperRefusalsMatchCheck(t *testing.T) {
	for _, c := range []struct{ field, value, want string }{
		{"ceiling", `13`, "clipper ceiling must be -24 to 12 dB"},
		{"ceiling", `"-30dB"`, "clipper ceiling must be -24 to 12 dB"},
		{"ceiling", `"-4Hz"`, "clipper ceiling requires decibels, such as -4dB"},
		{"ceiling", `"-4ms"`, "clipper ceiling requires decibels, such as -4dB"},
		{"ceiling", `"loud"`, "clipper ceiling requires decibels, such as -4dB"},
		{"knee", `13`, "clipper knee must be 0 to 12 dB"},
		{"knee", `"3Hz"`, "clipper knee requires decibels, such as 3dB"},
		{"mix", `1.5`, "clipper mix must be 0 to 1"},
		{"mix", `"50ms"`, "clipper mix requires a plain number from 0 to 1"},
		{"shape", `"fold"`, "clipper shape must be hard or soft"},
		{"oversample", `"2x"`, "clipper oversample must be on or off"},
	} {
		res, err := applyProjectIntents(t, clipperScore, &edits.SetParam{Entity: edits.EntityID("param:peaks." + c.field), Value: json.RawMessage(c.value)})
		if err == nil || !strings.Contains(err.Error(), c.want) || res != nil && len(res.Source) != 0 && string(res.Source) != clipperScore {
			t.Errorf("setparam %s = %s: err = %v, want %q and no change", c.field, c.value, err, c.want)
		}
	}
	for _, c := range []struct{ field, value, want string }{
		{"ceiling", `-6`, "ceiling = -6dB"},
		{"ceiling", `"-2.5dB"`, "ceiling = -2.5dB"},
		{"shape", `"soft"`, "shape = soft"},
		{"knee", `5`, "knee = 5dB"},
		{"oversample", `false`, "oversample = off"},
		{"oversample", `"on"`, "oversample = on"},
		{"mix", `0.5`, "mix = 0.5"},
	} {
		res, err := applyProjectIntents(t, clipperScore, &edits.SetParam{Entity: edits.EntityID("param:peaks." + c.field), Value: json.RawMessage(c.value)})
		if err != nil || !strings.Contains(string(res.Source), c.want) {
			t.Errorf("setparam %s = %s: err = %v, want %q written", c.field, c.value, err, c.want)
		}
	}
}

func TestAddEffectClipper(t *testing.T) {
	// A track insert.
	res, err := applyProjectIntents(t, clipperScore, &edits.AddEffect{Name: "tight", EffectKind: "clipper", InsertOn: "drums", Settings: map[string]json.RawMessage{
		"ceiling": json.RawMessage(`"-1dB"`), "shape": json.RawMessage(`"soft"`), "oversample": json.RawMessage(`false`),
	}})
	if err != nil {
		t.Fatalf("addeffect on a track: %v", err)
	}
	for _, want := range []string{"fx tight clipper", "ceiling = -1dB", "shape = soft", "oversample = off"} {
		if !strings.Contains(string(res.Source), want) {
			t.Errorf("track clipper source lacks %q:\n%s", want, res.Source)
		}
	}
	// A master insert: the clipper goes in front of the limiter.
	res, err = applyProjectIntents(t, clipperScore, &edits.AddEffect{Name: "mclip", EffectKind: "clipper", InsertOn: "master", Before: "ceiling", Settings: map[string]json.RawMessage{"ceiling": json.RawMessage(`"-3dB"`)}})
	if err != nil {
		t.Fatalf("addeffect on master: %v", err)
	}
	if !strings.Contains(string(res.Source), "insert = mclip -> ceiling") {
		t.Errorf("master chain is not clipper then limiter:\n%s", res.Source)
	}
	// A clipper needs a chain, and the settings are checked.
	if _, err := applyProjectIntents(t, clipperScore, &edits.AddEffect{Name: "loose", EffectKind: "clipper"}); err == nil || !strings.Contains(err.Error(), "insert") {
		t.Errorf("a clipper with no chain: err = %v", err)
	}
	if _, err := applyProjectIntents(t, clipperScore, &edits.AddEffect{Name: "bad", EffectKind: "clipper", InsertOn: "drums", Settings: map[string]json.RawMessage{"ceiling": json.RawMessage(`14`)}}); err == nil || !strings.Contains(err.Error(), "clipper ceiling must be -24 to 12 dB") {
		t.Errorf("ceiling 4: err = %v", err)
	}
	if _, err := applyProjectIntents(t, clipperScore, &edits.AddEffect{Name: "bad", EffectKind: "clipper", InsertOn: "drums", Settings: map[string]json.RawMessage{"depth": json.RawMessage(`1`)}}); err == nil || !strings.Contains(err.Error(), "ceiling, shape, knee, oversample, mix") {
		t.Errorf("unknown setting: err = %v", err)
	}
}
