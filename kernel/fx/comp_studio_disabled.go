//go:build tinygo

package fx

// CompStudioEnabled reports whether the native-only studio analog compressor
// extensions are compiled into this binary.
const CompStudioEnabled = false

// CompCharacter selects the analog topology of the studio compressor.
type CompCharacter uint8

const (
	CompClean CompCharacter = iota
	CompVCA
	CompOpto
	CompFET
	CompCharacterCount
)

// CompCharacterNames maps each CompCharacter value to its canonical score name.
var CompCharacterNames = [CompCharacterCount]string{"clean", "vca", "opto", "fet"}

// ParseCompCharacter parses a compressor character name.
func ParseCompCharacter(name string) (CompCharacter, bool) {
	for i, candidate := range CompCharacterNames {
		if candidate == name {
			return CompCharacter(i), true
		}
	}
	return 0, false
}

// String returns the canonical name of the compressor character.
func (c CompCharacter) String() string {
	if c < CompCharacterCount {
		return CompCharacterNames[c]
	}
	return "unknown"
}

// CompStudioParams configures the native-only studio analog compressor
// extensions.
type CompStudioParams struct {
	Character    CompCharacter `json:",omitempty"`
	SCHighpassHz float64       `json:",omitempty"`
	Warmth       float64       `json:",omitempty"`
}

// DefaultCompStudioParams returns the neutral defaults matching legacy
// compressor behavior.
func DefaultCompStudioParams() CompStudioParams {
	return CompStudioParams{
		Character:    CompClean,
		SCHighpassHz: 0,
		Warmth:       0,
	}
}

// IsLegacy reports whether p selects the exact legacy compressor path.
func (p CompStudioParams) IsLegacy() bool {
	return p == DefaultCompStudioParams()
}

// Validate checks studio compressor parameters; non-legacy settings require the
// native kernel.
func (p CompStudioParams) Validate() error {
	if !p.IsLegacy() {
		return validationError("studio compressor options require the native kernel")
	}
	return nil
}

// SetStudio configures studio analog compressor options on the compressor.
// Portable kernels accept only legacy defaults.
func (c *Compressor) SetStudio(p CompStudioParams) error {
	return p.Validate()
}

// Studio returns the active studio compressor settings.
func (c *Compressor) Studio() CompStudioParams {
	return DefaultCompStudioParams()
}

type compStudio struct{}

func (c *Compressor) initStudio(int)     {}
func (c *Compressor) syncStudioParams()  {}
func (c *Compressor) resetStudio()       {}
func (c *Compressor) studioActive() bool { return false }
func (c *Compressor) processStudio(left, right, _, _ float32, _ bool) (float32, float32) {
	return left, right
}
