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

func TestVisualGraphExpansionPreservesPinsAndEdits(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	recipe := instrumentpack.GraphRecipe{Version: 1, Declaration: "synth", KeyLow: 60, KeyHigh: 67,
		KeyStep: 5, Velocities: []int{32, 96}, HoldMS: 70, ReleaseMS: 30}
	render := func(note, velocity int) ([]byte, error) {
		wav := testwav.Bytes(48000, 2, 16, recipe.Frames(), 1)
		binary.LittleEndian.PutUint16(wav[44:], uint16(note*128+velocity))
		return wav, nil
	}
	generated, _, err := RenderVisualGraphPack(ctx, dir, "expanded_keys", recipe, render)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := instrumentpack.DecodeManifest(generated)
	if err != nil {
		t.Fatal(err)
	}
	initial.Zones = initial.Zones[:5] // Leave the removed high band unmapped.
	trim := &initial.Zones[1]
	trim.Start, trim.End, trim.LoopStart, trim.LoopEnd, trim.Crossfade, trim.Loop = 80, 4200, 620, 3000, 48, true
	initial.Zones[3].KeyHigh, initial.Zones[3].VelocityLow, initial.Zones[3].VelocityHigh = 65, 72, 122
	first := Zone{Asset: trim.Asset, Root: 69, KeyLow: 69, KeyHigh: 69, VelocityLow: 1, VelocityHigh: 127,
		Layer: 64, Count: 1, Group: 3, Gain: .6, Start: 80, End: 1900, OneShot: true}
	second := first
	second.Group, second.Root, second.KeyLow, second.KeyHigh, second.Start, second.End = 4, 70, 70, 70, 1900, 4200
	imported, err := ImportVisualSample(dir, "Bell.wav", testwav.Bytes(44100, 1, 16, 2048, 1))
	if err != nil {
		t.Fatal(err)
	}
	initial.Assets = append(initial.Assets, imported)
	initial.Zones = append(initial.Zones, first, second, Zone{Asset: imported.ID, Root: 73, KeyLow: 73, KeyHigh: 73,
		VelocityLow: 1, VelocityHigh: 127, Count: 1, Group: 5, Layer: 64, Gain: 1})
	draft, err := json.Marshal(initial)
	if err != nil {
		t.Fatal(err)
	}
	_, oldPath, oldPin, err := SaveVisualMap(dir, draft)
	if err != nil {
		t.Fatal(err)
	}
	files := func() int {
		t.Helper()
		entries, err := os.ReadDir(filepath.Join(dir, visualDir, "samples"))
		if err != nil {
			t.Fatal(err)
		}
		return len(entries)
	}
	before := files()
	low, high := 58, 77
	request := GraphExpansion{KeyLow: &low, KeyHigh: &high, Velocities: []int{80}}
	plan, err := PlanVisualGraphExpansion(dir, draft, request)
	if err != nil || plan.Recordings != 10 || plan.Kept != 7 || len(plan.Splits) != 1 || plan.Splits[0].Before != [2]int{65, 127} || plan.Splits[0].After != [2]int{89, 127} {
		t.Fatalf("incorrect plan: %+v %v", plan, err)
	}
	if !reflect.DeepEqual(plan.LockedKeys, []int{69, 70, 73}) || !reflect.DeepEqual(plan.Skipped, []GraphSkippedLayer{{80, 5}}) || files() != before {
		t.Fatalf("plan should protect manually mapped keys and gaps without writing files: %+v", plan)
	}
	refusal := errors.New("render interrupted")
	calls := 0
	_, _, err = ExpandVisualGraphPack(ctx, dir, draft, request, func(note, velocity int) ([]byte, error) {
		calls++
		if calls == 2 {
			return nil, refusal
		}
		return render(note, velocity)
	})
	if !errors.Is(err, refusal) || files() != before {
		t.Fatalf("interrupted expansion published a recording: %v", err)
	}
	wantSlots := [][2]int{{60, 80}, {58, 32}, {58, 80}, {58, 96}, {72, 32}, {72, 80}, {72, 96}, {77, 32}, {77, 80}, {77, 96}}
	var slots [][2]int
	next, committed, err := ExpandVisualGraphPack(ctx, dir, draft, request, func(note, velocity int) ([]byte, error) {
		slots = append(slots, [2]int{note, velocity})
		return render(note, velocity)
	})
	if err != nil || !reflect.DeepEqual(plan, committed) || !reflect.DeepEqual(slots, wantSlots) {
		t.Fatalf("expansion must render each new slot once: got %v %v", slots, err)
	}
	if _, err := os.Stat(filepath.Join(dir, visualPath(Digest(next)))); !os.IsNotExist(err) {
		t.Fatalf("expansion published the manifest before Save: %v", err)
	}
	m, err := instrumentpack.DecodeManifest(next)
	if err != nil || !reflect.DeepEqual(m.Assets[:plan.Kept], initial.Assets) {
		t.Fatalf("expansion changed existing recordings: %v", err)
	}
	for i, before := range initial.Zones {
		after := m.Zones[i]
		if i == 1 {
			after.VelocityLow, after.GraphBounds = before.VelocityLow, nil
		}
		if !reflect.DeepEqual(before, after) {
			t.Fatalf("expansion lost zone %d edits: %+v -> %+v", i, before, after)
		}
	}
	if m.Recipe.SHA256() != recipe.SHA256() || !reflect.DeepEqual(m.Recipe.Extension.Roots, []int{58, 72, 77}) || !reflect.DeepEqual(m.Recipe.RecordedVelocities(), []int{32, 80, 96}) {
		t.Fatalf("extension moved original roots or changed render inputs: %+v", m.Recipe)
	}
	if old, err := ReadVisualMap(dir, oldPath, oldPin); err != nil || !bytes.Equal(old, draft) {
		t.Fatalf("expansion changed the old pin: %v", err)
	}
	if repeat, repeated, err := ExpandVisualGraphPack(ctx, dir, next, request, nil); err != nil || repeated.Recordings != 0 || !bytes.Equal(repeat, next) {
		t.Fatalf("repeating an applied expansion must return the exact same map: %v", err)
	}
	var archive bytes.Buffer
	if _, err := WriteVisualSoundpack(&archive, dir, next); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	_, path, pin, err := ImportVisualSoundpack(other, bytes.NewReader(archive.Bytes()), int64(archive.Len()))
	if err != nil {
		t.Fatal(err)
	}
	moved, err := ReadVisualMap(other, path, pin)
	if err != nil || !bytes.Equal(moved, next) {
		t.Fatalf("the expansion metadata did not survive ZIP export: %v", err)
	}
	high = 82
	again, expanded, err := ExpandVisualGraphPack(ctx, other, moved, GraphExpansion{KeyHigh: &high, Velocities: []int{109}}, render)
	if err != nil || expanded.Recordings == 0 {
		t.Fatalf("could not expand a reused soundpack: %+v %v", expanded, err)
	}
	newer, err := instrumentpack.DecodeManifest(again)
	if err != nil || !reflect.DeepEqual(newer.Assets[:len(m.Assets)], m.Assets) || !reflect.DeepEqual(newer.Recipe.Extension.Roots, []int{58, 72, 77, 82}) {
		t.Fatalf("a second expansion lost original or off-grid roots: %v", err)
	}
	if _, count, err := RerenderVisualGraphPack(ctx, other, again, "edited synth", render); err != nil || count != len(newer.Assets)-1 {
		t.Fatalf("could not rerender the expanded graph: %d %v", count, err)
	}
}

func TestVisualGraphExpansionRefusesOversizePlan(t *testing.T) {
	dir := t.TempDir()
	recipe := instrumentpack.GraphRecipe{Version: 1, Declaration: "synth", KeyLow: 60, KeyHigh: 60,
		KeyStep: 1, Velocities: []int{64}, HoldMS: 20}
	source, _, err := RenderVisualGraphPack(context.Background(), dir, "keys", recipe, func(note, velocity int) ([]byte, error) {
		return testwav.Bytes(48000, 2, 16, recipe.Frames(), 1), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	low, high := 0, 127
	if _, _, err := ExpandVisualGraphPack(context.Background(), dir, source,
		GraphExpansion{KeyLow: &low, KeyHigh: &high, Velocities: []int{16, 32, 48, 80, 96, 112, 127}}, nil); err == nil {
		t.Fatal("an expansion over the recording cap began rendering")
	}
}

func TestVisualGraphExpansionPlacesExtraRootsWithinPlaybackRatio(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	recipe := instrumentpack.GraphRecipe{Version: 1, Declaration: "synth", KeyLow: 60, KeyHigh: 60,
		KeyStep: 127, Velocities: []int{64}, HoldMS: 20}
	render := func(note, velocity int) ([]byte, error) {
		return testwav.Bytes(48000, 2, 16, recipe.Frames(), 1), nil
	}
	source, _, err := RenderVisualGraphPack(ctx, dir, "keys", recipe, render)
	if err != nil {
		t.Fatal(err)
	}
	low, high := 0, 127
	next, plan, err := ExpandVisualGraphPack(ctx, dir, source, GraphExpansion{KeyLow: &low, KeyHigh: &high}, render)
	if err != nil || plan.Recordings != 5 {
		t.Fatalf("the expansion must add enough roots to cover the range: %+v %v", plan, err)
	}
	m, err := instrumentpack.DecodeManifest(next)
	if err != nil || !reflect.DeepEqual(m.Recipe.Extension.Roots, []int{0, 25, 85, 110, 127}) || m.Zones[0].Root != 60 {
		t.Fatalf("unexpected set of roots after expansion: %v", err)
	}
}
