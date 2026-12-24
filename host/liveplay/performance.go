//go:build !tinygo && !js

package liveplay

import (
	"math"

	"m31labs.dev/cicada/host/clap"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/drum"
)

// Performance is the bounded visual state of one rendered stereo block.
// Time comes from the player, including jumps, loops and manual tempo changes.
type Performance struct {
	Tick, Bar, Beat, BeatTicks, BeatOffset int64
	Rate                                   int
	Notes                                  [12]PlayedNote
	Count                                  int
	Drums                                  [drum.LaneCount]Strike
	Level, Brightness, Movement            float32
	Plugins                                int
	Changes                                uint64
}

type PlayedNote struct {
	Pitch, Velocity, Track uint8
	Age                    float32 // quarter notes since attack
}
type Strike struct{ Strength, Age float32 }

// PerformanceOutput runs on the audio owner, after hosted processing and
// transport fades. Never block, allocate, or retain the channel slices.
type PerformanceOutput func(Performance, []float32, []float32)

type heldPerformanceNote struct {
	manual          bool
	slot            *clapSlotEntry
	id              int64
	track           uint8
	at              int64
	notes           [4]uint8
	count, velocity uint8
}

type performanceMonitor struct {
	tick                              int64
	instruments                       [engine.MaxTracks]*clapSlotEntry
	engine                            *engine.Engine
	output                            PerformanceOutput
	tap                               engine.NoteTap
	held                              [128]heldPerformanceNote
	n                                 int
	expected                          int64
	strikes                           [drum.LaneCount]Strike
	stamp                             uint64
	prev, level, brightness, movement float32
	changes                           uint64
}

// ObservePerformance is set once by Studio before the first Read.
func (p *Player) ObservePerformance(out PerformanceOutput) {
	m := &performanceMonitor{output: out}
	m.tap = m.event
	p.performance = m
}

func (m *performanceMonitor) prepare(p *Player, tick int64) {
	e := p.current.Engine
	m.tick = tick
	clear(m.instruments[:])
	// Voices from the fading engine are already in the mixed signal.
	// Only the new engine may change ownership of displayed notes.
	if p.previous != nil && p.previous != e && p.previous == m.engine {
		p.previous.SetPerformanceTap(nil)
	}
	if m.engine != e || tick != m.expected {
		clear(m.strikes[:])
		clear(m.held[:m.n])
		m.n = 0
		m.engine = e
		e.SetPerformanceTap(m.tap)
	}
}

func (m *performanceMonitor) drop(i int) {
	copy(m.held[i:], m.held[i+1:m.n])
	m.n--
	m.held[m.n] = heldPerformanceNote{}
}

func (m *performanceMonitor) release(h heldPerformanceNote) {
	for i := m.n - 1; i >= 0; i-- {
		n := &m.held[i]
		if n.track == h.track && n.id == h.id && n.manual == h.manual && n.slot == h.slot {
			m.drop(i)
			return
		}
	}
}

func (m *performanceMonitor) hold(h heldPerformanceNote) {
	if m.n == len(m.held) {
		m.drop(0)
	}
	m.held[m.n] = h
	m.n++
}

func (m *performanceMonitor) releaseKeys() {
	for i := m.n - 1; i >= 0; i-- {
		if m.held[i].manual {
			m.drop(i)
		}
	}
}

// Live commands use the player's resolved route, including the previous
// held key restored when the latest monophonic note is released.
func (m *performanceMonitor) key(track uint8, kind string, poly bool, in noteInput) {
	if kind == "drums" {
		if lane, ok := GMDrumLane(int(in.Note)); ok && in.On && m.engine.TrackAudible(int(track)) {
			m.strikes[lane] = Strike{Strength: float32(in.Velocity) / 110}
		}
		return
	}
	h := heldPerformanceNote{manual: true, track: track, at: m.tick, count: 1, velocity: in.Velocity}
	switch {
	case poly:
		h.id = int64(in.KernelID)
	case kind == "piano" || kind == "keys":
		h.id = int64(in.Note)
	}
	m.release(h)
	if in.On {
		h.notes[0] = in.Note
		m.hold(h)
	}
}

// Use the MIDI that the hosted instrument actually rendered. The engine's
// pattern tap alone would miss live keys and double-count routed notes.
func (m *performanceMonitor) instrument(track uint8, slot *clapSlotEntry, events []clap.Event) {
	m.instruments[track] = slot
	for _, ev := range events {
		op := ev.MIDI[0] & 0xf0
		if ev.Kind != clap.EventMIDI || op != 0x80 && op != 0x90 {
			continue
		}
		h := heldPerformanceNote{slot: slot, track: track, id: int64(ev.ID)<<8 | int64(ev.MIDI[1]), at: m.tick, count: 1, velocity: ev.MIDI[2]}
		m.release(h)
		if op == 0x90 && h.velocity > 0 {
			h.notes[0] = ev.MIDI[1]
			m.hold(h)
		}
	}
}

func (m *performanceMonitor) event(track uint8, e seq.Event) {
	if e.Kind == seq.NoteOff {
		m.release(heldPerformanceNote{track: track, id: e.NoteID})
		return
	}
	if e.Kind != seq.NoteOn || !m.engine.TrackAudible(int(track)) {
		return
	}
	if m.engine.TrackVoiceKind(int(track)) == engine.VoiceDrums {
		if int(e.Note) < len(m.strikes) {
			m.strikes[e.Note] = Strike{Strength: float32(e.Velocity) / 110}
		}
		return
	}
	h := heldPerformanceNote{id: e.NoteID, track: track, at: e.Tick, notes: e.Notes, count: min(4, e.NoteCount), velocity: e.Velocity}
	if h.count == 0 {
		h.notes[0] = e.Note
		h.count = 1
	}
	m.hold(h)
}

func (m *performanceMonitor) push(p *Player, entries []*clapSlotEntry, frames int, tick int64) {
	bar, off := p.current.meterMap.BarAt(tick)
	unit := p.current.meterMap.BeatTicks(bar)
	state := Performance{Tick: tick, Bar: bar + 1, Beat: off/unit + 1, BeatTicks: unit, BeatOffset: off % unit, Rate: p.rate}
	for i := m.n - 1; i >= 0; i-- {
		h := m.held[i]
		if slot := m.instruments[h.track]; h.slot != slot {
			if h.slot != nil {
				m.drop(i)
			}
			continue
		}
		if state.Count == len(state.Notes) || !m.engine.TrackAudible(int(h.track)) {
			continue
		}
		for j := 0; j < int(h.count) && state.Count < len(state.Notes); j++ {
			state.Notes[state.Count] = PlayedNote{h.notes[j], h.velocity, h.track, float32(max(0, tick-h.at)) / float32(seq.PPQ)}
			state.Count++
		}
	}
	state.Drums = m.strikes
	elapsed := float32(frames) / float32(p.rate)
	for i := range m.strikes {
		m.strikes[i].Age += elapsed * float32(p.clock.BPMMilli) / 60000
	}
	var stamp uint64
	for _, entry := range entries {
		if entry.bypass.Load() {
			continue
		}
		state.Plugins++
		stamp = stamp*31 + entry.generation + 1
		if entry.slot != nil {
			stamp = stamp*31 + entry.slot.PerformanceStamp()
		}
	}
	if stamp != m.stamp {
		m.stamp = stamp
		m.movement = 1
		m.changes++
	}
	// Track the delivered signal too, including a plugin's internal modulation
	// and tails, without querying parameters or touching the worker mutex.
	var power, edge float32
	for i := 0; i < frames; i++ {
		l, r := p.left[i], p.right[i]
		power += float32(l*l) + float32(r*r)
		mono := l + r
		diff := mono - m.prev
		edge += float32(diff * diff)
		m.prev = mono
	}
	level := min(1, float32(math.Sqrt(float64(power)/float64(2*frames)))*4)
	brightness := min(1, float32(math.Sqrt(float64(edge)/(float64(power)+.00001))))
	m.level = max(level, m.level*(1-float32(5*elapsed)))
	m.brightness += float32((brightness - m.brightness) * min(1, elapsed*30))
	state.Level, state.Brightness, state.Movement, state.Changes = m.level, m.brightness, m.movement, m.changes
	m.movement = max(0, m.movement-float32(3*elapsed))
	m.expected = p.clock.TickAtSample(p.sample + int64(frames))
	m.output(state, p.left[:frames], p.right[:frames])
}
