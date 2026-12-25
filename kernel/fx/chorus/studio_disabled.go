//go:build tinygo

package chorus

// StudioEnabled reports whether the native-only studio chorus/ensemble/flanger
// modes are compiled into this binary.
const StudioEnabled = false

// StudioMode selects the analog chorus, ensemble, or flanger topology.
type StudioMode uint8

const (
	ModeLegacy StudioMode = iota
	ModeJuno
	ModeDimension
	ModeEnsemble
	ModeFlanger
	ModeCount
)

// StudioModeNames maps each StudioMode value to its canonical score name.
var StudioModeNames = [ModeCount]string{"legacy", "juno", "dimension", "ensemble", "flanger"}

// ParseStudioMode parses a studio chorus mode name.
func ParseStudioMode(name string) (StudioMode, bool) {
	for i, candidate := range StudioModeNames {
		if candidate == name {
			return StudioMode(i), true
		}
	}
	return 0, false
}

// String returns the canonical name of the studio chorus mode.
func (m StudioMode) String() string {
	if m < ModeCount {
		return StudioModeNames[m]
	}
	return "unknown"
}

// StudioParams configures the native-only studio chorus/ensemble/flanger
// extensions.
type StudioParams struct {
	Mode     StudioMode `json:",omitempty"`
	Warmth   float64    `json:",omitempty"`
	Feedback float64    `json:",omitempty"`
}

// DefaultStudioParams returns the neutral defaults matching legacy chorus
// behavior.
func DefaultStudioParams() StudioParams {
	return StudioParams{
		Mode:     ModeLegacy,
		Warmth:   0,
		Feedback: 0,
	}
}

// IsLegacy reports whether s selects the exact legacy chorus path.
func (s StudioParams) IsLegacy() bool {
	return s == DefaultStudioParams()
}

// Validate checks studio chorus parameters; non-legacy settings require the
// native kernel.
func (s StudioParams) Validate() error {
	if !s.IsLegacy() {
		return Error("studio chorus options require the native kernel")
	}
	return nil
}

// SetStudio configures studio chorus options. Portable kernels accept only
// legacy defaults.
func (p *Processor) SetStudio(s StudioParams) error {
	return s.Validate()
}

// Studio returns the active studio chorus settings.
func (p *Processor) Studio() StudioParams {
	return DefaultStudioParams()
}

type chorusStudio struct{}

func (p *Processor) initStudio(int)        {}
func (p *Processor) syncStudioParams(bool) {}
func (p *Processor) resetStudio()          {}
func (p *Processor) studioActive() bool    { return false }
func (p *Processor) processStudio(left, right float32) (float32, float32) {
	return left, right
}
