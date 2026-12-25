package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/gosx"
)

// songPrintKey carries a generated stereo WAV through the normal write retry
// path. The private audio service derives the project path from its bytes.
type songPrintKey struct{}

func keepSongFields(v workspace, prefix string) gosx.Node {
	taken := map[string]bool{}
	if v.Project != nil && v.Project.Arrange != nil {
		for _, p := range v.Project.Arrange.Placements {
			taken[p.ID] = true
		}
	}
	name := prefix + "-part"
	for n := 2; taken[name]; n++ {
		name = fmt.Sprintf("%s-part-%d", prefix, n)
	}
	return gosx.Fragment(
		hidden("revision", v.Revision), hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation),
		gosx.El("section", gosx.Attrs(gosx.Attr("class", "song-print")),
			gosx.El("h2", gosx.Text("Place in arrangement")),
			field("Placement name", textInput("keep_name", name)),
			field("Audio track", textInput("keep_track", prefix+"-audio")),
			field("Start · bar, beat, step", textInput("keep_at", "@1.1.1")),
			gosx.El("p", gosx.Text("Keep a stereo WAV with its settings. The original stays untouched. A scene song converts to an arrangement in the same edit."))))
}

func (s *studioApp) keepSongAudio(w http.ResponseWriter, r *http.Request, kind string, wav []byte, recipe any) {
	w.Header().Set("Cache-Control", "no-store")
	get := func(key string) string { return strings.TrimSpace(r.PostFormValue(key)) }
	if get("revision") == "" || get("source_revision") == "" || get("generation") == "" {
		http.Error(w, "Reopen the tool to refresh the saved song.", http.StatusConflict)
		return
	}
	if get("keep_name") == "" || get("keep_track") == "" || get("keep_at") == "" {
		http.Error(w, "Enter a placement name, audio track and start.", http.StatusUnprocessableEntity)
		return
	}
	data, err := audioasset.WithRecipe(wav, kind, recipe)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	ctx := withWritePreconditions(r.Context(), get("revision"), get("source_revision"), get("generation"))
	ctx = context.WithValue(ctx, songPrintKey{}, data)
	payload := map[string]string{"name": get("keep_name"), "track": get("keep_track"), "at": get("keep_at")}
	if err := s.backend.write(ctx, "/api/arrange/place-audio", payload, nil); err != nil {
		status := http.StatusBadGateway
		var failure *backendError
		if errors.As(err, &failure) {
			status = failure.Status
		}
		http.Error(w, err.Error(), status)
		return
	}
	if kind == "vocal" {
		// The multipart form stays open so unsaved recordings remain available.
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprint(w, "Kept in song. Open the arrangement to play the new clip.")
		return
	}
	http.Redirect(w, r, "/studio?tab=arrange&placement="+url.QueryEscape(get("keep_name")), http.StatusSeeOther)
}
