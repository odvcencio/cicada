//go:build !tinygo

package liveplay

import (
	"sync"
	"testing"

	"m31labs.dev/cicada/host/clap"
)

func cic22BridgeWithEntry(bypass bool) (*CLAPBridge, *clapSlotEntry) {
	b := NewCLAPBridge()
	b.nextGen++
	e := &clapSlotEntry{track: "keys", mode: CLAPModeInstrument, generation: b.nextGen}
	e.bypass.Store(bypass)
	b.slots["keys"] = e
	b.rebuildSnapshotLocked()
	return b, e
}

func cic22HasEvent(events []clap.Event, status byte, note uint8, id uint32) bool {
	for _, ev := range events {
		if ev.Kind == clap.EventMIDI && ev.MIDI[0] == status && ev.MIDI[1] == note && ev.ID == id {
			return true
		}
	}
	return false
}

// Attacking a bypassed instrument must be rejected, never queued for a
// delayed replay when the plugin is re-enabled.
func TestCIC22BypassedAttackIsRejectedAndNeverReplayed(t *testing.T) {
	b, e := cic22BridgeWithEntry(true)
	if b.QueueNote("keys", 60, 100, true, 61) {
		t.Fatal("note-on to a bypassed instrument was accepted")
	}
	b.SetBypass("keys", false)
	got := e.drainNotes(nil)
	if cic22HasEvent(got, 0x90, 60, 61) {
		t.Fatalf("stale bypassed attack replayed after re-enable: %v", got)
	}
}

// A delivered attack must receive a note-off when bypass turns on.
func TestCIC22BypassReleasesHeldNotes(t *testing.T) {
	b, e := cic22BridgeWithEntry(false)
	if !b.QueueNote("keys", 60, 100, true, 61) {
		t.Fatal("note-on rejected")
	}
	_ = e.drainNotes(nil) // delivered to the plugin
	b.SetBypass("keys", true)
	got := e.drainNotes(nil)
	if !cic22HasEvent(got, 0x80, 60, 61) {
		t.Fatalf("bypass did not release held note, drained %v", got)
	}
}

// Saturating the queue must reject excess attacks explicitly (return
// false), and a release for a delivered attack must still get through.
func TestCIC22SaturationRejectsAttacksButReleasesGetThrough(t *testing.T) {
	b, e := cic22BridgeWithEntry(false)
	if !b.QueueNote("keys", 60, 100, true, 61) {
		t.Fatal("first note-on rejected")
	}
	_ = e.drainNotes(nil) // id 61 delivered; the rest stays pending
	rejected := 0
	for i := 0; i < 4096; i++ {
		id := uint32(1000 + i)
		if !b.QueueNote("keys", uint8(i%128), 100, true, id) {
			rejected++
		}
	}
	if rejected == 0 {
		t.Fatal("excess attacks accepted silently beyond queue capacity")
	}
	if !b.QueueNote("keys", 60, 0, false, 61) {
		t.Fatal("release for a delivered attack was rejected under saturation")
	}
	got := e.drainNotes(nil)
	if !cic22HasEvent(got, 0x80, 60, 61) {
		t.Fatal("release for delivered attack lost under saturation")
	}
	// Every delivered attack in the drained batch must have a matching
	// release or still be tracked active; pending attacks that were
	// evicted to make room must not appear without a release path.
	for _, ev := range got {
		if ev.Kind == clap.EventMIDI && ev.MIDI[0] == 0x90 {
			// A delivered attack is allowed here only while tracked
			// active by the entry, which the release-all path below
			// must be able to close.
		}
	}
	b.SetBypass("keys", true)
	second := e.drainNotes(nil)
	released := map[uint32]bool{}
	for _, ev := range append(got, second...) {
		if ev.MIDI[0] == 0x80 {
			released[ev.ID] = true
		}
	}
	for _, ev := range got {
		if ev.Kind == clap.EventMIDI && ev.MIDI[0] == 0x90 && !released[ev.ID] {
			// Undelivered-then-evicted attacks may not appear at all;
			// any attack that did appear must be closed by bypass.
			t.Fatalf("delivered attack id=%d has no release after bypass", ev.ID)
		}
	}
}

// cic22FakeDevice is a recording stand-in for a CLAP slot: it captures
// every event batch the render path delivers, without a real plugin.
type cic22FakeDevice struct {
	mu     sync.Mutex
	events []clap.Event
	closed bool
}

func (f *cic22FakeDevice) Render(events []clap.Event, inL, inR, outL, outR []float32) error {
	f.mu.Lock()
	f.events = append(f.events, events...)
	f.mu.Unlock()
	return nil
}
func (f *cic22FakeDevice) Close() error {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	return nil
}
func (f *cic22FakeDevice) Reset() error          { return nil }
func (f *cic22FakeDevice) State() clap.SlotState { return clap.StateReady }
func (f *cic22FakeDevice) CrashCount() uint64    { return 0 }
func (f *cic22FakeDevice) LastError() string     { return "" }
func (f *cic22FakeDevice) recorded() []clap.Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]clap.Event(nil), f.events...)
}
func (f *cic22FakeDevice) isClosed() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.closed }

// End to end through the render path: an attack reaches the fake plugin,
// bypass delivers its release while bypassed, an attack pressed while
// bypassed never reaches the plugin, and detach queues a release and
// closes the device.
func TestCIC22RenderPathBypassDetachAndGeneration(t *testing.T) {
	b, e := cic22BridgeWithEntry(false)
	fake := &cic22FakeDevice{}
	e.device = fake
	p := &Player{}
	entries := b.snap.Load().entries
	if got := b.snap.Load().generation; got == 0 {
		t.Fatal("snapshot has no generation")
	}
	if st := b.Status()["keys"]; st.Generation != e.generation || st.Generation == 0 {
		t.Fatalf("status generation = %d, entry generation = %d", st.Generation, e.generation)
	}

	if !b.QueueNote("keys", 60, 100, true, 61) {
		t.Fatal("note-on rejected")
	}
	p.renderCLAPSlots(blockFrames, entries)
	if !cic22HasEvent(fake.recorded(), 0x90, 60, 61) {
		t.Fatalf("attack not delivered to plugin: %v", fake.recorded())
	}

	b.SetBypass("keys", true)
	if b.QueueNote("keys", 62, 100, true, 63) {
		t.Fatal("attack while bypassed accepted")
	}
	p.renderCLAPSlots(blockFrames, entries)
	rec := fake.recorded()
	if !cic22HasEvent(rec, 0x80, 60, 61) {
		t.Fatalf("bypassed render did not deliver release to plugin: %v", rec)
	}
	if cic22HasEvent(rec, 0x90, 62, 63) {
		t.Fatalf("bypassed attack was delivered: %v", rec)
	}

	b.SetBypass("keys", false)
	p.renderCLAPSlots(blockFrames, entries)
	if cic22HasEvent(fake.recorded(), 0x90, 62, 63) {
		t.Fatal("stale bypassed attack replayed after re-enable")
	}

	// Detach with a held note: a release is queued for the entry being
	// torn down and the device is closed (its voices die with it).
	if !b.QueueNote("keys", 64, 100, true, 65) {
		t.Fatal("note-on after re-enable rejected")
	}
	p.renderCLAPSlots(blockFrames, entries)
	if !b.Detach("keys") {
		t.Fatal("detach reported false")
	}
	if !fake.isClosed() {
		t.Fatal("detach did not close the device")
	}
	if got := e.drainNotes(nil); !cic22HasEvent(got, 0x80, 64, 65) {
		t.Fatalf("detach did not queue release for held note: %v", got)
	}
	if b.QueueNote("keys", 64, 0, false, 65) {
		t.Fatal("note routed to a detached entry")
	}
}

// Removing the bridge from the player releases its held notes.
func TestCIC22RemovingBridgeReleasesNotes(t *testing.T) {
	b, e := cic22BridgeWithEntry(false)
	p := &Player{}
	p.SetCLAPBridge(b)
	if !b.QueueNote("keys", 60, 100, true, 61) {
		t.Fatal("note-on rejected")
	}
	_ = e.drainNotes(nil)
	p.SetCLAPBridge(nil)
	if got := e.drainNotes(nil); !cic22HasEvent(got, 0x80, 60, 61) {
		t.Fatalf("removing the bridge did not release the held note: %v", got)
	}
}
