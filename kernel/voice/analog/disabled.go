//go:build tinygo

// Package analog implements Cicada's native-only Studio Analog Polysynth and
// Classic Studio Electric Keys synthesis engine.
//
// In TinyGo (core WASM) builds this file provides zero-overhead stubs so the
// core WebAssembly bundle grows by zero bytes.
package analog

const (
	// Enabled reports whether the native studio analog & electric keys DSP
	// engine is compiled in.
	Enabled = false
	// MaxVoices is the maximum simultaneous polyphonic voice count.
	MaxVoices = 12
)

type validationError string

func (e validationError) Error() string { return string(e) }

const errNativeRequired = validationError("analog engine requires the native kernel")

// Model selects the classic analog synthesizer or studio electric keyboard model.
type Model uint8

const (
	ModelProphet Model = iota
	ModelJuno
	ModelMoog
	ModelRhodes
	ModelWurli
	ModelB3
	ModelCount
)

// ModelNames lists canonical model names in enum order.
var ModelNames = [ModelCount]string{
	"prophet",
	"juno",
	"moog",
	"rhodes",
	"wurli",
	"b3",
}

// ParseModel parses a canonical model name.
func ParseModel(name string) (Model, bool) {
	for i, candidate := range ModelNames {
		if candidate == name {
			return Model(i), true
		}
	}
	return 0, false
}

// String returns the canonical name for m.
func (m Model) String() string {
	if m < ModelCount {
		return ModelNames[m]
	}
	return "unknown"
}

// Params configures the studio analog polysynth and classic electric keys engine.
type Params struct {
	Model     Model   `json:",omitempty"`
	Tone      float64 `json:",omitempty"`
	Res       float64 `json:",omitempty"`
	Warmth    float64 `json:",omitempty"`
	Chorus    float64 `json:",omitempty"`
	AttackMs  float64 `json:",omitempty"`
	ReleaseMs float64 `json:",omitempty"`
	Width     float64 `json:",omitempty"`
	GlideMs   float64 `json:",omitempty"`
}

// DefaultParams returns the default studio analog parameters.
func DefaultParams() Params {
	return Params{
		Model:     ModelProphet,
		Tone:      0.55,
		Res:       0.22,
		Warmth:    0.45,
		Chorus:    0.35,
		AttackMs:  12,
		ReleaseMs: 260,
		Width:     0.65,
		GlideMs:   0,
	}
}

// Validate rejects studio analog usage in TinyGo core WASM builds.
func (p Params) Validate() error {
	return errNativeRequired
}

// Synth is the zero-overhead TinyGo stub for the native studio analog engine.
type Synth struct{}

// New returns an error in TinyGo core WASM builds.
func New(sampleRate int, seed uint32, p Params) (*Synth, error) {
	return nil, errNativeRequired
}

// SetParams rejects configuration in TinyGo core WASM builds.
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

// NextStereo renders silence in TinyGo core WASM builds.
func (s *Synth) NextStereo() (float32, float32) { return 0, 0 }
