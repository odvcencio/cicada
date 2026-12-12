//go:build !tinygo

package engine

import (
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
)

// masterLevelEnabled turns on the live master level (mix.master.level). The
// core WebAssembly kernel does not carry it: portable images refuse a score
// that moves the master level (host/kernelimage), and master_level_disabled.go
// compiles every hook below to nothing.
const masterLevelEnabled = true

// masterLevelEngineState moves Engine.masterGain from a live master level.
// Engine.masterGain keeps holding the whole gain the master stage applies: the
// authored master level and the export gain together, as Config.MasterGainDB
// gives them. A score that never sets the master level at run time never
// sets live, so masterGain stays the constant it always was and the stage adds
// no work.
type masterLevelEngineState struct {
	masterLive     bool    // a master level command has arrived
	masterTarget   float32 // the linear gain masterGain moves toward
	masterSmooth   float32 // the one-pole coefficient per frame, from the registry's smoothing_ms
	masterExportDB float64 // the export gain: Config.MasterGainDB less Config.MasterLevelDB
	masterLevelDB  float32 // the authored master level, what a lane returns to
}

// masterLevelSceneDefaults is the authored master gain a song start, a loop or
// a seek returns to.
type masterLevelSceneDefaults struct {
	masterGain, masterTarget float32
}

// initMasterLevel reads the authored level and the export gain from cfg. Call
// it after paramAlpha is filled.
func (e *Engine) initMasterLevel(cfg *Config) {
	e.masterTarget = e.masterGain
	e.masterSmooth = e.paramAlpha[kernel.ParamMixMasterLevel]
	e.masterExportDB = cfg.MasterGainDB - cfg.MasterLevelDB
	e.masterLevelDB = float32(cfg.MasterLevelDB)
}

// setMasterParam applies a command on the master scope: the master level in
// dB. The export gain stays in the target, so a lane moves only the mixer's
// level and a loudness gain keeps its place.
func (e *Engine) setMasterParam(c cmd.Command, id kernel.ParamID, value float32, off, immediate bool) {
	if c.Track != 0xff || id != kernel.ParamMixMasterLevel || off {
		e.fault(FaultParam)
		return
	}
	e.masterLive = true
	e.masterTarget = MasterGain(float64(value) + e.masterExportDB)
	if immediate {
		e.masterGain = e.masterTarget
	}
}

// stepMasterGain moves the master gain one frame toward its target with the
// smoothing the registry gives the level, the way the track gains move, so a
// step in level makes no click. It does nothing until a level command arrives
// and nothing once the gain has arrived.
func (e *Engine) stepMasterGain() {
	if e.masterLive && e.masterGain != e.masterTarget {
		e.masterGain += float32((e.masterTarget - e.masterGain) * e.masterSmooth)
	}
}

func (e *Engine) captureMasterLevelDefaults(base *sceneParameterState) {
	base.masterGain, base.masterTarget = e.masterGain, e.masterTarget
}

func (e *Engine) restoreMasterLevelDefaults(base *sceneParameterState) {
	e.masterGain, e.masterTarget = base.masterGain, base.masterTarget
}

// authoredMasterValue is the master level a lane returns to, in dB.
func (e *Engine) authoredMasterValue(lane automationLane) (float32, bool) {
	if lane.id != kernel.ParamMixMasterLevel {
		return 0, false
	}
	return e.masterLevelDB, true
}
