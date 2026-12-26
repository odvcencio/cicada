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
track mic audio {}
arrange { place take mic pulse { at = 0ticks length = 1bar } }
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
	data, code := cicada(t, bin, root, "clip", "transients", score, "pulse", "--placement", "take", "--grid", "1/8", "--json")
	var cli map[string]any
	decode(t, "clip transients", data, &cli)
	timing := call("clip_timing", map[string]any{"score": score, "clip": "pulse", "placement": "take", "grid": "1/8"})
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
	if b, err := os.ReadFile(filepath.Join(root, score)); err != nil || !bytes.Contains(b, []byte(`warp = "10240:12000,24300:24000,48000:48000"`)) {
		t.Fatalf("saved map: %s (%v)", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(root, "clicks.wav")); err != nil || !bytes.Equal(b, wav) {
		t.Fatal("warp changed audio", err)
	}
}
