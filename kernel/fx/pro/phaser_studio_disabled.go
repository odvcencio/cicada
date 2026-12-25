//go:build tinygo

package pro

// PhaserStudioEnabled reports whether the native-only studio analog optical
// and bi-phase stereo phaser extensions are compiled into this binary.
const PhaserStudioEnabled = false

// PhaserMode selects the analog phaser topology and stage count.
type PhaserMode uint8

const (
	PhaserLegacy PhaserMode = iota
	PhaserVintage4
	PhaserStudio8
	PhaserBiPhase
	PhaserModeCount
)

// PhaserModeNames maps each PhaserMode value to its canonical score name.
var PhaserModeNames = [PhaserModeCount]string{"legacy", "vintage4", "studio8", "biphase"}

// ParsePhaserMode parses a phaser mode name.
func ParsePhaserMode(name string) (PhaserMode, bool) {
	for i, candidate := range PhaserModeNames {
		if candidate == name {
			return PhaserMode(i), true
		}
	}
	return 0, false
}

// String returns the canonical name of the phaser mode.
func (m PhaserMode) String() string {
	if m < PhaserModeCount {
		return PhaserModeNames[m]
	}
	return "unknown"
}

// PhaserStudioParams configures the native-only studio analog optical and
// bi-phase stereo phaser extensions.
type PhaserStudioParams struct {
	Mode   PhaserMode `json:",omitempty"`
	Warmth float64    `json:",omitempty"`
}

// DefaultPhaserStudioParams returns the neutral defaults matching legacy
// digital phaser behavior.
func DefaultPhaserStudioParams() PhaserStudioParams {
	return PhaserStudioParams{
		Mode:   PhaserLegacy,
		Warmth: 0,
	}
}

// IsLegacy reports whether p selects the exact legacy digital phaser path.
func (p PhaserStudioParams) IsLegacy() bool {
	return p == DefaultPhaserStudioParams()
}

// Validate checks studio phaser parameters; non-legacy settings require the
// native kernel.
func (p PhaserStudioParams) Validate() error {
	if !p.IsLegacy() {
		return Error("studio phaser options require the native kernel")
	}
	return nil
}

// SetStudio configures studio analog phaser options. Portable kernels accept
// only legacy defaults.
func (p *Phaser) SetStudio(sp PhaserStudioParams) error {
	return sp.Validate()
}

// Studio returns the active studio phaser settings.
func (p *Phaser) Studio() PhaserStudioParams {
	return DefaultPhaserStudioParams()
}

type phaserStudio struct{}

func (p *Phaser) initStudio(int, PhaserParams) {}
func (p *Phaser) resetStudio()                 {}
func (p *Phaser) studioActive() bool           { return false }
func (p *Phaser) studioSilent() bool           { return true }
func (p *Phaser) processStudio(left, right float32) (float32, float32) {
	return left, right
}
