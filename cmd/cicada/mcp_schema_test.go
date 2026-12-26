package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"testing"
)

// Resolve the local references in a tool exactly as an agent would. Reject
// cycles, unresolved names, and siblings that would be lost on expansion.
func expandToolSchema(t *testing.T, root map[string]any) map[string]any {
	t.Helper()
	defs, _ := root["$defs"].(map[string]any)
	delete(root, "$defs")
	active := map[string]bool{}
	var expand func(any) any
	expand = func(value any) any {
		switch v := value.(type) {
		case map[string]any:
			if ref, ok := v["$ref"].(string); ok {
				id, local := strings.CutPrefix(ref, "#/$defs/")
				if !local || len(v) != 1 || active[id] || defs[id] == nil {
					t.Fatalf("invalid tool schema reference %q", ref)
				}
				active[id] = true
				resolved := expand(defs[id])
				delete(active, id)
				return resolved
			}
			for k, child := range v {
				v[k] = expand(child)
			}
		case []any:
			for i, child := range v {
				v[i] = expand(child)
			}
		}
		return value
	}
	return expand(root).(map[string]any)
}

// validateSchema checks value against the subset of JSON Schema the tools'
// output schemas use (type, const, properties, additionalProperties false,
// required, items, anyOf) and returns each mismatch, with its path.
func validateSchema(schema map[string]any, value any, at string) []string {
	if branches, ok := schema["anyOf"].([]any); ok {
		matched := false
		var first []string
		for i, branch := range branches {
			problems := validateSchema(branch.(map[string]any), value, at)
			if len(problems) == 0 {
				matched = true
				break
			}
			if i == 0 {
				first = problems
			}
		}
		if !matched {
			return append([]string{at + ": matches no branch of anyOf; the first says:"}, first...)
		}
	}
	if want, ok := schema["const"]; ok && fmt.Sprint(want) != fmt.Sprint(value) {
		return []string{fmt.Sprintf("%s: %v, want %v", at, value, want)}
	}
	if kinds, ok := schema["type"]; ok {
		var allowed []string
		switch kinds := kinds.(type) {
		case string:
			allowed = []string{kinds}
		case []any:
			for _, kind := range kinds {
				allowed = append(allowed, kind.(string))
			}
		}
		if !jsonTypeIn(value, allowed) {
			return []string{fmt.Sprintf("%s: %T %v is not %v", at, value, value, allowed)}
		}
	}
	var problems []string
	switch value := value.(type) {
	case map[string]any:
		properties, _ := schema["properties"].(map[string]any)
		for _, name := range sortedKeys(value) {
			property, known := properties[name]
			if !known {
				if schema["additionalProperties"] == false {
					problems = append(problems, fmt.Sprintf("%s.%s: not in the schema", at, name))
				}
				continue
			}
			problems = append(problems, validateSchema(property.(map[string]any), value[name], at+"."+name)...)
		}
		required, _ := schema["required"].([]any)
		for _, name := range required {
			if _, ok := value[name.(string)]; !ok {
				problems = append(problems, fmt.Sprintf("%s.%s: required", at, name))
			}
		}
	case []any:
		if items, ok := schema["items"].(map[string]any); ok {
			for i, item := range value {
				problems = append(problems, validateSchema(items, item, fmt.Sprintf("%s[%d]", at, i))...)
			}
		}
	}
	return problems
}

func TestMCPOutputAlternatives(t *testing.T) {
	type byName struct {
		Schema string `json:"schema"`
		Name   string `json:"name"`
	}
	type byID struct {
		Schema string `json:"schema"`
		ID     int    `json:"id"`
	}
	raw := mcpOutputSchema(nil, byName{Schema: "name.v1"}, byID{Schema: "id.v1"})
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	schema = expandToolSchema(t, schema)
	for input, valid := range map[string]bool{
		`{"schema":"name.v1","name":"kick"}`:                                   true,
		`{"schema":"id.v1","id":5}`:                                            true,
		`{"schema":"id.v1","error":{"code":"missing","message":"Unknown ID"}}`: true,
		`{"schema":"name.v1","id":5}`:                                          false,
		`{"schema":"id.v1","id":1.5}`:                                          false,
		`{"schema":"id.v2","id":5}`:                                            false,
		`{"id":5}`:                                                             false, `{}`: false, `null`: false, `[]`: false, `true`: false,
	} {
		var value any
		if err := json.Unmarshal([]byte(input), &value); err != nil {
			t.Fatal(err)
		}
		if problems := validateSchema(schema, value, "$"); (len(problems) == 0) != valid {
			t.Errorf("%s valid=%t, got %v", input, valid, problems)
		}
	}
}

func jsonTypeIn(value any, allowed []string) bool {
	for _, kind := range allowed {
		switch value := value.(type) {
		case nil:
			if kind == "null" {
				return true
			}
		case string:
			if kind == "string" {
				return true
			}
		case bool:
			if kind == "boolean" {
				return true
			}
		case float64:
			if kind == "number" || kind == "integer" && value == math.Trunc(value) {
				return true
			}
		case []any:
			if kind == "array" {
				return true
			}
		case map[string]any:
			if kind == "object" {
				return true
			}
		}
	}
	return false
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// schemaPaths lists the dotted paths of every property a schema names.
func schemaPaths(schema map[string]any, at string, paths map[string]bool) {
	if branches, ok := schema["anyOf"].([]any); ok {
		for _, branch := range branches {
			schemaPaths(branch.(map[string]any), at, paths)
		}
	}
	if items, ok := schema["items"].(map[string]any); ok {
		schemaPaths(items, at, paths)
	}
	properties, _ := schema["properties"].(map[string]any)
	for name, property := range properties {
		path := name
		if at != "" {
			path = at + "." + name
		}
		paths[path] = true
		schemaPaths(property.(map[string]any), path, paths)
	}
}

// TestMCPOutputSchemasDescribeTheResults calls every tool the ways an agent
// does, successes and refusals, and checks each result against the tool's
// output schema, which allows no field it does not name. It also checks that
// every note of a schema names a field that exists.
func TestMCPOutputSchemasDescribeTheResults(t *testing.T) {
	root := inTempWorkingDirectory(t)
	if err := newProject("demo", os.WriteFile); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("demo/broken.cicada", []byte("cicada 2\ntempo 120\ntrack bass acid {}\npattern riff { a1 . }\nscene main { bass = rif }\nsong { main }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	startMCPIn(t, root+"/demo", false)
	schemas := map[string]map[string]any{}
	for _, tool := range mcpTools() {
		var schema map[string]any
		if err := json.Unmarshal(tool.OutputSchema, &schema); err != nil {
			t.Fatalf("%s: %v", tool.Name, err)
		}
		if schema["type"] != "object" {
			t.Errorf("%s: the output schema is not an object", tool.Name)
		}
		schemas[tool.Name] = expandToolSchema(t, schema)
	}
	calls := []struct{ tool, arguments string }{
		{"song", `{}`},
		{"song", `{"score":"main.cicada","include":["source","symbols","structure"]}`},
		{"song", `{"score":"main.cicada","include":["placements"],"match":"lead"}`},
		{"song", `{"score":"../outside.cicada"}`},
		{"check", `{}`},
		{"check", `{"score":"main.cicada","profile":"browser"}`},
		{"check", `{"score":"main.cicada","profile":"wam2"}`},
		{"check", `{"score":"main.cicada","profile":"wam2","midi_track":"missing"}`},
		{"check", `{"score":"broken.cicada"}`},
		{"check", `{"score":"-x.cicada"}`},
		{"intents", `{}`},
		{"intents", `{"kinds":["setparam","addtrack","setautomationpoint"]}`},
		{"intents", `{"kinds":["nosuchkind"]}`},
		{"explain", `{"diagnostic":"CICADA-PARAM"}`},
		{"explain", `{"construct":"track"}`},
		{"explain", `{"construct":"pattern.steps"}`},
		{"explain", `{"construct":"graph.lfo"}`},
		{"explain", `{"construct":"nosuchconstruct"}`},
		{"library", `{}`},
		{"library", `{"path":"std/drums"}`},
		{"library", `{"path":"nosuch/library"}`},
		{"params", `{}`},
		{"params", `{"voice":"acid","control":"acid.cutoff"}`},
		{"params", `{"scope":"not-a-scope"}`},
		{"new_song", `{"path":"sketch.cicada"}`},
		{"new_song", `{"path":"sketch.cicada"}`},
		{"apply", `{"score":"sketch.cicada","intents":[{"kind":"setparam","entity":"param:bass.level","value":"-3dB"}],"write":true}`},
		{"apply", `{"score":"sketch.cicada","revision":"bad","intents":[{"kind":"setparam","entity":"param:bass.level","value":"-3dB"}]}`},
		{"undo", `{"score":"sketch.cicada","write":true}`},
		{"undo", `{"score":"sketch.cicada"}`},
		{"redo", `{"score":"sketch.cicada","write":true}`},
		{"render", `{"score":"sketch.cicada","output":"mix.wav","bars":1,"tail":"0s"}`},
		{"render", `{"score":"broken.cicada","output":"bad.wav"}`},
		{"audition", `{"score":"sketch.cicada","bars":1,"no_bands":true}`},
		{"audition", `{"score":"sketch.cicada","bars":1,"no_bands":true,"against":"mix.wav"}`},
		{"audition", `{"score":"sketch.cicada","bars":1,"against":"missing.wav"}`},
		{"audition", `{"score":"../outside.cicada"}`},
		{"prove", `{"score":"main.cicada","pitch_detail":"bass","require_measured":["bass"]}`},
		{"prove", `{"score":"sketch.cicada","bars":1}`},
		{"prove", `{"score":"sketch.cicada","pitch_detail":"missing"}`},
		{"prove", `{"score":"../outside.cicada"}`},
		{"studio_status", `{"studio_url":"http://example.com"}`},
		{"studio_check_file", `{"file":"main.cicada"}`},
		{"studio_health", `{"studio_url":"http://example.com"}`},
		{"studio_transport", `{"action":"launch"}`},
		{"studio_propose", `{"studio_url":"http://example.com","revision":"abc","intents":[{"kind":"setparam"}]}`},
		{"studio_apply", `{"studio_url":"http://example.com","revision":"abc","create_action":"shape"}`},
	}
	studioURL := newMCPLiveStudioServer(t)
	stDoc, _ := mcpDocument(t, "studio_status", `{"studio_url":`+string(mustMarshal(studioURL))+`}`)
	rev, _ := stDoc["revision"].(string)
	calls = append(calls,
		struct{ tool, arguments string }{"studio_status", `{"studio_url":` + string(mustMarshal(studioURL)) + `}`},
		struct{ tool, arguments string }{"studio_check_file", `{"studio_url":` + string(mustMarshal(studioURL)) + `,"file":"main.cicada","source":"cicada 2\ntrack one drums {}\ntrack one drums {}\n"}`},
		struct{ tool, arguments string }{"studio_health", `{"studio_url":` + string(mustMarshal(studioURL)) + `}`},
		struct{ tool, arguments string }{"studio_transport", `{"studio_url":` + string(mustMarshal(studioURL)) + `,"action":"stop"}`},
		struct{ tool, arguments string }{"studio_propose", `{"studio_url":` + string(mustMarshal(studioURL)) + `,"revision":` + string(mustMarshal(rev)) + `,"intents":[{"kind":"setparam","entity":"param:bass.level","value":"-3dB"}]}`},
		struct{ tool, arguments string }{"studio_apply", `{"studio_url":` + string(mustMarshal(studioURL)) + `,"request_id":"` + strings.Repeat("c", 32) + `","revision":` + string(mustMarshal(rev)) + `,"source_revision":"src","generation":"0","intents":[{"kind":"setparam","entity":"param:bass.level","value":"-3dB"}]}`},
	)
	for _, call := range calls {
		document, _ := mcpDocument(t, call.tool, call.arguments)
		for _, problem := range validateSchema(schemas[call.tool], document, call.tool) {
			t.Errorf("%s %s: %s", call.tool, call.arguments, problem)
		}
	}
	for tool, notes := range map[string]map[string]string{"song": mcpSongNotes, "check": mcpCheckNotes, "library": mcpLibraryNotes} {
		paths := map[string]bool{}
		schemaPaths(schemas[tool], "", paths)
		for path := range notes {
			if !paths[path] {
				t.Errorf("%s: the note for %s names no field", tool, path)
			}
		}
	}
	if !strings.Contains(string(mustMarshal(schemas["check"])), "bytes from the start of the file") {
		t.Error("the check schema does not give the offset's unit")
	}
}
