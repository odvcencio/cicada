package main

import (
	"context"
	_ "embed"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/gosx"
)

const visualGraphRerender = "/__visual-sampler/rerender-graph"
const visualGraphExtend = "/__visual-sampler/extend-graph"

//go:embed assets/graph-pack-builder.js
var graphPackBuilderScript string

//go:embed assets/visual-graph-recordings.js
var graphRecordingsScript string

type graphPackForm struct {
	name, keyLow, keyHigh, keyStep, velocities, hold, release string
}

func graphPackSettings(r *http.Request, name string) graphPackForm {
	if r.PostForm.Has("pack_name") {
		return graphPackForm{r.PostFormValue("pack_name"), r.PostFormValue("key_low"), r.PostFormValue("key_high"),
			r.PostFormValue("key_step"), r.PostFormValue("velocities"), r.PostFormValue("hold_ms"), r.PostFormValue("release_ms")}
	}
	return graphPackForm{name, "48", "84", "6", "32, 80, 112", "900", "500"}
}

func (f graphPackForm) settings(declaration string) (instrumentpack.GraphRecipe, error) {
	recipe := instrumentpack.GraphRecipe{Version: 1, Declaration: strings.ReplaceAll(declaration, "\r\n", "\n")}
	for _, field := range []struct {
		value string
		out   *int
	}{{f.keyLow, &recipe.KeyLow}, {f.keyHigh, &recipe.KeyHigh}, {f.keyStep, &recipe.KeyStep}, {f.hold, &recipe.HoldMS}, {f.release, &recipe.ReleaseMS}} {
		n, err := strconv.Atoi(field.value)
		if err != nil {
			return recipe, fmt.Errorf("choose whole numbers for the MIDI range, root spacing, hold, and release")
		}
		*field.out = n
	}
	for _, value := range strings.Split(f.velocities, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil {
			return recipe, fmt.Errorf("enter one to eight MIDI velocities separated by commas")
		}
		recipe.Velocities = append(recipe.Velocities, n)
	}
	return recipe, recipe.Validate()
}

func (s *studioApp) buildGraphSoundpack(ctx context.Context, f graphPackForm, declaration string, v workspace, owner string) (string, error) {
	name := strings.TrimSpace(f.name)
	if !recording.ValidName(name) {
		return "", fmt.Errorf("use a lowercase soundpack name with letters, digits or underscores")
	}
	recipe, err := f.settings(declaration)
	if err != nil {
		return "", err
	}
	var rendered struct{ Source string }
	input := struct {
		Version int                        `json:"version"`
		Name    string                     `json:"name"`
		Recipe  instrumentpack.GraphRecipe `json:"recipe"`
	}{1, name, recipe}
	if err := s.backend.call(ctx, http.MethodPost, "/api/instrument-draft/soundpack", input, &rendered); err != nil {
		return "", err
	}
	return s.storeDraft(rendered.Source, v.Revision, owner, "generated-pack")
}

func (f graphPackForm) controls(open bool) gosx.Node {
	return gosx.El("details", gosx.Attrs(gosx.Attr("open", open), gosx.BoolAttr("data-graph-pack-builder"),
		gosx.Attr("data-max-recordings", instrumentpack.GraphRenderSlots), gosx.Attr("data-max-pcm", instrumentpack.MaxPCMBytes)),
		gosx.El("summary", gosx.Text("Generate soundpack")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "graph-pack-settings")),
			field("Soundpack name", textInput("pack_name", f.name)),
			field("Recorded velocities", textInput("velocities", f.velocities)),
			field("Lowest MIDI key", numberInput("key_low", f.keyLow, "0", "127")),
			field("Highest MIDI key", numberInput("key_high", f.keyHigh, "0", "127")),
			field("Root spacing · semitones", numberInput("key_step", f.keyStep, "1", "127")),
			field("Hold · ms", numberInput("hold_ms", f.hold, "20", "3500")),
			field("Release capture · ms", numberInput("release_ms", f.release, "0", "2500"))),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "actions")), submit("intent", "pack", "Render soundpack"),
			gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted"), gosx.Attr("role", "status"), gosx.BoolAttr("data-graph-pack-estimate")))))
}

func visualGraphEditor(view string) gosx.Node {
	button := func(action, label string, hidden bool) gosx.Node {
		return gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-visual-action", action), gosx.Attr("hidden", hidden)), gosx.Text(label))
	}
	extensionField := func(key, label, kind string) gosx.Node {
		return field(label, gosx.El("input", gosx.Attrs(gosx.Attr("type", kind), gosx.Attr("aria-label", label),
			gosx.Attr("data-graph-expansion-field", key), gosx.Attr("inputmode", "numeric"))))
	}
	expansion := gosx.El("details", gosx.Attrs(gosx.Attr("class", "visual-graph-expansion")),
		gosx.El("summary", gosx.Text("Extend soundpack")),
		gosx.El("fieldset", gosx.Attrs(gosx.BoolAttr("data-graph-expansion-inputs"), gosx.Attr("aria-label", "Expand recording coverage")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "visual-graph-range")),
				extensionField("key_low", "Extend down to MIDI key", "number"), extensionField("key_high", "Extend up to MIDI key", "number")),
			extensionField("velocities", "Add recorded velocities", "text")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "visual-buttons")), button("plan-expansion", "Preview expansion", false)),
		gosx.El("div", gosx.Attrs(gosx.BoolAttr("data-graph-expansion-preview"), gosx.BoolAttr("hidden")),
			gosx.El("p", gosx.Attrs(gosx.Attr("role", "status"), gosx.BoolAttr("data-graph-expansion-count"))),
			gosx.El("ul", gosx.Attrs(gosx.BoolAttr("data-graph-expansion-changes"), gosx.Attr("aria-label", "Proposed mapping changes"), gosx.Attr("tabindex", "0"))),
			button("render-expansion", "Render new recordings", false)),
		button("audition-expansion", "Audition an added layer", true))
	return gosx.El("section", gosx.Attrs(gosx.Attr("class", "visual-graph"), gosx.BoolAttr("data-visual-graph"), gosx.Attr("hidden", view != "graph")),
		gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted"), gosx.BoolAttr("data-visual-recipe"))),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "visual-graph-columns")),
			gosx.El("div", nil, field("Instrument graph", gosx.El("textarea", gosx.Attrs(gosx.Attr("rows", 14), gosx.Attr("aria-label", "Instrument graph"), gosx.Attr("spellcheck", "false"), gosx.Attr("autocapitalize", "off"), gosx.BoolAttr("data-visual-declaration")))),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "visual-buttons")), button("rerender", "Rerender audio", false),
					button("reset-graph", "Reset graph edits", true), button("restore-render", "Restore prior render", true),
					button("audition-rerender", "Audition rerendered recording", true))),
			expansion),
		visualGraphRecordings(),
		button("cancel-render", "Cancel render", true),
		gosx.El("p", gosx.Attrs(gosx.Attr("role", "status"), gosx.BoolAttr("data-visual-graph-status"))))
}

func visualGraphRecordings() gosx.Node {
	pick := func(key, label string) gosx.Node {
		return gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-recording-pick", key)), gosx.Text(label))
	}
	return gosx.El("details", gosx.Attrs(gosx.Attr("class", "visual-graph-recordings"), gosx.BoolAttr("data-graph-recordings")),
		gosx.El("summary", nil, gosx.Text("Recordings to rerender"),
			gosx.El("span", gosx.Attrs(gosx.Attr("class", "muted"), gosx.BoolAttr("data-recording-count")))),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "visual-buttons")), pick("all", "Select all recordings"), pick("clear", "Clear recording selection")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "visual-recording-scroll"), gosx.Attr("tabindex", "0"), gosx.Attr("role", "region"), gosx.Attr("aria-label", "Recording selection by root and velocity")),
			gosx.El("table", gosx.Attrs(gosx.BoolAttr("data-graph-recording-grid")), gosx.El("thead", nil), gosx.El("tbody", nil))),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "visual-recording-revisions"), gosx.BoolAttr("data-recording-revisions"), gosx.BoolAttr("hidden")),
			field("View earlier graph", gosx.El("select", gosx.Attrs(gosx.Attr("aria-label", "View earlier graph"), gosx.BoolAttr("data-recording-revision")))),
			gosx.El("textarea", gosx.Attrs(gosx.Attr("aria-label", "Earlier graph source"), gosx.Attr("rows", 7), gosx.BoolAttr("readonly"), gosx.BoolAttr("hidden"), gosx.BoolAttr("data-recording-source")))))
}
