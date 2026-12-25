//go:build tinygo

package fx

// DelayStudioEnabled reports whether the native-only studio delay modes are
// compiled into this binary.
const DelayStudioEnabled = false

// DelayMode selects the character DSP topology of the studio delay.
type DelayMode uint8

const (
	DelayLegacy DelayMode = iota
	DelayTape
	DelayBBD
	DelayDuck
	DelayShimmer
	DelayModeCount
)

// DelayModeNames maps each DelayMode value to its canonical score name.
var DelayModeNames = [DelayModeCount]string{"legacy", "tape", "bbd", "duck", "shimmer"}

// ParseDelayMode parses a studio delay mode name.
func ParseDelayMode(name string) (DelayMode, bool) {
	for i, candidate := range DelayModeNames {
		if candidate == name {
			return DelayMode(i), true
		}
	}
	return 0, false
}

// String returns the canonical name of the studio delay mode.
func (m DelayMode) String() string {
	if m < DelayModeCount {
		return DelayModeNames[m]
	}
	return "unknown"
}

// DelayStudioParams configures the native-only studio delay extensions.
type DelayStudioParams struct {
	Mode  DelayMode `json:",omitempty"`
	Mod   float64   `json:",omitempty"`
	Duck  float64   `json:",omitempty"`
	Drive float64   `json:",omitempty"`
	Width float64   `json:",omitempty"`
}

// DefaultDelayStudioParams returns the neutral defaults matching legacy delay
// behavior.
func DefaultDelayStudioParams() DelayStudioParams {
	return DelayStudioParams{
		Mode:  DelayLegacy,
		Mod:   0,
		Duck:  0,
		Drive: 0,
		Width: 0.7,
	}
}

// IsLegacy reports whether p selects the exact legacy delay path.
func (p DelayStudioParams) IsLegacy() bool {
	return p == DefaultDelayStudioParams()
}

// Validate checks studio delay parameters; non-legacy settings require the
// native kernel.
func (p DelayStudioParams) Validate() error {
	if !p.IsLegacy() {
		return validationError("studio delay options require the native kernel")
	}
	return nil
}

// SetStudio configures studio delay options. Portable kernels accept only
// legacy defaults.
func (d *Delay) SetStudio(p DelayStudioParams) error {
	return p.Validate()
}

// Studio returns the active studio delay settings.
func (d *Delay) Studio() DelayStudioParams {
	return DefaultDelayStudioParams()
}

type delayStudio struct{}

func (d *Delay) initStudio(int)        {}
func (d *Delay) syncStudioParams(bool) {}
func (d *Delay) resetStudio()          {}
func (d *Delay) studioActive() bool    { return false }
func (d *Delay) processStudio(left, right float32) (float32, float32) {
	return left, right
}
