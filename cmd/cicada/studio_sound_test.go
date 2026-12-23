package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestStudioSoundRecordMacro(t *testing.T) {
	agentProject(t)
	source := strings.Replace(agentSong, "pattern riff", `live {
 macro sweep = 0.35 smooth 80ms
 macro sweep -> bass.cutoff 220Hz..3300Hz curve exp
 macro sweep -> bass.level -6dB..-12dB
}
pattern riff`, 1)
	if err := os.WriteFile("mix.cicada", []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	s, _ := openAgentProject(t)
	call := func(tool string, args map[string]any) map[string]any {
		t.Helper()
		doc, failed := mcpDocument(t, tool, string(mustMarshal(args)))
		if failed {
			t.Fatal(tool, args, doc)
		}
		if tool == "studio_sound" {
			return doc["result"].(map[string]any)
		}
		return doc
	}
	status := call("studio_status", map[string]any{})
	call("studio_transport", map[string]any{"action": "play"})
	start := map[string]any{"action": "record", "revision": status["revision"], "source_revision": status["source_revision"], "macro": "sweep"}
	id := call("studio_sound", start)["take_id"]
	for i, v := range []float64{0, 1, .625} {
		if i > 0 {
			time.Sleep(225 * time.Millisecond)
		}
		call("studio_transport", map[string]any{"action": "macro", "macro": "sweep", "revision": status["revision"], "value": v})
	}
	rec := call("studio_sound", map[string]any{"action": "status"})
	if id == nil || rec["take_id"] != id || len(rec["points"].([]any)) < 2 {
		t.Fatal(rec)
	}
	if b, _ := os.ReadFile(s.path); string(b) != source {
		t.Fatal("draft was saved")
	}
	save := map[string]any{"action": "keep", "revision": status["revision"], "source_revision": status["source_revision"], "generation": status["generation"], "request_id": cic24c1ID(t), "take_id": id}
	call("studio_sound", save)
	call("studio_sound", save)
	after := call("studio_status", map[string]any{})
	if b, _ := os.ReadFile(s.path); !strings.Contains(string(b), "automate macro.sweep") || !strings.Contains(string(b), "0.625") || after["generation"] != "1" {
		t.Fatalf("%s %+v", b, after)
	}
	call("studio_transport", map[string]any{"action": "stop"})
	call("studio_apply", map[string]any{"history": "undo", "revision": after["revision"], "source_revision": after["source_revision"], "generation": after["generation"], "request_id": cic24c1ID(t)})
	if b, _ := os.ReadFile(s.path); string(b) != source {
		t.Fatalf("undo failed: %s", b)
	}
}

func TestStudioSoundReplaceAndDiscard(t *testing.T) {
	agentProject(t)
	src := strings.Replace(agentSong, "pattern riff", `live { macro sweep -> bass.cutoff 200Hz..2400Hz }
automate macro.sweep { @1.1.1 0 @1.2.1 1 }
pattern riff`, 1)
	if err := os.WriteFile("mix.cicada", []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	s, _ := openAgentProject(t)
	status, bad := mcpDocument(t, "studio_status", "{}")
	if bad {
		t.Fatal(status)
	}
	if doc, failed := mcpDocument(t, "studio_transport", `{"action":"play"}`); failed {
		t.Fatal(doc)
	}
	args := map[string]any{"action": "record", "revision": status["revision"], "source_revision": status["source_revision"], "macro": "sweep"}
	if _, failed := mcpDocument(t, "studio_sound", string(mustMarshal(args))); !failed {
		t.Fatal("overwrote saved motion without confirmation")
	}
	args["replace"] = true
	doc, failed := mcpDocument(t, "studio_sound", string(mustMarshal(args)))
	if failed {
		t.Fatal(doc)
	}
	args["action"], args["take_id"] = "discard", doc["result"].(map[string]any)["take_id"]
	if doc, failed = mcpDocument(t, "studio_sound", string(mustMarshal(args))); failed {
		t.Fatal(doc)
	}
	if b, _ := os.ReadFile(s.path); string(b) != src {
		t.Fatal("discard changed the score")
	}
	if doc, failed = mcpDocument(t, "studio_sound", `{"action":"status"}`); failed || doc["result"].(map[string]any)["active"] != false {
		t.Fatal(doc)
	}
}
