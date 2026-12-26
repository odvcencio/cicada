package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/testwav"
)

func TestMCPClipTiming(t *testing.T) {
	dir, score := clipProject(t)
	wav := testwav.Bytes(48000, 1, 16, 648000, 1)
	clear(wav[44:])
	for i := range 260 {
		binary.LittleEndian.PutUint16(wav[44+2*(1180+2400*i):], 30000)
	}
	file := filepath.Join(dir, "audio", "tone.wav")
	if err := os.WriteFile(file, wav, 0600); err != nil {
		t.Fatal(err)
	}
	original := []byte("cicada 2\ntempo 120\n" + strings.Replace(clipAssetLine(wav), "frames = 96000", "frames = 648000", 1) + `
clip verse tone { start = 0frames end = 648000frames }
track mic audio {}
arrange { place take mic verse { at = 0ticks length = 8bars } }
`)
	if err := os.WriteFile(score, original, 0600); err != nil {
		t.Fatal(err)
	}
	startMCPIn(t, dir, false)
	var schema map[string]any
	if err := json.Unmarshal(clipTimingTool().tool.OutputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	schema = expandToolSchema(t, schema)
	call := func(args string, wantErr string) map[string]any {
		t.Helper()
		doc, failed := mcpDocument(t, "clip_timing", args)
		if failed != (wantErr != "") || documentError(doc) != wantErr || doc["schema"] != clipTimingSchema {
			t.Fatal(failed, documentError(doc), doc["error"])
		}
		if problems := validateSchema(schema, doc, "clip_timing"); len(problems) > 0 {
			t.Fatal(problems)
		}
		return doc
	}
	call(`{"score":"../main.cicada","clip":"verse"}`, "path_outside_root")
	call(`{"score":"main.cicada","clip":"verse","write":true}`, "usage")
	call(`{"score":"main.cicada","clip":"verse","offset":-1}`, "usage")
	call(`{"score":"main.cicada","clip":"verse","placement":"lost"}`, "placement")
	const base = `{"score":"main.cicada","clip":"verse","placement":"take","beats":28`
	call(`{"score":"main.cicada","clip":"verse","independent":true}`, "usage")
	local := call(base+`,"independent":true}`, "")
	if local["intents"].([]any)[0].(map[string]any)["entity"] != "placement:take" {
		t.Fatal(local["intents"])
	}
	first := call(base+"}", "")
	last := call(base+`,"offset":256}`, "")
	if first["next"] != float64(256) || last["next"] != nil || len(first["hits"].([]any)) != 256 || len(last["hits"].([]any)) != 4 {
		t.Fatal("incorrect hit pages")
	}
	if !bytes.Equal(mustMarshal(first["intents"]), mustMarshal(last["intents"])) {
		t.Fatal("fit proposal changed between pages")
	}
	cuts, splits := last["cuts"].([]any), last["split_intents"].([]any)
	if len(cuts) != 4 || len(splits) != 4 || cuts[0].(map[string]any)["at_tick"] != splits[3].(map[string]any)["attick"] {
		t.Fatal(cuts, splits)
	}
	args := map[string]any{"score": "main.cicada", "intents": last["intents"], "revision": last["revision"], "source_revision": last["source_revision"], "generation": last["generation"], "request_id": strings.Repeat("3", 32)}
	if d, fail := mcpDocument(t, "apply", string(mustMarshal(args))); fail {
		t.Fatal(d)
	}
	if b, _ := os.ReadFile(score); !bytes.Equal(original, b) {
		t.Fatal("analysis or preview wrote score")
	}
	args["write"] = true
	for range 2 {
		if d, fail := mcpDocument(t, "apply", string(mustMarshal(args))); fail || d["outcome"] != "committed" {
			t.Fatal(d)
		}
	}
	if b, _ := os.ReadFile(score); bytes.Count(b, []byte(`warp = "648000:672000"`)) != 1 {
		t.Fatal(string(b))
	}
	if b, _ := os.ReadFile(file); !bytes.Equal(wav, b) {
		t.Fatal("source overwritten")
	}
}
