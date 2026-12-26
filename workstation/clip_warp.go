package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"m31labs.dev/cicada/internal/warp"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/workstation/internal/warpview"
	"m31labs.dev/cicada/workstation/ui"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
)

// Fetch audio only when the user opens one editor. Revisions must match the
// form, even if a collaborator changed another file while analysis was running.
func (s *studioApp) clipWarpEditor(ctx *server.Context, v workspace, csrf string, c project.Clip, placement string) gosx.Node {
	target := "/?panel=takes&clip=" + url.QueryEscape(c.Name)
	if placement != "" {
		target = placementURL(placement)
	}
	var q url.Values
	if ctx != nil && ctx.Request != nil {
		q = ctx.Request.URL.Query()
	}
	label := "Warp audio"
	if c.Warp != "" {
		label = "Edit warp"
	}
	path := target + "&warp=" + url.QueryEscape(c.Name)
	byPlacement := placement != "" && q.Get("warp") == "placement:"+placement
	if (!byPlacement && q.Get("warp") != c.Name) || q.Get("placement") != placement {
		return gosx.El("a", gosx.Attrs(gosx.Attr("href", path+"#clip-warp"), gosx.Attr("class", "button-link")), gosx.Text(label))
	}
	var data warp.Overview
	args := url.Values{"clip": {c.Name}, "overview": {"1"}}
	if placement != "" {
		args.Set("placement", placement)
	}
	err := s.backend.call(ctx.Request.Context(), http.MethodGet, "/api/clip/transients?"+args.Encode(), nil, &data)
	if err != nil {
		return gosx.El("p", gosx.Attrs(gosx.Attr("role", "alert")), gosx.Text("Could not analyze "+c.Name+". "+err.Error()))
	}
	frames := c.EndFrame - c.StartFrame
	m, err := warp.Parse(data.Map, frames)
	if err != nil || data.Schema != warp.OverviewSchema || data.Revision != v.Revision || data.SourceRevision != v.SourceRevision || data.Rate <= 0 {
		return gosx.El("p", gosx.Text("Refresh Studio to analyze the saved region."))
	}
	timing, err := project.ClipGrid(v.Project, c, placement, data.Rate)
	if err != nil {
		return gosx.El("p", gosx.Attrs(gosx.Attr("role", "alert")), gosx.Text(err.Error()))
	}
	timingData, _ := json.Marshal(timing)
	tempo := timing.Tempo()
	beats := timing.Beats(m.Duration())
	format := func(n int64) string { return strconv.FormatInt(n, 10) }
	hits := data.Attacks
	detected := make([]string, len(hits))
	for i, h := range hits {
		detected[i] = format(h)
	}
	window := warpview.View(m.Duration(), 0, 0)
	sources := window.Handles(m, hits)
	peaks := data.Envelope
	nodes := []gosx.Node{gosx.El("svg", gosx.Attrs(gosx.Attr("viewBox", "0 0 1000 100"), gosx.Attr("preserveAspectRatio", "none"), gosx.Attr("aria-hidden", "true"), gosx.Attr("data-envelope", peaks)),
		gosx.El("path", gosx.Attrs(gosx.Attr("class", "warp-ruler"), gosx.Attr("d", window.Ruler(timing, "1/8")))),
		gosx.El("path", gosx.Attrs(gosx.Attr("class", "warp-original"), gosx.Attr("d", window.Original(peaks, frames)))),
		gosx.El("path", gosx.Attrs(gosx.Attr("class", "warp-draft"), gosx.Attr("d", window.Path(peaks, m)))))}
	// The precise map remains editable when many attacks share a screen pixel.
	for _, src := range sources {
		pos := m.Frame(src)
		_, pinned := slices.BinarySearchFunc(m, src, func(p warp.Point, n int64) int { return int(p.Source - n) })
		nodes = append(nodes, gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "warp-pin"), gosx.Attr("style", fmt.Sprintf("left:%.6f%%", 100*float64(pos)/float64(m.Duration()))), gosx.Attr("aria-label", "Move frame "+format(src)), gosx.Attr("aria-pressed", strconv.FormatBool(pinned)), gosx.Attr("data-warp-pin", format(src)), gosx.Attr("title", fmt.Sprintf("Frame %d → %d", src, pos)))))
	}
	info := fmt.Sprintf(" · %g BPM · %d Hz", float64(tempo)/1000, data.Rate)
	if placement != "" {
		info += " · Placement grid"
		if len(timing.Clocks) > 1 {
			info += " · Tempo steps"
		}
	}
	hint := gosx.Fragment()
	if len(sources) >= warpview.MaxHandles {
		hint = gosx.El("span", gosx.Attrs(gosx.BoolAttr("data-warp-hint")), gosx.Text(" · Zoom for more"))
	}
	scope := gosx.Fragment()
	note := "Changes affect all uses of this clip."
	local, grouped := false, len(data.Members) > 1
	if grouped {
		note = "Saving changes every linked clip. Unlink keeps each map but can change phase."
	} else if placement != "" && v.Project.Arrange != nil {
		uses := 0
		for _, p := range v.Project.Arrange.Placements {
			if p.Content == c.Name {
				uses++
			}
		}
		if uses > 1 || len(data.Aligned) > 0 {
			local = true
			all := "All uses"
			note = "Link aligned placements or choose all uses to link clips."
			if uses > 1 {
				note = fmt.Sprintf("%d placements share this clip. Choose which to change below.", uses)
				all = fmt.Sprintf("All %d uses", uses)
			}
			// Reopen the selected placement after a local save gives it a new clip.
			path = target + "&warp=" + url.QueryEscape("placement:"+placement)
			scope = field("Apply to", gosx.El("select", gosx.Attrs(gosx.Attr("name", "warpPlacement")),
				gosx.El("option", gosx.Attrs(gosx.Attr("value", placement), gosx.BoolAttr("selected")), gosx.Text("This placement")),
				gosx.El("option", gosx.Attrs(gosx.Attr("value", "")), gosx.Text(all))))
		}
	}
	form := func(children ...gosx.Node) gosx.Node {
		fields := []gosx.Node{hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation), hidden("pattern", c.Name), hidden("action", "warp-clip"), hidden("warpLink", "")}
		return ui.Form(ui.FormProps{Action: "/__actions/clip", CSRF: csrf, Revision: v.Revision, ReturnTo: path, Class: "action-form warp-form"}, append(fields, children...)...)
	}
	cutsForm := gosx.Fragment()
	if placement != "" && v.Project.Arrange != nil {
		cuts := window.Cuts(timing, m, hits)
		cutScope := gosx.Fragment()
		if grouped && len(cuts) > 0 {
			g, ids, e := project.LinkedCutGrid(v.Project, c, placement, timing)
			if shared := window.Cuts(g, m, hits); e == nil && len(shared) > 0 {
				cuts = shared
				cutScope = field("Split", gosx.El("select", gosx.Attrs(gosx.Attr("name", "linked"),
					gosx.Attr("data-cut-first", format(g.FirstCut)), gosx.Attr("data-cut-last", format(g.LastCut)), gosx.Attr("data-cut-end", format(g.EndTick)),
					gosx.Attr("title", strings.Join(ids, ", "))),
					gosx.El("option", gosx.Attrs(gosx.Attr("value", "1"), gosx.BoolAttr("selected")), gosx.Text(fmt.Sprintf("Linked group (%d)", len(ids)))),
					gosx.El("option", gosx.Attrs(gosx.Attr("value", "")), gosx.Text("Only "+placement))))
			} else {
				message := "No shared cuts outside all fades."
				if e != nil {
					message = e.Error() + "."
				}
				cutScope = gosx.El("p", gosx.Text(message+" Splitting only "+placement+"."))
			}
		}
		if len(cuts) > 0 {
			options := []gosx.Node{gosx.El("option", gosx.Attrs(gosx.Attr("value", ""), gosx.BoolAttr("disabled")), gosx.Text("Choose an attack"))}
			for _, cut := range cuts {
				options = append(options, gosx.El("option", gosx.Attrs(gosx.Attr("value", format(cut.Tick)), gosx.Attr("data-cut-source", format(cut.Source))), gosx.Text(cut.Label)))
			}
			for _, place := range v.Project.Arrange.Placements {
				if place.ID != placement {
					continue
				}
				label, ticks := warpview.SplitList(cuts)
				batch := gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("name", "attack_ticks"), gosx.Attr("value", ticks), gosx.BoolAttr("formnovalidate"))
				if ticks == "" {
					batch = append(batch, gosx.BoolAttr("hidden"), gosx.BoolAttr("disabled"))
				}
				cutsForm = ui.Form(ui.FormProps{Action: "/__actions/split-placement", CSRF: csrf, Revision: v.Revision, ReturnTo: target, Class: "action-form warp-form"},
					hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation), hidden("name", place.ID), targetField(placementTargetKey(place)), cutScope,
					field("Attack in saved placement", gosx.El("select", gosx.Attrs(gosx.Attr("name", "at_tick"), gosx.BoolAttr("required")), gosx.Fragment(options...))),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.BoolAttr("data-warp-split")), gosx.Text("Split at attack")),
					gosx.El("button", batch, gosx.Text(label)),
					gosx.El("span", gosx.Attrs(gosx.BoolAttr("hidden"), gosx.BoolAttr("data-warp-unsaved")), gosx.Text("Save or revert before splitting.")))
				break
			}
		}
	}
	reset := gosx.Fragment()
	save := "Save warp"
	if grouped {
		save = "Save group"
		reset = gosx.Fragment(submit("warpUnlink", "1", "Unlink"), submit("warpReset", "1", "Reset group"))
	} else if c.Warp != "" {
		reset = submit("warpReset", "1", "Reset warp")
	}
	button := func(name, label string) gosx.Node {
		return gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.BoolAttr("data-warp-"+name)), gosx.Text(label))
	}
	return gosx.El("section", gosx.Attrs(gosx.Attr("id", "clip-warp"), gosx.Attr("class", "clip-warp"), gosx.Attr("data-frames", format(frames)), gosx.Attr("data-rate", strconv.Itoa(data.Rate)), gosx.Attr("data-timing", string(timingData)), gosx.Attr("data-hits", strings.Join(detected, ","))),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "warp-heading")), gosx.El("strong", gosx.Text("Warp · "+c.Name)), gosx.El("span", gosx.El("span", gosx.Attrs(gosx.BoolAttr("data-warp-count")), gosx.Text(strconv.Itoa(len(hits))+" attacks")), gosx.Text(info), hint), gosx.El("a", gosx.Attrs(gosx.Attr("href", target)), gosx.Text("Close"))),
		warpGroupPicker(data, c.Name, placement, local),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "warp-tools warp-zoom")),
			field("View", selectInput("warpView", "Full clip", []string{"Full clip", "8 s", "2 s", "0.5 s", "0.1 s"})),
			field("From (s)", numberInput("warpFrom", "0", "0", strconv.FormatFloat(float64(frames-1)/float64(data.Rate), 'f', 7, 64))),
			gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.BoolAttr("data-warp-earlier"), gosx.BoolAttr("disabled")), gosx.Text("Earlier")),
			gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.BoolAttr("data-warp-later"), gosx.BoolAttr("disabled")), gosx.Text("Later")),
			gosx.El("span", gosx.Attrs(gosx.BoolAttr("data-warp-range")), gosx.Text(fmt.Sprintf("0.000 – %.3f s", float64(m.Duration())/float64(data.Rate))))),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "warp-wave")), gosx.Fragment(nodes...)),
		gosx.El("p", gosx.Text("Double-click to pin. Drag or use ← → to move 1 ms. Shift moves one frame. Delete releases a pin. Gray shows the original.")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "warp-tools")),
			field("Grid", selectInput("warpGrid", "1/8", warp.Divisions)),
			field("Strength (%)", wholeInput("warpStrength", 100, 0, 100)), button("snap", "Preview snap"),
			field("Beats", numberInput("warpBeats", warpview.Decimal(beats), "0.0000001", "1000000")), button("stretch", "Fit length")),
		gosx.El("output", gosx.Attrs(gosx.Attr("role", "status"), gosx.BoolAttr("data-warp-status")), gosx.Text(fmt.Sprintf("%.3f seconds · %s", float64(m.Duration())/float64(data.Rate), note))),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "warp-tools warp-listen")),
			warpMonitor(data.Members), button("original", "Hear original"), button("listen", "Hear draft"),
			gosx.El("div", gosx.Attrs(gosx.BoolAttr("hidden"), gosx.BoolAttr("data-warp-stream")),
				button("pause", "Pause"), button("stop", "Stop"),
				gosx.El("input", gosx.Attrs(gosx.Attr("type", "range"), gosx.Attr("min", "0"), gosx.Attr("step", "1"), gosx.Attr("value", "0"), gosx.BoolAttr("data-warp-seek"), gosx.Attr("aria-label", "Preview position"))),
				gosx.El("span", gosx.Attrs(gosx.BoolAttr("data-warp-clock"))),
				gosx.El("input", gosx.Attrs(gosx.Attr("type", "range"), gosx.Attr("min", "0"), gosx.Attr("max", "1"), gosx.Attr("step", "0.01"), gosx.Attr("value", "0.3"), gosx.BoolAttr("data-warp-volume"), gosx.Attr("aria-label", "Preview volume")))),
			gosx.El("audio", gosx.Attrs(gosx.BoolAttr("controls"), gosx.BoolAttr("hidden"), gosx.Attr("aria-label", "Clip preview")))),
		form(field("Source → target frames", textInput("warpMap", m.String())), scope,
			gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.BoolAttr("data-warp-revert"), gosx.BoolAttr("disabled")), gosx.Text("Revert draft")),
			gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.BoolAttr("data-warp-save")), gosx.Text(save)), reset), cutsForm)
}
