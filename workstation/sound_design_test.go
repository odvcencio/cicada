package main

import (
	"math"
	"strconv"
	"strings"
	"testing"

	"m31labs.dev/cicada/instrument"
	"m31labs.dev/cicada/internal/controls"
	"m31labs.dev/cicada/internal/paramdefs"
)

// HTML range inputs round off-grid values even before the first edit.
func TestSoundDesignerPreservesEveryFactoryDefault(t *testing.T) {
	for _, p := range instrument.Patches() {
		for _, param := range controls.PatchParams(p) {
			n, _, err := paramdefs.ParseBase(param.Default)
			if err != nil {
				t.Fatal(err)
			}
			lo, hi, step := designRange(param.Name)
			min, _ := strconv.ParseFloat(lo, 64)
			max, _ := strconv.ParseFloat(hi, 64)
			increment, _ := strconv.ParseFloat(step, 64)
			ticks := (n - min) / increment
			if n < min || n > max || math.Abs(ticks-math.Round(ticks)) > 1e-6 {
				t.Errorf("%s.%s default %g does not fit %s..%s step %s", p.ID, param.Name, n, lo, hi, step)
			}
		}
	}
}

func TestSoundDesignerConvertsTouchAndValidatesSliders(t *testing.T) {
	values := map[string]string{"instrument": "glass", "a": "felt-tines", "b": "wire-harp", "a.attack": "7", "b.attack": "11", "soft": "90", "hard": "0"}
	edit, err := designIntent(values)
	if err != nil {
		t.Fatal(err)
	}
	src, err := edit.Declaration()
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"param soft_mix = 0.9", "param hard_mix = 0\n", "param a_attack = 7ms", "param b_attack = 11ms"} {
		if !strings.Contains(src, part) {
			t.Errorf("missing %q in %s", part, src)
		}
	}
	for _, bad := range []string{"NaN", "-3", "1201", "foo"} {
		values["a.attack"] = bad
		if _, err := designIntent(values); err == nil {
			t.Errorf("accepted attack %q", bad)
		}
	}
}

func TestDesignerPublishesIndependentMaps(t *testing.T) {
	values := map[string]string{"instrument": "duo", "a": "canopy", "b": "frost", "a.blend_x": "0", "a.blend_y": "1", "b.blend_x": "0.72", "b.blend_y": "0.32", "soft": "10", "hard": "80"}
	in, err := designIntent(values)
	if err != nil {
		t.Fatal(err)
	}
	source, err := in.Declaration()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"a_blend_x = 0\n", "a_blend_y = 1\n", "b_blend_x = 0.72\n", "b_blend_y = 0.32\n"} {
		if !strings.Contains(source, want) {
			t.Errorf("missing %q in %s", want, source)
		}
	}
	values["b.blend_y"] = "1.01"
	if _, err := designIntent(values); err == nil {
		t.Fatal("out of range coordinate accepted")
	}
}
