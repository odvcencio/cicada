package liveplay

import (
	"io"
	"os/exec"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"m31labs.dev/cicada/kernel/cmd"
)

// nonAtomicFields lists the fields of typ (and of its nested structs and
// arrays) that are not a sync/atomic type.
func nonAtomicFields(prefix string, typ reflect.Type) []string {
	switch typ.Kind() {
	case reflect.Array:
		return nonAtomicFields(prefix+"[]", typ.Elem())
	case reflect.Struct:
		if typ.PkgPath() == "sync/atomic" {
			return nil
		}
		var bad []string
		for i := 0; i < typ.NumField(); i++ {
			bad = append(bad, nonAtomicFields(prefix+"."+typ.Field(i).Name, typ.Field(i).Type)...)
		}
		return bad
	}
	return []string{prefix + " (" + typ.String() + ")"}
}

// Every field of the counters the render thread writes must be an atomic type:
// a plain field would be a data race with the watcher that reads it.
func TestHealthCountersAreAllAtomic(t *testing.T) {
	if bad := nonAtomicFields("healthCounters", reflect.TypeOf(healthCounters{})); len(bad) != 0 {
		t.Fatalf("fields that are not sync/atomic types: %v", bad)
	}
	// The check must reject a plain field.
	type withPlain struct {
		ok    atomic.Uint64
		plain uint64
	}
	if bad := nonAtomicFields("x", reflect.TypeOf(withPlain{})); len(bad) != 1 {
		t.Fatalf("the check missed a plain field: %v", bad)
	}
}

func TestRenderTimeOverBudgetCountsOverload(t *testing.T) {
	p, err := New(testScore(t, "health", 120_000), 48_000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()
	// 256 frames at 48 kHz play for 5.333 ms.
	budget := 5_333_333 * time.Nanosecond
	base := p.Health()
	p.noteBlockTime(budget/4, blockFrames)
	p.noteBlockTime(budget*3/2, blockFrames)
	p.noteBlockTime(budget*3/2, blockFrames)
	h := p.Health()
	if h.Blocks-base.Blocks != 3 || h.Overloads-base.Overloads != 2 {
		t.Fatalf("blocks %d overloads %d, want 3 and 2", h.Blocks-base.Blocks, h.Overloads-base.Overloads)
	}
	if h.LoadMax < 1.49 || h.LoadMax > 1.51 {
		t.Fatalf("largest load %g, want 1.5", h.LoadMax)
	}
	var total uint64
	for _, c := range h.LoadCounts {
		total += c
	}
	if total != h.Blocks {
		t.Fatalf("histogram holds %d blocks, counted %d", total, h.Blocks)
	}
	if want := 0.25 + 1.5 + 1.5; h.LoadSum-base.LoadSum < want-0.01 || h.LoadSum-base.LoadSum > want+0.01 {
		t.Fatalf("load sum %g, want %g more than %g", h.LoadSum, want, base.LoadSum)
	}
	// 1.5 sits at the edge of its bucket; 0.25 in the bucket below 0.3.
	if h.LoadCounts[bucketOf(1.5)]-base.LoadCounts[bucketOf(1.5)] != 2 || h.LoadCounts[bucketOf(0.25)]-base.LoadCounts[bucketOf(0.25)] != 1 {
		t.Fatalf("bucket counts are wrong: %v", h.LoadCounts)
	}
}

func bucketOf(load float64) int {
	i := 0
	for i < len(LoadEdges) && load > LoadEdges[i] {
		i++
	}
	return i
}

func TestLateCommandIsCountedWithItsTrackAndTick(t *testing.T) {
	p, err := New(testScore(t, "late", 120_000), 48_000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()
	var pcm [blockFrames * 8]byte
	for i := 0; i < 400; i++ { // about 2 s: well past tick 100
		if _, err := io.ReadFull(p, pcm[:]); err != nil {
			t.Fatal(err)
		}
	}
	if got := p.Health().LateCommands; got != 0 {
		t.Fatalf("late commands before any: %d", got)
	}
	if !p.current.Engine.Push(cmd.Command{Op: cmd.OpSetTempo, Track: 0xff, Tick: 5, Arg0: 120_000}) {
		t.Fatal("the engine refused the test command, so the late-command path cannot be tested")
	}
	if _, err := io.ReadFull(p, pcm[:]); err != nil {
		t.Fatal(err)
	}
	h := p.Health()
	if h.LateCommands != 1 {
		t.Fatalf("late commands %d, want 1", h.LateCommands)
	}
	if h.LastLate.Track != 0xff || h.LastLate.Op != uint16(cmd.OpSetTempo) || h.LastLate.Tick != 5 || h.LastLate.TicksLate() < 2 {
		t.Fatalf("last late command %+v", h.LastLate)
	}
}

// The render path stays free of allocations with the counters in it, and the
// counters do move while it runs.
func TestReadWithHealthCountersAllocatesNothing(t *testing.T) {
	p, err := New(testScore(t, "allocs", 120_000), 48_000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()
	var pcm [blockFrames * 8]byte
	_, _ = io.ReadFull(p, pcm[:])
	before := p.Health().Blocks
	requireNoForeignPlayerWorkers(t, p)
	if n := testing.AllocsPerRun(500, func() { _, _ = io.ReadFull(p, pcm[:]) }); n != 0 {
		t.Fatalf("Player.Read allocated %g times per call", n)
	}
	if after := p.Health().Blocks; after < before+500 {
		t.Fatalf("blocks went from %d to %d: the counters did not run", before, after)
	}
	requireNoForeignPlayerWorkers(t, p)
	if n := testing.AllocsPerRun(500, func() { _ = p.Health() }); n != 0 {
		t.Fatalf("Player.Health allocated %g times per call", n)
	}
}

// The kernel stays free of the run log and the stage timer, so the render
// path's inner loops and the WebAssembly image do not grow. The live player
// stays free of the run log. It reaches the stage timer only through freeze
// (host/claphost renders a file with the render package, off the audio
// thread), so it must not import the stage timer itself: a span of its own
// would run on the audio thread.
func TestLiveplayAndKernelDoNotImportTelemetry(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Fatalf("the go tool is needed to list dependencies: %v", err)
	}
	list := func(args ...string) []string {
		t.Helper()
		out, err := exec.Command("go", append([]string{"list"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("go list %v failed: %v: %s", args, err, out)
		}
		return strings.Fields(string(out))
	}
	for _, line := range list("-deps", "m31labs.dev/cicada/kernel/...") {
		if strings.HasSuffix(line, "internal/runlog") || strings.HasSuffix(line, "internal/stagetime") {
			t.Errorf("the kernel depends on %s", line)
		}
	}
	for _, line := range list("-deps", "m31labs.dev/cicada/host/liveplay") {
		if strings.HasSuffix(line, "internal/runlog") {
			t.Errorf("host/liveplay depends on %s", line)
		}
	}
	for _, line := range list("-f", `{{join .Imports "\n"}}`, "m31labs.dev/cicada/host/liveplay") {
		if strings.HasSuffix(line, "internal/stagetime") {
			t.Errorf("host/liveplay imports %s itself", line)
		}
	}
}

// The overload count times the whole block, not Render alone. The injected
// clock makes every block take 10 ms, over its 5.3 ms of play time, while
// Render itself is fast: the old count (Render only) would see no overload.
// CPULoad keeps timing Render alone, so it stays low.
func TestOverloadCountTimesTheWholeBlock(t *testing.T) {
	p, err := New(testScore(t, "whole", 120_000), 48_000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()
	var fake time.Time
	old := blockClock
	blockClock = func() time.Time { fake = fake.Add(10 * time.Millisecond); return fake }
	defer func() { blockClock = old }()
	var pcm [blockFrames * 8]byte
	for i := 0; i < 20; i++ {
		if _, err := io.ReadFull(p, pcm[:]); err != nil {
			t.Fatal(err)
		}
	}
	h := p.Health()
	if h.Blocks != 20 || h.Overloads != 20 {
		t.Fatalf("blocks %d overloads %d, want 20 and 20 (each block took 10 ms of fake time)", h.Blocks, h.Overloads)
	}
	if h.LoadMax < 0.9 || p.CPULoad() >= 0.5 {
		t.Fatalf("largest load %g, CPU load %g: the first should be the whole block, the second Render alone", h.LoadMax, p.CPULoad())
	}
}
