//go:build !tinygo

package liveplay

import (
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

	"m31labs.dev/cicada/host/clap"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/seq"
)

// Pending live-note capacity per slot entry. Note-ons are admitted only
// below cap-reserve so releases for delivered attacks always have room;
// a release that still finds the queue full evicts the oldest pending
// (never delivered) attack, and as a last resort may exceed the cap by
// the number of delivered attacks it closes.
const (
	clapNoteQueueCap       = 1024
	clapNoteReleaseReserve = 128
	// clapRingCap is the capacity of the preallocated lock-free handoff
	// ring between note producers and the noteMu holder. It must be a
	// power of two.
	clapRingCap = 1024
)

// clapSlotDevice is the render/close surface a slot entry needs. The real
// implementation is *clap.Slot; tests substitute a recording fake.
type clapSlotDevice interface {
	Render(events []clap.Event, inL, inR, outL, outR []float32) error
	Close() error
	Reset() error
	State() clap.SlotState
	CrashCount() uint64
	LastError() string
}

type clapNoteKey struct {
	id   uint32
	note uint8
}

// clapPendingNote is one request handed through the lock-free ring:
// kind 0 is a note on/off, kind 1 is a raw MIDI (expression/CC/
// pitch-bend) event carried in midi. frameOffset is the preserved
// intra-block offset.
type clapPendingNote struct {
	noteID      uint32
	frameOffset uint32
	midi        [3]byte
	note        uint8
	velocity    uint8
	kind        uint8
	on          bool
}

type clapActiveNote struct {
	note        uint8
	id          uint32
	frameOffset uint32 // intra-block offset of the attack
	delivered   bool   // its note-on has been drained toward the slot
	// releasePending marks a delivered attack whose panic/release-all
	// release could not be queued yet (queue full). Ownership is kept
	// until the release is accepted; drainNotes resumes it.
	releasePending bool
}

// CLAPMode chooses whether a hosted CLAP slot acts as a track instrument or a
// track insert audio effect during live playback.
type CLAPMode uint8

const (
	CLAPModeInstrument CLAPMode = iota
	CLAPModeEffect
)

func (m CLAPMode) String() string {
	switch m {
	case CLAPModeInstrument:
		return "instrument"
	case CLAPModeEffect:
		return "effect"
	default:
		return "unknown"
	}
}

// CLAPSlotSpec configures a track's live CLAP preview slot.
type CLAPSlotSpec struct {
	Track      string
	Mode       CLAPMode
	Slot       *clap.Slot
	PluginPath string
	PluginID   string
	PluginName string
	Bypass     bool
}

// CLAPSlotStatus reports live runtime status for a track's CLAP preview slot.
type CLAPSlotStatus struct {
	Track                 string                `json:"track"`
	Mode                  string                `json:"mode"`
	PluginPath            string                `json:"plugin"`
	PluginID              string                `json:"plugin_id"`
	PluginName            string                `json:"plugin_name"`
	Active                bool                  `json:"active"`
	Bypass                bool                  `json:"bypass"`
	State                 string                `json:"state"`
	CrashCount            uint64                `json:"crash_count"`
	LastError             string                `json:"last_error,omitempty"`
	Generation            uint64                `json:"generation,omitempty"`
	ActiveNotes           int                   `json:"active_notes,omitempty"`
	DroppedEvents         uint64                `json:"dropped_events,omitempty"`
	LatencyFrames         uint32                `json:"latency_frames,omitempty"`
	PipelineLatencyFrames int                   `json:"pipeline_latency_frames,omitempty"`
	Jitter                *clap.SlotJitterStats `json:"jitter,omitempty"`
}

type clapSlotEntry struct {
	track      string
	mode       CLAPMode
	slot       *clap.Slot
	device     clapSlotDevice
	pluginPath string
	pluginID   string
	pluginName string
	bypass     atomic.Bool
	done       atomic.Bool
	generation uint64

	errMu     sync.Mutex
	lastError string

	noteMu    sync.Mutex
	liveNotes []clap.Event
	active    map[clapNoteKey]*clapActiveNote
	// scratchKeys holds packed (id<<8|note) active keys for sorted
	// iteration under noteMu (finding 4); scratchOffs is the return
	// buffer of releaseAllLocked. Both are used only under noteMu.
	scratchKeys []uint64
	scratchOffs []clap.Event
	// Active-note storage is pooled from a preallocated slab so the
	// steady-state queue/drain path allocates nothing: pointers into
	// activeSlab are recycled through activeFree. Entries created by
	// Attach get the slab and map upfront; allocActiveLocked grows a
	// fresh slab only when demand exceeds it.
	activeSlab     []clapActiveNote
	activeSlabUsed int
	activeFree     []*clapActiveNote
	// Lock-free handoff ring (see queueNoteAt): producers that lose
	// noteMu.TryLock push here under a brief spinlock instead of
	// blocking on noteMu; the next noteMu holder merges the ring in
	// FIFO order (mergePendingLocked).
	pending        [clapRingCap]clapPendingNote
	pendingHead    uint64
	pendingTail    uint64
	pendingMu      atomic.Uint32
	pendingScratch []clapPendingNote
	// panicPending records that a panic/release-all could not queue
	// every release yet; later blocks resume the rest (see drainNotes
	// and renderCLAPSlots).
	panicPending   atomic.Bool
	droppedAttacks atomic.Uint64
}

func (e *clapSlotEntry) dev() clapSlotDevice {
	if e.device != nil {
		return e.device
	}
	if e.slot != nil {
		return e.slot
	}
	return nil
}

func (e *clapSlotEntry) setError(msg string) {
	e.errMu.Lock()
	e.lastError = msg
	e.errMu.Unlock()
}

func (e *clapSlotEntry) getError() string {
	e.errMu.Lock()
	defer e.errMu.Unlock()
	return e.lastError
}

// queueNote records ownership of a live note against this entry's slot
// generation. It reports whether the note was handled: a note-on returns
// false when the entry is bypassed, detached, or saturated (and counts the
// drop); a note-off for an owned attack always returns true and is queued
// or coalesced with its still-pending attack.
func (e *clapSlotEntry) queueNote(note, velocity uint8, on bool, noteID uint32) bool {
	return e.queueNoteAt(note, velocity, on, noteID, 0)
}

// queueNoteAt queues a live note preserving its intra-block
// frameOffset. Fast path: noteMu.TryLock succeeds and the note is
// applied immediately. Contended path: the request is pushed onto
// the preallocated lock-free ring (pushPending) and applied by the
// next noteMu holder in mergePendingLocked, in FIFO order, before
// that holder's own work -- so a producer never blocks on noteMu
// beyond a brief ring spinlock section, and ordering (including
// NoteOn -> NoteOff short hits) is preserved. Only a full ring
// falls back to blocking on noteMu.
func (e *clapSlotEntry) queueNoteAt(note, velocity uint8, on bool, noteID uint32, frameOffset uint32) bool {
	if noteID == 0 {
		noteID = uint32(note) + 1
	}
	attack := on && velocity > 0
	if e.noteMu.TryLock() {
		e.mergePendingLocked()
		r := e.applyNoteLocked(note, velocity, on, noteID, frameOffset)
		e.noteMu.Unlock()
		return r
	}
	if e.done.Load() {
		if attack {
			e.droppedAttacks.Add(1)
		}
		return false
	}
	if attack && e.bypass.Load() {
		e.droppedAttacks.Add(1)
		return false
	}
	if e.pushPending(clapPendingNote{note: note, velocity: velocity, on: on, noteID: noteID, frameOffset: frameOffset}) {
		return true
	}
	e.noteMu.Lock()
	defer e.noteMu.Unlock()
	e.mergePendingLocked()
	return e.applyNoteLocked(note, velocity, on, noteID, frameOffset)
}

// queueMIDIAt queues a raw MIDI event (expression: CC, pitch-bend,
// channel pressure) preserving frameOffset, via the same try-lock /
// lock-free-ring handoff as queueNoteAt.
func (e *clapSlotEntry) queueMIDIAt(frameOffset uint32, id uint32, midi [3]byte) bool {
	req := clapPendingNote{kind: 1, frameOffset: frameOffset, noteID: id, midi: midi}
	if e.noteMu.TryLock() {
		e.mergePendingLocked()
		r := e.applyMIDILocked(frameOffset, id, midi)
		e.noteMu.Unlock()
		return r
	}
	if e.done.Load() || e.bypass.Load() {
		return false
	}
	if e.pushPending(req) {
		return true
	}
	e.noteMu.Lock()
	defer e.noteMu.Unlock()
	e.mergePendingLocked()
	return e.applyMIDILocked(frameOffset, id, midi)
}

func (e *clapSlotEntry) applyMIDILocked(frameOffset uint32, id uint32, midi [3]byte) bool {
	if e.done.Load() || e.bypass.Load() {
		return false
	}
	if len(e.liveNotes) >= cap(e.liveNotes) {
		return false
	}
	e.liveNotes = append(e.liveNotes, clap.Event{Kind: clap.EventMIDI, FrameOffset: frameOffset, ID: id, MIDI: midi})
	return true
}

// applyNoteLocked is the noteMu-held core of queueNoteAt (also used
// to replay ring requests in mergePendingLocked).
func (e *clapSlotEntry) applyNoteLocked(note, velocity uint8, on bool, noteID uint32, frameOffset uint32) bool {
	if noteID == 0 {
		noteID = uint32(note) + 1
	}
	key := clapNoteKey{id: noteID, note: note}
	attack := on && velocity > 0
	if e.done.Load() {
		if attack {
			e.droppedAttacks.Add(1)
		}
		return false
	}
	if attack {
		if e.bypass.Load() {
			e.droppedAttacks.Add(1)
			return false
		}
		if e.active == nil {
			e.active = make(map[clapNoteKey]*clapActiveNote, 64)
		}
		if prev, ok := e.active[key]; ok {
			// Retrigger of the same identity: close the previous
			// attack first so it can never be left sounding. Ownership
			// is kept until the release is queued; if the queue cannot
			// take it the new attack is rejected explicitly and the old
			// one stays owed a release (resumed by drainNotes).
			if prev.delivered {
				if !e.appendReleaseLocked(clap.Event{Kind: clap.EventMIDI, FrameOffset: frameOffset, ID: noteID, MIDI: [3]byte{0x80, note, 0}}) {
					prev.releasePending = true
					e.panicPending.Store(true)
					e.droppedAttacks.Add(1)
					return false
				}
			} else {
				// Previous attack is still pending in this block:
				// keep it (never erase a short hit) and close it
				// with a release queued ahead of the new attack,
				// bumped past the old attack offset when needed.
				rel := clap.Event{Kind: clap.EventMIDI, FrameOffset: bumpReleaseOffset(frameOffset, prev.frameOffset), ID: noteID, MIDI: [3]byte{0x80, note, 0}}
				if !e.appendReleaseLocked(rel) {
					prev.releasePending = true
					e.panicPending.Store(true)
					e.droppedAttacks.Add(1)
					return false
				}
			}
			e.forgetActiveLocked(key)
		}
		if len(e.liveNotes) >= clapNoteQueueCap-clapNoteReleaseReserve {
			e.droppedAttacks.Add(1)
			return false
		}
		e.liveNotes = append(e.liveNotes, clap.Event{
			Kind: clap.EventMIDI, FrameOffset: frameOffset, ID: noteID, MIDI: [3]byte{0x90, note, velocity},
		})
		e.active[key] = e.allocActiveLocked(note, noteID, frameOffset)
		return true
	}

	// Note-off.
	prev, ok := e.active[key]
	if !ok {
		// No owned attack: it was rejected, already released by a
		// bypass/detach transition, or never reached this slot.
		// Nothing is sounding for it, so nothing must be queued.
		return true
	}
	if !prev.delivered {
		// Short hit: the attack is still pending in this block, so
		// deliver BOTH it and its release, in chronological order.
		// The release keeps its own frameOffset, bumped to
		// attack+1 when it would otherwise share or precede the
		// attack offset. The attack is never erased.
		rel := clap.Event{Kind: clap.EventMIDI, FrameOffset: bumpReleaseOffset(frameOffset, prev.frameOffset), ID: noteID, MIDI: [3]byte{0x80, note, 0}}
		if !e.appendReleaseLocked(rel) {
			prev.releasePending = true
			e.panicPending.Store(true)
			return true
		}
		e.forgetActiveLocked(key)
		return true
	}
	if !e.appendReleaseLocked(clap.Event{Kind: clap.EventMIDI, FrameOffset: frameOffset, ID: noteID, MIDI: [3]byte{0x80, note, 0}}) {
		// Queue full: keep ownership and let drainNotes resume the
		// release on a later block instead of dropping it.
		prev.releasePending = true
		e.panicPending.Store(true)
		return true
	}
	e.forgetActiveLocked(key)
	return true
}

// tryAppendReleaseLocked queues a release without ever growing
// liveNotes. It evicts the oldest pending (undelivered) attack when
// the queue is full (evicted attacks never sounded, so they need no
// release; they are counted). It reports false when the queue is full
// of releases: the caller must keep the note's ownership and retry on
// a later block. Attach preallocates the storage; this function never
// grows the slice.
//
// There is deliberately NO dedupe scan (finding 3): ownership is
// deleted when a release is accepted, so an owned note's release is
// never already queued by a retry, and two owners sharing one wire
// identity (a live note and a tapped note on the same key/ID) each
// own a release that must both be delivered.
func (e *clapSlotEntry) tryAppendReleaseLocked(ev clap.Event) bool {
	for len(e.liveNotes) >= cap(e.liveNotes) {
		if !e.evictOldestPendingAttackLocked() {
			break
		}
	}
	if len(e.liveNotes) >= cap(e.liveNotes) {
		return false
	}
	e.liveNotes = append(e.liveNotes, ev)
	return true
}

// canAppendReleasesLocked reports whether n more releases fit,
// evicting oldest pending attacks first. It makes no queue entry, so
// callers can check a whole chord all-or-nothing before queueing any
// of it (finding 2).
func (e *clapSlotEntry) canAppendReleasesLocked(n int) bool {
	for len(e.liveNotes)+n > cap(e.liveNotes) {
		if !e.evictOldestPendingAttackLocked() {
			break
		}
	}
	return len(e.liveNotes)+n <= cap(e.liveNotes)
}

// appendReleaseLocked is tryAppendReleaseLocked for callers that queue a
// release whose ownership they delete only on success. It never grows
// the slice on the audio path.
func (e *clapSlotEntry) appendReleaseLocked(ev clap.Event) bool {
	return e.tryAppendReleaseLocked(ev)
}

// resumeMarkedReleasesLocked queues releases for delivered attacks
// whose release is still owed (releasePending), deleting ownership only
// on acceptance, in ascending (id, note) order over preallocated
// scratch (finding 4). noteMu must be held. When no marked attack
// remains the panic flag is cleared here; the tapped side resumes in
// the same drainNotes lock (finding 3) and re-sets the flag if it is
// still incomplete.
func (e *clapSlotEntry) resumeMarkedReleasesLocked() {
	marked := false
	remaining := false
	for _, packed := range e.sortedActiveKeysLocked() {
		k := unpackClapNoteKey(packed)
		a, ok := e.active[k]
		if !ok || !a.releasePending {
			continue
		}
		marked = true
		if e.tryAppendReleaseLocked(clap.Event{Kind: clap.EventMIDI, ID: k.id, MIDI: [3]byte{0x80, k.note, 0}}) {
			e.forgetActiveLocked(k)
		} else {
			remaining = true
		}
	}
	if !marked || !remaining {
		e.panicPending.Store(false)
	}
}

func (e *clapSlotEntry) evictOldestPendingAttackLocked() bool {
	for i, ev := range e.liveNotes {
		if ev.Kind == clap.EventMIDI && ev.MIDI[0] == 0x90 {
			e.liveNotes = append(e.liveNotes[:i], e.liveNotes[i+1:]...)
			e.forgetActiveLocked(clapNoteKey{id: ev.ID, note: ev.MIDI[1]})
			e.droppedAttacks.Add(1)
			return true
		}
	}
	return false
}

// bumpReleaseOffset preserves causal order for a release closing an
// attack from the same block: a release offset at or before the
// attack offset is bumped to attack+1 (the render path clamps it to
// the block's last frame, where slice order still carries it after
// the attack).
func bumpReleaseOffset(off, attackOff uint32) uint32 {
	if off <= attackOff {
		return attackOff + 1
	}
	return off
}

// allocActiveLocked returns a pooled active-note record (zero
// allocation once the slab/free list are primed). noteMu must be held.
func (e *clapSlotEntry) allocActiveLocked(note uint8, id uint32, frameOffset uint32) *clapActiveNote {
	if n := len(e.activeFree); n > 0 {
		a := e.activeFree[n-1]
		e.activeFree = e.activeFree[:n-1]
		*a = clapActiveNote{note: note, id: id, frameOffset: frameOffset}
		return a
	}
	if e.activeSlabUsed >= len(e.activeSlab) {
		size := 2 * len(e.activeSlab)
		if size == 0 {
			size = 64
		}
		e.activeSlab = make([]clapActiveNote, size)
		e.activeSlabUsed = 0
	}
	a := &e.activeSlab[e.activeSlabUsed]
	e.activeSlabUsed++
	*a = clapActiveNote{note: note, id: id, frameOffset: frameOffset}
	return a
}

// forgetActiveLocked deletes ownership for key and recycles its pooled
// record. noteMu must be held. The record is reset before reuse, so
// foreign records installed directly by older callers/tests are safe.
func (e *clapSlotEntry) forgetActiveLocked(key clapNoteKey) {
	a, ok := e.active[key]
	if !ok {
		return
	}
	delete(e.active, key)
	*a = clapActiveNote{}
	e.activeFree = append(e.activeFree, a)
}

func (e *clapSlotEntry) lockPending() {
	for !e.pendingMu.CompareAndSwap(0, 1) {
	}
}

func (e *clapSlotEntry) unlockPending() { e.pendingMu.Store(0) }

// pushPending offers req to the lock-free ring under the brief
// pending spinlock; it never takes noteMu. False means the ring is
// full and the caller must fall back to the blocking noteMu path.
func (e *clapSlotEntry) pushPending(req clapPendingNote) bool {
	e.lockPending()
	defer e.unlockPending()
	if e.pendingTail-e.pendingHead >= clapRingCap {
		return false
	}
	e.pending[e.pendingTail&(clapRingCap-1)] = req
	e.pendingTail++
	return true
}

// mergePendingLocked replays ring requests in FIFO order under
// noteMu. The ring segment is first copied into preallocated
// scratch and the head advanced under the pending spinlock, so
// producers are unblocked while the noteMu-held replay runs;
// requests pushed during replay belong to the next merge.
func (e *clapSlotEntry) mergePendingLocked() {
	e.lockPending()
	n := e.pendingTail - e.pendingHead
	if n == 0 {
		e.unlockPending()
		return
	}
	if uint64(cap(e.pendingScratch)) < n {
		e.pendingScratch = make([]clapPendingNote, 0, n)
	}
	e.pendingScratch = e.pendingScratch[:0]
	for i := uint64(0); i < n; i++ {
		e.pendingScratch = append(e.pendingScratch, e.pending[(e.pendingHead+i)&(clapRingCap-1)])
	}
	e.pendingHead = e.pendingTail
	e.unlockPending()
	for _, req := range e.pendingScratch {
		if req.kind == 1 {
			e.applyMIDILocked(req.frameOffset, req.noteID, req.midi)
		} else {
			e.applyNoteLocked(req.note, req.velocity, req.on, req.noteID, req.frameOffset)
		}
	}
}

// releaseAllLocked drops every pending attack and queues a note-off for
// every delivered attack, in ascending (id, note) order over
// preallocated scratch (finding 4). It returns the note-offs it queued
// in the entry's scratch buffer: the slice aliases scratchOffs and is
// valid only until the next releaseAllLocked. Pending releases already
// queued keep their place ahead of the new ones.
func (e *clapSlotEntry) releaseAllLocked() []clap.Event {
	e.mergePendingLocked()
	kept := e.liveNotes[:0]
	// liveNotes may only contain note events; pending attacks are
	// dropped, pending releases are kept in order.
	for _, ev := range e.liveNotes {
		if ev.Kind == clap.EventMIDI && ev.MIDI[0] == 0x90 {
			e.droppedAttacks.Add(1)
			continue
		}
		kept = append(kept, ev)
	}
	e.liveNotes = kept
	// Pending attacks just dropped need no release; forget them.
	for k, a := range e.active {
		if !a.delivered {
			e.forgetActiveLocked(k)
		}
	}
	offs := e.scratchOffs[:0]
	for _, packed := range e.sortedActiveKeysLocked() {
		k := unpackClapNoteKey(packed)
		a, ok := e.active[k]
		if !ok || !a.delivered {
			continue
		}
		ev := clap.Event{Kind: clap.EventMIDI, ID: k.id, MIDI: [3]byte{0x80, k.note, 0}}
		if e.tryAppendReleaseLocked(ev) {
			offs = append(offs, ev)
			e.forgetActiveLocked(k)
		} else {
			// Keep ownership; drainNotes resumes the release.
			a.releasePending = true
			e.panicPending.Store(true)
		}
	}
	e.scratchOffs = offs
	return offs
}

// releaseAllNotes releases every owned attack (see releaseAllLocked).
func (e *clapSlotEntry) releaseAllNotes() []clap.Event {
	e.noteMu.Lock()
	defer e.noteMu.Unlock()
	return e.releaseAllLocked()
}

// packClapNoteKey packs a note key so ascending order is (id, note).
func packClapNoteKey(k clapNoteKey) uint64 {
	return uint64(k.id)<<8 | uint64(k.note)
}

func unpackClapNoteKey(packed uint64) clapNoteKey {
	return clapNoteKey{id: uint32(packed >> 8), note: uint8(packed)}
}

// sortedActiveKeysLocked returns every active key packed, ascending,
// in the entry's preallocated scratch. noteMu must be held. The
// result aliases scratchKeys and must be consumed before the next
// call. Zero allocations once the scratch has grown to fit.
func (e *clapSlotEntry) sortedActiveKeysLocked() []uint64 {
	keys := e.scratchKeys[:0]
	for k := range e.active {
		keys = append(keys, packClapNoteKey(k))
	}
	slices.Sort(keys)
	e.scratchKeys = keys
	return keys
}

func (e *clapSlotEntry) activeNoteCount() int {
	e.noteMu.Lock()
	defer e.noteMu.Unlock()
	return len(e.active)
}

// DroppedAttacks reports attacks rejected or evicted by this entry.
func (e *clapSlotEntry) DroppedAttacks() uint64 { return e.droppedAttacks.Load() }

func (e *clapSlotEntry) drainNotes(dst []clap.Event) []clap.Event {
	dst, _, _ = e.drainNotesTapped(dst, nil)
	return dst
}

// drainNotesTapped is drainNotes plus the tapped panic resume
// (finding 3): the caller expands its tapped chords into releases
// (in sorted order, grouped with final markers; see
// Player.buildPanicTapReleases) before the call, and this function
// queues them under the same single noteMu hold that drains the
// queue and resumes marked releases, all-or-nothing per chord
// (finding 2). It returns how many of the tapped releases were
// consumed (whole chords only); the caller deletes tapped ownership
// for consumed chords after the lock is released — that map is
// render-goroutine owned, so no second lock is taken on the block.
// Resumed releases stay queued for the next drain.
//
// A retired entry (done) never takes a tapped release: Attach sets
// done before taking prev.noteMu for the queue move, so under the
// lock either the release was queued before the move and moved with
// the queue, or the drain sees done, queues no tapped release, and
// reports consumed=0 — ownership stays with the player for the new
// entry's next block. Releases already queued in the entry still
// drain normally. The bypass flag is read under the same noteMu
// hold and returned, so the caller filters the drained block with
// the value from the same critical section as the drain (finding 6:
// SetBypass stores bypass under noteMu).
func (e *clapSlotEntry) drainNotesTapped(dst []clap.Event, tapped []clapTappedRelease) ([]clap.Event, int, bool) {
	e.noteMu.Lock()
	e.mergePendingLocked()
	bypassed := e.bypass.Load()
	if len(e.liveNotes) > 0 {
		dst = append(dst, e.liveNotes...)
		for _, ev := range e.liveNotes {
			if ev.Kind == clap.EventMIDI && ev.MIDI[0] == 0x90 {
				if a, ok := e.active[clapNoteKey{id: ev.ID, note: ev.MIDI[1]}]; ok {
					a.delivered = true
				}
			}
		}
		e.liveNotes = e.liveNotes[:0]
	}
	// Resume releases a full queue deferred: the queue was just
	// emptied above, under the lock drainNotes already holds, so the
	// continuation needs no new lock on the callback. Resumed releases
	// stay queued for the next drain (dst was already filled).
	if e.panicPending.Load() {
		e.resumeMarkedReleasesLocked()
	}
	consumed := 0
	if !e.done.Load() {
		consumed = e.queueTappedReleasesLocked(tapped)
		if consumed < len(tapped) {
			e.panicPending.Store(true)
		}
	}
	e.noteMu.Unlock()
	return dst, consumed, bypassed
}

// queueTappedReleasesLocked queues tapped release groups (each ending
// in a final marker) all-or-nothing per chord, in the order given
// (ascending NoteID). It returns the number of releases consumed —
// whole chords only. noteMu must be held.
func (e *clapSlotEntry) queueTappedReleasesLocked(tapped []clapTappedRelease) int {
	consumed := 0
	for start := 0; start < len(tapped); {
		end := start + 1
		for end < len(tapped) && !tapped[end-1].final {
			end++
		}
		if !e.canAppendReleasesLocked(end - start) {
			break
		}
		for _, tr := range tapped[start:end] {
			e.liveNotes = append(e.liveNotes, tr.ev)
		}
		consumed = end
		start = end
	}
	return consumed
}

// requeueReleases puts the MIDI releases of a drained block back at
// the FRONT of the entry queue after the device rejected that block
// (finding 8: ownership was already deleted when each release was
// queued, so dropping the block would strand the note). A new attack
// of the same identity may have been queued while the failing Render
// ran; the retried releases are already late, so they go ahead of it
// at FrameOffset 0. The queue shifts right inside its preallocated
// capacity. It reports false when the queue still cannot take every
// release; the caller then resets the device, which closes voices
// itself.
func (e *clapSlotEntry) requeueReleases(events []clap.Event) bool {
	e.noteMu.Lock()
	defer e.noteMu.Unlock()
	n := 0
	for _, ev := range events {
		if ev.Kind == clap.EventMIDI && ev.MIDI[0]&0xf0 == 0x80 {
			n++
		}
	}
	if n == 0 {
		return true
	}
	for len(e.liveNotes)+n > cap(e.liveNotes) {
		if !e.evictOldestPendingAttackLocked() {
			break
		}
	}
	if len(e.liveNotes)+n > cap(e.liveNotes) {
		return false
	}
	oldLen := len(e.liveNotes)
	e.liveNotes = e.liveNotes[:oldLen+n]
	copy(e.liveNotes[n:], e.liveNotes[:oldLen])
	i := 0
	for _, ev := range events {
		if ev.Kind == clap.EventMIDI && ev.MIDI[0]&0xf0 == 0x80 {
			ev.FrameOffset = 0
			e.liveNotes[i] = ev
			i++
		}
	}
	return true
}

type clapBridgeSnapshot struct {
	generation uint64
	entries    []*clapSlotEntry
}

// CLAPBridge connects liveplay.Player's audio reader to out-of-process
// host/clap worker slots per track.
type CLAPBridge struct {
	mu      sync.Mutex
	slots   map[string]*clapSlotEntry
	snap    atomic.Pointer[clapBridgeSnapshot]
	nextGen uint64
	snapGen uint64
}

// NewCLAPBridge creates an empty bridge for attaching live CLAP slots to tracks.
func NewCLAPBridge() *CLAPBridge {
	b := &CLAPBridge{slots: make(map[string]*clapSlotEntry)}
	b.snap.Store(&clapBridgeSnapshot{})
	return b
}

func (b *CLAPBridge) rebuildSnapshotLocked() {
	entries := make([]*clapSlotEntry, 0, len(b.slots))
	for _, entry := range b.slots {
		entries = append(entries, entry)
	}
	b.snapGen++
	b.snap.Store(&clapBridgeSnapshot{generation: b.snapGen, entries: entries})
}

// Attach binds a persistent clap.Slot to a score track, closing any prior slot
// on that same track unless replaceSlot == old.Slot.
func (b *CLAPBridge) Attach(spec CLAPSlotSpec) error {
	if b == nil {
		return fmt.Errorf("clap bridge is nil")
	}
	if spec.Track == "" {
		return fmt.Errorf("track is required")
	}
	if spec.Slot == nil {
		return fmt.Errorf("clap slot is required")
	}
	entry := &clapSlotEntry{
		track:      spec.Track,
		mode:       spec.Mode,
		slot:       spec.Slot,
		device:     spec.Slot,
		pluginPath: spec.PluginPath,
		pluginID:   spec.PluginID,
		pluginName: spec.PluginName,
		// Preallocate so the panic path's tap releases append into
		// spare capacity instead of growing on the render goroutine.
		liveNotes:   make([]clap.Event, 0, clapNoteQueueCap+clapTapReleaseReserve),
		scratchKeys: make([]uint64, 0, clapNoteQueueCap),
		scratchOffs: make([]clap.Event, 0, clapNoteReleaseReserve),
		// Preallocate active-note storage so steady-state live
		// queue/drain never allocates (pooled slab + map buckets).
		active:         make(map[clapNoteKey]*clapActiveNote, 128),
		activeSlab:     make([]clapActiveNote, 128),
		activeFree:     make([]*clapActiveNote, 0, 128),
		pendingScratch: make([]clapPendingNote, 0, 64),
	}
	entry.bypass.Store(spec.Bypass)

	b.mu.Lock()
	b.nextGen++
	entry.generation = b.nextGen
	prev := b.slots[spec.Track]
	if prev != nil && prev.slot == spec.Slot {
		// Finding 5: the same slot keeps sounding under the new entry.
		// Transfer BEFORE publishing the new entry: queue prev's
		// releases at the front of the new entry's queue and carry
		// over still-owed ownership, so no attack queued on the new
		// entry can precede a transferred release. prev's queue and
		// ownership are cleared under prev.noteMu across the copy, so
		// an old-snapshot drain cannot deliver the same releases a
		// second time or race the copy. b.mu is held throughout (lock
		// order b.mu -> noteMu, as in SetBypass); snapshot readers
		// still see prev until the rebuild below.
		prev.done.Store(true)
		prev.releaseAllNotes() // drops pending attacks; queues delivered releases (queued releases are transferred below)
		prev.noteMu.Lock()
		entry.noteMu.Lock()
		if entry.active == nil {
			entry.active = make(map[clapNoteKey]*clapActiveNote)
		}
		for _, ev := range prev.liveNotes {
			if ev.Kind == clap.EventMIDI && ev.MIDI[0] == 0x80 {
				entry.liveNotes = append(entry.liveNotes, ev)
			}
		}
		for k, a := range prev.active {
			if a.delivered {
				cp := *a
				na := entry.allocActiveLocked(k.note, k.id, a.frameOffset)
				*na = cp
				entry.active[k] = na
				if cp.releasePending {
					entry.panicPending.Store(true)
				}
			}
		}
		prev.liveNotes = prev.liveNotes[:0]
		clear(prev.active)
		entry.noteMu.Unlock()
		prev.noteMu.Unlock()
		b.slots[spec.Track] = entry
		b.rebuildSnapshotLocked()
		b.mu.Unlock()
		return nil
	}
	b.slots[spec.Track] = entry
	b.rebuildSnapshotLocked()
	b.mu.Unlock()

	if prev != nil && prev != entry {
		prev.done.Store(true)
		prev.releaseAllNotes()
		if dev := prev.dev(); dev != nil && prev.slot != spec.Slot {
			_ = dev.Close()
		}
	}
	return nil
}

// Detach removes and closes any live CLAP slot attached to track.
func (b *CLAPBridge) Detach(track string) bool {
	return b.detach(track, 0)
}

// DetachIfGeneration closes only the live slot captured by a completed freeze.
func (b *CLAPBridge) DetachIfGeneration(track string, generation uint64) bool {
	return generation != 0 && b.detach(track, generation)
}

func (b *CLAPBridge) detach(track string, generation uint64) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	prev, ok := b.slots[track]
	ok = ok && (generation == 0 || prev.generation == generation)
	if ok {
		delete(b.slots, track)
		b.rebuildSnapshotLocked()
	}
	b.mu.Unlock()
	if ok {
		prev.done.Store(true)
		prev.releaseAllNotes()
		if dev := prev.dev(); dev != nil {
			_ = dev.Close()
		}
	}
	return ok
}

// Slot returns the active clap.Slot for track, if any.
func (b *CLAPBridge) Slot(track string) (*clap.Slot, CLAPMode, bool) {
	slot, mode, generation := b.SlotWithGeneration(track)
	return slot, mode, generation != 0
}

// SlotWithGeneration snapshots the identity as well as the mode so a later
// detach cannot accidentally close a replacement installed during rendering.
func (b *CLAPBridge) SlotWithGeneration(track string) (*clap.Slot, CLAPMode, uint64) {
	if b != nil {
		b.mu.Lock()
		defer b.mu.Unlock()
		if entry := b.slots[track]; entry != nil {
			return entry.slot, entry.mode, entry.generation
		}
	}
	return nil, 0, 0
}

// SetBypass toggles bypass for an attached track slot.
func (b *CLAPBridge) SetBypass(track string, bypass bool) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	entry, ok := b.slots[track]
	b.mu.Unlock()
	if !ok {
		return false
	}
	entry.noteMu.Lock()
	entry.bypass.Store(bypass)
	if bypass {
		// Resolve ownership now: pending attacks are dropped and
		// delivered attacks get queued releases, which the render
		// path still delivers while bypassed.
		entry.releaseAllLocked()
	}
	entry.noteMu.Unlock()
	return true
}

// ClearLastError clears any recorded error message on a track slot (for example after Restart).
func (b *CLAPBridge) ClearLastError(track string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	entry, ok := b.slots[track]
	b.mu.Unlock()
	if ok {
		entry.setError("")
	}
}

// QueueNote queues a live MIDI note on/off for a track's CLAP instrument slot.
func (b *CLAPBridge) QueueNote(track string, note, velocity uint8, on bool, noteID uint32) bool {
	return b.QueueNoteAt(track, note, velocity, on, noteID, 0)
}

// QueueNoteAt is QueueNote preserving the intra-block frameOffset
// of the note on/off event.
func (b *CLAPBridge) QueueNoteAt(track string, note, velocity uint8, on bool, noteID uint32, frameOffset uint32) bool {
	if b == nil {
		return false
	}
	snap := b.snap.Load()
	if snap == nil {
		return false
	}
	for _, entry := range snap.entries {
		if entry.track == track && entry.mode == CLAPModeInstrument {
			return entry.queueNoteAt(note, velocity, on, noteID, frameOffset)
		}
	}
	return false
}

// QueueMIDIAt queues a raw MIDI expression event (CC, pitch-bend,
// channel pressure) for a track's CLAP instrument slot, preserving
// frameOffset.
func (b *CLAPBridge) QueueMIDIAt(track string, frameOffset uint32, id uint32, midi [3]byte) bool {
	if b == nil {
		return false
	}
	snap := b.snap.Load()
	if snap == nil {
		return false
	}
	for _, entry := range snap.entries {
		if entry.track == track && entry.mode == CLAPModeInstrument {
			return entry.queueMIDIAt(frameOffset, id, midi)
		}
	}
	return false
}

// HasInstrument reports whether track has an attached CLAP instrument slot.
func (b *CLAPBridge) HasInstrument(track string) bool {
	if b == nil {
		return false
	}
	snap := b.snap.Load()
	if snap == nil {
		return false
	}
	for _, entry := range snap.entries {
		if entry.track == track && entry.mode == CLAPModeInstrument {
			return true
		}
	}
	return false
}

// Status returns a snapshot of all attached track slots.
func (b *CLAPBridge) Status() map[string]CLAPSlotStatus {
	out := make(map[string]CLAPSlotStatus)
	if b == nil {
		return out
	}
	b.mu.Lock()
	entries := make([]*clapSlotEntry, 0, len(b.slots))
	for _, entry := range b.slots {
		entries = append(entries, entry)
	}
	b.mu.Unlock()
	for _, entry := range entries {
		var state clap.SlotState = clap.StateClosed
		var crashCount uint64
		lastErr := entry.getError()
		if dev := entry.dev(); dev != nil {
			state = dev.State()
			crashCount = dev.CrashCount()
			if lastErr == "" && state == clap.StateCrashed {
				lastErr = dev.LastError()
			}
		}
		dropped := entry.DroppedAttacks()
		var latencyFrames uint32
		var pipelineLatency int
		var jitter *clap.SlotJitterStats
		if slot, ok := entry.dev().(*clap.Slot); ok && slot != nil {
			dropped += slot.DroppedEvents()
			latencyFrames = slot.Info().LatencyFrames
			pipelineLatency = int(slot.PipelineLatencyFrames(0))
			if j := slot.JitterStats(); j.Blocks > 0 || j.PipelineUnderruns > 0 || j.PipelineStaleReplies > 0 || j.PipelineDroppedBlocks > 0 || j.PipelineWorkerErrors > 0 {
				jitter = &j
			}
		}
		out[entry.track] = CLAPSlotStatus{
			Track:                 entry.track,
			Mode:                  entry.mode.String(),
			PluginPath:            entry.pluginPath,
			PluginID:              entry.pluginID,
			PluginName:            entry.pluginName,
			Active:                state == clap.StateReady && !entry.bypass.Load(),
			Bypass:                entry.bypass.Load(),
			State:                 state.String(),
			CrashCount:            crashCount,
			LastError:             lastErr,
			Generation:            entry.generation,
			ActiveNotes:           entry.activeNoteCount(),
			DroppedEvents:         dropped,
			LatencyFrames:         latencyFrames,
			PipelineLatencyFrames: pipelineLatency,
			Jitter:                jitter,
		}
	}
	return out
}

// DroppedEvents reports attacks rejected or dropped for a track's slot,
// including drops counted inside the underlying clap.Slot.
func (b *CLAPBridge) DroppedEvents(track string) uint64 {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	entry, ok := b.slots[track]
	b.mu.Unlock()
	if !ok {
		return 0
	}
	dropped := entry.DroppedAttacks()
	if slot, ok := entry.dev().(*clap.Slot); ok && slot != nil {
		dropped += slot.DroppedEvents()
	}
	return dropped
}

// Close detaches and closes every CLAP slot owned by the bridge.
func (b *CLAPBridge) Close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	entries := make([]*clapSlotEntry, 0, len(b.slots))
	for k, entry := range b.slots {
		entries = append(entries, entry)
		delete(b.slots, k)
	}
	b.rebuildSnapshotLocked()
	b.mu.Unlock()
	for _, entry := range entries {
		entry.done.Store(true)
		entry.releaseAllNotes()
		if dev := entry.dev(); dev != nil {
			_ = dev.Close()
		}
	}
}

// Tap events per block are bounded like the slot queue: attacks stop
// below the cap so their releases always fit, and releases may exceed
// it (the slot drops excess attacks, never releases, beyond its limit).
const (
	clapTapEventCap       = 4096
	clapTapReleaseReserve = 128
)

// clapTappedRelease is one tapped chord key's panic release plus the
// NoteID that owns it; final marks the chord's last key, grouping
// releases all-or-nothing (findings 2 and 3).
type clapTappedRelease struct {
	ev    clap.Event
	id    int64
	final bool
}

// clapTapKeySlot stores one tapped chord's keys in preallocated
// render-state storage (max 4 keys per tap), avoiding a per-note
// heap slice in onCLAPNoteTap.
type clapTapKeySlot struct {
	id   int64
	keys [4]uint8
	used bool
}

type clapRenderState struct {
	timing      pluginClock
	bridge      atomic.Pointer[CLAPBridge]
	taps        [blockFrames]engine.TapFrame
	tapEngine   *engine.Engine
	tapEvents   [engine.MaxTracks][]clap.Event
	activeNotes [engine.MaxTracks]map[int64][]uint8
	tapKeySlots [engine.MaxTracks][64]clapTapKeySlot
	// panicTapPending marks tracks whose tapped panic releases could
	// not all be queued yet; renderCLAPSlots resumes them inside
	// drainNotes (finding 3). Render-goroutine owned.
	panicTapPending [engine.MaxTracks]bool
	// panicTapIDs / tappedReleases are preallocated scratch for the
	// sorted tapped panic resume (findings 3 and 4). Render-goroutine
	// owned; grown once in New, reused every block.
	panicTapIDs    []int64
	tappedReleases []clapTappedRelease
	inL, inR       [blockFrames]float32
	outL, outR     [blockFrames]float32
	blockEvents    []clap.Event
	droppedTaps    atomic.Uint64
}

// releaseAllInstrumentNotes queues a release for every delivered attack
// owned by this bridge's instrument entries.
func (b *CLAPBridge) releaseAllInstrumentNotes() {
	if b == nil {
		return
	}
	snap := b.snap.Load()
	if snap == nil {
		return
	}
	for _, entry := range snap.entries {
		if entry.mode == CLAPModeInstrument {
			entry.releaseAllNotes()
		}
	}
}

// SetCLAPBridge installs or removes the live CLAP preview bridge on this Player.
func (p *Player) SetCLAPBridge(bridge *CLAPBridge) {
	if old := p.clap.bridge.Load(); old != nil && old != bridge {
		old.releaseAllInstrumentNotes()
	}
	p.clap.bridge.Store(bridge)
}

// CLAPBridge returns the currently attached CLAPBridge, if any.
func (p *Player) CLAPBridge() *CLAPBridge {
	return p.clap.bridge.Load()
}

func (p *Player) hasCLAPInstrumentTrack(track string) bool {
	bridge := p.clap.bridge.Load()
	return bridge != nil && bridge.HasInstrument(track)
}

func (p *Player) queueCLAPNote(track string, note, velocity uint8, on bool, noteID uint16) bool {
	return p.queueCLAPNoteAt(track, note, velocity, on, noteID, 0)
}

// queueCLAPNoteAt preserves the intra-block frameOffset of a live note.
func (p *Player) queueCLAPNoteAt(track string, note, velocity uint8, on bool, noteID uint16, frameOffset uint32) bool {
	bridge := p.clap.bridge.Load()
	if bridge == nil {
		return false
	}
	return bridge.QueueNoteAt(track, note, velocity, on, uint32(noteID), frameOffset)
}

func (p *Player) activeCLAPEntries() []*clapSlotEntry {
	bridge := p.clap.bridge.Load()
	if bridge == nil {
		return nil
	}
	snap := bridge.snap.Load()
	if snap == nil || len(snap.entries) == 0 {
		return nil
	}
	return snap.entries
}

func (p *Player) prepareCLAPEngine(entries []*clapSlotEntry) {
	if len(entries) == 0 {
		if p.clap.tapEngine != nil {
			p.clap.tapEngine.SetNoteTap(nil)
			p.clap.tapEngine = nil
		}
		for t := range p.clap.activeNotes {
			clear(p.clap.activeNotes[t])
		}
		return
	}
	hasInstrument := false
	for _, entry := range entries {
		if entry.mode == CLAPModeInstrument && !entry.bypass.Load() {
			hasInstrument = true
			break
		}
	}
	for t := range p.clap.tapEvents {
		p.clap.tapEvents[t] = p.clap.tapEvents[t][:0]
	}
	if hasInstrument {
		if p.clap.tapEngine != p.current.Engine {
			for t := range p.clap.activeNotes {
				p.flushCLAPTapReleases(uint8(t))
			}
			p.clap.tapEngine = p.current.Engine
		}
		p.current.Engine.SetNoteTap(p.onCLAPNoteTap)
	} else if p.clap.tapEngine != nil {
		p.clap.tapEngine.SetNoteTap(nil)
		p.clap.tapEngine = nil
	}
	if names := p.current.trackNames; names != nil {
		for _, entry := range entries {
			if entry.mode == CLAPModeInstrument && entry.bypass.Load() {
				if idx, ok := names.trackIndex(entry.track); ok && int(idx) < engine.MaxTracks {
					p.flushCLAPTapReleases(idx)
				}
			}
		}
	}
}

// flushCLAPTapReleases turns every tapped attack still owned for track
// into a queued note-off and forgets it, so a bypass, detach or engine
// swap can never leave a tapped voice sounding in the plugin.
func (p *Player) flushCLAPTapReleases(track uint8) {
	if int(track) >= engine.MaxTracks {
		return
	}
	owned := p.clap.activeNotes[track]
	if len(owned) == 0 {
		return
	}
	for _, id := range p.sortedPanicTapIDs(owned) {
		keys := owned[id]
		delete(owned, id)
		baseID := uint32(id & 0x0fffffff)
		if baseID == 0 && len(keys) > 0 {
			baseID = uint32(keys[0]) + 1
		}
		for i, key := range keys {
			eid := baseID
			if len(keys) > 1 {
				eid = (baseID << 2) | uint32(i)
				if eid == 0 {
					eid = uint32(key) + 1
				}
			}
			p.clap.tapEvents[track] = append(p.clap.tapEvents[track], clap.Event{
				Kind: clap.EventMIDI, ID: eid, MIDI: [3]byte{0x80, key, 0},
			})
		}
	}
}

// tapKeyStorage returns keys backed by a preallocated slot (zero
// allocation once a slot is free); it falls back to a heap slice only
// when all 64 slots for the track are live.
func (p *Player) tapKeyStorage(track uint8, id int64, keys []uint8) []uint8 {
	if int(track) < engine.MaxTracks {
		slots := p.clap.tapKeySlots[track][:]
		owned := p.clap.activeNotes[track]
		for i := range slots {
			s := &slots[i]
			if s.used && s.id == id {
				if _, ok := owned[id]; ok {
					copy(s.keys[:], keys)
					return s.keys[:len(keys)]
				}
			}
		}
		for i := range slots {
			s := &slots[i]
			if !s.used {
				s.used = true
				s.id = id
				copy(s.keys[:], keys)
				return s.keys[:len(keys)]
			}
		}
	}
	return append([]uint8(nil), keys...)
}

func (p *Player) releaseTapKeyStorage(track uint8, id int64) {
	if int(track) >= engine.MaxTracks {
		return
	}
	slots := p.clap.tapKeySlots[track][:]
	for i := range slots {
		if slots[i].used && slots[i].id == id {
			slots[i].used = false
			return
		}
	}
}

func (p *Player) onCLAPNoteTap(track uint8, ev seq.Event) {
	if int(track) >= engine.MaxTracks {
		return
	}
	offset := uint32(0)
	if ev.Offset > 0 {
		offset = uint32(ev.Offset)
	}
	switch ev.Kind {
	case seq.NoteOn:
		count := int(ev.NoteCount)
		var keys [4]uint8
		if count <= 0 {
			count = 1
			keys[0] = ev.Note
		} else {
			if count > 4 {
				count = 4
			}
			copy(keys[:], ev.Notes[:count])
		}
		vel := ev.Velocity
		if vel == 0 {
			vel = 100
		}
		if len(p.clap.tapEvents[track])+count > clapTapEventCap-clapTapReleaseReserve {
			p.clap.droppedTaps.Add(1)
			return
		}
		if p.clap.activeNotes[track] == nil {
			p.clap.activeNotes[track] = make(map[int64][]uint8, 8)
		}
		p.clap.activeNotes[track][ev.NoteID] = p.tapKeyStorage(track, ev.NoteID, keys[:count])
		baseID := uint32(ev.NoteID & 0x0fffffff)
		if baseID == 0 {
			baseID = uint32(keys[0]) + 1
		}
		for i := 0; i < count; i++ {
			id := baseID
			if count > 1 {
				id = (baseID << 2) | uint32(i)
				if id == 0 {
					id = uint32(keys[i]) + 1
				}
			}
			p.clap.tapEvents[track] = append(p.clap.tapEvents[track], clap.Event{
				Kind:        clap.EventMIDI,
				FrameOffset: offset,
				ID:          id,
				MIDI:        [3]byte{0x90, keys[i], vel},
			})
		}
	case seq.NoteOff:
		keys := p.clap.activeNotes[track][ev.NoteID]
		if len(keys) == 0 {
			return
		}
		delete(p.clap.activeNotes[track], ev.NoteID)
		p.releaseTapKeyStorage(track, ev.NoteID)
		baseID := uint32(ev.NoteID & 0x0fffffff)
		if baseID == 0 {
			baseID = uint32(keys[0]) + 1
		}
		for i, key := range keys {
			id := baseID
			if len(keys) > 1 {
				id = (baseID << 2) | uint32(i)
				if id == 0 {
					id = uint32(key) + 1
				}
			}
			p.clap.tapEvents[track] = append(p.clap.tapEvents[track], clap.Event{
				Kind:        clap.EventMIDI,
				FrameOffset: offset,
				ID:          id,
				MIDI:        [3]byte{0x80, key, 0},
			})
		}
	}
}

func (p *Player) renderCLAPSlots(frames int, entries []*clapSlotEntry) {
	if frames <= 0 {
		return
	}
	names := p.current.trackNames
	pos := p.pluginPosition()
	for _, entry := range entries {
		dev := entry.dev()
		if dev == nil {
			continue
		}
		bypassed := entry.bypass.Load()
		trackIdx, ok := names.trackIndex(entry.track)
		switch entry.mode {
		case CLAPModeEffect:
			if bypassed {
				continue
			}
			if !ok || int(trackIdx) >= engine.MaxTracks {
				continue
			}
			inL := p.clap.inL[:frames]
			inR := p.clap.inR[:frames]
			outL := p.clap.outL[:frames]
			outR := p.clap.outR[:frames]
			for i := 0; i < frames; i++ {
				tap := p.clap.taps[i].Tracks[trackIdx]
				inL[i], inR[i] = tap.Left, tap.Right
			}
			if err := renderPlugin(dev, pos, nil, inL, inR, outL, outR); err != nil {
				entry.setError(err.Error())
				continue
			}
			entry.setError("")
			for i := 0; i < frames; i++ {
				p.left[i] += outL[i] - inL[i]
				p.right[i] += outR[i] - inR[i]
			}
		case CLAPModeInstrument:
			p.clap.blockEvents = p.clap.blockEvents[:0]
			if ok && int(trackIdx) < engine.MaxTracks && len(p.clap.tapEvents[trackIdx]) > 0 {
				// No bypass pre-filter here: the bypass value read at
				// the top of the loop is stale by drain time, and
				// filtering with it could drop an attack accepted
				// after bypass turned off (finding 6). The filter
				// below uses the value drainNotesTapped read under
				// noteMu in the same critical section as the drain.
				p.clap.blockEvents = append(p.clap.blockEvents, p.clap.tapEvents[trackIdx]...)
			}
			// Finding 3: resume tapped panic releases inside
			// drainNotes, under its single noteMu hold. The buffer is
			// expanded here (render-owned map, no lock needed) and
			// queued there; ownership for consumed chords is deleted
			// below, still without taking noteMu again.
			tapPending := ok && int(trackIdx) < engine.MaxTracks && p.clap.panicTapPending[trackIdx]
			var tapped []clapTappedRelease
			if tapPending {
				tapped = p.buildPanicTapReleases(trackIdx)
			}
			var tappedConsumed int
			var drainBypassed bool
			p.clap.blockEvents, tappedConsumed, drainBypassed = entry.drainNotesTapped(p.clap.blockEvents, tapped)
			bypassed = drainBypassed
			if tapPending {
				for _, tr := range tapped[:tappedConsumed] {
					if tr.final {
						delete(p.clap.activeNotes[trackIdx], tr.id)
					}
				}
				if tappedConsumed == len(tapped) {
					p.clap.panicTapPending[trackIdx] = false
				} else {
					entry.panicPending.Store(true)
				}
			}
			if bypassed {
				// Bypass queued releases for delivered attacks and
				// purged pending attacks; deliver the releases (and
				// nothing else) so no voice is left sounding, then
				// discard the rendered audio like any bypassed slot.
				kept := p.clap.blockEvents[:0]
				for _, ev := range p.clap.blockEvents {
					if ev.Kind == clap.EventMIDI && ev.MIDI[0] == 0x80 {
						kept = append(kept, ev)
					}
				}
				p.clap.blockEvents = kept
				if len(p.clap.blockEvents) == 0 {
					continue
				}
			}
			for i := range p.clap.blockEvents {
				if p.clap.blockEvents[i].FrameOffset >= uint32(frames) {
					p.clap.blockEvents[i].FrameOffset = uint32(frames - 1)
				}
			}
			outL := p.clap.outL[:frames]
			outR := p.clap.outR[:frames]
			if err := renderPlugin(dev, pos, p.clap.blockEvents, nil, nil, outL, outR); err != nil {
				entry.setError(err.Error())
				// Finding 8: ownership was deleted when these releases
				// were queued, so dropping the block strands the notes.
				// Re-queue its releases (they fit: the drain just
				// emptied the queue); if even that fails, reset the
				// device so its voices close.
				if !entry.requeueReleases(p.clap.blockEvents) {
					_ = dev.Reset()
				}
				continue
			}
			entry.setError("")
			if bypassed {
				continue
			}
			if p.performance != nil && ok && int(trackIdx) < engine.MaxTracks {
				p.performance.instrument(trackIdx, entry, p.clap.blockEvents)
			}
			for i := 0; i < frames; i++ {
				var dryL, dryR float32
				if ok && int(trackIdx) < engine.MaxTracks {
					tap := p.clap.taps[i].Tracks[trackIdx]
					dryL, dryR = tap.Left, tap.Right
				}
				p.left[i] += outL[i] - dryL
				p.right[i] += outR[i] - dryR
			}
		}
	}
}
