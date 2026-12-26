//go:build js && wasm

package main

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"syscall/js"
)

func bindPlacementSelection(root js.Value) func() {
	const (
		selGroup = "[data-placement-selection]"
		selPick  = ".placement-pick input"
		selClear = "[data-placement-selection-clear]"
	)
	document := js.Global().Get("document")
	readSelection := func() []string {
		q, err := url.ParseQuery(strings.TrimPrefix(js.Global().Get("location").Get("search").String(), "?"))
		if err != nil {
			return nil
		}
		return q["clipSelection"]
	}
	projected := strings.Join(readSelection(), ",")

	showTimeRange := func(editor js.Value, useSection bool) {
		if !workspacePresent(editor) {
			return
		}
		form := editor.Call("querySelector", "form")
		timeline := elClosest(editor, "[data-placement-navigation]")
		if !workspacePresent(form) || !workspacePresent(timeline) {
			return
		}
		band := timeline.Call("querySelector", ".placement-edit-range")
		if !workspacePresent(band) {
			return
		}
		elems := form.Get("elements")
		barInput := elems.Get("bar")
		barsInput := elems.Get("bars")
		if useSection {
			if sel := form.Call("querySelector", "[data-time-section]"); workspacePresent(sel) {
				opts := sel.Get("selectedOptions")
				if opts.Length() > 0 {
					ds := opts.Index(0).Get("dataset")
					if first := ds.Get("timeFirst"); first.Type() == js.TypeString && first.String() != "" {
						barInput.Set("value", first.String())
						barsInput.Set("value", ds.Get("timeBars").String())
					}
				}
			}
		}
		firstVal, firstOK := valueAsInt(barInput)
		length, lenOK := valueAsInt(barsInput)
		bars, _ := strconv.Atoi(workspaceAttr(timeline, "data-placement-bars"))
		first := firstVal - 1
		hidden := !editor.Get("open").Bool() || !firstOK || !lenOK || bars <= 0 || first < 0 || first >= bars || length < 1
		band.Set("hidden", hidden)
		if !hidden {
			style := band.Get("style")
			style.Set("left", fmt.Sprintf("%g%%", 100*float64(first)/float64(bars)))
			style.Set("width", fmt.Sprintf("%g%%", 100*float64(min(length, bars-first))/float64(bars)))
		}
	}

	refresh := func(group js.Value, modeChanged bool) {
		if !workspacePresent(group) {
			return
		}
		timeline := elClosest(group, "[data-placement-navigation]")
		if !workspacePresent(timeline) {
			return
		}
		open := group.Get("open").Bool()
		if modeChanged {
			links := timeline.Call("querySelectorAll", ".placement-select")
			for i := 0; i < links.Length(); i++ {
				links.Index(i).Set("inert", open)
			}
		}
		count := timeline.Call("querySelectorAll", selPick+":checked").Length()
		if label := group.Call("querySelector", "[data-placement-selection-count]"); workspacePresent(label) {
			text := fmt.Sprintf("%d clips selected", count)
			if count == 1 {
				text = "1 clip selected"
			}
			label.Set("textContent", text)
			label.Set("hidden", false)
		}
		buttons := group.Call("querySelectorAll", "button")
		for i := 0; i < buttons.Length(); i++ {
			buttons.Index(i).Set("disabled", count == 0)
		}
		if clearBtn := group.Call("querySelector", selClear); workspacePresent(clearBtn) {
			clearBtn.Set("hidden", false)
		}
	}

	var eb eventBinder
	stopClipWarp := bindClipWarp(&eb, document)
	eb.on(document, "change", func(event js.Value) {
		target := event.Get("target")
		if elMatches(target, "[data-time-section]") {
			showTimeRange(elClosest(target, ".timeline-time"), true)
			return
		}
		if elMatches(target, selPick) {
			if nav := elClosest(target, "[data-placement-navigation]"); workspacePresent(nav) {
				refresh(nav.Call("querySelector", selGroup), false)
			}
		}
	})
	eb.on(document, "input", func(event js.Value) {
		input := event.Get("target")
		if !workspacePresent(input) {
			return
		}
		form := input.Get("form")
		name := workspaceString(input, "name")
		if !workspacePresent(form) || workspaceString(form, "id") != "timeline-time-form" || (name != "bar" && name != "bars") {
			return
		}
		if picker := form.Call("querySelector", "[data-time-section]"); workspacePresent(picker) {
			picker.Set("value", "")
		}
		showTimeRange(elClosest(input, ".timeline-time"), false)
	})
	eb.capture(document, "toggle", func(event js.Value) {
		target := event.Get("target")
		if elMatches(target, selGroup) {
			refresh(target, true)
		}
		if elMatches(target, ".timeline-time") {
			showTimeRange(target, false)
		}
	})
	eb.on(document, "click", func(event js.Value) {
		button := elClosest(event.Get("target"), selClear)
		if !workspacePresent(button) {
			return
		}
		group := elClosest(button, selGroup)
		if !workspacePresent(group) {
			return
		}
		if nav := elClosest(group, "[data-placement-navigation]"); workspacePresent(nav) {
			checked := nav.Call("querySelectorAll", selPick+":checked")
			for i := 0; i < checked.Length(); i++ {
				checked.Index(i).Set("checked", false)
			}
		}
		u, err := url.Parse(js.Global().Get("location").Get("href").String())
		if err == nil {
			q := u.Query()
			q.Del("clipSelection")
			u.RawQuery = q.Encode()
			js.Global().Get("history").Call("replaceState", js.Global().Get("history").Get("state"), "", u.String())
		}
		projected = ""
		refresh(group, false)
	})
	onUpdate := func(js.Value) {
		group := root.Call("querySelector", selGroup)
		if !workspacePresent(group) {
			group = document.Call("querySelector", selGroup)
		}
		selection := readSelection()
		next := strings.Join(selection, ",")
		if workspacePresent(group) && next != projected {
			names := make(map[string]bool, len(selection))
			for _, s := range selection {
				names[s] = true
			}
			if nav := elClosest(group, "[data-placement-navigation]"); workspacePresent(nav) {
				inputs := nav.Call("querySelectorAll", selPick)
				for i := 0; i < inputs.Length(); i++ {
					inp := inputs.Index(i)
					blockID := workspaceAttr(elClosest(inp, "[data-placement-block]"), "data-placement-block")
					inp.Set("checked", names[blockID])
				}
			}
			if at := group.Call("querySelector", "input[name=at]"); workspacePresent(at) {
				at.Set("value", "")
			}
		}
		projected = next
		refresh(group, true)
		editors := document.Call("querySelectorAll", ".timeline-time[open]")
		for i := 0; i < editors.Length(); i++ {
			showTimeRange(editors.Index(i), true)
		}
	}
	removeUpdated := workspaceUpdated.add(func() { onUpdate(js.Undefined()) })
	eb.on(document, "gosx:navigate", onUpdate)

	initial := root.Call("querySelector", selGroup)
	if !workspacePresent(initial) {
		initial = document.Call("querySelector", selGroup)
	}
	refresh(initial, true)
	return func() {
		removeUpdated()
		stopClipWarp()
		eb.releaseAll()
	}
}
