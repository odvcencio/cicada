package project

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// mutateJSONPointEnum rewrites one automation point's value in the canonical
// JSON as an enum variant, bypassing CanonicalJSON's own validation.
func mutateJSONPointEnum(t *testing.T, encoded []byte, lane, point int, text string) []byte {
	t.Helper()
	var root map[string]any
	if err := json.Unmarshal(encoded, &root); err != nil {
		t.Fatal(err)
	}
	lanes := root["automation"].([]any)
	points := lanes[lane].(map[string]any)["points"].([]any)
	points[point].(map[string]any)["value"] = map[string]any{"unit": "enum", "text": text}
	out, err := json.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func mutateJSONSceneDuplicate(t *testing.T, encoded []byte, path string, number float64) []byte {
	t.Helper()
	var root map[string]any
	if err := json.Unmarshal(encoded, &root); err != nil {
		t.Fatal(err)
	}
	scenes := root["scenes"].([]any)
	settings := scenes[0].(map[string]any)["settings"].([]any)
	settings = append(settings, map[string]any{
		"path":  path,
		"value": map[string]any{"unit": "unit", "number": number},
	})
	scenes[0].(map[string]any)["settings"] = settings
	out, err := json.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestCIC06SendAutomationRejectsMalformedEnumVariants: only enum "off" may
// survive validation as a send point. Enum texts that merely parse as a
// number ("0.5", "-6dB") or read as a toggle ("on") must be refused by
// DecodeJSON/ValidateProject, and direct CompileAutomation/AutomationValue
// calls must refuse them instead of dereferencing a nil Number.
func TestCIC06SendAutomationRejectsMalformedEnumVariants(t *testing.T) {
	base, ds := sendProject(t, sendScore("automate a.send.reverb { @1.1.1 -6dB @2.1.1 0dB }\n"))
	if hasErrors(ds) {
		t.Fatalf("valid dB send lane: %v", ds)
	}
	encoded, err := CanonicalJSON(base)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"0.5", "-6dB", "on"} {
		for _, point := range []int{0, 1} {
			t.Run(fmt.Sprintf("enum %s point %d", text, point+1), func(t *testing.T) {
				raw := mutateJSONPointEnum(t, encoded, 0, point, text)
				if _, err := DecodeJSON(raw); err == nil || !strings.Contains(err.Error(), "CICADA-UNIT") ||
					!strings.Contains(err.Error(), "a.send.reverb") || !strings.Contains(err.Error(), fmt.Sprintf("point %d", point+1)) {
					t.Fatalf("DecodeJSON enum %q point %d: err = %v", text, point+1, err)
				}
				// Direct struct mutation: validation, compilation and
				// evaluation must all refuse, never panic.
				p, err := DecodeJSON(encoded)
				if err != nil {
					t.Fatal(err)
				}
				p.Automation[0].Points[point].Value = SceneValue{Unit: "enum", Text: text}
				if err := ValidateProject(p); err == nil || !strings.Contains(err.Error(), "CICADA-UNIT") ||
					!strings.Contains(err.Error(), "a.send.reverb") || !strings.Contains(err.Error(), fmt.Sprintf("point %d", point+1)) {
					t.Fatalf("ValidateProject enum %q point %d: err = %v", text, point+1, err)
				}
				if _, err := CompileAutomation(p); err == nil || !strings.Contains(err.Error(), "CICADA-UNIT") {
					t.Fatalf("CompileAutomation enum %q point %d: err = %v", text, point+1, err)
				}
				if _, ok := AutomationValue(p, p.Automation[0], 0); ok {
					t.Fatalf("AutomationValue enum %q point %d reported a value", text, point+1)
				}
			})
		}
	}
	// enum "off" is the one enum a send lane takes, in either position.
	for _, point := range []int{0, 1} {
		raw := mutateJSONPointEnum(t, encoded, 0, point, "off")
		p, err := DecodeJSON(raw)
		if err != nil {
			t.Fatalf("DecodeJSON enum off point %d: %v", point+1, err)
		}
		if _, err := CompileAutomation(p); err != nil {
			t.Fatalf("CompileAutomation enum off point %d: %v", point+1, err)
		}
		if _, ok := AutomationValue(p, p.Automation[0], 0); !ok {
			t.Fatalf("AutomationValue enum off point %d reported no value", point+1)
		}
	}
	// A contradictory variant built in Go (number and text both set) is
	// likewise refused rather than dereferenced.
	p, err := DecodeJSON(encoded)
	if err != nil {
		t.Fatal(err)
	}
	number := -6.0
	p.Automation[0].Points[0].Value = SceneValue{Unit: "db", Number: &number, Text: "off"}
	if err := ValidateProject(p); err == nil || !strings.Contains(err.Error(), "CICADA-UNIT") {
		t.Fatalf("ValidateProject contradictory variant: err = %v", err)
	}
	if _, err := CompileAutomation(p); err == nil || !strings.Contains(err.Error(), "CICADA-UNIT") {
		t.Fatalf("CompileAutomation contradictory variant: err = %v", err)
	}
}

// TestCIC06DuplicateSceneSendAliases: a scene setting both spellings of one
// send (a.send.hall/a.send.reverb, a.send.echo/a.send.delay) is rejected
// with CICADA-DUPLICATE naming the scene, both paths and the control, in
// source and in semantic JSON alike.
func TestCIC06DuplicateSceneSendAliases(t *testing.T) {
	cases := []struct {
		name      string
		alias     string // named-effect spelling
		canonical string // slot spelling
		control   string // registry ID of the underlying control
	}{
		{"reverb", "a.send.hall", "a.send.reverb", "mix.send_b"},
		{"delay", "a.send.echo", "a.send.delay", "mix.send_a"},
	}
	for _, c := range cases {
		t.Run(c.name+" source", func(t *testing.T) {
			source := strings.Replace(sendScore(""), "scene main { a = p }",
				"scene main { a = p "+c.alias+" = 0.5 "+c.canonical+" = 0.25 }", 1)
			_, ds := sendProject(t, source)
			if !hasDiagnosticCode(ds, "CICADA-DUPLICATE") {
				t.Fatalf("source duplicate %s: %v", c.name, ds)
			}
			found := false
			for _, d := range ds {
				if d.Code == "CICADA-DUPLICATE" && strings.Contains(d.Message, c.alias) && strings.Contains(d.Message, c.canonical) {
					found = true
				}
			}
			if !found {
				t.Fatalf("source duplicate %s does not name both paths: %v", c.name, ds)
			}
		})
		t.Run(c.name+" json", func(t *testing.T) {
			source := strings.Replace(sendScore(""), "scene main { a = p }",
				"scene main { a = p "+c.alias+" = 0.5 }", 1)
			base, ds := sendProject(t, source)
			if hasErrors(ds) {
				t.Fatalf("valid single %s scene setting: %v", c.name, ds)
			}
			encoded, err := CanonicalJSON(base)
			if err != nil {
				t.Fatal(err)
			}
			// Struct-level validation names the scene and both paths.
			quarter := 0.25
			p, err := DecodeJSON(encoded)
			if err != nil {
				t.Fatal(err)
			}
			p.Scenes[0].Settings = append(p.Scenes[0].Settings,
				SceneSetting{Path: c.canonical, Value: SceneValue{Unit: "unit", Number: &quarter}})
			err = ValidateProject(p)
			if err == nil || !strings.Contains(err.Error(), "CICADA-DUPLICATE") ||
				!strings.Contains(err.Error(), "scene main") ||
				!strings.Contains(err.Error(), c.alias) || !strings.Contains(err.Error(), c.canonical) ||
				!strings.Contains(err.Error(), c.control) {
				t.Fatalf("ValidateProject duplicate %s: err = %v", c.name, err)
			}
			// Semantic JSON carrying both spellings is refused at decode.
			raw := mutateJSONSceneDuplicate(t, encoded, c.canonical, quarter)
			_, err = DecodeJSON(raw)
			if err == nil || !strings.Contains(err.Error(), "CICADA-DUPLICATE") ||
				!strings.Contains(err.Error(), c.alias) || !strings.Contains(err.Error(), c.canonical) {
				t.Fatalf("DecodeJSON duplicate %s: err = %v", c.name, err)
			}
		})
	}
}
