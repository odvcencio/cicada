//go:build js && wasm

package main

import (
	"encoding/json"
	"math"
	"strconv"
	"syscall/js"
	"time"
)

// Match the existing versioned EditNotes form without importing the editor
// and its parser into the shared browser engine.
type rollNote struct {
	At       int64 `json:"at"`
	Pitch    int   `json:"pitch"`
	Length   int64 `json:"length"`
	Velocity int   `json:"velocity"`
}

type rollEdit struct {
	Version int        `json:"v"`
	Op      string     `json:"op"`
	Notes   []rollNote `json:"notes,omitempty"`
	Insert  []rollNote `json:"insert,omitempty"`
	DT      int64      `json:"dt,omitempty"`
	DL      int64      `json:"dl,omitempty"`
	DP      int        `json:"dp,omitempty"`
}

type rollDrag struct {
	grid, cell, preview js.Value
	note                rollNote
	x, y, left, top     float64
	pixelsPerTick, row  float64
	pointer             int
	resize, moved       bool
	edit                rollEdit
}

func bindPianoRoll(u *workspaceUI) func() {
	root := u.root
	document := js.Global().Get("document")
	const gridSelector = "#detail-panel-clip .clip-pitched-roll"
	const noteSelector = "[data-roll-note]"
	var drag *rollDrag
	var skipClick time.Time
	var mounted js.Value
	var pattern string
	zoom := 1.0
	applyZoom := func(grid js.Value, factor float64) {
		zoom = min(16, max(1, factor))
		grid.Get("style").Call("setProperty", "--roll-zoom", strconv.FormatFloat(zoom, 'f', 3, 64))
	}
	stopDrag := func() {
		if drag != nil {
			if workspacePresent(drag.preview) {
				drag.preview.Call("remove")
			}
			if drag.moved {
				skipClick = time.Now().Add(300 * time.Millisecond)
			}
			drag = nil
		}
	}
	target := func(event js.Value, selector string) js.Value {
		node := event.Get("target")
		if !u.owned(node) || node.Get("closest").Type() != js.TypeFunction {
			return js.Undefined()
		}
		return node.Call("closest", selector)
	}
	u.listen(document, "pointerdown", func(event js.Value) {
		stopDrag()
		skipClick = time.Time{}
		cell := target(event, noteSelector)
		if !workspacePresent(cell) || event.Get("button").Int() != 0 {
			return
		}
		grid := cell.Call("closest", gridSelector)
		if !workspacePresent(grid) || !workspacePresent(rollForm(grid)) {
			return
		}
		if event.Get("altKey").Bool() || event.Get("metaKey").Bool() || event.Get("ctrlKey").Bool() {
			return
		}
		var note rollNote
		if json.Unmarshal([]byte(workspaceAttr(cell, "data-roll-note")), &note) != nil || note.Length <= 0 {
			return
		}
		x, width := rollTimeBounds(grid)
		length := rollNumber(grid, "data-roll-length")
		row := cell.Call("closest", ".roll-row").Call("getBoundingClientRect")
		rect := cell.Call("getBoundingClientRect")
		if width <= 0 || length <= 0 || row.Get("height").Float() <= 0 {
			return
		}
		pointerX := event.Get("clientX").Float()
		resize := workspaceAttr(cell, "data-roll-end") == "true" &&
			rect.Get("right").Float()-pointerX <= min(10, rect.Get("width").Float()*.3)
		drag = &rollDrag{grid: grid, cell: cell, note: note, pointer: event.Get("pointerId").Int(),
			x: pointerX, y: event.Get("clientY").Float(), left: x, top: row.Get("top").Float(),
			pixelsPerTick: width / float64(length), row: row.Get("height").Float(), resize: resize}
	})
	u.listen(document, "pointermove", func(event js.Value) {
		if drag == nil || event.Get("pointerId").Int() != drag.pointer {
			return
		}
		if !drag.cell.Get("isConnected").Bool() || drag.grid.Call("getClientRects").Length() == 0 {
			stopDrag()
			return
		}
		dx, dy := event.Get("clientX").Float()-drag.x, event.Get("clientY").Float()-drag.y
		if !drag.moved {
			if math.Hypot(dx, dy) < 4 {
				return
			}
			drag.moved = true
			drag.preview = document.Call("createElement", "div")
			drag.preview.Set("className", "roll-gesture-preview")
			document.Get("body").Call("appendChild", drag.preview)
		}
		workspaceStop(event)
		snap := rollSnap(drag.grid, event.Get("shiftKey").Bool())
		delta := int64(math.Round(dx/drag.pixelsPerTick/float64(snap))) * snap
		drag.edit = rollChange(drag.grid, drag.note, drag.resize, delta, -int(math.Round(dy/drag.row)))
		style := drag.preview.Get("style")
		style.Set("left", rollPixels(drag.left+float64(drag.note.At+drag.edit.DT)*drag.pixelsPerTick))
		style.Set("top", rollPixels(drag.top-float64(drag.edit.DP)*drag.row+1))
		style.Set("width", rollPixels(max(3, float64(drag.note.Length+drag.edit.DL)*drag.pixelsPerTick)))
		style.Set("height", rollPixels(drag.row-2))
	})
	u.listen(document, "pointerup", func(event js.Value) {
		if drag == nil || event.Get("pointerId").Int() != drag.pointer {
			return
		}
		finished := drag
		stopDrag()
		if finished.moved && (finished.edit.DT != 0 || finished.edit.DP != 0 || finished.edit.DL != 0) {
			workspaceStop(event)
			submitRollEdit(finished.grid, finished.edit)
		}
	})
	u.listen(document, "pointercancel", func(_ js.Value) { stopDrag() })
	u.listen(js.Global(), "blur", func(event js.Value) {
		if event.Get("target").Equal(js.Global()) {
			stopDrag()
		}
	})
	u.listen(document, "keydown", func(event js.Value) {
		key := event.Get("key").String()
		if key == "Escape" {
			if drag != nil {
				stopDrag()
				workspaceStop(event)
			} else if domHas(root, "data-roll-expanded") {
				domDrop(root, "data-roll-expanded")
				setRollExpandLabel(root)
				workspaceStop(event)
			}
			return
		}
		if event.Get("metaKey").Bool() || event.Get("ctrlKey").Bool() || event.Get("altKey").Bool() {
			return
		}
		node := target(event, ".played-roll "+noteSelector)
		if !workspacePresent(node) {
			return
		}
		grid := node.Call("closest", gridSelector)
		if !workspacePresent(rollForm(grid)) {
			return
		}
		var ref rollNote
		if json.Unmarshal([]byte(workspaceAttr(node, "data-roll-note")), &ref) != nil {
			return
		}
		delta, pitch := int64(0), 0
		switch key {
		case "Delete", "Backspace":
			workspaceStop(event)
			submitRollEdit(grid, rollEdit{Op: "delete", Notes: []rollNote{ref}})
			return
		case "ArrowLeft":
			delta = -rollSnap(grid, false)
		case "ArrowRight":
			delta = rollSnap(grid, false)
		case "ArrowUp":
			pitch = 1
		case "ArrowDown":
			pitch = -1
		default:
			return
		}
		workspaceStop(event)
		edit := rollChange(grid, ref, event.Get("shiftKey").Bool() && delta != 0, delta, pitch)
		if edit.DT != 0 || edit.DL != 0 || edit.DP != 0 {
			submitRollEdit(grid, edit)
		}
	})
	u.listen(document, "click", func(event js.Value) {
		if time.Now().Before(skipClick) && workspacePresent(target(event, gridSelector)) {
			workspaceStop(event)
			return
		}
		button := target(event, "[data-roll-view]")
		if !workspacePresent(button) {
			return
		}
		grid := button.Call("closest", ".clip-roll-wrap").Call("querySelector", ".clip-pitched-roll")
		switch workspaceAttr(button, "data-roll-view") {
		case "fit":
			applyZoom(grid, 1)
			grid.Set("scrollLeft", 0)
			grid.Set("scrollTop", 0)
		case "zoom":
			applyZoom(grid, zoom*2)
		case "expand":
			if domHas(root, "data-roll-expanded") {
				domDrop(root, "data-roll-expanded")
			} else {
				domSet(root, "data-roll-expanded", "")
			}
			setRollExpandLabel(root)
		case "draw":
			draw := workspaceAttr(button, "aria-pressed") != "true"
			domSet(button, "aria-pressed", strconv.FormatBool(draw))
			domSet(grid, "data-roll-draw", strconv.FormatBool(draw))
		}
	})
	insert := func(event js.Value) {
		row := target(event, ".played-roll [data-roll-pitch] .roll-time")
		if !workspacePresent(row) || workspacePresent(target(event, noteSelector)) {
			return
		}
		grid := row.Call("closest", gridSelector)
		if !workspacePresent(rollForm(grid)) || event.Get("type").String() == "click" && workspaceAttr(grid, "data-roll-draw") != "true" {
			return
		}
		x, width := rollTimeBounds(grid)
		if width <= 0 {
			return
		}
		workspaceStop(event)
		length := rollNumber(grid, "data-roll-length")
		snap := rollSnap(grid, event.Get("shiftKey").Bool())
		tick := int64(math.Floor((event.Get("clientX").Float()-x)*float64(length)/width/float64(snap))) * snap
		tick = min(length-1, max(0, tick))
		pitch := int(rollNumber(row.Get("parentElement"), "data-roll-pitch") - rollNumber(grid, "data-roll-transpose"))
		if pitch >= 0 && pitch <= 127 {
			submitRollEdit(grid, rollEdit{Op: "insert", Insert: []rollNote{{At: tick, Pitch: pitch, Length: min(length-tick, max(120, snap)), Velocity: 96}}})
		}
	}
	u.listen(document, "dblclick", insert)
	u.listen(document, "click", insert)

	releasePlayback := playbackPublisher.acquire()
	go func() {
		ticker := time.NewTicker(33 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-u.ctx.Done():
				return
			case <-ticker.C:
			}
			if document.Get("hidden").Bool() {
				continue
			}
			grid := root.Call("querySelector", gridSelector)
			if !workspacePresent(grid) || grid.Call("getClientRects").Length() == 0 {
				domDrop(root, "data-roll-expanded")
				continue
			}
			id := workspaceAttr(grid, "data-pattern-id")
			tools := grid.Get("parentElement").Call("querySelector", "[data-roll-tools]")
			if !grid.Equal(mounted) || pattern != id || tools.Get("hidden").Bool() {
				if pattern != id {
					zoom = 1
				}
				mounted, pattern = grid, id
				tools.Set("hidden", false)
				setRollExpandLabel(root)
				applyZoom(grid, zoom)
			}
			// The reconciler may set the authored style when the range changes.
			if zoom != 1 && grid.Get("style").Call("getPropertyValue", "--roll-zoom").String() == "" {
				applyZoom(grid, zoom)
			}
			update := nativePlayback.Get()
			drawRollPlayhead(grid, update)
		}
	}()
	return func() {
		stopDrag()
		releasePlayback()
	}
}

func setRollExpandLabel(root js.Value) {
	if button := root.Call("querySelector", "[data-roll-view=expand]"); workspacePresent(button) {
		label := "Expand roll"
		if domHas(root, "data-roll-expanded") {
			label = "Close expanded roll"
		}
		button.Set("textContent", label)
		domSet(button, "aria-pressed", strconv.FormatBool(domHas(root, "data-roll-expanded")))
	}
}

func rollForm(grid js.Value) js.Value {
	return grid.Get("parentElement").Call("querySelector", "[data-roll-edit] form")
}

func rollNumber(node js.Value, name string) int64 {
	n, _ := strconv.ParseInt(workspaceAttr(node, name), 10, 64)
	return n
}

func rollPixels(n float64) string { return strconv.FormatFloat(n, 'f', 2, 64) + "px" }

func rollTimeBounds(grid js.Value) (left, width float64) {
	world := grid.Call("querySelector", "[data-roll-world]").Call("getBoundingClientRect")
	key := grid.Call("querySelector", ".roll-label").Call("getBoundingClientRect").Get("width").Float()
	return world.Get("left").Float() + key, world.Get("width").Float() - key
}

func rollSnap(grid js.Value, free bool) int64 {
	if step := rollNumber(grid, "data-roll-step"); step > 0 {
		return step
	}
	if free {
		return 1
	}
	input := grid.Get("parentElement").Call("querySelector", "[data-roll-snap]")
	if workspacePresent(input) {
		if n, err := strconv.ParseInt(input.Get("value").String(), 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return 240
}

func rollChange(grid js.Value, note rollNote, resize bool, delta int64, pitch int) rollEdit {
	edit := rollEdit{Op: "move", Notes: []rollNote{note}}
	length := rollNumber(grid, "data-roll-length")
	if resize {
		edit.Op = "resize"
		edit.DL = min(length-note.At-note.Length, max(rollSnap(grid, true)-note.Length, delta))
		return edit
	}
	edit.DT = max(-note.At, min(length-note.At-note.Length, delta))
	edit.DP = max(-note.Pitch, min(127-note.Pitch, pitch))
	return edit
}

func submitRollEdit(grid js.Value, edit rollEdit) {
	form := rollForm(grid)
	if !workspacePresent(form) {
		return
	}
	edit.Version = 1
	data, _ := json.Marshal(edit)
	at, pitch := int64(0), 0
	if len(edit.Insert) > 0 {
		at, pitch = edit.Insert[0].At, edit.Insert[0].Pitch
	} else if len(edit.Notes) > 0 {
		at, pitch = edit.Notes[0].At+edit.DT, edit.Notes[0].Pitch+edit.DP
	}
	fields := map[string]string{"edit": string(data), "op": edit.Op, "roll_at": "", "roll_pitch": "", "roll_step": ""}
	if step := rollNumber(grid, "data-roll-step"); step > 0 {
		fields["roll_step"] = strconv.FormatInt(at/step+1, 10)
	} else if edit.Op != "delete" {
		fields["roll_at"], fields["roll_pitch"] = strconv.FormatInt(at, 10), strconv.Itoa(pitch)
	}
	for name, value := range fields {
		workspaceField(form, name).Set("value", value)
	}
	form.Call("requestSubmit")
}

func drawRollPlayhead(grid js.Value, update playbackUpdate) {
	line := grid.Call("querySelector", "[data-roll-playhead]")
	length := rollNumber(grid, "data-roll-length")
	origin, offset := rollNumber(grid, "data-roll-origin"), rollNumber(grid, "data-roll-phase")
	rangeView := update.State.Range
	visible := update.Ready && update.State.Playing && length > 0 &&
		(workspaceAttr(grid, "data-roll-placement") != "" || rangeView != nil && rangeView.Kind == "pattern" && rangeView.Name == workspaceAttr(grid, "data-pattern-id"))
	if !visible {
		line.Set("hidden", true)
		return
	}
	patternPreview := rangeView != nil && rangeView.Kind == "pattern"
	if patternPreview {
		if rangeView.Name != workspaceAttr(grid, "data-pattern-id") {
			line.Set("hidden", true)
			return
		}
		origin, offset = 0, 0
	}
	head := update.State.Playhead(arrangementMeter(workspaceAttr(grid, "data-roll-meter")))
	elapsed := time.Since(update.At)
	at := head.At(elapsed) - float64(origin)
	visible = head.ClockFresh(elapsed, time.Second) && at >= 0
	if stop := rollNumber(grid, "data-roll-stop"); stop > origin && !patternPreview {
		visible = visible && at < float64(stop-origin)
	}
	line.Set("hidden", !visible)
	if !visible {
		return
	}
	_, width := rollTimeBounds(grid)
	position := math.Mod(at+float64(offset), float64(length)) / float64(length)
	line.Get("style").Set("left", "calc(var(--roll-key) + "+rollPixels(width*position)+")")
}
