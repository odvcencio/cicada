package main

import (
	"os"
	"strings"
	"testing"
)

func TestStudioSoundPresetMorph(t *testing.T) {
	agentProject(t)
	src := strings.Replace(agentSong, "track bass", `preset low { instrument = acid cutoff = 300Hz decay = 300ms }
preset high { instrument = acid cutoff = 1800Hz decay = 120ms }
track bass`, 1)
	if err := os.WriteFile("mix.cicada", []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	s, _ := openAgentProject(t)
	call := func(args map[string]any) map[string]any {
		t.Helper()
		doc, failed := mcpDocument(t, "studio_sound", string(mustMarshal(args)))
		if failed {
			t.Fatal(doc)
		}
		return doc["result"].(map[string]any)
	}
	st, failed := mcpDocument(t, "studio_status", "{}")
	if failed {
		t.Fatal(st)
	}
	bank := call(map[string]any{"action": "presets"})
	if len(bank["tracks"].([]any)) != 1 {
		t.Fatal(bank)
	}
	req := map[string]any{"action": "plan_morph", "macro": "sweep", "track": "bass", "preset_a": "low", "preset_b": "high", "position": .35}
	plan := call(req)
	if !strings.Contains(plan["fragment"].(string), "300Hz..1800Hz") {
		t.Fatal(plan)
	}
	if b, _ := os.ReadFile(s.path); string(b) != src {
		t.Fatal("preview saved a change")
	}
	req["action"] = "morph"
	req["revision"], req["generation"], req["source_revision"], req["request_id"] = st["revision"], st["generation"], st["source_revision"], cic24c1ID(t)
	call(req)
	call(req)
	req["request_id"] = cic24c1ID(t)
	if _, failed = mcpDocument(t, "studio_sound", string(mustMarshal(req))); !failed {
		t.Fatal("stale write accepted")
	}
	if b, _ := os.ReadFile(s.path); strings.Count(string(b), "macro sweep ->") != 2 {
		t.Fatal(string(b))
	}
	st, _ = mcpDocument(t, "studio_status", "{}")
	if st["generation"] != "1" || len(st["macros"].([]any)) != 1 {
		t.Fatal(st)
	}
}
