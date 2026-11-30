package expression

// Articulation changes how a performed sample-pack gate starts and releases.
// The zero value preserves the recorded attack and the pack's envelope.
type Articulation uint8

const (
	Sustain Articulation = iota
	Legato
	Staccato
)

func ParseArticulation(name string) (Articulation, bool) {
	switch name {
	case "", "sustain":
		return Sustain, true
	case "legato":
		return Legato, true
	case "staccato":
		return Staccato, true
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
	default:
		return ""
	}
}
