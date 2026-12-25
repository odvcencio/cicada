//go:build tinygo

package ampcab

import "errors"

// StudioEnabled reports whether the native-only studio guitar/bass amp,
// multi-mic cabinet, and mechanical spring reverb models are compiled into
// this binary.
const StudioEnabled = false

// AmpModel selects the studio amplifier and cabinet voicing.
type AmpModel uint8

const (
	AmpLegacy AmpModel = iota
	AmpTwin
	AmpTweed
	AmpBritish
	AmpModern
	AmpSVT
	AmpModelCount
)

// AmpModelNames maps each AmpModel value to its canonical score name.
var AmpModelNames = [AmpModelCount]string{"legacy", "twin", "tweed", "british", "modern", "svt"}

// ParseAmpModel parses a studio amp model name.
func ParseAmpModel(name string) (AmpModel, bool) {
	for i, candidate := range AmpModelNames {
		if candidate == name {
			return AmpModel(i), true
		}
	}
	return 0, false
}

// String returns the canonical name of the studio amp model.
func (m AmpModel) String() string {
	if m < AmpModelCount {
		return AmpModelNames[m]
	}
	return "unknown"
}

// StudioParams configures the native-only studio guitar and bass amplifier,
// power-amp presence, mechanical spring reverb, and cabinet microphone
// placement. DefaultStudioParams selects the exact legacy ampcab engine.
type StudioParams struct {
	Model    AmpModel `json:",omitempty"`
	Presence float64  `json:",omitempty"`
	Spring   float64  `json:",omitempty"`
	Mic      float64  `json:",omitempty"`
}

// DefaultStudioParams returns the neutral defaults matching legacy ampcab
// behavior.
func DefaultStudioParams() StudioParams {
	return StudioParams{
		Model:    AmpLegacy,
		Presence: 0.5,
		Spring:   0,
		Mic:      0.5,
	}
}

// IsLegacy reports whether p selects the exact legacy ampcab path.
func (p StudioParams) IsLegacy() bool {
	return p == DefaultStudioParams()
}

// Validate checks studio amp parameters; non-legacy settings require the
// native kernel.
func (p StudioParams) Validate() error {
	if !p.IsLegacy() {
		return errors.New("studio amp options require the native kernel")
	}
	return nil
}

// SetStudio configures studio amp, cabinet mic, and spring reverb options.
// Portable kernels accept only legacy defaults.
func (p *Processor) SetStudio(sp StudioParams) error {
	return sp.Validate()
}

// Studio returns the active studio amp settings.
func (p *Processor) Studio() StudioParams {
	return DefaultStudioParams()
}

type ampStudio struct{}

func (p *Processor) initStudio(int)        {}
func (p *Processor) syncStudioParams(bool) {}
func (p *Processor) resetStudio()          {}
func (p *Processor) studioActive() bool    { return false }
func (p *Processor) processStudio(l, r float32) (float32, float32) {
	return l, r
}
