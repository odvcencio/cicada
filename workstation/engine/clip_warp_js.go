//go:build js && wasm

package main

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"syscall/js"

	"m31labs.dev/cicada/internal/warp"
)

// All gestures edit the same draft field. Only Save warp submits a revision.
func bindClipWarp(eb *eventBinder, document js.Value) {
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
	update := func(panel js.Value, m warp.Map, message string) {
		text := m.String()
		if _, err := warp.Parse(text, placementTicks(panel, "data-frames")); err != nil {
			status(panel, err.Error())
			return
		}
		field(panel).Set("value", text)
		rate := placementTicks(panel, "data-rate")
		duration := float64(m.Duration()) / float64(rate)
		beats := duration * float64(placementTicks(panel, "data-tempo")) / 60000
		panel.Call("querySelector", "[name=warpBeats]").Set("value", strconv.FormatFloat(beats, 'f', 5, 64))
		nodes := panel.Call("querySelectorAll", "[data-warp-pin]")
		for i := 0; i < nodes.Length(); i++ {
			node := nodes.Index(i)
			src := placementTicks(node, "data-warp-pin")
			pos := m.Frame(src)
			_, found := slices.BinarySearchFunc(m, src, func(p warp.Point, n int64) int { return int(p.Source - n) })
			node.Call("setAttribute", "aria-pressed", strconv.FormatBool(found))
			node.Set("title", fmt.Sprintf("Frame %d → %d", src, pos))
			node.Get("style").Set("left", fmt.Sprintf("%.6f%%", 100*float64(pos)/float64(m.Duration())))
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
		i, found := slices.BinarySearchFunc(m, source, func(p warp.Point, n int64) int { return int(p.Source - n) })
		if found {
			m = slices.Delete(m, i, i+1)
		}
		if remove {
			update(panel, m, "Pin released")
			return
		}
		a, b := m[i-1], m[i]
		// Stop at the same interval limits that the score reader enforces.
		lo := max(a.Target+(source-a.Source+1)/2, b.Target-2*(b.Source-source))
		hi := min(a.Target+2*(source-a.Source), b.Target-(b.Source-source+1)/2)
		if lo > hi {
			status(panel, "No room between adjacent pins.")
			return
		}
		target = max(lo, min(hi, target))
		m = slices.Insert(m, i, warp.Point{Source: source, Target: target})
		update(panel, m, fmt.Sprintf("Frame %d → %d", source, target))
	}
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
		tempo, rate := int(placementTicks(panel, "data-tempo")), int(placementTicks(panel, "data-rate"))
		if elMatches(node, "[data-warp-stretch]") {
			beats, err := strconv.ParseFloat(get("warpBeats"), 64)
			if err != nil || !(beats > 0 && beats <= 1000000) {
				status(panel, "Enter a positive length in beats.")
				return
			}
			end := int64(math.Round(beats * 60000 * float64(rate) / float64(tempo)))
			previous := m.Duration()
			for i := range m {
				m[i].Target = int64(math.Round(float64(m[i].Target) * float64(end) / float64(previous)))
			}
			panel.Call("removeAttribute", "data-before-snap")
			update(panel, m, "Length preview. Save warp to apply.")
			return
		}
		if before := workspaceAttr(panel, "data-before-snap"); before != "" {
			m, _ = warp.Parse(before, placementTicks(panel, "data-frames"))
		} else {
			panel.Call("setAttribute", "data-before-snap", m.String())
		}
		var hits []int64
		for raw := range strings.SplitSeq(workspaceAttr(panel, "data-hits"), ",") {
			if v, err := strconv.ParseInt(raw, 10, 64); err == nil {
				hits = append(hits, v)
			}
		}
		division, _ := strconv.Atoi(strings.TrimPrefix(get("warpGrid"), "1/"))
		strength, err := strconv.Atoi(get("warpStrength"))
		if err != nil {
			status(panel, "Enter a strength from 0 to 100.")
			return
		}
		proposal, details, err := m.Snap(hits, rate, tempo, division, strength)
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
}
