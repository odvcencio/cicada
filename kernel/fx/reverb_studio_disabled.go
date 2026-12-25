//go:build tinygo

package fx

const reverbStudioEnabled = false

// ReverbMode selects the acoustic space profile of the reverb processor.
type ReverbMode uint8

const (
	ReverbLegacy ReverbMode = iota
	ReverbHall
	ReverbPlate
	ReverbRoom
	ReverbChamber
	ReverbShimmer
	ReverbModeCount
)

var ReverbModeNames = [ReverbModeCount]string{"legacy", "hall", "plate", "room", "chamber", "shimmer"}

func ParseReverbMode(name string) (ReverbMode, bool) {
	for i, candidate := range ReverbModeNames {
		if candidate == name {
			return ReverbMode(i), true
		}
	}
	return 0, false
}

func (m ReverbMode) String() string {
	if m < ReverbModeCount {
		return ReverbModeNames[m]
	}
	return "unknown"
}

// ReverbStudioParams configures the native-only studio reverb extensions.
type ReverbStudioParams struct {
	Mode      ReverbMode `json:",omitempty"`
	Early     float64    `json:",omitempty"`
	Diffusion float64    `json:",omitempty"`
	Mod       float64    `json:",omitempty"`
	BassDecay float64    `json:",omitempty"`
	Width     float64    `json:",omitempty"`
	Shimmer   float64    `json:",omitempty"`
}

func DefaultReverbStudioParams() ReverbStudioParams {
	return ReverbStudioParams{Mode: ReverbLegacy, Early: 0, Diffusion: 0.7, Mod: 0, BassDecay: 1, Width: 1, Shimmer: 0}
}

func (s ReverbStudioParams) IsDefault() bool {
	return s == DefaultReverbStudioParams()
}

func (s ReverbStudioParams) Validate() error {
	if !s.IsDefault() {
		return validationError("studio reverb options require the native kernel")
	}
	return nil
}

type reverbStudio struct{}

func (r *Reverb) initStudio(int)                         {}
func (r *Reverb) setStudioParams(ReverbParams)           {}
func (r *Reverb) resetStudio()                           {}
func (r *Reverb) flushStudioSubnormals(uint8)            {}
func (r *Reverb) advanceStudioSilent()                   {}
func (r *Reverb) processStudio(l, rr float32) (float32, float32) {
	return l, rr
}
func (r *Reverb) studioActive() bool { return false }
func (r *Reverb) disableStudio()       {}
