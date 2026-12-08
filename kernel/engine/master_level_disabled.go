//go:build tinygo

package engine

import (
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
)

// The core WebAssembly kernel has no live master level. Portable images refuse
// a score that moves it, and a command that names it faults in setGlobalParam.
const masterLevelEnabled = false

type masterLevelEngineState struct{}
type masterLevelSceneDefaults struct{}

func (e *Engine) initMasterLevel(cfg *Config) {}
func (e *Engine) setMasterParam(c cmd.Command, id kernel.ParamID, value float32, off, immediate bool) {
}
func (e *Engine) stepMasterGain()                                         {}
func (e *Engine) captureMasterLevelDefaults(base *sceneParameterState)    {}
func (e *Engine) restoreMasterLevelDefaults(base *sceneParameterState)    {}
func (e *Engine) authoredMasterValue(lane automationLane) (float32, bool) { return 0, false }
