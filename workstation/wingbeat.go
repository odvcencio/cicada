package main

import (
	_ "embed"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/evanw/esbuild/pkg/api"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
)

//go:embed assets/wingbeat.ts
var wingbeatTS string

//go:embed assets/wingbeat.css
var wingbeatCSS []byte

var wingbeatScript = sync.OnceValue(func() api.TransformResult {
	return api.Transform(wingbeatTS, api.TransformOptions{Loader: api.LoaderTS, Target: api.ES2020, Format: api.FormatIIFE, Sourcefile: "wingbeat.ts"})
})

func (s *studioApp) mountWingbeat(app *server.App) {
	app.Mount("GET /wingbeat.js", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		script := wingbeatScript()
		if len(script.Errors) != 0 {
			http.Error(w, script.Errors[0].Text, 500)
			return
		}
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = w.Write(script.Code)
	}))
	app.Mount("GET /wingbeat.css", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = w.Write(wingbeatCSS)
	}))
	for _, path := range []string{"GET /api/wingbeat", "GET /api/wingbeat/frame", "GET /api/wingbeat/movie/{id}", "POST /api/wingbeat"} {
		app.Mount(path, http.HandlerFunc(s.serveWingbeat))
	}
}

func (s *studioApp) serveWingbeat(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Query().Has("track") {
		// Dry inputs may contain material that wasn't audible in the mix.
		_, role := s.collaboration.member(r, false)
		if role != "owner" && role != "editor" {
			writePluginProxyError(w, 403, "forbidden", "Editing access is required for separate tracks.")
			return
		}
	}
	if r.Method == http.MethodPost {
		if r.Header.Get("Origin") != "http://"+r.Host || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			writePluginProxyError(w, 403, "origin", "Wingbeat requires a same-origin JSON request.")
			return
		}
		_, role := s.collaboration.member(r, false)
		if role != "owner" && role != "editor" {
			writePluginProxyError(w, 403, "forbidden", "Editing access is required.")
			return
		}
		proxyBackendStream(w, r, s.backend)
		return
	}
	// Stream large movies straight to the client. Only the backend's matching
	// completed job can be read and no filesystem path comes from the browser.
	back := *s.backend
	if r.PathValue("id") != "" {
		client := *back.client
		client.Timeout = 30 * time.Minute
		back.client = &client
	}
	resp, err := back.request(r.Context(), http.MethodGet, r.URL.RequestURI(), nil)
	if err != nil {
		writePluginProxyError(w, 502, "backend", err.Error())
		return
	}
	defer resp.Body.Close()
	for _, name := range []string{"Content-Type", "Content-Length", "Content-Disposition", "X-Wingbeat-Frame", "X-Wingbeat-Playing"} {
		if value := resp.Header.Get(name); value != "" {
			w.Header().Set(name, value)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func wingbeatPanel() gosx.Node {
	el, a, text := gosx.El, gosx.Attr, gosx.Text
	item := func(tag, id string, children ...gosx.Node) gosx.Node {
		return el(tag, gosx.Attrs(a("id", "wb-"+id)), gosx.Fragment(children...))
	}
	button := func(id, label string) gosx.Node {
		return el("button", gosx.Attrs(a("type", "button"), a("id", "wb-"+id)), text(label))
	}
	number := func(id, value, step string) gosx.Node {
		return el("input", gosx.Attrs(a("id", "wb-"+id), a("type", "number"), a("step", step), a("value", value), a("data-studio-view-control", "")))
	}
	partLength := func(id string) gosx.Node {
		return item("label", id+"-label", text("WAV parts"), item("select", id,
			el("option", gosx.Attrs(a("value", "0")), text("Auto")),
			el("option", gosx.Attrs(a("value", "600")), text("10 min")),
			el("option", gosx.Attrs(a("value", "1800")), text("30 min")),
			el("option", gosx.Attrs(a("value", "3600")), text("60 min")),
		))
	}
	selectPreset := func(side string) gosx.Node {
		return el("label", gosx.Attrs(a("class", "wb-preset")), text(side), item("select", "preset-"+side))
	}
	return item("section", "panel",
		item("div", "stage",
			el("img", gosx.Attrs(a("id", "wb-frame"), a("alt", "Wingbeat · light ribbons follow the performance"), a("draggable", "false"))),
			item("div", "top", item("div", "title"), button("full", "⛶  Fullscreen")),
			item("div", "readout", item("span", "notes"), item("span", "time")),
			button("leave", "Exit performance"),
		),
		item("div", "controls",
			button("play", "▶  Play"),
			selectPreset("A"),
			item("label", "blend", text("Morph"), el("input", gosx.Attrs(a("type", "range"), a("id", "wb-position"), a("min", "0"), a("max", "100"), a("value", "0"))), item("output", "amount", text("0%"))),
			selectPreset("B"),
		),
		item("div", "source",
			item("label", "input-label", text("Record"), item("select", "input",
				el("option", gosx.Attrs(a("value", "")), text("Playback only")),
				el("option", gosx.Attrs(a("value", "mono1")), text("Playback + input 1")),
				el("option", gosx.Attrs(a("value", "mono2")), text("Playback + input 2")),
				el("option", gosx.Attrs(a("value", "stereo")), text("Playback + stereo")),
				el("option", gosx.Attrs(a("value", "routed")), text("Playback + armed tracks")),
			)),
			item("label", "gain-label", text("Input gain"), el("input", gosx.Attrs(a("type", "range"), a("id", "wb-gain"), a("min", "1"), a("max", "200"), a("value", "100"))), item("output", "gain-value", text("100%"))),
			item("label", "separate-label", el("input", gosx.Attrs(a("type", "checkbox"), a("id", "wb-separate"))), text("Separate WAVs")),
			partLength("part-length"),
			el("meter", gosx.Attrs(a("id", "wb-meter"), a("min", "0"), a("max", "1"), a("value", "0"), a("high", "0.9"), a("optimum", "0.5"), a("aria-label", "Recorded input peak"))),
			el("button", gosx.Attrs(a("id", "wb-routes"), a("type", "button"), a("aria-expanded", "false"), a("aria-controls", "wb-routing")), text("Input routing")),
			item("span", "device"),
		),
		el("section", gosx.Attrs(a("id", "wb-routing"), a("aria-label", "Input routing"), gosx.BoolAttr("hidden")),
			item("div", "route-bar", item("strong", "route-count"), item("span", "route-help", text("Each armed track gets a dry WAV. Gain affects the movie."))),
			item("div", "route-list"),
			item("div", "route-editor",
				item("label", "route-name-label", text("Track"), el("input", gosx.Attrs(a("id", "wb-route-name"), a("type", "text"), a("list", "wb-track-names"), a("maxlength", "48"), a("placeholder", "Name or score track"), a("autocomplete", "off")))),
				item("datalist", "track-names"),
				item("label", "left-label", text("Input"), item("select", "route-left")),
				item("label", "right-label", text("Right"), item("select", "route-right")),
				item("label", "level-label", text("Gain %"), el("input", gosx.Attrs(a("id", "wb-route-gain"), a("type", "number"), a("min", "1"), a("max", "200"), a("value", "100")))),
				button("route-save", "Add track"), button("route-clear", "Cancel edit"),
			),
		),
		el("div", gosx.Attrs(a("id", "wb-punch"), gosx.BoolAttr("hidden")),
			item("label", "punch-label", el("input", gosx.Attrs(a("type", "checkbox"), a("id", "wb-punch-on"), a("data-studio-view-control", ""))), text("Punch in")),
			item("label", "punch-start", text("In"), number("punch-from", "0", "1")),
			item("label", "punch-end", text("Out"), number("punch-to", "960", "1")),
			item("span", "punch-info", text("Song ticks · Keep the full pass, select only the punch")),
		),
		el("section", gosx.Attrs(a("id", "wb-lanes"), a("aria-label", "Synced take lanes"), gosx.BoolAttr("hidden")),
			item("div", "lane-head", item("strong", "lane-title", text("Take lanes")), item("select", "lane-group"), item("span", "lane-rate"), button("lane-refresh", "Refresh")),
			item("div", "lane-rows"),
			item("div", "lane-form",
				item("label", "lane-target", text("Apply to"), item("select", "lane-scope")),
				item("label", "lane-start", text("In"), number("lane-from", "0", "1")),
				item("label", "lane-end", text("Out"), number("lane-to", "960", "1")),
				item("label", "lane-db", text("Gain dB"), number("lane-gain", "0", "0.1")),
				item("label", "lane-ms", text("Crossfade ms"), number("lane-fade", "5", "1")),
				button("lane-apply", "Place in arrangement"),
			),
			el("div", gosx.Attrs(a("role", "status"), a("id", "wb-lane-detail"))),
		),
		item("div", "delivery",
			el("button", gosx.Attrs(a("id", "wb-lane-toggle"), a("type", "button"), a("aria-expanded", "false"), a("aria-controls", "wb-lanes")), text("Take lanes")),
			button("refresh", "Recovery"),
			item("label", "sweep-label", el("input", gosx.Attrs(a("type", "checkbox"), a("id", "wb-sweep"))), text("Sweep to B")),
			el("span", gosx.Attrs(a("id", "wb-status"), a("role", "status")), text("Connecting to Studio…")),
			el("a", gosx.Attrs(a("id", "wb-download"), gosx.BoolAttr("download"), gosx.BoolAttr("hidden")), text("Download MOV")),
			el("button", gosx.Attrs(a("type", "button"), a("id", "wb-audio"), gosx.BoolAttr("hidden")), text("Finish WAVs")),
			button("record", "Record set"),
			button("export", "Export video"),
		),
		item("div", "files"),
		el("section", gosx.Attrs(a("id", "wb-recovery"), a("aria-label", "Recording recovery"), gosx.BoolAttr("hidden")),
			item("label", "recovery-title", text("Interrupted sets"), item("select", "sets")),
			item("span", "detail"),
			partLength("recover-length"),
			button("recover", "Recover video"),
			button("recover-audio", "Recover WAVs"),
			button("forget", "Discard"),
			button("hide-recovery", "Close"),
		),
	)
}
