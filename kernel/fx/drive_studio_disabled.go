//go:build tinygo

package fx

// DriveStudioEnabled reports whether the native-only studio analog drive modes
// are compiled into this binary.
const DriveStudioEnabled = false

// DriveMode selects the analog saturation topology of the studio drive.
type DriveMode uint8

const (
	DriveLegacy DriveMode = iota
	DriveTape
	DriveConsole
	DriveTube
	DriveExciter
	DriveModeCount
)

// DriveModeNames maps each DriveMode value to its canonical score name.
var DriveModeNames = [DriveModeCount]string{"legacy", "tape", "console", "tube", "exciter"}

// ParseDriveMode parses a studio drive mode name.
func ParseDriveMode(name string) (DriveMode, bool) {
	for i, candidate := range DriveModeNames {
		if candidate == name {
			return DriveMode(i), true
		}
	}
	return 0, false
}

// String returns the canonical name of the studio drive mode.
func (m DriveMode) String() string {
	if m < DriveModeCount {
		return DriveModeNames[m]
	}
	return "unknown"
}

// DriveStudioParams configures the native-only studio analog drive modes:
// magnetic tape, console transformer, and asymmetric triode tube saturation.
type DriveStudioParams struct {
	Mode     DriveMode `json:",omitempty"`
	HeadBump float64   `json:",omitempty"`
	Bias     float64   `json:",omitempty"`
	Air      float64   `json:",omitempty"`
}

// DefaultDriveStudioParams returns the neutral defaults matching legacy drive
// behavior.
func DefaultDriveStudioParams() DriveStudioParams {
	return DriveStudioParams{
		Mode:     DriveLegacy,
		HeadBump: 0,
		Bias:     0,
		Air:      0.5,
	}
}

// IsLegacy reports whether p selects the exact legacy drive path.
func (p DriveStudioParams) IsLegacy() bool {
	return p == DefaultDriveStudioParams()
}

// Validate checks studio drive parameters; non-legacy settings require the
// native kernel.
func (p DriveStudioParams) Validate() error {
	if !p.IsLegacy() {
		return validationError("studio drive options require the native kernel")
	}
	return nil
}

// SetStudio configures studio analog drive options. Portable kernels accept
// only legacy defaults.
func (d *Drive) SetStudio(p DriveStudioParams) error {
	return p.Validate()
}

// Studio returns the active studio drive settings.
func (d *Drive) Studio() DriveStudioParams {
	return DefaultDriveStudioParams()
}

type driveStudio struct{}

func (d *Drive) initStudio(int)        {}
func (d *Drive) syncStudioParams(bool) {}
func (d *Drive) resetStudio()          {}
func (d *Drive) studioActive() bool    { return false }
func (d *Drive) studioSilent() bool    { return true }
func (d *Drive) processStudio(left, right float32) (float32, float32) {
	return left, right
}
