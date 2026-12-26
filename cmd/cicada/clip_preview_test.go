package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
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
	in.Map = "48000:0"
	request(in, 422)
	in.Map, in.FromFrame = "", 48000
	request(in, 422)
	in.SourceRevision = "changed"
	request(in, 409)
	if got, _ := os.ReadFile(score); !bytes.Equal(got, original) {
		t.Fatal("preview changed score")
	}
}

func TestClipPreviewContinuous(t *testing.T) {
	dir, score := clipProject(t)
	const total = 600013
	render := func(name string, args ...string) (clipPreviewDocument, []byte) {
		t.Helper()
		output := filepath.Join(dir, name+".wav")
		var log bytes.Buffer
		var doc clipPreviewDocument
		flags := append([]string{"preview", score, "quiet", "--json", "--map=48000:600013", "-o", output}, args...)
		if code := clipCommand(flags, &log, &log); code != 0 || json.Unmarshal(log.Bytes(), &doc) != nil || !doc.OK {
			t.Fatal(code, log.String())
		}
		b, err := os.ReadFile(output)
		if err != nil || int64(len(b)) != 44+doc.Frames*8 || binary.LittleEndian.Uint32(b[40:]) != uint32(doc.Frames*8) {
			t.Fatal(err, len(b), doc)
		}
		return doc, b
	}
	doc, all := render("full")
	if doc.Frames != total {
		t.Fatal(doc.Frames)
	}
	const from = 441039
	part, slice := render("part", "--from-playback-frame", "441039", "--frames=2017")
	if part.PlaybackFrame != from || part.Frames != 2017 || !bytes.Equal(slice[44:], all[44+8*from:44+8*(from+2017)]) {
		t.Fatal("preview slice", part)
	}
	part, end := render("end", "--frames", "800000", "--from-frame=46500")
	if part.PlaybackFrame != 581263 || part.Frames != total-part.PlaybackFrame || !bytes.Equal(end[44:], all[44+8*part.PlaybackFrame:]) {
		t.Fatal("final slice", part)
	}
	s := studio{path: score}
	in := clipPreviewInput{Clip: "quiet", Revision: doc.Revision, SourceRevision: doc.SourceRevision, Map: "48000:600013"}
	request := func(in clipPreviewInput, want []byte) {
		t.Helper()
		w := httptest.NewRecorder()
		s.clipPreview(w, httptest.NewRequest(http.MethodPost, "/api/clip/preview", bytes.NewReader(mustMarshal(in))))
		if want == nil {
			if w.Code != 422 {
				t.Fatalf("invalid range returned %d", w.Code)
			}
			return
		}
		if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), want) || w.Header().Get("Content-Length") != strconv.Itoa(len(want)) {
			t.Fatalf("HTTP %d, got %d bytes, want %d", w.Code, w.Body.Len(), len(want))
		}
	}
	request(in, all)
	start, count := int64(from), int64(2017)
	in.FromPlaybackFrame, in.Frames = &start, &count
	request(in, slice)
	count = 0
	request(in, nil)
	count = 1
	in.FromFrame = 7
	request(in, nil)
	for _, args := range [][]string{{"--frames", "0"}, {"--frames=-1"}, {"--from-frame=0", "--from-playback-frame=3"}, {"--frames=1", "--frames=2"}, {"--from-playback-frame", "oops"}, {"--output", "other.wav"}} {
		var log bytes.Buffer
		if code := clipCommand(append([]string{"preview", score, "quiet", "-o", filepath.Join(dir, "bad.wav"), "--json"}, args...), &log, &log); code != 2 {
			t.Fatal(args, code, log.String())
		}
	}
	t.Logf("CLI and HTTP matched %d frames and a 2017-frame slice starting at %d", total, from)
}

type clipPreviewStopper struct {
	cancel context.CancelFunc
	bytes.Buffer
}

func (w *clipPreviewStopper) Write(b []byte) (int, error) {
	if w.Len() != 0 {
		w.cancel()
	}
	return w.Buffer.Write(b)
}

func TestClipPreviewRF64Cancellation(t *testing.T) {
	_, score := clipProject(t)
	in := clipPreviewInput{Clip: "quiet", Map: "48000:1073741824"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d, plan := previewClip(ctx, score, in)
	if !d.OK {
		t.Fatal(d.Error)
	}
	defer plan.stream.Close()
	w := &clipPreviewStopper{cancel: cancel}
	err := plan.writeWAV(ctx, &previewSink{dst: w})
	if !errors.Is(err, context.Canceled) || w.Len() != 80+32768 || string(w.Bytes()[:4]) != "RF64" || binary.LittleEndian.Uint64(w.Bytes()[28:]) != 8<<30 || binary.LittleEndian.Uint64(w.Bytes()[36:]) != 1<<30 {
		t.Fatal(err, w.Len())
	}
	t.Logf("RF64 declared %d bytes and stopped at %d", binary.LittleEndian.Uint64(w.Bytes()[28:]), w.Len())
	plan.stream.Tracks[0].Read = func(context.Context, int64, []float32, []float32) error { return io.ErrUnexpectedEOF }
	dst := &previewSink{dst: io.Discard}
	if err := plan.writeWAV(t.Context(), dst); !errors.Is(err, io.ErrUnexpectedEOF) || dst.started {
		t.Fatal("failed preview sent a WAV header", err)
	}
}
