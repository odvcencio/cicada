package claphost

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestPublishFileDoesNotOverwriteExistingOutput(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "staged.wav")
	sourceBytes := []byte{0x00, 0x01, 0x7f, 0x80, 0xff}
	if err := os.WriteFile(src, sourceBytes, 0600); err != nil {
		t.Fatal(err)
	}

	t.Run("normal output round trips bytes", func(t *testing.T) {
		dst := filepath.Join(dir, "output.wav")
		if err := publishFile(src, dst); err != nil {
			t.Fatalf("publishFile: %v", err)
		}
		got, err := os.ReadFile(dst)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, sourceBytes) {
			t.Fatalf("published bytes = %v, want %v", got, sourceBytes)
		}
	})

	for _, name := range []string{"existing output", "stale sidecar"} {
		t.Run(name, func(t *testing.T) {
			dst := filepath.Join(dir, "occupied.wav")
			if name == "stale sidecar" {
				dst += ".clap-state"
			}
			original := []byte("keep existing file")
			if err := os.WriteFile(dst, original, 0600); err != nil {
				t.Fatal(err)
			}

			if err := publishFile(src, dst); err == nil {
				t.Fatal("publishFile succeeded despite existing output")
			}
			got, err := os.ReadFile(dst)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, original) {
				t.Fatalf("existing bytes changed: got %q, want %q", got, original)
			}
		})
	}
}

func TestWriteJSONFileDoesNotOverwriteExistingOutput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "freeze.json")
	original := []byte("existing metadata\n")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}

	if err := writeJSONFile(path, map[string]string{"status": "new"}); err == nil {
		t.Fatal("writeJSONFile succeeded despite existing output")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, original) {
		t.Fatalf("existing metadata changed: got %q, want %q", got, original)
	}
}

func TestWriteJSONFileRoundTripsNormalOutput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "freeze.json")
	value := map[string]any{
		"schema": "cicada.clap.freeze.v1",
		"bytes":  []int{0, 1, 127, 128, 255},
	}
	if err := writeJSONFile(path, value); err != nil {
		t.Fatalf("writeJSONFile: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(got, &decoded); err != nil {
		t.Fatalf("written JSON does not round-trip: %v", err)
	}
	want, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	gotCompact, err := json.Marshal(decoded)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotCompact, want) {
		t.Fatalf("JSON round trip = %s, want %s", gotCompact, want)
	}
}

func TestFreezeSkipsStaleSidecars(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"frozen-bass.wav.clap-state", "frozen-bass-2.wav.clap-freeze.json"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("preserve"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := resolveOutputWAVPath(FreezeOptions{Track: "bass", OutDir: dir}, dir)
	if err != nil || filepath.Base(got) != "frozen-bass-3.wav" {
		t.Fatalf("%s: %v", got, err)
	}
}
