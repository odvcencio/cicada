//go:build !tinygo && !js

package liveplay

import (
	"math"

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
	id              int64
	track           uint8
	at              int64
	notes           [4]uint8
	count, velocity uint8
}

type performanceMonitor struct {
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

func (m *performanceMonitor) prepare(e *engine.Engine, tick int64) {
	if m.engine != e || tick != m.expected {
		clear(m.strikes[:])
		m.n = 0
		m.engine = e
		e.SetPerformanceTap(m.tap)
	}
}

func (m *performanceMonitor) event(track uint8, e seq.Event) {
	if e.Kind == seq.NoteOff {
		for i := m.n - 1; i >= 0; i-- {
			if m.held[i].track == track && m.held[i].id == e.NoteID {
				copy(m.held[i:], m.held[i+1:m.n])
				m.n--
				return
			}
		}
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
	if m.n == len(m.held) {
		copy(m.held[:], m.held[1:])
		m.n--
	}
	h := heldPerformanceNote{e.NoteID, track, e.Tick, e.Notes, min(4, e.NoteCount), e.Velocity}
	if h.count == 0 {
		h.notes[0] = e.Note
		h.count = 1
	}
	m.held[m.n] = h
	m.n++
}

func (m *performanceMonitor) push(p *Player, entries []*clapSlotEntry, frames int, tick int64) {
	bar, off := p.current.meterMap.BarAt(tick)
	unit := p.current.meterMap.BeatTicks(bar)
	state := Performance{Tick: tick, Bar: bar + 1, Beat: off/unit + 1, BeatTicks: unit, BeatOffset: off % unit, Rate: p.rate}
	for i := m.n - 1; i >= 0 && state.Count < len(state.Notes); i-- {
		h := m.held[i]
		if !m.engine.TrackAudible(int(h.track)) {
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
		power += l*l + r*r
		mono := l + r
		diff := mono - m.prev
		edge += diff * diff
		m.prev = mono
	}
	level := min(1, float32(math.Sqrt(float64(power)/float64(2*frames)))*4)
	brightness := min(1, float32(math.Sqrt(float64(edge)/(float64(power)+.00001))))
	m.level = max(level, m.level*(1-5*elapsed))
	m.brightness += (brightness - m.brightness) * min(1, elapsed*30)
	state.Level, state.Brightness, state.Movement, state.Changes = m.level, m.brightness, m.movement, m.changes
	m.movement = max(0, m.movement-3*elapsed)
	m.expected = p.clock.TickAtSample(p.sample + int64(frames))
	m.output(state, p.left[:frames], p.right[:frames])
}
