package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/workstation/ui"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/action"
)

const placementSelectionFormID = "placement-selection-form"
const placementSelectionField = "selected-clip:"
const placementSelectionQuery = "clipSelection"
const placementSelectionScriptPath = "/placement-selection.js"

//go:embed assets/placement-selection.js
var placementSelectionScript []byte

func servePlacementSelectionScript(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	_, _ = w.Write(placementSelectionScript)
}

func placementSelectionBar(v workspace, csrf, primary string, selected []string) gosx.Node {
	attrs := gosx.Attrs(gosx.Attr("class", "placement-selection"), gosx.BoolAttr("data-placement-selection"))
	if len(selected) != 0 {
		attrs = append(attrs, gosx.BoolAttr("open"))
	}
	start := gosx.El("input", gosx.Attrs(gosx.Attr("type", "text"), gosx.Attr("name", "at"),
		gosx.Attr("placeholder", "@9.1.1 or ticks"), gosx.Attr("aria-label", "Start at"), gosx.BoolAttr("data-studio-view-control")))
	form := ui.ActionForm(ui.ActionFormProps{ID: placementSelectionFormID, Action: "/__actions/placement-selection", CSRF: csrf, Revision: v.Revision, ReturnTo: placementURL(primary)},
		hidden("source_revision", v.SourceRevision),
		gosx.El("span", gosx.Attrs(gosx.Attr("class", "placement-selection-count"), gosx.BoolAttr("data-placement-selection-count"), gosx.Attr("aria-live", "polite"), gosx.BoolAttr("hidden"))),
		field("Start at", start),
		submit("action", "move", "Move selected"), submit("action", "duplicate", "Duplicate selected"),
		submit("action", "consolidate", "Consolidate"), submit("action", "group", "Group tracks"),
		gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.BoolAttr("data-placement-selection-clear"), gosx.BoolAttr("hidden")), gosx.Text("Clear selection")))
	return gosx.El("details", attrs,
		gosx.El("summary", gosx.Text("Select clips")),
		form,
		gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted placement-selection-hint")), gosx.Text("Click clips across tracks. Leave Start at empty to duplicate after the selection.")))
}

func placementSelectionItem(id, track string, checked bool) gosx.Node {
	attrs := gosx.Attrs(gosx.Attr("type", "checkbox"), gosx.Attr("name", placementSelectionField+id),
		gosx.Attr("value", "on"), gosx.Attr("form", placementSelectionFormID), gosx.Attr("aria-label", "Select clip "+id+" on "+track),
		gosx.BoolAttr("data-studio-view-control"))
	if checked {
		attrs = append(attrs, gosx.BoolAttr("checked"))
	}
	return gosx.El("label", gosx.Attrs(gosx.Attr("class", "placement-pick")), gosx.El("input", attrs))
}

func (s *studioApp) editPlacementSelection(ctx *action.Context) error {
	if err := actionValues(ctx); err != nil {
		return err
	}
	f := ctx.FormData
	if f["revision"] == "" || f["source_revision"] == "" {
		return action.Error(http.StatusConflict, "Refresh Studio before editing this selection.")
	}
	var ids []string
	for name, value := range f {
		if id, ok := strings.CutPrefix(name, placementSelectionField); ok && value == "on" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return action.Validation("Select clips in the timeline first.", nil, f)
	}
	slices.Sort(ids)
	switch f["action"] {
	case "consolidate":
		request := context.WithValue(ctx.Request.Context(), expectedProjectSourcesKey{}, f["source_revision"])
		env := edit.Envelope{Version: edit.EnvelopeVersion, Revision: f["revision"], Intents: []edit.Intent{&edit.ConsolidatePlacements{Placements: ids}}}
		var result any
		if err := s.backend.call(request, http.MethodPost, "/api/intents", env, &result); err != nil {
			var failure *backendError
			if errors.As(err, &failure) {
				refusal := action.Error(failure.Status, failure.Message)
				refusal.Result.Values = f
				return refusal
			}
			return action.Error(http.StatusServiceUnavailable, "Could not confirm whether placements were consolidated. Refresh saved state before retrying.")
		}
		target := url.URL{Path: "/", RawQuery: "panel=session"}
		if from, ok := shellOrigin(ctx.Request); ok {
			target.Path, target.RawQuery = from.Path, from.RawQuery
		}
		query := target.Query()
		query.Del(placementSelectionQuery)
		target.RawQuery = query.Encode()
		ctx.FormData = nil
		ctx.RedirectBackWithMessage(shellRedirect(ctx.Request, target.RequestURI()), fmt.Sprintf("Consolidated %d clips into one pattern.", len(ids)))
		return nil
	case "group":
		var v workspace
		if err := s.backend.call(ctx.Request.Context(), http.MethodGet, "/api/workspace", nil, &v); err != nil || v.Project == nil || v.Project.Arrange == nil {
			return action.Error(http.StatusServiceUnavailable, "Could not read workspace tracks before grouping.")
		}
		selected := make(map[string]bool, len(ids))
		for _, id := range ids {
			selected[id] = true
		}
		var tracks []string
		seen := map[string]bool{}
		for _, p := range v.Project.Arrange.Placements {
			if selected[p.ID] && p.Track != "" && !seen[p.Track] {
				seen[p.Track] = true
				tracks = append(tracks, p.Track)
			}
		}
		return s.groupTracksIntoBus(ctx, f, tracks, &v)
	}
	intent := &edit.EditPlacementSelection{Placements: ids, Action: f["action"], At: f["at"]}
	request := context.WithValue(ctx.Request.Context(), expectedProjectSourcesKey{}, f["source_revision"])
	env := edit.Envelope{Version: edit.EnvelopeVersion, Revision: f["revision"], Intents: []edit.Intent{intent}}
	var saved struct {
		Placements []string `json:"placements"`
	}
	if err := s.backend.call(request, http.MethodPost, "/api/intents", env, &saved); err != nil {
		var failure *backendError
		if errors.As(err, &failure) {
			refusal := action.Error(failure.Status, failure.Message)
			refusal.Result.Values = f
			return refusal
		}
		return action.Error(http.StatusServiceUnavailable, "Could not confirm the edit. Refresh saved state before retrying.")
	}
	verb := "Moved"
	if intent.Action == "duplicate" {
		verb = "Duplicated"
	}
	target := url.URL{Path: "/", RawQuery: "panel=session"}
	if from, ok := shellOrigin(ctx.Request); ok {
		target.Path, target.RawQuery = from.Path, from.RawQuery
	}
	query := target.Query()
	query[placementSelectionQuery] = saved.Placements
	target.RawQuery = query.Encode()
	if _, err := workspaceLocation(target.RequestURI()); err != nil {
		// The edit already succeeded. Keep its return location usable even
		// when a large selection cannot fit in a workspace URL.
		query.Del(placementSelectionQuery)
		target.RawQuery = query.Encode()
	}
	ctx.FormData = nil
	noun := "clips"
	if len(saved.Placements) == 1 {
		noun = "clip"
	}
	ctx.RedirectWithMessage(target.RequestURI(), fmt.Sprintf("%s %d selected %s.", verb, len(saved.Placements), noun))
	return nil
}
