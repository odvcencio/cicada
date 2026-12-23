package main

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
	"m31labs.dev/gosx/session"
)

const ensemblePath = "/studio/ensemble"

var ensembleTools = []struct{ id, title, hint string }{
	{"touch", "Touch", "Shape a crescendo or pull back. Chord tones move together and keep their relative accents."},
	{"groove", "Groove", "Borrow timing and accents from a played guide, or swing the grid. Set swing to 50% for straight time. Edits affect every use of the selected patterns."},
	{"motif", "Motif", "Add a quieter answer, mirror its intervals in contrary motion or reverse the phrase. A longer loop keeps its current placement length."},
	{"guitar", "Guitar", "Strum a copy on a new guitar track. Space the strings in ticks, shorten the gates and add a bend or an amp."},
	{"voice", "Voice", "Double the line with Cantabile. Give each onset a syllable, even in a chord. Use oo, oh, ah, eh, ee or _ to hold. Only the vowel gestures are saved."},
	{"section", "Section", "Add independent players to one passage. Each gets an editable voice, track, part, attack and tone."},
	{"recorded", "Players", "Highlighted parts share these settings. Pressure shapes level and brightness. Breath softens starts and releases. Independence varies the phrasing of two or more players. Use 0 for the original response. These controls require native playback."},
	{"conductor", "Conductor", "Set tempo at each bar line and draw a level curve on selected tracks. Leave the tracks clear to change tempo alone."},
	{"stage", "Stage", "Seat selected tracks from left to right in score order. Depth sets their level and room send. Each space shares one return."},
}

func ensembleLink(r *http.Request, pattern string) gosx.Node {
	back, err := workspaceLocation(r.URL.RequestURI())
	if err != nil {
		back = "/studio"
	}
	return gosx.El("a", gosx.Attrs(gosx.Attr("class", "design-link"), gosx.Attr("href", ensemblePath+"?"+url.Values{"back": {back}, "pattern": {pattern}}.Encode()), gosx.BoolAttr("data-gosx-native")), gosx.Text("Ensemble"))
}

func (s *studioApp) ensemblePage(ctx *server.Context) gosx.Node {
	r := ctx.Request
	v, _, problem, ok := s.loadWorkspace(ctx, "", nil)
	if !ok {
		return problem
	}
	back := studioToolBack(r)
	if !v.Valid || v.Project == nil || v.Project.Edition < 2 {
		return studioToolPage("Ensemble", back, toolStatus("Open a valid edition-2 score to shape its parts."))
	}
	var status gosx.Node
	if r.Method == http.MethodPost {
		_, role := s.collaboration.member(r, false)
		switch {
		case role != "owner" && role != "editor":
			status = toolStatus("Only an editor can change the score.")
		case r.PostFormValue("revision") != v.Revision || r.PostFormValue("source_revision") == "" || r.PostFormValue("source_revision") != v.SourceRevision || r.PostFormValue("generation") != v.Generation:
			status = toolStatus("The song changed. Check the refreshed notes and preview again.")
		case r.PostFormValue("action") != "preview" && r.PostFormValue("action") != "apply":
			status = toolStatus("Choose Preview or Apply.")
		default:
			env, groove, err := s.ensembleSubmission(v, r)
			if err == nil {
				req := withWritePreconditions(r.Context(), v.Revision, v.SourceRevision, v.Generation)
				var result struct{ Diff string }
				err = s.backend.call(req, http.MethodPost, "/api/intents", env, &result)
				if err == nil {
					if !env.DryRun {
						return studioToolRedirect(ctx, back, "Ensemble · Changes applied in one Undo step")
					}
					if groove != nil {
						status, err = s.grooveReview(ctx, v, *groove, back, result.Diff)
					} else {
						status = gosx.El("details", gosx.Attrs(gosx.Attr("class", "ensemble-diff"), gosx.BoolAttr("open")), gosx.El("summary", gosx.Text("Score preview · No changes saved")), gosx.El("pre", gosx.Text(result.Diff)))
					}
				}
			}
			if err != nil {
				status = toolStatus(err.Error())
			}
		}
	}
	return ensembleView(v, r, back, status)
}

func ensembleView(v workspace, r *http.Request, back string, status gosx.Node) gosx.Node {
	p := v.Project
	mode, id := r.FormValue("mode"), r.FormValue("pattern")
	var patterns, regions []string
	var perf *project.Performance
	for _, pat := range p.Patterns {
		if pat.Performance == nil {
			continue
		}
		patterns = append(patterns, pat.ID)
		if perf == nil || pat.ID == id {
			perf = pat.Performance
		}
	}
	if len(patterns) > 0 && !slices.Contains(patterns, id) {
		id = patterns[0]
	}
	if p.Arrange != nil {
		for _, x := range p.Arrange.Placements {
			if x.Content == id {
				regions = append(regions, x.ID)
			}
		}
	}
	if mode == "" {
		mode = "touch"
		if perf == nil {
			mode = "stage"
		}
	}
	var nav, fields, body []gosx.Node
	var info string
	for _, tool := range ensembleTools {
		q := url.Values{"back": {back}, "mode": {tool.id}, "pattern": {id}}
		attrs := gosx.Attrs(gosx.Attr("href", ensemblePath+"?"+q.Encode()), gosx.BoolAttr("data-gosx-native"))
		if mode == tool.id {
			info = tool.hint
			attrs = append(attrs, gosx.Attr("aria-current", "page"))
		}
		nav = append(nav, gosx.El("a", attrs, gosx.Text(tool.title)))
	}
	nav = append(nav, designLink(r, "", "Sound designer ↗"), foleyLink(r))
	body = append(body, gosx.El("nav", gosx.Attrs(gosx.Attr("class", "ensemble-tabs"), gosx.Attr("aria-label", "Ensemble tools")), gosx.Fragment(nav...)))
	body = append(body, status)
	value := func(key, def string) string {
		if r.PostForm.Has(key) {
			return r.PostForm.Get(key)
		}
		return def
	}
	num := func(label, key string, def, lo, hi int) gosx.Node {
		return field(label, numberInput(key, value(key, strconv.Itoa(def)), strconv.Itoa(lo), strconv.Itoa(hi)))
	}
	pick := func(label, key string, options ...string) gosx.Node {
		return field(label, selectInput(key, value(key, options[0]), options))
	}
	var context gosx.Node
	disabled := ""
	if mode == "recorded" {
		selected, roster := ensembleRoster(p, r.FormValue("sampler"), back, id)
		if selected.Name == "" {
			disabled = "Add a recorded pack in Sounds to set its section size."
		} else {
			context = gosx.Fragment(roster, hidden("sampler", selected.Name))
			fields = append(fields, num("Players per note", "players", max(1, selected.Players), 1, 16), num("Voice reserve", "voices", selected.Voices, 1, 32))
			shape := func(label, key string, n float64) gosx.Node {
				return field(label+" (0–1)", numberInput(key, value(key, strconv.FormatFloat(n, 'f', -1, 64)), "0", "1"))
			}
			fields = append(fields, shape("Pressure depth", "pressure_depth", selected.PressureDepth), shape("Breath", "breath", selected.Breath), shape("Independence", "independence", selected.Independence))
		}
	} else if mode == "stage" || mode == "conductor" {
		context = ensembleTracks(p, r)
	} else if perf == nil {
		disabled = "Record a take with played timing or open the ensemble example to work on a phrase."
	} else {
		context = gosx.Fragment(
			gosx.El("form", gosx.Attrs(gosx.Attr("method", "get"), gosx.Attr("action", ensemblePath), gosx.Attr("class", "ensemble-source"), gosx.BoolAttr("data-gosx-native")), hidden("mode", mode), hidden("back", back), field("Played pattern", selectInput("pattern", id, patterns)), gosx.El("button", gosx.Text("Load"))),
			ensembleRoll(perf))
		if mode == "voice" || mode == "guitar" || mode == "section" {
			if len(regions) == 0 {
				disabled = "Place this pattern in the arrangement first, then choose the passage to double."
			} else {
				fields = append(fields, pick("Passage to double", "placement", regions...))
			}
		}
	}
	switch mode {
	case "recorded": // Controls and seating list share the same selection above.
	case "groove":
		fields = grooveFields(r, patterns, id)
	case "touch":
		fields = append(fields, num("First velocity", "start", 56, 1, 127), num("Last velocity", "end", 104, 1, 127), num("Keep accents (%)", "accent", 30, 0, 100), num("Timing (± ticks)", "looseness", 0, 0, 120), num("Timing seed", "seed", 42, 0, 65535))
	case "motif":
		fields = append(fields, pick("Variation", "operation", "answer", "contrary", "retrograde"), num("Shift (semitones)", "semitones", 12, -48, 48), num("Delay (ticks)", "delay", 0, 0, 1<<40))
		info += " Set shift and delay to zero for retrograde."
	case "guitar":
		fields = append(fields, pick("Guitar", "preset", "bridge-pick", "palm-stack"), pick("Stroke", "direction", "alternate", "down", "up"), num("Spacing (ticks)", "spacing", 16, 1, 120), num("Mute (%)", "mute", 20, 0, 90), num("Bend (cents)", "bend", 0, -200, 200), num("Amp drive (%)", "drive", 0, 0, 100))
	case "voice":
		lyrics := ""
		if perf != nil {
			lyrics = strings.TrimSpace(strings.Repeat("ah ", onsetCount(perf)))
		}
		fields = append(fields, field("Syllables", textInput("lyrics", value("lyrics", lyrics))), num("Scoop (cents)", "glide", 24, 0, 100), num("Harmony (semitones)", "harmony", 0, -48, 48))
	case "section":
		fields = append(fields, pick("Player", "preset", "bow-desk", "cane-reed"), num("Added players", "players", 2, 1, 4), num("Stereo spread", "spread", 90, 0, 200))
	case "stage":
		fields = append(fields, pick("Room", "room", "hall", "booth", "studio", "stadium"), num("Centre", "center", 0, -100, 100), num("Width", "width", 100, 0, 200), num("Depth (%)", "depth", 40, 0, 100))
	case "conductor":
		if p.Arrange == nil {
			disabled = "Add an arrangement to conduct tempo changes."
		}
		last, _ := p.MeterMap().BarAt(max(0, p.SongEndTick()-1))
		bpm := (p.TempoMilli + 500) / 1000
		fields = append(fields, num("First bar", "first", 1, 1, 999999), num("Last bar", "last", min(5, max(2, int(last)+1)), 2, 999999), num("From (BPM)", "start", bpm, 20, 300), num("To (BPM)", "end", max(20, bpm-8), 20, 300), pick("Curve", "curve", "smooth", "linear"), num("From (dB)", "low", -12, -60, 6), num("To (dB)", "high", -5, -60, 6))
		info += " Select up to six tracks and sixteen bars."
	default:
		disabled = "Choose a tool."
	}
	// Track selections belong to the POST form. The pattern picker has its own
	// GET so loading a different part never submits a score edit.
	var source gosx.Node
	if mode != "stage" && mode != "conductor" && mode != "recorded" {
		source = context
		context = gosx.Fragment()
	}
	controls := toolStatus(disabled)
	if disabled == "" {
		actions := gosx.Fragment(submit("action", "preview", "Preview score"), submit("action", "apply", "Apply"), gosx.El("small", gosx.Text("One Undo step")))
		if mode == "groove" {
			context = grooveParts(r, patterns, id)
			actions = gosx.Fragment(submit("action", "preview", "Preview groove"), gosx.El("small", gosx.Text("Compare before applying")))
		}
		controls = gosx.Fragment(gosx.El("div", gosx.Attrs(gosx.Attr("class", "ensemble-fields")), gosx.Fragment(fields...)),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "ensemble-actions")), actions))
	}
	form := gosx.El("form", gosx.Attrs(gosx.Attr("method", "post"), gosx.Attr("action", ensemblePath), gosx.Attr("class", "ensemble-edit"), gosx.BoolAttr("data-gosx-native")),
		hidden("csrf_token", session.Token(r)), hidden("back", back), hidden("mode", mode), hidden("pattern", id), hidden("revision", v.Revision), hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation),
		context, gosx.El("p", gosx.Text(info)), controls)
	body = append(body, gosx.El("section", gosx.Attrs(gosx.Attr("class", "ensemble-panel")), source, form))
	return studioToolPage("Ensemble", back, body...)
}

// A sampler can serve more than one part. Show every affected part while
// editing one setting, and count only tracks actually assigned to a pack.
func ensembleRoster(p *project.Project, name, back, pattern string) (project.Sampler, gosx.Node) {
	var selected project.Sampler
	for _, sampler := range p.Samplers {
		if sampler.Pack != "" && (selected.Name == "" || sampler.Name == name) {
			selected = sampler
		}
	}
	var cards []gosx.Node
	total := 0
	for _, sampler := range p.Samplers {
		if sampler.Pack == "" {
			continue
		}
		players := max(1, sampler.Players)
		q := url.Values{"back": {back}, "mode": {"recorded"}, "pattern": {pattern}, "sampler": {sampler.Name}}
		attrs := gosx.Attrs(gosx.Attr("href", ensemblePath+"?"+q.Encode()+"#section-controls"), gosx.BoolAttr("data-gosx-native"), gosx.Attr("title", sampler.Name))
		if sampler.Name == selected.Name {
			attrs = append(attrs, gosx.Attr("aria-current", "true"))
		}
		add := func(label, detail string) {
			link := gosx.El("a", attrs, gosx.El("strong", gosx.Text(strconv.Itoa(players))), gosx.Text(label), gosx.El("small", gosx.Text(detail)))
			cards = append(cards, gosx.El("li", link))
		}
		before := len(cards)
		for _, track := range p.Tracks {
			if track.Kind == sampler.Name {
				total += players
				add(track.ID, fmt.Sprintf("%d voices", sampler.Voices))
			}
		}
		if len(cards) == before {
			add(sampler.Name, "Unassigned")
		}
	}
	return selected, gosx.Fragment(
		gosx.El("h2", gosx.Text(fmt.Sprintf("%d virtual players", total))),
		gosx.El("ul", gosx.Attrs(gosx.Attr("class", "ensemble-roster")), gosx.Fragment(cards...)),
		gosx.El("strong", gosx.Attrs(gosx.Attr("id", "section-controls")), gosx.Text(selected.Name)))
}

func onsetCount(perf *project.Performance) int {
	ticks := make(map[int64]bool)
	for _, n := range perf.Notes {
		ticks[n.Tick] = true
	}
	return len(ticks)
}

func ensembleRoll(perf *project.Performance) gosx.Node {
	var bars []gosx.Node
	lo, hi := 127, 0
	for _, n := range perf.Notes {
		lo = min(lo, int(n.Note))
		hi = max(hi, int(n.Note))
	}
	span := max(12, hi-lo+2)
	for _, n := range perf.Notes {
		x := n.Tick * 1000 / perf.LengthTicks
		y := 6 + (hi-int(n.Note)+(span-hi+lo)/2)*114/span
		w := max(int64(2), (n.EndTick-n.Tick)*1000/perf.LengthTicks)
		bars = append(bars, gosx.El("rect", gosx.Attrs(gosx.Attr("x", fmt.Sprint(x)), gosx.Attr("width", fmt.Sprint(w)), gosx.Attr("y", fmt.Sprint(y)), gosx.Attr("height", "6"), gosx.Attr("rx", "2"), gosx.Attr("opacity", fmt.Sprintf("%.2f", .32+.68*float64(n.Velocity)/127)))))
	}
	caption := fmt.Sprintf("%d notes   ·   %d onsets   ·   %d ticks   /   960 per beat", len(perf.Notes), onsetCount(perf), perf.LengthTicks)
	return gosx.El("figure", gosx.Attrs(gosx.Attr("class", "ensemble-roll")), gosx.El("svg", gosx.Attrs(gosx.Attr("viewBox", "0 0 1000 130"), gosx.Attr("preserveAspectRatio", "none"), gosx.Attr("aria-label", "Saved notes, brighter at higher velocity"), gosx.Attr("role", "img")), gosx.Fragment(bars...)), gosx.El("figcaption", gosx.Text(caption)))
}

func ensembleTracks(p *project.Project, r *http.Request) gosx.Node {
	var rows []gosx.Node
	for _, t := range p.Tracks {
		attrs := gosx.Attrs(gosx.Attr("type", "checkbox"), gosx.Attr("name", "part"), gosx.Attr("value", t.ID))
		if slices.Contains(r.PostForm["part"], t.ID) {
			attrs = append(attrs, gosx.BoolAttr("checked"))
		}
		rows = append(rows, gosx.El("label", gosx.El("input", attrs), gosx.Text(t.ID), gosx.El("small", gosx.Text(fmt.Sprintf("Pan %+.0f", t.Mixer.Pan*100)))))
	}
	return gosx.El("fieldset", gosx.Attrs(gosx.Attr("class", "ensemble-tracks")), gosx.El("legend", gosx.Text("Tracks · current pan")), gosx.Fragment(rows...))
}
