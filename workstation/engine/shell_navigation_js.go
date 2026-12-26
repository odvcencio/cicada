//go:build js && wasm

package main

import (
	"context"
	"encoding/json"
	"strings"
	"syscall/js"

	enginewasm "m31labs.dev/gosx/engine/wasm"
)

const arrangeSectionStorage = "cicada:arrange:section"

func clearShellSelectionPending(root js.Value) {
	if link := root.Call("querySelector", "[data-selection-pending]"); workspacePresent(link) {
		link.Call("removeAttribute", "data-selection-pending")
		link.Call("removeAttribute", "aria-busy")
	}
}

// Placement gestures activate a link after updating the address locally.
// Mark that link before dispatching its click so the pending state is visible
// even when the synthetic click is handled during a Go callback.
func markShellSelectionPending(root, link js.Value) {
	if domHas(link, "data-selection-pending") {
		return
	}
	clearShellSelectionPending(root)
	domSet(link, "data-selection-pending", "")
	domSet(link, "aria-busy", "true")
	document := js.Global().Get("document")
	var check js.Func
	check = js.FuncOf(func(js.Value, []js.Value) any {
		defer check.Release()
		if root.Get("isConnected").Bool() && workspaceAttr(document.Get("documentElement"), "data-gosx-navigation-state") != "pending" {
			clearShellSelectionPending(root)
		}
		return nil
	})
	js.Global().Call("setTimeout", check, 0)
}

var rememberedArrangeSection string

// Storage can be unavailable in private browsing or under browser policies.
func arrangeSectionStorageValue(action, value string) (result string) {
	switch action {
	case "get":
		if rememberedArrangeSection != "" {
			return rememberedArrangeSection
		}
	case "set":
		rememberedArrangeSection = value
	case "clear":
		rememberedArrangeSection = ""
	}
	defer func() { _ = recover() }()
	storage := js.Global().Get("sessionStorage")
	switch action {
	case "get":
		if saved := storage.Call("getItem", arrangeSectionStorage); saved.Type() == js.TypeString {
			rememberedArrangeSection = saved.String()
			return rememberedArrangeSection
		}
	case "set":
		storage.Call("setItem", arrangeSectionStorage, value)
	case "clear":
		storage.Call("removeItem", arrangeSectionStorage)
	}
	return ""
}

func arrangeSectionKey(block js.Value) string {
	return workspaceAttr(block, "data-song-index") + "|" + workspaceAttr(block, "data-song-key") + "|" + workspaceAttr(block, "data-song-generation")
}

func discardArrangeSection(root, blocks js.Value) {
	for i := 0; i < blocks.Length(); i++ {
		block := blocks.Index(i)
		block.Set("open", false)
		discardDetailsDraft(block)
		block.Call("removeAttribute", "data-song-selected")
	}
	if status := root.Call("querySelector", "#arrangement [data-scene-open-status]"); workspacePresent(status) {
		status.Set("textContent", "The song changed. Choose Edit on a block to continue editing it.")
	}
	arrangeSectionStorageValue("clear", "")
}

func restoreArrangeSection(root js.Value) {
	if !workspacePresent(root.Call("querySelector", "#arrangement")) {
		return
	}
	blocks := root.Call("querySelectorAll", "#arrangement details.arrangement-block[data-song-key]")
	for i := 0; i < blocks.Length(); i++ {
		if block := blocks.Index(i); block.Get("open").Bool() {
			arrangeSectionStorageValue("set", arrangeSectionKey(block))
			return
		}
	}
	if saved := arrangeSectionStorageValue("get", ""); saved != "" {
		for i := 0; i < blocks.Length(); i++ {
			block := blocks.Index(i)
			if arrangeSectionKey(block) == saved {
				block.Call("setAttribute", "data-song-selected", "")
				block.Set("open", true)
				return
			}
		}
		discardArrangeSection(root, blocks)
		return
	}
}

func checkArrangeSection(root js.Value) {
	if saved := arrangeSectionStorageValue("get", ""); saved != "" {
		if !workspacePresent(root.Call("querySelector", "#arrangement")) {
			return
		}
		blocks := root.Call("querySelectorAll", "#arrangement details.arrangement-block[data-song-key]")
		found := false
		for i := 0; i < blocks.Length(); i++ {
			block := blocks.Index(i)
			if arrangeSectionKey(block) == saved {
				found = true
			} else if block.Get("open").Bool() {
				found = false
				break
			}
		}
		if !found {
			discardArrangeSection(root, blocks)
		}
	}
}

// A command that targets a song pane must reveal it, even if it
// reselects the current tab. An explicitly split editor stays beside it.
func showSongPane(host enginewasm.Context, root js.Value) {
	if workspaceAttr(root, "data-code-split") != "true" {
		_ = host.SetSignal("$layout.codeOpen", false)
	}
}

// Tab recipes own visibility and keyboard focus. Their shared selections also
// belong in the URL so saved forms, refreshes and modified clicks keep context.
func bindShellNavigation(host enginewasm.Context, root js.Value) (func(), error) {
	var releases []enginewasm.HandleFunc
	for name, choices := range map[string][]string{"view": {"arrange", "session", "mixer", "create"}, "dock": {"clip", "device", "automation", "takes"}, "layout.libraryTab": {"sounds", "samples", "takes"}} {
		release, err := host.SubscribeSignal("$"+name, func(raw json.RawMessage) {
			var value string
			if json.Unmarshal(raw, &value) != nil || !root.Get("isConnected").Bool() || domHas(root, "data-layout-recalling") {
				return
			}
			for _, choice := range choices {
				if value != choice {
					continue
				}
				url := shellCurrentURL()
				previous := url.Get("href").String()
				key := name
				if name == "layout.libraryTab" {
					key = "library"
					url.Get("searchParams").Call("delete", "reveal")
				}
				if name == "view" {
					key = "tab"
					root.Call("querySelector", "#studio-center").Call("setAttribute", "data-studio-region", value)
					if value != "arrange" {
						url.Set("hash", "")
					}
				}
				url.Get("searchParams").Call("set", key, value)
				// A placement open may already have synchronized this context
				// before setting the signal. Do not walk every link twice.
				if url.Get("href").String() != previous {
					syncShellLocation(root, url)
				}
				return
			}
		})
		if err != nil {
			for _, previous := range releases {
				previous()
			}
			return nil, err
		}
		releases = append(releases, release)
	}
	document := js.Global().Get("document")
	// Mark the requested link while GoSX loads its destination. The current
	// selection remains unchanged until navigation succeeds.
	clearSelection := func() { clearShellSelectionPending(root) }
	selectionState := js.FuncOf(func(js.Value, []js.Value) any {
		if workspaceAttr(document.Get("documentElement"), "data-gosx-navigation-state") != "pending" {
			clearSelection()
		}
		return nil
	})
	selectionObserver := js.Global().Get("MutationObserver").New(selectionState)
	selectionObserver.Call("observe", document.Get("documentElement"), map[string]any{"attributes": true, "attributeFilter": []any{"data-gosx-navigation-state"}})
	remember := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) > 0 && root.Get("isConnected").Bool() {
			rememberRevealActivation(args[0])
			rememberPendingShellChoice(root, args[0])
		}
		return nil
	})
	// Wait for the managed navigation to finish before changing the visible
	// dock: it can be refused while the user has unsaved work.
	pendingScenePatternURL := ""
	restore := js.FuncOf(func(js.Value, []js.Value) any {
		clearSelection()
		restorePendingShellChoice(host, root)
		if pendingScenePatternURL != "" && root.Get("isConnected").Bool() && shellCurrentURL().Get("href").String() == pendingScenePatternURL {
			_ = host.SetSignal("$dock", "clip")
			_ = host.SetSignal("$layout.detailOpen", true)
			root.Call("setAttribute", "data-phone-region", "detail")
		}
		pendingScenePatternURL = ""
		revealShellBrowserDestination(host, root)
		return nil
	})
	document.Call("addEventListener", "click", remember, true)
	document.Call("addEventListener", "gosx:navigate", restore)
	focusChanged := js.FuncOf(func(js.Value, []js.Value) any {
		intent := js.Global().Get("__cicadaRevealActivation")
		if workspacePresent(intent) {
			intent.Set("focusChanged", true)
		}
		return nil
	})
	document.Call("addEventListener", "focusin", focusChanged, true)
	// Keep can commit before the refreshed history forms arrive. Block direct
	// form submits while the history lock holds (history_lock.go).
	historyPending := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) > 0 {
			event := args[0]
			form := event.Get("target")
			if workspacePresent(form) && form.Get("hasAttribute").Type() == js.TypeFunction && (workspaceAttr(form, "id") == "undo-form" || workspaceAttr(form, "id") == "redo-form") && history.Locked() {
				event.Call("preventDefault")
				event.Call("stopImmediatePropagation")
			}
		}
		return nil
	})
	document.Call("addEventListener", "submit", historyPending, true)
	restorePendingShellChoice(host, root)
	// A direct link to a clip's source takes precedence over the saved
	// closed state. Closing Code clears the region so refresh respects it.
	if workspaceAttr(root, "data-phone-region") == "code" {
		_ = host.SetSignal("$layout.codeOpen", true)
	}
	revealShellBrowserDestination(host, root)
	restoreArrangeSection(root)
	removeArrangeUpdated := workspaceUpdated.add(func() {
		if root.Get("isConnected").Bool() {
			checkArrangeSection(root)
		}
	})
	localClick := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) == 0 || !root.Get("isConnected").Bool() {
			return nil
		}
		event := args[0]
		if event.Get("defaultPrevented").Bool() || event.Get("ctrlKey").Bool() || event.Get("metaKey").Bool() || event.Get("shiftKey").Bool() || event.Get("altKey").Bool() {
			return nil
		}
		target := event.Get("target")
		if !workspacePresent(target) || target.Get("closest").Type() != js.TypeFunction {
			return nil
		}
		if link := target.Call("closest", "a.pattern-choice, a.placement-select, a.timeline-clip"); workspacePresent(link) {
			held := false
			heldLiveNotes.Range(func(_, check any) bool {
				held = check.(func() bool)()
				return !held
			})
			// Placement selection updates the URL before it activates the
			// managed link, so the destination may already match location.
			if !held && !hasUnsavedWork() && nativeCapture.Get().State.Active == "" &&
				workspaceAttr(document.Get("documentElement"), "data-gosx-navigation-state") != "pending" {
				markShellSelectionPending(root, link)
			}
		}
		pendingScenePatternURL = ""
		if summary := target.Call("closest", "#arrangement details.arrangement-block > summary"); workspacePresent(summary) {
			block := summary.Get("parentElement")
			if block.Get("open").Bool() {
				arrangeSectionStorageValue("clear", "")
				discardDetailsDraft(block)
				block.Call("removeAttribute", "data-song-selected")
			}
		}
		// Reveal the editor only after this link's destination has loaded.
		if link := target.Call("closest", "[data-scene-pattern-open]"); workspacePresent(link) {
			reason := ""
			switch {
			case nativeCapture.Get().State.Active != "":
				reason = "Finish recording before opening a pattern."
			case workspacePresent(root.Call("querySelector", "[data-gosx-form-state=pending]")), workspaceAttr(document.Get("documentElement"), "data-gosx-navigation-state") == "pending":
				reason = "Wait for the current action to finish before opening a pattern."
			case hasUnsavedWork():
				reason = "Save or discard unsaved edits before opening a pattern."
			}
			if reason != "" {
				event.Call("preventDefault")
				if status := root.Call("querySelector", "[data-scene-open-status]"); workspacePresent(status) {
					status.Set("textContent", reason)
				}
				return nil
			}
			pendingScenePatternURL = link.Get("href").String()
			return nil
		}
		// Selecting a scene block uses the already-rendered forms: it must not
		// navigate away from a Live engine that may be holding notes.
		edit := target.Call("closest", ".timeline-edit[data-song-index]")
		if workspacePresent(edit) {
			index := workspaceAttr(edit, "data-song-index")
			blocks := root.Call("querySelectorAll", ".arrangement-block[data-song-index]")
			var selected js.Value
			for i := 0; i < blocks.Length(); i++ {
				block := blocks.Index(i)
				if workspaceAttr(block, "data-song-index") == index {
					selected = block
					continue
				}
				block.Call("removeAttribute", "data-song-selected")
				block.Set("open", false)
				discardDetailsDraft(block)
			}
			if workspacePresent(selected) {
				event.Call("preventDefault")
				arrangeSectionStorageValue("set", arrangeSectionKey(selected))
				if status := root.Call("querySelector", "#arrangement [data-scene-open-status]"); workspacePresent(status) {
					status.Set("textContent", "")
				}
				selected.Call("setAttribute", "data-song-selected", "")
				selected.Set("open", true)
				summary := selected.Call("querySelector", "summary")
				if workspacePresent(summary) {
					summary.Call("scrollIntoView", map[string]any{"block": "nearest", "inline": "nearest", "behavior": "auto"})
					if event.Get("detail").Int() == 0 {
						summary.Call("focus", map[string]any{"preventScroll": true})
					}
				}
			}
			return nil
		}
		// Managed navigation retains the shell controller, so an explicit URL
		// alone does not switch the existing dock signal. Reveal Automation
		// before following the catalog-selected amp curve link.
		if workspacePresent(target.Call("closest", "[data-amp-automation-link]")) {
			_ = host.SetSignal("$dock", "automation")
			_ = host.SetSignal("$layout.detailOpen", true)
			return nil
		}
		if workspacePresent(target.Call("closest", "[data-arrange-pattern-open], [data-placement-open], [data-code-show-clip]")) {
			_ = host.SetSignal("$layout.detailOpen", true)
		}
		// A Mixer strip's name opens that channel in Device.
		if choice := target.Call("closest", "[data-mixer-select]"); workspacePresent(choice) {
			_ = host.SetSignal("$dock", "device")
			_ = host.SetSignal("$layout.detailOpen", true)
			if js.Global().Get("innerWidth").Float() < 800 {
				root.Call("setAttribute", "data-phone-region", "detail")
				url := shellCurrentURL()
				url.Get("searchParams").Call("set", "region", "detail")
				syncShellLocation(root, url)
			}
			// The server's link names only the channel. Follow it with the
			// rest of the page's selections (pattern, placement, file) kept.
			url := shellCurrentURL()
			for key, value := range map[string]string{"tab": "mixer", "dock": "device", "deviceTrack": workspaceAttr(choice, "data-mixer-select")} {
				url.Get("searchParams").Call("set", key, value)
			}
			choice.Call("setAttribute", "href", url.Get("pathname").String()+url.Get("search").String())
			return nil
		}
		// Native fragment navigation emits popstate in WebKit and Chromium.
		// The navigation host can still remember the URL from before a local
		// tab switch and mistake that fragment for a different page. Reveal
		// these mounted workspaces directly, as the Record command does, so
		// moving within Arrange never disposes engines or unsaved drafts.
		jump := target.Call("closest", "a[data-reveal-vocals], .arrange-workspace-nav a[href]")
		if workspacePresent(jump) {
			href := workspaceAttr(jump, "href")
			if workspacePresent(domCall(jump, "closest", "[data-reveal-vocals]")) {
				event.Call("preventDefault")
				section := ""
				if domHas(jump, "data-record-section") {
					section = workspaceFieldValue(jump.Call("closest", "form"), "section")
				}
				go revealVocalWorkspace(context.Background(), host, root, event.Get("detail").Int() == 0, section)
			} else if href == "#arrangement" {
				pane := root.Call("querySelector", href)
				if workspacePresent(pane) {
					event.Call("preventDefault")
					url := shellCurrentURL()
					url.Set("hash", href)
					syncShellLocation(root, url)
					pane.Call("scrollIntoView", map[string]any{"block": "start", "behavior": "auto"})
				}
			}
			return nil
		}
		link := target.Call("closest", ".shell-phone-nav [data-shell-region]")
		if !workspacePresent(link) {
			return nil
		}
		region := workspaceAttr(link, "data-shell-region")
		for _, allowed := range []string{"browser", "center", "detail", "code"} {
			if region == allowed {
				event.Call("preventDefault")
				root.Call("setAttribute", "data-phone-region", region)
				if region != "code" {
					showSongPane(host, root)
				}
				if region == "browser" {
					_ = host.SetSignal("$layout.browserOpen", true)
				}
				if region == "code" {
					_ = host.SetSignal("$layout.codeOpen", true)
				}
				if region == "detail" {
					_ = host.SetSignal("$layout.detailOpen", true)
				}
				url := shellCurrentURL()
				if region != "browser" {
					url.Get("searchParams").Call("delete", "reveal")
				}
				url.Get("searchParams").Call("set", "region", region)
				syncShellLocation(root, url)
				break
			}
		}
		return nil
	})
	root.Call("addEventListener", "click", localClick)
	// Native controls own their activation keys. In particular, Space on a
	// sidebar summary must collapse it instead of toggling song playback.
	nativeKeys := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) == 0 {
			return nil
		}
		event := args[0]
		key := event.Get("key").String()
		if (key != " " && key != "Enter") || event.Get("ctrlKey").Bool() || event.Get("metaKey").Bool() || event.Get("altKey").Bool() || event.Get("shiftKey").Bool() {
			return nil
		}
		target := event.Get("target")
		if workspacePresent(target) && target.Get("closest").Type() == js.TypeFunction && workspacePresent(target.Call("closest", "button,summary")) {
			event.Call("stopPropagation")
		}
		return nil
	})
	root.Call("addEventListener", "keydown", nativeKeys)
	return func() {
		clearSelection()
		selectionObserver.Call("disconnect")
		selectionState.Release()
		document.Call("removeEventListener", "click", remember, true)
		document.Call("removeEventListener", "gosx:navigate", restore)
		document.Call("removeEventListener", "focusin", focusChanged, true)
		document.Call("removeEventListener", "submit", historyPending, true)
		removeArrangeUpdated()
		historyPending.Release()
		remember.Release()
		restore.Release()
		focusChanged.Release()
		for _, release := range releases {
			release()
		}
		root.Call("removeEventListener", "click", localClick)
		root.Call("removeEventListener", "keydown", nativeKeys)
		nativeKeys.Release()
		localClick.Release()
	}, nil
}

func rememberRevealActivation(event js.Value) {
	target := event.Get("target")
	if !workspacePresent(target) || target.Get("closest").Type() != js.TypeFunction {
		return
	}
	link := target.Call("closest", "a[href]")
	if !workspacePresent(link) {
		return
	}
	url := js.Global().Get("URL").New(link.Get("href"), js.Global().Get("location").Get("href"))
	panel := url.Get("searchParams").Call("get", "reveal")
	if panel.IsNull() || (panel.String() != "sampler" && panel.String() != "takes" && panel.String() != "sounds") {
		js.Global().Set("__cicadaRevealActivation", js.Undefined())
		return
	}
	intent := js.Global().Get("Object").New()
	intent.Set("keyboard", event.Get("detail").Int() == 0)
	intent.Set("panel", panel.String())
	intent.Set("focusChanged", false)
	js.Global().Set("__cicadaRevealActivation", intent)
}

// Apply a destination only after navigation succeeds (or when its URL is
// loaded directly), so a blocked navigation never changes the current layout.
func revealShellBrowserDestination(host enginewasm.Context, root js.Value) {
	if !root.Get("isConnected").Bool() {
		return
	}
	url := shellCurrentURL()
	panel := url.Get("searchParams").Call("get", "reveal")
	if panel.IsNull() || (panel.String() != "sampler" && panel.String() != "takes" && panel.String() != "sounds") {
		js.Global().Set("__cicadaRevealActivation", js.Undefined())
		return
	}
	activation := js.Global().Get("__cicadaRevealActivation")
	js.Global().Set("__cicadaRevealActivation", js.Undefined())
	showSongPane(host, root)
	_ = host.SetSignal("$layout.browserOpen", true)
	libraryTab := panel.String()
	if libraryTab == "sampler" {
		libraryTab = "samples"
	}
	_ = host.SetSignal("$layout.libraryTab", libraryTab)
	root.Call("setAttribute", "data-phone-region", "browser")
	url.Get("searchParams").Call("set", "region", "browser")
	url.Get("searchParams").Call("set", "library", libraryTab)
	// The signals persist the user's resulting layout. Consume the instruction
	// so a later explicit close remains closed after reload.
	url.Get("searchParams").Call("delete", "reveal")
	syncShellLocation(root, url)
	document := js.Global().Get("document")
	focus := document.Get("activeElement")
	var reveal js.Func
	reveal = js.FuncOf(func(js.Value, []js.Value) any {
		defer reveal.Release()
		if !root.Get("isConnected").Bool() || !document.Get("activeElement").Equal(focus) || workspaceAttr(root, "data-phone-region") != "browser" {
			return nil
		}
		section := root.Call("querySelector", "#library-tab-"+libraryTab)
		if workspacePresent(section) {
			section.Call("scrollIntoView", map[string]any{"block": "nearest", "inline": "nearest", "behavior": "auto"})
			if workspacePresent(activation) && activation.Get("keyboard").Bool() && !activation.Get("focusChanged").Bool() {
				section.Call("focus", map[string]any{"preventScroll": true})
			}
		}
		return nil
	})
	js.Global().Call("requestAnimationFrame", reveal)
}

func shellCurrentURL() js.Value {
	return js.Global().Get("URL").New(js.Global().Get("location").Get("href"))
}

func syncShellLocation(root, url js.Value) {
	window := js.Global()
	window.Get("history").Call("replaceState", window.Get("history").Get("state"), "", url.Get("href"))
	syncShellRegionLocation(root, url)
}

// Context changes affect links and form returns in newly projected regions as
// well as in the existing shell. This scoped form leaves browser history alone.
func syncShellRegionLocation(root, url js.Value) {
	window := js.Global()
	context := shellLocationContextFor(url)
	shell := root.Call("closest", "#studio-shell")
	if !workspacePresent(shell) {
		shell = root
	}
	phoneRegion := workspaceAttr(shell, "data-phone-region")
	ordinary := root.Call("querySelectorAll", "a[href]:not([data-mixer-select], [data-reveal-vocals], [data-scene-pattern-open], [data-clip-show-code], [data-code-show-clip], [data-shell-region], [data-gosx-tab])")
	for i := 0; i < ordinary.Length(); i++ {
		link := ordinary.Index(i)
		href := link.Call("getAttribute", "href").String()
		if next := shellContextualURL(href, url, context, true); next != href {
			link.Call("setAttribute", "href", next)
		}
	}
	links := root.Call("querySelectorAll", "a[href]:is([data-mixer-select], [data-reveal-vocals], [data-scene-pattern-open], [data-clip-show-code], [data-code-show-clip], [data-shell-region], [data-gosx-tab])")
	for i := 0; i < links.Length(); i++ {
		link := links.Index(i)
		href := workspaceAttr(link, "href")
		if href == "" || href[0] == '#' {
			continue
		}
		target := window.Get("URL").New(href, url.Get("href"))
		if !shellContextTarget(target, url) || target.Get("search").String() == "" {
			continue
		}
		copyShellContext(target, url)
		if link.Call("hasAttribute", "data-mixer-select").Bool() {
			target.Get("searchParams").Call("set", "tab", "mixer")
			target.Get("searchParams").Call("set", "dock", "device")
		}
		if link.Call("hasAttribute", "data-reveal-vocals").Bool() {
			target.Get("searchParams").Call("set", "dock", "takes")
		}
		// A scene clip opens its pattern in the Clip dock, whichever dock or
		// phone region is showing now.
		if link.Call("hasAttribute", "data-scene-pattern-open").Bool() {
			target.Get("searchParams").Call("set", "dock", "clip")
			target.Get("searchParams").Call("set", "region", "detail")
		}
		if link.Call("hasAttribute", "data-clip-show-code").Bool() {
			target.Get("searchParams").Call("set", "dock", "clip")
			target.Get("searchParams").Call("set", "region", "code")
		}
		if link.Call("hasAttribute", "data-code-show-clip").Bool() {
			target.Get("searchParams").Call("set", "dock", "clip")
			target.Get("searchParams").Call("set", "region", "detail")
		}
		if region := workspaceAttr(link, "data-shell-region"); region != "" {
			if region == phoneRegion {
				link.Call("setAttribute", "aria-current", "page")
			} else {
				link.Call("removeAttribute", "aria-current")
			}
			target.Get("searchParams").Call("set", "region", region)
		} else if workspaceAttr(link, "data-gosx-tab") != "" {
			container := link.Call("closest", "[data-gosx-tabs]")
			key := "dock"
			if workspaceAttr(container, "data-gosx-tabs-signal") == "$view" {
				key = "tab"
			} else if workspaceAttr(container, "data-gosx-tabs-signal") == "$layout.libraryTab" {
				key = "library"
			}
			target.Get("searchParams").Call("set", key, workspaceAttr(link, "data-gosx-tab"))
		}
		next := target.Get("pathname").String() + target.Get("search").String() + target.Get("hash").String()
		if href != next {
			link.Call("setAttribute", "href", next)
		}
	}
	// Managed form returns and GET pickers were rendered before the local tab
	// switch. Carry the same workspace context through their next server update.
	returns := root.Call("querySelectorAll", "input[name=__gosx_return_to]")
	for i := 0; i < returns.Length(); i++ {
		field := returns.Index(i)
		value := field.Get("value").String()
		if next := shellContextualURL(value, url, context, false); next != value {
			field.Set("value", next)
		}
	}
	forms := root.Call("querySelectorAll", "form[method=get]")
	for i := 0; i < forms.Length(); i++ {
		form := forms.Index(i)
		// The DOM action property is already an absolute, resolved URL.
		action := form.Get("action").String()
		studio := context.origin + "/studio"
		if action != studio && !strings.HasPrefix(action, studio+"?") && !strings.HasPrefix(action, studio+"#") {
			continue
		}
		for index, key := range []string{"tab", "dock", "library", "region"} {
			field := form.Call("querySelector", "input[type=hidden][name="+key+"]")
			if !workspacePresent(field) {
				field = window.Get("document").Call("createElement", "input")
				field.Set("type", "hidden")
				field.Set("name", key)
				form.Call("appendChild", field)
			}
			value := ""
			if context.values[index] != "" {
				value = context.values[index][1:]
			}
			if field.Get("value").String() != value {
				field.Set("value", value)
			}
		}
	}
}

func shellContextTarget(target, current js.Value) bool {
	return target.Get("origin").String() == current.Get("origin").String() && target.Get("pathname").String() == "/studio"
}

type shellLocationContext struct {
	origin, path string
	values       [4]string
}

func shellLocationContextFor(url js.Value) shellLocationContext {
	key := shellLocationContext{origin: url.Get("origin").String(), path: url.Get("pathname").String()}
	params := url.Get("searchParams")
	for i, name := range []string{"tab", "dock", "library", "region"} {
		if value := params.Call("get", name); !value.IsNull() {
			key.values[i] = "1" + value.String()
		}
	}
	return key
}

type shellURLCacheKey struct {
	context shellLocationContext
	raw     string
	link    bool
}

// Cache URL transformations, never DOM nodes. A newly patched node or a
// changed form value is therefore processed even when the context is stable.
var shellURLCache = make(map[shellURLCacheKey]string)

func shellContextualURL(raw string, url js.Value, context shellLocationContext, link bool) string {
	if link && (raw == "" || strings.HasPrefix(raw, "#") || !strings.Contains(raw, "?")) {
		return raw
	}
	// Most Studio links point to other routes. A single leading slash
	// resolves on this origin, so these cannot be shell context targets.
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
		path := raw
		if i := strings.IndexAny(path, "?#"); i >= 0 {
			path = path[:i]
		}
		if path != "/studio" && !strings.ContainsAny(path, ".%\\") {
			return raw
		}
	}
	key := shellURLCacheKey{context: context, raw: raw, link: link}
	if raw == "" || strings.HasPrefix(raw, "#") {
		// Empty and fragment-only return values inherit the entire current
		// query, including parameters outside the shell context.
		key.context.path = url.Get("href").String()
	}
	if cached, ok := shellURLCache[key]; ok {
		return cached
	}
	next := raw
	target := js.Global().Get("URL").New(raw, url.Get("href"))
	if shellContextTarget(target, url) && (!link || target.Get("search").String() != "") {
		copyShellContext(target, url)
		next = target.Get("pathname").String() + target.Get("search").String() + target.Get("hash").String()
	}
	if len(raw) <= 4096 && len(next) <= 4096 {
		if len(shellURLCache) >= 4096 {
			clear(shellURLCache)
		}
		shellURLCache[key] = next
		// Rewritten URLs are the usual input on the next sync.
		key.raw = next
		shellURLCache[key] = next
	}
	return next
}

func copyShellContext(target, current js.Value) {
	for _, key := range []string{"tab", "dock", "library", "region"} {
		if key == "region" && !target.Get("searchParams").Call("get", "reveal").IsNull() {
			continue
		}
		value := current.Get("searchParams").Call("get", key)
		if value.IsNull() {
			target.Get("searchParams").Call("delete", key)
		} else {
			target.Get("searchParams").Call("set", key, value)
		}
	}
}
