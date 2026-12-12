package liveplay

import (
	"runtime"
	"sync"
	"testing"
	"time"

	"m31labs.dev/cicada/kernel/engine"
)

// landingAllocFixtures is the number of independent fixtures whose landing
// allocations are summed for one measurement.
const landingAllocFixtures = 5

// callbackAllocFixture is the shared gate for tests that assert the audio
// callback allocates nothing.
//
// runtime.MemStats.Mallocs is process-wide, so a measurement taken while the
// loudness meter or the engine-retirement worker is running counts their
// allocations as if the callback made them (and averaging over repeated runs
// can hide a rare one). The fixture removes those two sources while leaving
// the callback itself fully live:
//
//   - the meter worker is joined (its done channel closes before the
//     measurement starts). Read still pushes blocks into the meter ring on
//     the callback, exactly as in production; the ring is either emptied or
//     filled to saturation before the measured Read, never drained during it.
//   - retirement is parked: a dummy engine is retired before any measurement
//     and the retirement worker blocks inside its (replaced) close function
//     until the fixture is released. Engines the callback retires during the
//     measurement are only enqueued, so no cleanup work runs concurrently.
//     The real callback and ring writes are untouched.
//
// A landing measurement advances the (unmeasured) reader to the bar line
// first, then measures the single Read in which the offered edit swaps in,
// asserting that the swap actually happened. Totals are summed across
// independent fixtures instead of averaging repeated runs of one player.
type callbackAllocFixture struct {
	player *Player
	buf    []byte // advance/landing scratch, allocated up front

	park       chan struct{}
	entered    chan struct{}
	release    sync.Once
	enteredOne sync.Once

	meterJoined bool
	sink        any // positive-control escape target
	ringLeft    [blockFrames]float32
	ringRight   [blockFrames]float32
}

// newCallbackAllocFixture creates a player whose retirement worker is parked
// before it can do any cleanup work. The meter worker is joined lazily by
// joinMeters, so a test can advance the reader with the meter draining first
// (see advanceToNextBar) and only then quiesce it.
func newCallbackAllocFixture(t *testing.T, score Score) *callbackAllocFixture {
	t.Helper()
	p, err := New(score, 48_000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	return newCallbackAllocFixtureForPlayer(t, p)
}

func newCallbackAllocFixtureForPlayer(t *testing.T, p *Player) *callbackAllocFixture {
	t.Helper()
	f := &callbackAllocFixture{
		player:  p,
		buf:     make([]byte, 4096*8),
		park:    make(chan struct{}),
		entered: make(chan struct{}),
	}
	// Register cleanup before parking: Close is safe before parking (the
	// release and Player.Close are idempotent), and a parking failure must
	// not leak the player and its workers for the rest of the process.
	t.Cleanup(f.Close)
	f.parkRetirement(t)
	return f
}

// parkRetirement replaces the retirement worker's close function with one
// that parks only the dummy engine and retires that dummy to drive the
// worker into it. Every other engine is closed at once instead of parking,
// so engines released from Offer on the caller's goroutine (a rejected
// score, or a pending score a newer Offer replaces) never block on the
// park while holding publicationMu. The parked dummy also unblocks when
// the player is closed.
func (f *callbackAllocFixture) parkRetirement(t *testing.T) {
	t.Helper()
	p := f.player
	dummy, err := engine.New(engine.Config{SampleRate: 48_000, MaxBlock: blockFrames, Tracks: 1, MaxVoices: 1})
	if err != nil {
		t.Fatal(err)
	}
	p.retirement.closeEngine = func(e *engine.Engine) {
		if e != dummy {
			_ = e.Close()
			return
		}
		f.enteredOne.Do(func() { close(f.entered) })
		select {
		case <-f.park:
		case <-p.closed:
		}
		_ = e.Close()
	}
	if !p.retirement.register(dummy) {
		t.Fatal("retirement registry rejected the parking engine")
	}
	if !p.retirement.retire(dummy) {
		t.Fatal("parking retirement was rejected")
	}
	select {
	case <-f.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("retirement worker did not park")
	}
}

// quiescePlayerForAllocMeasurement parks a live player's retirement worker
// and joins its meter worker, for allocation measurements that run repeated
// Reads (testing.AllocsPerRun) instead of a single landing Read. The player
// keeps rendering and pushing to its meter ring throughout.
func quiescePlayerForAllocMeasurement(t *testing.T, p *Player) *callbackAllocFixture {
	t.Helper()
	f := newCallbackAllocFixtureForPlayer(t, p)
	f.joinMeters()
	requireNoForeignPlayerWorkers(t, p)
	return f
}

// joinMeters stops the loudness/analysis worker and waits for it to exit.
// Closing is idempotent, so Player.Close afterwards is safe.
func (f *callbackAllocFixture) joinMeters() {
	if f.meterJoined {
		return
	}
	f.meterJoined = true
	if f.player.loudness != nil {
		f.player.loudness.close()
	}
}

// Close releases the parked retirement worker (which then drains the queue
// for real) and closes the player. It is safe to call more than once, and
// safe after a deferred Player.Close has already run.
func (f *callbackAllocFixture) Close() {
	f.release.Do(func() { close(f.park) })
	f.player.Close()
}

// advanceToNextBar reads (unmeasured) until the next Read is the one in which
// an offered edit lands: the render buffer is empty and the playhead sits on
// the bar line. Reads are sized to the distance left so no Read crosses the
// bar line early.
func (f *callbackAllocFixture) advanceToNextBar(t *testing.T) {
	t.Helper()
	p := f.player
	for range 100_000 {
		if p.read == p.buffered && p.sample >= p.nextBarSample {
			return
		}
		var frames int
		switch {
		case p.read < p.buffered:
			frames = (p.buffered - p.read) / 8
		default:
			frames = int(min(p.nextBarSample-p.sample, int64(len(f.buf)/8)))
		}
		if frames <= 0 {
			t.Fatalf("advance to bar line stalled: sample=%d nextBar=%d read=%d buffered=%d", p.sample, p.nextBarSample, p.read, p.buffered)
		}
		n, err := p.Read(f.buf[:frames*8])
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			t.Fatal("advance to bar line made no progress")
		}
	}
	t.Fatal("advance to bar line never reached the bar")
}

// prepareMeterRing puts the (joined) meter ring into the requested state:
// empty for the available-ring case, filled to capacity for the saturated
// case. Pushes happen here, outside the measured interval.
func (f *callbackAllocFixture) prepareMeterRing(t *testing.T, saturated bool) {
	t.Helper()
	ring := &f.player.loudness.ring
	ring.read.Store(ring.write.Load())
	if !saturated {
		return
	}
	for ring.write.Load()-ring.read.Load() < loudnessBlockCount {
		if !ring.push(f.ringLeft[:], f.ringRight[:]) {
			t.Fatal("meter ring rejected a block before reaching saturation")
		}
	}
}

// measureLandingAllocations measures the single Read in which the offered
// edit lands (the reader must already sit on the bar line, see
// advanceToNextBar) and returns how many allocations that Read made. The
// swap is asserted: a measurement in which nothing landed proves nothing.
// injectAllocation allocates one escaping object inside the measured window
// as a positive control for the harness itself.
func (f *callbackAllocFixture) measureLandingAllocations(t *testing.T, saturated, injectAllocation bool) uint64 {
	t.Helper()
	p := f.player
	if p.read != p.buffered || p.sample < p.nextBarSample {
		t.Fatalf("landing measurement started off the bar line: sample=%d nextBar=%d read=%d buffered=%d", p.sample, p.nextBarSample, p.read, p.buffered)
	}
	f.joinMeters()
	f.prepareMeterRing(t, saturated)
	requireNoForeignPlayerWorkers(t, p)
	before := p.trackNames.Load()
	runtime.GC()
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	if injectAllocation {
		f.sink = make([]byte, 64)
	}
	if _, err := p.Read(f.buf[:256*8]); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&m1)
	if p.trackNames.Load() == before {
		t.Fatal("the measured Read did not land the offered edit")
	}
	return m1.Mallocs - m0.Mallocs
}

// landingAllocTotal sums the landing allocations of count independent
// fixtures built by makeFixture. Summing totals (rather than averaging runs
// of one player) keeps a rare allocation visible: one bad landing in any
// fixture raises the total.
func landingAllocTotal(t *testing.T, count int, makeFixture func(t *testing.T) *callbackAllocFixture, saturated, injectAllocation bool) uint64 {
	t.Helper()
	var total uint64
	for i := 0; i < count; i++ {
		f := makeFixture(t)
		total += f.measureLandingAllocations(t, saturated, injectAllocation)
		f.Close()
	}
	return total
}
