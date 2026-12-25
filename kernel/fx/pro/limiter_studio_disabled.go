//go:build tinygo

package pro

// LimiterStudioEnabled reports whether the native-only studio mastering
// limiter extensions are compiled into this binary.
const LimiterStudioEnabled = false

// LimiterMode selects the mastering limiter response and ceiling character.
type LimiterMode uint8

const (
	LimiterLegacy LimiterMode = iota
	LimiterTransparent
	LimiterPunch
	LimiterAnalog
	LimiterModeCount
)

// LimiterModeNames maps each LimiterMode value to its canonical score name.
var LimiterModeNames = [LimiterModeCount]string{"legacy", "transparent", "punch", "analog"}

// ParseLimiterMode parses a limiter mode name.
func ParseLimiterMode(name string) (LimiterMode, bool) {
	for i, candidate := range LimiterModeNames {
		if candidate == name {
			return LimiterMode(i), true
		}
	}
	return 0, false
}

// String returns the canonical name of the limiter mode.
func (m LimiterMode) String() string {
	if m < LimiterModeCount {
		return LimiterModeNames[m]
	}
	return "unknown"
}

// LimiterStudioParams configures the native-only studio mastering limiter
// extensions.
type LimiterStudioParams struct {
	Mode LimiterMode `json:",omitempty"`
	Clip float64     `json:",omitempty"`
	Link float64     `json:",omitempty"`
}

// DefaultLimiterStudioParams returns the neutral defaults matching legacy
// limiter behavior.
func DefaultLimiterStudioParams() LimiterStudioParams {
	return LimiterStudioParams{
		Mode: LimiterLegacy,
		Clip: 0,
		Link: 1,
	}
}

// IsLegacy reports whether p selects the exact legacy brickwall limiter path.
func (p LimiterStudioParams) IsLegacy() bool {
	return p == DefaultLimiterStudioParams()
}

// Validate checks studio limiter parameters; non-legacy settings require the
// native kernel.
func (p LimiterStudioParams) Validate() error {
	if !p.IsLegacy() {
		return Error("studio limiter options require the native kernel")
	}
	return nil
}

// SetStudio configures studio mastering limiter options. Portable kernels
// accept only legacy defaults.
func (l *Limiter) SetStudio(p LimiterStudioParams) error {
	return p.Validate()
}

// Studio returns the active studio limiter settings.
func (l *Limiter) Studio() LimiterStudioParams {
	return DefaultLimiterStudioParams()
}

type limiterStudio struct{}

func (l *Limiter) initStudio(int, LimiterParams) {}
func (l *Limiter) resetStudio()                  {}
func (l *Limiter) studioActive() bool            { return false }
func (l *Limiter) processStudio(left, right float32) (float32, float32) {
	return left, right
}
