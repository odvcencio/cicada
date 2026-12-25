//go:build tinygo

// Package plucked implements Cicada's native-only Studio Plucked Bass and Guitar
// physical-modeling synthesis engine.
//
// In TinyGo (core WASM) builds this file provides zero-overhead stubs so the
// core WebAssembly bundle grows by zero bytes.
package plucked

const (
	// Enabled reports whether the native studio plucked engine is compiled in.
	Enabled = false
	// MaxVoices is the maximum simultaneous polyphonic string voices.
	MaxVoices = 12
)

// Error is a plucked-engine configuration or validation error.
type Error string

func (e Error) Error() string { return string(e) }

// Profile selects the physical bass or guitar instrument model.
type Profile uint8

const (
	ProfilePBass Profile = iota
	ProfileJBass
	ProfileUpright
	ProfileFretless
	ProfilePickBass
	ProfileSteel
	ProfileNylon
	ProfileClean
	ProfileJazz
	ProfileMuted
	ProfileCount
)

// ProfileNames lists valid profile names in enum order.
var ProfileNames = [ProfileCount]string{
	"pbass",
	"jbass",
	"upright",
	"fretless",
	"pick_bass",
	"steel",
	"nylon",
	"clean",
	"jazz",
	"muted",
}

// ParseProfile parses a plucked instrument profile name.
func ParseProfile(name string) (Profile, bool) {
	for i, candidate := range ProfileNames {
		if candidate == name {
			return Profile(i), true
		}
	}
	return 0, false
}

// String returns the canonical profile name.
func (p Profile) String() string {
	if p < ProfileCount {
		return ProfileNames[p]
	}
	return "unknown"
}

// IsBass reports whether p is a bass instrument profile.
func (p Profile) IsBass() bool {
	return p <= ProfilePickBass
}

// Params configures the studio plucked bass and guitar synthesizer.
type Params struct {
	Profile   Profile `json:",omitempty"`
	Tone      float64 `json:",omitempty"`
	Body      float64 `json:",omitempty"`
	Pluck     float64 `json:",omitempty"`
	Damping   float64 `json:",omitempty"`
	FretNoise float64 `json:",omitempty"`
	Width     float64 `json:",omitempty"`
	GlideMs   float64 `json:",omitempty"`
}

// DefaultBassParams returns the default studio bass parameters.
func DefaultBassParams() Params {
	return Params{
		Profile:   ProfilePBass,
		Tone:      0.55,
		Body:      0.5,
		Pluck:     0.5,
		Damping:   0.45,
		FretNoise: 0.35,
		Width:     0.4,
		GlideMs:   0,
	}
}

// DefaultGuitarParams returns the default studio guitar parameters.
func DefaultGuitarParams() Params {
	return Params{
		Profile:   ProfileSteel,
		Tone:      0.55,
		Body:      0.5,
		Pluck:     0.5,
		Damping:   0.45,
		FretNoise: 0.35,
		Width:     0.4,
		GlideMs:   0,
	}
}

// Validate rejects studio plucked synthesis in TinyGo builds.
func (p Params) Validate() error {
	return Error("studio plucked engine requires the native kernel")
}

// Synth is a zero-overhead stub in TinyGo builds.
type Synth struct{}

// New rejects construction in TinyGo builds.
func New(sampleRate int, seed uint32, p Params) (*Synth, error) {
	return nil, Error("studio plucked engine requires the native kernel")
}

// SetParams rejects configuration in TinyGo builds.
func (s *Synth) SetParams(p Params) error {
	return p.Validate()
}

// Reset is a no-op in TinyGo builds.
func (s *Synth) Reset() {}

// NoteOn is a no-op in TinyGo builds.
func (s *Synth) NoteOn(midiNote int, velocity uint8, slide, accent bool) {}

// NoteOff is a no-op in TinyGo builds.
func (s *Synth) NoteOff(midiNote int) {}

// AllNotesOff is a no-op in TinyGo builds.
func (s *Synth) AllNotesOff() {}

// SetPitchBend is a no-op in TinyGo builds.
func (s *Synth) SetPitchBend(cents float64) {}

// NextStereo renders silence in TinyGo builds.
func (s *Synth) NextStereo() (float32, float32) { return 0, 0 }
