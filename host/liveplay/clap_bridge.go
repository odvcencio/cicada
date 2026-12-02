//go:build !tinygo

package liveplay

import (
	"fmt"
	"sync"
	"sync/atomic"

	"m31labs.dev/cicada/host/clap"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/seq"
)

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
	Track      string `json:"track"`
	Mode       string `json:"mode"`
	PluginPath string `json:"plugin"`
	PluginID   string `json:"plugin_id"`
	PluginName string `json:"plugin_name"`
	Active     bool   `json:"active"`
	Bypass     bool   `json:"bypass"`
	State      string `json:"state"`
	CrashCount uint64 `json:"crash_count"`
	LastError  string `json:"last_error,omitempty"`
}

type clapSlotEntry struct {
	track      string
	mode       CLAPMode
	slot       *clap.Slot
	pluginPath string
	pluginID   string
	pluginName string
	bypass     atomic.Bool

	errMu     sync.Mutex
	lastError string

	noteMu    sync.Mutex
	liveNotes []clap.Event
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

func (e *clapSlotEntry) queueNote(note, velocity uint8, on bool, noteID uint32) {
	status := byte(0x80)
	vel := byte(0)
	if on && velocity > 0 {
		status = 0x90
		vel = velocity
	}
	if noteID == 0 {
		noteID = uint32(note) + 1
	}
	e.noteMu.Lock()
	if len(e.liveNotes) < 1024 {
		e.liveNotes = append(e.liveNotes, clap.Event{
			Kind:        clap.EventMIDI,
			FrameOffset: 0,
			ID:          noteID,
			MIDI:        [3]byte{status, note, vel},
		})
	}
	e.noteMu.Unlock()
}

func (e *clapSlotEntry) drainNotes(dst []clap.Event) []clap.Event {
	e.noteMu.Lock()
	if len(e.liveNotes) > 0 {
		dst = append(dst, e.liveNotes...)
		e.liveNotes = e.liveNotes[:0]
	}
	e.noteMu.Unlock()
	return dst
}

type clapBridgeSnapshot struct {
	entries []*clapSlotEntry
}

// CLAPBridge connects liveplay.Player's audio reader to out-of-process
// host/clap worker slots per track.
type CLAPBridge struct {
	mu    sync.Mutex
	slots map[string]*clapSlotEntry
	snap  atomic.Pointer[clapBridgeSnapshot]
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
	b.snap.Store(&clapBridgeSnapshot{entries: entries})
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
		pluginPath: spec.PluginPath,
		pluginID:   spec.PluginID,
		pluginName: spec.PluginName,
	}
	entry.bypass.Store(spec.Bypass)

	b.mu.Lock()
	prev := b.slots[spec.Track]
	b.slots[spec.Track] = entry
	b.rebuildSnapshotLocked()
	b.mu.Unlock()

	if prev != nil && prev.slot != nil && prev.slot != spec.Slot {
		_ = prev.slot.Close()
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
	if ok && prev.slot != nil {
		_ = prev.slot.Close()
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
	entry.bypass.Store(bypass)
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
			entry.queueNote(note, velocity, on, noteID)
			return true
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
		state := entry.slot.State()
		lastErr := entry.getError()
		if lastErr == "" && state == clap.StateCrashed {
			lastErr = entry.slot.LastError()
		}
		out[entry.track] = CLAPSlotStatus{
			Track:      entry.track,
			Mode:       entry.mode.String(),
			PluginPath: entry.pluginPath,
			PluginID:   entry.pluginID,
			PluginName: entry.pluginName,
			Active:     state == clap.StateReady && !entry.bypass.Load(),
			Bypass:     entry.bypass.Load(),
			State:      state.String(),
			CrashCount: entry.slot.CrashCount(),
			LastError:  lastErr,
		}
	}
	return out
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
		if entry.slot != nil {
			_ = entry.slot.Close()
		}
	}
}

type clapRenderState struct {
	bridge       atomic.Pointer[CLAPBridge]
	taps         [blockFrames]engine.TapFrame
	tapEngine    *engine.Engine
	tapEvents    [engine.MaxTracks][]clap.Event
	activeNotes  [engine.MaxTracks]map[int64][]uint8
	inL, inR     [blockFrames]float32
	outL, outR   [blockFrames]float32
	blockEvents  []clap.Event
}

// SetCLAPBridge installs or removes the live CLAP preview bridge on this Player.
func (p *Player) SetCLAPBridge(bridge *CLAPBridge) {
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
				clear(p.clap.activeNotes[t])
			}
			p.clap.tapEngine = p.current.Engine
		}
		p.current.Engine.SetNoteTap(p.onCLAPNoteTap)
	} else if p.clap.tapEngine != nil {
		p.clap.tapEngine.SetNoteTap(nil)
		p.clap.tapEngine = nil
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
	names := p.current.trackNames
	for _, entry := range entries {
		if entry.bypass.Load() {
			continue
		}
		trackIdx, ok := names.trackIndex(entry.track)
		switch entry.mode {
		case CLAPModeEffect:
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
			if err := entry.slot.Render(nil, inL, inR, outL, outR); err != nil {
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
				p.clap.blockEvents = append(p.clap.blockEvents, p.clap.tapEvents[trackIdx]...)
			}
			p.clap.blockEvents = entry.drainNotes(p.clap.blockEvents)
			for i := range p.clap.blockEvents {
				if p.clap.blockEvents[i].FrameOffset >= uint32(frames) {
					p.clap.blockEvents[i].FrameOffset = uint32(frames - 1)
				}
			}
			outL := p.clap.outL[:frames]
			outR := p.clap.outR[:frames]
			if err := entry.slot.Render(p.clap.blockEvents, nil, nil, outL, outR); err != nil {
				entry.setError(err.Error())
				continue
			}
			entry.setError("")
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
