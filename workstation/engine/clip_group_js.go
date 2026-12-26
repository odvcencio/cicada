//go:build js && wasm

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"syscall/js"
	"time"

	"m31labs.dev/cicada/internal/warp"
)

func warpField(panel js.Value, name string) string {
	if v := panel.Call("querySelector", "[name="+name+"]"); workspacePresent(v) {
		return v.Get("value").String()
	}
	return ""
}

func warpListenInput(panel js.Value, input map[string]any) {
	if links := warpField(panel, "warpLink"); links != "" {
		input["link"] = strings.Split(links, ",")
		if id := warpField(panel, "warpPlacement"); id != "" {
			input["placement"], input["independent"] = id, true
		}
	}
	monitor := panel.Call("querySelector", "[data-warp-monitor]")
	if workspacePresent(monitor) && !monitor.Get("hidden").Bool() {
		if solo := monitor.Get("value").String(); solo != "" {
			input["solo"] = solo
		} else {
			input["mix"] = true
		}
	}
}

func warpOverview(ctx context.Context, query string) (*warp.Overview, error) {
	resp, call, err := fetchJS(ctx, "/__clip/overview?"+query, methodGet, nil, nil)
	if err != nil {
		return nil, err
	}
	if err = checkResponseOKJS(ctx, resp); err != nil {
		return nil, err
	}
	body, err := call.await(resp.Call("text"))
	if err != nil {
		return nil, err
	}
	var data warp.Overview
	if err = json.Unmarshal([]byte(body.String()), &data); err != nil || data.Schema != warp.OverviewSchema || len(data.Members) < 2 {
		return nil, fmt.Errorf("Could not read the linked waveforms.")
	}
	return &data, nil
}

// A selection only becomes audible and saveable once its attacks match
// this revision. Never let a canceled request replace a more recent group.
func bindWarpGroup(eb *eventBinder, document js.Value, stop func(), syncDraft func(js.Value), redraw func(js.Value, *warp.Overview), status func(js.Value, string)) (reset func(js.Value), close func()) {
	var cancel context.CancelFunc
	var active js.Value
	abort := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
		active = js.Undefined()
	}
	remove := workspaceUpdated.add(func() {
		if workspacePresent(active) && !active.Get("isConnected").Bool() {
			abort()
		}
	})
	eb.on(document, "gosx:navigate", func(js.Value) { abort() })
	busy := func(panel js.Value, wait bool) {
		panel.Call("setAttribute", "aria-busy", fmt.Sprint(wait))
		nodes := panel.Call("querySelectorAll", "[data-warp-snap],[data-warp-save],[data-warp-original],[data-warp-listen]")
		for i := 0; i < nodes.Length(); i++ {
			nodes.Index(i).Set("disabled", wait)
		}
	}
	reset = func(panel js.Value) {
		if !workspacePresent(panel.Call("querySelector", "[data-warp-peers]")) {
			return
		}
		abort()
		busy(panel, false)
		checked := panel.Call("querySelectorAll", "[data-warp-peer]:checked")
		for i := 0; i < checked.Length(); i++ {
			checked.Index(i).Set("checked", false)
		}
		panel.Call("querySelector", "[name=warpLink]").Set("value", "")
		panel.Call("querySelector", "[data-warp-save]").Set("textContent", "Save warp")
		panel.Call("querySelector", "[data-warp-monitor]").Set("hidden", true)
		redraw(panel, nil)
		syncDraft(panel)
	}
	eb.capture(document, "submit", func(e js.Value) {
		if form := e.Get("target"); elMatches(form, `.clip-warp[aria-busy="true"] form`) {
			workspaceStop(e)
		}
	})
	eb.on(document, "change", func(e js.Value) {
		t := e.Get("target")
		if !elMatches(t, "[data-warp-peer],.clip-warp [name=warpPlacement], [data-warp-monitor]") {
			return
		}
		panel := elClosest(t, ".clip-warp")
		stop()
		if elMatches(t, "[data-warp-monitor]") {
			status(panel, "Press Hear draft or Hear original to listen.")
			return
		}
		id := warpField(panel, "warpPlacement")
		if elMatches(t, "[name=warpPlacement]") {
			lists := panel.Call("querySelectorAll", "[data-warp-peers]")
			for i := 0; i < lists.Length(); i++ {
				node := lists.Index(i)
				node.Set("hidden", (workspaceAttr(node, "data-warp-peers") == "placement") != (id != ""))
			}
			reset(panel)
			if id != "" {
				status(panel, "Save changes to these placements only.")
			} else {
				status(panel, "Save changes to every use of the selected clips.")
			}
			return
		}
		abort()
		checked := panel.Call("querySelectorAll", "[data-warp-peer]:checked")
		if checked.Length() == 0 {
			reset(panel)
			status(panel, "Editing one recording.")
			return
		}
		names := make([]string, checked.Length())
		for i := range names {
			names[i] = checked.Index(i).Get("value").String()
		}
		links := strings.Join(names, ",")
		panel.Call("querySelector", "[name=warpLink]").Set("value", links)
		query := url.Values{"clip": {warpField(panel, "pattern")}, "link": {links}}
		if id != "" {
			query.Set("placement", id)
			query.Set("independent", "true")
		}
		syncDraft(panel)
		busy(panel, true)
		status(panel, "Finding attacks across recordings…")
		ctx, cancelRequest := context.WithCancel(context.Background())
		cancel, active = cancelRequest, panel
		go func() {
			// A run of checkbox changes needs one scan of the source files.
			timer := time.NewTimer(100 * time.Millisecond)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			data, err := warpOverview(ctx, query.Encode())
			if ctx.Err() != nil || !panel.Get("isConnected").Bool() {
				return
			}
			abort()
			if err == nil && (data.Revision != warpField(panel, "revision") || data.SourceRevision != warpField(panel, "source_revision")) {
				err = fmt.Errorf("Refresh Studio to use the saved recordings.")
			}
			if err != nil {
				reset(panel)
				status(panel, "Selection cleared. "+err.Error())
				return
			}
			monitor := panel.Call("querySelector", "[data-warp-monitor]")
			monitor.Set("length", 1)
			for _, name := range data.Members {
				opt := createEl(document, "option", "Solo · "+name)
				opt.Set("value", name)
				monitor.Call("appendChild", opt)
			}
			monitor.Set("selectedIndex", 0)
			monitor.Set("hidden", false)
			panel.Call("querySelector", "[data-warp-save]").Set("textContent", "Link and save")
			busy(panel, false)
			status(panel, fmt.Sprintf("%d recordings · %s guides · Save to phase lock", len(data.Members), data.Members[0]))
			redraw(panel, data)
		}()
	})
	return reset, func() { abort(); remove() }
}
