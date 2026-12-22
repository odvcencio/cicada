//go:build js && wasm

package main

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"syscall/js"
	"time"
)

type pluginPoint struct {
	Beat  float64 `json:"beat"`
	Value float64 `json:"value"`
}
type pluginLane struct {
	ParamID uint32        `json:"param_id"`
	Curve   string        `json:"curve"`
	Points  []pluginPoint `json:"points"`
}

// Work on a copy until Apply. The worker continues playing the old lane
// while editing, including when the server rejects a replacement.
type laneEditor struct {
	pluginLane
	key             pluginControl
	param           clapParameterInfo
	selected        int
	span            float64
	saved, dragging bool
}

func (u *pluginsUI) laneNode(sel string) js.Value {
	return u.rack.Call("querySelector", sel)
}

func (u *pluginsUI) openLane(button js.Value) {
	raw, err := strconv.ParseUint(workspaceAttr(button, "data-lane-id"), 10, 32)
	if err != nil || u.liveSlot == nil || u.busy || u.lane != nil {
		return
	}
	if len(u.pending) != 0 {
		u.setStatus("Wait for the last control change, then open automation.", true)
		return
	}
	id := uint32(raw)
	params, lanes := u.params, u.liveSlot.Automation
	fx := u.focusedEffect()
	if fx != nil {
		params, lanes = fx.Parameters, fx.Automation
	}
	for _, p := range params {
		if p.ID != id || !p.Automatable || p.ReadOnly || p.Hidden || p.Max <= p.Min {
			continue
		}
		if v, ok := u.paramValues[id]; ok && fx == nil {
			p.Value = v
		}
		l := &laneEditor{key: pluginControl{generation: u.liveSlot.Generation, insert: u.insertID, param: id}, param: p, span: 4}
		l.pluginLane = pluginLane{ParamID: id, Curve: "linear", Points: []pluginPoint{{0, p.Value}}}
		if p.Stepped || p.Enum {
			l.Curve = "hold"
		}
		for _, lane := range lanes {
			if lane.ParamID == id {
				l.saved = true
				l.Curve = lane.Curve
				l.Points = slices.Clone(lane.Points)
				break
			}
		}
		u.lane = l
		u.laneNode("[data-lane-title]").Set("textContent", p.Name+" automation")
		u.laneNode("[data-clap-params]").Set("hidden", true)
		u.laneNode("[data-plugin-lane]").Set("hidden", false)
		u.laneNode(".clap-setup").Set("inert", true)
		u.laneNode("[data-plugin-chain]").Set("inert", true)
		curve := u.field("lane-curve")
		curve.Set("value", l.Curve)
		curve.Set("disabled", p.Stepped || p.Enum)
		u.actionBtn("lane-clear").Set("hidden", !l.saved)
		u.drawLane()
		u.laneNode("[data-plugin-lane]").Call("scrollIntoView", map[string]any{"block": "nearest"})
		u.field("lane-value").Call("focus", map[string]any{"preventScroll": true})
		return
	}
}

func (u *pluginsUI) endLane() {
	u.lane = nil
	u.laneNode("[data-plugin-lane]").Set("hidden", true)
	u.laneNode("[data-clap-params]").Set("hidden", false)
	u.laneNode(".clap-setup").Set("inert", false)
	u.laneNode("[data-plugin-chain]").Set("inert", false)
}

func laneNumber(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func (u *pluginsUI) drawLane() {
	l := u.lane
	if l == nil {
		return
	}
	points := l.Points
	last := points[len(points)-1]
	l.span = max(l.span, math.Ceil(last.Beat/4)*4)
	plot := u.laneNode("[data-lane-plot]")
	doc := js.Global().Get("document")
	svgNode := func(name string) js.Value { return doc.Call("createElementNS", "http://www.w3.org/2000/svg", name) }
	svg := svgNode("svg")
	domSet(svg, "viewBox", "0 0 1000 100")
	domSet(svg, "preserveAspectRatio", "none")
	domSet(svg, "aria-hidden", "true")
	var path strings.Builder
	nodes := []any{svg}
	for i, p := range points {
		x := p.Beat / l.span * 1000
		y := (l.param.Max - p.Value) / (l.param.Max - l.param.Min) * 100
		switch {
		case i == 0:
			fmt.Fprintf(&path, "M0 %.4f", y)
		case l.Curve == "hold":
			fmt.Fprintf(&path, " H%.4f V%.4f", x, y)
		default:
			fmt.Fprintf(&path, " L%.4f %.4f", x, y)
		}
		btn := createEl(doc, "button", "")
		btn.Set("type", "button")
		domSet(btn, "data-lane-point", strconv.Itoa(i))
		domSet(btn, "aria-label", fmt.Sprintf("Point %d, beat %g, value %g", i+1, p.Beat, p.Value))
		domSet(btn, "aria-pressed", strconv.FormatBool(i == l.selected))
		btn.Get("style").Set("left", laneNumber(x/10)+"%")
		btn.Get("style").Set("top", laneNumber(y)+"%")
		nodes = append(nodes, btn)
	}
	path.WriteString(" H1000")
	area := svgNode("path")
	domSet(area, "d", path.String()+" V100 H0 Z")
	domSet(area, "class", "lane-fill")
	line := svgNode("path")
	domSet(line, "d", path.String())
	domSet(line, "class", "lane-line")
	domSet(line, "vector-effect", "non-scaling-stroke")
	svg.Call("append", area, line)
	plot.Call("replaceChildren", nodes...)
	ticks := make([]any, 0, 5)
	for i := 0; i <= 4; i++ {
		ticks = append(ticks, createEl(doc, "span", laneNumber(float64(i)*l.span/4)))
	}
	u.laneNode(".lane-axis").Call("replaceChildren", ticks...)
	p := points[l.selected]
	beat := u.field("lane-beat")
	beat.Set("value", laneNumber(p.Beat))
	beat.Set("disabled", l.selected == 0)
	val := u.field("lane-value")
	val.Set("min", laneNumber(l.param.Min))
	val.Set("max", laneNumber(l.param.Max))
	val.Set("value", laneNumber(p.Value))
	u.actionBtn("lane-remove").Set("disabled", l.selected == 0)
	u.actionBtn("lane-add").Set("disabled", len(points) >= 128)
	u.laneHint(fmt.Sprintf("Point %d of %d · Click to add or drag a point. One beat is a quarter note.", l.selected+1, len(points)), false)
}

func (u *pluginsUI) laneHint(text string, bad bool) {
	setStatusNode(u.laneNode("[data-lane-info]"), text, bad)
	u.actionBtn("lane-apply").Set("disabled", bad)
}

func (u *pluginsUI) readLaneFields() bool {
	l := u.lane
	i := l.selected
	b := u.field("lane-beat").Get("valueAsNumber").Float()
	v := u.field("lane-value").Get("valueAsNumber").Float()
	if !(b >= 0 && b <= 1e7) || (i == 0 && b != 0) || (i > 0 && b <= l.Points[i-1].Beat) || (i+1 < len(l.Points) && b >= l.Points[i+1].Beat) {
		u.laneHint("Keep the first point at beat 0 and each later point after its neighbor.", true)
		return false
	}
	if !(v >= l.param.Min && v <= l.param.Max) || ((l.param.Stepped || l.param.Enum) && math.Trunc(v) != v) {
		u.laneHint(fmt.Sprintf("Enter a value from %g to %g in the plugin’s range.", l.param.Min, l.param.Max), true)
		return false
	}
	l.Points[i] = pluginPoint{b, v}
	l.Curve = u.field("lane-curve").Get("value").String()
	return true
}

func (u *pluginsUI) laneAction(action string) {
	l := u.lane
	if l == nil || u.busy {
		return
	}
	if action == "lane-cancel" {
		u.endLane()
		return
	}
	if action == "lane-clear" {
		go u.sendLane(l, true)
		return
	}
	if action == "lane-remove" {
		if l.selected == 0 {
			return
		}
		l.Points = slices.Delete(l.Points, l.selected, l.selected+1)
		l.selected--
		l.span = 4
	} else {
		if !u.readLaneFields() {
			return
		}
		if action == "lane-apply" {
			go u.sendLane(l, false)
			return
		}
		if len(l.Points) >= 128 {
			return
		}
		last := l.Points[len(l.Points)-1]
		if last.Beat >= 1e7 {
			return
		}
		l.selected = len(l.Points)
		l.Points = append(l.Points, pluginPoint{min(last.Beat+1, 1e7), last.Value})
	}
	u.drawLane()
}

func (u *pluginsUI) bindLane() {
	plot := u.laneNode("[data-lane-plot]")
	u.eb.on(u.rack, "change", func(e js.Value) {
		if u.lane != nil && elMatches(e.Get("target"), "[data-plugin-lane] input,[data-plugin-lane] select") && u.readLaneFields() {
			u.drawLane()
		}
	})
	// A keyboard click has no pointerdown. Use the same numeric editor.
	u.eb.on(plot, "click", func(e js.Value) {
		if u.lane == nil || e.Get("detail").Int() != 0 {
			return
		}
		if i, err := strconv.Atoi(workspaceAttr(e.Get("target"), "data-lane-point")); err == nil {
			u.lane.selected = i
			u.drawLane()
			u.field("lane-value").Call("focus")
		}
	})
	u.eb.on(plot, "pointerdown", func(e js.Value) {
		l := u.lane
		if l == nil || u.busy || e.Get("button").Int() != 0 || !e.Get("isPrimary").Bool() {
			return
		}
		e.Call("preventDefault")
		if i, err := strconv.Atoi(workspaceAttr(e.Get("target"), "data-lane-point")); err == nil {
			l.selected = i
		} else {
			b, v := l.position(plot, e)
			i, exists := slices.BinarySearchFunc(l.Points, b, func(p pluginPoint, b float64) int {
				if p.Beat == b {
					return 0
				}
				if p.Beat < b {
					return -1
				}
				return 1
			})
			if !exists {
				if len(l.Points) >= 128 {
					u.laneHint("This lane already has 128 points.", false)
					return
				}
				l.Points = slices.Insert(l.Points, i, pluginPoint{b, v})
			} else {
				l.Points[i].Value = v
			}
			l.selected = i
		}
		plot.Call("setPointerCapture", e.Get("pointerId"))
		l.dragging = true
		u.drawLane()
	})
	u.eb.on(plot, "pointermove", func(e js.Value) {
		l := u.lane
		if l == nil || !l.dragging || !e.Get("isPrimary").Bool() {
			return
		}
		b, v := l.position(plot, e)
		i := l.selected
		if i > 0 && b > l.Points[i-1].Beat && (i+1 == len(l.Points) || b < l.Points[i+1].Beat) {
			l.Points[i].Beat = b
		}
		l.Points[i].Value = v
		u.drawLane()
	})
	u.eb.on(plot, "lostpointercapture", func(e js.Value) {
		if u.lane != nil {
			u.lane.dragging = false
		}
	})
}

func (l *laneEditor) position(plot, e js.Value) (float64, float64) {
	r := plot.Call("getBoundingClientRect")
	x := (e.Get("clientX").Float() - r.Get("left").Float()) / r.Get("width").Float()
	y := (e.Get("clientY").Float() - r.Get("top").Float()) / r.Get("height").Float()
	beat := math.Round(max(0, min(1, x))*l.span*16) / 16
	val := l.param.Max - max(0, min(1, y))*(l.param.Max-l.param.Min)
	if l.param.Stepped || l.param.Enum {
		val = math.Round(val)
	} else {
		val = math.Round(val*1e6) / 1e6
	}
	return beat, max(l.param.Min, min(l.param.Max, val))
}

func (u *pluginsUI) sendLane(l *laneEditor, clearLane bool) {
	if u.busy || u.lane != l {
		return
	}
	u.busy = true
	u.laneNode("[data-plugin-lane]").Set("inert", true)
	defer func() {
		u.busy = false
		if u.closed.Load() {
			return
		}
		u.laneNode("[data-plugin-lane]").Set("inert", false)
		u.renderControls()
	}()
	payload := map[string]any{"track": u.track, "slot_generation": l.key.generation, "insert_id": l.key.insert, "param_id": l.key.param}
	if clearLane {
		payload["action"] = "clear_automation"
	} else {
		payload["action"], payload["curve"], payload["points"] = "set_automation", l.Curve, l.Points
	}
	status, body, err := u.postJSON("/api/plugins/preview", payload, 20*time.Second)
	if u.closed.Load() || u.lane != l {
		return
	}
	var res clapStateResponse
	if err != nil || status != statusOK || json.Unmarshal(body, &res) != nil {
		u.laneHint(decodeAPIError(body, "Unable to update automation. Refresh the rack and retry."), true)
		return
	}
	live, ok := res.LiveSlots[u.track]
	if !ok || live.Generation != l.key.generation {
		u.laneHint("The live preview changed. Cancel and refresh the rack.", true)
		return
	}
	u.mu.Lock()
	u.liveSlot = &live
	u.params = live.Parameters
	u.mu.Unlock()
	u.endLane()
	u.renderParams()
	if clearLane {
		u.setStatus(l.param.Name+" automation cleared.", false)
	} else {
		u.setStatus(fmt.Sprintf("%s automation applied · %d points", l.param.Name, len(l.Points)), false)
	}
}
