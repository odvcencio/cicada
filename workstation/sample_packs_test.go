package main

import (
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func TestSamplePackFormDefaultsToPCM16AndOffersExact(t *testing.T) {
	var body string
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/workspace":
			io.WriteString(w, `{"revision":"current","valid":true,"path":"song.cicada","source":"cicada 1","project":{"title":"Test","edition":1,"tracks":[]}}`)
		case "/api/instrument-pack/download":
			b, _ := io.ReadAll(r.Body)
			body = string(b)
			io.WriteString(w, `{"declaration":"sampler grand { pack = \"packs/grand/manifest.json\" }"}`)
		default:
			io.WriteString(w, `{}`)
		}
	}))
	defer service.Close()
	b, err := newBackend(service.URL)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := newApp(b)
	if err != nil {
		t.Fatal(err)
	}
	app := httptest.NewServer(handler)
	defer app.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Get(app.URL + "/?panel=sampler")
	if err != nil {
		t.Fatal(err)
	}
	pageBytes, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	page := string(pageBytes)
	for _, instrument := range []string{"trumpet", "horn", "trombone", "tuba"} {
		for _, articulation := range []string{"short", "held"} {
			id := instrument + "_" + articulation
			if !strings.Contains(page, `value="`+id+`"`) {
				t.Fatalf("missing acoustic instrument %q", id)
			}
		}
	}
	for _, id := range []string{
		"marching_battery", "violin_pizzicato", "viola_pizzicato", "cello_pizzicato",
		"violin_spiccato", "viola_spiccato", "cello_spiccato",
		"violin_section", "viola_section", "concert_oboe", "concert_clarinet", "concert_bassoon",
		"violin_tremolo", "viola_tremolo", "cello_tremolo", "orchestral_violin", "orchestral_viola", "orchestral_cello",
	} {
		if !strings.Contains(page, `value="`+id+`"`) {
			t.Fatalf("missing acoustic instrument %q", id)
		}
	}
	for _, text := range []string{`id="sample-packs"`, `value="hq16" selected`, `value="lossless"`, `Download sample pack`} {
		if !strings.Contains(page, text) {
			t.Fatalf("missing pack control %q", text)
		}
	}
	match := regexp.MustCompile(`(?s)<section[^>]*id="sample-packs".*?<input[^>]*name="__gosx_return_to"[^>]*value="([^"]*)"`).FindStringSubmatch(page)
	if len(match) != 2 {
		t.Fatal("sample pack return target missing")
	}
	target := html.UnescapeString(match[1])
	if target != "/?panel=sampler" {
		t.Fatalf("sample pack return target = %q", target)
	}
	csrf := tokenFromPage(t, page)
	form := url.Values{"csrf_token": {csrf}, "catalogURL": {"https://example.org/catalog.json"}, "sha256": {strings.Repeat("a", 64)}, "id": {"grand"}, "__gosx_return_to": {target}}
	response = post(t, client, app.URL+"/__actions/sample-pack", form, false, app.URL)
	if response.StatusCode != 303 || !strings.Contains(body, `"tier":"hq16"`) {
		t.Fatalf("default download: %d %s", response.StatusCode, body)
	}
	form.Set("tier", "lossless")
	response = post(t, client, app.URL+"/__actions/sample-pack", form, false, app.URL)
	if response.StatusCode != 303 || !strings.Contains(body, `"tier":"lossless"`) {
		t.Fatalf("exact download: %d %s", response.StatusCode, body)
	}
	form.Set("tier", "opus")
	response = post(t, client, app.URL+"/__actions/sample-pack", form, true, app.URL)
	if response.StatusCode != 422 {
		t.Fatalf("invalid tier: %d", response.StatusCode)
	}
}
