//go:build !tinygo

package engine

import (
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
)

// clipShapesEnabled is true in native builds. Portable images play linear
// clip fades only.
const clipShapesEnabled = true

// Fade shapes: 0 linear, 1 power (equal power), 2 smooth (smoothstep).
const clipFadeShapeMax = 2

type clipConfigExtra struct {
	FadeInShape  uint8 `json:",omitempty"`
	FadeOutShape uint8 `json:",omitempty"`
}

// SetClipFadeShapes sets the fade-in and fade-out shapes of a clip.
func SetClipFadeShapes(c *ClipConfig, in, out uint8) {
	c.FadeInShape, c.FadeOutShape = in, out
}

// ClipHasFadeShape reports whether a clip uses a shape other than linear.
func ClipHasFadeShape(c *ClipConfig) bool {
	return c.FadeInShape != 0 || c.FadeOutShape != 0
}

func clipShapesValid(c *ClipConfig) bool {
	return c.FadeInShape <= clipFadeShapeMax && c.FadeOutShape <= clipFadeShapeMax
}

func clipFadeShape(shape uint8, x float64) float64 {
	x = max(0, min(1, x))
	switch shape {
	case 1:
		return detmath.Sin(float64(x * (math.Pi / 2)))
	case 2:
		return float64(float64(x*x) * (3 - float64(2*x)))
	}
	return x
}

// shapedClipGain returns the fade gain of a clip at source frame pos. It
// returns gain untouched when both shapes are linear.
func shapedClipGain(c *ClipConfig, pos, gain float64) float64 {
	if c.FadeInShape == 0 && c.FadeOutShape == 0 {
		return gain
	}
	gain = 1
	if c.FadeInFrames > 0 {
		gain = min(gain, clipFadeShape(c.FadeInShape, pos/float64(c.FadeInFrames)))
	}
	if c.FadeOutFrames > 0 {
		gain = min(gain, clipFadeShape(c.FadeOutShape, (float64(c.EndFrame-c.StartFrame)-pos)/float64(c.FadeOutFrames)))
	}
	return gain
}
