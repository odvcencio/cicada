package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/kernel/expression"
	"m31labs.dev/cicada/kernel/voice/keyboard"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/workstation/control"
	"m31labs.dev/cicada/workstation/ui"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/action"
	"m31labs.dev/gosx/engine"
	"m31labs.dev/gosx/server"
	"m31labs.dev/gosx/session"
)

func articulationSelect(attrs gosx.AttrList, value string, techniques []string) gosx.Node {
	if value == "" {
		value = "sustain"
	}
	var choices []gosx.Node
	for i, name := range []string{"sustain", "legato", "staccato", "pizzicato", "spiccato", "tremolo"} {
		option := gosx.Attrs(gosx.Attr("value", name), gosx.Attr("selected", value == name))
		if i >= 3 {
			// Keep a saved technique visible if the pack has gone missing.
			if value != name && !slices.Contains(techniques, name) {
				continue
			}
			option = append(option, gosx.BoolAttr("data-recorded"))
		}
		choices = append(choices, gosx.El("option", option, gosx.Text(strings.ToUpper(name[:1])+name[1:])))
	}
	return gosx.El("select", append(attrs, gosx.Attr("aria-label", "Articulation")), gosx.Fragment(choices...))
}

func (s *studioApp) liveAction(ctx *action.Context) error {
	if err := actionValues(ctx); err != nil {
		return err
	}
	f := ctx.FormData
	sequence, e := strconv.ParseUint(f["sequence"], 10, 64)
	if e != nil || sequence == 0 || len(f["lease"]) < 8 || len(f["lease"]) > 96 {
		return action.Validation("live mount lease and sequence are required", nil, nil)
	}
	identity := sha256.Sum256([]byte(workspaceOwner(ctx.Request) + ":" + f["lease"]))
	request := map[string]any{"owner": hex.EncodeToString(identity[:]), "sequence": sequence, "release": f["type"] == "release"}
	var messages []map[string]string
	if f["type"] == "input-batch" {
		if err := json.Unmarshal([]byte(f["messages"]), &messages); err != nil || len(messages) == 0 || len(messages) > 64 {
			return action.Validation("live input batch needs 1 to 64 messages", nil, nil)
		}
	} else if f["type"] != "release" && f["type"] != "heartbeat" {
		messages = []map[string]string{f}
	}
	if f["type"] == "heartbeat" {
		request["ping"] = true
	}
	var payload []any
	for _, message := range messages {
		p, err := liveMessage(message)
		if err != nil {
			return err
		}
		payload = append(payload, p)
	}
	if len(payload) > 0 {
		request["messages"] = payload
	}
	if err := s.backend.call(ctx.Request.Context(), http.MethodPost, "/api/live", request, nil); err != nil {
		return domainActionError(err)
	}
	ctx.FormData = nil
	if !action.WantsJSON(ctx.Request) {
		ctx.RedirectBackWithMessage("/?panel=live", "")
		return nil
	}
	return ctx.Success("", nil)
}

func liveMessage(f map[string]string) (map[string]any, error) {
	p := map[string]any{"type": f["type"], "track": f["track"], "address": f["address"]}
	switch f["type"] {
	case "note", "note-expression", "note-group", "group-expression", "note-vibrato":
		if f["type"] == "note-group" || f["type"] == "group-expression" {
			id, err := strconv.ParseUint(f["groupId"], 10, 64)
			if err != nil || id == 0 {
				return nil, action.Validation("shared group identity must be a positive integer", nil, nil)
			}
			p["groupId"] = strconv.FormatUint(id, 10)
		}
		if f["type"] != "group-expression" && (f["noteId"] != "" || f["type"] == "note-expression" || f["type"] == "note-group") {
			id, e := integer(f, "noteId")
			if e != nil || id < 1 || id > 65534 {
				return nil, action.Validation("note identity must be 1 to 65534", nil, nil)
			}
			p["noteId"] = id
		}
		if f["type"] == "note-group" {
			break
		}
		if f["type"] == "note-vibrato" {
			depth, depthErr := finiteNumber(f, "depth")
			rate, rateErr := finiteNumber(f, "rate")
			note, noteErr := integer(f, "note")
			if depthErr != nil || rateErr != nil || depth < 0 || depth > 9600 || rate < 0 || rate > 100 ||
				f["noteId"] == "" && (noteErr != nil || note < 0 || note > 127) {
				return nil, action.Validation("vibrato needs a note identity or pitch, depth in cents, and rate in Hz", nil, nil)
			}
			p["depth"], p["rate"] = depth, rate
			if f["noteId"] == "" {
				p["note"] = note
			}
			break
		}
		if f["type"] == "note-expression" || f["type"] == "group-expression" {
			for _, field := range []struct {
				key       string
				low, high float64
			}{{"pitchCents", -9600, 9600}, {"pressure", 0, 1}, {"timbre", 0, 1}} {
				n, e := finiteNumber(f, field.key)
				if e != nil || n < field.low || n > field.high {
					return nil, action.Validation("invalid note controller "+field.key, nil, nil)
				}
				p[field.key] = n
			}
			break
		}
		for _, key := range []string{"note", "velocity"} {
			n, e := integer(f, key)
			if e != nil || n < 0 || n > 127 {
				return nil, action.Validation(key+" must be 0 to 127", nil, nil)
			}
			p[key] = n
		}
		on, e := strconv.ParseBool(f["on"])
		if e != nil {
			return nil, action.Validation("note state must be true or false", nil, nil)
		}
		p["on"] = on
		if style := f["articulation"]; style != "" {
			if _, ok := expression.ParsePerformanceArticulation(style); !ok {
				return nil, action.Validation(expression.PerformanceChoices, nil, nil)
			}
			p["articulation"] = style
		}
	case "param":
		if f["value"] == "off" {
			p["value"] = nil
		} else {
			n, e := finiteNumber(f, "value")
			if e != nil {
				return nil, action.Validation(e.Error(), nil, nil)
			}
			p["value"] = n
		}
	case "macro":
		n, err := finiteNumber(f, "value")
		if err != nil || n < 0 || n > 1 || f["address"] == "" {
			return nil, action.Validation("macro needs a name and a value from 0 to 1", nil, nil)
		}
		p["value"] = n
	case "mute", "solo":
		on, e := strconv.ParseBool(f["on"])
		if e != nil {
			return nil, action.Validation("state must be true or false", nil, nil)
		}
		p["on"] = on
	case "loudness-reset":
	default:
		return nil, action.Validation("unsupported live command", nil, nil)
	}
	return p, nil
}

func domainActionError(err error) error {
	var unknown *writeUnknownError
	if errors.As(err, &unknown) {
		return action.Error(http.StatusBadGateway, unknown.Error())
	}
	var failure *backendError
	if errors.As(err, &failure) {
		return action.Error(failure.Status, failure.Message)
	}
	return action.Error(http.StatusServiceUnavailable, err.Error())
}

func (s *studioApp) previewNotes(ctx *action.Context) error {
	if err := actionValues(ctx); err != nil {
		return err
	}
	var takes []control.Recording
	if err := json.Unmarshal([]byte(ctx.FormData["recordings"]), &takes); err != nil {
		return action.Validation("recordings must contain a valid note take", nil, nil)
	}
	if err := control.ValidateRecordings(takes); err != nil {
		return action.Validation(err.Error(), nil, nil)
	}
	data, _ := json.Marshal(takes)
	var key string
	if s.notes != nil {
		saved, err := s.saveNoteCheckpoint(ctx, "ready", takes)
		if err != nil {
			return err
		}
		key = saved.ID
		s.cacheNoteDraft(saved, workspaceOwner(ctx.Request))
	} else {
		var err error
		key, err = s.storeDraft(string(data), ctx.FormData["revision"], workspaceOwner(ctx.Request), "notes")
		if err != nil {
			return err
		}
		s.draftMu.Lock()
		d := s.drafts[key]
		d.SourceRevision = ctx.FormData["source_revision"]
		d.Generation = ctx.FormData["generation"]
		s.drafts[key] = d
		s.draftMu.Unlock()
	}
	session.Current(ctx.Request).Set("note-preview", key)
	if takes[0].Loop == nil {
		s.checkNoteDraft(ctx, key, ctx.FormData["revision"], ctx.FormData["source_revision"], takes)
	}
	ctx.FormData = nil
	if action.WantsJSON(ctx.Request) {
		return ctx.Success("Take retained for review.", map[string]string{"takeId": key})
	}
	ctx.RedirectBackWithMessage("/?panel=live&notePreview="+key, "Take retained for review.")
	return nil
}

func (s *studioApp) commitNotes(ctx *action.Context) error {
	store := session.Current(ctx.Request)
	key := ctx.FormData["takeId"]
	if key == "" {
		key = store.String("note-preview")
	}
	if ctx.FormData["intent"] == "discard" {
		if d, ok := s.draft(key, workspaceOwner(ctx.Request)); ok && s.notes != nil && d.SavedNoteID != "" {
			if err := s.notes.archive(d.Owner, d.SavedNoteID, "discarded"); err != nil {
				return err
			}
		}
		s.draftMu.Lock()
		delete(s.drafts, key)
		s.draftMu.Unlock()
		store.Delete("note-preview")
		if from, ok := shellOrigin(ctx.Request); ok && from.Query().Get("clipPass") != "" {
			q := from.Query()
			q.Del("notePreview")
			q.Del("armPass")
			ctx.RedirectWithMessage("/studio?"+q.Encode(), "Pass discarded.")
			return nil
		}
		ctx.RedirectBackWithMessage("/?panel=live", "Note take discarded.")
		return nil
	}
	d, ok := s.draft(key, workspaceOwner(ctx.Request))
	if !ok || d.Kind != "notes" {
		return action.Validation("No retained note take is available.", nil, nil)
	}
	var takes []control.Recording
	if err := json.Unmarshal([]byte(d.Source), &takes); err != nil {
		return err
	}
	intent := ctx.FormData["intent"]
	if (intent == "overdub") != (len(takes) == 1 && takes[0].Loop != nil) {
		return action.Validation("Choose the commit action for this type of take.", nil, nil)
	}
	if intent == "check" {
		s.checkNoteDraft(ctx, key, ctx.FormData["revision"], ctx.FormData["source_revision"], takes)
		ctx.RedirectBackWithMessage("/?panel=live", "Pattern check updated. Your performance is unchanged.")
		return nil
	}
	revision, sourceRevision := d.Revision, d.SourceRevision
	generation := d.Generation
	if intent == "rebase" || intent == "played" {
		revision = ctx.FormData["revision"]
		sourceRevision = ctx.FormData["source_revision"]
		generation = ctx.FormData["generation"]
	}
	timing := "grid"
	if intent == "played" {
		timing = "played"
	}
	message := "Recorded notes committed. Undo restores the previous patterns."
	var name string
	if intent == "overdub" {
		var err error
		name, err = s.keepOverdub(ctx, d, takes[0])
		if err != nil {
			return err
		}
		message = "Overdub kept on " + name + ". Undo removes the layer."
	} else if err := s.backend.call(ctx.Request.Context(), http.MethodPost, "/api/record", map[string]any{"revision": revision, "source_revision": sourceRevision, "generation": generation, "timing": timing, "recordings": takes}, nil); err != nil {
		return domainActionError(err)
	}
	if s.notes != nil && d.SavedNoteID != "" {
		if err := s.notes.archive(d.Owner, d.SavedNoteID, "applied"); err != nil {
			message = "Notes committed. The recovery copy could not be marked as applied; inspect your patterns before applying it again."
		}
	}
	s.draftMu.Lock()
	delete(s.drafts, key)
	s.draftMu.Unlock()
	store.Delete("note-preview")
	ctx.FormData = nil
	if name != "" {
		q := url.Values{"panel": {"patterns"}, "dock": {"clip"}, "pattern": {name}, "placement": {name}, "track": {name}, "region": {"detail"}}
		ctx.RedirectWithMessage(shellRedirect(ctx.Request, "/?"+q.Encode()), message)
		return nil
	}
	ctx.RedirectBackWithMessage("/?panel=live", message)
	return nil
}

// Keep a tab's review receipt explicit. Streaming input and poll responses may
// finish with an older cookie-session snapshot after a take is retained.
func notePreviewKey(r *http.Request) string {
	if id := r.URL.Query().Get("notePreview"); id != "" {
		if _, err := hex.DecodeString(id); err == nil && len(id) == 32 {
			return id
		}
		return ""
	}
	return session.Current(r).String("note-preview")
}

func (s *studioApp) live(ctx *server.Context, v workspace, csrf string) gosx.Node {
	return s.renderLive(ctx, v, csrf, nil)
}

func liveMacroControls(live *project.Live) gosx.Node {
	if live == nil || len(live.Macros) == 0 {
		return gosx.Fragment()
	}
	var controls []gosx.Node
	for _, macro := range live.Macros {
		input := gosx.El("input", gosx.Attrs(gosx.Attr("type", "range"), gosx.Attr("min", "0"), gosx.Attr("max", "1"), gosx.Attr("step", "0.001"), gosx.Attr("value", macro.Default), gosx.Attr("data-live-macro", macro.Name), gosx.BoolAttr("disabled")))
		label := macro.Name
		if macro.SmoothMS > 0 {
			label += " · " + strconv.FormatFloat(macro.SmoothMS, 'f', -1, 64) + " ms"
		}
		items := []gosx.Node{field(label, input)}
		for _, mapping := range macro.Mappings() {
			from, to := mapping.Endpoints()
			text := from + " → " + to
			if mapping.Curve == "exp" {
				text += " · exp"
			}
			items = append(items, gosx.El("div", gosx.Attrs(gosx.Attr("class", "macro-destination")),
				gosx.El("span", gosx.Text(mapping.Target)), gosx.El("span", gosx.Text(text))))
		}
		controls = append(controls, gosx.El("div", gosx.Attrs(gosx.Attr("class", "live-macro")), gosx.Fragment(items...)))
	}
	return gosx.El("section", gosx.El("h3", gosx.Text("Macros")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "live-macros")), gosx.Fragment(controls...)))
}

func (s *studioApp) renderLive(ctx *server.Context, v workspace, csrf string, place *project.Placement) gosx.Node {
	if v.Project == nil {
		return failure(fmt.Errorf("save a valid score before live performance"))
	}
	var pitched, drums, targets []string
	var recordingTracks []project.Track
	trackPatterns := project.RecordingPatternChoices(v.Project)
	libraryPatterns := map[string]bool{}
	for _, pattern := range v.Project.Patterns {
		libraryPatterns[pattern.ID] = true
	}
	expressionTracks := map[string]bool{}
	packTracks := map[string]bool{}
	for _, t := range v.Project.Tracks {
		canRecord := false
		authored := false
		for _, voice := range v.Project.Instruments {
			authored = authored || voice.ID == t.Kind
		}
		sampler, pack := false, false
		for _, voice := range v.Project.Samplers {
			sampler = sampler || voice.Name == t.Kind && voice.Pack == ""
			pack = pack || voice.Name == t.Kind && voice.Pack != ""
		}
		if authored || sampler || pack || t.Kind == "acid" || t.Kind == "piano" || t.Kind == "wavetable" || t.Kind == "granular" || keyboard.ID(t.Kind) != 0 {
			canRecord = true
			pitched = append(pitched, t.ID)
			expressionTracks[t.ID] = authored || sampler || t.Kind == "acid"
			if pack {
				packTracks[t.ID] = true
			}
		}
		if t.Kind == "drums" {
			canRecord = true
			drums = append(drums, t.ID)
		}
		for _, k := range v.Project.Kits {
			if k.ID == t.Kind {
				canRecord = true
				drums = append(drums, t.ID)
			}
		}
		if canRecord {
			recordingTracks = append(recordingTracks, t)
		}
		targets = append(targets, "stop-track:"+t.ID)
		for _, slot := range t.Slots {
			if slot != nil {
				delete(libraryPatterns, *slot)
				targets = append(targets, "slot:"+t.ID+":"+*slot)
			}
		}
	}
	for _, scene := range v.Project.Scenes {
		targets = append(targets, "scene:"+scene.ID)
	}
	targets = append(targets, "transport:play", "transport:stop")
	var params struct {
		Registry []struct {
			ID   string `json:"id"`
			Live bool   `json:"live"`
		} `json:"registry"`
		Addresses []struct {
			Address string `json:"address"`
			Param   string `json:"param"`
		} `json:"addresses"`
	}
	if err := s.backend.call(ctx.Request.Context(), http.MethodGet, "/api/params", nil, &params); err == nil {
		live := map[string]bool{}
		for _, d := range params.Registry {
			live[d.ID] = d.Live
		}
		for _, a := range params.Addresses {
			if live[a.Param] {
				targets = append(targets, "param:"+a.Address)
			}
		}
	}
	var keys []gosx.Node
	var octaveSelect gosx.Node = gosx.Fragment()
	if len(pitched) > 0 {
		var octaves []gosx.Node
		for octave := -1; octave <= 8; octave++ {
			octaves = append(octaves, gosx.El("option", gosx.Attrs(gosx.Attr("value", octave), gosx.Attr("selected", octave == 3)), gosx.Text(fmt.Sprintf("C%d–C%d", octave, octave+1))))
		}
		octaveSelect = field("Keyboard octave", gosx.El("select", gosx.Attrs(gosx.BoolAttr("data-live-octave"), gosx.BoolAttr("data-studio-view-control")), gosx.Fragment(octaves...)))
		for i, key := range []string{"a", "w", "s", "e", "d", "f", "t", "g", "y", "h", "u", "j", "k"} {
			pitch := 48 + i
			name := noteName(pitch)
			class := ""
			if strings.Contains(name, "♯") {
				class = "sharp"
			}
			keys = append(keys, gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.BoolAttr("disabled"), gosx.Attr("class", class), gosx.Attr("data-live-key", key), gosx.Attr("data-live-note", pitch), gosx.Attr("aria-label", fmt.Sprintf("%s, note %d, keyboard %s", name, pitch, key))), gosx.El("span", gosx.Text(name)), gosx.El("small", gosx.Text(key))))
		}
	}
	var pads []gosx.Node
	drumLabels := [...]string{"Kick", "Snare", "Closed hat", "Open hat", "Clap", "Rim", "Low tom", "Mid tom", "High tom", "Cowbell", "Crash"}
	if len(drums) > 0 {
		for _, n := range []int{36, 38, 42, 46, 39, 37, 41, 45, 48, 56, 49} {
			lane, _ := edit.GMDrumLane(n)
			name := drumLabels[lane]
			pads = append(pads, gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.BoolAttr("disabled"), gosx.Attr("data-live-drum", n), gosx.Attr("aria-label", fmt.Sprintf("%s, General MIDI drum %d", name, n))), gosx.El("span", gosx.Text(name)), gosx.El("small", gosx.Text(strconv.Itoa(n)))))
		}
	}
	_, meterOff := meterNotice(v.Project.Meter)
	button := func(id, label string) gosx.Node {
		return gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("disabled", id == "record" || id == "overdub" || id == "finish"), gosx.Attr("data-record-unavailable", (id == "record" || id == "overdub") && meterOff), gosx.Attr("data-live-control", id)), gosx.Text(label))
	}
	patternsFor := func(tracks []string) gosx.Node {
		var choices []gosx.Node
		if len(tracks) > 0 {
			for _, id := range trackPatterns[tracks[0]] {
				label := id
				if libraryPatterns[id] {
					label += " · library"
				}
				choices = append(choices, gosx.El("option", gosx.Attrs(gosx.Attr("value", id)), gosx.Text(label)))
			}
		}
		return gosx.Fragment(choices...)
	}
	// The Go/WASM surface retains its existing selector hook; the pitched
	// targets include the piano, modeled keyboards, authored mono/poly graphs and acid.
	viewSelect := func(hook string, choices gosx.Node) gosx.Node {
		return gosx.El("select", gosx.Attrs(gosx.Attr(hook, ""), gosx.BoolAttr("data-studio-view-control")), choices)
	}
	group := func(label string, tracks []string, trackHook, patternHook, trackLabel, patternLabel string) gosx.Node {
		attrs := gosx.Attrs(gosx.Attr("class", "live-target-group"))
		if len(tracks) == 0 {
			attrs = append(attrs, gosx.BoolAttr("hidden"))
		}
		selectTarget := func(hook, name string, choices gosx.Node) gosx.Node {
			return gosx.El("select", gosx.Attrs(gosx.Attr(hook, ""), gosx.BoolAttr("data-studio-view-control"), gosx.Attr("aria-label", name)), choices)
		}
		return gosx.El("div", attrs, gosx.El("span", gosx.Text(label+" play")), selectTarget(trackHook, trackLabel, options(tracks)), gosx.El("span", gosx.Text("into")), selectTarget(patternHook, patternLabel, patternsFor(tracks)))
	}
	overdubLabel, finishLabel := "Record into loop", "Finish note take"
	if place != nil {
		overdubLabel, finishLabel = "Record another pass", "Finish pass"
	}
	var packControls gosx.Node = gosx.Fragment()
	if len(packTracks) != 0 {
		track := pitched[0]
		if place != nil {
			track = place.Track
		}
		var techniques []string
		for _, names := range v.PackArticulations {
			techniques = append(techniques, names...)
		}
		packControls = gosx.El("div", gosx.Attrs(gosx.BoolAttr("data-live-pack-expression"), gosx.Attr("hidden", !packTracks[track])),
			field("Articulation", articulationSelect(gosx.Attrs(gosx.BoolAttr("data-live-articulation"), gosx.BoolAttr("data-studio-view-control")), "", techniques)),
			field("Vibrato depth · cents", gosx.El("input", gosx.Attrs(gosx.Attr("type", "range"), gosx.Attr("min", 0), gosx.Attr("max", 60), gosx.Attr("value", 0), gosx.BoolAttr("data-live-vibrato"), gosx.BoolAttr("data-studio-view-control")))))
	}
	controls := gosx.El("div", gosx.Attrs(gosx.Attr("class", "actions live-targets")), group("Keys", pitched, "data-live-acid", "data-live-pattern", "Keys play: pitched track", "Keys play into: pitched pattern"), group("Pads", drums, "data-live-drums", "data-live-drumpattern", "Pads play: drum track", "Pads play into: drum pattern"), octaveSelect, packControls, button("overdub", overdubLabel), button("record", "Record notes"), button("finish", finishLabel), button("panic", "Release notes"), button("midi", "Enable MIDI"))
	var quantize []gosx.Node
	for _, q := range []struct{ value, label string }{{"-1", "Score default"}, {"1", "Next beat"}, {"2", "Next bar"}, {"5", "1 bar"}, {"6", "2 bars"}, {"8", "4 bars"}} {
		quantize = append(quantize, gosx.El("option", gosx.Attrs(gosx.Attr("value", q.value), gosx.Attr("selected", q.value == "-1")), gosx.Text(q.label)))
	}
	var midiModes []gosx.Node
	drumTracks := map[string]bool{}
	for _, track := range drums {
		drumTracks[track] = true
	}
	for _, mode := range []struct{ value, label string }{{"auto", "Auto · follow controller"}, {"lower", "MPE · lower zone"}, {"upper", "MPE · upper zone"}} {
		midiModes = append(midiModes, gosx.El("option", gosx.Attrs(gosx.Attr("value", mode.value)), gosx.Text(mode.label)))
	}
	midi := gosx.El("div", gosx.Attrs(gosx.Attr("class", "actions")), field("Note expression", viewSelect("data-live-midimode", gosx.Fragment(midiModes...))), field("Learn target", viewSelect("data-live-target", options(targets))), field("MIDI launch timing", viewSelect("data-live-quantize", gosx.Fragment(quantize...))), button("learn", "Learn next input"), button("clear", "Clear browser mappings"))
	var midiPorts gosx.Node = gosx.Fragment()
	if v.Project.MIDI != nil && len(v.Project.MIDI.Ports) > 0 {
		midiPorts = gosx.El("div", gosx.Attrs(gosx.Attr("class", "actions")), field("Score MIDI port", viewSelect("data-live-port", options(v.Project.MIDI.Ports))), field("Device on this machine", viewSelect("data-live-device", gosx.El("option", gosx.Attrs(gosx.Attr("value", "")), gosx.Text("Enable MIDI to see devices")))), button("bind", "Bind device"), button("reload-ports", "Reload bindings"))
	}
	var preview gosx.Node = gosx.Fragment()
	macros := liveMacroControls(v.Project.Live)
	previewKey := notePreviewKey(ctx.Request)
	d, hasReview := s.draft(previewKey, workspaceOwner(ctx.Request))
	hasReview = hasReview && d.Kind == "notes"
	if hasReview {
		preview = s.noteTakeReview(v, csrf, previewKey, d)
	} else {
		previewKey = ""
	}
	propsFields := map[string]any{"csrf": csrf, "revision": v.Revision, "bpm": float64(v.Project.TempoMilli) / 1000, "meter": meterName(v.Project.Meter), "trackPatterns": trackPatterns, "libraryPatterns": libraryPatterns, "expressionTracks": expressionTracks, "nativeMIDI": runtime.GOOS == "darwin", "preview": previewKey, "persistentNotes": s.notes != nil, "portableMIDI": v.Project.MIDI, "drumTracks": drumTracks}
	if len(packTracks) > 0 {
		propsFields["packTracks"] = packTracks
		propsFields["packArticulations"] = v.PackArticulations
	}
	if place != nil {
		propsFields["overdubTrack"], propsFields["overdubPlacement"] = place.Track, place.ID
		propsFields["armOverdub"] = consumeClipArm(ctx.Request) && !hasReview
	}
	props, _ := json.Marshal(propsFields)
	// SSR controls are the engine's owned subtree. GoSX can preserve that
	// subtree when props are unchanged without retaining detached listeners.
	destination := func(hook string, tracks []string) gosx.Node {
		name := "—"
		if len(tracks) > 0 {
			name = tracks[0]
		}
		return gosx.El("span", gosx.Attrs(gosx.Attr(hook, "")), gosx.Text(name))
	}
	header := gosx.El("div", gosx.Attrs(gosx.Attr("class", "live-input-heading")), gosx.Text("Live input · "), destination("data-live-destination-pitched", pitched), gosx.Text(" · "), destination("data-live-destination-drums", drums), gosx.Text(" · "), gosx.El("span", gosx.Attrs(gosx.Attr("data-live-midi-state", "")), gosx.Text("MIDI off")))
	midiSetup := gosx.El("details", gosx.Attrs(gosx.Attr("data-live-midi-setup", "")), gosx.El("summary", gosx.Text("MIDI setup")), midi, midiPorts, gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Declare a logical MIDI port in the score and bind a device on this machine to save learned mappings with the score. Without a MIDI block, learned mappings stay in this browser. Edit score mappings in Code.")), gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Bend, pressure and timbre follow individual held notes on authored synths, and acid follows bend. The piano and the modeled keyboards play notes without gestures. Auto keeps ordinary keyboard bend ranges and follows MPE setup messages; choose a zone when your controller does not send setup. Sustain holds notes until pedal release.")))
	reason, _ := meterNotice(v.Project.Meter)
	var midiMessage gosx.Node = gosx.Fragment()
	if place != nil {
		midiMessage = gosx.El("span", gosx.Attrs(gosx.BoolAttr("data-live-midi-message"), gosx.Attr("role", "status"), gosx.Attr("class", "muted")))
	}
	content := gosx.Fragment(macros, header, controls, gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text(reason)), gosx.El("div", gosx.Attrs(gosx.Attr("class", "live-keyboard")), gosx.Fragment(keys...)), gosx.El("div", gosx.Attrs(gosx.Attr("class", "live-drums")), gosx.Fragment(pads...)), midiSetup, gosx.El("p", gosx.Attrs(gosx.Attr("data-live-status", ""), gosx.Attr("role", "status")), gosx.Text("Live input requires a browser with WebAssembly enabled.")), midiMessage, gosx.El("ul", gosx.Attrs(gosx.Attr("data-live-mappings", ""))))
	surface := meterEngine(ctx, engine.Config{Name: "CicadaLive", Kind: engine.KindSurface, MountID: "cicada-live", Runtime: engine.RuntimeGoWASM, Props: props, Capabilities: []engine.Capability{engine.CapFetch, engine.CapKeyboard, engine.CapPointer, engine.CapStorage}, RequiredCapabilities: []engine.Capability{engine.CapWASM, engine.CapFetch}}, content)
	if place != nil {
		meter := v.Project.MeterMap()
		caption := fmt.Sprintf("%s · %s to %s", place.Track, performancePosition(meter, place.AtTick), performancePosition(meter, place.AtTick+place.LengthTicks))
		exit := gosx.El("a", gosx.Attrs(gosx.Attr("href", clipPassExit(ctx.Request.URL.Query())), gosx.Attr("class", "button-link clip-pass-exit")), gosx.Text("Back to clip"))
		return gosx.El("div", gosx.Attrs(gosx.BoolAttr("data-clip-pass"), gosx.Attr("data-pass-review", hasReview)),
			ui.Panel(ui.PanelProps{ID: "live", Title: "Record over clip", Description: caption}, surface, preview, exit))
	}
	return ui.Panel(ui.PanelProps{ID: "live", Title: "Live performance", Description: "Play with typing keys, a MIDI controller, or the on-screen keyboard."},
		s.liveLaunch(v, csrf, ctx.Request.URL.Path == "/studio"), surface, s.morphControls(v, csrf), s.hostedMacroControls(ctx, v, csrf),
		gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted"), gosx.BoolAttr("data-live-destination-hint")), gosx.Text("Choose a pattern on this track or an unused compatible pattern from the library. Keeping a take replaces that pattern; unused patterns stay in the library until you arrange or assign them.")),
		s.patternCreationForTracks(ctx, v, csrf, "", recordingTracks, true, ""), preview, s.noteRecovery(v, csrf, workspaceOwner(ctx.Request), previewKey, ctx.Request.URL.Query().Get("noteHistory") == "on"))
}

// Validate through the same native edit service that will commit the take.
// A failed check never replaces or discards the retained performance.
func (s *studioApp) checkNoteDraft(ctx *action.Context, key, revision, sourceRevision string, takes []control.Recording) {
	data, _ := json.Marshal(takes)
	var recordings []edit.Recording
	err := json.Unmarshal(data, &recordings)
	for _, timing := range []string{"grid", "played"} {
		var result struct{ Valid bool }
		checkErr := err
		if checkErr == nil {
			checkErr = s.backend.call(context.WithValue(ctx.Request.Context(), expectedProjectSourcesKey{}, sourceRevision), http.MethodPost, "/api/intents", edit.Envelope{Version: edit.EnvelopeVersion, Revision: revision, DryRun: true, Intents: []edit.Intent{&edit.RecordTake{Timing: timing, Recordings: recordings}}}, &result)
		}
		message := ""
		if checkErr != nil {
			message = checkErr.Error()
		} else if !result.Valid {
			message = "The pattern check could not validate this take. Check the current patterns again."
		}
		s.draftMu.Lock()
		if d, ok := s.drafts[key]; ok && d.Owner == workspaceOwner(ctx.Request) && d.Kind == "notes" {
			if timing == "played" {
				d.PlayedCheckRevision, d.PlayedCheckError = revision, message
				d.PlayedCheckSourceRevision = sourceRevision
			} else {
				d.CheckRevision, d.CheckError = revision, message
				d.CheckSourceRevision = sourceRevision
			}
			s.drafts[key] = d
		}
		s.draftMu.Unlock()
	}
}

type liveLaunchCommand struct {
	Action   string `json:"action"`
	Scene    string `json:"scene,omitempty"`
	Track    string `json:"track,omitempty"`
	Pattern  string `json:"pattern,omitempty"`
	Revision string `json:"revision,omitempty"`
	Quantize *int   `json:"quantize,omitempty"`
}

func (s *studioApp) launchAction(ctx *action.Context) error {
	return s.mutation("/api/transport", func(f map[string]string) (any, error) {
		var command liveLaunchCommand
		if err := json.Unmarshal([]byte(f["command"]), &command); err != nil {
			return nil, fmt.Errorf("choose a valid scene or slot")
		}
		if command.Action != "launch" && command.Action != "slot" && command.Action != "trackStop" {
			return nil, fmt.Errorf("unsupported launch command")
		}
		q, err := integer(f, "quantize")
		if err != nil {
			return nil, err
		}
		if q != -1 {
			command.Quantize = &q
		}
		command.Revision = f["revision"]
		return command, nil
	})(ctx)
}

func (s *studioApp) liveLaunch(v workspace, csrf string, shell bool) gosx.Node {
	var heads, rows []gosx.Node
	button := func(label string, command liveLaunchCommand) gosx.Node {
		data, _ := json.Marshal(command)
		return submit("command", string(data), label)
	}
	timing := func() gosx.Node {
		var opts []gosx.Node
		for _, q := range []struct{ value, label string }{{"-1", "Score default"}, {"2", "Next bar"}, {"1", "Next beat"}, {"5", "1 bar"}, {"6", "2 bars"}, {"8", "4 bars"}} {
			opts = append(opts, gosx.El("option", gosx.Attrs(gosx.Attr("value", q.value)), gosx.Text(q.label)))
		}
		return field("Launch timing", gosx.El("select", gosx.Attrs(gosx.Attr("name", "quantize")), gosx.Fragment(opts...)))
	}
	// Scenes are rows and tracks are columns, as in a DAW session view. Each
	// scene's header button carries its 1-based position for the F1–F8 keys.
	tracks := v.Project.Tracks
	color := func(i int) gosx.AttrList {
		return gosx.Attrs(gosx.Attr("data-track-color", strconv.Itoa(i%trackColors)))
	}
	heads = append(heads, gosx.El("th", gosx.Attrs(gosx.Attr("scope", "col"), gosx.Attr("class", "live-scene-head")), gosx.Text("Scene")))
	for i, track := range tracks {
		heads = append(heads, gosx.El("th", append(color(i), gosx.Attr("scope", "col")), gosx.Text(track.ID)))
	}
	for index, scene := range v.Project.Scenes {
		cells := []gosx.Node{gosx.El("th", gosx.Attrs(gosx.Attr("scope", "row"), gosx.Attr("data-live-scene", strconv.Itoa(index+1))), button(scene.ID, liveLaunchCommand{Action: "launch", Scene: scene.ID}))}
		for i, track := range tracks {
			pattern := scene.Bindings[track.ID]
			if pattern == "" || pattern == "keep" {
				cells = append(cells, gosx.El("td", append(color(i), gosx.Attr("class", "live-keep")), gosx.Text("Keep")))
				continue
			}
			action, label := "slot", pattern
			if pattern == "off" {
				action, label = "trackStop", "Stop"
			}
			data, _ := json.Marshal(liveLaunchCommand{Action: action, Track: track.ID, Pattern: pattern})
			name := gosx.El("span", gosx.Attrs(gosx.Attr("class", "live-slot-name"), gosx.Attr("title", label)), gosx.Text(label))
			cells = append(cells, gosx.El("td", append(color(i), gosx.Attr("data-live-slot", pattern), gosx.Attr("data-live-track", track.ID)), gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("name", "command"), gosx.Attr("value", string(data))), name)))
		}
		rows = append(rows, gosx.El("tr", gosx.Fragment(cells...)))
	}
	if len(v.Project.Scenes) == 0 && v.Project.Arrange != nil && len(v.Project.Arrange.Placements) > 0 {
		arrange := gosx.El("a", gosx.Attrs(gosx.Attr("href", "/?panel=session")), gosx.Text("Open arrangement"))
		if shell {
			arrange = gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-gosx-command", "view.arrange")), gosx.Text("Open arrangement"))
		}
		rows = append(rows, gosx.El("tr", gosx.El("td", gosx.Attrs(gosx.Attr("class", "live-arrangement-link"), gosx.Attr("colspan", strconv.Itoa(1+len(tracks)))),
			gosx.Text("This song plays its clips from the timeline. "), arrange)))
	}
	stops := []gosx.Node{gosx.El("th", gosx.Attrs(gosx.Attr("scope", "row")), gosx.Text("Stop track"))}
	for i, track := range tracks {
		stops = append(stops, gosx.El("td", color(i), button("Stop "+track.ID, liveLaunchCommand{Action: "trackStop", Track: track.ID})))
	}
	rows = append(rows, gosx.El("tr", gosx.Attrs(gosx.Attr("class", "live-stop-row")), gosx.Fragment(stops...)))
	return gosx.El("details", gosx.Attrs(gosx.BoolAttr("open")), gosx.El("summary", gosx.Text("Live launch matrix")), gosx.El("p", gosx.Attrs(gosx.Attr("data-live-launch-status", ""), gosx.Attr("aria-live", "off")), gosx.Text("Launch scenes or individual slots while playing.")), s.form(v, csrf, "live", "launch", timing(), gosx.El("div", gosx.Attrs(gosx.Attr("class", "grid-scroll")), gosx.El("table", gosx.Attrs(gosx.Attr("aria-label", "Live launch matrix")), gosx.El("thead", gosx.El("tr", gosx.Fragment(heads...))), gosx.El("tbody", gosx.Fragment(rows...))))))
}

func options(values []string) gosx.Node {
	var nodes []gosx.Node
	for _, v := range values {
		nodes = append(nodes, gosx.El("option", gosx.Attrs(gosx.Attr("value", v)), gosx.Text(v)))
	}
	return gosx.Fragment(nodes...)
}
