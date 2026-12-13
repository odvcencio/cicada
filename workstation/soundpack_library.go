package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/workstation/ui"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/action"
	"m31labs.dev/gosx/engine"
	"m31labs.dev/gosx/server"
)

const savedSoundpackListPath = "/__soundpack-library"
const savedSoundpackSavePath = "/__soundpack-library/save"
const savedSoundpackManagePath = "/__soundpack-library/manage"
const savedSoundpackPreviewPath = "/media/saved-soundpack"
const savedSoundpackUsagePath = "/__soundpack-library/usage"
const savedSoundpackAuditionPath = "/__soundpack-library/audition"

func (s *studioApp) savedSoundpacks(ctx *server.Context, v workspace, csrf string) gosx.Node {
	r := ctx.Request
	if _, role := s.collaboration.member(r, false); role != "owner" {
		return gosx.Fragment()
	}
	mount := meterEngine(ctx, engine.Config{
		Name: "CicadaSoundpackLibrary", Kind: engine.KindSurface,
		MountID: "cicada-soundpack-library", Runtime: engine.RuntimeGoWASM,
		Capabilities:         []engine.Capability{engine.CapFetch, engine.CapAudio},
		RequiredCapabilities: []engine.Capability{engine.CapWASM, engine.CapFetch},
	}, gosx.El("span", gosx.Attrs(gosx.BoolAttr("hidden"))))
	back := r.URL.RequestURI()
	selected := ""
	if t := deviceTrack(v.Project, r.URL.Query()); t != nil && overdubCapableTrack(v.Project, t.ID) {
		selected = t.ID
	}
	choices := []gosx.Node{gosx.El("option", gosx.Attrs(gosx.Attr("value", ""), gosx.Attr("selected", selected == "")), gosx.Text("New track"))}
	for _, t := range v.Project.Tracks {
		if overdubCapableTrack(v.Project, t.ID) {
			choices = append(choices, gosx.El("option", gosx.Attrs(gosx.Attr("value", t.ID), gosx.Attr("selected", t.ID == selected)), gosx.Text(t.ID)))
		}
	}
	var load, editMap gosx.Node
	if v.Valid && v.Project.Edition >= 2 {
		editMap = gosx.El("form", gosx.Attrs(gosx.Attr("method", "post"), gosx.Attr("action", visualSamplerPath), gosx.BoolAttr("data-gosx-native"), gosx.BoolAttr("data-soundpack-open-map")),
			hidden("back", back), hidden("csrf_token", csrf), hidden("edit_library_pack", ""),
			gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.BoolAttr("disabled")), gosx.Text("Edit soundpack")))
		load = ui.Form(ui.FormProps{Action: "/__actions/soundpack-load", CSRF: csrf, Revision: v.Revision, ReturnTo: back, Class: "action-form saved-soundpack-load"},
			hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation), hidden("soundpack_pin", ""),
			field("Load on", gosx.El("select", gosx.Attrs(gosx.Attr("name", "track"), gosx.Attr("aria-label", "Load on")), gosx.Fragment(choices...))),
			gosx.El("details", gosx.El("summary", gosx.Text("Load options")),
				field("Sound name (optional)", gosx.El("input", gosx.Attrs(gosx.Attr("name", "name"), gosx.Attr("type", "text"), gosx.Attr("maxlength", "48"), gosx.Attr("spellcheck", "false")))),
				field("Apply the reviewed changes", checkInput("acceptChanges", false))),
			gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.BoolAttr("disabled")), gosx.Text("Load soundpack")),
			gosx.El("p", gosx.Attrs(gosx.Attr("class", "pack-progress"), gosx.Attr("role", "status")), gosx.Text("Checking and loading this version…")))
	} else {
		load = gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Open a valid edition-2 score to load this sound."))
	}
	return gosx.El("details", gosx.Attrs(gosx.Attr("class", "saved-soundpacks"), gosx.BoolAttr("data-soundpack-library"), gosx.Attr("id", "saved-soundpacks")),
		gosx.El("summary", gosx.Text("Saved soundpacks")),
		hidden("csrf_token", csrf),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "saved-soundpack-tools")),
			gosx.El("input", gosx.Attrs(gosx.Attr("type", "search"), gosx.Attr("placeholder", "Search saved soundpacks"), gosx.Attr("aria-label", "Search saved soundpacks"), gosx.Attr("data-soundpack-field", "search"), gosx.BoolAttr("data-studio-view-control"))),
			savedSoundpackButton("refresh", "Refresh"), visualSoundpackLink(back)),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "saved-soundpack-filters")),
			gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-soundpack-action", "filter-favorites"), gosx.Attr("aria-pressed", "false")), gosx.Text("Favorites")),
			gosx.El("select", savedSoundpackField("filter-tag", "Filter by tag"), gosx.El("option", gosx.Attrs(gosx.Attr("value", "")), gosx.Text("All tags")))),
		gosx.El("p", gosx.Attrs(gosx.Attr("role", "status"), gosx.Attr("class", "muted"), gosx.BoolAttr("data-soundpack-results"))),
		gosx.El("ul", gosx.Attrs(gosx.Attr("class", "saved-soundpack-results"), gosx.Attr("aria-label", "Saved instruments"))),
		gosx.El("section", gosx.Attrs(gosx.Attr("class", "saved-soundpack-detail"), gosx.BoolAttr("hidden")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "saved-soundpack-heading")),
				gosx.El("h3", gosx.Attrs(gosx.BoolAttr("data-soundpack-name"))),
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-soundpack-action", "favorite"), gosx.Attr("aria-label", "Favorite soundpack"),
					gosx.Attr("aria-pressed", "false"), gosx.Attr("title", "Favorite soundpack")), gosx.Text("☆"))),
			gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted"), gosx.BoolAttr("data-soundpack-info"))),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "saved-soundpack-tags"), gosx.Attr("aria-label", "Soundpack tags"))),
			field("Saved version", gosx.El("select", savedSoundpackField("version", "Saved version"))),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "saved-soundpack-preview")), savedSoundpackButton("preview", "Preview"), editMap,
				gosx.El("audio", gosx.Attrs(gosx.Attr("aria-label", "Soundpack preview"), gosx.Attr("preload", "none"), gosx.BoolAttr("controls"), gosx.BoolAttr("hidden")))),
			gosx.El("p", gosx.Attrs(gosx.Attr("role", "status"), gosx.Attr("class", "muted"), gosx.BoolAttr("data-soundpack-preview-status"))),
			load, savedSoundpackManagement()),
		savedSoundpackUsage(v, csrf, back),
		gosx.El("p", gosx.Attrs(gosx.Attr("role", "status"), gosx.Attr("class", "muted saved-soundpack-notice"), gosx.BoolAttr("data-soundpack-manage-status"))),
		gosx.El("details", gosx.Attrs(gosx.BoolAttr("data-soundpack-removed"), gosx.BoolAttr("hidden")),
			gosx.El("summary", gosx.Text("Removed versions")),
			gosx.El("ul", gosx.Attrs(gosx.Attr("class", "saved-soundpack-removed-list"), gosx.Attr("aria-label", "Removed soundpack versions")))),
		mount)
}

func savedSoundpackUsage(v workspace, csrf, back string) gosx.Node {
	return gosx.El("details", gosx.Attrs(gosx.Attr("class", "saved-soundpack-usage"), gosx.BoolAttr("data-soundpack-usage"), gosx.BoolAttr("hidden")),
		gosx.El("summary", gosx.Text("Song and track usage")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "saved-soundpack-usage-header")),
			gosx.El("p", gosx.Attrs(gosx.BoolAttr("data-soundpack-usage-version"))), savedSoundpackButton("refresh-usage", "Refresh usage")),
		gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-soundpack-action", "compare-mix"),
			gosx.Attr("aria-haspopup", "dialog"), gosx.Attr("aria-controls", "soundpack-compare"), gosx.BoolAttr("hidden")), gosx.Text("Compare & update")),
		gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted"), gosx.Attr("role", "status"), gosx.BoolAttr("data-soundpack-usage-status"))),
		gosx.El("ul", gosx.Attrs(gosx.Attr("class", "saved-soundpack-usage-songs"), gosx.Attr("aria-label", "Songs using this version"))),
		savedSoundpackComparison(v, csrf, back))
}

func savedSoundpackComparison(v workspace, csrf, back string) gosx.Node {
	if !v.Valid || v.Project.Edition < 2 {
		return gosx.Fragment()
	}
	tracks := gosx.El("section", gosx.Attrs(gosx.Attr("class", "soundpack-compare-tracks"), gosx.Attr("aria-labelledby", "soundpack-tracks-title")),
		field("Newer version", gosx.El("select", append(savedSoundpackField("upgrade-version", "Newer version"), gosx.Attr("name", "soundpack_pin")))),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "soundpack-track-heading")),
			gosx.El("h3", gosx.Attrs(gosx.Attr("id", "soundpack-tracks-title")), gosx.Text("Tracks in this song")),
			gosx.El("label", gosx.El("input", gosx.Attrs(gosx.Attr("type", "checkbox"), gosx.BoolAttr("data-soundpack-select-all"))), gosx.Text("Select all"))),
		gosx.El("ul", gosx.Attrs(gosx.BoolAttr("data-soundpack-compare-tracks"))))
	auditionButton := func(key, label string) gosx.Node {
		return gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-soundpack-action", key),
			gosx.Attr("aria-pressed", "false")), gosx.Text(label))
	}
	listen := gosx.El("section", gosx.Attrs(gosx.Attr("class", "soundpack-compare-listen"), gosx.Attr("aria-labelledby", "soundpack-listen-title")),
		gosx.El("h3", gosx.Attrs(gosx.Attr("id", "soundpack-listen-title")), gosx.Text("Audition")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "soundpack-audition-options")),
			field("Playback", gosx.El("select", savedSoundpackField("mode", "Playback"),
				gosx.El("option", gosx.Attrs(gosx.Attr("value", "mix")), gosx.Text("Full mix")),
				gosx.El("option", gosx.Attrs(gosx.Attr("value", "solo")), gosx.Text("Solo track")))),
			gosx.El("div", gosx.Attrs(gosx.BoolAttr("data-soundpack-start-bar")),
				field("Start bar", gosx.El("input", append(savedSoundpackField("start-bar", "Start bar"), gosx.Attr("type", "number"), gosx.Attr("min", "1"), gosx.Attr("step", "1"), gosx.Attr("placeholder", "Auto")))))),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "soundpack-compare-transport")),
			auditionButton("audition-current", "A · Hear current"), auditionButton("audition-newer", "B · Hear newer"),
			gosx.El("label", gosx.El("input", gosx.Attrs(gosx.Attr("type", "checkbox"), gosx.BoolAttr("data-soundpack-loop"), gosx.BoolAttr("checked"))), gosx.Text("Loop"))),
		gosx.El("canvas", gosx.Attrs(gosx.Attr("width", "1024"), gosx.Attr("height", "128"), gosx.Attr("aria-hidden", "true"), gosx.BoolAttr("data-soundpack-audition-waveform"))),
		gosx.El("audio", gosx.Attrs(gosx.Attr("aria-label", "Soundpack version audition"), gosx.Attr("preload", "none"), gosx.BoolAttr("controls"), gosx.BoolAttr("hidden"))),
		gosx.El("p", gosx.Attrs(gosx.Attr("role", "status"), gosx.Attr("class", "muted"), gosx.BoolAttr("data-soundpack-audition-status")), gosx.Text("Compare the same passage through the saved mixer.")))
	form := ui.Form(ui.FormProps{Action: "/__actions/soundpack-load", CSRF: csrf, Revision: v.Revision, ReturnTo: back, Class: "action-form saved-soundpack-update"},
		hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation), hidden("soundpack_from", ""), hidden("soundpack_tracks", ""),
		gosx.El("header", gosx.Attrs(gosx.Attr("class", "soundpack-compare-heading")),
			gosx.El("div", gosx.El("h2", gosx.Attrs(gosx.Attr("id", "soundpack-compare-title")), gosx.Text("Compare soundpack versions")),
				gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted"), gosx.BoolAttr("data-soundpack-current-pin")))),
			savedSoundpackButton("cancel-compare", "Close")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "soundpack-compare-body")), tracks, listen),
		gosx.El("footer", gosx.Attrs(gosx.Attr("class", "saved-soundpack-update-actions")),
			gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted"), gosx.BoolAttr("data-soundpack-update-count"))),
			gosx.El("p", gosx.Attrs(gosx.Attr("class", "pack-progress"), gosx.Attr("role", "status")), gosx.Text("Checking and updating the selected tracks…")),
			gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.BoolAttr("disabled"), gosx.BoolAttr("formnovalidate")), gosx.Text("Update tracks")),
			gosx.El("p", gosx.Attrs(gosx.Attr("role", "status"), gosx.BoolAttr("data-workspace-action-error"), gosx.BoolAttr("data-error")))))
	return gosx.El("dialog", gosx.Attrs(gosx.Attr("id", "soundpack-compare"), gosx.Attr("class", "soundpack-compare"),
		gosx.Attr("aria-labelledby", "soundpack-compare-title"), gosx.BoolAttr("data-soundpack-compare")), form)
}

func savedSoundpackButton(key, label string) gosx.Node {
	return gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-soundpack-action", key)), gosx.Text(label))
}

func savedSoundpackField(key, label string) gosx.AttrList {
	return gosx.Attrs(gosx.Attr("data-soundpack-field", key), gosx.Attr("aria-label", label), gosx.BoolAttr("data-studio-view-control"))
}

func savedSoundpackManagement() gosx.Node {
	form := func(key, label, submit, placeholder string, limit int) gosx.Node {
		attrs := append(savedSoundpackField(key, label), gosx.Attr("type", "text"), gosx.Attr("maxlength", limit), gosx.Attr("placeholder", placeholder))
		return gosx.El("form", gosx.Attrs(gosx.Attr("method", "post"), gosx.Attr("action", savedSoundpackManagePath), gosx.BoolAttr("data-gosx-native"), gosx.Attr("data-soundpack-edit", key)),
			field(label, gosx.El("input", attrs)), gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit")), gosx.Text(submit)))
	}
	return gosx.El("details", gosx.Attrs(gosx.Attr("class", "saved-soundpack-management")),
		gosx.El("summary", gosx.Text("Manage soundpack")),
		form("display_name", "Display name", "Rename", "", 128),
		form("tags", "Tags (comma separated)", "Save tags", "keys, soft", 600),
		savedSoundpackButton("remove", "Remove version"),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "saved-soundpack-confirm"), gosx.BoolAttr("data-soundpack-confirm"), gosx.BoolAttr("hidden"), gosx.Attr("role", "group"), gosx.Attr("aria-label", "Confirm version removal")),
			gosx.El("p", gosx.Attrs(gosx.BoolAttr("data-soundpack-remove-label"))),
			savedSoundpackButton("cancel-remove", "Cancel"), savedSoundpackButton("confirm-remove", "Remove from library")))
}

func (s *studioApp) loadSavedSoundpack(ctx *action.Context) error {
	if _, role := s.collaboration.member(ctx.Request, false); role != "owner" {
		return action.Error(http.StatusForbidden, "Saved soundpacks are available to the Studio owner.")
	}
	if err := actionValues(ctx); err != nil {
		return err
	}
	f := ctx.FormData
	pin, track := f["soundpack_pin"], f["track"]
	if _, err := recording.VisualSoundpackManifest(pin); err != nil {
		return action.Validation(err.Error(), nil, f)
	}
	if f["revision"] == "" || f["source_revision"] == "" {
		return action.Validation("Refresh the song before loading this soundpack.", nil, f)
	}
	if f["soundpack_from"] != "" {
		return s.updateSavedSoundpack(ctx, pin, track)
	}
	var v workspace
	if err := s.backend.call(ctx.Request.Context(), http.MethodGet, "/api/workspace", nil, &v); err != nil {
		return domainActionError(err)
	}
	if v.Revision != f["revision"] || v.SourceRevision != f["source_revision"] {
		return action.Error(http.StatusConflict, "The song changed. Review the destination track before loading this version.")
	}
	if !v.Valid || v.Project == nil || v.Project.Edition < 2 || track != "" && !overdubCapableTrack(v.Project, track) {
		return action.Validation("Choose a pitched track or a new track in a valid edition-2 song.", nil, f)
	}
	name := strings.TrimSpace(f["name"])
	if name != "" && !recording.ValidName(name) {
		return action.Validation("Use a lowercase sound name with letters, digits or underscores.", nil, f)
	}
	ready, err := s.prepareSavedSoundpack(ctx.Request.Context(), pin)
	if err != nil {
		return domainActionError(err)
	}
	if name == "" {
		name = soundpackNameInSong(v.Project, ready.ID, pin, track)
	}
	f["name"] = name
	destination := track
	if destination == "" {
		destination = name
	}
	return s.installSamplePack(ctx, ready, "Loaded "+name+" on "+destination+".")
}

func (s *studioApp) prepareSavedSoundpack(ctx context.Context, pin string) (ready readySamplePack, err error) {
	if _, err := recording.VisualSoundpackManifest(pin); err != nil {
		return ready, err
	}
	back := *s.backend
	client := *back.client
	client.Timeout = 2 * time.Minute
	back.client = &client
	err = back.call(ctx, http.MethodPost, "/api/soundpack-library/prepare", map[string]string{"sha256": pin}, &ready)
	if err == nil && (ready.SHA256 != pin || !recording.ValidName(ready.ID) || !recording.IsVisualMap(ready.Manifest, ready.SHA256)) {
		err = &backendError{Status: http.StatusBadGateway, Message: "Studio did not receive the selected soundpack version."}
	}
	return ready, err
}

func (s *studioApp) updateSavedSoundpack(ctx *action.Context, pin, track string) error {
	f := ctx.FormData
	tracks := []string{track}
	if f["soundpack_tracks"] != "" {
		if err := json.Unmarshal([]byte(f["soundpack_tracks"]), &tracks); err != nil || len(tracks) == 0 {
			return action.Validation("Choose tracks to update.", nil, f)
		}
	}
	back := *s.backend
	client := *back.client
	client.Timeout = 2 * time.Minute
	back.client = &client
	input := map[string]any{
		"version": 1, "action": "apply", "tracks": tracks, "from_sha256": f["soundpack_from"], "sha256": pin,
		"revision": f["revision"], "source_revision": f["source_revision"],
	}
	if err := back.call(ctx.Request.Context(), http.MethodPost, "/api/soundpack-library/upgrade", input, nil); err != nil {
		return domainActionError(err)
	}
	ctx.FormData = nil
	target := tracks[0]
	if len(tracks) > 1 {
		target = strconv.Itoa(len(tracks)) + " tracks"
	}
	ctx.RedirectBackWithMessage("/?panel=instruments", "Updated "+target+" to "+pin[:7]+". Use Undo to restore the previous version.")
	return nil
}

func soundpackNameInSong(p *project.Project, base, pin, track string) string {
	names := project.EditPlan(p, nil).Names
	for i := 1; ; i++ {
		name := base
		if i > 1 {
			suffix := "_" + strconv.Itoa(i)
			name = base[:min(len(base), 48-len(suffix))] + suffix
		}
		if !names[name] && !notation.BuiltinVoice(p.Edition, name) {
			return name
		}
		if track != "" {
			for _, sampler := range p.Samplers {
				if sampler.Name == name && sampler.SHA256 == pin && recording.IsVisualMap(sampler.Pack, pin) {
					return name
				}
			}
		}
	}
}

func (s *studioApp) serveSavedSoundpack(w http.ResponseWriter, r *http.Request, path string) {
	if _, role := s.collaboration.member(r, false); role != "owner" {
		http.Error(w, "Saved soundpacks are available to the Studio owner.", http.StatusForbidden)
		return
	}
	if path != "/api/soundpack-library" {
		path += "?" + url.Values{"sha256": {r.URL.Query().Get("sha256")}}.Encode()
	}
	response, err := s.backend.request(r.Context(), http.MethodGet, path, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	w.Header().Set("Content-Type", response.Header.Get("Content-Type"))
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(response.Body, 8<<20))
}
