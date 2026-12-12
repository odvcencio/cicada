//go:build !tinygo

package clap

import (
	"errors"
	"fmt"
	"math/rand"
	"runtime"
	"sort"
	"testing"
	"time"
)

// ---- helpers -----------------------------------------------------------

func carryAttack(id uint32, key byte, ch byte) Event {
	return Event{Kind: EventMIDI, ID: id, MIDI: [3]byte{0x90 | ch, key, 100}}
}
func carryRelease(id uint32, key byte, ch byte, velZero bool) Event {
	if velZero {
		return Event{Kind: EventMIDI, ID: id, MIDI: [3]byte{0x90 | ch, key, 0}}
	}
	return Event{Kind: EventMIDI, ID: id, MIDI: [3]byte{0x80 | ch, key, 0}}
}
func carryParam(id uint32, v float64) Event { return Event{Kind: EventParam, ID: id, Value: v} }

type carryHarness struct {
	c         *Carry
	sink      []Event
	width     int
	published []Event
	// workerPublished is published with each request stable-sorted by
	// (clamped offset, arrival), mirroring worker.c, and lastWorker is
	// the most recent block's worker-ordered batch.
	workerPublished []Event
	lastWorker      []Event
}

func newCarryHarness(cfg CarryConfig, width int) *carryHarness {
	if width <= 0 {
		width = 16
	}
	return &carryHarness{c: NewCarry(cfg), sink: make([]Event, width), width: width}
}

// cic27WorkerOrder stable-sorts one request by clamped offset, as the
// worker does (compare_compiled_event on (time, seq)).
func cic27WorkerOrder(evs []Event, frames int) []Event {
	out := append([]Event(nil), evs...)
	if frames <= 0 {
		frames = 1
	}
	sort.SliceStable(out, func(a, b int) bool {
		oa, ob := int(out[a].FrameOffset), int(out[b].FrameOffset)
		if oa >= frames {
			oa = frames - 1
		}
		if ob >= frames {
			ob = frames - 1
		}
		return oa < ob
	})
	return out
}

// block feeds one callback block; gateOpen says a worker slot is available.
func (h *carryHarness) block(events []Event, frames int, gateOpen bool) {
	h.c.BeginBlock()
	h.c.Ingest(events, frames)
	h.lastWorker = nil
	if gateOpen {
		n := h.c.DrainInto(h.sink)
		h.published = append(h.published, h.sink[:n]...)
		h.lastWorker = cic27WorkerOrder(h.sink[:n], frames)
		h.workerPublished = append(h.workerPublished, h.lastWorker...)
	}
}

// drainUntilIdle feeds empty open blocks until recover+ FIFO drain.
func (h *carryHarness) drainUntilIdle(t *testing.T, maxBlocks int) {
	t.Helper()
	for i := 0; i < maxBlocks; i++ {
		if h.c.idle() {
			return
		}
		h.block(nil, 64, true)
	}
	if !h.c.idle() {
		t.Fatalf("carry not idle after %d blocks: mode=%v fifo=%d due=%d dirty=%d",
			maxBlocks, h.c.mode, h.c.fifoCount, h.c.dueCount(), h.c.dirtyCount)
	}
}

func (h *carryHarness) countMIDI(statusHi byte, key byte, id uint32) int {
	n := 0
	for _, ev := range h.published {
		if ev.Kind == EventMIDI && ev.MIDI[0]&0xf0 == statusHi && ev.MIDI[1] == key && ev.ID == id {
			n++
		}
	}
	return n
}

// identity mirrors the carry's wire identity (CLAPNotes mapping applied by
// virtue of tests using CLAPNotes=false unless stated).
func carryWireID(clapNotes bool, id uint32, key byte) uint32 {
	if !clapNotes {
		return 0
	}
	if id == 0 {
		return uint32(key) + 1
	}
	return id
}

// assertConservation checks records accounting + dirty queue invariant.
func (h *carryHarness) assertConservation(t *testing.T) {
	t.Helper()
	free, down, due := 0, 0, 0
	for i := range h.c.records {
		switch h.c.records[i].state {
		case recFree:
			free++
		case recDown:
			down++
		case recDue:
			due++
		default:
			t.Fatalf("record %d bad state %d", i, h.c.records[i].state)
		}
	}
	if free+down+due != len(h.c.records) {
		t.Fatalf("record accounting free=%d down=%d due=%d cap=%d", free, down, due, len(h.c.records))
	}
	if down != h.c.downCount() || due != h.c.dueCount() {
		t.Fatalf("linked counts down=%d due=%d != scan %d/%d", h.c.downCount(), h.c.dueCount(), down, due)
	}
	// dirty queue: exactly the dirty bits.
	bits := 0
	for _, b := range h.c.dirtyBits {
		if b {
			bits++
		}
	}
	if bits != h.c.dirtyCount {
		t.Fatalf("dirty bits %d != queue %d", bits, h.c.dirtyCount)
	}
	if h.c.fifoCount > len(h.c.fifo) {
		t.Fatalf("fifo %d > cap %d", h.c.fifoCount, len(h.c.fifo))
	}
	// Identity lists must contain exactly the down records, each once,
	// under its own identity; the due chain exactly the due records;
	// the free stack each free record exactly once.
	seenDown := make([]bool, len(h.c.records))
	for b := range h.c.noteBuckets {
		for n := h.c.noteBuckets[b]; n >= 0; n = h.c.identityNodes[n].next {
			node := &h.c.identityNodes[n]
			for rec := node.headRec; rec >= 0; rec = h.c.records[rec].nextDown {
				if h.c.records[rec].state != recDown {
					t.Fatalf("identity list holds non-down record %d state=%d", rec, h.c.records[rec].state)
				}
				if h.c.records[rec].ident != node.key {
					t.Fatalf("record %d ident=%x under node key=%x", rec, h.c.records[rec].ident, node.key)
				}
				if seenDown[rec] {
					t.Fatalf("record %d in two identity lists", rec)
				}
				seenDown[rec] = true
			}
		}
	}
	for i := range h.c.records {
		if h.c.records[i].state == recDown && !seenDown[i] {
			t.Fatalf("down record %d missing from identity lists (ident=%x)", i, h.c.records[i].ident)
		}
	}
	seenDue := make([]bool, len(h.c.records))
	for rec := h.c.dueHead; rec >= 0; rec = h.c.records[rec].nextDue {
		if h.c.records[rec].state != recDue {
			t.Fatalf("due chain holds non-due record %d state=%d", rec, h.c.records[rec].state)
		}
		if seenDue[rec] {
			t.Fatalf("record %d twice in due chain", rec)
		}
		seenDue[rec] = true
	}
	for i := range h.c.records {
		if h.c.records[i].state == recDue && !seenDue[i] {
			t.Fatalf("due record %d missing from due chain", i)
		}
	}
	seenFree := make([]bool, len(h.c.records))
	for _, rec := range h.c.freeStack {
		if seenFree[rec] {
			t.Fatalf("record %d twice in free stack", rec)
		}
		seenFree[rec] = true
	}
}

// ---- permanent regression seeds ---------------------------------------

func TestCarryOnOnOffOffNeverSubmitted(t *testing.T) {
	h := newCarryHarness(CarryConfig{OrderedCapacity: 2, VoiceCapacity: 8}, 16)
	on := carryAttack(1, 60, 0)
	off := carryRelease(1, 60, 0, false)
	h.block([]Event{on, on}, 64, false)
	h.block([]Event{off, off}, 64, false)
	h.drainUntilIdle(t, 20)
	if len(h.published) != 0 {
		t.Fatalf("never-submitted on/on/off/off published %+v, want nothing", h.published)
	}
	h.assertConservation(t)
}

func TestCarryOnOnOffOffBothSubmitted(t *testing.T) {
	h := newCarryHarness(CarryConfig{OrderedCapacity: 64, VoiceCapacity: 8}, 16)
	on := carryAttack(1, 60, 0)
	off := carryRelease(1, 60, 0, true) // velocity-zero encoding
	h.block([]Event{on, on}, 64, true)
	if got := h.countMIDI(0x90, 60, 1); got != 2 {
		t.Fatalf("published attacks=%d want 2", got)
	}
	h.block([]Event{off, off}, 64, true)
	vel0 := 0
	for _, ev := range h.published {
		if ev.Kind == EventMIDI && ev.MIDI[0]&0xf0 == 0x90 && ev.MIDI[2] == 0 && ev.MIDI[1] == 60 {
			vel0++
		}
	}
	if vel0 != 2 {
		t.Fatalf("published vel0 releases=%d want 2", vel0)
	}
	h.assertConservation(t)
	if h.c.downCount() != 0 {
		t.Fatalf("down=%d want 0", h.c.downCount())
	}
}

func TestCarryPreStallAttackOnOffOff(t *testing.T) {
	h := newCarryHarness(CarryConfig{OrderedCapacity: 4, VoiceCapacity: 8}, 16)
	h.block([]Event{carryAttack(1, 60, 0)}, 64, true) // pre-stall admitted
	h.block([]Event{carryAttack(2, 60, 0), carryRelease(1, 60, 0, false), carryRelease(1, 60, 0, false), carryParam(1, 1)}, 64, false)
	h.block([]Event{carryParam(2, 2)}, 64, false) // forces recovery walk of FIFO
	h.drainUntilIdle(t, 20)
	if got := h.countMIDI(0x80, 60, 1); got != 1 {
		t.Fatalf("releases for pre-stall attack=%d want exactly 1 (published=%+v)", got, h.published)
	}
	if got := h.countMIDI(0x90, 60, 2); got != 0 {
		t.Fatalf("never-submitted attack published %d times", got)
	}
	h.assertConservation(t)
}

func TestCarryDistinctParamsFullCatalogParam5(t *testing.T) {
	ids := make([]uint32, 4096)
	for i := range ids {
		ids[i] = uint32(i + 1)
	}
	h := newCarryHarness(CarryConfig{ParamIDs: ids, OrderedCapacity: 64, VoiceCapacity: 8}, 64)
	// Fill FIFO then force recovery, then change param 5 while table full.
	h.block([]Event{carryParam(5, 0.1)}, 64, false)
	for i := 0; i < 70; i++ {
		h.block([]Event{carryParam(uint32(1000+i), float64(i))}, 64, false)
	}
	h.block([]Event{carryParam(5, 0.9)}, 64, false)
	h.block([]Event{carryParam(999999, 1)}, 64, false) // unknown, table full
	h.drainUntilIdle(t, 30)
	last5, found := -1.0, false
	for _, ev := range h.published {
		if ev.Kind == EventParam && ev.ID == 5 {
			last5, found = ev.Value, true
		}
	}
	if !found || last5 != 0.9 {
		t.Fatalf("param5 final=%v found=%v want 0.9", last5, found)
	}
	for _, ev := range h.published {
		if ev.Kind == EventParam && ev.ID == 999999 {
			t.Fatal("unknown param beyond full catalog published from recovery")
		}
	}
	h.assertConservation(t)
}

func TestCarryVoiceExhaustionDeclinesBeforePublication(t *testing.T) {
	h := newCarryHarness(CarryConfig{OrderedCapacity: 64, VoiceCapacity: 2}, 16)
	h.block([]Event{carryAttack(1, 60, 0), carryAttack(2, 61, 0)}, 64, true)
	h.block([]Event{carryAttack(3, 62, 0)}, 64, true) // must be declined, never published
	if got := h.countMIDI(0x90, 62, 3); got != 0 {
		t.Fatalf("third attack published despite voice exhaustion")
	}
	if st := h.c.Stats(); st.DeclinedAttacks == 0 {
		t.Fatalf("declined attacks not counted: %+v", st)
	}
	h.c.ReleaseAll()
	h.drainUntilIdle(t, 20)
	if h.countMIDI(0x80, 60, 1) != 1 || h.countMIDI(0x80, 61, 2) != 1 {
		t.Fatalf("release-all after exhaustion: published=%+v", h.published)
	}
	h.assertConservation(t)
}

func TestCarrySecondStallHalfwayThroughRecovery(t *testing.T) {
	h := newCarryHarness(CarryConfig{OrderedCapacity: 4, VoiceCapacity: 8}, 2)
	h.block([]Event{carryAttack(1, 60, 0), carryAttack(2, 61, 0)}, 64, true)
	// Stall + overflow into recovery.
	for i := 0; i < 6; i++ {
		h.block([]Event{carryParam(uint32(i+1), float64(i))}, 64, false)
	}
	h.block([]Event{carryRelease(1, 60, 0, false)}, 64, false)
	// Open briefly: drain only part (width 2).
	h.block(nil, 64, true)
	if h.c.idle() {
		t.Fatal("recovery drained unexpectedly fast with width 2")
	}
	// Second stall: new attack suppressed, orphan release dropped.
	h.block([]Event{carryAttack(9, 62, 0), carryRelease(9, 62, 0, false)}, 64, false)
	h.c.ReleaseAll()
	h.drainUntilIdle(t, 40)
	if got := h.countMIDI(0x90, 62, 9); got != 0 {
		t.Fatalf("attack during second stall published %d times", got)
	}
	if got := h.countMIDI(0x80, 62, 9); got != 0 {
		t.Fatalf("orphan release during recovery published %d times", got)
	}
	if h.countMIDI(0x80, 60, 1) != 1 || h.countMIDI(0x80, 61, 2) != 1 {
		t.Fatalf("each admitted attack must get exactly one release: %+v", h.published)
	}
	h.assertConservation(t)
}

func TestCarryPanicReleaseAllAtVoiceLimit(t *testing.T) {
	h := newCarryHarness(CarryConfig{OrderedCapacity: 256, VoiceCapacity: 128}, 256)
	var evs []Event
	for i := 0; i < 128; i++ {
		evs = append(evs, carryAttack(uint32(i+1), byte(i%128), byte(i%4)))
	}
	h.block(evs, 64, true)
	if h.c.downCount() != 128 {
		t.Fatalf("down=%d want 128", h.c.downCount())
	}
	h.c.ReleaseAll()
	h.drainUntilIdle(t, 10)
	releases := 0
	for _, ev := range h.published {
		if ev.Kind == EventMIDI && ev.MIDI[0]&0xf0 == 0x80 {
			releases++
		}
	}
	if releases != 128 {
		t.Fatalf("panic releases=%d want 128", releases)
	}
	h.assertConservation(t)
}

func TestCarryResetDropsQueuedAttacks(t *testing.T) {
	h := newCarryHarness(CarryConfig{OrderedCapacity: 64, VoiceCapacity: 8}, 16)
	h.block([]Event{carryAttack(1, 60, 0)}, 64, true)
	h.block([]Event{carryAttack(2, 61, 0), carryParam(7, 1)}, 64, false)
	h.c.DropQueuedAttacks()
	h.drainUntilIdle(t, 10)
	if h.countMIDI(0x90, 61, 2) != 0 {
		t.Fatal("queued attack sounded after reset barrier")
	}
	if !h.publishedHasParam(7) {
		t.Fatal("param queued before reset lost")
	}
}

func (h *carryHarness) publishedHasParam(id uint32) bool {
	for _, ev := range h.published {
		if ev.Kind == EventParam && ev.ID == id {
			return true
		}
	}
	return false
}

// Unsorted offsets must be put in musical order before flattening/splitting.
func TestCarryUnsortedOffsetsMusicalOrder(t *testing.T) {
	h := newCarryHarness(CarryConfig{OrderedCapacity: 64, VoiceCapacity: 8}, 16)
	evs := []Event{
		{Kind: EventParam, FrameOffset: 48, ID: 1, Value: 3},
		{Kind: EventParam, FrameOffset: 0, ID: 2, Value: 1},
		{Kind: EventParam, FrameOffset: 16, ID: 3, Value: 2},
		{Kind: EventParam, FrameOffset: 16, ID: 4, Value: 22}, // tie: arrival order after ID3
		{Kind: EventParam, FrameOffset: 0, ID: 5, Value: 11},
	}
	h.block(evs, 64, false) // stall: flatten later, order must be musical
	h.drainUntilIdle(t, 10)
	var got []uint32
	for _, ev := range h.published {
		got = append(got, ev.ID)
	}
	want := []uint32{2, 5, 3, 4, 1}
	if len(got) != len(want) {
		t.Fatalf("published ids=%v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("published ids=%v want musical %v", got, want)
		}
	}
}

// Below capacity with gate open, worker-visible stream equals input
// (offsets preserved, order preserved).
func TestCarryBelowCapacityFidelity(t *testing.T) {
	h := newCarryHarness(CarryConfig{OrderedCapacity: 256, VoiceCapacity: 16}, 64)
	evs := []Event{
		{Kind: EventParam, FrameOffset: 0, ID: 7, Value: 0.1},
		{Kind: EventMIDI, FrameOffset: 0, ID: 60, MIDI: [3]byte{0x90, 60, 100}},
		{Kind: EventParam, FrameOffset: 16, ID: 7, Value: 0.5},
		{Kind: EventParam, FrameOffset: 48, ID: 7, Value: 0.9},
		{Kind: EventMIDI, FrameOffset: 48, ID: 60, MIDI: [3]byte{0x80, 60, 0}},
	}
	h.block(evs, 64, true)
	if len(h.published) != len(evs) {
		t.Fatalf("published %d want %d (%+v)", len(h.published), len(evs), h.published)
	}
	for i := range evs {
		if h.published[i] != evs[i] {
			t.Fatalf("event %d = %+v want %+v", i, h.published[i], evs[i])
		}
	}
}

// Large seed scaled to defaults: pre-stall attack, thousands of distinct
// params, then attack/release pairs in different blocks during the stall.
func TestCarryLargeStallSeed(t *testing.T) {
	h := newCarryHarness(CarryConfig{}, 64) // defaults: 3968 FIFO, 128 voices, 4096 params
	h.block([]Event{carryAttack(1, 1, 0)}, 64, true)
	for i := 0; i < 3968; i++ {
		h.block([]Event{carryParam(uint32(i+1), float64(i))}, 64, false)
	}
	for i := 0; i < 4300; i++ {
		id := uint32(10000 + i)
		h.block([]Event{carryAttack(id, byte(10+i%80), 0)}, 64, false)
		h.block([]Event{carryRelease(id, byte(10+i%80), 0, false)}, 64, false)
	}
	h.block([]Event{carryRelease(1, 1, 0, false)}, 64, false)
	before := len(h.published)
	h.c.ReleaseAll()
	h.drainUntilIdle(t, 300)
	_ = before
	if got := h.countMIDI(0x80, 1, 1); got != 1 {
		t.Fatalf("pre-stall release count=%d want 1", got)
	}
	attacksAfterStall := 0
	distinctParams := map[uint32]float64{}
	for _, ev := range h.published {
		if ev.Kind == EventMIDI && ev.MIDI[0]&0xf0 == 0x90 && ev.MIDI[2] > 0 && ev.ID >= 10000 {
			attacksAfterStall++
		}
		if ev.Kind == EventParam {
			distinctParams[ev.ID] = ev.Value
		}
	}
	if attacksAfterStall != 0 {
		t.Fatalf("%d stall attacks published, want 0", attacksAfterStall)
	}
	if len(distinctParams) != 3968 {
		t.Fatalf("distinct params published=%d want 3968", len(distinctParams))
	}
	h.assertConservation(t)
}

// ---- reference-model property test ------------------------------------

// Oracle: every published request is stable-sorted by (clamped offset,
// arrival) exactly as worker.c sorts it, then fed to a serial-numbered
// outstanding-attack oracle. A published release must match the oldest
// outstanding admitted attack of the same wire identity, unless the
// input stream (in musical order, starting an ordered-mode block)
// contained a matching orphan release for that identity. Conservation
// (admitted - matched == down + due) is checked after every block.
// After ReleaseAll + drain, every admitted attack has exactly one
// release and every catalogued parameter ends at its last ingested
// (musical-order) value.
func TestCarryPropertyRandomStreams(t *testing.T) {
	const streams = 5000
	catalog := []uint32{5, 77, 1000, 4097, 99999, 31337, 8, 9, 10, 11}
	for s := 0; s < streams; s++ {
		rng := rand.New(rand.NewSource(int64(1000 + s)))
		clapNotes := rng.Intn(2) == 0
		cfg := CarryConfig{
			OrderedCapacity: 8 + rng.Intn(40),
			VoiceCapacity:   3 + rng.Intn(10),
			ParamCapacity:   64,
			ParamIDs:        catalog,
			CLAPNotes:       clapNotes,
		}
		h := newCarryHarness(cfg, 1+rng.Intn(10))
		lastParam := map[uint32]float64{}
		gateOpen := true
		stallLeft := 0
		blocks := 30 + rng.Intn(50)
		type ident struct {
			ch  byte
			key byte
			id  uint32
		}
		identOf := func(ev Event) ident {
			return ident{ev.MIDI[0] & 0x0f, ev.MIDI[1], carryWireID(clapNotes, ev.ID, ev.MIDI[1])}
		}
		serials := map[ident][]uint64{}
		// Orphan pool: ordered-mode input releases (musical order)
		// minus published matched releases. A published release with
		// no outstanding admitted attack is legitimate only while the
		// pool for its identity is positive (an ordered-mode input
		// orphan forwarded as-is, incl. duplicates whose first copy
		// matched). Reordering bugs still fail: they break the
		// per-block conservation check below.
		nextSerial := uint64(0)
		admitted, matched := 0, 0
		orphanAllow := map[ident]int{}
		feed := func(batch []Event) {
			for _, ev := range batch {
				if !isMIDIAttack(ev) && !isMIDIRelease(ev) {
					continue
				}
				k := identOf(ev)
				if isMIDIAttack(ev) {
					nextSerial++
					serials[k] = append(serials[k], nextSerial)
					admitted++
				} else if len(serials[k]) > 0 {
					serials[k] = serials[k][1:]
					matched++
					if orphanAllow[k] > 0 {
						orphanAllow[k]--
					}
				} else if orphanAllow[k] > 0 {
					orphanAllow[k]--
				} else {
					t.Fatalf("stream %d: published release with nothing outstanding: %+v (admitted=%d matched=%d clapNotes=%v)", s, ev, admitted, matched, clapNotes)
				}
			}
		}
		checkConservation := func(where string) {
			if got, want := h.c.downCount()+h.c.dueCount(), admitted-matched; got != want {
				t.Fatalf("stream %d %s: conservation down+due=%d admitted-matched=%d (admitted=%d matched=%d)", s, where, got, want, admitted, matched)
			}
		}
		for b := 0; b < blocks; b++ {
			if stallLeft > 0 {
				stallLeft--
				gateOpen = false
			} else if rng.Intn(6) == 0 {
				stallLeft = rng.Intn(10)
				gateOpen = false
			} else {
				gateOpen = true
			}
			n := rng.Intn(9)
			evs := make([]Event, 0, n)
			for i := 0; i < n; i++ {
				key := byte(55 + rng.Intn(10))
				ch := byte(rng.Intn(3))
				id := uint32(rng.Intn(4))
				if rng.Intn(3) == 0 {
					id = uint32(key) + 1
				}
				switch rng.Intn(10) {
				case 0, 1, 2:
					evs = append(evs, carryAttack(id, key, ch))
				case 3, 4:
					evs = append(evs, carryRelease(id, key, ch, rng.Intn(2) == 0))
				case 5, 6:
					pid := catalog[rng.Intn(len(catalog))]
					var v float64
					if rng.Intn(4) == 0 {
						pid = uint32(5000 + rng.Intn(20))
					} else {
						v = float64(rng.Intn(1000))
					}
					evs = append(evs, carryParam(pid, v))
				case 7:
					evs = append(evs, Event{Kind: EventMIDI, MIDI: [3]byte{0xE0 | ch, byte(rng.Intn(128)), byte(rng.Intn(128))}})
				case 8:
					evs = append(evs, Event{Kind: EventMIDI, MIDI: [3]byte{0xB0 | ch, 7, byte(rng.Intn(128))}})
				default:
					evs = append(evs, Event{Kind: EventMIDI, MIDI: [3]byte{0xB0 | ch, 64, byte(rng.Intn(2) * 127)}})
				}
				if len(evs) > 0 {
					evs[len(evs)-1].FrameOffset = uint32(rng.Intn(64))
				}
			}
			order := make([]int, len(evs))
			for i := range order {
				order[i] = i
			}
			sort.SliceStable(order, func(a, b int) bool {
				return evs[order[a]].FrameOffset < evs[order[b]].FrameOffset
			})
			preMode := h.c.mode
			for _, idx := range order {
				ev := evs[idx]
				if ev.Kind == EventParam {
					lastParam[ev.ID] = ev.Value
					continue
				}
				if isMIDIRelease(ev) && preMode == carryOrdered {
					orphanAllow[identOf(ev)]++
				}
			}
			h.block(evs, 64, gateOpen)
			feed(h.lastWorker)
			checkConservation(fmt.Sprintf("block %d", b))
			h.assertConservation(t)
			if rng.Intn(40) == 0 {
				h.c.ReleaseAll()
				checkConservation(fmt.Sprintf("block %d ReleaseAll", b))
				h.assertConservation(t)
			}
		}
		h.c.ReleaseAll()
		for i := 0; i < 500 && !h.c.idle(); i++ {
			h.block(nil, 64, true)
			feed(h.lastWorker)
			checkConservation("final drain")
		}
		if !h.c.idle() {
			t.Fatalf("stream %d: carry not idle after final drain", s)
		}
		left := 0
		for _, q := range serials {
			left += len(q)
		}
		if left != 0 || admitted != matched {
			t.Fatalf("stream %d: %d published attacks never released (admitted=%d matched=%d clapNotes=%v down=%d)", s, left, admitted, matched, clapNotes, h.c.downCount())
		}
		finalParam := map[uint32]float64{}
		seen := map[uint32]bool{}
		for _, ev := range h.workerPublished {
			if ev.Kind == EventParam {
				finalParam[ev.ID] = ev.Value
				seen[ev.ID] = true
			}
		}
		for pid, want := range lastParam {
			if seen[pid] && finalParam[pid] != want {
				t.Fatalf("stream %d param %d final=%v want last ingested %v", s, pid, finalParam[pid], want)
			}
		}
		h.assertConservation(t)
	}
}

// ---- allocation tests (fresh constructor, isolated op) -----------------

func mallocsDelta(f func()) uint64 {
	runtime.GC()
	var m1, m2 runtime.MemStats
	runtime.ReadMemStats(&m1)
	f()
	runtime.ReadMemStats(&m2)
	return m2.Mallocs - m1.Mallocs
}

func TestCarryAllocFirstCallback(t *testing.T) {
	c := NewCarry(CarryConfig{})
	sink := make([]Event, 64)
	evs := []Event{carryAttack(1, 60, 0), carryParam(7, 1)}
	if d := mallocsDelta(func() { c.ProcessBlock(evs, 64, sink) }); d != 0 {
		t.Fatalf("first callback allocations=%d want 0", d)
	}
}

func TestCarryAllocFirstOverflow(t *testing.T) {
	c := NewCarry(CarryConfig{OrderedCapacity: 4, VoiceCapacity: 8})
	evs := []Event{carryAttack(1, 60, 0), carryParam(1, 1), carryParam(2, 2), carryParam(3, 3), carryParam(4, 4), carryParam(5, 5)}
	if d := mallocsDelta(func() {
		c.BeginBlock()
		c.Ingest(evs, 64) // no drain: FIFO fills and recovery begins
	}); d != 0 {
		t.Fatalf("first overflow allocations=%d want 0", d)
	}
	if !c.InRecovery() {
		t.Fatal("expected recovery after overflow")
	}
}

func TestCarryAllocFirstFullRecovery(t *testing.T) {
	c := NewCarry(CarryConfig{OrderedCapacity: 4, VoiceCapacity: 8})
	sink := make([]Event, 64)
	c.ProcessBlock([]Event{carryAttack(1, 60, 0)}, 64, sink)
	c.BeginBlock()
	c.Ingest([]Event{carryParam(1, 1), carryParam(2, 2), carryParam(3, 3), carryParam(4, 4), carryParam(5, 5), carryRelease(1, 60, 0, false)}, 64)
	if !c.InRecovery() {
		t.Fatal("setup: expected recovery")
	}
	if d := mallocsDelta(func() {
		for !c.idle() {
			c.ProcessBlock(nil, 64, sink)
		}
	}); d != 0 {
		t.Fatalf("first full recovery drain allocations=%d want 0", d)
	}
}

func TestCarryAllocFirstPanic(t *testing.T) {
	c := NewCarry(CarryConfig{})
	sink := make([]Event, 64)
	c.ProcessBlock([]Event{carryAttack(1, 60, 0), carryAttack(2, 61, 0)}, 64, sink)
	if d := mallocsDelta(func() {
		c.ReleaseAll()
		for !c.idle() {
			c.ProcessBlock(nil, 64, sink)
		}
	}); d != 0 {
		t.Fatalf("first panic allocations=%d want 0", d)
	}
}

// Work bound: 4000 distinct params in one stalled block is O(n), and the
// whole-callback counter (not per-pass) proves it.
func TestCarryDistinctParamsWorkBound(t *testing.T) {
	c := NewCarry(CarryConfig{})
	evs := make([]Event, 4000)
	for i := range evs {
		evs[i] = carryParam(uint32(i+1), float64(i))
	}
	start := time.Now()
	before := c.Work()
	c.BeginBlock()
	c.Ingest(evs, 64)
	c.DrainInto(nil)
	work := c.Work() - before
	elapsed := time.Since(start)
	t.Logf("4000 distinct params: work=%d elapsed=%v", work, elapsed)
	if work >= 20000 {
		t.Fatalf("work=%d want O(n) (<20000)", work)
	}
}

func BenchmarkCarryCallback64(b *testing.B) {
	c := NewCarry(CarryConfig{})
	sink := make([]Event, 64)
	evs := []Event{
		carryParam(7, 0.5),
		carryAttack(60, 60, 0),
		{Kind: EventParam, FrameOffset: 32, ID: 7, Value: 0.75},
		carryRelease(60, 60, 0, false),
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.ProcessBlock(evs, 64, sink)
	}
}

// ---- CIC-27e2 regression tests ------------------------------------------

func TestCIC27e2DeclineMidDrainEndsRequest(t *testing.T) {
	c := NewCarry(CarryConfig{OrderedCapacity: 64, VoiceCapacity: 1})
	sink := make([]Event, 16)
	var worker []Event
	drain1 := func() {
		n := c.DrainInto(sink)
		worker = append(worker, cic27WorkerOrder(sink[:n], 64)...)
	}
	c.BeginBlock()
	c.Ingest([]Event{
		{Kind: EventMIDI, FrameOffset: 40, MIDI: [3]byte{0x90, 60, 100}},
		{Kind: EventMIDI, FrameOffset: 41, MIDI: [3]byte{0x90, 62, 100}},
		{Kind: EventParam, FrameOffset: 45, ID: 9, Value: 0.25},
		{Kind: EventMIDI, FrameOffset: 50, MIDI: [3]byte{0x80, 60, 0}},
		{Kind: EventParam, FrameOffset: 55, ID: 9, Value: 0.75},
	}, 64)
	drain1()
	for i := 0; i < 10 && !c.idle(); i++ {
		c.BeginBlock()
		c.Ingest(nil, 64)
		drain1()
	}
	outstanding := 0
	var finalParam float64
	seenParam := false
	for _, ev := range worker {
		switch {
		case ev.Kind == EventParam && ev.ID == 9:
			finalParam, seenParam = ev.Value, true
		case isMIDIAttack(ev) && ev.MIDI[1] == 60:
			outstanding++
		case isMIDIRelease(ev) && ev.MIDI[1] == 60:
			if outstanding == 0 {
				t.Fatalf("worker order releases 60 before its attack: %v", worker)
			}
			outstanding--
		}
	}
	if outstanding != 0 {
		t.Fatalf("note 60 stuck in worker order: %v", worker)
	}
	if !seenParam || finalParam != 0.75 {
		t.Fatalf("param 9 final=%v seen=%v want 0.75; worker=%v", finalParam, seenParam, worker)
	}
	if c.downN+c.dueN != 0 {
		t.Fatalf("carry down+due=%d want 0", c.downN+c.dueN)
	}
}

type cic27e2GateAdmission struct {
	allow     bool
	admitted  int
	released  int
	admitReqs []int
}

func (g *cic27e2GateAdmission) TryAdmit(events int) bool {
	g.admitReqs = append(g.admitReqs, events)
	if !g.allow {
		return false
	}
	g.admitted += events
	return true
}
func (g *cic27e2GateAdmission) Release(events int) { g.released += events }

func TestCIC27e2AdmissionDeclineLosesNoRelease(t *testing.T) {
	rec := cic27bNewManualSlot(t, PipelineConfig{MaxFrames: 64, Blocks: 4, LatencyBlocks: 1, MaxEvents: 64, Mode: PipelineInstrument})
	outL, outR := make([]float32, 64), make([]float32, 64)
	adm := &cic27e2GateAdmission{allow: true}
	rec.pipe.SetAdmissionBudget(adm)
	if err := rec.slot.Render([]Event{carryAttack(1, 60, 0)}, nil, nil, outL, outR); err != nil {
		t.Fatal(err)
	}
	rec.pipe.WaitIdle(time.Second)
	adm.allow = false
	if err := rec.slot.Render([]Event{carryRelease(1, 60, 0, false)}, nil, nil, outL, outR); err != nil {
		t.Fatal(err)
	}
	adm.allow = true
	for i := 0; i < 5; i++ {
		if err := rec.slot.Render(nil, nil, nil, outL, outR); err != nil {
			t.Fatal(err)
		}
		rec.pipe.WaitIdle(time.Second)
	}
	if !rec.sawMIDI(0x90, 60, 0) && !rec.sawMIDI(0x90, 60, 1) {
		t.Fatalf("worker never saw attack; batches=%v", rec.batches)
	}
	if !rec.sawMIDI(0x80, 60, 1) {
		t.Fatalf("worker never saw release (admitted=%d released=%d batches=%v carry down+due=%d)",
			adm.admitted, adm.released, rec.batches, rec.slot.carry.downN+rec.slot.carry.dueN)
	}
	if adm.admitted != adm.released {
		t.Fatalf("admission balance admitted=%d released=%d", adm.admitted, adm.released)
	}
}

func TestCIC27e2PedalReleasedOnPanicAndReleaseAll(t *testing.T) {
	h := newCarryHarness(CarryConfig{OrderedCapacity: 4, VoiceCapacity: 8}, 16)
	h.block([]Event{carryAttack(1, 60, 0), {Kind: EventMIDI, MIDI: [3]byte{0xB0, 64, 127}}}, 64, true)
	h.block([]Event{carryParam(1, 1), carryParam(2, 1), carryParam(3, 1), carryParam(4, 1), carryParam(5, 1)}, 64, false)
	h.block([]Event{carryRelease(1, 60, 0, false), {Kind: EventMIDI, MIDI: [3]byte{0xB0, 64, 0}}}, 64, false)
	h.drainUntilIdle(t, 20)
	ups, upIdx := 0, -1
	offIdx := -1
	for i, ev := range h.workerPublished {
		if ev.Kind == EventMIDI && ev.MIDI[0] == 0xB0 && ev.MIDI[1] == 64 && ev.MIDI[2] < 64 {
			ups++
			if upIdx < 0 {
				upIdx = i
			}
		}
		if ev.Kind == EventMIDI && ev.MIDI[0]&0xf0 == 0x80 && ev.MIDI[1] == 60 && offIdx < 0 {
			offIdx = i
		}
	}
	if ups != 1 {
		t.Fatalf("pedal-up published %d times want 1 (panics=%d published=%v)", ups, h.c.Stats().Panics, h.workerPublished)
	}
	if offIdx < 0 || upIdx < offIdx {
		t.Fatalf("pedal-up must follow due releases: offIdx=%d upIdx=%d", offIdx, upIdx)
	}

	// ReleaseAll path, two pedals on different channels.
	h2 := newCarryHarness(CarryConfig{OrderedCapacity: 64, VoiceCapacity: 8}, 16)
	h2.block([]Event{
		carryAttack(1, 60, 0),
		{Kind: EventMIDI, MIDI: [3]byte{0xB0, 66, 127}},
		{Kind: EventMIDI, MIDI: [3]byte{0xB1, 67, 127}},
	}, 64, true)
	h2.c.ReleaseAll()
	h2.drainUntilIdle(t, 20)
	for _, cc := range []struct {
		status byte
		num    byte
	}{{0xB0, 66}, {0xB1, 67}} {
		n := 0
		for _, ev := range h2.workerPublished {
			if ev.Kind == EventMIDI && ev.MIDI[0] == cc.status && ev.MIDI[1] == cc.num && ev.MIDI[2] < 64 {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("ReleaseAll pedal CC%d ch%d up published %d times want 1 (%v)", cc.num, cc.status&0x0f, n, h2.workerPublished)
		}
	}
}

func TestCIC27e2OversizedIngestKeepsMusicalOrder(t *testing.T) {
	c := NewCarry(CarryConfig{})
	evs := make([]Event, 0, 9000)
	evs = append(evs, Event{Kind: EventParam, ID: 77, Value: 0.9, FrameOffset: 50})
	for len(evs) < 8192 {
		evs = append(evs, Event{Kind: EventParam, ID: 1, Value: 0, FrameOffset: 0})
	}
	evs = append(evs, Event{Kind: EventParam, ID: 77, Value: 0.1, FrameOffset: 10})
	c.BeginBlock()
	c.Ingest(evs, 64)
	sink := make([]Event, 4096)
	final := 0.0
	seen := false
	for i := 0; i < 10 && !c.idle(); i++ {
		n := c.DrainInto(sink)
		for _, ev := range cic27WorkerOrder(sink[:n], 64) {
			if ev.Kind == EventParam && ev.ID == 77 {
				final, seen = ev.Value, true
			}
		}
		c.BeginBlock()
	}
	if !seen || final != 0.9 {
		t.Fatalf("param 77 final=%v seen=%v want musical last 0.9", final, seen)
	}
	// Config relation: submission width and FIFO bounds stay coherent.
	c2 := NewCarry(CarryConfig{OrderedCapacity: 20000, MaxIncoming: 16})
	if len(c2.offLinks) < maxStreamEvents {
		t.Fatalf("MaxIncoming clamp: offLinks=%d want >= %d", len(c2.offLinks), maxStreamEvents)
	}
	if len(c2.fifo) > len(c2.offLinks) {
		t.Fatalf("OrderedCapacity clamp: fifo=%d > offLinks=%d", len(c2.fifo), len(c2.offLinks))
	}
}

func TestCIC27e2InvalidSignedNoteIDsDeclined(t *testing.T) {
	h := newCarryHarness(CarryConfig{OrderedCapacity: 64, VoiceCapacity: 8, CLAPNotes: true}, 16)
	h.block([]Event{
		carryAttack(0xFFFFFFFF, 60, 0),
		carryAttack(0x80000000, 61, 0),
		carryRelease(0xFFFFFFFF, 60, 0, false),
		carryAttack(5, 62, 0),
	}, 64, true)
	h.drainUntilIdle(t, 10)
	for _, ev := range h.workerPublished {
		if ev.ID > 0x7FFFFFFF && isMIDIAttack(ev) || ev.ID > 0x7FFFFFFF && isMIDIRelease(ev) {
			t.Fatalf("invalid signed note ID published: %+v", ev)
		}
	}
	if h.countMIDI(0x90, 62, 5) != 1 {
		t.Fatalf("valid attack not published: %v", h.workerPublished)
	}
	if got := h.c.Stats().InvalidIDs; got != 3 {
		t.Fatalf("InvalidIDs=%d want 3", got)
	}
	// Raw MIDI mode is unaffected (wire ID ignored there).
	h2 := newCarryHarness(CarryConfig{OrderedCapacity: 64, VoiceCapacity: 8}, 16)
	h2.block([]Event{carryAttack(0xFFFFFFFF, 60, 0)}, 64, true)
	if h2.countMIDI(0x90, 60, 0xFFFFFFFF) != 1 {
		t.Fatalf("raw-MIDI attack with large ID should publish: %v", h2.workerPublished)
	}
}

func cic27e2LongestParamChain(c *Carry) int {
	worst := 0
	for b := range c.paramBuckets {
		n := 0
		for i := c.paramBuckets[b]; i >= 0; i = c.paramCells[i].next {
			n++
		}
		if n > worst {
			worst = n
		}
	}
	return worst
}

func TestCIC27e2AdversarialParamChainBounded(t *testing.T) {
	probe := NewCarry(CarryConfig{ParamCapacity: 512})
	buckets := len(probe.paramBuckets)
	mask := uint64(buckets - 1)
	var ids []uint32
	for x := uint64(1); len(ids) < 512; x++ {
		if hash64(x)&mask == 0 {
			ids = append(ids, uint32(x))
		}
	}
	c := NewCarry(CarryConfig{ParamCapacity: 512, ParamIDs: ids, OrderedCapacity: 256})
	if got := cic27e2LongestParamChain(c); got > 32 {
		t.Fatalf("longest param chain=%d want <=32", got)
	}
	// Recovery ingest of colliding ids: work must reflect chain steps
	// and stay bounded; elapsed reported against the 1.33ms budget.
	c.BeginBlock()
	fill := make([]Event, 600)
	for i := range fill {
		fill[i] = Event{Kind: EventParam, ID: ids[0], Value: float64(i)}
	}
	c.Ingest(fill, 64)
	if !c.InRecovery() {
		t.Fatal("setup: expected recovery")
	}
	evs := make([]Event, 8192)
	for i := range evs {
		evs[i] = Event{Kind: EventParam, ID: ids[i%len(ids)], Value: float64(i)}
	}
	w0 := c.Work()
	st := time.Now()
	c.BeginBlock()
	c.Ingest(evs, 64)
	elapsed := time.Since(st)
	work := c.Work() - w0
	t.Logf("adversarial recovery ingest 8192: elapsed=%v work=%d longestChain=%d (budget 1.33ms)", elapsed, work, cic27e2LongestParamChain(c))
	if work > 8192*48 {
		t.Fatalf("work=%d want <= %d (chain steps must be counted and bounded)", work, 8192*48)
	}
	// Runtime path (no catalog, as the Slot builds it): inserts past
	// the chain limit are refused, and Work() counts chain steps --
	// a deep lookup must cost far more than a shallow one.
	rc := NewCarry(CarryConfig{ParamCapacity: 512, OrderedCapacity: 256})
	rEvs := make([]Event, 48)
	for i := range rEvs {
		rEvs[i] = Event{Kind: EventParam, ID: ids[i], Value: 1}
	}
	rc.ProcessBlock(rEvs, 64, make([]Event, 64))
	if got := cic27e2LongestParamChain(rc); got > maxCarryParamChain {
		t.Fatalf("runtime longest param chain=%d want <=%d", got, maxCarryParamChain)
	}
	if rc.paramCount < 8 {
		t.Fatalf("setup: runtime paramCount=%d want >=8", rc.paramCount)
	}
	w0 = rc.Work()
	rc.paramLookup(ids[0])
	deepWork := rc.Work() - w0
	w0 = rc.Work()
	rc.paramLookup(ids[rc.paramCount-1])
	shallowWork := rc.Work() - w0
	if deepWork <= shallowWork+8 {
		t.Fatalf("deep lookup work=%d shallow=%d want deep >> shallow (chain steps must be counted)", deepWork, shallowWork)
	}
}

func TestCIC27e2ParamCatalogSeedRescueAndRefusal(t *testing.T) {
	// 40 ids colliding under the default seed only: construction
	// retries under the alternate seed and succeeds.
	probe := NewCarry(CarryConfig{ParamCapacity: 64})
	mask := uint64(len(probe.paramBuckets) - 1)
	var ids []uint32
	for x := uint64(1); len(ids) < 40; x++ {
		if hash64Seed(x, 0)&mask == 0 {
			ids = append(ids, uint32(x))
		}
	}
	c := NewCarry(CarryConfig{ParamCapacity: 64, ParamIDs: ids})
	if c.hashSeed != carryHashSeedAlt {
		t.Fatalf("hashSeed=%x want alternate seed after rescue", c.hashSeed)
	}
	if got := cic27e2LongestParamChain(c); got > 32 {
		t.Fatalf("longest chain after rescue=%d want <=32", got)
	}
	for _, id := range ids {
		if c.paramLookup(id) < 0 {
			t.Fatalf("registered param %d not found after rescue", id)
		}
	}

	// 33 ids colliding under BOTH seeds in one bucket: refused by name.
	var bad []uint32
	for x := uint64(1); len(bad) < 33; x++ {
		if hash64Seed(x, 0)&mask == 0 && hash64Seed(x, carryHashSeedAlt)&mask == 0 {
			bad = append(bad, uint32(x))
		}
	}
	func() {
		defer func() {
			r := recover()
			if r == nil {
				t.Fatal("adversarial catalog under both seeds was not refused")
			}
			err, ok := r.(error)
			if !ok || !errors.Is(err, ErrCarryParamCatalogChainTooLong) {
				t.Fatalf("refusal=%v want ErrCarryParamCatalogChainTooLong", r)
			}
		}()
		NewCarry(CarryConfig{ParamCapacity: 64, ParamIDs: bad})
	}()
}

func TestCIC27e2PedalAndEscalationCounters(t *testing.T) {
	h := newCarryHarness(CarryConfig{OrderedCapacity: 4, VoiceCapacity: 8}, 16)
	h.block([]Event{carryAttack(1, 60, 0), {Kind: EventMIDI, MIDI: [3]byte{0xB0, 64, 127}}}, 64, true)
	h.block([]Event{carryParam(1, 1), carryParam(2, 1), carryParam(3, 1), carryParam(4, 1), carryParam(5, 1)}, 64, false)
	h.block([]Event{carryRelease(1, 60, 0, false), {Kind: EventMIDI, MIDI: [3]byte{0xB0, 64, 0}}}, 64, false)
	h.drainUntilIdle(t, 20)
	st := h.c.Stats()
	if st.Escalations < 1 {
		t.Fatalf("Escalations=%d want >=1 (panic path)", st.Escalations)
	}
	if st.PedalReleases != 1 {
		t.Fatalf("PedalReleases=%d want 1", st.PedalReleases)
	}
	// A second ReleaseAll must not re-queue the released pedal.
	h.c.ReleaseAll()
	if got := h.c.Stats().PedalReleases; got != 1 {
		t.Fatalf("PedalReleases after repeat ReleaseAll=%d want 1", got)
	}
}

// ---- CIC-27e3 -------------------------------------------------------------

func cic27e3Mid(off uint32, s, d1, d2 byte) Event {
	return Event{Kind: EventMIDI, FrameOffset: off, MIDI: [3]byte{s, d1, d2}}
}

func cic27e3LastPedalValue(evs []Event, ch, cc byte) (byte, bool) {
	var last byte
	seen := false
	for _, ev := range evs {
		if ev.Kind == EventMIDI && ev.MIDI[0]&0xf0 == 0xB0 && ev.MIDI[0]&0x0f == ch && ev.MIDI[1] == cc {
			last, seen = ev.MIDI[2], true
		}
	}
	return last, seen
}

// A pedal-down published through the recovery dirty drain (CC67/CC69 are
// whitelisted, CC64/CC66 are stateful) must be latched so one later
// ReleaseAll releases it in the worker (Finding 1).
func TestCIC27e3PedalViaRecoveryDirtyReleasedByOneReleaseAll(t *testing.T) {
	for _, cc := range []byte{64, 66, 67, 69} {
		h := newCarryHarness(CarryConfig{OrderedCapacity: 4, VoiceCapacity: 8}, 16)
		h.block([]Event{cic27e3Mid(0, 0x90, 60, 100)}, 64, true)
		h.block([]Event{carryParam(1, 1), carryParam(2, 1), carryParam(3, 1), carryParam(4, 1), carryParam(6, 1)}, 64, false)
		h.block([]Event{cic27e3Mid(0, 0xB0, cc, 127)}, 64, false)
		h.drainUntilIdle(t, 20)
		h.c.ReleaseAll()
		h.drainUntilIdle(t, 20)
		if v, seen := cic27e3LastPedalValue(h.workerPublished, 0, cc); seen && v >= 64 {
			t.Errorf("CC%d: last published pedal value=%d want <64 after one ReleaseAll (published=%v)", cc, v, h.workerPublished)
		}
		if h.c.pedalLatched[0] != 0 {
			t.Errorf("CC%d: pedalLatched=%08b want 0", cc, h.c.pedalLatched[0])
		}
	}
}

// A pedal-down still pending in the dirty queue when ReleaseAll/panic
// runs must not be published after the pedal-up (Finding 1, change 2).
func TestCIC27e3PendingDirtyPedalZeroedByReleaseAll(t *testing.T) {
	for _, cc := range []byte{64, 66, 67, 69} {
		h := newCarryHarness(CarryConfig{OrderedCapacity: 4, VoiceCapacity: 8}, 16)
		h.block([]Event{cic27e3Mid(0, 0x90, 60, 100)}, 64, true)
		h.block([]Event{carryParam(1, 1), carryParam(2, 1), carryParam(3, 1), carryParam(4, 1), carryParam(6, 1)}, 64, false)
		h.block([]Event{cic27e3Mid(0, 0xB0, cc, 127)}, 64, false)
		h.c.ReleaseAll()
		h.drainUntilIdle(t, 20)
		if v, seen := cic27e3LastPedalValue(h.workerPublished, 0, cc); seen && v >= 64 {
			t.Errorf("CC%d: pending dirty pedal-down survived ReleaseAll: last=%d (published=%v)", cc, v, h.workerPublished)
		}
	}
}

// One ReleaseAll counts exactly one panic and no escalation, even when
// its recovery walk passes a stateful controller (Finding 4).
func TestCIC27e3ReleaseAllCountsOnePanicNoEscalation(t *testing.T) {
	h := newCarryHarness(CarryConfig{OrderedCapacity: 64, VoiceCapacity: 8}, 16)
	h.block([]Event{cic27e3Mid(0, 0x90, 60, 100)}, 64, true)
	h.block([]Event{cic27e3Mid(0, 0xB0, 64, 127)}, 64, false)
	h.c.ReleaseAll()
	st := h.c.Stats()
	if st.Panics != 1 || st.Escalations != 0 {
		t.Fatalf("after one ReleaseAll Panics=%d Escalations=%d want 1/0", st.Panics, st.Escalations)
	}
	h.drainUntilIdle(t, 20)
	if v, seen := cic27e3LastPedalValue(h.workerPublished, 0, 64); seen && v >= 64 {
		t.Fatalf("CC64 last published=%d after ReleaseAll drain", v)
	}
}

// Runtime inserts into a bucket chain already at the limit are refused
// (Slot path: no catalog), so deep lookups stay bounded; Work() must
// count chain steps (a deep lookup costs far more than a shallow one).
func TestCIC27e3RuntimeParamChainRefusedAndWorkCounted(t *testing.T) {
	probe := NewCarry(CarryConfig{ParamCapacity: 512})
	mask := uint64(len(probe.paramBuckets) - 1)
	var ids []uint32
	for x := uint64(1); len(ids) < 64; x++ {
		if hash64(x)&mask == 0 {
			ids = append(ids, uint32(x))
		}
	}
	c := NewCarry(CarryConfig{ParamCapacity: 512, OrderedCapacity: 256})
	sink := make([]Event, 8192)
	evs := make([]Event, len(ids))
	for i, id := range ids {
		evs[i] = Event{Kind: EventParam, ID: id, Value: 1}
	}
	c.ProcessBlock(evs, 64, sink)
	if got := cic27e2LongestParamChain(c); got > maxCarryParamChain {
		t.Fatalf("runtime longest param chain=%d want <=%d", got, maxCarryParamChain)
	}
	if c.paramLookup(ids[len(ids)-1]) >= 0 {
		t.Fatalf("runtime insert beyond chain limit was admitted")
	}
	// Deep = first inserted (tail), shallow = last admitted (head).
	admitted := c.paramCount
	if admitted < 8 {
		t.Fatalf("setup: paramCount=%d want >=8 admitted", admitted)
	}
	if got, want := c.Stats().RefusedParams, uint64(len(ids)-admitted); got != want {
		t.Fatalf("RefusedParams=%d want %d (runtime inserts past chain limit)", got, want)
	}
	deepID, shallowID := ids[0], ids[admitted-1]
	w0 := c.Work()
	if c.paramLookup(deepID) < 0 {
		t.Fatal("deep id not found")
	}
	deepWork := c.Work() - w0
	w0 = c.Work()
	if c.paramLookup(shallowID) < 0 {
		t.Fatal("shallow id not found")
	}
	shallowWork := c.Work() - w0
	if deepWork <= shallowWork+8 {
		t.Fatalf("deep lookup work=%d shallow=%d want deep >> shallow (chain steps must be counted)", deepWork, shallowWork)
	}
}

type cic27e3Ident struct {
	ch, key byte
	id      uint32
}

func TestCIC27e3RandomPedalsAllFour(t *testing.T) {
	pedals := []byte{64, 66, 67, 69}
	bad := 0
	const streams = 4000
	for s := 0; s < streams; s++ {
		rng := rand.New(rand.NewSource(int64(77000 + s)))
		clapNotes := rng.Intn(2) == 0
		c := NewCarry(CarryConfig{OrderedCapacity: 4 + rng.Intn(30), VoiceCapacity: 1 + rng.Intn(6), CLAPNotes: clapNotes})
		sounding := map[cic27e3Ident]int{}
		var workerPedal [16][4]bool
		sink := make([]Event, 1+rng.Intn(8))
		apply := func(batch []Event) {
			for _, ev := range cic27WorkerOrder(batch, 64) {
				switch {
				case isMIDIAttack(ev):
					id := ev.ID
					if clapNotes && id == 0 {
						id = uint32(ev.MIDI[1]) + 1
					}
					if !clapNotes {
						id = 0
					}
					sounding[cic27e3Ident{ev.MIDI[0] & 0x0f, ev.MIDI[1], id}]++
				case isMIDIRelease(ev):
					id := ev.ID
					if clapNotes && id == 0 {
						id = uint32(ev.MIDI[1]) + 1
					}
					if !clapNotes {
						id = 0
					}
					k := cic27e3Ident{ev.MIDI[0] & 0x0f, ev.MIDI[1], id}
					if sounding[k] > 0 {
						sounding[k]--
					}
				case ev.Kind == EventMIDI && ev.MIDI[0]&0xf0 == 0xB0:
					if b := pedalBit(ev.MIDI[1]); b != 0 {
						idx := map[byte]int{64: 0, 66: 1, 67: 2, 69: 3}[ev.MIDI[1]]
						workerPedal[ev.MIDI[0]&0x0f][idx] = ev.MIDI[2] >= 64
					}
				}
			}
		}
		block := func(evs []Event, open bool) {
			c.BeginBlock()
			c.Ingest(evs, 64)
			if open {
				n := c.DrainInto(sink)
				apply(sink[:n])
			}
		}
		stall := 0
		for b := 0; b < 40; b++ {
			open := true
			if stall > 0 {
				stall--
				open = false
			} else if rng.Intn(5) == 0 {
				stall = rng.Intn(6)
				open = false
			}
			n := rng.Intn(10)
			evs := make([]Event, 0, n)
			for i := 0; i < n; i++ {
				off := uint32(rng.Intn(64))
				key := byte(58 + rng.Intn(6))
				ch := byte(rng.Intn(2))
				id := uint32(rng.Intn(3))
				switch rng.Intn(9) {
				case 0, 1, 2:
					ev := cic27e3Mid(off, 0x90|ch, key, 100)
					ev.ID = id
					evs = append(evs, ev)
				case 3, 4:
					st := byte(0x80)
					if rng.Intn(2) == 0 {
						st = 0x90
					}
					ev := cic27e3Mid(off, st|ch, key, 0)
					ev.ID = id
					evs = append(evs, ev)
				case 5:
					evs = append(evs, Event{Kind: EventParam, FrameOffset: off, ID: uint32(rng.Intn(4)), Value: float64(rng.Intn(100))})
				default:
					cc := pedals[rng.Intn(len(pedals))]
					evs = append(evs, cic27e3Mid(off, 0xB0|ch, cc, byte(rng.Intn(2)*127)))
				}
			}
			block(evs, open)
			if rng.Intn(25) == 0 {
				c.ReleaseAll()
			}
		}
		c.ReleaseAll()
		for i := 0; i < 200 && !c.idle(); i++ {
			block(nil, true)
		}
		down := 0
		for _, v := range sounding {
			down += v
		}
		pedDown := false
		for ch := range workerPedal {
			for _, d := range workerPedal[ch] {
				if d {
					pedDown = true
				}
			}
		}
		if down != 0 || pedDown || !c.idle() {
			bad++
			t.Errorf("stream %d: sounding=%d pedalDown=%v idle=%v", s, down, pedDown, c.idle())
			if bad > 5 {
				break
			}
		}
	}
	t.Logf("random pedals failing streams: %d / %d", bad, streams)
	if bad > 0 {
		t.Fatalf("random pedals: %d failing streams", bad)
	}
}

// Order matters once fixed: a pedal re-pressed during recovery after a
// panic queued its pedal-up must drain after that pedal-up (pedal-ups
// before dirty values), so the re-press is the last value published
// and is latched for the next ReleaseAll (mutant x12).
func TestCIC27e3PedalRepressAfterPanicDrainsAfterPedalUp(t *testing.T) {
	h := newCarryHarness(CarryConfig{OrderedCapacity: 4, VoiceCapacity: 8}, 16)
	h.block([]Event{cic27e3Mid(0, 0x90, 60, 100)}, 64, true)
	h.block([]Event{carryParam(1, 1), carryParam(2, 1), carryParam(3, 1), carryParam(4, 1), carryParam(6, 1)}, 64, false)
	h.block([]Event{cic27e3Mid(0, 0xB0, 67, 127)}, 64, false)
	h.drainUntilIdle(t, 20)
	// Panic queues the CC67 pedal-up; do not drain yet.
	h.c.ReleaseAll()
	// Re-press CC67 while still recovering: dirty pedal-down pending.
	h.block([]Event{cic27e3Mid(0, 0xB0, 67, 127)}, 64, false)
	h.block(nil, 64, true)
	if v, seen := cic27e3LastPedalValue(h.workerPublished, 0, 67); !seen || v < 64 {
		t.Fatalf("after repress drain last CC67=%d seen=%v want 127 (dirty must drain after pedal-up)", v, seen)
	}
	if h.c.pedalLatched[0]&pedalBit(67) == 0 {
		t.Fatalf("repressed CC67 not latched after drain: latched=%08b", h.c.pedalLatched[0])
	}
	h.drainUntilIdle(t, 20)
	h.c.ReleaseAll()
	h.drainUntilIdle(t, 20)
	if v, seen := cic27e3LastPedalValue(h.workerPublished, 0, 67); !seen || v >= 64 {
		t.Fatalf("after second ReleaseAll last CC67=%d seen=%v want <64", v, seen)
	}
}
