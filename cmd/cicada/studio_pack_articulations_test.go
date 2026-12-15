package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"m31labs.dev/cicada/internal/testband"
)

func TestStudioRecordedTechniquesComeFromPinnedPack(t *testing.T) {
	p, dir := testband.Strings(t)
	path := filepath.Join(dir, "main.cicada")
	if err := os.WriteFile(path, []byte("cicada 2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got := studioPackArticulations(path, p)
	if !slices.Equal(got["bows"], []string{"pizzicato", "spiccato", "tremolo"}) {
		t.Fatalf("unexpected techniques: %v", got)
	}
	p.Samplers[0].SHA256 = "bad-pin"
	if got := studioPackArticulations(path, p); len(got) != 0 {
		t.Fatal("offered techniques from a different pack")
	}
}
