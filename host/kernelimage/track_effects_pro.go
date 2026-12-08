//go:build !tinygo

package kernelimage

import (
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/fx/pro"
)

func validatePortableTrackEffect(p engine.TrackEffectConfig) error {
	switch p.Kind {
	case engine.TrackEffectComp:
		if p.CompKey != nil && p.CompKey.Active() {
			return imageError("compressor key filter is not supported in portable browser images")
		}
		return validatePortableComp(p.Comp)
	case engine.TrackEffectEQ:
		if p.DynamicEQ != nil {
			return imageError("dynamic EQ is not supported in portable browser images")
		}
		if p.EQChannel != pro.EQChannelStereo {
			return imageError("mid/side EQ is not supported in portable browser images")
		}
		for _, b := range p.EQBands {
			if b.Enabled {
				return imageError("multi-band track EQ is not supported in portable browser images")
			}
		}
	case engine.TrackEffectDelay, engine.TrackEffectTape, engine.TrackEffectReverb:
		return imageError("inline delay, tape, and reverb inserts are not supported in portable browser images")
	case engine.TrackEffectMultiband, engine.TrackEffectPhaser:
		return imageError("multiband and phaser inserts are not supported in portable browser images")
	case engine.TrackEffectGate:
		return imageError("gate inserts are not supported in portable browser images")
	case engine.TrackEffectConvolution:
		return imageError("convolution inserts are not supported in portable browser images")
	case engine.TrackEffectBitcrush:
		return imageError("bitcrush inserts are not supported in portable browser images")
	case engine.TrackEffectClipper:
		return imageError("clipper inserts are not supported in portable browser images")
	}
	return nil
}
