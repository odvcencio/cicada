package main

import (
	"fmt"
	"net/http"
	"strings"

	"m31labs.dev/cicada/workstation/ui"
	gosx "m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
)

type createStarterCard struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Genre       string   `json:"genre"`
	BPM         int      `json:"bpm"`
	Key         string   `json:"key"`
	Description string   `json:"description"`
	Tracks      []string `json:"tracks"`
}

func (s *studioApp) createStarters(ctx *server.Context) []createStarterCard {
	if s.backend == nil {
		return nil
	}
	s.startersMu.Lock()
	cached := s.startersCache
	s.startersMu.Unlock()
	if len(cached) > 0 {
		return cached
	}
	var payload struct {
		Starters []createStarterCard `json:"starters"`
	}
	if err := s.backend.call(ctx.Request.Context(), http.MethodGet, "/api/create/starters", nil, &payload); err != nil {
		return nil
	}
	if len(payload.Starters) > 0 {
		s.startersMu.Lock()
		s.startersCache = payload.Starters
		s.startersMu.Unlock()
	}
	return payload.Starters
}

var createNoteNames = []string{"C", "C#", "D", "Eb", "E", "F", "F#", "G", "Ab", "A", "Bb", "B"}

func (s *studioApp) createView(ctx *server.Context, v workspace, csrf string) gosx.Node {
	returnTo := shellLink(ctx.Request.URL.Query(), "tab", "create")
	starters := s.createStarters(ctx)

	starterNodes := make([]gosx.Node, 0, len(starters))
	for _, st := range starters {
		starterNodes = append(starterNodes,
			gosx.El("article", gosx.Attrs(gosx.Attr("class", "create-starter"), gosx.Attr("data-create-starter", st.ID)),
				gosx.El("strong", gosx.Text(st.Title)),
				gosx.El("span", gosx.Attrs(gosx.Attr("class", "create-starter__meta")), gosx.Text(fmt.Sprintf("%s · %d BPM · %s", st.Genre, st.BPM, st.Key))),
				gosx.El("p", gosx.Text(st.Description)),
				ui.ActionForm(ui.ActionFormProps{
					ID:       "create-starter-" + st.ID,
					Action:   "/__actions/create-starter",
					CSRF:     csrf,
					Revision: v.Revision,
					ReturnTo: returnTo,
				},
					ui.HiddenField(ui.HiddenFieldProps{Name: "source_revision", Value: v.SourceRevision}),
					ui.HiddenField(ui.HiddenFieldProps{Name: "generation", Value: v.Generation}),
					ui.HiddenField(ui.HiddenFieldProps{Name: "id", Value: st.ID}),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit")), gosx.Text("Load Vibe")),
				),
			),
		)
	}
	if len(starterNodes) == 0 {
		starterNodes = append(starterNodes, gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Starter templates load when connected to the Studio audio service.")))
	}

	startersCard := gosx.El("section", gosx.Attrs(gosx.Attr("class", "create-card"), gosx.Attr("data-create-section", "starters")),
		gosx.El("h3", gosx.Text("1. Start From a Vibe")),
		gosx.El("p", gosx.Text("Pick a full, limiter-safe song template. Everything can be undone in one step.")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "create-starters")), gosx.Fragment(starterNodes...)),
	)

	var notesPatterns []string
	var trackNames []string
	songKey := "A minor"
	if v.Project != nil {
		if scale := strings.TrimSpace(v.Project.Key.Scale); scale != "" {
			songKey = fmt.Sprintf("%s %s", createNoteNames[int(v.Project.Key.Root)%len(createNoteNames)], scale)
		}
		for _, p := range v.Project.Patterns {
			if p.Kind == "notes" && p.Performance == nil {
				notesPatterns = append(notesPatterns, p.ID)
			}
		}
		for _, tr := range v.Project.Tracks {
			trackNames = append(trackNames, tr.ID)
		}
	}

	firstTrack := ""
	if len(trackNames) > 0 {
		firstTrack = trackNames[0]
	}
	firstPattern := ""
	if len(notesPatterns) > 0 {
		firstPattern = notesPatterns[0]
	}
	chips := []string{"Make bass brighter", "Dreamy chords", "Fix my mix", "Load lo-fi vibe", "Load UK garage", "Load liquid jungle", "Load neo-soul", "Load midnight trap"}
	chipNodes := make([]gosx.Node, len(chips))
	for i, chip := range chips {
		chipNodes[i] = gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("name", "prompt"), gosx.Attr("value", chip)), gosx.Text(chip))
	}
	coProducerCard := gosx.El("section", gosx.Attrs(gosx.Attr("class", "create-card"), gosx.Attr("data-create-section", "coproducer")),
		gosx.El("h3", gosx.Text("Co-Producer")),
		gosx.El("p", gosx.Text("Describe the musical change you want in plain English. Every edit keeps one-step Undo.")),
		ui.ActionForm(ui.ActionFormProps{
			ID:       "create-prompt-form",
			Action:   "/__actions/create-prompt",
			CSRF:     csrf,
			Revision: v.Revision,
			ReturnTo: returnTo,
		},
			ui.HiddenField(ui.HiddenFieldProps{Name: "source_revision", Value: v.SourceRevision}),
			ui.HiddenField(ui.HiddenFieldProps{Name: "generation", Value: v.Generation}),
			ui.HiddenField(ui.HiddenFieldProps{Name: "track", Value: firstTrack}),
			ui.HiddenField(ui.HiddenFieldProps{Name: "pattern", Value: firstPattern}),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "create-prompt-row")),
				gosx.El("input", gosx.Attrs(
					gosx.Attr("type", "text"),
					gosx.Attr("name", "prompt"),
					gosx.Attr("placeholder", `Try "make bass brighter", "dreamy chords", "load lo-fi vibe", or "fix my mix"`),
					gosx.Attr("autocomplete", "off"),
					gosx.Attr("aria-label", "Co-Producer request"),
				)),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit")), gosx.Text("Ask Co-Producer")),
			),
		),
		ui.ActionForm(ui.ActionFormProps{
			ID:       "create-prompt-chips",
			Action:   "/__actions/create-prompt",
			CSRF:     csrf,
			Revision: v.Revision,
			ReturnTo: returnTo,
		},
			ui.HiddenField(ui.HiddenFieldProps{Name: "source_revision", Value: v.SourceRevision}),
			ui.HiddenField(ui.HiddenFieldProps{Name: "generation", Value: v.Generation}),
			ui.HiddenField(ui.HiddenFieldProps{Name: "track", Value: firstTrack}),
			ui.HiddenField(ui.HiddenFieldProps{Name: "pattern", Value: firstPattern}),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "create-chips")), gosx.Fragment(chipNodes...)),
		),
	)

	var progressionBody gosx.Node
	if len(notesPatterns) > 0 {
		patternOpts := make([]gosx.Node, len(notesPatterns))
		for i, pat := range notesPatterns {
			if i == 0 {
				patternOpts[i] = gosx.El("option", gosx.Attrs(gosx.Attr("value", pat), gosx.BoolAttr("selected")), gosx.Text(pat))
			} else {
				patternOpts[i] = gosx.El("option", gosx.Attrs(gosx.Attr("value", pat)), gosx.Text(pat))
			}
		}
		presets := []struct{ id, label string }{
			{"dreamy", "Dreamy (i-VI-III-VII)"},
			{"driving", "Driving (i-VII-VI-VII)"},
			{"lift", "Lift (iv-VI-i-v)"},
			{"tension", "Tension (i-iv-v-ii)"},
		}
		presetButtons := make([]gosx.Node, len(presets))
		for i, p := range presets {
			presetButtons[i] = gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("name", "preset"), gosx.Attr("value", p.id)), gosx.Text(p.label))
		}
		progressionBody = ui.ActionForm(ui.ActionFormProps{
			ID:       "create-progression-form",
			Action:   "/__actions/create-progression",
			CSRF:     csrf,
			Revision: v.Revision,
			ReturnTo: returnTo,
		},
			ui.HiddenField(ui.HiddenFieldProps{Name: "source_revision", Value: v.SourceRevision}),
			ui.HiddenField(ui.HiddenFieldProps{Name: "generation", Value: v.Generation}),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "create-controls-row")),
				gosx.El("label", gosx.Attrs(gosx.Attr("class", "field")),
					gosx.El("span", gosx.Text("Pattern")),
					gosx.El("select", gosx.Attrs(gosx.Attr("name", "pattern")), gosx.Fragment(patternOpts...)),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "create-pairs")), gosx.Fragment(presetButtons...)),
			),
		)
	} else {
		progressionBody = gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Load a vibe or add a notes pattern to build scale-locked chords."))
	}
	progressionCard := gosx.El("section", gosx.Attrs(gosx.Attr("class", "create-card"), gosx.Attr("data-create-section", "progression")),
		gosx.El("h3", gosx.Text("2. Scale-Locked Chords")),
		gosx.El("p", gosx.Text(fmt.Sprintf("Locked to song key (%s). One click fills four bars with musically safe voicings.", songKey))),
		progressionBody,
	)

	var shapeBody gosx.Node
	if len(trackNames) > 0 {
		trackOpts := make([]gosx.Node, len(trackNames))
		for i, tr := range trackNames {
			if i == 0 {
				trackOpts[i] = gosx.El("option", gosx.Attrs(gosx.Attr("value", tr), gosx.BoolAttr("selected")), gosx.Text(tr))
			} else {
				trackOpts[i] = gosx.El("option", gosx.Attrs(gosx.Attr("value", tr)), gosx.Text(tr))
			}
		}
		pairs := [][2]string{
			{"brighter", "darker"},
			{"punchier", "softer"},
			{"longer", "tighter"},
			{"louder", "quieter"},
		}
		pairNodes := make([]gosx.Node, len(pairs))
		for i, pair := range pairs {
			pairNodes[i] = gosx.El("span", gosx.Attrs(gosx.Attr("class", "create-pair")),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("name", "direction"), gosx.Attr("value", pair[0])), gosx.Text(strings.ToUpper(pair[0][:1])+pair[0][1:])),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("name", "direction"), gosx.Attr("value", pair[1])), gosx.Text(strings.ToUpper(pair[1][:1])+pair[1][1:])),
			)
		}
		shapeBody = ui.ActionForm(ui.ActionFormProps{
			ID:       "create-shape-form",
			Action:   "/__actions/create-shape",
			CSRF:     csrf,
			Revision: v.Revision,
			ReturnTo: returnTo,
		},
			ui.HiddenField(ui.HiddenFieldProps{Name: "source_revision", Value: v.SourceRevision}),
			ui.HiddenField(ui.HiddenFieldProps{Name: "generation", Value: v.Generation}),
			ui.HiddenField(ui.HiddenFieldProps{Name: "strength", Value: "medium"}),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "create-controls-row")),
				gosx.El("label", gosx.Attrs(gosx.Attr("class", "field")),
					gosx.El("span", gosx.Text("Track")),
					gosx.El("select", gosx.Attrs(gosx.Attr("name", "track")), gosx.Fragment(trackOpts...)),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "create-pairs")), gosx.Fragment(pairNodes...)),
			),
		)
	} else {
		shapeBody = gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Load a valid score with tracks to shape tone, dynamics, and level."))
	}
	shapeCard := gosx.El("section", gosx.Attrs(gosx.Attr("class", "create-card"), gosx.Attr("data-create-section", "shape")),
		gosx.El("h3", gosx.Text("3. Shape Your Sound")),
		gosx.El("p", gosx.Text("Plain-English macro adjustments mapped to the best controls on each instrument.")),
		shapeBody,
	)

	polishCard := gosx.El("section", gosx.Attrs(gosx.Attr("class", "create-card"), gosx.Attr("data-create-section", "polish")),
		gosx.El("h3", gosx.Text("4. Fix My Mix")),
		gosx.El("p", gosx.Text("Measures register masking and headroom, cleans sub-mud, adds master soft-clip, bus glue, and a -1 dBTP limiter in one Undo step.")),
		ui.ActionForm(ui.ActionFormProps{
			ID:       "create-polish-form",
			Action:   "/__actions/create-polish",
			CSRF:     csrf,
			Revision: v.Revision,
			ReturnTo: returnTo,
		},
			ui.HiddenField(ui.HiddenFieldProps{Name: "source_revision", Value: v.SourceRevision}),
			ui.HiddenField(ui.HiddenFieldProps{Name: "generation", Value: v.Generation}),
			gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit")), gosx.Text("Fix My Mix")),
		),
	)

	return ui.Panel(ui.PanelProps{
		ID:          "create-mode",
		Title:       "Create",
		Description: "Vibe starters, scale-locked chords, plain-English sound shaping, and mix polish",
	}, gosx.El("div", gosx.Attrs(gosx.Attr("class", "create-sections")),
		coProducerCard,
		startersCard,
		progressionCard,
		shapeCard,
		polishCard,
	))
}
