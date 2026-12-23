package main

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"m31labs.dev/cicada/internal/mcpwire"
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

func TestMCPStudioTransport(t *testing.T) {
	agentProject(t)
	s, _ := openAgentProject(t)
	status, bad := mcpDocument(t, "studio_status", "{}")
	if bad || status["playing"] != false || status["bar"] != float64(1) || string(mustMarshal(status["scenes"])) != `["main","rest"]` {
		t.Fatal(status)
	}
	revision := status["revision"].(string)
	command := func(input string, code string) map[string]any {
		t.Helper()
		doc, bad := mcpDocument(t, "studio_transport", input)
		if bad != (code != "") || bad && documentError(doc) != code || doc["schema"] != studioTransportSchema {
			t.Fatalf("%s: wanted %q, got %v", input, code, doc)
		}
		return doc
	}
	for _, input := range []string{`{}`, `{"action":"record"}`, `{"action":"launch","scene":"main"}`, `{"action":"slot","revision":"123","pattern":"riff"}`, `{"action":"loop","revision":"123","start":"@1.1.1"}`, `{"action":"play","track":"bass"}`} {
		command(input, "usage")
	}
	command(`{"action":"launch","scene":"rest","revision":"old"}`, "revision_mismatch")
	if play := command(`{"action":"play"}`, ""); play["playing"] != true {
		t.Fatal(play)
	}
	command(`{"action":"launch","scene":"rest","revision":"`+revision+`"}`, "")
	if pause := command(`{"action":"pause"}`, ""); pause["playing"] != false {
		t.Fatal(pause)
	}
	command(`{"action":"home"}`, "")
	command(`{"action":"play"}`, "")
	command(`{"action":"slot","track":"bass","pattern":"riff","revision":"`+revision+`"}`, "")
	command(`{"action":"stop"}`, "")
	loop := command(`{"action":"loop","start":"@1.1.1","end":"@2.1.1","revision":"`+revision+`"}`, "")
	if loop["playing"] != true || loop["listening"] == "Full song" {
		t.Fatal(loop)
	}
	s.mu.Lock()
	s.captureID = "armed"
	s.mu.Unlock()
	command(`{"action":"stop"}`, "recording_active")
	s.mu.Lock()
	s.captureID = ""
	s.mu.Unlock()
	if live, bad := mcpDocument(t, "studio_status", "{}"); bad || live["playing"] != true || live["generation"] != "0" {
		t.Fatal(live)
	}
	command(`{"action":"stop"}`, "")
	c, _, err := (studioTarget{}).connect()
	if err != nil {
		t.Fatal(err)
	}
	if code, _, _, err := studioBridgeDo("POST", c, "/api/transport", "", studioTransportInput{Action: "fullSong"}); err != nil || code != 400 {
		t.Fatalf("agent credential reached unsupported transport action: %d %v", code, err)
	}
}

func TestMCPStudioHistory(t *testing.T) {
	agentProject(t)
	s, _ := openAgentProject(t)
	write := func(args map[string]any, action string) {
		t.Helper()
		status, bad := mcpDocument(t, "studio_status", "{}")
		if bad {
			t.Fatal(status)
		}
		for _, field := range []string{"revision", "source_revision", "generation"} {
			args[field] = status[field]
		}
		args["request_id"] = cic24c1ID(t)
		body := string(mustMarshal(args))
		result, bad := mcpDocument(t, "studio_apply", body)
		if action == "" {
			if !bad || documentError(result) != "usage" {
				t.Fatal(result)
			}
			return
		}
		if bad || result["action"] != action || result["outcome"] != "committed" {
			t.Fatal(result)
		}
		if repeat, bad := mcpDocument(t, "studio_apply", body); bad || repeat["replayed"] != true || repeat["revision_after"] != result["revision_after"] {
			t.Fatal(repeat)
		}
	}
	score := func() string {
		data, err := os.ReadFile(s.path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	write(map[string]any{"intents": []any{map[string]any{"kind": "setparam", "entity": "param:bass.level", "value": "-5dB"}}}, "intents")
	edited := score()
	write(map[string]any{"history": "../undo"}, "")
	write(map[string]any{"history": "undo", "create_action": "polish"}, "")
	write(map[string]any{"history": "undo"}, "undo")
	if score() != agentSong {
		t.Fatal("undo did not restore the original bytes")
	}
	write(map[string]any{"history": "redo"}, "redo")
	if score() != edited || edited == agentSong {
		t.Fatal("redo did not restore the edited bytes")
	}
}

func TestMCPStudioMacroGesture(t *testing.T) {
	agentProject(t)
	source := strings.Replace(agentSong, "pattern riff", `live {
  macro bloom = 0.35 smooth 240ms
  macro bloom -> bass.cutoff 160Hz..3200Hz curve exp
  macro bloom -> bass.level -6dB..-12dB
}
pattern riff`, 1)
	if err := os.WriteFile("mix.cicada", []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	s, _ := openAgentProject(t)
	status, bad := mcpDocument(t, "studio_status", "{}")
	if bad || status["macros"] == nil {
		t.Fatal(status)
	}
	var doc studioStatusDocument
	if err := json.Unmarshal(mustMarshal(status), &doc); err != nil || len(doc.Macros) != 1 {
		t.Fatalf("macro status: %+v, %v", doc, err)
	}
	control := doc.Macros[0]
	if control.Name != "bloom" || control.Default != .35 || control.SmoothMS != 240 || len(control.Mappings) != 2 ||
		control.Mappings[0].Curve != "exp" || control.Mappings[1].From != "-6dB" || control.Mappings[1].To != "-12dB" {
		t.Fatal(control)
	}
	move := func(name, rev string, value any, wantError string) {
		t.Helper()
		args := map[string]any{"action": "macro", "macro": name, "revision": rev, "value": value}
		reply, bad := mcpDocument(t, "studio_transport", string(mustMarshal(args)))
		if bad != (wantError != "") || bad && documentError(reply) != wantError || !bad && (reply["macro"] != name || reply["value"] != value) {
			t.Fatalf("gesture %v: wanted %q, got %v", args, wantError, reply)
		}
	}
	move("bloom", doc.Revision, 0.5, "not_playing")
	move("bloom", doc.Revision, nil, "usage")
	move("bloom", doc.Revision, 1.01, "usage")
	move("bloom", "", 0.5, "usage")
	if play, bad := mcpDocument(t, "studio_transport", `{"action":"play"}`); bad || play["playing"] != true {
		t.Fatal(play)
	}
	move("missing", doc.Revision, 0.5, "macro_unavailable")
	move("bloom", "old", 0.5, "revision_mismatch")
	// A valid revision of a newer score still cannot drive the old sound.
	next := strings.Replace(source, "3200Hz", "2500Hz", 1)
	if code, err := s.transport.setAgentMacro([]byte(next), "bloom", 1); code != "revision_mismatch" || err == nil {
		t.Fatalf("sent a gesture to a different sound: %q %v", code, err)
	}
	for _, target := range []float64{1, 0, .625} {
		move("bloom", doc.Revision, target, "")
		deadline := time.Now().Add(2 * time.Second)
		for {
			live, bad := mcpDocument(t, "studio_status", "{}")
			if bad || live["generation"] != doc.Generation || time.Now().After(deadline) {
				t.Fatal(live)
			}
			if values, ok := live["macro_targets"].(map[string]any); ok && values["bloom"] == target {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	if data, err := os.ReadFile(s.path); err != nil || string(data) != source {
		t.Fatal("macro move changed the saved score")
	}
}

func TestMCPStudioLeavesBrowserPlaybackInTheTab(t *testing.T) {
	s := &studio{browserAudio: true}
	srv := httptest.NewServer(http.HandlerFunc(s.browserAwareTransportCommand))
	defer srv.Close()
	args := string(mustMarshal(map[string]string{"action": "stop", "studio_url": srv.URL}))
	if doc, bad := mcpDocument(t, "studio_transport", args); !bad || documentError(doc) != "browser_audio" {
		t.Fatal(doc)
	}
}

func TestMCPCallOnce(t *testing.T) {
	agentProject(t)
	openAgentProject(t)
	for _, tc := range []struct {
		name, arg, stdin string
		exit             int
		code             string
	}{
		{"studio_status", "{}", "ignored", 0, ""},
		{"studio_status", "-", `{"score":"mix.cicada"}`, 0, ""},
		{"studio_status", `{"score":"other.cicada"}`, "", 1, "studio_unreachable"},
		{"studio_status", "[]", "", 2, "usage"},
		{"missing", "{}", "", 2, "usage"},
		{"studio_apply", "-", strings.Repeat(" ", mcpwire.MaxMessage+1), 2, "too_large"},
	} {
		var out bytes.Buffer
		exit := mcpCallOnce(tc.name, tc.arg, strings.NewReader(tc.stdin), &out)
		var doc map[string]any
		if exit != tc.exit || json.Unmarshal(out.Bytes(), &doc) != nil || bytes.Count(out.Bytes(), []byte("\n")) != 1 {
			t.Fatalf("%s: exit %d, %s", tc.name, exit, &out)
		}
		if exit == 0 && doc["title"] != "Agent session" || exit != 0 && documentError(doc) != tc.code {
			t.Fatal(doc)
		}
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
