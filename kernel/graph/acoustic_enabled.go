//go:build !tinygo || band

package graph

import (
	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/dsp/subnormal"
)

const graphAcousticEnabled = true

type voiceAcoustic struct {
	acousticSeed       uint64
	acousticSeedPinned bool
	acousticCounter    uint64
	acousticSlot       uint8
	acousticLFOOffset  uint64
}

func (v *Voice) resetVoiceAcoustic() {
	v.acousticSeed, v.acousticSeedPinned, v.acousticCounter = 0, false, 0
	v.acousticSlot, v.acousticLFOOffset = 0, 0
}

func (v *Voice) prepareAcousticNoteOn(note uint8) (bool, uint64) {
	if !v.program.acousticEnabled() {
		return false, 0
	}
	var seed uint64
	if v.acousticSeedPinned {
		seed = v.acousticSeed
		v.acousticSeedPinned = false
	} else {
		v.acousticCounter++
		seed = acousticMix(uint64(note)+0x100, v.acousticCounter, uint64(v.acousticSlot), uint64(v.samples)+uint64(note)<<8)
		if seed == 0 {
			seed = 1
		}
		v.acousticSeed = seed
	}
	v.acousticLFOOffset = acousticMix(seed, 0x1f0, uint64(note), uint64(v.acousticSlot)) % 96000
	if v.quality != nil {
		v.spreadPhase(uint32(seed) ^ uint32(seed>>32))
	}
	return true, seed
}

func (v *Voice) applyAcousticLFOOffset(sample uint64) uint64 {
	if v.program.acousticEnabled() {
		return sample + v.acousticLFOOffset
	}
	return sample
}

// setAcousticSlotSeed pins the seed for the next NoteOn. The pool calls
// it after resetDeterministic and before NoteOn, so chord members in
// different slots (and successive steals of one slot) get independent
// carrier, noise and LFO phases.
func (v *Voice) setAcousticSlotSeed(slot uint8, seed uint64) {
	v.acousticSlot = slot
	v.acousticSeed = seed
	v.acousticSeedPinned = true
}

// acousticGateLevel reports the current authored gate/envelope level for
// the pool's acoustic release bookkeeping: the loudest live Envelope or
// ADSR level, or unity when the graph has no envelope node.
func (v *Voice) acousticGateLevel() float32 {
	level := float32(0)
	exists := false
	for i := 0; i < int(v.program.Len); i++ {
		var value float32
		switch v.program.Nodes[i].Op {
		case Envelope:
			value = v.states[i].env
		case ADSR:
			if v.quality == nil {
				continue
			}
			value = float32(v.quality.nodes[i].envelope.level)
		default:
			continue
		}
		exists = true
		if value > level {
			level = value
		}
	}
	if !exists {
		return 1
	}
	return level
}

type slotAcoustic struct {
	stealCubic           bool
	tailSlope            float32
	tailTotal            int
	acousticLevel        float32
	acousticReleaseTotal int
}

type poolAcoustic struct {
	sampleRate            int
	acoustic              bool
	acousticReleaseFrames int
	tailCubicFrames       int
	dcEnabled             bool
	dcAlpha               float32
	dcXPrev               float32
	dcYPrev               float32
}

func (p *Pool) initPoolAcoustic(program *Program, sampleRate int) {
	p.sampleRate = sampleRate
	if program.acousticEnabled() {
		p.acoustic = true
		p.acousticReleaseFrames = int(program.EffectiveAcousticReleaseMS() * float32(sampleRate) / 1000)
		if p.acousticReleaseFrames < 1 {
			p.acousticReleaseFrames = 1
		}
		p.tailCubicFrames = sampleRate * 3 / 2000
		if p.tailCubicFrames < 1 {
			p.tailCubicFrames = 1
		}
		p.dcEnabled = true
		p.dcAlpha = float32(detmath.Exp(-2 * 3.141592653589793 * 15 / float64(sampleRate)))
	}
}

// SetDCBlockerEnabled explicitly turns the post-sum 15 Hz DC blocker on
// or off. Acoustic programs start with it enabled; legacy pools start
// with it disabled and stay bit-identical unless this is called.
func (p *Pool) SetDCBlockerEnabled(on bool) {
	if on && p.dcAlpha == 0 && p.sampleRate > 0 {
		p.dcAlpha = float32(detmath.Exp(-2 * 3.141592653589793 * 15 / float64(p.sampleRate)))
	}
	p.dcEnabled = on
	p.dcXPrev, p.dcYPrev = 0, 0
}

func (p *Pool) dcActive() bool {
	return p.dcEnabled && p.dcAlpha != 0
}

func (p *Pool) resetPoolDC() {
	p.dcXPrev, p.dcYPrev = 0, 0
}

func (p *Pool) applyPoolSteal(s *poolSlot) bool {
	if p.acoustic && s.last != 0 {
		s.stealCubic = true
		s.tailTotal = p.tailCubicFrames
		s.tailLeft = p.tailCubicFrames
		lim := 2 * s.last
		if lim < 0 {
			lim = -lim
		}
		s.tailSlope = clamp(float32(p.tailCubicFrames)*(s.last-s.prev), -lim, lim)
		s.acousticLevel, s.acousticReleaseTotal = 0, 0
		return true
	}
	s.stealCubic = false
	s.tailSlope = 0
	s.tailTotal = p.tailFrames
	s.acousticLevel, s.acousticReleaseTotal = 0, 0
	return false
}

func (p *Pool) applyPoolSlotSeed(s *poolSlot, slot int, cohort Cohort) {
	if p.acoustic {
		s.voice.setAcousticSlotSeed(uint8(slot), acousticSeedFor(cohort.NoteID, cohort.Generation, slot, p.serial+1))
	}
}

func (p *Pool) applyPoolNoteOff(s *poolSlot) bool {
	if p.acoustic && !p.authoredRelease {
		s.release = p.acousticReleaseFrames
		s.acousticReleaseTotal = p.acousticReleaseFrames
		s.acousticLevel = s.voice.acousticGateLevel()
		return true
	}
	s.acousticReleaseTotal = 0
	return false
}

func (p *Pool) stepAcousticRelease(s *poolSlot, y float32) (float32, bool) {
	if p.acoustic && !p.authoredRelease {
		total := s.acousticReleaseTotal
		if total < 1 {
			total = p.acousticReleaseFrames
		}
		elapsed := total - s.release
		if elapsed < 0 {
			elapsed = 0
		}
		return y * acousticReleaseGain(float32(elapsed)/float32(total)), true
	}
	return y, false
}

func (p *Pool) clearSlotReleaseTotal(s *poolSlot) {
	s.acousticReleaseTotal = 0
}

func (p *Pool) stepAcousticTail(s *poolSlot, y float32) (float32, bool) {
	if s.stealCubic {
		n := s.tailTotal
		if n < 1 {
			n = p.tailCubicFrames
		}
		t := float32(n-s.tailLeft) / float32(n)
		t2 := float32(t * t)
		t3 := float32(t2 * t)
		y += float32(s.tail*(1-float32(3*t2)+float32(2*t3))) + float32(s.tailSlope*(t-float32(2*t2)+t3))
		return y, true
	}
	return y, false
}

func (p *Pool) finishAcousticTail(s *poolSlot) {
	s.stealCubic = false
	s.tailSlope = 0
}

func (p *Pool) applyPoolDC(out float32) float32 {
	if !p.dcActive() {
		return out
	}
	y := subnormal.Flush(out - p.dcXPrev + float32(p.dcAlpha*p.dcYPrev))
	if y < 1e-12 && y > -1e-12 {
		y = 0
	}
	p.dcXPrev = out
	p.dcYPrev = y
	return y
}

func (p *Pool) acousticIdle() bool {
	return !(p.dcActive() && (p.dcXPrev != 0 || p.dcYPrev != 0))
}

func (p *Pool) acousticReleaseDenom(s *poolSlot) int {
	if p.acoustic && !p.authoredRelease && s.acousticReleaseTotal > 0 {
		return s.acousticReleaseTotal
	}
	return p.releaseFrames
}

func (p *Pool) acousticTailFrames(s *poolSlot) int {
	if s.stealCubic && s.tailTotal > 0 {
		return s.tailTotal
	}
	return p.tailFrames
}
