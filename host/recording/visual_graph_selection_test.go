package recording

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/internal/testwav"
)

func TestVisualGraphSelectionKeepsMixedSourcesAndSharedRegions(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	recipe := instrumentpack.GraphRecipe{Version: 1, Declaration: "original", KeyLow: 60, KeyHigh: 66,
		KeyStep: 6, Velocities: []int{32, 96}, HoldMS: 80, ReleaseMS: 20}
	var calls [][2]int
	render := func(revision int) GraphSampleRenderer {
		return func(note, velocity int) ([]byte, error) {
			calls = append(calls, [2]int{note, velocity})
			wav := testwav.Bytes(48000, 2, 16, recipe.Frames(), 1)
			binary.LittleEndian.PutUint16(wav[44:], uint16(note*128+velocity+revision))
			return wav, nil
		}
	}
	initial, _, err := RenderVisualGraphPack(ctx, dir, "shared_keys", recipe, render(0))
	if err != nil {
		t.Fatal(err)
	}
	mapFrom := func(source []byte) Manifest {
		t.Helper()
		m, err := instrumentpack.DecodeManifest(source)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := mapFrom(initial)
	loop := &m.Zones[1]
	loop.Start, loop.End, loop.Loop, loop.LoopStart, loop.LoopEnd, loop.Crossfade = 80, 4400, true, 200, 4100, 64
	m.Zones = append(m.Zones, Zone{Asset: loop.Asset, Root: 72, KeyLow: 72, KeyHigh: 72, VelocityLow: 1, VelocityHigh: 127,
		Layer: 64, Count: 1, Gain: 1, Group: 2, Start: 280, End: 3000, OneShot: true})
	imported, err := ImportVisualSample(dir, "Bell.wav", testwav.Bytes(48000, 1, 16, 2000, 1))
	if err != nil {
		t.Fatal(err)
	}
	m.Assets = append(m.Assets, imported)
	m.Zones = append(m.Zones, Zone{Asset: imported.ID, Root: 76, KeyLow: 76, KeyHigh: 76, VelocityLow: 1, VelocityHigh: 127,
		Layer: 64, Count: 1, Gain: 1, Group: 3, End: imported.Frames})
	draft, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	_, beforePath, beforePin, err := SaveVisualMap(dir, draft)
	if err != nil {
		t.Fatal(err)
	}
	calls = nil
	ids := []string{m.Assets[2].ID, m.Assets[1].ID}
	next, count, err := RerenderVisualGraphRecordings(ctx, dir, draft, "brighter", ids, render(1))
	if err != nil || count != 2 || !reflect.DeepEqual(calls, [][2]int{{60, 96}, {66, 32}}) {
		t.Fatalf("expected just the two selected recordings, got %v: %v", calls, err)
	}
	revised := mapFrom(next)
	if !reflect.DeepEqual(revised.Zones, m.Zones) || revised.Config != m.Config ||
		!reflect.DeepEqual(revised.Assets[0], m.Assets[0]) || !reflect.DeepEqual(revised.Assets[3:], m.Assets[3:]) {
		t.Fatal("rerender changed zone edits or unselected assets")
	}
	for _, i := range []int{1, 2} {
		before, after := m.Assets[i], revised.Assets[i]
		if before.ID != after.ID || before.Frames != after.Frames || before.WAVSHA256 == after.WAVSHA256 || after.Generated.RecipeSHA256 != revised.Recipe.SHA256() {
			t.Fatalf("sample %q lost its identity or kept the original audio", before.ID)
		}
	}
	if revised.Recipe.Declaration != "brighter" || !reflect.DeepEqual(revised.Recipe.PreviousDeclarations, map[string]string{recipe.SHA256(): "original"}) {
		t.Fatal("the original graph was not preserved with its remaining recordings")
	}
	if _, err := os.Stat(filepath.Join(dir, visualPath(Digest(next)))); !os.IsNotExist(err) {
		t.Fatalf("selective rerender published a map before Save: %v", err)
	}
	if original, err := ReadVisualMap(dir, beforePath, beforePin); err != nil || !bytes.Equal(original, draft) {
		t.Fatalf("selective rerender changed the earlier version: %v", err)
	}
	if same, count, err := RerenderVisualGraphRecordings(ctx, dir, next, "brighter", ids, nil); err != nil || count != 0 || !bytes.Equal(next, same) {
		t.Fatalf("requesting the same graph and samples should be a no-op: %v", err)
	}
	for _, bad := range [][]string{{}, {imported.ID}, {"missing"}, {ids[0], ids[0]}} {
		if _, _, err := RerenderVisualGraphRecordings(ctx, dir, next, "different", bad, nil); err == nil {
			t.Fatalf("rerender accepted an invalid selection %q", bad)
		}
	}
	third, count, err := RerenderVisualGraphRecordings(ctx, dir, next, "darker", []string{m.Assets[0].ID}, render(2))
	if err != nil || count != 1 {
		t.Fatalf("an additional partial rerender failed: %d %v", count, err)
	}
	mixed := mapFrom(third)
	if len(mixed.Recipe.PreviousDeclarations) != 2 || !reflect.DeepEqual(mixed.Assets[1:], revised.Assets[1:]) {
		t.Fatal("the third graph did not retain both preceding revisions")
	}
	if _, err := instrumentpack.DecodeManifest(bytes.Replace(third, []byte(`"brighter"`), []byte(`"wrong"`), 1)); err == nil || !strings.Contains(err.Error(), "recipe hash") {
		t.Fatalf("incorrect source provenance should be refused: %v", err)
	}
	var zip bytes.Buffer
	if _, err := WriteVisualSoundpack(&zip, dir, third); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	_, path, pin, err := ImportVisualSoundpack(other, bytes.NewReader(zip.Bytes()), int64(zip.Len()))
	if err != nil {
		t.Fatal(err)
	}
	portable, err := ReadVisualMap(other, path, pin)
	if err != nil || !bytes.Equal(portable, third) {
		t.Fatalf("mixed sources must survive in the archive: %v", err)
	}
	calls = nil
	full, count, err := RerenderVisualGraphPack(ctx, other, portable, "original", render(0))
	if err != nil || count != 3 || !reflect.DeepEqual(calls, [][2]int{{60, 32}, {60, 96}, {66, 32}}) {
		t.Fatalf("matching slots should be reused when rerendering an earlier graph: %v %v", calls, err)
	}
	restored := mapFrom(full)
	if !reflect.DeepEqual(restored, m) {
		t.Fatal("rerendering all recordings to an earlier graph failed to recover the original map, PCM, and recipe")
	}
	end := 70
	extended, plan, err := ExpandVisualGraphPack(ctx, other, portable, GraphExpansion{KeyHigh: &end}, render(2))
	if err != nil || plan.Recordings != 2 {
		t.Fatalf("extend a mixed bank: %d %v", plan.Recordings, err)
	}
	grown := mapFrom(extended)
	if !reflect.DeepEqual(grown.Recipe.PreviousDeclarations, mixed.Recipe.PreviousDeclarations) ||
		!reflect.DeepEqual(grown.Assets[:len(mixed.Assets)], mixed.Assets) || grown.Assets[len(mixed.Assets)].Generated.RecipeSHA256 != mixed.Recipe.SHA256() {
		t.Fatal("the expansion failed to render only the new keys with the current graph")
	}
}
