//go:build tinygo

package engine

import "m31labs.dev/cicada/kernel"

// automationOverrideEnabled is false in the TinyGo kernel: the wasm
// image has ~1KB of headroom, so every override call site is guarded by
// this constant and dead-code-eliminated to zero bytes.
const automationOverrideEnabled = false

// automationOverrideState is empty in the TinyGo kernel. Call sites
// reach it only through the no-op methods below, never through fields.
type automationOverrideState struct{}

// Every parameter is named (or explicitly unused) so the no-ops compile
// cleanly under both Go and TinyGo.

func (e *Engine) SetAutomationTouch(track uint8, id kernel.ParamID, value float32) {
	_, _, _ = track, id, value
}

func (e *Engine) SetAutomationTrim(track uint8, id kernel.ParamID, delta float32) {
	_, _, _ = track, id, delta
}

func (e *Engine) ReleaseAutomationOverride(track uint8, id kernel.ParamID, glideFrames int) {
	_, _, _ = track, id, glideFrames
}

func (e *Engine) ClearAutomationOverrides() {}

func (e *Engine) clearAutomationOverrides() { e.ClearAutomationOverrides() }

func (e *Engine) hasAutomationOverrides() bool { return false }

func (e *Engine) hasAutomationGlides() bool { return false }

func (e *Engine) filterAutomationValue(track uint8, id kernel.ParamID, autoVal float32) (float32, bool) {
	_, _ = track, id
	return autoVal, true
}

func (e *Engine) stepAutomationOverrideGlides() {}

func (e *Engine) macroHeld(id uint16, value float32) bool { return false }
func (e *Engine) HoldMacroAutomation(mask uint16)         {}
