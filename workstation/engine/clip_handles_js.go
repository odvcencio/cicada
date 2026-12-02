//go:build js && wasm

package main

import (
	"fmt"
	"math"
	"strconv"
	"syscall/js"
)

type clipHandleDrag struct {
	block, handle    js.Value
	mode             string
	pointer          int
	startX, startY   float64
	width, height    float64
	top              float64
	regionFrames     int64
	placementFrames  int64
	rateHz           int
	audibleEndRatio  float64
	fadeIn, fadeOut  int64
	gainDB           float64
	nextFadeIn       int64
	nextFadeOut      int64
	nextGainDB       float64
	moved            bool
}

func jsClampUnit(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return max(0.0, min(1.0, v))
}

func jsClampRange(v, lo, hi float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return lo
	}
	return max(lo, min(hi, v))
}

func jsClipGainYRatio(db float64) float64 {
	clamped := jsClampRange(db, -60, 24)
	return 0.08 + 0.84*(24.0-clamped)/84.0
}

func jsClipGainDBFromYRatio(y float64) float64 {
	clamped := jsClampRange(y, 0.08, 0.92)
	db := 24.0 - ((clamped-0.08)/0.84)*84.0
	if math.Abs(db) <= 0.4 {
		return 0
	}
	return jsClampRange(math.Round(db*10)/10, -60, 24)
}

func jsClipFadePaths(fadeInRatio, fadeOutStartRatio, fadeOutEndRatio, gainYRatio float64) (curve, inShade, outShade string) {
	inX := jsClampRange(fadeInRatio*1000, 0, 1000)
	outStartX := jsClampRange(fadeOutStartRatio*1000, 0, 1000)
	outEndX := jsClampRange(fadeOutEndRatio*1000, outStartX, 1000)
	gainY := jsClampRange(gainYRatio*100, 8, 92)

	if inX > 0.25 {
		ctrlInX := inX * 0.45
		ctrlInY := gainY + (100-gainY)*0.55
		inShade = fmt.Sprintf("M0 0 L%.2f 0 L%.2f %.2f Q%.2f %.2f 0 100 Z", inX, inX, gainY, ctrlInX, ctrlInY)
	}
	if outEndX-outStartX > 0.25 {
		ctrlOutX := outStartX + (outEndX-outStartX)*0.55
		ctrlOutY := gainY + (100-gainY)*0.55
		outShade = fmt.Sprintf("M%.2f 0 L%.2f 0 L%.2f 100 Q%.2f %.2f %.2f %.2f Z", outStartX, outEndX, outEndX, ctrlOutX, ctrlOutY, outStartX, gainY)
	}

	if inX <= outStartX {
		if inX > 0.25 {
			ctrlInX := inX * 0.45
			ctrlInY := gainY + (100-gainY)*0.55
			curve = fmt.Sprintf("M0 100 Q%.2f %.2f %.2f %.2f", ctrlInX, ctrlInY, inX, gainY)
		} else {
			curve = fmt.Sprintf("M0 %.2f", gainY)
		}
		curve += fmt.Sprintf(" L%.2f %.2f", outStartX, gainY)
		if outEndX-outStartX > 0.25 {
			ctrlOutX := outStartX + (outEndX-outStartX)*0.55
			ctrlOutY := gainY + (100-gainY)*0.55
			curve += fmt.Sprintf(" Q%.2f %.2f %.2f 100", ctrlOutX, ctrlOutY, outEndX)
		} else if outEndX < 999.75 {
			curve += fmt.Sprintf(" L%.2f %.2f L%.2f 100", outEndX, gainY, outEndX)
		}
		if outEndX < 999.75 {
			curve += " L1000 100"
		}
		return curve, inShade, outShade
	}

	ctrlInX := inX * 0.45
	ctrlInY := gainY + (100-gainY)*0.55
	ctrlOutX := outStartX + (outEndX-outStartX)*0.55
	ctrlOutY := gainY + (100-gainY)*0.55
	curve = fmt.Sprintf("M0 100 Q%.2f %.2f %.2f %.2f M%.2f %.2f Q%.2f %.2f %.2f 100",
		ctrlInX, ctrlInY, inX, gainY, outStartX, gainY, ctrlOutX, ctrlOutY, outEndX)
	if outEndX < 999.75 {
		curve += " L1000 100"
	}
	return curve, inShade, outShade
}

func renderClipHandlesDOM(block js.Value, placementFrames, rateHz int64, audibleEndRatio float64, fadeIn, fadeOut int64, gainDB float64, tip string) {
	fadeInRatio := jsClampUnit(float64(fadeIn) / float64(max(int64(1), placementFrames)))
	fadeOutSpan := jsClampUnit(float64(fadeOut) / float64(max(int64(1), placementFrames)))
	fadeOutEnd := jsClampUnit(audibleEndRatio)
	fadeOutStart := max(0.0, fadeOutEnd-fadeOutSpan)
	gainYRatio := jsClipGainYRatio(gainDB)
	curvePath, inShade, outShade := jsClipFadePaths(fadeInRatio, fadeOutStart, fadeOutEnd, gainYRatio)

	if curve := block.Call("querySelector", "[data-clip-fade-curve]"); workspacePresent(curve) {
		curve.Call("setAttribute", "d", curvePath)
	}
	if shade := block.Call("querySelector", "[data-clip-fade-in-shade]"); workspacePresent(shade) {
		shade.Call("setAttribute", "d", inShade)
	}
	if shade := block.Call("querySelector", "[data-clip-fade-out-shade]"); workspacePresent(shade) {
		shade.Call("setAttribute", "d", outShade)
	}
	if h := block.Call("querySelector", `[data-clip-handle="fadeIn"]`); workspacePresent(h) {
		h.Get("style").Set("left", fmt.Sprintf("%.3f%%", jsClampRange(fadeInRatio*100, 0, 92)))
		h.Call("setAttribute", "aria-valuenow", strconv.FormatInt(fadeIn, 10))
		if rateHz > 0 {
			h.Call("setAttribute", "aria-valuetext", fmt.Sprintf("%.0f ms", float64(fadeIn)*1000/float64(rateHz)))
		}
	}
	if h := block.Call("querySelector", `[data-clip-handle="fadeOut"]`); workspacePresent(h) {
		h.Get("style").Set("left", fmt.Sprintf("%.3f%%", jsClampRange(fadeOutStart*100, 4, 94)))
		h.Call("setAttribute", "aria-valuenow", strconv.FormatInt(fadeOut, 10))
		if rateHz > 0 {
			h.Call("setAttribute", "aria-valuetext", fmt.Sprintf("%.0f ms", float64(fadeOut)*1000/float64(rateHz)))
		}
	}
	if h := block.Call("querySelector", `[data-clip-handle="gainDB"]`); workspacePresent(h) {
		h.Get("style").Set("top", fmt.Sprintf("%.3f%%", jsClampRange(gainYRatio*100, 8, 92)))
		h.Call("setAttribute", "aria-valuenow", strconv.FormatFloat(gainDB, 'f', 1, 64))
		h.Call("setAttribute", "aria-valuetext", clipGainText(gainDB))
	}
	if tooltip := block.Call("querySelector", "[data-clip-tooltip]"); workspacePresent(tooltip) {
		if tip != "" {
			tooltip.Set("textContent", tip)
			tooltip.Set("hidden", false)
		} else {
			tooltip.Set("hidden", true)
			tooltip.Set("textContent", "")
		}
	}
}

func clipGainText(db float64) string {
	if math.Abs(db) < 0.05 {
		return "0.0 dB"
	}
	return fmt.Sprintf("%+.1f dB", db)
}

func parseClipFloatAttr(node js.Value, name string, fallback float64) float64 {
	raw := workspaceAttr(node, name)
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return fallback
	}
	return v
}

func (u *placementEditorUI) clipHandlePointerDown(event js.Value) bool {
	target := event.Get("target")
	if u.drag != nil || u.clipDrag != nil || !u.owned(target) || target.Get("closest").Type() != js.TypeFunction || event.Get("button").Int() != 0 || event.Get("ctrlKey").Bool() || event.Get("metaKey").Bool() {
		return false
	}
	handle := target.Call("closest", "[data-clip-handle]")
	if !workspacePresent(handle) || workspaceNative(handle) || workspaceEngineOwned(handle) || workspacePresent(handle.Call("closest", "[data-arrange-tool=draw]")) {
		return false
	}
	if u.blocked() {
		workspaceStop(event)
		u.dragClick = true
		return true
	}
	block := handle.Call("closest", "[data-placement-block]")
	regionFrames := placementTicks(block, "data-clip-region-frames")
	placementFrames := placementTicks(block, "data-clip-placement-frames")
	rateHz := int(placementTicks(block, "data-clip-rate-hz"))
	if regionFrames <= 0 || placementFrames <= 0 {
		return false
	}
	if rateHz <= 0 {
		rateHz = 48000
	}
	rect := block.Call("getBoundingClientRect")
	width := rect.Get("width").Float()
	height := rect.Get("height").Float()
	if width <= 0 || height <= 0 {
		return false
	}
	workspaceStop(event)
	u.selectPlacement(block)
	handle.Call("focus", map[string]any{"preventScroll": true})
	mode := workspaceAttr(handle, "data-clip-handle")
	fadeIn := placementTicks(block, "data-clip-fade-in")
	fadeOut := placementTicks(block, "data-clip-fade-out")
	gainDB := parseClipFloatAttr(block, "data-clip-gain-db", 0)
	audibleEnd := parseClipFloatAttr(block, "data-clip-audible-end", 1)

	u.clipDrag = &clipHandleDrag{
		block:           block,
		handle:          handle,
		mode:            mode,
		pointer:         event.Get("pointerId").Int(),
		startX:          event.Get("clientX").Float(),
		startY:          event.Get("clientY").Float(),
		width:           width,
		height:          height,
		top:             rect.Get("top").Float(),
		regionFrames:    regionFrames,
		placementFrames: placementFrames,
		rateHz:          rateHz,
		audibleEndRatio: audibleEnd,
		fadeIn:          fadeIn,
		fadeOut:         fadeOut,
		gainDB:          gainDB,
		nextFadeIn:      fadeIn,
		nextFadeOut:     fadeOut,
		nextGainDB:      gainDB,
	}
	block.Call("setAttribute", "data-clip-handle-dragging", mode)
	block.Call("setPointerCapture", u.clipDrag.pointer)
	return true
}

func (u *placementEditorUI) clipHandlePointerMove(event js.Value) {
	drag := u.clipDrag
	if drag == nil || event.Get("pointerId").Int() != drag.pointer {
		return
	}
	workspaceStop(event)
	cx := event.Get("clientX").Float()
	cy := event.Get("clientY").Float()
	dx := cx - drag.startX
	dy := cy - drag.startY
	if !drag.moved && math.Abs(dx) < 3 && math.Abs(dy) < 3 {
		return
	}
	drag.moved = true

	clipName := workspaceAttr(drag.block, "data-clip-name")
	var tip string
	switch drag.mode {
	case "fadeIn":
		delta := int64(math.Round(dx / drag.width * float64(drag.placementFrames)))
		drag.nextFadeIn = max(int64(0), min(drag.regionFrames, drag.fadeIn+delta))
		tip = fmt.Sprintf("Fade in %.0f ms (%d fr)", float64(drag.nextFadeIn)*1000/float64(drag.rateHz), drag.nextFadeIn)
	case "fadeOut":
		delta := int64(math.Round(-dx / drag.width * float64(drag.placementFrames)))
		drag.nextFadeOut = max(int64(0), min(drag.regionFrames, drag.fadeOut+delta))
		tip = fmt.Sprintf("Fade out %.0f ms (%d fr)", float64(drag.nextFadeOut)*1000/float64(drag.rateHz), drag.nextFadeOut)
	case "gainDB":
		yRatio := (cy - drag.top) / drag.height
		drag.nextGainDB = jsClipGainDBFromYRatio(yRatio)
		tip = "Gain " + clipGainText(drag.nextGainDB)
	}
	renderClipHandlesDOM(drag.block, drag.placementFrames, int64(drag.rateHz), drag.audibleEndRatio, drag.nextFadeIn, drag.nextFadeOut, drag.nextGainDB, tip)
	u.status(clipName + " · " + tip)
}

func (u *placementEditorUI) clearClipHandleDrag() *clipHandleDrag {
	drag := u.clipDrag
	if drag == nil {
		return nil
	}
	u.clipDrag = nil
	drag.block.Call("removeAttribute", "data-clip-handle-dragging")
	if tooltip := drag.block.Call("querySelector", "[data-clip-tooltip]"); workspacePresent(tooltip) {
		tooltip.Set("hidden", true)
		tooltip.Set("textContent", "")
	}
	if drag.block.Call("hasPointerCapture", drag.pointer).Bool() {
		drag.block.Call("releasePointerCapture", drag.pointer)
	}
	return drag
}

func (u *placementEditorUI) abortClipHandleDrag(message string) {
	drag := u.clearClipHandleDrag()
	if drag == nil {
		return
	}
	renderClipHandlesDOM(drag.block, drag.placementFrames, int64(drag.rateHz), drag.audibleEndRatio, drag.fadeIn, drag.fadeOut, drag.gainDB, "")
	if message != "" {
		u.status(message)
	}
}

func (u *placementEditorUI) clipHandlePointerUp(event js.Value) {
	if u.clipDrag == nil || event.Get("pointerId").Int() != u.clipDrag.pointer {
		return
	}
	u.clipHandlePointerMove(event)
	drag := u.clearClipHandleDrag()
	if drag.nextFadeIn != drag.fadeIn || drag.nextFadeOut != drag.fadeOut || drag.nextGainDB != drag.gainDB {
		workspaceStop(event)
		u.dragClick = true
		if u.placementClipEdit != nil {
			u.placementClipEdit(drag.block, drag.nextFadeIn, drag.nextFadeOut, drag.nextGainDB)
		}
		return
	}
	renderClipHandlesDOM(drag.block, drag.placementFrames, int64(drag.rateHz), drag.audibleEndRatio, drag.fadeIn, drag.fadeOut, drag.gainDB, "")
}

func (u *placementEditorUI) clipHandleKeyDown(event js.Value) bool {
	if u.clipDrag != nil && event.Get("key").String() == "Escape" {
		workspaceStop(event)
		u.abortClipHandleDrag("Clip handle edit cancelled.")
		return true
	}
	target := event.Get("target")
	if !workspacePresent(target) || target.Get("closest").Type() != js.TypeFunction {
		return false
	}
	handle := target.Call("closest", "[data-clip-handle]")
	if !u.owned(target) || !workspacePresent(handle) || event.Get("ctrlKey").Bool() || event.Get("metaKey").Bool() || event.Get("altKey").Bool() {
		return false
	}
	key := event.Get("key").String()
	if key != "ArrowLeft" && key != "ArrowRight" && key != "ArrowUp" && key != "ArrowDown" && key != "Home" && key != "0" {
		return false
	}
	workspaceStop(event)
	if u.drag != nil || u.clipDrag != nil || u.blocked() {
		return true
	}
	block := handle.Call("closest", "[data-placement-block]")
	regionFrames := placementTicks(block, "data-clip-region-frames")
	rateHz := int(placementTicks(block, "data-clip-rate-hz"))
	if regionFrames <= 0 {
		return true
	}
	if rateHz <= 0 {
		rateHz = 48000
	}
	mode := workspaceAttr(handle, "data-clip-handle")
	fadeIn := placementTicks(block, "data-clip-fade-in")
	fadeOut := placementTicks(block, "data-clip-fade-out")
	gainDB := parseClipFloatAttr(block, "data-clip-gain-db", 0)
	nextFadeIn, nextFadeOut, nextGainDB := fadeIn, fadeOut, gainDB

	frameStep := max(int64(1), int64(rateHz/100)) // 10 ms
	if event.Get("shiftKey").Bool() {
		frameStep = max(int64(1), int64(rateHz/20)) // 50 ms
	}
	dbStep := 0.5
	if event.Get("shiftKey").Bool() {
		dbStep = 2.0
	}

	switch mode {
	case "fadeIn":
		switch key {
		case "ArrowRight", "ArrowUp":
			nextFadeIn = min(regionFrames, fadeIn+frameStep)
		case "ArrowLeft", "ArrowDown":
			nextFadeIn = max(int64(0), fadeIn-frameStep)
		case "Home", "0":
			nextFadeIn = 0
		}
	case "fadeOut":
		switch key {
		case "ArrowLeft", "ArrowUp":
			nextFadeOut = min(regionFrames, fadeOut+frameStep)
		case "ArrowRight", "ArrowDown":
			nextFadeOut = max(int64(0), fadeOut-frameStep)
		case "Home", "0":
			nextFadeOut = 0
		}
	case "gainDB":
		switch key {
		case "ArrowUp", "ArrowRight":
			nextGainDB = jsClampRange(math.Round((gainDB+dbStep)*10)/10, -60, 24)
		case "ArrowDown", "ArrowLeft":
			nextGainDB = jsClampRange(math.Round((gainDB-dbStep)*10)/10, -60, 24)
		case "Home", "0":
			nextGainDB = 0
		}
	}
	if nextFadeIn != fadeIn || nextFadeOut != fadeOut || nextGainDB != gainDB {
		u.selectPlacement(block)
		if u.placementClipEdit != nil {
			u.placementClipEdit(block, nextFadeIn, nextFadeOut, nextGainDB)
		}
	}
	return true
}

func findClipSettingsForm(root, block js.Value) js.Value {
	id := workspaceAttr(block, "data-placement-block")
	clipName := workspaceAttr(block, "data-clip-name")
	inspectors := root.Call("querySelectorAll", "[data-placement-inspector]")
	for i := 0; i < inspectors.Length(); i++ {
		inspector := inspectors.Index(i)
		if workspaceAttr(inspector, "data-placement-inspector") == id {
			if box := inspector.Call("querySelector", `[data-clip-settings-box="`+clipName+`"]`); workspacePresent(box) {
				if form := box.Call("querySelector", "form"); workspacePresent(form) {
					return form
				}
			}
		}
	}
	return root.Call("querySelector", `[data-clip-settings-box="`+clipName+`"] form`)
}

func (u *workspaceUI) placementClipEdit(block js.Value, fadeIn, fadeOut int64, gainDB float64) {
	clipName := workspaceAttr(block, "data-clip-name")
	form := findClipSettingsForm(u.root, block)
	values := u.editValues()
	values["action"] = "clip-settings"
	values["pattern"] = clipName
	values["start"] = workspaceAttr(block, "data-clip-start")
	values["end"] = workspaceAttr(block, "data-clip-end")
	values["fadeIn"] = strconv.FormatInt(fadeIn, 10)
	values["fadeOut"] = strconv.FormatInt(fadeOut, 10)
	values["gainDB"] = strconv.FormatFloat(gainDB, 'f', -1, 64)
	var controls []workspaceControl
	if workspacePresent(form) {
		for _, field := range []string{"start", "end", "fadeIn", "fadeOut", "gainDB"} {
			if control := workspaceField(form, field); workspacePresent(control) {
				controls = append(controls, workspaceControl{control, workspaceControlSignature(control)})
			}
		}
	}
	u.queue(workspaceJob{method: methodPost, target: "/__actions/clip", values: values, confirmed: u.revision.Get(), form: form, controls: controls, pendingCell: block})
}
