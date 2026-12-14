//go:build tinygo && !band

package modal

// The tiny core kernel keeps this stub inert so the band chime voice adds
// zero bytes to cicada-kernel.wasm. Every method is a no-op returning
// silence; the band build (tag "band") and all native builds use the real
// implementation in chime_band_enabled.go.
const maxChimeSlots = 8

// ChimeVoice is the inert tiny-core stand-in for the band chime voice.
type ChimeVoice struct{}

// NewChimeVoice returns an inert voice in the tiny core build.
func NewChimeVoice(sampleRate int) *ChimeVoice { return &ChimeVoice{} }

// Reset is a no-op in the tiny core build.
func (v *ChimeVoice) Reset() {}

// ActiveVoices always reports zero in the tiny core build.
func (v *ChimeVoice) ActiveVoices() int { return 0 }

// Idle always reports true in the tiny core build.
func (v *ChimeVoice) Idle() bool { return true }

// Trigger is a no-op in the tiny core build.
func (v *ChimeVoice) Trigger(midiNote int, vel float32, attackRampMS float32) {}

// TriggerTake is a no-op in the tiny core build.
func (v *ChimeVoice) TriggerTake(midiNote int, vel float32, attackRampMS float32, take uint32) {}

// StealCount always reports zero in the tiny core build.
func (v *ChimeVoice) StealCount() uint64 { return 0 }

// ConductorCutoff is a no-op in the tiny core build.
func (v *ChimeVoice) ConductorCutoff(dampMS float32) {}

// Next always renders silence in the tiny core build.
func (v *ChimeVoice) Next() float32 { return 0 }

// ProcessBlock is a no-op in the tiny core build (mixing silence).
func (v *ChimeVoice) ProcessBlock(dst []float32) {}
