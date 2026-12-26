package agentsuite

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// mcpClient drives cicada mcp over its standard input and output, one
// JSON-RPC message per line, and fails on any output line that is not one.
type mcpClient struct {
	t      *testing.T
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	lines  *bufio.Scanner
	nextID int
	tmp    string // the server's TMPDIR, which holds its stand-in user library
}

func startMCP(t *testing.T, bin, root string) *mcpClient {
	t.Helper()
	cmd := exec.Command(bin, "mcp", "--root", root)
	tmp := t.TempDir()
	cmd.Env = append(append(os.Environ(), childEnv...), "TMPDIR="+tmp)
	cmd.Stderr = io.Discard
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(stdout)
	lines.Buffer(make([]byte, 64<<10), 8<<20)
	client := &mcpClient{t: t, cmd: cmd, stdin: stdin, lines: lines, tmp: tmp}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	return client
}

var modernMeta = map[string]any{"io.modelcontextprotocol/protocolVersion": "2026-07-28", "io.modelcontextprotocol/clientCapabilities": map[string]any{}, "io.modelcontextprotocol/clientInfo": map[string]any{"name": "agentsuite", "version": "1"}}

// send writes one message; with an id it reads the reply.
func (c *mcpClient) send(method string, params map[string]any, notification bool) map[string]any {
	c.t.Helper()
	message := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		message["params"] = params
	}
	if !notification {
		c.nextID++
		message["id"] = c.nextID
	}
	data, _ := json.Marshal(message)
	if _, err := c.stdin.Write(append(data, '\n')); err != nil {
		c.t.Fatal(err)
	}
	if notification {
		return nil
	}
	if !c.lines.Scan() {
		c.t.Fatalf("%s: the server closed its output: %v", method, c.lines.Err())
	}
	var reply map[string]any
	if err := json.Unmarshal(c.lines.Bytes(), &reply); err != nil || reply["jsonrpc"] != "2.0" || reply["id"] != float64(c.nextID) {
		c.t.Fatalf("%s: not the JSON-RPC reply: %q", method, c.lines.Text())
	}
	return reply
}

// modern sends a request with the per-request _meta of 2026-07-28.
func (c *mcpClient) modern(method string, params map[string]any) map[string]any {
	c.t.Helper()
	if params == nil {
		params = map[string]any{}
	}
	params["_meta"] = modernMeta
	return c.send(method, params, false)
}

// call runs a tool and returns its structured document and isError, after
// checking that the text block holds the same document.
func (c *mcpClient) call(reply map[string]any) (map[string]any, bool) {
	c.t.Helper()
	result, ok := reply["result"].(map[string]any)
	if !ok {
		c.t.Fatalf("tools/call failed: %v", reply)
	}
	document, _ := result["structuredContent"].(map[string]any)
	text := result["content"].([]any)[0].(map[string]any)["text"].(string)
	var fromText map[string]any
	if err := json.Unmarshal([]byte(text), &fromText); err != nil || mustJSONString(fromText) != mustJSONString(document) {
		c.t.Fatalf("the text block is not the structured document: %q", text)
	}
	isError, _ := result["isError"].(bool)
	return document, isError
}

func mustJSONString(v any) string { return string(mustJSON(v)) }

// close ends the input and requires the server to exit cleanly within 2 s.
func (c *mcpClient) close() {
	c.t.Helper()
	_ = c.stdin.Close()
	done := make(chan error, 1)
	go func() { done <- c.cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			c.t.Fatalf("cicada mcp exited with %v after its input closed", err)
		}
	case <-time.After(2 * time.Second):
		c.t.Fatal("cicada mcp did not exit within 2 s of its input closing")
	}
	if c.lines.Scan() {
		c.t.Fatalf("cicada mcp wrote after the last reply: %q", c.lines.Text())
	}
	c.requireNoStandIn()
}

// requireNoStandIn fails while the server's empty stand-in for the user
// library is still in its TMPDIR.
func (c *mcpClient) requireNoStandIn() {
	c.t.Helper()
	if entries, err := os.ReadDir(c.tmp); err != nil || len(entries) != 0 {
		c.t.Fatalf("cicada mcp left %v in its TMPDIR (%v)", entries, err)
	}
}

// driveMCPServer runs cicada mcp against a new project through the protocol,
// in both eras, and requires each tool to return the command line's own
// documents.
func driveMCPServer(t *testing.T, bin string) {
	t.Helper()
	// The server reads no user library; neither may the commands it is
	// compared with.
	previous, had := os.LookupEnv("CICADA_LIBRARY")
	if err := os.Setenv("CICADA_LIBRARY", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if had {
			_ = os.Setenv("CICADA_LIBRARY", previous)
		} else {
			_ = os.Unsetenv("CICADA_LIBRARY")
		}
	}()
	dir := t.TempDir()
	if _, code := cicada(t, bin, dir, "new", "demo"); code != 0 {
		t.Fatal("cicada new failed")
	}
	root := filepath.Join(dir, "demo")

	started := time.Now()
	c := startMCP(t, bin, root)
	discover := c.modern("server/discover", nil)["result"].(map[string]any)
	startup := time.Since(started)
	if discover["resultType"] != "complete" || discover["supportedVersions"].([]any)[0] != "2026-07-28" || discover["capabilities"].(map[string]any)["tools"] == nil {
		t.Fatalf("server/discover: %v", discover)
	}
	tools := c.modern("tools/list", nil)["result"].(map[string]any)["tools"].([]any)
	readOnlySet := map[string]bool{"song": true, "check": true, "intents": true, "explain": true, "library": true, "params": true, "audition": true, "prove": true, "clip_timing": true, "studio_status": true, "studio_check_file": true, "studio_health": true, "studio_propose": true}
	var names []string
	for _, tool := range tools {
		tool := tool.(map[string]any)
		name := tool["name"].(string)
		names = append(names, name)
		ann := tool["annotations"].(map[string]any)
		if tool["inputSchema"] == nil || tool["outputSchema"] == nil || ann["readOnlyHint"] != readOnlySet[name] {
			t.Fatalf("tool %v lacks a schema or expected readOnlyHint (%v)", name, ann["readOnlyHint"])
		}
	}
	if mustJSONString(names) != `["song","check","intents","explain","library","params","new_song","apply","undo","redo","render","audition","prove","clip_timing","studio_status","studio_check_file","studio_propose","studio_apply","studio_health","studio_transport","studio_sound"]` {
		t.Fatalf("tools/list: %v", names)
	}

	driveClipTiming(t, bin, root, c)

	// Every tool returns, by value, the document its command prints in the
	// root; check is also timed.
	called := time.Now()
	document, isError := c.call(c.modern("tools/call", map[string]any{"name": "check", "arguments": map[string]any{"score": "main.cicada"}}))
	roundTrip := time.Since(called)
	stdout, code := cicada(t, bin, root, "check", "--json", "main.cicada")
	var cli map[string]any
	if err := json.Unmarshal(stdout, &cli); err != nil || code != 0 || isError || mustJSONString(document) != mustJSONString(cli) {
		t.Fatalf("check through the server differs from check --json:\n%v\n%s", document, stdout)
	}
	// A shell-only agent can call exactly the same tool from outside the
	// project. It receives the document without JSON-RPC framing.
	once, exit := cicada(t, bin, dir, "mcp", "--root", "demo", "--call", "check", `{"score":"main.cicada"}`)
	var direct map[string]any
	if err := json.Unmarshal(once, &direct); err != nil || exit != 0 || mustJSONString(direct) != mustJSONString(document) {
		t.Fatalf("mcp --call check differs from tools/call (exit %d): %s", exit, once)
	}
	detached, exit := cicada(t, bin, root, "mcp", "--call", "studio_status")
	var refusal struct {
		Error struct{ Code string }
	}
	if err := json.Unmarshal(detached, &refusal); err != nil || exit != 1 || refusal.Error.Code != "studio_unreachable" {
		t.Fatalf("studio_status without an open window (exit %d): %s", exit, detached)
	}
	draft, exit := cicada(t, bin, root, "mcp", "--call", "studio_check_file", `{"file":"main.cicada","source":"// draft"}`)
	var draftRefusal struct {
		Schema string
		Error  struct{ Code string }
	}
	if err := json.Unmarshal(draft, &draftRefusal); err != nil || exit != 1 || draftRefusal.Schema != "cicada.studio_check_file.v1" || draftRefusal.Error.Code != "studio_unreachable" {
		t.Fatalf("studio_check_file without an open window (exit %d): %s", exit, draft)
	}
	for _, tc := range []struct {
		tool      string
		arguments map[string]any
		command   []string
	}{
		{"song", map[string]any{}, []string{"song", "--json"}},
		{"song", map[string]any{"score": "main.cicada", "include": []string{"symbols"}}, []string{"song", "--json", "--include", "symbols", "main.cicada"}},
		{"check", map[string]any{"score": "main.cicada", "profile": "browser"}, []string{"check", "--json", "--profile", "browser", "main.cicada"}},
		{"prove", map[string]any{"score": "main.cicada", "pitch_detail": "bass"}, []string{"prove", "main.cicada", "--json", "--pitch-detail", "bass"}},
		{"intents", map[string]any{}, []string{"intents", "--json", "--index"}},
		{"intents", map[string]any{"kinds": []string{"setparam"}}, []string{"intents", "--json", "setparam"}},
		{"explain", map[string]any{"diagnostic": "CICADA-PARAM"}, []string{"diagnostics", "--json", "CICADA-PARAM"}},
		{"explain", map[string]any{"construct": "pattern"}, []string{"explain", "pattern", "--json"}},
		{"library", map[string]any{}, []string{"lib", "list", "--json"}},
		{"library", map[string]any{"path": "std/drums"}, []string{"lib", "show", "std/drums", "--json"}},
		{"params", map[string]any{}, []string{"params", "--json", "--index"}},
		{"params", map[string]any{"voice": "fm_bass"}, []string{"params", "--json", "--voice", "fm_bass"}},
		{"params", map[string]any{"scope": "effect", "control": "delay"}, []string{"params", "--json", "--scope", "effect", "delay"}},
	} {
		document, isError := c.call(c.modern("tools/call", map[string]any{"name": tc.tool, "arguments": tc.arguments}))
		stdout, code := cicada(t, bin, root, tc.command...)
		var want any
		if err := json.Unmarshal(stdout, &want); err != nil || code != 0 || isError || mustJSONString(document) != mustJSONString(want) {
			t.Fatalf("%s %v differs from cicada %v (isError %v):\n%s\n%s", tc.tool, tc.arguments, tc.command, isError, mustJSONString(document), stdout)
		}
	}
	document, isError = c.call(c.modern("tools/call", map[string]any{"name": "params", "arguments": map[string]any{"voice": "nosuch"}}))
	if !isError || document["schema"] != "cicada.params.v1" || document["error"].(map[string]any)["code"] != "no_match" {
		t.Fatalf("params with an unknown voice: %v %v", isError, document)
	}

	// The guide resources are what cicada agents and cicada agents reference
	// print, so an agent with only the server can start.
	resources := c.modern("resources/list", nil)["result"].(map[string]any)["resources"].([]any)
	if len(resources) != 2 {
		t.Fatalf("resources/list: %v", resources)
	}
	for i, page := range [][]string{{"agents"}, {"agents", "reference"}} {
		uri := resources[i].(map[string]any)["uri"].(string)
		read := c.modern("resources/read", map[string]any{"uri": uri})["result"].(map[string]any)
		text := read["contents"].([]any)[0].(map[string]any)["text"].(string)
		stdout, code := cicada(t, bin, root, page...)
		if code != 0 || text != string(stdout) || resources[i].(map[string]any)["size"] != float64(len(stdout)) {
			t.Fatalf("resource %s differs from cicada %v", uri, page)
		}
	}
	if failure, _ := c.modern("resources/read", map[string]any{"uri": "cicada://guide/nosuch"})["error"].(map[string]any); failure["code"] != float64(-32602) {
		t.Fatalf("an unknown resource: %v", failure)
	}

	// Sound tools are discoverable even before Studio starts. An incomplete
	// request should give the agent a typed refusal without a connection.
	document, isError = c.call(c.modern("tools/call", map[string]any{"name": "studio_sound", "arguments": map[string]any{}}))
	if failure, _ := document["error"].(map[string]any); !isError || document["schema"] != "cicada.studio_sound.v1" || failure["code"] != "usage" {
		t.Fatalf("studio_sound missing action: %v", document)
	}

	// A refusal is a result with isError and the tool's own format; an
	// unknown tool and an unsupported version are protocol errors.
	document, isError = c.call(c.modern("tools/call", map[string]any{"name": "check", "arguments": map[string]any{"score": "../outside.cicada"}}))
	if failure, _ := document["error"].(map[string]any); !isError || document["schema"] != "cicada.check.v1" || failure["code"] != "path_outside_root" {
		t.Fatalf("a path out of the root: %v %v", isError, document)
	}
	if failure, _ := c.modern("tools/call", map[string]any{"name": "nosuchtool", "arguments": map[string]any{}})["error"].(map[string]any); failure["code"] != float64(-32602) {
		t.Fatalf("an unknown tool: %v", failure)
	}
	// Closed-loop authoring via MCP: new_song -> apply -> audition -> render -> undo -> redo.
	// Every write carries the four preconditions the contract requires: a
	// fresh request_id per logical write, and revision, source_revision and
	// generation from a fresh check tool call.
	checkState := func(score string) (revision, source, generation string) {
		doc, isErr := c.call(c.modern("tools/call", map[string]any{"name": "check", "arguments": map[string]any{"score": score}}))
		if isErr {
			t.Fatalf("mcp check %s: %v", score, doc)
		}
		entry := doc["scores"].([]any)[0].(map[string]any)
		revision, _ = entry["revision"].(string)
		source, _ = entry["source_revision"].(string)
		generation, _ = entry["generation"].(string)
		if revision == "" || source == "" || generation == "" {
			t.Fatalf("mcp check %s: no write preconditions in %v", score, doc)
		}
		return revision, source, generation
	}
	nsDoc, nsErr := c.call(c.modern("tools/call", map[string]any{"name": "new_song", "arguments": map[string]any{"path": "mcp-song.cicada", "title": "Loop"}}))
	if nsErr || nsDoc["schema"] != "cicada.new_song.v1" || nsDoc["revision"] == "" {
		t.Fatalf("mcp new_song: %v %v", nsErr, nsDoc)
	}
	rev0, src0, gen0 := checkState("mcp-song.cicada")
	if rev0 != nsDoc["revision"] {
		t.Fatalf("mcp check revision %s, new_song %v", rev0, nsDoc["revision"])
	}
	apDoc, apErr := c.call(c.modern("tools/call", map[string]any{"name": "apply", "arguments": map[string]any{
		"score": "mcp-song.cicada", "request_id": cic24dID(t), "revision": rev0, "source_revision": src0, "generation": gen0, "write": true,
		"intents": []map[string]any{{"kind": "setparam", "entity": "param:bass.level", "value": "-3dB"}},
	}}))
	if apErr || apDoc["outcome"] != "committed" || apDoc["written"] != true {
		t.Fatalf("mcp apply: %v %v", apErr, apDoc)
	}
	rev1 := apDoc["revision_after"].(string)
	auDoc, auErr := c.call(c.modern("tools/call", map[string]any{"name": "audition", "arguments": map[string]any{"score": "mcp-song.cicada", "bars": 2, "no_bands": true}}))
	if auErr || auDoc["schema"] != "cicada.audition.v1" {
		t.Fatalf("mcp audition: %v %v", auErr, auDoc)
	}
	rnDoc, rnErr := c.call(c.modern("tools/call", map[string]any{"name": "render", "arguments": map[string]any{"score": "mcp-song.cicada", "output": "mcp-mix.wav", "bars": 2, "tail": "0s", "loudness": -14}}))
	if rnErr || rnDoc["ok"] != true {
		t.Fatalf("mcp render: %v %v", rnErr, rnDoc)
	}
	revU, srcU, genU := checkState("mcp-song.cicada")
	undoArgs := map[string]any{"score": "mcp-song.cicada", "request_id": cic24dID(t), "revision": revU, "source_revision": srcU, "generation": genU, "write": true}
	unDoc, unErr := c.call(c.modern("tools/call", map[string]any{"name": "undo", "arguments": undoArgs}))
	if unErr || unDoc["outcome"] != "committed" || unDoc["revision_after"] != rev0 {
		t.Fatalf("mcp undo: %v %v", unErr, unDoc)
	}
	// Resending the identical undo replays its receipt; it does not step again.
	unDoc, unErr = c.call(c.modern("tools/call", map[string]any{"name": "undo", "arguments": undoArgs}))
	if unErr || unDoc["outcome"] != "committed" || unDoc["replayed"] != true || unDoc["written"] != false || unDoc["revision_after"] != rev0 {
		t.Fatalf("mcp resent undo: %v %v", unErr, unDoc)
	}
	revR, srcR, genR := checkState("mcp-song.cicada")
	reDoc, reErr := c.call(c.modern("tools/call", map[string]any{"name": "redo", "arguments": map[string]any{"score": "mcp-song.cicada", "request_id": cic24dID(t), "revision": revR, "source_revision": srcR, "generation": genR, "write": true}}))
	if reErr || reDoc["outcome"] != "committed" || reDoc["revision_after"] != rev1 {
		t.Fatalf("mcp redo: %v %v", reErr, reDoc)
	}
	old := c.send("tools/list", map[string]any{"_meta": map[string]any{"io.modelcontextprotocol/protocolVersion": "1900-01-01", "io.modelcontextprotocol/clientCapabilities": map[string]any{}}}, false)
	if failure, _ := old["error"].(map[string]any); failure["code"] != float64(-32022) {
		t.Fatalf("an unsupported version: %v", old)
	}
	c.close()

	// The legacy era: initialize, then the same tools.
	legacy := startMCP(t, bin, root)
	initialized := legacy.send("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "agentsuite", "version": "1"}}, false)["result"].(map[string]any)
	if initialized["protocolVersion"] != "2025-06-18" || initialized["serverInfo"].(map[string]any)["name"] != "cicada" {
		t.Fatalf("initialize: %v", initialized)
	}
	legacy.send("notifications/initialized", nil, true)
	if list := legacy.send("tools/list", nil, false)["result"].(map[string]any); len(list["tools"].([]any)) != len(names) {
		t.Fatalf("legacy tools/list: got %d tools, want %d", len(list["tools"].([]any)), len(names))
	}
	// Re-read the CLI document now: the writes above advanced the project
	// generation main.cicada's check reports beside its revision.
	stdout, code = cicada(t, bin, root, "check", "--json", "main.cicada")
	var freshCLI map[string]any
	if err := json.Unmarshal(stdout, &freshCLI); err != nil || code != 0 {
		t.Fatalf("check --json for the legacy comparison: exit %d %v", code, err)
	}
	if document, isError := legacy.call(legacy.send("tools/call", map[string]any{"name": "check", "arguments": map[string]any{"score": "main.cicada"}}, false)); isError || !bytes.Equal(mustJSON(document), mustJSON(freshCLI)) {
		t.Fatalf("legacy check: %v %v", isError, document)
	}
	if read := legacy.send("resources/read", map[string]any{"uri": "cicada://guide/quickstart"}, false); read["result"] == nil {
		t.Fatalf("legacy resources/read: %v", read)
	}
	legacy.close()

	// Stopped by a signal instead of closing its input, the server still
	// removes its stand-in folder.
	stopped := startMCP(t, bin, root)
	stopped.modern("server/discover", nil)
	if entries, _ := os.ReadDir(stopped.tmp); len(entries) != 1 {
		t.Fatalf("the running server's TMPDIR holds %v, not its one stand-in folder", entries)
	}
	if err := stopped.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	_ = stopped.cmd.Wait()
	stopped.requireNoStandIn()
	t.Logf("cicada mcp: started and answered server/discover in %s; one check call round trip %s", startup.Round(time.Millisecond), roundTrip.Round(time.Millisecond))
}
