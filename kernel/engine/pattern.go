package engine

import (
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/expression"
	"m31labs.dev/cicada/kernel/graph"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/drum"
)

type patternEvent struct {
	event      seq.Event
	generation uint32
}

type chainEntry struct {
	slot, repeats uint8
}

type patternTrack struct {
	performed         *performedTrack
	slots             [16]seq.Pattern
	drumSlots         *[16][drum.LaneCount]seq.Pattern
	active            int8 // -1 until a slot is selected
	startTick         int64
	generation        uint32
	playingNote       int64
	playingPitch      uint8
	playingPitches    [4]uint8
	playingPitchCount uint8
	playingGen        uint32
	slideFrom         int64
	slideAt           int64
	forceOff          seq.Event
	forceGen          uint32
	forceValid        bool
	sourceChain       [32]uint8
	sourceChainLen    uint8
	chain             [32]chainEntry
	chainLen          uint8
	chainNext         uint8
	chainDue          int64
	chainArmed        bool
	chainStart        int64
	chainRepeat       uint8
	held              seq.Pattern
	heldSlot          uint8
	heldStartTick     int64
	heldGen           uint32
	heldValid         bool
	events            [256]patternEvent
	eventCount        int
	eventIndex        int
}

func (e *Engine) applyPatternCommand(c cmd.Command) {
	track := int(c.Track)
	p := &e.patterns[track]
	slot := int(c.Arg1)
	if c.Op == cmd.OpSetChordStep {
		slot = int(c.Arg1 & 15)
	}
	if c.Op == cmd.OpSelectPattern {
		if e.voices[track].kind == VoiceOff {
			e.fault(FaultVoiceUnsupported)
			return
		}
		slot = int(c.Index)
		patternTicks := p.slots[slot].DurationTicks()
		length := p.slots[slot].Len
		if p.active >= 0 {
			length = p.slots[p.active].Len
			patternTicks = p.slots[p.active].DurationTicks()
		}
		at, err := e.MeterMap().QuantizeTick(e.transport.Tick(), cmd.Quantize(c.Arg0), length)
		if c.Arg0 == 3 {
			startTick := p.startTick
			if e.transport.Tick() <= startTick {
				at = startTick
			} else {
				elapsed := e.transport.Tick() - startTick
				at = startTick + ((elapsed+patternTicks-1)/patternTicks)*patternTicks
			}
		}
		if err != nil {
			e.fault(FaultQuantize)
			return
		}
		if at > e.transport.Tick() {
			if e.pendingLen == len(e.pending) {
				e.fault(FaultPendingFull)
				return
			}
			c.Tick, c.Arg0 = at, 0
			e.pending[e.pendingLen] = c
			e.pendingLen++
			return
		}
		p.chainArmed = false // a direct selection or scene takes over the track
		e.selectPatternNow(track, slot, c.Arg1 == 1)
		return
	}
	if p.slots[slot].Performance != nil {
		e.fault(FaultPatternEdit) // immutable gates require a complete project revision
		return
	}
	if p.drumSlots != nil && c.Op == cmd.OpSetStep {
		if code := drumStepEdit(&p.drumSlots[slot], c); code != 0 {
			e.fault(code)
			return
		}
		if p.active == int8(slot) && e.renderFrames > 0 {
			e.scheduleTrack(track)
		}
		return
	}
	e.patternEdit = p.slots[slot]
	updated := &e.patternEdit
	if code := editPattern(updated, c, e.voices[track].kind, e.voices[track].poly != nil); code != 0 {
		e.fault(code)
		return
	}
	if p.active == int8(slot) && p.playingNote != 0 && p.playingGen == p.generation {
		p.held = p.slots[slot]
		p.heldSlot = uint8(slot)
		p.heldStartTick = p.startTick
		p.heldGen = p.generation
		p.heldValid = true
		if !e.nextPatternGeneration(track) {
			return
		}
	}
	p.slots[slot] = *updated
	if (c.Op == cmd.OpSetPatternLen || c.Op == cmd.OpSetPatternMeta) && p.active == int8(slot) && p.chainArmed {
		if p.chainRepeat != 0 {
			p.chainDue = p.chainStart + int64(updated.Len)*updated.GridTicks()*int64(p.chainRepeat)
		} else {
			p.chainDue = chainStartTick(p, e.transport.Tick())
		}
	}
	if p.drumSlots != nil {
		syncDrumLanes(&p.drumSlots[slot], updated)
	}
	if p.active == int8(slot) && e.renderFrames > 0 {
		e.scheduleTrack(track)
	}
}

// drumStepEdit writes one drum step into the lane its note names, undoing the
// write if the lane pattern would become invalid. It returns a fault code, or
// zero. Drum steps never tie.
func drumStepEdit(lanes *[drum.LaneCount]seq.Pattern, c cmd.Command) uint16 {
	step, err := seq.UnpackStep(c.Arg0)
	if err != nil || step.Note >= uint8(drum.LaneCount) || step.Tie {
		return FaultPatternEdit
	}
	lane := &lanes[step.Note]
	previous := lane.Steps[c.Index]
	lane.Steps[c.Index] = c.Arg0
	if lane.Validate() != nil {
		lane.Steps[c.Index] = previous
		return FaultPatternEdit
	}
	return 0
}

// editPattern applies a step, chord, length or metadata command to updated and
// checks that the result is a valid pattern for the voice. It returns a fault
// code, or zero. poly reports a polyphonic graph pool, which accepts chords.
func editPattern(updated *seq.Pattern, c cmd.Command, kind VoiceKind, poly bool) uint16 {
	if code := changePattern(updated, c, kind, poly); code != 0 {
		return code
	}
	if updated.Validate() != nil || (kind == VoicePiano || keysEnabled && kind == VoiceKeys) && !validPianoPattern(updated) {
		return FaultPatternEdit
	}
	return 0
}

// changePattern makes the change of editPattern without checking the result.
func changePattern(updated *seq.Pattern, c cmd.Command, kind VoiceKind, poly bool) uint16 {
	switch c.Op {
	case cmd.OpSetStep:
		if _, err := seq.UnpackStep(c.Arg0); err != nil {
			return FaultPatternEdit
		}
		updated.Steps[c.Index] = c.Arg0
		updated.Chords[c.Index] = seq.ChordStep{}
	case cmd.OpSetChordStep:
		if !poly && kind != VoicePiano && (!keysEnabled || kind != VoiceKeys) && (!proVoicesEnabled || !isProVoiceKind(kind) || isProDrumVoiceKind(kind)) && (!bandVoicesEnabled || !isBandVoiceKind(kind)) {
			return FaultChordUnsupported
		}
		notes, count, err := cmd.DecodeChordPayload(c)
		if err != nil {
			return FaultPatternEdit
		}
		updated.Chords[c.Index] = seq.ChordStep{Notes: notes, Count: count}
	case cmd.OpSetPatternLen:
		updated.Len = uint8(c.Index)
		for i := int(updated.Len); i < 64; i++ {
			updated.Chords[i] = seq.ChordStep{}
		}
	case cmd.OpSetPatternMeta:
		updated.StepTicks = c.Index
		updated.SwingPermille = uint16(c.Arg0)
		updated.Transpose = int8(int16(c.Arg0 >> 16))
		if (kind == VoiceDrums || proVoicesEnabled && isProDrumVoiceKind(kind)) && updated.Transpose != 0 {
			return FaultPatternEdit
		}
	}
	return 0
}

// syncDrumLanes copies the shared pattern fields into every lane of a drum slot.
func syncDrumLanes(lanes *[drum.LaneCount]seq.Pattern, shared *seq.Pattern) {
	for lane := range lanes {
		pattern := &lanes[lane]
		pattern.StepTicks, pattern.Len, pattern.SwingPermille = shared.StepTicks, shared.Len, shared.SwingPermille
		pattern.Transpose, pattern.GatePercent = shared.Transpose, shared.GatePercent
	}
}

// editSlot applies one pattern-edit command to a scratch slot (and, on a drum
// track, its lane patterns) by the rules the engine uses, and reports whether
// the engine would accept it.
func editSlot(slot *seq.Pattern, lanes *[drum.LaneCount]seq.Pattern, c cmd.Command, kind VoiceKind, poly bool) bool {
	if kind == VoiceDrums || proVoicesEnabled && isProDrumVoiceKind(kind) {
		if lanes == nil {
			return false
		}
		if c.Op == cmd.OpSetStep {
			return drumStepEdit(lanes, c) == 0
		}
	}
	if editPattern(slot, c, kind, poly) != 0 {
		return false
	}
	if lanes != nil {
		syncDrumLanes(lanes, slot)
	}
	return true
}

// changeSlot makes the change of editSlot without validating the result. It
// carries queued edits that precede a batch, which the engine has already judged.
func changeSlot(slot *seq.Pattern, lanes *[drum.LaneCount]seq.Pattern, c cmd.Command, kind VoiceKind, poly bool) {
	if (kind == VoiceDrums || proVoicesEnabled && isProDrumVoiceKind(kind)) && c.Op == cmd.OpSetStep {
		if step, err := seq.UnpackStep(c.Arg0); err == nil && step.Note < uint8(drum.LaneCount) && lanes != nil {
			lanes[step.Note].Steps[c.Index] = c.Arg0
		}
		return
	}
	if changePattern(slot, c, kind, poly) == 0 && lanes != nil {
		syncDrumLanes(lanes, slot)
	}
}

// ApplyPatternEdit applies one pattern-edit command (OpSetStep, OpSetChordStep,
// OpSetPatternLen or OpSetPatternMeta) to a slot as a playing engine would, so a
// host can check a sequence of edits before it sends them. lanes is nil for
// every track but a drum track. A returned error means the engine would fault.
func ApplyPatternEdit(slot *seq.Pattern, lanes *[drum.LaneCount]seq.Pattern, c cmd.Command, track *TrackConfig) error {
	if !editSlot(slot, lanes, c, track.Kind, track.Kind == VoiceGraph && track.Polyphony == 4) {
		return Error("pattern edit is invalid for the voice")
	}
	return nil
}

func isPatternEditOp(op cmd.Op) bool {
	return op == cmd.OpSetStep || op == cmd.OpSetChordStep || op == cmd.OpSetPatternLen || op == cmd.OpSetPatternMeta
}

func editSlotIndex(c cmd.Command) int {
	if c.Op == cmd.OpSetChordStep {
		return int(c.Arg1 & 15)
	}
	return int(c.Arg1)
}

// Pattern edits run in arrival order, whatever their ticks, so a host can check a
// batch by replaying the queue in order. Two rules keep that true:
//
//   - applyPending holds back an edit while an edit that arrived before it is
//     still waiting for its tick (head-of-line order), and
//   - a transport discontinuity (a seek, a restart of the song or placement
//     schedule) first applies every edit that arrived before it, in order, at
//     the point where the old timeline ends. Their step boundaries lie on a
//     timeline that no longer plays, so they land at once instead of being
//     re-timed against the new position.
//
// Between discontinuities the tick only moves forward and a host stamps edits
// at nondecreasing step boundaries, so the tick order already equals arrival
// order and the rules change nothing. A song loop does not move the tick (it keeps
// counting), so it is not a discontinuity.

// flushPatternEdits applies, in arrival order, the pattern edits ahead of the
// command being applied: the prefix of the pending queue that arrived before it.
// flushLimit is that prefix length. It shrinks as entries leave, so the prefix
// stays exactly the entries that arrived before the command, a second call finds
// no edits in it, and an edit that arrived after the command is never touched.
// Outside applyPending (flushLimit is -1) every pending edit arrived earlier.
func (e *Engine) flushPatternEdits() {
	if e.flushLimit < 0 {
		for i := 0; i < e.pendingLen && !e.faulted; {
			if !isPatternEditOp(e.pending[i].Op) {
				i++
				continue
			}
			c := e.pending[i]
			copy(e.pending[i:], e.pending[i+1:e.pendingLen])
			e.pendingLen--
			e.apply(c)
		}
		return
	}
	for i := 0; i < e.flushLimit && !e.faulted; {
		if !isPatternEditOp(e.pending[i].Op) {
			i++
			continue
		}
		c := e.pending[i]
		copy(e.pending[i:], e.pending[i+1:e.pendingLen])
		e.pendingLen--
		e.flushLimit--
		e.apply(c)
	}
}

// seekTransport moves the playhead after landing the edits that arrived before
// the move.
func (e *Engine) seekTransport(tick int64) error {
	e.flushPatternEdits()
	e.mod.rebase = true
	if err := e.transport.SeekTick(tick); err != nil {
		return err
	}
	if modulationEnabled && e.graphLFO != nil {
		e.graphLFO.absolute = max(0, e.songSampleAtTick(tick))
		e.graphLFO.cycle, e.graphLFO.loopStart = -1, 0
		if e.loopSong && e.scheduleDuration > 0 {
			e.graphLFO.cycle = tick / e.scheduleDuration
			e.graphLFO.loopStart = e.songSampleAtTick(e.graphLFO.cycle * e.scheduleDuration)
		}
	}
	return nil
}

// queuedCommand returns the command at a position in the combined order: the
// pending queue, then the unread ring, then the batch under test.
func (e *Engine) queuedCommand(index, ring int, cs []cmd.Command) cmd.Command {
	switch {
	case index < e.pendingLen:
		return e.pending[index]
	case index < e.pendingLen+ring:
		return e.commands[(e.commandRead+uint16(index-e.pendingLen))%uint16(len(e.commands))]
	}
	return cs[index-e.pendingLen-ring]
}

// PatternEditsValid reports whether the pattern edits in cs would all be
// accepted by this engine when they apply. Edits run in arrival order, so for
// each slot cs touches it takes the active slot and drum lanes, then every edit
// for that slot in the pending queue, the unread command ring and cs, in that
// order. Queued edits are applied without checks, since the engine judged them
// when they arrived; each edit in cs is validated. Other commands are ignored,
// including transport commands: a seek lands the edits ahead of it in the same
// order and does not change it. It copies the slot into stack scratch, mutates
// nothing and allocates nothing, and costs a pass over the queue and the batch
// per touched slot. Call it only from the render thread, which owns the engine,
// once the earlier batches have been pushed.
func (e *Engine) PatternEditsValid(cs []cmd.Command) bool {
	var seen [MaxTracks * 16 / 64]uint64
	ring := int(e.commandWrite - e.commandRead)
	for i := range cs {
		first := cs[i]
		if !isPatternEditOp(first.Op) {
			continue
		}
		track, slot := int(first.Track), editSlotIndex(first)
		if track >= e.tracks || slot >= 16 {
			return false
		}
		bit := track*16 + slot
		if seen[bit/64]&(1<<(bit%64)) != 0 {
			continue
		}
		seen[bit/64] |= 1 << (bit % 64)
		p := &e.patterns[track]
		kind, poly := e.voices[track].kind, e.voices[track].poly != nil
		scratch := p.slots[slot]
		var lanes [drum.LaneCount]seq.Pattern
		var lanesPtr *[drum.LaneCount]seq.Pattern
		if p.drumSlots != nil {
			lanes, lanesPtr = p.drumSlots[slot], &lanes
		}
		valid := true
		visit := func(c *cmd.Command, queued bool) {
			if !valid || !isPatternEditOp(c.Op) || int(c.Track) != track || editSlotIndex(*c) != slot {
				return
			}
			if queued {
				changeSlot(&scratch, lanesPtr, *c, kind, poly)
			} else if !editSlot(&scratch, lanesPtr, *c, kind, poly) {
				valid = false
			}
		}
		for j := 0; j < e.pendingLen; j++ {
			visit(&e.pending[j], true)
		}
		for k := 0; k < ring; k++ {
			visit(&e.commands[(e.commandRead+uint16(k))%uint16(len(e.commands))], true)
		}
		for m := i; m < len(cs); m++ {
			visit(&cs[m], false)
		}
		if !valid {
			return false
		}
	}
	return true
}

func (e *Engine) selectPatternNow(track, slot int, restart bool) {
	p := &e.patterns[track]
	e.releasePerformed(track, e.transport.Tick())
	if p.slots[slot].Performance != nil && p.playingNote != 0 {
		e.tapRelease(track, e.transport.Tick())
		v := &e.voices[track]
		if v.poly != nil {
			v.poly.Release(graph.Cohort{NoteID: p.playingNote, Generation: uint64(p.playingGen)})
		} else if v.kind == VoicePiano {
			e.releasePianoPattern(track)
		} else if keysEnabled && v.kind == VoiceKeys {
			e.releaseKeysPattern(track)
		} else if proVoicesEnabled && isProVoiceKind(v.kind) {
			e.releaseProVoicePattern(track)
		} else if sampleExpressionEnabled && v.sampler != nil {
			v.sampler.ReleaseCohort(sampleCohort(graph.Cohort{NoteID: p.playingNote, Generation: uint64(p.playingGen)}))
		} else {
			e.noteOff(track, 0xffff)
		}
		p.playingNote, p.heldValid = 0, false
	}
	if p.playingNote != 0 && p.playingGen == p.generation && p.active >= 0 {
		p.held = p.slots[p.active]
		p.heldSlot = uint8(p.active)
		p.heldStartTick = p.startTick
		p.heldGen = p.generation
		p.heldValid = true
	}
	p.slideFrom, p.slideAt = 0, 0
	p.forceValid = false
	if p.slots[slot].Performance == nil && p.playingNote != 0 && p.playingGen == p.generation && p.active >= 0 && e.switchSlideTarget(track, slot, e.transport.Tick(), restart) {
		p.slideFrom = p.playingNote
		p.slideAt = e.switchOnsetSample(track, slot, e.transport.Tick())
	} else if release, ok := e.normalSlideRelease(track, e.transport.Tick(), e.transport.Clock()); ok && p.playingNote == release.NoteID && release.Sample >= e.transport.Sample() {
		p.forceOff, p.forceGen, p.forceValid = release, p.generation, true
	}
	p.active = int8(slot)
	if p.performed != nil {
		p.performed.chase = true
	}
	if v := &e.voices[track]; v.prepared != nil {
		if v.prepared.SelectSlot(uint8(slot), 0, e.transport.Playing()) != nil {
			e.fault(FaultPreparedVoice)
			return
		}
	}
	if !e.nextPatternGeneration(track) {
		return
	}
	p.startTick = 0
	if restart {
		p.startTick = e.transport.Tick()
	}
	if e.renderFrames > 0 {
		e.scheduleTrack(track)
	}
	e.emit(cmd.Message{Kind: cmd.Switched, Track: uint8(track), A: uint16(slot), Tick: e.transport.Tick()})
}

func (e *Engine) scheduleAll() {
	for track := 0; track < e.tracks && !e.faulted; track++ {
		e.scheduleTrack(track)
	}
}

func (e *Engine) scheduleTrack(track int) {
	e.rescheduled = true
	p := &e.patterns[track]
	p.eventCount, p.eventIndex = 0, 0
	frames := e.renderFrames - e.renderFrame
	if !e.transport.Playing() || frames < 1 {
		return
	}
	clock := e.transport.Clock()
	startSample := e.transport.Sample()
	scratch := e.eventScratch[:]
	if p.performed != nil {
		scratch = p.performed.scratch
	}
	if p.active >= 0 {
		var n int
		var overflow bool
		if e.voices[track].kind == VoiceDrums || proVoicesEnabled && isProDrumVoiceKind(e.voices[track].kind) {
			for lane := drum.Lane(0); lane < drum.LaneCount; lane++ {
				n, overflow = seq.EventsAtTickInBlock(&p.drumSlots[p.active][lane], clock, uint8(track), uint8(p.active), p.startTick, startSample, frames, e.eventScratch[:])
				if overflow || p.eventCount+n > len(p.eventStorage()) {
					e.fault(FaultPatternEvents)
					return
				}
				for _, event := range e.eventScratch[:n] {
					p.eventStorage()[p.eventCount] = patternEvent{event: event, generation: p.generation}
					p.eventCount++
				}
			}
		} else {
			n, overflow = seq.EventsWithGatesAtTickInBlock(&p.slots[p.active], clock, uint8(track), uint8(p.active), p.startTick, startSample, frames, scratch)
			if overflow || p.eventCount+n > len(p.eventStorage()) {
				e.fault(FaultPatternEvents)
				return
			}
			for _, event := range scratch[:n] {
				if event.Kind == seq.NoteOn && event.Sample == p.slideAt && p.playingNote == p.slideFrom && p.slideFrom != 0 {
					event.Slide = true
				}
				p.eventStorage()[p.eventCount] = patternEvent{event: event, generation: p.generation}
				p.eventCount++
			}
		}
	}
	if p.heldValid && p.playingNote != 0 {
		n, overflow := seq.EventsWithGatesAtTickInBlock(&p.held, clock, uint8(track), p.heldSlot, p.heldStartTick, startSample, frames, e.eventScratch[:])
		if overflow {
			e.fault(FaultPatternEvents)
			return
		}
		for _, event := range e.eventScratch[:n] {
			if event.Kind != seq.NoteOff || event.NoteID != p.playingNote {
				continue
			}
			if p.eventCount == len(p.eventStorage()) {
				e.fault(FaultPatternEvents)
				return
			}
			p.eventStorage()[p.eventCount] = patternEvent{event: event, generation: p.heldGen}
			p.eventCount++
		}
	}
	if p.forceValid && p.playingNote == p.forceOff.NoteID && p.forceOff.Sample >= startSample && p.forceOff.Sample < startSample+int64(frames) {
		if p.eventCount == len(p.eventStorage()) {
			e.fault(FaultPatternEvents)
			return
		}
		p.eventStorage()[p.eventCount] = patternEvent{event: p.forceOff, generation: p.forceGen}
		p.eventCount++
	}
	e.scheduleSwitchRelease(track, clock, startSample, frames)
	for i := 1; i < p.eventCount; i++ {
		current := p.eventStorage()[i]
		j := i
		for j > 0 && patternEventBefore(current, p.eventStorage()[j-1], p.drumSlots != nil) {
			p.eventStorage()[j] = p.eventStorage()[j-1]
			j--
		}
		p.eventStorage()[j] = current
	}
}

func patternEventBefore(a, b patternEvent, isDrum bool) bool {
	if a.event.Sample != b.event.Sample {
		return a.event.Sample < b.event.Sample
	}
	if a.event.Kind != b.event.Kind {
		return patternEventPriority(a.event.Kind) < patternEventPriority(b.event.Kind)
	}
	if isDrum && a.event.Note != b.event.Note {
		priority := func(lane uint8) uint8 {
			if lane == uint8(drum.CH) {
				return uint8(drum.OH)
			}
			if lane == uint8(drum.OH) {
				return uint8(drum.CH)
			}
			return lane
		}
		return priority(a.event.Note) < priority(b.event.Note)
	}
	return a.event.NoteID < b.event.NoteID
}

// switchOnsetSample is where the switched-to pattern's first note starts. The
// scheduler swings a step by its absolute index, tick/grid from the song's
// start, whether the pattern starts at tick 0 or restarts at tick (a chain
// advance is a restart), so the swing is counted that way here too, not from
// the outgoing pattern's start: a chain's current pattern starts mid-song.
func (e *Engine) switchOnsetSample(track, slot int, tick int64) int64 {
	pattern := &e.patterns[track].slots[slot]
	step := tick / pattern.GridTicks()
	if seq.FeelEnabled {
		tick += seq.FeelDelay(pattern, step)
	} else if step&1 != 0 {
		tick += (pattern.GridTicks()*int64(pattern.SwingPermille) + 500) / 1000
	}
	return e.transport.Clock().SampleAtTick(tick)
}

func (e *Engine) switchSlideTarget(track, slot int, tick int64, restart bool) bool {
	p := &e.patterns[track]
	if p.playingNote == 0 || p.playingGen != p.generation || p.active < 0 || (p.playingNote-1)/8+1 != (tick-p.startTick%p.slots[p.active].GridTicks())/p.slots[p.active].GridTicks() {
		return false
	}
	return e.switchWouldSlide(track, slot, tick, restart)
}

func (e *Engine) switchWouldSlide(track, slot int, tick int64, restart bool) bool {
	p := &e.patterns[track]
	if p.active < 0 || slot < 0 || slot >= len(p.slots) || (tick-p.startTick)%p.slots[p.active].GridTicks() != 0 {
		return false
	}
	source := &p.slots[p.active]
	targetStep := (tick - p.startTick%source.GridTicks()) / source.GridTicks()
	sourceStep := targetStep - 1
	if sourceStep < p.startTick/p.slots[p.active].GridTicks() {
		return false
	}
	sourceIndex := (sourceStep - p.startTick/source.GridTicks()) % int64(source.Len)
	old, err := seq.UnpackStep(source.Steps[sourceIndex])
	if err != nil || !old.Gate || !old.Slide || !seq.ProbabilityHit(old.Probability, source.Seed, uint8(track), uint8(p.active), (sourceStep-p.startTick/source.GridTicks())/int64(source.Len), uint8(sourceIndex)) {
		return false
	}
	target := &p.slots[slot]
	localStep := tick / target.GridTicks()
	if restart {
		localStep = 0
	}
	targetIndex := uint8(localStep % int64(target.Len))
	next, err := seq.UnpackStep(target.Steps[targetIndex])
	return err == nil && target.Chords[targetIndex].Count == 0 && next.Gate && !next.Tie && seq.ProbabilityHit(next.Probability, target.Seed, uint8(track), uint8(slot), localStep/int64(target.Len), targetIndex)
}

func (e *Engine) scheduleSwitchRelease(track int, clock seq.Clock, startSample int64, frames int) {
	p := &e.patterns[track]
	if p.active < 0 || p.drumSlots != nil {
		return
	}
	for i := 0; i < e.pendingLen; i++ {
		c := e.pending[i]
		slot, restart := -1, false
		switch c.Op {
		case cmd.OpSelectPattern:
			if int(c.Track) != track {
				continue
			}
			slot, restart = int(c.Index), c.Arg1 == 1
		case cmd.OpLaunchScene:
			if int(c.Index) >= len(e.scenes) {
				continue
			}
			binding := e.scenes[c.Index].Track[track]
			if binding.Mode != SceneSlot || p.active == int8(binding.Slot) {
				continue
			}
			slot = int(binding.Slot)
		default:
			continue
		}
		e.scheduleNormalRelease(track, slot, c.Tick, restart, clock, startSample, frames)
	}
	if !e.placementSchedule && e.songMode && (e.songIndex+1 < len(e.schedule) || e.loopSong) {
		next := (e.songIndex + 1) % len(e.schedule)
		binding := e.scenes[e.schedule[next].Scene].Track[track]
		if binding.Mode == SceneSlot && p.active != int8(binding.Slot) {
			e.scheduleNormalRelease(track, int(binding.Slot), e.songEndTick, false, clock, startSample, frames)
		}
	}
	if slot, ok := e.chainTargetAt(track, p.chainDue); ok {
		e.scheduleNormalRelease(track, slot, p.chainDue, true, clock, startSample, frames)
	}
}

func (e *Engine) scheduleNormalRelease(track, slot int, switchTick int64, restart bool, clock seq.Clock, startSample int64, frames int) {
	p := &e.patterns[track]
	if e.switchWouldSlide(track, slot, switchTick, restart) {
		return
	}
	release, ok := e.normalSlideRelease(track, switchTick, clock)
	if !ok {
		return
	}
	offSample := release.Sample
	if offSample < startSample && p.playingNote == release.NoteID && startSample < clock.SampleAtTick(switchTick) {
		offSample = startSample
		release.Sample = offSample
		release.Tick = clock.TickAtSample(startSample)
	}
	if offSample < startSample || offSample >= startSample+int64(frames) {
		return
	}
	if p.eventCount == len(p.eventStorage()) {
		e.fault(FaultPatternEvents)
		return
	}
	p.eventStorage()[p.eventCount] = patternEvent{event: release, generation: p.generation}
	p.eventCount++
}

func (e *Engine) normalSlideRelease(track int, switchTick int64, clock seq.Clock) (seq.Event, bool) {
	p := &e.patterns[track]
	if p.active < 0 || switchTick < p.slots[p.active].GridTicks() || (switchTick-p.startTick)%p.slots[p.active].GridTicks() != 0 {
		return seq.Event{}, false
	}
	source := &p.slots[p.active]
	grid := source.GridTicks()
	step := (switchTick-p.startTick%grid)/grid - 1
	local := step - p.startTick/grid
	if local < 0 {
		return seq.Event{}, false
	}
	index := uint8(local % int64(source.Len))
	old, err := seq.UnpackStep(source.Steps[index])
	if err != nil || !old.Gate || !old.Slide || !seq.ProbabilityHit(old.Probability, source.Seed, uint8(track), uint8(p.active), local/int64(source.Len), index) {
		return seq.Event{}, false
	}
	startTick := step*grid + p.startTick%grid
	endTick := switchTick
	if seq.FeelEnabled {
		startTick += seq.FeelDelay(source, step)
	} else if step&1 != 0 {
		startTick += (source.GridTicks()*int64(source.SwingPermille) + 500) / 1000
	}
	if seq.FeelEnabled {
		endTick += seq.FeelDelay(source, step+1)
	} else if (step+1)&1 != 0 {
		endTick += (source.GridTicks()*int64(source.SwingPermille) + 500) / 1000
	}
	last := old.Ratchet - 1
	onset := seq.RatchetTick(startTick, endTick, old.Ratchet, last)
	gateTicks := (endTick - onset) * int64(source.GatePercent) / 100
	if gateTicks < 30 {
		gateTicks = 30
	}
	offTick := onset + gateTicks
	offSample := clock.SampleAtTick(offTick)
	noteID := step*8 + int64(last) + 1
	return seq.Event{Kind: seq.NoteOff, NoteID: noteID, Tick: offTick, Sample: offSample, Track: uint8(track), Slot: uint8(p.active), StepIndex: index}, true
}

// pendingSwitchSlides decides before the outgoing gate closes. The scene or
// pattern command is already quantized in the pending queue by this point.
func (e *Engine) pendingSwitchSlides(track int, off seq.Event) bool {
	p := &e.patterns[track]
	if p.active < 0 || p.playingNote != off.NoteID {
		return false
	}
	grid := p.slots[p.active].GridTicks()
	switchTick := ((off.NoteID-1)/8+1)*grid + p.startTick%grid
	for i := 0; i < e.pendingLen; i++ {
		c := e.pending[i]
		if c.Tick != switchTick {
			continue
		}
		switch c.Op {
		case cmd.OpSelectPattern:
			if int(c.Track) == track {
				return e.switchSlideTarget(track, int(c.Index), switchTick, c.Arg1 == 1)
			}
		case cmd.OpLaunchScene:
			if int(c.Index) < len(e.scenes) {
				binding := e.scenes[c.Index].Track[track]
				if binding.Mode == SceneSlot && p.active != int8(binding.Slot) {
					return e.switchSlideTarget(track, int(binding.Slot), switchTick, false)
				}
			}
		}
	}
	if !e.placementSchedule && e.songMode && e.songEndTick == switchTick && (e.songIndex+1 < len(e.schedule) || e.loopSong) {
		next := (e.songIndex + 1) % len(e.schedule)
		binding := e.scenes[e.schedule[next].Scene].Track[track]
		return binding.Mode == SceneSlot && p.active != int8(binding.Slot) && e.switchSlideTarget(track, int(binding.Slot), switchTick, false)
	}
	if slot, ok := e.chainTargetAt(track, switchTick); ok {
		return e.switchSlideTarget(track, slot, switchTick, true)
	}
	return false
}

func (e *Engine) processPatternEvents(kind seq.EventKind) {
	if !e.transport.Playing() || e.faulted {
		return
	}
	sample := e.transport.Sample()
	for track := 0; track < e.tracks; track++ {
		p := &e.patterns[track]
		if kind == seq.NoteOn {
			e.chasePerformed(track)
		}
		for p.eventIndex < p.eventCount {
			item := p.eventStorage()[p.eventIndex]
			controller := kind == seq.NoteExpression && item.event.Kind == seq.GroupExpression
			if item.event.Sample > sample || item.event.Sample == sample && item.event.Kind != kind && !controller {
				break
			}
			p.eventIndex++
			if item.event.Sample < sample {
				continue
			}
			if p.slots[item.event.Slot].Performance != nil {
				e.performedEvent(track, item)
				continue
			}
			if kind == seq.NoteOff {
				matching := p.playingNote == item.event.NoteID && p.playingGen == item.generation
				if matching && (p.slideFrom == item.event.NoteID && sample <= p.slideAt || e.pendingSwitchSlides(track, item.event)) {
					continue
				}
				released := false
				pool := e.voices[track].poly
				if pool != nil {
					released = pool.Release(graph.Cohort{NoteID: item.event.NoteID, Generation: uint64(item.generation)})
				}
				if matching {
					if pool == nil {
						if e.voices[track].kind == VoicePiano {
							e.releasePianoPattern(track)
						} else if keysEnabled && e.voices[track].kind == VoiceKeys {
							e.releaseKeysPattern(track)
						} else if proVoicesEnabled && isProVoiceKind(e.voices[track].kind) {
							e.releaseProVoicePattern(track)
						} else if bandVoicesEnabled && isBandVoiceKind(e.voices[track].kind) {
							e.releaseBandVoicePattern(track)
						} else if sampleExpressionEnabled && e.voices[track].sampler != nil {
							e.voices[track].sampler.ReleaseCohort(sampleCohort(graph.Cohort{NoteID: item.event.NoteID, Generation: uint64(item.generation)}))
						} else if sampleChordsEnabled && e.voices[track].kind == VoicePrepared && e.voices[track].packNotes != nil {
							// Release only this step's cohort, so an overlapping
							// later chord step keeps sounding.
							e.voices[track].packNotes.releaseCohort(graph.Cohort{NoteID: item.event.NoteID, Generation: uint64(item.generation)})
						} else {
							e.noteOff(track, 0xffff)
						}
						released = true
					}
					p.playingNote = 0
					p.heldValid = false
					p.forceValid = false
				}
				if released {
					e.tap.fire(track, item.event)
					e.emit(cmd.Message{Kind: cmd.NoteOff, Track: uint8(track), Tick: item.event.Tick})
				}
				continue
			}
			if item.generation != p.generation {
				continue
			}
			event := item.event
			if kind == seq.NoteExpression {
				if p.playingNote != 0 && p.playingGen == item.generation {
					e.applyStepExpression(track, p.slots[p.active].ExpressionAt(int(event.StepIndex)))
				}
				continue
			}
			// A new note ends the one it replaces, including a slide's source.
			e.tapRelease(track, event.Tick)
			e.voices[track].expressionGroup = expression.Group{}
			switch e.voices[track].kind {
			case VoiceAcid:
				e.voices[track].acid.NoteOn(event.Note, event.Accent, event.Slide, event.Velocity)
			case VoiceGuitar:
				e.voices[track].guitar.NoteOn(event.Note, event.Velocity, event.Accent, event.Slide)
			case VoiceModal:
				e.voices[track].modal.NoteOn(event.Note, event.Velocity, event.Slide)
			case VoiceSample:
				v := &e.voices[track]
				if sampleExpressionEnabled && p.playingNote != 0 {
					v.sampler.ReleaseCohort(sampleCohort(graph.Cohort{NoteID: p.playingNote, Generation: uint64(p.playingGen)}))
				}
				notes, count := event.Notes, uint8(1)
				if sampleChordsEnabled && event.NoteCount > 0 {
					count = event.NoteCount
				} else {
					notes[0] = event.Note
				}
				for n := uint8(0); n < count; n++ {
					var err error
					if sampleExpressionEnabled {
						v.samplerNote, err = v.sampler.NoteOnCohort(notes[n], event.Velocity, sampleCohort(graph.Cohort{NoteID: event.NoteID, Generation: uint64(item.generation)}))
					} else {
						v.samplerNote, err = v.sampler.NoteOn(notes[n], event.Velocity)
					}
					if err != nil {
						e.fault(FaultVoiceUnsupported)
						return
					}
				}
			case VoiceGraph:
				if pool := e.voices[track].poly; pool != nil {
					if !event.Slide {
						pool.ReleaseSequenced()
					}
					notes, count := event.Notes, event.NoteCount
					if count == 0 {
						notes[0] = event.Note
						count = 1
					}
					if _, err := pool.NoteOn(notes, count, event.Velocity, event.Slide, graph.Cohort{NoteID: event.NoteID, Generation: uint64(item.generation)}); err != nil {
						e.fault(FaultPolyNote)
						return
					}
				} else {
					e.voices[track].graph.NoteOn(event.Note, event.Velocity, event.Slide)
					e.voices[track].graphNote, e.voices[track].graphHeld = event.Note, true
				}
			case VoiceGraphPoly:
				e.voices[track].legacyPoly.NoteOn(event.Note, event.Velocity, event.Slide)
			case VoicePrepared:
				notes, count := event.Notes, uint8(1)
				if sampleChordsEnabled && event.NoteCount > 0 {
					count = event.NoteCount
				} else {
					notes[0] = event.Note
				}
				for n := uint8(0); n < count; n++ {
					var err error
					if sampleChordsEnabled && e.voices[track].packNotes != nil {
						// One per-step cohort for the whole chord: every note
						// attacks in this same event, before the next frame
						// renders, so simultaneous notes share one frame.
						err = e.voices[track].packNotes.noteOnCohort(notes[n], event.Velocity, graph.Cohort{NoteID: event.NoteID, Generation: uint64(item.generation)}, expression.Sustain)
					} else {
						err = e.voices[track].prepared.NoteOn(notes[n], event.Velocity)
					}
					if err != nil {
						e.fault(FaultPreparedVoice)
						return
					}
				}
			case VoicePiano:
				if event.Slide && p.playingNote != 0 {
					e.releasePianoPattern(track)
				}
				p.playingPitches, p.playingPitchCount = event.Notes, event.NoteCount
				if p.playingPitchCount == 0 {
					p.playingPitches[0], p.playingPitchCount = event.Note, 1
				}
				for n := uint8(0); n < p.playingPitchCount; n++ {
					if e.voices[track].piano.NoteOn(p.playingPitches[n], event.Velocity) != nil {
						e.fault(FaultScheduledNote)
						return
					}
				}
			case VoiceKeys:
				if keysEnabled {
					if event.Slide && p.playingNote != 0 {
						e.releaseKeysPattern(track)
					}
					p.playingPitches, p.playingPitchCount = event.Notes, event.NoteCount
					if p.playingPitchCount == 0 {
						p.playingPitches[0], p.playingPitchCount = event.Note, 1
					}
					for n := uint8(0); n < p.playingPitchCount; n++ {
						if e.voices[track].keys.NoteOn(p.playingPitches[n], event.Velocity) != nil {
							e.fault(FaultScheduledNote)
							return
						}
					}
				}
			case VoiceWavetable, VoiceGranular:
				if proVoicesEnabled && !e.noteOnProVoicePattern(track, p, event) {
					return
				}
			case VoiceBrassSection, VoiceBandChimes:
				if bandVoicesEnabled && !e.noteOnBandVoicePattern(track, p, event) {
					return
				}
			case VoiceDrums:
				if event.Note >= uint8(drum.LaneCount) {
					e.fault(FaultScheduledNote)
					return
				}
				e.voices[track].drums.Hit(drum.Lane(event.Note), event.Velocity, event.Accent)
			default:
				if proVoicesEnabled && isProVoiceKind(e.voices[track].kind) {
					if !e.noteOnProVoicePattern(track, p, event) {
						return
					}
					break
				}
				e.fault(FaultVoiceUnsupported)
				return
			}
			if e.voices[track].kind != VoiceDrums && (!proVoicesEnabled || !isProDrumVoiceKind(e.voices[track].kind)) {
				e.voices[track].noteActive = false // score notes use scheduler identities
				p.playingNote, p.playingGen = event.NoteID, item.generation
				e.applyStepExpression(track, p.slots[p.active].ExpressionAt(int(event.StepIndex)))
				p.playingPitch = event.Note
				p.heldValid = false
				p.slideFrom, p.slideAt = 0, 0
				p.forceValid = false
			}
			e.tap.fire(track, event)
			e.emit(cmd.Message{Kind: cmd.NoteOn, Track: uint8(track), A: uint16(event.Note), Tick: event.Tick})
		}
	}
}

func patternEventPriority(kind seq.EventKind) int {
	if kind == seq.NoteOff {
		return 0
	}
	if kind == seq.NoteOn {
		return 1
	}
	if kind == seq.GroupExpression {
		return 3
	}
	return 2
}

func (e *Engine) applyStepExpression(track int, params seq.Expression) {
	switch e.voices[track].kind {
	case VoiceGraph:
		if pool := e.voices[track].poly; pool != nil {
			p := &e.patterns[track]
			pool.SetExpression(graph.Cohort{NoteID: p.playingNote, Generation: uint64(p.playingGen)}, params)
		} else {
			e.voices[track].graph.SetExpression(params)
		}
	case VoiceAcid:
		e.voices[track].acid.SetExpression(params)
	case VoiceSample:
		if sampleExpressionEnabled {
			v := &e.voices[track]
			if err := v.sampler.SetExpression(v.samplerNote, params); err != nil {
				e.fault(FaultVoiceUnsupported)
			}
		}
	case VoiceBrassSection:
		if bandVoicesEnabled {
			e.applyBandVoiceExpression(track, params)
		}
	default:
		if proVoicesEnabled && isProVoiceKind(e.voices[track].kind) {
			e.applyProVoiceExpression(track, params)
		}
	}
}

// Cohorts and shared lanes must never wrap into an old voice's identity.
// Legacy step-only mono wrapping behavior is retained for compatibility.
func (e *Engine) nextPatternGeneration(track int) bool {
	p := &e.patterns[track]
	if p.generation == ^uint32(0) && (e.voices[track].poly != nil || p.performed != nil) {
		e.fault(FaultPolyGeneration)
		return false
	}
	p.generation++
	return true
}
