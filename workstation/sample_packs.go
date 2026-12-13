package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/workstation/ui"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/action"
	"m31labs.dev/gosx/server"
	"m31labs.dev/gosx/session"
)

type readySamplePack struct {
	ID            string `json:"id"`
	Manifest      string `json:"manifest"`
	SHA256        string `json:"sha256"`
	Declaration   string `json:"declaration"`
	MetalManifest string `json:"metalManifest,omitempty"`
	MetalSHA256   string `json:"metalSHA256,omitempty"`
	Description   string `json:"description,omitempty"`
}

func selectedSamplePack(r *http.Request) readySamplePack {
	var ready readySamplePack
	if store := session.Current(r); store != nil {
		_ = json.Unmarshal([]byte(store.String("ready-sample-pack")), &ready)
	}
	return ready
}

func (s *studioApp) samplePacks(ctx *server.Context, v workspace, csrf string) gosx.Node {
	return s.samplePackPanel(ctx, v, csrf, "sampler")
}

func (s *studioApp) samplePackPanel(ctx *server.Context, v workspace, csrf, panel string) gosx.Node {
	panelID := "sample-packs"
	if panel == "instruments" {
		panelID = "sound-packs"
	}
	catalogID := panelID + "-catalog"
	returnTo := "/?panel=" + panel
	if ctx.Request.URL.Path == "/studio" {
		returnTo = ctx.Request.URL.RequestURI()
	}
	packForm := func(name string, children ...gosx.Node) gosx.Node {
		return ui.Form(ui.FormProps{Action: "/__actions/" + name, CSRF: csrf, Revision: v.Revision, ReturnTo: returnTo, Class: "action-form"}, children...)
	}
	state := action.States(ctx.Request)["sample-pack"]
	tier := state.Value("tier")
	if tier == "" {
		tier = "hq16"
	}
	id := state.Value("id")
	if id == "" {
		id = "grand"
	}
	quality := gosx.El("select", gosx.Attrs(gosx.Attr("name", "tier")),
		gosx.El("option", gosx.Attrs(gosx.Attr("value", "hq16"), gosx.Attr("selected", tier == "hq16")), gosx.Text("PCM16 FLAC · smaller download")),
		gosx.El("option", gosx.Attrs(gosx.Attr("value", "lossless"), gosx.Attr("selected", tier == "lossless")), gosx.Text("Exact · original PCM")))
	form := packForm("sample-pack",
		field("Catalog URL", textInput("catalogURL", state.Value("catalogURL"))),
		field("Catalog SHA-256", textInput("sha256", state.Value("sha256"))),
		field("Pack ID", gosx.El("input", gosx.Attrs(gosx.Attr("name", "id"), gosx.Attr("value", id), gosx.Attr("list", catalogID)))),
		gosx.El("datalist", gosx.Attrs(gosx.Attr("id", catalogID)),
			gosx.El("option", gosx.Attrs(gosx.Attr("value", "grand")), gosx.Text("Acoustic grand")),
			gosx.El("option", gosx.Attrs(gosx.Attr("value", "full-kit")), gosx.Text("Full acoustic kit"))),
		field("Download quality", quality), submit("", "", "Download sample pack"),
		gosx.El("span", gosx.Attrs(gosx.Attr("class", "pack-progress"), gosx.Attr("role", "status")), gosx.Text("Downloading and verifying samples…")))
	importSFZ := gosx.El("details", gosx.El("summary", gosx.Text("Import an SFZ instrument")),
		packForm("sample-pack-import", field("Project SFZ path", textInput("path", "")), field("Sound name", textInput("name", "my_sound")), submit("", "", "Prepare SFZ"),
			gosx.El("span", gosx.Attrs(gosx.Attr("class", "pack-progress"), gosx.Attr("role", "status")), gosx.Text("Checking the mapping and preparing WAV samples…"))),
		gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Put the SFZ file and its WAV folder in this project. The preview reports any unsupported mapping before you apply it.")))
	ready := selectedSamplePack(ctx.Request)
	readyLabel := ready.ID
	var recorded []gosx.Node
	for _, sound := range recording.AcousticSounds() {
		if ready.ID == sound.ID {
			readyLabel = sound.Name
		}
		button := gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("aria-label", "Prepare "+sound.Name)), gosx.Text("Prepare"))
		recorded = append(recorded, packForm("sample-pack-acoustic", hidden("id", sound.ID),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "acoustic-sound")), gosx.El("strong", gosx.Text(sound.Name)),
				gosx.El("span", gosx.Text(sound.Family+" · "+sound.Range)), gosx.El("small", gosx.Text(sound.Detail)),
				gosx.El("small", gosx.Text(fmt.Sprintf("%.1f MB download", float64(sound.DownloadBytes)/1e6)))), button,
			gosx.El("span", gosx.Attrs(gosx.Attr("class", "pack-progress"), gosx.Attr("role", "status")), gosx.Text("Preparing and checking recordings…"))))
	}
	acoustic := gosx.El("section", gosx.Attrs(gosx.Attr("class", "acoustic-sounds"), gosx.Attr("aria-label", "Recorded acoustic instruments")),
		gosx.El("h3", gosx.Text("Recorded acoustic instruments")), gosx.Fragment(recorded...),
		gosx.El("a", gosx.Attrs(gosx.Attr("href", "https://github.com/sgossner/VSCO-2-CE")), gosx.Text("Versilian recordings · CC0")))
	var install gosx.Node = gosx.Fragment()
	if ready.Manifest != "" && v.Project != nil && v.Project.Edition >= 2 {
		var tracks []string
		kit := ready.MetalManifest != ""
		eligible := func(id string) bool {
			if !kit {
				return overdubCapableTrack(v.Project, id)
			}
			for _, track := range v.Project.Tracks {
				if track.ID != id {
					continue
				}
				if track.Kind == "drums" {
					return true
				}
				for _, k := range v.Project.Kits {
					if k.ID == track.Kind {
						return true
					}
				}
			}
			return false
		}
		for _, track := range v.Project.Tracks {
			if eligible(track.ID) {
				tracks = append(tracks, track.ID)
			}
		}
		selected := ""
		query := ctx.Request.URL.Query()
		if track := deviceTrack(v.Project, query); track != nil && eligible(track.ID) {
			selected = track.ID
		}
		var choices []gosx.Node
		choices = append(choices, gosx.El("option", gosx.Attrs(gosx.Attr("value", "")), gosx.Text("New track")))
		for _, track := range tracks {
			choices = append(choices, gosx.El("option", gosx.Attrs(gosx.Attr("value", track), gosx.Attr("selected", track == selected)), gosx.Text(track)))
		}
		preview := func(pin, label string) gosx.Node {
			return gosx.El("label", gosx.Attrs(gosx.Attr("class", "pack-audition")), gosx.Text(label),
				gosx.El("audio", gosx.Attrs(gosx.BoolAttr("controls"), gosx.Attr("preload", "none"), gosx.Attr("src", "/media/sample-pack?pin="+url.QueryEscape(pin)), gosx.Attr("aria-label", label))))
		}
		audio := preview(ready.SHA256, "Soft, medium and loud notes")
		if kit {
			audio = gosx.Fragment(preview(ready.SHA256, "Drum shells"), preview(ready.MetalSHA256, "Hats and cymbals"))
		}
		var provenance gosx.Node = gosx.Fragment()
		if ready.Description != "" {
			provenance = gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text(ready.Description))
		}
		install = gosx.El("section", gosx.Attrs(gosx.Attr("class", "pack-ready")),
			gosx.El("h3", gosx.Text(readyLabel)), provenance, audio,
			packForm("sample-pack-use", hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation),
				hidden("pack_pin", ready.SHA256), hidden("metal_pin", ready.MetalSHA256),
				field("Sound name", textInput("name", ready.ID)), field("Use on", gosx.El("select", gosx.Attrs(gosx.Attr("name", "track")), gosx.Fragment(choices...))),
				gosx.El("details", gosx.El("summary", gosx.Text("Review playback changes")), field("Apply the reviewed changes", checkInput("acceptChanges", false))),
				submit("", "", "Use sample pack")))
	}
	contents := gosx.Fragment(install, visualSoundpackLink(returnTo), acoustic, gosx.El("details", gosx.El("summary", gosx.Text("Use another catalog")), form), importSFZ)
	if panel == "instruments" {
		return gosx.El("div", gosx.Attrs(gosx.Attr("id", panelID)), contents)
	}
	return ui.Panel(ui.PanelProps{ID: panelID, Title: "Sample packs", Description: "Prepare a sample pack, then audition it and choose where it plays."}, contents)
}

func (s *studioApp) prepareAcousticPack(ctx *action.Context) error {
	if err := actionValues(ctx); err != nil {
		return err
	}
	backend := *s.backend
	client := *backend.client
	client.Timeout = 2 * time.Minute
	backend.client = &client
	var result readySamplePack
	if err := backend.call(ctx.Request.Context(), http.MethodPost, "/api/instrument-pack/prepare-acoustic", map[string]string{"id": ctx.FormData["id"]}, &result); err != nil {
		return domainActionError(err)
	}
	stageSamplePack(ctx.Request, result)
	ctx.FormData = nil
	ctx.RedirectBackWithMessage("/?panel=instruments", "Acoustic instrument ready to audition.")
	return nil
}

func (s *studioApp) downloadSamplePack(ctx *action.Context) error {
	if err := actionValues(ctx); err != nil {
		return err
	}
	f := ctx.FormData
	tier := f["tier"]
	if tier == "" {
		tier = "hq16"
	}
	if tier != "hq16" && tier != "lossless" {
		return action.Validation("Choose a download quality.", nil, f)
	}
	// Large verified banks have a longer preparation deadline than controls.
	backend := *s.backend
	client := *backend.client
	client.Timeout = 10 * time.Minute
	backend.client = &client
	var result readySamplePack
	if err := backend.call(ctx.Request.Context(), http.MethodPost, "/api/instrument-pack/download", map[string]string{"catalogURL": f["catalogURL"], "sha256": f["sha256"], "id": f["id"], "tier": tier}, &result); err != nil {
		return action.Validation(err.Error(), nil, f)
	}
	result.ID = f["id"]
	stageSamplePack(ctx.Request, result)
	ctx.FormData = nil
	ctx.RedirectBackWithMessage("/?panel=sampler", "Sample pack verified. Audition it in Sample packs.")
	return nil
}

func (s *studioApp) importSamplePack(ctx *action.Context) error {
	if err := actionValues(ctx); err != nil {
		return err
	}
	f := ctx.FormData
	backend := *s.backend
	client := *backend.client
	client.Timeout = 2 * time.Minute
	backend.client = &client
	var result readySamplePack
	if err := backend.call(ctx.Request.Context(), http.MethodPost, "/api/instrument-pack/import-sfz", map[string]string{"path": f["path"], "name": f["name"]}, &result); err != nil {
		return action.Validation(err.Error(), nil, f)
	}
	stageSamplePack(ctx.Request, result)
	ctx.FormData = nil
	ctx.RedirectBackWithMessage("/?panel=instruments", "SFZ ready. Audition it in Sample packs.")
	return nil
}

func stageSamplePack(r *http.Request, ready readySamplePack) {
	if ready.Manifest != "" {
		data, _ := json.Marshal(ready)
		session.Current(r).Set("ready-sample-pack", string(data))
	}
}

func (s *studioApp) useSamplePack(ctx *action.Context) error {
	if err := actionValues(ctx); err != nil {
		return err
	}
	ready := selectedSamplePack(ctx.Request)
	f := ctx.FormData
	if ready.Manifest == "" || ready.SHA256 == "" || f["revision"] == "" || f["source_revision"] == "" {
		return action.Validation("Download a verified pack and refresh the song before applying it.", nil, f)
	}
	if f["pack_pin"] != ready.SHA256 || f["metal_pin"] != ready.MetalSHA256 {
		return action.Error(http.StatusConflict, "The staged pack changed. Review the current preview before applying it.")
	}
	return s.installSamplePack(ctx, ready, "Sample pack added to the score.")
}

func (s *studioApp) installSamplePack(ctx *action.Context, ready readySamplePack, message string) error {
	f := ctx.FormData
	env := edit.Envelope{Version: edit.EnvelopeVersion, Revision: f["revision"], SourceRevision: f["source_revision"], Generation: f["generation"], Intents: []edit.Intent{
		&edit.InstallSamplePack{Name: f["name"], Track: f["track"], Manifest: ready.Manifest, SHA256: ready.SHA256, MetalManifest: ready.MetalManifest, MetalSHA256: ready.MetalSHA256, AcceptChanges: f["acceptChanges"] == "on"},
	}}
	request := context.WithValue(ctx.Request.Context(), expectedProjectSourcesKey{}, f["source_revision"])
	if err := s.backend.call(request, http.MethodPost, "/api/intents", env, nil); err != nil {
		var backend *backendError
		var change struct {
			Reason string   `json:"reason"`
			Uses   []string `json:"uses"`
		}
		if errors.As(err, &backend) && json.Unmarshal(backend.Data, &change) == nil && change.Reason == "voice_changes_sound" && len(change.Uses) > 0 {
			for i, use := range change.Uses {
				if effect, detail, ok := strings.Cut(use, ": "); ok && strings.Contains(detail, " shares its polyphony ") {
					change.Uses[i] = effect
				}
			}
			return action.Error(backend.Status, "This sound changes playback. "+strings.Join(change.Uses, ". ")+". Review playback changes or choose New track.")
		}
		return domainActionError(err)
	}
	ctx.FormData = nil
	ctx.RedirectBackWithMessage("/?panel=instruments", message)
	return nil
}

func (s *studioApp) samplePackMedia(w http.ResponseWriter, r *http.Request) {
	ready := selectedSamplePack(r)
	manifest, pin := ready.Manifest, ready.SHA256
	if r.URL.Query().Get("pin") == ready.MetalSHA256 && ready.MetalManifest != "" {
		manifest, pin = ready.MetalManifest, ready.MetalSHA256
	}
	if manifest == "" || r.URL.Query().Get("pin") != pin {
		http.NotFound(w, r)
		return
	}
	q := url.Values{"manifest": {manifest}, "sha256": {pin}}
	response, err := s.backend.request(r.Context(), http.MethodGet, "/api/instrument-pack/preview?"+q.Encode(), nil)
	if err != nil {
		http.Error(w, err.Error(), 503)
		return
	}
	defer response.Body.Close()
	w.Header().Set("Content-Type", response.Header.Get("Content-Type"))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(response.Body, 4<<20))
}
