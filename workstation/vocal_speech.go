package main

import (
	"net/http"
	"strings"

	"m31labs.dev/cicada/internal/vocalstudio"
	"m31labs.dev/gosx"
)

const speechPath = "/media/vocals/v1/speech"

var speechSlot = make(chan struct{}, 1)

func speechPanel() gosx.Node {
	voice, err := vocalstudio.LocalEos()
	if err != nil {
		return gosx.El("details", gosx.El("summary", gosx.Text("Connect a local Eos voice")), gosx.El("p", gosx.Text("Start Eos speech with --open-text, then "+err.Error()+".")))
	}
	a, attrs, el, txt := gosx.Attr, gosx.Attrs, gosx.El, gosx.Text
	return el("section", attrs(a("class", "vocal-speech")),
		el("h2", txt("Local speech · "+voice.Voice)),
		field("Announcer script", el("textarea", attrs(a("name", "script"), a("maxlength", "360"), a("rows", "2"), a("placeholder", "Touchdown, Cinder Vale!")))),
		el("button", attrs(a("type", "button"), a("name", "speak")), txt("Generate take")),
		el("p", attrs(a("data-speech-state", ""), a("aria-live", "polite")), txt("Generate one short line at a time. Save the WAV alongside the session.")),
		el("a", attrs(a("data-speech-download", ""), gosx.BoolAttr("hidden")), txt("Save voice take")))
}

func (s *studioApp) vocalSpeech(w http.ResponseWriter, r *http.Request) {
	_, role := s.collaboration.member(r, false)
	if role != "owner" {
		http.Error(w, "Only the Studio owner can generate speech.", 403)
		return
	}
	voice, err := vocalstudio.LocalEos()
	if err != nil {
		http.Error(w, err.Error(), 503)
		return
	}
	text := strings.TrimSpace(r.PostFormValue("script"))
	if text == "" || len(text) > 360 {
		http.Error(w, "Enter one line of 1–360 bytes.", 400)
		return
	}
	select {
	case speechSlot <- struct{}{}:
		defer func() { <-speechSlot }()
	default:
		http.Error(w, "Eos is rendering a line. Try again shortly.", 503)
		return
	}
	data, err := voice.Speak(r.Context(), text)
	if err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(data)
}
