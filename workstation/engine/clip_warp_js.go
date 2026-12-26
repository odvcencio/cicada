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
	view := func(panel js.Value, duration int64) warpview.Window {
		return warpview.View(duration, placementTicks(panel, "data-view-start"), placementTicks(panel, "data-view-width"))
	}
	var lastSVG js.Value
	var peaks string
	var hits []int64
	envelope := func(panel js.Value) js.Value {
		svg := panel.Call("querySelector", "[data-envelope]")
		if !svg.Equal(lastSVG) {
			lastSVG = svg
			peaks = workspaceAttr(svg, "data-envelope")
			hits = nil
			for raw := range strings.SplitSeq(workspaceAttr(panel, "data-hits"), ",") {
				if v, err := strconv.ParseInt(raw, 10, 64); err == nil {
					hits = append(hits, v)
				}
			}
		}
		return svg
	}
	drawRuler := func(panel js.Value, g warp.Grid, duration int64) {
		v := panel.Call("querySelector", "[name=warpGrid]").Get("value").String()
		panel.Call("querySelector", ".warp-ruler").Call("setAttribute", "d", view(panel, duration).Ruler(g, v))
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
	// Splits use saved source offsets. Keep the draft intact until it has
	// been applied or explicitly reverted, even if the map field is invalid.
	syncDraft := func(panel js.Value) {
		input := field(panel)
		dirty := input.Get("value").String() != input.Get("defaultValue").String() || warpField(panel, "warpLink") != ""
		panel.Call("querySelector", "[data-warp-revert]").Set("disabled", !dirty)
		if split := panel.Call("querySelector", "[data-warp-split]"); workspacePresent(split) {
			sel := panel.Call("querySelector", "[name=at_tick]")
			split.Set("disabled", dirty || sel.Get("value").String() == "")
			if batch := panel.Call("querySelector", "[name=attack_ticks]"); workspacePresent(batch) {
				batch.Set("disabled", dirty || batch.Get("hidden").Bool())
			}
			panel.Call("querySelector", "[data-warp-unsaved]").Set("hidden", !dirty)
		}
	}
	eb.on(document, "input", func(e js.Value) {
		input := e.Get("target")
		if elMatches(input, ".clip-warp input[name=warpMap],.clip-warp select[name=at_tick]") {
			syncDraft(elClosest(input, ".clip-warp"))
		}
	})
	eb.on(document, "focusin", func(e js.Value) {
		input := e.Get("target")
		if !elMatches(input, ".warp-pin") {
			return
		}
		panel := elClosest(input, ".clip-warp")
		sel := panel.Call("querySelector", "[name=at_tick]")
		if !workspacePresent(sel) {
			return
		}
		source := placementTicks(input, "data-warp-pin")
		cut := sel.Call("querySelector", fmt.Sprintf(`[data-cut-source="%d"]`, source))
		if workspacePresent(cut) {
			sel.Set("selectedIndex", cut.Get("index"))
		} else {
			sel.Set("selectedIndex", 0)
		}
		syncDraft(panel)
	})
	// The attack picker follows the visible window. Rebuild only when the
	// range changes. Its tick values always refer to the saved timing.
	drawCuts := func(panel js.Value, w warpview.Window, g warp.Grid) {
		sel := panel.Call("querySelector", "[name=at_tick]")
		if !workspacePresent(sel) {
			return
		}
		if warpField(panel, "warpLink") != "" {
			return // Only saved placements may be split.
		}
		group := panel.Call("querySelector", "[name=linked]")
		linked := workspacePresent(group) && group.Get("value").String() == "1"
		if linked {
			g.FirstCut = placementTicks(group, "data-cut-first")
			g.LastCut = placementTicks(group, "data-cut-last")
			g.EndTick = placementTicks(group, "data-cut-end")
		}
		key := fmt.Sprintf("%d:%d:%t", w.Start, w.End, linked)
		if workspaceAttr(sel, "data-window") == key {
			return
		}
		sel.Call("setAttribute", "data-window", key)
		saved, err := warp.Parse(field(panel).Get("defaultValue").String(), placementTicks(panel, "data-frames"))
		if err != nil {
			return
		}
		cuts := w.Cuts(g, saved, hits)
		if batch := panel.Call("querySelector", "[name=attack_ticks]"); workspacePresent(batch) {
			label, value := warpview.SplitList(cuts)
			batch.Set("textContent", label)
			batch.Set("value", value)
			batch.Set("hidden", value == "")
		}
		selected := sel.Get("value").String()
		sel.Set("length", 1)
		placeholder := sel.Get("options").Index(0)
		placeholder.Set("textContent", "Choose an attack")
		if len(cuts) == 0 {
			placeholder.Set("textContent", "No attack in view")
		}
		which := min(1, len(cuts))
		for i, cut := range cuts {
			opt := createEl(document, "option", cut.Label)
			tick := strconv.FormatInt(cut.Tick, 10)
			opt.Set("value", tick)
			opt.Call("setAttribute", "data-cut-source", strconv.FormatInt(cut.Source, 10))
			sel.Call("appendChild", opt)
			if selected == tick {
				which = i + 1
			}
		}
		sel.Set("selectedIndex", which)
		syncDraft(panel)
	}
	type marker struct {
		el            js.Value
		window        warpview.Window
		position      int64
		pressed, keep bool
	}
	var lastWave, originalSVG js.Value
	var originalWindow warpview.Window
	markers := make(map[int64]*marker)
	update := func(panel js.Value, m warp.Map, message string) {
		// Only validated maps from load, Pin, Fit or SnapWindow reach here.
		// Navigating a view does not need another round trip through text.
		preview.stop()
		if message != "" {
			field(panel).Set("value", m.String())
			syncDraft(panel)
		}
		rate := placementTicks(panel, "data-rate")
		duration := float64(m.Duration()) / float64(rate)
		g, ok := timing(panel)
		if !ok {
			return
		}
		drawRuler(panel, g, m.Duration())
		if message != "" {
			panel.Call("querySelector", "[name=warpBeats]").Set("value", warpview.Decimal(g.Beats(m.Duration())))
		}
		wave := panel.Call("querySelector", ".warp-wave")
		svg := envelope(panel)
		w := view(panel, m.Duration())
		drawCuts(panel, w, g)
		if !originalSVG.Equal(svg) || w != originalWindow {
			svg.Call("querySelector", ".warp-original").Call("setAttribute", "d", w.Original(peaks, m[len(m)-1].Source))
			originalSVG, originalWindow = svg, w
		}
		svg.Call("querySelector", ".warp-draft").Call("setAttribute", "d", w.Path(peaks, m))
		panel.Call("querySelector", "[data-warp-earlier]").Set("disabled", w.Start == 0)
		panel.Call("querySelector", "[data-warp-later]").Set("disabled", w.End >= m.Duration())
		panel.Call("querySelector", "[data-warp-range]").Set("textContent", fmt.Sprintf("%.3f – %.3f s", float64(w.Start)/float64(rate), float64(w.End)/float64(rate)))
		// Keep the projected state beside each control. A one-frame
		// nudge often leaves all the other markers unchanged.
		if !wave.Equal(lastWave) {
			clear(markers)
			lastWave = wave
			nodes := wave.Call("querySelectorAll", "[data-warp-pin]")
			for i, n := 0, nodes.Length(); i < n; i++ {
				node := nodes.Index(i)
				markers[placementTicks(node, "data-warp-pin")] = &marker{el: node}
			}
		}
		handles := w.Handles(m, hits)
		if hint := panel.Call("querySelector", "[data-warp-hint]"); workspacePresent(hint) {
			hint.Set("hidden", len(handles) < warpview.MaxHandles)
		}
		for _, src := range handles {
			item := markers[src]
			if item == nil {
				item = &marker{el: newPin(wave, src)}
				markers[src] = item
			}
			pos := m.Frame(src)
			_, pinned := slices.BinarySearchFunc(m, src, func(p warp.Point, n int64) int { return cmp.Compare(p.Source, n) })
			if item.window.Span() == 0 || item.pressed != pinned {
				item.el.Call("setAttribute", "aria-pressed", strconv.FormatBool(pinned))
			}
			if item.window.Span() == 0 || item.position != pos {
				item.el.Set("title", fmt.Sprintf("Frame %d → %d", src, pos))
			}
			if item.window != w || item.position != pos {
				item.el.Get("style").Set("left", fmt.Sprintf("%.6f%%", 100*w.Fraction(pos)))
			}
			item.window, item.position, item.pressed, item.keep = w, pos, pinned, true
		}
		for src, item := range markers {
			if !item.keep {
				item.el.Call("remove")
				delete(markers, src)
			}
			item.keep = false
		}
		if message != "" {
			status(panel, fmt.Sprintf("%.3f seconds · %s", duration, message))
		}
	}
	redraw := func(panel js.Value, data *warp.Overview) {
		originalSVG = js.Undefined()
		// Keep the saved waveform in the DOM for a synchronous revert.
		if data == nil {
			lastSVG = js.Undefined()
			envelope(panel)
		} else {
			lastSVG = panel.Call("querySelector", "[data-envelope]")
			hits, peaks = data.Attacks, data.Envelope
		}
		panel.Call("querySelector", "[data-warp-count]").Set("textContent", fmt.Sprintf("%d attacks", len(hits)))
		if m, ok := load(panel); ok {
			update(panel, m, "")
		}
	}
	resetGroup, closeGroup := bindWarpGroup(eb, document, preview.stop, syncDraft, redraw, status)
	// A fixed playback viewport keeps the cursor under the pin during drags.
	navigate := func(panel js.Value, delta int64) {
		m, ok := load(panel)
		if !ok {
			return
		}
		rate := float64(placementTicks(panel, "data-rate"))
		viewField := panel.Call("querySelector", "[name=warpView]")
		widthSec, _ := strconv.ParseFloat(strings.TrimSuffix(viewField.Get("value").String(), " s"), 64)
		width := int64(math.Round(widthSec * rate))
		input := panel.Call("querySelector", "[name=warpFrom]")
		seconds, err := strconv.ParseFloat(input.Get("value").String(), 64)
		if err != nil || !(seconds >= 0 && seconds < float64(m[len(m)-1].Source)/rate) {
			status(panel, "Choose a start inside the original clip.")
			return
		}
		first := m.Frame(int64(math.Round(seconds * rate)))
		if delta != 0 {
			current := view(panel, m.Duration())
			first = warpview.View(m.Duration(), current.Start+delta*max(1, current.Span()/2), width).Start
			input.Set("value", warpview.Decimal(float64(m.Source(first))/rate))
		}
		panel.Call("setAttribute", "data-view-start", strconv.FormatInt(first, 10))
		panel.Call("setAttribute", "data-view-width", strconv.FormatInt(width, 10))
		update(panel, m, "")
	}
	move := func(node js.Value, m warp.Map, target int64, remove bool) {
		panel := elClosest(node, ".clip-warp")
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
		w := view(panel, m.Duration())
		target := w.Start + int64(math.Round((e.Get("clientX").Float()-rect.Get("left").Float())*float64(w.Span())/width))
		source := m.Source(target)
		m, err := m.Pin(source, target, false)
		if err != nil {
			status(panel, err.Error())
			return
		}
		if wave.Call("querySelectorAll", "[data-warp-pin]").Length() >= warpview.MaxHandles {
			status(panel, "Zoom in or use the frame pairs to add pins.")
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
			w := view(elClosest(pin, ".clip-warp"), m.Duration())
			pos := start + int64(math.Round((e.Get("clientX").Float()-origin)*float64(w.Span())/width))
			move(pin, m, max(w.Start, min(w.End, pos)), false)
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
			move(node, m, 0, true)
			return
		default:
			return
		}
		workspaceStop(e)
		move(node, m, m.Frame(placementTicks(node, "data-warp-pin"))+step, false)
	})
	eb.on(document, "change", func(e js.Value) {
		input := e.Get("target")
		if elMatches(input, ".clip-warp [name=warpView],.clip-warp [name=warpFrom]") {
			navigate(elClosest(input, ".clip-warp"), 0)
			return
		}
		if elMatches(input, ".clip-warp [name=linked]") {
			panel := elClosest(input, ".clip-warp")
			g, ok := timing(panel)
			if !ok {
				return
			}
			if m, ok := load(panel); ok {
				envelope(panel)
				drawCuts(panel, view(panel, m.Duration()), g)
			}
			return
		}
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
		if revert := elClosest(e.Get("target"), "[data-warp-revert]"); workspacePresent(revert) {
			panel := elClosest(revert, ".clip-warp")
			m, err := warp.Parse(field(panel).Get("defaultValue").String(), placementTicks(panel, "data-frames"))
			if err != nil {
				status(panel, err.Error())
				return
			}
			panel.Call("removeAttribute", "data-before-snap")
			resetGroup(panel)
			update(panel, m, "Draft reverted")
			return
		}
		if nav := elClosest(e.Get("target"), "[data-warp-earlier],[data-warp-later]"); workspacePresent(nav) {
			delta := int64(1)
			if elMatches(nav, "[data-warp-earlier]") {
				delta = -1
			}
			navigate(elClosest(nav, ".clip-warp"), delta)
			return
		}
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
		envelope(panel)
		division := get("warpGrid")
		strength, err := strconv.Atoi(get("warpStrength"))
		if err != nil {
			status(panel, "Enter a strength from 0 to 100.")
			return
		}
		proposal, _, stats, err := g.SnapWindow(m, hits, division, strength, 0, 0)
		if err != nil {
			status(panel, err.Error())
			return
		}
		if stats.Moved == 0 {
			proposal = m
		}
		update(panel, proposal, fmt.Sprintf("%d moved · %d skipped · Save warp to apply", stats.Moved, stats.Skipped))
	})
	return func() { closeGroup(); preview.close() }
}
