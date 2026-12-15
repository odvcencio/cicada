package main

import (
	"fmt"
	"slices"
	"strconv"

	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/workstation/control"
	"m31labs.dev/cicada/workstation/ui"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/action"
	"m31labs.dev/gosx/server"
)

func (s *studioApp) performanceEditor(ctx *server.Context, v workspace, csrf string, p project.Pattern, library []gosx.Node) gosx.Node {
	performance := p.Performance
	q := ctx.Request.URL.Query()
	selected, _ := strconv.Atoi(q.Get("note"))
	if at, err := strconv.ParseInt(q.Get("noteAt"), 10, 64); err == nil {
		pitch, _ := strconv.Atoi(q.Get("notePitch"))
		for i, note := range performance.Notes {
			if note.Tick == at && int(note.Note) == pitch {
				selected = i
				break
			}
		}
	}
	selected = min(max(0, selected), len(performance.Notes))
	contextURL := func(raw string) string {
		q := ctx.Request.URL.Query()
		return samePatternPlacementURL(patternContextURL(raw, q.Get("track"), q.Get("scene")), q.Get("pattern"), q.Get("placement"))
	}
	noteURL := func(index int) string {
		return contextURL(patternURL(p.ID, 1, "", "") + "&note=" + strconv.Itoa(index))
	}
	returnTo := noteURL(selected)
	form := func(operation string, children ...gosx.Node) gosx.Node {
		children = append(children, performanceFormStatus(ctx, p.ID, operation))
		return ui.Form(ui.FormProps{Action: "/__actions/pattern", CSRF: csrf, Revision: v.Revision, ReturnTo: returnTo, Class: "action-form"}, append([]gosx.Node{hidden("pattern", p.ID), hidden("action", operation), hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation), hidden("track", ctx.Request.URL.Query().Get("track")), hidden("scene", ctx.Request.URL.Query().Get("scene")), hidden("context_placement", placementForPattern(ctx.Request.URL.Query(), p.ID))}, children...)...)
	}
	var notes []control.Note
	var rows []gosx.Node
	for index, note := range performance.Notes {
		notes = append(notes, control.Note{Tick: note.Tick, EndTick: note.EndTick, Note: int(note.Note) + int(p.Transpose), Velocity: int(note.Velocity)})
		url := noteURL(index)
		attrs := gosx.Attrs(gosx.Attr("href", url))
		if selected == index {
			attrs = append(attrs, gosx.Attr("aria-current", "true"))
		}
		rows = append(rows, gosx.El("tr",
			gosx.El("th", gosx.Attrs(gosx.Attr("scope", "row")), gosx.El("a", attrs, gosx.Text(fmt.Sprintf("%d · %s", index+1, performancePitch(int(note.Note)+int(p.Transpose)))))),
			gosx.El("td", gosx.Text(performancePosition(v.Project.MeterMap(), note.Tick))),
			gosx.El("td", gosx.Text(performanceDuration(note.EndTick-note.Tick))),
			gosx.El("td", gosx.Text(strconv.Itoa(int(note.Velocity))))))
	}
	var heads []gosx.Node
	for _, title := range []string{"Select note", "Starts at", "Held for", "Velocity"} {
		heads = append(heads, gosx.El("th", gosx.Attrs(gosx.Attr("scope", "col")), gosx.Text(title)))
	}
	var tick, end int64
	pitch, velocity, label := 60, 96, "Add note"
	end = min(int64(960), performance.LengthTicks)
	if selected < len(performance.Notes) {
		note := performance.Notes[selected]
		tick, end, pitch, velocity, label = note.Tick, note.EndTick, int(note.Note), int(note.Velocity), "Save note"
	}
	state := action.States(ctx.Request)["pattern"]
	number := func(name string, value, low, high int64) gosx.Node {
		text := strconv.FormatInt(value, 10)
		if !state.OK() && state.Value("revision") == v.Revision && state.Value("pattern") == p.ID &&
			(state.Value("action") == "performed-note" && state.Value("index") == strconv.Itoa(selected) || state.Value("action") == "performance-length" && name == "length_ticks") {
			if submitted := state.Value(name); submitted != "" {
				text = submitted
			}
		}
		return numberInput(name, text, strconv.FormatInt(low, 10), strconv.FormatInt(high, 10))
	}
	children := []gosx.Node{hidden("index", strconv.Itoa(selected)), targetField(performedNoteKey(performance.Notes, selected)),
		field("MIDI pitch", number("pitch", int64(pitch), 0, 127)),
		field("Start tick", number("tick", tick, 0, performance.LengthTicks-1)),
		field("End tick", number("end_tick", end, 1, performance.LengthTicks)),
		field("Velocity", number("velocity", int64(velocity), 1, 127)), submit("intent", "save", label)}
	if selected < len(performance.Notes) && len(performance.Notes) > 1 {
		children = append(children, submit("intent", "remove", "Remove note"))
	}
	inspector := gosx.El("section", gosx.Attrs(gosx.Attr("class", "step-inspector performance-inspector")), gosx.El("h3", gosx.Text(label)), form("performed-note", children...))
	var articulation gosx.Node = gosx.Fragment()
	if selected < len(performance.Notes) {
		note := performance.Notes[selected]
		if names, pack := performanceArticulations(v, p.ID, q.Get("track")); note.Articulation != "" || pack {
			articulation = form("performed-note",
				hidden("index", strconv.Itoa(selected)), hidden("pitch", strconv.Itoa(pitch)),
				hidden("tick", strconv.FormatInt(tick, 10)), hidden("end_tick", strconv.FormatInt(end, 10)),
				hidden("velocity", strconv.Itoa(velocity)), targetField(performedNoteKey(performance.Notes, selected)),
				field("Articulation", articulationSelect(gosx.Attrs(gosx.Attr("name", "articulation")), note.Articulation, names)),
				submit("intent", "save", "Save articulation"))
		}
	}
	var transpose gosx.Node = gosx.Fragment()
	if p.Transpose != 0 {
		transpose = gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text(fmt.Sprintf("The chart includes the pattern’s %+d semitone transpose. MIDI pitch edits use the stored pitch before transpose.", p.Transpose)))
	}
	heading := gosx.Fragment(gosx.El("h3", gosx.Text(p.ID+" · Played timing")), ensembleLink(ctx.Request, p.ID))
	preview := s.patternPreview(ctx, v, csrf, p)
	facts := gosx.El("p", gosx.Attrs(gosx.Attr("class", "take-summary")), gosx.Text(fmt.Sprintf("%d notes · %s loop", len(notes), performanceDuration(performance.LengthTicks))))
	var toolbar gosx.Node = gosx.Fragment()
	var roll gosx.Node = notePerformanceTrace(v.Project.MeterMap(), notes, p.ID, nil)
	noteFields := gosx.El("div", gosx.Attrs(gosx.Attr("class", "performance-content")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "take-table-scroll"), gosx.Attr("tabindex", "0"), gosx.Attr("role", "region"), gosx.Attr("aria-label", "Performed notes")),
			gosx.El("table", gosx.El("thead", gosx.El("tr", gosx.Fragment(heads...))), gosx.El("tbody", gosx.Fragment(rows...))),
			gosx.El("a", gosx.Attrs(gosx.Attr("href", noteURL(len(notes)))), gosx.Text("Add a note"))), inspector)
	if ctx.Request.URL.Path == "/studio" {
		shared := gosx.El("small", gosx.Attrs(gosx.Attr("id", "pattern-shared-note"), gosx.Attr("class", "muted")), gosx.Text("Edits affect every use of this pattern."))
		toolbar = s.clipToolbar(ctx, v, csrf, p, library, shared, facts, preview, gosx.Fragment())
		heading, preview, facts = gosx.Fragment(), gosx.Fragment(), gosx.Fragment()
		roll = performedRoll(v, csrf, p, selected, q.Get("track"), placementForPattern(q, p.ID), returnTo, noteURL)
		noteFields = gosx.El("details", gosx.Attrs(gosx.Attr("class", "played-note-fields"), gosx.BoolAttr("open")),
			gosx.El("summary", gosx.Text("Note list and exact values")), noteFields)
	}
	workspace := gosx.El("section", gosx.Attrs(gosx.Attr("class", "pattern-workspace performance-workspace"), gosx.Attr("aria-describedby", func() string {
		if ctx.Request.URL.Path == "/studio" {
			return "pattern-shared-note"
		}
		return ""
	}())),
		heading, preview, facts,
		roll, transpose, articulation,
		s.noteQuantize(ctx, v, csrf, p, returnTo),
		noteFields,
		s.performancePitch(ctx, v, csrf, p, selected),
		s.performanceTime(ctx, v, csrf, p, selected),
		s.performanceGestures(ctx, v, csrf, p, selected),
		s.sharedGestures(ctx, v, csrf, p, selected),
		gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("960 ticks per beat. Each note keeps its own gate, velocity and gestures; changes are saved in the score with Undo. Notes of the same pitch need separate tracks when their gates overlap.")),
		gosx.El("details", gosx.El("summary", gosx.Text("Loop length")), form("performance-length", field("Length in ticks", number("length_ticks", performance.LengthTicks, 30, 1<<40)), submit("", "", "Save loop length")), gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("The loop must include every note’s end. Shortening refuses to discard notes."))),
		patternMIDIFXPanel(ctx, v, p, form))
	if ctx.Request.URL.Path == "/studio" {
		return ui.Panel(ui.PanelProps{ID: "patterns", Title: "Pattern editor"}, toolbar, workspace)
	}
	return ui.Panel(ui.PanelProps{ID: "patterns", Title: "Pattern editor", Description: "Played timing, independent gates, and a score you can edit."}, s.patternCreation(ctx, v, csrf, ""), gosx.El("div", gosx.Attrs(gosx.Attr("class", "pattern-editor")), gosx.El("nav", gosx.Attrs(gosx.Attr("class", "pattern-library"), gosx.Attr("aria-label", "Pattern library")), gosx.Fragment(library...)), workspace), s.patternManagement(ctx, v, csrf, p))
}

// A pattern shared between sections can only use recordings they share.
func performanceArticulations(v workspace, pattern, track string) ([]string, bool) {
	var names []string
	found := false
	for _, t := range v.Project.Tracks {
		if track != "" && track != t.ID {
			continue
		}
		used := track != ""
		for _, slot := range t.Slots {
			if slot != nil && *slot == pattern {
				used = true
			}
		}
		if v.Project.Arrange != nil {
			for _, place := range v.Project.Arrange.Placements {
				if place.Track == t.ID && place.Content == pattern {
					used = true
				}
			}
		}
		if !used {
			continue
		}
		for _, sampler := range v.Project.Samplers {
			if sampler.Name != t.Kind || sampler.Pack == "" {
				continue
			}
			available := v.PackArticulations[t.ID]
			if !found {
				names, found = slices.Clone(available), true
			} else {
				names = slices.DeleteFunc(names, func(name string) bool { return !slices.Contains(available, name) })
			}
		}
	}
	return names, found
}
