package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/audioasset"
)

func TestStudioSongPrintAtomicAndReplayable(t *testing.T) {
	s := listeningStudio(t)
	h := s.routes()
	dir := filepath.Dir(s.path)
	wav, err := os.ReadFile(measureTestWAV(t, "voice.wav", 48000, 2, .05, .2, 0))
	if err != nil {
		t.Fatal(err)
	}
	data, err := audioasset.WithRecipe(wav, "foley", map[string]int{"take": 2})
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("audio/prints/%x.wav", sha256.Sum256(data))
	fields := cic24c3Fields(t, h)
	fields["name"], fields["track"], fields["at"] = "foley-part", "foley-audio", "@1.1.1"
	post := func(data []byte) *httptest.ResponseRecorder {
		t.Helper()
		meta, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/arrange/place-audio", bytes.NewReader(data))
		req.Host = "127.0.0.1:1234"
		req.Header.Set("Content-Type", "audio/wav")
		req.Header.Set("X-Cicada-Placement", base64.RawStdEncoding.EncodeToString(meta))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	read := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if r := post(wav); r.Code != 422 {
		t.Fatalf("missing recipe: %d %s", r.Code, r.Body.String())
	}
	fields["track"] = "left"
	if r := post(data); r.Code != 422 {
		t.Fatalf("non-audio destination: %d %s", r.Code, r.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dir, path)); !os.IsNotExist(err) || string(read("main.cicada")) != studioListeningScore {
		t.Fatal("refused placement left files or changed score")
	}
	fields["request_id"], fields["track"] = cic24c1ID(t), "foley-audio"
	if r := post(data); r.Code != 200 || cic24c3Decode(t, r)["outcome"] != "committed" {
		t.Fatalf("keep: %d %s", r.Code, r.Body.String())
	}
	after := read("main.cicada")
	if !strings.Contains(string(after), path) || !bytes.Equal(read(path), data) {
		t.Fatalf("saved bytes or score differ: %s", after)
	}
	if r := post(data); r.Code != 200 || cic24c3Decode(t, r)["replayed"] != true {
		t.Fatalf("repeat: %d %s", r.Code, r.Body.String())
	}
	different, err := audioasset.WithRecipe(wav, "foley", map[string]int{"take": 3})
	if err != nil {
		t.Fatal(err)
	}
	if r := post(different); r.Code < 400 {
		t.Fatalf("same request ID allowed different bytes: %d", r.Code)
	}
	fields["request_id"] = cic24c1ID(t)
	if r := post(different); r.Code != 409 {
		t.Fatalf("stale edit: %d %s", r.Code, r.Body.String())
	}
	if entries, err := os.ReadDir(filepath.Join(dir, "audio", "prints")); err != nil || len(entries) != 1 {
		t.Fatalf("extra files: %v %v", entries, err)
	}
	for _, tc := range []struct {
		action string
		want   []byte
	}{{"undo", []byte(studioListeningScore)}, {"redo", after}} {
		r := cic24c3CallRaw(t, h, "/api/"+tc.action, cic24c3Fields(t, h))
		if r.Code != 200 || !bytes.Equal(read("main.cicada"), tc.want) || !bytes.Equal(read(path), data) {
			t.Fatalf("%s: %d %s", tc.action, r.Code, r.Body.String())
		}
	}
}

func TestSongPrintNoClobber(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	data := []byte("payload")
	name := fmt.Sprintf("audio/prints/%x.wav", sha256.Sum256(data))
	if info, err := installSongPrint(root, name, data); err != nil || info == nil {
		t.Fatalf("publish: %v", err)
	}
	if info, err := installSongPrint(root, name, data); err != nil || info != nil {
		t.Fatalf("reuse: %v", err)
	}
	if err := root.WriteFile(name, []byte("altered"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := installSongPrint(root, name, data); err == nil {
		t.Fatal("accepted altered bytes")
	}
	if got, err := root.ReadFile(name); err != nil || string(got) != "altered" {
		t.Fatal("overwrote an existing asset")
	}
}
