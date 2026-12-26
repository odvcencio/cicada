//go:build js && wasm

package main

import (
	"context"
	"net/url"
	"sync"
	"sync/atomic"
	"syscall/js"
	"time"
)

// The disclosure, a gesture and a keyboard command can ask for the same
// inspector. They share one read. Only the original connected placeholder
// can receive the result, even if a later page reuses its placement ID.
type placementFields struct {
	ctx     context.Context
	root    js.Value
	pending sync.Map
	intent  atomic.Uint64
}

type placementRead struct {
	placeholder js.Value
	done        chan struct{}
	message     string
}

const (
	stalePlacement   = "The arrangement changed. Refresh saved state before editing this placement."
	missingPlacement = "Studio could not load this placement. Reopen its controls to try again."
)

func deferredPlacement(inspector js.Value) js.Value {
	if !workspacePresent(inspector) {
		return js.Undefined()
	}
	return inspector.Call("querySelector", "[data-placement-deferred]")
}

// load runs in a goroutine, never in the browser's event callback.
func (f *placementFields) load(inspector js.Value) string {
	placeholder := deferredPlacement(inspector)
	if !workspacePresent(placeholder) {
		return ""
	}
	id := workspaceAttr(inspector, "data-placement-inspector")
	call := &placementRead{placeholder: placeholder, done: make(chan struct{})}
	for {
		other, loaded := f.pending.LoadOrStore(id, call)
		if !loaded {
			break
		}
		prior := other.(*placementRead)
		if prior.placeholder.Equal(placeholder) {
			<-prior.done
			return prior.message
		}
		if !placeholder.Get("isConnected").Bool() {
			return stalePlacement
		}
		if f.pending.CompareAndSwap(id, prior, call) {
			break
		}
	}
	defer f.pending.CompareAndDelete(id, call)
	defer close(call.done)
	notice := placeholder.Call("querySelector", "[role=status]")
	if !workspacePresent(notice) {
		notice = placeholder.Get("ownerDocument").Call("createElement", "span")
		domSet(notice, "role", "status")
		placeholder.Call("appendChild", notice)
	}
	syncLabel(notice, "Loading placement controls…")
	domSet(placeholder, "aria-busy", "true")
	call.message = f.fetch(id, placeholder)
	if call.message != "" && placeholder.Get("isConnected").Bool() {
		domDrop(placeholder, "aria-busy")
		syncLabel(notice, call.message)
		if inspector.Get("open").Bool() {
			shellSay(call.message)
		}
	}
	return call.message
}

func (f *placementFields) fetch(id string, placeholder js.Value) string {
	location := shellCurrentURL()
	query := location.Get("searchParams")
	query.Call("set", "placement", id)
	query.Call("delete", "warp")
	path := "/__studio/regions?ids=placement-inspector:&location=" + url.QueryEscape("/studio"+location.Get("search").String())
	var reply workspaceProjection
	if err := readNativeJSON(f.ctx, path, 4*time.Second, 8<<20, &reply); err != nil {
		return missingPlacement
	}
	current := confirmedWorkspaceVersion.Get()
	if f.ctx.Err() != nil || !placeholder.Get("isConnected").Bool() || !f.root.Call("contains", placeholder).Bool() ||
		workspacePresent(placeholder.Call("closest", "[data-region-stale]")) || engineVersion(placeholder, current) != current ||
		reply.Revision == "" || reply.Revision != current.Revision || reply.SourceRevision != current.SourceRevision || reply.Generation != current.Generation {
		return stalePlacement
	}
	if len(reply.Regions) != 1 || reply.Regions[0].ID != "placement-inspector" {
		return missingPlacement
	}
	// Parse only server-rendered markup. The score and the requested ID
	// never become markup or part of a selector in the browser.
	page := js.Global().Get("DOMParser").New().Call("parseFromString", reply.Regions[0].HTML, "text/html")
	fields := page.Call("querySelector", ".update-region__body > [data-placement-fields]")
	if id == "" || workspaceAttr(fields, "data-placement-fields") != id || !workspacePresent(fields.Call("querySelector", "form[action='/__actions/arrange']")) {
		return missingPlacement
	}
	active := placeholder.Get("ownerDocument").Get("activeElement")
	restore := placeholder.Call("contains", active).Bool()
	placeholder.Call("replaceWith", fields)
	syncShellRegionLocation(fields, shellCurrentURL())
	// A quick Tab can reach a fallback link before the response arrives.
	// Keep that user inside this disclosure without stealing focus elsewhere.
	if restore {
		selector := "select[name=track]"
		if domHas(active, "data-placement-open") {
			selector = "[data-placement-open]"
		}
		if target := fields.Call("querySelector", selector); workspacePresent(target) {
			target.Call("focus", map[string]any{"preventScroll": true})
		}
	}
	return ""
}

// withBlock keeps gestures synchronous on a ready inspector. While a first
// read is in flight a later user action cancels the pending edit, even if the
// selected placement did not change.
func (f *placementFields) withBlock(block js.Value, submit func()) {
	inspector := placementInspector(f.root, workspaceAttr(block, "data-placement-block"))
	if !workspacePresent(inspector) {
		return
	}
	if !workspacePresent(deferredPlacement(inspector)) {
		submit()
		return
	}
	intent := f.intent.Load()
	go func() {
		if f.load(inspector) != "" || f.ctx.Err() != nil || f.intent.Load() != intent ||
			!inspector.Get("isConnected").Bool() || !block.Get("isConnected").Bool() ||
			workspaceAttr(block, "data-placement-selected") != "true" || !inspector.Get("open").Bool() {
			return
		}
		submit()
	}()
}
