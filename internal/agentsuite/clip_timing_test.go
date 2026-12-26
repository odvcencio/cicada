package agentsuite

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"m31labs.dev/cicada/internal/testwav"
)

// Exercise the same saved region through the real CLI and the agent's
// stdio connection. Only the checked write may change its score.
func driveClipTiming(t *testing.T, bin, root string, c *mcpClient) {
	t.Helper()
	wav := testwav.Bytes(48000, 1, 16, 48000, 1)
	clear(wav[44:])
	for _, at := range []int{10240, 24300} {
		binary.LittleEndian.PutUint16(wav[44+at*2:], 30000)
	}
	const score = "clip-timing.cicada"
	src := []byte(fmt.Sprintf(`cicada 2
tempo 120
asset raw "clicks.wav" { sha256 = "%x" format = wav frames = 48000 rate = 48000Hz channels = 1 }
clip pulse raw { start = 0frames end = 48000frames }
clip room raw { start = 0frames end = 48000frames }
track far audio {}
track mic audio {}
arrange {
  place take mic pulse { at = 0ticks length = 1bar }
  place reprise mic pulse { at = @2.1.1 length = 1bar }
  place ambient far room { at = @2.1.1 length = 1bar }
}
`, sha256.Sum256(wav)))
	for name, data := range map[string][]byte{score: src, "clicks.wav": wav} {
		if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	call := func(name string, args map[string]any) map[string]any {
		t.Helper()
		doc, failed := c.call(c.modern("tools/call", map[string]any{"name": name, "arguments": args}))
		if failed {
			t.Fatalf("%s: %v", name, doc)
		}
		return doc
	}
	data, code := cicada(t, bin, root, "clip", "transients", score, "pulse", "--placement", "take", "--independent", "--grid", "1/8", "--json")
	var cli map[string]any
	decode(t, "clip transients", data, &cli)
	timing := call("clip_timing", map[string]any{"score": score, "clip": "pulse", "placement": "take", "independent": true, "grid": "1/8"})
	if code != 0 || cli["schema"] != "cicada.transients.v1" || timing["schema"] != "cicada.clip_timing.v1" || mustJSONString(cli["hits"]) != mustJSONString(timing["hits"]) || mustJSONString(cli["cuts"]) != mustJSONString(timing["cuts"]) {
		t.Fatalf("clip analysis disagrees: %s / %v", data, timing)
	}
	if got := mustJSONString(timing["intents"]); got != mustJSONString(cli["request"].(map[string]any)["intents"]) || len(timing["split_intents"].([]any)) != 2 {
		t.Fatalf("timing proposals: %v", timing)
	}
	args := map[string]any{"score": score, "intents": timing["intents"], "revision": timing["revision"], "source_revision": timing["source_revision"], "generation": timing["generation"], "request_id": cic24dID(t)}
	call("apply", args)
	if b, err := os.ReadFile(filepath.Join(root, score)); err != nil || !bytes.Equal(b, src) {
		t.Fatal("preview wrote score", err)
	}
	args["write"] = true
	if doc := call("apply", args); doc["outcome"] != "committed" {
		t.Fatal(doc)
	}
	saved, err := os.ReadFile(filepath.Join(root, score))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`clip pulse raw { start = 0frames end = 48000frames }`, `clip pulse-2 raw { warp = "10240:12000,24300:24000,48000:48000"`, "place take mic pulse-2 {", "place reprise mic pulse {"} {
		if !bytes.Contains(saved, []byte(want)) {
			t.Fatalf("placement warp missing %q in %s", want, saved)
		}
	}
	// Discover the aligned mic, link just these two occurrences, and
	// reopen on the follower through the same stdio MCP connection.
	groupArgs := map[string]any{"score": score, "clip": "pulse", "placement": "reprise", "independent": true, "beats": 5}
	discovery := call("clip_timing", groupArgs)
	if mustJSONString(discovery["linkable"]) != `["ambient"]` {
		t.Fatal(discovery)
	}
	groupArgs["link"] = discovery["linkable"]
	group := call("clip_timing", groupArgs)
	if mustJSONString(group["members"]) != `["reprise","ambient"]` {
		t.Fatal(group)
	}
	data, code = cicada(t, bin, root, "clip", "preview", score, "pulse", "--placement", "reprise", "--independent", "--link", "ambient", "--mix", "--map=48000:120000", "--frames=4096", "-o", "phase.wav", "--json")
	var preview map[string]any
	decode(t, "linked preview", data, &preview)
	if code != 0 || preview["frames"] != float64(4096) || preview["mix"] != true || mustJSONString(preview["members"]) != mustJSONString(group["members"]) {
		t.Fatalf("agent group preview: %s", data)
	}
	req := map[string]any{"score": score, "intents": group["intents"], "revision": group["revision"], "source_revision": group["source_revision"], "generation": group["generation"], "request_id": cic24dID(t)}
	call("apply", req)
	if b, _ := os.ReadFile(filepath.Join(root, score)); !bytes.Equal(b, saved) {
		t.Fatal("group preview changed the score")
	}
	req["write"] = true
	if doc := call("apply", req); doc["outcome"] != "committed" {
		t.Fatal(doc)
	}
	opened := call("clip_timing", map[string]any{"score": score, "clip": "room-2", "beats": 5})
	if mustJSONString(opened["members"]) != `["pulse-3","room-2"]` || opened["playback_frames"] != float64(120000) {
		t.Fatal(opened)
	}
	cuts := call("clip_timing", map[string]any{"score": score, "clip": "room-2", "placement": "ambient", "split_group": true})
	data, code = cicada(t, bin, root, "clip", "transients", score, "room-2", "--placement", "ambient", "--split-group", "--json")
	var linked map[string]any
	decode(t, "group cuts", data, &linked)
	if code != 0 || mustJSONString(cuts["split_placements"]) != `["reprise","ambient"]` || mustJSONString(cuts["split_intents"]) != mustJSONString(linked["split_request"].(map[string]any)["intents"]) {
		t.Fatal(string(data), cuts)
	}
	call("apply", map[string]any{"score": score, "intents": cuts["split_intents"], "revision": cuts["revision"], "source_revision": cuts["source_revision"], "generation": cuts["generation"], "request_id": cic24dID(t), "write": true})
	if b, _ := os.ReadFile(filepath.Join(root, score)); bytes.Count(b, []byte("offset = 25600frames")) != 2 || bytes.Count(b, []byte("offset = 60750frames")) != 2 {
		t.Fatal("linked cuts differ", string(b))
	}
	if b, err := os.ReadFile(filepath.Join(root, "clicks.wav")); err != nil || !bytes.Equal(b, wav) {
		t.Fatal("warp changed audio", err)
	}
}
