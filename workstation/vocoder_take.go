package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/cicada/kernel/fx/vocoder"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
	"m31labs.dev/gosx/session"
)

const vocoderKeepPath = vocoderMediaPath + "/keep"

func (s *studioApp) vocoderPage(ctx *server.Context) gosx.Node {
	v, _, problem, ok := s.loadWorkspace(ctx, "", nil)
	if !ok {
		return problem
	}
	attr, attrs, el, txt := gosx.Attr, gosx.Attrs, gosx.El, gosx.Text
	back, q := studioToolBack(ctx.Request), ctx.Request.URL.Query()
	id, revision := q.Get("takeId"), q.Get("revision")
	more := el("p", txt("For live singing, open Audio → Live vocoder. For local WAV files, "), vocalLink(back))
	if id == "" || revision == "" || revision != v.Revision {
		message := "Select a recording in Takes and choose Vocode whole take."
		if revision != "" && revision != v.Revision {
			message = "The song changed. Select your take again."
		}
		return studioToolPage("Take vocoder", back, toolStatus(message),
			el("a", attrs(attr("href", "/studio?dock=takes&region=detail")), txt("Open Takes")), more)
	}
	settings, err := parseVocoderSettings(q.Get)
	preview := url.Values{"takeId": {id}, "revision": {revision}}
	if err != nil {
		return studioToolPage("Take vocoder", back, toolStatus(err.Error()),
			el("a", attrs(attr("href", vocoderPath+"?"+preview.Encode())), txt("Reset controls")))
	}
	// Both players need byte ranges for seeking. A streamed take audition
	// alone has no duration in Chromium, so serve a bit-exact bypass here.
	dryURL := vocoderMediaPath + "?" + preview.Encode() + "&vcMix=0"
	for _, key := range []string{"vcRoot", "vcChord", "vcWave", "vcMix", "vcAttack", "vcRelease", "vcBrightness", "vcClarity"} {
		if q.Has(key) {
			preview.Set(key, q.Get(key))
		}
	}
	player := func(label, src string) gosx.Node {
		return gosx.Fragment(el("h2", txt(label)), el("audio", attrs(gosx.BoolAttr("controls"),
			attr("aria-label", label), attr("preload", "none"), attr("src", src))))
	}
	form := el("form", attrs(attr("class", "vocal-director"), attr("action", vocoderPath), attr("method", "get"), gosx.BoolAttr("data-gosx-native")),
		hidden("takeId", id), hidden("revision", revision), hidden("back", back),
		el("section", el("h2", txt("Shape the carrier")), vocoderFields(ctx, settings),
			el("p", txt("Pick a chord for your voice to shape, or choose Noise for a whisper. Lower Mix to bring back the original voice.")),
			el("button", attrs(attr("type", "submit")), txt("Update preview"))),
		el("section", player("Original take", dryURL),
			player("Processed take", vocoderMediaPath+"?"+preview.Encode()),
			el("p", txt("Update the preview to hear changes. Saving renders the full take with the current controls and leaves the recording untouched.")),
			el("button", attrs(attr("type", "submit"), attr("formaction", vocoderMediaPath), attr("name", "download"), attr("value", "1")), txt("Save processed WAV"))))
	keep := el("form", attrs(attr("class", "vocal-director"), attr("action", vocoderKeepPath), attr("method", "post"), gosx.BoolAttr("data-gosx-native")),
		hidden("csrf_token", session.Token(ctx.Request)), hidden("takeId", id), keepSongFields(v, "vocoder"),
		el("section", el("h2", txt("Keep in song")),
			hidden("vcRoot", strconv.Itoa(settings.Root)), hidden("vcChord", strconv.Itoa(settings.Chord)),
			hidden("vcWave", strconv.Itoa(settings.Wave)), hidden("vcMix", strconv.Itoa(settings.Mix)),
			hidden("vcAttack", strconv.Itoa(settings.Attack)), hidden("vcRelease", strconv.Itoa(settings.Release)),
			hidden("vcBrightness", strconv.Itoa(settings.Brightness)), hidden("vcClarity", strconv.Itoa(settings.Clarity)),
			el("p", txt("This places the last updated preview in your song as a processed take.")),
			el("button", attrs(attr("type", "submit")), txt("Keep in song"))))
	return studioToolPage("Take vocoder", back, form, keep, recoverSongRecipeForm(ctx.Request), more)
}

func (s *studioApp) keepVocoder(w http.ResponseWriter, r *http.Request) {
	_, role := s.collaboration.member(r, false)
	if role != "owner" && role != "editor" {
		http.Error(w, "Editing access is required.", http.StatusForbidden)
		return
	}
	select {
	case foleySlots <- struct{}{}:
		defer func() { <-foleySlots }()
	default:
		http.Error(w, "Render slots busy. Try again.", http.StatusServiceUnavailable)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid keep request.", http.StatusBadRequest)
		return
	}
	var v workspace
	if err := s.backend.call(r.Context(), http.MethodGet, "/api/workspace", nil, &v); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if r.PostFormValue("revision") != v.Revision || r.PostFormValue("source_revision") == "" || r.PostFormValue("source_revision") != v.SourceRevision || r.PostFormValue("generation") != v.Generation {
		http.Error(w, "The song changed. Update the preview and try again.", http.StatusConflict)
		return
	}
	settings, err := parseVocoderSettings(func(key string) string { return r.PostForm.Get(key) })
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	id := r.PostFormValue("takeId")
	if id == "" {
		http.Error(w, "A take is required.", http.StatusBadRequest)
		return
	}
	body := s.openTakeAudio(w, r, id, v.Revision, 60, 60, false)
	if body == nil {
		return
	}
	defer body.Close()
	data, err := vocodeTake(r.Context(), body, settings)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	s.keepSongAudio(w, r, "vocoder", data, map[string]any{"settings": settings, "take": id})
}

func (s *studioApp) vocoderAudio(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	settings, err := parseVocoderSettings(q.Get)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	select {
	case foleySlots <- struct{}{}:
		defer func() { <-foleySlots }()
	default:
		http.Error(w, "Render slots busy. Try again.", http.StatusServiceUnavailable)
		return
	}
	// Equal root and note play the private native audition at its recorded pitch.
	body := s.openTakeAudio(w, r, q.Get("takeId"), q.Get("revision"), 60, 60, false)
	if body == nil {
		return
	}
	defer body.Close()
	data, err := vocodeTake(r.Context(), body, settings)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	if q.Get("download") == "1" {
		w.Header().Set("Content-Disposition", `attachment; filename="vocoder.wav"`)
	}
	http.ServeContent(w, r, "vocoder.wav", time.Time{}, bytes.NewReader(data))
}

// Allocate once from the bounded RIFF length, even for chunked responses.
// Process in place so a long take needs only one copy of the native audition.
func vocodeTake(ctx context.Context, src io.Reader, settings vocoder.Settings) ([]byte, error) {
	badWAV := errors.New("audio service returned an invalid stereo take")
	var riff [12]byte
	if _, err := io.ReadFull(src, riff[:]); err != nil {
		return nil, badWAV
	}
	size := int64(binary.LittleEndian.Uint32(riff[4:])) + 8
	if size < 44 || size > maxTakeWAV {
		return nil, badWAV
	}
	data := make([]byte, size)
	copy(data, riff[:])
	if _, err := io.ReadFull(src, data[len(riff):]); err != nil {
		return nil, badWAV
	}
	if _, err := io.ReadFull(src, riff[:1]); err != io.EOF {
		return nil, badWAV
	}
	h, err := audioasset.ReadWAVHeader(bytes.NewReader(data))
	if err != nil || h.RateHz != 48000 || h.Channels != 2 || h.Encoding != "float" || h.BitDepth != 32 || h.Frames < 1 {
		return nil, badWAV
	}
	var proc vocoder.Processor
	proc.Init(h.RateHz, settings)
	pcm := data[h.DataOffset : h.DataOffset+h.DataBytes]
	for i := 0; i < len(pcm); i += 8 {
		if i%32768 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		l := math.Float32frombits(binary.LittleEndian.Uint32(pcm[i:]))
		r := math.Float32frombits(binary.LittleEndian.Uint32(pcm[i+4:]))
		if !(l >= -4 && l <= 4 && r >= -4 && r <= 4) {
			return nil, badWAV
		}
		if settings.Mix == 0 {
			continue
		}
		l, r = proc.TickStereo(l, r)
		binary.LittleEndian.PutUint32(pcm[i:], math.Float32bits(l))
		binary.LittleEndian.PutUint32(pcm[i+4:], math.Float32bits(r))
	}
	return data, nil
}
