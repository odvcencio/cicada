package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"m31labs.dev/cicada/internal/foley"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/engine"
	"m31labs.dev/gosx/server"
	"m31labs.dev/gosx/session"
)

const foleyPagePath = "/studio/sfx"
const foleyMediaPath = "/media/sfx/v1"
const foleyKeepPath = foleyMediaPath + "/keep"

func foleyLink(r *http.Request) gosx.Node {
	return gosx.El("a", gosx.Attrs(gosx.Attr("class", "design-link"), gosx.Attr("href", foleyPagePath+"?back="+url.QueryEscape(r.URL.RequestURI())), gosx.BoolAttr("data-gosx-native")), gosx.Text("SFX designer"))
}

type foleyRequest struct {
	foley.Design
	take, count int
	name        string
}

func parseFoley(q url.Values) (foleyRequest, error) {
	a := foleyRequest{take: 1, count: 4}
	for _, f := range foley.Families {
		if f.ID == q.Get("family") || !q.Has("family") {
			a.Design = foley.Default(f)
			a.name = f.Name
			break
		}
	}
	if q.Has("material") {
		a.Material = q.Get("material")
	}
	for k, p := range map[string]*int{"take": &a.take, "count": &a.count, "seed": &a.Seed, "pitch": &a.Pitch, "texture": &a.Texture, "length": &a.Length, "spread": &a.Spread} {
		if q.Has(k) {
			n, err := strconv.Atoi(q.Get(k))
			if err != nil {
				return a, fmt.Errorf("%s must be an integer", k)
			}
			*p = n
		}
	}
	if a.count < 1 || a.count > 16 || a.take < 1 || a.take > 16 {
		return a, fmt.Errorf("choose 1–16 takes")
	}
	return a, a.Validate()
}

func (s *studioApp) foleyPage(ctx *server.Context) gosx.Node {
	ctx.SetLanguage("en")
	ctx.AddHead(server.Stylesheet("/studio.css"))
	r := ctx.Request
	v, _, problem, ok := s.loadWorkspace(ctx, "", nil)
	if !ok {
		return problem
	}
	back := studioToolBack(r)
	a, err := parseFoley(r.URL.Query())
	if err != nil {
		return studioToolPage("SFX designer", back, toolStatus(err.Error()), gosx.El("a", gosx.Attrs(gosx.Attr("href", foleyPagePath)), gosx.Text("Reset controls")))
	}
	var pads []gosx.Node
	for i, f := range foley.Families {
		q := url.Values{"family": {f.ID}, "back": {back}}
		pads = append(pads, gosx.El("a", gosx.Attrs(gosx.Attr("href", foleyPagePath+"?"+q.Encode()), gosx.Attr("aria-current", strconv.FormatBool(f.ID == a.Family)), gosx.BoolAttr("data-gosx-native")), gosx.El("small", gosx.Text(fmt.Sprintf("%02d  /  %s", i+1, f.Material))), gosx.Text(f.Name)))
	}
	slider := func(label, key string, v, lo, hi int) gosx.Node {
		return field(label, gosx.Fragment(gosx.El("input", gosx.Attrs(gosx.Attr("type", "range"), gosx.Attr("name", key), gosx.Attr("min", strconv.Itoa(lo)), gosx.Attr("max", strconv.Itoa(hi)), gosx.Attr("value", strconv.Itoa(v)))), gosx.El("output", gosx.Text(strconv.Itoa(v)))))
	}
	download := func(kind, label string) gosx.Node {
		return gosx.El("button", gosx.Attrs(gosx.Attr("formaction", foleyMediaPath), gosx.Attr("name", "format"), gosx.Attr("value", kind)), gosx.Text(label))
	}
	q := r.URL.Query()
	q.Del("back")
	q.Set("format", "preview")
	form := gosx.El("form", gosx.Attrs(gosx.Attr("class", "foley-form"), gosx.Attr("method", "get"), gosx.Attr("action", foleyPagePath), gosx.BoolAttr("data-gosx-native")),
		hidden("family", a.Family), hidden("back", back),
		gosx.El("section", gosx.El("h2", gosx.Text(a.name)), field("Material", selectInput("material", a.Material, foley.Materials)), slider("Pitch · semitones", "pitch", a.Pitch, -12, 12), slider("Length · %", "length", a.Length, 40, 150), slider("Texture · %", "texture", a.Texture, 0, 200), slider("Variation · %", "spread", a.Spread, 0, 100)),
		gosx.El("section", gosx.El("h2", gosx.Text("Audition")), gosx.El("div", gosx.Attrs(gosx.Attr("class", "foley-pair")), field("Seed", numberInput("seed", strconv.Itoa(a.Seed), "1", "999999")), field("Take", numberInput("take", strconv.Itoa(a.take), "1", "16"))),
			gosx.El("audio", gosx.Attrs(gosx.BoolAttr("controls"), gosx.Attr("preload", "none"), gosx.Attr("src", foleyMediaPath+"?"+q.Encode()))),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "foley-pair")), gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit")), gosx.Text("▶ Preview")), gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.BoolAttr("hidden")), gosx.Text("Next take →"))),
			gosx.El("p", gosx.Attrs(gosx.Attr("role", "status")), gosx.Text("48 kHz  /  24-bit stereo")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "foley-pair")), download("wav", "Save WAV"), download("score", "Save score")),
			field("Batch · takes 1 through", numberInput("count", strconv.Itoa(a.count), "1", "16")), download("zip", "Export family ZIP"),
			gosx.El("a", gosx.Attrs(gosx.Attr("href", foleyMediaPath+"?format=terraces"), gosx.BoolAttr("download"), gosx.BoolAttr("data-gosx-native")), gosx.Text("Download crowd vocal template")), vocalLink(back)))
	keep := gosx.El("form", gosx.Attrs(gosx.Attr("class", "foley-keep"), gosx.Attr("method", "post"), gosx.Attr("action", foleyKeepPath), gosx.BoolAttr("data-gosx-native")),
		hidden("csrf_token", session.Token(r)), hidden("family", a.Family), hidden("material", a.Material),
		hidden("seed", strconv.Itoa(a.Seed)), hidden("pitch", strconv.Itoa(a.Pitch)), hidden("length", strconv.Itoa(a.Length)), hidden("texture", strconv.Itoa(a.Texture)), hidden("spread", strconv.Itoa(a.Spread)), hidden("take", strconv.Itoa(a.take)), hidden("count", strconv.Itoa(a.count)),
		keepSongFields(v, "foley"), gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit")), gosx.Text("Keep in song")))
	mount := meterEngine(ctx, engine.Config{Name: "CicadaFoley", Kind: engine.KindSurface, MountID: "cicada-foley", Runtime: engine.RuntimeGoWASM, RequiredCapabilities: []engine.Capability{engine.CapWASM}}, gosx.Fragment(form, keep))
	return studioToolPage("SFX designer", back, gosx.El("div", gosx.Attrs(gosx.Attr("class", "foley-desk")), gosx.El("nav", gosx.Attrs(gosx.Attr("aria-label", "IFF game day")), gosx.El("h2", gosx.Text("IFF  /  Game day")), gosx.Fragment(pads...)), mount), recoverSongRecipeForm(r))
}

func (s *studioApp) keepFoley(w http.ResponseWriter, r *http.Request) {
	_, role := s.collaboration.member(r, false)
	if role != "owner" && role != "editor" {
		http.Error(w, "Editing access is required.", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Could not read SFX design controls.", http.StatusBadRequest)
		return
	}
	a, err := parseFoley(r.PostForm)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	select {
	case foleySlots <- struct{}{}:
		defer func() { <-foleySlots }()
	default:
		http.Error(w, "Both render slots busy. Try again.", http.StatusServiceUnavailable)
		return
	}
	data, err := a.WAV(a.take)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	s.keepSongAudio(w, r, "foley", data, map[string]any{"design": a.Design, "take": a.take})
}

var foleySlots = make(chan struct{}, 2)

func foleyMedia(w http.ResponseWriter, r *http.Request) {
	a, err := parseFoley(r.URL.Query())
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	m := foley.Manifest{Schema: foley.Version, Designs: []foley.Design{a.Design}, Takes: a.count}
	kind := r.URL.Query().Get("format")
	base := fmt.Sprintf("%s-%02d", a.Family, a.take)
	var data []byte
	var mime string
	switch kind {
	case "manifest":
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(m)
		return
	case "terraces":
		data = []byte(foley.Terraces)
		mime = "text/plain"
		base = "terraces.cicada"
	case "score":
		src, _ := a.Source(a.take)
		data = []byte(src)
		mime = "text/plain"
		base += ".cicada"
	case "preview", "wav", "zip":
		select {
		case foleySlots <- struct{}{}:
			defer func() { <-foleySlots }()
		default:
			http.Error(w, "Both render slots busy. Try again.", 503)
			return
		}
		if kind == "zip" {
			var b bytes.Buffer
			err = m.Write(r.Context(), &b)
			data = b.Bytes()
			mime = "application/zip"
			base = a.Family + ".zip"
		} else {
			data, err = a.WAV(a.take)
			mime = "audio/wav"
			base += ".wav"
		}
	default:
		http.Error(w, "expected preview, wav, score, manifest, terraces or zip", 400)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	w.Header().Set("Content-Type", mime)
	if kind != "preview" {
		w.Header().Set("Content-Disposition", "attachment; filename="+base)
	}
	http.ServeContent(w, r, base, time.Time{}, bytes.NewReader(data))
}
