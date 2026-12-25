//go:build tinygo

// Package perc implements Cicada's native-only Studio Orchestral Tuned
// Percussion / Harp (Orch) and Studio Acoustic Hand Percussion (HandPerc)
// synthesis engines.
//
// In TinyGo (core WASM) builds this file provides zero-overhead stubs with
// identical exported signatures so the core WebAssembly bundle grows by 0 bytes.
package perc

// Enabled reports whether the native studio percussion and harp DSP engines are
// compiled in.
const (
	Enabled       = false
	OrchMaxVoices = 12
)

type validationError string

func (e validationError) Error() string { return string(e) }

const errNativeRequired = validationError("perc engine requires the native kernel")

// OrchModel selects the orchestral tuned percussion or harp instrument model.
type OrchModel uint8

const (
	OrchHarp OrchModel = iota
	OrchCelesta
	OrchTimpani
	OrchKalimba
	OrchGlockenspiel
	OrchModelCount
)

// OrchModelNames lists valid orchestral percussion model names in enum order.
var OrchModelNames = [OrchModelCount]string{
	"harp",
	"celesta",
	"timpani",
	"kalimba",
	"glockenspiel",
}

// ParseOrchModel parses an orchestral percussion model name.
func ParseOrchModel(name string) (OrchModel, bool) {
	for i, candidate := range OrchModelNames {
		if candidate == name {
			return OrchModel(i), true
		}
	}
	return 0, false
}

// String returns the canonical orchestral percussion model name.
func (m OrchModel) String() string {
	if m < OrchModelCount {
		return OrchModelNames[m]
	}
	return "unknown"
}

// OrchParams configures the native orchestral tuned percussion and harp engine.
type OrchParams struct {
	Model OrchModel `json:",omitempty"`
	Tone  float64   `json:",omitempty"`
	Body  float64   `json:",omitempty"`
	Decay float64   `json:",omitempty"`
	Width float64   `json:",omitempty"`
}

// DefaultOrchParams returns the default studio orchestral percussion parameters.
func DefaultOrchParams() OrchParams {
	return OrchParams{
		Model: OrchHarp,
		Tone:  0.55,
		Body:  0.55,
		Decay: 0.55,
		Width: 0.6,
	}
}

// Validate rejects orchestral percussion usage in TinyGo core WASM builds.
func (p OrchParams) Validate() error {
	return errNativeRequired
}

// Orch is the inert TinyGo stub for the native orchestral percussion engine.
type Orch struct{}

// NewOrch returns an error in TinyGo core WASM builds.
func NewOrch(sampleRate int, seed uint32, p OrchParams) (*Orch, error) {
	return nil, errNativeRequired
}

func (o *Orch) SetParams(p OrchParams) error                       { return errNativeRequired }
func (o *Orch) Reset()                                             {}
func (o *Orch) NoteOn(midiNote int, vel uint8, slide, accent bool) {}
func (o *Orch) NoteOff(midiNote int)                               {}
func (o *Orch) AllNotesOff()                                       {}
func (o *Orch) NextStereo() (float32, float32)                     { return 0, 0 }

// HandKit selects the acoustic hand percussion kit profile.
type HandKit uint8

const (
	HandStudio HandKit = iota
	HandLatin
	HandAcoustic
	HandCinematic
	HandKitCount
)

// HandKitNames lists valid hand percussion kit names in enum order.
var HandKitNames = [HandKitCount]string{
	"studio",
	"latin",
	"acoustic",
	"cinematic",
}

// ParseHandKit parses a hand percussion kit name.
func ParseHandKit(name string) (HandKit, bool) {
	for i, candidate := range HandKitNames {
		if candidate == name {
			return HandKit(i), true
		}
	}
	return 0, false
}

// String returns the canonical hand percussion kit name.
func (k HandKit) String() string {
	if k < HandKitCount {
		return HandKitNames[k]
	}
	return "unknown"
}

// HandParams configures the native studio acoustic hand percussion kit.
type HandParams struct {
	Kit       HandKit `json:",omitempty"`
	Room      float64 `json:",omitempty"`
	Tightness float64 `json:",omitempty"`
	Tone      float64 `json:",omitempty"`
	Width     float64 `json:",omitempty"`
}

// DefaultHandParams returns the default studio acoustic hand percussion parameters.
func DefaultHandParams() HandParams {
	return HandParams{
		Kit:       HandStudio,
		Room:      0.35,
		Tightness: 0.5,
		Tone:      0.5,
		Width:     0.75,
	}
}

// Validate rejects hand percussion usage in TinyGo core WASM builds.
func (p HandParams) Validate() error {
	return errNativeRequired
}

// HandPerc is the inert TinyGo stub for the native hand percussion kit.
type HandPerc struct{}

// NewHandPerc returns an error in TinyGo core WASM builds.
func NewHandPerc(sampleRate int, seed uint32, p HandParams) (*HandPerc, error) {
	return nil, errNativeRequired
}

func (h *HandPerc) SetParams(p HandParams) error                { return errNativeRequired }
func (h *HandPerc) Reset()                                      {}
func (h *HandPerc) Hit(lane uint8, velocity uint8, accent bool) {}
func (h *HandPerc) Release(lane uint8)                          {}
func (h *HandPerc) NextStereo() (float32, float32)              { return 0, 0 }
