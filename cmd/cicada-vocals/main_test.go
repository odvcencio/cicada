package main

import (
	"bytes"
	"m31labs.dev/cicada/host/recording"
	"os"
	"path/filepath"
	"testing"
)

func TestVocalExport(t *testing.T) {
	dir := t.TempDir()
	recipe, out := filepath.Join(dir, "session.json"), filepath.Join(dir, "mix.wav")
	if err := os.WriteFile(recipe, []byte(`{"schema":"cicada.vocals.v1","duration_ms":300,"bank":{"crowd":[{"file":"fan.wav"}]},"cues":[{"voice":"crowd","people":16,"spread_ms":60}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(recipe, out); err == nil {
		t.Fatal("missing file accepted")
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("partial export retained")
	}
	if err := os.WriteFile(filepath.Join(dir, "fan.wav"), recording.EncodeWAV(make([]float32, 1000), 48000), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(recipe, out); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil || !bytes.HasPrefix(data, []byte("RIFF")) {
		t.Fatal(err)
	}
	if err := run(recipe, out); !os.IsExist(err) {
		t.Fatal("overwrote output", err)
	}
}
