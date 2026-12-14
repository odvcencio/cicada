package expression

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
)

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
