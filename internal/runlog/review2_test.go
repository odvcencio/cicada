package runlog

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"m31labs.dev/cicada/edit/editlog"
)

// linkedFolderCase builds a project whose store folder at depth is a link to
// a folder of the user's own files, and returns the project root, the
// store, and the victim folder.
func victimFolder(t *testing.T) string {
	t.Helper()
	victim := t.TempDir()
	for i := 0; i < 25; i++ {
		p := filepath.Join(victim, fmt.Sprintf("note%02d.txt", i))
		if err := os.WriteFile(p, []byte("mine"), 0o600); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-time.Duration(100-i) * time.Hour)
		os.Chtimes(p, old, old)
	}
	return victim
}

func victimIntact(t *testing.T, victim string) {
	t.Helper()
	entries, _ := os.ReadDir(victim)
	if len(entries) != 25 {
		names := []string{}
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("the user's folder now holds %d files: %v", len(entries), names)
	}
}

// Item 1: a store folder that is a link is never written, trimmed or read
// through. Each case links a different folder.
func TestLinkedStoreFoldersAreNotUsed(t *testing.T) {
	t.Run("crashes", func(t *testing.T) {
		root := project(t)
		s := projectStore(root)
		os.MkdirAll(s.Dir, 0o700)
		victim := victimFolder(t)
		if err := os.Symlink(victim, filepath.Join(s.Dir, crashFolder)); err != nil {
			t.Skip(err)
		}
		r := BeginWith(newEnv(t, root).opts, []string{"cicada", "check"}, "cli")
		if got := r.WriteCrash("boom"); got != "" {
			t.Fatalf("WriteCrash returned %q", got)
		}
		victimIntact(t, victim)
	})
	t.Run("telemetry", func(t *testing.T) {
		root := project(t)
		os.MkdirAll(filepath.Join(root, ".cicada"), 0o700)
		victim := victimFolder(t)
		if err := os.Symlink(victim, filepath.Join(root, ".cicada", "telemetry")); err != nil {
			t.Skip(err)
		}
		finishOne(t, newEnv(t, root))
		victimIntact(t, victim)
		r := BeginWith(newEnv(t, root).opts, []string{"cicada", "check"}, "cli")
		if r.WriteCrash("boom") != "" {
			t.Fatal("crash file written through a linked telemetry folder")
		}
		victimIntact(t, victim)
	})
	t.Run(".cicada", func(t *testing.T) {
		root := project(t)
		victim := victimFolder(t)
		if err := os.Symlink(victim, filepath.Join(root, ".cicada")); err != nil {
			t.Skip(err)
		}
		e := newEnv(t, root)
		finishOne(t, e)
		if err := SetOff(projectStore(root), true); err == nil {
			t.Fatal("SetOff wrote through a linked .cicada")
		}
		if _, err := Prune(e.opts, projectStore(root), 0); err == nil {
			t.Fatal("Prune worked through a linked .cicada")
		}
		victimIntact(t, victim)
	})
	t.Run("user store", func(t *testing.T) {
		loose := t.TempDir()
		e := newEnv(t, loose)
		victim := victimFolder(t)
		os.MkdirAll(e.state, 0o700)
		if err := os.Symlink(victim, filepath.Join(e.state, "telemetry")); err != nil {
			t.Skip(err)
		}
		finishOne(t, e)
		victimIntact(t, victim)
	})
}

// Item 1: trimming removes only names that are a run id plus .txt.
func TestCrashTrimmingOnlyRemovesCrashFiles(t *testing.T) {
	root := project(t)
	s := projectStore(root)
	dir := filepath.Join(s.Dir, crashFolder)
	os.MkdirAll(dir, 0o700)
	keep := []string{"notes.txt", "0123456789abcde.txt", "0123456789ABCDEF.txt", "0123456789abcdef.md", "0123456789abcdeg.txt"}
	for _, n := range keep {
		old := time.Now().Add(-1000 * time.Hour)
		p := filepath.Join(dir, n)
		os.WriteFile(p, []byte("x"), 0o600)
		os.Chtimes(p, old, old)
	}
	for i := 0; i < 25; i++ {
		p := filepath.Join(dir, fmt.Sprintf("%016x.txt", i+1))
		os.WriteFile(p, []byte("x"), 0o600)
		mod := time.Now().Add(-time.Duration(100-i) * time.Minute)
		os.Chtimes(p, mod, mod)
	}
	r := BeginWith(newEnv(t, root).opts, []string{"cicada"}, "cli")
	if r.WriteCrash("boom") == "" {
		t.Fatal("no crash file")
	}
	for _, n := range keep {
		if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
			t.Errorf("%s was removed", n)
		}
	}
	count := 0
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if isCrashName(e.Name()) {
			count++
		}
	}
	if count != KeepCrashes {
		t.Fatalf("%d crash files, want %d", count, KeepCrashes)
	}
}

// Item 2: a value that refers to itself. A regression is a fatal stack
// overflow, which would take the test binary down, so the case runs in a
// helper process and the test checks its exit status.
func TestCycleChild(t *testing.T) {
	kind := os.Getenv("RUNLOG_TEST_CYCLE")
	if kind == "" {
		t.Skip("helper process only")
	}
	type node struct {
		Name string `json:"name"`
		Next *node  `json:"next"`
	}
	e := newEnv(t, project(t))
	r := BeginWith(e.opts, []string{"cicada", "render"}, "cli")
	switch kind {
	case "pointer":
		n := &node{Name: "a"}
		n.Next = n
		r.SetResult("render", bptr(true), map[string]any{"n": n, "ok": true})
	case "map":
		m := map[string]any{"ok": true}
		m["self"] = m
		r.SetResult("render", bptr(true), m)
	case "slice":
		s := make([]any, 1)
		s[0] = s
		r.SetResult("render", bptr(true), map[string]any{"s": s, "ok": true})
	}
	if r.line.Result["ok"] != true || r.line.Result["gate"] != "render" {
		t.Fatalf("the rest of the result must survive: %v", r.line.Result)
	}
	data, _ := json.Marshal(r.line.Result)
	if len(data) > 1<<20 {
		t.Fatalf("result is %d bytes", len(data))
	}
}

func TestSelfReferringValuesDoNotCrash(t *testing.T) {
	for _, kind := range []string{"pointer", "map", "slice"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCycleChild$")
			cmd.Env = append(helperEnvironment("", ""), "RUNLOG_TEST_CYCLE="+kind)
			out, err := cmd.CombinedOutput()
			if err != nil {
				head := string(out)
				if len(head) > 400 {
					head = head[:400]
				}
				t.Fatalf("helper failed: %v\n%s", err, head)
			}
		})
	}
}

type embedded struct {
	Lufs float64 `json:"lufs"`
	Deep int
}
type textKey int

func (k textKey) MarshalText() ([]byte, error) { return []byte(fmt.Sprintf("k%d", int(k))), nil }

type outerShapes struct {
	embedded
	*Binary
	Ok      bool              `json:"ok"`
	Skip    string            `json:"-"`
	Name    string            `json:"renamed,omitempty"`
	Empty   []string          `json:"empty,omitempty"`
	Ptr     *int              `json:"ptr"`
	List    []Stage           `json:"list"`
	Floats  []float32         `json:"floats"`
	Strs    map[string]int    `json:"strs"`
	Ints    map[int]string    `json:"ints"`
	Texts   map[textKey]bool  `json:"texts"`
	When    time.Time         `json:"when"`
	Any     any               `json:"any"`
	Bytes   []byte            `json:"bytes"`
	Nil     map[string]string `json:"nil"`
	NilList []int             `json:"nil_list"`
	Zero    struct{}          `json:"zero,omitzero"`
	hidden  int
}

// Item 6: for values with no non-finite number, generic() then json.Marshal
// writes the same bytes as json.Marshal alone.
func TestGenericMatchesEncodingJSON(t *testing.T) {
	seven := 7
	full := outerShapes{
		embedded: embedded{Lufs: -14.5, Deep: 3}, Binary: &Binary{Version: "dev", SoundRevision: 2},
		Ok: true, Skip: "no", Name: "x", Empty: nil, Ptr: &seven,
		List: []Stage{{Name: "a", MS: 1.25, Attrs: map[string]int64{"z": 1, "a": 2}}}, Floats: []float32{0.1, 2.5},
		Strs: map[string]int{"b": 2, "a": 1}, Ints: map[int]string{10: "x", 2: "y"}, Texts: map[textKey]bool{3: true},
		When: time.Date(2026, 12, 8, 14, 0, 0, 5, time.UTC), Any: map[string]any{"k": []any{1, "two", nil}},
		Bytes: []byte("hi"), hidden: 1,
	}
	cases := map[string]any{
		"everything":       full,
		"pointer to it":    &full,
		"nil embedded ptr": outerShapes{Ok: true},
		"plain map":        map[string]any{"a": 1, "b": []string{"x"}, "c": map[string]any{"d": true}},
		"int keys":         map[int]float64{2: 1.5, 10: 2},
		"typed slice":      []Stage{{Name: "s"}},
		"slice of ptr":     []*Binary{{Version: "v"}, nil},
		"time":             time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		"string, bool":     []any{"é<>&", true, 3, 1e21, 0.000001},
		"line":             Line{Schema: RunSchema, Args: []string{"a"}, Stages: []Stage{}, Result: map[string]any{"x": 1}},
	}
	for name, v := range cases {
		t.Run(name, func(t *testing.T) {
			want, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			got, err := json.Marshal(generic(reflectValue(v)))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("\n got %s\nwant %s", got, want)
			}
		})
	}
}

// Item 6: promoted fields and non-finite numbers inside int-keyed maps.
func TestGenericEmbeddedAndNonFiniteInMaps(t *testing.T) {
	e := newEnv(t, project(t))
	r := BeginWith(e.opts, []string{"cicada", "render"}, "cli")
	r.SetResult("", nil, struct {
		embedded
		Ok bool `json:"ok"`
	}{embedded{Lufs: -14}, true})
	if r.line.Result["lufs"] != -14.0 || r.line.Result["ok"] != true || r.line.Result["Deep"] != 0.0 {
		t.Fatalf("embedded fields lost: %v", r.line.Result)
	}
	r2 := BeginWith(e.opts, []string{"cicada", "render"}, "cli")
	r2.SetResult("render", nil, map[string]any{"ok": true, "per": map[int]float64{1: math.NaN(), 2: 3}})
	per, _ := r2.line.Result["per"].(map[string]any)
	if r2.line.Result["ok"] != true || len(per) != 2 || per["1"] != nil || per["2"] != 3.0 {
		t.Fatalf("result %v", r2.line.Result)
	}
	// Two embedded structs with the same field name hide each other, unless
	// one is tagged: the same rule as encoding/json.
	type a struct{ X int }
	type b struct{ X int }
	type c struct {
		a
		b
	}
	got, _ := json.Marshal(generic(reflectValue(c{})))
	want, _ := json.Marshal(c{})
	if string(got) != string(want) {
		t.Fatalf("ambiguous names: got %s want %s", got, want)
	}
}

// Item 3: foreign edits are marked and counted apart.
func TestSessionForeignEdits(t *testing.T) {
	root := project(t)
	s := projectStore(root)
	run := func(id, at string) Line {
		return fixtureLine(id, at, func(l *Line) {
			l.Session = "s1"
			l.Score = &Score{Path: "main.cicada", Revision: "r1"}
		})
	}
	writeFixture(t, s, RunsFile, run("a000000000000001", "2026-12-08T14:00:00.000Z"), run("a000000000000002", "2026-12-08T14:10:00.000Z"))
	logPath := editlog.Path(filepath.Join(root, "main.cicada"))
	for _, rec := range []editlog.Record{
		{Parent: "r1", Revision: "rA", Author: "me", Session: "s1", At: time.Date(2026, 12, 8, 14, 1, 0, 0, time.UTC)},
		{Parent: "rA", Revision: "rB", Author: "bob", Session: "", At: time.Date(2026, 12, 8, 14, 2, 0, 0, time.UTC)},
		{Parent: "rB", Revision: "rC", Author: "studio", Session: "9f3a", At: time.Date(2026, 12, 8, 14, 3, 0, 0, time.UTC)},
	} {
		rec.Intents = []json.RawMessage{}
		if err := editlog.AppendCommit(logPath, rec); err != nil {
			t.Fatal(err)
		}
	}
	doc, err := Session(mustRead(t, s), SessionQuery{ID: "s1", Home: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Session.EditsWritten != 1 || doc.Session.EditsOther != 2 {
		t.Fatalf("written %d other %d, want 1 and 2", doc.Session.EditsWritten, doc.Session.EditsOther)
	}
	text := renderString(func(b *bytes.Buffer) { RenderSession(b, doc, utc) })
	for _, want := range []string{"1 edit written", "2 edits by others", "edit by bob [other] -> rB", "edit by studio [session 9f3a] -> rC"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "edit by me [") {
		t.Errorf("the session's own edit must carry no mark:\n%s", text)
	}
	// In an inferred session an empty session id is the session's own.
	user := Store{Dir: filepath.Join(t.TempDir(), "telemetry"), User: true}
	home := t.TempDir()
	score := fixtureLine("b000000000000001", "2026-12-08T14:00:00.000Z", func(l *Line) { l.Score = &Score{Path: "~/main.cicada", Revision: "r1"} })
	score2 := fixtureLine("b000000000000002", "2026-12-08T14:10:00.000Z", func(l *Line) { l.Score = &Score{Path: "~/main.cicada", Revision: "r1"} })
	writeFixture(t, user, RunsFile, score, score2)
	editlog.AppendCommit(editlog.Path(filepath.Join(home, "main.cicada")), editlog.Record{Parent: "r1", Revision: "rX", Author: "cli", At: time.Date(2026, 12, 8, 14, 5, 0, 0, time.UTC), Intents: []json.RawMessage{}})
	inf, err := Session(mustRead(t, user), SessionQuery{Home: home})
	if err != nil || !inf.Session.Inferred || inf.Session.EditsWritten != 1 || inf.Session.EditsOther != 0 {
		t.Fatalf("inferred: %+v %v", inf.Session, err)
	}
}

// Item 5: "~" is the home folder only for user-store entries.
func TestTildeFolderInsideProject(t *testing.T) {
	root := project(t)
	os.MkdirAll(filepath.Join(root, "~"), 0o700)
	home := t.TempDir()
	e := newEnv(t, filepath.Join(root, "~"))
	r := BeginWith(e.opts, []string{"cicada", "check"}, "cli")
	r.SetScore("song.cicada", "r1")
	r.Finish(0)
	log := mustRead(t, projectStore(root))
	if got, want := absScore(log.Entries[0], home), filepath.Join(root, "~", "song.cicada"); got != want {
		t.Fatalf("score resolves to %q, want %q", got, want)
	}
	// And a user-store entry still expands.
	user := Store{Dir: t.TempDir(), User: true}
	e2 := Entry{Line: Line{Score: &Score{Path: "~/song.cicada"}}, Store: user}
	if got := absScore(e2, home); got != filepath.Join(home, "song.cicada") {
		t.Fatalf("user store: %q", got)
	}
}

// Item 8: the minimal line keeps via and binary, so trend still groups it.
func TestMinimalLineKeepsBinaryAndVia(t *testing.T) {
	line := fixtureLine("a000000000000001", "2026-12-08T10:00:00.000Z", func(l *Line) {
		l.Via = "mcp"
		l.ErrorCode = strings.Repeat("e", 20000)
		l.Binary = Binary{Version: "dev", Revision: "58f19b05a1c2", Modified: true, SoundRevision: 2}
	})
	data, err := line.encode()
	if err != nil || len(data) > MaxLineBytes {
		t.Fatalf("%d bytes, %v", len(data), err)
	}
	s := Store{Dir: t.TempDir()}
	writeFixture(t, s, RunsFile, string(data))
	log := mustRead(t, s)
	if log.Skipped != 0 || len(log.Entries) != 1 {
		t.Fatalf("minimal line did not read: %d entries, %d skipped", len(log.Entries), log.Skipped)
	}
	l := log.Entries[0].Line
	if l.Via != "mcp" || l.Binary.Revision != "58f19b05a1c2" || !l.Binary.Modified || l.Binary.SoundRevision != 2 || !l.Truncated {
		t.Fatalf("line %+v", l)
	}
	doc, _ := Trend(log, TrendQuery{})
	if doc.Rows[0].Key != "58f19b05a1c2+" {
		t.Fatalf("trend key %q", doc.Rows[0].Key)
	}
}

// Item 10: no test reads the process environment. With the variables the
// Makefile and CI export, Begin and the default status read nothing from it
// when the test passes Options.
func TestOptionsOverrideProcessEnvironment(t *testing.T) {
	t.Setenv("CICADA_TELEMETRY", "off")
	t.Setenv("CICADA_SESSION", "from-shell")
	t.Setenv("CICADA_ACTOR", "from-shell")
	root := project(t)
	e := newEnv(t, root)
	r := BeginWith(e.opts, []string{"cicada", "check"}, "cli")
	if r.line.Session != "" || r.line.Actor != "cli" {
		t.Fatalf("session %q actor %q: the shell's variables leaked in", r.line.Session, r.line.Actor)
	}
	r.Finish(0)
	if len(readLines(t, projectStore(root).File(RunsFile))) != 1 {
		t.Fatal("the shell's CICADA_TELEMETRY=off stopped a test that set its own environment")
	}
}
