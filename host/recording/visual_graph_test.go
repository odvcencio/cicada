package recording

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/internal/testwav"
)

func TestVisualGraphPackPreservesEditedMapAcrossRerenders(t *testing.T) {
	ctx := context.Background()
	origin := t.TempDir()
	recipe := instrumentpack.GraphRecipe{Version: 1, Declaration: "graph before", KeyLow: 60, KeyHigh: 67,
		KeyStep: 5, Velocities: []int{32, 96}, HoldMS: 70, ReleaseMS: 30}
	renderer := func(revision int) GraphSampleRenderer {
		return func(note, velocity int) ([]byte, error) {
			wav := testwav.Bytes(instrumentpack.GraphSampleRate, 2, 16, recipe.Frames(), 1)
			binary.LittleEndian.PutUint16(wav[44:], uint16(note*128+velocity+revision))
			return wav, nil
		}
	}
	initial, count, err := RenderVisualGraphPack(ctx, origin, "synth_keys", recipe, renderer(0))
	if err != nil || count != 6 {
		t.Fatalf("six recordings expected, got %d: %v", count, err)
	}
	m, err := instrumentpack.DecodeManifest(initial)
	if err != nil || !reflect.DeepEqual(m.Recipe, &recipe) || len(m.Zones) != count || m.Zones[4].Root != 67 {
		t.Fatalf("incorrect initial coverage or recipe: %v", err)
	}
	for key := 60; key <= 67; key++ {
		for velocity := 1; velocity <= 127; velocity++ {
			bands := 0
			for _, z := range m.Zones {
				if z.KeyLow <= key && key <= z.KeyHigh && z.VelocityLow <= velocity && velocity <= z.VelocityHigh {
					bands++
				}
			}
			if bands != 1 {
				t.Fatalf("key %d, velocity %d has %d mapped zones", key, velocity, bands)
			}
		}
	}
	m.Zones = m.Zones[:5] // Remove one zone while keeping its available take.
	zone := &m.Zones[0]
	zone.Start, zone.End, zone.KeyLow, zone.VelocityLow = 100, 4000, 59, 4
	zone.Loop, zone.LoopStart, zone.LoopEnd, zone.Crossfade = true, 600, 3000, 50
	firstSlice := Zone{Asset: zone.Asset, Root: 72, KeyLow: 72, KeyHigh: 72, VelocityLow: 1, VelocityHigh: 127, Count: 1, Group: 3, Layer: 64, Gain: .8, OneShot: true, Start: 100, End: 1900}
	secondSlice := firstSlice
	secondSlice.Root, secondSlice.KeyLow, secondSlice.KeyHigh, secondSlice.Start, secondSlice.End = 73, 73, 73, 1900, 4000
	secondSlice.Group++
	imported, err := ImportVisualSample(origin, "Bell.wav", testwav.Bytes(44100, 1, 16, 2000, 1))
	if err != nil {
		t.Fatal(err)
	}
	m.Assets = append(m.Assets, imported)
	m.Zones = append(m.Zones, firstSlice, secondSlice, Zone{Asset: imported.ID, Root: 76, KeyLow: 76, KeyHigh: 76,
		VelocityLow: 1, VelocityHigh: 127, Count: 1, Group: 5, Layer: 64, Gain: 1})
	draft, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	draft = bytes.ReplaceAll(draft, []byte(`,"Loop":false`), nil)
	_, originalPath, originalPin, err := SaveVisualMap(origin, draft)
	if err != nil {
		t.Fatal(err)
	}
	unchanged, count, err := RerenderVisualGraphPack(ctx, origin, draft, recipe.Declaration, nil)
	if err != nil || count != 0 || !bytes.Equal(unchanged, draft) {
		t.Fatalf("unchanged graph must return the exact draft: %d %v", count, err)
	}
	next, count, err := RerenderVisualGraphPack(ctx, origin, draft, "graph after", renderer(1))
	if err != nil || count != 6 {
		t.Fatalf("rerender: %d %v", count, err)
	}
	if _, err := os.Stat(filepath.Join(origin, visualPath(Digest(next)))); !os.IsNotExist(err) {
		t.Fatalf("rerender published a manifest before Save: %v", err)
	}
	if bytes.Contains(next, []byte(`"Loop": false`)) {
		t.Fatal("rerender filled in defaults omitted from the draft's zones")
	}
	revised, err := instrumentpack.DecodeManifest(next)
	if err != nil {
		t.Fatal(err)
	}
	recipe.Declaration = "graph after"
	if !reflect.DeepEqual(revised.Recipe, &recipe) || !reflect.DeepEqual(revised.Zones, m.Zones) ||
		revised.Config != m.Config || revised.Assets[6] != imported || len(revised.Assets) != len(m.Assets) {
		t.Fatal("rerender changed the edited map or imported recording")
	}
	for i, asset := range revised.Assets[:6] {
		previous := m.Assets[i]
		if asset.ID != previous.ID || asset.Frames != previous.Frames || asset.Generated.Note != previous.Generated.Note ||
			asset.Generated.Velocity != previous.Generated.Velocity || asset.WAVSHA256 == previous.WAVSHA256 {
			t.Fatalf("rerender changed slot identity or kept stale PCM at %q", asset.ID)
		}
	}
	if old, err := ReadVisualMap(origin, originalPath, originalPin); err != nil || !bytes.Equal(old, draft) {
		t.Fatalf("earlier pin was changed: %v", err)
	}
	var archive bytes.Buffer
	if _, err := WriteVisualSoundpack(&archive, origin, next); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	_, path, pin, err := ImportVisualSoundpack(other, bytes.NewReader(archive.Bytes()), int64(archive.Len()))
	if err != nil || pin != Digest(next) {
		t.Fatalf("pack recipe was lost on import: %v", err)
	}
	moved, err := ReadVisualMap(other, path, pin)
	if err != nil || !bytes.Equal(moved, next) {
		t.Fatalf("portable draft differs from the original: %v", err)
	}
	fromZip, _, err := RerenderVisualGraphPack(ctx, other, moved, "graph before", renderer(0))
	if err != nil {
		t.Fatal(err)
	}
	original, err := instrumentpack.DecodeManifest(fromZip)
	if err != nil || !reflect.DeepEqual(original, m) {
		t.Fatalf("the recipe and edits could not reproduce the same pack after import: %v", err)
	}
}

func TestVisualGraphPackStagesBeforePublication(t *testing.T) {
	recipe := instrumentpack.GraphRecipe{Version: 1, Declaration: "graph", KeyLow: 60, KeyHigh: 62,
		KeyStep: 2, Velocities: []int{80}, HoldMS: 20, ReleaseMS: 10}
	for _, cause := range []error{context.Canceled, errors.New("unable to render")} {
		dir := t.TempDir()
		ctx, cancel := context.WithCancel(context.Background())
		_, _, err := RenderVisualGraphPack(ctx, dir, "keys", recipe, func(note, velocity int) ([]byte, error) {
			if note == 62 {
				return nil, cause
			}
			if cause == context.Canceled {
				cancel()
			}
			return testwav.Bytes(48000, 2, 16, recipe.Frames(), 1), nil
		})
		cancel()
		if !errors.Is(err, cause) {
			t.Fatalf("expected %v, got %v", cause, err)
		}
		published, err := os.ReadDir(dir)
		if err != nil || len(published) != 0 {
			t.Fatalf("interrupted render left project files: %v %v", published, err)
		}
	}
	recipe.KeyLow, recipe.KeyHigh, recipe.KeyStep = 0, 127, 1
	recipe.Velocities = []int{16, 32, 64, 96, 120}
	if _, _, err := RenderVisualGraphPack(context.Background(), t.TempDir(), "keys", recipe, nil); err == nil {
		t.Fatal("over-limit render was admitted")
	}
}
