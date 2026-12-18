package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"m31labs.dev/cicada/instrument"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/workstation/ui"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/engine"
	"m31labs.dev/gosx/server"
)

func (s *studioApp) instruments(ctx *server.Context, v workspace, csrf string) gosx.Node {
	if v.Project == nil {
		return failure(fmt.Errorf("save a valid score to open instruments"))
	}
	p := v.Project
	var library, details []gosx.Node
	for i, patch := range instrument.Patches() {
		instrumentName := availableInstrumentName(p, patch.ID)
		trackName := availableInstrumentTrack(p, patch.ID)
		voices := patch.Family + " · 8 voices"
		if patch.Mode == "mono" {
			voices = patch.Family + " · mono"
		}
		form := s.form(v, csrf, "instruments", "instrument", hidden("action", "add-preset"), hidden("pattern", patch.ID), field("Instrument name", textInput("newName", instrumentName)), field("New track name", textInput("track", trackName)), submit("", "", "Add instrument and track"))
		listen := gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-sound-preview", patch.ID), gosx.Attr("data-sound-name", patch.Name), gosx.Attr("aria-label", "Audition "+patch.Name), gosx.Attr("aria-pressed", "false"), gosx.BoolAttr("disabled")), gosx.Text("Audition"))
		library = append(library, gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "instrument-patch"), gosx.Attr("data-instrument-patch", patch.ID), gosx.Attr("aria-controls", "sound-detail-"+patch.ID), gosx.Attr("data-sound-family", patch.Family), gosx.Attr("data-sound-search-text", patch.Name+" "+patch.Description+" "+voices+" "+patch.ID), gosx.Attr("aria-pressed", strconv.FormatBool(i == 0))),
			gosx.El("span", gosx.Attrs(gosx.Attr("class", "instrument-patch-tile"), gosx.Attr("aria-hidden", "true")), gosx.Text(string([]rune(patch.Name)[0]))),
			gosx.El("span", gosx.Attrs(gosx.Attr("class", "instrument-patch-label")), gosx.El("strong", gosx.Text(patch.Name)), gosx.El("small", gosx.Text(voices)))))
		attrs := []any{gosx.Attr("id", "sound-detail-"+patch.ID), gosx.Attr("data-sound-detail", patch.ID)}
		if i != 0 {
			attrs = append(attrs, gosx.BoolAttr("hidden"))
		}
		var design gosx.Node = gosx.Fragment()
		if p.Edition >= 2 {
			design = designLink(ctx.Request, patch.ID, "Shape & layer")
		}
		details = append(details, gosx.El("div", gosx.Attrs(attrs...), gosx.El("strong", gosx.Text(patch.Name)), gosx.El("p", gosx.Text(patch.Description)), listen, design, gosx.El("details", gosx.El("summary", gosx.Text("Add")), form, gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Adding an instrument and track is one Undo step. Use Create pattern on its card to start writing notes, or assign an existing notes pattern in the pattern editor.")))))
	}
	var tracks []gosx.Node
	for _, track := range p.Tracks {
		var definition *project.Instrument
		for i := range p.Instruments {
			if p.Instruments[i].ID == track.Kind {
				definition = &p.Instruments[i]
				break
			}
		}
		if definition == nil {
			for _, sampler := range p.Samplers {
				if sampler.Name == track.Kind {
					label := "Sampled"
					if strings.HasSuffix(sampler.Name, "_model") {
						label = "Model approximation"
					}
					tracks = append(tracks, gosx.El("section", gosx.Attrs(gosx.Attr("class", "strip"), gosx.Attr("data-instrument-track", track.ID)), gosx.El("h3", gosx.Text(track.ID)), gosx.El("p", gosx.Text(label+" · "+sampler.Name))))
				}
			}
			continue
		}
		mode := "Monophonic"
		if definition.Mode == "poly" {
			mode = "8-note polyphony"
		}
		parameters := s.instrumentTrackParameters(v, csrf, track, definition)
		tracks = append(tracks, gosx.El("section", gosx.Attrs(gosx.Attr("class", "strip"), gosx.Attr("data-instrument-track", track.ID), gosx.Attr("data-gosx-key", "instrument-"+track.ID)), gosx.El("h3", gosx.Text(track.ID)), gosx.El("p", gosx.Text(definition.ID+" · "+mode)), s.patternCreation(ctx, v, csrf, track.ID), gosx.Fragment(parameters...)))
	}
	if len(tracks) == 0 {
		tracks = append(tracks, gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Add a patch to create your first programmable instrument track.")))
	}
	props, _ := json.Marshal(map[string]any{"csrf": csrf, "tempo": p.TempoMilli, "root": p.Key.Root, "scale": p.Key.Scale})
	var families []gosx.Node
	seen := map[string]bool{}
	families = append(families, gosx.El("option", gosx.Attrs(gosx.Attr("value", "")), gosx.Text("All sounds")))
	for _, patch := range instrument.Patches() {
		if !seen[patch.Family] {
			seen[patch.Family] = true
			families = append(families, gosx.El("option", gosx.Attrs(gosx.Attr("value", patch.Family)), gosx.Text(patch.Family)))
		}
	}
	var designer gosx.Node = gosx.Fragment()
	if p.Edition >= 2 {
		designer = gosx.Fragment(designLink(ctx.Request, "", "Sound designer"), productionLink(ctx.Request), foleyLink(ctx.Request), ensembleLink(ctx.Request, ""))
	}
	sounds := meterEngine(ctx, engine.Config{Name: "CicadaSounds", Kind: engine.KindSurface, MountID: "cicada-sounds", Runtime: engine.RuntimeGoWASM, Props: props, Capabilities: []engine.Capability{engine.CapFetch, engine.CapKeyboard}, RequiredCapabilities: []engine.Capability{engine.CapWASM, engine.CapFetch}},
		gosx.Fragment(
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "sound-tools")), designer, gosx.El("span", gosx.Attrs(gosx.BoolAttr("data-sound-count"), gosx.Attr("aria-live", "polite")), gosx.Text(strconv.Itoa(len(instrument.Patches()))+" sounds"))),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "sound-filters")),
				gosx.El("select", gosx.Attrs(gosx.BoolAttr("data-sound-filter"), gosx.BoolAttr("data-studio-view-control"), gosx.Attr("aria-label", "Sound family")), gosx.Fragment(families...)),
				gosx.El("input", gosx.Attrs(gosx.Attr("type", "search"), gosx.Attr("placeholder", "Search sounds"), gosx.Attr("aria-label", "Search sounds"), gosx.Attr("data-studio-view-control", ""), gosx.Attr("data-sound-search", "")))),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "instrument-patches"), gosx.Attr("role", "group"), gosx.Attr("aria-label", "Sounds")), gosx.Fragment(library...)),
			gosx.El("p", gosx.Attrs(gosx.Attr("data-sound-empty", ""), gosx.Attr("role", "status"), gosx.Attr("aria-live", "polite"), gosx.BoolAttr("hidden")), gosx.Text("No sounds match")),
			gosx.El("section", gosx.Attrs(gosx.Attr("class", "selected-sound")), gosx.El("h3", gosx.Text("Selected sound")), gosx.Fragment(details...),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-sound-stop", ""), gosx.BoolAttr("disabled")), gosx.Text("Stop preview")),
				gosx.El("p", gosx.Attrs(gosx.Attr("data-sound-status", ""), gosx.Attr("role", "status"), gosx.Attr("aria-live", "polite")), gosx.Text("Preparing sound previews…")))))
	var savePreset gosx.Node
	// The standalone instrument panel has no Device dock to hold this action.
	if ctx.Request.URL.Path == "/" {
		trackIDs := make([]string, 0, len(p.Tracks))
		for _, track := range p.Tracks {
			trackIDs = append(trackIDs, track.ID)
		}
		var target gosx.Node
		if len(trackIDs) > 0 {
			target = field("Track", selectInput("track", trackIDs[0], trackIDs))
		}
		savePreset = s.trackPreset(v, csrf, "Save a track as a preset", target)
	}
	return gosx.Fragment(ui.Panel(ui.PanelProps{ID: "instrument-library", Title: "Choose a sound", Description: "Try each sound on its own in your song’s key and tempo. Then add it and make it yours."}, sounds,
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "instrument-build-link")), visualSamplerLink(p, ctx.Request.URL.RequestURI(), "")),
		s.savedSoundpacks(ctx, v, csrf),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "instrument-build-link")), instrumentBuilderLink(ctx.Request.URL.RequestURI())),
		gosx.El("details", gosx.Attrs(gosx.Attr("data-gosx-collapsible", "$layout.instrumentRecordOpen")), gosx.El("summary", gosx.Text("Record an instrument")), s.recorded(ctx, v, csrf)),
		gosx.El("details", gosx.Attrs(gosx.Attr("open", selectedSamplePack(ctx.Request).Manifest != "" || ctx.Request.URL.Query().Get("soundPacks") == "open")), gosx.El("summary", gosx.Text("Sample packs")), s.samplePackPanel(ctx, v, csrf, "instruments"))),
		gosx.El("nav", gosx.Attrs(gosx.Attr("class", "library-files"), gosx.Attr("aria-label", "Project library and MIDI files")),
			studioToolLink(ctx.Request, "/studio/libraries", "Browse project libraries"),
			studioToolLink(ctx.Request, "/studio/import-midi", "Import MIDI file")),
		gosx.El("details", gosx.Attrs(gosx.Attr("data-gosx-collapsible", "$layout.instrumentsOpen")), gosx.El("summary", gosx.Text("Project instruments")), ui.Panel(ui.PanelProps{ID: "project-instruments", Title: "Your instruments", Description: "Shape each track with the declared controls. Use default removes its override; Undo restores any setting."}, gosx.El("div", gosx.Attrs(gosx.Attr("class", "strips")), gosx.Fragment(tracks...)), gosx.El("p", gosx.El("a", gosx.Attrs(gosx.Attr("href", "/?panel=code")), gosx.Text("Edit the shared instrument graph in Score"))))),
		savePreset)
}

func (s *studioApp) trackPreset(v workspace, csrf, label string, track gosx.Node) gosx.Node {
	content := gosx.El("p", gosx.Text("Add a track first."))
	if len(v.Project.Tracks) > 0 {
		content = gosx.Fragment(gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Save the instrument settings, level and pan. Set up sends and inserts on the destination track.")),
			s.form(v, csrf, "instruments", "preset-save", hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation),
				track, field("Preset name", textInput("name", "")), submit("", "", "Save preset")))
	}
	return gosx.El("details", gosx.Attrs(gosx.Attr("data-preset-save", ""), gosx.Attr("data-gosx-collapsible", "$layout.presetSaveOpen")), gosx.El("summary", gosx.Text(label)), content)
}

func instrumentUnit(unit string) string {
	switch strings.ToLower(unit) {
	case "hz":
		return "Hz"
	case "ms":
		return "ms"
	case "db":
		return "dB"
	default:
		return ""
	}
}

func availableInstrumentName(p *project.Project, base string) string {
	for n := 1; ; n++ {
		name := base
		if n > 1 {
			name += "-" + strconv.Itoa(n)
		}
		used := false
		for _, value := range p.Instruments {
			used = used || value.ID == name
		}
		for _, value := range p.Samplers {
			used = used || value.Name == name
		}
		for _, value := range p.Kits {
			used = used || value.ID == name
		}
		if !used {
			return name
		}
	}
}

func availableInstrumentTrack(p *project.Project, base string) string {
	for n := 1; ; n++ {
		name := base
		if n > 1 {
			name += "-" + strconv.Itoa(n)
		}
		used := false
		for _, value := range p.Tracks {
			used = used || value.ID == name
		}
		if !used {
			return name
		}
	}
}

func (s *studioApp) instrumentTrackParameters(v workspace, csrf string, track project.Track, definition *project.Instrument) []gosx.Node {
	var parameters []gosx.Node
	for _, param := range definition.Params {
		value := strconv.FormatFloat(param.Default, 'f', -1, 64)
		defaultText := value + instrumentUnit(param.Unit)
		label := param.ID + " · default"
		if override, ok := track.Params[param.ID]; ok {
			label = param.ID + " · track override"
			if override.Number != nil {
				value = strconv.FormatFloat(*override.Number, 'f', -1, 64)
			} else {
				value = override.Text
			}
		}
		if unit := instrumentUnit(param.Unit); unit != "" {
			label += " (" + unit + ")"
		}
		input := gosx.El("input", gosx.Attrs(gosx.Attr("type", "number"), gosx.Attr("step", "any"), gosx.Attr("name", "value"), gosx.Attr("value", value)))
		reset := gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("name", "action"), gosx.Attr("value", "reset-parameter"), gosx.BoolAttr("formnovalidate")), gosx.Text("Use default"))
		form := s.form(v, csrf, "instruments", "instrument", hidden("track", track.ID), hidden("newName", param.ID), field(label, input), submit("action", "set-parameter", "Apply"), reset)
		parameters = append(parameters, gosx.El("div", gosx.Attrs(gosx.Attr("class", "mixer-control"), gosx.Attr("data-gosx-key", "parameter-"+param.ID)), form, gosx.El("small", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Default: "+defaultText))))
	}
	return parameters
}
