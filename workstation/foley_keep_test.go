package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/cicada/internal/foley"
)

func TestFoleyKeep(t *testing.T) {
	var keptWAV []byte
	var placement map[string]string
	var placementRequests int
	var firstHeader string
	audio := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/workspace":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(workspace{
				Revision: "rev-foley", SourceRevision: "sources-foley", Generation: "0", Valid: true,
			})
		case "/api/mixer":
			_, _ = io.WriteString(w, `{}`)
		case "/api/arrange/place-audio":
			placementRequests++
			if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "audio/wav" {
				t.Errorf("placement request: method=%s content-type=%q", r.Method, r.Header.Get("Content-Type"))
			}
			var err error
			wav, err := io.ReadAll(r.Body)
			header := r.Header.Get("X-Cicada-Placement")
			if placementRequests == 1 {
				keptWAV, firstHeader = wav, header
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				io.WriteString(w, `{"outcome":"unknown"}`)
				return
			}
			if firstHeader == "" || firstHeader != header || !bytes.Equal(keptWAV, wav) {
				t.Error("retry changed the placement identity or audio")
			}
			if err != nil {
				t.Errorf("read private service audio: %v", err)
			}
			var fields struct {
				Name      string `json:"name"`
				Track     string `json:"track"`
				At        string `json:"at"`
				RequestID string `json:"request_id"`
			}
			payload, err := base64.RawStdEncoding.DecodeString(r.Header.Get("X-Cicada-Placement"))
			if err != nil {
				t.Errorf("decode placement receipt: %v", err)
			} else if err := json.Unmarshal(payload, &fields); err != nil {
				t.Errorf("decode placement fields: %v", err)
			}
			placement = map[string]string{"name": fields.Name, "track": fields.Track, "at": fields.At}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"request_id": fields.RequestID, "outcome": "committed"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer audio.Close()

	backend, err := newBackend(audio.URL)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := newApp(backend)
	if err != nil {
		t.Fatal(err)
	}
	app := httptest.NewServer(handler)
	defer app.Close()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	pageURL := app.URL + foleyPagePath + "?family=horn&material=metal&seed=73&pitch=-3&length=118&texture=64&spread=27&take=5&count=8"
	page := getPage(t, client, pageURL)
	csrf := tokenFromPage(t, page)

	for _, field := range regexp.MustCompile(`href="([^"]*)"`).FindAllStringSubmatch(page, -1) {
		href := html.UnescapeString(field[1])
		target, err := url.Parse(href)
		if err != nil {
			t.Fatalf("parse GET link %q: %v", href, err)
		}
		if target.Query().Has("csrf_token") || strings.Contains(href, csrf) {
			t.Fatalf("CSRF token leaked to GET link %q", href)
		}
	}
	for _, want := range []string{`name="family" value="horn"`, `name="material" value="metal"`, `name="seed" value="73"`, `name="pitch" value="-3"`, `name="length" value="118"`, `name="texture" value="64"`, `name="spread" value="27"`, `name="take" value="5"`, `name="count" value="8"`} {
		if !strings.Contains(page, want) {
			t.Errorf("SFX page missing selected control %s", want)
		}
	}

	form := url.Values{
		"csrf_token": {csrf}, "family": {"horn"}, "material": {"metal"}, "seed": {"73"},
		"pitch": {"-3"}, "length": {"118"}, "texture": {"64"}, "spread": {"27"}, "take": {"5"}, "count": {"8"},
		"revision": {"rev-foley"}, "source_revision": {"sources-foley"}, "generation": {"0"},
		"keep_name": {"horn-part"}, "keep_track": {"foley-audio"}, "keep_at": {"@1.1.1"},
	}
	response := post(t, client, app.URL+foleyKeepPath, form, false, app.URL)
	response.Body.Close()
	if response.StatusCode != http.StatusSeeOther {
		t.Fatalf("keep response: %d", response.StatusCode)
	}
	if placementRequests != 2 || len(keptWAV) == 0 {
		t.Fatalf("private service received %d placements and %d audio bytes", placementRequests, len(keptWAV))
	}
	if placement["name"] != "horn-part" || placement["track"] != "foley-audio" || placement["at"] != "@1.1.1" {
		t.Fatalf("placement fields: %+v", placement)
	}
	kind, settings, err := audioasset.ReadRecipe(bytes.NewReader(keptWAV))
	if err != nil {
		t.Fatalf("read kept WAV recipe: %v", err)
	}
	var recipe struct {
		Design foley.Design `json:"design"`
		Take   int          `json:"take"`
	}
	if err := json.Unmarshal(settings, &recipe); err != nil {
		t.Fatalf("decode kept Foley settings: %v", err)
	}
	want := foley.Design{Family: "horn", Material: "metal", Seed: 73, Pitch: -3, Length: 118, Texture: 64, Spread: 27}
	if kind != "foley" || recipe.Design != want || recipe.Take != 5 {
		t.Fatalf("kept audio recipe: kind=%q design=%+v take=%d", kind, recipe.Design, recipe.Take)
	}
}
