package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"m31labs.dev/cicada/edit/editlog"
	"m31labs.dev/cicada/internal/runlog"
)

// The tests of the run log and of cicada log. The ones that need a whole
// process run the real main in a child (see TestLogChild), with telemetry on
// and the state folder in a temporary folder, because a run line is written
// when the process ends.

const (
	logChildArgs = "CICADA_LOG_TEST_ARGS"
	// logChildPanic makes the child's commands panic after they read a score.
	// "1" panics with "forced panic"; any other value is the panic's text.
	logChildPanic = "CICADA_LOG_TEST_PANIC"
	// logChildPanicAfter makes the child panic once a document is written.
	logChildPanicAfter = "CICADA_LOG_TEST_PANIC_AFTER_DOCUMENT"
	// logChildPausedInterrupt holds a signal's exit for 400 ms.
	logChildPausedInterrupt = "CICADA_LOG_TEST_PAUSED_INTERRUPT"
	// logChildFullDisk makes every write to the run log fail with "no space left
	// on device".
	logChildFullDisk = "CICADA_LOG_TEST_FULL_DISK"
)

// fullDisk is a run log file that takes no bytes.
type fullDisk struct{ *os.File }

func (fullDisk) Write([]byte) (int, error) {
	return 0, &os.PathError{Op: "write", Path: "runs.jsonl", Err: syscall.ENOSPC}
}

// TestLogChild is the child of runLogChild: it runs the real main with the
// arguments in the environment.
func TestLogChild(t *testing.T) {
	args := os.Getenv(logChildArgs)
	if args == "" {
		t.Skip("runs only as the child of runLogChild")
	}
	if text := os.Getenv(logChildPanic); text != "" {
		if text == "1" {
			text = "forced panic"
		}
		forcedPanic = func() { panic(text) }
	}
	if os.Getenv(logChildPausedInterrupt) != "" {
		interruptPause = func() { time.Sleep(400 * time.Millisecond) }
	}
	if os.Getenv(logChildPanicAfter) != "" {
		forcedPanicAfterWrite = func() { panic("forced panic after the document") }
	}
	if os.Getenv(logChildFullDisk) != "" {
		runLogOptions.Open = func(name string, flag int, perm os.FileMode) (runlog.File, error) {
			file, err := os.OpenFile(name, flag, perm)
			if err != nil {
				return nil, err
			}
			return fullDisk{file}, nil
		}
	}
	os.Args = append([]string{"cicada"}, strings.Split(args, "\x1f")...)
	main()
	os.Exit(0) // main returned: status 0, and no test summary on standard output
}

type logResult struct {
	stdout, stderr string
	code           int
}

// runLogChild runs cicada with args in dir. env adds or replaces variables;
// telemetry is on unless env says otherwise.
func runLogChild(t *testing.T, dir string, env []string, args ...string) logResult {
	t.Helper()
	args = cic24c1ChildApplyArgs(t, dir, args)
	child := exec.Command(os.Args[0], "-test.run=^TestLogChild$")
	child.Dir = dir
	var kept []string
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		switch name {
		case "CICADA_TELEMETRY", "CICADA_SESSION", "CICADA_ACTOR", logChildPanic, logChildPanicAfter, logChildFullDisk, logChildPausedInterrupt, "GOTRACEBACK":
			continue
		}
		kept = append(kept, entry)
	}
	child.Env = append(append(kept, "CICADA_TELEMETRY=on", logChildArgs+"="+strings.Join(args, "\x1f")), env...)
	var stdout, stderr bytes.Buffer
	child.Stdout, child.Stderr = &stdout, &stderr
	err := child.Run()
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return logResult{stdout.String(), stderr.String(), code}
}

// logProject makes a project with `cicada new demo` and returns its folder
// and the environment that keeps the state folder inside the test.
func logProject(t *testing.T) (demo string, env []string) {
	t.Helper()
	work := t.TempDir()
	env = []string{"CICADA_STATE_DIR=" + t.TempDir(), "CICADA_SESSION=t1"}
	if r := runLogChild(t, work, env, "new", "demo"); r.code != 0 {
		t.Fatalf("new demo exited %d: %s", r.code, r.stderr)
	}
	return filepath.Join(work, "demo"), env
}

// readRunLines reads the run lines of a store, each as a generic object.
func readRunLines(t *testing.T, store string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(store, "runs.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var lines []map[string]any
	for _, raw := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var line map[string]any
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			t.Fatalf("run line is not JSON: %v\n%s", err, raw)
		}
		lines = append(lines, line)
	}
	return lines
}

func projectStore(demo string) string { return filepath.Join(demo, ".cicada", "telemetry") }

func decodeObject(t *testing.T, text string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		t.Fatalf("not one JSON document: %v\n%s", err, text)
	}
	return doc
}

func resultKeys(line map[string]any) []string {
	result, _ := line["result"].(map[string]any)
	keys := make([]string, 0, len(result))
	for key := range result {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// The acceptance sequence of the design: new, check and render each write a
// line, and cicada log session reads the three of them.
func TestRunLogAcceptance(t *testing.T) {
	demo, env := logProject(t)
	if r := runLogChild(t, demo, env, "check", "--json", "main.cicada"); r.code != 0 {
		t.Fatalf("check exited %d: %s", r.code, r.stderr)
	}
	if r := runLogChild(t, demo, env, "render", "main.cicada", "-o", "mix.wav", "--bars", "2", "--json"); r.code != 0 {
		t.Fatalf("render exited %d: %s", r.code, r.stderr)
	}
	r := runLogChild(t, demo, env, "log", "session", "t1", "--json", "--utc")
	if r.code != 0 {
		t.Fatalf("log session exited %d: %s", r.code, r.stderr)
	}
	doc := decodeObject(t, r.stdout)
	if doc["schema"] != "cicada.log.session.v1" || doc["ok"] != true {
		t.Fatalf("document: %v", doc)
	}
	timeline := doc["timeline"].([]any)
	if len(timeline) != 3 {
		t.Fatalf("%d runs, want 3: %v", len(timeline), timeline)
	}
	for i, want := range []string{"new", "check", "render"} {
		item := timeline[i].(map[string]any)
		if item["command"] != want || item["exit"] != float64(0) {
			t.Errorf("run %d = %v, want %s with exit 0", i, item, want)
		}
		if want != "new" && item["passed"] != true {
			t.Errorf("run %d (%s) did not pass: %v", i, want, item)
		}
	}
}

// A panic in a --json command prints exactly one document with the command's
// own schema and error.code internal_error, exits 1, leaves a crash file, and
// the run line carries the code and the panic.
func TestPanicPrintsOneDocumentAndLeavesACrashFile(t *testing.T) {
	demo, env := logProject(t)
	cases := []struct {
		command []string
		schema  string
	}{
		{[]string{"check", "--json", "main.cicada"}, "cicada.check.v1"},
		{[]string{"render", "main.cicada", "-o", "mix.wav", "--bars", "1", "--json"}, "cicada.render.v1"},
		{[]string{"theory", "main.cicada", "--json"}, "cicada.theory.v1"},
		{[]string{"audition", "main.cicada", "--json"}, "cicada.audition.v1"},
	}
	// apply is not in the list: the edit package recovers a panic inside an
	// intent handler and reports it as a refused intent, so it never reaches main.
	for _, c := range cases {
		t.Run(c.command[0], func(t *testing.T) {
			r := runLogChild(t, demo, append([]string{logChildPanic + "=1"}, env...), c.command...)
			if r.code != 1 {
				t.Fatalf("exit %d, want 1; stderr: %s", r.code, r.stderr)
			}
			decoder := json.NewDecoder(strings.NewReader(r.stdout))
			var doc map[string]any
			if err := decoder.Decode(&doc); err != nil {
				t.Fatalf("standard output is not JSON: %v\n%q", err, r.stdout)
			}
			if decoder.More() {
				t.Fatalf("standard output holds more than one document: %q", r.stdout)
			}
			failure, _ := doc["error"].(map[string]any)
			if doc["schema"] != c.schema || failure["code"] != "internal_error" {
				t.Fatalf("document: %s", r.stdout)
			}
			if ok, has := doc["ok"]; has && ok != false {
				t.Errorf("ok = %v", ok)
			}
			if !strings.Contains(r.stderr, "forced panic") || !strings.Contains(r.stderr, "goroutine") {
				t.Errorf("standard error lacks the panic and its stack: %s", r.stderr)
			}
			lines := readRunLines(t, projectStore(demo))
			last := lines[len(lines)-1]
			if last["command"] != c.command[0] || last["exit"] != float64(1) || last["error_code"] != "internal_error" {
				t.Fatalf("run line: %v", last)
			}
			panicInfo, _ := last["panic"].(map[string]any)
			if panicInfo["value"] != "forced panic" || panicInfo["crash_file"] == "" || panicInfo["crash_file"] == nil {
				t.Fatalf("panic field: %v", panicInfo)
			}
			crash := filepath.Join(projectStore(demo), filepath.FromSlash(panicInfo["crash_file"].(string)))
			data, err := os.ReadFile(crash)
			if err != nil || !strings.Contains(string(data), "forced panic") {
				t.Fatalf("crash file: %v\n%s", err, data)
			}
		})
	}
}

// The documents of commands that keep the keys they promise, and the generic
// document of the others, all carry the command's schema and internal_error.
func TestPanicDocumentsKeepTheirSchema(t *testing.T) {
	for command, schema := range map[string]string{
		"check": "cicada.check.v1", "render": "cicada.render.v1", "stems": "cicada.render.v1", "apply": "cicada.apply.v1",
		"theory": "cicada.theory.v1", "audition": "cicada.audition.v1", "prove": "cicada.prove.v1", "version": "cicada.version.v1",
		"styles": "cicada.styles.v1", "asset": "cicada.asset-add.v1",
	} {
		data, err := marshalAgentJSON(panicDocument(command, []string{"main.cicada", "--json"}, "boom"))
		if err != nil {
			t.Fatal(err)
		}
		doc := decodeObject(t, string(data))
		failure, _ := doc["error"].(map[string]any)
		if doc["schema"] != schema || failure["code"] != "internal_error" || !strings.Contains(failure["message"].(string), "boom") {
			t.Errorf("%s: %s", command, data)
		}
	}
	// check and apply keep the keys their documents promise.
	for command, keys := range map[string][]string{"check": {"profile", "valid", "errors", "warnings", "scores"}, "apply": {"ok", "written", "intents", "diff"}, "render": {"command", "ok", "outputs"}} {
		data, _ := marshalAgentJSON(panicDocument(command, []string{"main.cicada", "--json"}, "boom"))
		doc := decodeObject(t, string(data))
		for _, key := range keys {
			if _, ok := doc[key]; !ok {
				t.Errorf("%s panic document lacks %q: %s", command, key, data)
			}
		}
	}
}

// A panic in a command that has no --json flag still exits 1 and writes the
// crash file and the line, and prints no document.
func TestPanicWithoutJSONPrintsNoDocument(t *testing.T) {
	demo, env := logProject(t)
	r := runLogChild(t, demo, append([]string{logChildPanic + "=1"}, env...), "check", "main.cicada")
	if r.code != 1 || r.stdout != "" || !strings.Contains(r.stderr, "forced panic") {
		t.Fatalf("exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	lines := readRunLines(t, projectStore(demo))
	if last := lines[len(lines)-1]; last["error_code"] != "internal_error" {
		t.Fatalf("run line: %v", last)
	}
}

// telemetryMode is a way the run log can be: on, off, or on with a store that
// cannot be written, blocks, or fails with "no space left on device".
type telemetryMode struct {
	name string
	env  []string
	prep func(t *testing.T, demo string)
}

// blockingStoreMode is the mode with a store whose append blocks. It needs a
// named pipe, so a file for Unix systems sets it.
var blockingStoreMode func() telemetryMode

// Telemetry never changes a command: the same bytes on standard output and on
// standard error, the same exit status and the same audio with telemetry on,
// with it off, with a store that cannot be written, with a store that blocks
// and with a disk that is full.
func TestTelemetryDoesNotChangeACommand(t *testing.T) {
	demo, env := logProject(t)
	edit := `{"version":1,"intents":[{"kind":"rename","entity":"track:bass","name":"low"}]}`
	if err := os.WriteFile(filepath.Join(demo, "edit.json"), []byte(edit), 0o600); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(filepath.Join(demo, "main.cicada"))
	if err != nil {
		t.Fatal(err)
	}
	resetStore := func(t *testing.T, demo string) {
		os.RemoveAll(filepath.Join(demo, ".cicada"))
	}
	modes := []telemetryMode{
		{"on", []string{"CICADA_TELEMETRY=on"}, resetStore},
		{"off", []string{"CICADA_TELEMETRY=off"}, resetStore},
		{"unwritable", []string{"CICADA_TELEMETRY=on"}, func(t *testing.T, demo string) {
			// A file where the store's folder belongs: nothing can be created.
			os.RemoveAll(filepath.Join(demo, ".cicada"))
			if err := os.WriteFile(filepath.Join(demo, ".cicada"), []byte("not a folder"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"full disk", []string{"CICADA_TELEMETRY=on", logChildFullDisk + "=1"}, resetStore},
	}
	if blockingStoreMode != nil {
		modes = append(modes, blockingStoreMode())
	}
	commands := [][]string{
		{"check", "--json", "main.cicada"},
		{"check", "main.cicada"},
		{"check", "--json", "missing.cicada"},
		{"check", "missing.cicada"},
		{"theory", "main.cicada"},
		{"render", "main.cicada", "-o", "mix.wav", "--bars", "2", "--json"},
		{"render", "main.cicada", "-o", "mix.wav", "--bars", "2"},
		{"render", "main.cicada", "-o", "mix.wav", "--bars", "2", "--loudness", "-14", "--json"},
		{"apply", "main.cicada", "edit.json"},
		{"apply", "main.cicada", "edit.json", "--json"},
		{"apply", "main.cicada", "nothing.json", "--json"},
		{"version"},
		{"help", "check"},
		{"styles", "--recall", "dark bass", "--json"},
	}
	type outcome struct {
		stdout, stderr string
		code           int
		audio, score   []byte
	}
	results := map[string][]outcome{}
	for _, mode := range modes {
		for _, command := range commands {
			mode.prep(t, demo)
			os.Remove(filepath.Join(demo, "mix.wav"))
			if err := os.WriteFile(filepath.Join(demo, "main.cicada"), original, 0o600); err != nil {
				t.Fatal(err)
			}
			r := runLogChild(t, demo, append(append([]string{}, env...), mode.env...), command...)
			audio, _ := os.ReadFile(filepath.Join(demo, "mix.wav"))
			score, _ := os.ReadFile(filepath.Join(demo, "main.cicada"))
			results[mode.name] = append(results[mode.name], outcome{r.stdout, r.stderr, r.code, audio, score})
		}
	}
	for i, command := range commands {
		base := results["off"][i]
		for _, mode := range modes {
			if mode.name == "off" {
				continue
			}
			got := results[mode.name][i]
			// The generation fields depend on .cicada metadata that a mode
			// replaces with a file (unwritable) or removes; telemetry must
			// not change them, but the modes legitimately change whether
			// one can be read at all.
			stripGeneration := func(out string) string {
				var lines []string
				for _, line := range strings.Split(out, "\n") {
					if strings.Contains(line, `"generation":`) {
						continue
					}
					lines = append(lines, line)
				}
				return strings.Join(lines, "\n")
			}
			switch {
			case stripGeneration(got.stdout) != stripGeneration(base.stdout):
				t.Errorf("%v: telemetry %s changed standard output:\n%s\nagainst\n%s", command, mode.name, got.stdout, base.stdout)
			case got.stderr != base.stderr:
				t.Errorf("%v: telemetry %s changed standard error:\n%s\nagainst\n%s", command, mode.name, got.stderr, base.stderr)
			case got.code != base.code:
				t.Errorf("%v: telemetry %s changed the exit status: %d against %d", command, mode.name, got.code, base.code)
			case !bytes.Equal(got.audio, base.audio):
				t.Errorf("%v: telemetry %s changed the audio", command, mode.name)
			case !bytes.Equal(got.score, base.score):
				t.Errorf("%v: telemetry %s changed the score file", command, mode.name)
			}
		}
		if command[0] == "render" && base.code == 0 && len(base.audio) == 0 {
			t.Errorf("%v wrote no audio", command)
		}
	}
	// The mode with a file where the store belongs wrote nothing.
	modes[2].prep(t, demo)
	runLogChild(t, demo, append(append([]string{}, env...), modes[2].env...), "check", "main.cicada")
	if info, err := os.Stat(filepath.Join(demo, ".cicada")); err != nil || info.IsDir() {
		t.Error("the unwritable store was replaced")
	}
}

// Each of the commands that records a result writes the keys of the design's
// table, and a failing check has passed false and the right error_code.
func TestRunLinesCarryTheResult(t *testing.T) {
	demo, env := logProject(t)
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(demo, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("rename.json", `{"version":1,"intents":[{"kind":"rename","entity":"track:bass","name":"low"}]}`)
	write("refuse.json", `{"version":1,"intents":[{"kind":"rename","entity":"track:nothing","name":"low"}]}`)
	write("bad.cicada", "this is not a score\n")
	steps := []struct {
		command []string
		code    int
	}{
		{[]string{"check", "--json", "main.cicada"}, 0},
		{[]string{"check", "--json", "bad.cicada"}, 1},
		{[]string{"check", "--profile", "nope", "--json", "main.cicada"}, 1},
		{[]string{"theory", "main.cicada", "--json"}, 0},
		{[]string{"render", "main.cicada", "-o", "mix.wav", "--bars", "2", "--json"}, 0},
		{[]string{"render", "main.cicada", "-o", "loud.wav", "--bars", "2", "--loudness", "-14", "--json"}, 0},
		{[]string{"stems", "main.cicada", "-o", "stems", "--bars", "1", "--json"}, 0},
		{[]string{"audition", "main.cicada", "--bars", "1", "--json"}, 0},
		{[]string{"apply", "main.cicada", "rename.json", "--json"}, 0},
		{[]string{"apply", "main.cicada", "refuse.json", "--json"}, 1},
		{[]string{"apply", "main.cicada", "rename.json", "--write", "--json"}, 0},
	}
	for _, step := range steps {
		if r := runLogChild(t, demo, env, step.command...); r.code != step.code {
			t.Fatalf("%v exited %d, want %d: %s", step.command, r.code, step.code, r.stderr)
		}
	}
	all := readRunLines(t, projectStore(demo))
	if len(all) != len(steps) {
		t.Fatalf("%d lines for %d commands", len(all), len(steps))
	}
	line := func(i int) map[string]any { return all[i] }
	result := func(i int) map[string]any { r, _ := line(i)["result"].(map[string]any); return r }

	wantKeys := map[string][]string{
		"check":  {"errors", "gate", "passed", "summary", "valid", "warnings"},
		"theory": {"codes", "gate", "info", "passed", "summary", "warn"},
		"render": {"audio_seconds", "frames", "gate", "integrated_lufs", "outputs", "passed", "passes", "summary", "target_lufs", "target_met", "warnings"},
		"stems":  {"audio_seconds", "frames", "gate", "integrated_lufs", "outputs", "passed", "passes", "summary", "target_lufs", "target_met", "warnings"},
		"apply":  {"changed", "gate", "intents", "passed", "refused", "summary", "written"},
	}
	for i, step := range steps {
		command := step.command[0]
		keys := resultKeys(line(i))
		if command == "audition" {
			if want := []string{"advice_warn", "key_agrees", "masked_tracks", "summary"}; strings.Join(keys, ",") != strings.Join(want, ",") {
				t.Errorf("audition result keys %v, want %v", keys, want)
			}
			continue
		}
		if i == 2 { // a usage error: no score was read, and the gate did not hold
			want := wantKeys["check"]
			if strings.Join(keys, ",") != strings.Join(want, ",") {
				t.Errorf("usage error result keys %v, want %v", keys, want)
			}
			continue
		}
		if want := wantKeys[command]; strings.Join(keys, ",") != strings.Join(want, ",") {
			t.Errorf("%v: result keys %v, want %v", step.command, keys, want)
		}
	}
	if result(0)["passed"] != true || result(0)["valid"] != true {
		t.Errorf("valid check: %v", result(0))
	}
	if result(1)["passed"] != false || line(1)["exit"] != float64(1) || line(1)["error_code"] != "" && line(1)["error_code"] != nil {
		t.Errorf("invalid score: result %v, error_code %v", result(1), line(1)["error_code"])
	}
	if result(2)["passed"] != false || line(2)["error_code"] != "usage" {
		t.Errorf("usage error: result %v, error_code %v", result(2), line(2)["error_code"])
	}
	if result(5)["target_met"] != true || result(5)["target_lufs"] != float64(-14) || result(5)["passes"].(float64) < 1 {
		t.Errorf("loudness render: %v", result(5))
	}
	if result(8)["written"] != false || result(8)["changed"] != true || result(8)["passed"] != true {
		t.Errorf("previewed apply: %v", result(8))
	}
	refused, _ := result(9)["refused"].([]any)
	if result(9)["passed"] != false || len(refused) != 1 || line(9)["error_code"] != "intent_refused" {
		t.Errorf("refused apply: %v, error_code %v", result(9), line(9)["error_code"])
	}
	first, _ := refused[0].(map[string]any)
	if first["index"] != float64(0) || first["kind"] != "rename" {
		t.Errorf("refused entry: %v", first)
	}
	if result(10)["written"] != true || result(10)["passed"] != true {
		t.Errorf("written apply: %v", result(10))
	}
	// The summary line of each command, from the numbers its document prints.
	summaries := map[int]string{
		0:  `^valid$`,
		1:  `^[1-9]\d* errors?(, \d+ warnings?)?$`,
		2:  `^refused: usage$`,
		3:  `^0 warn, \d+ info$|^[1-9]\d* warn: [a-z_]+(, [a-z_]+){0,2}$`,
		4:  `^1 output, \d+\.\d s$`,
		5:  `^-14\.\d LUFS, target met, [1-9]\d* passes?$`,
		6:  `^\d+ outputs?, \d+\.\d s$`,
		7:  `^key (agrees|disagrees), \d+ masked tracks?$|^no key reading, \d+ masked tracks?$`,
		8:  `^previewed 1 intent$`,
		9:  `^refused intents\[0\] \(rename\): intent_refused$`,
		10: `^-> [0-9a-f]{8}, 1 intent written$`,
	}
	for i, pattern := range summaries {
		text, _ := result(i)["summary"].(string)
		if !regexp.MustCompile(pattern).MatchString(text) {
			t.Errorf("%v: summary %q does not match %s", steps[i].command, text, pattern)
		}
	}
	// A theory run on a score that cannot be read has a gate that did not hold.
	if r := runLogChild(t, demo, env, "theory", "bad.cicada", "--json"); r.code != 1 {
		t.Fatalf("theory on a bad score exited %d", r.code)
	}
	all = readRunLines(t, projectStore(demo))
	unreadable, _ := all[len(all)-1]["result"].(map[string]any)
	if unreadable["gate"] != "theory" || unreadable["passed"] != false || unreadable["summary"] != "score could not be read" {
		t.Errorf("theory on a bad score: %v", all[len(all)-1])
	}
	// The stages: one inspect span at least, for every command that reads a score.
	stages, _ := line(0)["stages"].([]any)
	hasInspect := false
	for _, stage := range stages {
		hasInspect = hasInspect || stage.(map[string]any)["name"] == "inspect"
	}
	if !hasInspect {
		t.Errorf("check stages: %v", stages)
	}
}

// A written apply joins the edit log by revision: the run line's revision and
// revision_after are the log record's parent and revision, and the session
// view shows the edit once.
func TestWrittenApplyJoinsTheEditLog(t *testing.T) {
	demo, env := logProject(t)
	edit := `{"version":1,"intents":[{"kind":"rename","entity":"track:bass","name":"low"}]}`
	if err := os.WriteFile(filepath.Join(demo, "edit.json"), []byte(edit), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := runLogChild(t, demo, env, "apply", "main.cicada", "edit.json", "--write", "--json"); r.code != 0 {
		t.Fatalf("apply exited %d: %s", r.code, r.stderr)
	}
	records, _, err := editlog.ReadLog(editlog.Path(filepath.Join(demo, "main.cicada")))
	if err != nil || len(records) != 1 {
		t.Fatalf("edit log: %v, %d records", err, len(records))
	}
	lines := readRunLines(t, projectStore(demo))
	apply := lines[len(lines)-1]
	score, _ := apply["score"].(map[string]any)
	if apply["command"] != "apply" || score["revision"] != records[0].Parent || score["revision_after"] != records[0].Revision {
		t.Fatalf("run line %v does not match the edit log record %+v", apply, records[0])
	}
	// The session of the edit log is the run log's: CICADA_SESSION reached both.
	if records[0].Session != "t1" || apply["session"] != "t1" {
		t.Errorf("sessions: edit log %q, run log %v", records[0].Session, apply["session"])
	}
	r := runLogChild(t, demo, env, "log", "session", "t1", "--json", "--utc")
	doc := decodeObject(t, r.stdout)
	session := doc["session"].(map[string]any)
	edits := 0
	for _, item := range doc["timeline"].([]any) {
		if item.(map[string]any)["kind"] == "edit" {
			edits++
		}
	}
	if session["edits_written"] != float64(1) || edits != 0 {
		t.Errorf("session shows %v edits written and %d separate edit rows, want 1 and 0", session["edits_written"], edits)
	}
}

// An MCP tool call writes one run line: via mcp, the tool's name as the
// command, and no arguments.
func TestMCPToolCallWritesARunLine(t *testing.T) {
	demo := t.TempDir()
	state := t.TempDir()
	for name, text := range map[string]string{"cicada.mod": "project demo\ncicada 2\n", "main.cicada": studioScore} {
		if err := os.WriteFile(filepath.Join(demo, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CICADA_TELEMETRY", "on")
	t.Setenv("CICADA_STATE_DIR", state)
	t.Setenv("CICADA_SESSION", "")
	t.Chdir(demo)
	result, err := mcpCall("check", json.RawMessage(`{"score":"main.cicada"}`))
	if err != nil || result.IsError {
		t.Fatalf("check tool: %v %+v", err, result)
	}
	lines := readRunLines(t, projectStore(demo))
	if len(lines) != 1 {
		t.Fatalf("%d run lines, want 1", len(lines))
	}
	line := lines[0]
	args, _ := line["args"].([]any)
	if line["via"] != "mcp" || line["command"] != "check" || len(args) != 0 || line["exit"] != float64(0) {
		t.Fatalf("run line: %v", line)
	}
	// The score's own text must not reach the line. Name a word of the score
	// that the line has no other reason to hold, and prove the test can see it.
	word := "Studio"
	if !strings.Contains(studioScore, word) {
		t.Fatalf("the test score does not hold %q", word)
	}
	if text := string(mustMarshalForTest(t, line)); strings.Contains(text, word) {
		t.Errorf("the run line holds score text: %s", text)
	}
	if res := resultKeys(line); len(res) == 0 {
		t.Errorf("no result: %v", line)
	}
}

func mustMarshalForTest(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// cicada log and cicada lsp write no run line.
func TestLogAndLSPWriteNoRunLine(t *testing.T) {
	demo, env := logProject(t)
	if r := runLogChild(t, demo, env, "check", "main.cicada"); r.code != 0 {
		t.Fatal(r.stderr)
	}
	before, err := os.ReadFile(filepath.Join(projectStore(demo), "runs.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	runLogChild(t, demo, env, "log")
	runLogChild(t, demo, env, "log", "path", "--json")
	runLogChild(t, demo, env, "log", "session", "--json")
	runLogChild(t, demo, env, "lsp") // standard input is empty, so the server ends
	after, _ := os.ReadFile(filepath.Join(projectStore(demo), "runs.jsonl"))
	if !bytes.Equal(before, after) {
		t.Errorf("the run log changed:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	user, _ := os.ReadFile(filepath.Join(strings.TrimPrefix(env[0], "CICADA_STATE_DIR="), "telemetry", "runs.jsonl"))
	if strings.Contains(string(user), `"command":"log"`) || strings.Contains(string(user), `"command":"lsp"`) {
		t.Errorf("the user store has a line for log or lsp:\n%s", user)
	}
}

// cicada bundle leaves the telemetry store out of the bundle.
func TestBundleLeavesTheTelemetryStoreOut(t *testing.T) {
	demo, env := logProject(t)
	if r := runLogChild(t, demo, env, "check", "main.cicada"); r.code != 0 {
		t.Fatal(r.stderr)
	}
	if _, err := os.Stat(filepath.Join(projectStore(demo), "runs.jsonl")); err != nil {
		t.Fatalf("the project has no store to leave out: %v", err)
	}
	archive := filepath.Join(t.TempDir(), "song.zip")
	if r := runLogChild(t, demo, env, "bundle", "main.cicada", archive); r.code != 0 {
		t.Fatalf("bundle exited %d: %s", r.code, r.stderr)
	}
	reader, err := zip.OpenReader(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	for _, file := range reader.File {
		if strings.Contains(file.Name, ".cicada/") || strings.Contains(file.Name, "telemetry") || strings.HasSuffix(file.Name, ".jsonl") {
			t.Errorf("the bundle holds %s", file.Name)
		}
	}
}

// Every exit of the command goes through exitProcess, which ends the run's
// line. A direct os.Exit would lose it.
func TestNoDirectOSExit(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	call := regexp.MustCompile(`\bos\.Exit\(`)
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") || name == "cpuprofile.go" {
			continue
		}
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			if trimmed := strings.TrimSpace(line); strings.HasPrefix(trimmed, "//") {
				continue
			}
			if call.MatchString(line) {
				t.Errorf("%s:%d calls os.Exit; call exitProcess so the run line is written", name, i+1)
			}
		}
	}
}

// The kernel must not depend on the run log or on the stage spans, and the
// live player must not depend on the run log. The player reaches the span
// package through host/claphost and render, which may import it: a span with
// no recorder installed costs one atomic load.
func TestKernelDoesNotImportTheRunLog(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go tool")
	}
	list := func(patterns ...string) string {
		command := exec.Command("go", append([]string{"list", "-deps"}, patterns...)...)
		command.Dir = filepath.Join("..", "..")
		command.Env = append(os.Environ(), "GOWORK=off")
		output, err := command.Output()
		if err != nil {
			t.Skipf("go list failed: %v", err)
		}
		return string(output)
	}
	kernel := list("./kernel/...")
	for _, line := range strings.Split(kernel, "\n") {
		if strings.Contains(line, "internal/runlog") || strings.Contains(line, "internal/stagetime") {
			t.Errorf("a kernel dependency is %s", line)
		}
	}
	for _, line := range strings.Split(list("./host/liveplay"), "\n") {
		if strings.Contains(line, "internal/runlog") {
			t.Errorf("a liveplay dependency is %s", line)
		}
	}
	if !strings.Contains(kernel, "m31labs.dev/cicada/kernel/engine") {
		t.Error("go list did not name the kernel, so the check proved nothing")
	}
}

// The panic handler reads the frames of a real stack.
func TestStackFramesNamesFunctions(t *testing.T) {
	var frames []string
	func() {
		defer func() {
			recover()
			frames = stackFrames([]byte("goroutine 1 [running]:\nruntime/debug.Stack()\n\t/x/stack.go:26 +0x5e\nmain.handlePanic({0x1, 0x2})\n\t/x/telemetry.go:1\npanic({0x1, 0x2})\n\t/x/panic.go:1\nmain.inspectSources(...)\n\t/x/check.go:2\nmain.main()\n\t/x/main.go:3\n"))
		}()
		panic("x")
	}()
	want := []string{"main.inspectSources", "main.main"}
	if strings.Join(frames, ",") != strings.Join(want, ",") {
		t.Errorf("frames %v, want %v", frames, want)
	}
}

// compile-time check that the test helpers use io.
var _ = io.Discard
