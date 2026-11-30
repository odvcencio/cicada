package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/internal/testwav"
)

func TestStudioSoundpackUsageAndTrackUpgrade(t *testing.T) {
	t.Setenv("CICADA_STATE_DIR", t.TempDir())
	t.Setenv("CICADA_AUDIO_SETTINGS_DIR", "")
	root := t.TempDir()
	path := filepath.Join(root, "live.cicada")
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	old := studioTestSoundpack(t, root, "bell-a", 4096, 60, 67)
	newer := studioTestSoundpack(t, root, "bell-b", 8192, 60, 67)
	bad := studioTestSoundpack(t, root, "bell-c", 4096, 65, 67)
	oldPath, _ := recording.VisualSoundpackManifest(old.SHA256)
	dir, err := studioSoundpackLibraryDir()
	if err != nil {
		t.Fatal(err)
	}
	date := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(dir, oldPath), date, date); err != nil {
		t.Fatal(err)
	}
	removed := true
	if err := recording.UpdateVisualLibrary(dir, recording.VisualLibraryChange{Version: 1, SHA256: old.SHA256, Removed: &removed}); err != nil {
		t.Fatal(err)
	}
	if _, err := recording.CopyVisualSoundpack(dir, root, mustReadSoundpackMap(t, dir, oldPath, old.SHA256)); err != nil {
		t.Fatal(err)
	}
	declaration := fmt.Sprintf("sampler bell { pack = %q sha256 = %q root = c4 voices = 5 release = 240ms }\n", oldPath, old.SHA256)
	source := []byte("cicada 2\ntitle \"Loose Bells\"\ntempo 120\n" + declaration +
		"preset mellow { instrument=bell voices=3 }\ntrack lead bell { level=-18dB }\ntrack bed mellow {}\n" +
		"pattern phrase performance length=3840ticks { note 60 at=283ticks length=1000ticks velocity=90; }\n" +
		"arrange { place first lead phrase { at=0ticks length=3840ticks } place second bed phrase { at=3840ticks length=3840ticks } }\n")
	write(path, source)
	closed := filepath.Join(t.TempDir(), "closed.cicada")
	write(closed, []byte("cicada 2\ntitle \"Closed Kit\"\ntempo 120\n"+declaration+"kit hits { sd = bell.c4 }\ntrack drums hits {}\n"+
		"pattern beat drums steps=4 { sd: x... }\nscene main { drums = beat }\nsong { main }\n"))
	if _, err := scanSoundpackSong(closed, false, old.SHA256); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "missing.cicada")
	for _, song := range []string{path, closed, missing, path} {
		if err := rememberSoundpackSong(song); err != nil {
			t.Fatal(err)
		}
	}
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.shutdown() })
	handler := s.routes()
	usage := func(pin string) soundpackUsage {
		t.Helper()
		r := studioCall(t, handler, "/api/soundpack-library/usage?sha256="+pin, nil)
		var usage soundpackUsage
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &usage) != nil {
			t.Fatalf("usage: %d %s", r.Code, r.Body)
		}
		return usage
	}
	if u := usage(old.SHA256); u.Version != 1 || u.Checked != 2 || u.Unavailable != 1 || len(u.Songs) != 2 ||
		!u.Songs[0].Current || len(u.Songs[0].Tracks) != 2 || u.Songs[0].Tracks[1].Updateable ||
		len(u.Songs[1].Tracks) != 1 || u.Songs[1].Tracks[0].ID != "drums" || len(u.Newer) != 2 {
		t.Fatalf("saved usage: %+v", u)
	}
	request := soundpackUpgradeRequest{Version: 1, Action: "current", Track: "lead", FromSHA256: old.SHA256,
		SHA256: newer.SHA256, Revision: studioRevision(source), SourceRevision: studioProjectReceipt(t, path)}
	hear := func() []byte {
		t.Helper()
		r := studioCall(t, handler, "/api/soundpack-library/audition", request)
		if r.Code != 200 {
			t.Fatalf("audition: %d %s", r.Code, r.Body)
		}
		if r.Header().Get("X-Cicada-Audition") != "Solo pattern phrase" || !bytes.HasPrefix(r.Body.Bytes(), []byte("RIFF")) {
			t.Fatal("audition did not play the track's pattern")
		}
		return r.Body.Bytes()
	}
	currentWAV := hear()
	request.Action = "newer"
	if wav := hear(); bytes.Equal(wav, currentWAV) {
		t.Fatal("auditions should play different recordings of the same notes")
	}
	request.SHA256 = bad.SHA256
	if r := studioCall(t, handler, "/api/soundpack-library/audition", request); r.Code != 422 || !strings.Contains(r.Body.String(), "outside every zone") {
		t.Fatalf("incompatible audition: %d %s", r.Code, r.Body)
	}
	request.Action = "apply"
	if r := studioCall(t, handler, "/api/soundpack-library/upgrade", request); r.Code != 422 {
		t.Fatalf("incompatible update: %d %s", r.Code, r.Body)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(source, got) {
		t.Fatalf("audition or refusal rewrote the score: %v\n%s", err, got)
	}
	request.SHA256 = newer.SHA256
	if r := studioCall(t, handler, "/api/soundpack-library/upgrade", request); r.Code != 200 {
		t.Fatalf("track upgrade: %d %s", r.Code, r.Body)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(got, []byte(declaration)) || bytes.Count(got, []byte("voices = 5 release = 240ms")) != 2 ||
		!bytes.Contains(got, []byte("track lead lead_sampler { level=-18dB }")) || !bytes.Contains(got, []byte("track bed mellow {}")) {
		t.Fatalf("track upgrade lost the original declaration or settings: %v\n%s", err, got)
	}
	if u := usage(newer.SHA256); len(u.Songs) != 1 || len(u.Songs[0].Tracks) != 1 || u.Songs[0].Tracks[0].ID != "lead" {
		t.Fatalf("upgraded usage: %+v", u)
	}
	if u := usage(old.SHA256); len(u.Songs) != 2 || len(u.Songs[0].Tracks) != 1 || u.Songs[0].Tracks[0].ID != "bed" {
		t.Fatalf("original usage: %+v", u)
	}
	if r := studioCall(t, handler, "/api/soundpack-library/upgrade", request); r.Code != 409 {
		t.Fatalf("stale upgrade: %d %s", r.Code, r.Body)
	}
	if r := studioCall(t, handler, "/api/undo", studioEdit{Revision: studioRevision(got), SourceRevision: studioProjectReceipt(t, path)}); r.Code != 200 {
		t.Fatalf("undo upgrade: %d %s", r.Code, r.Body)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(source, got) {
		t.Fatalf("Undo did not restore the original shared sampler: %v\n%s", err, got)
	}
}

func studioTestSoundpack(t *testing.T, root, label string, frames, low, high int) recording.VisualLibraryEntry {
	t.Helper()
	asset, err := recording.ImportVisualSample(root, label+".wav", testwav.Bytes(48000, 1, 16, frames, 1))
	if err != nil {
		t.Fatal(err)
	}
	pack := recording.NewVisualMap("bell")
	pack.Assets = []recording.Asset{asset}
	pack.Zones = []recording.Zone{{Asset: asset.ID, Root: low, KeyLow: low, KeyHigh: high, VelocityLow: 1, VelocityHigh: 127, Layer: 64, Count: 1, Gain: 1}}
	source, err := json.Marshal(pack)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := saveLibrarySoundpack(root, source)
	if err != nil {
		t.Fatal(err)
	}
	return entry
}

func mustReadSoundpackMap(t *testing.T, dir, manifest, pin string) []byte {
	t.Helper()
	data, err := recording.ReadVisualMap(dir, manifest, pin)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
