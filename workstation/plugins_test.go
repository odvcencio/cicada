package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"

	"m31labs.dev/cicada/project"
)

func testPluginApp(t *testing.T) (string, *http.Client, func() string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	requests := func() string {
		mu.Lock()
		defer mu.Unlock()
		return strings.Join(seen, "\n")
	}
	audio := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		switch r.URL.Path {
		case "/api/workspace":
			_ = json.NewEncoder(w).Encode(workspace{
				Revision:       "rev-1",
				SourceRevision: "src-1",
				Filename:       "main.cicada",
				Source:         "cicada 2\ntrack bass fm_bass {}\n",
				Valid:          true,
				Project: &project.Project{
					Edition:    2,
					Title:      "Plugin Test",
					TempoMilli: 120000,
					Key:        project.Key{Scale: "minor"},
					Tracks:     []project.Track{{ID: "bass", Kind: "fm_bass"}},
				},
			})
		case "/api/mixer":
			_ = json.NewEncoder(w).Encode(mixerState{
				Revision: "rev-1",
				Edition:  2,
				Tracks:   []mixerStrip{{Name: "bass", ID: "bass", SourceKind: "fm_bass"}},
			})
		case "/api/transport":
			_ = json.NewEncoder(w).Encode(transport{Bar: 1, Step: 1})
		case "/api/plugins":
			_, _ = io.WriteString(w, `{"plugins":[{"name":"effect","path":"/tmp/effect.clap","sha256":"abc","size":42}],"worker_available":true,"frozen_tracks":{},"live_slots":{}}`)
		case "/api/plugins/inspect":
			_, _ = io.WriteString(w, `{"plugin":"/tmp/effect.clap","plugin_id":"dev.cicada.effect","parameters":[{"id":0,"name":"Gain","min":0,"max":4,"default":1,"value":1}]}`)
		case "/api/plugins/preview":
			_, _ = io.WriteString(w, `{"live_slots":{"bass":{"track":"bass","mode":"effect","active":true}}}`)
		case "/api/plugins/freeze":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			requestID, _ := req["request_id"].(string)
			_, _ = io.WriteString(w, `{"request_id":"`+requestID+`","outcome":"committed","score_written":true,"revision":"rev-2","freeze":{"source_track":"bass","frozen_track":"bass_frozen"}}`)
		case "/api/plugins/unfreeze":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			requestID, _ := req["request_id"].(string)
			_, _ = io.WriteString(w, `{"request_id":"`+requestID+`","outcome":"committed","score_written":true,"revision":"rev-3","unfreeze":{"source_track":"bass"}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"not found","code":"not_found"}`)
		}
	}))
	t.Cleanup(audio.Close)
	b, err := newBackend(audio.URL)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := newApp(b)
	if err != nil {
		t.Fatal(err)
	}
	app := httptest.NewServer(handler)
	t.Cleanup(app.Close)
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return app.URL, client, requests
}

func TestPluginProxyRoutesAndCSRF(t *testing.T) {
	address, client, seen := testPluginApp(t)
	csrf := tokenFromPage(t, getPage(t, client, address+"/studio?dock=device&deviceTrack=bass"))

	// GET /api/plugins proxies through to backend with query string.
	resp, err := client.Get(address + "/api/plugins?dir=/tmp")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"worker_available":true`) {
		t.Fatalf("GET /api/plugins: %d %s", resp.StatusCode, body)
	}

	postJSON := func(path, payload, token, origin string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, address+path, bytes.NewBufferString(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		if token != "" {
			req.Header.Set("X-CSRF-Token", token)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		return res
	}

	// Missing CSRF token must be rejected.
	if res := postJSON("/api/plugins/inspect", `{"plugin":"/tmp/effect.clap"}`, "", address); res.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF token, got %d", res.StatusCode)
	}
	// Foreign origin must be rejected.
	if res := postJSON("/api/plugins/inspect", `{"plugin":"/tmp/effect.clap"}`, csrf, "http://evil.example"); res.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for foreign origin, got %d", res.StatusCode)
	}

	// Valid POSTs proxy cleanly.
	for _, tc := range []struct {
		path string
		body string
		want string
	}{
		{"/api/plugins/inspect", `{"plugin":"/tmp/effect.clap"}`, `"Gain"`},
		{"/api/plugins/preview", `{"action":"enable","track":"bass","plugin":"/tmp/effect.clap"}`, `"bass"`},
		{"/api/plugins/freeze", `{"revision":"rev-1","source_revision":"src-1","generation":"0","track":"bass","plugin":"/tmp/effect.clap","write":true}`, `"bass_frozen"`},
		{"/api/plugins/unfreeze", `{"revision":"rev-2","source_revision":"src-2","generation":"1","track":"bass","write":true}`, `"score_written":true`},
	} {
		res := postJSON(tc.path, tc.body, csrf, address)
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusOK || !strings.Contains(string(data), tc.want) {
			t.Fatalf("POST %s: status=%d body=%s", tc.path, res.StatusCode, data)
		}
	}

	joined := seen()
	if !strings.Contains(joined, "GET /api/plugins?dir=/tmp") || !strings.Contains(joined, "POST /api/plugins/freeze") {
		t.Fatalf("unexpected backend calls:\n%s", joined)
	}
}

func TestDeviceDockRendersCLAPPluginsRack(t *testing.T) {
	address, client, _ := testPluginApp(t)
	page := getPage(t, client, address+"/studio?dock=device&deviceTrack=bass")
	title := "CLAP and VST3 plugins"
	if runtime.GOOS == "darwin" {
		title = "CLAP, VST3 and Audio Units"
	}
	for _, want := range []string{
		title,
		`data-clap-field="class"`,
		`data-plugin-chain`,
		`data-plugin-lane`, `data-lane-plot`, `data-clap-action="lane-apply"`, `data-clap-action="lane-clear"`,
		`data-clap-action="save-preset"`,
		`data-clap-action="load-preset"`,
		`data-clap-field="insert"`,
		`data-clap-action="add-insert"`,
		`data-clap-action="bypass-insert"`,
		`data-clap-action="earlier"`,
		`data-clap-action="remove-insert"`,
		`data-clap-rack`,
		`data-clap-track="bass"`,
		`data-clap-revision="rev-1"`,
		`data-clap-field="plugin"`,
		`data-clap-field="mode"`,
		`data-clap-action="toggle-live"`,
		`data-clap-action="freeze"`,
		`data-clap-action="unfreeze"`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("device dock missing %q in HTML", want)
		}
	}
}
