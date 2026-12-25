//go:build js && wasm

package main

import (
	"fmt"
	"math"
	"net/url"
	"strconv"
	"syscall/js"

	"m31labs.dev/cicada/kernel/seq"
	studiocontrol "m31labs.dev/cicada/workstation/control"
)

type placementDrag struct {
	block, scroller  js.Value
	origin           js.Value
	snap             int64
	copyDrag, free   bool
	pointer          int
	x, scroll, scale float64
	clientX, clientY float64
	at, length       int64
	next             int64
	resize, moved    bool
	left, width      string
	scrollFrame      int
	scrollCallback   *js.Func
	edgeAt, frameAt  float64
	edgeDirection    int
	autoScrolled     bool
}

// placementEditorUI shares move/trim geometry between the panel application
// and Studio. Persistence remains in each surface's ordinary guarded actions.
type placementEditorUI struct {
	drag              *placementDrag
	clipDrag          *clipHandleDrag
	dragClick         bool
	owned             func(js.Value) bool
	blocked           func() bool
	status            func(string)
	selectPlacement   func(js.Value)
	placementEdit     func(js.Value, string, int64)
	placementCopy     func(js.Value, int64)
	placementClipEdit func(js.Value, int64, int64, float64)
	refresh           func(js.Value)
	open              func(js.Value) bool
}

func placementMeterMap(node js.Value) seq.MeterMap {
	if workspacePresent(node) && node.Get("closest").Type() == js.TypeFunction {
		if nav := node.Call("closest", "[data-timeline-meter]"); workspacePresent(nav) {
			return studiocontrol.MeterMapForSignature(workspaceAttr(nav, "data-timeline-meter"))
		}
	}
	return studiocontrol.FourFourMeterMap()
}

func placementTicks(block js.Value, name string) int64 {
	value, _ := strconv.ParseInt(workspaceAttr(block, name), 10, 64)
	return value
}

func selectPlacement(root, block js.Value) {
	id := workspaceAttr(block, "data-placement-block")
	location := shellCurrentURL()
	if location.Get("searchParams").Call("get", "placement").String() != id {
		location.Get("searchParams").Call("set", "placement", id)
		history := js.Global().Get("history")
		history.Call("replaceState", history.Get("state"), "", location.Get("href"))
	}
	// Only the old selection and the new one can change. Rewriting every
	// block triggers the command observer once per gesture on large songs.
	blocks := root.Call("querySelectorAll", "[data-placement-block][data-placement-selected=true]")
	for i := 0; i < blocks.Length(); i++ {
		node := blocks.Index(i)
		if !node.Equal(block) {
			node.Call("setAttribute", "data-placement-selected", "false")
		}
	}
	if workspaceAttr(block, "data-placement-selected") != "true" {
		block.Call("setAttribute", "data-placement-selected", "true")
	}
	selected := placementInspector(root, id)
	inspectors := root.Call("querySelectorAll", "[data-placement-inspector][open]")
	for i := 0; i < inspectors.Length(); i++ {
		node := inspectors.Index(i)
		if !workspacePresent(selected) || !node.Equal(selected) {
			node.Set("open", false)
		}
	}
	if workspacePresent(selected) && !selected.Get("open").Bool() {
		selected.Set("open", true)
	}
}

// Placement inspector IDs are rendered from the authored placement ID.
func placementInspector(root js.Value, id string) js.Value {
	inspector := js.Global().Get("document").Call("getElementById", "placement-"+id)
	if workspacePresent(inspector) && root.Call("contains", inspector).Bool() && workspaceAttr(inspector, "data-placement-inspector") == id {
		return inspector
	}
	return js.Undefined()
}

func (u *placementEditorUI) placementPointerDown(event js.Value) {
	u.dragClick = false
	if u.clipHandlePointerDown(event) {
		return
	}
	target := event.Get("target")
	if u.drag != nil || !u.owned(target) || target.Get("closest").Type() != js.TypeFunction || event.Get("button").Int() != 0 || event.Get("ctrlKey").Bool() || event.Get("metaKey").Bool() {
		return
	}
	if workspacePresent(target.Call("closest", "[data-clip-handle]")) {
		return
	}
	control := target.Call("closest", ".placement-select, [data-placement-resize]")
	if !workspacePresent(control) || workspaceNative(control) || workspaceEngineOwned(control) || workspacePresent(control.Call("closest", "[data-arrange-tool=draw]")) {
		return
	}
	if u.blocked() {
		workspaceStop(event)
		u.dragClick = true
		return
	}
	block := control.Call("closest", "[data-placement-block]")
	lane := block.Call("closest", "[data-placement-ticks]")
	scroller := block.Call("closest", ".placement-scroll")
	width := lane.Call("getBoundingClientRect").Get("width").Float()
	ticks := placementTicks(lane, "data-placement-ticks")
	if width <= 0 || ticks <= 0 {
		return
	}
	workspaceStop(event)
	u.selectPlacement(block)
	// A drag owns the viewport until the user enables Follow again.
	if nav := block.Call("closest", "[data-placement-navigation]"); workspacePresent(nav) {
		follow := nav.Call("querySelector", "[name=placementFollow]")
		if workspacePresent(follow) && follow.Get("checked").Bool() {
			follow.Set("checked", false)
			follow.Call("dispatchEvent", js.Global().Get("Event").New("change", map[string]any{"bubbles": true}))
		}
	}
	control.Call("focus", map[string]any{"preventScroll": true})
	at, length := placementTicks(block, "data-placement-at"), placementTicks(block, "data-placement-length")
	resize := control.Call("hasAttribute", "data-placement-resize").Bool()
	next := at
	if resize {
		next = length
	}
	u.drag = &placementDrag{block: block, scroller: scroller, pointer: event.Get("pointerId").Int(), x: event.Get("clientX").Float(), scroll: scroller.Get("scrollLeft").Float(), scale: width / float64(ticks), at: at, length: length, next: next, resize: resize, left: block.Get("style").Get("left").String(), width: block.Get("style").Get("width").String()}
	u.drag.snap = placementSnap(block)
	u.drag.free = event.Get("shiftKey").Bool()
	nav := block.Call("closest", "[data-placement-navigation]")
	copyControl := nav.Call("querySelector", "[name=placementCopy]")
	u.drag.copyDrag = !resize && (event.Get("altKey").Bool() || copyControl.Get("checked").Bool())
	block.Call("setAttribute", "data-placement-dragging", "")
	block.Call("setPointerCapture", u.drag.pointer)
}

func (u *placementEditorUI) placementPointerMove(event js.Value) {
	if u.clipDrag != nil {
		u.clipHandlePointerMove(event)
		return
	}
	drag := u.drag
	if drag == nil || event.Get("pointerId").Int() != drag.pointer {
		return
	}
	workspaceStop(event)
	drag.free = event.Get("shiftKey").Bool()
	drag.clientX, drag.clientY = event.Get("clientX").Float(), event.Get("clientY").Float()
	u.previewPlacementDrag(drag)
	if u.drag == drag && drag.moved {
		u.schedulePlacementScroll(drag)
	}
}

func (u *placementEditorUI) previewPlacementDrag(drag *placementDrag) {
	dx := drag.clientX - drag.x + drag.scroller.Get("scrollLeft").Float() - drag.scroll
	if !drag.moved && math.Abs(dx) < 4 {
		return
	}
	drag.moved = true
	step := drag.snap
	if drag.free {
		step = 1
	}
	step = placementCompatibleStep(drag.block, drag.resize, step)
	delta := int64(math.Round(dx/drag.scale/float64(step))) * step
	if drag.copyDrag && !workspacePresent(drag.origin) {
		// Keep the original visible without duplicating authored identities or
		// moving the captured element (which loses capture in WKWebView).
		drag.origin = js.Global().Get("document").Call("createElement", "div")
		drag.origin.Set("className", "placement-copy-origin")
		drag.origin.Call("setAttribute", "aria-hidden", "true")
		drag.origin.Set("textContent", workspaceAttr(drag.block, "data-placement-block"))
		for name, value := range map[string]string{"left": drag.left, "width": drag.width, "top": drag.block.Get("style").Get("top").String()} {
			drag.origin.Get("style").Set(name, value)
		}
		drag.block.Get("parentElement").Call("appendChild", drag.origin)
		drag.block.Call("setAttribute", "data-placement-copy-preview", "")
	}
	field, next := "at", max(int64(0), drag.at+delta)
	if drag.resize {
		field, next = "length", max(int64(1), drag.length+delta)
	}
	drag.next = next
	ticks := placementTicks(drag.block.Call("closest", "[data-placement-ticks]"), "data-placement-ticks")
	style := drag.block.Get("style")
	if drag.resize {
		style.Set("width", strconv.FormatFloat(float64(next)*100/float64(ticks), 'f', 6, 64)+"%")
	} else {
		style.Set("left", strconv.FormatFloat(float64(next)*100/float64(ticks), 'f', 6, 64)+"%")
	}
	drag.block.Call("setAttribute", "data-placement-preview", field)
	value := strconv.FormatInt(next, 10) + "ticks"
	if !drag.resize && next%seq.TicksPerStep == 0 {
		bar, beat, step := studiocontrol.GridPositionIn(placementMeterMap(drag.block), next)
		value = fmt.Sprintf("@%d.%d.%d", bar, beat, step)
	}
	message := workspaceAttr(drag.block, "data-placement-block") + " · " + field + " " + value
	if drag.copyDrag {
		message = "Copy " + message
	}
	if !drag.resize && workspaceAttr(drag.block, "data-placement-kind") != "audio" {
		message += " · pattern starts on 1/16 grid"
	}
	if direction := workspaceAttr(drag.scroller, "data-placement-auto-scroll"); direction != "" {
		message += " · scrolling " + direction
	}
	u.status(message)
}

func (u *placementEditorUI) clearPlacementDrag() *placementDrag {
	u.clearClipHandleDrag()
	drag := u.drag
	if drag == nil {
		return nil
	}
	u.drag = nil
	drag.stopScroll()
	drag.block.Get("style").Set("left", drag.left)
	drag.block.Get("style").Set("width", drag.width)
	drag.block.Call("removeAttribute", "data-placement-preview")
	drag.block.Call("removeAttribute", "data-placement-dragging")
	drag.block.Call("removeAttribute", "data-placement-copy-preview")
	if workspacePresent(drag.origin) {
		drag.origin.Call("remove")
	}
	if drag.block.Call("hasPointerCapture", drag.pointer).Bool() {
		drag.block.Call("releasePointerCapture", drag.pointer)
	}
	return drag
}

func (u *placementEditorUI) placementPointerUp(event js.Value) {
	if u.clipDrag != nil {
		u.clipHandlePointerUp(event)
		return
	}
	if u.drag == nil || event.Get("pointerId").Int() != u.drag.pointer {
		return
	}
	u.placementPointerMove(event)
	drag := u.clearPlacementDrag()
	field, before := "at", drag.at
	if drag.resize {
		field, before = "length", drag.length
	}
	if drag.next != before {
		workspaceStop(event)
		u.dragClick = true
		if drag.copyDrag {
			u.placementCopy(drag.block, drag.next)
		} else {
			u.placementEdit(drag.block, field, drag.next)
		}
	} else {
		// Pointer capture targets the click at the block rather than its link.
		// Read the selected view so its defaults and revision also follow edits
		// saved from another panel or browser.
		if drag.resize || drag.moved || u.open == nil || !u.open(drag.block) {
			u.refresh(drag.block)
		}
	}
}

func (u *placementEditorUI) placementPointerCancel(event js.Value) {
	if u.clipDrag != nil && event.Get("pointerId").Int() == u.clipDrag.pointer {
		u.abortClipHandleDrag("Clip handle edit cancelled.")
		return
	}
	if u.drag != nil && event.Get("pointerId").Int() == u.drag.pointer {
		u.abortPlacementDrag("Placement edit cancelled.")
	}
}

func (u *placementEditorUI) placementKeyDown(event js.Value) bool {
	if u.clipHandleKeyDown(event) {
		return true
	}
	if u.drag != nil && event.Get("key").String() == "Shift" {
		u.drag.free = true
		if u.drag.moved {
			u.previewPlacementDrag(u.drag)
		}
		return true
	}
	if u.drag != nil && event.Get("key").String() == "Escape" {
		workspaceStop(event)
		u.abortPlacementDrag("Placement edit cancelled.")
		return true
	}
	target := event.Get("target")
	if !workspacePresent(target) || target.Get("closest").Type() != js.TypeFunction {
		return false
	}
	control := target.Call("closest", ".placement-select, [data-placement-resize]")
	key := event.Get("key").String()
	if workspacePresent(target.Call("closest", "[data-arrange-tool=draw]")) {
		return false
	}
	if !u.owned(target) || !workspacePresent(control) || (key != "ArrowLeft" && key != "ArrowRight") || event.Get("ctrlKey").Bool() || event.Get("metaKey").Bool() || event.Get("altKey").Bool() {
		return false
	}
	workspaceStop(event)
	if u.drag != nil || u.blocked() {
		return true
	}
	block := control.Call("closest", "[data-placement-block]")
	field, attr, minimum := "at", "data-placement-at", int64(0)
	if control.Call("hasAttribute", "data-placement-resize").Bool() {
		field, attr, minimum = "length", "data-placement-length", 1
	}
	delta := placementCompatibleStep(block, field == "length", placementSnap(block))
	if event.Get("shiftKey").Bool() {
		delta = placementMeterMap(block).BarTicks(0)
	}
	if key == "ArrowLeft" {
		delta = -delta
	}
	before := placementTicks(block, attr)
	next := max(minimum, before+delta)
	if next != before {
		u.selectPlacement(block)
		u.placementEdit(block, field, next)
	}
	return true
}

func (u *workspaceUI) placementEdit(block js.Value, field string, value int64) {
	id := workspaceAttr(block, "data-placement-block")
	values := u.editValues()
	values["action"], values["name"], values[field] = "update", id, strconv.FormatInt(value, 10)+"ticks"
	var form js.Value = js.Undefined()
	var controls []workspaceControl
	inspectors := u.root.Call("querySelectorAll", "[data-placement-inspector]")
	for i := 0; i < inspectors.Length(); i++ {
		inspector := inspectors.Index(i)
		if workspaceAttr(inspector, "data-placement-inspector") == id {
			form = inspector.Call("querySelector", "form")
			control := workspaceField(form, field)
			if workspacePresent(control) {
				controls = append(controls, workspaceControl{control, workspaceControlSignature(control)})
			}
			break
		}
	}
	u.queue(workspaceJob{method: methodPost, target: "/__actions/arrange", values: values, confirmed: u.revision.Get(), form: form, controls: controls, pendingCell: block})
}

func (u *placementEditorUI) placementViewChanged(event js.Value) {
	if u.drag == nil {
		return
	}
	target := event.Get("target")
	name := workspaceAttr(target, "name")
	viewButton := workspacePresent(target) && target.Get("closest").Type() == js.TypeFunction && workspacePresent(target.Call("closest", "[data-placement-view]"))
	if name == "placementZoom" || name == "placementFollow" || name == "placementSnap" || name == "placementCopy" || name == "arrangeTool" || viewButton {
		u.abortPlacementDrag("Placement edit cancelled after changing the timeline view.")
	}
}

// Quantize deltas rather than positions, retaining an authored off-grid offset.
// The Bar and Beat snap values come from the song's meter map.
func normalizedPlacementSnapFor(value string, meterMap seq.MeterMap) string {
	return studiocontrol.NormalizeSnapForMeter(value, meterMap.BarTicks(0), meterMap.BeatTicks(0))
}

func placementSnap(block js.Value) int64 {
	value := block.Call("closest", "[data-placement-navigation]").Call("querySelector", "[name=placementSnap]").Get("value").String()
	step, _ := strconv.ParseInt(normalizedPlacementSnapFor(value, placementMeterMap(block)), 10, 64)
	return step
}

func placementCopyForm(root, block js.Value) (form, button js.Value, name string) {
	if inspector := placementInspector(root, workspaceAttr(block, "data-placement-block")); workspacePresent(inspector) {
		button = inspector.Call("querySelector", "[data-placement-command=duplicate]")
		if workspacePresent(button) {
			return button.Call("closest", "form"), button, workspaceAttr(button, "data-placement-copy-name")
		}
	}
	return js.Undefined(), js.Undefined(), ""
}

func placementCopyReturn(name string) string {
	location, _ := url.Parse(workspaceLocation())
	query := location.Query()
	query.Set("placement", name)
	location.RawQuery = query.Encode()
	return location.RequestURI()
}

func (u *workspaceUI) placementCopy(block js.Value, at int64) {
	form, _, name := placementCopyForm(u.root, block)
	if name == "" {
		return
	}
	values := u.editValues()
	values["action"], values["name"], values["newName"], values["at"] = "duplicate", workspaceAttr(block, "data-placement-block"), name, strconv.FormatInt(at, 10)+"ticks"
	u.queue(workspaceJob{method: methodPost, target: "/__actions/arrange", values: values, confirmed: u.revision.Get(), form: form, pendingCell: block, placementSelection: name})
}

// Pattern scheduling requires sixteenth-aligned starts. Use the smallest
// increment shared with the chosen grid; audio and all trims allow exact ticks.
func placementCompatibleStep(block js.Value, resize bool, step int64) int64 {
	if resize || workspaceAttr(block, "data-placement-kind") == "audio" {
		return step
	}
	a, b := step, int64(seq.TicksPerStep)
	for b != 0 {
		a, b = b, a%b
	}
	return step / a * seq.TicksPerStep
}

func (u *placementEditorUI) placementKeyUp(event js.Value) {
	if u.drag != nil && event.Get("key").String() == "Shift" {
		u.drag.free = false
		if u.drag.moved {
			u.previewPlacementDrag(u.drag)
		}
	}
}
