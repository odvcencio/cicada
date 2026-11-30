package recording

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/internal/testwav"
)

func TestVisualSoundpackLibraryVersionsAndOfflineCopy(t *testing.T) {
	origin, library, song := t.TempDir(), t.TempDir(), t.TempDir()
	a, err := ImportVisualSample(origin, "Bell C4.wav", testwav.Bytes(44100, 2, 16, 4096, 1))
	if err != nil {
		t.Fatal(err)
	}
	m := NewVisualMap("felt_bell")
	m.Assets = []Asset{a}
	m.Zones = []Zone{{Asset: a.ID, Root: 60, KeyLow: 59, KeyHigh: 61, VelocityLow: 1, VelocityHigh: 127, Layer: 64, Count: 1, Gain: 1}}
	copyVersion := func() ([]byte, string) {
		t.Helper()
		data, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		entry, err := CopyVisualSoundpack(origin, library, data)
		if err != nil || entry.SHA256 != Digest(data) || entry.KeyLow != 59 || entry.KeyHigh != 61 {
			t.Fatal(entry, err)
		}
		return data, entry.SHA256
	}
	first, pin1 := copyVersion()
	path1, err := VisualSoundpackManifest(pin1)
	if err != nil {
		t.Fatal(err)
	}
	oldDate := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(library, path1), oldDate, oldDate); err != nil {
		t.Fatal(err)
	}
	if _, repeated := copyVersion(); repeated != pin1 {
		t.Fatal("identical map acquired a new pin")
	}
	if _, err := CopyVisualSoundpack(library, song, first); err != nil {
		t.Fatal(err)
	}
	m.Zones[0].Gain = .5
	m.Description = "Soft recording"
	_, pin2 := copyVersion()
	browse, err := ListVisualSoundpacks(library)
	entries := browse.Entries
	if err != nil || browse.Unreadable != 0 || len(entries) != 2 || entries[0].SHA256 != pin2 || entries[1].SHA256 != pin1 || entries[1].SavedAt.Unix() != oldDate.Unix() {
		t.Fatal(browse, err)
	}
	if entries[0].DisplayName != "felt bell" || entries[0].Favorite || len(entries[0].Tags) != 0 {
		t.Fatalf("existing libraries must have defaults without metadata: %+v", entries[0])
	}
	name, favorite, tags := "Midnight Bell", true, []string{" Soft ", "soft", "Texture"}
	for _, change := range []VisualLibraryChange{
		{Version: 1, SHA256: pin1, DisplayName: &name},
		{Version: 1, SHA256: pin2, Favorite: &favorite},
		{Version: 1, SHA256: pin1, Tags: &tags},
	} {
		if err := UpdateVisualLibrary(library, change); err != nil {
			t.Fatal(err)
		}
	}
	if err := UpdateVisualLibrary(library, VisualLibraryChange{Version: 1, SHA256: pin1, DisplayName: &name, Favorite: &favorite}); err == nil {
		t.Fatal("combined field edits must be refused")
	}
	removed := true
	if err := UpdateVisualLibrary(library, VisualLibraryChange{Version: 1, SHA256: pin1, Removed: &removed}); err != nil {
		t.Fatal(err)
	}
	if _, err := VisibleVisualSoundpackManifest(library, pin1); !errors.Is(err, ErrVisualLibraryRemoved) {
		t.Fatalf("removed pin was admitted for a library preview or load: %v", err)
	}
	browse, err = ListVisualSoundpacks(library)
	if err != nil || len(browse.Entries) != 1 || len(browse.Removed) != 1 || browse.Entries[0].SHA256 != pin2 || browse.Removed[0].SHA256 != pin1 || browse.Removed[0].RemovedAt == nil {
		t.Fatal(browse, err)
	}
	for _, entry := range []VisualLibraryEntry{browse.Entries[0], browse.Removed[0]} {
		if entry.ID != m.ID || entry.DisplayName != name || !entry.Favorite || len(entry.Tags) != 2 || entry.Tags[0] != "Soft" || entry.Tags[1] != "Texture" {
			t.Fatalf("pack details must stay with both versions: %+v", entry)
		}
	}
	removed = false
	if err := UpdateVisualLibrary(library, VisualLibraryChange{Version: 1, SHA256: pin1, Removed: &removed}); err != nil {
		t.Fatal(err)
	}
	if manifest, err := VisibleVisualSoundpackManifest(library, pin1); err != nil || manifest != path1 {
		t.Fatal(manifest, err)
	}
	if _, err := VisualSoundpackManifest("../escape"); err == nil {
		t.Fatal("library accepted a path as a pin")
	}
	if err := os.RemoveAll(filepath.Join(library, visualDir)); err != nil {
		t.Fatal(err)
	}
	kept, err := ReadVisualMap(song, path1, pin1)
	if err != nil || !bytes.Equal(kept, first) {
		t.Fatal("the song must own the original pinned version", err)
	}
	bank, err := instrumentpack.Load(song, path1, pin1)
	if err != nil || !bank.HasAttackZone(60, 80) {
		t.Fatal("the song must play without the library", err)
	}
}
