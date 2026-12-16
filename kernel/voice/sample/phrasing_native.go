//go:build !tinygo

package sample

import "m31labs.dev/cicada/kernel/dsp/detmath"

// Phrasing shapes a recorded note after its takes have been mixed. Zero
// keeps the original sound, including a pack's velocity-layer crossfades.
type Phrasing struct {
	PressureDepth, Independence, Breath float64
}

func (c Phrasing) Enabled() bool { return c != (Phrasing{}) }

// SetPhrasing configures a pack at construction, before its first note.
func (p *Instrument) SetPhrasing(c Phrasing) error {
	for _, v := range [...]float64{c.PressureDepth, c.Independence, c.Breath} {
		if !(v >= 0 && v <= 1) {
			return validationError("recorded phrasing controls must be in 0..1")
		}
	}
	p.band.phrasing = c
	return nil
}

type notePhrase struct {
	vibratoScale           float32
	pressure, pressureRate float64
	air, attack, release   float64
	seed                   uint64
	remaining, span        int
	movement, target, rate float64
}

func (s *notePhrase) start(c Phrasing, hz int, seed uint64, slot int, v *instrumentVoice, joined bool) {
	// Decorrelate the players without consuming randomness from the take
	// selector. Slot and humanization state repeat after an engine reset.
	s.seed = seed ^ uint64(slot+1)*0x9e3779b97f4a7c15
	pace := 1 + float64(.55*c.Independence*bandHash01(s.seed, uint64(v.note), v.cycle, 7))
	frames := float64(hz) * pace
	s.pressure = 1
	s.pressureRate = 1 - detmath.Exp(-1/(.022*frames))
	if c.Breath > 0 {
		s.attack = 1 - detmath.Exp(-1/(.038*frames))
		s.release = 1 - detmath.Exp(-1/(.065*frames))
		if joined {
			// A connected sustain already has air behind it.
			s.air = 1
		}
	}
	if c.Independence > 0 {
		// Pick once, before the gain walk mutates seed. Every velocity
		// layer of this note must follow exactly the same pitch curve.
		speed := bandHash01(s.seed, uint64(v.note), v.cycle, 9)
		s.vibratoScale = float32(1 + float64(speed*float64(.085*c.Independence)))
		s.span = int(.42 * frames)
		s.rate = 1 - detmath.Exp(-1/(.16*frames))
	}
}

// A section shares the written vibrato depth and entry, but its players
// gradually slip out of phase. Never add vibrato to a straight tone.
func (s *notePhrase) vibratoRate(hz float32) float32 {
	if s.vibratoScale == 0 {
		return hz
	}
	return min(100, hz*s.vibratoScale)
}

// start initializes the pressure smoother for every enabled configuration.
// The original path needs only this one check per frame.
func (s *notePhrase) active() bool { return s.pressureRate != 0 }

// shape returns a linked stereo gain and an offset for the existing
// high shelf. It never changes the timing, pitch or number of readers.
func (s *notePhrase) shape(c *Phrasing, b *bandVoice, off bool) (float64, float64) {
	gain, shade := 1.0, 0.0
	if c.PressureDepth != 0 {
		// With no gesture, the recorded velocity supplies the dynamics.
		// An explicit zero pressure is a soft note, not a missing gesture.
		target := 1.0
		if b.pressurePresent {
			target = b.pressureTgt
		}
		if b.noteAge == 1 {
			s.pressure = target
		}
		s.pressure += float64((target - s.pressure) * s.pressureRate)
		soft := c.PressureDepth * (1 - s.pressure)
		gain -= float64(.84 * soft)
		shade -= float64(.65 * soft)
	}
	if c.Breath > 0 {
		if off {
			s.air -= float64(s.air * s.release)
		} else {
			s.air += float64((1 - s.air) * s.attack)
		}
		loss := c.Breath * (1 - s.air)
		gain *= 1 - float64(.68*loss)
		shade -= float64(.55 * loss)
	}
	if c.Independence > 0 {
		if s.remaining == 0 {
			s.seed += 0x9e3779b97f4a7c15
			s.target = bandHash01(s.seed, 0, 0, 8) * c.Independence
			s.remaining = s.span
		}
		s.remaining--
		s.movement += float64((s.target - s.movement) * s.rate)
		gain *= 1 + float64(.18*s.movement)
		shade += float64(.21 * s.movement)
	}
	return gain, shade
}
