package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"m31labs.dev/cicada/internal/vocalstudio"
	"m31labs.dev/cicada/kernel/fx/vocoder"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/engine"
	"m31labs.dev/gosx/server"
	"m31labs.dev/gosx/session"
)

const vocalPath = "/studio/vocal-studio"
const vocalRenderPath = "/media/vocals/v1"

func vocalLink(back string) gosx.Node {
	return gosx.El("a", gosx.Attrs(gosx.Attr("href", vocalPath+"?back="+url.QueryEscape(back)), gosx.BoolAttr("data-gosx-native")), gosx.Text("Open Vocal Studio →"))
}

func (s *studioApp) vocalStudio(ctx *server.Context) gosx.Node {
	v, _, problem, ok := s.loadWorkspace(ctx, "", nil)
	if !ok {
		return problem
	}
	attr, attrs, el, txt := gosx.Attr, gosx.Attrs, gosx.El, gosx.Text
	file := func(name, accept string) gosx.Node {
		return el("input", attrs(attr("type", "file"), attr("name", name), attr("accept", accept), gosx.BoolAttr("multiple")))
	}
	num := func(label, key string, lo, hi int) gosx.Node {
		return field(label, el("input", attrs(attr("type", "number"), attr("name", key), attr("min", strconv.Itoa(lo)), attr("max", strconv.Itoa(hi)), attr("value", strconv.Itoa(max(0, lo))), gosx.BoolAttr("required"))))
	}
	group := func(title string, controls ...gosx.Node) gosx.Node {
		return el("section", el("h2", txt(title)), el("div", attrs(attr("class", "vocal-grid")), gosx.Fragment(controls...)))
	}
	form := el("form", attrs(attr("class", "vocal-director"), attr("action", vocalRenderPath), attr("method", "post"), attr("enctype", "multipart/form-data"), gosx.BoolAttr("data-gosx-native")),
		hidden("csrf_token", session.Token(ctx.Request)),
		keepSongFields(v, "vocals"),
		speechPanel(),
		el("section", el("h2", txt("Voice bank")), field("Select WAV takes and an optional session JSON", file("takes", ".wav,.json")),
			el("p", txt("Without a session, each file becomes a phrase. Use the same name before # for alternate takes, like fans#1.wav and fans#2.wav.")),
			field("Phrase", el("select", attrs(attr("name", "cue")))),
			el("div", attrs(attr("class", "foley-pair")),
				el("button", attrs(attr("type", "button"), attr("name", "repeat")), txt("Duplicate phrase")),
				el("button", attrs(attr("type", "button"), attr("name", "omit")), txt("Remove phrase"))),
			field("Sample mapping", el("select", attrs(attr("name", "sample")))),
			el("div", attrs(attr("class", "foley-pair")), num("Recorded MIDI root", "root", 0, 127), num("Recorded intensity", "intensity", 0, 127))),
		group("Performance", num("Start in mix · ms", "at_ms", 0, 59999), num("Gain · dB", "gain_db", -60, 12), num("Pitch · cents", "cents", -600, 600), num("Length · %", "length_pct", 70, 140), num("Trim in · ms", "start_ms", 0, 60000), num("Trim end · 0 = full", "end_ms", 0, 60000), num("MIDI note · 0 = native", "note", 0, 127), num("Velocity layer", "velocity", 0, 127), field("Channel", selectInput("channel", "Clean", []string{"Clean", "Stadium PA"}))),
		group("Crowd director", num("Voices", "people", 1, 512), num("Arrival spread · ms", "spread_ms", 0, 1500), num("Pitch spread · cents", "detune", 0, 400), num("Pan · L to R", "pan", -100, 100), num("Width · %", "width", 0, 100), num("Stadium · %", "stadium_pct", 0, 100)),
		el("section", el("h2", txt("Vocoder")),
			checkbox("vocoderEnabled", "Enable on selected phrase", false),
			vocoderControls(vocoder.Default()),
			el("p", txt("Controls edit the starting sound. Turning off the vocoder removes imported changes.")),
			field("Import vocoder performance JSON into selected phrase", el("input", attrs(attr("type", "file"), attr("name", "vocoderPerformance"), attr("accept", ".json,application/json")))),
			el("p", attrs(attr("data-vocoder-changes", "")), txt("0 imported changes")),
			el("button", attrs(attr("type", "button"), attr("name", "clearVocoderChanges")), txt("Remove changes")),
			el("p", txt("Choose a preset or load the performance saved with a dry take. Render to hear your changes.")),
			el("p", txt("Sing through the effect in Studio → Audio → Live vocoder. Use headphones and arm a take. Your recording stays dry."))),
		el("section", attrs(attr("class", "vocal-mix")), el("h2", txt("Mix")), field("Duration · ms", numberInput("duration_ms", "8000", "100", "60000")), el("audio", attrs(gosx.BoolAttr("controls"))),
			el("button", attrs(attr("type", "submit")), txt("Render preview")),
			el("button", attrs(attr("type", "submit"), attr("name", "keep"), attr("value", "1")), txt("Keep in song")),
			el("p", attrs(attr("role", "status")), txt("Choose your local takes to begin.")),
			el("a", attrs(attr("href", "/studio?tab=arrange"), attr("data-vocal-arrangement", ""), gosx.BoolAttr("hidden")), txt("Open arrangement")),
			el("a", attrs(attr("download", "performance.wav"), gosx.BoolAttr("hidden")), txt("Save WAV")),
			el("button", attrs(attr("type", "button"), attr("name", "save")), txt("Save session JSON"))))
	mount := meterEngine(ctx, engine.Config{Name: "CicadaVocalStudio", Kind: engine.KindSurface, MountID: "vocal-studio", Runtime: engine.RuntimeGoWASM, RequiredCapabilities: []engine.Capability{engine.CapWASM, engine.CapFetch}}, form)
	return studioToolPage("Vocal Studio", studioToolBack(ctx.Request), mount, recoverSongRecipeForm(ctx.Request))
}

func (s *studioApp) vocalRender(w http.ResponseWriter, r *http.Request) {
	_, role := s.collaboration.member(r, false)
	if role != "owner" && role != "editor" {
		http.Error(w, "Editing access is required.", 403)
		return
	}
	select {
	case foleySlots <- struct{}{}:
		defer func() { <-foleySlots }()
	default:
		http.Error(w, "Render slots busy. Try again.", 503)
		return
	}
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		http.Error(w, "Choose WAV files and a vocal session up to 64 MiB.", 400)
		return
	}
	doc, err := vocalstudio.Parse(strings.NewReader(r.PostFormValue("session")))
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	files := r.MultipartForm.File["takes"]
	seen := map[string]bool{}
	for _, h := range files {
		if seen[h.Filename] {
			http.Error(w, "Duplicate filename: "+h.Filename, 400)
			return
		}
		seen[h.Filename] = true
	}
	var b bytes.Buffer
	err = doc.Render(r.Context(), func(name string) ([]byte, error) {
		for _, h := range files {
			if h.Filename == name {
				f, err := h.Open()
				if err != nil {
					return nil, err
				}
				defer f.Close()
				return io.ReadAll(f)
			}
		}
		return nil, fmt.Errorf("select this take with the session")
	}, &b)
	if err != nil {
		http.Error(w, err.Error(), 422)
		return
	}
	if r.PostFormValue("keep") == "1" {
		s.keepSongAudio(w, r, "vocal", b.Bytes(), doc)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(b.Bytes())
}
