//go:build js && wasm

package main

import (
	"context"
	"syscall/js"
	"time"

	enginewasm "m31labs.dev/gosx/engine/wasm"
)

// Reveal the existing recording forms without navigating or replacing drafts.
// Record still submits their ordinary guarded action when recording is allowed.
func revealVocalWorkspace(ctx context.Context, host enginewasm.Context, root js.Value, keyboard bool, section string) bool {
	document := js.Global().Get("document")
	focus := document.Get("activeElement")
	vocals := root.Call("querySelector", "#vocals")
	arrange := root.Call("querySelector", "#detail-panel-takes")
	if !workspacePresent(vocals) || !workspacePresent(arrange) {
		return false
	}
	showSongPane(host, root)
	if err := host.SetSignal("$layout.detailOpen", true); err != nil {
		return false
	}
	if arrange.Get("hidden").Bool() {
		if err := host.SetSignal("$dock", "takes"); err != nil {
			return false
		}
	}
	deadline := time.Now().Add(time.Second)
	for arrange.Get("hidden").Bool() {
		if ctx.Err() != nil || !root.Get("isConnected").Bool() || time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
	if ctx.Err() != nil || !root.Get("isConnected").Bool() {
		return false
	}

	// Phone regions are server-rendered. Keep their URL and navigation links
	// consistent with the revealed pane so subsequent form returns stay here.
	root.Call("setAttribute", "data-phone-region", "detail")
	url := shellCurrentURL()
	url.Get("searchParams").Call("set", "region", "detail")
	url.Get("searchParams").Call("set", "dock", "takes")
	if section != "" {
		if form := vocals.Call("querySelector", ".vocal-record form"); workspacePresent(form) && setTakeSection(form, section) {
			url.Get("searchParams").Call("set", "recordSection", section)
		}
	}
	url.Set("hash", "")
	syncShellLocation(root, url)
	vocals.Call("scrollIntoView", map[string]any{"block": "start", "behavior": "auto"})
	if keyboard && (document.Get("activeElement").Equal(focus) || document.Get("activeElement").Equal(document.Get("body"))) {
		if tab := root.Call("querySelector", "#detail-tab-takes"); workspacePresent(tab) {
			tab.Call("focus", map[string]any{"preventScroll": true})
		}
	}
	return true
}
