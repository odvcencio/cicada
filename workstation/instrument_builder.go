package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/instrument"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/engine"
	"m31labs.dev/gosx/server"
	"m31labs.dev/gosx/session"
)

const instrumentBuilderPath = "/studio/build-instrument"
const instrumentDraftMedia = "/media/instrument-draft"

type instrumentDraft struct{ Declaration, Phrase string }

type generatedInstrumentSample struct {
	Asset    recording.Asset
	Root     int
	Velocity int
	GateMS   int
	Track    string
	Phrase   string
	Graph    string
}

func instrumentBuilderLink(back string) gosx.Node {
	if location, err := workspaceLocation(back); err == nil {
		back = location
	} else {
		back = "/studio"
	}
	q := url.Values{"back": {back}}
	return gosx.El("a", gosx.Attrs(gosx.Attr("href", instrumentBuilderPath+"?"+q.Encode()), gosx.BoolAttr("data-gosx-native")), gosx.Text("Build an instrument"))
}

func (s *studioApp) buildInstrumentPage(ctx *server.Context) gosx.Node {
	r := ctx.Request
	back := studioToolBack(r)
	v, _, problem, ok := s.loadWorkspace(ctx, "", nil)
	if !ok {
		return problem
	}
	if v.Project == nil || !v.Valid || v.Project.Edition < 2 {
		return studioToolPage("Build an instrument", back, toolStatus("Open a valid edition-2 score to add an instrument."))
	}
	csrf := session.Token(r)
	starter := r.FormValue("starter")
	if r.Method == http.MethodGet && r.URL.Query().Get("design") == "1" {
		return designPage(ctx, v, back, starter)
	}
	patch, ok := instrument.FindPatch(starter)
	if !ok {
		patch, _ = instrument.FindPatch("silk-pluck")
	}
	base := "my-instrument"
	declaration, _ := patch.Source(availableInstrumentName(v.Project, base))
	track := availableInstrumentTrack(v.Project, base)
	preview := ""
	phrase := "velocity"
	root, velocity, gate := "60", "96", "900"
	pack := graphPackSettings(r, soundpackNameInSong(v.Project, "my_soundpack", "", ""))
	feedback := gosx.Fragment()
	if r.Method == http.MethodGet && r.URL.Query().Get("generated") != "" {
		retained, ok := s.draft(r.URL.Query().Get("generated"), workspaceOwner(r))
		var sample generatedInstrumentSample
		if !ok || retained.Kind != "generated-sample" || json.Unmarshal([]byte(retained.Source), &sample) != nil {
			feedback = toolStatus("The source graph draft expired. Load a starter to begin again.")
		} else {
			declaration, track, phrase = sample.Graph, sample.Track, sample.Phrase
			root, velocity, gate = strconv.Itoa(sample.Root), strconv.Itoa(sample.Velocity), strconv.Itoa(sample.GateMS)
		}
	}
	if r.Method == http.MethodPost {
		declaration, track, phrase = r.PostFormValue("declaration"), strings.TrimSpace(r.PostFormValue("track")), r.PostFormValue("phrase")
		root, velocity, gate = r.PostFormValue("root"), r.PostFormValue("sample_velocity"), r.PostFormValue("gate_ms")
		if _, role := s.collaboration.member(r, false); role != "owner" && role != "editor" {
			ctx.SetStatus(http.StatusForbidden)
			return studioToolPage("Build an instrument", back, toolStatus("Editing access is required to build an instrument."))
		}
		var designed *edit.AddPreset
		if r.PostFormValue("design") == "1" {
			values := make(map[string]string)
			for k := range r.PostForm {
				values[k] = r.PostFormValue(k)
			}
			var err error
			designed, err = designIntent(values)
			if err == nil {
				declaration, err = designed.Declaration()
			}
			if err != nil {
				return studioToolPage("Sound designer", back, toolStatus(err.Error()+" Go back to adjust your design."))
			}
			root, velocity, gate = "60", "96", "900"
		}
		definition, err := instrument.ParseDeclaration(declaration)
		if err == nil {
			switch r.PostFormValue("intent") {
			case "graph":
				// Open the full editable declaration without a score mutation.
			case "pack":
				var id string
				id, err = s.buildGraphSoundpack(r.Context(), pack, declaration, v, workspaceOwner(r))
				if err == nil {
					q := url.Values{"generated_pack": {id}, "back": {back}}
					return studioToolRedirect(ctx, visualSamplerPath+"?"+q.Encode(), "Generated soundpack ready")
				}
			case "sample":
				rootNote, rootErr := strconv.Atoi(root)
				strength, velocityErr := strconv.Atoi(velocity)
				duration, gateErr := strconv.Atoi(gate)
				if rootErr != nil || velocityErr != nil || gateErr != nil {
					feedback = toolStatus("Choose whole numbers for the root, velocity, and hold time.")
					break
				}
				input := struct {
					Declaration            string
					Root, Velocity, GateMS int
				}{declaration, rootNote, strength, duration}
				var result generatedInstrumentSample
				err = s.backend.call(r.Context(), http.MethodPost, "/api/instrument-draft/sample", input, &result)
				if err == nil {
					result.Graph, result.Track, result.Phrase = declaration, track, phrase
					result.Velocity, result.GateMS = strength, duration
					data, _ := json.Marshal(result)
					var id string
					id, err = s.storeDraft(string(data), v.Revision, workspaceOwner(r), "generated-sample")
					if err == nil {
						q := url.Values{"generated": {id}, "back": {back}}
						return studioToolRedirect(ctx, visualSamplerPath+"?"+q.Encode(), "Generated sample ready")
					}
				}
			case "preview":
				if phrase != "velocity" && phrase != "sustain" {
					feedback = toolStatus("Choose an audition phrase.")
					break
				}
				data, _ := json.Marshal(instrumentDraft{Declaration: declaration, Phrase: phrase})
				preview, err = s.storeDraft(string(data), v.Revision, workspaceOwner(r), "instrument-preview")
			case "add":
				gen := r.PostFormValue("generation")
				if version, sources := r.PostFormValue("revision"), r.PostFormValue("source_revision"); version != v.Revision || sources == "" || sources != v.SourceRevision || (v.Generation != "" && gen != v.Generation) {
					feedback = toolStatus("The score changed while you were editing. Check the destination track and try again.")
					break
				}
				if gen == "" {
					gen = v.Generation
				}
				request := withWritePreconditions(r.Context(), v.Revision, v.SourceRevision, gen)
				var intent edit.Intent = &edit.AddInstrument{Track: track, Declaration: declaration}
				if designed != nil {
					intent = designed
				}
				envelope := edit.Envelope{Version: edit.EnvelopeVersion, Revision: v.Revision, SourceRevision: v.SourceRevision, Generation: gen, Intents: []edit.Intent{intent}}
				err = s.backend.call(request, http.MethodPost, "/api/intents", envelope, nil)
				if err == nil {
					from, _ := url.Parse(back)
					q := from.Query()
					q.Set("dock", "device")
					q.Set("region", "detail")
					q.Set("deviceTrack", track)
					return studioToolRedirect(ctx, "/studio?"+q.Encode(), "Instrument added · "+definition.Name)
				}
			default:
				feedback = toolStatus("Choose how to use the graph.")
			}
		}
		if err != nil {
			feedback = toolStatus(err.Error())
		}
	}
	var starters []gosx.Node
	for _, item := range instrument.Patches() {
		starters = append(starters, gosx.El("option", gosx.Attrs(gosx.Attr("value", item.ID), gosx.Attr("selected", item.ID == patch.ID)), gosx.Text(item.Name)))
	}
	choose := gosx.El("form", gosx.Attrs(gosx.Attr("method", "get"), gosx.Attr("action", instrumentBuilderPath), gosx.Attr("class", "instrument-starter"), gosx.BoolAttr("data-gosx-native")), hidden("back", back),
		field("Synth starter", gosx.El("select", gosx.Attrs(gosx.Attr("name", "starter")), gosx.Fragment(starters...))), submit("", "", "Load starter"))
	phraseControl := gosx.El("select", gosx.Attrs(gosx.Attr("name", "phrase")),
		gosx.El("option", gosx.Attrs(gosx.Attr("value", "velocity"), gosx.Attr("selected", phrase != "sustain")), gosx.Text("Velocity ladder and octaves")),
		gosx.El("option", gosx.Attrs(gosx.Attr("value", "sustain"), gosx.Attr("selected", phrase == "sustain")), gosx.Text("Held note and release")))
	var listen gosx.Node = gosx.Fragment()
	if preview != "" {
		listen = gosx.El("audio", gosx.Attrs(gosx.BoolAttr("controls"), gosx.Attr("preload", "metadata"), gosx.Attr("src", instrumentDraftMedia+"?id="+preview), gosx.Attr("aria-label", "Play instrument preview")))
	}
	graph := field("Instrument graph", gosx.El("textarea", gosx.Attrs(gosx.Attr("name", "declaration"), gosx.Attr("aria-label", "Instrument graph"), gosx.Attr("rows", 15), gosx.Attr("spellcheck", "false"), gosx.Attr("autocapitalize", "off"), gosx.BoolAttr("required")), gosx.Text(declaration)))
	sample := gosx.El("details", gosx.El("summary", gosx.Text("Generate a sample")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "graph-pack-settings")),
			field("Root MIDI note", numberInput("root", root, "0", "127")),
			field("Sample velocity", numberInput("sample_velocity", velocity, "1", "127")),
			field("Hold time · ms", numberInput("gate_ms", gate, "20", "3500"))),
		submit("intent", "sample", "Render into Visual Sampler"))
	form := gosx.El("form", gosx.Attrs(gosx.Attr("method", "post"), gosx.Attr("action", instrumentBuilderPath), gosx.Attr("class", "instrument-draft"), gosx.BoolAttr("data-gosx-native")),
		hidden("back", back), hidden("csrf_token", csrf), hidden("starter", patch.ID), hidden("revision", v.Revision), hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "instrument-source-pane")),
			graph, field("Audition phrase", phraseControl), listen, field("New track name", textInput("track", track)),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "actions")), submit("intent", "preview", "Preview sound"), submit("intent", "add", "Add to song"))),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "instrument-render-pane")), pack.controls(r.URL.Query().Get("generated") == ""), sample))
	mount := meterEngine(ctx, engine.Config{
		Name: "CicadaGraphPackBuilder", Kind: engine.KindSurface,
		MountID: "cicada-graph-pack-builder", Runtime: engine.RuntimeGoWASM,
		RequiredCapabilities: []engine.Capability{engine.CapWASM},
	}, gosx.El("span", gosx.Attrs(gosx.BoolAttr("hidden"))))
	return studioToolPage("Build an instrument", back,
		choose, feedback, form, mount)
}

func (s *studioApp) serveInstrumentDraft(w http.ResponseWriter, r *http.Request) {
	draft, ok := s.draft(r.URL.Query().Get("id"), workspaceOwner(r))
	if !ok || draft.Kind != "instrument-preview" {
		http.NotFound(w, r)
		return
	}
	var input instrumentDraft
	if json.Unmarshal([]byte(draft.Source), &input) != nil {
		http.NotFound(w, r)
		return
	}
	response, err := s.backend.request(r.Context(), http.MethodPost, "/api/instrument-draft/preview", input)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	defer response.Body.Close()
	const maxPreview = 2 << 20
	data, err := io.ReadAll(io.LimitReader(response.Body, maxPreview+1))
	if err != nil || len(data) > maxPreview {
		http.Error(w, "Instrument preview could not be played", http.StatusBadGateway)
		return
	}
	if response.StatusCode != http.StatusOK {
		http.Error(w, string(data), response.StatusCode)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	http.ServeContent(w, r, "instrument.wav", time.Time{}, bytes.NewReader(data))
}
