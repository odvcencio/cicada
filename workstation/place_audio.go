package main

import (
	"net/http"
	"time"

	"m31labs.dev/cicada/workstation/ui"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/action"
)

func placeAudioForm(v workspace, csrf, target string) gosx.Node {
	return gosx.El("details", gosx.El("summary", gosx.Text("Place a stereo WAV")),
		ui.Form(ui.FormProps{Action: "/__actions/place-audio", CSRF: csrf, Revision: v.Revision, ReturnTo: target, Class: "action-form"},
			hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation), field("Project WAV path", textInput("path", "")),
			field("Placement name", textInput("name", "frozen-part")), field("Audio track", textInput("track", "frozen-audio")),
			field("Start", textInput("at", "@1.1.1")), submit("", "", "Place audio")),
		gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Choose a stereo WAV saved inside this project, such as a frozen plug-in track.")))
}

func (s *studioApp) placeAudioAction(ctx *action.Context) error {
	if err := actionValues(ctx); err != nil {
		return err
	}
	f := ctx.FormData
	backend := *s.backend
	client := *backend.client
	client.Timeout = 120 * time.Second
	backend.client = &client
	request := withWritePreconditions(ctx.Request.Context(), f["revision"], f["source_revision"], f["generation"])
	payload := map[string]string{"revision": f["revision"], "sourceRevision": f["source_revision"], "generation": f["generation"],
		"path": f["path"], "track": f["track"], "name": f["name"], "at": f["at"]}
	if err := backend.call(request, http.MethodPost, "/api/arrange/place-audio", payload, nil); err != nil {
		return domainActionError(err)
	}
	ctx.FormData = nil
	ctx.RedirectBackWithMessage("/?panel=session", "Audio placed in the song.")
	return nil
}
