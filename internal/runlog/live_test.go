package runlog

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		panic(err)
	}
	return t
}

var studioDevice = Device{Backend: "tymbal", Host: "pipewire", SampleRate: 48000, PeriodFrames: 256, RequestedPeriodFrames: 256, OutputLatencyMS: 10.7, AudioPriority: "realtime"}

// studioSession writes the session of design section 4.4 through the
// writer: 3 glitches of 2 sources. With end false it stops before the end
// line, like a killed Studio.
func studioSession(t *testing.T, e *testEnv, root string, end bool) *Live {
	t.Helper()
	var clock time.Time
	e.opts.Now = func() time.Time { return clock }
	live := NewLive(e.opts, "studio", "9f3a1c0e7d224b10", &Score{Path: "main.cicada", Revision: "c09d5e11aa"}, studioDevice)
	clock = at("2026-12-08T20:14:03.000Z")
	live.Start()
	for _, h := range []struct {
		at        string
		mean, p99 Num
		max       Num
		overloads uint64
		window    Num
	}{
		{"2026-12-08T20:14:13.000Z", 0.30, 0.70, 0.8, 0, 10},
		{"2026-12-08T20:31:20.000Z", 0.34, 0.75, 1.42, 2, 10},
	} {
		live.Health(Health{At: h.at, WindowS: h.window, Pos: HealthPosition{Bar: 5, Beat: 1, TempoMilli: 174000},
			Load: LoadStats{Mean: h.mean, P99: h.p99, Max: h.max}, Counters: Counters{Blocks: 1875, Overloads: h.overloads}})
	}
	before := []Num{0.31, 0.30, 0.34, 0.35, 0.33}
	live.Glitch(Glitch{At: "2026-12-08T20:31:17.100Z", Source: "engine_overload", Count: 2,
		Pos: GlitchPosition{Bar: 33, Beat: 1, Tick: 0, SampleFrame: 5000000}, TempoMilli: 174000, Device: studioDevice, Tracks: 5,
		LoadBefore: before, LoadAt: 1.42, Recent: []Recent{{AgoMS: 4, Kind: "engine_swap", Detail: "edit landed at bar 33"}}})
	live.Glitch(Glitch{At: "2026-12-08T20:31:17.300Z", Source: "device_dropout", Count: 1,
		Pos: GlitchPosition{Bar: 33, Beat: 1, SampleFrame: 5000100}, TempoMilli: 174000, Device: studioDevice, Tracks: 5,
		LoadBefore: before, LoadAt: 1.42})
	live.Glitch(Glitch{At: "2026-12-08T20:48:52.000Z", Source: "late_command", Count: 1, Score: &Score{Path: "main.cicada", Revision: "e17b40aaff"},
		Pos: GlitchPosition{Bar: 97, Beat: 3}, TempoMilli: 174000, Device: studioDevice, Tracks: 5,
		LoadBefore: []Num{0.28, 0.29, 0.30, 0.31}, LoadAt: 0.30, Late: &Late{Track: "lead", Op: "note_on", TicksLate: 12},
		GC: GCStats{Cycles: 4, PauseMaxMS: 3.1}})
	if end {
		clock = at("2026-12-08T21:02:40.000Z")
		live.End(SessionEnd{DurationS: 2917, PlayS: 1872, Glitches: 3, EditsWritten: 4,
			Load: LoadStats{Mean: 0.31, P99: 0.75, Max: 1.42}, Totals: Totals{Counters: Counters{Blocks: 351000, Overloads: 2}}})
	}
	live.Flush(5 * time.Second)
	return live
}

func TestGlitchesViewGolden(t *testing.T) {
	root := project(t)
	e := newEnv(t, root)
	studioSession(t, e, root, true)
	log, err := ReadLive(projectStore(root))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := Glitches(log, GlitchQuery{})
	if err != nil {
		t.Fatal(err)
	}
	got := renderString(func(b *bytes.Buffer) { RenderGlitches(b, doc, utc) })
	want := `session 9f3a1c0e7d224b10 (studio)  2026-12-08 20:14:03 to 21:02:40, played 31 min 12 s
device tymbal (pipewire), 48000 Hz, 256 frames (5.33 ms), output latency 10.7 ms
load mean 0.31, p99 0.75, max 1.42 of the block budget; 3 glitches

  time      source           n  bar.beat  score rev  load before -> at       context
  20:31:17  engine_overload  2  33.1      c09d5e11   0.34 0.35 0.33 -> 1.42  edit landed at bar 33, 4 ms before (engine swap)
  20:31:17  device_dropout   1  33.1      c09d5e11   0.34 0.35 0.33 -> 1.42  same tick as the engine_overload above
  20:48:52  late_command     1  97.3      e17b40aa   0.29 0.30 0.31 -> 0.30  note_on on track lead, 12 ticks late; GC pause 3.1 ms

to reproduce the first: revision c09d5e11, 174 BPM, 256 frames at 48000 Hz, an edit landing at bar 33
`
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if doc.Schema != "cicada.log.glitches.v1" || doc.Session.Rebuilt || doc.Session.Kind != "studio" || doc.Session.Exit != "clean" {
		t.Fatalf("doc %+v", doc.Session)
	}
	if _, err := json.Marshal(doc); err != nil {
		t.Fatal(err)
	}
}

func TestGlitchesViewNoGlitches(t *testing.T) {
	root := project(t)
	e := newEnv(t, root)
	var clock time.Time
	e.opts.Now = func() time.Time { return clock }
	live := NewLive(e.opts, "play", "", &Score{Path: "main.cicada", Revision: "c09d5e11"}, studioDevice)
	if len(live.ID()) != 16 {
		t.Fatalf("generated id %q", live.ID())
	}
	clock = at("2026-12-08T10:00:00.000Z")
	live.Start()
	clock = at("2026-12-08T10:05:00.000Z")
	live.End(SessionEnd{DurationS: 300, PlayS: 290, Load: LoadStats{Mean: 0.1, P99: 0.2, Max: 0.3}, Exit: "signal"})
	log, _ := ReadLive(projectStore(root))
	doc, _ := Glitches(log, GlitchQuery{Session: live.ID()})
	got := renderString(func(b *bytes.Buffer) { RenderGlitches(b, doc, utc) })
	want := `session ` + live.ID() + ` (play)  2026-12-08 10:00:00 to 10:05:00, played 4 min 50 s
device tymbal (pipewire), 48000 Hz, 256 frames (5.33 ms), output latency 10.7 ms
load mean 0.10, p99 0.20, max 0.30 of the block budget; 0 glitches

no glitches
`
	if got != want || doc.Session.Exit != "signal" || len(doc.Events) != 0 {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

// A session with no end line is rebuilt from its health samples.
func TestGlitchesViewRebuiltSession(t *testing.T) {
	root := project(t)
	studioSession(t, newEnv(t, root), root, false)
	log, _ := ReadLive(projectStore(root))
	doc, _ := Glitches(log, GlitchQuery{})
	got := renderString(func(b *bytes.Buffer) { RenderGlitches(b, doc, utc) })
	want := `session 9f3a1c0e7d224b10 (studio)  2026-12-08 20:14:03 to 20:48:52, played 20 s
device tymbal (pipewire), 48000 Hz, 256 frames (5.33 ms), output latency 10.7 ms
load mean 0.32, p99 0.75, max 1.42 of the block budget; 3 glitches
note: the session has no end line (it was killed); the totals are rebuilt from 2 health samples
`
	if !strings.HasPrefix(got, want) || !doc.Session.Rebuilt || float64(doc.Session.PlayS) != 20 {
		t.Fatalf("got:\n%s\nwant prefix:\n%s", got, want)
	}
}

func TestGlitchesViewEmptyAndUnknown(t *testing.T) {
	log, err := ReadLive(Store{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	doc, err := Glitches(log, GlitchQuery{})
	if err != nil || !doc.OK || doc.Session != nil || doc.Events == nil || len(doc.Events) != 0 {
		t.Fatalf("empty: %+v %v", doc, err)
	}
	if got := renderString(func(b *bytes.Buffer) { RenderGlitches(b, doc, utc) }); got != "no live sessions\n" {
		t.Fatalf("text %q", got)
	}
	data, _ := json.Marshal(doc)
	if !strings.Contains(string(data), `"session":null`) || !strings.Contains(string(data), `"events":[]`) {
		t.Fatalf("json %s", data)
	}
	if _, err := Glitches(log, GlitchQuery{Session: "x"}); err == nil {
		t.Fatal("a named session that does not exist must be an error")
	}
}

// The lines on disk: shapes, lists never null, non-finite numbers as null,
// unknown schemas skipped and counted.
func TestLiveLinesOnDisk(t *testing.T) {
	root := project(t)
	e := newEnv(t, root)
	live := NewLive(e.opts, "studio", "s1", nil, Device{})
	live.Glitch(Glitch{Source: "late_command", Count: 1, LoadAt: Num(math.NaN()), LoadBefore: nil, Recent: nil})
	live.Health(Health{At: "2026-12-08T10:00:00.000Z", WindowS: Num(math.Inf(1))})
	live.Flush(5 * time.Second)
	lines := readLines(t, projectStore(root).File(LiveFile))
	if len(lines) != 2 {
		t.Fatalf("%d lines", len(lines))
	}
	g := string(lines[0])
	for _, want := range []string{`"schema":"cicada.glitch.v1"`, `"session":"s1"`, `"load_before":[]`, `"recent":[]`, `"load_at":null`, `"score":null`} {
		if !strings.Contains(g, want) {
			t.Errorf("glitch line lacks %s: %s", want, g)
		}
	}
	if strings.Contains(g, `"late"`) {
		t.Errorf("late is only for late commands with data: %s", g)
	}
	h := string(lines[1])
	for _, want := range []string{`"schema":"cicada.health.v1"`, `"window_s":null`, `"blocks":0`, `"gc":{"cycles":0,"pause_max_ms":0}`} {
		if !strings.Contains(h, want) {
			t.Errorf("health line lacks %s: %s", want, h)
		}
	}
	// Add foreign lines.
	f, _ := os.OpenFile(projectStore(root).File(LiveFile), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"schema":"cicada.health.v9","at":"2026-12-08T10:00:00.000Z","session":"s1"}` + "\n" + `{"schema":"cicada.glitch.v1","at":"bad","session":"s1"}` + "\n" + `not json` + "\n")
	f.Close()
	log, err := ReadLive(projectStore(root))
	if err != nil || log.Skipped != 3 || len(log.Sessions) != 1 || len(log.Sessions[0].Glitch) != 1 || len(log.Sessions[0].Health) != 1 {
		t.Fatalf("skipped %d sessions %d: %v", log.Skipped, len(log.Sessions), err)
	}
}

func TestLiveOffSwitchWritesNothing(t *testing.T) {
	for _, value := range []string{"off", "0", "false"} {
		root := project(t)
		e := newEnv(t, root)
		e.env["CICADA_TELEMETRY"] = value
		live := NewLive(e.opts, "studio", "s1", nil, Device{})
		live.Start()
		live.Health(Health{})
		live.Glitch(Glitch{Source: "x", Count: 1})
		live.End(SessionEnd{})
		assertNothing(t, root, e.state)
	}
	root := project(t)
	e := newEnv(t, root)
	if err := SetOff(projectStore(root), true); err != nil {
		t.Fatal(err)
	}
	live := NewLive(e.opts, "studio", "s1", nil, Device{})
	live.Start()
	live.Flush(5 * time.Second)
	if _, err := os.Stat(projectStore(root).File(LiveFile)); err == nil {
		t.Fatal("wrote with the off marker")
	}
}

// Two writers to one live.jsonl: every line is whole.
func TestTwoLiveWritersOneFile(t *testing.T) {
	root := project(t)
	var wg sync.WaitGroup
	for _, id := range []string{"w1", "w2"} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			e := newEnv(t, root)
			e.opts.Rand = nil
			live := NewLive(e.opts, "studio", id, nil, studioDevice)
			for i := 0; i < 200; i++ {
				live.Health(Health{WindowS: 10, Counters: Counters{Blocks: uint64(i)}})
				live.Glitch(Glitch{Source: "device_late", Count: 1, LoadBefore: make([]Num, 10), Recent: []Recent{{Kind: "k", Detail: strings.Repeat("d", 100)}}})
				live.Flush(5 * time.Second) // stay inside the queue: a full queue drops lines
			}
		}(id)
	}
	wg.Wait()
	log, err := ReadLive(projectStore(root))
	if err != nil || log.Skipped != 0 || len(log.Sessions) != 2 {
		t.Fatalf("skipped %d sessions %d %v", log.Skipped, len(log.Sessions), err)
	}
	for _, s := range log.Sessions {
		if len(s.Health) != 200 || len(s.Glitch) != 200 {
			t.Fatalf("session %s: %d health, %d glitch", s.ID, len(s.Health), len(s.Glitch))
		}
	}
}

// A line over the cap loses its context lists and is still written.
func TestGlitchOverCapKeepsTheEvent(t *testing.T) {
	root := project(t)
	live := NewLive(newEnv(t, root).opts, "studio", "s1", nil, Device{})
	live.Glitch(Glitch{Source: "engine_overload", Count: 1, Recent: []Recent{{Kind: "k", Detail: strings.Repeat("x", 20000)}}})
	live.Flush(5 * time.Second)
	log, _ := ReadLive(projectStore(root))
	if len(log.Sessions) != 1 || len(log.Sessions[0].Glitch) != 1 || len(log.Sessions[0].Glitch[0].Recent) != 0 {
		t.Fatalf("%+v", log.Sessions)
	}
}

// Prune and StoreInfo count and trim live.jsonl.
func TestPruneAndStoreInfoCoverLiveFile(t *testing.T) {
	root := project(t)
	e := newEnv(t, root) // the test clock is 2026-12-08 14:00
	s := projectStore(root)
	live := NewLive(e.opts, "studio", "s1", nil, Device{})
	live.Health(Health{At: "2026-10-01T10:00:00.000Z"})
	live.Health(Health{At: "2026-12-07T10:00:00.000Z"})
	live.Glitch(Glitch{At: "2026-12-07T11:00:00.000Z", Source: "x", Count: 1})
	live.Flush(5 * time.Second)
	doc := StoreInfo(e.opts, s)
	if len(doc.Files) != 1 || doc.Files[0].Name != "live.jsonl" || doc.Files[0].Lines != 3 || doc.Files[0].Bytes == 0 {
		t.Fatalf("store info %+v", doc.Files)
	}
	res, err := Prune(e.opts, s, 30)
	if err != nil || res.Kept != 2 || res.Removed != 1 {
		t.Fatalf("prune %+v %v", res, err)
	}
	log, _ := ReadLive(s)
	if len(log.Sessions[0].Health) != 1 || len(log.Sessions[0].Glitch) != 1 {
		t.Fatalf("after prune: %+v", log.Sessions[0])
	}
}

// --- the pure helpers ---

func TestGlitchLimiter(t *testing.T) {
	now := at("2026-12-08T10:00:00.000Z")
	l := NewGlitchLimiter(func() time.Time { return now })
	step := func(d time.Duration) { now = now.Add(d) }
	type res struct {
		count int
		ok    bool
	}
	check := func(source string, n int, want res) {
		t.Helper()
		if c, ok := l.Offer(source, n); (res{c, ok}) != want {
			t.Fatalf("Offer(%s, %d) at %v = %d,%v, want %+v", source, n, now.Format("05.000"), c, ok, want)
		}
	}
	check("a", 1, res{1, true}) // the first goes through
	step(999 * time.Millisecond)
	check("a", 2, res{0, false}) // 999 ms later: held
	check("b", 1, res{1, true})  // another source is independent
	step(time.Millisecond)
	check("a", 3, res{5, true}) // exactly 1 s: allowed, with the 2 held and its own 3 (5)
	step(500 * time.Millisecond)
	check("a", 0, res{0, false}) // nothing to report
	check("a", -4, res{0, false})
	check("a", 1, res{0, false})
	step(500 * time.Millisecond)
	check("a", 1, res{2, true}) // the one held plus this one
	check("a", 1, res{0, false})
	check("c", 1, res{1, true})
	check("c", 2, res{0, false})
	held := l.Flush()
	if len(held) != 2 || held[0] != (Held{"a", 1}) || held[1] != (Held{"c", 2}) {
		t.Fatalf("flush %+v", held)
	}
	if again := l.Flush(); len(again) != 0 {
		t.Fatalf("a second flush gave %+v", again)
	}
	step(5 * time.Second)
	check("a", 1, res{1, true}) // after a flush nothing is carried over
}

func TestWindowOfCounters(t *testing.T) {
	prev := Counters{Blocks: 100, Overloads: 5, LateCommands: 1, Callbacks: 50, Dropouts: 2, DeviceLate: 0, Underruns: 9, StreamMissingFrames: 10, DroppedNotifications: 4}
	cur := Counters{Blocks: 250, Overloads: 5, LateCommands: 3, Callbacks: 20, Dropouts: 2, DeviceLate: 1, Underruns: 0, StreamMissingFrames: 10, DroppedNotifications: 9}
	got := Window(prev, cur)
	// Callbacks went from 50 to 20 and Underruns from 9 to 0: the device was
	// reopened, so the window holds what was counted since.
	want := Counters{Blocks: 150, Overloads: 0, LateCommands: 2, Callbacks: 20, Dropouts: 0, DeviceLate: 1, Underruns: 0, StreamMissingFrames: 0, DroppedNotifications: 5}
	if got != want {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	// A counter that wrapped (a big value to a small one) restarted: 3 events
	// since, not 0 and not a huge number.
	wrapped := Window(Counters{Blocks: math.MaxUint64 - 1}, Counters{Blocks: 3})
	if wrapped.Blocks != 3 {
		t.Fatalf("wrapped: %d", wrapped.Blocks)
	}
	if Window(Counters{}, Counters{}) != (Counters{}) {
		t.Fatal("zero window")
	}
}

func TestLoadSummary(t *testing.T) {
	edges := []float64{0.25, 0.5, 0.75, 1.0}
	// 100 blocks: 60 low, 30 mid, 9 high, 1 over the budget (above the last edge).
	counts := []uint64{60, 30, 9, 0, 1}
	got := LoadSummary(edges, counts, 31, 1.42)
	if float64(got.Mean) != 0.31 || float64(got.P99) != 0.75 || float64(got.Max) != 1.42 {
		t.Fatalf("%+v", got)
	}
	// The 99th of 100 is in the third bucket (60+30+9 = 99); one more block
	// above it moves p99 to the next edge.
	if g := LoadSummary(edges, []uint64{60, 30, 8, 2, 0}, 30, 1.0); float64(g.P99) != 1.0 {
		t.Fatalf("p99 %v", g.P99)
	}
	// p99 in the overflow bucket has no upper edge: it is max.
	if g := LoadSummary(edges, []uint64{0, 0, 0, 0, 10}, 15, 2.5); float64(g.P99) != 2.5 {
		t.Fatalf("overflow p99 %v", g.P99)
	}
	// One block.
	// p99 is an upper bucket edge (0.25) but never above the largest value.
	if g := LoadSummary(edges, []uint64{1}, 0.2, 0.2); float64(g.P99) != 0.2 || float64(g.Mean) != 0.2 {
		t.Fatalf("one block %+v", g)
	}
	// Empty, short counts, and non-finite inputs.
	if g := LoadSummary(edges, nil, 1, 1); g != (LoadStats{}) {
		t.Fatalf("empty %+v", g)
	}
	if g := LoadSummary(edges, []uint64{0, 0}, 1, 1); g != (LoadStats{}) {
		t.Fatalf("all zero %+v", g)
	}
	g := LoadSummary(edges, []uint64{5, 5}, math.NaN(), math.Inf(1))
	if !math.IsNaN(float64(g.Mean)) || !math.IsNaN(float64(g.Max)) || float64(g.P99) != 0.5 {
		t.Fatalf("non-finite %+v", g)
	}
}
