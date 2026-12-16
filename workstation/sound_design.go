package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/instrument"
	"m31labs.dev/cicada/internal/controls"
	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/action"
	"m31labs.dev/gosx/engine"
	"m31labs.dev/gosx/server"
	"m31labs.dev/gosx/session"
)

func designLink(r *http.Request, starter, label string) gosx.Node {
	back, err := workspaceLocation(r.URL.RequestURI())
	if err != nil {
		back = "/studio"
	}
	q := url.Values{"back": {back}, "design": {"1"}, "starter": {starter}}
	return gosx.El("a", gosx.Attrs(gosx.Attr("class", "design-link"), gosx.Attr("href", instrumentBuilderPath+"?"+q.Encode()), gosx.BoolAttr("data-gosx-native")), gosx.Text(label))
}

// These are useful travel ranges for the factory sliders. The score and
// graph editor still accept every legal literal in the parameter's unit.
func designRange(key string) (low, high, step string) {
	switch key {
	case "attack":
		return "1", "1200", "1"
	case "decay", "release":
		return "1", "3000", "1"
	case "brightness":
		return "40", "12000", "10"
	case "detune", "vibrato_depth":
		return "0", "0.035", "0.0005"
	case "scoop":
		return "0", "0.25", "0.001"
	case "width":
		return "0.12", "0.88", "0.01"
	case "resonance":
		return "0", "0.78", "0.01"
	case "drive", "bark":
		return "0", "4", "0.01"
	default:
		return "0", "1", "0.01"
	}
}

func designSlider(name, label, value, unit, low, high, step, hint string) gosx.Node {
	return gosx.El("label", gosx.Attrs(gosx.Attr("class", "design-slider"), gosx.Attr("title", hint)),
		gosx.El("span", gosx.Text(label)),
		gosx.El("input", gosx.Attrs(gosx.Attr("aria-label", label), gosx.Attr("type", "range"), gosx.Attr("name", name), gosx.Attr("min", low), gosx.Attr("max", high), gosx.Attr("step", step), gosx.Attr("value", value), gosx.Attr("data-unit", unit))),
		gosx.El("output", gosx.Text(value+unit)))
}

// The map uses the same two form fields as the keyboard-accessible sliders.
// Corner buttons are shortcuts, never a second set of saved coordinates.
func designMap(p instrument.Patch) gosx.Node {
	corners, ok := p.Corners()
	if !ok {
		return gosx.Fragment()
	}
	row := func(y int) gosx.Node {
		var buttons []gosx.Node
		for x := 0; x < 2; x++ {
			buttons = append(buttons, gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-map-corner", fmt.Sprintf("%d,%d", x, y))), gosx.Text(corners[2*y+x])))
		}
		return gosx.El("div", gosx.Attrs(gosx.Attr("class", "map-row")), gosx.Fragment(buttons...))
	}
	return gosx.El("div", gosx.Attrs(gosx.Attr("class", "sound-map"), gosx.Attr("role", "group"), gosx.Attr("aria-label", p.Name+" sound map")),
		row(1),
		gosx.El("div", gosx.Attrs(gosx.BoolAttr("data-map-pad"), gosx.Attr("aria-hidden", "true"), gosx.Attr("title", "Drag to blend the four sounds, or use the X and Y sliders.")), gosx.El("span")),
		row(0))
}

func designPart(id, selected string) gosx.Node {
	var options, panes []gosx.Node
	if id == "b" {
		options = append(options, gosx.El("option", gosx.Attrs(gosx.Attr("value", "")), gosx.Text("Off · use A only")))
	}
	for _, p := range instrument.Patches() {
		options = append(options, gosx.El("option", gosx.Attrs(gosx.Attr("value", p.ID), gosx.Attr("selected", p.ID == selected)), gosx.Text(p.Name+" · "+p.Family)))
		var sliders []gosx.Node
		for _, param := range controls.PatchParams(p) {
			n, unit, _ := paramdefs.ParseBase(param.Default)
			low, high, step := designRange(param.Name)
			label := strings.ReplaceAll(param.Name, "_", " ")
			label = strings.ToUpper(label[:1]) + label[1:]
			sliders = append(sliders, designSlider(id+"."+param.Name, label, strconv.FormatFloat(n, 'f', -1, 64), instrumentUnit(unit), low, high, step, instrument.ParameterMeaning(param.Name)))
		}
		attrs := []any{gosx.Attr("data-design-patch", p.ID)}
		if p.ID != selected {
			attrs = append(attrs, gosx.BoolAttr("hidden"), gosx.BoolAttr("disabled"))
		}
		mode := "8 voices"
		if p.Mode == "mono" {
			mode = "Mono"
		}
		if id == "b" {
			mode = "Follows A"
		}
		panes = append(panes, gosx.El("fieldset", gosx.Attrs(attrs...),
			gosx.El("p", gosx.Text(p.Description)),
			designMap(p),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "design-envelope")),
				gosx.El("canvas", gosx.Attrs(gosx.Attr("width", "720"), gosx.Attr("height", "160"), gosx.Attr("aria-label", "Amplitude envelope for "+p.Name))),
				gosx.El("span", gosx.Text(mode))),
			gosx.Fragment(sliders...)))
	}
	label := "Layer " + strings.ToUpper(id)
	return gosx.El("section", gosx.Attrs(gosx.Attr("class", "design-part"), gosx.Attr("data-design-part", id), gosx.Attr("aria-label", label)),
		gosx.El("header", gosx.El("h2", gosx.Text(label)), gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-reset-part", id), gosx.Attr("aria-label", "Reset "+label)), gosx.Text("Reset"))),
		gosx.El("select", gosx.Attrs(gosx.Attr("name", id), gosx.Attr("aria-label", label+" sound")), gosx.Fragment(options...)),
		gosx.Fragment(panes...),
		gosx.El("p", gosx.Attrs(gosx.Attr("class", "design-off")), gosx.Text("Choose a second sound to blend it with A. Both sounds follow the same notes.")))
}

func designPage(ctx *server.Context, v workspace, back, starter string) gosx.Node {
	second := ""
	if starter == "" {
		starter, second = "felt-tines", "wire-harp"
	}
	if _, ok := instrument.FindPatch(starter); !ok {
		starter = "warm-pad"
	}
	form := gosx.El("form", gosx.Attrs(gosx.Attr("class", "design-form"), gosx.Attr("method", "post"), gosx.Attr("action", instrumentBuilderPath), gosx.BoolAttr("data-gosx-native")),
		hidden("csrf_token", session.Token(ctx.Request)), hidden("back", back), hidden("design", "1"), hidden("revision", v.Revision), hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation),
		designPart("a", starter), designPart("b", second),
		gosx.El("section", gosx.Attrs(gosx.Attr("class", "design-master")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "design-touch")),
				gosx.El("h2", gosx.Text("Touch response")),
				gosx.El("p", gosx.Text("Set how much of B you hear as you play harder.")),
				gosx.El("canvas", gosx.Attrs(gosx.Attr("width", "640"), gosx.Attr("height", "160"), gosx.Attr("aria-label", "Layer balance from soft to hard notes"))),
				designSlider("soft", "Soft", "10", "%", "0", "100", "1", "Layer B on soft notes"),
				designSlider("hard", "Hard", "80", "%", "0", "100", "1", "Layer B on hard notes"),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "design-presets")), designMix("Even", "50,50"), designMix("Rise", "0,100"), designMix("Fall", "100,0"))),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "design-preview")),
				gosx.El("h2", gosx.Text("Preview")),
				gosx.El("select", gosx.Attrs(gosx.Attr("name", "phrase"), gosx.Attr("aria-label", "Preview phrase")),
					gosx.El("option", gosx.Attrs(gosx.Attr("value", "velocity")), gosx.Text("Soft to hard · octaves")),
					gosx.El("option", gosx.Attrs(gosx.Attr("value", "sustain")), gosx.Text("Held note · release"))),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.BoolAttr("data-render-design"), gosx.BoolAttr("disabled")), gosx.Text("Render preview")),
				gosx.El("audio", gosx.Attrs(gosx.BoolAttr("controls"), gosx.BoolAttr("hidden"), gosx.Attr("aria-label", "Play this design"))),
				gosx.El("p", gosx.Attrs(gosx.Attr("role", "status")), gosx.Text("Preview leaves the song unchanged.")))),
		gosx.El("footer",
			field("Instrument name", textInput("instrument", availableInstrumentName(v.Project, "my-sound"))),
			field("Track name", textInput("track", availableInstrumentTrack(v.Project, "my-sound"))),
			submit("intent", "graph", "Edit graph"), submit("intent", "add", "Add to song")))
	mount := meterEngine(ctx, engine.Config{Name: "CicadaSoundDesign", Kind: engine.KindSurface, MountID: "cicada-design", Runtime: engine.RuntimeGoWASM, RequiredCapabilities: []engine.Capability{engine.CapWASM, engine.CapFetch}}, form)
	return studioToolPage("Sound designer", back, mount)
}

func designMix(label, value string) gosx.Node {
	return gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-design-mix", value)), gosx.Text(label))
}

func designIntent(values map[string]string) (*edit.AddPreset, error) {
	in := &edit.AddPreset{Preset: values["a"], Instrument: strings.TrimSpace(values["instrument"]), Track: strings.TrimSpace(values["track"]), Params: make(map[string]float64)}
	if values["b"] != "" {
		soft, err := finiteNumber(values, "soft")
		if err != nil {
			return nil, err
		}
		hard, err := finiteNumber(values, "hard")
		if err != nil {
			return nil, err
		}
		soft, hard = soft/100, hard/100
		in.Layer = &edit.PresetLayer{Preset: values["b"], Params: make(map[string]float64), Soft: &soft, Hard: &hard}
	}
	for k := range values {
		part, key, ok := strings.Cut(k, ".")
		if !ok || part != "a" && part != "b" {
			continue
		}
		n, err := finiteNumber(values, k)
		if err != nil {
			return nil, err
		}
		lo, hi, _ := designRange(key)
		minimum, _ := strconv.ParseFloat(lo, 64)
		maximum, _ := strconv.ParseFloat(hi, 64)
		if n < minimum || n > maximum {
			return nil, fmt.Errorf("choose %s between %s and %s", key, lo, hi)
		}
		if part == "a" {
			in.Params[key] = n
		} else if in.Layer != nil {
			in.Layer.Params[key] = n
		}
	}
	return in, nil
}

func (s *studioApp) designPreview(ctx *action.Context) error {
	if err := actionValues(ctx); err != nil {
		return err
	}
	f := ctx.FormData
	in, err := designIntent(f)
	if err != nil {
		return action.Validation(err.Error(), nil, nil)
	}
	in.Instrument = "preview_sound"
	source, err := in.Declaration()
	if err != nil {
		return action.Validation(err.Error(), nil, nil)
	}
	if f["phrase"] != "velocity" && f["phrase"] != "sustain" {
		return action.Validation("Choose a preview phrase.", nil, nil)
	}
	data, _ := json.Marshal(instrumentDraft{Declaration: source, Phrase: f["phrase"]})
	id, err := s.storeDraft(string(data), f["revision"], workspaceOwner(ctx.Request), "instrument-preview")
	if err != nil {
		return action.Error(http.StatusServiceUnavailable, err.Error())
	}
	reply, _ := json.Marshal(map[string]string{"id": id})
	ctx.SetResult(action.Result{OK: true, Data: reply})
	return nil
}
