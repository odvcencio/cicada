//go:build !tinygo

package engine

import (
	"math"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
)

// automationOverrideEnabled gates every override call site so a TinyGo
// build (which compiles automation_override_disabled.go instead) pays
// zero bytes for this feature.
const automationOverrideEnabled = true

const maxAutomationOverrides = 32

type automationOverrideMode uint8

const (
	automationOverrideNone automationOverrideMode = iota
	automationOverrideTouch
	automationOverrideTrim
	automationOverrideGlide
)

// automationOverrideSlot is one fixed-size, zero-allocation override lane.
// value is the live value for Touch and the additive delta for Trim.
// lastAutoVal is the most recent (suppressed or offset) automation value,
// recorded even while Touch/Glide suppress it, so a release can return to
// or glide toward what the timeline currently holds.
type automationOverrideSlot struct {
	active         bool
	track          uint8
	id             kernel.ParamID
	mode           automationOverrideMode
	value          float32
	lastAutoVal    float32
	hasLastAutoVal bool
	glideStart     float32
	glideFrame     int
	glideTotal     int
}

type automationOverrideState struct {
	heldMacros      uint16
	macroLaneValues [16]float32
	macroLaneActive uint16
	overrides       [maxAutomationOverrides]automationOverrideSlot
	overrideCount   int
	glidingCount    int
}

// clampAutomationParam bounds v to the registry row for id. The -Inf
// (`Off`) sentinel on a switchable parameter passes through unchanged;
// any other non-finite value resolves to the nearest bound (or the
// default for NaN) so a clamped value can never fault setParamMode.
// Toggle and whole-number rows snap to a value their validator accepts.
func clampAutomationParam(id kernel.ParamID, v float32) float32 {
	spec, ok := kernel.Param(id)
	if !ok {
		return v
	}
	if kernel.ParamValueOff(spec, v) {
		return v
	}
	if v != v { // NaN
		v = spec.Default
	} else if v < spec.Min {
		v = spec.Min
	} else if v > spec.Max {
		v = spec.Max
	}
	if spec.Curve == "toggle" {
		if v < 0.5 {
			nv := float32(0)
			if nv < spec.Min {
				nv = spec.Min
			}
			return nv
		}
		nv := float32(1)
		if nv > spec.Max {
			nv = spec.Max
		}
		return nv
	}
	if kernel.IsInteger(id) {
		v = float32(int32(v + 0.5))
		if v < spec.Min {
			v = spec.Min
		} else if v > spec.Max {
			v = spec.Max
		}
	}
	return v
}

func (e *Engine) hasAutomationOverrides() bool { return e.overrideCount > 0 }

func (e *Engine) hasAutomationGlides() bool { return e.glidingCount > 0 }

func (e *Engine) findAutomationOverride(track uint8, id kernel.ParamID) *automationOverrideSlot {
	for i := range e.overrides {
		s := &e.overrides[i]
		if s.active && s.track == track && s.id == id {
			return s
		}
	}
	return nil
}

// automationOverrideSlotFor returns the existing slot for (track, id) or
// claims a free one, keeping overrideCount accurate. It returns nil when
// the table is full.
func (e *Engine) automationOverrideSlotFor(track uint8, id kernel.ParamID) *automationOverrideSlot {
	if s := e.findAutomationOverride(track, id); s != nil {
		return s
	}
	for i := range e.overrides {
		s := &e.overrides[i]
		if !s.active {
			*s = automationOverrideSlot{track: track, id: id}
			for j := min(e.automationIndex, len(e.automation)) - 1; j >= 0; j-- {
				c := e.automation[j]
				if c.Op == cmd.OpSetParam && c.Track == track && kernel.ParamID(c.Index) == id {
					s.lastAutoVal = math.Float32frombits(c.Arg0)
					s.hasLastAutoVal = true
					break
				}
			}
			e.overrideCount++
			return s
		}
	}
	return nil
}

// automationOverrideUsable reports whether setParam will not fault for
// (track, id): a known row, and an in-range track for track-scoped rows.
func (e *Engine) automationOverrideUsable(track uint8, id kernel.ParamID) bool {
	spec, ok := kernel.Param(id)
	if !ok {
		return false
	}
	if spec.Scope == "track" && int(track) >= e.tracks {
		return false
	}
	return true
}

func (e *Engine) setAutomationOverrideParam(track uint8, id kernel.ParamID, value float32) {
	e.setParam(cmd.Command{Op: cmd.OpSetParam, Track: track, Index: uint16(id), Arg0: math.Float32bits(value)})
}

// SetAutomationTouch pins (track, id) to value: upcoming automation for
// the lane is suppressed (but recorded) until the override is released.
// It must be called on the engine's render thread (the host Player
// forwards requests there).
func (e *Engine) SetAutomationTouch(track uint8, id kernel.ParamID, value float32) {
	if !e.automationOverrideUsable(track, id) {
		return
	}
	slot := e.automationOverrideSlotFor(track, id)
	if slot == nil {
		return
	}
	if slot.active && slot.mode == automationOverrideGlide {
		e.glidingCount--
	}
	slot.active = true
	slot.mode = automationOverrideTouch
	slot.value = clampAutomationParam(id, value)
	slot.glideStart, slot.glideFrame, slot.glideTotal = 0, 0, 0
	e.setAutomationOverrideParam(track, id, slot.value)
}

// SetAutomationTrim offsets (track, id) by delta from the automation
// value: each automation point applies as clamp(autoVal+delta). If an
// automation value has already been seen, the offset applies at once.
func (e *Engine) SetAutomationTrim(track uint8, id kernel.ParamID, delta float32) {
	if !e.automationOverrideUsable(track, id) {
		return
	}
	slot := e.automationOverrideSlotFor(track, id)
	if slot == nil {
		return
	}
	if slot.active && slot.mode == automationOverrideGlide {
		e.glidingCount--
	}
	slot.active = true
	slot.mode = automationOverrideTrim
	slot.value = delta
	slot.glideStart, slot.glideFrame, slot.glideTotal = 0, 0, 0
	if slot.hasLastAutoVal {
		e.setAutomationOverrideParam(track, id, clampAutomationParam(id, slot.lastAutoVal+delta))
	}
}

// ReleaseAutomationOverride ends the override for (track, id). With
// glideFrames > 0 and a recorded automation value it glides from the
// live (Touch) or offset (Trim) value back to the automation value over
// glideFrames render frames; otherwise it frees the slot at once and,
// if an automation value was recorded, reapplies it immediately.
func (e *Engine) ReleaseAutomationOverride(track uint8, id kernel.ParamID, glideFrames int) {
	slot := e.findAutomationOverride(track, id)
	if slot == nil {
		return
	}
	if glideFrames > 0 && slot.hasLastAutoVal {
		var start float32
		if slot.mode == automationOverrideTrim {
			start = clampAutomationParam(id, slot.lastAutoVal+slot.value)
		} else {
			// Touch (and a re-release of a Glide, whose value still
			// holds the Touch value): start from the live value.
			start = clampAutomationParam(id, slot.value)
		}
		if slot.mode != automationOverrideGlide {
			e.glidingCount++
		}
		slot.mode = automationOverrideGlide
		slot.glideStart = start
		slot.glideFrame = 0
		slot.glideTotal = glideFrames
		return
	}
	wasGliding := slot.mode == automationOverrideGlide
	lastAutoVal, hasLast := slot.lastAutoVal, slot.hasLastAutoVal
	*slot = automationOverrideSlot{}
	e.overrideCount--
	if wasGliding {
		e.glidingCount--
	}
	if hasLast {
		e.setAutomationOverrideParam(track, id, clampAutomationParam(id, lastAutoVal))
	}
}

// ClearAutomationOverrides drops every override at once. The next
// automation point for each lane applies normally again.
func (e *Engine) ClearAutomationOverrides() {
	e.overrides = [maxAutomationOverrides]automationOverrideSlot{}
	e.overrideCount = 0
	e.glidingCount = 0
}

func (e *Engine) clearAutomationOverrides() { e.ClearAutomationOverrides() }

// filterAutomationValue records the incoming automation value for its
// lane and decides what (if anything) the timeline applies this step.
// Touch and Glide suppress the timeline value; Trim applies it offset.
func (e *Engine) filterAutomationValue(track uint8, id kernel.ParamID, autoVal float32) (float32, bool) {
	slot := e.findAutomationOverride(track, id)
	if slot == nil {
		return autoVal, true
	}
	slot.lastAutoVal = autoVal
	slot.hasLastAutoVal = true
	switch slot.mode {
	case automationOverrideTrim:
		return clampAutomationParam(id, autoVal+slot.value), true
	case automationOverrideTouch, automationOverrideGlide:
		return 0, false
	default:
		return autoVal, true
	}
}

// stepAutomationOverrideGlides advances every gliding release by one
// render frame. Each step interpolates from glideStart toward the most
// recent automation value; the final step lands exactly on it and frees
// the slot.
func (e *Engine) stepAutomationOverrideGlides() {
	for i := range e.overrides {
		slot := &e.overrides[i]
		if !slot.active || slot.mode != automationOverrideGlide {
			continue
		}
		slot.glideFrame++
		if slot.glideTotal <= 0 || slot.glideFrame >= slot.glideTotal {
			target := clampAutomationParam(slot.id, slot.lastAutoVal)
			track, id := slot.track, slot.id
			*slot = automationOverrideSlot{}
			e.overrideCount--
			e.glidingCount--
			e.setAutomationOverrideParam(track, id, target)
			continue
		}
		t := float32(slot.glideFrame) / float32(slot.glideTotal)
		span := slot.lastAutoVal - slot.glideStart
		value := slot.glideStart + float32(span*t)
		e.setAutomationOverrideParam(slot.track, slot.id, clampAutomationParam(slot.id, value))
	}
}

func (e *Engine) macroHeld(id uint16, value float32) bool {
	e.macroLaneValues[id] = value
	e.macroLaneActive |= 1 << id
	return e.heldMacros&(1<<id) != 0
}

// HoldMacroAutomation takes over the lane during a write pass. Called on
// the render thread only. Releasing replays its latest scheduled target.
func (e *Engine) HoldMacroAutomation(mask uint16) {
	released := e.heldMacros &^ mask
	e.heldMacros = mask
	for i := uint16(0); released != 0 && i < 16; i++ {
		if released&(1<<i) != 0 && e.macroLaneActive&(1<<i) != 0 {
			e.setMacroPosition(i, e.macroLaneValues[i])
		}
	}
}
