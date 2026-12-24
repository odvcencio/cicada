//go:build !tinygo || band

package modal

import "m31labs.dev/cicada/kernel/dsp/detmath"

// maxChimeSlots is the protected polyphony of a ChimeVoice. A strike is
// never stolen while a slot is free, so one chime keeps ringing through
// up to eight simultaneous harmony strikes.
const maxChimeSlots = 8

const maxChimeModes = 10

// Tubular-bell modal ratios: a struck brass tube sounds a nominal hum
// fundamental with strongly inharmonic upper partials, not a harmonic
// series. The fundamental carries the longest T60 (6 s).
var chimeRatios = [maxChimeModes]float64{1.0, 2.76, 5.40, 8.93, 13.34, 18.90, 25.40, 32.80, 41.10, 50.20}
var chimeWeights = [maxChimeModes]float64{1, .72, .48, .32, .20, .12, .07, .045, .025, .015}
var chimeT60 = [maxChimeModes]float64{6.0, 4.2, 2.9, 1.9, 1.2, .75, .45, .28, .17, .10}

const chimePi = 3.141592653589793
const chimeLn1000 = 6.907755278982137

// stealFadeSamples bounds the crossfade left behind when the ninth strike
// must reuse a slot: the victim's last output decays linearly to silence
// over this many samples instead of vanishing in one step.
const stealFadeSamples = 128

type chimeMode struct {
	x, y, c, s, gain float64
	active           bool
}

type chimeSlot struct {
	modes                          [maxChimeModes]chimeMode
	count                          int
	note                           int
	age                            int
	excitation                     int
	contact                        int
	attackLen                      int
	dampLen                        int
	dampAge                        int
	dampFrom                       float64
	active                         bool
	excitationLeft                 int
	seq                            uint64
	vel                            float64
	force                          float64
	take                           uint32
	contactScale, tilt             float64
	noiseMix                       float64
	noise                          uint32
	pulseX, pulseY, pulseC, pulseS float64
}

// ChimeVoice is a sustained modal chime/bell voice: eight protected
// polyphonic strike slots, each exciting ten inharmonic bell resonators.
// It is compiled out of the tiny core kernel (see chime_band_disabled.go);
// the band build and every native build carry the real voice.
type ChimeVoice struct {
	slots      [maxChimeSlots]chimeSlot
	rate       float64
	seq        uint64
	take       uint32
	stealTotal uint64
	stealTail  float64
	stealLeft  int
}

// NewChimeVoice creates an idle chime voice. A non-positive sample rate
// falls back to 48000 Hz.
func NewChimeVoice(sampleRate int) *ChimeVoice {
	if sampleRate <= 0 {
		sampleRate = 48000
	}
	return &ChimeVoice{rate: float64(sampleRate)}
}

// Reset silences every slot and the pending steal crossfade, and
// restarts the automatic mallet-take sequence at take zero. The lifetime
// StealCount counter is preserved.
func (v *ChimeVoice) Reset() {
	v.slots = [maxChimeSlots]chimeSlot{}
	v.stealTail, v.stealLeft = 0, 0
	v.take = 0
	v.seq = 0
}

// ActiveVoices reports how many slots are currently ringing (including a
// slot still inside its soft attack ramp).
func (v *ChimeVoice) ActiveVoices() int {
	count := 0
	for i := range v.slots {
		if v.slots[i].active {
			count++
		}
	}
	return count
}

// Idle reports whether no slot is ringing and no steal crossfade remains.
func (v *ChimeVoice) Idle() bool {
	return v.stealLeft == 0 && v.ActiveVoices() == 0
}

// StealCount reports how many times a strike beyond the eight protected
// slots stole the quietest ringing slot (crossfaded over
// stealFadeSamples). It is a lifetime counter for the voice: Reset does
// not clear it. A same-note re-strike reuses that note's own slot and is
// not counted.
func (v *ChimeVoice) StealCount() uint64 {
	return v.stealTotal
}

func (v *ChimeVoice) pitch(note int) float64 {
	return 440 * detmath.Exp2(float64(note-69)/12)
}

func (s *chimeSlot) energy() float64 {
	energy := 0.0
	for m := 0; m < s.count; m++ {
		mode := &s.modes[m]
		energy += float64(mode.x*mode.x) + float64(mode.y*mode.y)
	}
	return energy
}

// outputApprox is the slot's current output level, used to seed the steal
// crossfade so reusing a slot does not step the rendered signal.
func (s *chimeSlot) outputApprox() float64 {
	sum := 0.0
	for m := 0; m < s.count; m++ {
		sum += s.modes[m].y
	}
	return sum * s.envelope()
}

func (s *chimeSlot) envelope() float64 {
	env := 1.0
	if s.attackLen > 0 && s.age < s.attackLen {
		// Soft onset: a smoothstep over the attack ramp. The bowl is
		// already ringing underneath; the ramp is what the listener hears
		// arrive late and gently.
		p := float64(s.age) / float64(s.attackLen)
		if p > 1 {
			p = 1
		}
		env *= p * p * (3 - 2*p)
	}
	if s.dampLen > 0 {
		// Conductor damping: raised-cosine to zero over dampLen, so the
		// derivative also starts and ends at zero — no click.
		p := float64(s.dampAge) / float64(s.dampLen)
		if p >= 1 {
			return 0
		}
		env *= s.dampFrom * 0.5 * (1 + detmath.Cos(chimePi*p))
	}
	return env
}

// chimeTakeVariation maps a take number to deterministic mallet-contact
// variation: contactScale scales the contact duration by at most +-8%,
// and tilt (a fraction in [-.08,.08]) progressively tilts the upper-mode
// gains by at most +-8% at the highest mode. Two independent xorshift32
// steps are drawn from a seeded hash of the take, so consecutive takes
// differ yet every take is exactly reproducible. No allocation.
func chimeTakeVariation(take uint32) (contactScale, tilt float64) {
	x := take*0x9e3779b9 + 0x85ebca6b
	if x == 0 {
		x = 0x2545f491
	}
	x ^= x << 13
	x ^= x >> 17
	x ^= x << 5
	uContact := float64(x>>8)/16777215*2 - 1
	x ^= x << 13
	x ^= x >> 17
	x ^= x << 5
	uTilt := float64(x>>8)/16777215*2 - 1
	return 1 + float64(0.08*uContact), 0.08 * uTilt
}

// Trigger strikes a chime. vel is clamped to [0,1]; a non-positive velocity
// is a no-op. attackRampMS == 0 (or negative) is a crisp metallic strike;
// a positive ramp delays and softens the perceived onset (and darkens the
// upper partials, like a soft mallet) over attackRampMS milliseconds.
//
// Strike protection: a free slot is always used first, and a re-strike of
// an already-ringing note steals only that note's own slot. Only when all
// eight slots ring does Trigger steal, and then only the quietest slot
// (lowest resonator energy, oldest on ties) — loud long tails are
// protected. A stolen victim leaves a short linear crossfade tail.
//
// Each successful strike consumes the next deterministic mallet take
// (0, 1, 2, ...), so repeated strikes vary slightly instead of sounding
// machine-gun identical; see TriggerTake.
func (v *ChimeVoice) Trigger(midiNote int, vel float32, attackRampMS float32) {
	v.triggerTake(midiNote, vel, attackRampMS, v.take)
}

// TriggerTake is Trigger with an explicit deterministic mallet take.
// The take seeds a +-8% variation of the mallet contact duration and a
// progressive +-8% tilt of the upper-mode gains, applied via the seeded
// chimeTakeVariation (detmath only is needed for the strike itself, in
// triggerTake below). The same take on an identically struck voice
// renders bit-identical audio; different takes sound slightly different.
// A successful strike sets the automatic take counter to take+1, so a
// following Trigger continues the sequence from there. A strike that
// produces no mode (velocity <= 0 or every mode above the Nyquist guard)
// does not advance the counter.
func (v *ChimeVoice) TriggerTake(midiNote int, vel float32, attackRampMS float32, take uint32) {
	v.triggerTake(midiNote, vel, attackRampMS, take)
}

func (v *ChimeVoice) triggerTake(midiNote int, vel float32, attackRampMS float32, take uint32) {
	if vel <= 0 {
		return
	}
	if midiNote < 0 {
		midiNote = 0
	}
	if midiNote > 127 {
		midiNote = 127
	}
	velocity := float64(vel)
	if velocity > 1 {
		velocity = 1
	}
	index := -1
	// A re-strike of a ringing note replaces only its own slot, leaving
	// every other harmony note untouched.
	for i := range v.slots {
		if v.slots[i].active && v.slots[i].note == midiNote {
			index = i
			break
		}
	}
	if index < 0 {
		for i := range v.slots {
			if !v.slots[i].active {
				index = i
				break
			}
		}
	}
	if index < 0 {
		// All eight slots are ringing: steal the quietest (lowest energy;
		// oldest strike breaks ties). Loud, long chimes are protected.
		quietest := -1.0
		for i := range v.slots {
			e := v.slots[i].energy()
			if quietest < 0 || e < quietest || (e == quietest && v.slots[i].seq < v.slots[index].seq) {
				quietest, index = e, i
			}
		}
		// Crossfade the victim out over stealFadeSamples rather than
		// cutting its sample value in one step.
		victim := &v.slots[index]
		v.stealTail = float64(v.stealTail*float64(v.stealLeft)/stealFadeSamples) + victim.outputApprox()
		v.stealLeft = stealFadeSamples
		v.stealTotal++
	} else if v.slots[index].active {
		// Same-note re-strike: keep the same short crossfade courtesy.
		victim := &v.slots[index]
		v.stealTail = float64(v.stealTail*float64(v.stealLeft)/stealFadeSamples) + victim.outputApprox()
		v.stealLeft = stealFadeSamples
	}
	s := &v.slots[index]
	*s = chimeSlot{active: true, note: midiNote, vel: velocity, take: take}
	s.contactScale, s.tilt = chimeTakeVariation(take)
	v.seq++
	s.seq = v.seq
	s.noise = 0x6d2b79f5 ^ uint32(midiNote+1)*0x9e3779b9 ^ uint32(v.seq)*0x85ebca6b
	s.dampFrom = 1
	if s.noise == 0 {
		s.noise = 0x2545f491
	}
	hardness := float64(velocity * velocity)
	// A long soft ramp means a soft mallet: longer contact, quieter upper
	// partials. A zero ramp keeps the short, bright metallic contact.
	softness := 0.0
	if attackRampMS > 0 {
		softness = float64(attackRampMS) / (float64(attackRampMS) + 40)
	}
	brightness := (1 - float64(0.75*softness)) * (.25 + float64(.75*hardness))
	if attackRampMS > 0 {
		s.attackLen = int(float64(attackRampMS) * v.rate / 1000)
	}
	contactSec := (0.00035 + float64(0.00065*(1-hardness)) + float64(0.0012*softness)) * s.contactScale
	s.contact = int(float64(contactSec*v.rate) + 0.5)
	if s.contact < 4 {
		s.contact = 4
	}
	s.excitation = s.contact
	s.excitationLeft = s.contact
	s.force = 2 / float64(s.contact)
	s.noiseMix = 0.07 + float64(0.10*softness)
	angle := 2 * chimePi / float64(s.contact)
	s.pulseC, s.pulseS = detmath.Cos(angle), detmath.Sin(angle)
	s.pulseX, s.pulseY = detmath.Cos(angle/2), detmath.Sin(angle/2)

	frequency := v.pitch(midiNote)
	weightSum := 0.0
	for m := 0; m < maxChimeModes; m++ {
		if frequency*chimeRatios[m] < .45*v.rate {
			weightSum += chimeWeights[m]
		}
	}
	if weightSum == 0 {
		s.active = false
		return
	}
	level := .6 * velocity * (0.35 + float64(0.65*velocity))
	for m := 0; m < maxChimeModes; m++ {
		freq := frequency * chimeRatios[m]
		if freq >= .45*v.rate {
			continue
		}
		mode := &s.modes[s.count]
		mode.active = true
		radius := detmath.Exp(-chimeLn1000 / (chimeT60[m] * v.rate))
		theta := 2 * chimePi * freq / v.rate
		mode.c = radius * detmath.Cos(theta)
		mode.s = radius * detmath.Sin(theta)
		bright := 1.0
		if m != 0 {
			bright = brightness * (1 + s.tilt*float64(m)/float64(maxChimeModes-1))
		}
		mode.gain = level * chimeWeights[m] / weightSum * bright
		s.count++
	}
	if s.count == 0 {
		s.active = false
	} else {
		v.take = take + 1
	}
}

// ConductorCutoff damps every ringing tail smoothly to silence over
// dampMS milliseconds (30–120 ms is the intended band; shorter values are
// honored down to one sample, longer values simply take longer). The
// raised-cosine envelope reaches exactly zero, so the cutoff itself
// produces no click, and damped slots then deactivate.
func (v *ChimeVoice) ConductorCutoff(dampMS float32) {
	n := int(float64(dampMS) * v.rate / 1000)
	if n < 1 {
		n = 1
	}
	// Shortening the damp must also finish any pending steal crossfade
	// within the same window, otherwise Idle() would only become true
	// stealFadeSamples frames after the cutoff. Rescaling stealTail by
	// stealLeft/n preserves the next sample's value
	// (stealTail*stealLeft/stealFadeSamples) while steepening its decay
	// to reach exactly zero after n frames.
	if v.stealLeft > n {
		v.stealTail *= float64(v.stealLeft) / float64(n)
		v.stealLeft = n
	}
	for i := range v.slots {
		s := &v.slots[i]
		if !s.active {
			continue
		}
		// A second cutoff restarts cleanly from the current envelope
		// position rather than jumping back to full level: fold the
		// remaining envelope into the new ramp by restarting dampAge at
		// the equivalent phase when already damping.
		slotN := n
		if s.dampLen > 0 && s.dampAge < s.dampLen {
			// Preserve continuity: scale the new duration so the
			// raised cosine starts at the current gain. Approximated by
			// keeping dampAge proportional — simplest click-free choice
			// is to restart the phase at 0 but from the current level,
			// which the envelope below cannot express; so instead keep
			// the remaining fraction of the old ramp.
			p0 := float64(s.dampAge) / float64(s.dampLen)
			s.dampFrom = s.dampFrom * 0.5 * (1 + detmath.Cos(chimePi*p0))
			oldP := float64(s.dampAge) / float64(s.dampLen)
			slotN = int(float64(float64(slotN)*(1-oldP)) + 0.5)
			if slotN < 1 {
				slotN = 1
			}
		}
		s.dampLen = slotN
		s.dampAge = 0
	}
}

func chimeRandom(s *chimeSlot) float64 {
	x := s.noise
	x ^= x << 13
	x ^= x >> 17
	x ^= x << 5
	s.noise = x
	return float64(int32(x)) / 2147483648
}

func (v *ChimeVoice) drive(s *chimeSlot) float64 {
	if s.excitationLeft <= 0 {
		return 0
	}
	s.excitationLeft--
	pulse := .5 * (1 - s.pulseX)
	x := float64(s.pulseC*s.pulseX) - float64(s.pulseS*s.pulseY)
	s.pulseY = float64(s.pulseS*s.pulseX) + float64(s.pulseC*s.pulseY)
	s.pulseX = x
	return pulse * s.force * ((1 - s.noiseMix) + float64(s.noiseMix*chimeRandom(s)))
}

// Next renders one sample. It performs no allocation.
func (v *ChimeVoice) Next() float32 {
	output := 0.0
	for i := range v.slots {
		s := &v.slots[i]
		if !s.active {
			continue
		}
		excitation := v.drive(s)
		env := s.envelope()
		slotOut := 0.0
		alive := false
		for m := 0; m < s.count; m++ {
			mode := &s.modes[m]
			if !mode.active {
				continue
			}
			x := (float64(mode.c*mode.x) - float64(mode.s*mode.y)) + float64(excitation*mode.gain)
			mode.y = float64(mode.s*mode.x) + float64(mode.c*mode.y)
			mode.x = x
			// Truncate far below audibility so finished tails free
			// their slot (and become stealable) instead of ringing on.
			if s.excitationLeft <= 0 && x < 1e-9 && x > -1e-9 && mode.y < 1e-9 && mode.y > -1e-9 {
				mode.x, mode.y, mode.active = 0, 0, false
				continue
			}
			slotOut += mode.y
			alive = true
		}
		output += float64(slotOut * env)
		if s.dampLen > 0 {
			s.dampAge++
			if s.dampAge >= s.dampLen {
				*s = chimeSlot{}
				continue
			}
		}
		s.age++
		s.active = alive || s.excitationLeft > 0
		if !s.active {
			*s = chimeSlot{}
		}
	}
	if v.stealLeft > 0 {
		output += float64(v.stealTail * float64(v.stealLeft) / stealFadeSamples)
		v.stealLeft--
		if v.stealLeft == 0 {
			v.stealTail = 0
		}
	}
	return float32(output)
}

// ProcessBlock mixes len(dst) rendered samples into dst (dst[i] +=
// Next()). It performs no allocation.
func (v *ChimeVoice) ProcessBlock(dst []float32) {
	for i := range dst {
		dst[i] += v.Next()
	}
}
