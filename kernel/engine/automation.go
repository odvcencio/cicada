package engine

import (
	"math"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
)

// loadAutomation copies a prepared, ordered parameter timeline before rendering.
// Parameter and normalized macro targets share one clock and one queue.
func (e *Engine) loadAutomation(cfg *Config) error {
	if len(cfg.Automation) > maxAutomationControls {
		return engineError(automationLimitMessage)
	}
	for i, c := range cfg.Automation {
		if modulationEnabled && c.Op == cmd.OpSetMacro {
			if c.Arg1 != 0 || i > 0 && c.Tick < cfg.Automation[i-1].Tick || c.Validate(uint8(cfg.Tracks)) != nil {
				return engineError("invalid macro automation")
			}
			continue
		}
		if int(c.Index) >= len(kernel.Params) || !kernel.Params[c.Index].Automatable || c.Op != cmd.OpSetParam || c.Tick < 0 || i > 0 && c.Tick < cfg.Automation[i-1].Tick || int(c.Track) >= cfg.Tracks && c.Track != 0xff && !(groupBusesEnabled && e.validBusAutomation(cfg, c)) || c.Validate(uint8(cfg.Tracks)) != nil {
			return engineError("invalid automation timeline")
		}
		if ampControlsEnabled && c.Index >= uint16(kernel.ParamAmpDrive) && c.Index <= uint16(kernel.ParamAmpOutput) {
			if int(c.Track) >= cfg.Tracks {
				return engineError("amp automation requires a track")
			}
			count := 0
			for _, stage := range cfg.Track[c.Track].InsertChain {
				if stage.Kind == TrackEffectAmpCab {
					count++
				}
			}
			if count != 1 {
				return engineError("amp automation requires exactly one amp insert")
			}
		}
		if chorusEnabled && c.Index >= uint16(kernel.ParamChorusRate) && c.Index <= uint16(kernel.ParamChorusMix) {
			if int(c.Track) >= cfg.Tracks || !ChorusControlFits(&cfg.Track[c.Track]) {
				return engineError("chorus automation requires exactly one chorus insert")
			}
		}
		if serialChainLiveEnabled && c.Index >= uint16(kernel.ParamTrackEqFrequency) && c.Index <= uint16(kernel.ParamTrackEqGain) {
			if int(c.Track) >= cfg.Tracks || !EqControlFits(&cfg.Track[c.Track]) {
				return engineError("eq automation requires exactly one eq insert")
			}
		}
		if serialChainLiveEnabled && c.Index >= uint16(kernel.ParamTrackDriveGain) && c.Index <= uint16(kernel.ParamTrackDriveMix) {
			if int(c.Track) >= cfg.Tracks || !DriveControlFits(&cfg.Track[c.Track]) {
				return engineError("drive automation requires exactly one drive insert")
			}
		}
		if insertParamsEnabled {
			v := math.Float32frombits(c.Arg0)
			if err := insertControlError(cfg, c.Track, kernel.ParamID(c.Index), v, v, "automation"); err != nil {
				return err
			}
		}
		if keysEnabled && isKeysControl(kernel.ParamID(c.Index)) && (c.Track == 0xff || !KeysControlFits(&cfg.Track[c.Track], kernel.ParamID(c.Index))) {
			return engineError("keyboard automation needs a keyboard track of its family")
		}
	}
	e.automation = append([]cmd.Command(nil), cfg.Automation...)
	e.automationLanes = e.automationLanes[:0]
	for _, c := range e.automation {
		if modulationEnabled && c.Op == cmd.OpSetMacro {
			continue
		}
		known := false
		for _, lane := range e.automationLanes {
			known = known || lane.track == c.Track && lane.id == kernel.ParamID(c.Index)
		}
		if !known {
			e.automationLanes = append(e.automationLanes, automationLane{c.Track, kernel.ParamID(c.Index)})
		}
	}
	e.automationTick = -1
	e.automationCycle = e.scheduleDuration
	return nil
}

// advanceAutomation consumes immutable controls at their musical tick. Values
// use the same smoothing path as live controls in native and WASM rendering.
func (e *Engine) advanceAutomation() {
	if len(e.automation) == 0 {
		return
	}
	tick := e.transport.Tick()
	if e.loopSong && e.automationCycle > 0 {
		tick %= e.automationCycle
	}
	if tick == e.automationTick {
		return
	}
	// A seek, a play, a loop wrap or a replay after the song ended rewinds the
	// timeline: values the lanes would hold at this tick are rebuilt at once. The
	// first play from tick 0 is the one case that keeps the normal smoothing.
	snap := false
	if e.automationTick < 0 {
		snap = tick > 0 || e.automationIndex > 0
		e.automationIndex = 0
	} else if tick < e.automationTick {
		snap = true
		e.automationIndex = 0
	}
	for e.automationIndex < len(e.automation) && e.automation[e.automationIndex].Tick <= tick {
		c := e.automation[e.automationIndex]
		if modulationEnabled && c.Op == cmd.OpSetMacro {
			// Curves already describe the movement. Reapplying live
			// smoothing at every grid point would never reach the endpoint.
			if !automationOverrideEnabled || !e.macroHeld(c.Index, math.Float32frombits(c.Arg0)) {
				e.setMacroPosition(c.Index, math.Float32frombits(c.Arg0))
			}
			e.automationIndex++
			continue
		}
		if automationOverrideEnabled && e.hasAutomationOverrides() {
			// No field access here: the TinyGo state is empty, and its
			// no-op filter dead-code-eliminates this whole branch.
			if filtered, apply := e.filterAutomationValue(c.Track, kernel.ParamID(c.Index), math.Float32frombits(c.Arg0)); !apply {
				e.automationIndex++
				continue
			} else {
				c.Arg0 = math.Float32bits(filtered)
			}
		}
		if snap {
			e.setParamImmediate(c)
		} else {
			e.setParam(c)
		}
		e.automationIndex++
	}
	e.automationTick = tick
}
