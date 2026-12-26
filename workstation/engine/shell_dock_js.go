//go:build js && wasm

package main

import (
	"encoding/json"
	"math"
	"strconv"
	"syscall/js"

	enginewasm "m31labs.dev/gosx/engine/wasm"
)

// Restored panel sizes are preferences, constrained by the current window.
// Keep the signal and drag bounds at that visible size so the first pointer or
// keyboard move responds immediately after a window resize.
func bindShellLayoutFit(host enginewasm.Context, root js.Value) (func(), error) {
	window := js.Global()
	workbench := root.Call("querySelector", "#studio-workbench")
	top := workbench.Call("querySelector", ".gsx-dock__top")
	status := workbench.Call("querySelector", ".gsx-dock__status")
	handle := workbench.Call("querySelector", "[aria-label='Resize Detail dock']")
	disposed, queued := false, false
	frame := 0
	fit := func() error {
		if disposed || !root.Get("isConnected").Bool() || window.Get("innerWidth").Float() < 800 {
			return nil // Phone regions fill the window; preserve the desktop preference.
		}
		if workspaceAttr(root, "data-code-split") != "true" && workbench.Call("querySelector", "#studio-code > details").Get("open").Bool() {
			return nil // Keep the song's pane sizes while its editor fills the workbench.
		}
		if err := fitShellColumns(host, workbench); err != nil {
			return err
		}
		height := workbench.Call("getBoundingClientRect").Get("height").Float()
		if height <= 0 || math.IsNaN(height) || math.IsInf(height, 0) {
			return nil
		}
		chrome := top.Call("getBoundingClientRect").Get("height").Float()
		if !status.IsNull() {
			chrome += status.Call("getBoundingClientRect").Get("height").Float()
		}
		available := math.Floor(max(0, height-chrome))
		minimum := min(120.0, available)
		center := min(200.0, max(0, available-minimum))
		maximum := min(640.0, available-center)
		// The recipe's keyboard and pointer steps are eight pixels from its minimum.
		maximum = minimum + math.Floor((maximum-minimum)/8)*8
		style := workbench.Get("style")
		style.Call("setProperty", "--studio-center-min", strconv.FormatFloat(center, 'f', 0, 64)+"px")
		style.Call("setProperty", "--studio-dock-min", strconv.FormatFloat(minimum, 'f', 0, 64)+"px")
		for _, bound := range [2]struct {
			name  string
			value float64
		}{{"min", minimum}, {"max", maximum}} {
			text := strconv.FormatFloat(bound.value, 'f', 0, 64)
			for _, name := range [2]string{"data-gosx-drag-" + bound.name, "aria-value" + bound.name} {
				if workspaceAttr(handle, name) != text {
					handle.Call("setAttribute", name, text)
				}
			}
		}
		current, err := enginewasm.ReadSignal[float64](host, "$layout.dockHeight")
		invalid := err != nil || math.IsNaN(current) || math.IsInf(current, 0)
		if invalid {
			current = 304
		}
		value := max(minimum, min(maximum, current))
		if invalid || value != current {
			return host.SetSignal("$layout.dockHeight", value)
		}
		return nil
	}
	// The editor measures wrapped rows when mounted. Opening a hidden
	// document or moving its splitter changes the content width without
	// resizing the window. Ask the mounted GoSX editor to remeasure once
	// per width change, preserving history, draft, selection and scroll.
	score := workbench.Call("querySelector", "#studio-code > details > .shell-scroll")
	// Expanding the on-disk comparison can narrow just the editor.
	scoreViewport := workbench.Call("querySelector", "#score .editor-surface-code")
	if !workspacePresent(scoreViewport) {
		scoreViewport = score
	}
	editorKey := window.Get("Symbol").Call("for", "gosx.editor.native")
	document := window.Get("document")
	skip := root.Call("querySelector", "a.skip")
	phone := window.Get("innerWidth").Int() < 800
	code, split, current := false, false, ""
	// On a phone the visible region owns the keyboard, even if the user
	// has a split layout saved for the desktop.
	syncWorkspace := func() {
		region := "center"
		if phone {
			region = workspaceAttr(root, "data-phone-region")
		} else if code && !split {
			region = "code"
		}
		if region == current {
			return
		}
		current = region
		focused := strconv.FormatBool(region == "code")
		domSet(root, "data-score-focused", focused)
		// The hidden clip inspector cannot affect the workbench grid.
		domSet(workbench, "data-score-focused", focused)
		_ = host.SetSignal("$scoreFocused", region == "code")
		target := "#studio-" + region
		if region == "code" {
			target = "#score"
		}
		domSet(skip, "href", target)
	}
	lastWidth := 0
	var focusFrom js.Value
	var reflow scoreReflow
	frameFn := js.FuncOf(func(js.Value, []js.Value) any {
		queued = false
		if !disposed && score.Get("isConnected").Bool() {
			narrow := window.Get("innerWidth").Int() < 800
			if narrow && !phone && code && !split && workspaceAttr(root, "data-phone-region") != "code" {
				// Keep the document in front when a full editor crosses the
				// phone breakpoint. A split desktop still defaults to the song.
				domSet(root, "data-phone-region", "code")
				url := shellCurrentURL()
				url.Get("searchParams").Call("set", "region", "code")
				syncShellLocation(root, url)
			}
			crossing := phone != narrow
			phone = narrow
			syncWorkspace()
			width := scoreViewport.Get("clientWidth").Int()
			if width > 0 && width != lastWidth {
				if refresh := window.Get("Reflect").Call("get", window, editorKey); refresh.Type() == js.TypeFunction {
					refresh.Invoke()
				}
				reflow.schedule(document, score, crossing)
			}
			if workspacePresent(focusFrom) {
				// Moving a button out of the layout drops browser focus.
				// Native focus also scrolls the actual caret into view after
				// wrapping. Leave a subsequent click or touch keyboard alone.
				active := document.Get("activeElement")
				if !phone && width > 0 && (active.Equal(focusFrom) || active.Equal(document.Get("body"))) {
					if editor := score.Call("querySelector", "#score textarea"); workspacePresent(editor) {
						editor.Call("focus")
					}
				}
				focusFrom = js.Undefined()
			}
			lastWidth = width
		}
		if err := fit(); err != nil && !disposed {
			root.Call("setAttribute", "data-shell-layout", "error")
		}
		return nil
	})
	schedule := func() {
		if disposed || queued {
			return
		}
		queued = true
		frame = window.Call("requestAnimationFrame", frameFn).Int()
	}
	// Paint the same pane state on the server when the shell next loads.
	rememberPanes := func() {
		library, libraryErr := enginewasm.ReadSignal[bool](host, "$layout.browserOpen")
		open, codeErr := enginewasm.ReadSignal[bool](host, "$layout.codeOpen")
		detail, detailErr := enginewasm.ReadSignal[bool](host, "$layout.detailOpen")
		beside, splitErr := enginewasm.ReadSignal[bool](host, "$layout.codeSplit")
		if libraryErr != nil || codeErr != nil || detailErr != nil || splitErr != nil {
			return
		}
		if current != "" && open && (!code || split != beside) && !phone && !domHas(root, "data-layout-recalling") {
			focusFrom = document.Get("activeElement")
		}
		code, split = open, beside
		domSet(root, "data-browser-open", strconv.FormatBool(library))
		domSet(root, "data-code-open", strconv.FormatBool(code))
		domSet(root, "data-detail-collapsed", strconv.FormatBool(!detail))
		domSet(root, "data-code-split", strconv.FormatBool(split))
		if !code && workspaceAttr(root, "data-phone-region") == "code" {
			domSet(root, "data-phone-region", "center")
			url := shellCurrentURL()
			query := url.Get("searchParams")
			query.Call("delete", "region")
			query.Call("delete", "codePattern")
			query.Call("delete", "codeDraft")
			syncShellLocation(root, url)
		}
		syncWorkspace()
		value := map[bool]string{true: "1", false: "0"}
		js.Global().Get("document").Set("cookie", "cicada_panes="+value[library]+value[code]+value[detail]+value[split]+"; Path=/; Max-Age=31536000; SameSite=Strict")
	}
	rememberPanes()
	var releaseSignals []enginewasm.HandleFunc
	for _, name := range []string{"dockHeight", "browserWidth", "codeWidth", "browserOpen", "codeOpen", "codeSplit", "detailOpen"} {
		pane := name == "browserOpen" || name == "codeOpen" || name == "codeSplit" || name == "detailOpen"
		release, err := host.SubscribeSignal("$layout."+name, func(json.RawMessage) {
			if pane {
				rememberPanes()
			}
			schedule()
		})
		if err != nil {
			for _, previous := range releaseSignals {
				previous()
			}
			frameFn.Release()
			return nil, err
		}
		releaseSignals = append(releaseSignals, release)
	}
	changed := js.FuncOf(func(js.Value, []js.Value) any { schedule(); return nil })
	regions := window.Get("MutationObserver").New(changed)
	regions.Call("observe", root, map[string]any{"attributeFilter": []any{"data-phone-region"}})
	observer := js.Undefined()
	if constructor := window.Get("ResizeObserver"); constructor.Type() == js.TypeFunction {
		observer = constructor.New(changed)
		observer.Call("observe", workbench)
		observer.Call("observe", top)
		observer.Call("observe", scoreViewport)
	}
	window.Call("addEventListener", "resize", changed)
	release := func() {
		disposed = true
		regions.Call("disconnect")
		reflow.cancel()
		for _, release := range releaseSignals {
			release()
		}
		window.Call("removeEventListener", "resize", changed)
		if workspacePresent(observer) {
			observer.Call("disconnect")
		}
		if queued {
			window.Call("cancelAnimationFrame", frame)
		}
		changed.Release()
		frameFn.Release()
		root.Call("removeAttribute", "data-shell-layout")
	}
	if err := fit(); err != nil {
		release()
		return nil, err
	}
	root.Call("setAttribute", "data-shell-layout", "ready")
	return release, nil
}
