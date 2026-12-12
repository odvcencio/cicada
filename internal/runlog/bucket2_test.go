package runlog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"m31labs.dev/cicada/internal/stagetime"
)

// --- Part A: the result column ---

func TestSummaryReplacesTheKeyList(t *testing.T) {
	line := fixtureLine("a000000000000001", "2026-12-08T14:00:00.000Z", func(l *Line) {
		l.Command = "render"
		l.Result = map[string]any{
			"gate": "render", "passed": true, "summary": "-21.7 LUFS, 1 output, 7 s of audio",
			"audio_seconds": 7.0, "integrated_lufs": -21.72619460742671, "outputs": 1.0,
		}
	})
	l := &line
	if got := resultSummary(*l); got != "-21.7 LUFS, 1 output, 7 s of audio" {
		t.Fatalf("summary: %q", got)
	}
	s := Store{Dir: t.TempDir()}
	writeFixture(t, s, RunsFile, line)
	log := mustRead(t, s)
	runs := Runs(log, RunsQuery{})
	if runs.Runs[0].Summary != "-21.7 LUFS, 1 output, 7 s of audio" {
		t.Fatalf("row summary %q", runs.Runs[0].Summary)
	}
	text := renderString(func(b *bytes.Buffer) { RenderRuns(b, runs, utc) })
	if !strings.Contains(text, "PASS -21.7 LUFS, 1 output, 7 s of audio") || strings.Contains(text, "audio_seconds") {
		t.Fatalf("runs text:\n%s", text)
	}
	doc, err := Session(log, SessionQuery{})
	if err != nil {
		t.Fatal(err)
	}
	stext := renderString(func(b *bytes.Buffer) { RenderSession(b, doc, utc) })
	if !strings.Contains(stext, "PASS -21.7 LUFS, 1 output, 7 s of audio") || strings.Contains(stext, "integrated_lufs") {
		t.Fatalf("session text:\n%s", stext)
	}
	if doc.Timeline[0].Summary != "-21.7 LUFS, 1 output, 7 s of audio" {
		t.Fatalf("json summary %q", doc.Timeline[0].Summary)
	}
}

func TestKeyListFloatsHaveThreeDecimalsAtMost(t *testing.T) {
	l := fixtureLine("a000000000000001", "2026-12-08T14:00:00.000Z", func(l *Line) {
		l.Result = map[string]any{"gate": "render", "passed": true, "audio_seconds": 7.0, "frames": 336000.0,
			"integrated_lufs": -21.72619460742671, "tiny": 0.0004, "outputs": 1.0}
	})
	got := resultSummary(l)
	want := "audio_seconds=7 frames=336000 integrated_lufs=-21.726 outputs=1 tiny=0"
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	for in, out := range map[float64]string{1.5: "1.5", 2: "2", -0.0004: "0", 0.1234: "0.123", 1e6: "1000000"} {
		if got := floatText(in); got != out {
			t.Errorf("floatText(%v) = %q, want %q", in, got, out)
		}
	}
}

// --- Part B: stage spans ---

// spanEnv is a run environment on the real clock, so spans from stagetime
// (which use time.Now) line up with the run's start.
func spanEnv(t *testing.T) (*testEnv, string) {
	root := project(t)
	e := newEnv(t, root)
	e.opts.Now = time.Now
	return e, root
}

func TestRunRecordsStagetimeSpans(t *testing.T) {
	e, root := spanEnv(t)
	e.env["CICADA_TELEMETRY"] = "debug"
	r := BeginWith(e.opts, []string{"cicada", "render"}, "cli")
	r.RecordStages()
	end := stagetime.Start("inspect")
	time.Sleep(2 * time.Millisecond)
	end()
	stagetime.StartAttrs("render.pass.2.replay")(stagetime.Attrs{Frames: 480, Tracks: 3})
	stagetime.Start("made.up.name")()
	r.Finish(0)
	if stagetime.Enabled() {
		t.Fatal("Finish must remove the recorder")
	}
	l := mustRead(t, projectStore(root)).Entries[0].Line
	if len(l.Stages) != 3 {
		t.Fatalf("stages %+v", l.Stages)
	}
	if l.Stages[0].Name != "inspect" || float64(l.Stages[0].MS) < 2 || l.Stages[1].Attrs["frames"] != 480 || l.Stages[1].Attrs["tracks"] != 3 {
		t.Fatalf("stages %+v", l.Stages)
	}
	if l.Stages[2].Name != "made.up.name" {
		t.Fatal("an unknown name must be recorded all the same")
	}
	out := e.err.String()
	if strings.Count(out, "\n") != 1 || !strings.Contains(out, "1 stage spans") || !strings.Contains(out, "made.up.name") {
		t.Fatalf("debug line: %q", out)
	}
	if !l.Stages[0].MS.valid() || float64(l.Stages[0].StartMS) < 0 {
		t.Fatal("bad times")
	}
}

func (n Num) valid() bool { return n == n }

func TestSpansFromFourGoroutines(t *testing.T) {
	e, root := spanEnv(t)
	r := BeginWith(e.opts, []string{"cicada", "render"}, "cli")
	r.RecordStages()
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				stagetime.Start("render.stems")()
			}
		}()
	}
	wg.Wait()
	r.Finish(0)
	l := mustRead(t, projectStore(root)).Entries[0].Line
	if len(l.Stages) != 40 {
		t.Fatalf("%d spans, want 40", len(l.Stages))
	}
	for i := 1; i < len(l.Stages); i++ {
		if l.Stages[i].StartMS < l.Stages[i-1].StartMS {
			t.Fatal("stages are not in order of start")
		}
	}
}

func TestStageCapAndDropped(t *testing.T) {
	e, root := spanEnv(t)
	r := BeginWith(e.opts, []string{"cicada", "render"}, "cli")
	r.RecordStages()
	for i := 0; i < 60; i++ {
		stagetime.Start("render.stems")()
	}
	r.Finish(0)
	l := mustRead(t, projectStore(root)).Entries[0].Line
	if len(l.Stages) != MaxStages || l.StagesDropped != 12 {
		t.Fatalf("stages %d dropped %d", len(l.Stages), l.StagesDropped)
	}
}

// Top-level spans that run one after another cannot add up to more than the
// wall time.
func TestTopLevelSpansFitInsideWallTime(t *testing.T) {
	e, root := spanEnv(t)
	r := BeginWith(e.opts, []string{"cicada", "prove"}, "cli")
	r.RecordStages()
	for _, name := range []string{"inspect", "analyze.stems", "analyze.pitch", "prove.judge"} {
		end := stagetime.Start(name)
		time.Sleep(time.Millisecond)
		end()
	}
	time.Sleep(2 * time.Millisecond) // time outside any stage
	r.Finish(0)
	log := mustRead(t, projectStore(root))
	doc, err := Slow(log, SlowQuery{})
	if err != nil {
		t.Fatal(err)
	}
	sum := 0.0
	for _, s := range doc.Stages {
		if s.TopLevel {
			sum += float64(s.MS)
		}
	}
	if sum > doc.Run.WallMS || doc.OutsideMS < 1.5 {
		t.Fatalf("top-level %.3f ms, wall %.3f ms, outside %.3f ms", sum, doc.Run.WallMS, doc.OutsideMS)
	}
}

func TestNumberedStageNames(t *testing.T) {
	for name, ok := range map[string]bool{
		"render.pass.1.synthesize": true, "render.pass.17.measure": true, "render.pass..measure": false,
		"render.pass.1x.measure": false, "render.pass.1.measure.extra": false, "render.copy_best": true, "nope": false,
	} {
		if KnownStage(name) != ok {
			t.Errorf("KnownStage(%q) = %v, want %v", name, !ok, ok)
		}
	}
	if n := testing.AllocsPerRun(100, func() { KnownStage("render.pass.2.replay"); KnownStage("inspect") }); n != 0 {
		t.Errorf("KnownStage allocates %v", n)
	}
}

func TestProcessUsage(t *testing.T) {
	user, sys, rss, ok := processUsage()
	if !ok {
		t.Skip("no getrusage here")
	}
	// The test binary holds more than 4 MiB and less than 4 GiB. A kilobyte
	// count taken for bytes would be under 64 MiB / 1024; a byte count
	// multiplied by 1024 would be over 4 GiB.
	if user < 0 || sys < 0 || user+sys <= 0 || rss < 4<<20 || rss > 4<<30 {
		t.Fatalf("user %.3f sys %.3f rss %d", user, sys, rss)
	}
	// On Linux the kernel states the same peak in /proc/self/status.
	if data, err := os.ReadFile("/proc/self/status"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if rest, found := strings.CutPrefix(line, "VmHWM:"); found {
				var kb int64
				if _, err := fmt.Sscanf(strings.TrimSpace(rest), "%d kB", &kb); err != nil {
					t.Fatalf("VmHWM %q: %v", rest, err)
				}
				// processUsage ran a moment earlier, so the peak may have grown a little.
				if want := kb * 1024; rss > 2*want || want > 2*rss {
					t.Fatalf("peak %d bytes from getrusage, %d from /proc/self/status", rss, want)
				}
			}
		}
	}
}

// A real Finish writes the three figures, and a system without them leaves
// them out.
func TestFinishWritesUsageWhenKnown(t *testing.T) {
	root := project(t)
	e := newEnv(t, root)
	finishOne(t, e)
	l := mustRead(t, projectStore(root)).Entries[0].Line
	if l.CPUUserMS == nil || *l.CPUUserMS != 12.346 || *l.CPUSysMS != 4.5 || *l.PeakRSSBytes != 1<<20 {
		t.Fatalf("usage %v %v %v", l.CPUUserMS, l.CPUSysMS, l.PeakRSSBytes)
	}
	root2 := project(t)
	e2 := newEnv(t, root2)
	e2.opts.Usage = func() (float64, float64, int64, bool) { return 0, 0, 0, false }
	finishOne(t, e2)
	raw := readLines(t, projectStore(root2).File(RunsFile))[0]
	if bytes.Contains(raw, []byte("cpu_user_ms")) || bytes.Contains(raw, []byte("peak_rss_bytes")) {
		t.Fatalf("absent figures were written: %s", raw)
	}
}

// Section 5.4: at most 100 allocations for Begin, 8 spans and Finish.
func TestAllocationBudgetWithSpans(t *testing.T) {
	root := project(t)
	e := newEnv(t, root)
	e.opts.Now = time.Now
	e.opts.Usage = nil // the real getrusage
	e.opts.Wait = 10 * time.Second
	BeginWith(e.opts, []string{"cicada", "check"}, "cli").Finish(0)
	args := []string{"cicada", "check", "main.cicada", "--json"}
	names := []string{"inspect", "inspect.read", "inspect.parse", "inspect.semantic", "inspect.compile", "theory.read", "analyze.stems", "describe"}
	allocs := testing.AllocsPerRun(50, func() {
		r := BeginWith(e.opts, args, "cli")
		r.SetScore("main.cicada", "7be210d4")
		r.RecordStages()
		for _, n := range names {
			stagetime.Start(n)()
		}
		r.Finish(0)
	})
	t.Logf("allocations per Begin, 8 spans and Finish: %.0f", allocs)
	if allocs > 100 {
		t.Fatalf("%.0f allocations, budget 100", allocs)
	}
}

// --- Part B: the slow view ---

func renderFixture() Line {
	return fixtureLine("5f0c9a1e7b2d4c63", "2026-12-08T14:05:50.412Z", func(l *Line) {
		l.Command = "render"
		l.Score = &Score{Path: "main.cicada", Revision: "c09d5e11aa"}
		l.WallMS = 1853.2
		u, s, p := 3650.4, 110.2, int64(187432960)
		l.CPUUserMS, l.CPUSysMS, l.PeakRSSBytes = &u, &s, &p
		l.Result = map[string]any{"gate": "render", "passed": true, "audio_seconds": 96.0}
		l.Stages = []Stage{
			{Name: "inspect", StartMS: 0.4, MS: 61.2},
			{Name: "render.pass.1.synthesize", StartMS: 63, MS: 1388.5, Attrs: map[string]int64{"frames": 4608000, "tracks": 5}},
			{Name: "render.pass.1.measure", StartMS: 1451.6, MS: 142.9},
			{Name: "render.pass.2.replay", StartMS: 1594.7, MS: 88.3},
			{Name: "render.pass.2.measure", StartMS: 1683.1, MS: 139.8},
			{Name: "describe", StartMS: 1823, MS: 4.1},
			{Name: "fidelity.hash", StartMS: 1827.2, MS: 24.6},
			{Name: "inspect.parse", StartMS: 5, MS: 20},
		}
		l.Lanes = &Lanes{Jobs: 4, Lanes: 4, LanesPeak: 4, SegmentMS: 1379.2, WaitMS: 21.4, CriticalMS: 1301, WorkMS: 3124, MixMS: 62,
			Tracks: []LaneTrack{{"pad", 1190.3}, {"drums", 801}, {"bass", 540.2}, {"lead", 412.5}, {"keys", 180}}}
	})
}

func slowOf(t *testing.T, lines ...any) SlowDoc {
	t.Helper()
	s := Store{Dir: t.TempDir()}
	writeFixture(t, s, RunsFile, lines...)
	doc, err := Slow(mustRead(t, s), SlowQuery{})
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestSlowViewRender(t *testing.T) {
	doc := slowOf(t, renderFixture())
	got := renderString(func(b *bytes.Buffer) { RenderSlow(b, doc, utc) })
	want := `run 5f0c9a1e  render main.cicada  2026-12-08 14:05:50  exit 0
1.85 s wall, 3.76 s CPU, peak 179 MiB; 96.0 s of audio, 52 times faster than real time

  stage                         ms  share
  render.pass.1.synthesize  1388.5    75%  frames 4608000, tracks 5
  render.pass.1.measure      142.9     8%
  render.pass.2.measure      139.8     8%
  render.pass.2.replay        88.3     5%
  inspect                     61.2     3%
  fidelity.hash               24.6     1%
  inspect.parse               20.0   (1%)
  describe                     4.1     0%
  (outside a stage)            3.8     0%

lanes: 4 of 4 jobs (peak 4); critical path 1301 ms, work 3124 ms, wait 21 ms
slowest tracks (ms): pad 1190, drums 801, bass 540, lead 413, keys 180

note: track pad takes 1190 ms of the 1301 ms critical path; more lanes will not make this render faster
`
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	// inspect.parse sits inside inspect: it is not top level.
	for _, s := range doc.Stages {
		if s.Name == "inspect.parse" && (s.TopLevel || s.Parent != "inspect") {
			t.Fatalf("%+v", s)
		}
	}
	if doc.Schema != "cicada.log.slow.v1" || !doc.OK {
		t.Fatal("schema")
	}
	if _, err := json.Marshal(doc); err != nil {
		t.Fatal(err)
	}
}

func TestSlowViewNoStagesAndNoLanes(t *testing.T) {
	bare := fixtureLine("a000000000000001", "2026-12-08T14:00:00.000Z", func(l *Line) { l.Command = "check"; l.WallMS = 58 })
	got := renderString(func(b *bytes.Buffer) { RenderSlow(b, slowOf(t, bare), utc) })
	want := `run a0000000  check -  2026-12-08 14:00:00  exit 0
58 ms wall (no CPU or memory figures)

no stage timings in this run: only the wall time was recorded
`
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	// With a lanes note the view closes with it; without one it says nothing.
	noted := slowOf(t, bare)
	noted.LanesNote = "this render ran on one lane, so it has no lane timings"
	if got := renderString(func(b *bytes.Buffer) { RenderSlow(b, noted, utc) }); !strings.HasSuffix(got, "\n\nthis render ran on one lane, so it has no lane timings\n") {
		t.Fatalf("with a note:\n%s", got)
	}
	data, err := json.Marshal(noted)
	if err != nil || !strings.Contains(string(data), `"lanes_note":"this render ran on one lane, so it has no lane timings"`) {
		t.Fatalf("lanes_note in JSON: %v %s", err, data)
	}
	// A serial render: stages but no lanes.
	serial := renderFixture()
	serial.Lanes = nil
	serial.Stages = serial.Stages[:2]
	text := renderString(func(b *bytes.Buffer) { RenderSlow(b, slowOf(t, serial), utc) })
	if strings.Contains(text, "lane timings") || strings.Contains(text, "lanes: 0") || strings.Contains(text, "slowest tracks") {
		t.Fatalf("serial render:\n%s", text)
	}
	if !strings.Contains(text, "render.pass.1.synthesize") {
		t.Fatal("the stages must still print")
	}
}

func TestSlowViewNoteThreshold(t *testing.T) {
	for _, tc := range []struct {
		slowest float64
		note    bool
	}{{85, true}, {84.9, false}, {100, true}} {
		l := renderFixture()
		l.Lanes = &Lanes{Lanes: 4, CriticalMS: 100, Tracks: []LaneTrack{{"pad", Num(tc.slowest)}, {"x", 1}}}
		if got := slowOf(t, l).Note != ""; got != tc.note {
			t.Errorf("slowest %.1f of 100: note %v, want %v", tc.slowest, got, tc.note)
		}
	}
}

func TestSlowChoosesTheRun(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	mk := func(id, at, cmd string) Line {
		return fixtureLine(id, at, func(l *Line) { l.Command = cmd })
	}
	writeFixture(t, s, RunsFile,
		mk("a000000000000001", "2026-12-08T14:00:00.000Z", "render"),
		mk("a000000000000002", "2026-12-08T14:01:00.000Z", "check"),
		mk("a000000000000003", "2026-12-08T14:02:00.000Z", "render"),
		mk("b000000000000001", "2026-12-08T14:03:00.000Z", "check"))
	log := mustRead(t, s)
	pick := func(q SlowQuery) string {
		d, err := Slow(log, q)
		if err != nil {
			return err.Error()
		}
		return d.Run.ID
	}
	if pick(SlowQuery{Command: "render"}) != "a000000000000003" || pick(SlowQuery{}) != "b000000000000001" ||
		pick(SlowQuery{Run: "a000000000000001"}) != "a000000000000001" || pick(SlowQuery{Run: "last"}) != "b000000000000001" ||
		pick(SlowQuery{Run: "a0000000000000"}) == "a000000000000001" {
		t.Fatal("run choice")
	}
	if _, err := Slow(log, SlowQuery{Command: "prove"}); !errors.Is(err, ErrUnknownRun) {
		t.Fatalf("no such command: %v", err)
	}
	if _, err := Slow(&Log{}, SlowQuery{}); !errors.Is(err, ErrUnknownRun) {
		t.Fatalf("empty: %v", err)
	}
}
