//go:build js && wasm

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"syscall/js"
	"time"

	"m31labs.dev/cicada/host/studiolayout"
	enginewasm "m31labs.dev/gosx/engine/wasm"
)

const desktopLayoutsPath = "/__studio/layouts"

func desktopPreset(id string, root js.Value) studiolayout.Layout {
	layout := studiolayout.Layout{View: "arrange", Dock: "clip", LibraryTab: "sounds",
		LibraryWidth: 288, CodeWidth: 416, DetailHeight: 304, LibraryOpen: true}
	workbench := root.Call("querySelector", "#studio-workbench")
	rect := workbench.Call("getBoundingClientRect")
	switch id {
	case "piano-roll":
		layout.LibraryOpen, layout.DetailOpen = false, true
		layout.DetailHeight = min(640, max(304, int(rect.Get("height").Float()*.62)))
	case "mix":
		layout.View, layout.Dock, layout.LibraryOpen = "mixer", "device", false
	}
	return layout
}

func visibleDesktopLayout(host enginewasm.Context) (studiolayout.Layout, error) {
	var layout studiolayout.Layout
	var libraryWidth, codeWidth, detailHeight float64
	for _, field := range []struct {
		signal string
		target any
	}{
		{"$view", &layout.View}, {"$dock", &layout.Dock}, {"$layout.libraryTab", &layout.LibraryTab},
		{"$layout.browserOpen", &layout.LibraryOpen}, {"$layout.codeOpen", &layout.CodeOpen}, {"$layout.codeSplit", &layout.CodeSplit}, {"$layout.detailOpen", &layout.DetailOpen},
		{"$layout.browserWidth", &libraryWidth}, {"$layout.codeWidth", &codeWidth}, {"$layout.dockHeight", &detailHeight},
	} {
		raw, err := host.SignalJSON(field.signal)
		if err != nil {
			return layout, err
		}
		if err := json.Unmarshal(raw, field.target); err != nil {
			return layout, err
		}
	}
	layout.LibraryWidth = int(math.Round(libraryWidth))
	layout.CodeWidth = int(math.Round(codeWidth))
	layout.DetailHeight = int(math.Round(detailHeight))
	return layout, layout.Validate()
}

func recallDesktopLayout(host enginewasm.Context, root js.Value, layout studiolayout.Layout) error {
	if err := layout.Validate(); err != nil {
		return err
	}
	// Batch the view and geometry. Neither the score nor the transport is
	// touched, and the editor nodes stay mounted.
	domSet(root, "data-layout-recalling", "")
	err := host.SetSignals(map[string]any{
		"$view": layout.View, "$dock": layout.Dock, "$layout.libraryTab": layout.LibraryTab,
		"$layout.browserOpen": layout.LibraryOpen, "$layout.codeOpen": layout.CodeOpen, "$layout.codeSplit": layout.CodeSplit, "$layout.detailOpen": layout.DetailOpen,
		"$layout.browserWidth": layout.LibraryWidth, "$layout.codeWidth": layout.CodeWidth, "$layout.dockHeight": layout.DetailHeight,
	})
	domDrop(root, "data-layout-recalling")
	if err != nil {
		return err
	}
	domDrop(root, "data-roll-expanded")
	setRollExpandLabel(root)
	root.Call("querySelector", "#studio-center").Call("setAttribute", "data-studio-region", layout.View)
	url := shellCurrentURL()
	query := url.Get("searchParams")
	query.Call("set", "tab", layout.View)
	query.Call("set", "dock", layout.Dock)
	query.Call("set", "library", layout.LibraryTab)
	query.Call("delete", "reveal")
	syncShellLocation(root, url)
	generation, _ := strconv.Atoi(workspaceAttr(root, "data-layout-generation"))
	domSet(root, "data-layout-generation", strconv.Itoa(generation+1))

	document := js.Global().Get("document")
	if workspaceAttr(document.Get("documentElement"), "data-gosx-navigation-state") == "pending" {
		intent := js.Global().Get(shellNavigationIntentKey)
		if !workspacePresent(intent) {
			intent = js.Global().Get("Object").New()
			js.Global().Set(shellNavigationIntentKey, intent)
		}
		intent.Set("view", layout.View)
		intent.Set("dock", layout.Dock)
		intent.Set("library", layout.LibraryTab)
		intent.Set("suppressReveal", true)
	}
	return nil
}

func bindDesktopLayouts(ctx context.Context, host enginewasm.Context, root js.Value, csrf string) func() {
	document := js.Global().Get("document")
	menu := root.Call("querySelector", "[data-desktop-layouts]")
	find := func(q string) js.Value { return menu.Call("querySelector", q) }
	status := find("[data-layout-status]")
	library := find("[data-layout-library]")
	summary := find("summary")
	var entries []studiolayout.Entry
	var current studiolayout.Entry
	var saveGeneration int
	saving, loading := false, false

	say := func(message string, failed bool) {
		status.Set("textContent", message)
		status.Call("toggleAttribute", "data-error", failed)
	}
	paint := func() {
		label := find("[data-layout-active]")
		label.Set("hidden", current.Name == "")
		label.Set("textContent", current.Name)
		for _, preset := range studiolayout.Presets {
			button := find("[data-layout-id=" + preset.ID + "]")
			domSet(button, "aria-pressed", strconv.FormatBool(preset.ID == current.ID))
		}
		if !workspacePresent(library) {
			return
		}
		list := find("[data-layout-entries]")
		list.Call("replaceChildren")
		for _, entry := range entries {
			row, button := document.Call("createElement", "li"), document.Call("createElement", "button")
			button.Set("type", "button")
			button.Set("textContent", entry.Name)
			domSet(button, "data-layout-id", entry.ID)
			domSet(button, "aria-pressed", strconv.FormatBool(entry.ID == current.ID))
			row.Call("append", button)
			list.Call("append", row)
		}
		update := find("[data-layout-update]")
		update.Set("hidden", len(current.ID) != 64)
		if len(current.ID) == 64 {
			update.Set("textContent", "Update "+current.Name)
		}
	}
	recall := func(entry studiolayout.Entry) {
		if ctx.Err() != nil || js.Global().Get("innerWidth").Float() < 800 {
			return
		}
		var err error
		if entry.ID == "code" {
			// Code covers the current song layout. Keep the underlying tabs,
			// pane sizes, and expanded piano roll intact for Back to song.
			err = host.SetSignals(map[string]any{"$layout.codeSplit": false, "$layout.codeOpen": true})
		} else {
			err = recallDesktopLayout(host, root, entry.Layout)
		}
		if err != nil {
			say("Could not recall this layout.", true)
			return
		}
		current = entry
		say("", false)
		paint()
		if menu.Get("open").Bool() {
			menu.Set("open", false)
			summary.Call("focus")
		}
	}
	load := func() {
		if loading || saving || !workspacePresent(library) {
			return
		}
		generation := saveGeneration
		loading = true
		go func() {
			defer func() { loading = false }()
			var saved studiolayout.Library
			err := readNativeJSON(ctx, desktopLayoutsPath, 4*time.Second, 256<<10, &saved)
			if ctx.Err() != nil || saveGeneration != generation {
				return
			}
			if err != nil || saved.Version != studiolayout.Version {
				say("Could not read saved layouts. Open Layouts to try again.", true)
				return
			}
			if !slices.Equal(entries, saved.Entries) {
				entries = saved.Entries
				paint()
			}
			if saved.Unreadable > 0 {
				say(fmt.Sprintf("%d saved layouts could not be read.", saved.Unreadable), true)
			}
		}()
	}
	save := func(replace bool) {
		if saving || !workspacePresent(library) {
			return
		}
		name := find("[data-layout-name]")
		title := workspaceString(name, "value")
		if replace {
			title = current.Name
		}
		if strings.TrimSpace(title) == "" {
			say("Enter a name for this layout.", true)
			name.Call("focus")
			return
		}
		layout, err := visibleDesktopLayout(host)
		if err != nil {
			say("Could not read the current desktop layout.", true)
			return
		}
		request := studiolayout.Save{Version: studiolayout.Version, Name: title, Layout: layout, Replace: replace}
		before := current.ID
		saveGeneration++
		saving = true
		say("Saving layout…", false)
		go func() {
			defer func() { saving = false }()
			entry, err := saveDesktopLayout(ctx, csrf, request)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				say(err.Error(), true)
				return
			}
			index := slices.IndexFunc(entries, func(a studiolayout.Entry) bool { return a.ID == entry.ID })
			if index == -1 {
				entries = append(entries, entry)
			} else {
				entries[index] = entry
			}
			slices.SortFunc(entries, func(a, b studiolayout.Entry) int {
				return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
			})
			if current.ID == before {
				current = entry
			}
			name.Set("value", "")
			paint()
			say("Saved "+entry.Name+".", false)
		}()
	}
	toggle := js.FuncOf(func(js.Value, []js.Value) any {
		if menu.Get("open").Bool() {
			load()
		}
		return nil
	})
	menu.Call("addEventListener", "toggle", toggle)

	click := js.FuncOf(func(_ js.Value, args []js.Value) any {
		target := args[0].Get("target")
		if !workspacePresent(target) || target.Get("closest").Type() != js.TypeFunction {
			return nil
		}
		if !menu.Call("contains", target).Bool() {
			if menu.Get("open").Bool() {
				menu.Set("open", false)
			}
			if workspacePresent(target.Call("closest", "#detail-tabs [data-gosx-tab]")) {
				_ = host.SetSignal("$layout.detailOpen", true)
			}
			return nil
		}
		if button := target.Call("closest", "button"); workspacePresent(button) {
			switch {
			case domHas(button, "data-layout-save"):
				save(false)
			case domHas(button, "data-layout-update"):
				save(true)
			default:
				id := workspaceAttr(button, "data-layout-id")
				for _, entry := range entries {
					if entry.ID == id {
						recall(entry)
						break
					}
				}
			}
		}
		return nil
	})
	document.Call("addEventListener", "click", click, true)
	key := js.FuncOf(func(_ js.Value, args []js.Value) any {
		event := args[0]
		if !menu.Get("open").Bool() || !menu.Call("contains", event.Get("target")).Bool() {
			return nil
		}
		switch {
		case event.Get("key").String() == "Escape":
			workspaceStop(event)
			menu.Set("open", false)
			summary.Call("focus")
		case event.Get("key").String() == "Enter" && domHas(event.Get("target"), "data-layout-name"):
			workspaceStop(event)
			save(false)
		}
		return nil
	})
	document.Call("addEventListener", "keydown", key, true)
	command := js.FuncOf(func(_ js.Value, args []js.Value) any {
		id := workspaceString(args[0].Get("detail"), "id")
		switch {
		case strings.HasPrefix(id, "dock."), id == "layout.detail.show":
			showSongPane(host, root)
			_ = host.SetSignal("$layout.detailOpen", true)
		case strings.HasPrefix(id, "view."), id == "layout.library.show":
			showSongPane(host, root)
		case id == "layout.code.split", id == "layout.code.focus":
			_ = host.SetSignal("$layout.codeOpen", true)
		}
		for _, preset := range studiolayout.Presets {
			if id == "layout.recall."+preset.ID {
				recall(studiolayout.Entry{ID: preset.ID, Name: preset.Name, Layout: desktopPreset(preset.ID, root)})
				break
			}
		}
		return nil
	})
	document.Call("addEventListener", "gosx:command", command)
	return func() {
		menu.Call("removeEventListener", "toggle", toggle)
		document.Call("removeEventListener", "click", click, true)
		document.Call("removeEventListener", "keydown", key, true)
		document.Call("removeEventListener", "gosx:command", command)
		toggle.Release()
		click.Release()
		key.Release()
		command.Release()
	}
}

func saveDesktopLayout(ctx context.Context, csrf string, input studiolayout.Save) (studiolayout.Entry, error) {
	body, err := json.Marshal(input)
	if err != nil {
		return studiolayout.Entry{}, err
	}
	request := nativeRequest{Method: methodPost, Path: desktopLayoutsPath, Body: body,
		Headers: map[string]string{"Content-Type": "application/json", "X-CSRF-Token": csrf}, Timeout: 4 * time.Second, Limit: 8192}
	response, err := request.send(ctx, nativeFetch, js.Global().Get("location").Get("origin").String())
	if err != nil {
		return studiolayout.Entry{}, fmt.Errorf("could not save the desktop layout")
	}
	if response.Status != statusOK {
		var failure struct {
			Message string `json:"error"`
		}
		if json.Unmarshal(response.Body, &failure) != nil || failure.Message == "" {
			return studiolayout.Entry{}, fmt.Errorf("could not save the desktop layout")
		}
		return studiolayout.Entry{}, fmt.Errorf("%s", failure.Message)
	}
	var entry studiolayout.Entry
	err = json.Unmarshal(response.Body, &entry)
	return entry, err
}
