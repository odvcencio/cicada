package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/host/recording"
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
const visualMapFormLimit = 3*instrumentpack.MaxManifestBytes + (16 << 10)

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
	envelope := edit.Envelope{Version: edit.EnvelopeVersion, Revision: v.Revision, Intents: intents}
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
	if path == "/api/visual-sampler/export" {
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
	if path == "/api/visual-sampler/export" || path == "/api/visual-sampler/import" || path == "/api/soundpack-library/save" || path == "/api/soundpack-library/audition" {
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
				selectField("sample", "Sample to map"), row("visual-buttons", button("map", "Map to key"), button("layer", "Split velocity"))),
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
