package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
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

func TestMCPClipDenseSplits(t *testing.T) {
	path := seekProject(t, 65, true).path
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	original = bytes.ReplaceAll(original, []byte("32bars"), []byte("64bars"))
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.shutdown() })
	server := httptest.NewServer(s.studioRoutes(false))
	defer server.Close()
	startMCPIn(t, filepath.Dir(path), false)
	call := func(name string, args map[string]any) map[string]any {
		t.Helper()
		doc, fail := mcpDocument(t, name, string(mustMarshal(args)))
		if fail {
			t.Fatalf("%s: %.450s", name, mustMarshal(doc))
		}
		return doc
	}
	found := call("clip_timing", map[string]any{"score": "main.cicada", "clip": "close", "placement": "take", "split_group": true, "grid": "1/16"})
	cuts, ok := found["split_intents"].([]any)
	if !ok || len(cuts) != 256 {
		t.Fatalf("got %d cuts, want a full page", len(cuts))
	}
	args := map[string]any{"studio_url": server.URL, "revision": found["revision"], "source_revision": found["source_revision"], "intents": cuts}
	preview := call("studio_propose", args)
	if preview["dry_run"] != true || !strings.Contains(preview["diff"].(string), "place ambient-") {
		t.Fatalf("incomplete proposal: %.300s", mustMarshal(preview))
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, original) {
		t.Fatal("proposal wrote to disk", err)
	}
	args["generation"], args["request_id"] = found["generation"], cic24c1ID(t)
	call("studio_apply", args)
	call("studio_apply", args) // Retrying the same write must not duplicate the cuts.
	after, err := os.ReadFile(path)
	if err != nil || bytes.Count(after, []byte("place take-")) != 256 || bytes.Count(after, []byte("place ambient-")) != 256 {
		t.Fatalf("did not get 256 new aligned pairs: %d declarations, %v", bytes.Count(after, []byte("place ")), err)
	}
	current := call("studio_status", map[string]any{"studio_url": server.URL})
	call("studio_apply", map[string]any{"studio_url": server.URL, "revision": current["revision"], "source_revision": current["source_revision"], "generation": current["generation"], "request_id": cic24c1ID(t), "history": "undo"})
	if restored, err := os.ReadFile(path); err != nil || !bytes.Equal(restored, original) {
		t.Fatal("Undo did not restore the original linked pair", err)
	}
}

func TestMCPClipTimingCompressedPages(t *testing.T) {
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
	song := []byte("cicada 2\ntempo 120\n" + strings.Replace(clipAssetLine(wav), "frames = 96000", "frames = 648000", 1) + `
clip verse tone { end = 648000frames warp = "648000:1620" }
track mic audio {}
arrange { place take mic verse { at = 0ticks length = 8bars } }
`)
	if err := os.WriteFile(score, song, 0600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	tool := clipTimingTool()
	page := func(offset int) clipTimingDocument {
		t.Helper()
		out, failed := tool.run(json.RawMessage(fmt.Sprintf(`{"score":"main.cicada","clip":"verse","placement":"take","beats":1,"offset":%d}`, offset)))
		if failed {
			t.Fatalf("page %d: %s", offset, mustMarshal(out))
		}
		return out.(clipTimingDocument)
	}
	first, second := page(0), page(256)
	all := analyzeClip(t.Context(), score, "verse", clipTimingOptions{Placement: "take", Beats: "1"}, false)
	if !all.OK || len(all.Hits) != 260 || len(all.Cuts) < 20 || first.Next != 256 || second.Next != 0 {
		t.Fatal(len(all.Hits), len(all.Cuts), all.Error)
	}
	if !slices.Equal(slices.Concat(first.Hits, second.Hits), all.Hits) || !slices.Equal(slices.Concat(first.Cuts, second.Cuts), all.Cuts) {
		t.Fatal("paging added or lost a compressed cut")
	}
	if len(page(260).Hits) != 0 || len(first.Intents) != 1 || !bytes.Equal(mustMarshal(first.Intents), mustMarshal(second.Intents)) {
		t.Fatal("inconsistent proposal")
	}
	if _, failed := tool.run(json.RawMessage(`{"score":"main.cicada","clip":"verse","offset":261}`)); !failed {
		t.Fatal("accepted offset past end")
	}
	if err := os.WriteFile(score, bytes.ReplaceAll(song, []byte(":1620"), []byte(":3240")), 0600); err != nil {
		t.Fatal(err)
	}
	if revised := page(256); revised.Revision == second.Revision || revised.Hits[0].Current == second.Hits[0].Current {
		t.Fatal("stale score after reusing analysis")
	}
	wav[len(wav)-1] ^= 1
	if err := os.WriteFile(file, wav, 0600); err != nil {
		t.Fatal(err)
	}
	if _, failed := tool.run(json.RawMessage(`{"score":"main.cicada","clip":"verse","offset":256}`)); !failed {
		t.Fatal("reused analysis after WAV changed")
	}
}

// A long, linked take typically needs several clip_timing calls. Measure a
// subsequent page through the actual tool, including marshaling its result.
func BenchmarkMCPClipPage(b *testing.B) {
	s := seekProject(b, 80, true)
	song, err := os.ReadFile(s.path)
	if err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(s.path, bytes.ReplaceAll(song, []byte("32bars"), []byte("128bars")), 0600); err != nil {
		b.Fatal(err)
	}
	b.Chdir(filepath.Dir(s.path))
	tool := clipTimingTool()
	first := json.RawMessage(`{"score":"main.cicada","clip":"close","placement":"take","split_group":true,"grid":"1/16"}`)
	last := json.RawMessage(`{"score":"main.cicada","clip":"close","placement":"take","split_group":true,"grid":"1/16","offset":256}`)
	doc, failed := tool.run(first)
	if failed || doc.(clipTimingDocument).Next != 256 {
		b.Fatalf("first page: %.240s", mustMarshal(doc))
	}
	b.ReportAllocs()
	for b.Loop() {
		doc, failed := tool.run(last)
		if failed || len(doc.(clipTimingDocument).Hits) != 64 || len(doc.(clipTimingDocument).SplitIntents) != 64 {
			b.Fatalf("last page: %.240s", mustMarshal(doc))
		}
		if buf, err := json.Marshal(doc); err != nil || len(buf) > mcpResultCap {
			b.Fatal(len(buf), err)
		}
	}
}
