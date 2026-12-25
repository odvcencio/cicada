//go:build tinygo

package pro

// EQStudioEnabled reports whether the native-only studio analog mastering and
// console EQ character extensions are compiled into this binary.
const EQStudioEnabled = false

// EQCharacter selects the analog mastering or console EQ topology.
type EQCharacter uint8

const (
	EQClean EQCharacter = iota
	EQPultec
	EQNeve
	EQSSL
	EQAir
	EQCharacterCount
)

// EQCharacterNames maps each EQCharacter value to its canonical score name.
var EQCharacterNames = [EQCharacterCount]string{"clean", "pultec", "neve", "ssl", "air"}

// ParseEQCharacter parses an EQ character name.
func ParseEQCharacter(name string) (EQCharacter, bool) {
	for i, candidate := range EQCharacterNames {
		if candidate == name {
			return EQCharacter(i), true
		}
	}
	return 0, false
}

// String returns the canonical name of the EQ character.
func (c EQCharacter) String() string {
	if c < EQCharacterCount {
		return EQCharacterNames[c]
	}
	return "unknown"
}

// EQStudioParams configures the native-only studio analog mastering and
// console EQ character extensions.
type EQStudioParams struct {
	Character EQCharacter `json:",omitempty"`
	Air       float64     `json:",omitempty"`
	Punch     float64     `json:",omitempty"`
	Warmth    float64     `json:",omitempty"`
}

// DefaultEQStudioParams returns the neutral defaults matching legacy digital
// EQ behavior.
func DefaultEQStudioParams() EQStudioParams {
	return EQStudioParams{
		Character: EQClean,
		Air:       0,
		Punch:     0,
		Warmth:    0,
	}
}

// IsLegacy reports whether p selects the exact legacy digital EQ path.
func (p EQStudioParams) IsLegacy() bool {
	return p == DefaultEQStudioParams()
}

// Validate checks studio EQ parameters; non-legacy settings require the native
// kernel.
func (p EQStudioParams) Validate() error {
	if !p.IsLegacy() {
		return Error("studio EQ options require the native kernel")
	}
	return nil
}

// SetStudio configures studio analog EQ options. Portable kernels accept only
// legacy defaults.
func (e *EQ) SetStudio(p EQStudioParams) error {
	return p.Validate()
}

// Studio returns the active studio EQ settings.
func (e *EQ) Studio() EQStudioParams {
	return DefaultEQStudioParams()
}

type eqStudio struct{}

func (e *EQ) initStudio(int, [4]Band) {}
func (e *EQ) setStudioBand(int, Band) {}
func (e *EQ) resetStudio()            {}
func (e *EQ) studioActive() bool      { return false }
func (e *EQ) studioSilent() bool      { return true }
func (e *EQ) processStudio(left, right float32) (float32, float32) {
	return left, right
}
