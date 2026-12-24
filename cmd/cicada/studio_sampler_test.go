package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/edit/editlog"
	"m31labs.dev/cicada/host/audition"
	"m31labs.dev/cicada/host/padsampler"
	"m31labs.dev/cicada/internal/testwav"
)

func samplerStudio(t *testing.T) (*studio, http.Handler) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "main.cicada")
	if err := os.WriteFile(path, []byte(studioListeningScore), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.transport.close)
	return s, s.routes()
}

func samplerSnapshot(t *testing.T, h http.Handler) (string, string, padsampler.Bank, []string) {
	t.Helper()
	w := studioCall(t, h, "/api/sampler", nil)
	var state struct {
		Revision, BankRevision string
		Bank                   padsampler.Bank
		Sounds                 []string
	}
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	return state.Revision, state.BankRevision, state.Bank, state.Sounds
}

func samplerCommandCall(t *testing.T, h http.Handler, c samplerCommand) *httptest.ResponseRecorder {
	t.Helper()
	c.Revision, c.BankRevision, _, _ = samplerSnapshot(t, h)
	return studioCall(t, h, "/api/sampler", c)
}

func TestStudioSamplerEmptyHitsViewAndBankOnlySave(t *testing.T) {
	s, h := samplerStudio(t)
	store, err := s.padStore()
	if err != nil {
		t.Fatal(err)
	}
	checkEmptyView := func() {
		t.Helper()
		bank, before, err := store.Read()
		if err != nil {
			t.Fatal(err)
		}
		w := studioCall(t, h, "/api/sampler", nil)
		var state struct {
			BankRevision string `json:"bankRevision"`
			Bank         struct {
				Performance struct {
					Hits json.RawMessage `json:"hits"`
				} `json:"performance"`
			} `json:"bank"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &state) != nil || string(state.Bank.Performance.Hits) != "[]" || state.BankRevision != padsampler.Revision(bank) {
			t.Fatalf("empty bank view: %d %s", w.Code, w.Body.String())
		}
		_, after, err := store.Read()
		if err != nil || !bytes.Equal(before, after) {
			t.Fatal("reading the bank changed its stored bytes")
		}
	}
	checkEmptyView()
	if w := samplerCommandCall(t, h, samplerCommand{Action: "sample-placement", Placement: "pickup", Count: 4}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	checkEmptyView()
	_, _, _, ids := samplerSnapshot(t, h)
	if w := studioCall(t, h, "/api/sampler/sound/"+ids[0], nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	performance := padsampler.Performance{Frames: 96000, Hits: []padsampler.Hit{{Sound: ids[0], Pad: 1, Velocity: 1, Choke: 1}}}
	if w := samplerCommandCall(t, h, samplerCommand{Action: "resample", Performance: performance, NewName: "pad-print"}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	_, _, bank, _ := samplerSnapshot(t, h)
	if len(bank.Performance.Hits) != 1 || bank.Performance.Hits[0] != performance.Hits[0] {
		t.Fatal("bank-only save did not retain the performance")
	}
	source, err := os.ReadFile(s.path)
	if err != nil || !bytes.Equal(source, []byte(studioListeningScore)) {
		t.Fatal("bank-only save changed the score")
	}
}

func TestStudioSamplerBankOnlyAfterProjectChange(t *testing.T) {
	s, _, part, partPath := printSourcesStudio(t, t.TempDir())
	h := s.routes()
	command := printSamplerCommand(t, s)
	oldSource := command.SourceRevision
	changed := append(append([]byte(nil), part...), []byte("// another editor saved this\r\n")...)
	if err := os.WriteFile(partPath, changed, 0600); err != nil {
		t.Fatal(err)
	}
	// The same stale receipt must still refuse a print placed in the score.
	if w := studioCall(t, h, "/api/sampler", command); w.Code != http.StatusConflict {
		t.Fatalf("stale placement: %d %s", w.Code, w.Body.String())
	}
	w := studioCall(t, h, "/api/sampler?receipt=1", nil)
	var receipt struct {
		SourceRevision string `json:"sourceRevision"`
		Generation     string `json:"generation"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &receipt) != nil || receipt.SourceRevision == "" || receipt.SourceRevision == oldSource || receipt.Generation == "" {
		t.Fatalf("current receipt: %d %s", w.Code, w.Body.String())
	}
	command.Place = false
	command.SourceRevision, command.Generation = receipt.SourceRevision, receipt.Generation
	if w := studioCall(t, h, "/api/sampler", command); w.Code != 200 {
		t.Fatalf("bank-only save: %d %s", w.Code, w.Body.String())
	}
	_, _, bank, _ := samplerSnapshot(t, h)
	if len(bank.Performance.Hits) != 1 || bank.Performance.Hits[0] != command.Performance.Hits[0] {
		t.Fatal("bank-only save lost the captured performance")
	}
	if actual, err := os.ReadFile(partPath); err != nil || !bytes.Equal(actual, changed) {
		t.Fatal("bank-only save changed the arrangement")
	}
}

func TestStudioSamplerPlacementResampleAndAtomicUndo(t *testing.T) {
	s, h := samplerStudio(t)
	w := samplerCommandCall(t, h, samplerCommand{Action: "sample-placement", Placement: "pickup", Count: 4})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	rev, bankRev, b, ids := samplerSnapshot(t, h)
	if len(b.Sources) != 1 || b.Pads[3].End != b.Sources[0].Asset.Frames || b.Pads[4].Source != "" {
		t.Fatal("incorrect placement chops")
	}
	peak := float32(0)
	for _, p := range b.Sources[0].Peaks {
		peak = max(peak, p)
	}
	if peak < .7 {
		t.Fatalf("placement sampler produced silence: peak %f", peak)
	}
	w = studioCall(t, h, "/api/sampler/sound/"+ids[0], nil)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if a, err := padsampler.Decode(w.Body.Bytes()); err != nil || len(a.Left) == 0 {
		t.Fatalf("pad media: %v", err)
	}
	beforeBank, _ := s.padStore()
	_, beforeBytes, _ := beforeBank.Read()
	w = studioCall(t, h, "/api/sampler", samplerCommand{Action: "resample", Revision: rev, BankRevision: bankRev, Performance: padsampler.Performance{Frames: 96000, Hits: []padsampler.Hit{{Sound: ids[0], Pad: 1, Velocity: 1, Choke: 1}}}, NewName: "pad-print", Track: "sampler", At: "@3.1.1", Destination: 16, Place: true})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	source, _ := os.ReadFile(s.path)
	if !bytes.Contains(source, []byte("place pad-print sampler pad-print-clip")) || !bytes.HasPrefix(source, []byte(studioListeningScore[:len(studioListeningScore)-2])) {
		t.Fatal("resample did not preserve score and append a placement")
	}
	p, err := compileStudioSource(s.path, source)
	if err != nil || len(p.Arrange.Placements) != 3 || len(p.Clips) != 1 {
		t.Fatalf("resampled arrangement: %v", err)
	}
	records, _, err := editlog.ReadLog(editlog.Path(s.path))
	if err != nil || len(records) != 1 || len(records[0].Intents) != 1 || !strings.Contains(string(records[0].Intents[0]), `"kind":"placesamplerprint"`) || records[0].Label != "Resample pads into Session" {
		t.Fatalf("edit log: %+v %v", records, err)
	}
	_, _, printed, printIDs := samplerSnapshot(t, h)
	if !printed.Pads[15].BypassEffects || len(printed.Performance.Hits) != 1 || printIDs[15] == "" {
		t.Fatal("print did not become a playable bypassed pad")
	}
	w = studioCall(t, h, "/api/undo", studioEdit{Revision: studioRevision(source)})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	restored, _ := os.ReadFile(s.path)
	_, restoredBank, _ := beforeBank.Read()
	if !bytes.Equal(restored, []byte(studioListeningScore)) || !bytes.Equal(restoredBank, beforeBytes) {
		t.Fatal("Undo did not restore both score and bank")
	}
}

func TestStudioSamplerRejectsStaleInvalidAndUnpreparedEdits(t *testing.T) {
	s, h := samplerStudio(t)
	rev, bankRev, _, _ := samplerSnapshot(t, h)
	for _, c := range []samplerCommand{{Action: "sample-placement", Revision: "old", BankRevision: bankRev, Placement: "bed", Count: 1}, {Action: "effects", Revision: rev, BankRevision: "old", Effects: ptrEffects(padsampler.Clean())}} {
		if w := studioCall(t, h, "/api/sampler", c); w.Code != 409 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if w := samplerCommandCall(t, h, samplerCommand{Action: "resample", Performance: padsampler.Performance{Frames: 4800, Hits: []padsampler.Hit{{Sound: strings.Repeat("a", 64), Pad: 1, Velocity: 1}}}, NewName: "bad", Destination: 16}); w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
	if source, _ := os.ReadFile(s.path); !bytes.Equal(source, []byte(studioListeningScore)) {
		t.Fatal("rejected sampler command changed the score")
	}
	if w := samplerCommandCall(t, h, samplerCommand{Action: "sample-placement", Placement: "missing", Count: 16}); w.Code != 422 {
		t.Fatal(w.Code)
	}
}

func ptrEffects(e padsampler.Effects) *padsampler.Effects { return &e }

func TestSamplerPrintClipCanBeEditedThroughTheClipRoute(t *testing.T) {
	wav := testwav.Bytes(48000, 2, 16, 48000, 1)
	source := []byte("cicada 2\ntrack lead acid {}\nasset printed-audio \"sample.wav\" { sha256 = \"" + fmt.Sprintf("%x", sha256.Sum256(wav)) + "\" format = wav frames = 48000 rate = 48000Hz channels = 2 }\nclip printed printed-audio { start = 0frames end = 48000frames }\npattern head { 1 . 3 . }\nscene main { lead=head }\nsong { main }\n")
	path := studioTestPath(t, string(source))
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "sample.wav"), wav, 0600); err != nil {
		t.Fatal(err)
	}
	handler, err := studioHandler(path)
	if err != nil {
		t.Fatal(err)
	}
	response := studioCall(t, handler, "/api/clip", studioEdit{Revision: studioRevision(source), Action: "clip-settings", Pattern: "printed", ClipSettings: &studioClipSettings{End: 44100, GainDB: -3, FadeIn: 120, FadeOut: 240}})
	updated, _ := os.ReadFile(path)
	if response.Code != http.StatusOK || !bytes.Contains(updated, []byte("end = 44100frames")) || !bytes.Contains(updated, []byte("gain = -3dB")) {
		t.Fatalf("printed clip edit failed: %d %s", response.Code, response.Body.String())
	}
}

func TestStudioSamplerMultipartImportPadEditsAndBankUndo(t *testing.T) {
	s, h := samplerStudio(t)
	rev, bankRev, _, _ := samplerSnapshot(t, h)
	a := audition.Audio{Rate: 48000, Left: make([]float32, 1600), Right: make([]float32, 1600)}
	a.Left[300] = .3
	a.Right[600] = -.2
	wav, _ := padsampler.WAV(a)
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	_ = form.WriteField("revision", rev)
	_ = form.WriteField("bankRevision", bankRev)
	file, _ := form.CreateFormFile("audio", "stereo.wav")
	_, _ = file.Write(wav)
	_ = form.Close()
	r := httptest.NewRequest("POST", "/api/sampler/import", &body)
	r.Host = "127.0.0.1:1234"
	r.Header.Set("Content-Type", form.FormDataContentType())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	_, _, b, _ := samplerSnapshot(t, h)
	p := b.Pads[0]
	p.End = 1601
	if w = samplerCommandCall(t, h, samplerCommand{Action: "pad", Pad: 1, Settings: &p}); w.Code != 422 {
		t.Fatal(w.Code)
	}
	p = b.Pads[0]
	p.Reverse = true
	p.Mode = "gate"
	p.Pitch = -12
	if w = samplerCommandCall(t, h, samplerCommand{Action: "pad", Pad: 1, Settings: &p}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = samplerCommandCall(t, h, samplerCommand{Action: "undo"}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	_, _, restored, _ := samplerSnapshot(t, h)
	if padsampler.Revision(restored) != padsampler.Revision(b) {
		t.Fatal("pad undo changed other settings")
	}
	if source, _ := os.ReadFile(s.path); !bytes.Equal(source, []byte(studioListeningScore)) {
		t.Fatal("pad editing rewrote the score")
	}
}
