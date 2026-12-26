package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/internal/warp"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/engine"
	"m31labs.dev/gosx/server"
	"m31labs.dev/gosx/session"
)

const visualSamplerPath = "/studio/visual-sampler"
const visualSampleUpload = "/__visual-sampler/sample"
const visualSampleAudition = "/__visual-sampler/audition"
const visualWaveformPath = "/__visual-sampler/waveform"
const visualAutoSlicePath = "/__visual-sampler/auto-slice"
const visualMapFormLimit = 3*instrumentpack.MaxManifestBytes + (16 << 10)
const visualAutoSliceMaxBytes = 24 << 20

func visualSamplerLink(p *project.Project, back, track string) gosx.Node {
	if back, _ = workspaceLocation(back); back == "" {
		back = "/studio"
	}
	label := "Visual sampler"
	if visualSamplerOnTrack(p, track) != nil {
		label = "Edit sample map"
	}
	q := url.Values{"back": {back}, "track": {track}}
	return gosx.El("a", gosx.Attrs(gosx.Attr("class", "button-link"), gosx.Attr("href", visualSamplerPath+"?"+q.Encode()),
		gosx.BoolAttr("data-gosx-native")), gosx.Text(label))
}

func visualSamplerOnTrack(p *project.Project, track string) *project.Sampler {
	if p == nil || track == "" {
		return nil
	}
	for _, t := range p.Tracks {
		if t.ID != track {
			continue
		}
		for _, sampler := range p.Samplers {
			if sampler.Name == t.Kind && recording.ValidName(sampler.Name) && recording.IsVisualMap(sampler.Pack, sampler.SHA256) {
				return &sampler
			}
		}
		break
	}
	return nil
}

func (s *studioApp) visualSamplerPage(ctx *server.Context) gosx.Node {
	r := ctx.Request
	v, _, problem, ok := s.loadWorkspace(ctx, "", nil)
	if !ok {
		return problem
	}
	back := studioToolBack(r)
	_, role := s.collaboration.member(r, false)
	if role != "owner" && role != "editor" {
		ctx.SetStatus(http.StatusForbidden)
		return studioToolPage("Visual Sampler", back, toolStatus("Editing access is required to map samples."))
	}
	if v.Project == nil || !v.Valid || v.Project.Edition < 2 {
		return studioToolPage("Visual Sampler", back, toolStatus("Open a valid edition-2 score to map samples."))
	}
	libraryPin := ""
	if r.Method == http.MethodGet {
		libraryPin = r.URL.Query().Get("library_pack")
	}
	if selection := r.PostFormValue("edit_library_pack"); selection != "" {
		if role != "owner" {
			ctx.SetStatus(http.StatusForbidden)
			return studioToolPage("Visual Sampler", back, toolStatus("Saved soundpacks are available to the Studio owner."))
		}
		if _, err := s.prepareSavedSoundpack(r.Context(), selection); err != nil {
			return studioToolPage("Visual Sampler", back, toolStatus(err.Error()))
		}
		q := url.Values{"library_pack": {selection}, "back": {back}}
		ctx.Header().Set("Location", visualSamplerPath+"?"+q.Encode())
		ctx.SetStatus(http.StatusSeeOther)
		return gosx.Fragment()
	}
	if libraryPin != "" && role != "owner" {
		ctx.SetStatus(http.StatusForbidden)
		return studioToolPage("Visual Sampler", back, toolStatus("Saved soundpacks are available to the Studio owner."))
	}
	track := r.FormValue("track")
	if !overdubCapableTrack(v.Project, track) {
		track = ""
	}
	sampler := visualSamplerOnTrack(v.Project, track)
	location, _ := url.Parse(back)
	q := location.Query()
	clip := overdubPlacement(v.Project, q.Get("placement"))
	if clip != nil && clip.Track != track {
		clip = nil
	}
	label := "Back to Studio"
	if clip != nil {
		label = "Back to Clip"
	}
	csrf := session.Token(r)
	name, source, panel, destination := "", "", "map", "new"
	if sampler != nil {
		name = sampler.Name
	}
	if track != "" {
		destination = "track"
	}
	revision, sourceRevision := v.Revision, v.SourceRevision
	var feedback gosx.Node
	var graphLink gosx.Node = gosx.Fragment()
	switch r.Method {
	case http.MethodPost:
		source, panel, destination = r.PostFormValue("source"), r.PostFormValue("view"), r.PostFormValue("destination")
		source = strings.ReplaceAll(source, "\r\n", "\n")
		revision, sourceRevision = r.PostFormValue("revision"), r.PostFormValue("source_revision")
		var out string
		var err error
		if revision != v.Revision || sourceRevision == "" || sourceRevision != v.SourceRevision {
			err = &backendError{Status: http.StatusConflict, Message: "The score changed. Reopen the map before saving this edit."}
		} else {
			out, err = s.saveVisualSampler(r.Context(), v, source, destination, track, sampler, clip, back, r.PostFormValue("accept") == "yes")
		}
		if err == nil {
			return studioToolRedirect(ctx, out, "Sample map saved")
		}
		var refusal *backendError
		if errors.As(err, &refusal) {
			ctx.SetStatus(refusal.Status)
		} else {
			ctx.SetStatus(http.StatusUnprocessableEntity)
		}
		feedback = toolStatus(err.Error())
	case http.MethodGet:
		if libraryPin != "" {
			manifest, err := recording.VisualSoundpackManifest(libraryPin)
			if err == nil {
				source, err = s.savedVisualMap(r.Context(), manifest, libraryPin)
			}
			if err != nil {
				return studioToolPage("Visual Sampler", back, toolStatus(err.Error()))
			}
			m, err := instrumentpack.DecodeManifest([]byte(source))
			if err != nil {
				return studioToolPage("Visual Sampler", back, toolStatus(err.Error()))
			}
			name = m.ID
			if m.Recipe != nil {
				panel = "graph"
			}
		} else if generated := r.URL.Query().Get("generated_pack"); generated != "" && sampler == nil {
			draft, ok := s.draft(generated, workspaceOwner(r))
			if !ok || draft.Kind != "generated-pack" {
				return studioToolPage("Visual Sampler", back, toolStatus("Render the graph again to reopen its soundpack draft."))
			}
			m, err := instrumentpack.DecodeManifest([]byte(draft.Source))
			if err != nil {
				return studioToolPage("Visual Sampler", back, toolStatus(err.Error()))
			}
			name, source = m.ID, draft.Source
		} else if sampler == nil {
			names := project.EditPlan(v.Project, nil).Names
			name = "sample_map"
			for i := 2; names[name]; i++ {
				name = "sample_map_" + strconv.Itoa(i)
			}
			sampleMap := recording.NewVisualMap(name)
			if generated := r.URL.Query().Get("generated"); generated != "" {
				draft, ok := s.draft(generated, workspaceOwner(r))
				var sample generatedInstrumentSample
				if !ok || draft.Kind != "generated-sample" || json.Unmarshal([]byte(draft.Source), &sample) != nil {
					return studioToolPage("Visual Sampler", back, toolStatus("Render the graph again to reopen its sample."))
				}
				sampleMap.Assets = append(sampleMap.Assets, sample.Asset)
				sampleMap.Zones = append(sampleMap.Zones, recording.Zone{Asset: sample.Asset.ID, Root: sample.Root,
					KeyLow: max(0, sample.Root-12), KeyHigh: min(127, sample.Root+12), VelocityLow: 1, VelocityHigh: 127,
					Layer: 64, Count: 1, Gain: 1, End: sample.Asset.Frames})
				panel = "waveform"
				q := url.Values{"generated": {generated}, "back": {back}}
				graphLink = gosx.El("a", gosx.Attrs(gosx.Attr("href", instrumentBuilderPath+"?"+q.Encode()), gosx.BoolAttr("data-gosx-native")), gosx.Text("Edit source graph"))
			}
			data, _ := json.MarshalIndent(sampleMap, "", "  ")
			source = string(data) + "\n"
		} else {
			var err error
			source, err = s.savedVisualMap(r.Context(), sampler.Pack, sampler.SHA256)
			if err != nil {
				return studioToolPage("Visual Sampler", back, toolStatus(err.Error()))
			}
		}
	}
	caption := track
	if clip != nil {
		caption = track + " / " + clip.Content
	}
	if libraryPin != "" {
		caption = name + " · " + libraryPin[:7]
	}
	var target gosx.Node = hidden("destination", "new")
	if sampler != nil {
		var used []string
		for _, t := range v.Project.Tracks {
			if t.Kind == sampler.Name {
				used = append(used, t.ID)
			}
		}
		target = gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Used by "+strings.Join(used, ", ")))
	} else if track != "" {
		option := func(value, text string) gosx.Node {
			return gosx.El("option", gosx.Attrs(gosx.Attr("value", value), gosx.Attr("selected", destination == value)), gosx.Text(text))
		}
		target = field("Save to", gosx.El("select", gosx.Attrs(gosx.Attr("name", "destination")), option("track", track), option("new", "New track and clip")))
	}
	var help gosx.Node
	if libraryPin == "" && sampler == nil && v.Project.Arrange == nil {
		help = gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("A new track opens a clip in Arrange. Cicada checks that converting the song preserves its playback."))
	}
	backLink := gosx.El("a", gosx.Attrs(gosx.Attr("href", back), gosx.BoolAttr("data-gosx-native")), gosx.Text("← "+label))
	header := gosx.El("header", nil, backLink, gosx.El("div", gosx.Attrs(gosx.Attr("class", "visual-title")), gosx.El("h1", gosx.Text("Visual Sampler")), gosx.El("span", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text(caption))), graphLink)
	var acceptance gosx.Node
	if sampler == nil && track != "" {
		acceptance = gosx.El("details", gosx.El("summary", gosx.Text("Review playback changes")), field("Apply the reviewed changes", gosx.El("input", gosx.Attrs(gosx.Attr("type", "checkbox"), gosx.Attr("name", "accept"), gosx.Attr("value", "yes")))))
	}
	save := gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.BoolAttr("disabled"), gosx.Attr("hidden", libraryPin != "")), gosx.Text("Save sample map"))
	soundpack := gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.BoolAttr("disabled"), gosx.Attr("data-visual-action", "soundpack")), gosx.Text("Save soundpack"))
	library := gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.BoolAttr("disabled"), gosx.Attr("hidden", role != "owner"), gosx.Attr("data-visual-action", "save-library")), gosx.Text("Save to library"))
	footer := gosx.El("footer", gosx.Attrs(gosx.Attr("class", "visual-save")), target, help, acceptance,
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "visual-buttons visual-save-actions")), library, soundpack, save),
		gosx.El("p", gosx.Attrs(gosx.Attr("role", "status"), gosx.BoolAttr("data-visual-pack-status"))))
	form := gosx.El("form", gosx.Attrs(gosx.Attr("method", "post"), gosx.Attr("action", visualSamplerPath), gosx.Attr("id", "visual-sampler-form"), gosx.BoolAttr("novalidate"), gosx.BoolAttr("data-gosx-native")),
		hidden("csrf_token", csrf), hidden("back", back), hidden("track", track), hidden("view", panel), hidden("revision", revision), hidden("source_revision", sourceRevision),
		visualSamplerEditor(name, source, sampler != nil || libraryPin != "", panel), footer)
	mount := meterEngine(ctx, engine.Config{
		Name: "CicadaVisualSampler", Kind: engine.KindSurface,
		MountID: "cicada-visual-sampler", Runtime: engine.RuntimeGoWASM,
		Capabilities:         []engine.Capability{engine.CapFetch, engine.CapCanvas, engine.CapAudio, engine.CapPointer, engine.CapKeyboard},
		RequiredCapabilities: []engine.Capability{engine.CapWASM, engine.CapFetch},
	}, gosx.El("span", gosx.Attrs(gosx.BoolAttr("hidden"))))
	return gosx.El("main", gosx.Attrs(gosx.Attr("class", "visual-sampler")), header, feedback, form, mount)
}

func (s *studioApp) savedVisualMap(ctx context.Context, manifest, pin string) (string, error) {
	query := url.Values{"manifest": {manifest}, "sha256": {pin}}
	var saved struct{ Source string }
	err := s.backend.call(ctx, http.MethodGet, "/api/visual-sampler/map?"+query.Encode(), nil, &saved)
	return saved.Source, err
}

func (s *studioApp) saveVisualSampler(ctx context.Context, v workspace, source, destination, track string, sampler *project.Sampler, clip *project.Placement, back string, accept bool) (string, error) {
	if len(source) > instrumentpack.MaxManifestBytes {
		return "", fmt.Errorf("the sample map exceeds 2 MiB")
	}
	if sampler == nil && destination != "new" && (destination != "track" || track == "") {
		return "", fmt.Errorf("choose a track or create a new one")
	}
	var prepared struct{ Name, Manifest, SHA256 string }
	if err := s.backend.call(ctx, http.MethodPost, "/api/visual-sampler/map", map[string]string{"source": source}, &prepared); err != nil {
		return "", err
	}
	install := &edit.InstallSamplePack{Name: prepared.Name, Manifest: prepared.Manifest, SHA256: prepared.SHA256, UpdateExisting: sampler != nil, AcceptChanges: accept}
	location := back
	var intents []edit.Intent
	if sampler != nil || destination == "track" {
		if sampler != nil {
			install.Name = sampler.Name
		} else {
			install.Track = track
		}
		intents = append(intents, install)
	} else {
		if v.Project.Arrange == nil {
			intents = append(intents, &edit.ConvertSongToArrange{})
			ctx = context.WithValue(ctx, renderCompareTimeoutKey{}, true)
		}
		id := visualClipName(v.Project, prepared.Name)
		at, length := int64(0), v.Project.MeterMap().BarTicks(0)
		if clip != nil {
			at, length = clip.AtTick, clip.LengthTicks
		}
		steps := int(min(64, max(1, (length+seq.TicksPerStep-1)/seq.TicksPerStep)))
		intents = append(intents, install, &edit.CreatePattern{Name: id, Track: prepared.Name, Steps: steps},
			&edit.AddPlacement{Name: id, Settings: &edit.PlacementSettings{Track: prepared.Name, Content: id, At: strconv.FormatInt(at, 10) + "ticks", Length: strconv.FormatInt(length, 10) + "ticks"}})
		location = "/studio?" + url.Values{"dock": {"clip"}, "region": {"detail"}, "track": {prepared.Name}, "placement": {id}, "pattern": {id}}.Encode()
	}
	ctx = context.WithValue(ctx, expectedProjectSourcesKey{}, v.SourceRevision)
	envelope := edit.Envelope{Version: edit.EnvelopeVersion, Revision: v.Revision, SourceRevision: v.SourceRevision, Generation: v.Generation, Intents: intents}
	return location, s.backend.call(ctx, http.MethodPost, "/api/intents", envelope, nil)
}

func visualClipName(p *project.Project, track string) string {
	taken := project.EditPlan(p, nil).Names
	if p.Arrange != nil {
		for _, place := range p.Arrange.Placements {
			taken[place.ID] = true
		}
		for _, marker := range p.Arrange.Markers {
			taken[marker.ID] = true
		}
	}
	base := track[:min(len(track), 48)] + "-clip"
	name := base
	for i := 2; taken[name]; i++ {
		name = base + "-" + strconv.Itoa(i)
	}
	return name
}

func (s *studioApp) visualSamplerMedia(w http.ResponseWriter, r *http.Request, path string) {
	_, role := s.collaboration.member(r, false)
	if strings.HasPrefix(path, "/api/soundpack-library/") && role != "owner" {
		http.Error(w, "Saved soundpacks are available to the Studio owner.", http.StatusForbidden)
		return
	}
	if role != "owner" && role != "editor" {
		http.Error(w, "Editing access is required.", http.StatusForbidden)
		return
	}
	response, err := s.visualSamplerRequest(r, path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	for _, key := range []string{"Content-Type", "Content-Length", "Content-Disposition", "X-Cicada-Audition", "X-Cicada-Audition-No-Part"} {
		if value := response.Header.Get(key); value != "" {
			w.Header().Set(key, value)
		}
	}
	limit := int64(2 << 20)
	if path == "/api/clip/preview" {
		w.Header().Set("Cache-Control", "no-store")
		limit = 80 + 8*int64(warp.MaxFrames) // RF64 header and stereo float PCM
	} else if path == "/api/visual-sampler/export" {
		limit = recording.VisualSoundpackLimit
	} else if path == "/api/soundpack-library/audition" {
		limit = 4 << 20 // eight seconds of stereo 48 kHz float PCM
	} else if path == "/api/visual-sampler/rerender-graph" {
		limit = recording.VisualMapRequestLimit
	} else if path == "/api/visual-sampler/extend-graph" {
		limit = recording.VisualMapRequestLimit + (2 << 20)
	}
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(response.Body, limit))
}

func (s *studioApp) visualSamplerRequest(r *http.Request, path string) (*http.Response, error) {
	u := *s.backend.url
	u.Path, u.RawQuery = path, r.URL.RawQuery
	request, err := http.NewRequestWithContext(r.Context(), http.MethodPost, u.String(), r.Body)
	if err != nil {
		return nil, err
	}
	request.ContentLength = r.ContentLength
	request.Header.Set("Content-Type", r.Header.Get("Content-Type"))
	request.Header.Set("Authorization", "Bearer "+s.backend.token)
	client := *s.backend.client
	if path == "/api/clip/preview" {
		// Backpressure follows the player. Closing a preview cancels its request.
		client.Timeout = 0
	} else if path == "/api/visual-sampler/export" || path == "/api/visual-sampler/import" || path == "/api/soundpack-library/save" || path == "/api/soundpack-library/audition" {
		client.Timeout = 2 * time.Minute
	}
	if path == "/api/visual-sampler/rerender-graph" || path == "/api/visual-sampler/extend-graph" {
		client.Timeout = 3*time.Minute + 5*time.Second
	}
	return client.Do(request)
}

func visualSamplerEditor(name, source string, locked bool, view string) gosx.Node {
	button := func(action, label string) gosx.Node {
		return gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-visual-action", action)), gosx.Text(label))
	}
	number := func(key, label, min, max string) gosx.Node {
		return field(label, gosx.El("input", gosx.Attrs(gosx.Attr("type", "number"), gosx.Attr("data-visual-field", key),
			gosx.Attr("min", min), gosx.Attr("max", max), gosx.Attr("step", "1"))))
	}
	selectField := func(key, label string) gosx.Node {
		return field(label, gosx.El("select", gosx.Attrs(gosx.Attr("data-visual-field", key))))
	}
	row := func(class string, children ...gosx.Node) gosx.Node {
		return gosx.El("div", gosx.Attrs(gosx.Attr("class", class)), gosx.Fragment(children...))
	}
	mapPanel := gosx.El("section", gosx.Attrs(gosx.Attr("class", "visual-map-panel"), gosx.BoolAttr("data-visual-map"), gosx.Attr("hidden", view != "map")),
		row("visual-acquire", gosx.El("label", gosx.Attrs(gosx.Attr("class", "visual-picker")), gosx.Text("Add WAV files"),
			gosx.El("input", gosx.Attrs(gosx.Attr("type", "file"), gosx.Attr("accept", ".wav,audio/wav"), gosx.BoolAttr("multiple"), gosx.BoolAttr("data-visual-files")))),
			button("record", "Record microphone"), gosx.El("span", gosx.Attrs(gosx.BoolAttr("data-visual-capture"), gosx.Attr("role", "status")))),
		row("visual-map-tools", gosx.El("span", gosx.Attrs(gosx.Attr("class", "muted"), gosx.BoolAttr("data-visual-range")), gosx.Text("Velocity / MIDI key")),
			button("lower", "← Octave"), button("higher", "Octave →")),
		row("visual-map-body", row("visual-velocity-scale", gosx.El("span", gosx.Text("127")), gosx.El("span", gosx.Text("64")), gosx.El("span", gosx.Text("1"))),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "visual-scroll"), gosx.Attr("tabindex", "0"), gosx.Attr("aria-label", "Scrollable sample map")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "visual-world")),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "visual-grid"), gosx.BoolAttr("data-visual-grid"), gosx.Attr("aria-label", "Key and velocity zones"))),
					gosx.El("div", gosx.Attrs(gosx.Attr("class", "visual-keys"), gosx.BoolAttr("data-visual-keys"), gosx.Attr("aria-label", "Audition keys")))))),
		row("visual-audition", number("note", "Audition key", "0", "127"), number("velocity", "Velocity", "1", "127"),
			row("visual-buttons", button("play", "Play note"), button("soft", "Soft"), button("medium", "Medium"), button("hard", "Hard"),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-visual-action", "play-prior"), gosx.BoolAttr("hidden")), gosx.Text("Play prior render"))),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "visual-preview-slot"), gosx.BoolAttr("data-map-preview")),
				gosx.El("audio", gosx.Attrs(gosx.BoolAttr("data-visual-preview"), gosx.BoolAttr("controls"), gosx.BoolAttr("hidden"), gosx.Attr("aria-label", "Play audition"))))),
		row("visual-panels",
			gosx.El("section", gosx.Attrs(gosx.Attr("class", "visual-card"), gosx.Attr("aria-label", "Samples")), gosx.El("h2", gosx.Text("Samples")),
				selectField("sample", "Sample to map"), row("visual-buttons", button("map", "Map to key"), button("layer", "Split velocity")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "visual-autoslice")),
					gosx.El("h3", gosx.Text("Transient auto-slice")),
					row("visual-autoslice-fields",
						number("slice_sensitivity", "Sensitivity (%)", "1", "100"),
						number("slice_min_ms", "Min slice (ms)", "10", "2000"),
						number("slice_start_key", "Start key (C1=24)", "0", "127")),
					row("visual-buttons", button("auto-slice", "Auto-slice transients"),
						gosx.El("span", gosx.Attrs(gosx.Attr("class", "muted"), gosx.BoolAttr("data-visual-slice-status")))))),
			gosx.El("section", gosx.Attrs(gosx.Attr("class", "visual-card"), gosx.Attr("aria-label", "Zone inspector")), gosx.El("h2", gosx.Text("Zones")),
				selectField("zone", "Selected zone"),
				gosx.El("fieldset", gosx.Attrs(gosx.Attr("class", "visual-zone-fields"), gosx.BoolAttr("data-visual-inspector")),
					row("visual-note-fields", number("Root", "Root MIDI", "0", "127"), number("KeyLow", "Lowest MIDI key", "0", "127"), number("KeyHigh", "Highest MIDI key", "0", "127")),
					row("visual-layer-fields", number("VelocityLow", "Lowest velocity", "1", "127"), number("VelocityHigh", "Highest velocity", "1", "127"),
						field("One shot", gosx.El("input", gosx.Attrs(gosx.Attr("type", "checkbox"), gosx.Attr("data-visual-field", "OneShot"))))),
					row("visual-buttons", button("apply", "Apply zone"), button("remove", "Remove zone"))))))
	code := gosx.El("section", gosx.Attrs(gosx.Attr("class", "visual-code"), gosx.BoolAttr("data-visual-code"), gosx.Attr("hidden", view != "code")),
		field("Instrument map JSON", gosx.El("textarea", gosx.Attrs(gosx.Attr("name", "source"), gosx.Attr("rows", "18"), gosx.Attr("spellcheck", "false"),
			gosx.Attr("autocapitalize", "off"), gosx.Attr("aria-describedby", "visual-map-issue")), gosx.Text(source))))
	return gosx.Fragment(row("visual-controls",
		field("Instrument name", gosx.El("input", gosx.Attrs(gosx.Attr("data-visual-field", "name"), gosx.Attr("value", name), gosx.Attr("readonly", locked), gosx.Attr("spellcheck", "false")))),
		row("visual-tabs", button("show-map", "Map"), button("show-wave", "Waveform"), button("show-code", "Code"),
			gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-visual-action", "show-graph"), gosx.BoolAttr("hidden")), gosx.Text("Source graph")))),
		mapPanel, visualWaveformEditor(view), code, visualGraphEditor(view),
		gosx.El("p", gosx.Attrs(gosx.Attr("id", "visual-map-issue"), gosx.Attr("role", "status"), gosx.BoolAttr("data-visual-issue")), gosx.Text("Drop a WAV or record a sound to map it.")),
		gosx.El("noscript", gosx.El("p", gosx.Text("Enable JavaScript to record, drop samples and switch between the map and Code."))))
}

type visualAutoSliceRequest struct {
	Asset       recording.Asset `json:"asset"`
	Start       int             `json:"start,omitempty"`
	End         int             `json:"end,omitempty"`
	Sensitivity *float64        `json:"sensitivity,omitempty"`
	MinSliceMS  *float64        `json:"min_slice_ms,omitempty"`
	StartKey    *int            `json:"start_key,omitempty"`
	WAVBase64   string          `json:"wav_base64,omitempty"`
	Samples     []float32       `json:"samples,omitempty"`
	SampleRate  int             `json:"sample_rate,omitempty"`
}

type visualAutoSliceSegment struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

type visualAutoSliceResponse struct {
	SampleRate int                      `json:"sample_rate"`
	Frames     int                      `json:"frames"`
	Onsets     []int                    `json:"onsets"`
	Slices     []visualAutoSliceSegment `json:"slices"`
}

func (s *studioApp) visualAutoSlice(w http.ResponseWriter, r *http.Request) {
	_, role := s.collaboration.member(r, false)
	if role != "owner" && role != "editor" {
		http.Error(w, "Editing access is required.", http.StatusForbidden)
		return
	}
	var input visualAutoSliceRequest
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, visualAutoSliceMaxBytes))
	d.DisallowUnknownFields()
	if err := d.Decode(&input); err != nil || d.Decode(new(any)) != io.EOF {
		writeJSONError(w, http.StatusBadRequest, "Send one valid transient auto-slice request.")
		return
	}
	sensitivity := 50.0
	if input.Sensitivity != nil {
		sensitivity = *input.Sensitivity
	}
	if math.IsNaN(sensitivity) || math.IsInf(sensitivity, 0) || sensitivity < 1 || sensitivity > 100 {
		writeJSONError(w, http.StatusUnprocessableEntity, "Sensitivity must be between 1 and 100.")
		return
	}
	minSliceMS := 80.0
	if input.MinSliceMS != nil {
		minSliceMS = *input.MinSliceMS
	}
	if math.IsNaN(minSliceMS) || math.IsInf(minSliceMS, 0) || minSliceMS < 10 || minSliceMS > 2000 {
		writeJSONError(w, http.StatusUnprocessableEntity, "Minimum slice length must be 10 to 2000 ms.")
		return
	}
	startKey := 24 // C1
	if input.StartKey != nil {
		startKey = *input.StartKey
	}
	if startKey < 0 || startKey > 127 {
		writeJSONError(w, http.StatusUnprocessableEntity, "Start key must be MIDI 0 to 127.")
		return
	}
	maxSlices := min(128-startKey, 64)

	var samples []float32
	var sampleRate int
	if len(input.Samples) > 0 {
		if input.SampleRate < 8000 || input.SampleRate > 384000 {
			writeJSONError(w, http.StatusUnprocessableEntity, "Sample rate must be 8000 to 384000 Hz.")
			return
		}
		samples = input.Samples
		sampleRate = input.SampleRate
	} else if input.WAVBase64 != "" {
		raw, err := base64.StdEncoding.DecodeString(input.WAVBase64)
		if err != nil {
			writeJSONError(w, http.StatusUnprocessableEntity, "Invalid WAV audio encoding.")
			return
		}
		decoded, rate, err := decodeMonoWAV(raw)
		if err != nil {
			writeJSONError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		samples = decoded
		sampleRate = rate
	} else {
		if input.Asset.Frames < 1 || input.Asset.Rate < 8000 || input.Asset.Rate > 384000 {
			writeJSONError(w, http.StatusUnprocessableEntity, "Choose an uploaded WAV or sample to auto-slice.")
			return
		}
		if s.backend == nil {
			writeJSONError(w, http.StatusBadGateway, "Sample backend is unavailable.")
			return
		}
		start := max(0, input.Start)
		end := input.End
		if end == 0 {
			end = input.Asset.Frames
		}
		if end <= start || end > input.Asset.Frames {
			writeJSONError(w, http.StatusUnprocessableEntity, "Slice window must fit inside the sample frames.")
			return
		}
		bins, err := s.fetchVisualWaveformBins(r.Context(), input.Asset, start, end)
		if err != nil {
			status := http.StatusUnprocessableEntity
			if failure, ok := err.(*backendError); ok && failure.Status >= 400 {
				status = failure.Status
			}
			writeJSONError(w, status, err.Error())
			return
		}
		slices, onsets := detectEnvelopeSlices(bins, input.Asset.Rate, start, end, sensitivity, minSliceMS, maxSlices)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(visualAutoSliceResponse{
			SampleRate: input.Asset.Rate,
			Frames:     input.Asset.Frames,
			Onsets:     onsets,
			Slices:     slices,
		})
		return
	}

	start := max(0, input.Start)
	end := input.End
	if end == 0 || end > len(samples) {
		end = len(samples)
	}
	if end <= start {
		writeJSONError(w, http.StatusUnprocessableEntity, "Sample contains no frames in the requested window.")
		return
	}
	slices, onsets := detectTransientSlices(samples, sampleRate, start, end, sensitivity, minSliceMS, maxSlices)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(visualAutoSliceResponse{
		SampleRate: sampleRate,
		Frames:     len(samples),
		Onsets:     onsets,
		Slices:     slices,
	})
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func (s *studioApp) fetchVisualWaveformBins(ctx context.Context, asset recording.Asset, start, end int) ([][2]float32, error) {
	span := end - start
	windows := 1
	if span > 1536 {
		windows = min(4, max(1, span/1536))
	}
	var all [][2]float32
	for i := 0; i < windows; i++ {
		wStart := start + i*span/windows
		wEnd := start + (i+1)*span/windows
		if wEnd <= wStart {
			continue
		}
		var bins [][2]float32
		req := map[string]any{"asset": asset, "start": wStart, "end": wEnd}
		if err := s.backend.call(ctx, http.MethodPost, "/api/visual-sampler/waveform", req, &bins); err != nil {
			return nil, err
		}
		all = append(all, bins...)
	}
	return all, nil
}

func decodeMonoWAV(wav []byte) ([]float32, int, error) {
	h, err := audioasset.ReadWAVHeader(bytes.NewReader(wav))
	if err != nil {
		return nil, 0, err
	}
	if h.Frames < 1 || h.Frames > recording.MaxFrames {
		return nil, 0, fmt.Errorf("a sample needs 1 to %d frames", recording.MaxFrames)
	}
	bytesPerSample := h.BitDepth / 8
	need := int(h.Frames) * h.Channels * bytesPerSample
	if int(h.DataOffset)+need > len(wav) {
		return nil, 0, fmt.Errorf("truncated WAV audio payload")
	}
	out := make([]float32, int(h.Frames))
	data := wav[h.DataOffset:]
	invCh := 1.0 / float32(h.Channels)
	off := 0
	for f := 0; f < int(h.Frames); f++ {
		var sum float32
		for c := 0; c < h.Channels; c++ {
			var v float32
			switch {
			case h.Encoding == "float" && h.BitDepth == 32:
				v = math.Float32frombits(binary.LittleEndian.Uint32(data[off : off+4]))
			case h.Encoding == "pcm" && h.BitDepth == 16:
				v = float32(int16(binary.LittleEndian.Uint16(data[off:off+2]))) / 32768.0
			case h.Encoding == "pcm" && h.BitDepth == 24:
				raw := int32(data[off]) | int32(data[off+1])<<8 | int32(int8(data[off+2]))<<16
				v = float32(raw) / 8388608.0
			case h.Encoding == "pcm" && h.BitDepth == 32:
				v = float32(int32(binary.LittleEndian.Uint32(data[off:off+4]))) / 2147483648.0
			default:
				return nil, 0, fmt.Errorf("unsupported WAV bit depth %d", h.BitDepth)
			}
			sum += v
			off += bytesPerSample
		}
		out[f] = sum * invCh
	}
	return out, h.RateHz, nil
}

// detectTransientSlices finds deterministic transient onset boundaries inside
// [startFrame, endFrame) using Hann-windowed spectral flux and short-time
// energy rise, adaptive local thresholding, and minimum slice spacing.
func detectTransientSlices(samples []float32, sampleRate, startFrame, endFrame int, sensitivity, minSliceMS float64, maxSlices int) ([]visualAutoSliceSegment, []int) {
	if endFrame <= startFrame || sampleRate <= 0 || maxSlices < 1 {
		return nil, nil
	}
	const winSize = 512
	const hopSize = 256
	span := endFrame - startFrame
	if span < hopSize {
		return []visualAutoSliceSegment{{Start: startFrame, End: endFrame}}, []int{startFrame}
	}

	numHops := max(1, (span-winSize)/hopSize+1)
	if span < winSize {
		numHops = 1
	}

	hann := make([]float64, winSize)
	for i := 0; i < winSize; i++ {
		hann[i] = 0.5 * (1.0 - math.Cos(2.0*math.Pi*float64(i)/float64(winSize-1)))
	}

	energies := make([]float64, numHops)
	flux := make([]float64, numHops)
	prevMag := make([]float64, winSize/2+1)
	realBuf := make([]float64, winSize)
	imagBuf := make([]float64, winSize)

	for h := 0; h < numHops; h++ {
		base := startFrame + h*hopSize
		var e float64
		for i := 0; i < winSize; i++ {
			var s float64
			if base+i < endFrame {
				s = float64(samples[base+i])
			}
			e += s * s
			realBuf[i] = s * hann[i]
			imagBuf[i] = 0
		}
		energies[h] = math.Sqrt(e / float64(winSize))
		fftRadix2(realBuf, imagBuf)
		var sf float64
		for k := 1; k <= winSize/2; k++ {
			mag := math.Hypot(realBuf[k], imagBuf[k])
			if h > 0 {
				diff := mag - prevMag[k]
				if diff > 0 {
					// Emphasize upper-mid/high-frequency transient attack.
					weight := 1.0 + float64(k)/float64(winSize/2)
					sf += diff * weight
				}
			}
			prevMag[k] = mag
		}
		flux[h] = sf
	}

	maxEnergy := 0.0
	for _, e := range energies {
		if e > maxEnergy {
			maxEnergy = e
		}
	}
	if maxEnergy < 1e-6 {
		return nil, nil
	}

	energyRise := make([]float64, numHops)
	maxRise := 0.0
	maxFlux := 0.0
	for h := 0; h < numHops; h++ {
		if h > 0 {
			rise := energies[h] - energies[h-1]
			if rise > 0 {
				energyRise[h] = rise
				if rise > maxRise {
					maxRise = rise
				}
			}
		} else {
			energyRise[0] = energies[0]
			if energies[0] > maxRise {
				maxRise = energies[0]
			}
		}
		if flux[h] > maxFlux {
			maxFlux = flux[h]
		}
	}

	novelty := make([]float64, numHops)
	for h := 0; h < numHops; h++ {
		fNorm := 0.0
		if maxFlux > 0 {
			fNorm = flux[h] / maxFlux
		}
		eNorm := 0.0
		if maxRise > 0 {
			eNorm = energyRise[h] / maxRise
		}
		novelty[h] = 0.65*fNorm + 0.35*eNorm
	}

	minSliceFrames := max(1, int(math.Round(minSliceMS*float64(sampleRate)/1000.0)))
	minHopGap := max(1, (minSliceFrames+hopSize/2)/hopSize)
	onsets := pickNoveltyOnsets(novelty, energies, maxEnergy, sensitivity, minHopGap, func(h int) int {
		pos := startFrame + h*hopSize
		if h == 0 {
			return startFrame
		}
		lo := max(startFrame, pos)
		hi := min(endFrame-1, pos+winSize-1)
		return refineAttackFrame(samples, lo, hi)
	}, startFrame, endFrame, minSliceFrames, maxSlices)

	return slicesFromOnsets(onsets, startFrame, endFrame, maxSlices)
}

func detectEnvelopeSlices(bins [][2]float32, sampleRate, startFrame, endFrame int, sensitivity, minSliceMS float64, maxSlices int) ([]visualAutoSliceSegment, []int) {
	if len(bins) == 0 || endFrame <= startFrame || sampleRate <= 0 || maxSlices < 1 {
		return nil, nil
	}
	n := len(bins)
	energies := make([]float64, n)
	maxEnergy := 0.0
	for i, b := range bins {
		a := math.Max(math.Abs(float64(b[0])), math.Abs(float64(b[1])))
		energies[i] = a
		if a > maxEnergy {
			maxEnergy = a
		}
	}
	if maxEnergy < 1e-6 {
		return nil, nil
	}
	novelty := make([]float64, n)
	maxRise := 0.0
	for i := 0; i < n; i++ {
		rise := energies[i]
		if i > 0 {
			rise = energies[i] - energies[i-1]
		}
		if rise > 0 {
			novelty[i] = rise
			if rise > maxRise {
				maxRise = rise
			}
		}
	}
	if maxRise > 0 {
		for i := range novelty {
			novelty[i] /= maxRise
		}
	}
	span := endFrame - startFrame
	minSliceFrames := max(1, int(math.Round(minSliceMS*float64(sampleRate)/1000.0)))
	framesPerBin := max(1.0, float64(span)/float64(n))
	minBinGap := max(1, int(math.Round(float64(minSliceFrames)/framesPerBin)))
	onsets := pickNoveltyOnsets(novelty, energies, maxEnergy, sensitivity, minBinGap, func(idx int) int {
		if idx == 0 {
			return startFrame
		}
		return min(endFrame-1, startFrame+idx*span/n)
	}, startFrame, endFrame, minSliceFrames, maxSlices)
	return slicesFromOnsets(onsets, startFrame, endFrame, maxSlices)
}

func pickNoveltyOnsets(novelty, energies []float64, maxEnergy, sensitivity float64, minGap int, toFrame func(int) int, startFrame, endFrame, minSliceFrames, maxSlices int) []int {
	n := len(novelty)
	if n == 0 {
		return nil
	}
	sNorm := math.Max(0, math.Min(1, (sensitivity-1.0)/99.0))
	localBias := 0.02 + (1.0-sNorm)*0.25
	globalFloor := 0.05 + (1.0-sNorm)*0.45
	energyGate := maxEnergy * (0.02 + (1.0-sNorm)*0.22)

	type candidate struct {
		idx   int
		frame int
		score float64
	}
	var candidates []candidate

	if energies[0] >= energyGate {
		candidates = append(candidates, candidate{idx: 0, frame: startFrame, score: max(novelty[0], energies[0]/maxEnergy)})
	}

	const radius = 6
	for i := 1; i < n; i++ {
		prev := novelty[i-1]
		next := 0.0
		if i+1 < n {
			next = novelty[i+1]
		}
		if novelty[i] < prev || novelty[i] <= next {
			continue
		}
		if energies[i] < energyGate {
			continue
		}
		lo := max(0, i-radius)
		hi := min(n, i+radius+1)
		sum := 0.0
		for j := lo; j < hi; j++ {
			sum += novelty[j]
		}
		localMean := sum / float64(hi-lo)
		if novelty[i] >= localMean+localBias && novelty[i] >= globalFloor {
			frame := toFrame(i)
			candidates = append(candidates, candidate{idx: i, frame: frame, score: novelty[i]})
		}
	}

	if len(candidates) == 0 {
		return []int{startFrame}
	}

	var spaced []candidate
	for _, c := range candidates {
		if len(spaced) == 0 {
			spaced = append(spaced, c)
			continue
		}
		last := &spaced[len(spaced)-1]
		if c.frame-last.frame < minSliceFrames || c.idx-last.idx < minGap {
			if c.score > last.score && last.idx != 0 {
				*last = c
			}
			continue
		}
		spaced = append(spaced, c)
	}

	if len(spaced) > maxSlices {
		sort.SliceStable(spaced, func(i, j int) bool {
			if spaced[i].score != spaced[j].score {
				return spaced[i].score > spaced[j].score
			}
			return spaced[i].frame < spaced[j].frame
		})
		spaced = spaced[:maxSlices]
		sort.Slice(spaced, func(i, j int) bool { return spaced[i].frame < spaced[j].frame })
	}

	onsets := make([]int, 0, len(spaced))
	for _, c := range spaced {
		if len(onsets) > 0 && c.frame <= onsets[len(onsets)-1] {
			continue
		}
		if c.frame < endFrame {
			onsets = append(onsets, c.frame)
		}
	}
	return onsets
}

func slicesFromOnsets(onsets []int, startFrame, endFrame, maxSlices int) ([]visualAutoSliceSegment, []int) {
	if len(onsets) == 0 {
		return []visualAutoSliceSegment{{Start: startFrame, End: endFrame}}, []int{startFrame}
	}
	if len(onsets) > maxSlices {
		onsets = onsets[:maxSlices]
	}
	slices := make([]visualAutoSliceSegment, 0, len(onsets))
	for i, s := range onsets {
		e := endFrame
		if i+1 < len(onsets) {
			e = onsets[i+1]
		}
		if e > s {
			slices = append(slices, visualAutoSliceSegment{Start: s, End: e})
		}
	}
	return slices, onsets
}

func refineAttackFrame(samples []float32, lo, hi int) int {
	peak := float32(0)
	for i := lo; i <= hi; i++ {
		a := samples[i]
		if a < 0 {
			a = -a
		}
		if a > peak {
			peak = a
		}
	}
	if peak < 1e-6 {
		return lo
	}
	thresh := peak * 0.15
	for i := lo; i <= hi; i++ {
		a := samples[i]
		if a < 0 {
			a = -a
		}
		if a >= thresh {
			return i
		}
	}
	return lo
}

func fftRadix2(re, im []float64) {
	n := len(re)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			re[i], re[j] = re[j], re[i]
			im[i], im[j] = im[j], im[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		half := size >> 1
		step := -2.0 * math.Pi / float64(size)
		for i := 0; i < n; i += size {
			for k := 0; k < half; k++ {
				angle := step * float64(k)
				wr, wi := math.Cos(angle), math.Sin(angle)
				tr := wr*re[i+k+half] - wi*im[i+k+half]
				ti := wr*im[i+k+half] + wi*re[i+k+half]
				re[i+k+half] = re[i+k] - tr
				im[i+k+half] = im[i+k] - ti
				re[i+k] += tr
				im[i+k] += ti
			}
		}
	}
}
