//go:build tinygo && trackfx

package kernelimage

import "m31labs.dev/cicada/kernel/engine"

func validatePortableTrackEffect(engine.TrackEffectConfig) error { return nil }
