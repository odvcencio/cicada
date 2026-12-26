package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"net/http/httptest"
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

func TestMCPClipTimingInOpenStudio(t *testing.T) {
	dir, score := clipProject(t)
	before, err := os.ReadFile(score)
	if err != nil {
		t.Fatal(err)
	}
	before = bytes.Replace(before, []byte("arrange {"), []byte("arrange {\n  place reprise vox quiet { at = @3.1.1 length = 1bar }"), 1)
	if err := os.WriteFile(score, before, 0600); err != nil {
		t.Fatal(err)
	}
	s, err := newStudio(score)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.shutdown() })
	server := httptest.NewServer(s.studioRoutes(false))
	defer server.Close()
	startMCPIn(t, dir, false)
	call := func(name string, args map[string]any) map[string]any {
		t.Helper()
		doc, fail := mcpDocument(t, name, string(mustMarshal(args)))
		if fail {
			t.Fatal(name, doc)
		}
		return doc
	}
	// A manual map needs revision guards even if there are no proposed edits.
	args := map[string]any{"score": "main.cicada", "clip": "quiet", "beats": 2}
	plain := call("clip_timing", args)
	if plain["intents"] != nil || plain["generation"] != "0" || plain["placement_count"] != float64(2) {
		t.Fatal(plain)
	}
	args["placement"], args["independent"], args["beats"] = "one", true, 2.5
	timing := call("clip_timing", args)
	if timing["playback_frames"] != float64(48000) || timing["proposed_frames"] != float64(60000) {
		t.Fatal(timing)
	}
	status := call("studio_status", map[string]any{"studio_url": server.URL})
	for _, key := range []string{"revision", "source_revision", "generation"} {
		if timing[key] != status[key] {
			t.Fatalf("%s differs between Studio and analysis: %v / %v", key, status[key], timing[key])
		}
	}
	request := map[string]any{"studio_url": server.URL, "revision": status["revision"], "source_revision": status["source_revision"], "intents": timing["intents"]}
	pending := call("studio_propose", request)
	if pending["dry_run"] != true || !strings.Contains(pending["diff"].(string), "quiet-2") {
		t.Fatal(pending)
	}
	if b, err := os.ReadFile(score); err != nil || !bytes.Equal(b, before) {
		t.Fatal("proposal wrote score", err)
	}
	request["generation"], request["request_id"] = status["generation"], cic24c1ID(t)
	saved := call("studio_apply", request)
	if saved["ok"] != true {
		t.Fatal(saved)
	}
	if b, err := os.ReadFile(score); err != nil || !bytes.Contains(b, []byte("place one vox quiet-2 ")) || !bytes.Contains(b, []byte("place reprise vox quiet ")) || bytes.Count(b, []byte(`warp = "48000:60000"`)) != 1 {
		t.Fatalf("saved score %s (%v)", b, err)
	}
	request["request_id"] = cic24c1ID(t)
	if _, failed := mcpDocument(t, "studio_apply", string(mustMarshal(request))); !failed {
		t.Fatal("accepted stale placement warp")
	}
	current := call("studio_status", map[string]any{"studio_url": server.URL})
	undo := map[string]any{"studio_url": server.URL, "revision": current["revision"], "source_revision": current["source_revision"], "generation": current["generation"], "request_id": cic24c1ID(t), "history": "undo"}
	call("studio_apply", undo)
	if b, err := os.ReadFile(score); err != nil || !bytes.Equal(b, before) {
		t.Fatal("Studio undo did not restore original placements", err)
	}
}

func TestMCPClipGroupInOpenStudio(t *testing.T) {
	dir, score, before := phaseProject(t)
	s, err := newStudio(score)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.shutdown() })
	server := httptest.NewServer(s.studioRoutes(false))
	defer server.Close()
	startMCPIn(t, dir, false)
	call := func(name string, args map[string]any) map[string]any {
		t.Helper()
		doc, fail := mcpDocument(t, name, string(mustMarshal(args)))
		if fail {
			t.Fatal(name, doc)
		}
		return doc
	}
	var schema map[string]any
	if err := json.Unmarshal(clipTimingTool().tool.OutputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	schema = expandToolSchema(t, schema)
	args := map[string]any{"score": "main.cicada", "clip": "dry", "placement": "take", "independent": true, "beats": 4.5}
	found := call("clip_timing", args)
	if string(mustMarshal(found["linkable"])) != `["ambient"]` {
		t.Fatal(found)
	}
	args["link"] = []string{"other"}
	if bad, fail := mcpDocument(t, "clip_timing", string(mustMarshal(args))); !fail || documentError(bad) != "link" {
		t.Fatal(bad)
	}
	args["link"] = found["linkable"]
	timing := call("clip_timing", args)
	if errors := validateSchema(schema, timing, "clip_timing"); len(errors) > 0 {
		t.Fatal(errors)
	}
	if string(mustMarshal(timing["members"])) != `["take","ambient"]` || len(timing["hits"].([]any)) != 2 {
		t.Fatal(timing)
	}
	req := map[string]any{"studio_url": server.URL, "revision": timing["revision"], "source_revision": timing["source_revision"], "intents": timing["intents"]}
	preview := call("studio_propose", req)
	if preview["dry_run"] != true || !strings.Contains(preview["diff"].(string), "warp_guide") {
		t.Fatal(preview)
	}
	if b, _ := os.ReadFile(score); !bytes.Equal(b, before) {
		t.Fatal("group proposal changed score")
	}
	req["request_id"], req["generation"] = cic24c1ID(t), timing["generation"]
	call("studio_apply", req)
	if b, _ := os.ReadFile(score); !bytes.Contains(b, []byte("place take mic dry-2 ")) || !bytes.Contains(b, []byte("place ambient far room-2 ")) || bytes.Count(b, []byte(`warp_guide = "dry-2"`)) != 2 || !bytes.Contains(b, []byte("place other mic dry ")) {
		t.Fatal(string(b))
	}
	splitArgs := map[string]any{"score": "main.cicada", "clip": "room-2", "placement": "ambient", "beats": 4.5, "split_group": true}
	after := call("clip_timing", splitArgs)
	if string(mustMarshal(after["members"])) != `["dry-2","room-2"]` || after["playback_frames"] != float64(108000) {
		t.Fatal(after)
	}
	if string(mustMarshal(after["split_placements"])) != `["take","ambient"]` || len(after["split_intents"].([]any)) != 2 {
		t.Fatal(after)
	}
	if problems := validateSchema(schema, after, "clip_timing"); len(problems) != 0 {
		t.Fatal(problems)
	}
	saved, _ := os.ReadFile(score)
	split := map[string]any{"studio_url": server.URL, "revision": after["revision"], "source_revision": after["source_revision"], "intents": after["split_intents"]}
	proposal := call("studio_propose", split)
	if proposal["dry_run"] != true || !strings.Contains(proposal["diff"].(string), "place ambient-2") || !strings.Contains(proposal["diff"].(string), "place take-2") {
		t.Fatal(proposal)
	}
	if b, _ := os.ReadFile(score); !bytes.Equal(b, saved) {
		t.Fatal("split preview wrote to disk")
	}
	split["generation"], split["request_id"] = after["generation"], cic24c1ID(t)
	call("studio_apply", split)
	if b, _ := os.ReadFile(score); bytes.Count(b, []byte("offset = 23925frames")) != 2 || bytes.Count(b, []byte("offset = 64825frames")) != 2 {
		t.Fatal(string(b))
	}
	undo := func() {
		current := call("studio_status", map[string]any{"studio_url": server.URL})
		call("studio_apply", map[string]any{"studio_url": server.URL, "revision": current["revision"], "source_revision": current["source_revision"], "generation": current["generation"], "request_id": cic24c1ID(t), "history": "undo"})
	}
	undo()
	if b, _ := os.ReadFile(score); !bytes.Equal(b, saved) {
		t.Fatal("one Undo did not restore the uncut group")
	}
	undo()
	if b, _ := os.ReadFile(score); !bytes.Equal(b, before) {
		t.Fatal("one Undo did not restore both placements")
	}
}
