//go:build js && wasm

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"syscall/js"
	"time"

	enginewasm "m31labs.dev/gosx/engine/wasm"
)

func mountSoundDesign(host enginewasm.Context) (enginewasm.Handle, error) {
	form := host.Mount().Call("querySelector", ".design-form")
	if !workspacePresent(form) {
		return nil, fmt.Errorf("sound design controls are missing")
	}
	ctx, cancel := context.WithCancel(context.Background())
	var events eventBinder
	get := func(selector string) js.Value { return form.Call("querySelector", selector) }
	render := get("[data-render-design]")
	status := get("[role=status]")
	player := get("audio")
	touch := get(".design-touch")
	var generation int
	refresh := func() {
		generation++
		player.Call("pause")
		if !player.Get("hidden").Bool() {
			player.Set("hidden", true)
			player.Call("removeAttribute", "src")
			player.Call("load")
		}
		status.Set("textContent", "Preview leaves the song unchanged.")
		for _, id := range []string{"a", "b"} {
			part := get("[data-design-part=" + id + "]")
			selected := part.Call("querySelector", "select").Get("value").String()
			panes := part.Call("querySelectorAll", "fieldset")
			for i := 0; i < panes.Length(); i++ {
				pane := panes.Index(i)
				active := workspaceAttr(pane, "data-design-patch") == selected
				pane.Set("hidden", !active)
				pane.Set("disabled", !active)
				if active {
					drawPart(pane, id)
				}
			}
			part.Call("querySelector", "button").Set("disabled", selected == "")
			if id == "b" {
				touch.Set("hidden", selected == "")
			}
		}
		drawTouch(touch)
		render.Set("disabled", false)
	}
	events.on(form, "input", func(e js.Value) {
		if e.Get("target").Call("matches", "select,input[type=range]").Bool() {
			refresh()
		}
	})
	events.on(form, "click", func(e js.Value) {
		button := e.Get("target").Call("closest", "button")
		if !workspacePresent(button) {
			return
		}
		if id := workspaceAttr(button, "data-reset-part"); id != "" {
			sliders := get("[data-design-part="+id+"] fieldset:not([hidden])").Call("querySelectorAll", "input")
			for i := 0; i < sliders.Length(); i++ {
				input := sliders.Index(i)
				input.Set("value", input.Get("defaultValue"))
			}
			refresh()
		}
		if soft, hard, ok := strings.Cut(workspaceAttr(button, "data-design-mix"), ","); ok {
			get("[name=soft]").Set("value", soft)
			get("[name=hard]").Set("value", hard)
			refresh()
		}
	})
	events.on(player, "canplay", func(js.Value) {
		if !player.Get("hidden").Bool() {
			status.Set("textContent", "Ready to play. Your song is unchanged.")
		}
	})
	events.on(player, "error", func(js.Value) {
		if !player.Get("hidden").Bool() {
			status.Set("textContent", "Preview unavailable. Render it again.")
		}
	})
	events.on(render, "click", func(js.Value) {
		values := map[string]string{}
		workspaceFormEntries(form, func(name, value string) { values[name] = value })
		generation++
		current := generation
		render.Set("disabled", true)
		status.Set("textContent", "Rendering preview…")
		go func() {
			id, err := designPreviewID(ctx, values)
			if current != generation || ctx.Err() != nil {
				return
			}
			render.Set("disabled", false)
			if err != nil {
				status.Set("textContent", err.Error())
				return
			}
			player.Set("hidden", false)
			player.Set("src", "/media/instrument-draft?id="+id)
			player.Set("preload", "auto")
			player.Call("load")
		}()
	})
	refresh()
	form.Call("setAttribute", "data-design-ready", "true")
	return enginewasm.HandleFunc(func() { cancel(); player.Call("pause"); events.releaseAll() }), nil
}

func designPreviewID(ctx context.Context, values map[string]string) (string, error) {
	body, _ := json.Marshal(values)
	resp, err := nativeRequest{Method: methodPost, Path: "/__actions/design-preview", Body: body, Timeout: 10 * time.Second, Limit: 16 << 10, Headers: map[string]string{
		"Content-Type": "application/json", "Accept": "application/json", "X-CSRF-Token": values["csrf_token"],
	}}.do(ctx)
	if err != nil {
		return "", fmt.Errorf("could not reach the preview service")
	}
	data, err := liveActionResult("design-preview", resp)
	if err != nil {
		return "", err
	}
	var reply struct{ ID string }
	if json.Unmarshal(data, &reply) != nil || reply.ID == "" {
		return "", fmt.Errorf("the service returned no preview")
	}
	return reply.ID, nil
}

func designValues(panel js.Value) map[string]float64 {
	values := map[string]float64{}
	fields := panel.Call("querySelectorAll", "input[type=range]")
	for i := 0; i < fields.Length(); i++ {
		field := fields.Index(i)
		key := field.Get("name").String()
		if _, after, ok := strings.Cut(key, "."); ok {
			key = after
		}
		text := field.Get("value").String()
		values[key], _ = strconv.ParseFloat(text, 64)
		value := text + workspaceAttr(field, "data-unit")
		field.Call("setAttribute", "aria-valuetext", value)
		field.Get("nextElementSibling").Set("textContent", value)
	}
	return values
}

// Draw the editable envelope separately from the rendered audio. The hold
// segment has a fixed display length because key-up is up to the player.
func drawPart(pane js.Value, id string) {
	values := designValues(pane)
	canvas := pane.Call("querySelector", "canvas")
	c := canvas.Call("getContext", "2d")
	if !workspacePresent(c) {
		return
	}
	w, h := canvas.Get("width").Float(), canvas.Get("height").Float()
	c.Call("clearRect", 0, 0, w, h)
	scale := (w - 24) / (values["attack"] + values["decay"] + 400 + values["release"])
	a := 12 + scale*values["attack"]
	d := a + scale*values["decay"]
	y := h - 12 - (h-32)*values["sustain"]
	c.Call("beginPath")
	c.Call("moveTo", 12, h-12)
	for _, pt := range [][2]float64{{a, 20}, {d, y}, {d + 400*scale, y}, {w - 12, h - 12}} {
		c.Call("lineTo", pt[0], pt[1])
	}
	color := "#79dfbd"
	if id == "b" {
		color = "#ffc477"
	}
	c.Set("strokeStyle", color)
	c.Set("lineWidth", 4)
	c.Call("stroke")
	c.Set("fillStyle", color+"22")
	c.Call("fill")
	for _, pt := range [][2]float64{{a, 20}, {d, y}, {d + 400*scale, y}} {
		c.Call("beginPath")
		c.Call("arc", pt[0], pt[1], 6, 0, 6.283185307)
		c.Set("fillStyle", color)
		c.Call("fill")
	}
}

func drawTouch(panel js.Value) {
	values := designValues(panel)
	canvas := panel.Call("querySelector", "canvas")
	c := canvas.Call("getContext", "2d")
	if !workspacePresent(c) {
		return
	}
	w, h := canvas.Get("width").Float(), canvas.Get("height").Float()
	c.Call("clearRect", 0, 0, w, h)
	for i := range 32 {
		x := float64(i) * w / 32
		b := (values["soft"] + (values["hard"]-values["soft"])*float64(i)/31) * h / 100
		c.Set("fillStyle", "#ffc477")
		c.Call("fillRect", x, 0, w/32-5, b)
		c.Set("fillStyle", "#79dfbd")
		c.Call("fillRect", x, b+3, w/32-5, max(0, h-b-3))
	}
}
