//go:build tinygo

package engine

import "m31labs.dev/cicada/kernel/fx/pro"

const inlineTimeFXEnabled = false

const sidechainKinds = "compressor or dynamic EQ"

type trackEffectExtra struct{}

func (p TrackEffectConfig) extraParamCount() int { return 0 }

func (p TrackEffectConfig) hasDynamicEQ() bool { return false }

func (p TrackEffectConfig) usesExtraEQ() bool { return false }

func eqControlStereo(track *TrackConfig) bool { return true }

func (p TrackEffectConfig) gateLatency(rate int) int { return 0 }

func (p TrackEffectConfig) convolutionLatency() int { return 0 }

func (p TrackEffectConfig) clipperLatency() int { return 0 }

func (p TrackEffectConfig) validateExtra(rate int) error { return nil }

func (p TrackEffectConfig) eqBands() [4]pro.Band {
	return [4]pro.Band{*p.EQ}
}

func (e *Engine) validateChainTempo(slowest int64) error { return nil }

func (e *Engine) setChainTempo(bpmMilli int64) error { return nil }

// alignError keeps the core build's error unchanged.
func alignError(err error, track, frames int) error { return err }
