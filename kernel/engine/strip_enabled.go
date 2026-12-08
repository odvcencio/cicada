//go:build !tinygo

package engine

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
)

// stripEnabled is true in native builds. The channel strip (input trim,
// polarity and stereo mode) is not part of the portable kernel.
const stripEnabled = true

// Stereo modes of a track. Balance is the zero value: the pan control places
// the track and nothing here touches its samples.
const (
	StereoBalance uint8 = iota
	StereoMono
	StereoDual
)

// trackStripConfig is the channel strip of one track. Its zero value is the
// strip a track has had since the mixer began: no trim, normal polarity and
// the balance pan.
type trackStripConfig struct {
	TrimDB   float64 `json:",omitempty"`
	Invert   bool    `json:",omitempty"`
	Stereo   uint8   `json:",omitempty"`
	PanLeft  float64 `json:",omitempty"`
	PanRight float64 `json:",omitempty"`
}

// voiceSlotStrip is the strip's run-time state: one input gain (negative for
// inverted polarity) and, for dual mode, a 2x2 matrix.
type voiceSlotStrip struct {
	in       float32
	inActive bool
	mode     uint8
	// Gains from the left input to each output, then from the right input.
	ll, lr, rl, rr float32
}

// SetStrip stores a track's channel strip. It returns false when the build
// has no channel strip and the settings are not the defaults.
func (c *TrackConfig) SetStrip(trimDB float64, invert bool, stereo uint8, panLeft, panRight float64) bool {
	c.trackStripConfig = trackStripConfig{TrimDB: trimDB, Invert: invert, Stereo: stereo}
	if stereo == StereoDual {
		c.PanLeft, c.PanRight = panLeft, panRight
	}
	return true
}

// HasStrip reports whether the track sets any part of the channel strip.
func (c *TrackConfig) HasStrip() bool {
	return c.TrimDB != 0 || c.Invert || c.Stereo != StereoBalance
}

// StripRefusal is the text a portable image gives for a track with a channel
// strip, or "" when the track has none.
func StripRefusal(c *TrackConfig) string {
	if !c.HasStrip() {
		return ""
	}
	return "portable images do not support trim, polarity or stereo mode; play and render the score natively"
}

func validStripPan(v float64) bool { return !math.IsNaN(v) && v >= -1 && v <= 1 }

// stripPair returns the gains that place one input channel at pan. A pan of
// exactly -1 is (1, 0) and exactly +1 is (0, 1), so the ends are exact.
func stripPair(pan float64) (float32, float32) {
	if pan <= -1 {
		return 1, 0
	}
	if pan >= 1 {
		return 0, 1
	}
	angle := (pan + 1) * math.Pi / 4
	return float32(detmath.Cos(angle)), float32(detmath.Sin(angle))
}

func (e *Engine) initStrip(v *voiceSlot, spec *TrackConfig) error {
	if math.IsNaN(spec.TrimDB) || math.IsInf(spec.TrimDB, 0) || spec.TrimDB < -24 || spec.TrimDB > 24 {
		return engineError("track trim is out of range")
	}
	if spec.Stereo > StereoDual || !validStripPan(spec.PanLeft) || !validStripPan(spec.PanRight) {
		return engineError("track stereo mode or dual pan is out of range")
	}
	if spec.TrimDB != 0 || spec.Invert {
		gain := float32(detmath.Pow(10, spec.TrimDB/20))
		if spec.Invert {
			gain = -gain
		}
		v.in, v.inActive = gain, true
	}
	v.mode = spec.Stereo
	if spec.Stereo == StereoDual {
		v.ll, v.lr = stripPair(spec.PanLeft)
		v.rl, v.rr = stripPair(spec.PanRight)
	}
	return nil
}

// stripInOn and stripOutOn say whether a hook has work. Both are false for a
// track with the default strip, which then runs today's exact code path.
func (v *voiceSlot) stripInOn() bool  { return v.inActive }
func (v *voiceSlot) stripOutOn() bool { return v.mode != 0 }

// stripIn applies trim and polarity ahead of the inserts.
func (v *voiceSlot) stripIn(l, r float32) (float32, float32) {
	return float32(l * v.in), float32(r * v.in)
}

// stripOut applies the stereo mode after the inserts. Each product is rounded
// to float32 before it is summed, so no architecture fuses it.
func (v *voiceSlot) stripOut(l, r float32) (float32, float32) {
	if v.mode == StereoMono {
		m := float32((l + r) * 0.5)
		return m, m
	}
	return float32(l*v.ll) + float32(r*v.rl), float32(l*v.lr) + float32(r*v.rr)
}
