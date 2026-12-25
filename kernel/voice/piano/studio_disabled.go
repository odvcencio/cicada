//go:build tinygo

package piano

const (
	// StudioEnabled reports whether the native studio piano voicing engine is compiled in.
	StudioEnabled      = false
	pianoStudioEnabled = StudioEnabled
	MaxStudioVoices    = MaxVoices
)

// Voicing selects the acoustic piano model voicing.
type Voicing uint8

const (
	VoicingLegacy Voicing = iota
	VoicingConcert
	VoicingFelt
	VoicingBright
	VoicingUpright
	VoicingCount
)

var VoicingNames = [VoicingCount]string{"legacy", "concert", "felt", "bright", "upright"}

func ParseVoicing(name string) (Voicing, bool) {
	for i, candidate := range VoicingNames {
		if candidate == name {
			return Voicing(i), true
		}
	}
	return 0, false
}

func (v Voicing) String() string {
	if v < VoicingCount {
		return VoicingNames[v]
	}
	return "unknown"
}

// Params configures the native-only studio acoustic piano voicing.
type Params struct {
	Voicing    Voicing `json:",omitempty"`
	Brightness float64 `json:",omitempty"`
	Felt       float64 `json:",omitempty"`
	Body       float64 `json:",omitempty"`
	Width      float64 `json:",omitempty"`
	Voices     int     `json:",omitempty"`
}

func DefaultParams() Params {
	return Params{Voicing: VoicingLegacy, Brightness: 0.5, Felt: 0.5, Body: 0.5, Width: 0.5, Voices: MaxVoices}
}

func (p Params) IsLegacy() bool { return p == DefaultParams() }

func (p Params) Validate() error {
	if !p.IsLegacy() {
		return Error("studio piano voicing requires the native kernel")
	}
	return nil
}

type studioState struct{}

func NewWithParams(sampleRate int, params Params) (*Instrument, error) {
	if err := params.Validate(); err != nil {
		return nil, err
	}
	return New(sampleRate)
}

func (p *Instrument) studioActive() bool                          { return false }
func (p *Instrument) studioNoteOn(uint8, uint8) error             { return nil }
func (p *Instrument) studioNoteOff(uint8)                         {}
func (p *Instrument) studioAllNotesOff()                          {}
func (p *Instrument) studioSetSustain(float32) error              { return nil }
func (p *Instrument) studioActiveVoices() int                     { return 0 }
func (p *Instrument) studioNextStereo() (float32, float32)        { return 0, 0 }
func (p *Instrument) studioReset()                                {}
