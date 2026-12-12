//go:build !tinygo

package liveplay

import (
	"fmt"
	"sort"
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

type clapActiveNote struct {
	note      uint8
	id        uint32
	delivered bool // its note-on has been drained toward the slot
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
	Track         string `json:"track"`
	Mode          string `json:"mode"`
	PluginPath    string `json:"plugin"`
	PluginID      string `json:"plugin_id"`
	PluginName    string `json:"plugin_name"`
	Active        bool   `json:"active"`
	Bypass        bool   `json:"bypass"`
	State         string `json:"state"`
	CrashCount    uint64 `json:"crash_count"`
	LastError     string `json:"last_error,omitempty"`
	Generation    uint64 `json:"generation,omitempty"`
	ActiveNotes   int    `json:"active_notes,omitempty"`
	DroppedEvents uint64 `json:"dropped_events,omitempty"`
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

	noteMu         sync.Mutex
	liveNotes      []clap.Event
	active         map[clapNoteKey]*clapActiveNote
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
	if noteID == 0 {
		noteID = uint32(note) + 1
	}
	key := clapNoteKey{id: noteID, note: note}
	attack := on && velocity > 0

	e.noteMu.Lock()
	defer e.noteMu.Unlock()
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
			e.active = make(map[clapNoteKey]*clapActiveNote)
		}
		if prev, ok := e.active[key]; ok {
			// Retrigger of the same identity: close the previous
			// attack first so it can never be left sounding.
			delete(e.active, key)
			if prev.delivered {
				e.appendReleaseLocked(clap.Event{Kind: clap.EventMIDI, ID: noteID, MIDI: [3]byte{0x80, note, 0}})
			} else {
				e.removePendingAttackLocked(key)
			}
		}
		if len(e.liveNotes) >= clapNoteQueueCap-clapNoteReleaseReserve {
			e.droppedAttacks.Add(1)
			return false
		}
		e.liveNotes = append(e.liveNotes, clap.Event{
			Kind: clap.EventMIDI, ID: noteID, MIDI: [3]byte{0x90, note, velocity},
		})
		e.active[key] = &clapActiveNote{note: note, id: noteID}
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
	delete(e.active, key)
	if !prev.delivered {
		// The attack never reached the slot; cancelling it is the
		// release. No note-off is owed.
		e.removePendingAttackLocked(key)
		return true
	}
	e.appendReleaseLocked(clap.Event{Kind: clap.EventMIDI, ID: noteID, MIDI: [3]byte{0x80, note, 0}})
	return true
}

// appendReleaseLocked queues a note-off, evicting the oldest pending
// (undelivered) attack when the queue is full. Evicted attacks never
// sounded, so dropping them needs no release; they are counted.
func (e *clapSlotEntry) appendReleaseLocked(ev clap.Event) {
	for len(e.liveNotes) >= clapNoteQueueCap {
		if !e.evictOldestPendingAttackLocked() {
			break
		}
	}
	e.liveNotes = append(e.liveNotes, ev)
}

func (e *clapSlotEntry) evictOldestPendingAttackLocked() bool {
	for i, ev := range e.liveNotes {
		if ev.Kind == clap.EventMIDI && ev.MIDI[0] == 0x90 {
			e.liveNotes = append(e.liveNotes[:i], e.liveNotes[i+1:]...)
			delete(e.active, clapNoteKey{id: ev.ID, note: ev.MIDI[1]})
			e.droppedAttacks.Add(1)
			return true
		}
	}
	return false
}

func (e *clapSlotEntry) removePendingAttackLocked(key clapNoteKey) {
	for i := len(e.liveNotes) - 1; i >= 0; i-- {
		ev := e.liveNotes[i]
		if ev.Kind == clap.EventMIDI && ev.MIDI[0] == 0x90 && ev.ID == key.id && ev.MIDI[1] == key.note {
			e.liveNotes = append(e.liveNotes[:i], e.liveNotes[i+1:]...)
			return
		}
	}
}

// releaseAllLocked drops every pending attack and queues a note-off for
// every delivered attack. It returns the note-offs it queued. Pending
// releases already queued keep their place ahead of the new ones.
func (e *clapSlotEntry) releaseAllLocked() []clap.Event {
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
	var offs []clap.Event
	if len(e.active) > 0 {
		keys := make([]clapNoteKey, 0, len(e.active))
		for k, a := range e.active {
			if a.delivered {
				keys = append(keys, k)
			}
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i].id != keys[j].id {
				return keys[i].id < keys[j].id
			}
			return keys[i].note < keys[j].note
		})
		for _, k := range keys {
			ev := clap.Event{Kind: clap.EventMIDI, ID: k.id, MIDI: [3]byte{0x80, k.note, 0}}
			offs = append(offs, ev)
			e.liveNotes = append(e.liveNotes, ev)
		}
		e.active = make(map[clapNoteKey]*clapActiveNote)
	}
	return offs
}

// releaseAllNotes releases every owned attack (see releaseAllLocked).
func (e *clapSlotEntry) releaseAllNotes() []clap.Event {
	e.noteMu.Lock()
	defer e.noteMu.Unlock()
	return e.releaseAllLocked()
}

func (e *clapSlotEntry) activeNoteCount() int {
	e.noteMu.Lock()
	defer e.noteMu.Unlock()
	return len(e.active)
}

// DroppedAttacks reports attacks rejected or evicted by this entry.
func (e *clapSlotEntry) DroppedAttacks() uint64 { return e.droppedAttacks.Load() }

func (e *clapSlotEntry) drainNotes(dst []clap.Event) []clap.Event {
	e.noteMu.Lock()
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
	e.noteMu.Unlock()
	return dst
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
	}
	entry.bypass.Store(spec.Bypass)

	b.mu.Lock()
	b.nextGen++
	entry.generation = b.nextGen
	prev := b.slots[spec.Track]
	b.slots[spec.Track] = entry
	b.rebuildSnapshotLocked()
	b.mu.Unlock()

	if prev != nil && prev != entry {
		prev.done.Store(true)
		releases := prev.releaseAllNotes()
		if prev.slot == spec.Slot && len(releases) > 0 {
			// The same slot keeps sounding under the new entry:
			// its releases go first, ahead of any new attack.
			entry.noteMu.Lock()
			entry.liveNotes = append(releases, entry.liveNotes...)
			entry.noteMu.Unlock()
		}
		if dev := prev.dev(); dev != nil && prev.slot != spec.Slot {
			_ = dev.Close()
		}
	}
	return nil
}

// Detach removes and closes any live CLAP slot attached to track.
func (b *CLAPBridge) Detach(track string) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	prev, ok := b.slots[track]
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
	if b == nil {
		return nil, 0, false
	}
	b.mu.Lock()
	entry, ok := b.slots[track]
	b.mu.Unlock()
	if !ok {
		return nil, 0, false
	}
	return entry.slot, entry.mode, true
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
	if b == nil {
		return false
	}
	snap := b.snap.Load()
	if snap == nil {
		return false
	}
	for _, entry := range snap.entries {
		if entry.track == track && entry.mode == CLAPModeInstrument {
			return entry.queueNote(note, velocity, on, noteID)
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
		if slot, ok := entry.dev().(*clap.Slot); ok && slot != nil {
			dropped += slot.DroppedEvents()
		}
		out[entry.track] = CLAPSlotStatus{
			Track:         entry.track,
			Mode:          entry.mode.String(),
			PluginPath:    entry.pluginPath,
			PluginID:      entry.pluginID,
			PluginName:    entry.pluginName,
			Active:        state == clap.StateReady && !entry.bypass.Load(),
			Bypass:        entry.bypass.Load(),
			State:         state.String(),
			CrashCount:    crashCount,
			LastError:     lastErr,
			Generation:    entry.generation,
			ActiveNotes:   entry.activeNoteCount(),
			DroppedEvents: dropped,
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

type clapRenderState struct {
	bridge      atomic.Pointer[CLAPBridge]
	taps        [blockFrames]engine.TapFrame
	tapEngine   *engine.Engine
	tapEvents   [engine.MaxTracks][]clap.Event
	activeNotes [engine.MaxTracks]map[int64][]uint8
	inL, inR    [blockFrames]float32
	outL, outR  [blockFrames]float32
	blockEvents []clap.Event
	droppedTaps atomic.Uint64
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
	bridge := p.clap.bridge.Load()
	if bridge == nil {
		return false
	}
	return bridge.QueueNote(track, note, velocity, on, uint32(noteID))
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
	ids := make([]int64, 0, len(owned))
	for id := range owned {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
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
		stored := append([]uint8(nil), keys[:count]...)
		p.clap.activeNotes[track][ev.NoteID] = stored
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
			if err := dev.Render(nil, inL, inR, outL, outR); err != nil {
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
				for _, ev := range p.clap.tapEvents[trackIdx] {
					if bypassed && !(ev.Kind == clap.EventMIDI && ev.MIDI[0] == 0x80) {
						continue // only releases are delivered while bypassed
					}
					p.clap.blockEvents = append(p.clap.blockEvents, ev)
				}
			}
			p.clap.blockEvents = entry.drainNotes(p.clap.blockEvents)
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
			if err := dev.Render(p.clap.blockEvents, nil, nil, outL, outR); err != nil {
				entry.setError(err.Error())
				continue
			}
			entry.setError("")
			if bypassed {
				continue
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
