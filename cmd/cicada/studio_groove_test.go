package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

const groovePhrase = `pattern riff performance length=3840ticks {
 note 57 at=240ticks length=120ticks velocity=80;
 note 60 at=1200ticks length=120ticks velocity=94;
}
pattern pocket performance length=960ticks {
 note 69 at=300ticks length=96ticks velocity=116;
}
`

func TestMCPStudioGroove(t *testing.T) {
	agentProject(t)
	original := []byte(strings.Replace(agentSong, "pattern riff { a1 . c2 . e2 . a1 . }", groovePhrase, 1))
	if err := os.WriteFile("mix.cicada", original, 0600); err != nil {
		t.Fatal(err)
	}
	s, _ := openAgentProject(t)
	call := func(tool string, req map[string]any) map[string]any {
		t.Helper()
		doc, bad := mcpDocument(t, tool, string(mustMarshal(req)))
		if bad {
			t.Fatal(tool, doc)
		}
		return doc
	}
	status := call("studio_status", map[string]any{})
	req := map[string]any{"revision": status["revision"], "source_revision": status["source_revision"], "intents": []any{map[string]any{"kind": "applygroove", "entity": "pattern:riff", "guide": "pocket", "timing": 50, "velocity": 50, "step_ticks": 240}}}
	preview := call("studio_propose", req)
	if preview["ok"] != true || !strings.Contains(preview["diff"].(string), "at=270ticks length=120ticks velocity=98") {
		t.Fatal(preview)
	}
	if data, err := os.ReadFile(s.path); err != nil || !bytes.Equal(data, original) {
		t.Fatal("preview wrote score")
	}
	req["generation"], req["request_id"] = preview["generation"], cic24c1ID(t)
	applied := call("studio_apply", req)
	if applied["outcome"] != "committed" || call("studio_apply", req)["replayed"] != true {
		t.Fatal(applied)
	}
	if data, err := os.ReadFile(s.path); err != nil || !bytes.Contains(data, []byte("at=1230ticks length=120ticks velocity=105")) {
		t.Fatal("lost repeated groove", err)
	}
	fresh := call("studio_status", map[string]any{})
	call("studio_apply", map[string]any{"history": "undo", "revision": fresh["revision"], "source_revision": fresh["source_revision"], "generation": fresh["generation"], "request_id": cic24c1ID(t)})
	if data, err := os.ReadFile(s.path); err != nil || !bytes.Equal(data, original) {
		t.Fatal("Undo did not restore the whole phrase")
	}
}
