//go:build tinygo

package drum

// StudioEnabled reports whether the native studio acoustic drum engine is compiled in.
const (
	StudioEnabled     = false
	drumStudioEnabled = StudioEnabled
)

// StudioKit selects the acoustic studio drum kit profile.
type StudioKit uint8

const (
	KitLegacy StudioKit = iota
	KitStudio
	KitVintage
	KitRock
	KitTight
	KitJazz
	KitTrap
	KitClub
	KitLoFi
	KitCinematic
	KitCount
)

// StudioKitNames lists valid studio kit names in enum order.
var StudioKitNames = [KitCount]string{"legacy", "studio", "vintage", "rock", "tight", "jazz", "trap", "club", "lofi", "cinematic"}

// ParseStudioKit parses a studio kit name.
func ParseStudioKit(name string) (StudioKit, bool) {
	for i, candidate := range StudioKitNames {
		if candidate == name {
			return StudioKit(i), true
		}
	}
	return 0, false
}

func (k StudioKit) String() string {
	if k < KitCount {
		return StudioKitNames[k]
	}
	return "unknown"
}

// StudioParams configures the native-only studio acoustic drum engine.
type StudioParams struct {
	Kit       StudioKit `json:",omitempty"`
	Room      float64   `json:",omitempty"`
	Punch     float64   `json:",omitempty"`
	Width     float64   `json:",omitempty"`
	Tightness float64   `json:",omitempty"`
	Tone      float64   `json:",omitempty"`
}

// DefaultStudioParams returns the neutral defaults matching legacy drums.
func DefaultStudioParams() StudioParams {
	return StudioParams{
		Kit:       KitLegacy,
		Room:      0.35,
		Punch:     0.45,
		Width:     0.7,
		Tightness: 0.5,
		Tone:      0.5,
	}
}

// IsLegacy reports whether p matches the default legacy drum configuration.
func (p StudioParams) IsLegacy() bool { return p == DefaultStudioParams() }

// Validate rejects non-legacy studio drum settings in TinyGo builds.
func (p StudioParams) Validate() error {
	if !p.IsLegacy() {
		return validationError("studio drum kit requires the native kernel")
	}
	return nil
}

type studioKit struct{}

func (k *Kit) SetStudio(p StudioParams) error { return p.Validate() }
func (k *Kit) studioActive() bool             { return false }
func (k *Kit) studioReset()                   {}
func (k *Kit) studioHit(Lane, uint8, bool)    {}
func (k *Kit) studioRelease(Lane)             {}
func (k *Kit) studioNextStereo() (float32, float32) {
	return 0, 0
}
func (k *Kit) studioFlushSubnormals() {}
