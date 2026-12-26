//go:build js && wasm

package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"syscall/js"

	"m31labs.dev/cicada/internal/warp"
	"m31labs.dev/cicada/workstation/internal/warpview"
)

// All gestures edit the same draft field. Only Save warp submits a revision.
func bindClipWarp(eb *eventBinder, document js.Value) func() {
	var pin js.Value
	var pointer int
	var origin float64
	var start int64
	status := func(panel js.Value, message string) {
		panel.Call("querySelector", "[data-warp-status]").Set("textContent", message)
	}
	field := func(panel js.Value) js.Value { return panel.Call("querySelector", "input[name=warpMap]") }
	load := func(panel js.Value) (warp.Map, bool) {
		m, err := warp.Parse(field(panel).Get("value").String(), placementTicks(panel, "data-frames"))
		if err != nil {
			status(panel, err.Error())
			return nil, false
		}
		return m, true
	}
	timing := func(panel js.Value) (warp.Grid, bool) {
		var g warp.Grid
		if err := json.Unmarshal([]byte(workspaceAttr(panel, "data-timing")), &g); err != nil || !g.Valid() {
			status(panel, "Refresh Studio to reload the tempo grid.")
			return g, false
		}
		return g, true
	}
	drawRuler := func(panel js.Value, g warp.Grid, duration int64) {
		v := panel.Call("querySelector", "[name=warpGrid]").Get("value").String()
		panel.Call("querySelector", ".warp-ruler").Call("setAttribute", "d", warpview.Ruler(g, duration, v))
	}
	preview := bindWarpPreview(eb, document, status)
	newPin := func(wave js.Value, src int64) js.Value {
		key := strconv.FormatInt(src, 10)
		node := createEl(document, "button", "")
		node.Set("type", "button")
		node.Set("className", "warp-pin")
		node.Call("setAttribute", "data-warp-pin", key)
		node.Call("setAttribute", "aria-label", "Move frame "+key)
		wave.Call("appendChild", node)
		return node
	}
	update := func(panel js.Value, m warp.Map, message string) {
		text := m.String()
		if _, err := warp.Parse(text, placementTicks(panel, "data-frames")); err != nil {
			status(panel, err.Error())
			return
		}
		preview.stop()
		field(panel).Set("value", text)
		rate := placementTicks(panel, "data-rate")
		duration := float64(m.Duration()) / float64(rate)
		g, ok := timing(panel)
		if !ok {
			return
		}
		drawRuler(panel, g, m.Duration())
		panel.Call("querySelector", "[name=warpBeats]").Set("value", strconv.FormatFloat(g.Beats(m.Duration()), 'f', 7, 64))
		wave := panel.Call("querySelector", ".warp-wave")
		svg := wave.Call("querySelector", "[data-envelope]")
		svg.Call("querySelector", ".warp-draft").Call("setAttribute", "d", warpview.Path(workspaceAttr(svg, "data-envelope"), m))
		detected := make(map[int64]bool)
		for raw := range strings.SplitSeq(workspaceAttr(panel, "data-hits"), ",") {
			if v, err := strconv.ParseInt(raw, 10, 64); err == nil {
				detected[v] = true
			}
		}
		visible := make(map[int64]bool)
		show := func(node js.Value, src int64, pinned bool) {
			pos := m.Frame(src)
			node.Call("setAttribute", "aria-pressed", strconv.FormatBool(pinned))
			node.Set("title", fmt.Sprintf("Frame %d → %d", src, pos))
			node.Get("style").Set("left", fmt.Sprintf("%.6f%%", 100*float64(pos)/float64(m.Duration())))
			visible[src] = true
		}
		nodes := panel.Call("querySelectorAll", "[data-warp-pin]")
		for i := 0; i < nodes.Length(); i++ {
			node := nodes.Index(i)
			src := placementTicks(node, "data-warp-pin")
			_, found := slices.BinarySearchFunc(m, src, func(p warp.Point, n int64) int { return cmp.Compare(p.Source, n) })
			if !found && !detected[src] {
				node.Call("remove")
				continue
			}
			show(node, src, found)
		}
		for _, p := range m[1 : len(m)-1] {
			if len(visible) >= 256 {
				break
			}
			if !visible[p.Source] {
				show(newPin(wave, p.Source), p.Source, true)
			}
		}
		status(panel, fmt.Sprintf("%.3f seconds · %s", duration, message))
	}
	move := func(node js.Value, target int64, remove bool) {
		panel := elClosest(node, ".clip-warp")
		m, ok := load(panel)
		if !ok {
			return
		}
		panel.Call("removeAttribute", "data-before-snap")
		source := placementTicks(node, "data-warp-pin")
		m, err := m.Pin(source, target, remove)
		if err != nil {
			status(panel, err.Error())
			return
		}
		if remove {
			update(panel, m, "Pin released")
			return
		}
		update(panel, m, fmt.Sprintf("Frame %d → %d", source, m.Frame(source)))
	}
	eb.capture(document, "dblclick", func(e js.Value) {
		wave := elClosest(e.Get("target"), ".clip-warp .warp-wave")
		if !workspacePresent(wave) || workspacePresent(elClosest(e.Get("target"), "[data-warp-pin]")) {
			return
		}
		workspaceStop(e)
		panel := elClosest(wave, ".clip-warp")
		m, ok := load(panel)
		if !ok {
			return
		}
		rect := wave.Call("getBoundingClientRect")
		width := rect.Get("width").Float()
		if width <= 0 {
			return
		}
		target := int64(math.Round((e.Get("clientX").Float() - rect.Get("left").Float()) * float64(m.Duration()) / width))
		source := m.Source(target)
		m, err := m.Pin(source, target, false)
		if err != nil {
			status(panel, err.Error())
			return
		}
		if wave.Call("querySelectorAll", "[data-warp-pin]").Length() >= 256 {
			status(panel, "All 256 handles are visible. Use the frame pairs to add pins.")
			return
		}
		panel.Call("removeAttribute", "data-before-snap")
		update(panel, m, fmt.Sprintf("Frame %d pinned", source))
		if node := wave.Call("querySelector", fmt.Sprintf(`[data-warp-pin="%d"]`, source)); workspacePresent(node) {
			node.Call("focus")
		}
	})
	eb.capture(document, "pointerdown", func(e js.Value) {
		node := elClosest(e.Get("target"), "[data-warp-pin]")
		if !workspacePresent(node) || e.Get("button").Int() != 0 {
			return
		}
		m, ok := load(elClosest(node, ".clip-warp"))
		if !ok {
			return
		}
		workspaceStop(e)
		pin = node
		pointer = e.Get("pointerId").Int()
		origin = e.Get("clientX").Float()
		start = m.Frame(placementTicks(node, "data-warp-pin"))
		pin.Call("focus")
		pin.Call("setPointerCapture", pointer)
	})
	eb.on(document, "pointermove", func(e js.Value) {
		if !workspacePresent(pin) || e.Get("pointerId").Int() != pointer || !pin.Get("isConnected").Bool() {
			return
		}
		m, ok := load(elClosest(pin, ".clip-warp"))
		if !ok {
			return
		}
		width := pin.Get("parentElement").Call("getBoundingClientRect").Get("width").Float()
		if width > 0 {
			move(pin, start+int64(math.Round((e.Get("clientX").Float()-origin)*float64(m.Duration())/width)), false)
		}
	})
	for _, name := range []string{"pointerup", "lostpointercapture", "pointercancel"} {
		eb.on(document, name, func(e js.Value) {
			if workspacePresent(pin) && e.Get("pointerId").Int() == pointer {
				pin = js.Undefined()
			}
		})
	}
	eb.capture(document, "keydown", func(e js.Value) {
		node := elClosest(e.Get("target"), "[data-warp-pin]")
		if !workspacePresent(node) {
			return
		}
		panel := elClosest(node, ".clip-warp")
		m, ok := load(panel)
		if !ok {
			return
		}
		step := placementTicks(panel, "data-rate") / 1000
		if e.Get("shiftKey").Bool() {
			step = 1
		}
		key := e.Get("key").String()
		switch key {
		case "ArrowLeft":
			step = -step
		case "ArrowRight":
		case "Delete", "Backspace":
			workspaceStop(e)
			move(node, 0, true)
			return
		default:
			return
		}
		workspaceStop(e)
		move(node, m.Frame(placementTicks(node, "data-warp-pin"))+step, false)
	})
	eb.on(document, "change", func(e js.Value) {
		input := e.Get("target")
		if elMatches(input, ".clip-warp [name=warpGrid]") {
			panel := elClosest(input, ".clip-warp")
			g, ok := timing(panel)
			if !ok {
				return
			}
			if m, ok := load(panel); ok {
				drawRuler(panel, g, m.Duration())
			}
			return
		}
		if !elMatches(input, ".clip-warp input[name=warpMap]") {
			return
		}
		panel := elClosest(input, ".clip-warp")
		panel.Call("removeAttribute", "data-before-snap")
		if m, ok := load(panel); ok {
			update(panel, m, "Map updated")
		}
	})
	eb.on(document, "click", func(e js.Value) {
		node := elClosest(e.Get("target"), "[data-warp-snap],[data-warp-stretch]")
		if !workspacePresent(node) {
			return
		}
		panel := elClosest(node, ".clip-warp")
		m, ok := load(panel)
		if !ok {
			return
		}
		get := func(name string) string { return panel.Call("querySelector", "[name="+name+"]").Get("value").String() }
		g, ok := timing(panel)
		if !ok {
			return
		}
		if elMatches(node, "[data-warp-stretch]") {
			beats, err := strconv.ParseFloat(get("warpBeats"), 64)
			if err != nil || !(beats > 0 && beats <= 1000000) {
				status(panel, "Enter a positive length in beats.")
				return
			}
			end, err := g.Frames(beats)
			if err != nil {
				status(panel, err.Error())
				return
			}
			m, err = m.Fit(end)
			if err != nil {
				status(panel, err.Error())
				return
			}
			panel.Call("removeAttribute", "data-before-snap")
			update(panel, m, "Length preview. Save warp to apply.")
			return
		}
		if before := workspaceAttr(panel, "data-before-snap"); before != "" {
			previous, err := warp.Parse(before, placementTicks(panel, "data-frames"))
			if err != nil {
				status(panel, err.Error())
				return
			}
			m = previous
		} else {
			panel.Call("setAttribute", "data-before-snap", m.String())
		}
		var hits []int64
		for raw := range strings.SplitSeq(workspaceAttr(panel, "data-hits"), ",") {
			if v, err := strconv.ParseInt(raw, 10, 64); err == nil {
				hits = append(hits, v)
			}
		}
		division := get("warpGrid")
		strength, err := strconv.Atoi(get("warpStrength"))
		if err != nil {
			status(panel, "Enter a strength from 0 to 100.")
			return
		}
		proposal, details, err := g.Snap(m, hits, division, strength)
		if err != nil {
			status(panel, err.Error())
			return
		}
		moved, skipped := 0, 0
		for _, h := range details {
			if h.Status == "moved" {
				moved++
			}
			if h.Status == "skipped" {
				skipped++
			}
		}
		if moved == 0 {
			proposal = m
		}
		update(panel, proposal, fmt.Sprintf("%d moved · %d skipped · Save warp to apply", moved, skipped))
	})
	return preview.close
}
