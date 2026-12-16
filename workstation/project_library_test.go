package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestLibraryInsertReviewsSoundChangesAtTheRefusedRevisions(t *testing.T) {
	const revisions = `[{"path":"main.cicada","revision":"shown"}]`
	var inserts []map[string]any
	var preview map[string]string
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/workspace":
			io.WriteString(w, `{"revision":"shown","source_revision":"sources","filename":"main.cicada","valid":true}`)
		case "/api/library":
			if r.URL.Query().Get("q") != "glass" || r.URL.Query().Get("kind") != "instrument" {
				t.Error("library search lost its filters", r.URL.Query())
			}
			io.WriteString(w, `{"items":[{"path":"std/synth","kind":"instrument","name":"glassbass"}]}`)
		case "/api/library/preview":
			if err := json.NewDecoder(r.Body).Decode(&preview); err != nil {
				t.Error(err)
			}
			io.WriteString(w, `{"durationMs":2000}`)
		case "/api/library/insert":
			var input map[string]any
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Error(err)
			}
			inserts = append(inserts, input)
			if input["acceptChanges"] != true {
				w.WriteHeader(http.StatusUnprocessableEntity)
				io.WriteString(w, `{"reason":"voice_changes_sound","uses":["acid plays the accent"],"revision":"shown","revisions":`+revisions+`,"error":"the voice changes what plays"}`)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"revision": "saved", "request_id": input["request_id"], "outcome": "committed"})
		default:
			http.NotFound(w, r)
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
	back := "/studio?placement=opening&tab=mixer"
	form := url.Values{"back": {back}, "q": {"glass"}, "kind": {"instrument"}}
	page := getPage(t, client, app.URL+libraryPath+"?"+form.Encode())
	if !strings.Contains(page, "formnovalidate") {
		t.Fatal("preview requires an insertion track")
	}
	form.Set("csrf_token", tokenFromPage(t, page))
	form.Set("item", "std/synth#glassbass")
	form.Set("track", "lead")
	form.Set("revision", "shown")
	form.Set("source_revision", "sources")
	form.Set("generation", "0")
	form.Set("action", "preview")
	form.Del("track")
	response := post(t, client, app.URL+libraryPath, form, false, app.URL)
	notice, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != 200 || !strings.Contains(string(notice), "Previewing glassbass") || len(inserts) != 0 || preview["mode"] != "native" || preview["item"] != "glassbass" || preview["path"] != "std/synth" || preview["revision"] != "shown" {
		t.Fatalf("preview: %d %v", response.StatusCode, preview)
	}
	form.Set("csrf_token", tokenFromPage(t, string(notice)))
	form.Del("action")
	form.Set("track", "lead")
	review := post(t, client, app.URL+libraryPath, form, false, app.URL)
	body, err := io.ReadAll(review.Body)
	if err != nil || review.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(body), "acid plays the accent") || !strings.Contains(string(body), "Accept changes and insert") || len(inserts) != 1 || inserts[0]["acceptChanges"] != nil {
		t.Fatalf("review: %d, requests %v", review.StatusCode, inserts)
	}
	form.Set("csrf_token", tokenFromPage(t, string(body)))
	form.Set("accept", "yes")
	form.Set("revisions", revisions)
	saved := post(t, client, app.URL+libraryPath, form, false, app.URL)
	if saved.StatusCode != http.StatusSeeOther || saved.Header.Get("Location") != back || len(inserts) != 2 {
		t.Fatalf("insert: %d location %q, requests %v", saved.StatusCode, saved.Header.Get("Location"), inserts)
	}
	got, _ := json.Marshal(inserts[1]["revisions"])
	if string(got) != revisions || inserts[1]["source_revision"] != "sources" || inserts[1]["revision"] != "shown" || inserts[1]["path"] != "std/synth" || inserts[1]["track"] != "lead" {
		t.Fatalf("confirmation lost its target or revision: %v", inserts[1])
	}
}
