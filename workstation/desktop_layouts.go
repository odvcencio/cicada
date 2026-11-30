package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"m31labs.dev/cicada/host/studiolayout"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/command"
)

const desktopLayoutPath = "/__studio/layouts"

func desktopLayoutMenu(owner bool) gosx.Node {
	rows := make([]gosx.Node, 0, len(studiolayout.Presets))
	for _, preset := range studiolayout.Presets {
		shortcut := command.KeyShortcuts(preset.Shortcut)
		key := strings.TrimPrefix(preset.Shortcut, "Mod+Alt+")
		rows = append(rows, gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"),
			gosx.Attr("data-gosx-command", "layout.recall."+preset.ID), gosx.Attr("data-layout-id", preset.ID),
			gosx.Attr("aria-pressed", "false"), gosx.Attr("aria-keyshortcuts", shortcut)),
			gosx.El("strong", gosx.Text(preset.Name)), gosx.El("small", gosx.Text(preset.Description)),
			gosx.El("kbd", gosx.Attrs(gosx.Attr("aria-hidden", "true")), gosx.Text("Ctrl+Alt+"+key+" / ⌘⌥"+key))))
	}
	var saved gosx.Node
	if owner {
		saved = gosx.El("section", gosx.Attrs(gosx.Attr("class", "desktop-layout-saved"), gosx.BoolAttr("data-layout-library"), gosx.Attr("aria-labelledby", "desktop-layout-saved-title")),
			gosx.El("h3", gosx.Attrs(gosx.Attr("id", "desktop-layout-saved-title")), gosx.Text("Saved layouts")),
			gosx.El("ul", gosx.Attrs(gosx.BoolAttr("data-layout-entries"))),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "desktop-layout-save")),
				field("Layout name", gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("aria-label", "Layout name"),
					gosx.Attr("maxlength", "40"), gosx.Attr("autocomplete", "off"), gosx.BoolAttr("data-studio-view-control"), gosx.BoolAttr("data-layout-name")))),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.BoolAttr("data-layout-save")), gosx.Text("Save current layout"))),
			gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.BoolAttr("data-layout-update"), gosx.BoolAttr("hidden")), gosx.Text("Update saved layout")))
	}
	return gosx.El("details", gosx.Attrs(gosx.Attr("class", "desktop-layouts"), gosx.BoolAttr("data-desktop-layouts")),
		gosx.El("summary", gosx.Attrs(gosx.Attr("aria-label", "Desktop layouts")),
			gosx.El("span", gosx.Text("Layouts")), gosx.El("span", gosx.Attrs(gosx.BoolAttr("data-layout-active"), gosx.BoolAttr("hidden")))),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "desktop-layout-panel")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "desktop-layout-presets"), gosx.Attr("role", "group"), gosx.Attr("aria-label", "Built-in layouts")), gosx.Fragment(rows...)),
			saved,
			gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted"), gosx.Attr("role", "status"), gosx.BoolAttr("data-layout-status")))))
}

func (s *studioApp) serveDesktopLayouts(w http.ResponseWriter, r *http.Request) {
	if _, role := s.collaboration.member(r, false); role != "owner" {
		http.Error(w, "Saved desktop layouts are available to the Studio owner.", http.StatusForbidden)
		return
	}
	var payload any
	if r.Method == http.MethodPost {
		var data json.RawMessage
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		if err := d.Decode(&data); err != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "Send one desktop layout.", http.StatusBadRequest)
			return
		}
		payload = data
	}
	response, err := s.backend.request(r.Context(), r.Method, "/api/studio-layouts", payload)
	if err != nil {
		http.Error(w, "Saved layouts are unavailable. Try opening Layouts again.", http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	w.Header().Set("Content-Type", response.Header.Get("Content-Type"))
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(response.Body, 256<<10))
}
