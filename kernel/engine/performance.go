package engine

import (
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/expression"
	"m31labs.dev/cicada/kernel/graph"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/keyboard"
)

type performedGate struct {
	id         int64
	generation uint32
	pitch      uint8
}

// Storage is admitted once per track, outside the callback. Ordinary step
// patterns keep their existing fixed buffers and rendering path.
type performedTrack struct {
	gates          [128]performedGate
	live           [2]uint64
	mono           performedGate
	chase          bool
	expressionPeak int
	events         []patternEvent
	scratch        []seq.Event
}

func (p *patternTrack) eventStorage() []patternEvent {
	if p.performed != nil {
		return p.performed.events
	}
	return p.events[:]
}

func (e *Engine) preparePerformedTrack(track int, pattern *seq.Pattern) error {
	if pattern.Performance == nil {
		return nil
	}
	v := &e.voices[track]
	switch {
	case v.poly != nil:
	case sampleExpressionEnabled && v.sampler != nil:
	case v.packNotes != nil:
	case v.kind == VoicePiano || keysEnabled && v.kind == VoiceKeys:
	case proVoicesEnabled && isProVoiceKind(v.kind):
	case bandVoicesEnabled && isBandVoiceKind(v.kind):
	case v.kind == VoiceAcid || v.kind == VoiceGraph || v.kind == VoiceGraphPoly:
	default:
		return engineError("performed notes need a pitched live-note voice")
	}
	for _, note := range pattern.Performance.Notes {
		pitch := int(note.Note) + int(pattern.Transpose)
		if v.packNotes != nil {
			if len(pattern.Performance.Groups) > 0 {
				return engineError("sample packs need per-note gestures")
			}
			if !sampleExpressionEnabled && (len(note.Expressions) > 0 || note.Articulation != expression.Sustain) {
				return engineError("sample pack expression and articulation require the modular kernel")
			}
			for _, point := range note.Expressions {
				if point.Params.Timbre != .5 {
					return engineError("sample pack timbre expression is not supported")
				}
			}
			if pitch < 0 || pitch > 127 || !v.packNotes.playable(uint8(pitch), note.Velocity, note.Articulation) {
				if note.Articulation.Recorded() {
					return engineError("sample pack has no recorded technique for the performed pitch and velocity")
				}
				return engineError("performed sample-pack note is outside its mapped key or velocity range")
			}
			continue
		}
		if note.Articulation != expression.Sustain {
			return engineError("legato and staccato require a sample-pack voice")
		}
		if len(note.Expressions) > 0 && v.kind != VoiceAcid && v.kind != VoiceGraph && !(sampleExpressionEnabled && v.kind == VoiceSample) && !(v.kind == VoiceGraphPoly && len(pattern.Performance.Groups) > 0) {
			return engineError("gestures need acid or an authored synth")
		}
		if (v.kind == VoicePiano || keysEnabled && v.kind == VoiceKeys) && (pitch < keyboard.MinNote || pitch > keyboard.MaxNote) {
			return engineError("performed keyboard notes must stay in MIDI range 21 to 108")
		}
		if sampleExpressionEnabled && v.sampler != nil {
			if pitch < 0 || pitch > 127 || !v.sampler.Playable(uint8(pitch)) {
				return engineError("performed sampler note is outside its playback range")
			}
			for _, point := range note.Expressions {
				if point.Params.Set && point.Params.Timbre != .5 {
					return engineError("sampler timbre expression is not supported")
				}
			}
		}
	}
	if sampleExpressionEnabled && v.sampler != nil {
		for _, group := range pattern.Performance.Groups {
			for _, point := range group.Points {
				if point.Value.Timbre != .5 {
					return engineError("sampler timbre expression is not supported")
				}
			}
		}
	}
	if len(pattern.Performance.Groups) > 0 && v.kind != VoiceAcid && v.kind != VoiceGraph && v.kind != VoiceGraphPoly && !(sampleExpressionEnabled && v.kind == VoiceSample) {
		return engineError("shared gestures need acid or an authored synth")
	}
	// Admit enough events for any legal tempo and this configured block size,
	// including both ends of gates across loop boundaries. Dense performances
	// therefore sound the same with small device blocks and larger export blocks.
	maxTicks := (int64(e.maxBlock)*300000*seq.PPQ + int64(60000*e.sampleRate) - 1) / int64(60000*e.sampleRate)
	cycles := (maxTicks+pattern.Performance.LengthTicks-1)/pattern.Performance.LengthTicks + 2
	points := 0
	for _, note := range pattern.Performance.Notes {
		points += len(note.Expressions)
	}
	for _, group := range pattern.Performance.Groups {
		points += len(group.Points) + 1
	}
	capacity := max(256, int(cycles)*len(pattern.Performance.Notes)*2+128)
	if points > 0 {
		capacity = max(256, pattern.Performance.PeakEvents(maxTicks+1, true)+128)
	}
	p := &e.patterns[track]
	if p.performed == nil {
		p.performed = &performedTrack{chase: true}
	}
	if points > 0 {
		window := (int64(8*128)*300000*seq.PPQ + int64(60000*e.sampleRate) - 1) / int64(60000*e.sampleRate)
		p.performed.expressionPeak = max(p.performed.expressionPeak, pattern.Performance.PeakEvents(window+1, false))
		total := 0
		for i := range e.tracks {
			if state := e.patterns[i].performed; state != nil {
				total += state.expressionPeak
			}
		}
		if total > 256 {
			return engineError("performed controllers exceed event budget")
		}
	}
	if len(p.performed.events) < capacity {
		p.performed.events = make([]patternEvent, capacity)
		p.performed.scratch = make([]seq.Event, capacity)
	}
	return nil
}

func (e *Engine) performedEvent(track int, item patternEvent) {
	p := &e.patterns[track]
	state := p.performed
	if state == nil {
		return
	}
	event := item.event
	if event.Kind == seq.GroupExpression {
		if item.generation != p.generation || p.active < 0 {
			return
		}
		performance := p.slots[event.Slot].Performance
		if performance == nil || event.Group == 0 || int(event.Group) > len(performance.Groups) {
			return
		}
		group := &performance.Groups[event.Group-1]
		value := expression.Controls{Timbre: .5}
		if event.StepIndex == 0 {
			if int(event.ExpressionIndex) >= len(group.Points) {
				return
			}
			value = group.Points[event.ExpressionIndex].Value
		}
		e.setGroupControls(track, expression.Group{ID: event.Group, Generation: uint64(item.generation)}, value)
		return
	}
	gate := &state.gates[event.Note]
	v := &e.voices[track]
	cohort := graph.Cohort{NoteID: event.NoteID, Generation: uint64(item.generation)}
	if event.Kind == seq.NoteExpression {
		if item.generation != p.generation || gate.id != event.NoteID || gate.generation != item.generation || p.active < 0 {
			return
		}
		performance := p.slots[event.Slot].Performance
		ordinal := (event.NoteID - 1) % seq.MaxPerformanceNotes
		if performance == nil || ordinal < 0 || ordinal >= int64(len(performance.Notes)) || int(event.ExpressionIndex) >= len(performance.Notes[ordinal].Expressions) {
			return
		}
		e.performedExpression(track, *gate, performance.Notes[ordinal].Expressions[event.ExpressionIndex].Params)
		return
	}
	if event.Kind == seq.NoteOff {
		if gate.id != event.NoteID || gate.generation != item.generation {
			return
		}
		// A final member point at the release sample becomes the frozen value
		// used by the shared lane throughout the envelope's release.
		if performance := p.slots[event.Slot].Performance; performance != nil {
			ordinal := (event.NoteID - 1) % seq.MaxPerformanceNotes
			if ordinal >= 0 && ordinal < int64(len(performance.Notes)) {
				note := &performance.Notes[ordinal]
				if note.Group != 0 {
					local := event.Tick - p.startTick - (event.NoteID-1)/seq.MaxPerformanceNotes*performance.LengthTicks - note.Tick
					lo, hi := 0, len(note.Expressions)
					for lo < hi {
						mid := lo + (hi-lo)/2
						if note.Expressions[mid].Tick <= local {
							lo = mid + 1
						} else {
							hi = mid
						}
					}
					if lo > 0 {
						e.performedExpression(track, *gate, note.Expressions[lo-1].Params)
					}
				}
			}
		}
		*gate = performedGate{}
		if sampleExpressionEnabled && v.sampler != nil {
			v.sampler.ReleaseCohort(sampleCohort(cohort))
		} else if v.packNotes != nil {
			v.packNotes.releaseCohort(cohort)
		} else if v.poly != nil {
			v.poly.Release(cohort)
		} else if v.kind == VoiceGraphPoly && state.live[event.Note/64]&(uint64(1)<<(event.Note%64)) == 0 {
			v.legacyPoly.NoteOffNote(event.Note)
		} else if state.live[event.Note/64]&(uint64(1)<<(event.Note%64)) == 0 &&
			(!v.noteActive || v.kind == VoicePiano || keysEnabled && v.kind == VoiceKeys || proVoicesEnabled && isProVoiceKind(v.kind) || bandVoicesEnabled && isBandVoiceKind(v.kind)) &&
			(v.kind == VoicePiano || keysEnabled && v.kind == VoiceKeys || proVoicesEnabled && isProVoiceKind(v.kind) || bandVoicesEnabled && isBandVoiceKind(v.kind) || state.mono.id == event.NoteID && state.mono.generation == item.generation) {
			e.noteOff(track, uint16(event.Note))
		}
		e.tap.fire(track, event)
		// Fault teardown may itself release gates after a full message ring.
		// The fault is already reported; do not recursively overflow while
		// releasing the remaining performed voices.
		if !e.faulted {
			e.emit(cmd.Message{Kind: cmd.NoteOff, Track: uint8(track), A: uint16(event.Note), Tick: event.Tick})
		}
		return
	}
	if item.generation != p.generation || event.Kind != seq.NoteOn {
		return
	}
	v.expressionGroup = expression.Group{}
	switch {
	case v.packNotes != nil:
		if err := v.packNotes.noteOnCohort(event.Note, event.Velocity, cohort, event.Articulation); err != nil {
			e.fault(FaultPreparedVoice)
			return
		}
	case sampleExpressionEnabled && v.sampler != nil:
		if _, err := v.sampler.NoteOnCohort(event.Note, event.Velocity, sampleCohort(cohort)); err != nil {
			e.fault(FaultScheduledNote)
			return
		}
	case v.poly != nil:
		if _, err := v.poly.NoteOn([4]uint8{event.Note}, 1, event.Velocity, false, cohort); err != nil {
			e.fault(FaultPolyNote)
			return
		}
	case v.kind == VoicePiano:
		if v.piano.NoteOn(event.Note, event.Velocity) != nil {
			e.fault(FaultScheduledNote)
			return
		}
	case keysEnabled && v.kind == VoiceKeys:
		if v.keys.NoteOn(event.Note, event.Velocity) != nil {
			e.fault(FaultScheduledNote)
			return
		}
	case proVoicesEnabled && isProVoiceKind(v.kind):
		if e.noteOnProVoice(v, event.Note, event.Velocity, false) != nil {
			e.fault(FaultScheduledNote)
			return
		}
	case bandVoicesEnabled && isBandVoiceKind(v.kind):
		if e.noteOnBandVoice(v, event.Note, event.Velocity, false, false) != nil {
			e.fault(FaultScheduledNote)
			return
		}
	case v.kind == VoiceGraph:
		v.graph.NoteOn(event.Note, event.Velocity, false)
		v.graphNote, v.graphHeld = event.Note, true
		v.noteActive = false
	case v.kind == VoiceGraphPoly:
		v.legacyPoly.NoteOn(event.Note, event.Velocity, false)
	case v.kind == VoiceAcid:
		v.acid.NoteOn(event.Note, event.Velocity >= 96, false, event.Velocity)
		v.noteActive = false
	}
	*gate = performedGate{id: event.NoteID, generation: item.generation, pitch: event.Note}
	state.mono = *gate
	if event.Group != 0 {
		performance := p.slots[event.Slot].Performance
		if performance != nil && int(event.Group) <= len(performance.Groups) {
			local := (event.Tick - p.startTick) % performance.LengthTicks
			e.bindPerformedGroup(track, event.Note, cohort, expression.Group{ID: event.Group, Generation: uint64(item.generation)}, performance.Groups[event.Group-1].At(local))
		}
	}
	e.performedExpression(track, *gate, seq.Expression{})
	e.tap.fire(track, event)
	e.emit(cmd.Message{Kind: cmd.NoteOn, Track: uint8(track), A: uint16(event.Note), Tick: event.Tick})
}

func (e *Engine) performedExpression(track int, gate performedGate, params seq.Expression) {
	v, state := &e.voices[track], e.patterns[track].performed
	if sampleExpressionEnabled && v.packNotes != nil {
		if params.Set && v.packNotes.setCohortExpression(graph.Cohort{NoteID: gate.id, Generation: uint64(gate.generation)}, params) != nil {
			e.fault(FaultVoiceUnsupported)
		}
	} else if sampleExpressionEnabled && v.sampler != nil {
		if err := v.sampler.SetCohortExpression(sampleCohort(graph.Cohort{NoteID: gate.id, Generation: uint64(gate.generation)}), params); err != nil {
			e.fault(FaultVoiceUnsupported)
		}
	} else if v.poly != nil {
		v.poly.SetExpression(graph.Cohort{NoteID: gate.id, Generation: uint64(gate.generation)}, params)
	} else if v.legacyPoly != nil {
		v.legacyPoly.SetExpressionNote(gate.pitch, params)
	} else if !v.noteActive && state.mono == gate {
		switch v.kind {
		case VoiceGraph:
			v.graph.SetExpression(params)
		case VoiceAcid:
			v.acid.SetExpression(params)
		}
	}
}

func (e *Engine) releasePerformed(track int, tick int64) {
	state := e.patterns[track].performed
	if state == nil {
		return
	}
	for pitch, gate := range state.gates {
		if gate.id != 0 {
			e.performedEvent(track, patternEvent{generation: gate.generation, event: seq.Event{Kind: seq.NoteOff, NoteID: gate.id, Tick: tick, Track: uint8(track), Slot: uint8(max(0, int(e.patterns[track].active))), Note: uint8(pitch)}})
		}
	}
}

func (e *Engine) messageStorage() []cmd.Message {
	if e.performanceMessages != nil {
		return e.performanceMessages
	}
	return e.messages[:]
}

// Reconstruct gates when playback starts within a held note. Ordinary onsets
// at this sample still come from the scheduler, after commands and scene offsets
// have settled. A seek restarts the sound's attack; range renders warm from zero.
func (e *Engine) chasePerformed(track int) {
	p := &e.patterns[track]
	state := p.performed
	if state == nil || !state.chase || p.active < 0 {
		return
	}
	state.chase = false
	pattern := &p.slots[p.active]
	if pattern.Performance == nil {
		return
	}
	clock, sample := e.transport.Clock(), e.transport.Sample()
	iteration := (e.transport.Tick() - p.startTick) / pattern.Performance.LengthTicks
	if iteration < 0 {
		return
	}
	base := p.startTick + iteration*pattern.Performance.LengthTicks
	for ordinal, note := range pattern.Performance.Notes {
		if (base+note.Tick < clock.AnchorTick || clock.SampleAtTick(base+note.Tick) < sample) && clock.SampleAtTick(base+note.EndTick) > sample {
			e.performedEvent(track, patternEvent{generation: p.generation, event: seq.Event{
				Kind: seq.NoteOn, NoteID: iteration*seq.MaxPerformanceNotes + int64(ordinal) + 1,
				Group: note.Group, Articulation: note.Articulation,
				Tick: e.transport.Tick(), Sample: sample, Track: uint8(track), Slot: uint8(p.active),
				Note: uint8(int(note.Note) + int(pattern.Transpose)), Velocity: note.Velocity,
			}})
			lo, hi := 0, len(note.Expressions)
			for lo < hi {
				mid := lo + (hi-lo)/2
				if clock.SampleAtTick(base+note.Tick+note.Expressions[mid].Tick) <= sample {
					lo = mid + 1
				} else {
					hi = mid
				}
			}
			if lo > 0 {
				pitch := uint8(int(note.Note) + int(pattern.Transpose))
				e.performedExpression(track, state.gates[pitch], note.Expressions[lo-1].Params)
			}
		}
	}
}
