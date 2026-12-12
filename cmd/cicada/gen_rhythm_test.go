package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/musicmath"
)

func runGenRhythm(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var stdout bytes.Buffer
	err := genRhythmCommand(args, &stdout)
	return stdout.String(), err
}

func TestGenRhythmText(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--onsets", "5", "--steps", "16", "--lane", "rs"}, "rs: x..x ..x. .x.. x...\n"},
		{[]string{"--onsets", "3", "--steps", "8"}, "bd: x..x ..x.\n"},
		{[]string{"--onsets", "5", "--steps", "8"}, "bd: x.xx .xx.\n"},
		{[]string{"--onsets", "7", "--steps", "12"}, "bd: x.xx .x.x x.x.\n"},
		{[]string{"--onsets", "5", "--steps", "13"}, "bd: x..x.x..x.x..\n"},
		{[]string{"--onsets", "3", "--steps", "9"}, "bd: x.. x.. x..\n"},
		{[]string{"--onsets", "0", "--steps", "4"}, "bd: ....\n"},
		{[]string{"--onsets", "3", "--steps", "8", "--rotate", "2"}, "bd: x.x. .x..\n"},
		{[]string{"--timeline", "bembe"}, "bd: x.x .xx .x. x.x\n"},
		{[]string{"--timeline", "bembe", "--rotate", "1"}, "bd: xx. x.x x.x .x.\n"},
		{[]string{"--timeline", "aksak"}, "bd: x. x. x. x..\n"},
		{[]string{"--timeline", "ruchenitza", "--lane", "cb"}, "cb: x. x. x..\n"},
		{[]string{"--onsets", "7", "--steps", "12", "--group", "3"}, "bd: x.x x.x .xx .x.\n"},
		{[]string{"--onsets", "7", "--steps", "12", "--group", "2+2+2+2+4"}, "bd: x. xx .x .x x.x.\n"},
		{[]string{"--timeline", "bembe", "--group", "4"}, "bd: x.x. xx.x .x.x\n"},
		{[]string{"--onsets", "3", "--steps", "7", "--group", "2+2+3"}, "bd: x. x. x..\n"},
		{[]string{"--onsets", "3", "--steps", "7"}, "bd: x.x.x..\n"},
		{[]string{"--onsets", "7", "--steps", "12", "--group", "2+2+2+2+4"}, "bd: x. xx .x .x x.x.\n"},
		{[]string{"--timeline", "son-clave-3-2"}, "bd: x..x ..x. ..x. x...\n"},
		{[]string{"--timeline", "son-clave-3-2", "--rotate", "8"}, "bd: ..x. x... x..x ..x.\n"},
	} {
		got, err := runGenRhythm(t, tc.args...)
		if err != nil || got != tc.want {
			t.Errorf("%v: got %q, %v; want %q", tc.args, got, err, tc.want)
		}
	}
}

type genRhythmJSON struct {
	Schema   string `json:"schema"`
	OK       bool   `json:"ok"`
	Name     string `json:"name"`
	K        int    `json:"k"`
	N        int    `json:"n"`
	Rotate   int    `json:"rotate"`
	Lane     string `json:"lane"`
	Row      string `json:"row"`
	Grouping []int  `json:"grouping"`
	Onsets   []int  `json:"onsets"`
	IOI      []int  `json:"ioi"`
	Necklace string `json:"necklace"`
	Timeline *struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		Basis     string `json:"basis"`
		Source    string `json:"source"`
		SourceRef string `json:"source_ref"`
		SourceURL string `json:"source_url"`
		Tradition string `json:"tradition"`
		Note      string `json:"note"`
	} `json:"timeline"`
	Error *jsonError `json:"error"`
}

func decodeGenRhythm(t *testing.T, out string) genRhythmJSON {
	t.Helper()
	if strings.Count(strings.TrimSpace(out), "\n") == 0 && !strings.HasPrefix(out, "{") {
		t.Fatalf("not a JSON document: %q", out)
	}
	var doc genRhythmJSON
	decoder := json.NewDecoder(strings.NewReader(out))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if decoder.More() {
		t.Fatalf("more than one document:\n%s", out)
	}
	if doc.Schema != "cicada.gen.rhythm.v1" {
		t.Fatalf("schema %q", doc.Schema)
	}
	return doc
}

func TestGenRhythmJSON(t *testing.T) {
	out, err := runGenRhythm(t, "--onsets", "5", "--steps", "16", "--lane", "rs", "--json")
	if err != nil {
		t.Fatal(err)
	}
	doc := decodeGenRhythm(t, out)
	want := genRhythmJSON{
		Schema: "cicada.gen.rhythm.v1", OK: true, Name: "E(5,16)", K: 5, N: 16, Rotate: 0, Lane: "rs",
		Row: "x..x..x..x..x...", Grouping: []int{4, 4, 4, 4}, Onsets: []int{0, 3, 6, 9, 12}, IOI: []int{3, 3, 3, 3, 4},
		Necklace: musicmath.Euclid(5, 16).Necklace().String(),
	}
	if !reflect.DeepEqual(doc, want) {
		t.Errorf("got %+v\nwant %+v", doc, want)
	}
	if !strings.Contains(out, `"timeline": null`) {
		t.Errorf("a Euclidean row has a null timeline:\n%s", out)
	}
	// A rotation moves the row and keeps the necklace.
	out, err = runGenRhythm(t, "--onsets", "3", "--steps", "8", "--rotate", "2", "--json")
	if err != nil {
		t.Fatal(err)
	}
	doc = decodeGenRhythm(t, out)
	if doc.Row != "x.x..x.." || doc.Rotate != 2 || !reflect.DeepEqual(doc.Onsets, []int{0, 2, 5}) || !reflect.DeepEqual(doc.IOI, []int{2, 3, 3}) || doc.Necklace != "x.x..x.." {
		t.Errorf("rotated E(3,8): %+v", doc)
	}
	// The grouping the command used is in the document.
	out, _ = runGenRhythm(t, "--onsets", "7", "--steps", "12", "--group", "3", "--json")
	if doc = decodeGenRhythm(t, out); !reflect.DeepEqual(doc.Grouping, []int{3, 3, 3, 3}) {
		t.Errorf("--group 3 on 12 steps: grouping %v", doc.Grouping)
	}
	out, _ = runGenRhythm(t, "--onsets", "3", "--steps", "7", "--json")
	if doc = decodeGenRhythm(t, out); !reflect.DeepEqual(doc.Grouping, []int{7}) {
		t.Errorf("7 steps: grouping %v", doc.Grouping)
	}
	out, _ = runGenRhythm(t, "--timeline", "aksak", "--json")
	if doc = decodeGenRhythm(t, out); !reflect.DeepEqual(doc.Grouping, []int{2, 2, 2, 3}) {
		t.Errorf("aksak: grouping %v", doc.Grouping)
	}
	// No onsets: empty lists, not null.
	out, _ = runGenRhythm(t, "--onsets", "0", "--steps", "4", "--json")
	if !strings.Contains(out, `"onsets": []`) || !strings.Contains(out, `"ioi": []`) {
		t.Errorf("empty rhythm must list [] for onsets and ioi:\n%s", out)
	}
}

func TestGenRhythmTimeline(t *testing.T) {
	out, err := runGenRhythm(t, "--timeline", "son-clave-2-3", "--json")
	if err != nil {
		t.Fatal(err)
	}
	doc := decodeGenRhythm(t, out)
	if doc.Name != "son-clave-2-3" || doc.Row != "..x.x...x..x..x." || doc.K != 5 || doc.N != 16 || doc.Lane != "bd" {
		t.Errorf("son-clave-2-3: %+v", doc)
	}
	if doc.Timeline == nil || doc.Timeline.ID != "son-clave-2-3" || doc.Timeline.Name == "" || doc.Timeline.Basis != "derived" || doc.Timeline.Source != doc.Timeline.SourceRef+" ("+doc.Timeline.SourceURL+")" || doc.Timeline.SourceRef == "" || doc.Timeline.SourceURL == "" {
		t.Errorf("timeline block: %+v", doc.Timeline)
	}
	// 3-2 rotated by 8 is 2-3.
	a, _ := runGenRhythm(t, "--timeline", "son-clave-3-2", "--rotate", "8")
	b, _ := runGenRhythm(t, "--timeline", "son-clave-2-3")
	if a != b {
		t.Errorf("son-clave-3-2 rotated by 8 = %q, son-clave-2-3 = %q", a, b)
	}
	// Every table row prints its own row.
	for _, tl := range musicmath.Timelines() {
		out, err := runGenRhythm(t, "--timeline", tl.ID, "--json")
		if err != nil {
			t.Fatal(tl.ID, err)
		}
		if got := decodeGenRhythm(t, out); got.Row != tl.Row || got.Name != tl.ID {
			t.Errorf("%s: %+v", tl.ID, got)
		}
	}
}

func TestGenRhythmRefusals(t *testing.T) {
	for _, tc := range []struct {
		args []string
		code string
		text []string
	}{
		{[]string{"--onsets", "9", "--steps", "8"}, "param", []string{"CICADA-PARAM: onsets must be 0 to steps", "9 onsets in 8 steps"}},
		{[]string{"--onsets", "-1", "--steps", "8"}, "param", []string{"onsets must be 0 to steps"}},
		{[]string{"--onsets", "3", "--steps", "65"}, "param", []string{"steps must be 1 to 64", "got 65"}},
		{[]string{"--onsets", "0", "--steps", "0"}, "param", []string{"steps must be 1 to 64"}},
		{[]string{"--onsets", "3", "--steps", "8", "--rotate", "8"}, "param", []string{"rotate must be 0 to 7", "got 8"}},
		{[]string{"--onsets", "3", "--steps", "8", "--rotate", "-1"}, "param", []string{"rotate must be 0 to 7"}},
		{[]string{"--timeline", "tresilo"}, "unknown_timeline", []string{`unknown timeline "tresilo"`, "tresillo", "cicada theory --timelines lists them"}},
		{[]string{"--timeline", "son-clave", "--rotate", "16"}, "unknown_timeline", []string{"son-clave-3-2", "son-clave-2-3"}},
		{[]string{"--timeline", "tresillo", "--rotate", "8"}, "param", []string{"rotate must be 0 to 7"}},
		{[]string{"--onsets", "3", "--steps", "8", "--group", "3"}, "param", []string{"group 3 does not divide steps (8 steps)"}},
		{[]string{"--onsets", "3", "--steps", "8", "--group", "2+2+3"}, "param", []string{`group "2+2+3" adds up to 7, not to steps (8)`}},
		{[]string{"--onsets", "3", "--steps", "8", "--group", "x"}, "param", []string{`group "x"`}},
		{[]string{"--onsets", "3", "--steps", "8", "--group", "0"}, "param", []string{`group "0"`}},
		{[]string{}, "usage", []string{"give --onsets with --steps, or --timeline"}},
		{[]string{"--onsets", "3"}, "usage", []string{"give --onsets with --steps, or --timeline"}},
		{[]string{"--steps", "8"}, "usage", []string{"give --onsets with --steps, or --timeline"}},
		{[]string{"--timeline", "tresillo", "--onsets", "3", "--steps", "8"}, "usage", []string{"give --onsets with --steps, or --timeline"}},
		{[]string{"--onsets", "3", "--steps", "8", "--lane", "b d"}, "param", []string{`lane "b d"`}},
		{[]string{"--onsets", "3", "--steps", "8", "--nope"}, "usage", []string{"CICADA-PARAM:"}},
		{[]string{"--onsets", "3", "--steps", "8", "extra"}, "usage", []string{"flags only"}},
	} {
		out, err := runGenRhythm(t, tc.args...)
		if err == nil {
			t.Errorf("%v: no error; output %q", tc.args, out)
			continue
		}
		if out != "" {
			t.Errorf("%v: text mode wrote %q to standard output", tc.args, out)
		}
		for _, want := range tc.text {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%v: error %q lacks %q", tc.args, err, want)
			}
		}
		if !strings.HasPrefix(err.Error(), "CICADA-PARAM: ") {
			t.Errorf("%v: error %q lacks the CICADA-PARAM prefix", tc.args, err)
		}
		// The same refusal as one JSON document.
		jsonOut, jsonErr := runGenRhythm(t, append(append([]string{}, tc.args...), "--json")...)
		if jsonErr == nil {
			t.Errorf("%v --json: no error", tc.args)
			continue
		}
		var doc struct {
			Schema string    `json:"schema"`
			OK     *bool     `json:"ok"`
			Error  jsonError `json:"error"`
		}
		if err := json.Unmarshal([]byte(jsonOut), &doc); err != nil {
			t.Errorf("%v --json: %v\n%s", tc.args, err, jsonOut)
			continue
		}
		if doc.Schema != "cicada.gen.rhythm.v1" || doc.OK == nil || *doc.OK || doc.Error.Code != tc.code || doc.Error.Message != jsonErr.Error() {
			t.Errorf("%v --json: %s (want code %s)", tc.args, jsonOut, tc.code)
		}
	}
}

// genRhythmScore wraps lines in a one-pattern score whose pattern has n
// steps at the step the length asks for (a bar of triplet eighths for 12).
func genRhythmScore(lines string, n int) string {
	step := ""
	switch n {
	case 8:
		step = "  step = 1/8\n"
	case 12:
		step = "  step = 1/8t\n"
	}
	return "tempo 120\n\ntrack drums drums {}\n\npattern beat drums {\n" + step + "  " + strings.TrimRight(lines, "\n") + "\n}\n\nscene main {\n  drums = beat\n}\n\nsong { main }\n"
}

func checkGenRhythmLane(t *testing.T, args []string, n int) {
	t.Helper()
	out, err := runGenRhythm(t, args...)
	if err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	path := filepath.Join(t.TempDir(), "rhythm.cicada")
	if err := os.WriteFile(path, []byte(genRhythmScore(out, n)), 0o644); err != nil {
		t.Fatal(err)
	}
	document, checkErr := runCheckJSON(t, path)
	if checkErr != nil || !document.Valid || document.Errors != 0 {
		t.Fatalf("%v printed %q; the checker refused it: %v\n%+v", args, out, checkErr, document)
	}
}

func TestGenRhythmRowChecks(t *testing.T) {
	for _, tc := range []struct {
		args []string
		n    int
	}{
		{[]string{"--onsets", "3", "--steps", "8"}, 8},
		{[]string{"--onsets", "5", "--steps", "8"}, 8},
		{[]string{"--onsets", "5", "--steps", "16", "--lane", "rs"}, 16},
		{[]string{"--onsets", "7", "--steps", "12"}, 12},
		{[]string{"--timeline", "son-clave-3-2"}, 16},
		{[]string{"--timeline", "son-clave-3-2", "--rotate", "8", "--lane", "cb"}, 16},
		{[]string{"--onsets", "7", "--steps", "16", "--rotate", "5"}, 16},
		{[]string{"--onsets", "0", "--steps", "16"}, 16},
		{[]string{"--onsets", "16", "--steps", "16"}, 16},
		{[]string{"--timeline", "bembe"}, 12},
		{[]string{"--onsets", "7", "--steps", "12", "--group", "3"}, 12},
		{[]string{"--onsets", "3", "--steps", "7"}, 7},
		{[]string{"--onsets", "3", "--steps", "7", "--group", "2+2+3"}, 7},
		{[]string{"--timeline", "aksak"}, 9},
		{[]string{"--timeline", "samba-bell"}, 16},
	} {
		checkGenRhythmLane(t, tc.args, tc.n)
	}
	// Every length the validator takes, and every table row, gives a valid lane.
	for n := 1; n <= 64; n++ {
		checkGenRhythmLane(t, []string{"--onsets", fmt.Sprint((n + 1) / 2), "--steps", fmt.Sprint(n), "--rotate", fmt.Sprint(n - 1)}, n)
	}
	for _, tl := range musicmath.Timelines() {
		checkGenRhythmLane(t, []string{"--timeline", tl.ID}, len(tl.Row))
	}
}

// A score that puts the printed row into a pattern also keeps the onsets the
// command reports: the row is the rhythm, not a look-alike.
func TestGenRhythmRowMatchesTheMathematics(t *testing.T) {
	for _, tc := range [][2]int{{3, 8}, {5, 8}, {5, 16}, {7, 12}, {7, 16}, {9, 16}, {11, 24}} {
		for _, r := range []int{0, 1, tc[1] / 2} {
			out, err := runGenRhythm(t, "--onsets", fmt.Sprint(tc[0]), "--steps", fmt.Sprint(tc[1]), "--rotate", fmt.Sprint(r), "--json")
			if err != nil {
				t.Fatal(err)
			}
			doc := decodeGenRhythm(t, out)
			want := musicmath.Euclid(tc[0], tc[1]).Rotate(r)
			if doc.Row != want.String() || !reflect.DeepEqual(doc.Onsets, want.Onsets()) {
				t.Errorf("E(%d,%d) rotated %d: %+v", tc[0], tc[1], r, doc)
			}
		}
	}
}

// gen with no "rhythm" word is the old generator: a fixture still matches.
func TestGenUnchanged(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join(repositoryRoot(), "examples", "gen", "seed-0007.cicada"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := generateToFile(t, "--seed", "7", "--key", "a", "--scale", "minor", "--voice", "acid")
	if err != nil || got != string(fixture) {
		t.Fatalf("gen output changed: %v", err)
	}
	// "rhythm" must be the first word to reach the new command.
	if _, err := generateToFile(t, "--seed", "7", "rhythm"); err == nil {
		t.Error("gen with rhythm after a flag must stay a refusal")
	}
}

// The printed row, spaces removed, is the rhythm the command reports, for
// every timeline and for several --group choices.
func TestGenRhythmGroupedRowParsesBack(t *testing.T) {
	check := func(args []string, want musicmath.Rhythm) {
		t.Helper()
		out, err := runGenRhythm(t, args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		got, err := musicmath.ParseRow(strings.TrimSpace(strings.TrimPrefix(out, "bd: ")))
		if err != nil || got != want {
			t.Errorf("%v: printed %q parses to %v, %v; want %v", args, out, got, err, want)
		}
	}
	for _, tl := range musicmath.Timelines() {
		check([]string{"--timeline", tl.ID}, tl.Rhythm())
		check([]string{"--timeline", tl.ID, "--rotate", "1"}, tl.Rhythm().Rotate(1))
	}
	check([]string{"--onsets", "7", "--steps", "12", "--group", "2+2+2+2+4"}, musicmath.Euclid(7, 12))
	check([]string{"--onsets", "5", "--steps", "16", "--group", "3+3+3+3+4"}, musicmath.Euclid(5, 16))
}
