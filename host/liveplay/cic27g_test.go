//go:build !tinygo

package liveplay

import (
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	"m31labs.dev/cicada/host/clap"
)

func cic27gOn(note uint8, id uint32) clap.Event {
	return clap.Event{Kind: clap.EventMIDI, ID: id, MIDI: [3]byte{0x90, note, 100}}
}

func cic27gOff(note uint8, id uint32) clap.Event {
	return clap.Event{Kind: clap.EventMIDI, ID: id, MIDI: [3]byte{0x80, note, 0}}
}

func cic27gBridgePlayer(t *testing.T) (*Player, *CLAPBridge, *clapSlotEntry, *cic22FakeDevice) {
	t.Helper()
	b, e := cic22BridgeWithEntry(false)
	e.track = "bass"
	b.slots["bass"] = e
	delete(b.slots, "keys")
	b.rebuildSnapshotLocked()
	fake := &cic22FakeDevice{}
	e.device = fake
	e.liveNotes = make([]clap.Event, 0, clapNoteQueueCap+clapTapReleaseReserve)
	p, err := New(meterScore(t, "cic27g", -6), 48_000)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPlayer(t, p)
	t.Cleanup(p.Close)
	p.SetCLAPBridge(b)
	return p, b, e, fake
}

// Finding 1: every control request kind must keep the applying block's
// attacks (recovery is drained before the block is ingested).
func TestCIC27gControlRequestKeepsBlockAttacks(t *testing.T) {
	for _, kind := range []string{"releaseall", "advance", "reset"} {
		t.Run(kind, func(t *testing.T) {
			dev := &cic27FakeDevice{}
			lp := cic27bNewPipeline(t, dev, CLAPModeInstrument, 64, 64)
			outL, outR := make([]float32, 64), make([]float32, 64)
			lp.Process(nil, nil, nil, outL, outR, nil, nil)
			cic27WaitPipeline(t, lp)
			switch kind {
			case "releaseall":
				lp.RequestReleaseAll()
			case "advance":
				lp.AdvanceGeneration()
			case "reset":
				if err := lp.Reset(); err != nil {
					t.Fatal(err)
				}
			}
			lp.Process([]clap.Event{cic27gOn(60, 61)}, nil, nil, outL, outR, nil, nil)
			for i := 0; i < 4; i++ {
				lp.Process(nil, nil, nil, outL, outR, nil, nil)
				cic27WaitPipeline(t, lp)
			}
			if got := cic27fCountEvent(dev, 0x90, 60, 61); got != 1 {
				t.Fatalf("note-on right after %s reached device %d times, want 1 (carry %+v)", kind, got, lp.CarryStats())
			}
			// The attack is admitted, so a later release-all closes it.
			lp.RequestReleaseAll()
			cic27fDrainPipeline(t, lp, outL, outR)
		})
	}
}

// Finding 1 (sounding case): a release-all due releases precede the block,
// and the block's attack still plays.
func TestCIC27gControlRequestWithSoundingNote(t *testing.T) {
	dev := &cic27FakeDevice{}
	lp := cic27bNewPipeline(t, dev, CLAPModeInstrument, 64, 64)
	outL, outR := make([]float32, 64), make([]float32, 64)
	lp.Process([]clap.Event{cic27gOn(60, 61)}, nil, nil, outL, outR, nil, nil)
	cic27WaitPipeline(t, lp)
	lp.RequestReleaseAll()
	lp.Process([]clap.Event{cic27gOn(62, 63)}, nil, nil, outL, outR, nil, nil)
	for i := 0; i < 4; i++ {
		lp.Process(nil, nil, nil, outL, outR, nil, nil)
		cic27WaitPipeline(t, lp)
	}
	if got := cic27fCountEvent(dev, 0x80, 60, 61); got != 1 {
		t.Fatalf("release of sounding note = %d, want 1", got)
	}
	if got := cic27fCountEvent(dev, 0x90, 62, 63); got != 1 {
		t.Fatalf("new attack in release-all block = %d, want 1", got)
	}
}

// Finding 2: a chord's panic releases are all-or-nothing per NoteID.
func TestCIC27gBridgePanicPartialChordExactlyOnce(t *testing.T) {
	p, b, e, fake := cic27gBridgePlayer(t)
	for i := 0; i < cap(e.liveNotes)-1; i++ {
		e.liveNotes = append(e.liveNotes, cic27gOff(uint8(i%128), uint32(9000+i)))
	}
	p.clap.activeNotes[0] = map[int64][]uint8{77: {64, 67}}
	p.noteEpoch.Add(1)
	p.queueLiveNotes()
	if len(p.clap.activeNotes[0]) != 1 {
		t.Fatalf("chord ownership = %v, want whole chord retained after partial panic", p.clap.activeNotes[0])
	}
	entries := b.snap.Load().entries
	for i := 0; i < 4; i++ {
		p.renderCLAPSlots(blockFrames, entries)
	}
	c := map[uint32]int{}
	for _, ev := range fake.recorded() {
		if ev.Kind == clap.EventMIDI && ev.MIDI[0] == 0x80 && (ev.MIDI[1] == 64 || ev.MIDI[1] == 67) {
			c[ev.ID]++
		}
	}
	if c[77<<2|0] != 1 || c[77<<2|1] != 1 {
		t.Fatalf("chord releases not exactly once: %v", c)
	}
}

// Finding 3: no dedupe merging two owners sharing one wire identity.
func TestCIC27gPanicSameIdentityLiveAndTappedEachReleased(t *testing.T) {
	p, b, e, fake := cic27gBridgePlayer(t)
	e.active = map[clapNoteKey]*clapActiveNote{{id: 61, note: 60}: {note: 60, id: 61, delivered: true}}
	p.clap.activeNotes[0] = map[int64][]uint8{61: {60}}
	p.noteEpoch.Add(1)
	p.queueLiveNotes()
	entries := b.snap.Load().entries
	for i := 0; i < 3; i++ {
		p.renderCLAPSlots(blockFrames, entries)
	}
	n := 0
	for _, ev := range fake.recorded() {
		if ev.Kind == clap.EventMIDI && ev.MIDI[0] == 0x80 && ev.MIDI[1] == 60 && ev.ID == 61 {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("two owned attacks with identity (61,60): releases delivered=%d, want 2", n)
	}
}

// Finding 4: panic release order is deterministic (sorted), for delivered
// and tapped notes alike.
func TestCIC27gBridgePanicOrderDeterministic(t *testing.T) {
	// Delivered: releaseAllCLAPNotesForPanic order across constructions.
	var first []clap.Event
	for run := 0; run < 6; run++ {
		_, e := cic22BridgeWithEntry(false)
		e.liveNotes = make([]clap.Event, 0, clapNoteQueueCap+clapTapReleaseReserve)
		e.active = map[clapNoteKey]*clapActiveNote{}
		for i := 0; i < 40; i++ {
			e.active[clapNoteKey{id: uint32(100 + i), note: uint8(30 + i)}] = &clapActiveNote{note: uint8(30 + i), id: uint32(100 + i), delivered: true}
		}
		p := &Player{}
		bb := NewCLAPBridge()
		bb.slots["keys"] = e
		bb.rebuildSnapshotLocked()
		p.clap.bridge.Store(bb)
		p.releaseAllCLAPNotesForPanic()
		got := append([]clap.Event(nil), e.liveNotes...)
		if run == 0 {
			first = got
			continue
		}
		if len(got) != len(first) {
			t.Fatalf("run %d: %d releases, want %d", run, len(got), len(first))
		}
		for i := range got {
			if got[i] != first[i] {
				t.Fatalf("run %d differs at %d: %+v vs %+v", run, i, got[i], first[i])
			}
		}
	}
	// Sorted by (id, note).
	for i := 1; i < len(first); i++ {
		if first[i-1].ID > first[i].ID {
			t.Fatalf("delivered panic releases not sorted: %+v then %+v", first[i-1], first[i])
		}
	}
	// Tapped: flush order is ascending NoteID.
	p := &Player{}
	e := &clapSlotEntry{liveNotes: make([]clap.Event, 0, clapNoteQueueCap+clapTapReleaseReserve)}
	p.clap.activeNotes[0] = map[int64][]uint8{}
	for i := 0; i < 40; i++ {
		p.clap.activeNotes[0][int64(1000-i)] = []uint8{uint8(30 + i)}
	}
	if !p.flushPanicTapReleases(e, 0) {
		t.Fatal("tapped flush failed into empty queue")
	}
	for i := 1; i < len(e.liveNotes); i++ {
		if e.liveNotes[i-1].ID >= e.liveNotes[i].ID {
			t.Fatalf("tapped panic releases not sorted ascending at %d: %d then %d", i, e.liveNotes[i-1].ID, e.liveNotes[i].ID)
		}
	}
}

// Finding 4 (resume): deferred releases resume in sorted order.
func TestCIC27gBridgeResumeOrderSorted(t *testing.T) {
	_, e := cic22BridgeWithEntry(false)
	e.liveNotes = make([]clap.Event, 0, 16)
	for i := 0; i < 4; i++ {
		e.liveNotes = append(e.liveNotes, cic27gOff(uint8(50+i), uint32(500+i)))
	}
	e.active = map[clapNoteKey]*clapActiveNote{}
	for i := 0; i < 10; i++ {
		e.active[clapNoteKey{id: uint32(200 - i), note: uint8(40 + i)}] = &clapActiveNote{note: uint8(40 + i), id: uint32(200 - i), delivered: true}
	}
	e.noteMu.Lock()
	for k, a := range e.active {
		a.releasePending = true
		_ = k
	}
	e.panicPending.Store(true)
	e.noteMu.Unlock()
	_ = e.drainNotes(nil) // frees queue, resumes into it
	got := e.drainNotes(nil)
	if len(got) != 10 {
		t.Fatalf("resumed releases = %d, want 10 (%v)", len(got), got)
	}
	for i := 1; i < len(got); i++ {
		if got[i-1].ID >= got[i].ID {
			t.Fatalf("resume order not ascending at %d: %d then %d", i, got[i-1].ID, got[i].ID)
		}
	}
}

// Finding 5a: transferred releases precede any attack queued on the new
// entry after it is published.
func TestCIC27gAttachSameSlotReleasesFirst(t *testing.T) {
	runtime.GOMAXPROCS(4)
	slot := &clap.Slot{}
	for iter := 0; iter < 500; iter++ {
		b := NewCLAPBridge()
		prev := &clapSlotEntry{track: "keys", mode: CLAPModeInstrument, slot: slot, device: &cic22FakeDevice{}}
		prev.liveNotes = make([]clap.Event, 0, clapNoteQueueCap+clapTapReleaseReserve)
		prev.active = map[clapNoteKey]*clapActiveNote{{id: 61, note: 60}: {note: 60, id: 61, delivered: true}}
		for i := 0; i < 200; i++ {
			prev.active[clapNoteKey{id: uint32(200 + i), note: uint8(i % 128)}] = &clapActiveNote{note: uint8(i % 128), id: uint32(200 + i), delivered: true}
		}
		b.nextGen++
		prev.generation = b.nextGen
		b.slots["keys"] = prev
		b.rebuildSnapshotLocked()
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				s := b.snap.Load()
				if len(s.entries) == 1 && s.entries[0] != prev {
					s.entries[0].queueNote(60, 100, true, 61)
					return
				}
				runtime.Gosched()
			}
		}()
		_ = b.Attach(CLAPSlotSpec{Track: "keys", Mode: CLAPModeInstrument, Slot: slot})
		wg.Wait()
		entry := b.slots["keys"]
		entry.noteMu.Lock()
		atk, rel := -1, -1
		for i, ev := range entry.liveNotes {
			if ev.MIDI[1] == 60 && ev.ID == 61 {
				if ev.MIDI[0] == 0x90 && atk < 0 {
					atk = i
				}
				if ev.MIDI[0] == 0x80 && rel < 0 {
					rel = i
				}
			}
		}
		entry.noteMu.Unlock()
		if atk >= 0 && rel >= 0 && atk < rel {
			t.Fatalf("iter %d: new attack queued ahead of transferred release (atk=%d rel=%d)", iter, atk, rel)
		}
		if rel < 0 {
			t.Fatalf("iter %d: transferred release missing", iter)
		}
	}
}

// Finding 5b: same-slot Attach racing an old-snapshot drain (run -race).
func TestCIC27gAttachSameSlotRace(t *testing.T) {
	slot := &clap.Slot{}
	for iter := 0; iter < 50; iter++ {
		b := NewCLAPBridge()
		prev := &clapSlotEntry{track: "keys", mode: CLAPModeInstrument, slot: slot, device: &cic22FakeDevice{}}
		prev.liveNotes = make([]clap.Event, 0, 8)
		for i := 0; i < 8; i++ {
			prev.liveNotes = append(prev.liveNotes, cic27gOff(uint8(i), uint32(500+i)))
		}
		prev.active = map[clapNoteKey]*clapActiveNote{}
		for i := 0; i < 4; i++ {
			prev.active[clapNoteKey{id: uint32(61 + i), note: uint8(60 + i)}] = &clapActiveNote{note: uint8(60 + i), id: uint32(61 + i), delivered: true}
		}
		b.nextGen++
		prev.generation = b.nextGen
		b.slots["keys"] = prev
		b.rebuildSnapshotLocked()
		stop := make(chan struct{})
		done := make(chan struct{})
		go func() {
			defer close(done)
			var dst []clap.Event
			for {
				select {
				case <-stop:
					return
				default:
				}
				dst = prev.drainNotes(dst[:0])
			}
		}()
		_ = b.Attach(CLAPSlotSpec{Track: "keys", Mode: CLAPModeInstrument, Slot: slot})
		close(stop)
		<-done
	}
}

// Finding 6: CarryStats is safe from any goroutine (run -race).
func TestCIC27gCarryStatsConcurrentRead(t *testing.T) {
	dev := &cic27FakeDevice{}
	lp := cic27bNewPipeline(t, dev, CLAPModeInstrument, 64, 64)
	outL, outR := make([]float32, 64), make([]float32, 64)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = lp.CarryStats()
		}
	}()
	for i := 0; i < 200; i++ {
		lp.Process([]clap.Event{cic27gOn(60, 61), cic27gOff(60, 61)}, nil, nil, outL, outR, nil, nil)
	}
	close(stop)
	<-done
}

// Finding 7: forwarded (refused-index) params are not counted as dropped.
func TestCIC27gDroppedCarriedEventsIgnoresForwardedParams(t *testing.T) {
	dev := &cic27FakeDevice{}
	lp := cic27bNewPipeline(t, dev, CLAPModeInstrument, 64, 256)
	outL, outR := make([]float32, 64), make([]float32, 64)
	id := uint32(1)
	for blk := 0; blk < 20; blk++ {
		evs := make([]clap.Event, 250)
		for i := range evs {
			evs[i] = clap.Event{Kind: clap.EventParam, ID: id, Value: 1}
			id++
		}
		lp.Process(evs, nil, nil, outL, outR, nil, nil)
		cic27WaitPipeline(t, lp)
	}
	cic27fDrainPipeline(t, lp, outL, outR)
	dev.mu.Lock()
	got := 0
	for _, batch := range dev.batches {
		for _, ev := range batch {
			if ev.Kind == clap.EventParam {
				got++
			}
		}
	}
	dev.mu.Unlock()
	if got != 5000 {
		t.Fatalf("device received %d params, want 5000", got)
	}
	if d := lp.DroppedCarriedEvents(); d != 0 {
		t.Fatalf("DroppedCarriedEvents=%d, want 0 (all params forwarded; carry %+v)", d, lp.CarryStats())
	}
}

// Finding 8 (pipeline): a device error on a block holding a release must
// not lose that release while the device stays ready.
type cic27gErrDevice struct {
	cic27FakeDevice
	failNextRelease atomic.Bool
}

func (d *cic27gErrDevice) Render(events []clap.Event, inL, inR, outL, outR []float32) error {
	if d.failNextRelease.Load() {
		for _, ev := range events {
			if ev.Kind == clap.EventMIDI && ev.MIDI[0] == 0x80 {
				d.failNextRelease.Store(false)
				return errors.New("unknown or out-of-range parameter")
			}
		}
	}
	return d.cic27FakeDevice.Render(events, inL, inR, outL, outR)
}

func TestCIC27gDeviceErrorMidPublishKeepsRelease(t *testing.T) {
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
	lp.Process([]clap.Event{cic27gOff(60, 61), {Kind: clap.EventParam, ID: 999999, Value: 9}}, nil, nil, outL, outR, nil, nil)
	cic27WaitPipeline(t, lp)
	lp.RequestReleaseAll()
	cic27fDrainPipeline(t, lp, outL, outR)
	if got := cic27fCountEvent(&dev.cic27FakeDevice, 0x80, 60, 61); got != 1 {
		t.Fatalf("release after device error delivered %d times, want 1 (worker_errors=%d)", got, lp.Stats().WorkerErrors)
	}
}

// Finding 8 (bridge): a failed device render re-queues drained releases.
type cic27gBridgeErrDevice struct {
	cic22FakeDevice
	failNextRelease atomic.Bool
}

func (d *cic27gBridgeErrDevice) Render(events []clap.Event, inL, inR, outL, outR []float32) error {
	if d.failNextRelease.Load() {
		for _, ev := range events {
			if ev.Kind == clap.EventMIDI && ev.MIDI[0] == 0x80 {
				d.failNextRelease.Store(false)
				return errors.New("device rejected block")
			}
		}
	}
	return d.cic22FakeDevice.Render(events, inL, inR, outL, outR)
}

func TestCIC27gBridgeDeviceErrorRequeuesRelease(t *testing.T) {
	p, b, e, _ := cic27gBridgePlayer(t)
	dev := &cic27gBridgeErrDevice{}
	e.device = dev
	if !b.QueueNote("bass", 60, 100, true, 61) {
		t.Fatal("note-on rejected")
	}
	_ = e.drainNotes(nil) // delivered
	if !b.QueueNote("bass", 60, 0, false, 61) {
		t.Fatal("note-off rejected")
	}
	dev.failNextRelease.Store(true)
	entries := b.snap.Load().entries
	p.renderCLAPSlots(blockFrames, entries) // device rejects the release block
	p.renderCLAPSlots(blockFrames, entries) // retry must deliver it
	n := 0
	for _, ev := range dev.recorded() {
		if ev.Kind == clap.EventMIDI && ev.MIDI[0] == 0x80 && ev.MIDI[1] == 60 && ev.ID == 61 {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("release after bridge device error delivered %d times, want 1", n)
	}
}
