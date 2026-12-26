//go:build js && wasm

package main

import (
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"strings"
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
	Version    int        `json:"v"`
	Op         string     `json:"op"`
	Notes      []rollNote `json:"notes,omitempty"`
	Velocities []int      `json:"velocities,omitempty"`
	Insert     []rollNote `json:"insert,omitempty"`
	DT         int64      `json:"dt,omitempty"`
	DL         int64      `json:"dl,omitempty"`
	DP         int        `json:"dp,omitempty"`
}

type velocityTarget struct {
	cell    js.Value
	note    rollNote
	origVel int
	left    float64
	right   float64
	center  float64
}

type velocityDrag struct {
	grid, container, overlay, poly js.Value
	pointer                        int
	startX, lastX                  float64
	startVel, lastVel              int
	left, width, top, height       float64
	moved                          bool
	points                         []string
	targets                        []velocityTarget
	edited                         map[int]int
}

type exprSample struct {
	NoteIndex   int     `json:"note_index"`
	Tick        int64   `json:"tick"`
	Value       float64 `json:"value"`
	NoteTick    *int64  `json:"note_tick,omitempty"`
	NoteEndTick *int64  `json:"note_end_tick,omitempty"`
	NotePitch   *int    `json:"note_pitch,omitempty"`
}

type exprNoteTarget struct {
	index    int
	start    int64
	end      int64
	pitch    int
	selected bool
	polyline js.Value
	// original is the confirmed SVG points attribute, restored when a
	// stroke is cancelled or refused instead of being saved.
	original string
	points   map[int64]float64
	drawn    map[int64]float64
}

type exprDrag struct {
	grid, laneTime js.Value
	lane           string
	pointer        int
	length         int64
	left, width    float64
	top, height    float64
	lastTick       int64
	lastVal        float64
	targets        []exprNoteTarget
	touched        map[int]bool
	// allOverlaps draws on every overlapping note; otherwise a selected
	// note (when the roll has one) takes the stroke alone.
	allOverlaps bool
	hasSelected bool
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
	var vDrag *velocityDrag
	var eDrag *exprDrag
	var skipClick time.Time
	var mounted js.Value
	var pattern string
	activeStrip := "velocity"
	zoom := 1.0
	applyZoom := func(grid js.Value, factor float64) {
		zoom = min(16, max(1, factor))
		grid.Get("style").Call("setProperty", "--roll-zoom", strconv.FormatFloat(zoom, 'f', 3, 64))
	}
	applyStrip := func(grid js.Value, strip string) {
		if !workspacePresent(grid) {
			return
		}
		wrap := grid.Get("parentElement")
		if workspacePresent(wrap) {
			tabs := wrap.Call("querySelectorAll", "[data-roll-strip]")
			for i := 0; i < tabs.Length(); i++ {
				tab := tabs.Index(i)
				domSet(tab, "aria-pressed", strconv.FormatBool(workspaceAttr(tab, "data-roll-strip") == strip))
			}
		}
		panels := grid.Call("querySelectorAll", "[data-roll-strip-panel]")
		for i := 0; i < panels.Length(); i++ {
			panel := panels.Index(i)
			panel.Set("hidden", workspaceAttr(panel, "data-roll-strip-panel") != strip)
		}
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
		if vDrag != nil {
			if workspacePresent(vDrag.overlay) {
				vDrag.overlay.Call("remove")
			}
			if vDrag.moved {
				skipClick = time.Now().Add(300 * time.Millisecond)
			}
			vDrag = nil
		}
		if eDrag != nil {
			eDrag = nil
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
		if event.Get("button").Int() == 0 && !event.Get("altKey").Bool() && !event.Get("metaKey").Bool() && !event.Get("ctrlKey").Bool() {
			if vRow := target(event, ".clip-pitched-roll :is(.velocity-lane, .played-velocity)"); workspacePresent(vRow) && !workspacePresent(target(event, ".roll-label")) {
				grid := vRow.Call("closest", gridSelector)
				if workspacePresent(grid) && workspacePresent(rollForm(grid)) {
					if vd := startVelocityBrush(grid, vRow, event); vd != nil {
						vDrag = vd
						workspaceStop(event)
						return
					}
				}
			}
			if eTime := target(event, ".played-expr-lane .roll-time"); workspacePresent(eTime) {
				grid := eTime.Call("closest", gridSelector)
				if workspacePresent(grid) && workspacePresent(rollExprForm(grid)) {
					if ed := startExprDraw(grid, eTime, event); ed != nil {
						eDrag = ed
						workspaceStop(event)
						return
					}
				}
			}
		}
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
		if vDrag != nil && event.Get("pointerId").Int() == vDrag.pointer {
			if !vDrag.grid.Get("isConnected").Bool() || vDrag.grid.Call("getClientRects").Length() == 0 {
				stopDrag()
				return
			}
			vDrag.moved = true
			workspaceStop(event)
			moveVelocityBrush(vDrag, event)
			return
		}
		if eDrag != nil && event.Get("pointerId").Int() == eDrag.pointer {
			if !eDrag.grid.Get("isConnected").Bool() || eDrag.grid.Call("getClientRects").Length() == 0 {
				stopDrag()
				return
			}
			workspaceStop(event)
			moveExprDraw(eDrag, event)
			return
		}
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
		if vDrag != nil && event.Get("pointerId").Int() == vDrag.pointer {
			finished := vDrag
			vDrag.moved = true
			stopDrag()
			workspaceStop(event)
			commitVelocityBrush(finished)
			return
		}
		if eDrag != nil && event.Get("pointerId").Int() == eDrag.pointer {
			finished := eDrag
			stopDrag()
			workspaceStop(event)
			commitExprDraw(finished)
			return
		}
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
	u.listen(document, "pointercancel", func(_ js.Value) {
		if vDrag != nil {
			restoreVelocityBrush(vDrag)
		}
		if eDrag != nil {
			restoreExprDraw(eDrag)
		}
		stopDrag()
	})
	u.listen(js.Global(), "blur", func(event js.Value) {
		if event.Get("target").Equal(js.Global()) {
			if vDrag != nil {
				restoreVelocityBrush(vDrag)
			}
			if eDrag != nil {
				restoreExprDraw(eDrag)
			}
			stopDrag()
		}
	})
	u.listen(document, "keydown", func(event js.Value) {
		key := event.Get("key").String()
		if key == "Escape" {
			if vDrag != nil {
				restoreVelocityBrush(vDrag)
				stopDrag()
				workspaceStop(event)
			} else if eDrag != nil {
				restoreExprDraw(eDrag)
				stopDrag()
				workspaceStop(event)
			} else if drag != nil {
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
		if allBtn := target(event, "[data-roll-expr-all]"); workspacePresent(allBtn) {
			on := workspaceAttr(allBtn, "aria-pressed") != "true"
			domSet(allBtn, "aria-pressed", strconv.FormatBool(on))
			return
		}
		if stripBtn := target(event, "[data-roll-strip]"); workspacePresent(stripBtn) {
			grid := stripBtn.Call("closest", ".clip-roll-wrap").Call("querySelector", ".clip-pitched-roll")
			activeStrip = workspaceAttr(stripBtn, "data-roll-strip")
			applyStrip(grid, activeStrip)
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
			if document.Get("hidden").Bool() || workspaceAttr(root, "data-score-focused") == "true" {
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
					activeStrip = "velocity"
				}
				mounted, pattern = grid, id
				tools.Set("hidden", false)
				setRollExpandLabel(root)
				applyZoom(grid, zoom)
				applyStrip(grid, activeStrip)
			} else if activeStrip != "velocity" {
				if panel := grid.Call("querySelector", "[data-roll-strip-panel=\""+activeStrip+"\"]"); workspacePresent(panel) && panel.Get("hidden").Bool() {
					applyStrip(grid, activeStrip)
				}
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

func rollExprForm(grid js.Value) js.Value {
	return grid.Get("parentElement").Call("querySelector", "[data-roll-expr-edit] form")
}

func startVelocityBrush(grid, vRow, event js.Value) *velocityDrag {
	document := js.Global().Get("document")
	container := vRow.Call("querySelector", ".roll-time")
	if !workspacePresent(container) {
		container = vRow
	}
	left, width := rollTimeBounds(grid)
	rect := container.Call("getBoundingClientRect")
	top, height := rect.Get("top").Float(), rect.Get("height").Float()
	if width <= 0 || height <= 0 {
		return nil
	}
	nodes := container.Call("querySelectorAll", ".velocity-cell[data-velocity-note]")
	targets := make([]velocityTarget, 0, nodes.Length())
	for i := 0; i < nodes.Length(); i++ {
		cell := nodes.Index(i)
		var note rollNote
		if json.Unmarshal([]byte(workspaceAttr(cell, "data-velocity-note")), &note) != nil {
			continue
		}
		b := cell.Call("getBoundingClientRect")
		targets = append(targets, velocityTarget{
			cell:    cell,
			note:    note,
			origVel: note.Velocity,
			left:    b.Get("left").Float(),
			right:   b.Get("right").Float(),
			center:  (b.Get("left").Float() + b.Get("right").Float()) / 2,
		})
	}
	if len(targets) == 0 {
		return nil
	}
	const svgNS = "http://www.w3.org/2000/svg"
	overlay := document.Call("createElementNS", svgNS, "svg")
	overlay.Call("setAttribute", "class", "roll-brush-line")
	overlay.Call("setAttribute", "viewBox", "0 0 "+strconv.FormatFloat(width, 'f', 1, 64)+" "+strconv.FormatFloat(height, 'f', 1, 64))
	overlay.Call("setAttribute", "preserveAspectRatio", "none")
	poly := document.Call("createElementNS", svgNS, "polyline")
	poly.Call("setAttribute", "fill", "none")
	poly.Call("setAttribute", "stroke", "currentColor")
	poly.Call("setAttribute", "stroke-width", "1.5")
	overlay.Call("appendChild", poly)
	container.Call("appendChild", overlay)

	startX := event.Get("clientX").Float()
	vd := &velocityDrag{
		grid:      grid,
		container: container,
		overlay:   overlay,
		poly:      poly,
		pointer:   event.Get("pointerId").Int(),
		startX:    startX,
		lastX:     startX,
		left:      left,
		width:     width,
		top:       top,
		height:    height,
		targets:   targets,
		edited:    map[int]int{},
	}
	vd.startVel = velocityAtY(vd, event.Get("clientY").Float())
	vd.lastVel = vd.startVel
	paintVelocitySegment(vd, startX, vd.startVel, startX, vd.startVel)
	vd.points = []string{brushPoint(vd, startX, vd.startVel)}
	poly.Call("setAttribute", "points", strings.Join(vd.points, " "))
	return vd
}

func velocityAtY(vd *velocityDrag, clientY float64) int {
	norm := 1.0 - (clientY-vd.top)/vd.height
	if norm < 0 {
		norm = 0
	} else if norm > 1 {
		norm = 1
	}
	vel := int(math.Round(norm*126.0)) + 1
	return min(127, max(1, vel))
}

func brushPoint(vd *velocityDrag, clientX float64, vel int) string {
	x := max(0.0, min(vd.width, clientX-vd.left))
	y := (1.0 - float64(vel-1)/126.0) * vd.height
	return strconv.FormatFloat(x, 'f', 1, 64) + "," + strconv.FormatFloat(y, 'f', 1, 64)
}

func applyCellVelocity(cell js.Value, vel int) {
	val := strconv.Itoa(vel)
	cell.Get("style").Call("setProperty", "--velocity", val)
	cell.Call("setAttribute", "data-value", val)
	if inp := cell.Call("querySelector", "input[name=velocity]"); workspacePresent(inp) {
		inp.Set("value", val)
	}
}

func restoreVelocityBrush(vd *velocityDrag) {
	for i := range vd.edited {
		applyCellVelocity(vd.targets[i].cell, vd.targets[i].origVel)
	}
	vd.edited = map[int]int{}
}

func paintVelocitySegment(vd *velocityDrag, x0 float64, v0 int, x1 float64, v1 int) {
	loX, hiX := min(x0, x1), max(x0, x1)
	for i, target := range vd.targets {
		if target.right < loX-1 || target.left > hiX+1 {
			continue
		}
		vel := v1
		if math.Abs(x1-x0) >= 1 {
			t := (target.center - x0) / (x1 - x0)
			if t < 0 {
				t = 0
			} else if t > 1 {
				t = 1
			}
			vel = min(127, max(1, int(math.Round(float64(v0)+t*float64(v1-v0)))))
		}
		vd.edited[i] = vel
		applyCellVelocity(target.cell, vel)
	}
}

func moveVelocityBrush(vd *velocityDrag, event js.Value) {
	x := event.Get("clientX").Float()
	vel := velocityAtY(vd, event.Get("clientY").Float())
	if event.Get("shiftKey").Bool() {
		restoreVelocityBrush(vd)
		paintVelocitySegment(vd, vd.startX, vd.startVel, x, vel)
		vd.poly.Call("setAttribute", "points", brushPoint(vd, vd.startX, vd.startVel)+" "+brushPoint(vd, x, vel))
	} else {
		paintVelocitySegment(vd, vd.lastX, vd.lastVel, x, vel)
		vd.points = append(vd.points, brushPoint(vd, x, vel))
		vd.poly.Call("setAttribute", "points", strings.Join(vd.points, " "))
	}
	vd.lastX = x
	vd.lastVel = vel
}

func commitVelocityBrush(vd *velocityDrag) {
	if len(vd.edited) == 0 {
		return
	}
	var notes []rollNote
	var vels []int
	for i, target := range vd.targets {
		vel, ok := vd.edited[i]
		if !ok || vel == target.origVel {
			continue
		}
		notes = append(notes, target.note)
		vels = append(vels, vel)
	}
	if len(notes) == 0 {
		return
	}
	submitRollEdit(vd.grid, rollEdit{Op: "velocity", Notes: notes, Velocities: vels})
}

func exprValueAtY(lane string, clientY, top, height float64) float64 {
	norm := 1.0 - (clientY-top)/height
	if norm < 0 {
		norm = 0
	} else if norm > 1 {
		norm = 1
	}
	if lane == "bend" {
		return math.Round((norm*2.0 - 1.0) * 1200.0)
	}
	return math.Round(norm*1000.0) / 1000.0
}

func exprValueFromNorm(lane string, norm float64) float64 {
	if lane == "bend" {
		return math.Round((norm*2.0 - 1.0) * 1200.0)
	}
	return math.Round(norm*1000.0) / 1000.0
}

func exprNormFromValue(lane string, val float64) float64 {
	var norm float64
	if lane == "bend" {
		norm = (val + 1200.0) / 2400.0
	} else {
		norm = val
	}
	if norm < 0 {
		return 0
	}
	if norm > 1 {
		return 1
	}
	return norm
}

func startExprDraw(grid, laneTime, event js.Value) *exprDrag {
	lane := workspaceAttr(laneTime.Get("parentElement"), "data-roll-expr-lane")
	if lane == "" {
		return nil
	}
	length := rollNumber(grid, "data-roll-length")
	left, width := rollTimeBounds(grid)
	rect := laneTime.Call("getBoundingClientRect")
	top, height := rect.Get("top").Float(), rect.Get("height").Float()
	if length <= 0 || width <= 0 || height <= 0 {
		return nil
	}
	nodes := laneTime.Call("querySelectorAll", ".played-expr-note")
	targets := make([]exprNoteTarget, 0, nodes.Length())
	for i := 0; i < nodes.Length(); i++ {
		el := nodes.Index(i)
		idx, err := strconv.Atoi(workspaceAttr(el, "data-note-index"))
		if err != nil {
			continue
		}
		startTick := rollNumber(el, "data-note-start")
		endTick := rollNumber(el, "data-note-end")
		if endTick <= startTick {
			continue
		}
		poly := el.Call("querySelector", "polyline")
		pts := map[int64]float64{}
		dur := endTick - startTick
		for _, pair := range strings.Fields(workspaceAttr(poly, "points")) {
			parts := strings.SplitN(pair, ",", 2)
			if len(parts) != 2 {
				continue
			}
			xp, errX := strconv.ParseFloat(parts[0], 64)
			yp, errY := strconv.ParseFloat(parts[1], 64)
			if errX == nil && errY == nil {
				t := int64(math.Round(xp / 100.0 * float64(dur)))
				t = max(int64(0), min(dur, t))
				pts[t] = exprValueFromNorm(lane, 1.0-yp/100.0)
			}
		}
		pitch, _ := strconv.Atoi(workspaceAttr(el, "data-note-pitch"))
		targets = append(targets, exprNoteTarget{
			index:    idx,
			start:    startTick,
			end:      endTick,
			pitch:    pitch,
			selected: workspaceAttr(el, "data-note-selected") == "true",
			polyline: poly,
			original: workspaceAttr(poly, "points"),
			points:   pts,
			drawn:    map[int64]float64{},
		})
	}
	if len(targets) == 0 {
		return nil
	}
	hasSelected := false
	for _, target := range targets {
		hasSelected = hasSelected || target.selected
	}
	allOverlaps := false
	if wrap := grid.Get("parentElement"); workspacePresent(wrap) {
		if btn := wrap.Call("querySelector", "[data-roll-expr-all]"); workspacePresent(btn) {
			allOverlaps = workspaceAttr(btn, "aria-pressed") == "true"
		}
	}
	ed := &exprDrag{
		grid:        grid,
		laneTime:    laneTime,
		lane:        lane,
		pointer:     event.Get("pointerId").Int(),
		length:      length,
		left:        left,
		width:       width,
		top:         top,
		height:      height,
		targets:     targets,
		touched:     map[int]bool{},
		allOverlaps: allOverlaps,
		hasSelected: hasSelected,
	}
	tick := exprTickAtX(ed, event.Get("clientX").Float())
	val := exprValueAtY(lane, event.Get("clientY").Float(), top, height)
	ed.lastTick = tick
	ed.lastVal = val
	paintExprSegment(ed, tick, val, tick, val)
	return ed
}

func exprTickAtX(ed *exprDrag, clientX float64) int64 {
	ratio := (clientX - ed.left) / ed.width
	if ratio < 0 {
		ratio = 0
	} else if ratio > 1 {
		ratio = 1
	}
	return int64(math.Round(ratio * float64(ed.length)))
}

func paintExprSegment(ed *exprDrag, t0 int64, v0 float64, t1 int64, v1 float64) {
	lo, hi := min(t0, t1), max(t0, t1)
	for i := range ed.targets {
		note := &ed.targets[i]
		if note.end < lo || note.start > hi {
			continue
		}
		// A selected note takes the stroke alone unless every overlapping
		// note was explicitly chosen.
		if !ed.allOverlaps && ed.hasSelected && !note.selected {
			continue
		}
		ed.touched[i] = true
		dur := note.end - note.start
		segStart, segEnd := max(note.start, lo), min(note.end, hi)
		span := segEnd - segStart
		steps := 1
		if span > 60 {
			steps = min(8, int(span/60)+1)
		}
		for s := 0; s <= steps; s++ {
			t := segStart
			if steps > 0 {
				t = segStart + int64(math.Round(float64(span)*float64(s)/float64(steps)))
			}
			val := v1
			if t1 != t0 {
				u := float64(t-t0) / float64(t1-t0)
				val = v0 + u*(v1-v0)
				if ed.lane == "bend" {
					val = math.Round(val)
				} else {
					val = math.Round(val*1000.0) / 1000.0
				}
			}
			localTick := max(int64(0), min(dur, t-note.start))
			note.points[localTick] = val
			note.drawn[localTick] = val
		}
		if workspacePresent(note.polyline) {
			note.polyline.Call("setAttribute", "points", renderExprPolyline(ed.lane, dur, note.points))
		}
	}
}

func renderExprPolyline(lane string, dur int64, points map[int64]float64) string {
	ticks := make([]int64, 0, len(points))
	for t := range points {
		ticks = append(ticks, t)
	}
	sort.Slice(ticks, func(i, j int) bool { return ticks[i] < ticks[j] })
	out := make([]string, 0, len(ticks))
	for _, t := range ticks {
		x := 100.0 * float64(t) / float64(dur)
		y := (1.0 - exprNormFromValue(lane, points[t])) * 100.0
		out = append(out, strconv.FormatFloat(x, 'f', 2, 64)+","+strconv.FormatFloat(y, 'f', 2, 64))
	}
	return strings.Join(out, " ")
}

func moveExprDraw(ed *exprDrag, event js.Value) {
	tick := exprTickAtX(ed, event.Get("clientX").Float())
	val := exprValueAtY(ed.lane, event.Get("clientY").Float(), ed.top, ed.height)
	paintExprSegment(ed, ed.lastTick, ed.lastVal, tick, val)
	ed.lastTick = tick
	ed.lastVal = val
}

// restoreExprDraw puts every target's confirmed SVG curve back, discarding
// the unconfirmed stroke preview.
func restoreExprDraw(ed *exprDrag) {
	for i := range ed.targets {
		note := &ed.targets[i]
		if workspacePresent(note.polyline) && note.original != "" {
			note.polyline.Call("setAttribute", "points", note.original)
		}
	}
}

// reduceExprSamples fits samples into the 1024-sample intent limit without
// losing musical shape: each note's first and last samples and its minimum
// and maximum values are always kept, and the remaining budget is spent
// evenly. It reports false when even those required samples cannot fit, in
// which case the stroke is refused rather than thinned unfaithfully.
func reduceExprSamples(samples []exprSample) ([]exprSample, bool) {
	const limit = 1024
	if len(samples) <= limit {
		return samples, true
	}
	first := map[int]int{}
	last := map[int]int{}
	minAt := map[int]int{}
	maxAt := map[int]int{}
	for i, sample := range samples {
		if _, ok := first[sample.NoteIndex]; !ok {
			first[sample.NoteIndex] = i
			minAt[sample.NoteIndex] = i
			maxAt[sample.NoteIndex] = i
		}
		last[sample.NoteIndex] = i
		if sample.Value < samples[minAt[sample.NoteIndex]].Value {
			minAt[sample.NoteIndex] = i
		}
		if sample.Value > samples[maxAt[sample.NoteIndex]].Value {
			maxAt[sample.NoteIndex] = i
		}
	}
	keep := map[int]bool{}
	for _, index := range first {
		keep[index] = true
	}
	for _, index := range last {
		keep[index] = true
	}
	for _, index := range minAt {
		keep[index] = true
	}
	for _, index := range maxAt {
		keep[index] = true
	}
	if len(keep) > limit {
		return nil, false
	}
	var rest []int
	for i := range samples {
		if !keep[i] {
			rest = append(rest, i)
		}
	}
	budget := limit - len(keep)
	if budget < len(rest) {
		picked := map[int]bool{}
		for i := 0; i < budget; i++ {
			picked[rest[int(float64(i)*float64(len(rest))/float64(budget))]] = true
		}
		for index := range picked {
			keep[index] = true
		}
	}
	out := make([]exprSample, 0, limit)
	for i, sample := range samples {
		if keep[i] {
			out = append(out, sample)
		}
	}
	return out, true
}

func commitExprDraw(ed *exprDrag) {
	if len(ed.touched) == 0 {
		return
	}
	form := rollExprForm(ed.grid)
	if !workspacePresent(form) {
		// Nothing can save this stroke; show the confirmed curve again.
		restoreExprDraw(ed)
		return
	}
	var samples []exprSample
	for i := range ed.targets {
		if !ed.touched[i] {
			continue
		}
		note := &ed.targets[i]
		ticks := make([]int64, 0, len(note.drawn))
		for t := range note.drawn {
			ticks = append(ticks, t)
		}
		sort.Slice(ticks, func(a, b int) bool { return ticks[a] < ticks[b] })
		start, end, pitch := note.start, note.end, note.pitch
		for _, t := range ticks {
			// Carry the captured onset, end and stored pitch with every
			// sample, so the stroke is refused whole if a queued note
			// change moved another note into this index meanwhile.
			samples = append(samples, exprSample{NoteIndex: note.index, Tick: t, Value: note.drawn[t], NoteTick: &start, NoteEndTick: &end, NotePitch: &pitch})
		}
	}
	if len(samples) > 1024 {
		reduced, ok := reduceExprSamples(samples)
		if !ok {
			restoreExprDraw(ed)
			return
		}
		samples = reduced
	}
	if len(samples) == 0 {
		restoreExprDraw(ed)
		return
	}
	raw, err := json.Marshal(samples)
	if err != nil {
		restoreExprDraw(ed)
		return
	}
	workspaceField(form, "lane").Set("value", ed.lane)
	workspaceField(form, "samples").Set("value", string(raw))
	form.Call("requestSubmit")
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
