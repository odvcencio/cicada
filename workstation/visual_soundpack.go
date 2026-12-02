package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"

	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/engine"
	"m31labs.dev/gosx/server"
	"m31labs.dev/gosx/session"
)

const visualSoundpackImport = "/studio/import-soundpack"
const visualSoundpackUpload = "/__visual-sampler/import"
const visualSoundpackExport = "/__visual-sampler/export"

func visualSoundpackLink(back string) gosx.Node {
	return gosx.El("a", gosx.Attrs(gosx.Attr("class", "button-link"), gosx.BoolAttr("data-gosx-native"),
		gosx.Attr("href", visualSoundpackImport+"?"+url.Values{"back": {back}}.Encode())), gosx.Text("Import soundpack"))
}

func (s *studioApp) visualSoundpackPage(ctx *server.Context) gosx.Node {
	r := ctx.Request
	back := studioToolBack(r)
	if back == "/studio" {
		back = "/studio?region=browser&library=sounds&soundPacks=open"
	}
	_, role := s.collaboration.member(r, false)
	if role != "owner" && role != "editor" {
		ctx.SetStatus(http.StatusForbidden)
		return studioToolPage("Import soundpack", back, toolStatus("Editing access is required to import a soundpack."))
	}
	v, _, problem, ok := s.loadWorkspace(ctx, "", nil)
	if !ok {
		return problem
	}
	if v.Project == nil || !v.Valid || v.Project.Edition < 2 {
		return studioToolPage("Import soundpack", back, toolStatus("Open a valid edition-2 score to import a soundpack."))
	}
	var keep gosx.Node
	if role == "owner" {
		keep = field("Keep in Saved soundpacks", checkInput("library", true))
	}
	form := gosx.El("form", gosx.Attrs(gosx.Attr("id", "visual-soundpack-import"), gosx.Attr("method", "post"), gosx.Attr("action", visualSoundpackUpload),
		gosx.BoolAttr("data-gosx-native"), gosx.Attr("data-max-bytes", recording.VisualSoundpackLimit)),
		hidden("back", back), hidden("csrf_token", session.Token(r)),
		field("Soundpack ZIP", gosx.El("input", gosx.Attrs(gosx.Attr("type", "file"), gosx.Attr("name", "pack"), gosx.Attr("accept", ".zip,application/zip"), gosx.BoolAttr("required")))),
		keep,
		gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.BoolAttr("disabled")), gosx.Text("Prepare soundpack")),
		gosx.El("p", gosx.Attrs(gosx.Attr("role", "status"))),
		gosx.El("noscript", gosx.Text("Enable JavaScript to upload a soundpack.")))
	mount := meterEngine(ctx, engine.Config{
		Name: "CicadaVisualSoundpackImport", Kind: engine.KindSurface,
		MountID: "cicada-visual-soundpack-import", Runtime: engine.RuntimeGoWASM,
		Capabilities:         []engine.Capability{engine.CapFetch},
		RequiredCapabilities: []engine.Capability{engine.CapWASM, engine.CapFetch},
	}, gosx.El("span", gosx.Attrs(gosx.BoolAttr("hidden"))))
	return studioToolPage("Import soundpack", back, form, mount)
}

func (s *studioApp) uploadVisualSoundpack(w http.ResponseWriter, r *http.Request) {
	_, role := s.collaboration.member(r, false)
	if r.URL.Query().Get("library") == "1" && role != "owner" {
		http.Error(w, "Saved soundpacks are available to the Studio owner.", http.StatusForbidden)
		return
	}
	if role != "owner" && role != "editor" {
		http.Error(w, "Editing access is required.", http.StatusForbidden)
		return
	}
	response, err := s.visualSamplerRequest(r, "/api/visual-sampler/import")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		w.Header().Set("Content-Type", response.Header.Get("Content-Type"))
		w.WriteHeader(response.StatusCode)
		_, _ = io.Copy(w, io.LimitReader(response.Body, 8192))
		return
	}
	var result readySamplePack
	if err := json.NewDecoder(io.LimitReader(response.Body, 8192)).Decode(&result); err != nil || !recording.IsVisualMap(result.Manifest, result.SHA256) {
		http.Error(w, "Studio did not receive a verified soundpack.", http.StatusBadGateway)
		return
	}
	stageSamplePack(r, result)
	w.WriteHeader(http.StatusNoContent)
}
