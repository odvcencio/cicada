//go:build js && wasm

package main

import (
	"encoding/json"
	"strconv"
	"strings"
	"syscall/js"
	"time"

	enginewasm "m31labs.dev/gosx/engine/wasm"
)

// The editor's textarea counts UTF-16 units. The saved spans come from the
// server's syntax tree and are never applied to a changed buffer.
func bindClipSource(host enginewasm.Context, root js.Value) func() {
	u := &workspaceUI{root: root}
	document := js.Global().Get("document")
	selectedURL := ""
	active := true
	applySelection := func() {
		current := shellCurrentURL()
		location := current.Get("href").String()
		if !active || location == selectedURL || !current.Get("searchParams").Call("has", "codePattern").Bool() {
			return
		}
		link := root.Call("querySelector", "[data-code-jump-start]")
		editor := root.Call("querySelector", "#score textarea")
		if !workspacePresent(link) || !workspacePresent(editor) || editor.Call("getClientRects").Length() == 0 {
			return
		}
		selectedURL = location
		if codeClipDirty(editor) {
			shellSay("Save the Code draft to reveal its note source.")
			return
		}
		start := rollNumber(link, "data-code-jump-start")
		end := rollNumber(link, "data-code-jump-end")
		editor.Call("focus", map[string]any{"preventScroll": true})
		editor.Call("setSelectionRange", float64(start), float64(end))
		value := editor.Get("value").String()
		line, offset := 0, int64(0)
		for _, r := range value {
			if offset >= start {
				break
			}
			if r == '\n' {
				line++
			}
			offset++
			if r > 0xffff {
				offset++
			}
		}
		style := js.Global().Call("getComputedStyle", editor)
		height, _ := strconv.ParseFloat(strings.TrimSuffix(style.Get("lineHeight").String(), "px"), 64)
		editor.Set("scrollTop", max(0, height*float64(line-2)))
		editor.Call("dispatchEvent", js.Global().Get("Event").New("select", map[string]any{"bubbles": true}))
	}
	scheduleSelection := func() {
		time.AfterFunc(30*time.Millisecond, applySelection)
		time.AfterFunc(180*time.Millisecond, applySelection)
	}
	u.listen(document, "gosx:navigate", func(_ js.Value) {
		scheduleSelection()
	})
	scheduleSelection()
	u.listen(document, "click", func(event js.Value) {
		node := event.Get("target")
		if !u.owned(node) || node.Get("closest").Type() != js.TypeFunction || event.Get("button").Int() != 0 ||
			event.Get("ctrlKey").Bool() || event.Get("metaKey").Bool() || event.Get("shiftKey").Bool() || event.Get("altKey").Bool() {
			return
		}
		if goCode := node.Call("closest", "[data-clip-show-code]"); workspacePresent(goCode) {
			selectedURL = ""
			if note := root.Call("querySelector", "#detail-panel-clip .played-roll [data-roll-note][aria-current=true]"); workspacePresent(note) {
				var ref rollNote
				if json.Unmarshal([]byte(workspaceAttr(note, "data-roll-note")), &ref) == nil {
					u := js.Global().Get("URL").New(goCode.Get("href"))
					u.Get("searchParams").Call("set", "noteAt", strconv.FormatInt(ref.At, 10))
					u.Get("searchParams").Call("set", "notePitch", strconv.Itoa(ref.Pitch))
					domSet(goCode, "href", u.Get("pathname").String()+u.Get("search").String())
				}
			}
			_ = host.SetSignal("$layout.codeOpen", true)
			domSet(root, "data-phone-region", "code")
			scheduleSelection()
			return
		}
		link := node.Call("closest", "[data-code-show-clip]")
		if !workspacePresent(link) {
			return
		}
		editor := root.Call("querySelector", "#score textarea")
		if !workspacePresent(editor) || codeClipDirty(editor) {
			workspaceStop(event)
			shellSay("Save Code before opening a clip from the edited text.")
			return
		}
		type span struct{ Start, End int }
		var patterns []struct {
			span
			Name      string
			Played    bool
			Notes     []span
			Placement string
			Track     string
		}
		if json.Unmarshal([]byte(workspaceAttr(link, "data-code-show-clip")), &patterns) != nil {
			return
		}
		at := editor.Get("selectionStart").Int()
		dest := shellCurrentURL()
		q := dest.Get("searchParams")
		origin := q.Call("get", "codePattern")
		if origin.IsNull() {
			origin = q.Call("get", "pattern")
		}
		selected, previous := -1, -1
		for i, p := range patterns {
			if at >= p.Start && at <= p.End {
				selected = i
				break
			}
			if origin.Type() == js.TypeString && origin.String() == p.Name {
				previous = i
			}
		}
		if selected < 0 && previous < 0 {
			workspaceStop(event)
			shellSay("Place the Code cursor inside a pattern.")
			return
		}
		index := selected
		if index < 0 {
			index = previous
		}
		p := patterns[index]
		if existing := q.Call("get", "pattern"); existing.Type() != js.TypeString || existing.String() != p.Name {
			for _, key := range []string{"track", "scene", "placement"} {
				q.Call("delete", key)
			}
		}
		if q.Call("get", "placement").IsNull() && p.Placement != "" {
			q.Call("set", "placement", p.Placement)
			q.Call("set", "track", p.Track)
		}
		if selected >= 0 {
			for _, key := range []string{"step", "note", "noteAt", "notePitch"} {
				q.Call("delete", key)
			}
			for i, note := range p.Notes {
				if at >= note.Start && at <= note.End {
					if p.Played {
						q.Call("set", "note", strconv.Itoa(i))
					} else {
						q.Call("set", "step", strconv.Itoa(i+1))
					}
					break
				}
			}
		}
		q.Call("delete", "codePattern")
		q.Call("delete", "codeDraft")
		q.Call("set", "pattern", p.Name)
		q.Call("set", "dock", "clip")
		q.Call("set", "region", "detail")
		if workspaceAttr(root, "data-code-split") != "true" {
			_ = host.SetSignal("$layout.codeOpen", false)
		}
		domSet(link, "href", dest.Get("pathname").String()+dest.Get("search").String())
		_ = host.SetSignal("$dock", "clip")
		domSet(root, "data-phone-region", "detail")
	})
	return func() {
		active = false
		for _, event := range u.events {
			event.target.Call("removeEventListener", event.name, event.callback, true)
			event.callback.Release()
		}
	}
}

func codeClipDirty(editor js.Value) bool {
	value, baseline := editor.Get("value").String(), editor.Get("defaultValue").String()
	return value != baseline && value != workspaceEditorNormalized(baseline)
}
