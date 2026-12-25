package main

import (
	"net/http"

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/session"
)

const songRecipePath = "/media/song-recipe/v1"
const maxSongRecipeBytes = 66 << 20

func recoverSongRecipeForm(r *http.Request) gosx.Node {
	return gosx.El("form", gosx.Attrs(gosx.Attr("action", songRecipePath), gosx.Attr("method", "post"), gosx.Attr("enctype", "multipart/form-data"), gosx.BoolAttr("data-gosx-native")),
		gosx.El("input", gosx.Attrs(gosx.Attr("type", "hidden"), gosx.Attr("name", "csrf_token"), gosx.Attr("value", session.Token(r)))),
		gosx.El("label", gosx.Text("Recover recipe from a local WAV "), gosx.El("input", gosx.Attrs(gosx.Attr("type", "file"), gosx.Attr("name", "print"), gosx.Attr("accept", "audio/wav,.wav"), gosx.BoolAttr("required")))),
		gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit")), gosx.Text("Recover settings")))
}

func (s *studioApp) recoverSongRecipe(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	_, role := s.collaboration.member(r, false)
	if role != "owner" && role != "editor" {
		http.Error(w, "Editing access is required.", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxSongRecipeBytes+(1<<20))
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		http.Error(w, "Choose a WAV file up to 66 MiB.", http.StatusBadRequest)
		return
	}
	files := r.MultipartForm.File["print"]
	if len(files) != 1 || files[0].Size > maxSongRecipeBytes {
		http.Error(w, "Choose one WAV file up to 66 MiB.", http.StatusBadRequest)
		return
	}
	file, err := files[0].Open()
	if err != nil {
		http.Error(w, "Could not read the WAV file.", http.StatusBadRequest)
		return
	}
	defer file.Close()
	kind, settings, err := audioasset.ReadRecipe(file)
	if err != nil {
		http.Error(w, "This WAV has no valid recipe.", http.StatusBadRequest)
		return
	}
	filename := map[string]string{"vocal": "session.json", "foley": "foley.json", "vocoder": "vocoder.json"}[kind]
	if filename == "" {
		http.Error(w, "This WAV has no valid recipe.", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	_, _ = w.Write(settings)
}
