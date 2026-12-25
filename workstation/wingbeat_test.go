package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWingbeatInStudioShell(t *testing.T) {
	// GoSX leaves page scripts out of an app that is not built, so name a root with a built page runtime.
	root := t.TempDir()
	for _, dir := range []string{"app", "build"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "build", "bootstrap.js"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOSX_APP_ROOT", root)
	address, client, _ := testApp(t)
	body := getPage(t, client, address+"/studio")
	for _, s := range []string{`aria-controls="wingbeat"`, `id="wb-frame"`, `id="wb-full"`, `id="wb-position"`, `id="wb-input"`, `id="wb-gain"`, `id="wb-record"`, `id="wb-export"`, `id="wb-separate"`, `id="wb-routing"`, `id="wb-lane-apply"`, `id="wb-punch-from"`, `id="wb-route-left"`, `id="wb-route-right"`, `id="wb-audio"`, `id="wb-recovery"`, `id="wb-recover-audio"`, `id="wb-files"`, `src="/wingbeat.js"`, `href="/wingbeat.css"`} {
		if !strings.Contains(body, s) {
			t.Errorf("missing %s", s)
		}
	}
	for _, path := range []string{"/wingbeat.js", "/wingbeat.css"} {
		resp, err := client.Get(address + path)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || err != nil || !strings.Contains(string(data), "wingbeat") {
			t.Fatalf("bad %s: %d %v", path, resp.StatusCode, err)
		}
	}
}

func TestWingbeatProxy(t *testing.T) {
	domain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.RequestURI() {
		case "/api/wingbeat/frame?tick=77":
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("X-Wingbeat-Frame", `{"tick":77}`)
			w.Header().Set("X-Wingbeat-Playing", "true")
			io.WriteString(w, "image")
		case "/api/wingbeat/movie/job":
			w.Header().Set("Content-Type", "video/quicktime")
			w.Header().Set("Content-Disposition", "attachment; filename=wingbeat.mov")
			io.WriteString(w, "movie")
		default:
			t.Error("unexpected backend request", r.URL.RequestURI())
		}
	}))
	defer domain.Close()
	back, err := newBackend(domain.URL)
	if err != nil {
		t.Fatal(err)
	}
	app := studioApp{backend: back}
	frame := httptest.NewRecorder()
	app.serveWingbeat(frame, httptest.NewRequest("GET", "/api/wingbeat/frame?tick=77", nil))
	if frame.Body.String() != "image" || frame.Header().Get("X-Wingbeat-Frame") != `{"tick":77}` || frame.Header().Get("X-Wingbeat-Playing") != "true" {
		t.Fatal(frame)
	}
	movie := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/wingbeat/movie/job", nil)
	req.SetPathValue("id", "job")
	app.serveWingbeat(movie, req)
	if movie.Body.String() != "movie" || movie.Header().Get("Content-Disposition") == "" {
		t.Fatal(movie)
	}
	req = httptest.NewRequest("POST", "/api/wingbeat", strings.NewReader(`{"mode":"export"}`))
	req.Header.Set("Origin", "http://example.invalid")
	req.Header.Set("Content-Type", "application/json")
	forbidden := httptest.NewRecorder()
	app.serveWingbeat(forbidden, req)
	if forbidden.Code != 403 {
		t.Fatal(forbidden)
	}
}
