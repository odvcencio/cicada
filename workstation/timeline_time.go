package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/workstation/ui"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/action"
)

func timelineTimeControls(v workspace, csrf, selected string, end int64, sections []project.Section) gosx.Node {
	if !v.Valid || end <= 0 {
		return gosx.Fragment()
	}
	meter := v.Project.MeterMap()
	limit := int(meter.BarsUntil(end))
	bar := 1
	if place := arrangementSelection(v.Project, selected); place != nil {
		at, _ := meter.BarAt(place.AtTick)
		bar = int(at) + 1
	}
	choices := []gosx.Node{gosx.El("option", gosx.Attrs(gosx.Attr("value", "")), gosx.Text("Custom range"))}
	for _, section := range sections {
		first, off := meter.BarAt(section.AtTick)
		bars, whole := meter.WholeBars(section.AtTick, section.EndTick-section.AtTick)
		if off == 0 && whole && bars > 0 {
			choices = append(choices, gosx.El("option", gosx.Attrs(gosx.Attr("value", section.ID), gosx.Attr("data-time-first", first+1), gosx.Attr("data-time-bars", bars)),
				gosx.Text(fmt.Sprintf("%s · bars %d–%d", section.ID, first+1, first+bars))))
		}
	}
	var pick gosx.Node
	if len(choices) > 1 {
		pick = field("Section", gosx.El("select", gosx.Attrs(gosx.Attr("aria-label", "Section"), gosx.BoolAttr("data-time-section"), gosx.BoolAttr("data-studio-view-control")), gosx.Fragment(choices...)))
	}
	timeField := func(label, name string, value, maxValue int) gosx.Node {
		return field(label, gosx.El("input", gosx.Attrs(
			gosx.Attr("type", "number"), gosx.Attr("name", name), gosx.Attr("value", value),
			gosx.Attr("min", 1), gosx.Attr("max", maxValue), gosx.Attr("step", 1),
			gosx.BoolAttr("required"), gosx.BoolAttr("data-studio-view-control"))))
	}
	return gosx.El("details", gosx.Attrs(gosx.Attr("class", "timeline-time")), gosx.El("summary", gosx.Text("Edit time")),
		ui.ActionForm(ui.ActionFormProps{ID: "timeline-time-form", Action: "/__actions/timeline-time", CSRF: csrf, Revision: v.Revision, ReturnTo: placementURL(selected)},
			hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation), pick,
			timeField("First bar", "bar", bar, limit), timeField("Bars", "bars", 1, 1<<20),
			submit("action", "insert", "Insert bars"), submit("action", "duplicate", "Duplicate bars"), submit("action", "delete", "Delete bars")),
		gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Edits every track. Tempo, automation and markers follow the arrangement.")))
}

func (s *studioApp) editTimelineTime(ctx *action.Context) error {
	if err := actionValues(ctx); err != nil {
		return err
	}
	f := ctx.FormData
	if f["revision"] == "" || f["source_revision"] == "" {
		return action.Error(http.StatusConflict, "Refresh Studio before editing arrangement time.")
	}
	bar, err := integer(f, "bar")
	if err != nil {
		return action.Validation("Choose a whole first bar.", nil, f)
	}
	bars, err := integer(f, "bars")
	if err != nil {
		return action.Validation("Enter a whole number of bars.", nil, f)
	}
	intent := &edit.EditTimelineTime{Action: f["action"], Bar: bar, Bars: bars}
	request := context.WithValue(ctx.Request.Context(), expectedProjectSourcesKey{}, f["source_revision"])
	env := edit.Envelope{Version: edit.EnvelopeVersion, Revision: f["revision"], SourceRevision: f["source_revision"], Generation: f["generation"], Intents: []edit.Intent{intent}}
	var saved struct {
		Message  string   `json:"message"`
		Warnings []string `json:"warnings"`
	}
	if err := s.backend.call(request, http.MethodPost, "/api/intents", env, &saved); err != nil {
		var failure *backendError
		if errors.As(err, &failure) {
			refusal := action.Error(failure.Status, failure.Message)
			refusal.Result.Values = f
			return refusal
		}
		return action.Error(http.StatusServiceUnavailable, "Could not confirm the time edit. Refresh saved state before retrying.")
	}
	message := saved.Message + "."
	if len(saved.Warnings) != 0 {
		message += " " + strings.Join(saved.Warnings, " ")
	}
	ctx.FormData = nil
	ctx.RedirectBackWithMessage(shellRedirect(ctx.Request, "/?panel=session"), message)
	return nil
}
