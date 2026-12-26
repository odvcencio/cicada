//go:build js && wasm

package main

import (
	"strconv"
	"strings"
	"syscall/js"

	"m31labs.dev/cicada/workstation/internal/placementlist"
)

// The inert template belongs to one server projection. Cache its parsed
// rows on that node, so replacing the arrangement releases the old index.
func placementRows(node js.Value) js.Value {
	t := node.Call("querySelector", "template[data-placement-rows]")
	if !workspacePresent(t) {
		return js.Undefined()
	}
	const key = "__cicadaPlacementRows"
	rows := t.Get(key)
	if !workspacePresent(rows) {
		rows = js.Global().Get("JSON").Call("parse", t.Get("content").Get("textContent"))
		t.Set(key, rows)
	}
	return rows
}

func placementBlockFor(root js.Value, id string) js.Value {
	block := js.Global().Get("document").Call("getElementById", "studio-placement-block-"+id)
	if !workspacePresent(block) || !root.Call("contains", block).Bool() || workspaceAttr(block, "data-placement-block") != id {
		return js.Undefined()
	}
	return block
}

// Mount the same placeholder as an ordinary collapsed inspector. Fields
// still arrive through the revision-checked fragment endpoint. The fallback
// link works even if that read fails or the user switches clips immediately.
func mountPlacementInspector(root js.Value, id string) js.Value {
	block := placementBlockFor(root, id)
	if !workspacePresent(block) {
		return js.Undefined()
	}
	scope := block.Call("closest", "#arrangement")
	if !workspacePresent(scope) {
		return js.Undefined()
	}
	editors := scope.Call("querySelector", "[data-placement-compact]")
	i, err := strconv.Atoi(workspaceAttr(block, "data-placement-index"))
	if !workspacePresent(editors) || err != nil || i < 0 {
		return js.Undefined()
	}
	rows := placementRows(scope)
	if !workspacePresent(rows) || i >= rows.Length() {
		return js.Undefined()
	}
	row := rows.Index(i)
	if row.Index(placementlist.ID).String() != id {
		return js.Undefined()
	}

	doc := block.Get("ownerDocument")
	details := doc.Call("createElement", "details")
	details.Set("className", "placement-inspector")
	details.Set("hidden", true)
	details.Set("id", "placement-"+id)
	domSet(details, "data-placement-inspector", id)
	summary := doc.Call("createElement", "summary")
	name := doc.Call("createElement", "strong")
	name.Set("textContent", id)
	span := doc.Call("createElement", "span")
	span.Set("textContent", row.Index(placementlist.Track).String()+" · "+row.Index(placementlist.Start).String()+" → "+row.Index(placementlist.End).String())
	summary.Call("append", name, span)
	wait := doc.Call("createElement", "div")
	wait.Set("className", "actions")
	domSet(wait, "data-placement-deferred", "")
	link := doc.Call("createElement", "a")
	link.Set("href", block.Call("querySelector", ".placement-select").Get("href").String()+"#placement-"+id)
	link.Set("textContent", "Open placement controls")
	source := doc.Call("createElement", "a")
	source.Set("textContent", "Edit "+row.Index(placementlist.Content).String())
	if pattern := row.Index(placementlist.Pattern); pattern.Truthy() {
		source.Set("href", pattern)
		domSet(source, "data-placement-open", "")
	} else {
		source.Set("href", row.Index(placementlist.Source))
	}
	wait.Call("append", link, source)
	details.Call("append", summary, wait)
	editors.Call("appendChild", details)
	return details
}

// Keep edited fields mounted when switching clips. A long run of selections
// must not quietly rebuild the complete set of edit forms.
func trimPlacementInspectors(selected js.Value) {
	if !workspacePresent(selected) {
		return
	}
	list := selected.Get("parentElement")
	if !domHas(list, "data-placement-compact") {
		return
	}
	children := list.Get("children")
	for i := 0; i < children.Length(); i++ {
		item := children.Index(i)
		if hidden := !item.Equal(selected) && !editedControlsDiffer(item, "[data-edited]"); item.Get("hidden").Bool() != hidden {
			item.Set("hidden", hidden)
		}
	}
	const retained = 4
	if children.Length() <= retained {
		return
	}
	for i := 0; i < children.Length() && children.Length() > retained; {
		node := children.Index(i)
		if node.Get("hidden").Bool() && !workspacePresent(node.Call("querySelector", "[aria-busy=true]")) {
			node.Call("remove")
		} else {
			i++
		}
	}
}

// A search is view state. It does not enter the edit queue or change the
// placement until the user chooses a result.
type placementBrowser struct {
	rows    js.Value
	keys    []string
	filter  string
	matches []int
	start   int
}

func (b *placementBrowser) show(list js.Value, step int) {
	rows := placementRows(list)
	if !workspacePresent(rows) {
		return
	}
	fresh := !rows.Equal(b.rows)
	if fresh {
		*b = placementBrowser{rows: rows, keys: make([]string, rows.Length())}
		for i := range b.keys {
			b.keys[i] = strings.ToLower(rows.Index(i).Call("slice", 0, 3).Call("join", " ").String())
		}
	}
	filter := strings.ToLower(strings.TrimSpace(list.Call("querySelector", "[data-placement-filter]").Get("value").String()))
	if fresh || filter != b.filter {
		b.filter = filter
		b.start = 0
		b.matches = b.matches[:0]
		for i, key := range b.keys {
			if strings.Contains(key, filter) {
				b.matches = append(b.matches, i)
			}
		}
	}
	const size = placementlist.PageSize
	n := len(b.matches)
	if at := b.start + step*size; at >= 0 && at < n {
		b.start = at
	}
	end := min(n, b.start+size)
	doc := list.Get("ownerDocument")
	page := doc.Call("createDocumentFragment")
	for _, i := range b.matches[b.start:end] {
		item := b.rows.Index(i)
		id := item.Index(placementlist.ID).String()
		tr := doc.Call("createElement", "tr")
		domSet(tr, "data-placement-id", id)
		for col := placementlist.ID; col <= placementlist.Length; col++ {
			tag := "td"
			if col == placementlist.ID {
				tag = "th"
			}
			cell := doc.Call("createElement", tag)
			text := item.Index(col)
			switch col {
			case placementlist.ID:
				domSet(cell, "scope", "row")
				choose := doc.Call("createElement", "button")
				choose.Set("type", "button")
				domSet(choose, "data-placement-choose", id)
				choose.Set("textContent", text)
				cell.Call("appendChild", choose)
			case placementlist.Content:
				link := doc.Call("createElement", "a")
				link.Set("href", item.Index(placementlist.Source))
				link.Set("textContent", text)
				cell.Call("appendChild", link)
			default:
				cell.Set("textContent", text)
			}
			tr.Call("appendChild", cell)
		}
		page.Call("appendChild", tr)
	}
	list.Call("querySelector", "tbody").Call("replaceChildren", page)
	list.Call("querySelector", ".grid-scroll").Set("scrollTop", 0)
	count := "No matching placements"
	if n > 0 {
		count = strconv.Itoa(b.start+1) + "–" + strconv.Itoa(end) + " of " + strconv.Itoa(n)
	}
	list.Call("querySelector", "[data-placement-count]").Set("textContent", count)
	list.Call("querySelector", "[data-placement-page=previous]").Set("disabled", b.start == 0)
	list.Call("querySelector", "[data-placement-page=next]").Set("disabled", end == n)
}
