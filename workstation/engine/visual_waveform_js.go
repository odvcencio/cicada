//go:build js && wasm

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"syscall/js"
)

type waveDrag struct {
	pointerID int
	name      string
	draft     visualZone
}

type visualWaveform struct {
	api        *visualSamplerUI
	panel      js.Value
	controls   js.Value
	loopFields js.Value
	status     js.Value
	picture    js.Value
	canvas     js.Value
	paint      js.Value
	markers    []js.Value

	eb       eventBinder
	resizeCb js.Func
	observer js.Value

	m           *visualMap
	zone        *visualZone
	asset       *visualAsset
	selected    int
	cut         int
	key         int
	hasKey      bool
	windowStart int
	windowEnd   int
	zoomed      bool

	drag      *waveDrag
	reqCancel context.CancelFunc
	reqSeq    uint64
	peaks     [][2]float64
	peakKey   string
}

var waveNumericFields = [5]string{"Start", "End", "LoopStart", "LoopEnd", "Crossfade"}

func newVisualWaveform(panel js.Value, api *visualSamplerUI) *visualWaveform {
	picture := panel.Call("querySelector", ".visual-wave-picture")
	canvas := picture.Call("querySelector", "canvas")
	markerList := picture.Call("querySelectorAll", "[data-wave-marker]")
	markers := make([]js.Value, markerList.Length())
	for i := range markers {
		markers[i] = markerList.Index(i)
	}
	w := &visualWaveform{
		api:        api,
		panel:      panel,
		controls:   panel.Call("querySelector", "[data-wave-controls]"),
		loopFields: panel.Call("querySelector", "[data-wave-loop-fields]"),
		status:     panel.Call("querySelector", "[data-wave-status]"),
		picture:    picture,
		canvas:     canvas,
		paint:      canvas.Call("getContext", "2d"),
		markers:    markers,
		selected:   -1,
	}
	w.bind()
	return w
}

func (w *visualWaveform) field(name string) js.Value {
	return w.panel.Call("querySelector", `[data-wave-field="`+name+`"]`)
}

func (w *visualWaveform) action(name string) js.Value {
	return w.panel.Call("querySelector", `[data-wave-action="`+name+`"]`)
}

func (w *visualWaveform) message(text string, isErr bool) {
	setStatusNode(w.status, text, isErr)
}

func (w *visualWaveform) timeText(frame int) string {
	return fmt.Sprintf("%.3f s", float64(frame)/float64(w.asset.Rate))
}

func (w *visualWaveform) draw() {
	if !workspacePresent(w.paint) || w.asset == nil || w.panel.Get("hidden").Bool() {
		return
	}
	ratio := math.Min(js.Global().Get("devicePixelRatio").Float(), 2)
	width := math.Round(w.canvas.Get("clientWidth").Float() * ratio)
	height := math.Round(w.canvas.Get("clientHeight").Float() * ratio)
	w.canvas.Set("width", width)
	w.canvas.Set("height", height)
	styles := js.Global().Call("getComputedStyle", w.panel)
	token := func(name string) string {
		return strings.TrimSpace(styles.Call("getPropertyValue", name).String())
	}
	w.paint.Call("beginPath")
	w.paint.Call("moveTo", 0, height/2)
	w.paint.Call("lineTo", width, height/2)
	w.paint.Set("strokeStyle", token("--border"))
	w.paint.Call("stroke")
	if len(w.peaks) == 0 {
		return
	}
	w.paint.Call("beginPath")
	scale := height * 0.48
	step := width / float64(len(w.peaks))
	for i, bin := range w.peaks {
		x := (float64(i) + 0.5) * step
		top := height/2 - clampFloat(bin[1], -1, 1)*scale
		bot := math.Max(top+ratio, height/2-clampFloat(bin[0], -1, 1)*scale)
		w.paint.Call("moveTo", x, top)
		w.paint.Call("lineTo", x, bot)
	}
	w.paint.Set("strokeStyle", token("--mint"))
	w.paint.Set("lineWidth", math.Max(1, step*0.78))
	w.paint.Call("stroke")
}

func (w *visualWaveform) loadPeaks() {
	next := fmt.Sprintf("%s:%d:%d", w.asset.SHA256, w.windowStart, w.windowEnd)
	if next == w.peakKey {
		return
	}
	if w.reqCancel != nil {
		w.reqCancel()
	}
	w.reqSeq++
	seq := w.reqSeq
	reqCtx, reqCancel := context.WithCancel(w.api.ctx)
	w.reqCancel = reqCancel
	w.peakKey = next
	w.peaks = nil
	w.draw()
	w.picture.Call("setAttribute", "aria-busy", "true")
	w.message("Reading source waveform…", false)

	payload, _ := json.Marshal(map[string]any{
		"asset": w.asset, "start": w.windowStart, "end": w.windowEnd,
	})
	go func() {
		defer func() {
			if w.reqSeq == seq {
				w.reqCancel = nil
				w.picture.Call("removeAttribute", "aria-busy")
			}
		}()
		data, _, err := w.api.checkedFetch(reqCtx, "/__visual-sampler/waveform", string(payload), "application/json")
		if reqCtx.Err() != nil {
			return
		}
		if err != nil {
			w.peakKey = ""
			w.message(err.Error(), true)
			return
		}
		var bins [][2]float64
		if err := json.Unmarshal(data, &bins); err != nil {
			w.peakKey = ""
			w.message(err.Error(), true)
			return
		}
		w.peaks = bins
		w.draw()
		w.message("Tap or click the waveform to place the slice marker.", false)
	}()
}

func (w *visualWaveform) overlays(val visualZone) {
	span := float64(w.windowEnd - w.windowStart)
	at := func(frame int) string {
		if span <= 0 {
			return "0%"
		}
		return fmt.Sprintf("%g%%", clampFloat(float64(frame-w.windowStart)/span, 0, 1)*100)
	}
	points := map[string]int{
		"Start": val.Start, "End": val.End, "LoopStart": val.LoopStart,
		"LoopEnd": val.LoopEnd, "Fade": val.LoopEnd - val.Crossfade, "Cut": w.cut,
	}
	style := w.picture.Get("style")
	for name, frame := range points {
		style.Call("setProperty", "--wave-"+name, at(frame))
	}
	w.picture.Call("toggleAttribute", "data-loop", val.Loop)
	for _, handle := range w.markers {
		pt := handle.Get("dataset").Get("waveMarker").String()
		handle.Get("style").Call("setProperty", "--wave-marker", at(points[pt]))
		handle.Set("hidden", strings.HasPrefix(pt, "Loop") && !val.Loop)
		handle.Set("title", workspaceAttr(handle, "aria-label")+" · "+w.timeText(points[pt]))
	}
}

func (w *visualWaveform) limits(val visualZone, name string) (int, int) {
	switch name {
	case "Start":
		if val.Loop {
			return 0, val.LoopStart
		}
		return 0, val.End - 1
	case "End":
		if val.Loop {
			return val.LoopEnd, w.asset.Frames
		}
		return val.Start + 1, w.asset.Frames
	case "LoopStart":
		return val.Start, val.LoopEnd - 1
	case "LoopEnd":
		return val.LoopStart + 1, val.End
	default:
		return 0, (val.LoopEnd - val.LoopStart) / 2
	}
}

func waveZoneField(val visualZone, name string) int {
	switch name {
	case "Start":
		return val.Start
	case "End":
		return val.End
	case "LoopStart":
		return val.LoopStart
	case "LoopEnd":
		return val.LoopEnd
	default:
		return val.Crossfade
	}
}

func setWaveZoneField(val *visualZone, name string, frame int) {
	switch name {
	case "Start":
		val.Start = frame
	case "End":
		val.End = frame
	case "LoopStart":
		val.LoopStart = frame
	case "LoopEnd":
		val.LoopEnd = frame
	default:
		val.Crossfade = frame
	}
}

func (w *visualWaveform) move(val visualZone, name string, frame int) visualZone {
	lo, hi := w.limits(val, name)
	setWaveZoneField(&val, name, clampInt(frame, lo, hi))
	if val.Loop {
		_, maxXfade := w.limits(val, "Crossfade")
		if val.Crossfade > maxXfade {
			val.Crossfade = maxXfade
		}
	}
	return val
}

func (w *visualWaveform) freeKey(first int, ok bool) bool {
	if !ok || first < 0 || first > 126 || w.m == nil {
		return false
	}
	for _, z := range w.m.Zones {
		if !z.Release && z.KeyLow <= first+1 && z.KeyHigh >= first {
			return false
		}
	}
	return true
}

func (w *visualWaveform) nextPair() (int, bool) {
	at := w.zone.KeyHigh + 1
	for i := 0; i < 128; i, at = i+1, at+1 {
		if w.freeKey(at%128, true) {
			return at % 128, true
		}
	}
	return 0, false
}

func (w *visualWaveform) showSlice() {
	cutField := w.field("Cut")
	cutField.Set("value", w.cut)
	cutField.Set("min", w.zone.Start+1)
	cutField.Set("max", w.zone.End-1)
	keyField := w.field("Key")
	if w.hasKey {
		keyField.Set("value", w.key)
	} else {
		keyField.Set("value", "")
	}
	keyField.Set("max", 126)
	open := w.freeKey(w.key, w.hasKey)
	keysNode := w.panel.Call("querySelector", "[data-wave-slice-keys]")
	if open {
		keysNode.Set("textContent", fmt.Sprintf("%s and %s · one shot", pitchName(w.key), pitchName(w.key+1)))
	} else {
		keysNode.Set("textContent", "Choose two unused adjacent keys.")
	}
	w.action("slice").Set("disabled", !open || w.zone.End-w.zone.Start < 2)
	w.overlays(*w.zone)
}

func (w *visualWaveform) show(next *visualMap, pick int, rows [][2]string, problem string) {
	w.panel.Call("querySelector", "[data-wave-source]").Set("textContent", "")
	setSelectOptions(w.field("zone"), rows, strconv.Itoa(pick), "No zones yet")
	var raw *visualZone
	var recording *visualAsset
	if next != nil && pick >= 0 && pick < len(next.Zones) {
		raw = &next.Zones[pick]
		for i := range next.Assets {
			if next.Assets[i].ID == raw.Asset {
				recording = &next.Assets[i]
				break
			}
		}
	}
	if recording == nil || problem != "" {
		w.hide()
		w.controls.Set("hidden", true)
		w.controls.Set("disabled", true)
		msg := problem
		if msg == "" {
			msg = "Map a recording to edit its waveform."
		}
		w.message(msg, problem != "")
		return
	}
	changed := w.selected != pick || w.asset == nil || w.asset.ID != recording.ID || w.asset.SHA256 != recording.SHA256
	w.m = next
	w.selected = pick
	assetCopy := *recording
	w.asset = &assetCopy
	z := *raw
	if z.End == 0 {
		z.End = w.asset.Frames
	}
	w.zone = &z
	w.controls.Set("hidden", false)
	w.controls.Set("disabled", false)
	ch := "mono"
	if w.asset.Channels == 2 {
		ch = "stereo"
	}
	w.panel.Call("querySelector", "[data-wave-source]").Set("textContent", fmt.Sprintf("%s · %s · %s", w.api.assetName(w.asset.ID), w.timeText(w.asset.Frames), ch))
	if changed {
		w.cut = (z.Start + z.End) / 2
		w.key, w.hasKey = w.nextPair()
		w.zoomed = false
	}
	if w.zoomed && (z.End <= w.windowStart || z.Start >= w.windowEnd) {
		w.zoomed = false
	}
	if !w.zoomed {
		w.windowStart, w.windowEnd = 0, w.asset.Frames
	}
	zoomBtn := w.action("zoom")
	if w.zoomed {
		zoomBtn.Set("textContent", "Show full source")
	} else {
		zoomBtn.Set("textContent", "Zoom to trim")
	}
	zoomBtn.Set("disabled", !w.zoomed && z.Start == 0 && z.End == w.asset.Frames)
	w.panel.Call("querySelector", "[data-wave-from]").Set("textContent", w.timeText(w.windowStart))
	w.panel.Call("querySelector", "[data-wave-to]").Set("textContent", w.timeText(w.windowEnd))
	w.cut = clampInt(w.cut, z.Start+1, z.End-1)
	w.field("Loop").Set("checked", z.Loop)
	w.loopFields.Set("hidden", !z.Loop)
	for _, name := range waveNumericFields {
		inp := w.field(name)
		inp.Set("value", waveZoneField(z, name))
		lo, hi := w.limits(z, name)
		inp.Set("min", lo)
		inp.Set("max", hi)
	}
	w.showSlice()
	w.loadPeaks()
}

func (w *visualWaveform) hide() {
	if w.reqCancel != nil {
		w.reqCancel()
		w.reqCancel = nil
		w.peakKey = ""
		w.picture.Call("removeAttribute", "aria-busy")
	}
}

func (w *visualWaveform) frameAt(ev js.Value) int {
	rect := w.picture.Call("getBoundingClientRect")
	frac := clampFloat((ev.Get("clientX").Float()-rect.Get("left").Float())/rect.Get("width").Float(), 0, 1)
	return int(math.Round(float64(w.windowStart) + frac*float64(w.windowEnd-w.windowStart)))
}

func (w *visualWaveform) audition(prior bool) {
	if w.zone == nil {
		return
	}
	note := clampInt(w.zone.Root, w.zone.KeyLow, w.zone.KeyHigh)
	vel := (w.zone.VelocityLow + w.zone.VelocityHigh) / 2
	if prior {
		w.api.playPrior(note, vel, w.selected)
	} else {
		w.api.play(note, vel, w.selected, nil)
	}
}

func (w *visualWaveform) bind() {
	w.eb.on(w.picture, "pointerdown", func(ev js.Value) {
		if w.zone == nil || ev.Get("button").Int() != 0 {
			return
		}
		handle := elClosest(ev.Get("target"), "[data-wave-marker]")
		if !workspacePresent(handle) {
			return
		}
		pid := ev.Get("pointerId").Int()
		w.drag = &waveDrag{pointerID: pid, name: handle.Get("dataset").Get("waveMarker").String(), draft: *w.zone}
		w.picture.Call("setPointerCapture", pid)
		ev.Call("preventDefault")
	})
	w.eb.on(w.picture, "pointermove", func(ev js.Value) {
		if w.drag == nil || w.drag.pointerID != ev.Get("pointerId").Int() {
			return
		}
		w.drag.draft = w.move(*w.zone, w.drag.name, w.frameAt(ev))
		w.overlays(w.drag.draft)
	})
	w.eb.on(w.picture, "pointerup", func(ev js.Value) {
		if w.drag == nil || w.drag.pointerID != ev.Get("pointerId").Int() {
			return
		}
		draft := w.drag.draft
		w.drag = nil
		w.api.editWaveZone(draft)
	})
	w.eb.on(w.picture, "pointercancel", func(js.Value) {
		w.drag = nil
		if w.zone != nil {
			w.overlays(*w.zone)
		}
	})
	w.eb.on(w.picture, "keydown", func(ev js.Value) {
		handle := elClosest(ev.Get("target"), "[data-wave-marker]")
		if !workspacePresent(handle) || w.zone == nil {
			return
		}
		k := workspaceString(ev, "key")
		if k != "ArrowLeft" && k != "ArrowRight" {
			return
		}
		ev.Call("preventDefault")
		name := handle.Get("dataset").Get("waveMarker").String()
		step := 1
		if k == "ArrowLeft" {
			step = -1
		}
		if ev.Get("shiftKey").Bool() {
			step *= 100
		}
		w.api.editWaveZone(w.move(*w.zone, name, waveZoneField(*w.zone, name)+step))
	})
	w.eb.on(w.picture, "click", func(ev js.Value) {
		if w.zone == nil || !ev.Get("target").Equal(w.canvas) {
			return
		}
		w.cut = clampInt(w.frameAt(ev), w.zone.Start+1, w.zone.End-1)
		w.showSlice()
	})
	w.eb.on(w.panel, "change", func(ev js.Value) {
		target := ev.Get("target")
		if !workspacePresent(target) || target.Get("dataset").Type() != js.TypeObject {
			return
		}
		fk := target.Get("dataset").Get("waveField")
		if fk.Type() != js.TypeString {
			return
		}
		name := fk.String()
		switch name {
		case "zone":
			idx, _ := strconv.Atoi(target.Get("value").String())
			w.api.selectZone(idx, false)
		case "Loop":
			if w.zone == nil {
				return
			}
			z := *w.zone
			if !target.Get("checked").Bool() {
				z.Loop, z.LoopStart, z.LoopEnd, z.Crossfade = false, 0, 0, 0
			} else {
				margin := (z.End - z.Start) / 4
				start, end := z.Start+margin, z.End-margin
				z.Loop, z.OneShot, z.LoopStart, z.LoopEnd = true, false, start, end
				z.Crossfade = min(int(math.Round(float64(w.asset.Rate)*0.005)), (end-start)/2)
			}
			w.api.editWaveZone(z)
		case "Cut":
			if w.zone == nil {
				return
			}
			if v, ok := valueAsInt(target); ok {
				w.cut = clampInt(v, w.zone.Start+1, w.zone.End-1)
			}
			w.showSlice()
		default:
			for _, nf := range waveNumericFields {
				if nf == name && w.zone != nil {
					v, ok := valueAsInt(target)
					if !ok {
						v = waveZoneField(*w.zone, name)
					}
					w.api.editWaveZone(w.move(*w.zone, name, v))
					return
				}
			}
		}
	})
	w.eb.on(w.panel, "input", func(ev js.Value) {
		target := ev.Get("target")
		if !elMatches(target, `[data-wave-field="Key"]`) || w.zone == nil {
			return
		}
		v, ok := valueAsInt(target)
		w.key, w.hasKey = v, ok
		open := w.freeKey(v, ok)
		keysNode := w.panel.Call("querySelector", "[data-wave-slice-keys]")
		if open {
			keysNode.Set("textContent", fmt.Sprintf("%s and %s · one shot", pitchName(v), pitchName(v+1)))
		} else {
			keysNode.Set("textContent", "Choose two unused adjacent keys.")
		}
		w.action("slice").Set("disabled", !open || w.zone.End-w.zone.Start < 2)
	})
	w.eb.on(w.panel, "click", func(ev js.Value) {
		btn := elClosest(ev.Get("target"), "[data-wave-action]")
		if !workspacePresent(btn) || w.zone == nil {
			return
		}
		act := btn.Get("dataset").Get("waveAction").String()
		switch act {
		case "reset":
			z := *w.zone
			z.Start, z.End = 0, w.asset.Frames
			w.api.editWaveZone(z)
		case "play":
			w.audition(false)
		case "play-prior":
			w.audition(true)
		case "zoom":
			w.zoomed = !w.zoomed
			if w.zoomed {
				w.windowStart, w.windowEnd = w.zone.Start, w.zone.End
			}
			w.show(w.m, w.selected, w.api.zoneRows(), "")
		case "slice":
			if !w.freeKey(w.key, w.hasKey) {
				return
			}
			if err := w.api.sliceZone(*w.zone, *w.asset, w.cut, w.key); err != nil {
				w.message(err.Error(), true)
			} else {
				w.message(fmt.Sprintf("Created slices on %s and %s.", pitchName(w.key), pitchName(w.key+1)), false)
			}
		}
	})
	w.eb.on(w.panel, "keydown", func(ev js.Value) {
		target := ev.Get("target")
		if workspaceString(ev, "key") == "Enter" && workspaceString(target, "type") == "number" {
			ev.Call("preventDefault")
			go func() { target.Call("blur") }()
		}
	})
	w.resizeCb = js.FuncOf(func(js.Value, []js.Value) any { w.draw(); return nil })
	w.observer = js.Global().Get("ResizeObserver").New(w.resizeCb)
	w.observer.Call("observe", w.canvas)
}

func (w *visualWaveform) release() {
	w.hide()
	if workspacePresent(w.observer) {
		w.observer.Call("disconnect")
	}
	w.resizeCb.Release()
	w.eb.releaseAll()
}
