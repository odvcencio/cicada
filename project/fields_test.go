package project

import (
	"bytes"
	"os"
	"testing"
)

func TestFieldCatalogMatchesCheckedInArtifact(t *testing.T) {
	data, err := FieldsJSON()
	if err != nil {
		t.Fatal(err)
	}
	artifact, err := os.ReadFile("schema/cicada.fields-2.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(append(data, '\n'), artifact) {
		t.Fatal("field catalog changed; regenerate with go run ./cmd/cicada fields > project/schema/cicada.fields-2.json")
	}
	catalog, err := Fields()
	if err != nil {
		t.Fatal(err)
	}
	if catalog.Format != "cicada.fields/2" || len(catalog.Fields) < 70 {
		t.Fatalf("incomplete field catalog: %s, %d fields", catalog.Format, len(catalog.Fields))
	}
	if len(catalog.Constructs) != 53 {
		t.Fatalf("expected 53 semantic constructs, got %d", len(catalog.Constructs))
	}
	arrangementConstructs := map[string]bool{"arrangement": false, "placement": false, "marker": false, "tempo_change": false}
	for _, construct := range catalog.Constructs {
		if _, ok := arrangementConstructs[construct.Name]; ok {
			arrangementConstructs[construct.Name] = true
		}
		if construct.Name == "expr" && len(construct.Variants) != 3 {
			t.Errorf("expression variants = %v", construct.Variants)
		}
		if construct.Name == "project" && len(construct.ChildRoles) == 0 {
			t.Error("project has no repeatable child roles")
		}
		if construct.Name == "scene_setting" || construct.Name == "scene_value" || construct.Name == "tempo_change" {
			if construct.Introduced != "cicada.project/2" {
				t.Errorf("%s construct introduced = %q", construct.Name, construct.Introduced)
			}
		}
	}
	for name, present := range arrangementConstructs {
		if !present {
			t.Errorf("missing arrangement construct %s", name)
		}
	}
	for _, field := range catalog.Fields {
		if field.Profile != "M0" || field.Layer != "semantic" {
			t.Errorf("invalid field gates for %s.%s", field.Construct, field.Name)
		}
		if field.Construct == "project" && field.Name == "edition" || field.Construct == "instrument" && field.Name == "octave" {
			expected := "1"
			if field.Construct == "instrument" {
				expected = "2"
			}
			if field.Required || field.Default == nil || *field.Default != expected {
				t.Errorf("legacy default is missing: %+v", field)
			}
			continue
		}
		if field.Construct == "instrument" && field.Name == "glide_ms" {
			if field.Required || field.Default == nil || *field.Default != "60" {
				t.Errorf("glide default is missing: %+v", field)
			}
			continue
		}
		if field.Construct == "instrument" && (field.Name == "vibrato_depth_cents" || field.Name == "vibrato_rate_hz" || field.Name == "vibrato_delay_ms") {
			expected := "0"
			if field.Name == "vibrato_rate_hz" {
				expected = "5"
			}
			if field.Required || field.Default == nil || *field.Default != expected {
				t.Errorf("vibrato default is missing: %+v", field)
			}
			continue
		}
		if field.Construct == "step" && field.Name == "notes" {
			if field.Required || field.Default != nil {
				t.Errorf("chord payload must remain optional: %+v", field)
			}
			continue
		}
		if field.Construct == "scene" && field.Name == "settings" {
			if field.Required || field.Introduced != "cicada.project/2" {
				t.Errorf("scene settings field metadata is wrong: %+v", field)
			}
			continue
		}
		if field.Construct == "track" && field.Name == "chain" {
			if field.Required || field.Range == nil || *field.Range != "0..32" {
				t.Errorf("chain metadata is wrong: %+v", field)
			}
			continue
		}
		if field.Construct == "pattern" && field.Name == "step_ticks" {
			if field.Required || field.Range == nil || *field.Range != "0..3840" {
				t.Errorf("grid field metadata is wrong: %+v", field)
			}
			continue
		}
		if field.Introduced == "cicada.project/2" || field.Introduced == "cicada.project/3" {
			continue
		}
		if field.Construct == "pattern" && (field.Name == "expression" || field.Name == "performance") {
			if field.Required {
				t.Error("pattern expression and performance must remain optional for existing projects")
			}
			continue
		}
		if field.Construct == "performed_note" && field.Name == "expressions" {
			if field.Required || field.Range == nil || *field.Range != "0..65536" {
				t.Errorf("gesture samples must remain optional and bounded: %+v", field)
			}
			continue
		}
		if field.Construct == "performed_note" && field.Name == "articulation" {
			if field.Required || field.Default == nil || *field.Default != "sustain" {
				t.Errorf("performed articulation must default to sustain: %+v", field)
			}
			continue
		}
		if field.Construct == "performance" && field.Name == "groups" || field.Construct == "performed_note" && field.Name == "group" {
			if field.Required || field.Range == nil || *field.Range != "0..512" {
				t.Errorf("shared gestures must remain optional and bounded: %+v", field)
			}
			continue
		}
		if !field.Required {
			t.Errorf("unexpected optional semantic field %s.%s", field.Construct, field.Name)
		}
		if (field.Construct == "expr" || field.Construct == "value") && field.Name != "unit" && field.Variant == "" {
			t.Errorf("%s.%s lacks union variant", field.Construct, field.Name)
		}
		if field.Default != nil {
			t.Errorf("required semantic field %s.%s has a default", field.Construct, field.Name)
		}
		if field.Construct == "pattern" && field.Name == "steps" && (field.Range == nil || *field.Range != "1..64") {
			t.Errorf("pattern.steps range = %v", field.Range)
		}
	}
}
