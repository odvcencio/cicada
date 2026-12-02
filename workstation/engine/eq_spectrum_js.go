//go:build js && wasm

package main

import (
	"fmt"
	"syscall/js"
	"time"
)

type eqSpectrumState struct {
	smoothed []float64
	hadData  bool
}

func eqSpectrumVisible(document js.Value) bool {
	if document.Get("hidden").Bool() {
		return false
	}
	canvases := document.Call("querySelectorAll", "[data-eq-spectrum]")
	for i := range canvases.Get("length").Int() {
		if canvases.Index(i).Call("getClientRects").Get("length").Int() > 0 {
			return true
		}
	}
	return false
}

func paintEQSpectrums(document js.Value, spec *spectrumFrame, state *eqSpectrumState) {
	canvases := document.Call("querySelectorAll", "[data-eq-spectrum]")
	count := canvases.Get("length").Int()
	if count == 0 {
		return
	}
	var visible []js.Value
	for i := range count {
		canvas := canvases.Index(i)
		if canvas.Call("getClientRects").Get("length").Int() > 0 {
			visible = append(visible, canvas)
		}
	}
	if len(visible) == 0 {
		return
	}
	points, next := eqSpectrumPoints(spec, state.smoothed)
	if len(points) == 0 {
		if !state.hadData {
			return
		}
		state.smoothed = nil
		state.hadData = false
		for _, canvas := range visible {
			if ctx := canvas.Call("getContext", "2d"); !ctx.IsNull() {
				ctx.Call("clearRect", 0, 0, eqSpectrumWidth, eqSpectrumHeight)
			}
		}
		return
	}
	state.smoothed = next
	state.hadData = true

	bottomY := eqPlotTop + eqPlotHeight
	for _, canvas := range visible {
		ctx := canvas.Call("getContext", "2d")
		if ctx.IsNull() {
			continue
		}
		ctx.Call("clearRect", 0, 0, eqSpectrumWidth, eqSpectrumHeight)
		ctx.Call("save")
		ctx.Call("beginPath")
		ctx.Call("rect", eqPlotLeft, eqPlotTop, eqPlotWidth, eqPlotHeight)
		ctx.Call("clip")

		ctx.Call("beginPath")
		ctx.Call("moveTo", points[0].X, bottomY)
		for _, pt := range points {
			ctx.Call("lineTo", pt.X, pt.Y)
		}
		ctx.Call("lineTo", points[len(points)-1].X, bottomY)
		ctx.Call("closePath")
		ctx.Set("fillStyle", "rgba(110, 212, 184, 0.20)")
		ctx.Call("fill")

		ctx.Call("beginPath")
		for i, pt := range points {
			if i == 0 {
				ctx.Call("moveTo", pt.X, pt.Y)
			} else {
				ctx.Call("lineTo", pt.X, pt.Y)
			}
		}
		ctx.Set("strokeStyle", "rgba(110, 212, 184, 0.78)")
		ctx.Set("lineWidth", 1.25)
		ctx.Call("stroke")
		ctx.Call("restore")
	}
}

type proMetersPanel struct {
	root     js.Value
	compBar  js.Value
	compText js.Value
	limBar   js.Value
	limText  js.Value
	overLamp js.Value
	corrBar  js.Value
	corrText js.Value

	compCSS   string
	compLabel string
	limCSS    string
	limLabel  string
	overAttr  string
	corrCSS   string
	corrWarn  string
	corrLabel string
}

func newProMetersPanel(document js.Value) *proMetersPanel {
	root := document.Call("createElement", "div")
	root.Set("className", "pro-master-meters")
	root.Call("setAttribute", "data-pro-meters", "")
	root.Get("style").Set("cssText", "display:grid;gap:4px;max-width:640px;margin-top:6px;font:12px monospace;")

	makeGRRow := func(kind, label string) (row, bar, text, lamp js.Value) {
		row = document.Call("createElement", "div")
		row.Set("className", "pro-meter-row")
		row.Get("style").Set("cssText", "display:grid;grid-template-columns:68px 1fr auto auto;align-items:center;gap:8px;")
		nameEl := document.Call("createElement", "span")
		nameEl.Set("textContent", label)
		bar = document.Call("createElement", "div")
		bar.Set("className", "pro-gr-track")
		bar.Call("setAttribute", "data-pro-gr", kind)
		bar.Get("style").Set("cssText", "--gr:0;--hold:0;position:relative;height:8px;border:1px solid #3c4d41;border-radius:2px;background:#171f1a;overflow:hidden;")
		fill := document.Call("createElement", "span")
		fill.Get("style").Set("cssText", "position:absolute;top:0;bottom:0;right:0;width:calc(var(--gr) * 100%);background:#f2b463;")
		hold := document.Call("createElement", "span")
		hold.Get("style").Set("cssText", "position:absolute;top:0;bottom:0;right:calc(var(--hold) * 100%);width:2px;background:#ff936f;")
		bar.Call("replaceChildren", fill, hold)
		text = document.Call("createElement", "span")
		text.Call("setAttribute", "data-pro-gr-text", kind)
		text.Set("textContent", "0.0 dB")
		text.Get("style").Set("cssText", "min-width:11ch;text-align:right;")
		if kind == "lim" {
			lamp = document.Call("createElement", "span")
			lamp.Call("setAttribute", "data-pro-over", "false")
			lamp.Set("textContent", "OVER")
			lamp.Get("style").Set("cssText", "padding:0 4px;border-radius:2px;border:1px solid #3c4d41;color:#7a8a7f;font-size:10px;")
			row.Call("replaceChildren", nameEl, bar, text, lamp)
		} else {
			spacer := document.Call("createElement", "span")
			row.Call("replaceChildren", nameEl, bar, text, spacer)
		}
		return row, bar, text, lamp
	}

	compRow, compBar, compText, _ := makeGRRow("comp", "Comp GR")
	limRow, limBar, limText, overLamp := makeGRRow("lim", "Lim GR")

	corrRow := document.Call("createElement", "div")
	corrRow.Set("className", "pro-meter-row")
	corrRow.Get("style").Set("cssText", "display:grid;grid-template-columns:68px 1fr auto auto;align-items:center;gap:8px;")
	corrName := document.Call("createElement", "span")
	corrName.Set("textContent", "Phase")
	corrBar := document.Call("createElement", "div")
	corrBar.Set("className", "pro-corr-track")
	corrBar.Call("setAttribute", "data-pro-corr", "0.500")
	corrBar.Call("setAttribute", "data-corr-warn", "false")
	corrBar.Get("style").Set("cssText", "--corr:0.500;position:relative;height:8px;border:1px solid #3c4d41;border-radius:2px;background:#171f1a;overflow:hidden;")
	corrZero := document.Call("createElement", "span")
	corrZero.Get("style").Set("cssText", "position:absolute;top:0;bottom:0;left:50%;width:1px;background:#4e6355;")
	corrThumb := document.Call("createElement", "span")
	corrThumb.Get("style").Set("cssText", "position:absolute;top:0;bottom:0;left:calc(var(--corr) * 100% - 2px);width:4px;background:#88d9bb;")
	corrBar.Call("replaceChildren", corrZero, corrThumb)
	corrText := document.Call("createElement", "span")
	corrText.Call("setAttribute", "data-pro-corr-text", "")
	corrText.Set("textContent", "—")
	corrText.Get("style").Set("cssText", "min-width:11ch;text-align:right;")
	corrEnd := document.Call("createElement", "span")
	corrEnd.Set("textContent", "-1..+1")
	corrEnd.Get("style").Set("cssText", "color:#7a8a7f;font-size:10px;")
	corrRow.Call("replaceChildren", corrName, corrBar, corrText, corrEnd)

	root.Call("replaceChildren", compRow, limRow, corrRow)
	return &proMetersPanel{
		root:     root,
		compBar:  compBar,
		compText: compText,
		limBar:   limBar,
		limText:  limText,
		overLamp: overLamp,
		corrBar:  corrBar,
		corrText: corrText,
	}
}

func (p *proMetersPanel) update(master masterMeter, analysis analysisFrame, rolling *rollingGRHold, now time.Time) {
	if p == nil || p.root.IsNull() {
		return
	}
	compLive, compRoll, limLive, limRoll := rolling.update(master.CompGR, master.LimiterGR, now)
	if css := fmt.Sprintf("--gr:%.3f;--hold:%.3f;position:relative;height:8px;border:1px solid #3c4d41;border-radius:2px;background:#171f1a;overflow:hidden;", masterGRFraction(compLive), masterGRFraction(compRoll)); css != p.compCSS {
		p.compBar.Get("style").Set("cssText", css)
		p.compCSS = css
	}
	if label := masterGRReadout(compLive, compRoll); label != p.compLabel {
		p.compText.Set("textContent", label)
		p.compLabel = label
	}
	if css := fmt.Sprintf("--gr:%.3f;--hold:%.3f;position:relative;height:8px;border:1px solid #3c4d41;border-radius:2px;background:#171f1a;overflow:hidden;", masterGRFraction(limLive), masterGRFraction(limRoll)); css != p.limCSS {
		p.limBar.Get("style").Set("cssText", css)
		p.limCSS = css
	}
	if label := masterGRReadout(limLive, limRoll); label != p.limLabel {
		p.limText.Set("textContent", label)
		p.limLabel = label
	}
	overStr := fmt.Sprint(master.Over)
	if overStr != p.overAttr {
		p.overLamp.Call("setAttribute", "data-pro-over", overStr)
		if master.Over {
			p.overLamp.Get("style").Set("cssText", "padding:0 4px;border-radius:2px;border:1px solid #ff936f;background:#ff936f;color:#171f1a;font-size:10px;font-weight:700;")
		} else {
			p.overLamp.Get("style").Set("cssText", "padding:0 4px;border-radius:2px;border:1px solid #3c4d41;color:#7a8a7f;font-size:10px;")
		}
		p.overAttr = overStr
	}

	corrFrac, corrLabel, corrWarn := masterCorrelationMetrics(analysis.Correlation)
	if css := fmt.Sprintf("--corr:%.3f;position:relative;height:8px;border:1px solid #3c4d41;border-radius:2px;background:#171f1a;overflow:hidden;", corrFrac); css != p.corrCSS {
		p.corrBar.Get("style").Set("cssText", css)
		p.corrBar.Call("setAttribute", "data-pro-corr", fmt.Sprintf("%.3f", corrFrac))
		p.corrCSS = css
	}
	warnStr := fmt.Sprint(corrWarn)
	if warnStr != p.corrWarn {
		p.corrBar.Call("setAttribute", "data-corr-warn", warnStr)
		p.corrWarn = warnStr
	}
	if corrLabel != p.corrLabel {
		p.corrText.Set("textContent", corrLabel)
		p.corrLabel = corrLabel
	}
}

type stripMasterProCache struct {
	compEl, compTextEl js.Value
	limEl, limTextEl   js.Value
	overEl             js.Value
	corrEl, corrTextEl js.Value

	compCSS, compText string
	limCSS, limText   string
	overAttr          string
	corrCSS, corrWarn string
	corrText          string
}

func paintStripMasterPro(document js.Value, frame meterFrame, cache *stripMasterProCache, rolling *rollingGRHold, now time.Time) {
	if cache == nil {
		return
	}
	compLive, compRoll, limLive, limRoll := rolling.update(frame.Master.CompGR, frame.Master.LimiterGR, now)

	if el := document.Call("querySelector", `[data-master-gr="comp"]`); !el.IsNull() {
		if !cache.compEl.Equal(el) {
			cache.compEl, cache.compCSS = el, ""
		}
		if css := fmt.Sprintf("--gr:%.3f;--hold:%.3f", masterGRFraction(compLive), masterGRFraction(compRoll)); css != cache.compCSS {
			el.Get("style").Set("cssText", css)
			cache.compCSS = css
		}
	}
	if el := document.Call("querySelector", `[data-master-gr-text="comp"]`); !el.IsNull() {
		if !cache.compTextEl.Equal(el) {
			cache.compTextEl, cache.compText = el, ""
		}
		if text := masterGRCompactText(compRoll); text != cache.compText {
			el.Set("textContent", text)
			cache.compText = text
		}
	}

	if el := document.Call("querySelector", `[data-master-gr="lim"]`); !el.IsNull() {
		if !cache.limEl.Equal(el) {
			cache.limEl, cache.limCSS = el, ""
		}
		if css := fmt.Sprintf("--gr:%.3f;--hold:%.3f", masterGRFraction(limLive), masterGRFraction(limRoll)); css != cache.limCSS {
			el.Get("style").Set("cssText", css)
			cache.limCSS = css
		}
	}
	if el := document.Call("querySelector", `[data-master-gr-text="lim"]`); !el.IsNull() {
		if !cache.limTextEl.Equal(el) {
			cache.limTextEl, cache.limText = el, ""
		}
		if text := masterGRCompactText(limRoll); text != cache.limText {
			el.Set("textContent", text)
			cache.limText = text
		}
	}

	if el := document.Call("querySelector", `[data-master-over]`); !el.IsNull() {
		if !cache.overEl.Equal(el) {
			cache.overEl, cache.overAttr = el, ""
		}
		if over := fmt.Sprint(frame.Master.Over); over != cache.overAttr {
			el.Call("setAttribute", "data-master-over", over)
			cache.overAttr = over
		}
	}

	corrFrac, corrLabel, corrWarn := masterCorrelationMetrics(frame.Analysis.Correlation)
	if el := document.Call("querySelector", `[data-master-corr]`); !el.IsNull() {
		if !cache.corrEl.Equal(el) {
			cache.corrEl, cache.corrCSS, cache.corrWarn = el, "", ""
		}
		if css := fmt.Sprintf("--corr:%.3f", corrFrac); css != cache.corrCSS {
			el.Get("style").Set("cssText", css)
			cache.corrCSS = css
		}
		if warn := fmt.Sprint(corrWarn); warn != cache.corrWarn {
			el.Call("setAttribute", "data-corr-warn", warn)
			cache.corrWarn = warn
		}
	}
	if el := document.Call("querySelector", `[data-master-corr-text]`); !el.IsNull() {
		if !cache.corrTextEl.Equal(el) {
			cache.corrTextEl, cache.corrText = el, ""
		}
		if corrLabel != cache.corrText {
			el.Set("textContent", corrLabel)
			cache.corrText = corrLabel
		}
	}
}
