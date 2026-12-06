//go:build tinygo

package engine

const clipShapesEnabled = false

type clipConfigExtra struct{}

// SetClipFadeShapes does nothing in portable builds.
func SetClipFadeShapes(c *ClipConfig, in, out uint8) {}

// ClipHasFadeShape is always false in portable builds.
func ClipHasFadeShape(c *ClipConfig) bool { return false }

func clipShapesValid(c *ClipConfig) bool { return true }

func shapedClipGain(c *ClipConfig, pos, gain float64) float64 { return gain }
