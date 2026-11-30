package recording

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/internal/testwav"
)

func TestVisualSoundpackPreservesEditedZonesAcrossProjects(t *testing.T) {
	origin := t.TempDir()
	a, err := ImportVisualSample(origin, "Bell C4.wav", testwav.Bytes(44100, 2, 16, 4096, 1))
	if err != nil {
		t.Fatal(err)
	}
	peaks, err := VisualWaveform(origin, a, 127, 130)
	want := [][2]float32{{-1.0 / 1024, -1.0 / 1024}, {0, 0}, {1.0 / 1024, 1.0 / 1024}}
	if err != nil || len(peaks) != len(want) || peaks[0] != want[0] || peaks[1] != want[1] || peaks[2] != want[2] {
		t.Fatalf("source-frame waveform %v, %v", peaks, err)
	}
	m := NewVisualMap("bell")
	m.Assets = []Asset{a}
	m.Zones = []Zone{
		{Asset: a.ID, Root: 60, KeyLow: 60, KeyHigh: 62, VelocityLow: 1, VelocityHigh: 127, Layer: 64, Count: 1, Gain: 1, Start: 400, End: 3500, Loop: true, LoopStart: 950, LoopEnd: 2700, Crossfade: 64},
		{Asset: a.ID, Root: 63, KeyLow: 63, KeyHigh: 63, VelocityLow: 1, VelocityHigh: 127, Layer: 64, Count: 1, Group: 1, Gain: 1, Start: 400, End: 1200, OneShot: true},
		{Asset: a.ID, Root: 64, KeyLow: 64, KeyHigh: 64, VelocityLow: 1, VelocityHigh: 127, Layer: 64, Count: 1, Group: 2, Gain: 1, Start: 1200, End: 3500, OneShot: true},
	}
	source, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	source = append(source, '\n')
	var archive bytes.Buffer
	if name, err := WriteVisualSoundpack(&archive, origin, source); err != nil || name != "bell.cicada-pack.zip" {
		t.Fatal(name, err)
	}
	z, err := zip.NewReader(bytes.NewReader(archive.Bytes()), int64(archive.Len()))
	if err != nil || len(z.File) != 2 {
		t.Fatalf("slices must share one recording in the archive: %v", err)
	}
	destination := t.TempDir()
	name, manifest, pin, err := ImportVisualSoundpack(destination, bytes.NewReader(archive.Bytes()), int64(archive.Len()))
	if err != nil || name != m.ID || pin != Digest(source) || !IsVisualMap(manifest, pin) {
		t.Fatal(name, manifest, pin, err)
	}
	saved, err := ReadVisualMap(destination, manifest, pin)
	if err != nil || !bytes.Equal(saved, source) {
		t.Fatalf("import must keep the exact map: %v", err)
	}
	bank, err := instrumentpack.Load(destination, manifest, pin)
	if err != nil || len(bank.Zones) != 3 || bank.Zones[0].Region.Crossfade != 64 || bank.Zones[2].Region.Start != 1200 || !bank.HasAttackZone(64, 64) {
		t.Fatalf("imported sampler must play all its regions: %v", err)
	}

	// A valid ZIP checksum does not admit substituted recording bytes.
	var changed bytes.Buffer
	w := zip.NewWriter(&changed)
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		if f.Name != visualSoundpackMap {
			data[len(data)/2] ^= 1
		}
		entry, err := w.Create(f.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	rejected := t.TempDir()
	if _, _, _, err := ImportVisualSoundpack(rejected, bytes.NewReader(changed.Bytes()), int64(changed.Len())); err == nil || !strings.Contains(err.Error(), "hash") {
		t.Fatalf("changed recording was admitted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(rejected, "packs")); !os.IsNotExist(err) {
		t.Fatalf("refused import published project files: %v", err)
	}
}
