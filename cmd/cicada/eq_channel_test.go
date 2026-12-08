package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/render"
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

const eqDynKeyScore = "cicada 2\ntempo 120\nkey c major\nfx duck eq { type = low_shelf frequency = 300Hz dyn_thresh = -26dB dyn_range = -9dB key_highpass = 150Hz }\ntrack kick drums {}\ntrack bass acid { insert = duck }\npattern beat drums { bd: x... }\npattern line acid { 1 . 5 . }\nscene main { kick = beat bass = line }\nsong { main }\n"

const eqDynKeySentence = "effect duck: key_highpass needs a sidechain track: add sidechain = <track>"

// key_highpass without a sidechain has one sentence, one code and one place in
// check, render and apply: CICADA-PARAM, "effect duck: ...", at the value of
// key_highpass.
func TestEQKeyHighpassWithoutSidechainIsRefusedTheSameEverywhere(t *testing.T) {
	isolateState(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "main.cicada")
	if err := os.WriteFile(path, []byte(eqDynKeyScore), 0o600); err != nil {
		t.Fatal(err)
	}
	// check --json
	var out, stderr bytes.Buffer
	_ = checkCommand([]string{"--json", path}, &out, &stderr)
	var doc struct {
		Scores []checkScoreReport `json:"scores"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil || len(doc.Scores) != 1 || len(doc.Scores[0].Diagnostics) != 1 {
		t.Fatalf("check --json: %v\n%s", err, out.String())
	}
	d := doc.Scores[0].Diagnostics[0]
	wantCol := strings.Index(strings.Split(eqDynKeyScore, "\n")[3], "150Hz") + 1
	if d.Code != "CICADA-PARAM" || d.Message != eqDynKeySentence || d.Start == nil || d.Start.Line != 4 || d.Start.Column != wantCol {
		t.Fatalf("check diagnostic = %+v (start %+v), want CICADA-PARAM %q at 4:%d", d, d.Start, eqDynKeySentence, wantCol)
	}
	// render
	result, code, _ := runRenderJSON(t, "render", path, filepath.Join(dir, "mix.wav"), render.Options{SampleRate: 48000, Bits: 16, Bars: 1, TailSec: 0.1, Block: 4096}, nil)
	if code == 0 || result.Error == nil || result.Error.Code != "invalid_score" || !strings.Contains(result.Error.Message, "run cicada check") {
		t.Fatalf("render: code %d, error %+v, want invalid_score pointing at check (which has the sentence)", code, result.Error)
	}
	// apply: setparam on a valid score reaches the same sentence and writes nothing.
	valid := strings.Replace(eqDynKeyScore, " key_highpass = 150Hz", "", 1)
	if err := os.WriteFile(path, []byte(valid), 0o600); err != nil {
		t.Fatal(err)
	}
	intents := filepath.Join(dir, "intents.json")
	if err := os.WriteFile(intents, []byte(`{"version":1,"intents":[{"kind":"setparam","entity":"param:duck.key_highpass","value":"150Hz"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	text, err := captureApply(t, path, intents, "--write")
	if err != nil {
		text += err.Error()
	}
	if !strings.Contains(text, "CICADA-PARAM: "+eqDynKeySentence) {
		t.Fatalf("apply: %q", text)
	}
	if got, _ := os.ReadFile(path); string(got) != valid {
		t.Fatalf("a refused apply wrote the score:\n%s", got)
	}
}
