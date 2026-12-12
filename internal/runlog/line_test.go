package runlog

import (
	"bytes"
	"encoding/json"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The stored line, key by key, so a renamed or dropped field fails here.
func TestStoredLineShape(t *testing.T) {
	root := project(t)
	e := newEnv(t, root)
	e.env["CICADA_SESSION"] = "song-42"
	e.env["CICADA_ACTOR"] = "claude"
	r := BeginWith(e.opts, []string{"cicada", "prove", "main.cicada", "--json"}, "cli")
	r.SetScore("main.cicada", "7be210d4")
	r.SetRevisionAfter("c09d5e11")
	r.SetErrorCode("score_unreadable")
	r.SetResult("prove", bptr(false), map[string]any{"proved": false, "failing": []string{"pitch.loudest_is_written"}})
	r.AddStage("inspect", 0.4, 61.2341, map[string]int64{"frames": 5})
	r.Finish(3)

	lines := readLines(t, projectStore(root).File(RunsFile))
	if len(lines) != 1 {
		t.Fatalf("%d lines", len(lines))
	}
	want := `{"schema":"cicada.run.v1","id":"0100000000000000","at":"2026-12-08T14:00:00.000Z","session":"song-42","actor":"claude","via":"cli",` +
		`"binary":{"version":"dev","revision":"58f19b05a1c2","modified":true,"sound_revision":2},` +
		`"host":{"os":"` + runtimeOS + `","arch":"` + runtimeArch + `","cpus":` + strconv.Itoa(runtimeCPUs) + `},` +
		`"command":"prove","args":["main.cicada","--json"],"cwd":".",` +
		`"score":{"path":"main.cicada","revision":"7be210d4","revision_after":"c09d5e11"},` +
		`"exit":3,"error_code":"score_unreadable","wall_ms":10,` +
		`"cpu_user_ms":12.346,"cpu_sys_ms":4.5,"peak_rss_bytes":1048576,` +
		`"stages":[{"name":"inspect","start_ms":0.4,"ms":61.234,"attrs":{"frames":5}}],` +
		`"result":{"failing":["pitch.loudest_is_written"],"gate":"prove","passed":false,"proved":false}}`
	if string(lines[0]) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", lines[0], want)
	}
	if fields := (&Line{}); json.Unmarshal(lines[0], fields) != nil || fields.Gate() != "prove" || *fields.Passed() {
		t.Fatal("gate and passed must read back")
	}
}

func TestPanicIsRecorded(t *testing.T) {
	root := project(t)
	e := newEnv(t, root)
	r := BeginWith(e.opts, []string{"cicada", "render"}, "cli")
	frames := make([]string, 12)
	for i := range frames {
		frames[i] = "pkg.f" + strconv.Itoa(i)
	}
	r.SetPanic(strings.Repeat("é", 2000), frames, "crashes/"+r.ID()+".txt")
	r.SetErrorCode("internal_error")
	r.Finish(1)
	log := mustRead(t, projectStore(root))
	p := log.Entries[0].Line.Panic
	if p == nil || len(p.Frames) != MaxFrames || len(p.Value) > 1024 || p.CrashFile == "" {
		t.Fatalf("panic %+v", p)
	}
}

func TestStoreInfoView(t *testing.T) {
	root := project(t)
	s := projectStore(root)
	e := newEnv(t, root)
	// Before anything is written: not created, but writable.
	doc := StoreInfo(e.opts, s)
	if !doc.Writable || !doc.Enabled || len(doc.Files) != 0 {
		t.Fatalf("empty store: %+v", doc)
	}
	if _, err := os.Stat(s.Dir); err == nil {
		t.Fatal("StoreInfo created the folder")
	}
	writeFixture(t, s, "runs.1.jsonl", fixtureLine("a000000000000001", "2026-12-08T10:00:00.000Z", nil))
	writeFixture(t, s, RunsFile,
		fixtureLine("a000000000000002", "2026-12-08T11:00:00.000Z", nil),
		fixtureLine("a000000000000003", "2026-12-08T12:00:00.000Z", nil))
	if err := SetOff(s, true); err != nil {
		t.Fatal(err)
	}
	doc = StoreInfo(e.opts, s)
	var buf bytes.Buffer
	RenderStore(&buf, doc, utc)
	// The file sizes depend on the encoded lines, so print them from the doc.
	want := "store " + s.Dir + "\n" +
		"project store of " + root + ", writable\n" +
		"telemetry is off: this store has an off marker\n\n" +
		"  file          bytes  lines\n" +
		"  runs.1.jsonl  " + strconv.FormatInt(doc.Files[0].Bytes, 10) + "    1\n" +
		"  runs.jsonl    " + strconv.FormatInt(doc.Files[1].Bytes, 10) + "    2\n"
	if buf.String() != want {
		t.Fatalf("got:\n%s\nwant:\n%s", buf.String(), want)
	}
	if doc.Schema != "cicada.log.store.v1" || doc.Reason != ReasonMarker || doc.Files[0].Lines != 1 || doc.Files[1].Lines != 2 || doc.Files[1].Bytes == 0 {
		t.Fatalf("doc %+v", doc)
	}
	user, _ := UserStore(e.opts)
	if d := StoreInfo(e.opts, user); d.Scope != "user" || d.Root != "" {
		t.Fatalf("user doc %+v", d)
	}
}

func TestShowText(t *testing.T) {
	p, u := viewFixture(t)
	e, err := Show(mustRead(t, p, u), "5f0c9a1e")
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	RenderShow(&buf, e, utc)
	head := strings.SplitN(buf.String(), "\n\n", 2)[0]
	want := "run 5f0c9a1e7b2d4c63  prove  2026-12-08 14:03:41\n" +
		"score main.cicada  revision 7be210d4\n" +
		"exit 3, 2214.0 ms wall, binary 58f19b05a1c2, sound revision 2"
	if head != want {
		t.Fatalf("got:\n%s\nwant:\n%s", head, want)
	}
	if !strings.Contains(buf.String(), `"id": "5f0c9a1e7b2d4c63"`) {
		t.Fatal("the stored line should follow the summary")
	}
}

func TestTextPrintsLocalTimeUnlessUTC(t *testing.T) {
	old := time.Local
	time.Local = time.FixedZone("test", 2*3600)
	t.Cleanup(func() { time.Local = old })
	at := "2026-12-08T14:00:00.000Z"
	if got := (TextOptions{UTC: true}).clock(at); got != "2026-12-08 14:00:00" {
		t.Fatalf("utc: %s", got)
	}
	if got := (TextOptions{}).clock(at); got != "2026-12-08 16:00:00" {
		t.Fatalf("local: %s", got)
	}
}

// The package must not depend on the audio, render, host or command code. A
// direct import is checked; edit/editlog, which the session view needs, pulls
// kernel packages in below it, which is outside this rule.
func TestImportsNoHeavyPackages(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	fset := token.NewFileSet()
	for _, name := range files {
		f, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			for _, banned := range []string{"/kernel", "/render", "/host", "/cmd"} {
				if strings.HasPrefix(path, "m31labs.dev/cicada"+banned+"/") || path == "m31labs.dev/cicada"+banned {
					t.Errorf("%s imports %s", name, path)
				}
			}
		}
	}
}

// Begin and Finish into a temporary folder stay under 100 allocations.
func TestAllocationBudget(t *testing.T) {
	root := project(t)
	e := newEnv(t, root)
	e.opts.Wait = 10 * time.Second
	// A first run creates the folder, so the measured runs only append.
	BeginWith(e.opts, []string{"cicada", "check"}, "cli").Finish(0)
	args := []string{"cicada", "check", "main.cicada", "--json"}
	allocs := testing.AllocsPerRun(50, func() {
		r := BeginWith(e.opts, args, "cli")
		r.SetScore("main.cicada", "7be210d4")
		r.Finish(0)
	})
	t.Logf("allocations per Begin and Finish: %.0f", allocs)
	if allocs > 100 {
		t.Fatalf("%.0f allocations, budget 100", allocs)
	}
}
