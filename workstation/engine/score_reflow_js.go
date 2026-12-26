//go:build js && wasm

package main

import (
	"syscall/js"
	"time"
)

// GoSX wraps the highlighted text exactly like the native textarea.
// After a resize, read its completed layout once, away from the drag path.
// Never blur the editor or rewrite a selection to move the viewport.
type scoreReflow struct {
	pending *time.Timer
}

func (r *scoreReflow) cancel() {
	if r.pending != nil {
		r.pending.Stop()
		r.pending = nil
	}
}

func (r *scoreReflow) schedule(document, score js.Value, crossing bool) {
	r.cancel()
	editor := score.Call("querySelector", "#score textarea")
	active := document.Get("activeElement")
	if !workspacePresent(editor) || !crossing && !active.Equal(editor) {
		return
	}
	start := editor.Get("selectionStart").Int()
	scroll := editor.Get("scrollTop").Float()
	r.pending = time.AfterFunc(90*time.Millisecond, func() {
		if !editor.Get("isConnected").Bool() || start != editor.Get("selectionStart").Int() {
			return
		}
		// Changing regions can hide the phone navigation that had focus,
		// and a wider editor can clamp the old scroll position.
		now := document.Get("activeElement")
		if !active.Equal(now) && !(crossing && now.Equal(document.Get("body"))) {
			return
		}
		if y := editor.Get("scrollTop").Float(); y != scroll && y+editor.Get("clientHeight").Float()+1 < editor.Get("scrollHeight").Float() {
			return
		}
		revealScorePosition(score, editor, start)
	})
}

// Find the UTF-16 offset in the highlighted copy, which can be a single
// text node or thousands of syntax spans. Compare half the remaining text
// at each step. This keeps bridge calls logarithmic and all text in the DOM.
func scorePositionRect(highlight js.Value, offset int) js.Value {
	r := highlight.Get("ownerDocument").Call("createRange")
	str := js.Global().Get("String")
	node := highlight
	for node.Get("nodeType").Int() == 1 {
		children := node.Get("childNodes")
		lo, hi := 0, children.Length()
		if hi == 0 {
			return js.Undefined()
		}
		for hi-lo > 1 {
			mid := lo + (hi-lo)/2
			r.Call("setStart", node, lo)
			r.Call("setEnd", node, mid)
			units := str.New(r.Call("toString")).Get("length").Int()
			if offset < units {
				hi = mid
			} else {
				lo = mid
				offset -= units
			}
		}
		node = children.Index(lo)
	}
	if node.Get("nodeType").Int() != 3 || offset < 0 || offset > node.Get("length").Int() {
		return js.Undefined()
	}
	r.Call("setStart", node, offset)
	r.Call("collapse", true)
	return r.Call("getBoundingClientRect")
}

func revealScorePosition(scope, editor js.Value, offset int) {
	if editor.Get("scrollHeight").Int() <= editor.Get("clientHeight").Int() {
		return
	}
	highlight := scope.Call("querySelector", "#editor-highlight-content")
	if !workspacePresent(highlight) {
		return
	}
	rect := scorePositionRect(highlight, offset)
	if !workspacePresent(rect) || rect.Get("height").Float() <= 0 {
		return
	}
	viewport := editor.Call("getBoundingClientRect")
	y := rect.Get("top").Float() - viewport.Get("top").Float()
	h := rect.Get("height").Float()
	height := viewport.Get("height").Float()
	if y < 0 || y+h > height {
		editor.Set("scrollTop", max(0, editor.Get("scrollTop").Float()+y-(height-h)/2))
	}
}
