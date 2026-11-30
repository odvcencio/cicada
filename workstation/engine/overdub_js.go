//go:build js && wasm

package main

import (
	"time"

	"m31labs.dev/cicada/workstation/control"
)

type liveOverdub struct {
	loop    control.NoteLoop
	name    string
	kind    string
	track   string
	cycle   uint64
	started bool
}

func (u *liveUI) overdubReady() bool {
	rangeView := u.playhead.Range
	return workspaceAttr(u.query("[data-live-control=overdub]"), "data-record-unavailable") != "true" &&
		u.playing && u.playhead.Tempo > 0 && u.playhead.ClockFresh(time.Since(u.sampled), 250*time.Millisecond) &&
		rangeView != nil && rangeView.Loop && rangeView.Mode != "solo" && rangeView.Kind != "pattern" &&
		(u.props.OverdubPlacement == "" || rangeView.Kind == "placement" && rangeView.Name == u.props.OverdubPlacement && u.props.Preview == "") &&
		rangeView.Start%240 == 0 && rangeView.End-rangeView.Start >= 30 &&
		u.selected("[data-live-acid]") != "" && !u.recording && len(u.takes) == 0
}

func (u *liveUI) armClipOverdub() {
	if u.armDeadline.IsZero() {
		return
	}
	if u.overdubReady() {
		u.armDeadline = time.Time{}
		u.armOverdub()
	} else if time.Now().After(u.armDeadline) {
		u.armDeadline = time.Time{}
		u.status.Set("The clip loop did not start. Return to Clip and try again.")
	}
}

func (u *liveUI) armOverdub() {
	if !u.overdubReady() {
		u.status.Set("Start a song loop and choose a pitched track before arming a pass.")
		return
	}
	view := u.playhead.Range
	u.beginNoteTake()
	u.overdub = &liveOverdub{
		loop: control.NoteLoop{Start: view.Start, End: view.End}, name: view.Name, kind: view.Kind,
		track: u.selected("[data-live-acid]"), cycle: view.Cycles + 1,
	}
	u.syncControls()
	u.status.Set("Get ready. Recording starts when the loop restarts.")
}

func (u *liveUI) overdubWithin() bool {
	take := u.overdub
	elapsed := time.Since(u.sampled)
	view := u.playhead.Range
	return take == nil || view != nil && view.Cycles == take.cycle &&
		u.playhead.ClockFresh(elapsed, 250*time.Millisecond) && u.playhead.LoopCycle(elapsed) == take.cycle
}

func (u *liveUI) advanceOverdub() {
	take := u.overdub
	if take == nil || !u.recording {
		return
	}
	view := u.playhead.Range
	if !u.playing || view == nil || !view.Loop || view.Start != take.loop.Start || view.End != take.loop.End || view.Name != take.name || view.Kind != take.kind {
		u.closeNotes()
		u.recording = false
		u.status.Set("Loop playback changed. The recorded pass is available to review.")
		return
	}
	// The published render frame can straddle the wrap while the range
	// counter already reflects it. The counter owns pass transitions.
	cycle := view.Cycles
	if cycle+1 < take.cycle || take.started && cycle < take.cycle {
		u.closeNotes()
		u.recording = false
		u.status.Set("The loop restarted early. The recorded pass is available to review.")
		return
	}
	if cycle > take.cycle {
		u.closeNotes()
		u.recording = false
		if len(u.takes) == 0 {
			u.overdub = nil
			u.status.Set("This loop pass captured no notes. Arm another pass when ready.")
		} else if u.props.OverdubPlacement != "" {
			u.finishNotes()
		} else {
			u.status.Set("Loop pass complete. Finish note take to review it.")
		}
	} else if cycle == take.cycle && !take.started {
		take.started = true
		if len(u.takes) == 0 {
			u.status.Set("Recording this loop pass.")
		}
	}
}

func (u *liveUI) takeReleaseTime(at control.NoteTime) control.NoteTime {
	if take := u.overdub; take != nil {
		if u.playhead.LoopCycle(time.Since(u.sampled)) > take.cycle {
			at = control.NoteTime{Tick: take.loop.End}
		}
		at.Tick = min(at.Tick, take.loop.End)
	}
	return at
}
