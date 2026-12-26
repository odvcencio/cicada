//go:build js && wasm

package main

import (
	"context"
	"encoding/json"
	"math"
	"strconv"
	"syscall/js"

	"m31labs.dev/cicada/internal/warp"
)

type warpPreview struct {
	player        js.Value
	cancel        context.CancelFunc
	url           string
	removeUpdated func()
}

func (p *warpPreview) stop() {
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	if workspacePresent(p.player) {
		p.player.Call("pause")
		p.player.Call("removeAttribute", "src")
		p.player.Set("hidden", true)
		p.player.Call("load")
		p.player = js.Undefined()
	}
	if p.url != "" {
		js.Global().Get("URL").Call("revokeObjectURL", p.url)
		p.url = ""
	}
}

func (p *warpPreview) close() { p.stop(); p.removeUpdated() }

// Each request owns its player until the next gesture or workspace change.
// Cancel a slow response so it can never take over a newer audition.
func bindWarpPreview(eb *eventBinder, document js.Value, status func(js.Value, string)) *warpPreview {
	p := &warpPreview{}
	detached := func() {
		if workspacePresent(p.player) && !p.player.Get("isConnected").Bool() {
			p.stop()
		}
	}
	p.removeUpdated = workspaceUpdated.add(detached)
	eb.on(document, "gosx:navigate", func(js.Value) { p.stop() })
	eb.on(document, "input", func(e js.Value) {
		if elMatches(e.Get("target"), ".clip-warp [name=warpFrom],.clip-warp [name=warpMap]") {
			p.stop()
		}
	})
	eb.on(document, "click", func(e js.Value) {
		button := elClosest(e.Get("target"), "[data-warp-listen],[data-warp-original]")
		if !workspacePresent(button) {
			return
		}
		p.stop()
		panel := elClosest(button, ".clip-warp")
		get := func(name string) string { return panel.Call("querySelector", "[name="+name+"]").Get("value").String() }
		rate, frames := placementTicks(panel, "data-rate"), placementTicks(panel, "data-frames")
		seconds, err := strconv.ParseFloat(get("warpFrom"), 64)
		if err != nil || !(seconds >= 0 && seconds < float64(frames)/float64(rate)) {
			status(panel, "Choose a preview start inside the original clip.")
			return
		}
		from := min(frames-1, int64(math.Round(seconds*float64(rate))))
		text, label := "off", "Original"
		if elMatches(button, "[data-warp-listen]") {
			m, err := warp.Parse(get("warpMap"), frames)
			if err != nil {
				status(panel, err.Error())
				return
			}
			text, label = m.String(), "Draft"
		}
		body, _ := json.Marshal(map[string]any{"revision": get("revision"), "source_revision": get("source_revision"), "clip": get("pattern"), "map": text, "from_frame": from})
		ctx, cancel := context.WithCancel(context.Background())
		p.cancel = cancel
		player := panel.Call("querySelector", "audio")
		p.player = player
		status(panel, "Preparing "+label+"…")
		headers := map[string]string{"Content-Type": "application/json", "X-CSRF-Token": get("csrf_token")}
		go func() {
			resp, _, err := fetchJS(ctx, "/__clip/preview", methodPost, headers, string(body))
			if err == nil {
				err = checkResponseOKJS(ctx, resp)
			}
			var blob js.Value
			if err == nil {
				blob, err = awaitPromiseJS(ctx, resp.Call("blob"))
			}
			if ctx.Err() != nil || !player.Get("isConnected").Bool() {
				return
			}
			if err != nil {
				status(panel, err.Error())
				return
			}
			p.url = js.Global().Get("URL").Call("createObjectURL", blob).String()
			player.Set("src", p.url)
			player.Set("hidden", false)
			if !player.Call("hasAttribute", "data-level").Bool() {
				player.Set("volume", .3)
				player.Call("setAttribute", "data-level", "set")
			}
			status(panel, label+" · Dry clip preview, up to 8 seconds")
			if _, err := awaitPromiseJS(ctx, player.Call("play")); err != nil && ctx.Err() == nil {
				status(panel, "Press Play on the clip preview.")
			}
		}()
	})
	return p
}
