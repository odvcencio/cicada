package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/kernel/voice/keyboard"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/workstation/control"
	"m31labs.dev/cicada/workstation/ui"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/action"
	"m31labs.dev/gosx/session"
)

func (s *studioApp) keepOverdub(ctx *action.Context, d draft, take control.Recording) (string, error) {
	if d.SourceRevision == "" || d.Revision != ctx.FormData["revision"] || d.SourceRevision != ctx.FormData["source_revision"] {
		return "", action.Error(http.StatusConflict, "The song changed after recording. The pass is retained for review.")
	}
	var v workspace
	if err := s.backend.call(ctx.Request.Context(), http.MethodGet, "/api/workspace", nil, &v); err != nil {
		return "", domainActionError(err)
	}
	if v.Project == nil || v.Revision != d.Revision || v.SourceRevision != d.SourceRevision || (d.Generation != "" && v.Generation != d.Generation) {
		return "", action.Error(http.StatusConflict, "The song changed after recording. The pass is retained for review.")
	}
	name := overdubName(v.Project, take.Track)
	raw, err := json.Marshal(take)
	if err != nil {
		return "", err
	}
	var recorded edit.Recording
	if err = json.Unmarshal(raw, &recorded); err != nil {
		return "", err
	}
	intent := &edit.RecordOverdub{Track: recorded.Track, Name: name, StartTick: take.Loop.Start, LengthTicks: take.Loop.End - take.Loop.Start, Notes: recorded.Notes, Groups: recorded.Groups}
	request := context.WithValue(ctx.Request.Context(), expectedProjectSourcesKey{}, d.SourceRevision)
	request = context.WithValue(request, renderCompareTimeoutKey{}, true)
	env := edit.Envelope{Version: edit.EnvelopeVersion, Revision: d.Revision, SourceRevision: v.SourceRevision, Generation: v.Generation, Intents: []edit.Intent{intent}}
	if err := s.backend.call(request, http.MethodPost, "/api/intents", env, nil); err != nil {
		return "", domainActionError(err)
	}
	return name, nil
}

func overdubName(p *project.Project, track string) string {
	taken := project.EditPlan(p, nil).Names
	if p.Arrange != nil {
		for _, placement := range p.Arrange.Placements {
			taken[placement.ID] = true
		}
		for _, marker := range p.Arrange.Markers {
			taken[marker.ID] = true
		}
	}
	base := strings.TrimRight(track[:min(len(track), 48)], "-_")
	for i := 1; ; i++ {
		if name := base + "-take-" + strconv.Itoa(i); !taken[name] {
			return name
		}
	}
}

func overdubReview(v workspace, csrf, key string, draft draft, take control.Recording) gosx.Node {
	loop := take.Loop
	meter := v.Project.MeterMap()
	target := "/?panel=live"
	form := ui.Form(ui.FormProps{Action: "/__actions/note-commit", CSRF: csrf, Revision: v.Revision, ReturnTo: target, Class: "action-form"},
		hidden("takeId", key), hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation),
		gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("name", "intent"), gosx.Attr("value", "overdub"), gosx.Attr("class", "primary"),
			gosx.Attr("disabled", draft.Revision != v.Revision || draft.SourceRevision != v.SourceRevision)), gosx.Text("Keep as new layer")),
		submit("intent", "discard", "Discard note take"))
	var changed gosx.Node = gosx.Fragment()
	if draft.Revision != v.Revision || draft.SourceRevision != v.SourceRevision {
		changed = gosx.El("p", gosx.Attrs(gosx.Attr("role", "status")), gosx.Text("The song changed after recording. This pass is still retained."))
	}
	return gosx.El("section", gosx.Attrs(gosx.Attr("class", "note-preview"), gosx.Attr("aria-label", "Retained note take")),
		gosx.El("h3", gosx.Text("Review loop pass")),
		gosx.El("p", gosx.Attrs(gosx.Attr("class", "take-summary")), gosx.Text(fmt.Sprintf("Loop · %s to %s", performancePosition(meter, loop.Start), performancePosition(meter, loop.End)))),
		noteRecordingReview(meter, take, nil), changed, form)
}

func clipOverdubForm(v workspace, csrf string, q url.Values, pattern string) gosx.Node {
	place := overdubPlacement(v.Project, placementForPattern(q, pattern))
	if place == nil || place.Content != pattern || place.Track != q.Get("track") || q.Get("clipPass") != "" {
		return gosx.Fragment()
	}
	return gosx.El("form", gosx.Attrs(gosx.Attr("method", "post"), gosx.Attr("action", "/__actions/overdub-start"), gosx.BoolAttr("data-gosx-native"), gosx.Attr("class", "clip-overdub-form")),
		hidden("csrf_token", csrf), hidden("revision", v.Revision), hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation), hidden("placement", place.ID),
		submit("", "", "Record over clip"))
}

func overdubPlacement(p *project.Project, id string) *project.Placement {
	if p == nil || p.Arrange == nil || id == "" {
		return nil
	}
	if _, unsupported := meterNotice(p.Meter); unsupported {
		return nil
	}
	for i := range p.Arrange.Placements {
		place := &p.Arrange.Placements[i]
		if place.ID == id && place.AtTick%240 == 0 && place.LengthTicks >= 30 && overdubCapableTrack(p, place.Track) {
			return place
		}
	}
	return nil
}

func (s *studioApp) startClipOverdub(ctx *action.Context) error {
	if err := actionValues(ctx); err != nil {
		return err
	}
	var v workspace
	if err := s.backend.call(ctx.Request.Context(), http.MethodGet, "/api/workspace", nil, &v); err != nil {
		return domainActionError(err)
	}
	f := ctx.FormData
	if v.Revision == "" || v.SourceRevision == "" || f["revision"] != v.Revision || f["source_revision"] != v.SourceRevision || (v.Generation != "" && f["generation"] != v.Generation) {
		return action.Error(http.StatusConflict, "The score changed. Refresh Clip before recording.")
	}
	place := overdubPlacement(v.Project, f["placement"])
	if place == nil {
		return action.Validation("Choose a pitched placement with a loop aligned to the step grid.", nil, f)
	}
	if err := s.backend.call(ctx.Request.Context(), http.MethodPost, "/api/transport", map[string]any{"action": "audition", "revision": v.Revision, "placement": place.ID, "mode": "context", "loop": true}, nil); err != nil {
		return domainActionError(err)
	}
	// The POST grants one arm request to the next Clip mount. Reloading a URL
	// or following a shared link may open the controls, but never arms a take.
	ticket := rand.Text()
	session.Current(ctx.Request).Set("clip-pass", ticket+":"+strconv.FormatInt(time.Now().Add(time.Minute).Unix(), 10))
	q := url.Values{"dock": {"clip"}, "region": {"detail"}, "pattern": {place.Content}, "placement": {place.ID}, "track": {place.Track}, "clipPass": {place.ID}, "armPass": {ticket}}
	if from, ok := shellOrigin(ctx.Request); ok {
		for _, key := range []string{"tab", "library", "file", "note", "noteAt", "notePitch", "step", "lane", "octave"} {
			if value := from.Query().Get(key); value != "" {
				q.Set(key, value)
			}
		}
	}
	ctx.FormData = nil
	ctx.RedirectWithMessage("/studio?"+q.Encode(), "")
	return nil
}

func consumeClipArm(r *http.Request) bool {
	store := session.Current(r)
	ticket, deadline, _ := strings.Cut(store.String("clip-pass"), ":")
	expires, _ := strconv.ParseInt(deadline, 10, 64)
	if ticket == "" || ticket != r.URL.Query().Get("armPass") || time.Now().Unix() > expires {
		return false
	}
	store.Delete("clip-pass")
	return true
}

func clipPassExit(q url.Values) string {
	for _, key := range []string{"clipPass", "armPass", "notePreview"} {
		q.Del(key)
	}
	return "/studio?" + q.Encode()
}

func overdubCapableTrack(p *project.Project, id string) bool {
	for _, t := range p.Tracks {
		if t.ID != id {
			continue
		}
		if t.Kind == "acid" || t.Kind == "piano" || t.Kind == "wavetable" || t.Kind == "granular" || keyboard.ID(t.Kind) != 0 {
			return true
		}
		for _, voice := range p.Instruments {
			if voice.ID == t.Kind {
				return true
			}
		}
		for _, voice := range p.Samplers {
			if voice.Name == t.Kind {
				return true
			}
		}
	}
	return false
}
