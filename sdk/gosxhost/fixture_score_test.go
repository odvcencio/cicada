package gosxhost_test

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"m31labs.dev/cicada/host/gamescore"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/sdk/gosxhost"
)

// TestWriteScoreFixture writes the inputs of a browser CPU measurement for any
// score: set CICADA_FIXTURE_SCORE to the score, CICADA_FIXTURE_START to its
// first state and CICADA_BROWSER_FIXTURE to the output directory.
func TestWriteScoreFixture(t *testing.T) {
	dir, score, start := os.Getenv("CICADA_BROWSER_FIXTURE"), os.Getenv("CICADA_FIXTURE_SCORE"), os.Getenv("CICADA_FIXTURE_START")
	if dir == "" || score == "" {
		t.Skip("set CICADA_BROWSER_FIXTURE and CICADA_FIXTURE_SCORE")
	}
	loaded, ds, err := project.LoadScore(score, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, more := project.FromScore(loaded)
	for _, d := range append(ds, more...) {
		if d.Severity == "error" {
			t.Fatal(d)
		}
	}
	pack, err := gamescore.Build(p, filepath.Dir(score), 48000)
	if err != nil {
		t.Fatal(err)
	}
	var batch []byte
	music, err := gosxhost.NewMusic(pack, func(b []byte) error { batch = append(batch, b...); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := music.Start(start); err != nil {
		t.Fatal(err)
	}
	tempo, caps := pack.Info()
	out, _ := json.Marshal(map[string]any{
		"rate": pack.SampleRate, "image": base64.StdEncoding.EncodeToString(pack.Image),
		"tempoMilli": tempo, "requiredCapabilities": caps, "kernel": gosxhost.KernelName(pack.Kernel),
		"backend": json.RawMessage(gosxhost.BackendJSON()),
		"batches": map[string]string{"start": base64.StdEncoding.EncodeToString(batch)},
		"states":  pack.Surface.States,
	})
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fixture.json"), out, 0o644); err != nil {
		t.Fatal(err)
	}
}
