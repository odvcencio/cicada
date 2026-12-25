//go:build js && wasm

package main

import (
	"context"
	"fmt"
	"strconv"
	"syscall/js"

	enginewasm "m31labs.dev/gosx/engine/wasm"
)

func mountFoley(host enginewasm.Context) (enginewasm.Handle, error) {
	form := host.Mount().Call("querySelector", ".foley-form")
	if !workspacePresent(form) {
		return nil, fmt.Errorf("missing SFX designer")
	}
	get := func(selector string) js.Value { return form.Call("querySelector", selector) }
	keepForm := host.Mount().Call("querySelector", ".foley-keep")
	if !workspacePresent(keepForm) {
		return nil, fmt.Errorf("missing Keep in song form")
	}
	getKeep := func(selector string) js.Value { return keepForm.Call("querySelector", selector) }
	player, status, next, take := get("audio"), get("[role=status]"), get("button[type=button]"), get("[name=take]")
	var events eventBinder
	var generation int
	ctx, cancel := context.WithCancel(context.Background())
	syncKeep := func() {
		data := js.Global().Get("FormData").New(form)
		for _, name := range []string{"family", "material", "seed", "pitch", "length", "texture", "spread", "take", "count"} {
			field := getKeep(`[name="` + name + `"]`)
			if workspacePresent(field) {
				field.Set("value", data.Call("get", name).String())
			}
		}
	}
	update := func() {
		generation++
		syncKeep()
		q := js.Global().Get("URLSearchParams").New(js.Global().Get("FormData").New(form))
		q.Call("delete", "back")
		q.Call("set", "format", "preview")
		player.Set("src", "/media/sfx/v1?"+q.Call("toString").String())
		status.Set("textContent", "Ready for take "+take.Get("value").String())
	}
	play := func() {
		update()
		id := generation
		promise := player.Call("play")
		status.Set("textContent", "Playing take "+take.Get("value").String())
		go func() {
			if _, err := awaitPromiseJS(ctx, promise); err != nil && ctx.Err() == nil && id == generation {
				status.Set("textContent", "Preview unavailable. Press play to retry.")
			}
		}()
	}
	events.on(form, "input", func(e js.Value) {
		el := e.Get("target")
		if el.Get("type").String() == "range" {
			el.Get("nextElementSibling").Set("textContent", el.Get("value"))
		}
		if el.Get("name").String() == "count" {
			syncKeep()
		} else {
			update()
		}
	})
	events.on(keepForm, "submit", func(e js.Value) {
		if !form.Call("reportValidity").Bool() {
			e.Call("preventDefault")
			return
		}
		syncKeep()
	})
	events.on(form, "submit", func(e js.Value) {
		btn := e.Get("submitter")
		if workspacePresent(btn) && btn.Get("name").String() == "format" {
			return
		}
		e.Call("preventDefault")
		play()
	})
	events.on(next, "click", func(js.Value) {
		if !form.Call("reportValidity").Bool() {
			return
		}
		n, _ := strconv.Atoi(take.Get("value").String())
		take.Set("value", strconv.Itoa(n%16+1))
		play()
	})
	events.on(player, "ended", func(js.Value) {
		status.Set("textContent", "Take "+take.Get("value").String()+" · 48 kHz / 24-bit stereo")
	})
	next.Set("hidden", false)
	return enginewasm.HandleFunc(func() { cancel(); player.Call("pause"); events.releaseAll() }), nil
}
