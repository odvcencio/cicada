package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// apply refuses a dynamic band on an EQ that sets a channel, with the
// compiler's sentence, and writes nothing.
func TestEQChannelApplyRefusesADynamicBand(t *testing.T) {
	isolateState(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "main.cicada")
	src := "cicada 2\ntempo 120\nkey c major\nfx sides eq { channel = side type = highpass frequency = 100Hz }\ntrack drums drums { insert = sides }\npattern beat drums { bd: x... }\nscene main { drums = beat }\nsong { main }\n"
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	intents := filepath.Join(dir, "intents.json")
	raw := []byte(`{"version":1,"intents":[{"kind":"setparam","entity":"param:sides.dyn_range","value":"3dB"}]}`)
	if err := os.WriteFile(intents, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := captureApply(t, path, intents, "--write")
	text := out
	if err != nil {
		text += err.Error()
	}
	if err == nil && !strings.Contains(text, "sets channel and a dynamic band") {
		t.Fatalf("apply accepted a dynamic band on a side EQ:\n%s", text)
	}
	if !strings.Contains(text, "eq sides sets channel and a dynamic band; split them into two eq effects") {
		t.Fatalf("apply refusal = %q", text)
	}
	if got, _ := os.ReadFile(path); string(got) != src {
		t.Fatalf("a refused apply wrote the score:\n%s", got)
	}
}
