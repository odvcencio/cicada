//go:build tinygo

package engine

import "m31labs.dev/cicada/kernel"

// The core WebAssembly kernel has no live insert controls. Portable images
// refuse a score that uses one, and a command that names one is an unknown
// parameter there. Each hook below compiles to nothing.
const insertParamsEnabled = false

type insertParamTrackDefaults struct{}
type insertParamValidator struct{}

func isInsertParam(id kernel.ParamID) bool { return false }
func insertControlError(cfg *Config, track uint8, id kernel.ParamID, lo, hi float32, what string) error {
	return nil
}
func (v *PreviewParamValidator) insertError(id kernel.ParamID, value float32) error { return nil }
func (v *PreviewParamValidator) ValidateAuthored(id kernel.ParamID, value float32) error {
	return v.Validate(id, value)
}
func (v *PreviewParamValidator) setInsertValid(chain *trackEffectChain, spec *TrackConfig) {
}
func (e *Engine) setInsertParam(track int, id kernel.ParamID, value float32, immediate bool) bool {
	return false
}
func (e *Engine) captureInsertDefaults(v *voiceSlot, p *sceneTrackParameters)      {}
func (e *Engine) restoreInsertDefaults(v *voiceSlot, p *sceneTrackParameters) bool { return true }
func authoredInsertValue(p *sceneTrackParameters, id kernel.ParamID) (float32, bool, bool) {
	return 0, false, false
}
func (e *Engine) restoreInsertLane(lane automationLane, base *sceneParameterState) bool {
	return false
}
func (e *Engine) canonicalInsertParam(track uint8, id kernel.ParamID) kernel.ParamID { return id }
func busInsertMacroFits(id kernel.ParamID, bus uint8, cfg *Config) bool              { return false }
