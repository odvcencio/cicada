package graph

import (
	"m31labs.dev/cicada/kernel/expression"
)

// MaxPolyphony is the experimental per-track limit. Storage is fixed at load.
const MaxPolyphony = 4

// LiveGeneration is disjoint from the sequencer's uint32 pattern generations.
const LiveGeneration uint64 = 1 << 63

// Cohort identifies one sequencer onset across pattern generations.
// All pitches share a gate. A stale release cannot affect a replacement onset.
type Cohort struct {
	NoteID     int64
	Generation uint64
}

type Handle struct {
	Slot uint8
	ID   uint64
}

type poolSlot struct {
	voice            *Voice
	id               uint64
	cohort           Cohort
	group            expression.Group
	gated            bool
	release          int
	last, tail, peak float32
	// prev is the output sample before last; steal declick slopes are
	// derived from (last - prev) when a slot is stolen.
	prev float32
	slotAcoustic
	tailLeft    int
	quietFrames int
}

// Pool sums four graph slots in ascending order. Allocation picks the lowest
// free slot, then the quietest releasing slot, then the oldest gated slot.
// A steal has a single bounded 5 ms declick tail, never an additional voice.
type Pool struct {
	slots                     [MaxPolyphony]poolSlot
	serial                    uint64
	releaseFrames, tailFrames int
	authoredRelease           bool
	releaseLimitFrames        int
	releaseQuietFrames        int
	poolAcoustic
}

func NewPool(program Program, sampleRate int) (*Pool, error) {
	return NewPoolFromProgram(&program, sampleRate)
}

// NewPoolFromProgram prepares the fixed voice pool from an immutable program.
func NewPoolFromProgram(program *Program, sampleRate int) (*Pool, error) {
	return NewPoolFromProgramWithModulators(program, sampleRate, nil)
}

func NewPoolFromProgramWithModulators(program *Program, sampleRate int, modulators *[MaxModulators]float32) (*Pool, error) {
	if program == nil {
		return nil, validationError("nil graph program")
	}
	if err := ValidateProgram(program, sampleRate); err != nil {
		return nil, err
	}
	p := &Pool{releaseFrames: sampleRate * 30 / 1000, tailFrames: sampleRate * 5 / 1000}
	p.initPoolAcoustic(program, sampleRate)
	for _, node := range program.Nodes[:program.Len] {
		p.authoredRelease = p.authoredRelease || node.Op == ADSR
	}
	// ADSR stages are bounded to 30 seconds. Allow the decimator/filter tail
	// to settle; malformed gates still cannot keep a released slot forever.
	p.releaseQuietFrames = delaySamples(program)
	if usesQuality(program) {
		p.releaseQuietFrames = (p.releaseQuietFrames + 1) / 2
	}
	// A silent gap can precede a later delayed impulse. Wait longer than the
	// sum of all bounded rings, including serial delays and comb feedback.
	p.releaseQuietFrames += 64
	p.releaseLimitFrames = sampleRate*30 + p.releaseFrames + p.releaseQuietFrames
	for i := range p.slots {
		v, err := NewVoiceFromProgramWithModulators(program, sampleRate, modulators)
		if err != nil {
			return nil, err
		}
		p.slots[i].voice = v
	}
	return p, nil
}

// NoteOn starts a complete cohort only after validating every pitch and ID.
// Slides are supported for one pitch only; chords cannot slide or ratchet.
func (p *Pool) NoteOn(notes [4]uint8, count, velocity uint8, slide bool, cohort Cohort) ([4]Handle, error) {
	var handles [4]Handle
	if count < 1 || count > MaxPolyphony || velocity > 127 || cohort.NoteID <= 0 || p.serial > ^uint64(0)-uint64(count) || slide && count != 1 {
		return handles, validationError("invalid polyphonic cohort")
	}
	for i := uint8(0); i < count; i++ {
		if notes[i] > 127 {
			return handles, validationError("polyphonic pitch is out of range")
		}
		for j := uint8(0); j < i; j++ {
			if notes[i] == notes[j] {
				return handles, validationError("polyphonic pitches must be distinct")
			}
		}
	}
	for n := uint8(0); n < count; n++ {
		slot := -1
		if slide {
			for i := range p.slots {
				if p.slots[i].gated && (slot < 0 || p.slots[i].id > p.slots[slot].id) {
					slot = i
				}
			}
		}
		carried := slot >= 0
		if slot < 0 {
			releasing := false
			for i := range p.slots {
				s := &p.slots[i]
				if !s.gated && s.release == 0 && s.tailLeft == 0 {
					slot = i
					break
				}
				if !s.gated {
					level := p.quietness(i)
					old := float64(0)
					if slot >= 0 {
						old = p.quietness(slot)
					}
					if !releasing || level < old {
						slot, releasing = i, true
					}
				} else if !releasing && (slot < 0 || s.id < p.slots[slot].id) {
					slot = i
				}
			}
		}
		s := &p.slots[slot]
		if !carried {
			s.tail = s.last
			if !p.applyPoolSteal(s) {
				s.tailLeft = p.tailFrames
				if s.last == 0 {
					s.tailLeft = 0
				}
			}
			s.voice.resetDeterministic()
			s.peak = 0
			p.applyPoolSlotSeed(s, slot, cohort)
		}
		s.voice.NoteOn(notes[n], velocity, carried)
		p.serial++
		s.id, s.cohort, s.gated, s.release = p.serial, cohort, true, 0
		s.group = expression.Group{}
		s.quietFrames = 0
		handles[n] = Handle{Slot: uint8(slot), ID: s.id}
	}
	return handles, nil
}

func (p *Pool) NoteOff(handle Handle) bool {
	if handle.Slot >= MaxPolyphony || handle.ID == 0 {
		return false
	}
	s := &p.slots[handle.Slot]
	if s.id != handle.ID || !s.gated {
		return false
	}
	s.voice.NoteOff()
	s.gated = false
	if !p.applyPoolNoteOff(s) {
		s.release = p.releaseFrames
		if p.authoredRelease {
			s.release = p.releaseLimitFrames
		}
	}
	return true
}

// Release gates only slots belonging to this exact onset and generation.
func (p *Pool) Release(cohort Cohort) bool {
	released := false
	for i := range p.slots {
		s := &p.slots[i]
		if s.cohort == cohort && s.gated {
			released = p.NoteOff(Handle{Slot: uint8(i), ID: s.id}) || released
		}
	}
	return released
}

// SetExpression updates all gated pitches in one sequencer cohort. Stale
// generations and releasing voices retain their own controls.
func (p *Pool) SetExpression(cohort Cohort, params expression.Params) bool {
	updated := false
	for i := range p.slots {
		s := &p.slots[i]
		if s.gated && s.cohort == cohort {
			s.voice.SetExpression(params)
			updated = true
		}
	}
	return updated
}

func (p *Pool) ReleaseAll() {
	for i := range p.slots {
		p.NoteOff(Handle{Slot: uint8(i), ID: p.slots[i].id})
	}
}

func (p *Pool) ReleaseLive() {
	for i := range p.slots {
		if p.slots[i].cohort.Generation == LiveGeneration {
			p.NoteOff(Handle{Slot: uint8(i), ID: p.slots[i].id})
		}
	}
}

func (p *Pool) ReleaseSequenced() {
	for i := range p.slots {
		if p.slots[i].cohort.Generation != LiveGeneration {
			p.NoteOff(Handle{Slot: uint8(i), ID: p.slots[i].id})
		}
	}
}
func (p *Pool) ActiveVoices() int {
	n := 0
	for i := range p.slots {
		s := &p.slots[i]
		if s.gated || s.release > 0 || s.tailLeft > 0 {
			n++
		}
	}
	return n
}

// Reset retains the monotonic serial so pre-reset handles remain stale. The
// opt-in pool reseeds noise; legacy mono Voice.Reset semantics are unchanged.
// DC-blocker state is also cleared so a reset pool starts from silence.
func (p *Pool) Reset() {
	p.resetPoolDC()
	for i := range p.slots {
		v := p.slots[i].voice
		v.resetDeterministic()
		p.slots[i] = poolSlot{voice: v}
	}
}

func (p *Pool) Next() float32 {
	var sum float64
	for i := range p.slots {
		s := &p.slots[i]
		var y float32
		if s.gated || s.release > 0 {
			y = s.voice.Next()
			level := y
			if level < 0 {
				level = -level
			}
			if level > s.peak {
				s.peak = level
			}
			if !s.gated {
				if p.authoredRelease {
					// Only scan envelope nodes when the output could be silent.
					// Audible tails need no extra traversal of the graph.
					quiet := y > -1e-7 && y < 1e-7
					if quiet {
						level, _ := s.voice.envelopeLevel()
						quiet = level < 1e-7
					}
					if quiet {
						s.quietFrames++
					} else {
						s.quietFrames = 0
					}
					if s.quietFrames >= p.releaseQuietFrames {
						s.release = 1
					}
				}
				if scaled, ok := p.stepAcousticRelease(s, y); ok {
					y = scaled
				} else if !p.authoredRelease || s.release <= p.releaseFrames {
					y *= float32(s.release) / float32(p.releaseFrames)
				}
				s.release--
				if s.release == 0 {
					p.clearSlotReleaseTotal(s)
					s.voice.resetDeterministic()
				}
			}
		}
		if s.tailLeft > 0 {
			if withTail, ok := p.stepAcousticTail(s, y); ok {
				y = withTail
			} else {
				y += s.tail * float32(s.tailLeft) / float32(p.tailFrames)
			}
			s.tailLeft--
			if s.tailLeft == 0 {
				p.finishAcousticTail(s)
				s.tail = 0
			}
		}
		s.prev = s.last
		s.last = y
		sum += float64(y)
	}
	return p.applyPoolDC(float32(sum))
}

func (v *Voice) resetDeterministic() {
	v.Reset()
	for i := 0; i < int(v.program.Len); i++ {
		v.states[i].noise = uint32(i+1)*0x9e3779b9 ^ 0xa5a5a5a5
	}
}

// Idle includes released voices, all steal/declick tails, and DC-blocker
// settling. It is safe to omit Next calls only in this state; individual
// zero output samples are not evidence that authored envelopes or delayed
// graph audio have ended.
func (p *Pool) Idle() bool {
	if !p.acousticIdle() {
		return false
	}
	for i := range p.slots {
		s := &p.slots[i]
		// Next clears last on the first fully inactive sample. Keep that
		// cleanup sample: a later steal uses last to seed its declick tail.
		if s.gated || s.release > 0 || s.tailLeft > 0 || s.last != 0 {
			return false
		}
	}
	return true
}

// Envelope/peak levels remain stable through oscillator zero crossings.
// Include the one bounded declick tail when ranking released voices.
func (p *Pool) quietness(slot int) float64 {
	s := &p.slots[slot]
	tail := float64(s.tail)
	if tail < 0 {
		tail = -tail
	}
	releaseDenom := p.acousticReleaseDenom(s)
	level := float64(s.peak) * float64(s.release) / float64(releaseDenom)
	if p.authoredRelease {
		envelope, _ := s.voice.envelopeLevel()
		level = float64(s.peak) * float64(envelope)
	}
	tailFrames := p.acousticTailFrames(s)
	return level + tail*float64(s.tailLeft)/float64(tailFrames)
}
