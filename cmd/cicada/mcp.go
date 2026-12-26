package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/edition"
	"m31labs.dev/cicada/host/scoreaudition"
	"m31labs.dev/cicada/internal/agentguide"
	"m31labs.dev/cicada/internal/buildinfo"
	"m31labs.dev/cicada/internal/controls"
	"m31labs.dev/cicada/internal/mcpwire"
	"m31labs.dev/cicada/internal/runlog"
	"m31labs.dev/cicada/internal/studiohttp"
	"m31labs.dev/cicada/notation"
)

const mcpUsage = "usage: cicada mcp [--root <dir>] [--allow-user-library] [--call <tool> [<json>|-]]"

// mcpResultCap is the largest tool result, in bytes of compact JSON: 256 KiB,
// so one call cannot fill a model's context. A larger result is refused with
// too_large and a hint on how to narrow the request.
const mcpResultCap = 256 << 10

// The resources the server serves: the two guide pages the binary carries.
const (
	mcpQuickStartURI = "cicada://guide/quickstart"
	mcpReferenceURI  = "cicada://guide/reference"
)

// mcpCommand serves MCP over stdio or calls one of the same tools. Both
// modes use the same root, user library policy and JSON result limits.
func mcpCommand(args []string, stdin io.Reader, stdout, stderr *os.File) int {
	root, allowUserLibrary := ".", false
	tool, input := "", "{}"
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--root" && i+1 < len(args):
			root = args[i+1]
			i++
		case args[i] == "--allow-user-library":
			allowUserLibrary = true
		case args[i] == "--call" && i+1 < len(args) && i+3 >= len(args) && args[i+1] != "":
			tool = args[i+1]
			if i+2 < len(args) {
				input = args[i+2]
			}
			i = len(args)
		default:
			fmt.Fprintln(stderr, mcpUsage)
			return 2
		}
	}
	cleanup, err := mcpStart(root, allowUserLibrary)
	if err != nil {
		if tool != "" {
			return mcpCallError(stdout, "invalid_root", err)
		}
		fmt.Fprintln(stderr, "cicada mcp:", err)
		return 2
	}
	defer cleanup()
	// A host may stop the server with a signal instead of closing its input,
	// or hang up its terminal; the stand-in folder goes either way. SIGPIPE
	// is caught too, so that a reply to a client that has closed the server's
	// output fails with EPIPE instead of ending the process: Serve returns
	// the error and the deferred cleanup runs.
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGPIPE)
	go func() {
		for received := range signals {
			if received == syscall.SIGPIPE {
				continue
			}
			exitProcessAfter(1, cleanup)
		}
	}()
	os.Stdout = stderr
	if tool != "" {
		return mcpCallOnce(tool, input, stdin, stdout)
	}
	server := &mcpwire.Server{Name: "cicada", Version: cicadaVersion(), Instructions: mcpInstructions, Tools: mcpTools(), Call: mcpCall, Resources: mcpResources(), Read: mcpRead, Log: stderr}
	if err := server.Serve(stdin, stdout); err != nil {
		fmt.Fprintln(stderr, "cicada mcp:", err)
		return 1
	}
	return 0
}

func mcpCallError(out io.Writer, code string, err error) int {
	doc, _ := mcpRefusal("cicada.mcp.v1", code, err)
	_ = json.NewEncoder(out).Encode(doc)
	return 2
}

func mcpCallOnce(name, input string, stdin io.Reader, stdout io.Writer) int {
	args := []byte(input)
	if input == "-" {
		var err error
		args, err = io.ReadAll(io.LimitReader(stdin, mcpwire.MaxMessage+1))
		if err != nil {
			return mcpCallError(stdout, "input", err)
		}
	}
	if len(args) > mcpwire.MaxMessage {
		return mcpCallError(stdout, "too_large", errors.New("tool arguments exceed 4 MiB"))
	}
	result, err := mcpCall(name, args)
	if err != nil {
		return mcpCallError(stdout, "usage", err)
	}
	if _, err := stdout.Write(append(result.Document, '\n')); err != nil || result.IsError {
		return 1
	}
	return 0
}

// mcpStart makes root the working folder and the one folder the tools read.
// It refuses a root that is not a project's own folder: one inside a project
// whose cicada.mod lies above it, a library folder (whose sources belong to
// a project above it), or one whose cicada.mod or lib folder leaves it
// through a symbolic link. Unless allowUserLibrary is set, it points
// CICADA_LIBRARY at a new empty folder, so the user library outside the root
// is not read; cleanup removes that folder.
func mcpStart(root string, allowUserLibrary bool) (cleanup func(), err error) {
	// Resolve the working folder too. A relative root like "." can be
	// under a symlink (for example, /var on macOS).
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return nil, fmt.Errorf("--root %s: %w", root, err)
	}
	if info, err := os.Stat(resolved); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("--root %s is not a folder", root)
	}
	if err := os.Chdir(resolved); err != nil {
		return nil, err
	}
	projectDir, err := projectRoot()
	if err != nil {
		return nil, fmt.Errorf("--root %s: %w", root, err)
	}
	if projectResolved, err := filepath.EvalSymlinks(projectDir); err != nil || projectResolved != resolved {
		return nil, fmt.Errorf("--root %s is inside the project at %s; start the server with --root %s, so the tools read only that project", root, projectDir, projectDir)
	}
	for _, name := range []string{"cicada.mod", "lib"} {
		target, err := filepath.EvalSymlinks(filepath.Join(resolved, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if _, inside := insideFolder(resolved, target); !inside {
			return nil, fmt.Errorf("--root %s: %s leaves the root through a symbolic link", root, name)
		}
	}
	if data, err := os.ReadFile(filepath.Join(resolved, "cicada.mod")); err == nil {
		manifest, err := edition.ParseProjectManifest(data)
		if err != nil {
			return nil, fmt.Errorf("--root %s: cicada.mod: %w", root, err)
		}
		if manifest.Library != "" {
			return nil, fmt.Errorf("--root %s is the library %s; start the server at the project that uses it", root, manifest.Library)
		}
	}
	if allowUserLibrary {
		return func() {}, nil
	}
	empty, err := os.MkdirTemp("", "cicada-mcp-no-user-library-")
	if err != nil {
		return nil, err
	}
	if err := os.Setenv("CICADA_LIBRARY", empty); err != nil {
		_ = os.Remove(empty)
		return nil, err
	}
	return func() { _ = os.Remove(empty) }, nil
}

// cicadaVersion is the version the binary reports: the release tag linked in
// with -X, else the module version, else dev.
func cicadaVersion() string {
	return buildinfo.Current().Version
}

const mcpInstructions = "Cicada turns a text score into audio. Only send listed arguments. Unknown fields are refused. output and against are root-relative WAV paths. template is a starter ID or genre. Call song with include=[\"placements\"] to list in time order. Filter by name, track or source with match. Reuse match with page=placements.next_page until absent. Read " + mcpQuickStartURI + " first, and " + mcpReferenceURI + " for commands, intents, diagnostics and routes. Tools cover inspection (song, check, intents, explain, library, params, audition, prove, clip_timing), closed-loop authoring inside --root (new_song, apply, undo, redo, render), and live Studio editing. For clip_timing give score, clip and optional placement. Use grid (1/8 by default) and strength (0-100) or beats (quarter notes). With placement set independent=true for placement copies. Pass other linkable names in link to phase-lock clips or independent placements. members lists the guide first. Use warpclip map=unlink to separate them. With a saved group and placement, split_group=true cuts all split_placements at each shared tick. Copy intents for a warp or split_intents for the current page into apply. Continue at offset=next and reanalyze after any write. Use prove with pitch_detail set to a track name for individual notes. A completed proof can return proved=false with witnesses. For large Studio diffs set diff_page to first and continue with next_diff. For writes send a fresh 32-hex request_id, the score hash as revision, the project hash as source_revision and the edit version as generation. Score and file revisions are hex SHA-256. source_revision covers scores, manifest and libraries, excluding samples. Pass file_revisions as revisions. Lines and Unicode columns start at 1. Diagnostic severity is error or warning, scope is score, command, studio or edit. Intent envelope_version is the apply version, values list allowed choices and reasons list refusal codes. For an open song call studio_status with its score path (default project entry), studio_check_file with file (project path) and source (draft text) to check without saving (follow next_page with page), studio_propose to preview, then studio_apply with the status revisions, generation and a new request_id. Use studio_apply with history for Studio undo or redo. Use studio_transport for playback and live macro moves, studio_sound for macros and presets (action plugins finds modules, rack lists loaded and saved devices, calibration status reports device profiles and drift without a probe, wingbeat lists input channels, routing and performance modes. Use route with track and input like 3 or 5+6, then arm with track and multitrack with source_revision. Pass routing.revision as revision for these. On finish, finish_audio, recover or recover_audio, part_seconds splits multitrack WAVs in half-second steps. For synced takes, lanes lists groups, part_frames and ordered track files. Use place with take_id and plan_id, then comp with take_id, from and to ticks. Both use the four write fields), and studio_health for dropouts. Each tool returns one JSON document in structuredContent and as text; isError is true on refusal, and error.code says why. A result over 256 KiB is refused with too_large."

// mcpCapNote ends every tool's description.
const mcpCapNote = " >256 KiB=too_large"

// mcpTool is one tool: what it lists, how it runs, the format of its
// refusals, and how to narrow a request whose result is too large.
type mcpTool struct {
	tool   mcpwire.Tool
	run    func(arguments json.RawMessage) (any, bool)
	schema string
	narrow string
}

func readOnly() *mcpwire.Annotations {
	return &mcpwire.Annotations{ReadOnlyHint: true}
}

func readWrite() *mcpwire.Annotations {
	return &mcpwire.Annotations{}
}

var mcpScoreProperty = map[string]any{"type": "string"}

// Describe the shared write fields once in mcpInstructions.
var mcpWriteString = map[string]any{"type": "string"}

func inputSchema(properties map[string]any) json.RawMessage {
	// All tools reject unknown fields in mcpArguments. Repeat the closed
	// schema on revision-checked writes so clients can catch typos locally.
	schema := map[string]any{"type": "object", "properties": properties}
	if _, write := properties["request_id"]; write {
		schema["additionalProperties"] = false
	}
	data, _ := json.Marshal(schema)
	return data
}

// mcpToolTable lists the tools in the order tools/list gives them.
// Build this immutable table once, including for repeated tools/call requests.
var mcpToolTable = sync.OnceValue(func() []mcpTool {
	return []mcpTool{
		{mcpwire.Tool{Name: "song", Title: "Read a score", Description: "Score or revisions." + mcpCapNote,
			InputSchema: inputSchema(map[string]any{"score": mcpScoreProperty, "include": map[string]any{"type": "array", "items": map[string]any{"enum": songIncludes}}, "match": map[string]any{"type": "string"}, "page": map[string]any{"type": "string"}}), OutputSchema: mcpSongSchema(), Annotations: readOnly()}, mcpSong, songSchema,
			"ask for one score and include only what you need. Use placements for a paged timeline"},
		{mcpwire.Tool{Name: "check", Title: "Check a score", Description: "Check with fixes." + mcpCapNote,
			InputSchema: inputSchema(map[string]any{"score": mcpScoreProperty, "profile": map[string]any{"enum": []string{profileDesktop, profileBrowser, profileWAM2}}, "midi_track": map[string]any{"type": "string"}}), OutputSchema: mcpCheckSchema(), Annotations: readOnly()}, mcpCheck, checkSchema,
			"check one score at a time"},
		{mcpwire.Tool{Name: "intents", Title: "Edit intents", Description: "List or show 1–8." + mcpCapNote,
			InputSchema: inputSchema(map[string]any{"kinds": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "maxItems": mcpMaxKinds}}), OutputSchema: mcpIntentsSchema(), Annotations: readOnly()}, mcpIntents, intentsSchema,
			"ask for fewer kinds"},
		{mcpwire.Tool{Name: "explain", Title: "Explain notation", Description: "Errors or syntax." + mcpCapNote,
			InputSchema: inputSchema(map[string]any{"diagnostic": map[string]any{"type": "string"}, "construct": map[string]any{"type": "string"}}), OutputSchema: mcpExplainSchema(), Annotations: readOnly()}, mcpExplain, explainSchema,
			"ask for one field, such as track.mixer"},
		{mcpwire.Tool{Name: "library", Title: "Libraries", Description: "List or show." + mcpCapNote,
			InputSchema: inputSchema(map[string]any{"path": map[string]any{"type": "string"}}), OutputSchema: mcpLibrarySchema(), Annotations: readOnly()}, mcpLibrary, librarySchema,
			"show one library at a time"},
		{mcpwire.Tool{Name: "params", Title: "Sound controls", Description: "Voices or ranges." + mcpCapNote,
			InputSchema: inputSchema(map[string]any{"voice": map[string]any{"type": "string"}, "scope": map[string]any{"enum": controls.Scopes}, "control": map[string]any{"type": "string"}}), OutputSchema: mcpParamsSchema(), Annotations: readOnly()}, mcpParams, paramsSchema,
			"give voice, such as fm_bass, or control; params without arguments lists the voices"},
		{mcpwire.Tool{Name: "new_song", Title: "New score", Description: "New score." + mcpCapNote,
			InputSchema: inputSchema(map[string]any{"path": mcpScoreProperty, "title": map[string]any{"type": "string"}, "limiter": map[string]any{"type": "boolean"}, "template": map[string]any{"type": "string"}}), OutputSchema: mcpNewSongSchema(), Annotations: readWrite()}, mcpNewSong, newSongSchema,
			"pass a relative .cicada path inside the root"},
		{mcpwire.Tool{Name: "apply", Title: "Apply edits", Description: "Preview or edit." + mcpCapNote,
			InputSchema: inputSchema(map[string]any{"score": mcpScoreProperty, "request_id": mcpWriteString, "generation": mcpWriteString, "revision": mcpWriteString, "source_revision": mcpWriteString, "revisions": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}, "revision": map[string]any{"type": "string"}}, "required": []string{"path", "revision"}, "additionalProperties": false}}, "intents": map[string]any{"type": "array", "items": map[string]any{"type": "object"}}, "write": map[string]any{"type": "boolean"}, "author": map[string]any{"type": "string"}, "session": map[string]any{"type": "string"}}), OutputSchema: mcpApplySchema(), Annotations: readWrite()}, mcpApply, applySchema,
			"apply fewer intents per batch"},
		{mcpwire.Tool{Name: "undo", Title: "Undo edit", Description: "Preview or undo." + mcpCapNote,
			InputSchema: inputSchema(map[string]any{"score": mcpScoreProperty, "request_id": mcpWriteString, "generation": mcpWriteString, "revision": mcpWriteString, "source_revision": mcpWriteString, "write": map[string]any{"type": "boolean"}, "author": map[string]any{"type": "string"}, "session": map[string]any{"type": "string"}}), OutputSchema: mcpApplySchema(), Annotations: readWrite()}, mcpUndo, applySchema,
			"inspect one score at a time"},
		{mcpwire.Tool{Name: "redo", Title: "Redo edit", Description: "Preview or redo." + mcpCapNote,
			InputSchema: inputSchema(map[string]any{"score": mcpScoreProperty, "request_id": mcpWriteString, "generation": mcpWriteString, "revision": mcpWriteString, "source_revision": mcpWriteString, "write": map[string]any{"type": "boolean"}, "author": map[string]any{"type": "string"}, "session": map[string]any{"type": "string"}}), OutputSchema: mcpApplySchema(), Annotations: readWrite()}, mcpRedo, applySchema,
			"inspect one score at a time"},
		{mcpwire.Tool{Name: "render", Title: "Render WAV", Description: "Export WAV." + mcpCapNote,
			InputSchema: inputSchema(map[string]any{"score": mcpScoreProperty, "output": map[string]any{"type": "string"}, "from": map[string]any{"type": "integer"}, "bars": map[string]any{"type": "integer"}, "tail": map[string]any{"type": "string"}, "rate": map[string]any{"type": "integer"}, "bits": map[string]any{"type": "integer"}, "loudness": map[string]any{"type": "number"}, "true_peak_max": map[string]any{"type": "number"}, "loudness_tolerance": map[string]any{"type": "number", "minimum": 0, "maximum": 10, "description": "LU, including 0"}, "normalize": map[string]any{"type": "boolean"}, "export": map[string]any{"type": "string"}, "macros": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "number"}}, "state": map[string]any{"type": "string"}}), OutputSchema: mcpRenderSchema(), Annotations: readWrite()}, mcpRender, renderSchema,
			"render fewer bars"},
		{mcpwire.Tool{Name: "audition", Title: "Measure audio", Description: "Analyze audio." + mcpCapNote,
			InputSchema: inputSchema(map[string]any{"score": mcpScoreProperty, "from": map[string]any{"type": "integer"}, "bars": map[string]any{"type": "integer"}, "tracks": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}, "against": map[string]any{"type": "string"}, "target": map[string]any{"enum": scoreaudition.ValidTargetGenres()}, "macros": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "number"}}, "state": map[string]any{"type": "string"}, "peaks": map[string]any{"type": "integer"}, "detail": map[string]any{"type": "boolean"}, "no_bands": map[string]any{"type": "boolean"}}), OutputSchema: mcpAuditionSchema(), Annotations: readOnly()}, mcpAudition, scoreaudition.Schema,
			"omit detail, set no_bands:true, or analyze fewer bars/tracks"},
		mcpProveTool(),
		clipTimingTool(),
		{mcpwire.Tool{Name: "studio_status", Title: "Studio status", Description: "Score or URL." + mcpCapNote,
			InputSchema: inputSchema(map[string]any{"score": map[string]any{"type": "string"}, "studio_url": map[string]any{"type": "string"}}), OutputSchema: mcpStudioStatusSchema(), Annotations: readOnly()}, mcpStudioStatus, studioStatusSchema,
			"target a loopback Studio instance"},
		{mcpwire.Tool{Name: "studio_check_file", Title: "Studio file check", Description: "Page draft issues." + mcpCapNote,
			InputSchema: inputSchema(map[string]any{"score": map[string]any{"type": "string"}, "studio_url": map[string]any{"type": "string"}, "file": map[string]any{"type": "string"}, "source": map[string]any{"type": "string"}, "page": map[string]any{"type": "string"}}), OutputSchema: mcpStudioCheckSchema(), Annotations: readOnly()}, mcpStudioCheckFile, studiohttp.FileCheckSchema,
			"pass a project file and its full draft text to a running Studio"},
		{mcpwire.Tool{Name: "studio_propose", Title: "Preview in Studio", Description: "Preview edits." + mcpCapNote,
			InputSchema: inputSchema(map[string]any{"score": map[string]any{"type": "string"}, "studio_url": map[string]any{"type": "string"}, "revision": map[string]any{"type": "string"}, "source_revision": map[string]any{"type": "string"}, "intents": map[string]any{"type": "array", "items": map[string]any{"type": "object"}}, "author": map[string]any{"type": "string"}, "session": map[string]any{"type": "string"}, "diff_page": map[string]any{"type": "string"}}), OutputSchema: mcpStudioProposeSchema(), Annotations: readOnly()}, mcpStudioPropose, studioProposeSchema,
			`repeat with diff_page="first", then pass next_diff as diff_page until absent`},
		{mcpwire.Tool{Name: "studio_apply", Title: "Edit in Studio", Description: "Edit or undo." + mcpCapNote,
			InputSchema: inputSchema(map[string]any{"score": map[string]any{"type": "string"}, "studio_url": map[string]any{"type": "string"}, "request_id": mcpWriteString, "generation": mcpWriteString, "revision": mcpWriteString, "source_revision": mcpWriteString, "intents": map[string]any{"type": "array", "items": map[string]any{"type": "object"}}, "history": map[string]any{"enum": []string{"undo", "redo"}}, "create_action": map[string]any{"enum": []string{"starter", "shape", "progression", "polish"}}, "params": map[string]any{"type": "object"}, "author": map[string]any{"type": "string"}, "session": map[string]any{"type": "string"}}), OutputSchema: mcpStudioApplySchema(), Annotations: readWrite()}, mcpStudioApply, studioApplySchema,
			"apply fewer intents per call"},
		{mcpwire.Tool{Name: "studio_health", Title: "Studio health", Description: "Dropouts." + mcpCapNote,
			InputSchema: inputSchema(map[string]any{"score": map[string]any{"type": "string"}, "studio_url": map[string]any{"type": "string"}}), OutputSchema: mcpStudioHealthSchema(), Annotations: readOnly()}, mcpStudioHealth, studioHealthSchema,
			"target a loopback Studio instance"},
		{mcpwire.Tool{Name: "studio_transport", Title: "Studio transport", Description: "Revision for launch/slot/loop/macro." + mcpCapNote,
			InputSchema: inputSchema(map[string]any{
				"action": map[string]any{"enum": []string{"play", "pause", "stop", "home", "launch", "slot", "loop", "macro"}},
				"macro":  map[string]any{"type": "string"}, "value": map[string]any{"type": "number", "minimum": 0, "maximum": 1},
				"score": map[string]any{"type": "string"}, "studio_url": map[string]any{"type": "string"},
				"revision": mcpWriteString, "scene": map[string]any{"type": "string"},
				"track": map[string]any{"type": "string"}, "pattern": map[string]any{"type": "string"},
				"start": map[string]any{"type": "string"}, "end": map[string]any{"type": "string"},
			}), OutputSchema: mcpOutputSchema(nil, studioTransportDocument{Schema: studioTransportSchema}), Annotations: readWrite()}, mcpStudioTransport, studioTransportSchema,
			"inspect studio_status for the current scene"},
		soundTool(),
	}
})

// mcpMaxKinds is the most intent kinds one intents call describes.
const mcpMaxKinds = 8

func mcpTools() []mcpwire.Tool {
	var tools []mcpwire.Tool
	for _, entry := range mcpToolTable() {
		tools = append(tools, entry.tool)
	}
	return tools
}

func mcpCall(name string, arguments json.RawMessage) (mcpwire.Result, error) {
	for _, entry := range mcpToolTable() {
		if entry.tool.Name != name {
			continue
		}
		var probe map[string]json.RawMessage
		if err := json.Unmarshal(arguments, &probe); err != nil || probe == nil {
			return mcpwire.Result{}, &mcpwire.ToolError{Code: mcpwire.CodeInvalidParams, Message: "arguments must be an object"}
		}
		// One run per tool call, with the tool's name and no arguments: a
		// tool's arguments can hold score text and intents.
		call := beginMCPRun(name)
		defer call.abandon()
		document, isError := entry.run(arguments)
		data, err := json.Marshal(document)
		if err != nil {
			return mcpwire.Result{}, err
		}
		if len(data) > mcpResultCap {
			document, isError = mcpRefusal(entry.schema, "too_large", fmt.Errorf("the result is %d bytes, over the %d-byte limit of one tool result; %s", len(data), mcpResultCap, entry.narrow))
			if data, err = json.Marshal(document); err != nil {
				return mcpwire.Result{}, err
			}
		}
		call.end(data, isError)
		return mcpwire.Result{Document: data, IsError: isError}, nil
	}
	return mcpwire.Result{}, &mcpwire.ToolError{Code: mcpwire.CodeInvalidParams, Message: "unknown tool: " + name}
}

// mcpArguments decodes a tool's arguments, refusing a field the tool does
// not take and any value that starts with "-", which no name or path a tool
// takes does, so nothing an agent sends can read as a flag.
func mcpArguments(arguments json.RawMessage, v any) error {
	decoder := json.NewDecoder(bytes.NewReader(arguments))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(v); err != nil {
		return err
	}
	var values map[string]any
	_ = json.Unmarshal(arguments, &values)
	for field, value := range values {
		texts, _ := value.([]any)
		if text, ok := value.(string); ok {
			texts = []any{text}
		}
		for _, text := range texts {
			if text, ok := text.(string); ok && strings.HasPrefix(text, "-") {
				return fmt.Errorf("%s: %q starts with -; give a name or a path, not a flag", field, text)
			}
		}
	}
	return nil
}

// mcpRefusal is the error document of a tool, in the format it returns.
func mcpRefusal(schema, code string, err error) (any, bool) {
	return jsonErrorDocument{Schema: schema, Error: jsonError{Code: code, Message: err.Error()}}, true
}

// mcpWriteRefusal is a write tool's refusal: like mcpRefusal, but the reply
// always carries the contract outcome for its code (an explicit outcome
// wins where the code alone does not settle one, e.g. an unreachable
// Studio is unknown). A code outside the outcome table refuses.
func mcpWriteRefusal(schema, code, outcome string, err error) (any, bool) {
	if outcome == "" {
		outcome = outcomeForCode(code)
	}
	if outcome == "" {
		outcome = "refused"
	}
	return jsonErrorDocument{Schema: schema, Outcome: outcome, Error: jsonError{Code: code, Message: err.Error()}}, true
}

// mcpPath refuses a path that leaves the root: absolute, with .., or through
// a symbolic link out of it.
func mcpPath(name, suffix string) error {
	clean := path.Clean(filepath.ToSlash(name))
	if name == "" || filepath.IsAbs(name) || strings.HasPrefix(name, "/") || clean == ".." || strings.HasPrefix(clean, "../") || suffix != "" && !strings.HasSuffix(clean, suffix) {
		return fmt.Errorf("%q is not a path inside the root ending in %s", name, suffix)
	}
	root, err := os.OpenRoot(".")
	if err != nil {
		return err
	}
	defer root.Close()
	if _, err := root.Stat(clean); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%q is not inside the root: %w", name, err)
	}
	return nil
}

// jsonDocument returns what a --json command printed, as raw JSON.
func jsonDocument(output []byte) any {
	return json.RawMessage(bytes.TrimSpace(output))
}

func mcpSong(arguments json.RawMessage) (any, bool) {
	var in struct {
		Score   string   `json:"score"`
		Include []string `json:"include"`
		Match   string   `json:"match"`
		Page    string   `json:"page"`
	}
	if err := mcpArguments(arguments, &in); err != nil {
		return mcpRefusal(songSchema, "usage", err)
	}
	if in.Score != "" {
		if err := mcpPath(in.Score, ".cicada"); err != nil {
			return mcpRefusal(songSchema, "path_outside_root", err)
		}
	}
	document, code, err := songJSON(songOptions{score: in.Score, include: in.Include, match: in.Match, page: in.Page})
	if err != nil {
		return mcpRefusal(songSchema, code, err)
	}
	return document, false
}

func mcpCheck(arguments json.RawMessage) (any, bool) {
	var in struct {
		Score     string `json:"score"`
		Profile   string `json:"profile"`
		MIDITrack string `json:"midi_track"`
	}
	if err := mcpArguments(arguments, &in); err != nil {
		return mcpRefusal(checkSchema, "usage", err)
	}
	_, limit, err := parseMaxResidentPCM(nil)
	if err != nil {
		return mcpRefusal(checkSchema, "usage", err)
	}
	options := checkOptions{profile: profileDesktop, maxResidentPCM: limit, json: true}
	if in.Profile != "" {
		if in.Profile != profileDesktop && in.Profile != profileBrowser && in.Profile != profileWAM2 {
			return mcpRefusal(checkSchema, "usage", fmt.Errorf("unknown profile %q (valid: desktop, browser, wam2)", in.Profile))
		}
		options.profile = in.Profile
	}
	if in.MIDITrack != "" && options.profile != profileWAM2 {
		return mcpRefusal(checkSchema, "usage", fmt.Errorf("midi_track requires the wam2 profile"))
	}
	options.midiTrack = in.MIDITrack
	if in.Score != "" {
		if err := mcpPath(in.Score, ".cicada"); err != nil {
			return mcpRefusal(checkSchema, "path_outside_root", err)
		}
	}
	var stdout bytes.Buffer
	err = runCheck(options, in.Score, &stdout, io.Discard)
	return jsonDocument(stdout.Bytes()), err != nil
}

func mcpIntents(arguments json.RawMessage) (any, bool) {
	var in struct {
		Kinds []string `json:"kinds"`
	}
	if err := mcpArguments(arguments, &in); err != nil {
		return mcpRefusal(intentsSchema, "usage", err)
	}
	if len(in.Kinds) > mcpMaxKinds {
		return mcpRefusal(intentsSchema, "usage", fmt.Errorf("at most %d kinds at once", mcpMaxKinds))
	}
	if len(in.Kinds) == 0 {
		return intentsIndex(), false
	}
	document, code, err := intentsFor(in.Kinds)
	if err != nil {
		return mcpRefusal(intentsSchema, code, err)
	}
	return document, false
}

func mcpExplain(arguments json.RawMessage) (any, bool) {
	var in struct {
		Diagnostic string `json:"diagnostic"`
		Construct  string `json:"construct"`
	}
	if err := mcpArguments(arguments, &in); err != nil {
		return mcpRefusal(explainSchema, "usage", err)
	}
	switch {
	case in.Diagnostic != "" && in.Construct == "":
		document, code, err := diagnosticsFor(in.Diagnostic)
		if err != nil {
			return mcpRefusal(diagnosticsSchema, code, err)
		}
		return document, false
	case in.Construct != "" && in.Diagnostic == "":
		var stdout bytes.Buffer
		if err := explain(&stdout, in.Construct, true); err != nil {
			return mcpRefusal(explainSchema, "unknown_construct", err)
		}
		return jsonDocument(stdout.Bytes()), false
	}
	return mcpRefusal(explainSchema, "usage", errors.New("give exactly one of diagnostic and construct"))
}

func mcpLibrary(arguments json.RawMessage) (any, bool) {
	var in struct {
		Path string `json:"path"`
	}
	if err := mcpArguments(arguments, &in); err != nil {
		return mcpRefusal(librarySchema, "usage", err)
	}
	document, code, err := libraryJSON(in.Path)
	if err != nil {
		document.Error = &jsonError{Code: code, Message: err.Error()}
		return document, true
	}
	// A user library (served only with --allow-user-library) resolves outside
	// the root; its folder is not named.
	if document.Library != nil && filepath.IsAbs(filepath.FromSlash(document.Library.Root)) {
		document.Library.Root = ""
	}
	return document, false
}

// mcpParams is cicada params --json through paramsResult: without
// arguments the index (--index), with voice, scope or control the controls
// they select (--voice, --scope, <control>).
func mcpParams(arguments json.RawMessage) (any, bool) {
	var in controls.Query
	if err := mcpArguments(arguments, &in); err != nil {
		return mcpRefusal(paramsSchema, "usage", err)
	}
	document, err := paramsResult(paramsRequest{index: in == (controls.Query{}), query: in})
	if err != nil {
		code := "params_failed"
		var coded *paramsError
		if errors.As(err, &coded) {
			code = coded.code
		}
		return mcpRefusal(paramsSchema, code, err)
	}
	return document, false
}

const newSongSchema = "cicada.new_song.v1"

type newSongDocument struct {
	Schema   string     `json:"schema"`
	Score    string     `json:"score,omitempty"`
	Revision string     `json:"revision,omitempty"`
	Error    *jsonError `json:"error,omitempty"`
}

func mcpNewSong(arguments json.RawMessage) (any, bool) {
	var in struct {
		Path     string `json:"path"`
		Title    string `json:"title"`
		Limiter  *bool  `json:"limiter"`
		Template string `json:"template"`
	}
	if err := mcpArguments(arguments, &in); err != nil {
		return mcpRefusal(newSongSchema, "usage", err)
	}
	if err := mcpPath(in.Path, ".cicada"); err != nil {
		return mcpRefusal(newSongSchema, "path_outside_root", err)
	}
	clean := path.Clean(filepath.ToSlash(in.Path))
	var source string
	if strings.TrimSpace(in.Template) != "" {
		starter, ok := resolveStarterTemplate(in.Template)
		if !ok {
			return mcpRefusal(newSongSchema, "unknown_template", fmt.Errorf("unknown template %q", in.Template))
		}
		source = renderStarterTemplateSource(starter, in.Title)
	} else {
		title := strings.TrimSpace(in.Title)
		if title == "" {
			title = strings.TrimSuffix(filepath.Base(clean), ".cicada")
		}
		source = fmt.Sprintf("cicada 2\ntitle %q\n%s", title, strings.TrimPrefix(starterBody, "\n"))
		if in.Limiter == nil || *in.Limiter {
			source += "\nfx ceiling limiter { ceiling = -1dBTP }\nmaster { insert = ceiling }\n"
		}
	}
	if doc, docErr := notation.ParseDocument([]byte(source)); docErr == nil {
		if formatted, fmtErr := notation.Format(doc); fmtErr == nil {
			source = string(formatted)
		}
	}
	if err := createNewSong(clean, source); err != nil {
		if errors.Is(err, os.ErrExist) {
			return mcpRefusal(newSongSchema, "destination_exists", fmt.Errorf("%s already exists", clean))
		}
		return mcpRefusal(newSongSchema, "write", err)
	}
	return newSongDocument{Schema: newSongSchema, Score: clean, Revision: edits.Revision([]byte(source))}, false
}

// newSongWriteAll writes the bytes of a new score; a seam for tests, so a
// failed write can be forced after the exclusive create.
var newSongWriteAll = func(file *os.File, data []byte) error {
	_, err := file.Write(data)
	return err
}

// createNewSong creates clean inside the root with O_CREATE|O_EXCL through
// an os.Root handle, so creation and confinement are one step: a racing
// creator loses with os.ErrExist instead of overwriting, and no component
// can escape the root through a symbolic link. When the write or the close
// fails, the file this call created is removed again, but only while the
// path still names that same file.
func createNewSong(clean, source string) error {
	root, err := os.OpenRoot(".")
	if err != nil {
		return err
	}
	defer root.Close()
	if dir := path.Dir(clean); dir != "." {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	file, err := root.OpenFile(clean, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	info, statErr := file.Stat()
	writeErr := newSongWriteAll(file, []byte(source))
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		if statErr == nil {
			if current, err := root.Stat(clean); err == nil && os.SameFile(current, info) {
				_ = root.Remove(clean)
			}
		}
		if writeErr != nil {
			return writeErr
		}
		return closeErr
	}
	return nil
}

func mcpApply(arguments json.RawMessage) (any, bool) {
	var in struct {
		Score          string               `json:"score"`
		RequestID      string               `json:"request_id"`
		Revision       string               `json:"revision"`
		SourceRevision string               `json:"source_revision"`
		Generation     string               `json:"generation"`
		Revisions      []edits.FileRevision `json:"revisions"`
		Intents        []json.RawMessage    `json:"intents"`
		Write          bool                 `json:"write"`
		Author         string               `json:"author"`
		Session        string               `json:"session"`
	}
	if err := mcpArguments(arguments, &in); err != nil {
		return mcpWriteRefusal(applySchema, "usage", "", err)
	}
	if err := mcpPath(in.Score, ".cicada"); err != nil {
		return mcpWriteRefusal(applySchema, "path_outside_root", "refused", err)
	}
	if len(in.Intents) == 0 {
		return mcpWriteRefusal(applySchema, "usage", "", errors.New("intents must be non-empty"))
	}
	rawEnv, err := json.Marshal(map[string]any{
		"version":         edits.EnvelopeVersion,
		"request_id":      in.RequestID,
		"revision":        in.Revision,
		"source_revision": in.SourceRevision,
		"generation":      in.Generation,
		"revisions":       in.Revisions,
		"intents":         in.Intents,
	})
	if err != nil {
		return mcpWriteRefusal(applySchema, "decode", "", err)
	}
	var env edits.Envelope
	if err := json.Unmarshal(rawEnv, &env); err != nil {
		res, _ := runApplyEnvelope(in.Score, env, false, in.Author, in.Session, nil)
		failure := &applyFailure{stage: "decode", err: err}
		recordApplyResult(res, failure)
		return applyResultDocument(res, failure), true
	}
	// A write carries all four preconditions from the client; nothing is
	// filled server-side (a server default in the hash would break resends).
	runlog.Current().SetActor(in.Author)
	runlog.Current().SetSession(in.Session)
	res, applyErr := runApplyEnvelope(in.Score, env, in.Write, in.Author, in.Session, nil)
	recordApplyResult(res, applyErr)
	return applyResultDocument(res, applyErr), applyErr != nil
}

func mcpUndo(arguments json.RawMessage) (any, bool) {
	return mcpUndoRedo(arguments, false)
}

func mcpRedo(arguments json.RawMessage) (any, bool) {
	return mcpUndoRedo(arguments, true)
}

func mcpUndoRedo(arguments json.RawMessage, redo bool) (any, bool) {
	var in struct {
		Score          string `json:"score"`
		RequestID      string `json:"request_id"`
		Revision       string `json:"revision"`
		SourceRevision string `json:"source_revision"`
		Generation     string `json:"generation"`
		Write          bool   `json:"write"`
		Author         string `json:"author"`
		Session        string `json:"session"`
	}
	if err := mcpArguments(arguments, &in); err != nil {
		return mcpWriteRefusal(applySchema, "usage", "", err)
	}
	if err := mcpPath(in.Score, ".cicada"); err != nil {
		return mcpWriteRefusal(applySchema, "path_outside_root", "refused", err)
	}
	runlog.Current().SetActor(in.Author)
	runlog.Current().SetSession(in.Session)
	pre := requestPreconditions{RequestID: in.RequestID, Revision: in.Revision, SourceRevision: in.SourceRevision, Generation: in.Generation}
	// Nothing is filled server-side for a write (see mcpApply).
	res, err := runUndoRedo(in.Score, redo, in.Write, in.Author, in.Session, pre, nil)
	recordApplyResult(res, err)
	return applyResultDocument(res, err), err != nil
}

func mcpMacroStateArgs(args []string, macros map[string]float64, state string) []string {
	if len(macros) > 0 {
		names := make([]string, 0, len(macros))
		for name := range macros {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			args = append(args, "--macro", name+"="+strconv.FormatFloat(macros[name], 'g', -1, 64))
		}
	}
	if state != "" {
		args = append(args, "--state", state)
	}
	return args
}

func mcpRender(arguments json.RawMessage) (any, bool) {
	var in struct {
		Score             string             `json:"score"`
		Output            string             `json:"output"`
		From              *int               `json:"from"`
		Bars              *int               `json:"bars"`
		Tail              string             `json:"tail"`
		Rate              *int               `json:"rate"`
		Bits              *int               `json:"bits"`
		Loudness          *float64           `json:"loudness"`
		TruePeakMax       *float64           `json:"true_peak_max"`
		LoudnessTolerance *float64           `json:"loudness_tolerance"`
		Normalize         *bool              `json:"normalize"`
		Export            string             `json:"export"`
		Macros            map[string]float64 `json:"macros"`
		State             string             `json:"state"`
	}
	if err := mcpArguments(arguments, &in); err != nil {
		return mcpRefusal(renderSchema, "usage", err)
	}
	if err := mcpPath(in.Score, ".cicada"); err != nil {
		return mcpRefusal(renderSchema, "path_outside_root", err)
	}
	if err := mcpPath(in.Output, ".wav"); err != nil {
		return mcpRefusal(renderSchema, "path_outside_root", err)
	}
	args := []string{in.Score, "-o", in.Output}
	if in.From != nil {
		args = append(args, "--from", strconv.Itoa(*in.From))
	}
	if in.Bars != nil {
		args = append(args, "--bars", strconv.Itoa(*in.Bars))
	}
	if in.Tail != "" {
		args = append(args, "--tail", in.Tail)
	}
	if in.Rate != nil {
		args = append(args, "--rate", strconv.Itoa(*in.Rate))
	}
	if in.Bits != nil {
		args = append(args, "--bits", strconv.Itoa(*in.Bits))
	}
	if in.Loudness != nil {
		args = append(args, "--loudness", strconv.FormatFloat(*in.Loudness, 'g', -1, 64))
	}
	if in.TruePeakMax != nil {
		args = append(args, "--true-peak-max", strconv.FormatFloat(*in.TruePeakMax, 'g', -1, 64))
	}
	if in.LoudnessTolerance != nil {
		args = append(args, "--loudness-tolerance", strconv.FormatFloat(*in.LoudnessTolerance, 'g', -1, 64))
	}
	// An explicit normalize, false included, is passed on: false must win
	// over an export that normalizes, so it cannot be dropped as a default.
	if in.Normalize != nil {
		args = append(args, "--normalize="+strconv.FormatBool(*in.Normalize))
	}
	if in.Export != "" {
		args = append(args, "--export", in.Export)
	}
	args = mcpMacroStateArgs(args, in.Macros, in.State)
	var stdout bytes.Buffer
	code := renderJSONMain("render", args, &stdout, io.Discard)
	return jsonDocument(stdout.Bytes()), code != 0
}

func mcpAudition(arguments json.RawMessage) (any, bool) {
	var in struct {
		Score   string             `json:"score"`
		From    *int               `json:"from"`
		Bars    *int               `json:"bars"`
		Tracks  []string           `json:"tracks"`
		Against string             `json:"against"`
		Target  string             `json:"target"`
		Macros  map[string]float64 `json:"macros"`
		State   string             `json:"state"`
		Peaks   *int               `json:"peaks"`
		Detail  bool               `json:"detail"`
		NoBands bool               `json:"no_bands"`
	}
	if err := mcpArguments(arguments, &in); err != nil {
		return mcpRefusal(scoreaudition.Schema, "usage", err)
	}
	if err := mcpPath(in.Score, ".cicada"); err != nil {
		return mcpRefusal(scoreaudition.Schema, "path_outside_root", err)
	}
	if in.Against != "" {
		if err := mcpPath(in.Against, ".wav"); err != nil {
			return mcpRefusal(scoreaudition.Schema, "path_outside_root", err)
		}
	}
	args := []string{in.Score, "--json"}
	if in.From != nil {
		args = append(args, "--from", strconv.Itoa(*in.From))
	}
	if in.Bars != nil {
		args = append(args, "--bars", strconv.Itoa(*in.Bars))
	}
	if len(in.Tracks) > 0 {
		args = append(args, "--tracks", strings.Join(in.Tracks, ","))
	}
	if in.Against != "" {
		args = append(args, "--against", in.Against)
	}
	if in.Target != "" {
		args = append(args, "--target", in.Target)
	}
	args = mcpMacroStateArgs(args, in.Macros, in.State)
	if in.Peaks != nil {
		args = append(args, "--peaks", strconv.Itoa(*in.Peaks))
	}
	if in.Detail {
		args = append(args, "--detail")
	}
	if in.NoBands {
		args = append(args, "--no-bands")
	}
	var stdout bytes.Buffer
	err := auditionCommand(args, &stdout, io.Discard)
	return jsonDocument(stdout.Bytes()), err != nil
}

// mcpResources lists the guide pages: the same text cicada agents and cicada
// agents reference print.
func mcpResources() []mcpwire.Resource {
	return []mcpwire.Resource{
		{URI: mcpQuickStartURI, Name: "quickstart", Title: "Cicada quick start for agents", Description: "Read first: the loop, a song, the edit envelope, refusals and the listening report. What cicada agents prints.", MimeType: "text/markdown", Size: len(agentguide.QuickStart)},
		{URI: mcpReferenceURI, Name: "reference", Title: "Cicada core reference for agents", Description: "The quick start, the JSON conventions, and one line for every command, edit intent, diagnostic code and effect route. What cicada agents reference prints.", MimeType: "text/markdown", Size: len(agentsReference())},
	}
}

func mcpRead(uri string) (mcpwire.ResourceContents, error) {
	switch uri {
	case mcpQuickStartURI:
		return mcpwire.ResourceContents{URI: uri, MimeType: "text/markdown", Text: agentguide.QuickStart}, nil
	case mcpReferenceURI:
		return mcpwire.ResourceContents{URI: uri, MimeType: "text/markdown", Text: agentsReference()}, nil
	}
	return mcpwire.ResourceContents{}, mcpwire.ErrResourceNotFound
}
