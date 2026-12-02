//go:build js && wasm

package main

import (
	"fmt"
	"sort"
	"syscall/js"
)

type recordingControl struct {
	input js.Value
	ids   []string
}

type visualGraphRecordings struct {
	panel        js.Value
	table        js.Value
	count        js.Value
	revisions    js.Value
	pickRevision js.Value
	earlierCode  js.Value
	all          js.Value
	clear        js.Value

	eb          eventBinder
	controls    []recordingControl
	documentMap *visualMap
	chosen      map[string]bool
	chosenSet   bool
	assets      []visualAsset
	sources     map[string]string
	changed     func()
}

func newVisualGraphRecordings(panel js.Value, changed func()) *visualGraphRecordings {
	g := &visualGraphRecordings{
		panel:        panel,
		table:        panel.Call("querySelector", "[data-graph-recording-grid]"),
		count:        panel.Call("querySelector", "[data-recording-count]"),
		revisions:    panel.Call("querySelector", "[data-recording-revisions]"),
		pickRevision: panel.Call("querySelector", "[data-recording-revision]"),
		earlierCode:  panel.Call("querySelector", "[data-recording-source]"),
		all:          panel.Call("querySelector", "[data-recording-pick=all]"),
		clear:        panel.Call("querySelector", "[data-recording-pick=clear]"),
		changed:      changed,
	}
	g.eb.on(g.table, "change", func(ev js.Value) {
		target := ev.Get("target")
		for _, c := range g.controls {
			if c.input.Equal(target) {
				if !g.chosenSet {
					g.chosen = make(map[string]bool, len(g.assets))
					for _, a := range g.assets {
						g.chosen[a.ID] = true
					}
					g.chosenSet = true
				}
				checked := target.Get("checked").Bool()
				for _, id := range c.ids {
					if checked {
						g.chosen[id] = true
					} else {
						delete(g.chosen, id)
					}
				}
				g.changed()
				return
			}
		}
	})
	g.eb.on(g.all, "click", func(js.Value) {
		g.chosen = nil
		g.chosenSet = false
		g.changed()
	})
	g.eb.on(g.clear, "click", func(js.Value) {
		g.chosen = map[string]bool{}
		g.chosenSet = true
		g.changed()
	})
	g.eb.on(g.pickRevision, "change", func(js.Value) { g.showEarlier() })
	return g
}

func (g *visualGraphRecordings) release() {
	g.eb.releaseAll()
}

func (g *visualGraphRecordings) showEarlier() {
	val := workspaceString(g.pickRevision, "value")
	src := g.sources[val]
	g.earlierCode.Set("value", src)
	g.earlierCode.Set("hidden", src == "")
}

func (g *visualGraphRecordings) addCheckbox(doc, parent js.Value, ids []string, label, text string) js.Value {
	ctrl := doc.Call("createElement", "input")
	ctrl.Set("type", "checkbox")
	ctrl.Call("setAttribute", "aria-label", label)
	wrapper := doc.Call("createElement", "label")
	wrapper.Call("append", ctrl, createEl(doc, "span", text))
	parent.Call("append", wrapper)
	g.controls = append(g.controls, recordingControl{input: ctrl, ids: ids})
	return wrapper
}

func (g *visualGraphRecordings) rebuild(m *visualMap) {
	g.documentMap = m
	if m != nil && m.Recipe != nil && m.Recipe.PreviousDeclarations != nil {
		g.sources = m.Recipe.PreviousDeclarations
	} else {
		g.sources = map[string]string{}
	}
	g.assets = g.assets[:0]
	knownIDs := map[string]bool{}
	if m != nil {
		for _, a := range m.Assets {
			if a.Generated != nil && a.Generated.Note != nil && a.Generated.Velocity != nil && a.Generated.RecipeSHA256 != nil {
				g.assets = append(g.assets, a)
				knownIDs[a.ID] = true
			}
		}
	}
	if g.chosenSet {
		for id := range g.chosen {
			if !knownIDs[id] {
				delete(g.chosen, id)
			}
		}
	}
	noteSet, velSet := map[int]bool{}, map[int]bool{}
	for _, a := range g.assets {
		noteSet[*a.Generated.Note] = true
		velSet[*a.Generated.Velocity] = true
	}
	var notes, velocities []int
	for n := range noteSet {
		notes = append(notes, n)
	}
	for v := range velSet {
		velocities = append(velocities, v)
	}
	sort.Ints(notes)
	sort.Ints(velocities)
	uses := map[string]int{}
	if m != nil {
		for _, z := range m.Zones {
			uses[z.Asset]++
		}
	}
	g.controls = g.controls[:0]
	doc := js.Global().Get("document")
	headers := doc.Call("createElement", "tr")
	headers.Call("append", createEl(doc, "th", "Recorded root"))
	for _, vel := range velocities {
		th := doc.Call("createElement", "th")
		th.Set("scope", "col")
		var ids []string
		for _, a := range g.assets {
			if *a.Generated.Velocity == vel {
				ids = append(ids, a.ID)
			}
		}
		g.addCheckbox(doc, th, ids, fmt.Sprintf("Select velocity %d", vel), fmt.Sprintf("v%d", vel))
		headers.Call("append", th)
	}
	rows := make([]any, 0, len(notes))
	for _, note := range notes {
		row := doc.Call("createElement", "tr")
		th := doc.Call("createElement", "th")
		th.Set("scope", "row")
		root := pitchName(note)
		var samples []visualAsset
		var sampleIDs []string
		for _, a := range g.assets {
			if *a.Generated.Note == note {
				samples = append(samples, a)
				sampleIDs = append(sampleIDs, a.ID)
			}
		}
		g.addCheckbox(doc, th, sampleIDs, "Select root "+root, fmt.Sprintf("%s · %d", root, note))
		row.Call("append", th)
		for _, vel := range velocities {
			td := doc.Call("createElement", "td")
			var slots []visualAsset
			for _, a := range samples {
				if *a.Generated.Velocity == vel {
					slots = append(slots, a)
				}
			}
			for _, asset := range slots {
				hash := *asset.Generated.RecipeSHA256
				short := hash
				if len(short) > 7 {
					short = short[:7]
				}
				rev := "Current"
				if g.sources[hash] != "" {
					rev = short
				}
				zCount := uses[asset.ID]
				extraID := ""
				if len(slots) > 1 {
					extraID = " · " + asset.ID
				}
				zWord := "zones"
				if zCount == 1 {
					zWord = "zone"
				}
				lbl := fmt.Sprintf("%s at velocity %d%s, %d %s", root, vel, extraID, zCount, zWord)
				wrapper := g.addCheckbox(doc, td, []string{asset.ID}, lbl, rev)
				wrapper.Get("dataset").Set("recordingId", asset.ID)
				wrapper.Set("title", fmt.Sprintf("%s · graph %s", lbl, short))
				wrapper.Call("append", createEl(doc, "small", fmt.Sprintf("%d %s", zCount, zWord)))
			}
			if len(slots) == 0 {
				td.Call("append", createEl(doc, "span", "—"))
			}
			row.Call("append", td)
		}
		rows = append(rows, row)
	}
	g.table.Get("tHead").Call("replaceChildren", headers)
	g.table.Get("tBodies").Index(0).Call("replaceChildren", rows...)

	current := workspaceString(g.pickRevision, "value")
	hashes := make([]string, 0, len(g.sources))
	for h := range g.sources {
		hashes = append(hashes, h)
	}
	sort.Strings(hashes)
	g.revisions.Set("hidden", len(hashes) == 0)
	opts := make([][2]string, 0, len(hashes)+1)
	opts = append(opts, [2]string{"", "Choose a graph"})
	for _, h := range hashes {
		short := h
		if len(short) > 7 {
			short = short[:7]
		}
		opts = append(opts, [2]string{h, "Graph " + short})
	}
	if g.sources[current] == "" {
		current = ""
	}
	setSelectOptions(g.pickRevision, opts, current, "")
	g.showEarlier()
}

func (g *visualGraphRecordings) sync(m *visualMap, busy bool, rerendered map[string]bool) (selectedCount, totalCount int, older bool) {
	if m != g.documentMap {
		g.rebuild(m)
	}
	for _, a := range g.assets {
		if !g.chosenSet || g.chosen[a.ID] {
			selectedCount++
			if g.sources[*a.Generated.RecipeSHA256] != "" {
				older = true
			}
		}
	}
	totalCount = len(g.assets)
	g.count.Set("textContent", fmt.Sprintf("%d of %d selected", selectedCount, totalCount))
	g.all.Set("disabled", busy || selectedCount == totalCount)
	g.clear.Set("disabled", busy || selectedCount == 0)
	for _, c := range g.controls {
		checked := len(c.ids)
		if g.chosenSet {
			checked = 0
			for _, id := range c.ids {
				if g.chosen[id] {
					checked++
				}
			}
		}
		c.input.Set("checked", checked == len(c.ids))
		c.input.Set("indeterminate", checked > 0 && checked < len(c.ids))
		c.input.Set("disabled", busy)
		lbl := c.input.Get("parentElement")
		if recID := lbl.Get("dataset").Get("recordingId"); recID.Type() == js.TypeString && recID.String() != "" {
			lbl.Call("toggleAttribute", "data-rerendered", rerendered[recID.String()])
		}
	}
	return selectedCount, totalCount, older
}

func (g *visualGraphRecordings) ids() []string {
	var out []string
	for _, a := range g.assets {
		if !g.chosenSet || g.chosen[a.ID] {
			out = append(out, a.ID)
		}
	}
	return out
}
