package main

import (
	"fmt"
	"m31labs.dev/cicada/internal/production"
	"m31labs.dev/gosx"
	"strconv"
	"strings"
)

// The number field is the submitted control. Its companion slider, where
// present, is enhanced by the workstation and never rounds a saved value.
func deskDial(name, label string, value, low, high float64, whole bool) gosx.Node {
	a, as, el := gosx.Attr, gosx.Attrs, gosx.El
	num := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	step := "any"
	if whole {
		step = "1"
	}
	rangeStep := "0.01"
	if whole || high >= 1000 {
		rangeStep = "1"
	} else if high >= 20 {
		rangeStep = "0.1"
	}
	return el("div", as(a("class", "desk-dial")),
		el("label", el("span", gosx.Text(label)), el("input", as(a("type", "number"), a("name", name), a("value", num(value)), a("step", step), a("min", num(low)), a("max", num(high)), gosx.BoolAttr("required")))),
		el("input", as(a("type", "range"), a("aria-label", label+" slider"), a("value", num(value)), a("step", rangeStep), a("min", num(low)), a("max", num(high)))))
}

func deskSynth(p production.Patch) gosx.Node {
	s := p.Synth
	if s == nil {
		return gosx.Fragment()
	}
	a, as, el, txt := gosx.Attr, gosx.Attrs, gosx.El, gosx.Text
	var cards []gosx.Node
	for i := range 3 {
		source := production.Oscillator{Wave: "off", Level: 0.35}
		if i < len(s.Sources) {
			source = s.Sources[i]
		}
		key := fmt.Sprintf("synth_%d_", i+1)
		title := fmt.Sprintf("Source %d", i+1)
		wave := selectInput(key+"wave", source.Wave, []string{"off", "sine", "saw", "square", "pulse", "noise"}, title+" waveform")
		cards = append(cards, el("section", as(a("class", "desk-osc"), a("aria-label", title)),
			el("header", el("h3", txt(title)), el("canvas", as(a("width", "208"), a("height", "60"), a("aria-hidden", "true"))), wave),
			deskDial(key+"level", "Level", source.Level, 0, 1, false),
			deskDial(key+"semitones", "Semitones", float64(source.Semitones), -24, 24, true),
			deskDial(key+"cents", "Fine (cents)", float64(source.Cents), -100, 100, true)))
	}
	var options []gosx.Node
	for _, o := range [][2]string{{"svf", "Low pass"}, {"ladder", "Ladder"}, {"bandpass", "Band pass"}, {"highpass", "High pass"}} {
		attrs := as(a("value", o[0]))
		if s.Filter == o[0] {
			attrs = append(attrs, gosx.BoolAttr("selected"))
		}
		options = append(options, el("option", attrs, txt(o[1])))
	}
	return el("div", as(a("id", "desk-synth"), a("class", "desk-synth")),
		el("div", as(a("class", "desk-strip")), el("strong", txt("Synthesizer")), el("span", txt("Sources   →   Filter   →   Envelope   →   Effects"))),
		gosx.Fragment(cards...),
		el("section", el("h3", txt("Filter")),
			field("Type", el("select", as(a("name", "synth_filter")), gosx.Fragment(options...))),
			deskDial("colour", "Colour", p.Colour, 0, 1, false),
			deskDial("synth_resonance", "Resonance", s.Resonance, 0, 0.85, false),
			deskDial("synth_sweep", "Sweep (oct)", s.Sweep, -3, 3, false),
			el("p", txt("Colour sets the cutoff. Sweep moves it with the envelope."))),
		el("section", el("h3", txt("Envelope")),
			el("svg", as(a("viewBox", "0 0 250 36"), a("class", "desk-env"), a("role", "img"), a("aria-label", "Amplitude envelope")),
				el("polyline", as(a("fill", "none"), a("stroke", "currentColor"), a("stroke-width", "2")))),
			deskDial("attack", "Attack (ms)", float64(p.AttackMS), 1, 2000, true),
			deskDial("synth_decay", "Decay (ms)", float64(s.DecayMS), 1, 3000, true),
			deskDial("synth_sustain", "Sustain", s.Sustain, 0, 1, false),
			deskDial("release", "Release (ms)", float64(p.ReleaseMS), 10, 5000, true)),
		el("section", el("h3", txt("Modulation")),
			field("LFO target", selectInput("synth_route", s.Route, []string{"filter", "volume", "pitch"})),
			deskDial("synth_rate", "Rate (Hz)", s.RateHz, 0.05, 18, false),
			deskDial("motion", "Motion", p.Motion, 0, 1, false),
			el("p", txt("Motion controls depth. Choose pitch for vibrato, volume for tremolo or filter for a changing tone."))))
}

func deskStage(stage production.Stage, i, n int) gosx.Node {
	a, as, el, txt := gosx.Attr, gosx.Attrs, gosx.El, gosx.Text
	spec, _ := production.LookupStage(stage.Kind)
	key := fmt.Sprintf("fx_%d_", i)
	var controls []gosx.Node
	for _, d := range spec.Controls {
		label := d.Label
		if d.Unit != "" {
			label += " (" + d.Unit + ")"
		}
		controls = append(controls, deskDial(key+d.ID, label, stage.Values[d.ID], d.Min, d.Max, d.ID == "bits"))
	}
	button := func(action, label string, disabled bool) gosx.Node {
		attrs := as(a("type", "submit"), a("name", "action"), a("value", fmt.Sprintf("fx-%s-%d", action, i)), a("data-op", action))
		if disabled {
			attrs = append(attrs, gosx.BoolAttr("disabled"))
		}
		return el("button", attrs, txt(label))
	}
	bypass := as(a("name", key+"bypass"), a("type", "checkbox"), a("value", "on"))
	if stage.Bypass {
		bypass = append(bypass, gosx.BoolAttr("checked"))
	}
	return el("li", as(a("class", "desk-stage")),
		hidden(key+"kind", stage.Kind),
		el("header", el("small", txt(fmt.Sprintf("%02d", i))), el("h3", txt(spec.Label)),
			el("label", el("input", bypass), txt("Bypass")),
			el("div", button("up", "Earlier", i == 1), button("down", "Later", i == n),
				button("copy", "Duplicate", n >= production.MaxInserts), button("remove", "Remove", false))),
		el("p", txt(spec.Hint)),
		el("div", as(a("class", "desk-stage-dials")), gosx.Fragment(controls...)))
}

func deskAdjustableRack(p production.Patch) gosx.Node {
	a, as, el, txt := gosx.Attr, gosx.Attrs, gosx.El, gosx.Text
	n := len(p.Rack)
	var cards, options, templates []gosx.Node
	for i, s := range p.Rack {
		cards = append(cards, deskStage(s, i+1, n))
	}
	for _, spec := range production.StageSpecs {
		options = append(options, el("option", as(a("value", spec.ID)), txt(spec.Label)))
		templates = append(templates, el("template", as(a("data-kind", spec.ID)), deskStage(production.NewStage(spec.ID), 0, 0)))
	}
	add := as(a("type", "submit"), a("name", "action"), a("value", "fx-add"))
	if n >= production.MaxInserts {
		add = append(add, gosx.BoolAttr("disabled"))
	}
	return el("section", as(a("class", "desk-effects"), a("id", "desk-effects"), a("data-max", strconv.Itoa(production.MaxInserts))),
		hidden("fx_count", strconv.Itoa(n)),
		el("div", as(a("class", "desk-strip")), el("strong", txt("Effects chain")), el("span", as(a("role", "status")), txt(fmt.Sprintf("%d / %d slots", n, production.MaxInserts)))),
		el("ol", gosx.Fragment(cards...)), el("p", as(a("class", "desk-empty")), txt("No inserts. Add an effect to start the chain.")),
		el("div", as(a("class", "desk-add")),
			field("Processor", el("select", as(a("name", "add_kind")), gosx.Fragment(options...))), el("button", add, txt("Add effect")),
			el("p", txt("Audio flows from top to bottom. Bypassed effects stay in your patch."))),
		gosx.Fragment(templates...))
}

func deskKeyboard() gosx.Node {
	a, as, el, txt := gosx.Attr, gosx.Attrs, gosx.El, gosx.Text
	var keys []gosx.Node
	for i, key := range []string{"C", "C♯", "D", "D♯", "E", "F", "F♯", "G", "G♯", "A", "A♯", "B", "C"} {
		label := key + strconv.Itoa(4+i/12)
		kind := "white"
		if strings.Contains(key, "♯") {
			kind = "black"
		}
		keys = append(keys, el("button", as(a("type", "button"), a("class", kind), a("data-semitone", strconv.Itoa(i)), a("aria-label", "Play "+label)), txt(label)))
	}
	return el("div", as(a("class", "desk-keys"), a("data-url", productionMediaPath), gosx.BoolAttr("hidden")),
		el("div", el("strong", txt("Try your edits")), el("span", as(a("role", "status")), txt("Play one note with the current settings."))),
		el("div", as(a("class", "desk-octave")), el("button", as(a("type", "button"), a("data-shift", "-1"), a("aria-label", "Octave down")), txt("−")), el("output", txt("C4")), el("button", as(a("type", "button"), a("data-shift", "1"), a("aria-label", "Octave up")), txt("+"))),
		el("div", as(a("class", "desk-piano")), gosx.Fragment(keys...)))
}

func deskExchange(p production.Patch, show bool) gosx.Node {
	a, as, el, txt := gosx.Attr, gosx.Attrs, gosx.El, gosx.Text
	attrs := as(a("class", "desk-share"), a("id", "desk-share"))
	var output gosx.Node
	if show {
		attrs = append(attrs, gosx.BoolAttr("open"))
		code, err := production.ShareCode(p)
		if err == nil {
			output = el("div", as(a("class", "desk-code")), field("Patch code", el("textarea", as(gosx.BoolAttr("readonly"), a("rows", "3"), a("spellcheck", "false")), txt(code))),
				el("button", as(a("type", "button"), a("data-copy-patch", ""), gosx.BoolAttr("hidden")), txt("Copy code")),
				el("p", as(a("role", "status")), txt("Paste this in Open a saved patch. It includes the preview notes and all your settings.")))
		} else {
			output = toolStatus(err.Error())
		}
	}
	return el("details", attrs, el("summary", txt("Share & remix")),
		el("div", as(a("class", "desk-credit")),
			field("Made by", el("input", as(a("name", "author"), a("maxlength", "64"), a("placeholder", "Optional"), a("value", p.Author)))),
			field("Playing tip", el("input", as(a("name", "description"), a("maxlength", "240"), a("placeholder", "Optional"), a("value", p.Description))))),
		el("div", as(a("class", "desk-share-actions")), submit("action", "share", "Create share code"), el("p", txt("Or use Save patch for a file. No account or upload required."))),
		output,
		el("div", as(a("class", "desk-remix")),
			field("Borrow from another patch", el("textarea", as(a("name", "donor"), a("rows", "2"), a("placeholder", "Paste a patch code or patch JSON"), a("spellcheck", "false")))),
			el("div", submit("action", "remix-voice", "Use its instrument"), submit("action", "remix-rack", "Use its effects")),
			el("p", txt("Keep your notes, level and pan. Effects include both sends."))))
}
