//go:build !tinygo

package liveplay

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"m31labs.dev/cicada/host/clap"
)

// recordingCLAPDevice is a fake worker device for pipeline tests: it never
// touches a real CLAP library. It can stall on a gate and records every
// event batch the pipeline worker goroutine delivers to it.
type cic27FakeDevice struct {
	mu       sync.Mutex
	batches  [][]clap.Event
	gate     chan struct{}
	gain     float32
	resets   int
	resetErr error
}

func (f *cic27FakeDevice) Render(events []clap.Event, inL, inR, outL, outR []float32) error {
	if f.gate != nil {
		<-f.gate
	}
	f.mu.Lock()
	cp := make([]clap.Event, len(events))
	copy(cp, events)
	f.batches = append(f.batches, cp)
	f.mu.Unlock()
	gain := f.gain
	if gain == 0 {
		gain = 1
	}
	for i := range outL {
		if inL != nil {
			outL[i] = inL[i] * gain
			outR[i] = inR[i] * gain
		} else {
			outL[i] = 0.5
			outR[i] = 0.5
		}
	}
	return nil
}
func (f *cic27FakeDevice) Close() error { return nil }
func (f *cic27FakeDevice) Reset() error {
	f.mu.Lock()
	f.resets++
	f.mu.Unlock()
	return f.resetErr
}
func (f *cic27FakeDevice) resetCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.resets
}
func (f *cic27FakeDevice) State() clap.SlotState { return clap.StateReady }
func (f *cic27FakeDevice) CrashCount() uint64    { return 0 }
func (f *cic27FakeDevice) LastError() string     { return "" }
func (f *cic27FakeDevice) sawEvent(status byte, note uint8, id uint32) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, b := range f.batches {
		for _, ev := range b {
			if ev.Kind == clap.EventMIDI && ev.MIDI[0] == status && ev.MIDI[1] == note && ev.ID == id {
				return true
			}
		}
	}
	return false
}

func cic27NewPipeline(t *testing.T, dev clapSlotDevice, mode CLAPMode, frames int) *CLAPPipeline {
	t.Helper()
	lp, err := NewCLAPPipeline(dev, mode, clap.PipelineConfig{
		MaxFrames: frames, Blocks: 4, LatencyBlocks: 1, MaxEvents: 64,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := lp.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lp.Close() })
	return lp
}

func cic27WaitPipeline(t *testing.T, lp *CLAPPipeline) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !lp.Pipe().WaitIdle(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("live pipeline worker did not drain")
		}
	}
}

// An identity effect through the live pipeline must null exactly: the wet
// output returned for a due block equals the delayed dry for that block,
// and a stalled worker falls back to that same aligned dry.
func TestCIC27PipelineLiveIdentityNullsAndStallFallback(t *testing.T) {
	const frames = 128
	dev := &cic27FakeDevice{gain: 1}
	lp := cic27NewPipeline(t, dev, CLAPModeEffect, frames)
	inL := make([]float32, frames)
	inR := make([]float32, frames)
	outL := make([]float32, frames)
	outR := make([]float32, frames)
	dryL := make([]float32, frames)
	dryR := make([]float32, frames)
	for i := range inL {
		inL[i], inR[i] = 0.2, -0.3
	}
	// Priming block: silence in both mix contracts (no due block yet, so
	// nothing can be heard twice).
	lp.Process(nil, inL, inR, outL, outR, dryL, dryR)
	if outL[0] != 0 || dryL[0] != 0 {
		t.Fatalf("priming out=%v dry=%v, want silent 0/0", outL[0], dryL[0])
	}
	cic27WaitPipeline(t, lp)
	for i := range inL {
		inL[i], inR[i] = 0.4, 0.1
	}
	delivered := lp.Process(nil, inL, inR, outL, outR, dryL, dryR)
	if !delivered || outL[0] != 0.2 || outR[0] != -0.3 || dryL[0] != 0.2 {
		t.Fatalf("identity block delivered=%v out=%v/%v dry=%v, want null correction", delivered, outL[0], outR[0], dryL[0])
	}
}

// Every attack accepted by the live pipeline must be closed by a note-off
// (or a reset) — including when release-all fires (the panic path) instead
// of a per-note release.
func TestCIC27PipelineLiveReleaseAllClosesAcceptedNotes(t *testing.T) {
	const frames = 64
	dev := &cic27FakeDevice{gain: 1}
	lp := cic27NewPipeline(t, dev, CLAPModeInstrument, frames)
	outL := make([]float32, frames)
	outR := make([]float32, frames)
	attack := []clap.Event{{Kind: clap.EventMIDI, ID: 61, MIDI: [3]byte{0x90, 60, 100}}}
	lp.Process(attack, nil, nil, outL, outR, nil, nil)
	cic27WaitPipeline(t, lp)
	if !dev.sawEvent(0x90, 60, 61) {
		t.Fatal("attack never reached the fake worker")
	}
	// Panic path: no per-note release arrives. ReleaseAll must queue the
	// matching note-off ahead of the next block. (The shared carry owns
	// the count now: exactly one release reaches the device.)
	lp.ReleaseAllNotes()
	if got := lp.CarryStats().Panics; got != 1 {
		t.Fatalf("carry panics after ReleaseAll = %d, want 1", got)
	}
	lp.Process(nil, nil, nil, outL, outR, nil, nil)
	cic27WaitPipeline(t, lp)
	if !dev.sawEvent(0x80, 60, 61) {
		t.Fatal("accepted attack was left sounding: no note-off after release-all")
	}
	lp.ReleaseAllNotes()
	lp.Process(nil, nil, nil, outL, outR, nil, nil)
	cic27WaitPipeline(t, lp)
	if got := cic27fCountEvent(dev, 0x80, 60, 61); got != 1 {
		t.Fatalf("note-offs after second ReleaseAll = %d, want exactly 1 (already released)", got)
	}
}

// The player's note-epoch panic/release-all path must release notes held by
// the CLAP bridge: live-queue attacks delivered to the plugin and tapped
// sequencer attacks owned by the player alike.
func TestCIC27PlayerReleaseAllReleasesCLAPNotes(t *testing.T) {
	b, e := cic22BridgeWithEntry(false)
	e.liveNotes = make([]clap.Event, 0, clapNoteQueueCap+clapTapReleaseReserve) // as Attach preallocates
	e.track = "bass"
	b.slots["bass"] = e
	delete(b.slots, "keys")
	b.rebuildSnapshotLocked()

	p, err := New(meterScore(t, "cic27-panic", -6), 48_000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()
	p.SetCLAPBridge(b)

	// Live-queue attack, delivered (drained) to the plugin.
	if !b.QueueNote("bass", 60, 100, true, 61) {
		t.Fatal("live note-on rejected")
	}
	_ = e.drainNotes(nil)
	// Tapped sequencer attack still owned by the player (track 0 = bass).
	p.clap.activeNotes[0] = map[int64][]uint8{77: {64}}

	p.noteEpoch.Add(1) // odd epoch: release-overload state queueLiveNotes must handle
	p.queueLiveNotes()

	got := e.drainNotes(nil)
	if !cic22HasEvent(got, 0x80, 60, 61) {
		t.Fatalf("delivered live attack not released by panic path, drained %v", got)
	}
	if !cic22HasEvent(got, 0x80, 64, 77) {
		t.Fatalf("tapped attack not released by panic path, drained %v", got)
	}
	if len(p.clap.activeNotes[0]) != 0 {
		t.Fatal("tapped attacks still owned after panic release")
	}
}

func cic27bNewPipeline(t *testing.T, dev clapSlotDevice, mode CLAPMode, frames, maxEvents int) *CLAPPipeline {
	t.Helper()
	lp, err := NewCLAPPipeline(dev, mode, clap.PipelineConfig{
		MaxFrames: frames, Blocks: 4, LatencyBlocks: 1, MaxEvents: maxEvents,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := lp.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lp.Close() })
	return lp
}

func TestCIC27bPipelineProcessDroppedBlockKeepsNoteOff(t *testing.T) {
	const frames = 64
	gate := make(chan struct{})
	dev := &cic27FakeDevice{gate: gate}
	lp := cic27bNewPipeline(t, dev, CLAPModeInstrument, frames, 64)
	outL, outR := make([]float32, frames), make([]float32, frames)
	attack := []clap.Event{{Kind: clap.EventMIDI, ID: 62, MIDI: [3]byte{0x90, 62, 100}}}
	lp.Process(attack, nil, nil, outL, outR, nil, nil)
	for i := 0; i < 3; i++ {
		lp.Process(nil, nil, nil, outL, outR, nil, nil)
	}
	off := []clap.Event{{Kind: clap.EventMIDI, ID: 62, MIDI: [3]byte{0x80, 62, 0}}}
	lp.Process(off, nil, nil, outL, outR, nil, nil)
	if st := lp.Stats(); st.DroppedBlocks == 0 {
		t.Fatalf("stats %+v want dropped block", st)
	}
	close(gate)
	cic27WaitPipeline(t, lp)
	for i := 0; i < 4 && !dev.sawEvent(0x80, 62, 62); i++ {
		lp.Process(nil, nil, nil, outL, outR, nil, nil)
		cic27WaitPipeline(t, lp)
	}
	if !dev.sawEvent(0x90, 62, 62) {
		t.Fatal("attack never reached device")
	}
	if !dev.sawEvent(0x80, 62, 62) {
		t.Fatal("note-off in dropped block lost: note keeps sounding")
	}
}

func TestCIC27bPipelineProcessCarriesEventsBeyondMaxEvents(t *testing.T) {
	const frames = 64
	dev := &cic27FakeDevice{gain: 1}
	lp := cic27bNewPipeline(t, dev, CLAPModeInstrument, frames, 4)
	outL, outR := make([]float32, frames), make([]float32, frames)
	evs := []clap.Event{
		{Kind: clap.EventParam, ID: 1, Value: 1},
		{Kind: clap.EventParam, ID: 2, Value: 2},
		{Kind: clap.EventParam, ID: 3, Value: 3},
		{Kind: clap.EventParam, ID: 4, Value: 4},
		{Kind: clap.EventMIDI, ID: 67, MIDI: [3]byte{0x80, 67, 0}},
	}
	lp.Process(evs, nil, nil, outL, outR, nil, nil)
	cic27WaitPipeline(t, lp)
	lp.Process(nil, nil, nil, outL, outR, nil, nil)
	cic27WaitPipeline(t, lp)
	if !dev.sawEvent(0x80, 67, 67) {
		t.Fatal("event beyond MaxEvents lost instead of carried forward")
	}
}

func TestCIC27bPipelineResetAfterAttackQueuesReleases(t *testing.T) {
	const frames = 64
	gate := make(chan struct{})
	dev := &cic27FakeDevice{gate: gate}
	lp := cic27bNewPipeline(t, dev, CLAPModeInstrument, frames, 64)
	outL, outR := make([]float32, frames), make([]float32, frames)
	attack := []clap.Event{{Kind: clap.EventMIDI, ID: 60, MIDI: [3]byte{0x90, 60, 100}}}
	lp.Process(attack, nil, nil, outL, outR, nil, nil)
	if err := lp.Reset(); err != nil {
		t.Fatal(err)
	}
	close(gate)
	for i := 0; i < 4; i++ {
		lp.Process(nil, nil, nil, outL, outR, nil, nil)
		cic27WaitPipeline(t, lp)
	}
	if !dev.sawEvent(0x90, 60, 60) {
		t.Fatal("attack never reached device")
	}
	if dev.resetCount() == 0 {
		t.Fatal("device reset never ran")
	}
	if !dev.sawEvent(0x80, 60, 60) {
		t.Fatal("attack queued before reset kept sounding: no following note-off")
	}
}

func TestCIC27bPipelineResetFromControlGoroutineDuringProcess(t *testing.T) {
	const frames = 64
	dev := &cic27FakeDevice{gain: 1}
	lp := cic27bNewPipeline(t, dev, CLAPModeInstrument, frames, 64)
	outL, outR := make([]float32, frames), make([]float32, frames)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 100; i++ {
			_ = lp.Reset()
			lp.AdvanceGeneration()
		}
	}()
	for i := 0; i < 200; i++ {
		lp.Process(nil, nil, nil, outL, outR, nil, nil)
	}
	<-done
	cic27WaitPipeline(t, lp)
}

// CIC-27c: carried events keep their timing order by taking FrameOffset 0:
// a carried note-on at offset 50 followed by its note-off at offset 10 in
// the next (also dropped) block must reach the device on-then-off, not
// sorted off-then-on by the worker.
func TestCIC27cPipelineCarriedOffsetZero(t *testing.T) {
	const frames = 64
	gate := make(chan struct{})
	dev := &cic27FakeDevice{gate: gate}
	lp := cic27bNewPipeline(t, dev, CLAPModeInstrument, frames, 64)
	outL, outR := make([]float32, frames), make([]float32, frames)
	for i := 0; i < 4; i++ {
		lp.Process(nil, nil, nil, outL, outR, nil, nil)
	}
	on := []clap.Event{{Kind: clap.EventMIDI, FrameOffset: 50, ID: 62, MIDI: [3]byte{0x90, 62, 100}}}
	lp.Process(on, nil, nil, outL, outR, nil, nil) // dropped: ring full
	off := []clap.Event{{Kind: clap.EventMIDI, FrameOffset: 10, ID: 62, MIDI: [3]byte{0x80, 62, 0}}}
	lp.Process(off, nil, nil, outL, outR, nil, nil) // dropped too
	if st := lp.Stats(); st.DroppedBlocks == 0 {
		t.Fatalf("stats %+v, want dropped blocks", st)
	}
	close(gate)
	for i := 0; i < 6; i++ {
		lp.Process(nil, nil, nil, outL, outR, nil, nil)
		cic27WaitPipeline(t, lp)
	}
	dev.mu.Lock()
	defer dev.mu.Unlock()
	for _, b := range dev.batches {
		onIdx, offIdx := -1, -1
		var onOff, offOff uint32
		for i, ev := range b {
			if ev.Kind == clap.EventMIDI && ev.ID == 62 && ev.MIDI[1] == 62 {
				if ev.MIDI[0] == 0x90 {
					onIdx, onOff = i, ev.FrameOffset
				}
				if ev.MIDI[0] == 0x80 {
					offIdx, offOff = i, ev.FrameOffset
				}
			}
		}
		if onIdx >= 0 && offIdx >= 0 {
			if onOff != 0 || offOff != 0 {
				t.Fatalf("carried offsets on=%d off=%d, want both 0", onOff, offOff)
			}
			if onIdx > offIdx {
				t.Fatalf("carried on (idx %d) after off (idx %d): note would stick", onIdx, offIdx)
			}
			return
		}
	}
	t.Fatal("carried on/off never arrived together at the device")
}

// CIC-27c: holding the ring full for 5,000 blocks of one parameter event
// each must neither allocate in Process nor grow the carry; a release for
// an attack admitted before the stall must still arrive.
func TestCIC27cPipelinePendingBoundedZeroAlloc(t *testing.T) {
	const frames = 64
	gate := make(chan struct{})
	dev := &cic27FakeDevice{gate: gate}
	lp := cic27bNewPipeline(t, dev, CLAPModeInstrument, frames, 16)
	outL, outR := make([]float32, frames), make([]float32, frames)
	// Admit the release's attack before the stall so its release record
	// is reserved in the carry.
	lp.Process([]clap.Event{{Kind: clap.EventMIDI, ID: 63, MIDI: [3]byte{0x90, 63, 100}}}, nil, nil, outL, outR, nil, nil)
	param := func(v float64) {
		lp.Process([]clap.Event{{Kind: clap.EventParam, ID: 7, Value: v}}, nil, nil, outL, outR, nil, nil)
	}
	for i := 0; i < 5000; i++ {
		param(float64(i))
	}
	// The stall must have driven the carry into recovery (bounded,
	// preallocated storage) instead of growing a pending slice.
	if !lp.carry.InRecovery() {
		t.Fatal("carry did not enter recovery after 5,000 stalled blocks")
	}
	workBefore := lp.carry.Work()
	param(1)
	if delta := lp.carry.Work() - workBefore; delta > 4096 {
		t.Fatalf("stalled Process work delta=%d, want O(1)-ish (<4096)", delta)
	}
	if allocs := testing.AllocsPerRun(10, func() { param(1) }); allocs != 0 {
		t.Fatalf("Process allocations with full ring = %v, want 0", allocs)
	}
	lp.Process([]clap.Event{{Kind: clap.EventMIDI, ID: 63, MIDI: [3]byte{0x80, 63, 0}}}, nil, nil, outL, outR, nil, nil)
	close(gate)
	for i := 0; i < 6 && !dev.sawEvent(0x80, 63, 63); i++ {
		lp.Process(nil, nil, nil, outL, outR, nil, nil)
		cic27WaitPipeline(t, lp)
	}
	if !dev.sawEvent(0x80, 63, 63) {
		t.Fatal("release queued after 5,000 stalled blocks never arrived")
	}
}

// CIC-27c: Reset must drop attacks still waiting in the carry buffer so a
// note-on requested before the reset cannot sound after it.
func TestCIC27cResetDropsCarriedAttacks(t *testing.T) {
	const frames = 64
	gate := make(chan struct{})
	dev := &cic27FakeDevice{gate: gate}
	lp := cic27bNewPipeline(t, dev, CLAPModeInstrument, frames, 64)
	outL, outR := make([]float32, frames), make([]float32, frames)
	lp.Process([]clap.Event{{Kind: clap.EventMIDI, ID: 60, MIDI: [3]byte{0x90, 60, 100}}}, nil, nil, outL, outR, nil, nil)
	for i := 0; i < 3; i++ {
		lp.Process(nil, nil, nil, outL, outR, nil, nil)
	}
	// Ring is full now: this attack is only carried, never enqueued.
	lp.Process([]clap.Event{{Kind: clap.EventMIDI, ID: 61, MIDI: [3]byte{0x90, 61, 100}}}, nil, nil, outL, outR, nil, nil)
	if err := lp.Reset(); err != nil {
		t.Fatal(err)
	}
	close(gate)
	for i := 0; i < 6; i++ {
		lp.Process(nil, nil, nil, outL, outR, nil, nil)
		cic27WaitPipeline(t, lp)
	}
	if !dev.sawEvent(0x90, 60, 60) {
		t.Fatal("attack queued before reset never reached device")
	}
	if dev.sawEvent(0x90, 61, 61) {
		t.Fatal("attack carried across Reset sounded after the reset")
	}
	if !dev.sawEvent(0x80, 60, 60) {
		t.Fatal("tracked attack was not released after reset")
	}
	if dev.resetCount() == 0 {
		t.Fatal("device reset never ran")
	}
}

// CIC-27c: the overload (panic) path in queueLiveNotes must add no
// allocations over the plain path.
func TestCIC27cPlayerPanicPathAllocations(t *testing.T) {
	b, e := cic22BridgeWithEntry(false)
	e.liveNotes = make([]clap.Event, 0, clapNoteQueueCap+clapTapReleaseReserve) // as Attach preallocates
	e.track = "bass"
	b.slots["bass"] = e
	delete(b.slots, "keys")
	b.rebuildSnapshotLocked()

	p, err := New(meterScore(t, "cic27c-panic-alloc", -6), 48_000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()
	p.SetCLAPBridge(b)

	armed := &clapActiveNote{note: 60, id: 61, delivered: true}
	tapped := []uint8{64}
	if p.clap.activeNotes[0] == nil {
		p.clap.activeNotes[0] = map[int64][]uint8{}
	}
	key := clapNoteKey{id: 61, note: 60}
	baseline := testing.AllocsPerRun(10, func() {
		p.noteEpoch.Store(2)
		p.queueLiveNotes()
	})
	panicAllocs := testing.AllocsPerRun(10, func() {
		e.noteMu.Lock()
		if e.active == nil {
			e.active = map[clapNoteKey]*clapActiveNote{}
		}
		e.active[key] = armed
		e.noteMu.Unlock()
		p.clap.activeNotes[0][77] = tapped
		p.noteEpoch.Store(1) // odd: overload/release-all state
		p.queueLiveNotes()
	})
	t.Logf("queueLiveNotes allocs baseline=%v panic=%v", baseline, panicAllocs)
	if panicAllocs > baseline {
		t.Fatalf("panic path allocations %v exceed baseline %v (extra %v)", panicAllocs, baseline, panicAllocs-baseline)
	}
	if len(p.clap.activeNotes[0]) != 0 {
		t.Fatal("tapped attacks still owned after panic release")
	}
}

// CIC-27c: a failed device reset on the worker is recorded where the
// pipeline's owner can read it, instead of being discarded.
func TestCIC27cResetErrorRecorded(t *testing.T) {
	const frames = 64
	dev := &cic27FakeDevice{gain: 1, resetErr: errors.New("reset boom")}
	lp := cic27bNewPipeline(t, dev, CLAPModeInstrument, frames, 64)
	outL, outR := make([]float32, frames), make([]float32, frames)
	if err := lp.Reset(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		lp.Process(nil, nil, nil, outL, outR, nil, nil)
		cic27WaitPipeline(t, lp)
		if lp.ResetErrors() > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("failed device reset was never recorded")
		}
	}
	if !strings.Contains(lp.LastResetError(), "reset boom") {
		t.Fatalf("LastResetError=%q, want it to name the reset failure", lp.LastResetError())
	}
}

// CIC-27c: RequestReleaseAll posts an atomic request that Process
// applies, so a caller off the Process goroutine never touches
// pending/active directly.
func TestCIC27cRequestReleaseAllAppliedByProcess(t *testing.T) {
	const frames = 64
	dev := &cic27FakeDevice{gain: 1}
	lp := cic27bNewPipeline(t, dev, CLAPModeInstrument, frames, 64)
	outL, outR := make([]float32, frames), make([]float32, frames)
	lp.Process([]clap.Event{{Kind: clap.EventMIDI, ID: 64, MIDI: [3]byte{0x90, 64, 100}}}, nil, nil, outL, outR, nil, nil)
	cic27WaitPipeline(t, lp)
	lp.RequestReleaseAll()
	lp.Process(nil, nil, nil, outL, outR, nil, nil)
	cic27WaitPipeline(t, lp)
	if !dev.sawEvent(0x80, 64, 64) {
		t.Fatal("posted release-all was not applied by Process")
	}
}

// CIC-27d finding 2: RequestReleaseAll drops attacks still waiting in the
// carry buffer, so a carried attack cannot sound after the release-all.
func TestCIC27dRequestReleaseAllDropsCarriedAttack(t *testing.T) {
	const frames = 64
	gate := make(chan struct{})
	dev := &cic27FakeDevice{gate: gate}
	lp := cic27bNewPipeline(t, dev, CLAPModeInstrument, frames, 64)
	outL, outR := make([]float32, frames), make([]float32, frames)
	lp.Process([]clap.Event{{Kind: clap.EventMIDI, ID: 60, MIDI: [3]byte{0x90, 60, 100}}}, nil, nil, outL, outR, nil, nil)
	for i := 0; i < 3; i++ {
		lp.Process(nil, nil, nil, outL, outR, nil, nil)
	}
	lp.Process([]clap.Event{{Kind: clap.EventMIDI, ID: 61, MIDI: [3]byte{0x90, 61, 100}}}, nil, nil, outL, outR, nil, nil)
	lp.RequestReleaseAll()
	close(gate)
	for i := 0; i < 8; i++ {
		lp.Process(nil, nil, nil, outL, outR, nil, nil)
		cic27WaitPipeline(t, lp)
	}
	if !dev.sawEvent(0x90, 60, 60) {
		t.Fatal("attack queued before release-all never reached device")
	}
	if !dev.sawEvent(0x80, 60, 60) {
		t.Fatal("tracked attack was not released by release-all")
	}
	if dev.sawEvent(0x90, 61, 61) {
		t.Fatal("carried attack sounded after RequestReleaseAll")
	}
}

// CIC-27d finding 2: AdvanceGeneration drops carried attacks the same way.
func TestCIC27dAdvanceGenerationDropsCarriedAttack(t *testing.T) {
	const frames = 64
	gate := make(chan struct{})
	dev := &cic27FakeDevice{gate: gate}
	lp := cic27bNewPipeline(t, dev, CLAPModeInstrument, frames, 64)
	outL, outR := make([]float32, frames), make([]float32, frames)
	lp.Process([]clap.Event{{Kind: clap.EventMIDI, ID: 60, MIDI: [3]byte{0x90, 60, 100}}}, nil, nil, outL, outR, nil, nil)
	for i := 0; i < 3; i++ {
		lp.Process(nil, nil, nil, outL, outR, nil, nil)
	}
	lp.Process([]clap.Event{{Kind: clap.EventMIDI, ID: 61, MIDI: [3]byte{0x90, 61, 100}}}, nil, nil, outL, outR, nil, nil)
	lp.AdvanceGeneration()
	close(gate)
	for i := 0; i < 8; i++ {
		lp.Process(nil, nil, nil, outL, outR, nil, nil)
		cic27WaitPipeline(t, lp)
	}
	if dev.sawEvent(0x90, 61, 61) {
		t.Fatal("carried attack sounded after AdvanceGeneration")
	}
}

// CIC-27d finding 1: an entry created by Attach preallocates liveNotes, so
// the panic path (sequencer-only slot: tapped notes owned by the player,
// liveNotes drained empty each run) appends releases without allocating.
func TestCIC27dPanicPathPreallocatedLiveNotesZeroAlloc(t *testing.T) {
	b := NewCLAPBridge()
	if err := b.Attach(CLAPSlotSpec{Track: "bass", Mode: CLAPModeInstrument, Slot: &clap.Slot{}}); err != nil {
		t.Fatal(err)
	}
	e := b.slots["bass"]
	if e == nil {
		t.Fatal("Attach created no entry")
	}
	if cap(e.liveNotes) < clapNoteQueueCap+clapTapReleaseReserve {
		t.Fatalf("liveNotes cap=%d, want >= %d (preallocated at Attach)", cap(e.liveNotes), clapNoteQueueCap+clapTapReleaseReserve)
	}
	p, err := New(meterScore(t, "cic27d-panic-alloc", -6), 48_000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()
	p.SetCLAPBridge(b)
	if p.clap.activeNotes[0] == nil {
		p.clap.activeNotes[0] = map[int64][]uint8{}
	}
	tapped := []uint8{64, 65, 66, 67, 68, 69, 70, 71}
	allocs := testing.AllocsPerRun(20, func() {
		p.clap.activeNotes[0][77] = tapped
		e.noteMu.Lock()
		e.liveNotes = e.liveNotes[:0]
		e.noteMu.Unlock()
		p.releaseAllCLAPNotesForPanic()
	})
	if allocs != 0 {
		t.Fatalf("panic releases into preallocated liveNotes allocated %v per run, want 0", allocs)
	}
	if len(p.clap.activeNotes[0]) != 0 {
		t.Fatal("tapped attacks still owned after panic release")
	}
}
