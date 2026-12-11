package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"weak"

	"m31labs.dev/cicada/host/liveplay"
	"m31labs.dev/cicada/internal/runlog"
	"m31labs.dev/cicada/kernel/cmd"
)

// ---- A harness with injected readings ---------------------------------------
//
// No audio plays in these tests. Each test feeds the monitor the readings a
// player and a device would give: cumulative counters, as the real ones are.

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	return c.now
}

type liveHarness struct {
	t         *testing.T
	m         *studioLive
	clock     *fakeClock
	scorePath string
	health    liveplay.Health
	in        studioLiveInput
	device    uint64
	ticks     int
}

const (
	testRevisionA = "c09d5e11c09d5e11c09d5e11c09d5e11c09d5e11c09d5e11c09d5e11c09d5e11"
	testRevisionB = "e17b40aae17b40aae17b40aae17b40aae17b40aae17b40aae17b40aae17b40aa"
)

// newLiveHarness starts a session in a fresh state folder and writes its start
// line. telemetry is the value of CICADA_TELEMETRY.
func newLiveHarness(t *testing.T, telemetry string) *liveHarness {
	t.Helper()
	t.Setenv("CICADA_STATE_DIR", t.TempDir())
	t.Setenv("CICADA_TELEMETRY", telemetry)
	clock := &fakeClock{now: time.Date(2026, 12, 8, 20, 14, 3, 0, time.UTC)}
	h := &liveHarness{t: t, clock: clock, scorePath: filepath.Join(t.TempDir(), "main.cicada"), device: 1}
	h.m = newStudioLive("studio", "9f3a1c0e7d224b10", runlog.Options{Now: clock.Now})
	h.m.history = newStudioHistory([]byte("cicada 2\n"))
	t.Cleanup(func() { // the writer must be idle before the state folder is removed
		if h.m.live != nil {
			h.m.live.Flush(2 * time.Second)
		}
	})
	device := runlog.Device{Backend: "tymbal", Host: "pipewire", SampleRate: 48000, PeriodFrames: 256, RequestedPeriodFrames: 256, OutputLatencyMS: 10.7, AudioPriority: "realtime"}
	h.m.begin(h.scorePath, testRevisionA, &device)
	h.in = studioLiveInput{Gen: 1, Playing: true, HasDevice: true, Device: device, Bar: 33, Beat: 1, Tick: 0, TempoMilli: 174000, Tracks: 5, SampleFrame: 1}
	return h
}

// tick advances the clock 500 ms and gives the monitor one reading: 94 blocks
// at load 0.3, plus what the test changed in h.health and h.in.
func (h *liveHarness) tick() {
	h.t.Helper()
	h.ticks++
	h.health.Blocks += 94
	h.health.LoadCounts[3] += 94 // load 0.3 falls in the bucket up to 0.3
	h.health.LoadSum += 94 * 0.3
	h.health.LoadMax = max(h.health.LoadMax, 0.3)
	h.in.At = h.clock.advance(500 * time.Millisecond)
	h.in.DeviceID = h.device
	h.in.Health = h.health
	h.in.Callbacks += 94
	h.in.SampleFrame += 24000
	h.m.tick(h.in)
}

// overloadBlock adds one block that took 1.42 times its budget.
func (h *liveHarness) overloadBlock() {
	h.health.Overloads++
	h.health.LoadCounts[12]++
	h.health.LoadSum += 1.42
	h.health.LoadMax = 1.42
}

func (h *liveHarness) lines() *runlog.LiveData {
	h.t.Helper()
	if h.m.live != nil && !h.m.live.Flush(2*time.Second) {
		h.t.Fatal("the live writer did not finish")
	}
	store, err := runlog.ResolveStore(runlog.Options{}, h.scorePath)
	if err != nil {
		h.t.Fatal(err)
	}
	log, err := runlog.ReadLive(store)
	if err != nil {
		h.t.Fatal(err)
	}
	if len(log.Sessions) == 0 {
		return &runlog.LiveData{}
	}
	if len(log.Sessions) != 1 || log.Skipped != 0 {
		h.t.Fatalf("sessions %d skipped %d", len(log.Sessions), log.Skipped)
	}
	return log.Sessions[0]
}

func TestHealthEngineOverloadWritesOneGlitchLine(t *testing.T) {
	h := newLiveHarness(t, "")
	h.m.setScore(h.scorePath, testRevisionB) // an edit landed: the playing revision is B
	for i := 0; i < 12; i++ {
		h.tick()
	}
	h.overloadBlock()
	h.in.Bar, h.in.Beat = 34, 2
	h.tick()
	for i := 0; i < 3; i++ {
		h.tick()
	}
	data := h.lines()
	if len(data.Glitch) != 1 {
		t.Fatalf("want 1 glitch line, got %d: %+v", len(data.Glitch), data.Glitch)
	}
	g := data.Glitch[0]
	if g.Source != "engine_overload" || g.Count != 1 {
		t.Fatalf("glitch %s count %d", g.Source, g.Count)
	}
	if g.Score == nil || g.Score.Revision != testRevisionB {
		t.Fatalf("score %+v, want revision %s", g.Score, testRevisionB)
	}
	if g.Pos.Bar != 34 || g.Pos.Beat != 2 || g.Pos.SampleFrame == 0 {
		t.Fatalf("position %+v", g.Pos)
	}
	if len(g.LoadBefore) != 10 {
		t.Fatalf("load_before has %d values, want 10", len(g.LoadBefore))
	}
	for _, v := range g.LoadBefore {
		if v < 0.29 || v > 0.31 {
			t.Fatalf("load_before %v, want 0.3 each", g.LoadBefore)
		}
	}
	if g.LoadAt < 1.41 || g.LoadAt > 1.43 {
		t.Fatalf("load_at %v, want 1.42", g.LoadAt)
	}
	if g.Tracks != 5 || g.TempoMilli != 174000 || g.Device.Host != "pipewire" || g.Device.SampleRate != 48000 {
		t.Fatalf("glitch context %+v", g)
	}
	// Without a glitch there is none: the quiet ticks wrote no glitch line.
	if h.m.glitchN != 1 {
		t.Fatalf("recorded %d glitches", h.m.glitchN)
	}
}

func TestHealthTwoOverloadsWithinASecondGiveOneLineOfCountTwo(t *testing.T) {
	h := newLiveHarness(t, "")
	for i := 0; i < 11; i++ {
		h.tick()
	}
	h.overloadBlock()
	h.overloadBlock()
	h.tick()
	data := h.lines()
	if len(data.Glitch) != 1 || data.Glitch[0].Count != 2 {
		t.Fatalf("want one line of count 2, got %+v", data.Glitch)
	}
}

func TestHealthOverloadsInNeighbouringTicksAreHeldThenCounted(t *testing.T) {
	h := newLiveHarness(t, "")
	for i := 0; i < 11; i++ {
		h.tick()
	}
	h.overloadBlock()
	h.tick() // written now, count 1
	h.overloadBlock()
	h.tick() // 500 ms later: held back
	h.overloadBlock()
	h.tick() // 1000 ms after the first: allowed, with the held one
	data := h.lines()
	if len(data.Glitch) != 2 || data.Glitch[0].Count != 1 || data.Glitch[1].Count != 2 {
		t.Fatalf("want counts 1 and 2, got %+v", data.Glitch)
	}
	// A held event is not lost when the session ends.
	h.overloadBlock()
	h.tick() // held
	h.m.end("")
	data = h.lines()
	if len(data.Glitch) != 3 || data.Glitch[2].Count != 1 {
		t.Fatalf("the held event was lost at the end: %+v", data.Glitch)
	}
	if data.End == nil || data.End.Glitches == nil || *data.End.Glitches != 3 {
		t.Fatalf("end line %+v", data.End)
	}
}

func TestHealthLateCommandNamesItsTrackAndTicks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "main.cicada")
	source := "cicada 2\ntitle \"Late\"\ntempo 120\nkey a minor\n\ntrack bass acid { cutoff = 620Hz }\ntrack lead acid {}\n\npattern riff { a1 . c2 . e2 . a1 . }\nscene main { bass = riff lead = riff }\nsong { main }\n"
	if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	score, err := compileLiveScoreAtRate(path, 48000)
	if err != nil {
		t.Fatal(err)
	}
	player, err := liveplay.New(score, 48000)
	if err != nil {
		t.Fatal(err)
	}
	defer player.Close()
	if player.TrackID(1) != "lead" {
		t.Fatalf("track 1 is %q", player.TrackID(1))
	}
	h := newLiveHarness(t, "")
	h.in.Stream = player
	for i := 0; i < 3; i++ {
		h.tick()
	}
	h.health.LateCommands = 1
	h.health.LastLate = liveplay.LateCommand{Track: 1, Op: 12, Tick: 4800, BlockTick: 4812}
	h.tick()
	data := h.lines()
	if len(data.Glitch) != 1 {
		t.Fatalf("want 1 glitch, got %+v", data.Glitch)
	}
	g := data.Glitch[0]
	if g.Source != "late_command" || g.Late == nil || g.Late.Track != "lead" || g.Late.Op != "note_on" || g.Late.TicksLate != 12 {
		t.Fatalf("late command glitch %+v late=%+v", g, g.Late)
	}
	// An overload line has no late object, and none names a track.
	h2 := newLiveHarness(t, "")
	h2.overloadBlock()
	h2.tick()
	if lines := h2.lines(); len(lines.Glitch) != 1 || lines.Glitch[0].Late != nil {
		t.Fatalf("overload glitch %+v", lines.Glitch)
	}
}

func TestHealthDeviceDropoutAndReopen(t *testing.T) {
	h := newLiveHarness(t, "")
	h.in.Dropouts = 0
	for i := 0; i < 3; i++ {
		h.tick()
	}
	h.in.Dropouts = 2
	h.tick()
	if data := h.lines(); len(data.Glitch) != 1 || data.Glitch[0].Source != "device_dropout" || data.Glitch[0].Count != 2 {
		t.Fatalf("want one device_dropout of count 2, got %+v", data.Glitch)
	}
	// The device reopens: a new device, counters back to 0. No negative number
	// (an unsigned wrap shows as a huge count) and no new glitch.
	h.device++
	h.in.Dropouts, h.in.Callbacks, h.in.DeviceLate = 0, 0, 0
	h.tick()
	h.tick()
	doc := h.m.document()
	for _, s := range doc.History {
		if s.Dropouts > 2 || s.Callbacks > 1000 {
			t.Fatalf("a sample holds a wrapped count: %+v", s)
		}
	}
	if doc.Totals.Dropouts != 2 || doc.Totals.Glitches != 1 {
		t.Fatalf("totals after the reopen: dropouts %d glitches %d", doc.Totals.Dropouts, doc.Totals.Glitches)
	}
	if data := h.lines(); len(data.Glitch) != 1 {
		t.Fatalf("the reopen made a false glitch: %+v", data.Glitch)
	}
	// A reopened device that drops out again after the limiter's second.
	h.in.Dropouts = 1
	h.tick()
	h.tick()
	if data := h.lines(); len(data.Glitch) != 2 || data.Glitch[1].Count != 1 {
		t.Fatalf("a dropout on the new device was not seen: %+v", data.Glitch)
	}
}

func TestHealthPlayerRestartCountsAgainFromZero(t *testing.T) {
	h := newLiveHarness(t, "")
	for i := 0; i < 4; i++ {
		h.tick()
	}
	before := h.m.document().Totals.Blocks
	// A new player: counters restart at 0, and 94 blocks fewer than the old one.
	h.in.Gen = 2
	h.health = liveplay.Health{}
	h.tick()
	after := h.m.document().Totals
	if after.Blocks != before+94 {
		t.Fatalf("blocks %d after a restart, want %d", after.Blocks, before+94)
	}
	if after.Overloads != 0 || after.Glitches != 0 {
		t.Fatalf("a restart made a false glitch: %+v", after)
	}
}

func TestHealthSessionOf25SecondsWritesStartTwoWindowsAFinalOneAndEnd(t *testing.T) {
	h := newLiveHarness(t, "")
	h.tick()                  // t = 0.5 s: the first reading has no earlier one to time from
	for i := 0; i < 50; i++ { // 25 s more
		h.tick()
	}
	h.in.Playing = false // playback stops
	h.tick()
	h.m.end("")
	data := h.lines()
	if data.Start == nil || data.End == nil {
		t.Fatalf("start %v end %v", data.Start, data.End)
	}
	if len(data.Health) != 3 {
		t.Fatalf("want 3 health lines (10 s, 10 s and a short one), got %d", len(data.Health))
	}
	var sum runlog.Counters
	var window float64
	for i, line := range data.Health {
		window += float64(line.WindowS)
		sum.Blocks += line.Blocks
		sum.Callbacks += line.Callbacks
		sum.Overloads += line.Overloads
		want := 10.0
		if i == 2 {
			want = 5.5 // 5 s of ticks and the half second up to the stop reading
		}
		if float64(line.WindowS) < want-0.01 || float64(line.WindowS) > want+0.01 {
			t.Fatalf("health line %d: window_s %v, want %v", i, line.WindowS, want)
		}
		if line.Load.Mean < 0.29 || line.Load.Mean > 0.31 || line.Load.P99 != 0.3 {
			t.Fatalf("health line %d load %+v", i, line.Load)
		}
	}
	end := data.End
	if end.Totals == nil || end.Totals.Blocks != sum.Blocks || end.Totals.Callbacks != sum.Callbacks {
		t.Fatalf("end totals %+v, sums of the health lines %+v", end.Totals, sum)
	}
	if end.PlayS == nil || float64(*end.PlayS) < window-0.01 || float64(*end.PlayS) > window+0.01 || window < 25.4 || window > 25.6 {
		t.Fatalf("play_s %v, windows add to %v", end.PlayS, window)
	}
	if end.Exit != "clean" || end.Load == nil || end.Requests == nil || end.EditsWritten == nil {
		t.Fatalf("end line %+v", end)
	}
	if h.m.live.Dropped() != 0 {
		t.Fatalf("lines were dropped")
	}
}

func TestHealthKilledSessionIsRebuiltFromItsSamples(t *testing.T) {
	h := newLiveHarness(t, "")
	h.tick()
	for i := 0; i < 20; i++ {
		h.tick()
	}
	h.overloadBlock()
	h.tick()
	h.lines() // flush the queue; there is no End: the process was killed
	t.Chdir(filepath.Dir(h.scorePath))
	var stdout, stderr bytes.Buffer
	if code := logCommand([]string{"glitches", "--json", "--utc"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s %s", code, stdout.String(), stderr.String())
	}
	var doc runlog.GlitchDoc
	if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Schema != "cicada.log.glitches.v1" || doc.Session == nil || !doc.Session.Rebuilt || doc.Session.Kind != "studio" {
		t.Fatalf("document %s", stdout.String())
	}
	if doc.Session.PlayS < 10 || len(doc.Events) != 1 || doc.Events[0].Source != "engine_overload" || doc.Session.Load.Mean < 0.29 {
		t.Fatalf("rebuilt session %+v events %+v", doc.Session, doc.Events)
	}
	stdout.Reset()
	if code := logCommand([]string{"glitches", "--utc"}, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "no end line") || !strings.Contains(stdout.String(), "engine_overload") {
		t.Fatalf("text view (exit %d):\n%s", code, stdout.String())
	}
	// A session id that nothing wrote is refused, and flags the view does not use are usage errors.
	stdout.Reset()
	if code := logCommand([]string{"glitches", "--session", "nope", "--json"}, &stdout, &stderr); code != 1 || !strings.Contains(stdout.String(), "unknown_session") {
		t.Fatalf("unknown session: exit %d %s", code, stdout.String())
	}
	if code := logCommand([]string{"glitches", "--command", "render"}, &stdout, &stderr); code != 2 {
		t.Fatalf("--command with glitches: exit %d", code)
	}
	if code := logCommand([]string{"glitches", "extra"}, &stdout, &stderr); code != 2 {
		t.Fatalf("an operand with glitches: exit %d", code)
	}
}

// healthLineTickAllocationCeiling is the most a tick that writes a health line
// may allocate once the line encoder is warm: it builds the line. The ticks
// around it allocate nothing.
const healthLineTickAllocationCeiling = 40

// mallocs counts heap allocations of the whole process so far. The test reads
// it before and after one tick, with the writer idle, so nothing else of the
// test allocates in between.
func mallocs() uint64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.Mallocs
}

// Measured one tick at a time: a tick with no line and no glitch allocates
// nothing; the tick that writes a health line (1 in 20) may allocate up to the
// ceiling. (AllocsPerRun over many ticks divides as an integer and hides the
// health-line tick.) The test warms the encoder with two health lines first, so
// it passes run alone as well as after other tests, and it waits for the writer
// before each reading so the writer's own work is not counted.
func TestHealthTickAllocationsOneTickAtATime(t *testing.T) {
	h := newLiveHarness(t, "")
	step := func() {
		h.health.Blocks += 94
		h.health.LoadCounts[3] += 94
		h.health.LoadSum += 28.2
		h.in.At = h.clock.advance(500 * time.Millisecond)
		h.in.Health = h.health
		h.in.Callbacks += 94
	}
	for i := 0; i < 45; i++ { // two health lines (every 20 ticks) warm the encoder
		step()
		h.m.tick(h.in)
	}
	var quiet []uint64
	lineTicks, worst := 0, uint64(0)
	for i := 0; i < 100; i++ {
		step()
		if h.m.live != nil {
			h.m.live.Flush(time.Second)
		}
		before := mallocs()
		h.m.tick(h.in)
		used := mallocs() - before
		if h.m.window.c.Blocks == 0 { // the window was written and reset
			lineTicks++
			worst = max(worst, used)
			if used > healthLineTickAllocationCeiling {
				t.Fatalf("the health-line tick allocated %d times, ceiling %d", used, healthLineTickAllocationCeiling)
			}
			continue
		}
		quiet = append(quiet, used)
	}
	if lineTicks < 4 || len(quiet) < 80 {
		t.Fatalf("%d line ticks, %d quiet ticks", lineTicks, len(quiet))
	}
	sort.Slice(quiet, func(i, j int) bool { return quiet[i] < quiet[j] })
	nonzero := 0
	for _, n := range quiet {
		if n > 0 {
			nonzero++
		}
	}
	// A real allocation on every quiet tick moves the median and the minimum to
	// 1 or more. A stray allocation of the runtime in a rare tick does not.
	if quiet[0] != 0 || quiet[len(quiet)/2] != 0 || nonzero > len(quiet)/20 {
		t.Fatalf("quiet ticks allocated: min %d, median %d, %d of %d non-zero, max %d", quiet[0], quiet[len(quiet)/2], nonzero, len(quiet), quiet[len(quiet)-1])
	}
	t.Logf("health-line tick: at most %d allocations (ceiling %d); quiet ticks: median 0, %d of %d non-zero", worst, healthLineTickAllocationCeiling, nonzero, len(quiet))
}

func BenchmarkHealthTick(b *testing.B) {
	b.Setenv("CICADA_TELEMETRY", "off")
	m := newStudioLive("studio", "bench", runlog.Options{})
	in := studioLiveInput{At: time.Now(), Playing: true, HasDevice: true, DeviceID: 1, Bar: 1, Beat: 1}
	m.tick(in)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		in.At = in.At.Add(500 * time.Millisecond)
		in.Health.Blocks += 94
		in.Health.LoadCounts[3] += 94
		m.tick(in)
	}
}

func TestHealthTelemetryOffWritesNothingAndTheRouteStillAnswers(t *testing.T) {
	h := newLiveHarness(t, "off")
	for i := 0; i < 25; i++ {
		h.tick()
	}
	h.overloadBlock()
	h.tick()
	h.m.end("")
	h.m.live.Flush(time.Second)
	state := os.Getenv("CICADA_STATE_DIR")
	var found []string
	_ = filepath.WalkDir(state, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			found = append(found, path)
		}
		return nil
	})
	if len(found) != 0 {
		t.Fatalf("telemetry is off and files exist: %v", found)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(h.scorePath), ".cicada")); err == nil {
		t.Fatal("telemetry is off and a project store appeared")
	}
	doc := h.m.document() // what the route serves
	if !doc.OK || doc.Schema != studioHealthSchema || doc.Totals.Glitches != 1 || len(doc.History) == 0 {
		t.Fatalf("the document must still carry the numbers: %+v", doc.Totals)
	}
}

// ---- GET /api/health and studio_health --------------------------------------

func newHealthStudio(t *testing.T) (*studio, string) {
	t.Helper()
	t.Setenv("CICADA_STATE_DIR", t.TempDir())
	dir := t.TempDir()
	for name, content := range map[string]string{
		"cicada.mod":  "project studio\ncicada 2\nentry \"main.cicada\"\n",
		"main.cicada": "cicada 2\ntitle \"Health\"\ntempo 120\nkey a minor\n\ntrack bass acid { cutoff = 620Hz }\n\npattern riff { a1 . c2 . e2 . a1 . }\nscene main { bass = riff }\nsong { main }\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s, err := newStudio(filepath.Join(dir, "main.cicada"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.shutdown() })
	srv := httptest.NewServer(s.studioRoutes(false))
	t.Cleanup(srv.Close)
	return s, srv.URL
}

func TestHealthRouteAndToolReturnTheSameValidDocument(t *testing.T) {
	s, url := newHealthStudio(t)
	// Before any playback the document is valid: no current sample, no history, zero totals.
	response, err := http.Get(url + "/api/health")
	if err != nil {
		t.Fatal(err)
	}
	var route map[string]any
	if err := json.NewDecoder(response.Body).Decode(&route); err != nil || response.StatusCode != 200 {
		t.Fatalf("status %d err %v", response.StatusCode, err)
	}
	response.Body.Close()
	if route["schema"] != "cicada.studio_health.v1" || route["ok"] != true || route["current"] != nil || route["device"] != nil {
		t.Fatalf("empty document %v", route)
	}
	if h, ok := route["history"].([]any); !ok || len(h) != 0 {
		t.Fatalf("history %v", route["history"])
	}
	if g, ok := route["glitches"].([]any); !ok || len(g) != 0 {
		t.Fatalf("glitches %v", route["glitches"])
	}
	totals := route["totals"].(map[string]any)
	for _, key := range []string{"blocks", "overloads", "late_commands", "dropouts", "play_s", "glitches"} {
		if totals[key] != float64(0) {
			t.Fatalf("totals.%s = %v, want 0", key, totals[key])
		}
	}
	tool, isError := mcpDocument(t, "studio_health", `{"studio_url":`+string(mustMarshal(url))+`}`)
	if isError || !jsonEqual(t, tool, route) {
		t.Fatalf("tool %v is not the route's document %v", tool, route)
	}

	// After glitches and samples both still agree, and the route lists them.
	device := runlog.Device{Backend: "tymbal", Host: "pipewire", SampleRate: 48000, PeriodFrames: 256}
	clock := &fakeClock{now: time.Date(2026, 12, 8, 20, 0, 0, 0, time.UTC)}
	s.live.now = clock.Now
	in := studioLiveInput{Playing: true, HasDevice: true, Device: device, DeviceID: 1, Bar: 3, Beat: 2, TempoMilli: 120000}
	for i := 0; i < 130; i++ {
		in.At = clock.advance(500 * time.Millisecond)
		in.Health.Blocks += 94
		in.Health.LoadCounts[3] += 94
		in.Health.LoadSum += 28.2
		if i == 100 {
			in.Health.Overloads++
		}
		s.live.tick(in)
	}
	response, err = http.Get(url + "/api/health")
	if err != nil {
		t.Fatal(err)
	}
	route = nil
	if err := json.NewDecoder(response.Body).Decode(&route); err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	history := route["history"].([]any)
	if len(history) != 120 || route["current"] == nil || len(route["glitches"].([]any)) != 1 {
		t.Fatalf("history %d current %v glitches %v", len(history), route["current"], route["glitches"])
	}
	last := history[119].(map[string]any)
	if last["at"] != route["current"].(map[string]any)["at"] || history[0].(map[string]any)["at"].(string) >= last["at"].(string) {
		t.Fatalf("history is not oldest first")
	}
	glitch := route["glitches"].([]any)[0].(map[string]any)
	if glitch["source"] != "engine_overload" || len(glitch["load_before"].([]any)) != 10 {
		t.Fatalf("glitch %v", glitch)
	}
	if route["device"].(map[string]any)["host"] != "pipewire" {
		t.Fatalf("device %v", route["device"])
	}
	tool, isError = mcpDocument(t, "studio_health", `{"studio_url":`+string(mustMarshal(url))+`}`)
	if isError || !jsonEqual(t, tool, route) {
		t.Fatalf("tool and route differ after playback:\n%v\n%v", tool, route)
	}
	// The tool refuses a URL that is not loopback, as studio_status does.
	if doc, isError := mcpDocument(t, "studio_health", `{"studio_url":"http://example.com"}`); !isError || documentError(doc) != "invalid_studio_url" {
		t.Fatalf("non-loopback url: %v", doc)
	}
}

func jsonEqual(t *testing.T, a, b map[string]any) bool {
	t.Helper()
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// ---- Requests ----------------------------------------------------------------

func TestRequestCountsErrorsAndSlowestRoutesWithoutTheQuery(t *testing.T) {
	clock := &fakeClock{now: time.Date(2026, 12, 8, 20, 0, 0, 0, time.UTC)}
	r := &studioRequests{clock: clock.Now}
	took := func(d time.Duration) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { clock.advance(d); _, _ = w.Write([]byte("x")) }
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /a/{id}", took(3*time.Millisecond))
	mux.HandleFunc("GET /b", took(12*time.Millisecond))
	mux.HandleFunc("GET /c", took(6*time.Millisecond))
	mux.HandleFunc("GET /d", took(1*time.Millisecond))
	mux.HandleFunc("GET /boom", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusInternalServerError) })
	srv := httptest.NewServer(r.wrap(mux))
	defer srv.Close()
	for _, path := range []string{"/a/77?secret=hunter2", "/a/78", "/b", "/c", "/d", "/boom", "/missing"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	got := r.summary()
	if got.Count != 7 || got.Errors != 1 {
		t.Fatalf("count %d errors %d, want 7 and 1 (404 is not an error)", got.Count, got.Errors)
	}
	want := []string{"GET /b", "GET /c", "GET /a/{id}"}
	if len(got.Slowest) != 3 {
		t.Fatalf("slowest %+v", got.Slowest)
	}
	for i, route := range want {
		if got.Slowest[i].Route != route {
			t.Fatalf("slowest %+v, want %v in this order", got.Slowest, want)
		}
	}
	text, _ := json.Marshal(got)
	for _, leak := range []string{"secret", "hunter2", "/a/77", "/a/78", "?"} {
		if strings.Contains(string(text), leak) {
			t.Fatalf("the summary holds %q: %s", leak, text)
		}
	}
}

// failingWriter is a response writer whose flush fails, as a connection past
// its write deadline does.
type failingWriter struct{ http.ResponseWriter }

func (failingWriter) FlushError() error { return errors.New("write deadline exceeded") }

func TestRequestWrapperReportsAFailedFlush(t *testing.T) {
	sw := &statusWriter{ResponseWriter: failingWriter{httptest.NewRecorder()}}
	if err := http.NewResponseController(sw).Flush(); err == nil || err.Error() != "write deadline exceeded" {
		t.Fatalf("Flush through the wrapper returned %v, want the writer's own error", err)
	}
}

// A response that has flushed is a stream: it is counted, not timed, so it
// cannot fill the slowest list while the page stays connected.
func TestRequestStreamingRouteIsNotAmongTheSlowest(t *testing.T) {
	clock := &fakeClock{now: time.Date(2026, 12, 8, 20, 0, 0, 0, time.UTC)}
	r := &studioRequests{clock: clock.Now}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/midi/input", func(w http.ResponseWriter, _ *http.Request) {
		_ = http.NewResponseController(w).Flush()
		clock.advance(300 * time.Second) // the page stays connected
	})
	mux.HandleFunc("POST /api/intents", func(w http.ResponseWriter, _ *http.Request) { clock.advance(41 * time.Millisecond) })
	srv := httptest.NewServer(r.wrap(mux))
	defer srv.Close()
	for _, path := range []string{"/api/midi/input", "/api/intents"} {
		resp, err := http.Post(srv.URL+path, "text/plain", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	got := r.summary()
	if got.Count != 2 || len(got.Slowest) != 1 || got.Slowest[0].Route != "POST /api/intents" {
		t.Fatalf("summary %+v", got)
	}
}

func TestRequestWrapperKeepsBytesStatusAndHijack(t *testing.T) {
	_, url := newHealthStudio(t)
	// Through the wrapper (studioRoutes) the history document is what the handler writes.
	s2, _ := newHealthStudio(t)
	want := httptest.NewRecorder()
	s2.historyState(want, httptest.NewRequest("GET", "/api/history", nil))
	response, err := http.Get(url + "/api/history")
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	_, _ = got.ReadFrom(response.Body)
	response.Body.Close()
	if response.StatusCode != want.Code || response.Header.Get("Content-Type") != want.Header().Get("Content-Type") || !bytes.Equal(got.Bytes(), want.Body.Bytes()) {
		t.Fatalf("the wrapper changed /api/history:\n%s\n%s", got.String(), want.Body.String())
	}
	// A hijacked connection (the live sockets) passes through and is not timed.
	r := &studioRequests{}
	hijacked := make(chan bool, 1)
	handler := r.wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err == nil {
			conn.Close() // the client sees the connection end at once
		}
		hijacked <- err == nil && rw != nil
	}))
	srv := httptest.NewServer(handler)
	defer srv.Close()
	if resp, err := http.Get(srv.URL); err == nil {
		resp.Body.Close()
	}
	if !<-hijacked {
		t.Fatal("the wrapper blocked Hijack")
	}
	if sum := r.summary(); sum.Count != 1 || len(sum.Slowest) != 0 {
		t.Fatalf("a hijacked request is counted, not timed: %+v", sum)
	}
}

func TestHealthFrameStaysEighteenBytes(t *testing.T) {
	if liveplay.HealthFrameSize != 18 {
		t.Fatalf("the binary health frame is %d bytes, want 18", liveplay.HealthFrameSize)
	}
	var buf [liveplay.HealthFrameSize]byte
	if n := (liveplay.HealthFrame{CPULoad: 0.5, Dropouts: 3, LatencyNanos: 7}).Encode(buf[:]); n != 18 {
		t.Fatalf("encoded %d bytes", n)
	}
}

// ---- Source rules ------------------------------------------------------------

// The watcher must not call runtime.ReadMemStats: it stops every goroutine, the
// audio callback included. The check reads the syntax, so a comment may say so.
func TestWatcherFilesNeverCallReadMemStats(t *testing.T) {
	for _, name := range []string{"studio_health.go", "studio_transport.go", "play.go"} {
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "ReadMemStats" {
				t.Errorf("%s calls ReadMemStats", name)
			}
			return true
		})
	}
	// The check can fail: it finds a call in a file that has one.
	file, _ := parser.ParseFile(token.NewFileSet(), "x.go", "package x\nimport \"runtime\"\nfunc f() { var m runtime.MemStats; runtime.ReadMemStats(&m) }\n", 0)
	found := false
	ast.Inspect(file, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "ReadMemStats" {
			found = true
		}
		return true
	})
	if !found {
		t.Fatal("the source check does not see a call")
	}
}

// A device name must not reach the record: the device is described by the audio
// library and the audio API only.
func TestLiveDeviceHoldsNoDeviceName(t *testing.T) {
	snapshot := studioAudioSnapshot{BackendName: "tymbal", Host: "pipewire", InputName: "Scarlett 2i2 (Oscar's desk)", OutputName: "Oscar's headphones", SampleRate: 48000, PeriodFrames: 256}
	data, _ := json.Marshal(liveDeviceFromSnapshot(snapshot))
	for _, leak := range []string{"Scarlett", "Oscar", "headphones"} {
		if strings.Contains(string(data), leak) {
			t.Fatalf("the device record holds %q: %s", leak, data)
		}
	}
}

// ---- The reviewer's cases ------------------------------------------------------

func TestHealthPatchedEditSetsThePlayingRevision(t *testing.T) {
	t.Setenv("CICADA_STATE_DIR", t.TempDir())
	t.Setenv("CICADA_TELEMETRY", "")
	source := "cicada 2\ntrack drums drums { bd_decay=80ms }\npattern beat drums steps=4 { bd: x... }\nscene first { drums=beat drums.bd_level=-6dB }\nsong { first }\n"
	s, stream, _ := activationStudioEngine(t, source)
	clock := &fakeClock{now: time.Date(2026, 12, 8, 20, 0, 0, 0, time.UTC)}
	live := newStudioLive("studio", "patch-session", runlog.Options{Now: clock.Now})
	live.history = newStudioHistory([]byte(source))
	s.live, s.transport.live = live, live
	live.begin(s.path, studioRevision([]byte(source)), nil)
	renderStudioPreview(t, stream, 256)
	response := httptest.NewRecorder()
	s.applyText(response, studioEdit{Revision: studioRevision(s.lastGoodSource)}, func(source []byte) ([]byte, error) {
		return bytes.Replace(source, []byte("bd_decay=80ms"), []byte("bd_decay=120ms"), 1), nil
	}, nil)
	renderStudioPreview(t, stream, 256)
	if response.Code != http.StatusOK || stream.LandedRevision() != 1 {
		t.Fatalf("the edit was not patched: %d %s", response.Code, response.Body.String())
	}
	saved, _ := os.ReadFile(s.path)
	patched := studioRevision(saved)
	if patched == studioRevision([]byte(source)) {
		t.Fatal("the edit did not change the file")
	}
	// A glitch after the patch names the patched revision, not the one before it.
	in := studioLiveInput{Gen: 1, Playing: true, HasDevice: true, DeviceID: 1, Bar: 2, Beat: 1, TempoMilli: 120000}
	for i := 0; i < 3; i++ {
		in.At = clock.advance(500 * time.Millisecond)
		in.Health.Blocks += 94
		live.tick(in)
	}
	in.At = clock.advance(500 * time.Millisecond)
	in.Health.Blocks += 94
	in.Health.Overloads++
	live.tick(in)
	doc := live.document()
	if len(doc.Glitches) != 1 || doc.Glitches[0].ScoreRevision != patched {
		t.Fatalf("glitch revision %+v, want %s", doc.Glitches, patched)
	}
	live.end("")
	live.live.Flush(time.Second)
	store, err := runlog.ResolveStore(runlog.Options{}, s.path)
	if err != nil {
		t.Fatal(err)
	}
	log, err := runlog.ReadLive(store)
	if err != nil || len(log.Sessions) != 1 {
		t.Fatalf("read %v %v", err, log)
	}
	d := log.Sessions[0]
	if len(d.Glitch) != 1 || d.Glitch[0].Score.Revision != patched || d.End == nil || d.End.Score.Revision != patched {
		t.Fatalf("glitch line and end line must name %s: %+v", patched, d)
	}
	if d.Start.Score.Revision != studioRevision([]byte(source)) {
		t.Fatalf("the start line keeps the score the session began with: %+v", d.Start.Score)
	}
}

// The reviewer's case: two dropouts, stop, play again on the same device. The
// device kept its counters, so nothing is new.
func TestHealthStopAndPlayAgainOnTheSameDeviceReportsNoOldDropouts(t *testing.T) {
	h := newLiveHarness(t, "")
	h.in.Dropouts = 0
	h.tick()
	h.in.Dropouts = 2
	h.tick()
	h.m.flush(1, nil) // playback stops
	// Play again: a new stream (generation 2) on the same open device, whose
	// counters still read 2.
	h.in.Gen = 2
	h.health = liveplay.Health{}
	for i := 0; i < 4; i++ {
		h.tick()
	}
	doc := h.m.document()
	if doc.Totals.Dropouts != 2 || doc.Totals.Glitches != 1 {
		t.Fatalf("dropouts %d glitches %d, want 2 and 1", doc.Totals.Dropouts, doc.Totals.Glitches)
	}
	if lines := h.lines(); len(lines.Glitch) != 1 {
		t.Fatalf("want one device_dropout line, got %+v", lines.Glitch)
	}
}

// An old watcher's flush must not touch the window of the stream that replaced it.
func TestHealthFlushOfAnOldStreamDoesNothing(t *testing.T) {
	h := newLiveHarness(t, "")
	h.tick()
	h.in.Gen = 2
	h.health = liveplay.Health{}
	h.tick()
	h.tick()
	before := h.m.document().Totals
	windowBefore := h.m.window
	h.m.flush(1, nil) // generation 1 ended long ago
	if after := h.m.document().Totals; after != before || h.m.window != windowBefore || !h.m.prevPlay {
		t.Fatal("a flush of an old generation changed the monitor")
	}
	if h.m.lastIn.Stream != nil {
		t.Fatal("the monitor keeps a reference to a player")
	}
}

func TestHealthShortWindowIsWrittenAndFlushReadsTheLastCounters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "main.cicada")
	source := "cicada 2\ntitle \"Short\"\ntempo 120\nkey a minor\n\ntrack bass acid {}\n\npattern riff { a1 . c2 . e2 . a1 . }\nscene main { bass = riff }\nsong { main }\n"
	if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	score, err := compileLiveScoreAtRate(path, 48000)
	if err != nil {
		t.Fatal(err)
	}
	player, err := liveplay.New(score, 48000)
	if err != nil {
		t.Fatal(err)
	}
	defer player.Close()
	h := newLiveHarness(t, "")
	pcm := make([]byte, 256*8)
	for i := 0; i < 5; i++ {
		_, _ = io.ReadFull(player, pcm)
	}
	h.in.Stream = player
	h.in.Health = player.Health()
	h.health = h.in.Health
	h.in.At = h.clock.advance(500 * time.Millisecond)
	h.m.tick(h.in) // the only tick; playback stops before a second one
	for i := 0; i < 7; i++ {
		_, _ = io.ReadFull(player, pcm) // blocks after the last tick
	}
	h.m.flush(1, player)
	want := player.Health().Blocks
	data := h.lines()
	if len(data.Health) != 1 {
		t.Fatalf("a window with blocks but under one tick of play time must be written: %d lines", len(data.Health))
	}
	if got := h.m.document().Totals.Blocks; got != want || data.Health[0].Blocks != want {
		t.Fatalf("totals %d, health line %d, the player rendered %d: the last reading was not counted", got, data.Health[0].Blocks, want)
	}
}

func TestHealthEndTakesOneLastReading(t *testing.T) {
	h := newLiveHarness(t, "")
	h.tick()
	last := h.in
	last.Health.Blocks += 200
	last.Health.LoadCounts[3] += 200
	last.Health.LoadSum += 60
	h.m.reader = func() (studioLiveInput, bool) { return last, true }
	h.m.end("")
	data := h.lines()
	if data.End == nil || data.End.Totals.Blocks != 94+200 {
		t.Fatalf("end totals %+v, want 294 blocks", data.End)
	}
}

func TestHealthWindowIsClamped(t *testing.T) {
	h := newLiveHarness(t, "off")
	h.tick()
	// A torn read: 3 overloads counted for 1 new block, and a load sum above
	// what the largest load allows.
	h.health.Blocks++
	h.health.Overloads += 3
	h.health.LoadCounts[3]++
	h.health.LoadSum += 50
	h.in.At = h.clock.advance(500 * time.Millisecond)
	h.in.Health = h.health
	h.m.tick(h.in)
	doc := h.m.document()
	cur := doc.Current
	if cur.Overloads > cur.Blocks || float64(cur.Load.Mean) > float64(cur.Load.Max)+1e-9 {
		t.Fatalf("sample %+v is not clamped", cur)
	}
	if doc.Totals.Overloads > doc.Totals.Blocks {
		t.Fatalf("totals %+v", doc.Totals)
	}
}

func TestHealthExitLabelAndOpNames(t *testing.T) {
	h := newLiveHarness(t, "")
	h.tick()
	h.m.setExit("error")
	h.m.end("")
	if data := h.lines(); data.End == nil || data.End.Exit != "error" {
		t.Fatalf("end line %+v", data.End)
	}
	if liveOpName(uint16(cmd.OpNoteOn)) != "note_on" || liveOpName(uint16(cmd.OpSetSceneBinding)) != "set_scene_binding" || liveOpName(250) != "op_250" {
		t.Fatal("op names")
	}
}

func TestHealthEditToASecondaryFileIsCounted(t *testing.T) {
	t.Setenv("CICADA_STATE_DIR", t.TempDir())
	path := copyStudioProject(t)
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.shutdown()
	h := s.routes()
	part := filepath.Join(filepath.Dir(path), "parts/patterns.cicada")
	original, _ := os.ReadFile(part)
	edited := strings.Replace(string(original), "1 . 5 .", "2 . 6 .", 1)
	if saved := studioCall(t, h, "/api/files", studioEdit{File: "parts/patterns.cicada", Revision: studioRevision(original), Source: edited}); saved.Code != 200 {
		t.Fatal(saved.Body.String())
	}
	if s.live.editsWritten != 1 {
		t.Fatalf("edits_written %d, want 1 for the secondary file", s.live.editsWritten)
	}
}

// A patch-error or a preview-error is not an engine swap; an edit that landed is.
func TestRecentEventsLabelOnlyALandedEditAsASwap(t *testing.T) {
	tr := newStudioTransport(filepath.Join(t.TempDir(), "main.cicada"))
	tr.history = newStudioHistory([]byte("cicada 2\n"))
	tr.markLanded(liveplay.Event{Kind: "patch-error", Name: "boom", Bar: 4})
	tr.markLanded(liveplay.Event{Kind: "preview-error", Name: "p", Track: "bass", Bar: 5})
	tr.markLanded(liveplay.Event{Kind: "edit", Bar: 6})
	got := tr.history.recentEvents(time.Now(), 2*time.Second, 3)
	if len(got) != 3 || got[0].Kind == "engine_swap" || got[1].Kind == "engine_swap" || got[2].Kind != "engine_swap" {
		t.Fatalf("recent events %+v", got)
	}
}

// Studio has no device when its session starts, so its start line has none; the
// device is given to the log when it opens, and the later lines carry it.
func TestHealthStudioDeviceReachesTheLinesAfterItOpens(t *testing.T) {
	t.Setenv("CICADA_STATE_DIR", t.TempDir())
	t.Setenv("CICADA_TELEMETRY", "")
	clock := &fakeClock{now: time.Date(2026, 12, 8, 20, 14, 3, 0, time.UTC)}
	scorePath := filepath.Join(t.TempDir(), "main.cicada")
	m := newStudioLive("studio", "no-device-yet", runlog.Options{Now: clock.Now})
	m.begin(scorePath, testRevisionA, nil)
	device := runlog.Device{Backend: "tymbal", Host: "alsa", SampleRate: 48000, PeriodFrames: 256, RequestedPeriodFrames: 256, OutputLatencyMS: 10.7}
	in := studioLiveInput{Gen: 1, Playing: true, HasDevice: true, Device: device, DeviceID: 1, Bar: 1, Beat: 1, TempoMilli: 120000}
	for i := 0; i < 3; i++ {
		in.At = clock.advance(500 * time.Millisecond)
		in.Health.Blocks += 94
		m.tick(in)
	}
	in.At = clock.advance(500 * time.Millisecond)
	in.Health.Overloads++
	in.Health.Blocks += 94
	m.tick(in)
	m.end("")
	m.live.Flush(time.Second)
	store, _ := runlog.ResolveStore(runlog.Options{}, scorePath)
	log, err := runlog.ReadLive(store)
	if err != nil || len(log.Sessions) != 1 {
		t.Fatalf("%v %+v", err, log)
	}
	d := log.Sessions[0]
	if d.Start.Device.SampleRate != 0 {
		t.Fatalf("the start line has a device Studio could not have: %+v", d.Start.Device)
	}
	doc, _ := runlog.Glitches(log, runlog.GlitchQuery{})
	if doc.Session.Device == nil || *doc.Session.Device != device || d.End.Device != device {
		t.Fatalf("the session's device is %+v, the end line's %+v", doc.Session.Device, d.End.Device)
	}
}

// ---- Second review: the stream is counted once --------------------------------

// A stream that was flushed and then read again with the same generation adds
// only what changed. (Studio's shutdown reads once more after the watcher's
// flush; counting that stream from 0 doubled its totals and wrote its glitches
// again.)
func TestHealthReadingAfterFlushOfTheSameStreamIsNotCountedAgain(t *testing.T) {
	h := newLiveHarness(t, "")
	h.tick()
	h.overloadBlock()
	h.tick() // one overload: one glitch line
	h.tick()
	before := h.m.document()
	if before.Totals.Blocks != 282 || before.Totals.Glitches != 1 {
		t.Fatalf("setup: %+v", before.Totals)
	}
	h.m.flush(1, nil)
	h.m.reader = func() (studioLiveInput, bool) { // the same generation, the same counters
		return h.in, true
	}
	h.m.end("")
	doc := h.m.document()
	if doc.Totals.Blocks != 282 || doc.Totals.Overloads != 1 || doc.Totals.Glitches != 1 {
		t.Fatalf("totals after end %+v, want the same as before", doc.Totals)
	}
	data := h.lines()
	if len(data.Glitch) != 1 || data.End == nil || data.End.Totals.Blocks != 282 || data.End.Totals.Overloads != 1 {
		t.Fatalf("glitch lines %d, end %+v", len(data.Glitch), data.End)
	}
	var blocks uint64
	for _, line := range data.Health {
		blocks += line.Blocks
	}
	if blocks != 282 {
		t.Fatalf("the health lines add to %d blocks, want 282", blocks)
	}
}

// The reviewer's sequence through a real transport: close, the watcher's flush,
// then shutdown.
func TestHealthCloseFlushShutdownCountsTheStreamOnce(t *testing.T) {
	for _, watcherFirst := range []bool{true, false} {
		name := "shutdown flushes before the watcher"
		if watcherFirst {
			name = "the watcher flushes before shutdown"
		}
		t.Run(name, func(t *testing.T) {
			t.Setenv("CICADA_STATE_DIR", t.TempDir())
			t.Setenv("CICADA_TELEMETRY", "")
			source := "cicada 2\ntrack drums drums { bd_decay=80ms }\npattern beat drums steps=4 { bd: x... }\nscene first { drums=beat }\nsong { first }\n"
			s, stream, _ := activationStudioEngine(t, source)
			live := newStudioLive("studio", "close-session", runlog.Options{})
			live.history = newStudioHistory([]byte(source))
			s.live, s.transport.live, live.reader = live, live, s.transport.liveReading
			live.begin(s.path, studioRevision([]byte(source)), nil)
			for i := 0; i < 4; i++ {
				renderStudioPreview(t, stream, 48000/2)
				in, ok := s.transport.liveReading()
				if !ok {
					t.Fatal("no reading")
				}
				live.tick(in)
			}
			// The last half second: rendered after the last tick, so only a last
			// reading at close can count it.
			renderStudioPreview(t, stream, 48000/2)
			rendered := stream.Health().Blocks
			if watcherFirst {
				s.transport.close()
				live.flush(s.transport.streamGen, stream) // the watcher's flush
			}
			if err := s.shutdown(); err != nil { // reads and flushes itself, then ends
				t.Fatal(err)
			}
			live.flush(s.transport.streamGen, stream) // the watcher's later flush adds nothing
			live.live.Flush(time.Second)
			store, _ := runlog.ResolveStore(runlog.Options{}, s.path)
			log, err := runlog.ReadLive(store)
			if err != nil || len(log.Sessions) != 1 {
				t.Fatalf("%v %+v", err, log)
			}
			d := log.Sessions[0]
			var healthBlocks uint64
			for _, line := range d.Health {
				healthBlocks += line.Blocks
			}
			if rendered == 0 || d.End == nil || d.End.Totals.Blocks != rendered || healthBlocks != rendered {
				t.Fatalf("the player rendered %d blocks; the end line says %+v; the health lines add to %d", rendered, d.End, healthBlocks)
			}
			if in, ok := s.transport.liveReading(); ok {
				t.Fatalf("a closed stream gave a reading: %+v", in)
			}
		})
	}
}

// A swap between the two reads would pair the old swap number with the new
// engine's count; the reading is taken again until the number holds still.
func TestHealthSwapNumberAndMissingCounterComeFromOneEngine(t *testing.T) {
	// Swap 1 plays; the engine swaps to 2 while the counter is being read, and
	// the counter then holds the new engine's 7 frames.
	swaps := []uint64{1, 2, 2, 2}
	counts := []uint64{900, 7}
	var si, ci int
	gotSwaps, gotMissing := streamSwapsAndMissing(
		func() uint64 { v := swaps[si]; si++; return v },
		func() uint64 { v := counts[ci]; ci++; return v })
	if gotSwaps != 2 || gotMissing != 7 {
		t.Fatalf("read swap %d with %d missing frames, want swap 2 with 7", gotSwaps, gotMissing)
	}
	// Without a swap it reads once.
	calls := 0
	streamSwapsAndMissing(func() uint64 { return 5 }, func() uint64 { calls++; return 1 })
	if calls != 1 {
		t.Fatalf("%d counter reads without a swap, want 1", calls)
	}
}

// The stopped stream's engine and player stay collectable while the monitor
// lives: the monitor keeps numbers, not what StreamSwaps or the device returned.
func TestHealthMonitorKeepsNoStoppedEngineAlive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "main.cicada")
	src := "cicada 2\ntitle \"R\"\ntempo 120\nkey a minor\n\ntrack bass acid {}\n\npattern riff { a1 . c2 . e2 . a1 . }\nscene main { bass = riff }\nsong { main }\n"
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	score, err := compileLiveScoreAtRate(path, 48000)
	if err != nil {
		t.Fatal(err)
	}
	engine := weak.Make(score.Engine)
	p, err := liveplay.New(score, 48000)
	if err != nil {
		t.Fatal(err)
	}
	score = liveplay.Score{}
	pcm := make([]byte, 256*8)
	for i := 0; i < 10; i++ {
		_, _ = io.ReadFull(p, pcm)
	}
	m := newStudioLive("studio", "x", runlog.Options{})
	m.tick(liveInputForStream(time.Now(), 1, p, liveplay.TransportFrame{}, false))
	p.Close()
	m.flush(1, p)
	player := weak.Make(p)
	p = nil
	for i := 0; i < 10 && (engine.Value() != nil || player.Value() != nil); i++ {
		runtime.GC()
	}
	runtime.KeepAlive(m)
	if engine.Value() != nil || player.Value() != nil {
		t.Fatalf("after the stop the monitor still holds the engine (%v) or the player (%v)", engine.Value() != nil, player.Value() != nil)
	}
}

// A new stream ticks before the old watcher flushed: the old window is written
// from its last reading, and the stopped gap is not play time.
func TestHealthQuickRestartClosesTheOldWindowAndDoesNotCountTheGap(t *testing.T) {
	h := newLiveHarness(t, "")
	h.tick()
	h.tick()
	h.tick() // generation 1: 3 ticks, 282 blocks, 1.0 s of play
	h.clock.advance(4 * time.Second)
	h.in.Gen = 2
	h.health = liveplay.Health{}
	h.tick() // the first tick of generation 2 arrives; generation 1 was never flushed
	h.tick()
	data := h.lines()
	if len(data.Health) != 1 || data.Health[0].Blocks != 282 {
		t.Fatalf("the old stream's window was not written first: %+v", data.Health)
	}
	if got := h.m.total.playS; got < 1.49 || got > 1.51 {
		t.Fatalf("play time %.2f s, want 1.5 (1.0 and 0.5; the 4 s gap is not play)", got)
	}
	if got := h.m.document().Totals.Blocks; got != 282+188 {
		t.Fatalf("blocks %d, want %d", got, 282+188)
	}
	h.m.flush(1, nil) // the old watcher's late flush does nothing
	if h.m.document().Totals.Blocks != 282+188 {
		t.Fatal("the late flush of the old generation changed the monitor")
	}
}

// StreamSwaps changes when an edit swaps the engine, and stays when it does not.
func TestHealthStreamMissingBaselineRestartsWithTheEngineSwap(t *testing.T) {
	h := newLiveHarness(t, "off")
	h.in.StreamMissing = 500
	h.in.StreamSwaps = 0
	h.tick()
	h.in.StreamMissing = 520
	h.tick() // 20 more frames missing in the same engine
	h.in.StreamSwaps = 1
	h.in.StreamMissing = 30 // a new engine: its counter starts at 0 and has reached 30
	h.tick()
	if got := h.m.total.c.StreamMissingFrames; got != 520+30 {
		t.Fatalf("stream_missing_frames %d, want 550 (500 and 20 from the first engine, 30 from the second)", got)
	}
}

func TestPlaySignalsNameTheSignalAndSetTheExitStatus(t *testing.T) {
	if playExitCode(syscall.SIGTERM) != 143 || playExitCode(os.Interrupt) != 0 || playExitCode(nil) != 0 {
		t.Fatal("exit codes")
	}
}

// The swap flag is set in the same locked step as the event, so a handler that
// records its own event at the same time is never marked.
func TestRecentEventsSwapFlagNeverLandsOnAnotherHandlersEvent(t *testing.T) {
	tr := newStudioTransport(filepath.Join(t.TempDir(), "main.cicada"))
	tr.history = newStudioHistory([]byte("cicada 2\n"))
	var wg sync.WaitGroup
	const each = 120
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < each; i++ {
			tr.markLanded(liveplay.Event{Kind: "edit", Bar: 6})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < each; i++ {
			tr.history.record("landed", "Scene chorus launched at bar 7", 7, 1, "")
		}
	}()
	wg.Wait()
	swaps := 0
	for _, e := range tr.history.recentEvents(time.Now(), time.Minute, 1000) {
		switch {
		case e.Kind == "engine_swap" && e.Detail == "Edit landed at bar 6":
			swaps++
		case e.Kind == "engine_swap":
			t.Fatalf("an engine_swap mark landed on another event: %+v", e)
		}
	}
	if swaps != each {
		t.Fatalf("%d swaps, want %d", swaps, each)
	}
}
