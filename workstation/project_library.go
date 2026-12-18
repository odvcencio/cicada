package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
	"m31labs.dev/gosx/session"
)

// A library search reads definitions across the project. Open it on demand,
// independently of the transport and of ordinary shell region refreshes.
const libraryPath = "/studio/libraries"

func studioToolLink(r *http.Request, path, label string) gosx.Node {
	back, err := workspaceLocation(r.URL.RequestURI())
	if err != nil {
		back = "/studio"
	}
	return gosx.El("a", gosx.Attrs(gosx.Attr("href", path+"?"+url.Values{"back": {back}}.Encode())), gosx.Text(label))
}

func studioToolBack(r *http.Request) string {
	if r.Method == http.MethodGet {
		if from, ok := shellOrigin(r); ok {
			return from.RequestURI()
		}
	}
	if raw := r.FormValue("back"); raw != "" {
		if back, err := workspaceLocation(raw); err == nil {
			return back
		}
	}
	return "/studio"
}

func studioToolPage(title, back string, children ...gosx.Node) gosx.Node {
	return gosx.El("main", gosx.Attrs(gosx.Attr("class", "score-tool")),
		gosx.El("a", gosx.Attrs(gosx.Attr("href", back)), gosx.Text("← Back to Studio")),
		gosx.El("h1", gosx.Text(title)), gosx.Fragment(children...))
}

func toolStatus(message string) gosx.Node {
	return gosx.El("p", gosx.Attrs(gosx.Attr("role", "alert"), gosx.Attr("class", "error")), gosx.Text(message))
}

func studioToolRedirect(ctx *server.Context, back, message string) gosx.Node {
	session.AddFlash(ctx.Request, "score-tool", message)
	ctx.Header().Set("Location", back)
	ctx.SetStatus(http.StatusSeeOther)
	return gosx.Fragment()
}

var paletteMaterials = map[string]string{
	"bellows":  "Airy reed → brass",
	"hairline": "Bowed wire → glass",
	"kiln":     "Wood → ceramic",
	"relay":    "Tines → driven pickup",
	"undertow": "Sub bass → twin saws",
	"veil":     "Vowels → tape strings",
}

type librarySearchResult struct {
	Items  []struct{ Path, Name, Kind string }
	Errors []string
}

func (s *studioApp) projectLibraryPage(ctx *server.Context) gosx.Node {
	r := ctx.Request
	v, _, problem, ok := s.loadWorkspace(ctx, "", nil)
	if !ok {
		return problem
	}
	back := studioToolBack(r)
	csrf := session.Token(r)
	q, kind := r.FormValue("q"), r.FormValue("kind")
	selection, track := r.FormValue("item"), r.FormValue("track")
	var feedback gosx.Node
	_, role := s.collaboration.member(r, false)
	if r.Method == http.MethodPost && r.PostFormValue("action") == "preview" {
		// Audition uses the owner's local audio endpoint. It never inserts a
		// track, writes a pin or acknowledges a pending sound change.
		if role != "owner" {
			ctx.SetStatus(http.StatusForbidden)
			return studioToolPage("Project libraries", back, toolStatus("Only the studio owner can preview on this device."))
		}
		path, item, found := strings.Cut(selection, "#")
		switch {
		case !found || path == "" || item == "":
			feedback = toolStatus("Choose a sound to preview.")
		case v.Revision == "" || r.PostFormValue("revision") != v.Revision || r.PostFormValue("source_revision") != v.SourceRevision:
			feedback = toolStatus("The song changed. Choose a sound again.")
		default:
			request := map[string]string{"revision": v.Revision, "path": path, "item": item, "mode": "native"}
			if err := s.backend.call(r.Context(), http.MethodPost, "/api/library/preview", request, nil); err != nil {
				feedback = toolStatus(err.Error())
			} else {
				feedback = gosx.El("p", gosx.Attrs(gosx.Attr("role", "status")), gosx.Text("Previewing "+item+" · 2 seconds on this device"))
			}
		}
	} else if r.Method == http.MethodPost {
		if role != "owner" && role != "editor" {
			ctx.SetStatus(http.StatusForbidden)
			return studioToolPage("Project libraries", back, toolStatus("Editing access is required to insert a library item."))
		}
		path, item, found := strings.Cut(selection, "#")
		revision, sources := r.PostFormValue("revision"), r.PostFormValue("source_revision")
		payload := map[string]any{"revision": revision, "source_revision": sources, "path": path, "item": item, "track": track, "generation": r.PostFormValue("generation")}
		var err error
		switch {
		case !found || item == "" || strings.TrimSpace(track) == "":
			err = fmt.Errorf("choose a library item and enter a target track")
		case revision == "" || sources == "":
			err = &backendError{Status: http.StatusConflict, Message: "Refresh the library before inserting."}
		case r.PostFormValue("accept") == "yes":
			var revisions []edit.FileRevision
			if json.Unmarshal([]byte(r.PostFormValue("revisions")), &revisions) != nil || len(revisions) == 0 {
				err = fmt.Errorf("review the sound changes again before inserting")
			} else {
				payload["acceptChanges"], payload["revisions"] = true, revisions
			}
		}
		if err == nil {
			err = s.backend.call(r.Context(), http.MethodPost, "/api/library/insert", payload, nil)
			if err == nil {
				return studioToolRedirect(ctx, back, "Inserted "+item+" on "+track+".")
			}
		}
		var unknown *writeUnknownError
		if errors.As(err, &unknown) {
			ctx.SetStatus(http.StatusBadGateway)
		}
		var refusal *backendError
		var review struct {
			Reason, Revision string
			Uses             []string
			Revisions        []edit.FileRevision
		}
		if errors.As(err, &refusal) {
			ctx.SetStatus(refusal.Status)
			if json.Unmarshal(refusal.Data, &review) == nil && review.Reason == "voice_changes_sound" && len(review.Uses) > 0 && len(review.Revisions) > 0 {
				revisions, _ := json.Marshal(review.Revisions)
				var changes []gosx.Node
				for _, change := range review.Uses {
					changes = append(changes, gosx.El("li", gosx.Text(change)))
				}
				return studioToolPage("Review sound changes", back,
					gosx.El("p", gosx.Text("Inserting "+item+" from "+path+" on "+track+" changes what the track plays.")),
					gosx.El("ul", gosx.Fragment(changes...)), gosx.El("form", gosx.Attrs(gosx.Attr("method", "post"), gosx.Attr("action", libraryPath)),
						hidden("csrf_token", csrf), hidden("back", back), hidden("q", q), hidden("kind", kind), hidden("revision", review.Revision), hidden("source_revision", sources), hidden("generation", r.PostFormValue("generation")),
						hidden("item", selection), hidden("track", track), hidden("revisions", string(revisions)), submit("accept", "yes", "Accept changes and insert")),
					gosx.El("a", gosx.Attrs(gosx.Attr("href", libraryPath+"?"+url.Values{"back": {back}, "q": {q}, "kind": {kind}, "track": {track}}.Encode())), gosx.Text("Cancel")))
			}
		} else {
			ctx.SetStatus(http.StatusUnprocessableEntity)
		}
		feedback = toolStatus(err.Error())
	}
	var result librarySearchResult
	err := s.backend.call(r.Context(), http.MethodGet, "/api/library?"+url.Values{"q": {q}, "kind": {kind}}.Encode(), nil, &result)
	search := gosx.El("form", gosx.Attrs(gosx.Attr("method", "get"), gosx.Attr("action", libraryPath), gosx.Attr("class", "tool-search")),
		hidden("back", back), hidden("track", track), field("Search by sound or library", gosx.El("input", gosx.Attrs(gosx.Attr("type", "search"), gosx.Attr("name", "q"), gosx.Attr("value", q)))),
		field("Kind", selectLibraryKind(kind)), submit("", "", "Search"))
	if err != nil {
		return studioToolPage("Project libraries", back, search, feedback, toolStatus(err.Error()))
	}
	var options, tracks, notices []gosx.Node
	for index, entry := range result.Items {
		key := entry.Path + "#" + entry.Name
		label := entry.Name + " · " + entry.Kind + " · " + entry.Path
		if entry.Path == "std/palette" && paletteMaterials[entry.Name] != "" && q == "std/palette" {
			label = entry.Name + " · " + paletteMaterials[entry.Name]
		}
		options = append(options, gosx.El("option", gosx.Attrs(gosx.Attr("value", key), gosx.Attr("selected", key == selection || selection == "" && index == 0)), gosx.Text(label)))
	}
	for _, message := range result.Errors {
		notices = append(notices, toolStatus(message))
	}
	if len(options) == 0 {
		return studioToolPage("Project libraries", back, search, feedback, gosx.El("p", gosx.Attrs(gosx.Attr("role", "status")), gosx.Text("No library items match this search.")), gosx.Fragment(notices...))
	}
	if v.Project != nil {
		from, _ := url.Parse(back)
		for _, t := range v.Project.Tracks {
			tracks = append(tracks, gosx.El("option", gosx.Attrs(gosx.Attr("value", t.ID))))
			if track == "" && (t.ID == from.Query().Get("track") || t.ID == from.Query().Get("deviceTrack")) {
				track = t.ID
			}
		}
	}
	var preview gosx.Node = gosx.Fragment()
	if role == "owner" {
		preview = gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("name", "action"), gosx.Attr("value", "preview"), gosx.BoolAttr("formnovalidate")), gosx.Text("Preview sound"))
	}
	palette := gosx.El("a", gosx.Attrs(gosx.Attr("href", libraryPath+"?"+url.Values{"back": {back}, "track": {track}, "q": {"std/palette"}, "kind": {"instrument"}}.Encode())), gosx.Text("Explore the six morphing instruments"))
	if q == "std/palette" && kind == "instrument" {
		palette = gosx.El("p", gosx.Text("Use morph to blend the two sounds. Change the instrument to keep the same notes and gestures."))
	}
	insert := gosx.El("form", gosx.Attrs(gosx.Attr("method", "post"), gosx.Attr("action", libraryPath)),
		hidden("csrf_token", csrf), hidden("back", back), hidden("q", q), hidden("kind", kind), hidden("revision", v.Revision), hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation),
		field(fmt.Sprintf("Library items (%d)", len(options)), gosx.El("select", gosx.Attrs(gosx.Attr("name", "item"), gosx.Attr("size", min(8, len(options))), gosx.BoolAttr("required")), gosx.Fragment(options...))),
		preview, field("Existing or new track", gosx.El("input", gosx.Attrs(gosx.Attr("name", "track"), gosx.Attr("value", track), gosx.Attr("list", "library-tracks"), gosx.BoolAttr("required")))),
		gosx.El("datalist", gosx.Attrs(gosx.Attr("id", "library-tracks")), gosx.Fragment(tracks...)), submit("", "", "Insert on track"))
	return studioToolPage("Project libraries", back, productionLink(r), gosx.Text(" · "), palette, search, feedback, insert, gosx.Fragment(notices...))
}

func selectLibraryKind(kind string) gosx.Node {
	var choices []gosx.Node
	for _, option := range [][2]string{{"", "All kinds"}, {"instrument", "Instruments"}, {"kit", "Kits"}, {"fx", "Effects"}, {"preset", "Presets"}} {
		choices = append(choices, gosx.El("option", gosx.Attrs(gosx.Attr("value", option[0]), gosx.Attr("selected", kind == option[0])), gosx.Text(option[1])))
	}
	return gosx.El("select", gosx.Attrs(gosx.Attr("name", "kind"), gosx.Attr("aria-label", "Kind")), gosx.Fragment(choices...))
}
