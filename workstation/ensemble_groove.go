package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/internal/production"
	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
	"m31labs.dev/gosx/session"
)

const grooveReviewKind = "groove-review"

// The comparison player and Apply use the same private review. A changed
// control needs another preview, even when the score hasn't changed.
func (s *studioApp) ensembleSubmission(v workspace, r *http.Request) (edit.Envelope, *production.Preview, error) {
	f := r.PostForm
	preview := f.Get("action") == "preview"
	if f.Get("mode") != "groove" {
		ops, err := ensemblePlan(v.Project, f)
		return edit.Envelope{Version: edit.EnvelopeVersion, Revision: v.Revision, SourceRevision: v.SourceRevision, Generation: v.Generation, Intents: ops, DryRun: preview}, nil, err
	}
	var p production.Preview
	if preview {
		ops, err := grooveOperations(f)
		if err != nil {
			return edit.Envelope{}, nil, err
		}
		p = production.Preview{Target: production.Target{Mode: "groove"}, Revision: v.Revision, SourceRevision: v.SourceRevision, Generation: v.Generation, Grooves: ops}
	} else {
		d, found := s.draft(f.Get("review"), workspaceOwner(r))
		saved, ok := reviewedGroove(d)
		if !found || !ok || saved.Revision != v.Revision || saved.SourceRevision != v.SourceRevision || saved.Generation != v.Generation {
			return edit.Envelope{}, nil, fmt.Errorf("Preview the groove again against the current score.")
		}
		p = saved
	}
	env, err := p.GrooveEnvelope()
	env.DryRun = preview
	return env, &p, err
}

func reviewedGroove(d draft) (production.Preview, bool) {
	var p production.Preview
	if d.Kind != grooveReviewKind || json.Unmarshal([]byte(d.Source), &p) != nil {
		return p, false
	}
	_, err := p.GrooveEnvelope()
	return p, err == nil
}

func grooveOperations(f url.Values) ([]edit.ApplyGroove, error) {
	step, err := strconv.ParseInt(f.Get("step_ticks"), 10, 64)
	if err != nil {
		return nil, fmt.Errorf("Choose a grid.")
	}
	timing, err := strconv.Atoi(f.Get("timing"))
	if err != nil {
		return nil, fmt.Errorf("Enter a whole timing percentage.")
	}
	op := edit.ApplyGroove{Guide: f.Get("guide"), StepTicks: step, Timing: timing}
	if op.Guide == "" {
		op.Swing, err = strconv.Atoi(f.Get("swing"))
	} else {
		op.Velocity, err = strconv.Atoi(f.Get("velocity"))
	}
	if err != nil {
		return nil, fmt.Errorf("Enter a whole percentage for swing or velocity.")
	}
	if len(f["also"]) >= production.MaxGrooveParts {
		return nil, fmt.Errorf("Choose up to %d patterns in total.", production.MaxGrooveParts)
	}
	var ops []edit.ApplyGroove
	for _, id := range append([]string{f.Get("pattern")}, f["also"]...) {
		if id == "" || id == op.Guide {
			return nil, fmt.Errorf("Choose a played pattern other than the guide.")
		}
		op.Entity = edit.EntityID("pattern:" + id)
		ops = append(ops, op)
	}
	return ops, nil
}

var grooveGrids = []struct{ ticks, label string }{
	{"960", "1/4"}, {"480", "1/8"}, {"320", "1/8 triplet"}, {"240", "1/16"}, {"160", "1/16 triplet"}, {"120", "1/32"}, {"60", "1/64"},
}

func grooveFields(r *http.Request, patterns []string, id string) []gosx.Node {
	a, as, el, txt := gosx.Attr, gosx.Attrs, gosx.El, gosx.Text
	value := func(key, def string) string {
		if r.PostForm.Has(key) {
			return r.PostForm.Get(key)
		}
		return def
	}
	option := func(key, def, val, label string) gosx.Node {
		attrs := as(a("value", val))
		if value(key, def) == val {
			attrs = append(attrs, gosx.BoolAttr("selected"))
		}
		return el("option", attrs, txt(label))
	}
	guides := []gosx.Node{option("guide", "", "", "Grid swing")}
	for _, other := range patterns {
		if other != id {
			guides = append(guides, option("guide", "", other, other))
		}
	}
	var grids []gosx.Node
	for _, grid := range grooveGrids {
		grids = append(grids, option("step_ticks", "240", grid.ticks, grid.label))
	}
	fields := []gosx.Node{
		field("Groove source", el("select", as(a("name", "guide")), gosx.Fragment(guides...))),
		field("Grid", el("select", as(a("name", "step_ticks")), gosx.Fragment(grids...))),
		field("Timing %", numberInput("timing", value("timing", "80"), "0", "100")),
		field("Swing % · grid only", numberInput("swing", value("swing", "58"), "50", "75")),
	}
	if len(guides) > 1 {
		fields = append(fields, field("Velocity % · guide only", numberInput("velocity", value("velocity", "50"), "0", "100")))
	}
	return fields
}

func grooveParts(r *http.Request, patterns []string, id string) gosx.Node {
	if len(patterns) < 2 {
		return gosx.Node{}
	}
	var parts []gosx.Node
	for _, other := range patterns {
		if other == id {
			continue
		}
		attrs := gosx.Attrs(gosx.Attr("name", "also"), gosx.Attr("type", "checkbox"), gosx.Attr("value", other))
		if slices.Contains(r.PostForm["also"], other) {
			attrs = append(attrs, gosx.BoolAttr("checked"))
		}
		parts = append(parts, gosx.El("label", gosx.El("input", attrs), gosx.Text(other)))
	}
	return gosx.El("fieldset", gosx.Attrs(gosx.Attr("class", "ensemble-tracks")), gosx.El("legend", gosx.Text("Also change · leave the guide unchecked")), gosx.Fragment(parts...))
}

func grooveSummary(p *project.Project, ops []edit.ApplyGroove) (gosx.Node, error) {
	patterns := make(map[string]*project.Performance)
	for _, pat := range p.Patterns {
		patterns[pat.ID] = pat.Performance
	}
	op := ops[0]
	guide := patterns[op.Guide].Kernel()
	title := fmt.Sprintf("Swing %d%%", op.Swing)
	if op.Guide != "" {
		title = fmt.Sprintf("%s · velocity %d%%", op.Guide, op.Velocity)
	}
	title += fmt.Sprintf(" · timing %d%% · %d ticks", op.Timing, op.StepTicks)
	nodes := []gosx.Node{gosx.El("h3", gosx.Text(title))}
	for _, in := range ops {
		before := patterns[in.Entity.Name()].Kernel()
		after, err := in.Preview(before, guide)
		if err != nil {
			return gosx.Node{}, err
		}
		var moved, accents int
		var early, late int64
		for i, n := range after.Notes {
			shift := n.Tick - before.Notes[i].Tick
			if shift != 0 {
				moved++
				early = min(early, shift)
				late = max(late, shift)
			}
			if n.Velocity != before.Notes[i].Velocity {
				accents++
			}
		}
		detail := fmt.Sprintf("%d of %d notes moved", moved, len(after.Notes))
		if early < 0 {
			detail += fmt.Sprintf(" · up to %d ticks early", -early)
		}
		if late > 0 {
			detail += fmt.Sprintf(" · up to %d ticks late", late)
		}
		nodes = append(nodes, gosx.El("p", gosx.El("strong", gosx.Text(in.Entity.Name())), gosx.Text(fmt.Sprintf(" · %s · %d velocity changes", detail, accents))))
	}
	return gosx.Fragment(nodes...), nil
}

func (s *studioApp) grooveReview(ctx *server.Context, v workspace, p production.Preview, back, diff string) (gosx.Node, error) {
	summary, err := grooveSummary(v.Project, p.Grooves)
	if err != nil {
		return gosx.Node{}, err
	}
	data, err := json.Marshal(p)
	if err != nil {
		return gosx.Node{}, err
	}
	key, err := s.storeDraft(string(data), v.Revision, workspaceOwner(ctx.Request), grooveReviewKind)
	if err != nil {
		return gosx.Node{}, err
	}
	a, as, el, txt := gosx.Attr, gosx.Attrs, gosx.El, gosx.Text
	apply := el("form", as(a("method", "post"), a("action", ensemblePath), gosx.BoolAttr("data-gosx-native")),
		hidden("csrf_token", session.Token(ctx.Request)), hidden("mode", "groove"), hidden("pattern", p.Grooves[0].Entity.Name()), hidden("review", key), hidden("back", back),
		hidden("revision", p.Revision), hidden("source_revision", p.SourceRevision), hidden("generation", p.Generation),
		el("div", as(a("class", "ensemble-actions")), submit("action", "apply", "Apply reviewed groove"), el("small", txt("One Undo step"))))
	return el("section", as(a("class", "ensemble-panel"), a("aria-label", "Groove preview")),
		summary, el("details", as(a("class", "ensemble-diff")), el("summary", txt("Score preview · No changes saved")), el("pre", txt(diff))),
		deskMonitorPanel(ctx, key), apply), nil
}
