package runlog

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"m31labs.dev/cicada/internal/stagetime"
)

// --- item 1: the live writer never stalls its caller ---

func settleGoroutines(t *testing.T, want int) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if runtime.NumGoroutine() <= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%d goroutines remain, want at most %d", runtime.NumGoroutine(), want)
}

// gatedFile is a real file whose Write waits until release is closed, like a
// disk that is stuck and then comes back.
type gatedFile struct {
	File
	release chan struct{}
}

func (g gatedFile) Write(p []byte) (int, error) {
	<-g.release
	return g.File.Write(p)
}

func gatedOpen(release chan struct{}) func(string, int, os.FileMode) (File, error) {
	return func(name string, flag int, perm os.FileMode) (File, error) {
		f, err := os.OpenFile(name, flag, perm)
		if err != nil {
			return nil, err
		}
		return gatedFile{f, release}, nil
	}
}

func TestLiveWriterNeverStallsTheCaller(t *testing.T) {
	root := project(t)
	e := newEnv(t, root)
	release := make(chan struct{})
	e.opts.Open = gatedOpen(release)
	baseline := runtime.NumGoroutine()
	live := NewLive(e.opts, "studio", "s1", nil, studioDevice)
	start := time.Now()
	live.Start()
	for i := 0; i < 1000; i++ {
		live.Health(Health{At: "2026-12-08T10:00:00.000Z", WindowS: 10})
	}
	if d := time.Since(start); d > 100*time.Millisecond {
		t.Fatalf("1001 calls took %v with the writer stuck", d)
	}
	if grown := runtime.NumGoroutine() - baseline; grown > 2 {
		t.Fatalf("%d goroutines started", grown)
	}
	if accepted := live.pending.Load(); accepted > LiveQueue+1 || live.Dropped() == 0 {
		t.Fatalf("accepted %d, dropped %d: want at most %d accepted", accepted, live.Dropped(), LiveQueue+1)
	}

	// The disk comes back. The queued lines are written; then one health line
	// reports the drops still unreported, and the end line any later ones.
	close(release)
	if !live.Flush(5 * time.Second) {
		t.Fatal("the queue did not drain")
	}
	live.Health(Health{At: "2026-12-08T10:00:20.000Z", WindowS: 10})
	live.End(SessionEnd{})
	log, _ := ReadLive(projectStore(root))
	d := log.Sessions[0]
	written := len(d.Health) + 2 // start and end lines
	var reported uint64
	for _, h := range d.Health {
		reported += h.DroppedLines
	}
	reported += d.End.DroppedLines
	// 1001 lines, one more health line and the end line were offered. Each
	// is on disk or counted as dropped; a dropped line's count is never lost,
	// even when it was to be reported on a line that was itself dropped.
	if offered := 1003; uint64(written)+reported != uint64(offered) {
		t.Fatalf("%d lines on disk and %d dropped reported: want %d in all", written, reported, offered)
	}
	if live.Dropped() != 0 {
		t.Fatalf("%d dropped lines were never reported", live.Dropped())
	}
	settleGoroutines(t, baseline)
}

func TestEndBoundsItsWaitAndStopsTheWriter(t *testing.T) {
	root := project(t)
	e := newEnv(t, root)
	release := make(chan struct{})
	e.opts.Open = func(string, int, os.FileMode) (File, error) { return blockingFile{release}, nil }
	baseline := runtime.NumGoroutine()
	live := NewLive(e.opts, "studio", "s1", nil, Device{})
	live.Start()
	start := time.Now()
	live.End(SessionEnd{})
	d := time.Since(start)
	if d < 200*time.Millisecond || d > EndWait+400*time.Millisecond {
		t.Fatalf("End took %v with the writer stuck, want about %v", d, EndWait)
	}
	// After End every call does nothing.
	before := live.pending.Load()
	live.Health(Health{})
	live.Glitch(Glitch{Source: "x", Count: 1})
	live.Start()
	live.End(SessionEnd{})
	if live.pending.Load() != before || live.Dropped() != 0 {
		t.Fatal("a call after End had an effect")
	}
	// The one stuck write holds one goroutine; when it returns, none is left.
	close(release)
	settleGoroutines(t, baseline)
}

func TestEndWithoutAnyEarlierLine(t *testing.T) {
	root := project(t)
	live := NewLive(newEnv(t, root).opts, "play", "s1", nil, Device{})
	live.End(SessionEnd{Exit: "error"})
	log, _ := ReadLive(projectStore(root))
	if len(log.Sessions) != 1 || log.Sessions[0].End == nil || log.Sessions[0].End.Exit != "error" {
		t.Fatalf("%+v", log.Sessions)
	}
}

// --- item 2: CPU time belongs to the run ---

func TestCPUTimeIsPerRunAndPeakIsLeftOutForMCP(t *testing.T) {
	root := project(t)
	e := newEnv(t, root)
	// Readings: (Begin 1) 100/50, (Finish 1) 110/55, (Begin 2) 110/55,
	// (Finish 2) 111/55.5. The process total only grows.
	readings := [][2]float64{{100, 50}, {110, 55}, {110, 55}, {111, 55.5}}
	var n atomic.Int32
	e.opts.Usage = func() (float64, float64, int64, bool) {
		r := readings[int(n.Add(1))-1]
		return r[0], r[1], 64 << 20, true
	}
	first := BeginWith(e.opts, []string{"cicada", "check"}, "mcp")
	first.Finish(0)
	second := BeginWith(e.opts, []string{"cicada", "check"}, "mcp")
	second.Finish(0)
	log := mustRead(t, projectStore(root))
	a, b := log.Entries[0].Line, log.Entries[1].Line
	if a.ID == second.ID() {
		a, b = b, a
	}
	if *a.CPUUserMS != 10 || *a.CPUSysMS != 5 || *b.CPUUserMS != 1 || *b.CPUSysMS != 0.5 {
		t.Fatalf("cpu: first %v %v, second %v %v", *a.CPUUserMS, *a.CPUSysMS, *b.CPUUserMS, *b.CPUSysMS)
	}
	if a.PeakRSSBytes != nil || b.PeakRSSBytes != nil {
		t.Fatal("peak_rss_bytes belongs to the server process, not to a call")
	}
	// A command line run keeps the peak.
	n.Store(0)
	cli := BeginWith(e.opts, []string{"cicada", "check"}, "cli")
	cli.Finish(0)
	log = mustRead(t, projectStore(root))
	var got *Line
	for i := range log.Entries {
		if log.Entries[i].Line.ID == cli.ID() {
			got = &log.Entries[i].Line
		}
	}
	if got == nil || got.PeakRSSBytes == nil || *got.PeakRSSBytes != 64<<20 {
		t.Fatalf("cli line %+v", got)
	}
	// A reading that went backwards is 0, never negative.
	e.opts.Usage = func() (float64, float64, int64, bool) {
		if n.Add(1)%2 == 1 {
			return 200, 100, 1, true
		}
		return 150, 90, 1, true
	}
	BeginWith(e.opts, []string{"cicada", "check"}, "cli").Finish(0)
	last := mustRead(t, projectStore(root)).Entries
	if l := last[len(last)-1].Line; *l.CPUUserMS < 0 || *l.CPUSysMS < 0 {
		t.Fatalf("negative: %v %v", *l.CPUUserMS, *l.CPUSysMS)
	}
}

// --- item 3: the score of a live line ---

func TestLiveLinesNameTheScorePlaying(t *testing.T) {
	root := project(t)
	e := newEnv(t, root)
	live := NewLive(e.opts, "studio", "s1", &Score{Path: "main.cicada", Revision: "r1-at-start"}, Device{})
	live.Start()
	live.Glitch(Glitch{At: "2026-12-08T10:00:01.000Z", Source: "late_command", Count: 1})
	live.SetScore(&Score{Path: filepath.Join(root, "main.cicada"), Revision: "r2-after-swap"})
	live.Glitch(Glitch{At: "2026-12-08T10:00:02.000Z", Source: "late_command", Count: 1})
	live.Glitch(Glitch{At: "2026-12-08T10:00:03.000Z", Source: "late_command", Count: 1, Score: &Score{Path: "x.cicada", Revision: "own"}})
	live.End(SessionEnd{})
	log, _ := ReadLive(projectStore(root))
	d := log.Sessions[0]
	if d.Start.Score.Revision != "r1-at-start" {
		t.Fatalf("start line %+v", d.Start.Score)
	}
	got := []string{d.Glitch[0].Score.Revision, d.Glitch[1].Score.Revision, d.Glitch[2].Score.Revision, d.End.Score.Revision}
	want := []string{"r1-at-start", "r2-after-swap", "own", "r2-after-swap"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("revisions %v, want %v", got, want)
	}
	if d.Glitch[1].Score.Path != "main.cicada" {
		t.Fatalf("path %q: SetScore must fit the path to the store", d.Glitch[1].Score.Path)
	}
}

// --- item 4: sessions that share an id ---

func TestTwoLiveSessionsWithOneSessionID(t *testing.T) {
	root := project(t)
	run := func(kind string, startAt, glitchAt, endAt string) *Live {
		e := newEnv(t, root)
		e.opts.Rand = nil
		var clock time.Time
		e.opts.Now = func() time.Time { return clock }
		live := NewLive(e.opts, kind, "song-42", &Score{Path: "main.cicada", Revision: "r-" + kind}, studioDevice)
		clock = at(startAt)
		live.Start()
		live.Glitch(Glitch{At: glitchAt, Source: "engine_overload", Count: 1, Pos: GlitchPosition{Bar: 1, Beat: 1}, TempoMilli: 120000, Device: studioDevice})
		clock = at(endAt)
		live.End(SessionEnd{DurationS: 60, PlayS: 50, Glitches: 1})
		return live
	}
	first := run("play", "2026-12-08T10:00:00.000Z", "2026-12-08T10:00:20.000Z", "2026-12-08T10:01:00.000Z")
	second := run("studio", "2026-12-08T11:00:00.000Z", "2026-12-08T11:00:20.000Z", "2026-12-08T11:01:00.000Z")
	if first.LiveID() == second.LiveID() || len(first.LiveID()) != 16 {
		t.Fatalf("live ids %q %q", first.LiveID(), second.LiveID())
	}
	log, err := ReadLive(projectStore(root))
	if err != nil || len(log.Sessions) != 2 {
		t.Fatalf("%d live sessions, %v: runs that share a session id must stay apart", len(log.Sessions), err)
	}
	for _, d := range log.Sessions {
		if d.Start == nil || d.End == nil || len(d.Glitch) != 1 || d.Start.LiveID != d.LiveID {
			t.Fatalf("session %+v", d)
		}
	}
	// By session id: the latest, with the other listed.
	doc, err := Glitches(log, GlitchQuery{Session: "song-42"})
	if err != nil || doc.Session.LiveID != second.LiveID() || doc.Session.Kind != "studio" || len(doc.Siblings) != 1 || doc.Siblings[0].LiveID != first.LiveID() {
		t.Fatalf("by session id: %+v %v", doc.Session, err)
	}
	text := renderString(func(b *bytes.Buffer) { RenderGlitches(b, doc, utc) })
	if !strings.Contains(text, "this is live session "+second.LiveID()) || !strings.Contains(text, first.LiveID()+" (play)") {
		t.Fatalf("text:\n%s", text)
	}
	// By live id: that one alone.
	one, err := Glitches(log, GlitchQuery{Session: first.LiveID()})
	if err != nil || one.Session.Kind != "play" || len(one.Siblings) != 1 {
		t.Fatalf("by live id: %+v %v", one.Session, err)
	}
	// All of them, each on its own.
	all, err := GlitchesAll(log, GlitchQuery{Session: "song-42"})
	if err != nil || len(all) != 2 || all[0].Session.Kind != "play" || all[1].Session.Kind != "studio" || len(all[0].Events) != 1 {
		t.Fatalf("all: %v", err)
	}
	if _, err := GlitchesAll(log, GlitchQuery{Session: "nope"}); err == nil {
		t.Fatal("unknown session")
	}
	// Lines without live_id (written before it existed) group by session.
	old := Store{Dir: t.TempDir()}
	writeFixture(t, old, LiveFile,
		`{"schema":"cicada.session.v1","id":"x","at":"2026-12-08T10:00:00.000Z","session":"old","phase":"start","kind":"play"}`,
		`{"schema":"cicada.health.v1","at":"2026-12-08T10:00:10.000Z","session":"old","window_s":10}`)
	olog, _ := ReadLive(old)
	if len(olog.Sessions) != 1 || olog.Sessions[0].LiveID != "" || olog.Sessions[0].Start == nil || len(olog.Sessions[0].Health) != 1 {
		t.Fatalf("old lines: %+v", olog.Sessions)
	}
}

// --- item 5: the slow view's arithmetic ---

func TestSlowViewNestingByTime(t *testing.T) {
	line := fixtureLine("a000000000000001", "2026-12-08T14:00:00.000Z", func(l *Line) {
		l.Command = "apply"
		l.WallMS = 130
		l.Stages = []Stage{
			{Name: "apply.plan", StartMS: 0, MS: 10},
			{Name: "apply.write", StartMS: 10, MS: 100},
			{Name: "apply.render_check", StartMS: 20, MS: 50}, // inside apply.write, though not a name prefix
			{Name: "apply.log", StartMS: 110, MS: 10},
		}
	})
	doc := slowOf(t, line)
	byName := map[string]SlowStage{}
	for _, s := range doc.Stages {
		byName[s.Name] = s
	}
	if !byName["apply.render_check"].Nested || byName["apply.render_check"].Parent != "apply.write" || byName["apply.write"].Nested {
		t.Fatalf("nesting: %+v", byName)
	}
	if math.Abs(float64(doc.OutsideMS)-10) > 1e-9 {
		t.Fatalf("outside %v, want 130 - 120 = 10", doc.OutsideMS)
	}
	sum := float64(doc.OutsideShare)
	for _, s := range doc.Stages {
		if s.TopLevel {
			sum += float64(s.Share)
		}
	}
	if math.Abs(sum-1) > 1e-9 {
		t.Fatalf("top-level shares and outside add up to %v, want 1", sum)
	}
	text := renderString(func(b *bytes.Buffer) { RenderSlow(b, doc, utc) })
	if !strings.Contains(text, "(38%)") || !strings.Contains(text, "(outside a stage)") {
		t.Fatalf("text:\n%s", text)
	}
}

func TestSlowViewNullSpanTime(t *testing.T) {
	line := fixtureLine("a000000000000001", "2026-12-08T14:00:00.000Z", func(l *Line) {
		l.Command = "render"
		l.WallMS = 100
		l.Stages = []Stage{
			{Name: "inspect", StartMS: 0, MS: 40},
			{Name: "render.measure", StartMS: 40, MS: Num(math.NaN())},
			{Name: "describe", StartMS: Num(math.Inf(1)), MS: 5},
		}
	})
	doc := slowOf(t, line)
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("a null span time must not fail the encoding: %v", err)
	}
	if !strings.Contains(string(data), `"share":null`) {
		t.Fatalf("want a null share: %s", data)
	}
	if float64(doc.OutsideMS) != 60 {
		t.Fatalf("outside %v: spans with a null time count for nothing", doc.OutsideMS)
	}
	text := renderString(func(b *bytes.Buffer) { RenderSlow(b, doc, utc) })
	if !strings.Contains(text, "render.measure") || !strings.Contains(text, " -") {
		t.Fatalf("text:\n%s", text)
	}
}

func TestSlowViewOverlappingParallelSpans(t *testing.T) {
	// Two spans that overlap without one holding the other: both are top
	// level, and the outside time uses the union, not the sum.
	line := fixtureLine("a000000000000001", "2026-12-08T14:00:00.000Z", func(l *Line) {
		l.WallMS = 100
		l.Stages = []Stage{{Name: "analyze.stems", StartMS: 0, MS: 60}, {Name: "analyze.pitch", StartMS: 40, MS: 50}}
	})
	doc := slowOf(t, line)
	if float64(doc.OutsideMS) != 10 || !doc.Stages[0].TopLevel || !doc.Stages[1].TopLevel {
		t.Fatalf("%+v", doc)
	}
}

// --- item 6: types that embed pointers to each other ---

type cycA struct {
	*cycB
	*cycC
	X int
}
type cycB struct{ *cycA }
type cycC struct{ *cycA }

func TestEmbeddedPointerTypesDoNotBlowUp(t *testing.T) {
	done := make(chan []field, 1)
	go func() { done <- structFields(reflect.TypeOf(cycA{})) }()
	select {
	case got := <-done:
		if len(got) != 1 || got[0].name != "X" {
			t.Fatalf("fields %+v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("structFields did not return in 5 s")
	}
	a := &cycA{X: 1}
	a.cycB = &cycB{cycA: a}
	a.cycC = &cycC{cycA: a}
	done2 := make(chan *Run, 1)
	go func() {
		e := newEnv(t, project(t))
		r := BeginWith(e.opts, []string{"cicada", "render"}, "cli")
		r.SetResult("render", nil, map[string]any{"a": a, "ok": true})
		done2 <- r
	}()
	select {
	case r := <-done2:
		if r.line.Result["ok"] != true {
			t.Fatalf("result %v", r.line.Result)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("SetResult did not return in 5 s")
	}
	// The second call reads the cache.
	if _, ok := fieldCache.Load(reflect.TypeOf(cycA{})); !ok {
		t.Fatal("the field list was not cached")
	}
}

// --- item 7 ---

func TestSummaryIsCappedWhenStoredAndInTextViews(t *testing.T) {
	root := project(t)
	e := newEnv(t, root)
	r := BeginWith(e.opts, []string{"cicada", "render"}, "cli")
	r.SetResult("render", bptr(true), map[string]any{"summary": strings.Repeat("é", 400)})
	r.Finish(0)
	log := mustRead(t, projectStore(root))
	stored := log.Entries[0].Line.Result["summary"].(string)
	if len(stored) > MaxSummaryBytes || strings.ContainsRune(stored, '�') {
		t.Fatalf("stored summary is %d bytes", len(stored))
	}
	runs := Runs(log, RunsQuery{})
	text := renderString(func(b *bytes.Buffer) { RenderRuns(b, runs, utc) })
	line := strings.Split(strings.TrimRight(text, "\n"), "\n")[3]
	if n := strings.Count(line, "é"); n != 97 || !strings.Contains(line, "...") {
		t.Fatalf("text view shows %d characters:\n%s", n, line)
	}
	doc, _ := Session(log, SessionQuery{})
	stext := renderString(func(b *bytes.Buffer) { RenderSession(b, doc, utc) })
	if strings.Count(stext, "é") != 97 {
		t.Fatalf("session text:\n%s", stext)
	}
	if clip("short", 100) != "short" || clip(strings.Repeat("a", 100), 100) != strings.Repeat("a", 100) || len(clip(strings.Repeat("a", 101), 100)) != 100 {
		t.Fatal("clip at its edges")
	}
}

func TestHealthLineAtIsTheStartOfItsWindow(t *testing.T) {
	root := project(t)
	e := newEnv(t, root)
	e.opts.Now = func() time.Time { return at("2026-12-08T14:00:30.000Z") }
	live := NewLive(e.opts, "studio", "s1", nil, Device{})
	live.Health(Health{WindowS: 10})
	live.Health(Health{WindowS: 4.5})
	live.Health(Health{WindowS: Num(math.NaN())})
	live.Health(Health{At: "2026-01-01T00:00:00.000Z", WindowS: 10})
	live.End(SessionEnd{})
	log, _ := ReadLive(projectStore(root))
	var got []string
	for _, h := range log.Sessions[0].Health {
		got = append(got, h.At)
	}
	want := []string{"2026-01-01T00:00:00.000Z", "2026-12-08T14:00:20.000Z", "2026-12-08T14:00:25.500Z", "2026-12-08T14:00:30.000Z"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("at %v, want %v", got, want)
	}
}

// A span that starts in one run and ends after the next run installed its
// recorder belongs to the earlier run, and is dropped.
func TestLeftoverSpanFromAnEarlierRunIsDropped(t *testing.T) {
	e, root := spanEnv(t)
	runA := BeginWith(e.opts, []string{"cicada", "render"}, "mcp")
	runA.RecordStages()
	late := stagetime.Start("render.measure") // a goroutine of run A is still working
	runA.Finish(0)
	runB := BeginWith(e.opts, []string{"cicada", "check"}, "mcp")
	runB.RecordStages()
	late() // run A's work ends during run B
	stagetime.Start("inspect")()
	runB.Finish(0)
	for _, en := range mustRead(t, projectStore(root)).Entries {
		if en.Line.Command == "check" {
			if len(en.Line.Stages) != 1 || en.Line.Stages[0].Name != "inspect" {
				t.Fatalf("check stages %+v", en.Line.Stages)
			}
		}
	}
}

// Device holds an API name, never a device name.
func TestDeviceHoldsNoDeviceName(t *testing.T) {
	typ := reflect.TypeOf(Device{})
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		tag := strings.ToLower(f.Tag.Get("json"))
		for _, bad := range []string{"name", "serial", "uid", "id"} {
			if strings.Contains(strings.ToLower(f.Name), bad) && f.Name != "AudioPriority" || tag == bad || strings.HasSuffix(tag, "_"+bad) {
				t.Errorf("field %s (%s) may hold a device name", f.Name, tag)
			}
		}
	}
	data, _ := json.Marshal(studioDevice)
	var keys map[string]any
	json.Unmarshal(data, &keys)
	if len(keys) != 7 {
		t.Fatalf("device keys %v", keys)
	}
}
