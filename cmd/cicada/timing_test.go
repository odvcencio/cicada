package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"m31labs.dev/cicada/internal/runlog"
	"m31labs.dev/cicada/internal/stagetime"
)

// The tests of the stage spans, of --timing and of cicada log slow. The ones
// that need a whole process use runLogChild (see log_test.go).

// timingProject makes a project with an edit.json that previews one change,
// and returns its folder and the environment of the child. off turns the
// run log off, which stops the recording of spans too.
func timingProject(t *testing.T, off bool) (string, []string) {
	t.Helper()
	demo, env := logProject(t)
	source, err := os.ReadFile(filepath.Join(demo, "main.cicada"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(source)
	edit := `{"version":1,"revision":"` + hex.EncodeToString(sum[:]) + `","intents":[{"kind":"setparam","entity":"param:bass.level","value":"6dB"}]}`
	if err := os.WriteFile(filepath.Join(demo, "edit.json"), []byte(edit), 0o644); err != nil {
		t.Fatal(err)
	}
	if off {
		env = append(env, "CICADA_TELEMETRY=off")
	}
	return demo, env
}

// timingCommandTable is the table of commands the tests run: the arguments, and
// the spans the design says the command records.
var timingCommandTable = []struct {
	name  string
	args  []string
	spans []string
}{
	{"check", []string{"check", "--json", "main.cicada"}, []string{"inspect", "inspect.read", "inspect.parse", "inspect.semantic", "inspect.compile"}},
	{"theory", []string{"theory", "--json", "main.cicada"}, []string{"inspect", "theory.read"}},
	{"prove", []string{"prove", "--json", "main.cicada"}, []string{"inspect", "theory.read", "analyze.compile", "analyze.stems", "analyze.measure", "analyze.pitch", "prove.judge"}},
	{"audition", []string{"audition", "main.cicada", "--json", "-o", "pictures"}, []string{"inspect", "analyze.compile", "analyze.stems", "analyze.measure", "audition.pictures"}},
	{"render", []string{"render", "main.cicada", "-o", "mix.wav", "--bars", "2", "--jobs", "1", "--json"}, []string{"inspect", "render.synthesize", "render.measure", "describe"}},
	{"render normalize", []string{"render", "main.cicada", "-o", "mix.wav", "--bars", "2", "--jobs", "1", "--normalize", "--json"}, []string{"render.synthesize", "render.normalize.preview", "render.normalize.final", "render.measure", "describe"}},
	{"render loudness", []string{"render", "main.cicada", "-o", "mix.wav", "--bars", "2", "--jobs", "1", "--loudness", "-14", "--json"}, []string{"render.pass.1.synthesize", "render.pass.1.measure", "render.copy_best", "describe"}},
	{"render true peak", []string{"render", "main.cicada", "-o", "mix.wav", "--bars", "2", "--jobs", "1", "--true-peak-max", "-1", "--json"}, []string{"render.pass.1.synthesize", "render.pass.1.measure", "describe"}},
	{"render flac", []string{"render", "main.cicada", "-o", "mix.flac", "--bars", "1", "--jobs", "1", "--json"}, []string{"render.synthesize", "describe", "deliver"}},
	{"stems", []string{"stems", "main.cicada", "-o", "stems", "--bars", "1", "--jobs", "1", "--json"}, []string{"inspect", "render.stems", "describe"}},
	{"apply", []string{"apply", "main.cicada", "edit.json", "--write", "--json"}, []string{"apply.plan", "apply.write", "apply.log"}},
}

// The documents of every command that records spans are the same with
// recording on and off.
func TestStageRecordingKeepsDocumentsByteIdentical(t *testing.T) {
	on, onEnv := timingProject(t, false)
	off, offEnv := timingProject(t, true)
	for _, c := range timingCommandTable {
		t.Run(c.name, func(t *testing.T) {
			got := runLogChild(t, on, onEnv, c.args...)
			want := runLogChild(t, off, offEnv, c.args...)
			if got.code != want.code {
				t.Fatalf("exit %d with recording, %d without\n%s\n%s", got.code, want.code, got.stderr, want.stderr)
			}
			// A write receipt carries its random request_id; two runs of
			// the same logical write in twin projects differ only there.
			stripRequestID := func(out string) string {
				var lines []string
				for _, line := range strings.Split(out, "\n") {
					if strings.Contains(line, `"request_id":`) {
						continue
					}
					lines = append(lines, line)
				}
				return strings.Join(lines, "\n")
			}
			gotStdout, wantStdout := got.stdout, want.stdout
			if c.args[0] == "render" || c.args[0] == "stems" {
				gotStdout = normalizeRenderRootPaths(gotStdout, on)
				wantStdout = normalizeRenderRootPaths(wantStdout, off)
			}
			if stripRequestID(gotStdout) != stripRequestID(wantStdout) {
				t.Errorf("the document differs with recording on:\n%s\nand off:\n%s", got.stdout, want.stdout)
			}
			if strings.Contains(got.stdout, `"timing"`) {
				t.Errorf("a document has a timing key without --timing")
			}
		})
	}
}

var renderRootField = regexp.MustCompile(`"(?:asset_root|pack_root)"\s*:\s*"(?:\\.|[^"\\])*"`)

// normalizeRenderRootPaths removes only this fixture's differing project
// paths from the two root fields in render receipts.
func normalizeRenderRootPaths(out, project string) string {
	if abs, err := filepath.Abs(project); err == nil {
		project = abs
	}
	project = filepath.Clean(project)
	return renderRootField.ReplaceAllStringFunc(out, func(field string) string {
		colon := strings.IndexByte(field, ':')
		prefix, value := field[:colon+1], field[colon+1:]
		quote := strings.IndexByte(value, '"')
		var root string
		if err := json.Unmarshal([]byte(value[quote:]), &root); err != nil || filepath.Clean(root) != project {
			return field
		}
		return prefix + value[:quote] + `"<project-root>"`
	})
}

// For each command, the run line holds the spans the design names, every name
// is in the library's catalog, a child lies inside its parent, and the spans
// that no other span holds add up to no more than the wall time.
func TestRunLinesHoldTheStageSpansOfEachCommand(t *testing.T) {
	demo, env := timingProject(t, false)
	store := projectStore(demo)
	for _, c := range timingCommandTable {
		t.Run(c.name, func(t *testing.T) {
			before := len(runLinesIn(t, store))
			if r := runLogChild(t, demo, env, c.args...); r.code != 0 {
				t.Fatalf("exit %d: %s", r.code, r.stderr)
			}
			lines := runLinesIn(t, store)
			if len(lines) != before+1 {
				t.Fatalf("%d run lines, want %d", len(lines), before+1)
			}
			line := lines[len(lines)-1]
			names := map[string]bool{}
			for _, s := range line.Stages {
				names[s.Name] = true
				if !runlog.KnownStage(s.Name) {
					t.Errorf("the span %q is not in the catalog", s.Name)
				}
			}
			for _, want := range c.spans {
				if !names[want] {
					t.Errorf("no %q span in %v", want, stageNames(line.Stages))
				}
			}
			checkSpanShape(t, line)
		})
	}
}

func runLinesIn(t *testing.T, store string) []runlog.Line {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(store, "runs.jsonl"))
	if err != nil {
		return nil
	}
	var lines []runlog.Line
	for _, raw := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var line runlog.Line
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			t.Fatalf("%v\n%s", err, raw)
		}
		lines = append(lines, line)
	}
	return lines
}

func stageNames(stages []runlog.Stage) []string {
	names := make([]string, len(stages))
	for i, s := range stages {
		names[i] = s.Name
	}
	return names
}

func checkSpanShape(t *testing.T, line runlog.Line) {
	t.Helper()
	const slack = 0.01 // ms: the spans are rounded to a microsecond
	holds := func(outer, inner runlog.Stage) bool {
		return float64(outer.StartMS) <= float64(inner.StartMS)+slack &&
			float64(outer.StartMS)+float64(outer.MS) >= float64(inner.StartMS)+float64(inner.MS)-slack
	}
	var topLevel float64
	for i, s := range line.Stages {
		// A child lies inside a span of the name before its last dot.
		if cut := strings.LastIndex(s.Name, "."); cut > 0 {
			parent := s.Name[:cut]
			var candidates, inside int
			for _, p := range line.Stages {
				if p.Name == parent {
					candidates++
					if holds(p, s) {
						inside++
					}
				}
			}
			if candidates > 0 && inside == 0 {
				t.Errorf("the span %q at %.3f ms (%.3f ms) lies outside every %q span", s.Name, float64(s.StartMS), float64(s.MS), parent)
			}
		}
		held := false
		for j, o := range line.Stages {
			if i != j && holds(o, s) && (!holds(s, o) || j < i) {
				held = true
			}
		}
		if !held {
			topLevel += float64(s.MS)
		}
	}
	if topLevel > line.WallMS+slack {
		t.Errorf("the top-level spans add up to %.3f ms, more than the wall time %.3f ms", topLevel, line.WallMS)
	}
}

// The acceptance command of the design: a loudness render with two lanes and
// --timing has the spans, the key timing comes last, and the rest of the
// document is the one the command writes without the flag.
func TestTimingFlagOnALoudnessRender(t *testing.T) {
	demo, env := timingProject(t, false)
	args := []string{"render", "main.cicada", "-o", "mix.wav", "--bars", "2", "--loudness", "-14", "--jobs", "2", "--json"}
	plain := runLogChild(t, demo, env, args...)
	timed := runLogChild(t, demo, env, append(append([]string{}, args...), "--timing")...)
	if plain.code != timed.code {
		t.Fatalf("exit %d and %d\n%s", plain.code, timed.code, timed.stderr)
	}
	var plainDoc, timedDoc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(plain.stdout), &plainDoc); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(timed.stdout), &timedDoc); err != nil {
		t.Fatalf("%v\n%s", err, timed.stdout)
	}
	if _, ok := plainDoc["timing"]; ok {
		t.Fatal("the document without --timing has a timing key")
	}
	keys := topLevelKeys(t, timed.stdout)
	if keys[len(keys)-1] != "timing" {
		t.Errorf("timing is not the last key: %v", keys)
	}
	var timing struct {
		RunID        string  `json:"run_id"`
		WallMS       float64 `json:"wall_ms"`
		PeakRSSBytes *int64  `json:"peak_rss_bytes"`
		Stages       []struct {
			Name string `json:"name"`
		} `json:"stages"`
	}
	if err := json.Unmarshal(timedDoc["timing"], &timing); err != nil {
		t.Fatal(err)
	}
	if timing.RunID == "" || timing.WallMS <= 0 {
		t.Errorf("run id %q, wall %v", timing.RunID, timing.WallMS)
	}
	have := map[string]bool{}
	for _, s := range timing.Stages {
		have[s.Name] = true
	}
	for _, want := range []string{"inspect", "render.pass.1.synthesize", "render.pass.1.measure"} {
		if !have[want] {
			t.Errorf("timing.stages has no %q: %v", want, timing.Stages)
		}
	}
	// Every other key is as it is without the flag.
	delete(timedDoc, "timing")
	// How the lanes were used depends on the load of the machine, so the lane
	// fields, which the document embeds at its top level, are left out of
	// both documents. Their names come from the type.
	for _, key := range laneKeys() {
		delete(plainDoc, key)
		delete(timedDoc, key)
	}
	if _, ok := plainDoc["lanes_peak"]; ok {
		t.Fatal("the lane keys were not removed")
	}
	for key, value := range plainDoc {
		if !bytes.Equal(value, timedDoc[key]) {
			t.Errorf("key %q differs:\n%s\n%s", key, value, timedDoc[key])
		}
	}
}

// With telemetry off, --timing still prints the numbers, and the run id is
// empty. Without --json it prints a table on standard error and leaves the
// command's own output alone.
func TestTimingFlagWorksWithTelemetryOff(t *testing.T) {
	demo, env := timingProject(t, true)
	r := runLogChild(t, demo, env, "check", "--json", "--timing", "main.cicada")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	var doc struct {
		Timing struct {
			RunID  string `json:"run_id"`
			Stages []struct {
				Name string `json:"name"`
			} `json:"stages"`
		} `json:"timing"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
		t.Fatalf("%v\n%s", err, r.stdout)
	}
	if doc.Timing.RunID != "" || len(doc.Timing.Stages) == 0 {
		t.Errorf("run id %q, %d stages", doc.Timing.RunID, len(doc.Timing.Stages))
	}
	if _, err := os.Stat(projectStore(demo)); err == nil {
		if lines := runLinesIn(t, projectStore(demo)); len(lines) > 1 {
			t.Errorf("telemetry is off but %d run lines were written", len(lines))
		}
	}

	text := runLogChild(t, demo, env, "check", "--timing", "main.cicada")
	plain := runLogChild(t, demo, env, "check", "main.cicada")
	if text.stdout != plain.stdout {
		t.Errorf("--timing changed the output:\n%q\n%q", text.stdout, plain.stdout)
	}
	if !strings.Contains(text.stderr, "inspect.parse") || !strings.Contains(text.stderr, "timing:") {
		t.Errorf("no stage table on standard error:\n%s", text.stderr)
	}
	if strings.Contains(plain.stderr, "timing:") {
		t.Errorf("a stage table without --timing:\n%s", plain.stderr)
	}
}

// A render with two lanes or more puts per-track times in its run line, that
// add up to no more than the lanes times the wall time of the synthesis, and
// cicada log slow shows them. A render with one lane records none, and the
// view says so in words.
func TestLaneTimingsInTheRunLineAndTheSlowView(t *testing.T) {
	demo, env := timingProject(t, false)
	store := projectStore(demo)
	run := func(jobs string) runlog.Line {
		args := []string{"render", "main.cicada", "-o", "mix.wav", "--bars", "2", "--jobs", jobs, "--json"}
		if r := runLogChild(t, demo, env, args...); r.code != 0 {
			t.Fatalf("exit %d: %s", r.code, r.stderr)
		}
		lines := runLinesIn(t, store)
		return lines[len(lines)-1]
	}
	wide := run("2")
	if wide.Lanes == nil || len(wide.Lanes.Tracks) == 0 || wide.Lanes.Lanes < 2 {
		t.Fatalf("no lane timings in %+v", wide.Lanes)
	}
	var synth float64
	for _, s := range wide.Stages {
		if s.Name == "render.synthesize" {
			synth = float64(s.MS)
		}
	}
	var sum float64
	for _, track := range wide.Lanes.Tracks {
		sum += float64(track.MS)
	}
	if limit := float64(wide.Lanes.Lanes) * synth; synth == 0 || sum > limit {
		t.Errorf("tracks took %.3f ms in all; %d lanes for the %.3f ms synthesis allow %.3f ms", sum, wide.Lanes.Lanes, synth, limit)
	}
	slow := runLogChild(t, demo, env, "log", "slow", "--command", "render")
	if slow.code != 0 || !strings.Contains(slow.stdout, "slowest tracks (ms):") || !strings.Contains(slow.stdout, "render.synthesize") {
		t.Errorf("slow view (exit %d):\n%s%s", slow.code, slow.stdout, slow.stderr)
	}

	narrow := run("1")
	if narrow.Lanes != nil {
		t.Errorf("a render with one lane has lane timings: %+v", narrow.Lanes)
	}
	slow = runLogChild(t, demo, env, "log", "slow", "--command", "render")
	if !strings.Contains(slow.stdout, "this render ran on one lane, so it has no lane timings") {
		t.Errorf("the view does not say there are no lane timings:\n%s", slow.stdout)
	}
}

// The fixture of the slow view: one render with spans and lanes, one check
// without spans.
func slowFixture(t *testing.T) string {
	t.Helper()
	dir := logFixture(t)
	render := `{"schema":"cicada.run.v1","id":"7a8b9c0d1e2f3041","at":"2026-12-09T10:00:00.000Z","session":"","actor":"cli","via":"cli",` +
		`"binary":{"version":"dev","revision":"58f19b05a1c2","modified":false,"sound_revision":2},"command":"render","args":["main.cicada"],"cwd":".",` +
		`"score":{"path":"main.cicada","revision":"` + strings.Repeat("0", 64) + `"},"exit":0,"error_code":"","wall_ms":200,` +
		`"stages":[{"name":"inspect","start_ms":0.5,"ms":20},{"name":"inspect.parse","start_ms":1,"ms":10},{"name":"render.synthesize","start_ms":22,"ms":170}],` +
		`"lanes":{"jobs":4,"lanes":4,"lanes_peak":4,"segment_ms":160,"wait_ms":5,"critical_ms":150,"work_ms":400,"mix_ms":9,"tracks":[{"track":"bass","ms":90},{"track":"pad","ms":140},{"track":"drums","ms":60}]},` +
		`"result":{"gate":"render","passed":true,"audio_seconds":10}}`
	store := filepath.Join(dir, ".cicada", "telemetry", "runs.jsonl")
	data, err := os.ReadFile(store)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store, append(data, []byte(render+"\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestLogSlowView(t *testing.T) {
	slowFixture(t)
	out, errOut, code := runLog("slow", "--command", "render", "--utc")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	for _, want := range []string{"run 7a8b9c0d", "render.synthesize", "(outside a stage)", "lanes: 4 of 4 jobs", "slowest tracks (ms): pad 140, bass 90, drums 60", "note: track pad takes 140 ms of the 150 ms critical path"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	// The slowest span comes first among the rows.
	if strings.Index(out, "render.synthesize") > strings.Index(out, "inspect.parse") {
		t.Errorf("the slowest stage is not first:\n%s", out)
	}

	out, _, code = runLog("slow", "last", "--utc", "--json")
	var doc runlog.SlowDoc
	if code != 0 || json.Unmarshal([]byte(out), &doc) != nil || doc.Schema != "cicada.log.slow.v1" || !doc.OK || doc.Run.ID != "7a8b9c0d1e2f3041" || doc.Lanes == nil {
		t.Errorf("slow --json (exit %d): %s", code, out)
	}
	// A run without spans says so in words.
	out, _, code = runLog("slow", "1a2b3c4d", "--utc")
	if code != 0 || !strings.Contains(out, "no stage timings in this run: only the wall time was recorded") {
		t.Errorf("a run without spans (exit %d):\n%s", code, out)
	}

	out, errOut, code = runLog("slow", "nope", "--json")
	if code != 1 || !strings.Contains(out, `"unknown_run"`) {
		t.Errorf("an unknown run: exit %d\n%s%s", code, out, errOut)
	}
	_, _, code = runLog("slow", "--command", "nosuchcommand")
	if code != 1 {
		t.Errorf("no run of the command: exit %d, want 1", code)
	}
	for _, args := range [][]string{{"slow", "--failed"}, {"slow", "--last", "2"}, {"slow", "--since", "1d"}, {"slow", "a", "b"}, {"slow", "7a8b", "--command", "render"}} {
		if _, _, code := runLog(args...); code != 2 {
			t.Errorf("cicada log %s: exit %d, want 2", strings.Join(args, " "), code)
		}
	}
}

// The stage spans of a check cost at most 100 allocations in all, counted
// around the telemetry (a run, its spans and its line), not the command.
func TestStageTelemetryAllocationBudget(t *testing.T) {
	dir := t.TempDir()
	score := filepath.Join(dir, "main.cicada")
	if err := os.WriteFile(score, []byte("cicada 2\ninstrument lead { voice mono { out = sine(pitch) * 0.3 } }\ntrack voice lead {}\npattern p { c4 e4 g4 . }\nscene main { voice = p }\nsong { main }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	options := runlog.Options{StateDir: func() (string, error) { return filepath.Join(dir, "state"), nil }}
	withRun := func() {
		run := runlog.BeginWith(options, []string{"cicada", "check", score}, "cli")
		run.RecordStages()
		runlog.SetCurrent(run)
		if _, err := inspectScore(score); err != nil {
			t.Fatal(err)
		}
		run.Finish(0)
		runlog.SetCurrent(nil)
	}
	without := func() {
		if _, err := inspectScore(score); err != nil {
			t.Fatal(err)
		}
	}
	withRun() // the first run creates the store
	recorded := testing.AllocsPerRun(20, withRun)
	bare := testing.AllocsPerRun(20, without)
	if cost := recorded - bare; cost > 100 {
		t.Errorf("telemetry costs %.0f allocations in a check (%.0f with it, %.0f without); the budget is 100", cost, recorded, bare)
	}
	t.Logf("telemetry costs %.0f allocations in a check", recorded-bare)
}

// With no recorder installed, a span costs no allocation, also the spans of
// a pass, whose names hold a number.
func TestDisabledSpansAllocateNothing(t *testing.T) {
	if stagetime.Enabled() {
		t.Fatal("a recorder is installed")
	}
	start := runStart
	cases := map[string]func(){
		"render.synthesize": func() { stagetime.Start("render.synthesize")() },
		"pass measure":      func() { startPassSpan(7, "measure")() },
		"pass span":         func() { recordPassSpan(7, true, start) },
		"copy_best":         func() { stagetime.Start("render.copy_best")() },
	}
	for name, run := range cases {
		if allocs := testing.AllocsPerRun(100, run); allocs != 0 {
			t.Errorf("%s: %.0f allocations with no recorder", name, allocs)
		}
	}
}

// The kernel imports neither telemetry package; the packages that render and
// analyze may import the span package and no other.
func TestTelemetryImportsStayWhereTheyBelong(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go command")
	}
	deps := func(patterns ...string) string {
		cmd := exec.Command("go", append([]string{"list", "-deps"}, patterns...)...)
		cmd.Dir = filepath.Join("..", "..")
		cmd.Env = append(os.Environ(), "GOWORK=off")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go list: %v\n%s", err, out)
		}
		return string(out)
	}
	kernel := deps("./kernel/...")
	for _, banned := range []string{"internal/runlog", "internal/stagetime"} {
		if strings.Contains(kernel, "cicada/"+banned+"\n") {
			t.Errorf("kernel imports %s", banned)
		}
	}
	others := deps("./render/...", "./host/...", "./project/...", "./notation/...")
	if strings.Contains(others, "cicada/internal/runlog\n") {
		t.Error("render, host, project or notation imports internal/runlog")
	}
}

// --timing is taken out of the arguments of the commands that record spans,
// and of no other command; an MCP tool takes no such argument.
func TestTimingFlagIsTakenOutOfTheArguments(t *testing.T) {
	for _, c := range []struct {
		args   []string
		want   string
		wanted bool
	}{
		{[]string{"cicada", "check", "--timing", "a.cicada", "--json"}, "cicada check a.cicada --json", true},
		{[]string{"cicada", "check", "a.cicada", "--timing=true"}, "cicada check a.cicada", true},
		{[]string{"cicada", "check", "a.cicada", "--timing=false"}, "cicada check a.cicada", false},
		{[]string{"cicada", "styles", "--timing"}, "cicada styles --timing", false},
		{[]string{"cicada", "check", "a.cicada"}, "cicada check a.cicada", false},
		{[]string{"cicada", "--timing"}, "cicada --timing", false},
	} {
		got, wanted := takeTimingFlag(c.args)
		if strings.Join(got, " ") != c.want || wanted != c.wanted || timingOn() {
			t.Errorf("%q: got %q, wanted %v, timing on %v", c.args, got, wanted, timingOn())
		}
	}
	// A value that is not true or false stays, for the command to refuse.
	for _, bad := range []string{"--timing=maybe", "--timing=yes", "--timing=1"} {
		args := []string{"cicada", "check", "a.cicada", bad}
		if got, wanted := takeTimingFlag(args); strings.Join(got, " ") != strings.Join(args, " ") || wanted {
			t.Errorf("%s: got %q, wanted %v", bad, got, wanted)
		}
	}
}

// --timing does not touch a request for help, and --timing=false and
// --timing=true read as the flag's absence and presence.
func TestTimingFlagWithHelpAndValues(t *testing.T) {
	demo, env := timingProject(t, true)
	plain := runLogChild(t, demo, env, "render", "--help")
	timed := runLogChild(t, demo, env, "render", "--help", "--timing")
	if plain.code != 0 || timed.stdout != plain.stdout || timed.stderr != plain.stderr || strings.Contains(timed.stderr, "timing:") {
		t.Errorf("render --help --timing differs from render --help:\n%q\n%q", timed.stderr, plain.stderr)
	}
	plain = runLogChild(t, demo, env, "render", "--help", "--json")
	timed = runLogChild(t, demo, env, "render", "--help", "--json", "--timing")
	if timed.stdout != plain.stdout || strings.Contains(timed.stdout, `"timing"`) {
		t.Errorf("the help document changed with --timing:\n%s", timed.stdout)
	}
	if on := runLogChild(t, demo, env, "check", "--json", "--timing=true", "main.cicada"); !strings.Contains(on.stdout, `"timing"`) {
		t.Errorf("--timing=true added no timing key:\n%s", on.stdout)
	}
	if off := runLogChild(t, demo, env, "check", "--json", "--timing=false", "main.cicada"); strings.Contains(off.stdout, `"timing"`) || off.code != 0 {
		t.Errorf("--timing=false (exit %d):\n%s", off.code, off.stdout)
	}
}

// A value that is not true or false is left for the command's own parser,
// which refuses it with its usual document and the code usage; the run line
// carries the same code. This holds with --json (a document on standard
// output) and without it (a message on standard error).
func TestTimingFlagWithABadValueIsRefusedAsUsage(t *testing.T) {
	demo, env := timingProject(t, false)
	store := projectStore(demo)
	last := func() runlog.Line {
		lines := runLinesIn(t, store)
		return lines[len(lines)-1]
	}
	withJSON := runLogChild(t, demo, env, "render", "main.cicada", "-o", "v.wav", "--json", "--timing=yes")
	var doc struct {
		OK    bool `json:"ok"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(withJSON.stdout), &doc); err != nil || doc.OK || doc.Error.Code != "usage" || withJSON.code != 2 {
		t.Errorf("render --json --timing=yes: exit %d, %v\n%s", withJSON.code, err, withJSON.stdout)
	}
	if line := last(); line.ErrorCode != "usage" || line.Exit != 2 {
		t.Errorf("run line: error_code %q, exit %d", line.ErrorCode, line.Exit)
	}
	if strings.Contains(withJSON.stdout, `"timing"`) {
		t.Errorf("a refused flag added timing:\n%s", withJSON.stdout)
	}
	plain := runLogChild(t, demo, env, "check", "main.cicada", "--timing=yes")
	if plain.code == 0 || !strings.Contains(plain.stderr, "usage: cicada check") {
		t.Errorf("check --timing=yes: exit %d, %s", plain.code, plain.stderr)
	}
	if line := last(); line.ErrorCode != "usage" || line.Command != "check" {
		t.Errorf("run line: command %q, error_code %q", line.Command, line.ErrorCode)
	}
}

func TestMCPToolsDoNotTakeTiming(t *testing.T) {
	defer stopTiming()
	t.Setenv("CICADA_STATE_DIR", t.TempDir())
	t.Setenv("CICADA_TELEMETRY", "off")
	for _, arguments := range []string{`{"score":"main.cicada","timing":true}`, `{"score":"--timing"}`} {
		result, err := mcpCall("check", json.RawMessage(arguments))
		if err != nil {
			t.Fatalf("%s: %v", arguments, err)
		}
		// The tool refuses the argument, and its document has no timing key.
		if !result.IsError || !strings.Contains(string(result.Document), "timing") || strings.Contains(string(result.Document), `"timing":{`) {
			t.Errorf("%s: error %v, document %s", arguments, result.IsError, result.Document)
		}
	}
	if timingOn() {
		t.Error("an MCP call turned --timing on")
	}
}

// appendTiming adds one key, last, and leaves the document as it is without
// the flag.
func TestAppendTiming(t *testing.T) {
	document := []byte("{\n  \"schema\": \"x\",\n  \"ok\": true\n}")
	if got := appendTiming(document); !bytes.Equal(got, document) {
		t.Errorf("without --timing the document changed: %s", got)
	}
	defer stopTiming()
	startTiming()
	got := appendTiming(document)
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("%v\n%s", err, got)
	}
	if !bytes.HasPrefix(got, document[:len(document)-2]) {
		t.Errorf("the other keys changed:\n%s", got)
	}
	if keys := topLevelKeys(t, string(got)); keys[len(keys)-1] != "timing" || len(keys) != 3 {
		t.Errorf("keys %v", keys)
	}
	for _, key := range []string{"run_id", "wall_ms", "peak_rss_bytes", "stages"} {
		if !strings.Contains(string(doc["timing"]), `"`+key+`"`) {
			t.Errorf("timing has no %q: %s", key, doc["timing"])
		}
	}
	if got := appendTiming([]byte("{}")); !strings.HasPrefix(string(got), "{\n  \"timing\"") {
		t.Errorf("an empty document: %s", got)
	}
}

// topLevelKeys lists the keys of a JSON object in the order they are written.
func topLevelKeys(t *testing.T, document string) []string {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(document))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		t.Fatalf("not an object: %v %v", token, err)
	}
	var keys []string
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, token.(string))
		var skip json.RawMessage
		if err := decoder.Decode(&skip); err != nil {
			t.Fatal(err)
		}
	}
	return keys
}

// The run log page lists every stage name of the library's catalog, so that
// the page cannot go stale. A name that no command records yet is exempt, and
// the page may name no stage that is not in the catalog.
func TestTelemetryPageListsTheStageNames(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "manual", "telemetry.md"))
	if err != nil {
		t.Fatal(err)
	}
	page := string(data)
	start := strings.Index(page, "### Where the time went")
	if start < 0 {
		t.Fatal("the page has no section \"Where the time went\"")
	}
	section := page[start:]
	if end := strings.Index(section[3:], "\n##"); end >= 0 {
		section = section[:end+3]
	}
	listed := map[string]bool{}
	for _, row := range strings.Split(section, "\n") {
		if !strings.HasPrefix(row, "| `") {
			continue
		}
		cell := strings.Split(row, "|")[1]
		for _, name := range strings.Split(cell, "`") {
			if strings.Contains(name, ".") || name == "inspect" || name == "describe" || name == "deliver" {
				listed[name] = true
			}
		}
	}
	notRecordedYet := map[string]bool{"fidelity.hash": true}
	for _, name := range runlog.StageNames {
		if !listed[name] && !notRecordedYet[name] {
			t.Errorf("the page does not list the stage %q", name)
		}
	}
	catalog := map[string]bool{}
	for _, name := range runlog.StageNames {
		catalog[name] = true
	}
	for name := range listed {
		if !catalog[name] {
			t.Errorf("the page lists %q, which is not in the catalog", name)
		}
	}
}

// laneKeys are the JSON keys of RenderLanesJSON, the lane fields that the
// render document embeds at its top level.
func laneKeys() []string {
	var keys []string
	typ := reflect.TypeOf(RenderLanesJSON{})
	for i := 0; i < typ.NumField(); i++ {
		if name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ","); name != "" && name != "-" {
			keys = append(keys, name)
		}
	}
	return keys
}

// Lane timings survive a --normalize render, whose final render replays the
// preview's mix, and a true-peak render whose last pass replayed: the run line
// has them and the slow view prints them.
func TestLaneTimingsSurviveNormalizeAndTruePeakReplays(t *testing.T) {
	demo, env := timingProject(t, false)
	store := projectStore(demo)
	for _, c := range []struct {
		name string
		args []string
	}{
		{"normalize", []string{"render", "main.cicada", "-o", "n.wav", "--bars", "2", "--jobs", "4", "--normalize", "--json"}},
		{"true peak", []string{"render", "main.cicada", "-o", "tp.wav", "--bars", "2", "--jobs", "4", "--true-peak-max", "-12", "--json"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := runLogChild(t, demo, env, c.args...)
			if r.code != 0 {
				t.Fatalf("exit %d: %s", r.code, r.stderr)
			}
			lines := runLinesIn(t, store)
			line := lines[len(lines)-1]
			if c.name == "true peak" {
				replayed := false
				for _, s := range line.Stages {
					replayed = replayed || strings.HasSuffix(s.Name, ".replay")
				}
				if !replayed {
					t.Fatalf("no pass replayed, so the test proves nothing: %v", stageNames(line.Stages))
				}
			}
			if line.Lanes == nil || len(line.Lanes.Tracks) == 0 {
				t.Fatalf("no lane timings in the run line: %+v", line.Lanes)
			}
			slow := runLogChild(t, demo, env, "log", "slow", "--command", "render")
			if !strings.Contains(slow.stdout, "slowest tracks (ms):") || strings.Contains(slow.stdout, "no lane timings") || strings.Contains(slow.stdout, "ran on one lane") {
				t.Errorf("the slow view:\n%s", slow.stdout)
			}
		})
	}
}

// A score with more stem files than the limit of spans keeps one describe
// span for all of them, and the --timing object says what it dropped.
func TestStemsRecordOneDescribeSpan(t *testing.T) {
	demo, env := timingProject(t, false)
	var score strings.Builder
	score.WriteString("cicada 2\ninstrument lead { voice mono { out = sine(pitch) * 0.05 } }\n")
	for i := 0; i < runlog.MaxStages+4; i++ {
		fmt.Fprintf(&score, "track t%d lead {}\n", i)
	}
	score.WriteString("pattern p { c4 e4 g4 . }\nscene main {")
	for i := 0; i < runlog.MaxStages+4; i++ {
		fmt.Fprintf(&score, " t%d = p", i)
	}
	score.WriteString(" }\nsong { main }\n")
	if err := os.WriteFile(filepath.Join(demo, "many.cicada"), []byte(score.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	r := runLogChild(t, demo, env, "stems", "many.cicada", "-o", "st", "--bars", "1", "--json")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	var doc struct {
		Outputs []json.RawMessage `json:"outputs"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil || len(doc.Outputs) <= runlog.MaxStages {
		t.Fatalf("%d output files (%v); the test needs more than %d", len(doc.Outputs), err, runlog.MaxStages)
	}
	lines := runLinesIn(t, projectStore(demo))
	line := lines[len(lines)-1]
	describes := 0
	for _, s := range line.Stages {
		if s.Name == "describe" {
			describes++
		}
	}
	if describes != 1 || line.StagesDropped != 0 {
		t.Errorf("%d describe spans, %d spans dropped; want 1 and 0", describes, line.StagesDropped)
	}
}

// The --timing object counts the spans it left out after the limit.
func TestTimingCountsDroppedSpans(t *testing.T) {
	defer stopTiming()
	startTiming()
	now := time.Now()
	for i := 0; i < runlog.MaxStages+5; i++ {
		timingTee{}.Span("describe", now, now.Add(time.Millisecond), stagetime.Attrs{})
	}
	doc := currentTiming()
	if len(doc.Stages) != runlog.MaxStages || doc.StagesDropped != 5 {
		t.Errorf("%d stages, %d dropped; want %d and 5", len(doc.Stages), doc.StagesDropped, runlog.MaxStages)
	}
	if got := appendTiming([]byte("{}")); !strings.Contains(string(got), `"stages_dropped": 5`) {
		t.Errorf("the dropped count is not in the document:\n%s", got)
	}
}

// Lane times have the same three decimals as stage times.
func TestLaneMillisecondsAreRounded(t *testing.T) {
	demo, env := timingProject(t, false)
	if r := runLogChild(t, demo, env, "render", "main.cicada", "-o", "mix.wav", "--bars", "2", "--jobs", "2", "--json"); r.code != 0 {
		t.Fatal(r.stderr)
	}
	lines := runLinesIn(t, projectStore(demo))
	lanes := lines[len(lines)-1].Lanes
	if lanes == nil {
		t.Fatal("no lanes")
	}
	values := []float64{float64(lanes.SegmentMS), float64(lanes.WaitMS), float64(lanes.CriticalMS), float64(lanes.WorkMS), float64(lanes.MixMS)}
	for _, track := range lanes.Tracks {
		values = append(values, float64(track.MS))
	}
	for _, v := range values {
		if math.Abs(v*1000-math.Round(v*1000)) > 1e-6 {
			t.Errorf("%v has more than 3 decimals", v)
		}
	}
}

// The slow view says nothing about lanes for a run that is not a render, and
// says "ran on one lane" only for a render whose arguments ask for one.
func TestSlowViewLaneSentences(t *testing.T) {
	demo, env := timingProject(t, false)
	if r := runLogChild(t, demo, env, "check", "main.cicada"); r.code != 0 {
		t.Fatal(r.stderr)
	}
	check := runLogChild(t, demo, env, "log", "slow", "--command", "check")
	if strings.Contains(check.stdout, "lane") {
		t.Errorf("a check run mentions lanes:\n%s", check.stdout)
	}
	if j := runLogChild(t, demo, env, "log", "slow", "--command", "check", "--json"); !strings.Contains(j.stdout, `"lanes_note": ""`) {
		t.Errorf("a check run has a lanes note:\n%s", j.stdout)
	}
	if r := runLogChild(t, demo, env, "render", "main.cicada", "-o", "mix.wav", "--bars", "1", "--jobs", "1"); r.code != 0 {
		t.Fatal(r.stderr)
	}
	one := runLogChild(t, demo, env, "log", "slow", "--command", "render")
	if !strings.Contains(one.stdout, "this render ran on one lane") {
		t.Errorf("a one-lane render:\n%s", one.stdout)
	}
	if j := runLogChild(t, demo, env, "log", "slow", "--command", "render", "--json"); !strings.Contains(j.stdout, `"lanes_note": "this render ran on one lane, so it has no lane timings"`) {
		t.Errorf("the JSON has no lanes note:\n%s", j.stdout)
	}
}

// Only these packages may import the span package directly. The kernel and
// the live player must not: they reach it, if at all, through render.
func TestOnlyTheListedPackagesImportStagetime(t *testing.T) {
	allowed := map[string]bool{
		"cmd/cicada": true, "render": true, "host/scoreaudition": true,
		"internal/runlog": true, "internal/stagetime": true,
	}
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", "node_modules", ".recovery", "build", "records", ".runtime":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			return nil // a file that does not parse is not an import
		}
		dir, _ := filepath.Rel(root, filepath.Dir(path))
		for _, spec := range file.Imports {
			if strings.HasSuffix(spec.Path.Value, `cicada/internal/stagetime"`) && !allowed[filepath.ToSlash(dir)] {
				t.Errorf("%s imports internal/stagetime; the packages that may are %v", path, allowed)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A render given --jobs 4 whose score has one track says why it has no lane
// timings, from the lane use in its run line; a run line without that data
// keeps the guess from the arguments.
func TestSlowViewSaysWhyARenderRanOnOneLane(t *testing.T) {
	demo, env := timingProject(t, false)
	one := "cicada 2\ninstrument lead { voice mono { out = sine(pitch) * 0.3 } }\ntrack voice lead {}\npattern p { c4 e4 g4 . }\nscene main { voice = p }\nsong { main }\n"
	if err := os.WriteFile(filepath.Join(demo, "one.cicada"), []byte(one), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := runLogChild(t, demo, env, "render", "one.cicada", "-o", "o.wav", "--bars", "1", "--jobs", "4", "--json"); r.code != 0 {
		t.Fatal(r.stderr)
	}
	lines := runLinesIn(t, projectStore(demo))
	use := lines[len(lines)-1].LaneUse
	if use == nil || use.SerialReason != "one_track" || use.Lanes != 1 || use.Jobs != 4 {
		t.Fatalf("lane use %+v", use)
	}
	const want = "this render ran on one lane (one track), so it has no lane timings"
	if text := runLogChild(t, demo, env, "log", "slow", "--command", "render"); !strings.Contains(text.stdout, want) {
		t.Errorf("text:\n%s", text.stdout)
	}
	if j := runLogChild(t, demo, env, "log", "slow", "--command", "render", "--json"); !strings.Contains(j.stdout, `"lanes_note": "`+want+`"`) {
		t.Errorf("json:\n%s", j.stdout)
	}
	// An older line: no lane use, --jobs 4 in the arguments.
	doc := runlog.SlowDoc{Run: runlog.SlowRun{Command: "render", ID: "x"}}
	log := &runlog.Log{Entries: []runlog.Entry{{Line: runlog.Line{ID: "x", Command: "render", Args: []string{"a.cicada", "--jobs", "4"}}}}}
	if got := lanesNoteOf(log, doc); got != "no lane timings were recorded for this render" {
		t.Errorf("an older line: %q", got)
	}
}
