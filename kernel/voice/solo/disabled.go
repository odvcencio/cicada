//go:build tinygo

// Package solo implements Cicada's native-only Expressive Solo Strings and
// World Plucked/Bowed Instruments synthesis engine.
//
// In TinyGo (core WASM) builds this file provides zero-overhead stubs with
// zero imports so core and keys WebAssembly bundles grow by zero bytes.
package solo

// Enabled reports whether the native studio solo strings and world instruments
// DSP engine is compiled in.
const (
	Enabled   = false
	MaxVoices = 8
)

type validationError string

func (e validationError) Error() string { return string(e) }

const errNativeRequired = validationError("solo strings and world instruments engine requires the native kernel")

// Model selects the expressive solo bowed or world plucked instrument model.
type Model uint8

const (
	ModelViolin Model = iota
	ModelCello
	ModelErhu
	ModelMandolin
	ModelKoto
	ModelOud
	ModelSitar
	ModelCount
)

// ModelNames lists valid solo/world instrument model names in enum order.
var ModelNames = [ModelCount]string{
	"violin",
	"cello",
	"erhu",
	"mandolin",
	"koto",
	"oud",
	"sitar",
}

// ParseModel parses a solo/world instrument model name.
func ParseModel(name string) (Model, bool) {
	for i, candidate := range ModelNames {
		if candidate == name {
			return Model(i), true
		}
	}
	return 0, false
}

// String returns the canonical model name, or "unknown" if out of range.
func (m Model) String() string {
	if m < ModelCount {
		return ModelNames[m]
	}
	return "unknown"
}

// Params configures the native solo strings and world instruments engine.
type Params struct {
	Model      Model   `json:",omitempty"`
	Tone       float64 `json:",omitempty"`
	Body       float64 `json:",omitempty"`
	Vibrato    float64 `json:",omitempty"`
	Expression float64 `json:",omitempty"`
	Width      float64 `json:",omitempty"`
	PitchBend  float64 `json:",omitempty"` // -24..24 semitones, additive with played bend
	GlideMs    float64 `json:",omitempty"`
}

// DefaultParams returns the default solo/world synthesizer parameters.
func DefaultParams() Params {
	return Params{
		Model:      ModelViolin,
		Tone:       0.55,
		Body:       0.55,
		Vibrato:    0.45,
		Expression: 0.5,
		Width:      0.35,
		GlideMs:    35,
	}
}

// Validate rejects solo/world engine usage in TinyGo core WASM builds.
func (p Params) Validate() error {
	return errNativeRequired
}

// Synth is the inert zero-overhead TinyGo stub for the native solo/world engine.
type Synth struct{}

// New returns an error in TinyGo core WASM builds.
func New(sampleRate int, seed uint32, p Params) (*Synth, error) {
	return nil, errNativeRequired
}

// SetParams returns an error in TinyGo core WASM builds.
func (s *Synth) SetParams(p Params) error { return errNativeRequired }

// Reset is a no-op in TinyGo core WASM builds.
func (s *Synth) Reset() {}

// NoteOn is a no-op in TinyGo core WASM builds.
func (s *Synth) NoteOn(midiNote int, vel uint8, slide, accent bool) {}

// NoteOff is a no-op in TinyGo core WASM builds.
func (s *Synth) NoteOff(midiNote int) {}

// AllNotesOff is a no-op in TinyGo core WASM builds.
func (s *Synth) AllNotesOff() {}

// SetPressure is a no-op in TinyGo core WASM builds.
func (s *Synth) SetPressure(p float64) {}

// SetPitchBend is a no-op in TinyGo core WASM builds.
func (s *Synth) SetPitchBend(cents float64) {}

// NextStereo returns silence in TinyGo core WASM builds.
func (s *Synth) NextStereo() (float32, float32) { return 0, 0 }
