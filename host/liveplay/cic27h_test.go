//go:build !tinygo

package liveplay

import (
	"errors"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"m31labs.dev/cicada/host/clap"
)

// Finding 1: a same-slot Attach while the render goroutine still holds
// the old snapshot must not lose a pending tapped panic release. The
// retired entry must refuse the tapped release (consumed=0) so the
// player keeps ownership and the new entry's next block delivers it.
func TestCIC27hAttachSameSlotKeepsTappedResume(t *testing.T) {
	fake := &cic22FakeDevice{}
	slot := &clap.Slot{}
	b := NewCLAPBridge()
	if err := b.Attach(CLAPSlotSpec{Track: "bass", Mode: CLAPModeInstrument, Slot: slot}); err != nil {
		t.Fatal(err)
	}
	prev := b.slots["bass"]
	prev.device = fake
	p, err := New(meterScore(t, "cic27h", -6), 48_000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	t.Cleanup(p.Close)
	p.SetCLAPBridge(b)
	for i := 0; i < cap(prev.liveNotes); i++ {
		prev.liveNotes = append(prev.liveNotes, cic27gOff(uint8(i%128), uint32(9000+i)))
	}
	p.clap.activeNotes[0] = map[int64][]uint8{77: {64}}
	p.noteEpoch.Add(1)
	p.queueLiveNotes() // panic: tapped release does not fit; resume pending
	if !p.clap.panicTapPending[0] {
		t.Fatalf("expected tapped panic resume pending, owned=%v", p.clap.activeNotes[0])
	}
	oldEntries := b.snap.Load().entries
	if err := b.Attach(CLAPSlotSpec{Track: "bass", Mode: CLAPModeInstrument, Slot: slot}); err != nil {
		t.Fatal(err)
	}
	b.slots["bass"].device = fake              // same slot, same recording device
	p.renderCLAPSlots(blockFrames, oldEntries) // render goroutine still on the old snapshot
	if left := p.clap.activeNotes[0][77]; len(left) != 1 {
		t.Fatalf("old-snapshot block consumed tapped ownership %v, want [64] kept for the new entry", p.clap.activeNotes[0])
	}
	newEntries := b.snap.Load().entries
	for i := 0; i < 4; i++ {
		p.renderCLAPSlots(blockFrames, newEntries)
	}
	n := 0
	for _, ev := range fake.recorded() {
		if ev.Kind == clap.EventMIDI && ev.MIDI[0] == 0x80 && ev.MIDI[1] == 64 && ev.ID == 77 {
			n++
		}
	}
	if n != 1 {
		t.Errorf("tapped attack owned at panic got %d releases, want 1", n)
	}
}

// Finding 2 (unit): a requeued release goes to the front of the entry
// queue at offset 0, ahead of any attack queued after it.
func TestCIC27hRequeueReleasesGoFirstAtOffsetZero(t *testing.T) {
	_, e := cic22BridgeWithEntry(false)
	e.liveNotes = make([]clap.Event, 0, clapNoteQueueCap+clapTapReleaseReserve)
	e.liveNotes = append(e.liveNotes, cic27gOn(60, 61)) // new attack queued during the failing Render
	rel := cic27gOff(60, 61)
	rel.FrameOffset = 40
	if !e.requeueReleases([]clap.Event{rel}) {
		t.Fatal("requeueReleases refused a release that fits")
	}
	e.noteMu.Lock()
	got := append([]clap.Event(nil), e.liveNotes...)
	e.noteMu.Unlock()
	if len(got) != 2 {
		t.Fatalf("queue = %v, want [release attack]", got)
	}
	if got[0].MIDI[0] != 0x80 || got[0].FrameOffset != 0 {
		t.Errorf("queue[0] = status %#x offset %d, want release at offset 0 (queue %v)", got[0].MIDI[0], got[0].FrameOffset, got)
	}
	if got[1].MIDI[0] != 0x90 {
		t.Errorf("queue[1] = status %#x, want the new attack second", got[1].MIDI[0])
	}
}

// Finding 2 (end to end): a note re-pressed while the failing Render
// runs must not be cut by the requeued release of the previous press.
type cic27hRepressDevice struct {
	cic22FakeDevice
	failOnce atomic.Bool
	onFail   func()
}

func (d *cic27hRepressDevice) Render(events []clap.Event, inL, inR, outL, outR []float32) error {
	if len(events) > 0 && d.failOnce.Swap(false) {
		if d.onFail != nil {
			d.onFail()
		}
		return errors.New("unknown or out-of-range parameter")
	}
	return d.cic22FakeDevice.Render(events, inL, inR, outL, outR)
}

func TestCIC27hBridgeRequeueAfterNewAttack(t *testing.T) {
	p, b, e, _ := cic27gBridgePlayer(t)
	dev := &cic27hRepressDevice{}
	e.device = dev
	if !b.QueueNote("bass", 60, 100, true, 61) {
		t.Fatal("on refused")
	}
	entries := b.snap.Load().entries
	p.renderCLAPSlots(blockFrames, entries) // delivers on 61/60
	if !b.QueueNote("bass", 60, 0, false, 61) {
		t.Fatal("off refused")
	}
	dev.failOnce.Store(true)
	dev.onFail = func() { b.QueueNote("bass", 60, 100, true, 61) } // re-press during the failing RPC
	p.renderCLAPSlots(blockFrames, entries)                        // fails; requeues off
	p.renderCLAPSlots(blockFrames, entries)
	b.QueueNote("bass", 60, 0, false, 61)
	p.renderCLAPSlots(blockFrames, entries)
	var seq []string
	for _, ev := range dev.recorded() {
		if ev.Kind == clap.EventMIDI && ev.MIDI[1] == 60 && ev.ID == 61 {
			if ev.MIDI[0] == 0x90 {
				seq = append(seq, "on")
			} else {
				seq = append(seq, "off")
			}
		}
	}
	want := []string{"on", "off", "on", "off"}
	if len(seq) != len(want) {
		t.Fatalf("device sequence for (61,60) = %v, want %v", seq, want)
	}
	for i := range want {
		if seq[i] != want[i] {
			t.Fatalf("device sequence for (61,60) = %v, want %v (retried release must precede the new attack)", seq, want)
		}
	}
}

// Finding 3: a pipeline release retried after a device error is late,
// so it is re-sent at offset 0 and sorts ahead of a new attack of the
// same identity at a lower offset in the next block.
func TestCIC27hPipelineRetryReleaseAtOffsetZero(t *testing.T) {
	const frames = 64
	dev := &cic27gErrDevice{}
	lp, err := NewCLAPPipeline(dev, CLAPModeInstrument, clap.PipelineConfig{MaxFrames: frames, Blocks: 4, LatencyBlocks: 1, MaxEvents: 64})
	if err != nil {
		t.Fatal(err)
	}
	if err := lp.Start(); err != nil {
		t.Fatal(err)
	}
	defer lp.Close()
	outL, outR := make([]float32, frames), make([]float32, frames)
	lp.Process([]clap.Event{cic27gOn(60, 61)}, nil, nil, outL, outR, nil, nil)
	cic27WaitPipeline(t, lp)
	dev.failNextRelease.Store(true)
	off := cic27gOff(60, 61)
	off.FrameOffset = 40
	lp.Process([]clap.Event{off}, nil, nil, outL, outR, nil, nil)
	cic27WaitPipeline(t, lp)
	on := cic27gOn(60, 61)
	on.FrameOffset = 10
	lp.Process([]clap.Event{on}, nil, nil, outL, outR, nil, nil)
	cic27WaitPipeline(t, lp)
	cic27fDrainPipeline(t, lp, outL, outR)
	dev.mu.Lock()
	defer dev.mu.Unlock()
	for bi, batch := range dev.batches {
		type item struct {
			off uint32
			idx int
			s   string
		}
		var items []item
		for i, ev := range batch {
			if ev.Kind == clap.EventMIDI && ev.MIDI[1] == 60 && ev.ID == 61 {
				s := "off"
				if ev.MIDI[0] == 0x90 {
					s = "on"
				}
				items = append(items, item{ev.FrameOffset, i, s})
			}
		}
		if len(items) < 2 {
			continue
		}
		sort.SliceStable(items, func(a, b int) bool { return items[a].off < items[b].off })
		if items[0].s != "off" {
			t.Errorf("batch %d worker order starts with %s (%+v): retried release must sort ahead of the new attack", bi, items[0].s, items)
		}
	}
}

// Finding 4: a pedal-up (CC64 < 64) in a block the device rejects while
// staying alive is retried like a note release; the carry already
// cleared its pedal latch, so release-all alone cannot lift the pedal.
func TestCIC27hPipelinePedalUpRetriedOnDeviceError(t *testing.T) {
	const frames = 64
	dev := &cic27gErrDevice{}
	lp, err := NewCLAPPipeline(dev, CLAPModeInstrument, clap.PipelineConfig{MaxFrames: frames, Blocks: 4, LatencyBlocks: 1, MaxEvents: 64})
	if err != nil {
		t.Fatal(err)
	}
	if err := lp.Start(); err != nil {
		t.Fatal(err)
	}
	defer lp.Close()
	outL, outR := make([]float32, frames), make([]float32, frames)
	down := clap.Event{Kind: clap.EventMIDI, MIDI: [3]byte{0xB0, 64, 127}}
	up := clap.Event{Kind: clap.EventMIDI, MIDI: [3]byte{0xB0, 64, 0}}
	lp.Process([]clap.Event{down, cic27gOn(60, 61)}, nil, nil, outL, outR, nil, nil)
	cic27WaitPipeline(t, lp)
	dev.failNextRelease.Store(true)
	lp.Process([]clap.Event{cic27gOff(60, 61), up}, nil, nil, outL, outR, nil, nil)
	cic27WaitPipeline(t, lp)
	lp.RequestReleaseAll()
	cic27fDrainPipeline(t, lp, outL, outR)
	dev.mu.Lock()
	ups, downs, offs := 0, 0, 0
	for _, bb := range dev.batches {
		for _, ev := range bb {
			if ev.Kind == clap.EventMIDI && ev.MIDI[0] == 0xB0 && ev.MIDI[1] == 64 {
				if ev.MIDI[2] >= 64 {
					downs++
				} else {
					ups++
				}
			}
			if ev.Kind == clap.EventMIDI && ev.MIDI[0] == 0x80 && ev.MIDI[1] == 60 {
				offs++
			}
		}
	}
	dev.mu.Unlock()
	if downs != 1 || ups != 1 || offs != 1 {
		t.Errorf("device: pedal downs=%d ups=%d note-offs(60)=%d, want 1/1/1 (pedal-up retried after the rejected block)", downs, ups, offs)
	}
}

// Finding 5: CarryStats is one consistent snapshot. Each drained block
// applies one release-all to an idle carry, so Panics and Recoveries
// each rise by exactly one in the same Process call; a concurrent
// reader must never observe them unequal.
func TestCIC27hCarryStatsConsistentSnapshot(t *testing.T) {
	dev := &cic27FakeDevice{}
	lp := cic27bNewPipeline(t, dev, CLAPModeInstrument, 64, 64)
	outL, outR := make([]float32, 64), make([]float32, 64)
	var stop atomic.Bool
	var torn atomic.Uint64
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for !stop.Load() {
			s := lp.CarryStats()
			if s.Panics != s.Recoveries {
				torn.Add(1)
				return
			}
		}
	}()
	for i := 0; i < 3000; i++ {
		if torn.Load() > 0 {
			break
		}
		lp.RequestReleaseAll()
		lp.Process(nil, nil, nil, outL, outR, nil, nil)
		cic27WaitPipeline(t, lp)
	}
	stop.Store(true)
	wg.Wait()
	if torn.Load() > 0 {
		st := lp.CarryStats()
		t.Fatalf("CarryStats mixed two blocks (Panics=%d Recoveries=%d at end, torn reads=%d)", st.Panics, st.Recoveries, torn.Load())
	}
}

// Finding 6: the bypass window between renderCLAPSlots reading the
// flag and drainNotesTapped taking noteMu. Bypass is turned off and a
// note-on accepted in that window; the drain must filter with the
// bypass value read under noteMu, or the accepted (delivered) attack
// is dropped uncounted and its later release orphans.
func TestCIC27hBypassFlipDuringDrainKeepsAttack(t *testing.T) {
	p, b, e, fake := cic27gBridgePlayer(t)
	e.bypass.Store(true)
	entries := b.snap.Load().entries
	// Hold noteMu: the render goroutine reads bypass (true), then
	// blocks acquiring noteMu inside drainNotesTapped. Wait until its
	// stack shows the drain, so the stale read has provably happened.
	e.noteMu.Lock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.renderCLAPSlots(blockFrames, entries)
	}()
	buf := make([]byte, 1<<20)
	deadline := time.Now().Add(5 * time.Second)
	for {
		n := runtime.Stack(buf, true)
		if strings.Contains(string(buf[:n]), "drainNotesTapped") {
			break
		}
		if time.Now().After(deadline) {
			e.noteMu.Unlock()
			t.Fatal("render goroutine never reached drainNotesTapped")
		}
		runtime.Gosched()
	}
	// Bypass off plus an accepted attack, exactly as SetBypass(false)
	// followed by QueueNote(on) would do it under noteMu (the test
	// already holds the lock, so the queueing is spelled out here).
	e.bypass.Store(false)
	if e.active == nil {
		e.active = make(map[clapNoteKey]*clapActiveNote)
	}
	e.liveNotes = append(e.liveNotes, cic27gOn(60, 61))
	e.active[clapNoteKey{id: 61, note: 60}] = &clapActiveNote{note: 60, id: 61}
	e.noteMu.Unlock()
	<-done
	if !cic22HasEvent(fake.recorded(), 0x90, 60, 61) {
		t.Fatalf("attack accepted after bypass off never reached the device (recorded %v)", fake.recorded())
	}
	if !b.QueueNote("bass", 60, 0, false, 61) {
		t.Fatal("note-off refused")
	}
	p.renderCLAPSlots(blockFrames, entries)
	var seq []string
	for _, ev := range fake.recorded() {
		if ev.Kind == clap.EventMIDI && ev.MIDI[1] == 60 && ev.ID == 61 {
			if ev.MIDI[0] == 0x90 {
				seq = append(seq, "on")
			} else {
				seq = append(seq, "off")
			}
		}
	}
	if len(seq) != 2 || seq[0] != "on" || seq[1] != "off" {
		t.Errorf("device sequence = %v, want [on off]", seq)
	}
}
