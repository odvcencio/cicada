package expression

import "m31labs.dev/cicada/kernel"

// Articulation changes how a performed sample-pack gate starts and releases.
// The zero value preserves the recorded attack and the pack's envelope.
type Articulation uint8

const (
	Sustain Articulation = iota
	Legato
	Staccato
	Slur
	Tongue
	Tenuto
	Marcato
	Breath
	Cutoff
	Pizzicato
	Spiccato
	Tremolo
)

// Recorded selects a separate set of takes. The band phrase codes between
// Staccato and Pizzicato are not sample-pack performance articulations.
func (a Articulation) Recorded() bool {
	return kernel.RecordedArticulations && a >= Pizzicato && a <= Tremolo
}

func (a Articulation) ValidPerformance() bool { return a <= Staccato || a.Recorded() }

// Attack identifies the recorded map. Legato and staccato shape the
// ordinary sustain recording in the sampler.
func (a Articulation) Attack() Articulation {
	if a.Recorded() {
		return a
	}
	return Sustain
}

const PerformanceChoices = "choose sustain, legato, staccato, pizzicato, spiccato, or tremolo"

func ParsePerformanceArticulation(name string) (Articulation, bool) {
	a, ok := ParseArticulation(name)
	return a, ok && a.ValidPerformance()
}

func ParseArticulation(name string) (Articulation, bool) {
	switch name {
	case "", "sustain":
		return Sustain, true
	case "legato":
		return Legato, true
	case "staccato":
		return Staccato, true
	case "slur":
		return Slur, true
	case "tongue":
		return Tongue, true
	case "tenuto":
		return Tenuto, true
	case "marcato":
		return Marcato, true
	case "breath":
		return Breath, true
	case "cutoff":
		return Cutoff, true
	case "pizzicato":
		return Pizzicato, true
	case "spiccato":
		return Spiccato, true
	case "tremolo":
		return Tremolo, true
	default:
		return Sustain, false
	}
}

func (a Articulation) String() string {
	switch a {
	case Legato:
		return "legato"
	case Staccato:
		return "staccato"
	case Slur:
		return "slur"
	case Tongue:
		return "tongue"
	case Tenuto:
		return "tenuto"
	case Marcato:
		return "marcato"
	case Breath:
		return "breath"
	case Cutoff:
		return "cutoff"
	case Pizzicato:
		return "pizzicato"
	case Spiccato:
		return "spiccato"
	case Tremolo:
		return "tremolo"
	default:
		return ""
	}
}

// GestureKind is a bounded entry or release pitch gesture. Scoop and Rip
// approach the target from below (Rip with a faster ease-out), Fall
// approaches from above, and GestureReleaseFall starts at 0 cents on the held
// note and drops monotonically downward to -mag through the release tail until
// Reset or GestureNone clears it.
type GestureKind uint8

const (
	GestureNone GestureKind = iota
	GestureScoop
	GestureRip
	GestureFall
	GestureReleaseFall
)
