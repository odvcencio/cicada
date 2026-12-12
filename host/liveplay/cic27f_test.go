//go:build !tinygo

package liveplay

import (
	"runtime"
	"testing"

	"m31labs.dev/cicada/host/clap"
)

func cic27fCountEvent(dev *cic27FakeDevice, status byte, note uint8, id uint32) int {
	dev.mu.Lock()
	defer dev.mu.Unlock()
	n := 0
	for _, b := range dev.batches {
		for _, ev := range b {
			if ev.Kind == clap.EventMIDI && ev.MIDI[0] == status && ev.MIDI[1] == note && ev.ID == id {
				n++
			}
		}
	}
	return n
}

func cic27fCountParam(dev *cic27FakeDevice, id uint32, value float64) int {
	dev.mu.Lock()
	defer dev.mu.Unlock()
	n := 0
	for _, b := range dev.batches {
		for _, ev := range b {
			if ev.Kind == clap.EventParam && ev.ID == id && ev.Value == value {
				n++
			}
		}
	}
	return n
}

func cic27fDrainPipeline(t *testing.T, lp *CLAPPipeline, outL, outR []float32) {
	t.Helper()
	for i := 0; i < 40; i++ {
		lp.Process(nil, nil, nil, outL, outR, nil, nil)
		cic27WaitPipeline(t, lp)
	}
}

// Two admitted attacks sharing one wire identity (raw MIDI: same channel
// and key, ID 0) each own a release obligation. Their carried releases
// must both reach the device, not collapse into one.
func TestCIC27fPipelineDuplicateAttacksEachReleased(t *testing.T) {
	const frames = 64
	gate := make(chan struct{})
	dev := &cic27FakeDevice{gate: gate}
	lp := cic27bNewPipeline(t, dev, CLAPModeInstrument, frames, 64)
	outL, outR := make([]float32, frames), make([]float32, frames)
	on := []clap.Event{{Kind: clap.EventMIDI, ID: 0, MIDI: [3]byte{0x90, 60, 100}}}
	lp.Process(on, nil, nil, outL, outR, nil, nil)
	lp.Process(on, nil, nil, outL, outR, nil, nil)
	for i := 0; i < 2; i++ {
		lp.Process(nil, nil, nil, outL, outR, nil, nil)
	}
	off := []clap.Event{{Kind: clap.EventMIDI, ID: 0, MIDI: [3]byte{0x80, 60, 0}}}
	lp.Process(off, nil, nil, outL, outR, nil, nil)
	lp.Process(off, nil, nil, outL, outR, nil, nil)
	// Keep the worker stalled with carrying traffic so the carried
	// releases pass through the overflow/collapse path.
	for i := 0; i < 200; i++ {
		lp.Process([]clap.Event{{Kind: clap.EventParam, ID: uint32(1000 + i), Value: float64(i)}}, nil, nil, outL, outR, nil, nil)
	}
	close(gate)
	cic27fDrainPipeline(t, lp, outL, outR)
	if got := cic27fCountEvent(dev, 0x90, 60, 0); got != 2 {
		t.Fatalf("note-ons at device = %d, want 2 admitted attacks", got)
	}
	if got := cic27fCountEvent(dev, 0x80, 60, 0); got != 2 {
		t.Fatalf("note-offs at device = %d, want exactly one per admitted attack (2)", got)
	}
}

// A pre-stall admitted note must survive a storm of short notes played
// entirely during the stall: their orphan releases must not evict the
// admitted note's release, and the latest parameter value must arrive.
func TestCIC27fPipelineOrphanStormKeepsAdmittedRelease(t *testing.T) {
	const frames = 64
	gate := make(chan struct{})
	dev := &cic27FakeDevice{gate: gate}
	lp := cic27bNewPipeline(t, dev, CLAPModeInstrument, frames, 64)
	outL, outR := make([]float32, frames), make([]float32, frames)
	// Admitted (published to the gated worker ring) before the stall.
	lp.Process([]clap.Event{{Kind: clap.EventMIDI, ID: 2, MIDI: [3]byte{0x90, 1, 100}}}, nil, nil, outL, outR, nil, nil)
	for i := 0; i < 3; i++ {
		lp.Process(nil, nil, nil, outL, outR, nil, nil)
	}
	// 300 block-spanning short notes entirely inside the stall, plus a
	// parameter whose latest value must not be starved out.
	for i := 0; i < 300; i++ {
		note := uint8(40 + i%80)
		id := uint32(1000 + i)
		lp.Process([]clap.Event{{Kind: clap.EventMIDI, ID: id, MIDI: [3]byte{0x90, note, 90}}}, nil, nil, outL, outR, nil, nil)
		if i%50 == 0 {
			lp.Process([]clap.Event{{Kind: clap.EventParam, ID: 9, Value: float64(i)}}, nil, nil, outL, outR, nil, nil)
		}
		lp.Process([]clap.Event{{Kind: clap.EventMIDI, ID: id, MIDI: [3]byte{0x80, note, 0}}}, nil, nil, outL, outR, nil, nil)
	}
	lp.Process([]clap.Event{{Kind: clap.EventParam, ID: 9, Value: 999}}, nil, nil, outL, outR, nil, nil)
	// Release for the pre-stall admitted note, carried through the storm.
	lp.Process([]clap.Event{{Kind: clap.EventMIDI, ID: 2, MIDI: [3]byte{0x80, 1, 0}}}, nil, nil, outL, outR, nil, nil)
	close(gate)
	cic27fDrainPipeline(t, lp, outL, outR)
	if got := cic27fCountEvent(dev, 0x90, 1, 2); got != 1 {
		t.Fatalf("pre-stall note-ons = %d, want 1", got)
	}
	if got := cic27fCountEvent(dev, 0x80, 1, 2); got != 1 {
		t.Fatalf("pre-stall note-offs = %d, want exactly 1; orphan storm must not evict it", got)
	}
	if got := cic27fCountParam(dev, 9, 999); got != 1 {
		t.Fatalf("latest parameter value arrivals = %d, want 1", got)
	}
}

// ReleaseAll under a stalled worker: exactly one release for the admitted
// attack, none for attacks that were only ever carried (never admitted).
func TestCIC27fPipelineReleaseAllUnderStallExactlyOnce(t *testing.T) {
	const frames = 64
	gate := make(chan struct{})
	dev := &cic27FakeDevice{gate: gate}
	lp := cic27bNewPipeline(t, dev, CLAPModeInstrument, frames, 64)
	outL, outR := make([]float32, frames), make([]float32, frames)
	lp.Process([]clap.Event{{Kind: clap.EventMIDI, ID: 61, MIDI: [3]byte{0x90, 60, 100}}}, nil, nil, outL, outR, nil, nil)
	for i := 0; i < 3; i++ {
		lp.Process(nil, nil, nil, outL, outR, nil, nil)
	}
	// Carried-only attack (ring is full) plus overflow traffic.
	lp.Process([]clap.Event{{Kind: clap.EventMIDI, ID: 62, MIDI: [3]byte{0x90, 61, 100}}}, nil, nil, outL, outR, nil, nil)
	for i := 0; i < 5000; i++ {
		lp.Process([]clap.Event{{Kind: clap.EventParam, ID: uint32(i + 1), Value: float64(i)}}, nil, nil, outL, outR, nil, nil)
	}
	lp.ReleaseAllNotes()
	close(gate)
	cic27fDrainPipeline(t, lp, outL, outR)
	if got := cic27fCountEvent(dev, 0x90, 60, 61); got != 1 {
		t.Fatalf("admitted note-ons = %d, want 1", got)
	}
	if got := cic27fCountEvent(dev, 0x80, 60, 61); got != 1 {
		t.Fatalf("admitted note-offs after ReleaseAll = %d, want exactly 1", got)
	}
	if got := cic27fCountEvent(dev, 0x90, 61, 62); got != 0 {
		t.Fatalf("carried-only note-ons = %d, want 0 (never admitted)", got)
	}
	if got := cic27fCountEvent(dev, 0x80, 61, 62); got != 0 {
		t.Fatalf("carried-only note-offs = %d, want 0", got)
	}
	// A second release-all must not synthesise another release.
	lp.ReleaseAllNotes()
	cic27fDrainPipeline(t, lp, outL, outR)
	if got := cic27fCountEvent(dev, 0x80, 60, 61); got != 1 {
		t.Fatalf("note-offs after second ReleaseAll = %d, want still 1", got)
	}
}

func cic27fMallocsDelta(f func()) uint64 {
	runtime.GC()
	var m1, m2 runtime.MemStats
	runtime.ReadMemStats(&m1)
	f()
	runtime.ReadMemStats(&m2)
	return m2.Mallocs - m1.Mallocs
}

func cic27fNewPipelineNoStart(t *testing.T, dev clapSlotDevice, maxEvents int) *CLAPPipeline {
	t.Helper()
	lp, err := NewCLAPPipeline(dev, CLAPModeInstrument, clap.PipelineConfig{
		MaxFrames: 64, Blocks: 4, LatencyBlocks: 1, MaxEvents: maxEvents,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lp.Close() })
	return lp
}

// The first callback on a fresh pipeline allocates nothing.
func TestCIC27fPipelineAllocFirstCallback(t *testing.T) {
	const frames = 64
	dev := &cic27FakeDevice{gain: 1}
	lp := cic27fNewPipelineNoStart(t, dev, 64)
	outL, outR := make([]float32, frames), make([]float32, frames)
	evs := []clap.Event{
		{Kind: clap.EventMIDI, ID: 61, MIDI: [3]byte{0x90, 60, 100}},
		{Kind: clap.EventParam, ID: 7, Value: 1},
	}
	if d := cic27fMallocsDelta(func() {
		lp.Process(evs, nil, nil, outL, outR, nil, nil)
	}); d != 0 {
		t.Fatalf("first callback allocations=%d, want 0", d)
	}
}

// The first overflow on a fresh pipeline allocates nothing: all carry
// storage is built by the constructor, not sized on the callback.
func TestCIC27fPipelineAllocFirstOverflow(t *testing.T) {
	const frames = 64
	dev := &cic27FakeDevice{gain: 1}
	lp := cic27fNewPipelineNoStart(t, dev, 4096)
	outL, outR := make([]float32, frames), make([]float32, frames)
	evs := make([]clap.Event, 5000)
	for i := range evs {
		evs[i] = clap.Event{Kind: clap.EventParam, ID: uint32(i + 1), Value: float64(i)}
	}
	if d := cic27fMallocsDelta(func() {
		lp.Process(evs, nil, nil, outL, outR, nil, nil)
	}); d != 0 {
		t.Fatalf("first overflow allocations=%d, want 0", d)
	}
}

// The first panic (release-all at the soft limit) on a fresh pipeline
// allocates nothing.
func TestCIC27fPipelineAllocFirstPanic(t *testing.T) {
	const frames = 64
	dev := &cic27FakeDevice{gain: 1}
	lp := cic27fNewPipelineNoStart(t, dev, 4096)
	outL, outR := make([]float32, frames), make([]float32, frames)
	lp.Process([]clap.Event{{Kind: clap.EventMIDI, ID: 61, MIDI: [3]byte{0x90, 60, 100}}}, nil, nil, outL, outR, nil, nil)
	for i := 0; i < 3; i++ {
		lp.Process(nil, nil, nil, outL, outR, nil, nil)
	}
	// Stall the carry at its soft limit with undrainable traffic (the
	// worker never started, so the ring stays full).
	for blk := 0; blk < 4; blk++ {
		evs := make([]clap.Event, 1000)
		for i := range evs {
			evs[i] = clap.Event{Kind: clap.EventParam, ID: uint32(blk*1000 + i + 1), Value: float64(i)}
		}
		lp.Process(evs, nil, nil, outL, outR, nil, nil)
	}
	lp.RequestReleaseAll()
	if d := cic27fMallocsDelta(func() {
		lp.Process(nil, nil, nil, outL, outR, nil, nil)
	}); d != 0 {
		t.Fatalf("first panic allocations=%d, want 0", d)
	}
}

// Bridge panic under pressure: liveNotes is full of non-evictable
// releases, so the panic cannot queue its releases immediately. Ownership
// (tapped and delivered) must be retained, no slice may grow, and later
// blocks must deliver exactly one release per admitted note.
func TestCIC27fBridgePanicUnderPressureResumesExactlyOnce(t *testing.T) {
	b, e := cic22BridgeWithEntry(false)
	e.track = "bass"
	b.slots["bass"] = e
	delete(b.slots, "keys")
	b.rebuildSnapshotLocked()
	fake := &cic22FakeDevice{}
	e.device = fake

	p, err := New(meterScore(t, "cic27f-panic-pressure", -6), 48_000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	defer p.Close()
	p.SetCLAPBridge(b)

	// Fill the entry queue to capacity with non-evictable releases.
	e.liveNotes = make([]clap.Event, 0, clapNoteQueueCap+clapTapReleaseReserve)
	for i := 0; i < cap(e.liveNotes); i++ {
		e.liveNotes = append(e.liveNotes, clap.Event{
			Kind: clap.EventMIDI, ID: uint32(9000 + i), MIDI: [3]byte{0x80, uint8(i % 128), 0},
		})
	}
	queueCap := cap(e.liveNotes)
	// Delivered bridge attacks held by the entry.
	e.noteMu.Lock()
	if e.active == nil {
		e.active = map[clapNoteKey]*clapActiveNote{}
	}
	for i, note := range []uint8{60, 61, 62} {
		e.active[clapNoteKey{id: uint32(61 + i), note: note}] = &clapActiveNote{note: note, id: uint32(61 + i), delivered: true}
	}
	e.noteMu.Unlock()
	// Tapped sequencer attacks owned by the player (track 0 = bass).
	p.clap.activeNotes[0] = map[int64][]uint8{77: {64}, 78: {65}}

	p.noteEpoch.Add(1)
	p.queueLiveNotes()

	if cap(e.liveNotes) != queueCap {
		t.Fatalf("panic grew liveNotes: cap %d -> %d", queueCap, cap(e.liveNotes))
	}
	if len(p.clap.activeNotes[0]) != 2 {
		t.Fatalf("tapped ownership dropped before its releases were accepted: %v", p.clap.activeNotes[0])
	}
	e.noteMu.Lock()
	deliveredLeft := len(e.active)
	e.noteMu.Unlock()
	if deliveredLeft != 3 {
		t.Fatalf("delivered ownership dropped before its releases were accepted: %d left, want 3", deliveredLeft)
	}

	entries := b.snap.Load().entries
	for i := 0; i < 3; i++ {
		p.renderCLAPSlots(blockFrames, entries)
	}
	recorded := fake.recorded()
	counts := map[uint32]int{}
	for _, ev := range recorded {
		if ev.Kind == clap.EventMIDI && ev.MIDI[0] == 0x80 {
			counts[ev.ID]++
		}
	}
	for id, want := range map[uint32]int{61: 1, 62: 1, 63: 1, 77: 1, 78: 1} {
		if counts[id] != want {
			t.Fatalf("release id=%d count=%d, want exactly %d (all: %v)", id, counts[id], want, counts)
		}
	}
	if len(p.clap.activeNotes[0]) != 0 {
		t.Fatalf("tapped ownership left after resume: %v", p.clap.activeNotes[0])
	}
	e.noteMu.Lock()
	left := len(e.active)
	e.noteMu.Unlock()
	if left != 0 {
		t.Fatalf("delivered ownership left after resume: %d", left)
	}
}

// appendReleaseLocked on a full queue must not grow the slice, and
// releaseAllNotes must keep ownership until the release is queued.
func TestCIC27fBridgeReleaseAllFullQueueNoGrowthKeepsOwnership(t *testing.T) {
	_, e := cic22BridgeWithEntry(false)
	e.liveNotes = make([]clap.Event, 0, 4)
	for i := 0; i < 4; i++ {
		e.liveNotes = append(e.liveNotes, clap.Event{
			Kind: clap.EventMIDI, ID: uint32(500 + i), MIDI: [3]byte{0x80, uint8(50 + i), 0},
		})
	}
	e.active = map[clapNoteKey]*clapActiveNote{
		{id: 61, note: 60}: {note: 60, id: 61, delivered: true},
	}
	backing := &e.liveNotes[0]
	offs := e.releaseAllNotes()
	if len(offs) != 0 {
		t.Fatalf("releaseAllNotes queued %d releases into a full queue, want 0", len(offs))
	}
	if cap(e.liveNotes) != 4 || &e.liveNotes[0] != backing {
		t.Fatalf("liveNotes storage replaced/grown: cap=%d same=%v", cap(e.liveNotes), &e.liveNotes[0] == backing)
	}
	e.noteMu.Lock()
	_, stillOwned := e.active[clapNoteKey{id: 61, note: 60}]
	e.noteMu.Unlock()
	if !stillOwned {
		t.Fatal("ownership dropped before the release was accepted")
	}
	// Draining frees the queue; the resumed release lands exactly once.
	_ = e.drainNotes(nil)
	got := e.drainNotes(nil)
	if !cic22HasEvent(got, 0x80, 60, 61) {
		t.Fatalf("resumed release missing, drained %v", got)
	}
	if cic22HasEvent(e.drainNotes(nil), 0x80, 60, 61) {
		t.Fatal("resumed release delivered twice")
	}
}

// Attach with the same slot must copy prior releases into the new entry's
// preallocated storage, not replace it with the small releases slice.
func TestCIC27fBridgeAttachSameSlotKeepsPreallocatedStorage(t *testing.T) {
	b := NewCLAPBridge()
	slot := &clap.Slot{}
	prev := &clapSlotEntry{track: "keys", mode: CLAPModeInstrument, slot: slot, device: &cic22FakeDevice{}}
	prev.liveNotes = make([]clap.Event, 0, clapNoteQueueCap+clapTapReleaseReserve) // as Attach preallocates
	prev.active = map[clapNoteKey]*clapActiveNote{
		{id: 61, note: 60}: {note: 60, id: 61, delivered: true},
	}
	b.nextGen++
	prev.generation = b.nextGen
	b.slots["keys"] = prev
	b.rebuildSnapshotLocked()

	if err := b.Attach(CLAPSlotSpec{Track: "keys", Mode: CLAPModeInstrument, Slot: slot}); err != nil {
		t.Fatal(err)
	}
	entry := b.slots["keys"]
	if entry == prev {
		t.Fatal("Attach kept the previous entry")
	}
	if cap(entry.liveNotes) != clapNoteQueueCap+clapTapReleaseReserve {
		t.Fatalf("new entry liveNotes cap=%d, want preallocated %d (replaced by releases slice)", cap(entry.liveNotes), clapNoteQueueCap+clapTapReleaseReserve)
	}
	got := entry.drainNotes(nil)
	if !cic22HasEvent(got, 0x80, 60, 61) {
		t.Fatalf("prior delivered release not first in new entry queue: %v", got)
	}
}
