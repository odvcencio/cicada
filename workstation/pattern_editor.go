package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/patternmachine"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/workstation/ui"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/action"
	"m31labs.dev/gosx/server"
)

func (s *studioApp) patternAction(ctx *action.Context) error {
	if err := actionValues(ctx); err != nil {
		return err
	}
	returnTo := ctx.FormData[action.ReturnTargetField]
	operation := ctx.FormData["action"]
	contextTrack, contextScene := ctx.FormData["track"], ctx.FormData["scene"]
	contextPlacement := ctx.FormData["context_placement"]
	contextPattern := ctx.FormData["pattern"]
	createForLive := operation == "create" && ctx.FormData["createFor"] == "@live"
	destination := returnTo
	err := s.mutation("/api/pattern", func(f map[string]string) (any, error) {
		p := map[string]any{"revision": f["revision"], "source_revision": f["source_revision"], "action": f["action"], "pattern": f["pattern"]}
		switch f["action"] {
		case "chord":
			step, err := integer(f, "step")
			if err != nil || step < 1 || step > 64 {
				return nil, fmt.Errorf("step must be 1–64")
			}
			root, err := integer(f, "chord_root")
			if err != nil {
				return nil, err
			}
			octave, err := integer(f, "chord_octave")
			if err != nil {
				return nil, err
			}
			inversion, err := integer(f, "chord_inversion")
			if err != nil {
				return nil, err
			}
			hold, err := integer(f, "hold")
			if err != nil || hold < 1 || hold > 64 {
				return nil, fmt.Errorf("hold must be 1–64 steps")
			}
			notes, err := chordPitches(root, octave, f["chord_shape"], inversion)
			if err != nil {
				return nil, err
			}
			p["step"], p["chord"] = step-1, map[string]any{"notes": notes, "hold": hold}
			destination = patternURL(f["pattern"], step, "", f["octave"])
		case "create":
			length, err := integer(f, "length")
			if err != nil || length < 1 || length > 64 {
				return nil, fmt.Errorf("pattern length must be 1–64 steps")
			}
			p["newName"], p["track"], p["scene"], p["length"] = f["newName"], f["track"], f["scene"], length
			p["starter"] = f["starter"]
			if f["starter"] == "machine" && f["machine_recipe"] != "" {
				var recipe patternmachine.Recipe
				if err := json.Unmarshal([]byte(f["machine_recipe"]), &recipe); err != nil {
					return nil, fmt.Errorf("invalid pattern machine recipe")
				}
				if err := recipe.Validate(); err != nil {
					return nil, err
				}
				if length != recipe.Steps() {
					return nil, fmt.Errorf("pattern length must match the generated bars")
				}
				p["machine"] = recipe
			} else if f["starter"] == "machine" {
				seed, err := strconv.ParseUint(f["machine_seed"], 10, 32)
				if err != nil {
					return nil, fmt.Errorf("seed must be a whole number from 0 to 4294967295")
				}
				bars, err := integer(f, "machine_bars")
				if err != nil {
					return nil, err
				}
				root, err := integer(f, "machine_root")
				if err != nil {
					return nil, err
				}
				density, err := integer(f, "machine_density")
				if err != nil {
					return nil, err
				}
				motion, err := integer(f, "machine_motion")
				if err != nil {
					return nil, err
				}
				recipe := patternmachine.Recipe{Version: 1, Seed: uint32(seed), Bars: bars, Root: root, Scale: f["machine_scale"], Density: density, Motion: motion}
				if err := recipe.Validate(); err != nil {
					return nil, err
				}
				if length != bars*16 {
					return nil, fmt.Errorf("pattern length must match the generated bars")
				}
				p["machine"] = recipe
			}
			target, _ := url.Parse(patternURL(f["newName"], 1, "", ""))
			q := target.Query()
			q.Set("track", f["track"])
			if f["scene"] != "" {
				q.Set("scene", f["scene"])
			}
			target.RawQuery = q.Encode()
			destination = target.String()
		case "performance-group", "performance-binding", "shared-gesture":
			n := map[string]any{}
			keys := []string{"index"}
			target, _ := url.Parse(patternURL(f["pattern"], 1, "", ""))
			query := target.Query()
			if f["note_index"] != "" {
				query.Set("note", f["note_index"])
			}
			fieldName := "performanceGroup"
			switch f["action"] {
			case "performance-group":
				n["name"], n["remove"] = f["name"], f["intent"] == "remove"
				query.Set("group", f["index"])
			case "performance-binding":
				keys = []string{"note_index", "group"}
				fieldName = "performanceBinding"
				if value, err := strconv.Atoi(f["group"]); err == nil && value > 0 {
					query.Set("group", strconv.Itoa(value-1))
				}
			case "shared-gesture":
				keys = []string{"group_index", "index"}
				fieldName = "sharedExpression"
				n["remove"] = f["intent"] == "remove"
				query.Set("group", f["group_index"])
				query.Set("shared_point", f["index"])
				if f["intent"] != "remove" {
					keys = append(keys, "tick")
					for _, key := range []string{"pitch_cents", "pressure", "timbre"} {
						value, err := finiteNumber(f, key)
						if err != nil {
							return nil, err
						}
						n[key] = value
					}
					query.Set("shared_tick", f["tick"])
					query.Del("shared_point")
				}
			}
			for _, key := range keys {
				value, err := strconv.ParseInt(f[key], 10, 64)
				if err != nil {
					return nil, fmt.Errorf("%s must be a whole number", key)
				}
				n[key] = value
			}
			target.RawQuery, target.Fragment = query.Encode(), "shared-gestures"
			destination = target.String()
			p[fieldName] = n
		case "performed-gesture":
			n := map[string]any{"remove": f["intent"] == "remove"}
			keys := []string{"note_index", "index"}
			if f["intent"] != "remove" {
				keys = append(keys, "tick")
			}
			for _, key := range keys {
				value, err := strconv.ParseInt(f[key], 10, 64)
				if err != nil {
					return nil, fmt.Errorf("%s must be a whole number", key)
				}
				n[key] = value
			}
			// Native GoSX forms consume the reserved return field before this
			// handler. Derive the selection from the typed edit itself.
			target, _ := url.Parse(patternURL(f["pattern"], 1, "", ""))
			query := target.Query()
			query.Set("note", f["note_index"])
			query.Set("gesture", f["index"])
			if f["intent"] != "remove" {
				for _, key := range []string{"pitch_cents", "pressure", "timbre", "vibrato_depth_cents", "vibrato_rate_hz"} {
					value, err := finiteNumber(f, key)
					if err != nil {
						return nil, err
					}
					n[key] = value
				}
				query.Set("gesture_tick", f["tick"])
				query.Del("gesture")
			}
			target.RawQuery, target.Fragment = query.Encode(), "note-gestures"
			destination = target.String()
			p["performanceExpression"] = n
		case "performed-gesture-batch":
			var samples []edit.ExpressionSample
			if err := json.Unmarshal([]byte(f["samples"]), &samples); err != nil || len(samples) == 0 {
				return nil, fmt.Errorf("draw at least one expression sample")
			}
			if len(samples) > 1024 {
				return nil, fmt.Errorf("draw at most 1024 expression samples in one stroke")
			}
			for _, sample := range samples {
				if (sample.NoteTick == nil) != (sample.NoteEndTick == nil) || (sample.NoteTick == nil) != (sample.NotePitch == nil) {
					return nil, fmt.Errorf("expression target for note %d is incomplete: capture onset, end and pitch together", sample.NoteIndex)
				}
			}
			p["performanceExpressionDraw"] = map[string]any{"lane": f["lane"], "samples": samples}
			destination = ""
		case "performed-note":
			n := map[string]any{"remove": f["intent"] == "remove"}
			keys := []string{"index"}
			if f["intent"] != "remove" {
				keys = append(keys, "tick", "end_tick", "pitch", "velocity")
			}
			for _, key := range keys {
				value, err := strconv.ParseInt(f[key], 10, 64)
				if err != nil {
					return nil, fmt.Errorf("%s must be a whole number", key)
				}
				n[key] = value
			}
			if style := f["articulation"]; style != "" {
				n["articulation"] = style
			}
			p["performanceNote"] = n
		case "performance-length":
			length, err := strconv.ParseInt(f["length_ticks"], 10, 64)
			if err != nil {
				return nil, fmt.Errorf("loop length must be a whole number of ticks")
			}
			p["performanceLength"] = length
		case "performance-scale":
			ratio := strings.Split(f["scale"], "/")
			if len(ratio) != 2 {
				return nil, fmt.Errorf("choose a phrase duration")
			}
			numerator, e1 := strconv.Atoi(ratio[0])
			denominator, e2 := strconv.Atoi(ratio[1])
			if e1 != nil || e2 != nil || numerator < 1 || numerator > 16 || denominator < 1 || denominator > 16 {
				return nil, fmt.Errorf("choose a phrase duration")
			}
			p["performanceScale"] = map[string]int{"numerator": numerator, "denominator": denominator}
		case "performance-pitch":
			pitch := map[string]any{"operation": f["pitch_operation"]}
			switch f["pitch_operation"] {
			case "transpose":
				amount, err := integer(f, "semitones")
				if err != nil || amount < -48 || amount > 48 || amount == 0 {
					return nil, fmt.Errorf("choose a nonzero shift from −48 to +48 semitones")
				}
				pitch["semitones"] = amount
			case "reflect":
				pivot, err := integer(f, "pivot")
				if err != nil || pivot < 0 || pivot > 127 {
					return nil, fmt.Errorf("choose a note to mirror around")
				}
				pitch["pivot"] = pivot
			default:
				return nil, fmt.Errorf("choose a phrase pitch transformation")
			}
			p["performancePitch"] = pitch
		case "settings":
			swing, err := finiteNumber(f, "swing")
			if err != nil || swing < 50 || swing > 75 || math.Abs(swing*100-math.Round(swing*100)) > 1e-6 {
				return nil, fmt.Errorf("swing must be 50–75%% in increments of 0.01%%")
			}
			gate, err := integer(f, "gate")
			if err != nil {
				return nil, err
			}
			transpose, err := integer(f, "transpose")
			if err != nil {
				return nil, err
			}
			p["settings"] = map[string]int{"swing100": int(math.Round(swing * 100)), "gate": gate, "transpose": transpose}
		case "midi-fx":
			oct, err := integer(f, "arp_octaves")
			if err != nil {
				oct = 1
			}
			gate, err := integer(f, "arp_gate")
			if err != nil {
				gate = 80
			}
			p["midiFX"] = map[string]any{
				"arp":         f["arp"],
				"arp_rate":    f["arp_rate"],
				"arp_octaves": oct,
				"arp_gate":    gate,
				"chord":       f["chord"],
				"scale_lock":  f["scale_lock"],
				"strum":       strings.TrimSpace(f["strum"]),
			}
		case "step", "toggle", "pitch":
			step, err := integer(f, "step")
			if err != nil || step < 1 || step > 64 {
				return nil, fmt.Errorf("step must be 1–64")
			}
			p["step"], p["lane"] = step-1, f["lane"]
			if f["action"] == "step" {
				note := map[string]any{"mode": f["mode"], "velocity": f["velocity"], "accent": f["accent"] == "on", "slide": f["slide"] == "on"}
				for _, key := range []string{"pitch", "ratchet", "chance"} {
					if key == "pitch" && f[key] == "" {
						continue
					}
					value, err := integer(f, key)
					if err != nil {
						return nil, err
					}
					note[key] = value
				}
				p["noteEdit"] = note
			} else if f["action"] == "pitch" {
				pitch, err := integer(f, "pitch")
				if err != nil {
					return nil, err
				}
				p["pitch"] = pitch
			}
			// The inspected step follows a piano-roll or drum-grid edit.
			destination = patternURL(f["pattern"], step, f["lane"], f["octave"])
		case "duplicate":
			p["newName"] = f["newName"]
			p["track"] = f["track"]
			destination = patternURL(f["newName"], 1, "", "")
		case "delete":
			p["cascade"], p["reseed"] = f["cascade"] == "on", f["reseed"] == "on"
			destination = "/?panel=patterns"
		case "resize":
			length, err := integer(f, "length")
			if err != nil {
				return nil, err
			}
			p["length"] = length
		case "range":
			selection := map[string]any{"operation": f["operation"]}
			for _, key := range []string{"first", "last", "target", "amount"} {
				value, err := integer(f, key)
				if err != nil {
					return nil, err
				}
				if key != "amount" {
					value--
				}
				selection[key] = value
			}
			p["range"], p["lane"] = selection, f["lane"]
		case "bind":
			p["scene"], p["track"] = f["scene"], f["track"]
			switch f["binding"] {
			case "off", "keep":
				p["pattern"] = f["binding"]
			case "", "play":
			default:
				return nil, fmt.Errorf("choose Assign, Stop, or Carry for the scene")
			}
			if f["draw"] == "scene" {
				destination = ""
				break
			}
			target, _ := url.Parse(patternURL(f["pattern"], 1, "", ""))
			q := target.Query()
			q.Set("track", f["track"])
			q.Set("scene", f["scene"])
			target.RawQuery = q.Encode()
			destination = target.String()
		default:
			return nil, fmt.Errorf("choose a pattern operation")
		}
		return p, nil
	})(ctx)
	if err == nil && createForLive {
		ctx.RedirectBackWithMessage("/?panel=live", "")
		return nil
	}
	if err == nil && destination != "" {
		destination = patternContextURL(destination, contextTrack, contextScene)
		destination = samePatternPlacementURL(destination, contextPattern, contextPlacement)
		// The framework captures native return targets before invoking the
		// handler. Choose the new inspected step explicitly after a success.
		destination = shellRedirect(ctx.Request, destination)
		if operation == "create" || operation == "duplicate" && contextTrack != "" {
			if target, err := url.Parse(destination); err == nil && target.Path == "/studio" {
				query := target.Query()
				query.Set("dock", "clip")
				query.Set("region", "detail")
				target.RawQuery = query.Encode()
				destination = target.String()
			}
		}
		ctx.RedirectWithMessage(destination, "")
	}
	return err
}

func patternURL(id string, step int, lane, octave string) string {
	q := url.Values{"panel": {"patterns"}, "pattern": {id}, "step": {strconv.Itoa(step)}}
	if lane != "" {
		q.Set("lane", lane)
	}
	if octave != "" {
		q.Set("octave", octave)
	}
	return "/?" + q.Encode()
}

func patternContextURL(raw, track, scene string) string {
	if track == "" && scene == "" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	q := u.Query()
	if track != "" {
		q.Set("track", track)
	}
	if scene != "" {
		q.Set("scene", scene)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// A placement belongs to one pattern. Keep it only when navigating within
// that pattern, never when choosing or creating a different one.
func samePatternPlacementURL(raw, pattern, placement string) string {
	if pattern == "" || placement == "" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	q := u.Query()
	if q.Get("pattern") != pattern {
		return raw
	}
	q.Set("placement", placement)
	u.RawQuery = q.Encode()
	return u.String()
}

func placementForPattern(query url.Values, pattern string) string {
	if query.Get("pattern") != pattern {
		return ""
	}
	return query.Get("placement")
}

func wholeInput(name string, value, low, high int) gosx.Node {
	return gosx.El("input", gosx.Attrs(gosx.Attr("type", "number"), gosx.Attr("name", name), gosx.Attr("value", strconv.Itoa(value)), gosx.Attr("min", strconv.Itoa(low)), gosx.Attr("max", strconv.Itoa(high)), gosx.Attr("step", "1")))
}

func checkInput(name string, checked bool) gosx.Node {
	return gosx.El("input", gosx.Attrs(gosx.Attr("type", "checkbox"), gosx.Attr("name", name), gosx.Attr("checked", checked)))
}

var noteNames = [...]string{"C", "C♯", "D", "D♯", "E", "F", "F♯", "G", "G♯", "A", "A♯", "B"}

func noteName(pitch int) string { return fmt.Sprintf("%s%d", noteNames[pitch%12], pitch/12-1) }

// editorPattern resolves the same part for the Clip header and the editor.
// A named pattern takes precedence over a placement. A stale selection or
// an audio clip leaves the pattern editor on its ordinary library fallback.
func editorPattern(p *project.Project, q url.Values) (part project.Pattern, inferredTrack string, hasContext bool) {
	id := q.Get("pattern")
	if id == "" {
		if place := arrangementSelection(p, q.Get("placement")); place != nil {
			for _, track := range p.Tracks {
				if track.ID == place.Track && track.Kind != "audio" {
					id, inferredTrack = place.Content, place.Track
					break
				}
			}
		}
	}
	for _, candidate := range p.Patterns {
		if candidate.ID == id {
			return candidate, inferredTrack, true
		}
	}
	if len(p.Patterns) > 0 {
		part = p.Patterns[0]
	}
	return part, "", false
}

func (s *studioApp) patterns(ctx *server.Context, v workspace, csrf string) gosx.Node {
	if v.Project == nil {
		return failure(fmt.Errorf("save a valid score to open the pattern editor"))
	}
	if q := ctx.Request.URL.Query(); q.Get("createScene") == "1" {
		track, scene := q.Get("track"), q.Get("scene")
		if !silentSongScenes(v.Project, track)[scene] {
			return ui.Panel(ui.PanelProps{ID: "patterns", Title: "Create pattern", Description: "This scene is no longer silent on that track. Select a silent cell to start again."})
		}
		return ui.Panel(ui.PanelProps{ID: "patterns", Title: "Create pattern", Description: "Create a pattern for the selected scene."}, s.patternCreationForTracks(ctx, v, csrf, track, v.Project.Tracks, false, scene))
	}
	if ctx.Request.URL.Query().Get("machine") == "1" {
		return s.patternMachine(ctx, v, csrf)
	}
	if len(v.Project.Patterns) == 0 {
		return ui.Panel(ui.PanelProps{ID: "patterns", Title: "Pattern editor", Description: "Create your first pattern, then draw notes or drum hits in its grid."}, patternMachineLink(ctx.Request.URL.Query().Get("track"), "", ctx.Request.URL.Query().Get("scene")), s.patternCreation(ctx, v, csrf, ""))
	}
	q := ctx.Request.URL.Query()
	p, selectedTrack, hasContext := editorPattern(v.Project, q)
	if selectedTrack != "" {
		// Give every editor the same context as an explicit placement open.
		originalRequest := ctx.Request
		defer func() { ctx.Request = originalRequest }()
		requestCopy := *ctx.Request
		urlCopy := *ctx.Request.URL
		q.Set("pattern", p.ID)
		q.Set("track", selectedTrack)
		urlCopy.RawQuery = q.Encode()
		requestCopy.URL = &urlCopy
		ctx.Request = &requestCopy
	}
	track, scene, placement := "", "", ""
	if hasContext {
		track, scene, placement = q.Get("track"), q.Get("scene"), q.Get("placement")
	}
	contextURL := func(raw string) string {
		target, err := url.Parse(raw)
		if err != nil || target.Query().Get("pattern") != p.ID || !hasContext {
			return raw
		}
		return samePatternPlacementURL(patternContextURL(raw, track, scene), p.ID, placement)
	}
	step, _ := strconv.Atoi(q.Get("step"))
	step = max(1, min(int(p.Steps), step))
	var library []gosx.Node
	for _, candidate := range v.Project.Patterns {
		attrs := gosx.Attrs(gosx.Attr("href", contextURL(patternURL(candidate.ID, 1, "", ""))), gosx.Attr("class", "pattern-choice"), gosx.Attr("data-gosx-key", "pattern-"+candidate.ID))
		if candidate.ID == p.ID {
			attrs = append(attrs, gosx.Attr("aria-current", "true"))
		}
		description := fmt.Sprintf("%s · %d steps", candidate.Kind, candidate.Steps)
		if candidate.Performance != nil {
			description = fmt.Sprintf("%d notes · %s", len(candidate.Performance.Notes), performanceDuration(candidate.Performance.LengthTicks))
		}
		library = append(library, gosx.El("a", attrs, gosx.El("strong", gosx.Text(candidate.ID)), gosx.El("span", gosx.Text(description))))
	}
	if p.Performance != nil {
		return s.performanceEditor(ctx, v, csrf, p, library)
	}
	var laneNames []string
	usesPhrase := false
	// Only authored drum lane order and phrase uses need a syntax read.
	// The grammar spells every phrase use with the literal "use" token.
	if p.Kind == "drums" || strings.Contains(v.Source, "use") ||
		slices.ContainsFunc(v.Files, func(file projectFile) bool { return strings.Contains(file.Source, "use") }) {
		var sources []notation.SourceFile
		for _, file := range v.Files {
			sources = append(sources, notation.SourceFile{Path: file.Name, Source: []byte(file.Source)})
		}
		if len(sources) == 0 {
			sources = []notation.SourceFile{{Source: []byte(v.Source)}}
		}
		edition := 1
		if v.Project.Edition == 2 {
			edition = 2
		}
		if score, _ := notation.ParseFiles(sources, edition); score != nil {
			for _, authored := range score.Patterns {
				if authored.Name == p.ID {
					for _, lane := range authored.Lanes {
						laneNames = append(laneNames, lane.Name)
					}
					for _, part := range authored.Parts {
						usesPhrase = usesPhrase || part.Use != nil
					}
				}
			}
		}
	}
	if p.Kind == "drums" && len(laneNames) == 0 {
		for name := range p.Lanes {
			laneNames = append(laneNames, name)
		}
		sort.Strings(laneNames)
	}
	lane := ""
	if len(laneNames) > 0 {
		lane = laneNames[0]
		for _, name := range laneNames {
			if name == q.Get("lane") {
				lane = name
			}
		}
	}
	base, lowest, highest := 48, 128, 0
	for _, note := range p.Data {
		for _, pitch := range stepPitches(note) {
			lowest = min(lowest, pitch)
			highest = max(highest, pitch)
		}
	}
	if lowest < 128 {
		base = max(0, min(108, lowest/12*12))
	}
	if octave, err := strconv.Atoi(q.Get("octave")); err == nil && octave >= -1 && octave <= 8 {
		base = (octave + 1) * 12
	}
	octave := strconv.Itoa(base/12 - 1)
	// Start with one octave and grow to the authored notes. An ordinary
	// phrase should be visible immediately instead of sitting below a blank
	// extra octave in the initial piano-roll viewport.
	ceiling := min(127, min(base+47, max(base+11, highest+2)))
	outside := 0
	for _, note := range p.Data {
		for _, pitch := range stepPitches(note) {
			if pitch < base || pitch > ceiling {
				outside++
			}
		}
	}
	form := func(name string, children ...gosx.Node) gosx.Node {
		return ui.Form(ui.FormProps{Action: "/__actions/" + name, CSRF: csrf, Revision: v.Revision, ReturnTo: contextURL(patternURL(p.ID, step, lane, octave)), Class: "action-form"}, append([]gosx.Node{hidden("octave", octave), hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation), hidden("track", track), hidden("scene", scene), hidden("context_placement", placement)}, children...)...)
	}
	settings := form("pattern", hidden("action", "settings"), hidden("pattern", p.ID), field("Swing (%)", numberInput("swing", strconv.FormatFloat(float64(p.SwingPercent100)/100, 'f', -1, 64), "50", "75")), field("Gate (%)", wholeInput("gate", int(p.GatePercent), 10, 100)), field("Transpose (semitones)", wholeInput("transpose", int(p.Transpose), -24, 24)), submit("", "", "Save timing"), gridFormStatus(ctx, p.ID, "settings"))
	if p.Kind == "drums" {
		settings = form("pattern", hidden("action", "settings"), hidden("pattern", p.ID), hidden("transpose", "0"), field("Swing (%)", numberInput("swing", strconv.FormatFloat(float64(p.SwingPercent100)/100, 'f', -1, 64), "50", "75")), field("Gate (%)", wholeInput("gate", int(p.GatePercent), 10, 100)), submit("", "", "Save timing"), gridFormStatus(ctx, p.ID, "settings"))
	}
	ruler := make([]gosx.Node, 0, int(p.Steps)+1)
	ruler = append(ruler, gosx.El("span", gosx.Attrs(gosx.Attr("class", "roll-label")), gosx.Text("STEP")))
	meter := v.Project.MeterMap()
	stepTicks := patternStepTicks(p)
	stepNumbers := make([]string, p.Steps)
	stepLabels := make([]string, p.Steps)
	gridLines := make([]string, p.Steps)
	for i := 1; i <= int(p.Steps); i++ {
		stepNumber := strconv.Itoa(i)
		stepNumbers[i-1] = stepNumber
		stepLabels[i-1] = p.ID + " step " + stepNumber + " "
		attrs := gosx.Attrs(gosx.Attr("href", contextURL(patternURL(p.ID, i, lane, octave))), gosx.Attr("class", "step-number"))
		bar, offset := meter.BarAt(int64(i-1) * stepTicks)
		beat := meter.BeatTicks(bar)
		if offset%beat == 0 {
			gridLines[i-1] = "beat"
			if offset == 0 {
				gridLines[i-1] = "bar"
			}
			attrs = append(attrs, gosx.Attr("data-grid-line", gridLines[i-1]), gosx.Attr("title", "Bar "+strconv.FormatInt(bar+1, 10)+", beat "+strconv.FormatInt(offset/beat+1, 10)+" · step "+stepNumber))
		}
		if i == step {
			attrs = append(attrs, gosx.Attr("aria-current", "true"))
		}
		ruler = append(ruler, gosx.El("a", attrs, gosx.Text(stepNumber)))
	}
	rowCapacity := 1
	if p.Kind == "drums" {
		rowCapacity += len(laneNames)
	} else {
		rowCapacity += ceiling - base + 1
	}
	rows := make([]gosx.Node, 0, rowCapacity)
	rows = append(rows, gosx.El("div", gosx.Attrs(gosx.Attr("class", "roll-row ruler"), gosx.Attr("data-gosx-key", "ruler")), gosx.Fragment(ruler...)))
	var viewport gosx.Node = gosx.Fragment()
	if p.Kind == "drums" {
		for _, name := range laneNames {
			buttons := make([]gosx.Node, 4, 4+int(p.Steps))
			buttons[0] = hidden("action", "toggle")
			buttons[1] = hidden("pattern", p.ID)
			buttons[2] = hidden("lane", name)
			buttons[3] = gosx.El("a", gosx.Attrs(gosx.Attr("class", "roll-label"), gosx.Attr("href", contextURL(patternURL(p.ID, step, name, octave)))), gosx.Text(strings.ToUpper(name)))
			for i := 0; i < int(p.Steps); i++ {
				note := p.Lanes[name][i]
				text := "·"
				if note != nil {
					text = "×"
				}
				buttons = append(buttons, rollButton(i+1, p.ID+" "+name+" step "+stepNumbers[i], text, gridLines[i], note, note != nil, false, i+1 == step && name == lane, "", false))
			}
			rows = append(rows, gosx.El("div", gosx.Attrs(gosx.Attr("class", "roll-row drum-row"), gosx.Attr("data-gosx-key", "lane-"+name)), form("pattern", buttons...)))
		}
	} else {
		viewport = gosx.El("form", gosx.Attrs(gosx.Attr("method", "get"), gosx.Attr("action", "/"), gosx.Attr("class", "actions")), hidden("panel", "patterns"), hidden("pattern", p.ID), hidden("step", strconv.Itoa(step)), hidden("track", track), hidden("scene", scene), hidden("placement", placement), field("Lowest octave", wholeInput("octave", base/12-1, -1, 8)), submit("", "", "View register"))
		refs := make([]edit.NoteRef, len(p.Data))
		for i := range p.Data {
			refs[i], _ = gridVelocityRef(p, i)
		}
		for pitch := ceiling; pitch >= base; pitch-- {
			pitchLabel := noteName(pitch)
			buttons := make([]gosx.Node, 5, 5+int(p.Steps))
			buttons[0] = hidden("action", "pitch")
			buttons[1] = hidden("pattern", p.ID)
			buttons[2] = hidden("pitch", strconv.Itoa(pitch))
			buttons[3] = hidden("octave", octave)
			buttons[4] = gosx.El("span", gosx.Attrs(gosx.Attr("class", "roll-label")), gosx.Text(pitchLabel))
			sounding := false
			var ref edit.NoteRef
			for i := 0; i < int(p.Steps); i++ {
				note := p.Data[i]
				active := stepHasPitch(note, pitch)
				held := note != nil && note.Tie && sounding
				sounding = active || held
				text := ""
				if active {
					text = "●"
					ref = refs[i]
					ref.Pitch = pitch
				}
				raw := ""
				if (active || held) && !strings.Contains(p.ID, ".") && ctx.Request.URL.Path == "/studio" {
					raw = rollNoteJSON(ref)
				}
				finalCell := int64(i+1)*stepTicks == ref.At+ref.Length
				buttons = append(buttons, rollButton(i+1, stepLabels[i]+pitchLabel, text, gridLines[i], note, active, held, i+1 == step, raw, finalCell))
			}
			class := "roll-row"
			if strings.Contains(noteNames[pitch%12], "♯") {
				class += " black-key"
			}
			rows = append(rows, gosx.El("div", gosx.Attrs(gosx.Attr("class", class), gosx.Attr("data-gosx-key", "pitch-"+strconv.Itoa(pitch))), form("pattern", buttons...)))
		}
		// A dedicated tie row keeps held steps visible even outside the register.
		var ties []gosx.Node
		ties = append(ties, gosx.El("span", gosx.Attrs(gosx.Attr("class", "roll-label")), gosx.Text("HOLD")))
		for i, note := range p.Data {
			text := "·"
			if note != nil && note.Tie {
				text = "—"
			}
			ties = append(ties, gosx.El("a", gosx.Attrs(gosx.Attr("class", "tie-step"), gosx.Attr("href", contextURL(patternURL(p.ID, i+1, "", octave)))), gosx.Text(text)))
		}
		rows = append(rows, gosx.El("div", gosx.Attrs(gosx.Attr("class", "roll-row ruler"), gosx.Attr("data-gosx-key", "ties")), gosx.Fragment(ties...)))
		rows = append(rows, gridVelocityLane(p, step, gridLines, form, func(i int) string { return contextURL(patternURL(p.ID, i, "", octave)) }))
		if outside > 0 {
			viewport = gosx.Fragment(viewport, gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text(fmt.Sprintf("%d notes are outside this register. View another octave to edit them.", outside))))
		}
	}
	rollTitle := "Piano roll"
	if p.Kind == "drums" {
		rollTitle = "Drum sequencer"
	}
	operations := []string{"copy", "clear", "reverse", "rotate"}
	if p.Kind != "drums" {
		operations = append(operations, "transpose")
	}
	span := min(4, max(1, int(p.Steps)/2))
	rangeEdit := form("pattern", hidden("action", "range"), hidden("pattern", p.ID), hidden("lane", lane), field("Operation", selectInput("operation", "copy", operations)), field("First step", wholeInput("first", 1, 1, int(p.Steps))), field("Last step", wholeInput("last", span, 1, int(p.Steps))), field("Copy to step", wholeInput("target", min(span+1, int(p.Steps)), 1, int(p.Steps))), field("Shift (steps / semitones)", wholeInput("amount", 1, -127, 127)), submit("", "", "Apply to range"), gridFormStatus(ctx, p.ID, "range"))
	resize := form("pattern", hidden("action", "resize"), hidden("pattern", p.ID), field("Pattern length", wholeInput("length", int(p.Steps), 1, 64)), submit("", "", "Resize pattern"), gridFormStatus(ctx, p.ID, "resize"))
	tools := gosx.El("div", gosx.Attrs(gosx.Attr("class", "actions"), gosx.BoolAttr("data-workspace-tools"), gosx.BoolAttr("hidden"), gosx.Attr("role", "group"), gosx.Attr("aria-label", "Piano-roll tools")), gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-workspace-tool", "select"), gosx.Attr("aria-pressed", "true")), gosx.Text("Select")), gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-workspace-tool", "draw"), gosx.Attr("aria-pressed", "false"), gosx.Attr("aria-keyshortcuts", "B")), gosx.Text("Draw (B)")))
	shell := ctx.Request.URL.Path == "/studio"
	shared := gosx.El("small", gosx.Attrs(gosx.Attr("id", "pattern-shared-note"), gosx.Attr("class", "muted")), gosx.Text("Edits affect every use of this pattern."))
	heading := gosx.El("div", gosx.Attrs(gosx.Attr("class", "actions")), gosx.El("h3", gosx.Text(p.ID+" · "+rollTitle)), shared, viewport, patternMachineLink(q.Get("track"), p.ID, q.Get("scene")))
	timing := patternGridTiming(v.Project.MeterMap(), p)
	var velocityStatus gosx.Node = gosx.Fragment()
	if state := action.States(ctx.Request)["notes"]; !state.OK() && state.Value("op") == "velocity" && state.Value("pattern") == p.ID {
		velocityStatus = gosx.El("p", gosx.Attrs(gosx.Attr("class", "form-status"), gosx.Attr("role", "alert")), gosx.Text(state.Message()))
	}
	preview := s.patternPreview(ctx, v, csrf, p)
	var toolbar gosx.Node = gosx.Fragment()
	if shell {
		toolbar = s.clipToolbar(ctx, v, csrf, p, library, shared, timing, preview, tools)
		heading = gosx.Fragment()
		timing, preview = gosx.Fragment(), gosx.Fragment()
		tools = gosx.Fragment()
	}
	gridAttrs := gosx.Attrs(gosx.Attr("class", "grid-scroll piano-roll"), gosx.Attr("role", "group"), gosx.Attr("aria-label", rollTitle),
		gosx.Attr("aria-describedby", "pattern-shared-note"), gosx.Attr("data-pattern-kind", p.Kind), gosx.Attr("data-pattern-id", p.ID))
	grid := gosx.El("div", gridAttrs, gosx.Fragment(rows...))
	if shell && p.Kind != "drums" {
		gridAttrs[0] = gosx.Attr("class", "grid-scroll piano-roll clip-pitched-roll step-roll")
		gridAttrs = append(gridAttrs, rollPlaybackAttrs(p, v.Project, track, placement)...)
		gridAttrs = append(gridAttrs, gosx.Attr("data-roll-step", patternStepTicks(p)), gosx.Attr("style", fmt.Sprintf("--roll-rows:%d;--roll-steps:%d", ceiling-base+1, p.Steps)))
		grid = gosx.El("div", gosx.Attrs(gosx.Attr("class", "clip-roll-wrap")), pianoRollTools(false, strings.Contains(p.ID, ".")),
			gosx.El("div", gridAttrs, gosx.El("div", gosx.Attrs(gosx.Attr("class", "step-world"), gosx.BoolAttr("data-roll-world")), gosx.Fragment(rows...), rollPlayhead())),
			pianoRollEdit(v, csrf, contextURL(patternURL(p.ID, step, lane, octave)), p.ID, false))
	}
	roll := gosx.El("section", gosx.Attrs(gosx.Attr("class", "pattern-workspace")),
		heading, timing, velocityStatus,
		gosx.El("a", gosx.Attrs(gosx.Attr("class", "skip"), gosx.Attr("href", "#pattern-controls"), gosx.Attr("data-gosx-native", "true")), gosx.Text("Skip grid to listening and quantize")),
		tools,
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "pattern-canvas")), grid, s.stepInspector(ctx, p, step, lane, v.Revision, v.Project.Key, form)),
		func() gosx.Node {
			if shell {
				return viewport
			}
			return gosx.Fragment()
		}(),
		gosx.El("div", gosx.Attrs(gosx.Attr("id", "pattern-controls"), gosx.Attr("tabindex", "-1"), gosx.Attr("role", "group"), gosx.Attr("aria-label", "Pattern controls")),
			preview, s.noteQuantize(ctx, v, csrf, p, contextURL(patternURL(p.ID, step, lane, octave))),
			gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted"), gosx.BoolAttr("data-workspace-help")), gosx.Text("Click a cell to write or clear it. Choose a step number to edit its articulation."))),
		gosx.El("details", gosx.El("summary", gosx.Text("Pattern timing")), gosx.El("div", gosx.Attrs(gosx.Attr("class", "editor-fields")), settings, resize), gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Shortening removes steps from the end of every lane. Undo restores them."))),
		patternMIDIFXPanel(ctx, v, p, form),
		gosx.El("details", gosx.El("summary", gosx.Text("Range editing")), gosx.El("div", gosx.Attrs(gosx.Attr("class", "editor-fields")), rangeEdit), gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Copy writes the selected steps at the destination. Rotate shifts within the range; transpose changes note pitches. Each operation has one Undo entry."))))
	var phraseNotice gosx.Node = gosx.Fragment()
	if usesPhrase {
		phraseNotice = gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("This pattern uses shared phrases. Editing a cell expands its phrase uses locally; the shared phrases and other patterns keep their music."))
	}
	if shell {
		return ui.Panel(ui.PanelProps{ID: "patterns", Title: "Pattern editor"}, toolbar, roll, phraseNotice)
	}
	return ui.Panel(ui.PanelProps{ID: "patterns", Title: "Pattern editor", Description: "Reusable patterns, precise notes, and source-backed dynamics."}, s.patternCreation(ctx, v, csrf, ""), gosx.El("div", gosx.Attrs(gosx.Attr("class", "pattern-editor")), gosx.El("nav", gosx.Attrs(gosx.Attr("class", "pattern-library"), gosx.Attr("aria-label", "Pattern library")), gosx.Fragment(library...)), roll), phraseNotice, s.patternManagement(ctx, v, csrf, p))
}

func (s *studioApp) clipToolbar(ctx *server.Context, v workspace, csrf string, p project.Pattern, library []gosx.Node, shared, facts, preview, tools gosx.Node) gosx.Node {
	q := ctx.Request.URL.Query()
	picker := gosx.El("details", gosx.Attrs(gosx.Attr("class", "clip-picker"), gosx.Attr("name", "clip-toolbar")), gosx.El("summary", gosx.Text(p.ID+" · "+p.Kind)), gosx.El("nav", gosx.Attrs(gosx.Attr("class", "pattern-library clip-menu-content"), gosx.Attr("aria-label", "Pattern library")), gosx.Fragment(library...)))
	tools = gosx.Fragment(tools, clipCodeLink(v, q, p), clipOverdubForm(v, csrf, q, p.ID))
	if track := q.Get("track"); v.Project.Edition == 2 && overdubCapableTrack(v.Project, track) {
		tools = gosx.Fragment(tools, visualSamplerLink(v.Project, ctx.Request.URL.RequestURI(), track))
	}
	var notice gosx.Node = gosx.Fragment()
	if strings.Contains(p.ID, ".") {
		notice = gosx.El("span", gosx.Attrs(gosx.Attr("class", "clip-library-notice")), gosx.Text("Library pattern "), gosx.El("a", gosx.Attrs(gosx.Attr("href", "#pattern-variation")), gosx.Text("Make a variation to edit")))
	}
	return gosx.El("div", gosx.Attrs(gosx.Attr("class", "clip-toolbar")), picker, shared, facts, notice, preview, tools, gosx.El("span", gosx.Attrs(gosx.Attr("class", "clip-toolbar-spacer"))), s.patternCreation(ctx, v, csrf, "", true), patternMachineLink(q.Get("track"), p.ID, q.Get("scene")), s.patternManagement(ctx, v, csrf, p, true))
}

func rollButton(step int, label, text, gridLine string, note *project.Step, active, held, selected bool, ref string, lastCell bool) gosx.Node {
	class := "roll-cell"
	if active && note != nil && note.Accent {
		text = "◆"
	}
	if active && note != nil && note.Slide {
		text = "↗"
	}
	if held {
		label += ", held"
	}
	attrs := gosx.Attrs(gosx.Attr("class", class), gosx.Attr("type", "submit"), gosx.Attr("name", "step"), gosx.Attr("value", strconv.Itoa(step)), gosx.Attr("aria-label", label), gosx.Attr("aria-pressed", active), gosx.Attr("data-active", active), gosx.Attr("data-selected", selected))
	if held {
		attrs = append(attrs, gosx.Attr("data-held", "true"))
	}
	if gridLine != "" {
		attrs = append(attrs, gosx.Attr("data-grid-line", gridLine))
	}
	if ref != "" {
		attrs = append(attrs, gosx.Attr("data-roll-note", ref), gosx.Attr("data-roll-end", lastCell))
	}
	if active && note != nil {
		attrs = append(attrs, gosx.Attr("title", fmt.Sprintf("Velocity %d · ratchet %d · chance %d%%", note.Velocity, note.Ratchet, note.Probability)), gosx.Attr("style", fmt.Sprintf("--velocity:%g", float64(note.Velocity)/127)))
	}
	return gosx.El("button", attrs, gosx.Text(text))
}

func (s *studioApp) stepInspector(ctx *server.Context, p project.Pattern, step int, lane, revision string, key project.Key, form func(string, ...gosx.Node) gosx.Node) gosx.Node {
	mode, pitch, velocity := "rest", 60, "x"
	var note *project.Step
	if p.Kind == "drums" && len(p.Lanes[lane]) >= step {
		note = p.Lanes[lane][step-1]
	} else if p.Kind != "drums" && len(p.Data) >= step {
		note = p.Data[step-1]
	}
	ratchet, chance, accent, slide := 1, 100, false, false
	if note != nil {
		mode, pitch, ratchet, chance, accent, slide = "note", int(note.Note), int(note.Ratchet), int(note.Probability), note.Accent, note.Slide
		if note.Tie {
			mode = "tie"
			pitch = 60
			for i := step - 2; i >= 0; i-- {
				if prior := p.Data[i]; prior != nil && !prior.Tie {
					pitch = int(prior.Note)
					break
				}
			}
		}
		if p.Kind == "drums" {
			mode = "hit"
			switch note.Velocity {
			case 127:
				velocity = "X"
			case 100:
			default:
				velocity = strconv.Itoa(int(note.Velocity) / 14)
			}
		}
	}
	values := map[string]string{"mode": mode, "pitch": strconv.Itoa(pitch), "velocity": velocity, "ratchet": strconv.Itoa(ratchet), "chance": strconv.Itoa(chance)}
	articulationFailed := false
	if state := action.States(ctx.Request)["pattern"]; !state.OK() && state.Value("revision") == revision && state.Value("action") == "step" && state.Value("pattern") == p.ID && state.Value("step") == strconv.Itoa(step) && state.Value("lane") == lane {
		articulationFailed = true
		for key := range values {
			values[key] = state.Value(key)
		}
		accent, slide = state.Value("accent") == "on", state.Value("slide") == "on"
	}
	children := []gosx.Node{hidden("action", "step"), hidden("pattern", p.ID), hidden("step", strconv.Itoa(step)), hidden("lane", lane)}
	if p.Kind == "drums" {
		children = append(children, field("Step type", selectInput("mode", values["mode"], []string{"rest", "hit"})), field("Velocity", selectInput("velocity", values["velocity"], []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "x", "X"})))
	} else {
		pitchLabel := "MIDI pitch"
		if note != nil && len(note.Notes) > 0 {
			pitchLabel = "First pitch (moves whole voicing)"
		}
		children = append(children, field("Step type", selectInput("mode", values["mode"], []string{"rest", "note", "tie"})), field(pitchLabel, numberInput("pitch", values["pitch"], "0", "127")), field("Accent", checkInput("accent", accent)), field("Slide", checkInput("slide", slide)))
	}
	children = append(children, field("Ratchet", numberInput("ratchet", values["ratchet"], "1", "8")), field("Chance (%)", numberInput("chance", values["chance"], "1", "100")), submit("", "", "Save step"), gridFormStatus(ctx, p.ID, "step"))
	title := fmt.Sprintf("Step %d", step)
	if lane != "" {
		title += " · " + strings.ToUpper(lane)
	}
	articulation := form("pattern", children...)
	if p.Kind == "notes" {
		articulation = gosx.El("details", gosx.Attrs(gosx.Attr("class", "pattern-management"), gosx.Attr("data-gosx-key", "step-articulation"), gosx.Attr("open", articulationFailed || ctx.Request.URL.Path == "/studio")), gosx.El("summary", gosx.Text("Articulation")), articulation)
	}
	var velocityEdit gosx.Node = gosx.Fragment()
	if ref, ok := gridVelocityRef(p, step-1); ok && !strings.Contains(p.ID, ".") {
		label := "Note velocity"
		if len(p.Data[step-1].Notes) > 1 {
			label = "Chord velocity"
		}
		velocityEdit = gridVelocityForm(form, p.ID, step, ref, field(label, wholeInput("velocity", ref.Velocity, 1, 127)), submit("", "", "Set velocity"))
	}
	return gosx.El("section", gosx.Attrs(gosx.Attr("class", "step-inspector"), gosx.Attr("id", "step-inspector")), gosx.El("h3", gosx.Text(title)), articulation, velocityEdit, s.chordEditor(ctx, p, step, revision, key, form))
}

func nextPatternName(p *project.Project, id string) string {
	id = strings.ReplaceAll(id, ".", "-")
	if len(id) > 52 {
		id = id[:52]
	}
	for n := 2; ; n++ {
		candidate := fmt.Sprintf("%s-%d", id, n)
		found := false
		for _, pattern := range p.Patterns {
			found = found || pattern.ID == candidate
		}
		for _, clip := range p.Clips {
			found = found || clip.Name == candidate
		}
		if !found {
			return candidate
		}
	}
}
