//go:build tinygo

package engine

// stripEnabled is false in the portable kernel: it has no channel strip.
const stripEnabled = false

type trackStripConfig struct{}
type voiceSlotStrip struct{}

// SetStrip reports whether the portable kernel can hold the settings, which it
// can only when they are the defaults.
func (c *TrackConfig) SetStrip(trimDB float64, invert bool, stereo uint8, panLeft, panRight float64) bool {
	return trimDB == 0 && !invert && stereo == 0
}

// HasStrip is false: the portable kernel has no channel strip.
func (c *TrackConfig) HasStrip() bool { return false }

// StripRefusal is empty: the portable kernel never holds a channel strip.
func StripRefusal(c *TrackConfig) string { return "" }

func (e *Engine) initStrip(v *voiceSlot, spec *TrackConfig) error { return nil }

func (v *voiceSlot) stripInOn() bool  { return false }
func (v *voiceSlot) stripOutOn() bool { return false }

func (v *voiceSlot) stripIn(l, r float32) (float32, float32)  { return l, r }
func (v *voiceSlot) stripOut(l, r float32) (float32, float32) { return l, r }
