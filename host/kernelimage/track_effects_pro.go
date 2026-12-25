//go:build !tinygo

package kernelimage

import (
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/fx/pro"
)

func validatePortableTrackEffect(p engine.TrackEffectConfig) error {
	switch p.Kind {
	case engine.TrackEffectDrive:
		if p.DriveStudio != nil && !p.DriveStudio.IsLegacy() {
			return imageError("portable images support legacy drive only; remove mode, head_bump, bias or air, or play and render the score natively")
		}
	case engine.TrackEffectComp:
		if p.CompStudio != nil && !p.CompStudio.IsLegacy() {
			return imageError("portable images support legacy compressor only; remove character, sc_highpass or warmth, or play and render the score natively")
		}
		if p.CompKey != nil && p.CompKey.Active() {
			return imageError("compressor key filter is not supported in portable browser images")
		}
		return validatePortableComp(p.Comp)
	case engine.TrackEffectEQ:
		if p.EQStudio != nil && !p.EQStudio.IsLegacy() {
			return imageError("portable images support clean legacy EQ only; remove character, air, punch or warmth, or play and render the score natively")
		}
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
	case engine.TrackEffectAmpCab:
		if p.AmpCabStudio != nil && !p.AmpCabStudio.IsLegacy() {
			return imageError("portable images support legacy ampcab only; remove model, presence, spring or mic, or play and render the score natively")
		}
	case engine.TrackEffectChorus:
		if p.ChorusStudio != nil && !p.ChorusStudio.IsLegacy() {
			return imageError("portable images support legacy chorus only; remove mode, warmth or feedback, or play and render the score natively")
		}
	case engine.TrackEffectDelay, engine.TrackEffectTape, engine.TrackEffectReverb:
		return imageError("inline delay, tape, and reverb inserts are not supported in portable browser images")
	case engine.TrackEffectMultiband:
		return imageError("multiband and phaser inserts are not supported in portable browser images")
	case engine.TrackEffectPhaser:
		if p.PhaserStudio != nil && !p.PhaserStudio.IsLegacy() {
			return imageError("portable images support legacy phaser only; remove mode or warmth, or play and render the score natively")
		}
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
