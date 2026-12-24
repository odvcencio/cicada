package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"runtime"
	"strconv"
	"time"

	"m31labs.dev/gosx"
	"m31labs.dev/gosx/engine"
	"m31labs.dev/gosx/server"
)

func pluginRackTitle() string {
	if runtime.GOOS == "darwin" {
		return "CLAP, VST3 and Audio Units"
	}
	return "CLAP and VST3 plugins"
}

func (s *studioApp) mountPluginRoutes(app *server.App) {
	app.Mount("GET /api/plugins", http.HandlerFunc(s.proxyPluginsGet))
	app.Mount("POST /api/plugins/inspect", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.proxyPluginsPost(w, r, "/api/plugins/inspect", 30*time.Second)
	}))
	app.Mount("POST /api/plugins/freeze", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.proxyPluginsPost(w, r, "/api/plugins/freeze", 2*time.Minute)
	}))
	app.Mount("POST /api/plugins/unfreeze", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.proxyPluginsPost(w, r, "/api/plugins/unfreeze", 30*time.Second)
	}))
	app.Mount("POST /api/plugins/preview", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.proxyPluginsPost(w, r, "/api/plugins/preview", 45*time.Second)
	}))
}

func writePluginProxyError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error": message,
		"code":  code,
	})
}

func (s *studioApp) proxyPluginsGet(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	path := "/api/plugins"
	if q := r.URL.RawQuery; q != "" {
		path += "?" + q
	}
	var data json.RawMessage
	if err := s.backend.call(r.Context(), http.MethodGet, path, nil, &data); err != nil {
		writePluginProxyError(w, http.StatusBadGateway, "bad_gateway", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(data)
}

func (s *studioApp) proxyPluginsPost(w http.ResponseWriter, r *http.Request, path string, timeout time.Duration) {
	w.Header().Set("Cache-Control", "no-store")
	_, role := s.collaboration.member(r, false)
	if role != "owner" && role != "editor" {
		writePluginProxyError(w, http.StatusForbidden, "forbidden", "Editing access is required.")
		return
	}
	bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
	if err != nil {
		writePluginProxyError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if len(bodyBytes) > 1<<20 {
		writePluginProxyError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "request body exceeds limit")
		return
	}
	var raw json.RawMessage
	if err := json.Unmarshal(bodyBytes, &raw); err != nil {
		writePluginProxyError(w, http.StatusBadRequest, "invalid_json", "expected JSON object")
		return
	}

	back := *s.backend
	client := *back.client
	client.Timeout = timeout
	back.client = &client

	if isCoreWritePOST(path, raw) {
		var out json.RawMessage
		err := back.write(r.Context(), path, raw, &out)
		if err != nil {
			var be *backendError
			if errors.As(err, &be) && len(be.Data) > 0 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(be.Status)
				_, _ = w.Write(be.Data)
				return
			}
			writePluginProxyError(w, 502, "write", err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(out)
		return
	}

	resp, err := back.request(r.Context(), http.MethodPost, path, raw)
	if err != nil {
		writePluginProxyError(w, http.StatusBadGateway, "bad_gateway", err.Error())
		return
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	}
	if sr := resp.Header.Get("X-Cicada-Write-Source-Revision"); sr != "" {
		w.Header().Set("X-Cicada-Write-Source-Revision", sr)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 8<<20))
}

func (s *studioApp) deviceCLAPPluginsRack(ctx *server.Context, v workspace, csrf, trackID string) []gosx.Node {
	edition := 0
	if v.Project != nil {
		edition = v.Project.Edition
	}
	props, _ := json.Marshal(map[string]string{
		"csrf":  csrf,
		"track": trackID,
	})
	mount := meterEngine(ctx, engine.Config{
		Name:                 "CicadaPlugins",
		Kind:                 engine.KindSurface,
		MountID:              "cicada-plugins-" + trackID,
		Runtime:              engine.RuntimeGoWASM,
		Capabilities:         []engine.Capability{engine.CapFetch},
		RequiredCapabilities: []engine.Capability{engine.CapWASM, engine.CapFetch},
		Props:                props,
	}, gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Plugin controls require browser WASM support.")))

	button := func(action, label string) gosx.Node {
		return gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-clap-action", action)), gosx.Text(label))
	}
	pointNumber := func(key, label string) gosx.Node {
		return gosx.El("label", gosx.Attrs(gosx.Attr("class", "lane-number")), gosx.Text(label),
			gosx.El("input", gosx.Attrs(gosx.Attr("type", "number"), gosx.Attr("step", "any"), gosx.Attr("aria-label", "Point "+key),
				gosx.BoolAttr("data-studio-view-control"), gosx.Attr("data-clap-field", "lane-"+key))))
	}
	rack := gosx.El("div", gosx.Attrs(
		gosx.Attr("class", "clap-rack"),
		gosx.BoolAttr("data-clap-rack"),
		gosx.Attr("data-clap-track", trackID),
		gosx.Attr("data-clap-revision", v.Revision),
		gosx.Attr("data-clap-source-revision", v.SourceRevision),
		gosx.Attr("data-clap-generation", v.Generation),
		gosx.Attr("data-clap-csrf", csrf),
		gosx.Attr("data-clap-edition", strconv.Itoa(edition)),
	),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "plugin-chain"), gosx.Attr("role", "group"), gosx.Attr("aria-label", "Plugin chain"), gosx.BoolAttr("data-plugin-chain"), gosx.BoolAttr("hidden"))),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "clap-setup")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "action-form"), gosx.BoolAttr("data-preset-load"), gosx.BoolAttr("hidden")),
				field("Saved chain", gosx.El("select", gosx.Attrs(gosx.Attr("data-clap-field", "preset"), gosx.BoolAttr("data-studio-view-control")))),
				button("load-preset", "Load preset"),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "action-form"), gosx.BoolAttr("data-clap-preset-save"), gosx.BoolAttr("hidden")),
				field("Chain name", gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("data-clap-field", "preset-name"),
					gosx.Attr("placeholder", "New preset name"), gosx.Attr("maxlength", "64"), gosx.BoolAttr("data-studio-view-control")))),
				button("save-preset", "Save preset"),
			),
			gosx.El("div", gosx.Attrs(gosx.BoolAttr("data-plugin-source")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "action-form")),
					field("Plugin", gosx.El("select", gosx.Attrs(
						gosx.Attr("data-clap-field", "plugin"),
						gosx.Attr("aria-label", "Installed plugin"),
						gosx.BoolAttr("data-studio-view-control"),
					), gosx.El("option", gosx.Attrs(gosx.Attr("value", "")), gosx.Text("Choose a plugin…")))),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-clap-action", "refresh")), gosx.Text("Refresh")),
				),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "action-form")),
					field("Custom path", gosx.El("input", gosx.Attrs(
						gosx.Attr("type", "text"),
						gosx.Attr("data-clap-field", "custom-path"),
						gosx.Attr("placeholder", "Path to plugin or bundle"),
						gosx.Attr("aria-label", "Custom plugin path"),
						gosx.Attr("spellcheck", "false"),
						gosx.BoolAttr("data-studio-view-control"),
					))),
					gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-clap-action", "inspect")), gosx.Text("Inspect")),
				),
				gosx.El("div", gosx.Attrs(gosx.BoolAttr("data-plugin-classes"), gosx.BoolAttr("hidden")),
					field("Plugin in bundle", gosx.El("select", gosx.Attrs(
						gosx.Attr("data-clap-field", "class"),
						gosx.BoolAttr("data-studio-view-control"),
					))),
				),
			),
			gosx.El("div", gosx.Attrs(gosx.BoolAttr("data-plugin-inserts"), gosx.BoolAttr("hidden")),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "action-form")),
					field("Insert effect", gosx.El("select", gosx.Attrs(gosx.Attr("data-clap-field", "insert"), gosx.BoolAttr("data-studio-view-control")))),
					button("add-insert", "Add effect"),
				),
				gosx.El("input", gosx.Attrs(gosx.Attr("data-clap-field", "insert-path"), gosx.Attr("aria-label", "Effect path"), gosx.Attr("placeholder", "Path to plugin or bundle"), gosx.BoolAttr("data-studio-view-control"), gosx.BoolAttr("hidden"))),
				gosx.El("select", gosx.Attrs(gosx.Attr("data-clap-field", "insert-class"), gosx.Attr("aria-label", "Effect in bundle"), gosx.BoolAttr("data-studio-view-control"), gosx.BoolAttr("hidden"))),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "action-form"), gosx.BoolAttr("data-insert-actions"), gosx.BoolAttr("hidden")),
					button("earlier", "Move earlier"), button("later", "Move later"), button("bypass-insert", "Bypass effect"), button("remove-insert", "Remove"), button("restart-insert", "Restart effect"),
				),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "action-form")),
				field("Mode", gosx.El("select", gosx.Attrs(
					gosx.Attr("data-clap-field", "mode"),
					gosx.Attr("aria-label", "Plugin mode"),
					gosx.BoolAttr("data-studio-view-control"),
				),
					gosx.El("option", gosx.Attrs(gosx.Attr("value", "effect")), gosx.Text("Effect")),
					gosx.El("option", gosx.Attrs(gosx.Attr("value", "instrument")), gosx.Text("Instrument")),
				)),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-clap-action", "toggle-live"), gosx.Attr("aria-pressed", "false")), gosx.Text("Live preview")),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-clap-action", "toggle-bypass"), gosx.Attr("aria-pressed", "false"), gosx.BoolAttr("hidden")), gosx.Text("Bypass")),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-clap-action", "test-note"), gosx.BoolAttr("hidden")), gosx.Text("Test note")),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-clap-action", "restart"), gosx.BoolAttr("hidden")), gosx.Text("Restart worker")),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "action-form")),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-clap-action", "freeze")), gosx.Text("Freeze")),
				button("refresh-live", "Refresh rack"),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-clap-action", "unfreeze"), gosx.BoolAttr("hidden")), gosx.Text("Unfreeze")),
			),
			gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted"), gosx.Attr("role", "status"), gosx.BoolAttr("data-clap-frozen-info"), gosx.BoolAttr("hidden"))),
			gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted"), gosx.Attr("role", "status"), gosx.BoolAttr("data-clap-status")), gosx.Text("Scanning for plugins…")),
		),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "clap-params"), gosx.BoolAttr("data-clap-params"))),
		gosx.El("section", gosx.Attrs(gosx.Attr("class", "plugin-lane"), gosx.Attr("aria-label", "Plugin automation"), gosx.BoolAttr("data-plugin-lane"), gosx.BoolAttr("hidden")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "lane-toolbar")),
				gosx.El("strong", gosx.Attrs(gosx.BoolAttr("data-lane-title"))),
				gosx.El("select", gosx.Attrs(gosx.Attr("aria-label", "Curve shape"), gosx.Attr("data-clap-field", "lane-curve"), gosx.BoolAttr("data-studio-view-control")),
					gosx.El("option", gosx.Attrs(gosx.Attr("value", "linear")), gosx.Text("Linear")),
					gosx.El("option", gosx.Attrs(gosx.Attr("value", "hold")), gosx.Text("Hold"))),
				button("lane-apply", "Apply lane"), button("lane-cancel", "Cancel")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "lane-plot"), gosx.BoolAttr("data-lane-plot"), gosx.Attr("role", "group"), gosx.Attr("aria-label", "Automation points in quarter notes"))),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "lane-axis"), gosx.BoolAttr("aria-hidden"))),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "lane-toolbar")),
				pointNumber("beat", "Beat"), pointNumber("value", "Value"), button("lane-add", "Add point"), button("lane-remove", "Remove point"), button("lane-clear", "Clear lane")),
			gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted"), gosx.BoolAttr("data-lane-info"), gosx.Attr("role", "status"))),
		),
		mount,
	)
	return []gosx.Node{rack}
}
