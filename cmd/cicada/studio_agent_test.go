package main

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const agentSong = `cicada 2
title "Agent session"
tempo 120
track bass acid { cutoff = 620Hz }
pattern riff { a1 . c2 . e2 . a1 . }
scene main { bass = riff }
scene rest { bass = stop }
song { main*8 rest*2 }
`

func agentProject(t *testing.T) {
	t.Helper()
	isolateState(t)
	root := t.TempDir()
	for name, body := range map[string]string{"cicada.mod": "project demo\ncicada 2\nentry \"mix.cicada\"\n", "mix.cicada": agentSong} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	startMCPIn(t, root, false)
}

// Use both production layers. A direct httptest server on domainRoutes alone
// would miss a bridge which only works with --service.
func openAgentProject(t *testing.T) (*studio, func()) {
	t.Helper()
	s, err := newStudio("mix.cicada")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.shutdown() })
	if err := s.transport.initializeAudio("null"); err != nil {
		t.Fatal(err)
	}
	domain := s.domainRoutes()
	child, _, err := privateStudioService(withBrowserChildIdentity(domain))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(nil)
	t.Cleanup(server.Close)
	agent, cleanup, err := serveStudioAgent(s.path, server.Listener.Addr(), child, domain)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	server.Config.Handler = agent
	server.Start()
	return s, cleanup
}

func TestMCPStudioDiscoverAndEdit(t *testing.T) {
	agentProject(t)
	s, cleanup := openAgentProject(t)
	status, failed := mcpDocument(t, "studio_status", "{}")
	if failed || status["title"] != "Agent session" || status["url"] != nil || status["generation"] != "0" {
		t.Fatal(status)
	}
	explicit, failed := mcpDocument(t, "studio_status", `{"score":"mix.cicada"}`)
	if failed || explicit["revision"] != status["revision"] {
		t.Fatal(explicit)
	}
	if health, bad := mcpDocument(t, "studio_health", "{}"); bad || health["schema"] != studioHealthSchema {
		t.Fatal(health)
	}
	request := map[string]any{"revision": status["revision"], "source_revision": status["source_revision"], "intents": []any{map[string]any{"kind": "setparam", "entity": "param:bass.level", "value": "-5dB"}}}
	preview, failed := mcpDocument(t, "studio_propose", string(mustMarshal(request)))
	if failed || preview["generation"] != "0" || preview["ok"] != true || !strings.Contains(preview["diff"].(string), "-5dB") {
		t.Fatal(preview)
	}
	if data, err := os.ReadFile(s.path); err != nil || string(data) != agentSong {
		t.Fatalf("preview changed song: %s %v", data, err)
	}
	request["generation"] = preview["generation"]
	request["request_id"] = cic24c1ID(t)
	applied, failed := mcpDocument(t, "studio_apply", string(mustMarshal(request)))
	if failed || applied["outcome"] != "committed" || applied["generation_after"] != "1" {
		t.Fatal(applied)
	}
	replay, failed := mcpDocument(t, "studio_apply", string(mustMarshal(request)))
	if failed || replay["replayed"] != true {
		t.Fatal(replay)
	}
	request["request_id"] = cic24c1ID(t)
	if stale, failed := mcpDocument(t, "studio_apply", string(mustMarshal(request))); !failed || stale["outcome"] != "refused" || documentError(stale) != "revision_mismatch" {
		t.Fatal(stale)
	}
	if data, err := os.ReadFile(s.path); err != nil || !strings.Contains(string(data), "-5dB") {
		t.Fatalf("committed score: %s %v", data, err)
	}
	_, second := openAgentProject(t)
	if doc, bad := mcpDocument(t, "studio_status", "{}"); !bad || documentError(doc) != "multiple_studios" {
		t.Fatal(doc)
	}
	second()
	if doc, bad := mcpDocument(t, "studio_status", "{}"); bad || doc["revision"] != applied["revision_after"] {
		t.Fatal(doc)
	}
	cleanup()
	if doc, bad := mcpDocument(t, "studio_status", "{}"); !bad || documentError(doc) != "studio_unreachable" {
		t.Fatal(doc)
	}
}

func TestMCPStudioConnectionScope(t *testing.T) {
	agentProject(t)
	openAgentProject(t)
	c, _, err := (studioTarget{}).connect()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := studioAgentDir("mix.cicada")
	if err != nil {
		t.Fatal(err)
	}
	records, err := os.ReadDir(dir)
	if err != nil || len(records) != 1 {
		t.Fatalf("records %v: %v", records, err)
	}
	info, err := records[0].Info()
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		t.Fatal("launch credential must be private")
	}
	if status, _, _, err := studioBridgeDo("GET", c, "/api/files", "", nil); err != nil || status != 404 {
		t.Fatalf("agent accessed unrelated route: %d %v", status, err)
	}
	c.token = ""
	if status, _, _, err := studioBridgeDo("GET", c, "/api/workspace", "", nil); err != nil || status != 401 {
		t.Fatalf("anonymous access: %d %v", status, err)
	}
	if doc, bad := mcpDocument(t, "studio_status", `{"score":"../outside.cicada"}`); !bad || documentError(doc) != "path_outside_root" {
		t.Fatal(doc)
	}
	if doc, bad := mcpDocument(t, "studio_status", `{"score":"mix.cicada","studio_url":"http://127.0.0.1"}`); !bad || documentError(doc) != "usage" {
		t.Fatal(doc)
	}
}

func TestMCPStudioStaleRegistrationNeverSendsCredentials(t *testing.T) {
	agentProject(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "HEAD" || r.Header.Get("Authorization") != "" || r.URL.Path != "/api/agent" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("X-Cicada-Session", "different launch")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	dir, err := studioAgentDir("mix.cicada")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(studioAgentSession{Port: srv.Listener.Addr().(*net.TCPAddr).Port, Token: strings.Repeat("a", 64)})
	if err = os.WriteFile(filepath.Join(dir, "launch-test.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if doc, bad := mcpDocument(t, "studio_status", "{}"); !bad || documentError(doc) != "studio_unreachable" {
		t.Fatal(doc)
	}
}
