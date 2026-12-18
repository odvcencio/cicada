package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"m31labs.dev/cicada/internal/production"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
	"m31labs.dev/gosx/session"
)

const (
	productionPath      = "/studio/production"
	productionMediaPath = "/media/production"
)

func productionLink(r *http.Request) gosx.Node {
	return gosx.El("a", gosx.Attrs(gosx.Attr("class", "design-link"), gosx.Attr("href", productionPath+"?back="+url.QueryEscape(r.URL.RequestURI())), gosx.BoolAttr("data-gosx-native")), gosx.Text("Sound desk"))
}

func deskPreset(id string) (production.Patch, error) {
	if id == "blank" {
		return production.Blank(), nil
	}
	for _, p := range production.Presets {
		if p.ID == id || id == "" {
			return p, nil
		}
	}
	for _, p := range production.Designs() {
		if id == p.ID {
			return p, nil
		}
	}
	return production.Patch{}, fmt.Errorf("choose a Sound desk preset")
}

func (s *studioApp) patchFromDesk(r *http.Request, q url.Values) (production.Patch, error) {
	id := q.Get("patch")
	if id == "" {
		return deskPatch(q)
	}
	// Decoding into a shallow copy of a preset would reuse its notes slice
	// and corrupt the factory bank for everyone in this Studio process.
	var p production.Patch
	d, ok := s.draft(id, workspaceOwner(r))
	if !ok || d.Kind != "desk-patch" || json.Unmarshal([]byte(d.Source), &p) != nil {
		return p, fmt.Errorf("the patch has expired. Open your JSON file or Sound desk ZIP again")
	}
	return deskControls(p, q)
}

func deskPatch(q url.Values) (production.Patch, error) {
	p, err := deskPreset(q.Get("preset"))
	if err != nil {
		return p, err
	}
	return deskControls(p, q)
}

func deskControls(p production.Patch, q url.Values) (production.Patch, error) {
	var err error
	for k, v := range map[string]*float64{"colour": &p.Colour, "motion": &p.Motion, "level": &p.LevelDB, "pan": &p.Pan, "plate": &p.PlateDB, "delay": &p.DelayDB} {
		if q.Has(k) {
			*v, err = strconv.ParseFloat(q.Get(k), 64)
			if err != nil {
				return p, fmt.Errorf("enter a number for %s", k)
			}
		}
	}
	for k, v := range map[string]*int{"attack": &p.AttackMS, "release": &p.ReleaseMS} {
		if q.Has(k) {
			*v, err = strconv.Atoi(q.Get(k))
			if err != nil {
				return p, fmt.Errorf("enter a whole number for %s", k)
			}
		}
	}
	if q.Has("chain") {
		p.Chain = q.Get("chain")
	}
	if p.Chain != "custom" {
		p.Inserts = nil
	} else if q.Has(deskInsertKey(0)) {
		p.Inserts = nil
		for i := range production.MaxInserts {
			if id := q.Get(deskInsertKey(i)); id != "" && id != "off" {
				p.Inserts = append(p.Inserts, id)
			}
		}
	}
	if q.Has("instrument") {
		p.Instrument = q.Get("instrument")
	}
	if q.Has("title") {
		p.Title = strings.TrimSpace(q.Get("title"))
	}
	if q.Has("id") {
		p.ID = strings.TrimSpace(q.Get("id"))
	}
	if err := readDesigner(&p, q); err != nil {
		return p, err
	}
	if q.Has("phrase") && !(q.Get("phrase") == "imported" && q.Get("patch") != "") {
		phrase, err := deskPreset(q.Get("phrase"))
		if err != nil {
			return p, err
		}
		p.Notes = phrase.Notes
	}
	// The caption and selector explain the reduction. Keep the factory notes
	// untouched when a mono voice borrows a chord performance.
	if p.Mono() {
		notes := append([]production.Note(nil), p.Notes...)
		sort.SliceStable(notes, func(i, j int) bool { return notes[i].Step < notes[j].Step })
		var line []production.Note
		for _, n := range notes {
			if len(line) > 0 && line[len(line)-1].Step == n.Step {
				if n.MIDI > line[len(line)-1].MIDI {
					line[len(line)-1] = n
				}
				continue
			}
			// Files can contain legato chords in any order. End the previous
			// note when the next attack arrives on a monophonic instrument.
			if i := len(line) - 1; i >= 0 {
				line[i].Length = min(line[i].Length, n.Step-line[i].Step)
			}
			line = append(line, n)
		}
		p.Notes = line
	}
	return p, production.Validate(p)
}

func deskPhrase(p production.Patch) gosx.Node {
	a, as, el := gosx.Attr, gosx.Attrs, gosx.El
	lo, hi := 127, 0
	for _, n := range p.Notes {
		lo = min(n.MIDI, lo)
		hi = max(n.MIDI, hi)
	}
	var rects []gosx.Node
	for j := 1; j < 32; j++ {
		rects = append(rects, el("rect", as(a("x", strconv.Itoa(j*20)), a("width", "1"), a("height", "124"), a("class", fmt.Sprintf("division-%d", j%4)))))
	}
	for _, n := range p.Notes {
		y := 8 + (hi-n.MIDI)*100/max(hi-lo, 1)
		rects = append(rects, el("rect", as(a("x", strconv.Itoa(n.Step*20+1)), a("y", strconv.Itoa(y)), a("width", strconv.Itoa(n.Length*20-2)), a("height", "8"), a("rx", "2"), a("class", "desk-note"), a("opacity", fmt.Sprintf("%.2f", 0.28+float64(n.Velocity)/180)))))
	}
	return el("svg", as(a("role", "img"), a("aria-label", fmt.Sprintf("Two bars, %d notes from MIDI %d to %d", len(p.Notes), lo, hi)), a("viewBox", "0 0 640 124"), a("class", "desk-roll")), gosx.Fragment(rects...))
}

func (s *studioApp) productionPage(ctx *server.Context) gosx.Node {
	v, _, problem, ok := s.loadWorkspace(ctx, "", nil)
	if !ok {
		return problem
	}
	r := ctx.Request
	back := studioToolBack(r)
	q := deskValues(r.URL.Query())
	_, role := s.collaboration.member(r, false)
	editor := role == "owner" || role == "editor"
	if r.Method == http.MethodPost {
		switch r.PostFormValue("action") {
		case "open":
			return s.openDeskPatch(ctx, back, v)
		case "apply":
			return s.applyDeskReview(ctx, back, v, editor)
		}
		q = deskSubmission(r.PostForm)
	}
	p, err := s.patchFromDesk(r, q)
	a, as, el, txt := gosx.Attr, gosx.Attrs, gosx.El, gosx.Text
	class := func(s string) gosx.AttrList { return as(a("class", s)) }
	native := gosx.BoolAttr("data-gosx-native")
	link := func(path, label string) gosx.Node { return el("a", as(a("href", path), native), txt(label)) }
	if err != nil {
		ctx.SetStatus(http.StatusUnprocessableEntity)
		return studioToolPage("Sound desk", back, toolStatus(err.Error()), link(productionPath, "Reset sound"))
	}
	q.Set("back", back)
	if r.Method == http.MethodPost {
		return s.submitDesk(ctx, back, v, editor, p, q)
	}
	csrf := session.Token(r)
	base := q.Get("preset")
	if base == "" {
		base = production.Presets[0].ID
	}
	phrase := q.Get("phrase")
	var tabs, options []gosx.Node
	reset := url.Values{"back": {back}, "preset": {base}, "destination": {q.Get("destination")}}
	if imported := q.Get("patch"); imported != "" {
		if phrase == "" {
			phrase = "imported"
		}
		reset.Set("patch", imported)
		options = append(options, el("option", as(a("value", "imported")), txt("Saved phrase")))
	} else if phrase == "" {
		phrase = base
	}
	voices := map[string]string{"ember": "Electric keys", "current": "Bass", "flash": "Mono lead", "vapor": "String pad", "wire": "Pluck"}
	voices["synth"] = "Custom synth"
	if p.Synth != nil && q.Get("patch") == "" {
		options = append(options, el("option", as(a("value", "blank")), txt("Test notes")))
	}
	for i, patch := range production.Presets {
		pick := url.Values{"preset": {patch.ID}, "back": {back}, "destination": {q.Get("destination")}}
		tabs = append(tabs, el("a", as(a("href", productionPath+"?"+pick.Encode()), a("aria-current", strconv.FormatBool(q.Get("patch") == "" && base == patch.ID)), native),
			el("small", txt(fmt.Sprintf("%02d   %s", i+1, voices[patch.Instrument]))), txt(patch.Title)))
		attrs := as(a("value", patch.ID))
		if patch.ID == phrase {
			attrs = append(attrs, gosx.BoolAttr("selected"))
		}
		options = append(options, el("option", attrs, txt(patch.Title)))
	}
	number := func(label, name string, v float64, low, high string) gosx.Node {
		return field(label, numberInput(name, strconv.FormatFloat(v, 'f', -1, 64), low, high))
	}
	sound := deskValues(q)
	sound.Del("back")
	sound.Del("destination")
	sound.Del("prefix")
	sound.Del("new_track")
	media := func(kind string) string { sound.Set("format", kind); return productionMediaPath + "?" + sound.Encode() }
	// Keep comparison playback independent of the editable controls. Only the
	// routing changes, so attack, level, pan and performance remain identical.
	dry := deskValues(sound)
	dry.Del("back")
	dry.Set("format", "wav")
	dry.Set("chain", "dry")
	dry.Set("plate", "-60")
	dry.Set("delay", "-60")
	var compare gosx.Node
	if len(p.Effects()) != 0 || p.DelayDB > -60 || p.PlateDB > -60 {
		compare = el("details", class("desk-compare"),
			el("summary", txt("Hear the same phrase dry")),
			el("audio", as(gosx.BoolAttr("controls"), a("preload", "none"), a("aria-label", "Dry comparison"), a("src", productionMediaPath+"?"+dry.Encode()))))
	}
	code, _ := production.Score(p)
	chain := strings.Join(p.Effects(), "   →   ")
	if p.Chain == "rack" {
		var names []string
		for _, stage := range p.Rack {
			if !stage.Bypass {
				spec, _ := production.LookupStage(stage.Kind)
				names = append(names, spec.Label)
			}
		}
		chain = strings.Join(names, "   →   ")
	}
	if chain == "" {
		chain = "No inserts"
	}
	start := url.Values{"preset": {"blank"}, "back": {back}, "destination": {q.Get("destination")}}
	for _, example := range production.Designs() {
		pick := url.Values{"preset": {example.ID}, "back": {back}, "destination": {q.Get("destination")}}
		tabs = append(tabs, el("a", as(a("href", productionPath+"?"+pick.Encode()), a("aria-current", strconv.FormatBool(q.Get("patch") == "" && base == example.ID)), native), el("small", txt("BUILD   /   "+strings.ToUpper(example.Synth.Mode))), txt(example.Title)))
	}
	nav := el("nav", class("desk-tools"), link(productionPath+"?"+start.Encode(), "+ New instrument"), link(libraryPath, "Libraries"), link(foleyPagePath, "SFX designer"), link(vocalPath, "Vocal Studio"), link(masterCheckPath, "Master check →"))
	bank := el("nav", as(a("aria-label", "Factory sounds"), a("class", "desk-bank")), gosx.Fragment(tabs...))
	if p.Synth != nil || p.Chain == "rack" {
		bank = el("details", class("desk-factory"), el("summary", txt("Factory sounds")), bank)
	}
	var credits []gosx.Node
	if p.Author != "" {
		credits = append(credits, el("p", txt("By "+p.Author)))
	}
	if p.Description != "" {
		credits = append(credits, el("p", class("desk-tip"), txt(p.Description)))
	}
	panel := el("section", class("desk-audition"),
		el("div", el("small", txt("A MINOR    /    128 BPM    /    2 BARS")), el("h2", txt(p.Title)), el("p", txt(voices[p.Instrument]+"  ·  "+chain)),
			gosx.Fragment(credits...),
			el("audio", as(a("controls", ""), a("preload", "none"), a("aria-label", "Play "+p.Title), a("src", media("wav")))), compare),
		deskPhrase(p))
	open := el("details", class("desk-source desk-open"), el("summary", txt("Open a saved patch")),
		el("form", as(a("method", "post"), a("action", productionPath), a("enctype", "multipart/form-data"), native),
			hidden("csrf_token", csrf), hidden("back", back), hidden("destination", q.Get("destination")),
			field("Patch JSON or Sound desk ZIP · up to 1 MiB", el("input", as(a("type", "file"), a("name", "patch_file"), a("accept", ".json,.zip,.txt"), gosx.BoolAttr("required")))),
			submit("action", "open", "Open patch")),
		el("form", as(a("method", "post"), a("action", productionPath), native),
			hidden("csrf_token", csrf), hidden("back", back), hidden("destination", q.Get("destination")),
			field("Or paste a patch code", el("textarea", as(a("name", "code"), a("rows", "2"), a("placeholder", "cicada:patch:1:…"), gosx.BoolAttr("required")))),
			submit("action", "open", "Open code")))
	// Download the live form, even if Update sound has not been pressed.
	save := func(format, label string) gosx.Node {
		return el("button", as(a("type", "submit"), a("class", "desk-save"), a("formaction", productionMediaPath), a("name", "format"), a("value", format)), txt(label))
	}
	voiceControl := field("Instrument", selectInput("instrument", p.Instrument, production.Instruments))
	voiceHint := submit("action", "design", "Build a synth")
	chainControl := field("Insert chain", deskChain(p))
	var rackControl gosx.Node
	var tone gosx.Node
	if p.Synth != nil {
		voiceControl = hidden("instrument", "synth")
		voiceHint = field("Voices", selectInput("synth_mode", p.Synth.Mode, []string{"poly", "mono"}))
	} else {
		tone = el("section", el("h3", txt("Tone")),
			number("Colour", "colour", p.Colour, "0", "1"), number("Motion", "motion", p.Motion, "0", "1"),
			number("Attack (ms)", "attack", float64(p.AttackMS), "1", "2000"), number("Release (ms)", "release", float64(p.ReleaseMS), "10", "5000"))
	}
	if p.Chain == "rack" {
		chainControl = gosx.Fragment(hidden("chain", "rack"), link("#desk-effects", "Edit effects ↓"))
		rackControl = deskAdjustableRack(p)
	} else {
		rackControl = gosx.Fragment(el("div", class("desk-convert"), submit("action", "expand", "Customize effects"), submit("action", "empty", "Start empty rack"), el("p", txt("Customize each processor or clear the inserts and sends."))), deskRack(p))
	}
	form := el("form", as(a("method", "post"), a("action", productionPath), a("class", "desk-controls"), native),
		hidden("back", back), hidden("preset", base), hidden("patch", q.Get("patch")), hidden("csrf_token", csrf),
		el("button", as(a("name", "action"), a("value", "update"), a("type", "submit"), gosx.BoolAttr("hidden"))),
		deskKeyboard(), deskSynth(p),
		el("section", el("h3", txt("Performance")),
			voiceControl,
			field("Phrase", el("select", as(a("name", "phrase")), gosx.Fragment(options...))),
			voiceHint, el("p", txt("Mono voices play the highest note of each chord."))),
		tone,
		el("section", el("h3", txt("Mix")),
			chainControl,
			number("Level (dB)", "level", p.LevelDB, "-36", "0"), number("Pan", "pan", p.Pan, "-1", "1")),
		el("section", el("h3", txt("Sends")), number("Echo (dB)", "delay", p.DelayDB, "-60", "0"), number("Plate (dB)", "plate", p.PlateDB, "-60", "0"), el("p", txt("Set either send to −60 dB to switch it off."))),
		rackControl,
		el("details", class("desk-identity"), el("summary", txt("Rename patch")), el("div", field("Title", el("input", as(a("name", "title"), a("value", p.Title), a("maxlength", "80"), gosx.BoolAttr("required")))), field("File name", el("input", as(a("name", "id"), a("value", p.ID), a("maxlength", "48"), a("pattern", "[a-z0-9]([a-z0-9\\-]*[a-z0-9])?"), gosx.BoolAttr("required")))), el("p", txt("Use lowercase letters, numbers and hyphens for the file name.")))),
		deskExchange(p, r.URL.Query().Get("show") == "share"),
		el("footer", submit("action", "update", "Update sound"), link(productionPath+"?"+reset.Encode(), "Reset"), el("span", txt("Saves use these settings.")), save("json", "Save patch"), save("sample", "Save WAV"), save("zip", "Save project ↓")),
		deskDestinations(v, editor, q, p))
	return studioToolPage("Sound desk", back, nav, bank, open, panel, deskMonitorPanel(ctx, ""), form,
		el("details", class("desk-source"), el("summary", txt("Editable score  ·  main.cicada")), el("pre", txt(code))))
}

// Limit concurrent preview renders even if several media requests arrive together.
var deskRenders = make(chan struct{}, 2)

func (s *studioApp) productionMedia(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if r.Method == http.MethodPost {
		format := r.PostFormValue("format")
		q = deskSubmission(r.PostForm)
		q.Set("format", format)
	}
	p, err := s.patchFromDesk(r, q)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	var data []byte
	name := p.ID + ".wav"
	kind := "audio/wav"
	switch q.Get("format") {
	case "wav", "sample", "note":
		if q.Get("format") == "note" {
			note, e := strconv.Atoi(r.PostFormValue("note"))
			if e != nil || note < 24 || note > 96 {
				http.Error(w, "choose a note from C1 to C7", 422)
				return
			}
			p.Notes = []production.Note{{Step: 0, Length: 6, MIDI: note, Velocity: 105}}
		}
		select {
		case deskRenders <- struct{}{}:
			defer func() { <-deskRenders }()
		case <-r.Context().Done():
			return
		}
		if q.Get("format") == "note" {
			data, err = production.NoteWAV(p)
		} else {
			data, err = production.WAV(p)
		}
	case "json":
		data, err = json.MarshalIndent(p, "", "  ")
		data = append(data, '\n')
		name, kind = p.ID+".json", "application/json"
	case "zip":
		data, err = production.ZIP(p)
		name = p.ID + ".zip"
		kind = "application/zip"
	default:
		http.Error(w, "choose wav, sample, json or zip", http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	if q.Get("format") != "wav" && q.Get("format") != "note" {
		w.Header().Set("Content-Disposition", "attachment; filename="+name)
	}
	w.Header().Set("Content-Type", kind)
	if q.Get("patch") != "" || r.Method == http.MethodPost {
		w.Header().Set("Cache-Control", "private, no-store")
	} else {
		w.Header().Set("Cache-Control", "private, max-age=300")
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
}

func deskInsertKey(i int) string { return "slot" + strconv.Itoa(i+1) }

func deskChain(p production.Patch) gosx.Node {
	a, as, el := gosx.Attr, gosx.Attrs, gosx.El
	var options []gosx.Node
	for _, id := range []string{"dry", "warm", "keys", "bass", "drums", "vocal", "custom"} {
		attrs := as(a("value", id), a("data-order", strings.Join(production.Chains[id], ",")))
		if p.Chain == id {
			attrs = append(attrs, gosx.BoolAttr("selected"))
		}
		options = append(options, el("option", attrs, gosx.Text(id)))
	}
	return el("select", as(a("name", "chain")), gosx.Fragment(options...))
}

func deskRack(p production.Patch) gosx.Node {
	a, as, el, txt := gosx.Attr, gosx.Attrs, gosx.El, gosx.Text
	choices := append([]string{"off"}, production.InsertChoices()...)
	order := p.Effects()
	var slots []gosx.Node
	for i := range production.MaxInserts {
		value := "off"
		if i < len(order) {
			value = order[i]
		}
		move := func(step int, action, symbol string) gosx.Node {
			attrs := as(a("type", "button"), a("data-move", strconv.Itoa(step)), a("aria-label", fmt.Sprintf("Move slot %d %s", i+1, action)), gosx.BoolAttr("hidden"))
			if i+step < 0 || i+step >= production.MaxInserts {
				attrs = append(attrs, gosx.BoolAttr("disabled"))
			}
			return el("button", attrs, txt(symbol))
		}
		slots = append(slots, el("li", as(a("data-index", strconv.Itoa(i))),
			field(fmt.Sprintf("%02d", i+1), selectInput(deskInsertKey(i), value, choices, fmt.Sprintf("Insert slot %d", i+1))),
			move(-1, "earlier", "↑"), move(1, "later", "↓")))
	}
	attrs := as(a("class", "desk-rack"))
	if p.Chain == "custom" {
		attrs = append(attrs, gosx.BoolAttr("open"))
	}
	return el("details", attrs, el("summary", txt("Edit insert order")),
		el("p", txt("Choose custom to combine up to six effects. Use each once. Signal flows from 01 to 06 and skips slots set to off.")),
		el("ol", gosx.Fragment(slots...)))
}
