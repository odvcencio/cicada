//go:build tinygo

package engine

import (
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/mix"
)

const (
	groupBusesEnabled      = false
	trackSidechainEnabled  = false
	serialChainLiveEnabled = false
)

type groupBusTapFrame struct{}

func (t *TapFrame) setGroupBusTap(index int, left, right float32) {}

type groupBusEngineState struct{}
type groupBusSceneDefaults struct{}

func (e *Engine) initGroupBuses(cfg *Config) error { return nil }
func (e *Engine) initSidechain(cfg *Config) error  { return nil }
func (e *Engine) groupBusLatency(groupBus uint8) int {
	return 0
}
func (e *Engine) trackMaxGroupBusLatency(int, uint8) int                      { return 0 }
func (e *Engine) maxGroupBusLatency() int                                       { return 0 }
func (e *Engine) resetGroupBuses()                                              {}
func (e *Engine) addGroupBusFrame(groupBus uint8, left, right float32)          {}
func (e *Engine) drainTrackBusSends(track int)                                  {}
func (e *Engine) addTrackBusSends(track int, left, right float32, v *voiceSlot) {}
func (e *Engine) initTrackPDCDelays(*Config, int) error                         { return nil }
func (e *Engine) preAlignTrack(_ int, _ *voiceSlot, l, r float32) (float32, float32) {
	return l, r
}
func (e *Engine) delayedTrackReturn(_ int, l, r, pl, pr float32, _ bool) (float32, float32, float32, float32) {
	return l, r, pl, pr
}
func (e *Engine) drainTrackReturnDelays(int)                           {}
func (e *Engine) delayedTrackTap(_ int, l, r float32) (float32, float32) { return l, r }
func (e *Engine) delayedCompSidechain(l, r float32) (float32, float32)   { return l, r }
func (e *Engine) trackSidechainActive() bool                                    { return false }
func (e *Engine) needsSerialTracks() bool                                       { return false }
func (e *Engine) groupBusesActive() bool                                        { return false }
func (e *Engine) cachedTrackFrame(int) (float32, float32, bool)                 { return 0, 0, false }
func (e *Engine) setSidechainTap(track int, left, right float32)                {}
func (e *Engine) setKeyTap(track int, left, right float32)                      {}
func (e *Engine) sidechainTapAt(track int) (float32, float32)                   { return 0, 0 }
func (e *Engine) renderTrackSidechainPass(frame int, outL, outR []float32) bool {
	return true
}
func (e *Engine) processGroupBuses(frame int, dry *mix.Dry, sendAL, sendAR, sendBL, sendBR *float32) (float32, float32, uint16) {
	return 0, 0, 0
}
func (e *Engine) validBusAutomation(cfg *Config, c cmd.Command) bool { return false }
func (e *Engine) setGroupBusParam(c cmd.Command, id kernel.ParamID, value float32, off, immediate bool) {
}
func (e *Engine) captureGroupBusDefaults(base *sceneParameterState) {}
func (e *Engine) restoreGroupBusDefaults(base *sceneParameterState) {}
func (e *Engine) authoredGroupBusValue(lane automationLane, base *sceneParameterState) (float32, bool) {
	return 0, false
}
