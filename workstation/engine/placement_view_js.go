//go:build js && wasm

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"syscall/js"
	"time"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/workstation/control"
)

var placementViewPublisher = &sharedLoop{start: func(ctx context.Context) { go runPlacementView(ctx) }}

type placementView struct {
	zoom, snap          string
	brush               string
	drawTool            bool
	follow, copyDrag    bool
	root, scroll, world js.Value
	width, left         float64
	stored              placementViewPreference
	key                 string
	paused, playing     bool
	expectedLeft        float64
	meter               seq.MeterMap
	signature           string
	loopBand            js.Value
	loopStart, loopEnd  int64
	loopTicks           int64
	loopName            string
	wheelCallback       js.Func
	wheelDelta          float64
	wheelAt             time.Time
	// Draw cache: while stopped, most 50ms draws change nothing, yet each
	// used to force layout (getBoundingClientRect) and rewrite attributes.
	// Geometry is re-measured only when the world element changes or a
	// second has passed; playhead writes only when ready/playing/tick move.
	lastWorld        js.Value
	cachedLabel      float64
	cachedWorldWidth float64
	lastMeasure      time.Time
	lastReady        bool
	lastPlaying      bool
	lastTick         int64
	hasDrawn         bool
}

// Session preferences keep a working viewport through ordinary form returns
// and Undo. The loopback origin scopes them to this project/window session.
type placementViewPreference struct {
	Zoom   string
	Snap   string
	Copy   bool
	Draw   bool
	Brush  string
	Follow bool
	Scroll float64
}

const placementViewStorage = "cicada-placement-view"

func readPlacementViewPreference(key string, meter seq.MeterMap) (p placementViewPreference) {
	p.Zoom = "48"
	// A scene song opens fitted to the window, except on a phone-width
	// window, where a whole song would leave section names a letter wide.
	if key == "cicada-scene-view" && js.Global().Get("innerWidth").Float() > 799 {
		p.Zoom = "fit"
	}
	p.Snap = "240"
	defer func() { _ = recover() }()
	raw := js.Global().Get("sessionStorage").Call("getItem", key)
	if raw.Type() == js.TypeString {
		_ = json.Unmarshal([]byte(raw.String()), &p)
	}
	switch p.Zoom {
	case "fit", "48", "96", "192", "384":
	default:
		p.Zoom = "48"
	}
	p.Snap = normalizedPlacementSnapFor(p.Snap, meter)
	if p.Scroll < 0 || math.IsNaN(p.Scroll) || math.IsInf(p.Scroll, 0) {
		p.Scroll = 0
	}
	return
}
func (v *placementView) remember() {
	defer func() { _ = recover() }()
	if !workspacePresent(v.scroll) || v.scroll.Call("getClientRects").Length() == 0 {
		return
	}
	v.left = v.scroll.Get("scrollLeft").Float()
	p := placementViewPreference{Zoom: v.zoom, Snap: v.snap, Copy: v.copyDrag, Draw: v.drawTool, Brush: v.brush, Follow: v.follow, Scroll: v.left}
	if p == v.stored {
		return
	}
	v.stored = p
	data, _ := json.Marshal(p)
	js.Global().Get("sessionStorage").Call("setItem", v.key, string(data))
}

func (v *placementView) find() bool {
	document := js.Global().Get("document")
	if shell := document.Call("getElementById", "studio-shell"); workspacePresent(shell) && workspaceAttr(shell, "data-score-focused") == "true" {
		return false
	}
	root := document.Call("querySelector", "[data-placement-navigation], [data-scene-navigation]")
	if !workspacePresent(root) || root.Call("getClientRects").Length() == 0 {
		return false
	}
	changed := !workspacePresent(v.root) || !v.root.Equal(root)
	v.root = root
	if signature := workspaceAttr(root, "data-timeline-meter"); signature != v.signature {
		v.signature, v.meter = signature, arrangementMeter(signature)
		if v.snap != "" {
			v.snap = normalizedPlacementSnapFor(v.snap, v.meter)
		}
	}
	key := placementViewStorage
	scrollSelector, worldSelector := ".placement-scroll", ".placement-timeline"
	if root.Call("hasAttribute", "data-scene-navigation").Bool() {
		key = "cicada-scene-view"
		scrollSelector, worldSelector = ".timeline", ".scene-timeline"
	}
	if key != v.key {
		p := readPlacementViewPreference(key, v.meter)
		v.key, v.zoom, v.snap, v.copyDrag, v.follow, v.left, v.stored = key, p.Zoom, p.Snap, p.Copy, p.Follow, p.Scroll, p
		v.drawTool, v.brush = p.Draw, p.Brush
		v.paused, v.playing = false, false
	}
	scroll := root.Call("querySelector", scrollSelector)
	if !workspacePresent(v.scroll) || !v.scroll.Equal(scroll) {
		if workspacePresent(v.scroll) {
			v.scroll.Call("removeEventListener", "wheel", v.wheelCallback)
		}
		v.scroll = scroll
		v.scroll.Call("addEventListener", "wheel", v.wheelCallback, map[string]any{"passive": false})
	}
	v.world = root.Call("querySelector", worldSelector)
	restore := changed || !root.Call("hasAttribute", "data-placement-navigation-ready").Bool()
	if restore {
		root.Call("setAttribute", "data-placement-navigation-ready", "")
	}
	zoom := root.Call("querySelector", "[name=placementZoom]")
	if restore && zoom.Get("value").String() != v.zoom {
		zoom.Set("value", v.zoom)
	}
	follow := root.Call("querySelector", "[name=placementFollow]")
	if restore && follow.Get("checked").Bool() != v.follow {
		follow.Set("checked", v.follow)
	}
	if restore {
		v.showArrangeTool()
		if snap := root.Call("querySelector", "[name=placementSnap]"); workspacePresent(snap) {
			snap.Set("value", v.snap)
		}
		if copy := root.Call("querySelector", "[name=placementCopy]"); workspacePresent(copy) {
			copy.Set("checked", v.copyDrag)
		}
		v.showPause()
	}
	if changed || v.width != v.scroll.Get("clientWidth").Float() || workspaceAttr(v.world, "data-placement-zoom") != v.zoom {
		v.scale(false)
	}
	if restore {
		v.setScroll(v.left)
	}
	return true
}

func (v *placementView) labelWidth() float64 {
	return v.world.Call("querySelector", ".placement-track, .timeline-track").Call("getBoundingClientRect").Get("width").Float()
}

func (v *placementView) bars() float64 {
	return math.Max(1, float64(placementTicks(v.root, "data-placement-bars")))
}

func (v *placementView) scale(preserve bool, anchors ...float64) {
	width := v.scroll.Get("clientWidth").Float()
	label := v.labelWidth()
	old := v.world.Call("getBoundingClientRect").Get("width").Float() - label
	anchor := (width - label) / 2
	if len(anchors) > 0 {
		anchor = anchors[0]
	}
	center := 0.
	if preserve && old > 0 {
		center = (v.scroll.Get("scrollLeft").Float() + anchor) / old
	}
	barWidth, _ := strconv.ParseFloat(v.zoom, 64)
	if v.zoom == "fit" {
		barWidth = math.Max(.000001, (width-label)/v.bars())
	}
	v.world.Get("style").Call("setProperty", "--placement-bar-width", fmt.Sprintf("%.6fpx", barWidth))
	v.world.Call("setAttribute", "data-placement-zoom", v.zoom)
	// Keep bar numbers legible when the entire song is fitted on a phone.
	stride := int64(math.Max(1, math.Ceil(32/barWidth)))
	labels := v.world.Call("querySelectorAll", "[data-placement-bar]")
	for i := 0; i < labels.Length(); i++ {
		node := labels.Index(i)
		node.Set("hidden", (placementTicks(node, "data-placement-bar")-1)%stride != 0)
	}
	v.width = width
	if v.zoom == "fit" {
		v.setScroll(0)
	} else if preserve {
		newWidth := v.world.Call("getBoundingClientRect").Get("width").Float() - v.labelWidth()
		v.setScroll(math.Max(0, center*newWidth-anchor))
	}
}

func (v *placementView) setScroll(left float64) {
	v.scroll.Set("scrollLeft", left)
	v.expectedLeft = v.scroll.Get("scrollLeft").Float()
}

func (v *placementView) showPause() {
	if !workspacePresent(v.root) {
		return
	}
	control := v.root.Call("querySelector", "[name=placementFollow]")
	if !workspacePresent(control) {
		return
	}
	text := "Follow song"
	if v.paused && v.follow {
		control.Call("setAttribute", "data-follow-paused", "")
		text = "Follow (paused)"
	} else {
		control.Call("removeAttribute", "data-follow-paused")
	}
	// The label is optional markup: a page without it must not stop the engine.
	if label := v.root.Call("querySelector", "[data-follow-label]"); workspacePresent(label) {
		label.Set("textContent", text)
	}
}

func (v *placementView) pauseFollow() {
	if v.follow {
		v.paused = true
		v.showPause()
	}
}

func (v *placementView) stopFollow() {
	v.follow = false
	v.paused = false
	v.showPause()
	if workspacePresent(v.root) {
		v.root.Call("querySelector", "[name=placementFollow]").Set("checked", false)
	}
}

func (v *placementView) event(event js.Value) {
	target := event.Get("target")
	if !workspacePresent(target) || target.Get("closest").Type() != js.TypeFunction {
		return
	}
	drawTarget := target.Call("closest", "[data-draw-track]")
	if event.Get("type").String() == "click" && !workspacePresent(drawTarget) && !workspacePresent(target.Call("closest", "[data-placement-view]")) {
		return
	}
	value, checked := workspaceString(target, "value"), target.Get("checked")
	root := target.Call("closest", "[data-placement-navigation], [data-scene-navigation]")
	if !workspacePresent(root) {
		return
	}
	if (!workspacePresent(v.root) || !root.Equal(v.root)) && !v.find() {
		return
	}
	if v.drawTool && workspacePresent(drawTarget) && !workspacePresent(root.Call("querySelector", ".placement-selection[open]")) && (event.Get("type").String() == "click" || event.Get("type").String() == "keydown" && event.Get("key").String() == "Enter" && target.Equal(drawTarget)) {
		workspaceStop(event)
		if !event.Get("repeat").Truthy() {
			v.paintPattern(event, drawTarget)
		}
		return
	}
	switch event.Get("type").String() {
	case "input", "change":
		switch workspaceAttr(target, "name") {
		case "arrangeTool":
			v.drawTool = value == "draw"
			if group := root.Call("querySelector", ".placement-selection[open]"); v.drawTool && workspacePresent(group) {
				group.Set("open", false)
			}
			v.showArrangeTool()
		case "arrangeBrush":
			v.brush = value
			v.showArrangeTool()
		case "placementZoom":
			v.zoom = value
			target.Set("value", value)
			v.scale(true)
		case "placementSnap":
			v.snap = normalizedPlacementSnapFor(value, v.meter)
			target.Set("value", v.snap)
		case "placementCopy":
			v.copyDrag = checked.Type() == js.TypeBoolean && checked.Bool()
		case "placementFollow":
			if v.paused && v.follow {
				v.follow = true
			} else {
				v.follow = checked.Type() == js.TypeBoolean && checked.Bool()
			}
			v.paused = false
			v.showPause()
			target.Set("checked", v.follow)
		}
	case "click":
		button := target.Call("closest", "[data-placement-view]")
		if !workspacePresent(button) {
			return
		}
		switch workspaceAttr(button, "data-placement-view") {
		case "fit":
			v.zoom = "fit"
			v.root.Call("querySelector", "[name=placementZoom]").Set("value", v.zoom)
			v.scale(false)
		case "selected", "zoom-clip":
			block := root.Call("querySelector", "[data-placement-selected=true]")
			ticks := float64(placementTicks(root, "data-timeline-ticks"))
			if workspacePresent(block) && ticks > 0 {
				v.stopFollow()
				length := float64(placementTicks(block, "data-placement-length"))
				available := v.scroll.Get("clientWidth").Float() - v.labelWidth()
				zoomClip := workspaceAttr(button, "data-placement-view") == "zoom-clip"
				if zoomClip {
					v.zoom = placementClipZoom(length*v.bars()/ticks, v.bars(), available)
					v.root.Call("querySelector", "[name=placementZoom]").Set("value", v.zoom)
					v.scale(false)
				}
				width := v.world.Call("getBoundingClientRect").Get("width").Float() - v.labelWidth()
				margin := 16.
				if zoomClip {
					margin = math.Max(0, (available-length*width/ticks)/2)
				}
				v.setScroll(float64(placementTicks(block, "data-placement-at"))*width/ticks - margin)
			}
		}
	case "wheel":
		if workspacePresent(target.Call("closest", ".placement-scroll, .timeline")) {
			if event.Get("ctrlKey").Bool() || event.Get("metaKey").Bool() {
				event.Call("preventDefault")
				v.pauseFollow()
				delta := event.Get("deltaY").Float()
				now := time.Now()
				if now.Sub(v.wheelAt) > 300*time.Millisecond || delta*v.wheelDelta < 0 {
					v.wheelDelta = 0
				}
				v.wheelAt = now
				v.wheelDelta += delta
				for math.Abs(v.wheelDelta) >= 100 {
					direction := math.Copysign(1, v.wheelDelta)
					v.wheelDelta -= direction * 100
					fit := math.Max(.000001, (v.scroll.Get("clientWidth").Float()-v.labelWidth())/v.bars())
					v.zoom = nextPlacementZoom(v.zoom, fit, direction < 0)
					v.root.Call("querySelector", "[name=placementZoom]").Set("value", v.zoom)
					rect := v.scroll.Call("getBoundingClientRect")
					anchor := event.Get("clientX").Float() - rect.Get("left").Float() - v.labelWidth()
					v.scale(true, anchor)
				}
			}
		}
	case "scroll":
		if target.Equal(v.scroll) && math.Abs(v.scroll.Get("scrollLeft").Float()-v.expectedLeft) > 0.5 {
			v.pauseFollow()
			v.expectedLeft = v.scroll.Get("scrollLeft").Float()
		}

	}
	v.remember()
}

// The native listening selection owns the highlight, including after Pause,
// an edit to a marker, or a loop started from another control.
func (v *placementView) showLoop(r *control.PlaybackRange, ready bool) {
	band := v.root.Call("querySelector", ".placement-loop-range")
	if !workspacePresent(band) {
		return
	}
	var start, end int64
	name := ""
	if ready && r != nil && r.Loop && (r.Kind == "section" || r.Kind == "range" || r.Kind == "placement") {
		start, end = r.Start, r.End
		if r.Kind == "section" {
			name = r.Name
		}
	}
	timelineTicks := placementTicks(v.root, "data-timeline-ticks")
	if band.Equal(v.loopBand) && start == v.loopStart && end == v.loopEnd && name == v.loopName && timelineTicks == v.loopTicks {
		return
	}
	v.loopBand, v.loopStart, v.loopEnd, v.loopName, v.loopTicks = band, start, end, name, timelineTicks
	ticks := float64(timelineTicks)
	if end > start && ticks > 0 {
		band.Get("style").Set("left", fmt.Sprintf("%.6f%%", 100*float64(start)/ticks))
		band.Get("style").Set("width", fmt.Sprintf("%.6f%%", 100*float64(end-start)/ticks))
		band.Set("hidden", false)
	} else {
		band.Set("hidden", true)
	}
	if name != "" {
		// Sync when the native target changes. Leave a pending choice in the
		// picker alone while the same section continues playing.
		panel := v.root.Call("closest", "#arrangement")
		if workspacePresent(panel) {
			picker := panel.Call("querySelector", ".session-listening [name=section]")
			if workspacePresent(picker) {
				picker.Set("value", name)
			}
		}
	}
	buttons := v.root.Call("querySelectorAll", "[data-loop-section]")
	for i := 0; i < buttons.Length(); i++ {
		button := buttons.Index(i)
		if name != "" && workspaceAttr(button, "data-loop-section") == name {
			button.Call("setAttribute", "aria-current", "true")
		} else {
			button.Call("removeAttribute", "aria-current")
		}
	}
}

func (v *placementView) draw() {
	if !v.find() {
		return
	}
	update := nativePlayback.Get()
	line := v.root.Call("querySelector", "[data-placement-playhead]")
	head := update.State.Playhead(v.meter)
	if update.Ready {
		if head.Playing && !v.playing {
			v.paused = false
			v.showPause()
		}
		v.playing = head.Playing
	}
	ready := update.Ready && time.Since(update.At) < time.Second && head.ClockFresh(time.Since(update.At), time.Second)
	worldChanged := !v.hasDrawn || !workspacePresent(v.lastWorld) || !v.lastWorld.Equal(v.world)
	measureDue := !v.hasDrawn || worldChanged || v.lastMeasure.IsZero() || time.Since(v.lastMeasure) >= time.Second
	changed := !v.hasDrawn || ready != v.lastReady || head.Playing != v.lastPlaying || worldChanged || measureDue
	v.showLoop(head.Range, ready)
	if line.Get("hidden").Bool() == ready {
		line.Set("hidden", !ready)
	}
	if !ready {
		status := v.root.Call("querySelector", "[data-placement-playback-status]")
		if changed {
			status.Call("setAttribute", "data-playback-unavailable", "")
		}
		text := "Playback position unavailable"
		if update.At.IsZero() {
			text = "Connecting to playback…"
		}
		if status.Get("textContent").String() != text {
			status.Set("textContent", text)
		}
		v.lastReady, v.lastPlaying, v.lastTick, v.hasDrawn = ready, head.Playing, 0, true
		v.lastWorld = v.world
		if changed || head.Playing {
			v.remember()
		}
		return
	}
	ticks := float64(placementTicks(v.root, "data-timeline-ticks"))
	if ticks <= 0 {
		return
	}
	tick := math.Min(ticks, math.Max(0, head.At(time.Since(update.At))))
	tickInt := int64(tick)
	changed = changed || tickInt != v.lastTick
	// Geometry forces layout, so it is re-measured only on a world change or
	// once a second; steady-state draws reuse the cached label and width.
	if measureDue {
		v.cachedLabel = v.labelWidth()
		v.cachedWorldWidth = v.world.Call("getBoundingClientRect").Get("width").Float()
		v.lastWorld = v.world
		v.lastMeasure = time.Now()
	}
	label := v.cachedLabel
	width := v.cachedWorldWidth - label
	x := label + width*placementPlayheadFraction(tick, ticks)
	if changed {
		leftStyle := fmt.Sprintf("%.3fpx", x)
		if line.Get("style").Get("left").String() != leftStyle {
			line.Get("style").Set("left", leftStyle)
		}
		line.Call("setAttribute", "data-playhead-tick", strconv.FormatInt(tickInt, 10))
	}
	bar, beat, step, _ := v.meter.Position(tickInt)
	text := fmt.Sprintf("%s · @%d.%d.%d", map[bool]string{true: "Playing", false: "Stopped"}[head.Playing], bar, beat, step)
	status := v.root.Call("querySelector", "[data-placement-playback-status]")
	if changed {
		status.Call("removeAttribute", "data-playback-unavailable")
	}
	if status.Get("textContent").String() != text {
		status.Set("textContent", text)
	}
	if v.follow && !v.paused && head.Playing {
		left := v.scroll.Get("scrollLeft").Float()
		if x < left+label || x > left+v.width-24 {
			v.setScroll(math.Max(0, x-label-24))
		}
	}
	v.lastReady, v.lastPlaying, v.lastTick, v.hasDrawn = ready, head.Playing, tickInt, true
	if changed || head.Playing {
		v.remember()
	}
}

func runPlacementView(ctx context.Context) {
	releasePlayback := playbackPublisher.acquire()
	defer releasePlayback()
	v := &placementView{}
	document := js.Global().Get("document")
	callback := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if ctx.Err() == nil && len(args) > 0 {
			v.event(args[0])
		}
		return nil
	})
	v.wheelCallback = callback
	for _, name := range []string{"click", "keydown", "input", "change", "scroll"} {
		document.Call("addEventListener", name, callback, map[string]any{"capture": true, "passive": false})
	}
	defer func() {
		if workspacePresent(v.scroll) {
			v.scroll.Call("removeEventListener", "wheel", callback)
		}
		for _, name := range []string{"click", "keydown", "input", "change", "scroll"} {
			document.Call("removeEventListener", name, callback, true)
		}
		callback.Release()
	}()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		if !document.Get("hidden").Bool() {
			v.draw()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
