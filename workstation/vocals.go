package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"m31labs.dev/cicada/host/takejournal"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/musictime"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/workstation/control"
	"m31labs.dev/cicada/workstation/ui"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/engine"
	"m31labs.dev/gosx/server"
	"m31labs.dev/gosx/session"
)

type vocalCompProjection struct {
	Elastic  bool                  `json:"elastic"`
	Track    string                `json:"track"`
	Segments []control.VocalPhrase `json:"segments"`
}

func scoreCountInLabel(p *project.Project) string {
	bars := 1
	if p != nil && p.Live != nil && p.Live.CountInBars != nil {
		bars = *p.Live.CountInBars
	}
	if bars == 0 {
		return "No count-in"
	}
	if bars == 1 {
		return "One-bar count-in"
	}
	return fmt.Sprintf("%d-bar count-in", bars)
}

type vocalLane struct {
	ID           string                  `json:"id"`
	Label        string                  `json:"label"`
	Start        int64                   `json:"start"`
	End          int64                   `json:"end"`
	Incomplete   bool                    `json:"incomplete"`
	Stamp        string                  `json:"stamp"`
	Tempo        int64                   `json:"tempo"`
	TempoChanges []musictime.TempoChange `json:"tempoChanges,omitempty"`
}

type vocalLanesProps struct {
	Revision     string                `json:"revision"`
	Meter        string                `json:"meter,omitempty"`
	End          int64                 `json:"end"`
	Selected     string                `json:"selected"`
	Start        int64                 `json:"start"`
	Stop         int64                 `json:"stop"`
	Lanes        []vocalLane           `json:"lanes"`
	Track        string                `json:"track"`
	Phrases      []control.VocalPhrase `json:"phrases"`
	GainDB       float64               `json:"gainDB"`
	AuditionMode string                `json:"auditionMode"`
	Edits        control.VocalEdits    `json:"edits"`
}

func vocalPosition(meterMap seq.MeterMap, tick int64) string {
	if tick%seq.TicksPerStep != 0 {
		return fmt.Sprintf("%dticks", tick)
	}
	bar, beat, step, _ := meterMap.Position(tick)
	return fmt.Sprintf("@%d.%d.%d", bar, beat, step)
}

func vocalPunchInput(name, value string, meterOff bool) gosx.Node {
	return gosx.El("input", gosx.Attrs(gosx.Attr("name", name), gosx.Attr("value", value), gosx.Attr("disabled", meterOff), gosx.Attr("data-meter-unavailable", meterOff)))
}

type vocalRecordingChoice struct {
	Track, Section, Passes string
}

// vocalTrack follows the recording panel's requested or default track.
func vocalTrack(v workspace, requested string) string {
	if requested != "" {
		return requested
	}
	if v.Project == nil {
		return ""
	}
	chosen := ""
	for _, track := range v.Project.Tracks {
		if track.Kind != "audio" {
			continue
		}
		if chosen == "" || track.ID == "danilo" {
			chosen = track.ID
		}
	}
	return chosen
}

func (s *studioApp) vocals(ctx *server.Context, v workspace, csrf string) gosx.Node {
	if v.Project == nil {
		return gosx.Fragment()
	}
	if v.Project.Edition != 2 {
		return ui.Panel(ui.PanelProps{ID: "vocals", Title: "Record vocals"}, gosx.El("p", gosx.Text("Vocal recording needs an edition 2 score. "), gosx.El("a", gosx.Attrs(gosx.Attr("href", "/?panel=mixer")), gosx.Text("Upgrade through Mixer")), gosx.Text(" before adding an audio track.")))
	}
	var state struct {
		control.CaptureState
		Takes []takejournal.Take    `json:"takes"`
		Comps []vocalCompProjection `json:"comps"`
	}
	if err := s.backend.call(ctx.Request.Context(), http.MethodGet, "/api/takes", nil, &state); err != nil {
		return failure(err)
	}
	p := v.Project
	var tracks []string
	for _, track := range p.Tracks {
		if track.Kind == "audio" {
			tracks = append(tracks, track.ID)
		}
	}
	var selectedRange struct {
		TakeID string `json:"takeId"`
		Start  string `json:"start"`
		End    string `json:"end"`
	}
	session.Current(ctx.Request).Decode("vocal-range", &selectedRange)
	end := int64(0)
	if p.Arrange != nil {
		for _, place := range p.Arrange.Placements {
			end = max(end, place.AtTick+place.LengthTicks)
		}
	} else {
		end = p.SongEndTick()
	}
	var lastRecording vocalRecordingChoice
	session.Current(ctx.Request).Decode("vocal-recording-range", &lastRecording)
	requestedTrack := ctx.Request.URL.Query().Get("vocalTrack")
	if requestedTrack == "" && slices.Contains(tracks, lastRecording.Track) {
		requestedTrack = lastRecording.Track
	}
	chosen := vocalTrack(v, requestedTrack)
	button := func(action, label string, disabled bool) gosx.Node {
		return gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("name", "action"), gosx.Attr("value", action), gosx.Attr("data-capture-control", action), gosx.Attr("disabled", disabled), gosx.Attr("class", map[bool]string{true: "primary", false: ""}[action == "record"])), gosx.Text(label))
	}
	active := state.Active != ""
	fullSong := gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-capture-full-song", vocalPosition(v.Project.MeterMap(), end)), gosx.Attr("disabled", active)), gosx.Text("Full song"))
	useLoop := gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.BoolAttr("data-capture-loop"), gosx.Attr("disabled", active)), gosx.Text("Use song loop"))
	defaultElastic := true
	for _, comp := range state.Comps {
		if comp.Track == chosen {
			defaultElastic = comp.Elastic
		}
	}
	followControl := field("Follow song tempo (keep pitch)", gosx.El("input", gosx.Attrs(gosx.Attr("type", "checkbox"), gosx.Attr("name", "elastic"), gosx.Attr("value", "on"), gosx.Attr("checked", defaultElastic), gosx.Attr("disabled", active))))
	returnTo := "/?panel=session"
	if ctx.Request.URL.Path == "/studio" {
		target := *ctx.Request.URL
		query := target.Query()
		query.Set("dock", "takes")
		target.RawQuery = query.Encode()
		returnTo = target.RequestURI()
	}
	meterReason, meterOff := meterNotice(p.Meter)

	var sectionPicker gosx.Node
	section, passes := ctx.Request.URL.Query().Get("recordSection"), "1"
	if section == "" && lastRecording.Track == chosen {
		section = lastRecording.Section
	}
	if p.Arrange != nil {
		options := []gosx.Node{gosx.El("option", gosx.Attrs(gosx.Attr("value", "")), gosx.Text("Custom punch range"))}
		for _, span := range p.Arrange.Sections(end) {
			if span.EndTick <= span.AtTick {
				continue
			}
			selected := span.ID == section
			if selected {
				passes = "3"
				if lastRecording.Section == section && lastRecording.Passes != "" {
					passes = lastRecording.Passes
				}
			}
			label := span.ID + " · " + vocalPosition(p.MeterMap(), span.AtTick) + " → " + vocalPosition(p.MeterMap(), span.EndTick)
			options = append(options, gosx.El("option", gosx.Attrs(gosx.Attr("value", span.ID), gosx.Attr("selected", selected)), gosx.Text(label)))
		}
		if len(options) > 1 {
			sectionPicker = field("Recording range", gosx.El("select", gosx.Attrs(gosx.Attr("name", "recordSection"), gosx.Attr("disabled", active), gosx.BoolAttr("data-studio-view-control")), gosx.Fragment(options...)))
		}
	}
	punchFields := gosx.El("div", gosx.Attrs(gosx.Attr("class", "vocal-custom-punch")), followControl,
		field("Punch in", vocalPunchInput("recordStart", "@1.1.1", meterOff)),
		field("Punch out", vocalPunchInput("recordEnd", vocalPosition(p.MeterMap(), end), meterOff)))
	controls := ui.Form(ui.FormProps{Action: "/__actions/take", CSRF: csrf, Revision: v.Revision, ReturnTo: returnTo, Class: "action-form"},
		hidden("timeline", "on"), hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation), hidden("elasticPresent", "on"),
		field("Vocal track", selectInput("track", chosen, tracks, "Vocal track")), sectionPicker, punchFields,
		field("Passes", selectInput("passes", passes, []string{"1", "2", "3", "4", "5", "6", "7", "8"}, "Passes")),
		button("record", "Record take", active || len(tracks) == 0), button("stop", "Finish take", !active), fullSong, useLoop)
	add := s.form(v, csrf, "session", "clip", hidden("action", "audio-track"), field("New vocal track", textInput("newName", "danilo")), submit("", "", "Add vocal track"))
	var audio audioState
	audioError := s.backend.call(ctx.Request.Context(), http.MethodGet, "/api/audio/config", nil, &audio)
	readiness := recordingReadiness(audio)
	idle := "Microphone and playback settings could not be checked. Open Recording setup before recording."
	var summary gosx.Node = gosx.Fragment()
	if audioError == nil {
		idle = readiness.Title + ". " + readiness.Detail
		summary = audioSummary(audio)
	}
	if len(tracks) == 0 {
		idle = "Add a vocal track in Recording setup, then choose your microphone."
	} else if readiness.Ready {
		idle = "Microphone configured. Record the full song, or set a punch range for a phrase."
	}
	setupURL := "/?panel=audio&returnTo=session&vocalTrack=" + url.QueryEscape(chosen)
	var setupControl gosx.Node = gosx.El("a", gosx.Attrs(gosx.Attr("href", setupURL), gosx.Attr("class", "button-link")), gosx.Text("Choose microphone and output"))
	if ctx.Request.URL.Path == "/studio" {
		setupControl = ui.DialogTrigger(ui.DialogTriggerProps{Target: "#audio-dialog", Controls: "audio-dialog", Label: "Choose microphone and output"})
	}
	setup := gosx.El("details", gosx.Attrs(gosx.Attr("class", "vocal-setup"), gosx.Attr("open", len(tracks) == 0 || !readiness.Ready)), gosx.El("summary", gosx.Text("Recording setup")), summary, setupControl, add)
	var guitar gosx.Node = gosx.Fragment()
	if audioError == nil && len(tracks) > 0 {
		cabinet := []string{"Open", "Warm", "Bright"}
		cab := audio.Options.AmpCabinet
		if cab < 0 || cab >= len(cabinet) {
			cab = 0
		}
		trackSound := "No saved guitar amp on " + chosen + "."
		var playbackEditor gosx.Node = gosx.Fragment()
		if v.Project != nil {
			for _, track := range v.Project.Tracks {
				if track.ID != chosen {
					continue
				}
				inserts := append([]string(nil), track.Mixer.Inserts...)
				if len(inserts) == 0 && track.Mixer.Insert != "" && track.Mixer.Insert != "none" {
					inserts = append(inserts, track.Mixer.Insert)
				}
				for _, name := range inserts {
					for _, fx := range v.Project.Effects {
						if fx.ID != name || fx.Kind != "ampcab" {
							continue
						}
						number := func(key string, fallback float64) float64 {
							if v := fx.Params[key].Number; v != nil {
								return *v
							}
							return fallback
						}
						fxCab := int(number("cabinet", 0))
						if fxCab < 0 || fxCab >= len(cabinet) {
							fxCab = 0
						}
						trackSound = fmt.Sprintf("%s playback amp: drive %.2f, tone %.2f, output %.1f dB, %s cabinet.", chosen, number("drive", .35), number("tone", .5), number("output", 0), cabinet[fxCab])
						base := chosen
						if len(base) > 42 {
							base = base[:42]
						}
						base += "_live_amp"
						shared := false
						for _, other := range v.Project.Tracks {
							if other.ID == chosen {
								continue
							}
							entries := append([]string(nil), other.Mixer.Inserts...)
							entries = append(entries, strings.Fields(strings.ReplaceAll(other.Mixer.Insert, "->", " "))...)
							for _, entry := range entries {
								if entry == name {
									shared = true
									break
								}
							}
						}
						if shared {
							playbackEditor = gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("This amp is shared with another track. Give this track its own amp before editing or bypassing it."))
						} else if name == base || strings.HasPrefix(name, base+"_") {
							fmtNum := func(n float64) string { return strconv.FormatFloat(n, 'f', -1, 64) }
							playbackEditor = gosx.El("details", gosx.El("summary", gosx.Text("Edit playback amp on "+chosen)),
								gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("These settings belong to the song. Saving enables this amp; monitor settings remain separate.")),
								s.form(v, csrf, "session", "mixer", hidden("action", "amp-chain"), hidden("track", chosen),
									field("Playback drive", numberInput("ampDrive", fmtNum(number("drive", .35)), "0", "1")), field("Playback tone", numberInput("ampTone", fmtNum(number("tone", .5)), "0", "1")), field("Playback output (dB)", numberInput("ampOutput", fmtNum(number("output", 0)), "-24", "12")), field("Playback cabinet", ampCabinetChoices("ampCabinet", fxCab)), submit("", "", "Save playback amp")),
								s.form(v, csrf, "session", "mixer", hidden("path", name+".bypass"), hidden("valueType", "bool"), field("Playback amp bypass", selectInput("value", map[bool]string{true: "true", false: "false"}[fx.Params["bypass"].Text == "true" || fx.Params["bypass"].Text == "on"], []string{"false", "true"}, "Playback amp bypass")), submit("", "", "Set playback bypass")))
						}
						break
					}
				}
			}
		}
		guitar = gosx.El("details", gosx.El("summary", gosx.Text("Guitar playback sound")),
			gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted"), gosx.Attr("data-guitar-monitor-summary", "")), gosx.Text(fmt.Sprintf("Saved monitor sound: drive %.2f, tone %.2f, output %.1f dB, %s cabinet. Takes stay dry. Apply this sound to a track to hear it on playback; reapply after changing the monitor sound.", audio.Options.AmpDrive, audio.Options.AmpTone, audio.Options.AmpOutput, cabinet[cab]))),
			gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text(trackSound)), playbackEditor, ampAutomationLinks(ctx, v.Project, chosen),
			gosx.El("div", gosx.Attrs(gosx.Attr("data-guitar-monitor", "")), s.form(v, csrf, "session", "mixer", hidden("action", "amp-chain"), field("Recording track", selectInput("track", chosen, tracks, "Recording track for guitar sound")),
				hidden("ampDrive", strconv.FormatFloat(audio.Options.AmpDrive, 'f', -1, 64)), hidden("ampTone", strconv.FormatFloat(audio.Options.AmpTone, 'f', -1, 64)), hidden("ampOutput", strconv.FormatFloat(audio.Options.AmpOutput, 'f', -1, 64)), hidden("ampCabinet", strconv.Itoa(cab)), gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("disabled", !audio.Options.AmpEnabled)), gosx.Text("Apply saved amp to track")))))
	}

	var trackLinks []gosx.Node
	for _, track := range tracks {
		trackLinks = append(trackLinks, gosx.El("a", gosx.Attrs(gosx.Attr("href", "/?panel=session&vocalTrack="+url.QueryEscape(track)), gosx.Attr("aria-current", map[bool]string{true: "page", false: "false"}[track == chosen])), gosx.Text(track)))
	}
	var compRows []gosx.Node
	takeNames := map[string]string{}
	takeColors := map[string]int{}
	loopRuns, markerRuns := map[string]int{}, map[string]int{}
	n := 0
	for _, take := range state.Takes {
		if take.Timeline != nil && take.Track == chosen && take.Frames > 0 && take.Asset.Path != "" {
			if _, coveredEnd := take.Coverage(); coveredEnd > take.Timeline.StartTick && take.Timeline.StartTick < end {
				takeColors[take.ID] = len(takeColors) % compLaneColorCount
			}
			n++
			takeNames[take.ID] = fmt.Sprintf("Take %d", n)
			if loop := take.Timeline.Loop; loop != nil {
				if loopRuns[loop.Group] == 0 {
					markerRuns[loop.Marker]++
					loopRuns[loop.Group] = markerRuns[loop.Marker]
				}
				label := fmt.Sprintf("%s · Pass %d", loop.Marker, loop.Pass)
				if run := loopRuns[loop.Group]; run > 1 {
					label = fmt.Sprintf("%s · Recording %d, pass %d", loop.Marker, run, loop.Pass)
				}
				takeNames[take.ID] = label
			}
		}
	}
	for _, comp := range state.Comps {
		if comp.Track != chosen {
			continue
		}
		for _, seg := range comp.Segments {
			label := takeNames[seg.Take] + " · " + vocalPosition(v.Project.MeterMap(), seg.Start) + " → " + vocalPosition(v.Project.MeterMap(), seg.End) + " · " + control.VocalGainText(seg.GainDB)
			xfade := compPhraseCrossfadeMS(seg)
			var xfadeBadge gosx.Node = gosx.Fragment()
			if xfade > 0 {
				xfadeBadge = gosx.El("span", gosx.Attrs(gosx.Attr("class", "vocal-comp-pill-xfade")), gosx.Text(fmt.Sprintf("⇄ %.0fms", xfade)))
			}
			auditionBtn := gosx.El("button", gosx.Attrs(
				gosx.Attr("type", "button"),
				gosx.Attr("class", "vocal-comp-audition-pill"),
				gosx.Attr("data-vocal-audition-segment", seg.Take),
				gosx.Attr("data-vocal-start", seg.Start),
				gosx.Attr("data-vocal-end", seg.End),
				gosx.Attr("data-vocal-gain-db", seg.GainDB),
				gosx.Attr("aria-label", "Audition "+label),
				gosx.Attr("title", "Click to audition this phrase"),
			), gosx.Text("▶"))
			compRows = append(compRows, gosx.El("li", gosx.Attrs(gosx.Attr("data-comp-take", seg.Take), gosx.Attr("data-comp-color", strconv.Itoa(takeColors[seg.Take]))), gosx.El("strong", gosx.Text(takeNames[seg.Take])), gosx.Text(" · "+vocalPosition(v.Project.MeterMap(), seg.Start)+" → "+vocalPosition(v.Project.MeterMap(), seg.End)+" · "+control.VocalGainText(seg.GainDB)), xfadeBadge, auditionBtn))
		}
	}
	followSong := false
	for _, comp := range state.Comps {
		if comp.Track == chosen {
			followSong = comp.Elastic
		}
	}
	var lanes []vocalLane
	for _, take := range state.Takes {
		if take.Timeline == nil || take.Track != chosen || take.Frames == 0 || take.Asset.Path == "" {
			continue
		}
		_, coveredEnd := take.Coverage()
		if coveredEnd <= take.Timeline.StartTick {
			continue
		}
		tempo, changes := take.Timeline.TempoMilli, take.Timeline.TempoChanges
		if followSong {
			tempo, changes = int64(v.Project.TempoMilli), project.SongTempoChanges(v.Project)
		}
		if take.Timeline.StartTick < end {
			lanes = append(lanes, vocalLane{ID: take.ID, Label: takeNames[take.ID], Start: take.Timeline.StartTick, End: coveredEnd, Incomplete: take.Incomplete, Stamp: take.Created.Format("Jan 2 15:04 UTC"), Tempo: tempo, TempoChanges: changes})
		}
	}
	var current gosx.Node = gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Your chosen vocal phrases will appear here. Every pass stays available below."))
	if len(compRows) > 0 {
		openCode := gosx.El("a", gosx.Attrs(gosx.Attr("href", "/?panel=code")), gosx.Text("Open Code"))
		if ctx.Request.URL.Path == "/studio" {
			openCode = gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-gosx-command", "layout.code.show")), gosx.Text("Open Code"))
		}
		current = gosx.Fragment(gosx.El("ol", gosx.Attrs(gosx.Attr("class", "vocal-comp"), gosx.Attr("aria-label", "Chosen vocal regions")), gosx.Fragment(compRows...)),
			gosx.El("details", gosx.Attrs(gosx.Attr("class", "vocal-comp-code")), gosx.El("summary", gosx.Text("Edit comp in Code")),
				gosx.El("p", gosx.Text("In the entry score, edit the take IDs, ticks, gain or fades in "), gosx.El("code", gosx.Text("// cicada-vocal-comp")), gosx.Text(". Save file to rebuild the audio.")),
				openCode))
	}
	status := idle
	if active {
		status = "Take armed or recording · " + state.Active
	}
	// Managed navigation retains an engine whose props are unchanged. Include
	// the saved score, take projection and selection so its server-owned forms
	// and waveform lanes refresh when another vocal track or take is added.
	projection, _ := json.Marshal(state)
	props, _ := json.Marshal(map[string]any{"revision": v.Revision, "projection": fmt.Sprintf("%x", sha256.Sum256(projection)), "track": chosen, "selection": selectedRange, "audition": ctx.Request.URL.RawQuery, "hasAudioTracks": len(tracks) > 0, "active": state.Active, "timeline": true})
	var laneEditor gosx.Node = gosx.Fragment()
	if len(lanes) > 0 {
		selected := lanes[0]
		want := ctx.Request.URL.Query().Get("vocalTake")
		if want == "" {
			want = selectedRange.TakeID
		}
		if want == "" && section != "" {
			for _, take := range state.Takes {
				if take.Track == chosen && take.Timeline != nil && take.Timeline.Loop != nil && take.Timeline.Loop.Marker == section {
					want = take.ID
				}
			}
		}
		for _, lane := range lanes {
			if lane.ID == want {
				selected = lane
			}
		}
		lo, hi := selected.Start, min(selected.End, end)
		if selected.ID == selectedRange.TakeID {
			a, e1 := notation.MusicalTicks(p.MeterMap(), selectedRange.Start, true)
			b, e2 := notation.MusicalTicks(p.MeterMap(), selectedRange.End, true)
			if e1 == nil && e2 == nil && a >= lo && b <= hi && a < b {
				lo, hi = a, b
			}
		}
		var phrases []control.VocalPhrase
		for _, comp := range state.Comps {
			if comp.Track == chosen {
				phrases = comp.Segments
			}
		}
		laneEditor = s.vocalLanes(ctx, v, csrf, chosen, lanes, state.Comps, vocalLanesProps{Revision: v.Revision, Meter: meterName(p.Meter), End: end, Selected: selected.ID, Start: lo, Stop: hi, Lanes: lanes, Track: chosen, Phrases: phrases}, active, button)
	}
	sectionHelp := gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted vocal-section-help")), gosx.Text(scoreCountInLabel(p)+". Each pass gets a take lane. Choose a phrase to update the comp."))
	punchHelp := gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted vocal-punch-help")), gosx.Text(scoreCountInLabel(p)+", then backing pre-roll before the punch. Recording stops at Punch out. A clean pass updates that range in your vocal; Undo restores the previous choices."))
	recordingControls := gosx.El("div", gosx.Attrs(gosx.Attr("class", "vocal-record"), gosx.Attr("data-capture-idle", idle)), controls,
		gosx.El("p", gosx.Attrs(gosx.Attr("data-capture-status", ""), gosx.Attr("role", "status")), gosx.Text(status)),
		sectionHelp, punchHelp, placeAudioForm(v, csrf, returnTo), gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text(meterReason)),
		gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted vocal-punch-help")), gosx.Text("To link amp movements while recording, prepare them first in Automation and choose one pass.")))
	content := gosx.Fragment(recordingControls, inputMeter(), setup, guitar, gosx.El("div", gosx.Attrs(gosx.Attr("class", "vocal-choices")), gosx.El("h3", gosx.Text("Choose the best phrases")), gosx.El("nav", gosx.Attrs(gosx.Attr("class", "actions"), gosx.Attr("aria-label", "Vocal tracks")), gosx.Fragment(trackLinks...)), current, laneEditor), s.sceneTakes(v, csrf, chosen, state.Takes, active))
	surface := meterEngine(ctx, engine.Config{Name: "CicadaTakes", Kind: engine.KindSurface, MountID: "cicada-vocals", Runtime: engine.RuntimeGoWASM, Props: props, Capabilities: []engine.Capability{engine.CapFetch, engine.CapAudio}, RequiredCapabilities: []engine.Capability{engine.CapWASM, engine.CapFetch}}, content)
	return ui.Panel(ui.PanelProps{ID: "vocals", Title: "Record vocals", Description: "Full-song takes, punch-ins and your chosen vocal phrases."}, surface)
}

func (s *studioApp) vocalLanes(ctx *server.Context, v workspace, csrf, track string, lanes []vocalLane, comps []vocalCompProjection, props vocalLanesProps, active bool, button func(string, string, bool) gosx.Node) gosx.Node {
	percent := func(tick int64) string {
		return fmt.Sprintf("%.6f%%", 100*float64(tick)/float64(max(int64(1), props.End)))
	}
	var rows []gosx.Node
	names := map[string]string{}
	for _, lane := range lanes {
		names[lane.ID] = lane.Label
	}
	colors := compTakeColorMap(lanes)
	rows = append(rows,
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "vocal-lane-row vocal-ruler-row")), gosx.El("div", gosx.Attrs(gosx.Attr("class", "vocal-lane-label")), gosx.Text("Song bars")), gosx.El("div", gosx.Attrs(gosx.Attr("class", "vocal-ruler"), gosx.Attr("data-vocal-ruler", "")))),
		compSummaryStripRow(v.Project.MeterMap(), track, lanes, comps, colors, props.End),
	)
	for _, lane := range lanes {
		colorAttr := strconv.Itoa(colors[lane.ID])
		var chosen []gosx.Node
		for _, comp := range comps {
			if comp.Track == track {
				for _, seg := range comp.Segments {
					if seg.Take == lane.ID {
						chosen = append(chosen, gosx.El("span", gosx.Attrs(gosx.Attr("class", "vocal-chosen-region"), gosx.Attr("data-comp-color", colorAttr), gosx.Attr("style", "left:"+percent(seg.Start)+";width:"+percent(seg.End-seg.Start)), gosx.Attr("aria-hidden", "true"))))
					}
				}
			}
		}
		selection := gosx.El("div", gosx.Attrs(gosx.Attr("class", "vocal-selection"), gosx.Attr("data-vocal-selection", ""), gosx.Attr("hidden", lane.ID != props.Selected)), gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "vocal-selection-handle start"), gosx.Attr("data-vocal-edge", "start"), gosx.Attr("role", "slider"), gosx.Attr("aria-label", "Selection start")), gosx.Text("❘")), gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "vocal-selection-move"), gosx.Attr("data-vocal-move", ""), gosx.Attr("aria-label", "Move selected phrase"), gosx.Attr("title", "Drag to move the selection")), gosx.Text("↔")), gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "vocal-selection-handle end"), gosx.Attr("data-vocal-edge", "end"), gosx.Attr("role", "slider"), gosx.Attr("aria-label", "Selection end")), gosx.Text("❘")))
		label := lane.Label
		if lane.Incomplete {
			label += " · gaps"
		}
		pickURL := "/?panel=session&vocalTrack=" + url.QueryEscape(track) + "&vocalTake=" + url.QueryEscape(lane.ID)
		wave := gosx.El("svg", gosx.Attrs(gosx.Attr("class", "vocal-wave"), gosx.Attr("data-vocal-wave-svg", lane.ID), gosx.Attr("data-gosx-key", "vocal-wave-"+lane.ID), gosx.Attr("viewBox", "0 0 8192 96"), gosx.Attr("preserveAspectRatio", "none"), gosx.Attr("aria-hidden", "true"), gosx.Attr("style", "left:"+percent(lane.Start)+";width:"+percent(lane.End-lane.Start))), gosx.El("path", gosx.Attrs(gosx.Attr("data-vocal-wave-path", ""))))
		swipeHighlight := gosx.El("div", gosx.Attrs(gosx.Attr("class", "vocal-swipe-highlight"), gosx.Attr("data-vocal-swipe-highlight", ""), gosx.BoolAttr("hidden"), gosx.Attr("aria-hidden", "true")))
		rows = append(rows, gosx.El("div", gosx.Attrs(gosx.Attr("class", "vocal-lane-row"), gosx.Attr("data-vocal-take", lane.ID), gosx.Attr("data-comp-color", colorAttr), gosx.Attr("data-vocal-selected", lane.ID == props.Selected)), gosx.El("div", gosx.Attrs(gosx.Attr("class", "vocal-lane-label")), gosx.El("a", gosx.Attrs(gosx.Attr("href", pickURL), gosx.Attr("data-gosx-link", "false"), gosx.Attr("data-vocal-pick", lane.ID), gosx.Attr("title", "Recorded "+lane.Stamp)), gosx.Text(label)), gosx.El("small", gosx.Text(vocalPosition(v.Project.MeterMap(), lane.Start)+" → "+vocalPosition(v.Project.MeterMap(), lane.End)))), gosx.El("div", gosx.Attrs(gosx.Attr("class", "vocal-lane-track"), gosx.Attr("data-vocal-wave", lane.ID), gosx.Attr("tabindex", "0"), gosx.Attr("role", "group"), gosx.Attr("aria-label", "Select a phrase from "+lane.Label+" waveform")), gosx.Fragment(chosen...), swipeHighlight, wave, gosx.El("span", gosx.Attrs(gosx.Attr("class", "vocal-wave-status"), gosx.Attr("data-vocal-wave-status", "")), gosx.Text("Loading waveform…")), selection)))
	}
	returnTo := "/?panel=session&vocalTrack=" + url.QueryEscape(track)
	if ctx.Request.URL.Path == "/studio" {
		returnTo = shellLink(ctx.Request.URL.Query(), "vocalTrack", track)
	}
	form := func(children ...gosx.Node) gosx.Node {
		return ui.Form(ui.FormProps{Action: "/__actions/take", CSRF: csrf, Revision: v.Revision, ReturnTo: returnTo, Class: "action-form"},
			append([]gosx.Node{hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation)}, children...)...)
	}
	props.GainDB = control.VocalPhraseGain(props.Phrases, props.Selected, control.VocalRange{Start: props.Start, End: props.Stop})
	props.Edits = control.VocalPhraseEdits(props.Phrases, props.Selected, control.VocalRange{Start: props.Start, End: props.Stop})
	props.AuditionMode = "context"
	var draft struct{ Revision, TakeID, Start, End, GainDB, AuditionMode, OffsetMS, FadeMS, CrossfadeMS, Elastic, ElasticPresent string }
	session.Current(ctx.Request).Decode("vocal-audition", &draft)
	if draft.Revision == v.Revision && draft.TakeID == props.Selected && draft.Start == vocalPosition(v.Project.MeterMap(), props.Start) && draft.End == vocalPosition(v.Project.MeterMap(), props.Stop) {
		if gain, err := strconv.ParseFloat(draft.GainDB, 64); err == nil && control.ValidVocalGain(gain) {
			props.GainDB = gain
		}
		if draft.AuditionMode == "solo" {
			props.AuditionMode = "solo"
		}
		for name, target := range map[string]*float64{"offsetMS": &props.Edits.OffsetMS, "fadeMS": &props.Edits.FadeMS, "crossfadeMS": &props.Edits.CrossfadeMS} {
			text := map[string]string{"offsetMS": draft.OffsetMS, "fadeMS": draft.FadeMS, "crossfadeMS": draft.CrossfadeMS}[name]
			if n, err := strconv.ParseFloat(text, 64); err == nil {
				lo, hi := 0., 100.
				if name == "offsetMS" {
					lo, hi = -500, 500
				}
				if n >= lo && n <= hi {
					*target = n
				}
			}
		}
	}
	gainValue := strconv.FormatFloat(props.GainDB, 'f', 1, 64)
	level := gosx.El("div", gosx.Attrs(gosx.Attr("class", "vocal-phrase-controls")),
		field("Phrase gain (dB)", gosx.El("input", gosx.Attrs(gosx.Attr("type", "number"), gosx.Attr("name", "gainDB"), gosx.Attr("aria-label", "Phrase gain (dB)"), gosx.Attr("min", -24), gosx.Attr("max", 18), gosx.Attr("step", "0.1"), gosx.Attr("value", gainValue), gosx.Attr("data-vocal-level-control", ""), gosx.Attr("disabled", active)))),
		gosx.El("input", gosx.Attrs(gosx.Attr("type", "range"), gosx.Attr("aria-label", "Adjust phrase gain"), gosx.Attr("min", -24), gosx.Attr("max", 18), gosx.Attr("step", "0.1"), gosx.Attr("value", gainValue), gosx.Attr("data-vocal-gain-slider", ""), gosx.Attr("data-vocal-level-control", ""), gosx.Attr("disabled", active))),
		gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-vocal-gain-reset", ""), gosx.Attr("data-vocal-level-control", ""), gosx.Attr("disabled", active)), gosx.Text("Reset gain")),
		field("Hear with", gosx.El("select", gosx.Attrs(gosx.Attr("name", "auditionMode"), gosx.Attr("aria-label", "Hear with"), gosx.Attr("data-vocal-level-control", ""), gosx.Attr("disabled", active)),
			gosx.El("option", gosx.Attrs(gosx.Attr("value", "context"), gosx.Attr("selected", props.AuditionMode == "context")), gosx.Text("Song")),
			gosx.El("option", gosx.Attrs(gosx.Attr("value", "solo"), gosx.Attr("selected", props.AuditionMode == "solo")), gosx.Text("Vocal only")))),
		gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Hear selection previews this level. Use selection saves it to this phrase; original takes stay unchanged.")))
	follow := false
	for _, comp := range comps {
		if comp.Track == track {
			follow = comp.Elastic
		}
	}
	if draft.Revision == v.Revision && draft.TakeID == props.Selected && draft.ElasticPresent == "on" {
		follow = draft.Elastic == "on"
	}
	elastic := field("Follow song tempo (keep pitch)", gosx.El("input", gosx.Attrs(gosx.Attr("type", "checkbox"), gosx.Attr("name", "elastic"), gosx.Attr("value", "on"), gosx.Attr("checked", follow), gosx.Attr("disabled", active))))
	selection := form(hidden("takeId", props.Selected), hidden("timeline", "on"), hidden("elasticPresent", "on"), elastic, gosx.El("p", gosx.Attrs(gosx.Attr("class", "vocal-selection-readout"), gosx.Attr("data-vocal-readout", ""), gosx.Attr("role", "status")), gosx.Text(names[props.Selected]+" · "+vocalPosition(v.Project.MeterMap(), props.Start)+" → "+vocalPosition(v.Project.MeterMap(), props.Stop))), level, phraseTiming(props.Edits, active), button("listen", "Hear selection", active), button("listen-loop", "Loop selection", active), button("comp", "Use selection", active), gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-vocal-punch", ""), gosx.Attr("disabled", active)), gosx.Text("Set punch range")), gosx.El("details", gosx.Attrs(gosx.Attr("class", "vocal-exact")), gosx.El("summary", gosx.Text("Exact positions")), field("Range start", textInput("recordStart", vocalPosition(v.Project.MeterMap(), props.Start))), field("Range end", textInput("recordEnd", vocalPosition(v.Project.MeterMap(), props.Stop))), field("Take ID for Code", gosx.El("input", gosx.Attrs(gosx.BoolAttr("readonly"), gosx.BoolAttr("data-vocal-code-take"), gosx.Attr("value", props.Selected))))))
	whole := form(hidden("takeId", props.Selected), hidden("timeline", "on"), button("select", "Use whole take", active))
	// The lane editor synchronizes every takeId input on selection changes.
	// Keep this GET form separate from score edits and their write credentials.
	back := returnTo
	if strings.HasPrefix(back, "?") {
		back = "/studio" + back
	}
	vocode := gosx.El("form", gosx.Attrs(gosx.Attr("method", "get"), gosx.Attr("action", vocoderPath), gosx.Attr("class", "action-form"), gosx.BoolAttr("data-gosx-native")),
		hidden("takeId", props.Selected), hidden("revision", v.Revision), hidden("back", back),
		gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("data-capture-control", "vocoder"), gosx.Attr("disabled", active)), gosx.Text("Vocode whole take")))
	controls := gosx.El("div", gosx.Attrs(gosx.Attr("class", "vocal-lane-tools")), field("Zoom", selectInput("vocalZoom", "song", []string{"song", "16 bars", "8 bars", "4 bars", "1 bar"}, "Zoom")), field("Snap", selectInput("vocalSnap", "1/16", []string{"1/16", "beat", "bar", "free"}, "Snap")), gosx.El("span", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Drag a phrase. Trim its edges, or drag ↔ to move it.")), field("Follow playback", gosx.El("input", gosx.Attrs(gosx.Attr("type", "checkbox"), gosx.Attr("name", "vocalFollow"), gosx.Attr("aria-label", "Follow playback")))))
	content := gosx.Fragment(controls, compQuickCrossfadeBar(props.Edits.CrossfadeMS, active), gosx.El("p", gosx.Attrs(gosx.Attr("class", "vocal-playback-status muted"), gosx.Attr("data-vocal-playback-status", ""), gosx.Attr("aria-live", "off")), gosx.Text("Hear a phrase once, or loop it until you stop. Space on a waveform hears or stops the selection.")), gosx.El("div", gosx.Attrs(gosx.Attr("class", "vocal-lane-scroll"), gosx.Attr("data-vocal-scroll", "")), gosx.El("div", gosx.Attrs(gosx.Attr("class", "vocal-lane-world"), gosx.Attr("data-vocal-world", "")), gosx.Fragment(rows...), gosx.El("div", gosx.Attrs(gosx.Attr("class", "vocal-playhead"), gosx.Attr("data-vocal-playhead", ""), gosx.Attr("hidden", true), gosx.Attr("aria-hidden", "true"))))), gosx.El("div", gosx.Attrs(gosx.Attr("class", "vocal-selection-actions"), gosx.Attr("data-vocal-selection-actions", "")), selection, whole, vocode, ui.Form(ui.FormProps{Action: "/__actions/transport", CSRF: csrf, Revision: v.Revision, ReturnTo: "/?panel=session&vocalTrack=" + url.QueryEscape(track), Class: "action-form"}, gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("name", "action"), gosx.Attr("value", "stop"), gosx.Attr("data-vocal-stop", ""), gosx.Attr("data-capture-control", "audition-stop"), gosx.Attr("disabled", active)), gosx.Text("Stop audition")))), gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Color bands mark chosen phrases. Swipe across take lanes to comp; [ / ] cycle takes. Arrow keys on a selection edge trim it; Shift moves four steps. Escape cancels a drag.")))
	encoded, _ := json.Marshal(props)
	if reason, off := meterNotice(v.Project.Meter); off {
		return gosx.Fragment(gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text(reason)), gosx.El("fieldset", gosx.Attrs(gosx.BoolAttr("disabled")), content))
	}
	return meterEngine(ctx, engine.Config{Name: "CicadaVocalLanes", Kind: engine.KindSurface, MountID: "cicada-vocal-lanes", Runtime: engine.RuntimeGoWASM, Props: encoded, Capabilities: []engine.Capability{engine.CapFetch, engine.CapPointer, engine.CapKeyboard}, RequiredCapabilities: []engine.Capability{engine.CapWASM, engine.CapFetch}}, gosx.El("div", gosx.Attrs(gosx.Attr("data-vocal-lane-props", string(encoded))), content))
}
