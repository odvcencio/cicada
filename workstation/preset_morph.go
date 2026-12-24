package main

import (
	"fmt"
	"strconv"
	"strings"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
)

func morphPayload(f map[string]string) (any, error) {
	pos, err := strconv.ParseFloat(f["position"], 64)
	if err != nil {
		return nil, fmt.Errorf("choose a starting position between 0 and 1")
	}
	ms, err := strconv.ParseFloat(f["smooth_ms"], 64)
	if err != nil {
		return nil, fmt.Errorf("choose a smoothing time in milliseconds")
	}
	act := "new_macro"
	if f["track"] != "" {
		act = "morph"
	}
	return map[string]any{"action": act, "revision": f["revision"], "track": f["track"], "macro": strings.TrimSpace(f["macro"]), "position": pos, "smooth_ms": ms, "preset_a": f["preset_a"], "preset_b": f["preset_b"]}, nil
}

func (s *studioApp) morphControls(v workspace, csrf string) gosx.Node {
	if v.Project == nil || v.Project.Edition != 2 {
		return gosx.Fragment()
	}
	// A morph needs two declarations. Avoid parsing a whole valid score
	// again just to offer an unassigned macro when a pair is impossible.
	var pairs []project.PresetPairing
	if !v.Valid || strings.Count(v.Source, "preset") >= 2 {
		score, _ := notation.ParseEdition([]byte(v.Source), v.Project.Edition)
		if score == nil {
			return gosx.Fragment()
		}
		pairs = project.PresetPairings(v.Project, score)
	}
	knob := func(name, label string, inputs ...gosx.Node) gosx.Node {
		fields := []gosx.Node{hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation)}
		fields = append(fields, inputs...)
		return s.form(v, csrf, "live", "preset-morph", append(fields,
			field("Macro name", textInput("macro", name)),
			field("Start · 0 to 1", numberInput("position", "0", "0", "1")),
			field("Smooth · ms", numberInput("smooth_ms", "120", "0", "10000")),
			submit("create", "macro", label))...)
	}
	content := []gosx.Node{gosx.El("summary", gosx.Text("Preset morph & macro setup"))}
	if len(pairs) == 0 {
		content = append(content, gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Define two presets for the same track instrument in this score to morph between them.")))
	} else {
		content = append(content, gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("A is 0 and B is 1. Only differing continuous controls set in both presets move. Switches and existing mappings stay in place.")))
	}
	for _, row := range pairs {
		content = append(content, knob(row.Track+"-morph", "Create morph for "+row.Track, hidden("track", row.Track), field(row.Track+" · A", selectInput("preset_a", row.Names[0], row.Names)), field("B", selectInput("preset_b", row.Names[1], row.Names))))
	}
	content = append(content, knob("motion", "Add unassigned macro"))
	return gosx.El("details", gosx.Attrs(gosx.Attr("class", "macro-setup editor-fields")), gosx.Fragment(content...))
}
