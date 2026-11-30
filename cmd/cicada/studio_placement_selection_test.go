package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/host/recording"
)

func TestStudioPlacementSelectionIsAtomicAcrossAudioAndPatterns(t *testing.T) {
	isolateState(t)
	root := t.TempDir()
	audio := recording.EncodeWAV(make([]float32, 48000), 48000)
	source := fmt.Sprintf(`track beat drums {}
track bass acid {}
track vox audio {}
asset demo "demo.wav" { sha256="%x" format=wav frames=48000 rate=48000Hz channels=1 }
clip voice demo { start=0frames end=48000frames gain=-3dB fade_in=240frames }
pattern pulse { c2 . g2 . }
pattern drumline drums { bd: x... }
`, sha256.Sum256(audio))
	arrange := `arrange {
  // The first bass clip keeps its original timing comment.
  place bass-first bass pulse { at=480ticks length=2880ticks phase=song } // phrase starts late
  place bass-second bass pulse { at=3360ticks length=480ticks }
  place drums beat drumline { at=0ticks length=3840ticks }
  place voice-late vox voice { at=125ticks length=4000ticks }
  place bass-hold bass pulse { at=9600ticks length=1920ticks }
  marker bass-first-2 { at=@2.1.1 }
}
`
	path := filepath.Join(root, "main.cicada")
	arrangementPath := filepath.Join(root, "arrange.cicada")
	for name, content := range map[string][]byte{
		"main.cicada": []byte(source), "arrange.cicada": []byte(arrange), "demo.wav": audio,
		"cicada.mod": []byte("project selection\ncicada 2\nentry \"main.cicada\"\nsource \"arrange.cicada\"\n"),
	} {
		if err := os.WriteFile(filepath.Join(root, name), content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	studio, err := studioHandler(path)
	if err != nil {
		t.Fatal(err)
	}
	read := func(file string) []byte {
		t.Helper()
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	intent := &edit.EditPlacementSelection{Placements: []string{"voice-late", "bass-first", "drums", "bass-second"}, Action: "duplicate"}
	revision := studioRevision([]byte(source))
	originalReceipt := studioProjectReceipt(t, path)
	change := func(receipt string, status int) []byte {
		t.Helper()
		env := edit.Envelope{Version: edit.EnvelopeVersion, Revision: revision, Intents: []edit.Intent{intent}}
		data, err := json.Marshal(env)
		if err != nil {
			t.Fatal(err)
		}
		response := studioCallRaw(t, studio, "/api/intents", string(data), receipt)
		if response.Code != status {
			t.Fatalf("%s at %q: %d %s", intent.Action, intent.At, response.Code, response.Body)
		}
		return response.Body.Bytes()
	}
	intent.At = "9600ticks"
	if body := change(originalReceipt, http.StatusUnprocessableEntity); !bytes.Contains(body, []byte("overlapping step patterns on track bass")) {
		t.Fatalf("missing overlap reason: %s", body)
	}
	intent.At = "9ticks"
	change(originalReceipt, http.StatusUnprocessableEntity)
	if string(read(arrangementPath)) != arrange {
		t.Fatal("a rejected selection wrote part of the arrangement")
	}
	intent.At = ""
	change("", http.StatusConflict)
	var result struct {
		Placements []string `json:"placements"`
	}
	if err := json.Unmarshal(change(originalReceipt, http.StatusOK), &result); err != nil ||
		!slices.Equal(result.Placements, []string{"bass-first-3", "bass-second-2", "drums-2", "voice-late-2"}) {
		t.Fatalf("copy result %+v: %v", result, err)
	}
	copied := read(arrangementPath)
	for _, want := range []string{
		"place bass-first-3 bass pulse { at=4800ticks length=2880ticks phase=song }",
		"place bass-second-2 bass pulse { at=7680ticks length=480ticks }",
		"place drums-2 beat drumline { at=4320ticks length=3840ticks }",
		"place voice-late-2 vox voice { at=4445ticks length=4000ticks }",
		strings.TrimSuffix(arrange, "}\n"),
	} {
		if !bytes.Contains(copied, []byte(want)) {
			t.Fatalf("missing %q after copying:\n%s", want, copied)
		}
	}
	change(originalReceipt, http.StatusConflict)
	history := func(kind string) {
		t.Helper()
		if response := studioCall(t, studio, "/api/"+kind, studioEdit{Revision: revision, SourceRevision: studioProjectReceipt(t, path)}); response.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", kind, response.Code, response.Body)
		}
	}
	history("undo")
	if string(read(arrangementPath)) != arrange {
		t.Fatal("one Undo did not restore the entire original arrangement")
	}
	history("redo")
	if !bytes.Equal(read(arrangementPath), copied) {
		t.Fatal("Redo did not restore the copied clips")
	}
	history("undo")
	intent.Action, intent.At = "move", "240ticks"
	change(studioProjectReceipt(t, path), http.StatusOK)
	moved := read(arrangementPath)
	for _, want := range []string{"at=720ticks length=2880ticks phase=song", "at=3600ticks length=480ticks", "at=365ticks length=4000ticks"} {
		if !bytes.Contains(moved, []byte(want)) {
			t.Fatalf("missing %q after moving:\n%s", want, moved)
		}
	}
	history("undo")
	if string(read(arrangementPath)) != arrange || string(read(path)) != source || !bytes.Equal(read(filepath.Join(root, "demo.wav")), audio) {
		t.Fatal("one Undo did not restore the arrangement, or an unrelated source changed")
	}
}
