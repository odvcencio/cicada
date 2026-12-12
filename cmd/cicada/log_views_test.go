package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fixtureRun is one run line of the fixture store.
func fixtureRun(id, at, command string, exit int, errorCode, session, binary, result string) string {
	return fmt.Sprintf(`{"schema":"cicada.run.v1","id":%q,"at":%q,"session":%q,"actor":"claude","via":"cli",`+
		`"binary":{"version":"dev","revision":%q,"modified":false,"sound_revision":2},"command":%q,"args":[],"cwd":".",`+
		`"score":{"path":"main.cicada","revision":"%064d"},"exit":%d,"error_code":%q,"wall_ms":%d,"result":%s}`,
		id, at, session, binary, command, 7, exit, errorCode, 40+exit*100, result)
}

// logFixture makes a project folder whose store holds four runs and one line
// that cannot be read, makes it the working folder, and points the state
// folder at an empty one. It returns the project folder.
func logFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	store := filepath.Join(dir, ".cicada", "telemetry")
	if err := os.MkdirAll(store, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cicada.mod"), []byte("project demo\ncicada 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	lines := []string{
		fixtureRun("5e6f708192a3b4c5", "2026-12-08T14:05:12.000Z", "apply", 1, "intent_refused", "s1", "58f19b05a1c2", `{"gate":"apply","passed":false,"written":false,"refused":[{"index":0,"kind":"rename"}]}`),
		fixtureRun("1a2b3c4d5e6f7081", "2026-12-08T14:02:40.000Z", "check", 0, "", "s1", "58f19b05a1c2", `{"gate":"check","passed":true,"valid":true,"errors":0,"warnings":0}`),
		fixtureRun("1a2b9999aaaabbbb", "2026-12-08T14:03:00.000Z", "theory", 0, "", "s1", "58f19b05a1c2", `{"gate":"theory","passed":false,"warn":1,"info":0,"codes":["x"]}`),
		fixtureRun("6f708192a3b4c5d6", "2026-12-07T09:30:00.000Z", "render", 1, "loudness_target_missed", "", "3a4cfa79b210", `{"gate":"render","passed":false,"audio_seconds":10}`),
		"this is not a run line",
	}
	if err := os.WriteFile(filepath.Join(store, "runs.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CICADA_STATE_DIR", t.TempDir())
	t.Setenv("CICADA_TELEMETRY", "on")
	t.Chdir(dir)
	return dir
}

func runLog(args ...string) (stdout, stderr string, code int) {
	var out, errOut bytes.Buffer
	code = logCommand(args, &out, &errOut)
	return out.String(), errOut.String(), code
}

func TestLogViewsText(t *testing.T) {
	logFixture(t)
	cases := []struct {
		args []string
		want []string
		not  []string
	}{
		{[]string{"--utc"}, []string{"runs: 4 shown of 4; 1 line skipped", "2026-12-07 09:30:00  6f708192  render", "FAIL loudness_target_missed", "PASS"}, nil},
		{[]string{"--failed", "--utc"}, []string{"runs: 2 shown of 2"}, []string{"check"}},
		{[]string{"--command", "check", "--utc"}, []string{"runs: 1 shown of 1"}, []string{"render"}},
		{[]string{"--last", "1", "--utc"}, []string{"runs: 1 shown of 4"}, nil},
		{[]string{"--since", "1h", "--utc"}, []string{"runs: 0 shown of 0"}, nil},
		{[]string{"show", "last", "--utc"}, []string{"run 5e6f708192a3b4c5  apply  2026-12-08 14:05:12", "error code intent_refused", `"schema": "cicada.run.v1"`}, nil},
		{[]string{"show", "6f70", "--utc"}, []string{"run 6f708192a3b4c5d6  render"}, nil},
		{[]string{"session", "s1", "--utc"}, []string{"session s1  actor claude", "3 runs, 0 edits written, 1 edit refused", "gates: check 1 of 1, theory 0 of 1, apply 0 of 1"}, nil},
		{[]string{"session", "--utc"}, []string{"session s1"}, nil},
		{[]string{"trend", "--utc"}, []string{"all commands: 4 runs, 2026-12-07 to 2026-12-08, by binary revision in order of first use", "3a4cfa79b210", "58f19b05a1c2"}, nil},
		{[]string{"trend", "--by", "day", "--command", "render", "--utc"}, []string{"render: 1 run, 2026-12-07 to 2026-12-07, by day", "2026-12-07"}, nil},
		{[]string{"path"}, []string{"project store of", "telemetry is on", "runs.jsonl"}, nil},
	}
	for _, c := range cases {
		stdout, stderr, code := runLog(c.args...)
		if code != 0 {
			t.Errorf("log %v exited %d: %s", c.args, code, stderr)
			continue
		}
		for _, want := range c.want {
			if !strings.Contains(stdout, want) {
				t.Errorf("log %v lacks %q:\n%s", c.args, want, stdout)
			}
		}
		for _, not := range c.not {
			if strings.Contains(stdout, not) {
				t.Errorf("log %v holds %q:\n%s", c.args, not, stdout)
			}
		}
	}
}

func TestLogViewsJSON(t *testing.T) {
	logFixture(t)
	cases := []struct {
		args   []string
		schema string
		check  func(t *testing.T, doc map[string]any)
	}{
		{[]string{"--json"}, "cicada.log.runs.v1", func(t *testing.T, doc map[string]any) {
			runs := doc["runs"].([]any)
			if len(runs) != 4 || doc["total"] != float64(4) || runs[0].(map[string]any)["id"] != "6f708192a3b4c5d6" {
				t.Errorf("runs: %v", doc)
			}
		}},
		{[]string{"--json", "--failed", "--last", "1"}, "cicada.log.runs.v1", func(t *testing.T, doc map[string]any) {
			runs := doc["runs"].([]any)
			if len(runs) != 1 || doc["total"] != float64(2) {
				t.Errorf("runs: %v", doc)
			}
		}},
		{[]string{"show", "last", "--json"}, "cicada.log.show.v1", func(t *testing.T, doc map[string]any) {
			if run := doc["run"].(map[string]any); run["schema"] != "cicada.run.v1" || run["command"] != "apply" {
				t.Errorf("run: %v", run)
			}
		}},
		{[]string{"session", "s1", "--json", "--utc"}, "cicada.log.session.v1", func(t *testing.T, doc map[string]any) {
			session := doc["session"].(map[string]any)
			if session["id"] != "s1" || session["runs"] != float64(3) || session["edits_refused"] != float64(1) || len(doc["timeline"].([]any)) != 3 {
				t.Errorf("session: %v", doc)
			}
		}},
		{[]string{"trend", "--json", "--utc"}, "cicada.log.trend.v1", func(t *testing.T, doc map[string]any) {
			if doc["runs"] != float64(4) || len(doc["rows"].([]any)) != 2 || doc["by"] != "binary" {
				t.Errorf("trend: %v", doc)
			}
		}},
		{[]string{"path", "--json"}, "cicada.log.store.v1", func(t *testing.T, doc map[string]any) {
			if doc["scope"] != "project" || doc["writable"] != true || doc["enabled"] != true || len(doc["files"].([]any)) != 1 {
				t.Errorf("store: %v", doc)
			}
		}},
	}
	for _, c := range cases {
		stdout, stderr, code := runLog(c.args...)
		if code != 0 {
			t.Errorf("log %v exited %d: %s", c.args, code, stderr)
			continue
		}
		doc := decodeObject(t, stdout)
		skipped, hasSkipped := doc["skipped"]
		if doc["schema"] != c.schema || doc["ok"] != true || !hasSkipped {
			t.Errorf("log %v: schema, ok or skipped is wrong: %s", c.args, stdout)
		}
		if skipped != float64(1) && c.args[0] != "path" {
			t.Errorf("log %v: skipped = %v, want 1", c.args, skipped)
		}
		c.check(t, doc)
	}
}

func TestLogRefusalsHaveACodeAndAnExitStatus(t *testing.T) {
	dir := logFixture(t)
	cases := []struct {
		args   []string
		code   int
		schema string
		errors string
	}{
		{[]string{"nonsense"}, 2, "cicada.log.runs.v1", "usage"},
		{[]string{"show"}, 2, "cicada.log.show.v1", "usage"},
		{[]string{"show", "a", "b"}, 2, "cicada.log.show.v1", "usage"},
		{[]string{"session", "a", "b"}, 2, "cicada.log.session.v1", "usage"},
		{[]string{"path", "extra"}, 2, "cicada.log.store.v1", "usage"},
		{[]string{"--last", "-1"}, 2, "cicada.log.runs.v1", "usage"},
		{[]string{"--since", "banana"}, 2, "cicada.log.runs.v1", "usage"},
		{[]string{"--bogus"}, 2, "cicada.log.runs.v1", "usage"},
		{[]string{"trend", "--by", "week"}, 2, "cicada.log.trend.v1", "usage"},
		{[]string{"prune", "--keep-days", "-3"}, 2, "cicada.log.store.v1", "usage"},
		{[]string{"show", "ffff"}, 1, "cicada.log.show.v1", "unknown_run"},
		{[]string{"show", "1a2b"}, 1, "cicada.log.show.v1", "unknown_run"}, // the prefix names two runs
		{[]string{"session", "nobody"}, 1, "cicada.log.session.v1", "unknown_session"},
	}
	check := func(label string) {
		for _, c := range cases {
			stdout, stderr, code := runLog(append(append([]string{}, c.args...), "--json")...)
			if code != c.code {
				t.Errorf("%s: log %v exited %d, want %d", label, c.args, code, c.code)
			}
			doc := decodeObject(t, stdout)
			failure, _ := doc["error"].(map[string]any)
			if doc["schema"] != c.schema || doc["ok"] != false || doc["skipped"] == nil || failure["code"] != c.errors || failure["message"] == "" {
				t.Errorf("%s: log %v printed %s", label, c.args, stdout)
			}
			if !strings.Contains(stderr, "cicada log:") {
				t.Errorf("%s: log %v printed nothing on standard error", label, c.args)
			}
			// Without --json the same refusal prints no document.
			plain, _, plainCode := runLog(c.args...)
			if plainCode != c.code || plain != "" {
				t.Errorf("%s: log %v without --json exited %d with %q", label, c.args, plainCode, plain)
			}
		}
	}
	check("fixture")
	// A store file that cannot be read is store_unreadable, exit 1.
	runs := filepath.Join(dir, ".cicada", "telemetry", "runs.jsonl")
	if err := os.Remove(runs); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(runs, 0o700); err != nil {
		t.Fatal(err)
	}
	stdout, _, code := runLog("--json")
	doc := decodeObject(t, stdout)
	failure, _ := doc["error"].(map[string]any)
	if code != 1 || failure["code"] != "store_unreadable" || doc["schema"] != "cicada.log.runs.v1" {
		t.Errorf("an unreadable store: exit %d, %s", code, stdout)
	}
}

// An empty store prints an empty list and exits 0.
func TestLogOfAnEmptyStore(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CICADA_STATE_DIR", t.TempDir())
	t.Chdir(dir)
	for _, args := range [][]string{{"--json"}, {"session", "--json"}, {"trend", "--json"}, {"path", "--json"}} {
		stdout, _, code := runLog(args...)
		doc := decodeObject(t, stdout)
		if code != 0 || doc["ok"] != true {
			t.Errorf("log %v: exit %d, %s", args, code, stdout)
		}
	}
	stdout, _, _ := runLog()
	if !strings.Contains(stdout, "runs: 0 shown of 0") {
		t.Errorf("empty list: %q", stdout)
	}
}

// off and on write and remove the marker, in the user store with --user, and
// prune removes the lines older than the age it is given.
func TestLogOffOnAndPrune(t *testing.T) {
	dir := logFixture(t)
	state := os.Getenv("CICADA_STATE_DIR")
	enabled := func(args ...string) (bool, string) {
		stdout, _, code := runLog(append(args, "path", "--json")...)
		if code != 0 {
			t.Fatalf("path: exit %d", code)
		}
		doc := decodeObject(t, stdout)
		reason, _ := doc["reason"].(string)
		return doc["enabled"] == true, reason
	}
	if on, _ := enabled(); !on {
		t.Fatal("telemetry starts off")
	}
	if _, _, code := runLog("off"); code != 0 {
		t.Fatalf("off: exit %d", code)
	}
	if on, reason := enabled(); on || reason != "marker" {
		t.Errorf("after off: enabled %v, reason %q", on, reason)
	}
	if _, err := os.Stat(filepath.Join(dir, ".cicada", "telemetry", "off")); err != nil {
		t.Errorf("no marker file: %v", err)
	}
	if _, _, code := runLog("on"); code != 0 {
		t.Fatalf("on: exit %d", code)
	}
	if on, _ := enabled(); !on {
		t.Error("on did not remove the marker")
	}
	// --user acts on the user store, and the project store then reports it.
	if _, _, code := runLog("off", "--user"); code != 0 {
		t.Fatalf("off --user: exit %d", code)
	}
	if _, err := os.Stat(filepath.Join(state, "telemetry", "off")); err != nil {
		t.Errorf("no user marker: %v", err)
	}
	if on, reason := enabled(); on || reason != "user_marker" {
		t.Errorf("after off --user: enabled %v, reason %q", on, reason)
	}
	if _, _, code := runLog("on", "--user"); code != 0 {
		t.Fatalf("on --user: exit %d", code)
	}
	// Reading works with writing off.
	t.Setenv("CICADA_TELEMETRY", "off")
	if _, _, code := runLog("--json"); code != 0 {
		t.Errorf("reading with telemetry off: exit %d", code)
	}
	t.Setenv("CICADA_TELEMETRY", "on")

	// Prune drops the line that is not JSON, and keeps the four runs.
	stdout, _, code := runLog("prune", "--keep-days", "100000", "--json")
	doc := decodeObject(t, stdout)
	if code != 0 || doc["schema"] != "cicada.log.store.v1" || doc["removed"] != float64(1) || doc["kept"] != float64(4) {
		t.Errorf("prune a lot of days: exit %d, %s", code, stdout)
	}
	stdout, _, code = runLog("prune", "--keep-days", "0")
	if code != 0 || !strings.Contains(stdout, "kept 0 lines, removed") {
		t.Errorf("prune everything: exit %d, %q", code, stdout)
	}
	if stdout, _, _ := runLog(); !strings.Contains(stdout, "runs: 0 shown of 0") {
		t.Errorf("after prune: %q", stdout)
	}
}

func TestParseSince(t *testing.T) {
	for text, want := range map[string]string{"": "0s", "90m": "1h30m0s", "36h": "36h0m0s", "7d": "168h0m0s", "2w": "336h0m0s"} {
		got, err := parseSince(text)
		if err != nil || got.String() != want {
			t.Errorf("parseSince(%q) = %v, %v; want %s", text, got, err, want)
		}
	}
	for _, text := range []string{"x", "0d", "-1h", "1.5d", "d"} {
		if _, err := parseSince(text); err == nil {
			t.Errorf("parseSince(%q) was accepted", text)
		}
	}
}

// Days and weeks past what a time.Duration can hold are refused instead of
// wrapping into a negative or future-pointing window.
func TestParseSinceRefusesOverflow(t *testing.T) {
	for _, text := range []string{"106751d", "15250w"} {
		if d, err := parseSince(text); err != nil || d <= 0 {
			t.Errorf("parseSince(%q) = %v, %v; want a positive duration", text, d, err)
		}
	}
	for _, text := range []string{"106752d", "15251w", "9223372036854775807d", "9223372036854775807w"} {
		if d, err := parseSince(text); err == nil {
			t.Errorf("parseSince(%q) = %v; want a refusal", text, d)
		}
	}
}

func TestLogPruneRefusesKeepDaysPastDurationRange(t *testing.T) {
	isolateState(t)
	t.Chdir(t.TempDir())
	var stdout, stderr bytes.Buffer
	code := logCommand([]string{"prune", "--keep-days", "106752"}, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "--keep-days must be at most 106751") {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
}
