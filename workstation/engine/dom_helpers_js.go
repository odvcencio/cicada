//go:build js && wasm

package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"syscall/js"

	enginewasm "m31labs.dev/gosx/engine/wasm"
)

var pitchNames = [12]string{"C", "C♯", "D", "D♯", "E", "F", "F♯", "G", "G♯", "A", "A♯", "B"}

func pitchName(note int) string {
	m := ((note % 12) + 12) % 12
	oct := (note - m) / 12
	return fmt.Sprintf("%s%d", pitchNames[m], oct-1)
}

// These labels are plain text. Replacing textContent detaches the existing
// node and wakes the workbench's child-list observer, even for an identical
// string. Update the current text node without rebuilding the tab bindings.
//
//go:noinline
func syncLabel(node js.Value, text string) {
	if node.Get("textContent").Equal(js.ValueOf(text)) {
		return
	}
	if child := node.Get("firstChild"); workspacePresent(child) && child.Get("nodeType").Int() == 3 && child.Equal(node.Get("lastChild")) {
		child.Set("data", text)
		return
	}
	node.Set("textContent", text)
}

type domBinding struct {
	target  js.Value
	event   string
	capture bool
	fn      js.Func
}

type eventBinder struct {
	bindings []domBinding
}

func (b *eventBinder) on(target js.Value, event string, fn func(js.Value)) {
	b.listen(target, event, false, fn)
}

func (b *eventBinder) capture(target js.Value, event string, fn func(js.Value)) {
	b.listen(target, event, true, fn)
}

func (b *eventBinder) listen(target js.Value, event string, capture bool, fn func(js.Value)) {
	if !workspacePresent(target) {
		return
	}
	cb := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) > 0 {
			fn(args[0])
		}
		return nil
	})
	target.Call("addEventListener", event, cb, capture)
	b.bindings = append(b.bindings, domBinding{target: target, event: event, capture: capture, fn: cb})
}

func (b *eventBinder) releaseAll() {
	for _, item := range b.bindings {
		item.target.Call("removeEventListener", item.event, item.fn, item.capture)
		item.fn.Release()
	}
	b.bindings = nil
}

func elMatches(node js.Value, selector string) bool {
	return workspacePresent(node) && node.Get("matches").Type() == js.TypeFunction && node.Call("matches", selector).Bool()
}

func elClosest(node js.Value, selector string) js.Value {
	if !workspacePresent(node) || node.Get("closest").Type() != js.TypeFunction {
		return js.Undefined()
	}
	return node.Call("closest", selector)
}

func setStatusNode(node js.Value, msg string, isErr bool) {
	if !workspacePresent(node) {
		return
	}
	node.Set("textContent", msg)
	node.Call("toggleAttribute", "data-error", isErr)
}

func createEl(doc js.Value, tag, text string) js.Value {
	el := doc.Call("createElement", tag)
	if text != "" {
		el.Set("textContent", text)
	}
	return el
}

func setSelectOptions(sel js.Value, rows [][2]string, value, placeholder string) {
	if !workspacePresent(sel) {
		return
	}
	optCtor := js.Global().Get("Option")
	args := make([]any, 0, max(1, len(rows)))
	if len(rows) == 0 {
		args = append(args, optCtor.New(placeholder, ""))
	} else {
		for _, r := range rows {
			args = append(args, optCtor.New(r[1], r[0]))
		}
	}
	sel.Call("replaceChildren", args...)
	sel.Set("value", value)
}

func valueAsInt(input js.Value) (int, bool) {
	if !workspacePresent(input) {
		return 0, false
	}
	v := input.Get("valueAsNumber").Float()
	if math.IsNaN(v) || math.IsInf(v, 0) || v != math.Trunc(v) {
		return 0, false
	}
	return int(v), true
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func revokeObjectURL(u string) {
	if u != "" {
		js.Global().Get("URL").Call("revokeObjectURL", u)
	}
}

func resolveMountTarget(host enginewasm.Context, selector string) js.Value {
	if mount := host.Mount(); workspacePresent(mount) {
		if parent := mount.Get("parentElement"); workspacePresent(parent) {
			if found := parent.Call("querySelector", selector); workspacePresent(found) {
				return found
			}
		}
	}
	return js.Global().Get("document").Call("querySelector", selector)
}

func awaitPromiseJS(ctx context.Context, promise js.Value) (js.Value, error) {
	return (&fetchCall{ctx: ctx, aborted: true}).await(promise)
}

func fetchJS(ctx context.Context, url, method string, headers map[string]string, body any) (js.Value, *fetchCall, error) {
	if ctx == nil {
		return js.Undefined(), nil, errors.New("fetch context required")
	}
	if err := ctx.Err(); err != nil {
		return js.Undefined(), nil, err
	}
	ctrl := js.Global().Get("AbortController").New()
	call := &fetchCall{ctx: ctx, controller: ctrl}
	opts := map[string]any{"method": method, "signal": ctrl.Get("signal")}
	if len(headers) > 0 {
		h := map[string]any{}
		for k, v := range headers {
			h[k] = v
		}
		opts["headers"] = h
	}
	if body != nil {
		opts["body"] = body
	}
	resp, err := call.await(js.Global().Get("fetch").Invoke(url, opts))
	if err != nil {
		if ctx.Err() != nil {
			call.abort()
		}
		return js.Undefined(), nil, err
	}
	call.response = resp
	return resp, call, nil
}

func readResponseErrorJS(ctx context.Context, resp js.Value) string {
	status := resp.Get("status").Int()
	ct := ""
	if v := resp.Get("headers").Call("get", "Content-Type"); v.Type() == js.TypeString {
		ct = v.String()
	}
	if strings.Contains(ct, "json") {
		if obj, err := awaitPromiseJS(ctx, resp.Call("json")); err == nil && workspacePresent(obj) {
			if msg := obj.Get("error"); msg.Type() == js.TypeString && msg.String() != "" {
				return msg.String()
			}
		}
	} else if txt, err := awaitPromiseJS(ctx, resp.Call("text")); err == nil && txt.Type() == js.TypeString {
		if s := strings.TrimSpace(txt.String()); s != "" {
			return s
		}
	}
	return fmt.Sprintf("Request failed (%d)", status)
}

func checkResponseOKJS(ctx context.Context, resp js.Value) error {
	if resp.Get("ok").Bool() {
		return nil
	}
	return errors.New(readResponseErrorJS(ctx, resp))
}

func readResponseBytesJS(ctx context.Context, resp js.Value) ([]byte, error) {
	buf, err := awaitPromiseJS(ctx, resp.Call("arrayBuffer"))
	if err != nil {
		return nil, err
	}
	arr := js.Global().Get("Uint8Array").New(buf)
	out := make([]byte, arr.Get("byteLength").Int())
	js.CopyBytesToGo(out, arr)
	return out, nil
}
