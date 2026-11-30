package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"m31labs.dev/cicada/host/recording"
)

func TestStudioSoundpackFullMixAndBatchUndo(t *testing.T) {
	t.Setenv("CICADA_STATE_DIR", t.TempDir())
	t.Setenv("CICADA_AUDIO_SETTINGS_DIR", "")
	root := t.TempDir()
	old := studioTestSoundpack(t, root, "bell-a", 4096, 60, 67)
	newer := studioTestSoundpack(t, root, "bell-b", 8192, 60, 67)
	bad := studioTestSoundpack(t, root, "bell-c", 4096, 60, 61)
	oldPath, _ := recording.VisualSoundpackManifest(old.SHA256)
	lib, err := studioSoundpackLibraryDir()
	if err != nil {
		t.Fatal(err)
	}
	earlier := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(lib, oldPath), earlier, earlier); err != nil {
		t.Fatal(err)
	}
	if _, err := recording.CopyVisualSoundpack(lib, root, mustReadSoundpackMap(t, lib, oldPath, old.SHA256)); err != nil {
		t.Fatal(err)
	}
	declaration := fmt.Sprintf("sampler bell { pack = %q sha256 = %q root = c4 voices = 5 release = 240ms }\n", oldPath, old.SHA256)
	source := []byte("cicada 2\ntitle \"Mix Versions\"\ntempo 120\n" + declaration + `arrange {
  tempo @2.1.1 96
  place keys-intro keys keys-a { at=0ticks length=3840ticks }
  place keys-match keys keys-a { at=3840ticks length=3840ticks }
  place pad-match pad pad-b { at=3840ticks length=3840ticks }
  place bed-match bed bed-c { at=3840ticks length=3840ticks }
}
`)
	tracks := []byte(`track keys bell { level=-15dB pan=-0.25 }
track pad bell { level=-19dB pan=0.5 }
track bed bell { level=-27dB }
pattern keys-a performance length=3840ticks { note 60 at=960ticks length=960ticks velocity=98; }
pattern pad-b performance length=3840ticks { note 64 at=1440ticks length=1200ticks velocity=80; }
pattern bed-c performance length=3840ticks { note 67 at=0ticks length=480ticks velocity=86; }
`)
	path := filepath.Join(root, "main.cicada")
	parts := filepath.Join(root, "tracks.cicada")
	for file, data := range map[string][]byte{
		path: source, parts: tracks,
		filepath.Join(root, "cicada.mod"): []byte("project mix-versions\ncicada 2\nentry \"main.cicada\"\nsource \"tracks.cicada\"\n"),
	} {
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.shutdown() })
	handler := s.routes()
	request := soundpackUpgradeRequest{Version: 1, Action: "current", Tracks: []string{"pad", "keys"}, Mode: "mix",
		FromSHA256: old.SHA256, SHA256: newer.SHA256, Revision: studioRevision(source), SourceRevision: studioProjectReceipt(t, path)}
	hear := func() []byte {
		t.Helper()
		r := studioCall(t, handler, "/api/soundpack-library/audition", request)
		if r.Code != 200 {
			t.Fatalf("mix audition: %d %s", r.Code, r.Body)
		}
		if label := r.Header().Get("X-Cicada-Audition"); label != "Full mix, bar 2" {
			t.Fatalf("autoselected passage: %q", label)
		}
		return r.Body.Bytes()
	}
	current := hear()
	request.Action = "newer"
	preview := hear()
	const firstTenth = 4800 * 8
	if len(current) != 44+120000*8 || len(preview) != len(current) || bytes.Equal(current, preview) {
		t.Fatal("both previews must share the 96 BPM bar and play different selected samplers")
	}
	unchanged := current[44 : 44+firstTenth]
	if !bytes.Equal(unchanged, preview[44:44+firstTenth]) || bytes.Equal(unchanged, make([]byte, firstTenth)) {
		t.Fatal("the unselected backing track must be audible and identical before the selected notes")
	}
	if binary.LittleEndian.Uint16(preview[20:]) != 3 {
		t.Fatal("mix audition must preserve the float PCM")
	}
	request.SHA256 = bad.SHA256
	if r := studioCall(t, handler, "/api/soundpack-library/audition", request); r.Code != 422 || !strings.Contains(r.Body.String(), "on track pad") {
		t.Fatalf("incompatible batch audition: %d %s", r.Code, r.Body)
	}
	request.Action = "apply"
	if r := studioCall(t, handler, "/api/soundpack-library/upgrade", request); r.Code != 422 {
		t.Fatalf("incompatible batch update: %d %s", r.Code, r.Body)
	}
	if !bytes.Equal(read(path), source) || !bytes.Equal(read(parts), tracks) {
		t.Fatal("mix auditions and a refused batch must preserve all saved score files")
	}
	request.SHA256 = newer.SHA256
	if r := studioCall(t, handler, "/api/soundpack-library/upgrade", request); r.Code != 200 {
		t.Fatalf("batch update: %d %s", r.Code, r.Body)
	}
	saved, voices := read(path), read(parts)
	if !bytes.Contains(saved, []byte(declaration)) || bytes.Count(saved, []byte("voices = 5 release = 240ms")) != 2 ||
		!bytes.Contains(voices, []byte("track keys keys_sampler { level=-15dB pan=-0.25 }")) ||
		!bytes.Contains(voices, []byte("track pad keys_sampler { level=-19dB pan=0.5 }")) ||
		!bytes.Contains(voices, []byte("track bed bell { level=-27dB }")) {
		t.Fatalf("the selected tracks must share one new declaration\n%s\n%s", saved, voices)
	}
	p, err := compileStudioSource(path, saved)
	if err != nil {
		t.Fatal(err)
	}
	passage, err := chooseSoundpackMixPassage(p, map[string]bool{"keys": true, "pad": true}, 2)
	if err != nil {
		t.Fatal(err)
	}
	audio, err := renderSoundpackMix(t.Context(), p, root, passage)
	if err != nil {
		t.Fatal(err)
	}
	result := httptest.NewRecorder()
	if err := writeStudioAudioWAV(result, audio); err != nil || !bytes.Equal(result.Body.Bytes(), preview) {
		t.Fatalf("version B must match the actual committed mix: %v", err)
	}
	if r := studioCall(t, handler, "/api/undo", studioEdit{Revision: studioRevision(saved), SourceRevision: studioProjectReceipt(t, path)}); r.Code != 200 {
		t.Fatalf("undo batch: %d %s", r.Code, r.Body)
	}
	if !bytes.Equal(read(path), source) || !bytes.Equal(read(parts), tracks) {
		t.Fatal("one Undo must restore both source files byte for byte")
	}
}
