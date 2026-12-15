package instrument

import (
	"math"
	"strings"
	"testing"
)

func TestLibraryPairsFitOneVoice(t *testing.T) {
	for _, a := range Patches() {
		for _, b := range Patches() {
			source, err := a.Shape("layered", nil, &Layer{Patch: b, Soft: 0.12, Hard: 0.9})
			if err != nil {
				t.Fatalf("%s + %s: %v", a.ID, b.ID, err)
			}
			def, err := ParseDeclaration(source)
			if err != nil {
				t.Fatalf("%s + %s: %v\n%s", a.ID, b.ID, err, source)
			}
			if def.Mode != a.Mode || def.Params[0].Name != "soft_mix" || def.Params[1].Name != "hard_mix" {
				t.Fatalf("lost live mix parameters or voice mode: %s", source)
			}
		}
	}
}

func TestPatchShapeUsesIndependentDefaults(t *testing.T) {
	a, _ := FindPatch("felt-tines")
	got, err := a.Shape("duet", map[string]float64{"attack": 7, "brightness": 700}, &Layer{Patch: a, Params: map[string]float64{"attack": 13}, Soft: 0, Hard: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{"param a_attack = 7ms", "param b_attack = 13ms", "param a_brightness = 700Hz", "param b_brightness = 3600Hz", "let a_tine =", "let b_tine =", "(hard_mix - soft_mix) * velocity"} {
		if !strings.Contains(got, fragment) {
			t.Fatalf("missing %q in %s", fragment, got)
		}
	}
	for _, bad := range []map[string]float64{{"attack": math.Inf(1)}, {"attack": math.NaN()}, {"undefined": 1}} {
		if _, err := a.Shape("voice", bad, nil); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	for _, bad := range []float64{-0.1, 1.01, math.NaN()} {
		if _, err := a.Shape("voice", nil, &Layer{Patch: a, Soft: bad}); err == nil {
			t.Errorf("accepted soft=%v", bad)
		}
	}
}
