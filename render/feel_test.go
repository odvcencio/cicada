package render

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"testing"

	"m31labs.dev/cicada/project"
)

// feelPinnedHashes pin the scheduled engine's output for two shipped examples
// that use swing and no feel. They were computed on 8 December 2026 with the
// working tree as it stood when feel work began: kernel/seq/schedule.go and
// kernel/engine/pattern.go still held their original swing code, the new feel
// files did not exist, and nothing called seq.FeelDelay. (The tree already held
// the uncommitted master-level change, which these scores do not use.) The
// kernel/seq feel_test.go covers FeelDelay against the old formula directly.
var feelPinnedHashes = map[string]string{
	"first-acid.cicada":  "e425adb03fc5c6eb1d200f98d6c74662d175ebd48d5f322e7291ec6fc73c6e7b",
	"circuit-kit.cicada": "0bf7df305a229bf0ba8a736485e3f095277e6c1f7616e0ea87e12a4917ae28fd",
}

func TestNoFeelRenderHashUnchanged(t *testing.T) {
	for name, want := range feelPinnedHashes {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join("..", "examples", name)
			score, diagnostics, err := project.LoadScore(path, nil)
			if err != nil || score == nil {
				t.Fatalf("load %s: %v %v", name, err, diagnostics)
			}
			dither := false
			opts := Options{Bits: 32, SampleRate: 44100, Block: 4096, TailSec: 0.1, Bars: 2, Dither: &dither, AssetRoot: filepath.Dir(path)}
			var out bytes.Buffer
			if _, err := renderScheduleWAV(score, opts, &out, "", 1); err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(out.Bytes())
			got := hex.EncodeToString(sum[:])
			if want == "" {
				t.Fatalf("no pinned hash yet; computed %s", got)
			}
			if got != want {
				t.Fatalf("%s: scheduled render hash %s, pinned %s", name, got, want)
			}
		})
	}
}
