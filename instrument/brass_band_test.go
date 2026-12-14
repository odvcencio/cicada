package instrument

import "testing"

func TestBandBrassRecipesCompileAndRender(t *testing.T) {
	profiles := []string{"trumpet", "mellophone", "trombone", "sousaphone"}
	for _, profile := range profiles {
		t.Run(profile, func(t *testing.T) {
			source, err := BandBrassRecipe(profile)
			if err != nil {
				t.Fatal(err)
			}
			definition, err := ParseDeclaration(source)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			program, ds := Compile(definition)
			if len(ds) != 0 || program == nil {
				t.Fatalf("compile: %+v", ds)
			}
			if program.Mode != "mono" {
				t.Fatalf("mode = %q, want mono", program.Mode)
			}
			for _, param := range []string{"blow", "edge_open", "edge_rise", "brightness", "resonance", "attack", "release"} {
				if !program.HasParameter(param) {
					t.Fatalf("missing parameter %q", param)
				}
			}
			if len(program.Nodes) > 128 || program.StatefulNodes > 32 {
				t.Fatalf("graph too large: nodes=%d stateful=%d", len(program.Nodes), program.StatefulNodes)
			}
			_, lowered, err := CompileBandBrassRecipe(profile)
			if err != nil {
				t.Fatalf("lower: %v", err)
			}
			_ = lowered
			samples, err := RenderBandBrassRecipe(profile, 48000)
			if err != nil {
				t.Fatalf("render: %v", err)
			}
			var maxAbs, sumSq float32
			for _, s := range samples {
				if s < 0 {
					if -s > maxAbs {
						maxAbs = -s
					}
				} else if s > maxAbs {
					maxAbs = s
				}
				sumSq += s * s
			}
			if maxAbs >= 1 {
				t.Fatalf("render max %v >= 1", maxAbs)
			}
			if sumSq <= 0 {
				t.Fatal("render is silent")
			}
		})
	}
	// The individual recipe helpers agree with the profile dispatch.
	if TrumpetRecipe() == "" || MellophoneRecipe() == "" || TromboneRecipe() == "" || SousaphoneRecipe() == "" {
		t.Fatal("empty individual recipe")
	}
	if got, _ := BandBrassRecipe("trumpet"); got != TrumpetRecipe() {
		t.Fatal("trumpet recipe mismatch")
	}
	if _, err := BandBrassRecipe("didgeridoo"); err == nil {
		t.Fatal("accepted unknown profile")
	}
	if _, err := BandBrassSource("trumpet", "Bad Name"); err == nil {
		t.Fatal("accepted invalid instrument name")
	}
	if got := BandBrassPatches(); len(got) != 4 {
		t.Fatalf("patches = %d, want 4", len(got))
	}
}
