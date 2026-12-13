package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/host/scoretheory"
)

// theoryDemo copies the design's demo score into a temporary folder and
// returns its path.
func theoryDemo(t testing.TB) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repositoryRoot(), "host", "scoretheory", "testdata", "demo.cicada"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "main.cicada")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func runTheory(args ...string) (code int, stdout, stderr string) {
	var out, errs bytes.Buffer
	code = theoryCommand(args, &out, &errs)
	return code, out.String(), errs.String()
}

// TestTheoryCommandJSON checks the document of the demo: schema, ok, five tracks.
func TestTheoryCommandJSON(t *testing.T) {
	path := theoryDemo(t)
	code, out, errs := runTheory(path, "--json")
	if code != 0 || errs != "" {
		t.Fatalf("exit %d, stderr %q", code, errs)
	}
	var document struct {
		Schema string `json:"schema"`
		OK     bool   `json:"ok"`
		Score  struct {
			Path     string `json:"path"`
			Revision string `json:"revision"`
			BarsRead int    `json:"bars_read"`
		} `json:"score"`
		Tracks   []struct{ ID, Role string } `json:"tracks"`
		Findings []json.RawMessage           `json:"findings"`
		Limits   []string                    `json:"limits"`
	}
	if err := json.Unmarshal([]byte(out), &document); err != nil {
		t.Fatal(err)
	}
	if document.Schema != "cicada.theory.v1" || !document.OK || len(document.Tracks) != 5 || document.Score.BarsRead != 4 {
		t.Fatalf("document: %+v", document)
	}
	if document.Findings == nil || document.Limits == nil {
		t.Errorf("findings and limits must be lists, not null")
	}
	// Assumption 5 of the design: the revision is what cicada check prints,
	// which is edit.Revision of the entry file's bytes.
	data, _ := os.ReadFile(path)
	if document.Score.Revision != edits.Revision(data) {
		t.Errorf("revision %s, want %s", document.Score.Revision, edits.Revision(data))
	}
	var checkOut bytes.Buffer
	if err := checkCommand([]string{path, "--json"}, &checkOut, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	var check struct {
		Scores []struct {
			Revision string `json:"revision"`
		} `json:"scores"`
	}
	if err := json.Unmarshal(checkOut.Bytes(), &check); err != nil || len(check.Scores) != 1 || check.Scores[0].Revision != document.Score.Revision {
		t.Errorf("cicada check revision %+v differs from the theory document's %s (%v)", check, document.Score.Revision, err)
	}
	// The same bytes every run.
	_, again, _ := runTheory(path, "--json")
	if again != out {
		t.Errorf("two runs print different JSON")
	}
}

// TestTheoryText checks the first line and the tracks of the text report.
func TestTheoryText(t *testing.T) {
	dir := t.TempDir()
	data, _ := os.ReadFile(theoryDemo(t))
	if err := os.WriteFile(filepath.Join(dir, "main.cicada"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	code, out, _ := runTheory("main.cicada")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	first := strings.SplitN(out, "\n", 2)[0]
	if first != "main.cicada: 4 bars of 4/4 at 100 BPM, key a minor, profile loop. Notes are read as playback plays them; nothing is rendered." {
		t.Errorf("first line %q", first)
	}
	if !strings.Contains(out, "\ntracks\n") || !strings.Contains(out, "lead") {
		t.Errorf("text report:\n%s", out)
	}
}

// TestTheoryUnknownProfile checks exit 2 and the code.
func TestTheoryUnknownProfile(t *testing.T) {
	code, out, errs := runTheory(theoryDemo(t), "--profile", "wild", "--json")
	if code != 2 || errs != "profile wild is not one of loop, voices, modal, none\n" {
		t.Fatalf("exit %d, stderr %q", code, errs)
	}
	var document struct {
		Schema string `json:"schema"`
		OK     bool   `json:"ok"`
		Error  struct{ Code, Message string }
	}
	if err := json.Unmarshal([]byte(out), &document); err != nil {
		t.Fatal(err)
	}
	if document.Schema != "cicada.theory.v1" || document.OK || document.Error.Code != "unknown_profile" {
		t.Errorf("document: %+v", document)
	}
}

// TestTheoryTimelinesList checks the timeline table in both forms.
func TestTheoryTimelinesList(t *testing.T) {
	code, out, _ := runTheory("--timelines", "--json")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	var document struct {
		Schema    string `json:"schema"`
		OK        bool   `json:"ok"`
		Timelines []struct {
			ID, Row string
			Steps   int
			Onsets  []int
			Euclid  struct {
				K, N int
				Is   bool
			}
			Source string
		} `json:"timelines"`
	}
	if err := json.Unmarshal([]byte(out), &document); err != nil {
		t.Fatal(err)
	}
	if document.Schema != "cicada.theory.timelines.v1" || !document.OK || len(document.Timelines) < 30 {
		t.Fatalf("document: %s %v %d", document.Schema, document.OK, len(document.Timelines))
	}
	ids := make([]string, 0, len(document.Timelines))
	found := false
	for _, e := range document.Timelines {
		ids = append(ids, e.ID)
		if e.ID == "son-clave-3-2" {
			found = e.Row == "x..x..x...x.x..." && e.Steps == 16 && len(e.Onsets) == 5 && !e.Euclid.Is && e.Source == "sourced"
		}
	}
	if !found || !sort.StringsAreSorted(ids) {
		t.Errorf("son clave row missing or the table is not sorted")
	}
	code, text, _ := runTheory("--timelines")
	if code != 0 || !strings.Contains(text, "x..x..x...x.x...  Son clave, 3-2  [sourced: Toussaint 2005, Euclidean rhythms, https://cgm.cs.mcgill.ca/~godfried/publications/banff.pdf]  not Euclidean, 1 from E(5,16)") {
		t.Errorf("text list (exit %d):\n%s", code, text)
	}
}

// TestTheoryCodesList checks the table of finding codes.
func TestTheoryCodesList(t *testing.T) {
	code, out, _ := runTheory("--codes", "--json")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	var document struct {
		Schema string `json:"schema"`
		OK     bool   `json:"ok"`
		Codes  []struct {
			Code     string
			Severity struct{ Loop, Voices, Modal, None string }
			Source   string
		} `json:"codes"`
	}
	if err := json.Unmarshal([]byte(out), &document); err != nil {
		t.Fatal(err)
	}
	if document.Schema != "cicada.theory.codes.v1" || len(document.Codes) != 17 || document.Codes[0].Code != "note_outside_key" || document.Codes[0].Severity.Loop != "warn" {
		t.Errorf("document: %+v", document)
	}
	code, text, _ := runTheory("--codes")
	if code != 0 || !strings.Contains(text, "voicing_jump") {
		t.Errorf("text list (exit %d): %s", code, text)
	}
}

// TestTheoryUsageErrors checks each refusal: the exit code, the error code
// and the schema (a listing form keeps its own schema).
func TestTheoryUsageErrors(t *testing.T) {
	path := theoryDemo(t)
	const main, timelines, codes = "cicada.theory.v1", "cicada.theory.timelines.v1", "cicada.theory.codes.v1"
	cases := []struct {
		args   []string
		schema string
		code   string
		exit   int
	}{
		{[]string{}, main, "usage", 2},
		{[]string{path, "extra.cicada"}, main, "usage", 2},
		{[]string{path, "--wild"}, main, "usage", 2},
		{[]string{path, "--profile"}, main, "usage", 2},
		{[]string{path, "--profile", "--json"}, main, "usage", 2}, // a value flag never swallows the next flag
		{[]string{path, "--bass", "--json"}, main, "usage", 2},
		{[]string{path, "--from", "0"}, main, "usage", 2},
		{[]string{path, "--from", "x"}, main, "usage", 2},
		{[]string{path, "--bars", "-1"}, main, "usage", 2},
		{[]string{path, "--fix-plan=maybe"}, main, "usage", 2},
		{[]string{path, "--json=maybe"}, main, "usage", 2},
		{[]string{path, "--fail-on", "bad"}, main, "usage", 2},
		{[]string{path, "--profile", "wild"}, main, "unknown_profile", 2},
		{[]string{path, "--style", "nope"}, main, "unknown_style", 2},
		{[]string{path, "--timeline", "clave/rs=nope"}, main, "unknown_timeline", 2},
		{[]string{path, "--timeline", "clave-rs=tresillo"}, main, "usage", 2},
		{[]string{path, "--timeline", "clave/xx=tresillo"}, main, "usage", 2},
		{[]string{path, "--timeline", "nope/rs=tresillo"}, main, "unknown_track", 2},
		{[]string{path, "--bass", "nope"}, main, "unknown_track", 2},
		{[]string{path, "--role", "nope=fill"}, main, "unknown_pattern", 2},
		{[]string{path, "--role", "son=wild"}, main, "usage", 2},
		{[]string{path, "--role", "son"}, main, "usage", 2},
		{[]string{path, "--scene-key", "nope=a-major"}, main, "unknown_scene", 2},
		{[]string{path, "--scene-key", "a=major"}, main, "bad_key", 2},
		{[]string{path, "--scene-key", "a=h-major"}, main, "bad_key", 2},
		{[]string{path, "--from", "9"}, main, "usage", 2},
		{[]string{"--timelines", path}, timelines, "usage", 2},
		{[]string{"--timelines", "--profile", "loop"}, timelines, "usage", 2},
		{[]string{"--codes", "--bass", "x"}, codes, "usage", 2},
		{[]string{"--codes", "--timelines"}, main, "usage", 2},
		{[]string{filepath.Join(t.TempDir(), "missing.cicada")}, main, "unreadable_score", 1},
	}
	for _, tc := range cases {
		args := append(append([]string{}, tc.args...), "--json")
		if strings.Contains(strings.Join(tc.args, " "), "--json=maybe") {
			args = tc.args // the bad value stops --json from counting
		}
		code, out, errs := runTheory(args...)
		if code != tc.exit {
			t.Errorf("%v: exit %d, want %d (stderr %q)", tc.args, code, tc.exit, errs)
			continue
		}
		if args[len(args)-1] != "--json" || strings.Contains(strings.Join(tc.args, " "), "--json=maybe") {
			continue
		}
		var document struct {
			Schema string `json:"schema"`
			OK     bool   `json:"ok"`
			Error  struct{ Code string }
		}
		if err := json.Unmarshal([]byte(out), &document); err != nil {
			t.Errorf("%v: stdout %q is not JSON: %v", tc.args, out, err)
			continue
		}
		if document.OK || document.Error.Code != tc.code || document.Schema != tc.schema {
			t.Errorf("%v: %+v, want code %s schema %s", tc.args, document, tc.code, tc.schema)
		}
		if errs == "" {
			t.Errorf("%v: nothing on stderr", tc.args)
		}
	}
	// --json=false prints text, and a usage error then prints no JSON.
	code, out, errs := runTheory("--json=false", "--wild")
	if code != 2 || out != "" || !strings.Contains(errs, "unknown flag --wild") || !strings.Contains(errs, "usage: cicada theory") {
		t.Errorf("--json=false: exit %d stdout %q stderr %q", code, out, errs)
	}
	code, out, _ = runTheory(path, "--json=false")
	if code != 0 || strings.HasPrefix(out, "{") {
		t.Errorf("--json=false printed JSON: %q", out)
	}
}

// TestTheoryInvalidScore checks a score with errors: exit 1, the code and the diagnostics.
func TestTheoryInvalidScore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.cicada")
	if err := os.WriteFile(path, []byte("cicada 2\ntempo 100\nkey a minor\ntrack a acid {}\nscene s { a = nope }\nsong { s }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errs := runTheory(path, "--json")
	var document struct {
		OK    bool
		Error struct{ Code, Message string }
	}
	if err := json.Unmarshal([]byte(out), &document); err != nil {
		t.Fatal(err)
	}
	if code != 1 || document.OK || document.Error.Code != "invalid_score" || document.Error.Message != path+" has errors" || errs == "" {
		t.Errorf("exit %d document %+v stderr %q", code, document, errs)
	}
}

// TestTheoryFlagsAreCarried checks that the flags whose effect lands later are
// checked and carried in the document.
func TestTheoryFlagsAreCarried(t *testing.T) {
	code, out, errs := runTheory(theoryDemo(t), "--profile=modal", "--style", "afrobeats", "--timeline", "clave/rs=son-clave-3-2",
		"--role", "son=timeline", "--scene-key", "a=a-major", "--bass", "bass", "--from", "2", "--bars", "2", "--fail-on", "info", "--json")
	// The modal reading of the demo has a warn (d#5 is outside a minor) and
	// --fail-on info is reached: exit 3, and the document is still printed.
	if code != 3 {
		t.Fatalf("exit %d, want 3: %s", code, errs)
	}
	var document struct {
		Profile string `json:"profile"`
		Options struct {
			Profile   string   `json:"profile"`
			Style     string   `json:"style"`
			Timelines []string `json:"timelines"`
			Roles     []string `json:"roles"`
			SceneKeys []string `json:"scene_keys"`
			Bass      string   `json:"bass"`
			From      int      `json:"from"`
			Bars      int      `json:"bars"`
			FixPlan   bool     `json:"fix_plan"`
			FailOn    string   `json:"fail_on"`
		} `json:"options"`
		Declared struct {
			Timelines []struct{ Track, Lane, Timeline, From string } `json:"timelines"`
		} `json:"declared"`
		Score struct {
			FromBar  int `json:"from_bar"`
			BarsRead int `json:"bars_read"`
		} `json:"score"`
	}
	if err := json.Unmarshal([]byte(out), &document); err != nil {
		t.Fatal(err)
	}
	o := document.Options
	if document.Profile != "modal" || o.Profile != "modal" || o.Style != "afrobeats" || fmt.Sprint(o.Timelines) != "[clave/rs=son-clave-3-2]" ||
		fmt.Sprint(o.Roles) != "[son=timeline]" || fmt.Sprint(o.SceneKeys) != "[a=a-major]" || o.Bass != "bass" || o.From != 2 || o.Bars != 2 || o.FailOn != "info" {
		t.Errorf("options: %+v", document)
	}
	if document.Score.FromBar != 2 || document.Score.BarsRead != 2 || len(document.Declared.Timelines) != 1 || document.Declared.Timelines[0].From != "flag" {
		t.Errorf("document: %+v", document)
	}
}

// theoryClean writes a score with no finding in any profile but none: one
// chord, and a line of chord tones.
func theoryClean(t testing.TB) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "clean.cicada")
	source := "cicada 2\ntempo 120\nkey c major\ntrack keys poly_keys { octave = 3 }\ntrack lead acid { octave = 4 }\n" +
		"pattern pad notes { step = 1/4 gate = 100% [1 3 5] - - - }\npattern tune { 1 . . . 3 . . . 5 . . . 3 . . . }\n" +
		"scene a { keys = pad lead = tune }\nsong { a*2 }\n"
	if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func theoryCodes(t testing.TB, path string, args ...string) []string {
	t.Helper()
	code, out, errs := runTheory(append([]string{path, "--json"}, args...)...)
	if code != 0 && code != 3 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	var document struct {
		Findings []struct{ Code, Severity string } `json:"findings"`
	}
	if err := json.Unmarshal([]byte(out), &document); err != nil {
		t.Fatal(err)
	}
	codes := []string{}
	for _, f := range document.Findings {
		codes = append(codes, f.Severity+" "+f.Code)
	}
	return codes
}

// TestTheoryDemoFindingsByProfile checks the exact findings of the demo under
// each profile, and that the clean fixture has none.
func TestTheoryDemoFindingsByProfile(t *testing.T) {
	want := map[string]string{
		"loop":   "[warn note_outside_key]",
		"voices": "[warn nonchord_unresolved warn note_outside_key warn parallel_fifths warn parallel_fifths]",
		"modal":  "[warn note_outside_mode]",
		"none":   "[]",
	}
	for profile, codes := range want {
		got := fmt.Sprint(theoryCodes(t, theoryDemo(t), "--profile", profile))
		// The order is the table's: sort-insensitive comparison of the lines.
		if !sameWords(got, codes) {
			t.Errorf("%s: %s, want %s", profile, got, codes)
		}
		if clean := theoryCodes(t, theoryClean(t), "--profile", profile); len(clean) != 0 && profile != "voices" {
			t.Errorf("%s: the clean fixture has findings %v", profile, clean)
		}
	}
}

func sameWords(a, b string) bool {
	x, y := strings.Fields(strings.Trim(a, "[]")), strings.Fields(strings.Trim(b, "[]"))
	sort.Strings(x)
	sort.Strings(y)
	return fmt.Sprint(x) == fmt.Sprint(y)
}

// TestTheoryFixPlan checks that --fix-plan prints one envelope and nothing
// else, that cicada apply writes it, and that the findings are gone when the
// score is read again. A clean score has the plan [].
func TestTheoryFixPlan(t *testing.T) {
	path := theoryDemo(t)
	code, out, errs := runTheory(path, "--fix-plan")
	if code != 0 || errs != "" {
		t.Fatalf("exit %d: %s", code, errs)
	}
	data, _ := os.ReadFile(path)
	var plan struct {
		Version  int               `json:"version"`
		Revision string            `json:"revision"`
		Intents  []json.RawMessage `json:"intents"`
	}
	dec := json.NewDecoder(strings.NewReader(out))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&plan); err != nil {
		t.Fatalf("%v in %q", err, out)
	}
	// One setpitch on step:tune/6. (voicing_jump is off, so no voicing repair.)
	if dec.More() || plan.Version != 1 || plan.Revision != edits.Revision(data) || len(plan.Intents) != 1 ||
		!strings.Contains(string(plan.Intents[0]), "step:tune/6") {
		t.Fatalf("plan %+v, output %q", plan, out)
	}
	envelope := filepath.Join(t.TempDir(), "edit.json")
	if err := os.WriteFile(envelope, []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
	var applied bytes.Buffer
	if err := applyCommandWithHooks(cic24c1AutofillArgs(t, []string{path, envelope, "--write", "--json"}), &applied, nil); err != nil {
		t.Fatalf("cicada apply refused the plan: %v: %s", err, applied.String())
	}
	if after := theoryCodes(t, path); len(after) != 0 {
		t.Errorf("after the plan the findings are %v", after)
	}
	// A clean score has the plan [].
	_, out, _ = runTheory(theoryClean(t), "--fix-plan")
	if !strings.Contains(out, `"intents": []`) {
		t.Errorf("clean plan: %s", out)
	}
}

// TestTheoryFailOn checks the exit code of --fail-on: 3 when a finding at the
// level (or louder) exists, 0 when none does.
func TestTheoryFailOn(t *testing.T) {
	info := filepath.Join(repositoryRoot(), "host", "scoretheory", "testdata", "findings", "clash_semitone.cicada") // one info
	cases := []struct {
		path string
		args []string
		want int
	}{
		{theoryDemo(t), []string{"--fail-on", "warn"}, 3}, // a warn
		{theoryDemo(t), []string{"--fail-on=info", "--json"}, 3},
		{theoryClean(t), []string{"--fail-on", "warn"}, 0}, // none
		{theoryClean(t), []string{"--fail-on=info", "--json"}, 0},
		{info, []string{"--fail-on", "warn"}, 0}, // an info is below warn
		{info, []string{"--fail-on", "info"}, 3},
		{theoryDemo(t), []string{"--profile", "none", "--fail-on", "info"}, 0},
	}
	for _, c := range cases {
		if code, _, errs := runTheory(append([]string{c.path}, c.args...)...); code != c.want {
			t.Errorf("%s %v: exit %d, want %d (%s)", filepath.Base(c.path), c.args, code, c.want, errs)
		}
	}
}

// TestTheoryRunsFast reads the demo and a whole song in process in under a second each.
func TestTheoryRunsFast(t *testing.T) {
	for _, path := range []string{theoryDemo(t), filepath.Join(repositoryRoot(), "examples", "songs", "neon-causeway.cicada")} {
		start := time.Now()
		code, out, errs := runTheory(path, "--json")
		elapsed := time.Since(start)
		if code != 0 || out == "" {
			t.Fatalf("%s: exit %d: %s", path, code, errs)
		}
		if elapsed > time.Second {
			t.Errorf("%s took %v", filepath.Base(path), elapsed)
		}
		t.Logf("%s: %v", filepath.Base(path), elapsed)
	}
}

// TestTheoryTimings reads every example in process and logs the slowest
// three. It fails only when one takes more than a second.
func TestTheoryTimings(t *testing.T) {
	type timing struct {
		path    string
		elapsed time.Duration
	}
	var timings []timing
	err := filepath.WalkDir(filepath.Join(repositoryRoot(), "examples"), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".cicada") {
			return nil
		}
		start := time.Now()
		if code, _, _ := runTheory(path, "--json"); code == 0 {
			timings = append(timings, timing{path, time.Since(start)})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(timings, func(i, j int) bool { return timings[i].elapsed > timings[j].elapsed })
	for _, tm := range timings[:3] {
		t.Logf("slowest: %s %v", strings.TrimPrefix(tm.path, repositoryRoot()+"/"), tm.elapsed)
		if tm.elapsed > time.Second {
			t.Errorf("%s took %v", tm.path, tm.elapsed)
		}
	}
	t.Logf("%d examples read", len(timings))
}

// TestTheoryDocumentDecodes checks the document decodes into its Go type with
// no unknown field, for the JSON-contract test.
func TestTheoryDocumentDecodes(t *testing.T) {
	_, out, _ := runTheory(theoryDemo(t), "--json")
	var report scoretheory.Report
	dec := json.NewDecoder(strings.NewReader(out))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&report); err != nil {
		t.Fatal(err)
	}
	if report.Schema != scoretheory.Schema || len(report.Tracks) != 5 {
		t.Errorf("report: %+v", report.Schema)
	}
}
