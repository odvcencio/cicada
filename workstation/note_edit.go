package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/workstation/ui"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/action"
	"m31labs.dev/gosx/command"
	"m31labs.dev/gosx/engine"
	"m31labs.dev/gosx/server"
)

// The typed notes action carries one batch note edit to the Studio service
// (/api/pattern, action "notes"), which writes it as one commit and one Undo
// step. Engines send the batch as the JSON string field "edit". The grid
// also has ordinary forms for a single onset's velocity and for quantizing.

// noteEditPayload is the "edit" field: the batch plus its version.
type noteEditPayload struct {
	V int `json:"v"`
	edit.EditNotes
}

// noteEditFromForm checks the shape of a batch before it reaches the service:
// version, a known op, at most 512 notes, and integer ranges.
func noteEditFromForm(f map[string]string) (*edit.EditNotes, error) {
	var in edit.EditNotes
	if raw := f["edit"]; raw != "" {
		var payload noteEditPayload
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&payload); err != nil {
			return nil, fmt.Errorf("the note edit is not valid: %v", err)
		}
		if payload.V != 1 {
			return nil, fmt.Errorf("unsupported note edit version %d", payload.V)
		}
		if payload.Entity != "" || payload.Shared != "" {
			return nil, fmt.Errorf("the note edit names its pattern in the pattern field")
		}
		in = payload.EditNotes
	} else {
		in.Op = f["op"]
		switch in.Op {
		case "velocity":
			var note edit.NoteRef
			if err := json.Unmarshal([]byte(f["note"]), &note); err != nil || note.Length <= 0 || note.Velocity < 1 {
				return nil, fmt.Errorf("choose a sounding note to change its velocity")
			}
			value, err := integer(f, "velocity")
			if err != nil || value < 1 || value > 127 {
				return nil, fmt.Errorf("velocity must be a whole number from 1 to 127")
			}
			in.Notes, in.Velocity = []edit.NoteRef{note}, value
		case "quantize":
			grid, err := integer(f, "grid")
			if err != nil {
				return nil, fmt.Errorf("choose a quantize grid")
			}
			in.Grid = int64(grid)
			if f["strength"] != "" {
				strength, err := integer(f, "strength")
				if err != nil || strength < 1 || strength > 100 {
					return nil, fmt.Errorf("quantize strength must be 1–100%%")
				}
				in.Strength = strength
			}
		default:
			return nil, fmt.Errorf("choose a note operation")
		}
	}
	if err := in.Validate(); err != nil {
		return nil, err
	}
	return &in, nil
}

// gridVelocityRef names an onset exactly as EditNotes sees it, before swing,
// gate or humanize. All pitches at the same grid step share one velocity.
func gridVelocityRef(p project.Pattern, index int) (edit.NoteRef, bool) {
	if index < 0 || index >= len(p.Data) {
		return edit.NoteRef{}, false
	}
	pitches := stepPitches(p.Data[index])
	if len(pitches) == 0 {
		return edit.NoteRef{}, false
	}
	end := index + 1
	for end < len(p.Data) && p.Data[end] != nil && p.Data[end].Tie {
		end++
	}
	ticks := patternStepTicks(p)
	return edit.NoteRef{At: int64(index) * ticks, Pitch: pitches[0], Length: int64(end-index) * ticks, Velocity: int(p.Data[index].Velocity)}, true
}

func gridVelocityForm(form func(string, ...gosx.Node) gosx.Node, pattern string, step int, ref edit.NoteRef, controls ...gosx.Node) gosx.Node {
	data, _ := json.Marshal(ref)
	fields := []gosx.Node{hidden("op", "velocity"), hidden("pattern", pattern), hidden("step", strconv.Itoa(step)), hidden("note", string(data))}
	return form("notes", append(fields, controls...)...)
}

func gridVelocityLane(p project.Pattern, selected int, gridLines []string, form func(string, ...gosx.Node) gosx.Node, stepURL func(int) string) gosx.Node {
	cells := []gosx.Node{gosx.El("span", gosx.Attrs(gosx.Attr("class", "roll-label")), gosx.Text("Velocity"))}
	for i := range gridLines {
		ref, ok := gridVelocityRef(p, i)
		attrs := gosx.Attrs(gosx.Attr("class", "velocity-cell"), gosx.Attr("data-gosx-key", fmt.Sprintf("velocity-%d", i+1)))
		if gridLines[i] != "" {
			attrs = append(attrs, gosx.Attr("data-grid-line", gridLines[i]))
		}
		if !ok {
			cells = append(cells, gosx.El("div", attrs))
			continue
		}
		label := fmt.Sprintf("%s step %d velocity", p.ID, i+1)
		value := strconv.Itoa(ref.Velocity)
		rawNote, _ := json.Marshal(ref)
		attrs = append(attrs, gosx.Attr("style", "--velocity:"+value), gosx.Attr("data-value", value),
			gosx.Attr("data-selected", i+1 == selected), gosx.Attr("data-velocity-note", string(rawNote)))
		link := gosx.El("a", gosx.Attrs(gosx.Attr("href", stepURL(i+1)), gosx.Attr("aria-label", label+" "+value), gosx.Attr("title", label+" "+value)))
		var slider gosx.Node = gosx.Fragment()
		if !strings.Contains(p.ID, ".") {
			control := gosx.El("input", gosx.Attrs(gosx.Attr("type", "range"), gosx.Attr("name", "velocity"), gosx.Attr("min", "1"), gosx.Attr("max", "127"), gosx.Attr("step", "1"), gosx.Attr("value", value), gosx.Attr("aria-label", label), gosx.Attr("aria-orientation", "vertical"), gosx.Attr("data-commit", "settle")))
			slider = gridVelocityForm(form, p.ID, i+1, ref, control)
		}
		cells = append(cells, gosx.El("div", attrs, link, slider))
	}
	return gosx.El("div", gosx.Attrs(gosx.Attr("class", "roll-row velocity-lane"), gosx.Attr("role", "group"), gosx.Attr("aria-label", "Note velocity"), gosx.Attr("data-gosx-key", "velocity-lane")), gosx.Fragment(cells...))
}

func (s *studioApp) notesAction(ctx *action.Context) error {
	if err := actionValues(ctx); err != nil {
		return err
	}
	f := ctx.FormData
	in, err := noteEditFromForm(f)
	if err == nil && f["pattern"] == "" {
		err = fmt.Errorf("choose a pattern")
	}
	if err != nil {
		return action.Validation(err.Error(), nil, f)
	}
	payload := map[string]any{"revision": f["revision"], "source_revision": f["source_revision"], "generation": f["generation"], "action": "notes", "pattern": f["pattern"], "notes": in}
	var reply struct {
		Unchanged bool   `json:"unchanged"`
		Message   string `json:"message"`
	}
	if err := s.backend.call(ctx.Request.Context(), http.MethodPost, "/api/pattern", payload, &reply); err != nil {
		var unknown *writeUnknownError
		if errors.As(err, &unknown) {
			result := action.Error(http.StatusBadGateway, unknown.Error())
			result.Result.Values = f
			return result
		}
		var failure *backendError
		if errors.As(err, &failure) {
			result := action.Error(failure.Status, failure.Message)
			result.Result.Values = f
			return result
		}
		return err
	}
	ctx.FormData = nil
	message := ""
	if reply.Unchanged {
		message = reply.Message
	}
	if f["roll_at"] != "" || f["roll_step"] != "" {
		current := f["__cicada_location"]
		if current == "" {
			current = f[action.ReturnTargetField]
		}
		if safe, err := workspaceLocation(current); err == nil {
			target, _ := url.Parse(safe)
			q := target.Query()
			q.Set("pattern", f["pattern"])
			if at, atErr := strconv.ParseInt(f["roll_at"], 10, 64); atErr == nil && at >= 0 {
				if pitch, pitchErr := strconv.Atoi(f["roll_pitch"]); pitchErr == nil && pitch >= 0 && pitch < 128 {
					q.Set("noteAt", f["roll_at"])
					q.Set("notePitch", f["roll_pitch"])
				}
			}
			if step, stepErr := strconv.Atoi(f["roll_step"]); stepErr == nil && step >= 1 && step <= 64 {
				q.Set("step", f["roll_step"])
			}
			target.RawQuery = q.Encode()
			ctx.RedirectWithMessage(shellRedirect(ctx.Request, target.String()), message)
			return nil
		}
	}
	// Editing a bar selects its onset in the inspector. Preserve the active
	// shell tab, placement and register, including a selection made in place.
	if step, err := integer(f, "step"); f["op"] == "velocity" && err == nil && step >= 1 && step <= 64 {
		current := f["__cicada_location"]
		if current == "" {
			current = f[action.ReturnTargetField]
		}
		if safe, err := workspaceLocation(current); err == nil {
			target, _ := url.Parse(safe)
			q := target.Query()
			if target.Path == "/" {
				q.Set("panel", "patterns")
			}
			q.Set("pattern", f["pattern"])
			q.Set("step", strconv.Itoa(step))
			target.RawQuery = q.Encode()
			ctx.RedirectWithMessage(shellRedirect(ctx.Request, target.String()), message)
			return nil
		}
	}
	ctx.RedirectBackWithMessage(shellRedirect(ctx.Request, "/"), message)
	return nil
}

type quantizeGrid struct {
	label string
	ticks int64
}

// quantizeGrids are the Quantize targets of a pattern. A performance uses the
// placement snap list without Off; a step pattern or drum lanes offer Beat and
// Bar when they are coarser than its step and a whole number of steps. A grid
// as long as the pattern is left out: it sends every note to the start, which
// the server always refuses.
func quantizeGrids(meterMap seq.MeterMap, p project.Pattern) []quantizeGrid {
	if p.Performance != nil {
		var grids []quantizeGrid
		for _, grid := range []quantizeGrid{{"Bar", meterMap.BarTicks(0)}, {"Beat", meterMap.BeatTicks(0)}, {"1/8", 480}, {"1/8T", 320}, {"1/16", 240}, {"1/16T", 160}, {"1/32", 120}} {
			if grid.ticks < p.Performance.LengthTicks {
				grids = append(grids, grid)
			}
		}
		return grids
	}
	step := int64(p.StepTicks)
	if step == 0 {
		step = 240
	}
	var grids []quantizeGrid
	for _, grid := range []quantizeGrid{{"Beat", meterMap.BeatTicks(0)}, {"Bar", meterMap.BarTicks(0)}} {
		if grid.ticks > step && grid.ticks%step == 0 && grid.ticks < int64(p.Steps)*step {
			grids = append(grids, grid)
		}
	}
	return grids
}

// noteQuantize is the Clip tab's Quantize control. It acts on every note of
// the pattern; Mod+U submits it (notes.quantize) while the Clip tab is on
// screen, which a small engine mounted here reports as $notesVisible.
func (s *studioApp) noteQuantize(ctx *server.Context, v workspace, csrf string, p project.Pattern, returnTo string) gosx.Node {
	grids := quantizeGrids(v.Project.MeterMap(), p)
	// GoSX reuses an engine whose props are unchanged across a navigation, and
	// a reused engine can no longer write signals. The masked CSRF token is
	// fresh for every render, as for the shell engine, so each render remounts.
	props, _ := json.Marshal(map[string]string{"csrf": csrf})
	section := func(children ...gosx.Node) gosx.Node {
		// A group, not a section: editor tests read the Clip panel up to its
		// first closing section tag. The engine mount is an empty sibling of
		// the form, so workspace updates still patch the form itself.
		return gosx.El("div", gosx.Attrs(gosx.Attr("class", "notes-quantize"), gosx.Attr("role", "group"), gosx.Attr("aria-labelledby", "notes-quantize-title"), gosx.Attr("data-gosx-key", "notes-quantize")),
			gosx.El("h4", gosx.Attrs(gosx.Attr("id", "notes-quantize-title")), gosx.Text("Quantize")), gosx.Fragment(children...),
			meterEngine(ctx, engine.Config{Name: "CicadaNotesVisibility", Kind: engine.KindSurface, MountID: "cicada-notes-visibility", Runtime: engine.RuntimeGoWASM, Props: props, RequiredCapabilities: []engine.Capability{engine.CapWASM}}, gosx.El("span", gosx.Attrs(gosx.BoolAttr("hidden")))))
	}
	if len(grids) == 0 {
		return section(gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("No grid is coarser than this pattern's steps and shorter than the pattern, so there is nothing to quantize to.")))
	}
	// The pattern editor's track and scene context survives the redirect.
	query := ctx.Request.URL.Query()
	returnTo = patternContextURL(returnTo, query.Get("track"), query.Get("scene"))
	returnTo = samePatternPlacementURL(returnTo, query.Get("pattern"), query.Get("placement"))
	grid, strength := strconv.FormatInt(grids[0].ticks, 10), "100"
	for _, choice := range grids {
		if p.Performance != nil && choice.ticks == 240 {
			grid = "240"
		}
	}
	state := action.States(ctx.Request)["notes"]
	message := ""
	if !state.OK() && state.Value("pattern") == p.ID && state.Value("op") != "velocity" {
		message = state.Message()
		if value := state.Value("grid"); value != "" {
			grid = value
		}
		if value := state.Value("strength"); value != "" {
			strength = value
		}
	}
	var options []gosx.Node
	for _, choice := range grids {
		value := strconv.FormatInt(choice.ticks, 10)
		attrs := gosx.Attrs(gosx.Attr("value", value))
		if value == grid {
			attrs = append(attrs, gosx.BoolAttr("selected"))
		}
		options = append(options, gosx.El("option", attrs, gosx.Text(choice.label)))
	}
	children := []gosx.Node{
		hidden("pattern", p.ID), hidden("op", "quantize"), hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation),
		field("Grid", gosx.El("select", gosx.Attrs(gosx.Attr("name", "grid")), gosx.Fragment(options...))),
	}
	if p.Performance != nil {
		children = append(children, field("Strength (%)", numberInput("strength", strength, "1", "100")))
	}
	keys := ""
	for _, cmd := range shellCommands() {
		if cmd.ID == "notes.quantize" {
			keys = command.KeyShortcuts(cmd.Keys...)
		}
	}
	children = append(children,
		gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("aria-keyshortcuts", keys)), gosx.Text("Quantize")),
		// Its own status class: editor suites read the first .form-status in
		// the workspace as the step inspector's status.
		gosx.El("span", gosx.Attrs(gosx.Attr("class", "notes-quantize-status"), gosx.Attr("role", "status"), gosx.Attr("style", "color:var(--coral)")), gosx.Text(message)))
	help := "Moves each note's start to the nearest grid line and keeps its length. One Undo restores the notes."
	if p.Performance == nil {
		help = "Moves each note to the nearest grid line with its hold and velocity. If the grid cannot hold the result, nothing changes and the reason is shown. One Undo restores the notes."
	}
	return section(ui.ActionForm(ui.ActionFormProps{ID: "notes-quantize", Action: "/__actions/notes", CSRF: csrf, Revision: v.Revision, ReturnTo: returnTo}, children...),
		gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text(help)))
}
