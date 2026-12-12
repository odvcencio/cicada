package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"m31labs.dev/cicada/edit/editlog"
	"m31labs.dev/cicada/host/scoretheory"
)

// The tests of what the run log keeps of a command line, of the panic handler
// and of the log's refusals.

func TestCleanRunArgs(t *testing.T) {
	const home = "/" + "home/ann"
	long := strings.Repeat("x", 200)
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"home path", []string{"cicada", "check", "/" + "home/ann/songs/main.cicada"}, []string{"cicada", "check", "~/songs/main.cicada"}},
		{"home path in a flag", []string{"cicada", "render", "a.cicada", "-o=/" + "home/ann/out/mix.wav"}, []string{"cicada", "render", "a.cicada", "-o=~/out/mix.wav"}},
		{"the home folder itself", []string{"cicada", "check", "/" + "home/ann"}, []string{"cicada", "check", "~"}},
		{"another account", []string{"cicada", "check", "/" + "home/annette/x.cicada"}, []string{"cicada", "check", "/" + "home/annette/x.cicada"}},
		{"recall prompt", []string{"cicada", "styles", "--recall", "my secret prompt"}, []string{"cicada", "styles", "--recall", "<text>"}},
		{"recall prompt with equals", []string{"cicada", "styles", "--recall=zzz", "--json"}, []string{"cicada", "styles", "--recall=<text>", "--json"}},
		{"meta", []string{"cicada", "render", "a.cicada", "--meta", "title=Hello"}, []string{"cicada", "render", "a.cicada", "--meta", "<text>"}},
		{"author", []string{"cicada", "apply", "a.cicada", "e.json", "--author", "Bob", "--session=s9"}, []string{"cicada", "apply", "a.cicada", "e.json", "--author", "<text>", "--session=<text>"}},
		{"white space", []string{"cicada", "explain", "a b c"}, []string{"cicada", "explain", "<text 5 bytes>"}},
		{"inline JSON", []string{"cicada", "explain", `{"a":1}`}, []string{"cicada", "explain", "<text 7 bytes>"}},
		{"inline list", []string{"cicada", "explain", `[1]`}, []string{"cicada", "explain", "<text 3 bytes>"}},
		{"long", []string{"cicada", "explain", long}, []string{"cicada", "explain", "<text 200 bytes>"}},
		{"long flag value", []string{"cicada", "explain", "--x=" + long}, []string{"cicada", "explain", "--x=<text 200 bytes>"}},
		{"mistyped command", []string{"cicada", "chek", "main.cicada"}, []string{"cicada", "unknown"}},
		{"path as command", []string{"cicada", "/" + "home/ann/main.cicada"}, []string{"cicada", "unknown"}},
		{"unknown flag first", []string{"cicada", "--secret-flag", "x"}, []string{"cicada", "unknown"}},
		{"help flag", []string{"cicada", "--help"}, []string{"cicada", "--help"}},
		{"help topic", []string{"cicada", "help", "chek"}, []string{"cicada", "help", "unknown"}},
		{"mistyped action", []string{"cicada", "asset", "adx", "foo.wav", "--name", "My Guitar"}, []string{"cicada", "unknown"}},
		{"address", []string{"cicada", "check", "https://alice:token@example.com/x"}, []string{"cicada", "check", "<text 33 bytes>"}},
		{"mail address", []string{"cicada", "explain", "alice@example.com"}, []string{"cicada", "explain", "<text 17 bytes>"}},
		{"name given to new is kept", []string{"cicada", "new", "alicesproject"}, []string{"cicada", "new", "alicesproject"}},
		{"action", []string{"cicada", "clip", "normalize", "a.cicada", "quiet"}, []string{"cicada", "clip", "normalize", "a.cicada", "quiet"}},
		{"no arguments", []string{"cicada"}, []string{"cicada"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := cleanRunArgs(c.in, home); strings.Join(got, "\x00") != strings.Join(c.want, "\x00") {
				t.Errorf("cleanRunArgs(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// What the run log stores of a command line holds no home folder, prompt,
// metadata text or mistyped word.
func TestRunLineHoldsNoHomeOrFreeText(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the home folder is set with HOME")
	}
	demo, env := logProject(t)
	home := filepath.Dir(demo)
	env = append(env, "HOME="+home)
	score := filepath.Join(demo, "main.cicada")
	runLogChild(t, demo, env, "check", score)
	runLogChild(t, demo, env, "styles", "--recall", "my secret prompt about alice", "--json")
	runLogChild(t, demo, env, "render", score, "-o", "mix.wav", "--bars", "1", "--meta", "title=Private Title")
	runLogChild(t, demo, env, "chekc", score, "alicesong")
	runLogChild(t, demo, env, "check", "main.cicada", `{"note":"alice"}`)
	data, err := os.ReadFile(filepath.Join(projectStore(demo), "runs.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{home, "alice", "Private Title", "chekc", "secret prompt"} {
		if strings.Contains(string(data), secret) {
			t.Errorf("the run log holds %q:\n%s", secret, data)
		}
	}
	lines := readRunLines(t, projectStore(demo))
	byCommand := map[string]map[string]any{}
	for _, line := range lines {
		byCommand[line["command"].(string)] = line
	}
	if args := argsOf(byCommand["styles"]); strings.Join(args, " ") != "--recall <text> --json" {
		t.Errorf("styles args %q", args)
	}
	if line := byCommand["unknown"]; line == nil || len(argsOf(line)) != 0 {
		t.Errorf("a mistyped command is recorded as unknown with no arguments: %v", byCommand["unknown"])
	}
	if args := argsOf(byCommand["render"]); !strings.Contains(strings.Join(args, " "), "--meta <text>") || !strings.Contains(strings.Join(args, " "), "~/") {
		t.Errorf("render args %q", args)
	}
}

func argsOf(line map[string]any) []string {
	raw, _ := line["args"].([]any)
	var args []string
	for _, a := range raw {
		args = append(args, a.(string))
	}
	return args
}

// A panic's text and its crash file name the home folder as ~, and the line
// keeps at most 512 bytes of the text.
func TestPanicTextHidesTheHomeFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the home folder is set with HOME")
	}
	_, file, _, ok := runtime.Caller(0)
	if !ok || !filepath.IsAbs(file) {
		t.Skip("the test binary was built without source paths")
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(file)))
	demo, env := logProject(t)
	env = append(env, "HOME="+root, logChildPanic+"=failed to read "+root+"/secret/main.cicada "+strings.Repeat("y", 700))
	r := runLogChild(t, demo, env, "check", "--json", "main.cicada")
	if r.code != 1 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	if strings.Contains(r.stderr, root) || strings.Contains(r.stdout, root) {
		t.Errorf("the output names the home folder %s:\n%s\n%s", root, r.stdout, r.stderr)
	}
	lines := readRunLines(t, projectStore(demo))
	last := lines[len(lines)-1]
	panicInfo, _ := last["panic"].(map[string]any)
	value, _ := panicInfo["value"].(string)
	if strings.Contains(value, root) || !strings.Contains(value, "~/secret/main.cicada") || len(value) > 512 {
		t.Errorf("panic value (%d bytes): %.120s", len(value), value)
	}
	crash, err := os.ReadFile(filepath.Join(projectStore(demo), filepath.FromSlash(panicInfo["crash_file"].(string))))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(crash), root) || !strings.Contains(string(crash), "~/cmd/cicada/") || !strings.Contains(string(crash), "goroutine") {
		t.Errorf("crash file:\n%.600s", crash)
	}
}

// A panic after a command has printed its document prints no second document.
func TestPanicAfterADocumentPrintsNoSecondDocument(t *testing.T) {
	demo, env := logProject(t)
	r := runLogChild(t, demo, append([]string{logChildPanicAfter + "=1"}, env...), "theory", "--json", "main.cicada")
	if r.code != 1 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	decoder := json.NewDecoder(strings.NewReader(r.stdout))
	var doc map[string]any
	if err := decoder.Decode(&doc); err != nil {
		t.Fatalf("standard output: %v\n%q", err, r.stdout)
	}
	if decoder.More() {
		t.Fatalf("a second document follows the first: %q", r.stdout)
	}
	if doc["schema"] != "cicada.theory.v1" || doc["ok"] != true || doc["error"] != nil {
		t.Errorf("the document is not the check's own: %s", r.stdout)
	}
	lines := readRunLines(t, projectStore(demo))
	if last := lines[len(lines)-1]; last["error_code"] != "internal_error" || last["exit"] != float64(1) {
		t.Errorf("run line: %v", last)
	}
}

// With GOTRACEBACK=all the handler writes the crash file and the line, then
// panics again, so Go prints its own traceback and exits with status 2.
func TestGoTracebackLetsGoHandleThePanic(t *testing.T) {
	demo, env := logProject(t)
	r := runLogChild(t, demo, append([]string{logChildPanic + "=1", "GOTRACEBACK=all"}, env...), "check", "--json", "main.cicada")
	if r.code != 2 {
		t.Fatalf("exit %d, want 2; stderr:\n%s", r.code, r.stderr)
	}
	if !strings.Contains(r.stderr, "forced panic") || !strings.Contains(r.stderr, "goroutine") || strings.Contains(r.stderr, "cicada: panic") {
		t.Errorf("standard error is not Go's own traceback:\n%.500s", r.stderr)
	}
	// The test binary adds its own "--- FAIL" line after the document.
	// With GOTRACEBACK set for Go, no document is printed.
	if strings.Contains(r.stdout, `"schema"`) || strings.Contains(r.stdout, "internal_error") {
		t.Fatalf("standard output should hold no document: %q", r.stdout)
	}
	lines := readRunLines(t, projectStore(demo))
	last := lines[len(lines)-1]
	panicInfo, _ := last["panic"].(map[string]any)
	if last["exit"] != float64(2) || last["error_code"] != "internal_error" || panicInfo["crash_file"] == nil || panicInfo["crash_file"] == "" {
		t.Errorf("run line: %v", last)
	}
	// In every other case the handler prints the one document and exits 1.
	for _, setting := range []string{"single", "none", "1", ""} {
		r := runLogChild(t, demo, append([]string{logChildPanic + "=1", "GOTRACEBACK=" + setting}, env...), "check", "--json", "main.cicada")
		if r.code != 1 || !strings.Contains(r.stdout, "internal_error") {
			t.Errorf("GOTRACEBACK=%q: exit %d, stdout %q; want 1 and the document", setting, r.code, r.stdout)
		}
	}
}

// The schema of a panic document is the command's own, taken from where the
// command keeps it, and a variant has its own.
func TestPanicDocumentSchemas(t *testing.T) {
	cases := []struct {
		command string
		args    []string
		schema  string
	}{
		{"lib", []string{"list", "--json"}, "cicada.library.v1"},
		{"clip", []string{"normalize", "--json"}, "cicada.clipnormalize.v1"},
		{"asset", []string{"add", "--json"}, "cicada.asset-add.v1"},
		{"gen", []string{"rhythm", "--json"}, "cicada.gen.rhythm.v1"},
		{"styles", []string{"--json"}, "cicada.styles.v1"},
		{"styles", []string{"--recall", "x", "--json"}, "cicada.styles.recall.v1"},
		{"theory", []string{"a.cicada", "--json"}, scoretheory.Schema},
		{"theory", []string{"--timelines", "--json"}, scoretheory.TimelinesSchema},
		{"theory", []string{"--codes", "--json"}, scoretheory.CodesSchema},
		{"intents", []string{"--json"}, "cicada.intents.v1"},
		{"intents", []string{"--json", "--index"}, "cicada.intents_index.v1"},
		{"params", []string{"--json", "--index"}, "cicada.params_index.v1"},
		{"explain", []string{"--probe", "--json"}, "cicada.probe.v1"},
		{"measure", []string{"a.wav", "--json"}, "cicada.measure.v1"},
		{"log", []string{"session", "--json"}, "cicada.log.session.v1"},
		{"prove", []string{"a.cicada", "--json"}, "cicada.prove.v1"},
	}
	for _, c := range cases {
		data, err := marshalAgentJSON(panicDocument(c.command, c.args, "boom"))
		if err != nil {
			t.Fatal(err)
		}
		doc := decodeObject(t, string(data))
		if doc["schema"] != c.schema {
			t.Errorf("%s %v: schema %v, want %s", c.command, c.args, doc["schema"], c.schema)
		}
	}
	// A command whose output has no schema (symbols prints a bare list) gets no
	// document: one would not be what its reader expects.
	for _, command := range []string{"symbols", "no-such-command"} {
		if doc := panicDocument(command, []string{"--json"}, "boom"); doc != nil {
			t.Errorf("%s: want no panic document, got %+v", command, doc)
		}
	}
}

// Every writer that prints a document marks it written, so that a later panic
// prints no second one.
func TestDocumentWritersMarkTheDocumentWritten(t *testing.T) {
	writers := map[string]func(){
		"measure": func() { _ = writeMeasureJSON(io.Discard, measureDocument{Schema: "cicada.measure.v1"}) },
		"styles":  func() { writeStylesJSON(io.Discard, stylesErrorDocument{Schema: stylesSchema}) },
		"explain": func() { _ = writeExplainJSON(io.Discard, map[string]any{"schema": explainSchema}) },
		"agent":   func() { _ = writeAgentJSON(io.Discard, map[string]any{"schema": "x"}) },
		"stdout": func() {
			stdout := os.Stdout
			file, err := os.CreateTemp(t.TempDir(), "stdout")
			if err != nil {
				t.Fatal(err)
			}
			os.Stdout = file
			defer func() { os.Stdout = stdout; file.Close() }()
			writeJSON([]string{})
		},
	}
	for name, write := range writers {
		documentWritten.Store(false)
		write()
		if !documentWritten.Load() {
			t.Errorf("the %s writer did not mark the document written", name)
		}
	}
	documentWritten.Store(false)
}

// Every --json command that refuses records the error.code of its document as
// the line's error_code, whichever writer printed it.
func TestEveryJSONRefusalSetsTheErrorCode(t *testing.T) {
	demo, env := logProject(t)
	commands := [][]string{
		{"measure", "--json"},
		{"styles", "no-such-card", "--json"},
		{"asset", "add", "missing.wav", "main.cicada", "--json"},
		{"intents", "nosuchkind", "--json"},
		{"diagnostics", "CICADA-NOPE", "--json"},
		{"explain", "nosuchthing", "--json"},
		{"clip", "normalize", "--json"},
		{"theory", "missing.cicada", "--json"},
		{"apply", "main.cicada", "missing.json", "--json"},
	}
	for _, command := range commands {
		r := runLogChild(t, demo, env, command...)
		if r.code == 0 {
			t.Fatalf("%v succeeded; the test needs a refusal", command)
		}
		var doc struct {
			Error *struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil || doc.Error == nil || doc.Error.Code == "" {
			t.Fatalf("%v printed no error code: %v\n%s", command, err, r.stdout)
		}
		lines := readRunLines(t, projectStore(demo))
		if got := lines[len(lines)-1]["error_code"]; got != doc.Error.Code {
			t.Errorf("%v: error_code %v, the document's is %q", command, got, doc.Error.Code)
		}
	}
}

// cicada log off outside a project does not turn off every store on its own.
func TestLogOffOutsideAProjectNeedsUser(t *testing.T) {
	dir := t.TempDir() // no cicada.mod here or above
	env := []string{"CICADA_STATE_DIR=" + t.TempDir()}
	for _, view := range []string{"off", "on"} {
		r := runLogChild(t, dir, env, "log", view)
		if r.code != 2 || !strings.Contains(r.stderr, "--user") {
			t.Fatalf("log %s: exit %d, stderr %q", view, r.code, r.stderr)
		}
	}
	j := runLogChild(t, dir, env, "log", "off", "--json")
	doc := decodeObject(t, j.stdout)
	failure, _ := doc["error"].(map[string]any)
	if j.code != 2 || failure["code"] != "usage" || !strings.Contains(failure["message"].(string), "--user") {
		t.Errorf("log off --json: exit %d, %s", j.code, j.stdout)
	}
	path := decodeObject(t, runLogChild(t, dir, env, "log", "path", "--user", "--json").stdout)
	if path["enabled"] != true {
		t.Errorf("the refusal still turned the user store off: %v", path)
	}
	if r := runLogChild(t, dir, env, "log", "off", "--user"); r.code != 0 {
		t.Errorf("log off --user: exit %d, %s", r.code, r.stderr)
	}
	path = decodeObject(t, runLogChild(t, dir, env, "log", "path", "--user", "--json").stdout)
	if path["enabled"] != false {
		t.Errorf("log off --user left the store on: %v", path)
	}
	// Inside a project it writes the project's marker, with no flag.
	demo, env := logProject(t)
	if r := runLogChild(t, demo, env, "log", "off"); r.code != 0 {
		t.Errorf("log off in a project: exit %d, %s", r.code, r.stderr)
	}
}

// A flag the view does not use is a usage error that names the flag.
func TestLogFlagsMustApplyToTheView(t *testing.T) {
	demo, env := logProject(t)
	for _, args := range [][]string{
		{"trend", "--keep-days", "3"},
		{"prune", "--last", "2"},
		{"path", "--utc"},
		{"--by", "day"},
		{"show", "last", "--failed"},
		{"session", "--command", "check"},
		{"on", "--since", "1d"},
	} {
		r := runLogChild(t, demo, env, append([]string{"log"}, args...)...)
		name := ""
		for _, a := range args {
			if strings.HasPrefix(a, "--") {
				name = a
			}
		}
		if r.code != 2 || !strings.Contains(r.stderr, name) {
			t.Errorf("log %v: exit %d, stderr %q", args, r.code, r.stderr)
		}
	}
	for _, args := range [][]string{{"trend", "--by", "day", "--utc"}, {"prune", "--keep-days", "3"}, {"--failed", "--last", "1"}, {"path", "--user"}} {
		if r := runLogChild(t, demo, env, append([]string{"log"}, args...)...); r.code != 0 {
			t.Errorf("log %v: exit %d, stderr %q", args, r.code, r.stderr)
		}
	}
}

// --undo and --redo name their author and session as a written edit does.
func TestUndoAndRedoTakeTheSessionAndAuthor(t *testing.T) {
	demo, env := logProject(t)
	if err := os.WriteFile(filepath.Join(demo, "edit.json"), []byte(`{"version":1,"intents":[{"kind":"rename","entity":"track:bass","name":"low"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	as := func(actor, session string) []string {
		return append(append([]string{}, env...), "CICADA_ACTOR="+actor, "CICADA_SESSION="+session)
	}
	if r := runLogChild(t, demo, as("ann", "s1"), "apply", "main.cicada", "edit.json", "--write", "--json"); r.code != 0 {
		t.Fatalf("apply: %d %s", r.code, r.stderr)
	}
	if r := runLogChild(t, demo, as("bob", "s2"), "apply", "main.cicada", "--undo", "--write", "--json"); r.code != 0 {
		t.Fatalf("undo: %d %s", r.code, r.stderr)
	}
	if r := runLogChild(t, demo, as("cy", "s3"), "apply", "main.cicada", "--redo", "--write", "--json"); r.code != 0 {
		t.Fatalf("redo: %d %s", r.code, r.stderr)
	}
	if r := runLogChild(t, demo, env, "apply", "main.cicada", "--undo", "--write", "--author", "dee", "--session", "s4", "--json"); r.code != 0 {
		t.Fatalf("undo with flags: %d %s", r.code, r.stderr)
	}
	records, _, err := editlog.ReadLog(editlog.Path(filepath.Join(demo, "main.cicada")))
	if err != nil || len(records) != 4 {
		t.Fatalf("edit log: %v, %d records", err, len(records))
	}
	for i, want := range [][2]string{{"ann", "s1"}, {"bob", "s2"}, {"cy", "s3"}, {"dee", "s4"}} {
		if records[i].Author != want[0] || records[i].Session != want[1] {
			t.Errorf("record %d: author %q session %q, want %q %q", i, records[i].Author, records[i].Session, want[0], want[1])
		}
	}
	// With neither flag nor variable, the author is cli and the session empty.
	if r := runLogChild(t, demo, env, "apply", "main.cicada", "--redo", "--write", "--json"); r.code != 0 {
		t.Fatalf("redo: %d %s", r.code, r.stderr)
	}
	records, _, _ = editlog.ReadLog(editlog.Path(filepath.Join(demo, "main.cicada")))
	if last := records[len(records)-1]; last.Author != "cli" || last.Session != "t1" {
		// logProject sets CICADA_SESSION=t1, which is the session variable.
		t.Errorf("last record: author %q session %q, want cli and t1", last.Author, last.Session)
	}
}

// asset add and clip normalize take the session and actor variables, as
// the manual says.
func TestAssetAndClipTakeTheSessionAndActorVariables(t *testing.T) {
	t.Setenv("CICADA_SESSION", "s7")
	t.Setenv("CICADA_ACTOR", "ann")
	t.Setenv("CICADA_TELEMETRY", "off")
	_, score, wav := assetProject(t)
	if doc, code, _ := runAsset(t, wav, score, "--place", "--track", "gtr", "--at", "@1.1.1", "--write"); code != 0 || !doc.Written {
		t.Fatalf("asset add: code %d %+v", code, doc)
	}
	_, clipScore := clipProject(t)
	if doc, code, _ := runClip(t, clipScore, "quiet", "--true-peak", "-1", "--write"); code != 0 || !doc.Written {
		t.Fatalf("clip normalize: code %d %+v", code, doc)
	}
	for _, path := range []string{score, clipScore} {
		records, _, err := editlog.ReadLog(editlog.Path(path))
		if err != nil || len(records) != 1 {
			t.Fatalf("%s: edit log %v, %d records", path, err, len(records))
		}
		if records[0].Author != "ann" || records[0].Session != "s7" {
			t.Errorf("%s: author %q session %q, want ann and s7", path, records[0].Author, records[0].Session)
		}
	}
}
