package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestClipPreview(t *testing.T) {
	dir, score := clipProject(t)
	original, _ := os.ReadFile(score)
	out := filepath.Join(dir, "draft.wav")
	var stdout bytes.Buffer
	args := []string{"preview", score, "quiet", "--map", "12000:15000,48000:60000", "--from-frame", "12000", "-o", out, "--json"}
	if code := clipCommand(args, &stdout, &stdout); code != 0 {
		t.Fatal(code, stdout.String())
	}
	var doc clipPreviewDocument
	if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil || !doc.OK || doc.Schema != clipPreviewSchema || doc.PlaybackFrame != 15000 || doc.Frames != 45000 || doc.Rate != 48000 {
		t.Fatal(err, doc)
	}
	want, err := os.ReadFile(out)
	if err != nil || len(want) != 45000*8+44 || !bytes.HasPrefix(want, []byte("RIFF")) {
		t.Fatal(err, len(want))
	}
	stdout.Reset()
	var refusal clipPreviewDocument
	if code := clipCommand(args, &stdout, &stdout); code != 1 || json.Unmarshal(stdout.Bytes(), &refusal) != nil || refusal.OK || refusal.Error == nil || refusal.Error.Code != "output" {
		t.Fatal(code, stdout.String())
	}
	if got, _ := os.ReadFile(out); !bytes.Equal(got, want) {
		t.Fatal("preview replaced existing audio")
	}
	s := studio{path: score}
	request := func(in clipPreviewInput, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		s.clipPreview(w, httptest.NewRequest(http.MethodPost, "/api/clip/preview", bytes.NewReader(mustMarshal(in))))
		if w.Code != want {
			t.Fatalf("status %d: %.160s", w.Code, w.Body.String())
		}
		return w
	}
	in := clipPreviewInput{Clip: "quiet", Map: "12000:15000,48000:60000", FromFrame: 12000}
	request(in, 400)
	in.Revision, in.SourceRevision = doc.Revision, doc.SourceRevision
	if w := request(in, 200); w.Header().Get("Content-Type") != "audio/wav" || w.Header().Get("Cache-Control") != "no-store" || !bytes.Equal(w.Body.Bytes(), want) {
		t.Fatal("Studio and CLI disagree")
	}
	in.Map = "off"
	if w := request(in, 200); w.Body.Len() != 36000*8+44 {
		t.Fatal("original length", w.Body.Len())
	}
	in.Map = "48000:1"
	request(in, 422)
	in.Map, in.FromFrame = "", 48000
	request(in, 422)
	in.SourceRevision = "changed"
	request(in, 409)
	if got, _ := os.ReadFile(score); !bytes.Equal(got, original) {
		t.Fatal("preview changed score")
	}
}
