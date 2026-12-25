//go:build tinygo

package vocalwind

// Enabled reports whether the native studio choir and woodwind DSP engine is
// compiled in. In TinyGo core WASM builds this package is a zero-overhead stub.
const (
	Enabled        = false
	ChoirMaxVoices = 12
	WindMaxVoices  = 4
)

type validationError string

func (e validationError) Error() string { return string(e) }

const errNativeRequired = validationError("vocalwind engine requires the native kernel")

// ChoirSection selects the vocal ensemble section voicing.
type ChoirSection uint8

const (
	ChoirMixed ChoirSection = iota
	ChoirSoprano
	ChoirAlto
	ChoirTenor
	ChoirBass
	ChoirAir
	ChoirSectionCount
)

// ChoirSectionNames lists valid choir section names in enum order.
var ChoirSectionNames = [ChoirSectionCount]string{
	"mixed", "soprano", "alto", "tenor", "bass", "air",
}

// ParseChoirSection parses a choir section name.
func ParseChoirSection(name string) (ChoirSection, bool) {
	for i, candidate := range ChoirSectionNames {
		if candidate == name {
			return ChoirSection(i), true
		}
	}
	return 0, false
}

func (s ChoirSection) String() string {
	if s < ChoirSectionCount {
		return ChoirSectionNames[s]
	}
	return "unknown"
}

// ChoirVowel selects the vocal tract vowel resonance shape.
type ChoirVowel uint8

const (
	VowelAah ChoirVowel = iota
	VowelOoh
	VowelMmm
	VowelEeh
	VowelSwell
	ChoirVowelCount
)

// ChoirVowelNames lists valid choir vowel names in enum order.
var ChoirVowelNames = [ChoirVowelCount]string{
	"aah", "ooh", "mmm", "eeh", "swell",
}

// ParseChoirVowel parses a choir vowel name.
func ParseChoirVowel(name string) (ChoirVowel, bool) {
	for i, candidate := range ChoirVowelNames {
		if candidate == name {
			return ChoirVowel(i), true
		}
	}
	return 0, false
}

func (v ChoirVowel) String() string {
	if v < ChoirVowelCount {
		return ChoirVowelNames[v]
	}
	return "unknown"
}

// ChoirParams configures the native studio choir and vocal pad engine.
type ChoirParams struct {
	Section   ChoirSection `json:",omitempty"`
	Vowel     ChoirVowel   `json:",omitempty"`
	Desks     int          `json:",omitempty"`
	Breath    float64      `json:",omitempty"`
	Vibrato   float64      `json:",omitempty"`
	Warmth    float64      `json:",omitempty"`
	Spread    float64      `json:",omitempty"`
	AttackMs  float64      `json:",omitempty"`
	ReleaseMs float64      `json:",omitempty"`
}

// DefaultChoirParams returns the default studio choir parameters.
func DefaultChoirParams() ChoirParams {
	return ChoirParams{
		Section:   ChoirMixed,
		Vowel:     VowelAah,
		Desks:     4,
		Breath:    0.32,
		Vibrato:   0.45,
		Warmth:    0.55,
		Spread:    0.75,
		AttackMs:  140,
		ReleaseMs: 320,
	}
}

// Validate rejects studio choir usage in TinyGo core WASM builds.
func (p ChoirParams) Validate() error {
	return errNativeRequired
}

// Choir is the inert TinyGo stub for the native studio choir engine.
type Choir struct{}

// NewChoir returns an error in TinyGo core WASM builds.
func NewChoir(sampleRate int, seed uint32, p ChoirParams) (*Choir, error) {
	return nil, errNativeRequired
}

func (c *Choir) SetParams(p ChoirParams) error                       { return errNativeRequired }
func (c *Choir) Reset()                                              {}
func (c *Choir) NoteOn(midiNote int, vel uint8, slide, accent bool)  {}
func (c *Choir) NoteOff(midiNote int)                                {}
func (c *Choir) AllNotesOff()                                        {}
func (c *Choir) SetPressure(p float64)                               {}
func (c *Choir) NextStereo() (float32, float32)                      { return 0, 0 }

// WindModel selects the solo woodwind physical model.
type WindModel uint8

const (
	WindFlute WindModel = iota
	WindClarinet
	WindOboe
	WindAltoSax
	WindTenorSax
	WindModelCount
)

// WindModelNames lists valid woodwind model names in enum order.
var WindModelNames = [WindModelCount]string{
	"flute", "clarinet", "oboe", "alto_sax", "tenor_sax",
}

// ParseWindModel parses a woodwind model name.
func ParseWindModel(name string) (WindModel, bool) {
	for i, candidate := range WindModelNames {
		if candidate == name {
			return WindModel(i), true
		}
	}
	return 0, false
}

func (m WindModel) String() string {
	if m < WindModelCount {
		return WindModelNames[m]
	}
	return "unknown"
}

// WindParams configures the native studio solo woodwind engine.
type WindParams struct {
	Model      WindModel `json:",omitempty"`
	Breath     float64   `json:",omitempty"`
	Vibrato    float64   `json:",omitempty"`
	Brightness float64   `json:",omitempty"`
	GlideMs    float64   `json:",omitempty"`
	Spread     float64   `json:",omitempty"`
}

// DefaultWindParams returns the default solo woodwind parameters.
func DefaultWindParams() WindParams {
	return WindParams{
		Model:      WindFlute,
		Breath:     0.40,
		Vibrato:    0.45,
		Brightness: 0.55,
		GlideMs:    28,
		Spread:     0.25,
	}
}

// Validate rejects solo woodwind usage in TinyGo core WASM builds.
func (p WindParams) Validate() error {
	return errNativeRequired
}

// Wind is the inert TinyGo stub for the native solo woodwind engine.
type Wind struct{}

// NewWind returns an error in TinyGo core WASM builds.
func NewWind(sampleRate int, seed uint32, p WindParams) (*Wind, error) {
	return nil, errNativeRequired
}

func (w *Wind) SetParams(p WindParams) error                        { return errNativeRequired }
func (w *Wind) Reset()                                              {}
func (w *Wind) NoteOn(midiNote int, vel uint8, slide, accent bool)  {}
func (w *Wind) NoteOff(midiNote int)                                {}
func (w *Wind) AllNotesOff()                                        {}
func (w *Wind) SetPressure(p float64)                               {}
func (w *Wind) NextStereo() (float32, float32)                      { return 0, 0 }
