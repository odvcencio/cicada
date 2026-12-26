//go:build js && wasm

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"syscall/js"
	"time"
)

type recordedCurve struct {
	ID, Path string
	Active   bool
	Monitor  bool
	Mode     string `json:"mode"`
	Touched  bool   `json:"touched"`
	Invalid  bool
	Prepared bool
	Points   []curveEditorPoint
	// Recovery is "" for a live or valid retained pass, or "invalid" /
	// "inaccessible" when the on-disk recovery draft is damaged and has
	// been preserved untouched pending archive or discard.
	State         string `json:"state"`
	Recovery      string `json:"recovery"`
	RecoveryError string `json:"recoveryError"`
	RecoveryPath  string `json:"recoveryPath"`
}

func (r *recordedCurve) damaged() bool {
	return r != nil && (r.Recovery == "invalid" || r.Recovery == "inaccessible")
}

type curveRecordingUI struct {
	errorMessage         string
	editor               *curveEditor
	ctx                  context.Context
	form, slider, status js.Value
	take                 *recordedCurve
	pending              *float64
	touchValue           float64
	touchJobs            chan touchJob
	saving               bool
	awaitingRefresh      bool
	refreshUncertain     bool
	jobs                 chan string
}

type touchJob struct {
	command string
	value   float64
}

// A structured validation/conflict response is a rejection candidate. A
// timeout, lost response or server failure can arrive after a commit.
type automationActionRejected struct{ message string }

func (e *automationActionRejected) Error() string { return e.message }

// A successful Keep changes the score before the shell's refreshed forms
// arrive. The recording reason keeps Undo and Redo from submitting the prior
// revision in that gap (history_lock.go owns the buttons' state).
func (r *curveRecordingUI) lockHistory() {
	history.Set(historyRecording, true)
	applyHistoryLock()
}

func (r *curveRecordingUI) unlockHistory() {
	history.Set(historyRecording, false)
	applyHistoryLock()
}

func bindAutomationRecording(u *curveEditor) func() {
	ctx, cancel := context.WithCancel(context.Background())
	r := &curveRecordingUI{editor: u, ctx: ctx, form: u.root.Call("querySelector", ".automation-recording"), jobs: make(chan string, 8), touchJobs: make(chan touchJob, 8)}
	if !workspacePresent(r.form) {
		cancel()
		return func() {}
	}
	r.slider = r.form.Call("querySelector", "[data-automation-record-value]")
	r.status = r.form.Call("querySelector", "[data-automation-record-status]")
	u.listen(r.form, "click", func(e js.Value) {
		button := e.Get("target").Call("closest", "[data-automation-record-command]")
		if !workspacePresent(button) || r.saving {
			return
		}
		command := workspaceAttr(button, "data-automation-record-command")
		if command == "start" && hasUnsavedWork() {
			r.status.Set("textContent", "Save or discard your pending edits before recording automation.")
			return
		}
		if monitor := workspaceField(r.form, "monitor"); command == "start" && workspacePresent(monitor) && monitor.Get("checked").Bool() {
			command = "prepare"
		}
		r.errorMessage = ""
		r.saving = true
		if command == "keep" {
			r.lockHistory()
		}
		r.draw()
		select {
		case r.jobs <- command:
		default:
			r.saving = false
			r.unlockHistory()
		}
	})
	if monitor := workspaceField(r.form, "monitor"); workspacePresent(monitor) {
		u.listen(monitor, "change", func(js.Value) { r.draw() })
	}
	u.listen(r.slider, "pointerdown", func(js.Value) {
		if r.take == nil || !r.take.Active {
			return
		}
		mode := workspaceFieldValue(r.form, "mode")
		if mode != "touch" && mode != "latch" && mode != "trim" {
			return
		}
		value, err := strconv.ParseFloat(r.slider.Get("value").String(), 64)
		if err != nil {
			return
		}
		r.touchValue = value
		select {
		case r.touchJobs <- touchJob{command: "touch-start", value: value}:
		default:
		}
	})
	endTouch := func(js.Value) {
		if r.take == nil || !r.take.Active {
			return
		}
		mode := workspaceFieldValue(r.form, "mode")
		if mode != "touch" && mode != "latch" && mode != "trim" {
			return
		}
		select {
		case r.touchJobs <- touchJob{command: "touch-end", value: r.touchValue}:
		default:
		}
	}
	u.listen(r.slider, "pointerup", endTouch)
	u.listen(r.slider, "pointercancel", endTouch)
	u.listen(r.slider, "input", func(js.Value) {
		if r.saving || r.take == nil || !r.take.Active || r.take.Path != u.props.Path {
			return
		}
		value, err := strconv.ParseFloat(r.slider.Get("value").String(), 64)
		if err != nil {
			return
		}
		r.pending = &value
		r.slider.Call("setAttribute", "aria-valuetext", fmt.Sprintf("%g%s", value, u.props.Unit))
		r.form.Call("querySelector", "[data-automation-record-readout]").Set("textContent", fmt.Sprintf("%.3g%s", value, u.props.Unit))
	})
	release := holdUnsavedWork(fmt.Sprintf("automation-record:%p", r), func() bool { return ctx.Err() == nil && r.take != nil })
	go r.run()
	return func() { cancel(); release() }
}

func (r *curveRecordingUI) post(command string, number float64) error {
	version := engineVersion(r.form, confirmedWorkspaceVersion.Get())
	gen := version.Generation
	if gen == "" {
		gen = "0"
	}
	values := map[string]string{"csrf_token": workspaceFieldValue(r.form, "csrf_token"), "revision": version.Revision, "source_revision": version.SourceRevision, "generation": gen, "command": command, "path": r.editor.props.Path, "number": strconv.FormatFloat(number, 'g', -1, 64)}
	mode := workspaceFieldValue(r.form, "mode")
	if mode == "" {
		mode = "write"
	}
	values["mode"] = mode
	if r.take != nil {
		values["takeId"] = r.take.ID
	}
	if workspaceField(r.form, "replace").Get("checked").Bool() {
		values["replace"] = "on"
	}
	if monitor := workspaceField(r.form, "monitor"); command == "prepare" && workspacePresent(monitor) && monitor.Get("checked").Bool() {
		values["monitor"] = "on"
	}
	data, _ := json.Marshal(values)
	response, err := nativeRequest{Method: methodPost, Path: "/__actions/automation-record", Body: data, Timeout: 30 * time.Second, Limit: 64 << 10, Headers: map[string]string{
		"Content-Type": "application/json", "Accept": "application/json", "X-CSRF-Token": values["csrf_token"],
	}}.do(r.ctx)
	if err != nil {
		return err
	}
	var result struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	}
	if err = decodeLimited(response.Body, 64<<10, &result); err != nil {
		return err
	}
	if !result.OK || response.Status >= 400 {
		if result.Message == "" {
			result.Message = "Automation action failed"
		}
		if response.Status == statusBadRequest || response.Status == statusConflict || response.Status == statusUnprocessableEntity {
			return &automationActionRejected{message: result.Message}
		}
		return fmt.Errorf("%s", result.Message)
	}
	return nil
}

func (r *curveRecordingUI) refresh() {
	var state struct {
		Recording *recordedCurve `json:"recording"`
	}
	if readNativeProjection(r.ctx, "/api/automation/recording", &state) && r.ctx.Err() == nil {
		// Seed once from the authoritative grid-aligned start of a new pass.
		// Never overwrite a movement while later polling updates arrive.
		previousID := ""
		if r.take != nil {
			previousID = r.take.ID
		}
		if state.Recording != nil {
			value, seed := recordingSeed(previousID, state.Recording.ID, state.Recording.Path, r.editor.props.Path, state.Recording.Active, r.pending != nil, state.Recording.Points)
			if seed {
				r.slider.Set("value", strconv.FormatFloat(value, 'f', -1, 64))
				r.slider.Call("setAttribute", "aria-valuetext", fmt.Sprintf("%g%s", value, r.editor.props.Unit))
				r.form.Call("querySelector", "[data-automation-record-readout]").Set("textContent", fmt.Sprintf("%.3g%s", value, r.editor.props.Unit))
			}
		}
		r.take = state.Recording
	}
	r.draw()
}

func (r *curveRecordingUI) run() {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	r.refresh()
	poll := time.Now()
	for {
		select {
		case <-r.ctx.Done():
			return
		case tj := <-r.touchJobs:
			if err := r.post(tj.command, tj.value); err != nil && r.ctx.Err() == nil {
				r.errorMessage = err.Error()
				r.draw()
			}
		case command := <-r.jobs:
			keepVersion := engineVersion(r.form, confirmedWorkspaceVersion.Get())
			keepID := ""
			if command == "keep" && r.take != nil {
				keepID = r.take.ID
			}
			if command == "keep" && r.pending != nil {
				v := *r.pending
				r.pending = nil
				if err := r.post("value", v); err != nil {
					r.saving = false
					r.unlockHistory()
					r.errorMessage = err.Error()
					r.draw()
					continue
				}
			}
			err := r.post(command, 0)
			if r.ctx.Err() != nil {
				return
			}
			r.saving = false
			r.refresh()
			if err != nil {
				var rejected *automationActionRejected
				var state struct {
					Revision string `json:"revision"`
				}
				var retained struct {
					Recording *recordedCurve `json:"recording"`
				}
				verified := command == "keep" && keepVersion.Revision != "" && keepID != "" && readNativeProjection(r.ctx, "/api/state", &state) && state.Revision == keepVersion.Revision && readNativeProjection(r.ctx, "/api/automation/recording", &retained) && retained.Recording != nil && retained.Recording.ID == keepID
				unchanged := verified && errors.As(err, &rejected)
				if command != "keep" || unchanged {
					r.unlockHistory()
				} else {
					r.awaitingRefresh = true
					r.refreshUncertain = true
				}
				r.errorMessage = err.Error()
				r.draw()
			} else if command == "keep" {
				r.awaitingRefresh = true
				// Release the recording reason once the refreshed history forms carry a
				// revision other than the one the Keep started from. (After an
				// uncertain Keep it stays held, as the message says, until a reload.)
				var remove func()
				remove = workspaceUpdated.add(func() {
					form := js.Global().Get("document").Call("querySelector", "#undo-form input[name=revision]")
					if workspacePresent(form) && workspaceString(form, "value") != keepVersion.Revision {
						// The editor can survive the workspace patch. Re-arm its
						// controls only once the successful Keep has reached the form.
						r.awaitingRefresh = false
						r.unlockHistory()
						r.draw()
						remove()
					}
				})
				r.draw()
				workspaceRefreshRequested.Update(func(n uint64) uint64 { return n + 1 })
			}
		case <-ticker.C:
			if r.pending != nil && !r.saving {
				v := *r.pending
				r.pending = nil
				if err := r.post("value", v); err != nil {
					if r.ctx.Err() != nil {
						return
					}
					r.refresh()
					r.errorMessage = err.Error()
					r.draw()
				}
			}
			if time.Since(poll) > 500*time.Millisecond {
				r.refresh()
				poll = time.Now()
			}
		}
	}
}

func (r *curveRecordingUI) draw() {
	if r.ctx.Err() != nil || !r.form.Get("isConnected").Bool() {
		return
	}
	active := r.take != nil && r.take.Active && r.take.Path == r.editor.props.Path
	r.slider.Set("disabled", !active || r.saving)
	if modeField := r.form.Call("querySelector", "[data-automation-record-mode]"); workspacePresent(modeField) {
		modeField.Set("disabled", r.take != nil || r.saving)
	}
	if monitor := workspaceField(r.form, "monitor"); workspacePresent(monitor) {
		monitor.Set("disabled", r.saving || r.take != nil)
		if r.take != nil {
			monitor.Set("checked", r.take.Monitor)
		}
	}
	capture := nativeCapture.Get()
	captureActive := capture.Ready && !capture.Error && capture.State.Active != ""
	monitor := workspaceField(r.form, "monitor")
	prepare := workspacePresent(monitor) && monitor.Get("checked").Bool()
	damaged := r.take.damaged()
	for _, command := range []string{"start", "keep", "discard", "archive-recovery"} {
		button := r.form.Call("querySelector", "[data-automation-record-command="+command+"]")
		if !workspacePresent(button) {
			continue
		}
		disabled := r.saving || r.awaitingRefresh
		switch command {
		case "start":
			disabled = disabled || r.take != nil || prepare && captureActive
		case "keep":
			disabled = disabled || r.take == nil || captureActive || r.take.Invalid || r.take.Prepared || damaged
		case "discard":
			disabled = disabled || r.take == nil
		case "archive-recovery":
			disabled = disabled || !damaged
		}
		if button.Get("disabled").Bool() != disabled {
			button.Set("disabled", disabled)
		}
		if command == "start" {
			label := "Record movements"
			if monitor := workspaceField(r.form, "monitor"); workspacePresent(monitor) && monitor.Get("checked").Bool() {
				label = "Prepare linked recording"
			}
			syncLabel(button, label)
		}
		if command == "discard" {
			label := "Discard pass"
			if damaged {
				label = "Discard damaged draft"
			} else if r.take != nil && r.take.Prepared {
				label = "Cancel preparation"
			}
			syncLabel(button, label)
		}
	}
	message := "Ready. Start playback, then record a movement."
	if r.take == nil && prepare {
		message = "Prepare before arming or recording the destination audio track."
		if captureActive {
			message = "Finish the current take before preparing linked recording."
		}
	}
	if r.take != nil {
		mode := "Retained pass"
		if r.take.Active {
			mode = "Recording"
		}
		message = fmt.Sprintf("%s · %s · %d points. Keep or discard this pass.", mode, r.take.Path, len(r.take.Points))
		if r.take.Monitor {
			message += " Live input amp linked for this pass."
		}
		if captureActive {
			message += " Stop and save the audio take before keeping the curve."
		}
		if r.take.Invalid {
			message = "This linked pass was interrupted and cannot be kept. Discard the pass; the audio take remains separate."
		}
		if r.take.Prepared {
			message = "Linked recording prepared. Use Record take in Session on the destination track; movements begin with recording."
		}
		if damaged {
			where := r.take.RecoveryPath
			if where == "" {
				where = "automation-take.json"
			}
			message = fmt.Sprintf("Automation recovery draft is %s at %s: %s Archive or discard it before recording a new pass; its bytes have not been overwritten.", r.take.Recovery, where, r.take.RecoveryError)
		}
	}
	if r.saving {
		message = "Saving automation…"
	}
	if r.errorMessage != "" {
		message = r.errorMessage
	}
	if r.awaitingRefresh {
		message = "Curve kept. Waiting for refreshed controls. If they do not update, save or copy any unsaved edits and reload Studio."
		if r.refreshUncertain {
			message = "Could not confirm whether the curve was kept. Save or copy any unsaved edits and reload Studio before using Undo or Redo."
		}
	}
	state := "idle"
	if r.take != nil {
		state = "pending"
		if r.take.Active {
			state = "recording"
		}
		if r.take.Prepared {
			state = "prepared"
		}
		if damaged {
			state = "damaged"
		}
	}
	if r.saving {
		state = "saving"
	}
	r.form.Call("setAttribute", "data-automation-record-state", state)
	if r.status.Get("textContent").String() != message {
		r.status.Set("textContent", message)
	}
	graph := r.editor.root.Call("querySelector", "[data-automation-curve]")
	line := graph.Call("querySelector", "[data-automation-record-line]")
	if !workspacePresent(line) {
		line = js.Global().Get("document").Call("createElementNS", "http://www.w3.org/2000/svg", "path")
		line.Call("setAttribute", "data-automation-record-line", "")
		line.Call("setAttribute", "stroke", "#e6ad64")
		line.Call("setAttribute", "stroke-width", "3")
		line.Call("setAttribute", "fill", "none")
		graph.Call("appendChild", line)
	}
	var path strings.Builder
	if r.take != nil && r.take.Path == r.editor.props.Path {
		for i, p := range r.take.Points {
			op := "L"
			if i == 0 {
				op = "M"
			}
			fmt.Fprintf(&path, "%s%.3f %.3f", op, r.editor.x(p.Tick), r.editor.y(p.Value))
		}
	}
	line.Call("setAttribute", "d", path.String())
}
