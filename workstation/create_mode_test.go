package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

func createTestServer(t *testing.T) (string, *http.Client, *[]string, *[]map[string]any) {
	t.Helper()
	var paths []string
	var payloads []map[string]any

	src := `cicada 2
title "Test"
tempo 120
key a minor
track bass acid {}
track keys piano {}
pattern line { 1 . . . 5, . . . }
pattern chords_a { [1 3 5] - - - - - - . [6, 1 3] - - - - - - . }
scene main { bass = line keys = chords_a }
song { main*2 }
`
	score, _ := notation.Parse([]byte(src))
	proj, _ := project.FromScore(score)

	audio := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/workspace":
			_ = json.NewEncoder(w).Encode(workspace{
				Revision:       "rev-1",
				SourceRevision: "src-1",
				Filename:       "main.cicada",
				Source:         src,
				Valid:          true,
				Project:        proj,
			})
		case "/api/transport":
			_ = json.NewEncoder(w).Encode(transport{Bar: 1, Step: 1, Backend: "null"})
		case "/api/create/starters":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"schema": "cicada.create.starters.v1",
				"starters": []createStarterCard{
					{ID: "midnight-lofi", Title: "Midnight Lo-Fi", Genre: "Lo-Fi Beats", BPM: 82, Key: "A minor", Description: "Swung boom-bap pocket, dusty Rhodes 9ths, warm sub-bass, and tape echo glue.", Tracks: []string{"drums", "bass", "keys", "pad"}},
					{ID: "acid-warehouse", Title: "Acid Warehouse", Genre: "Acid Techno", BPM: 128, Key: "C minor", Description: "Saturated 303 bassline anchored by tight punch drums, dark 7th stabs, and bus glue.", Tracks: []string{"drums", "bass", "keys", "pad"}},
					{ID: "dreamy-synthpop", Title: "Dreamy Synthpop", Genre: "Synthpop", BPM: 112, Key: "D major", Description: "Warm-filtered polysynth 7th chords, swung octave pulse bass, and airy pop drums.", Tracks: []string{"drums", "bass", "keys", "strings"}},
					{ID: "warm-acoustic", Title: "Warm Acoustic", Genre: "Acoustic Chill", BPM: 96, Key: "G major", Description: "Intimate plucked arpeggios, brushed rim-shot swing, warm piano 7ths, and upright bass.", Tracks: []string{"drums", "bass", "guitar", "keys", "strings"}},
					{ID: "funk-groove", Title: "Funk Groove", Genre: "Nu-Funk", BPM: 108, Key: "E minor", Description: "Swung pocket drums with ghost snares, compressed slap-ready bass, and bright clav 7ths.", Tracks: []string{"drums", "bass", "keys", "pad"}},
					{ID: "cinematic-ambient", Title: "Cinematic Ambient", Genre: "Ambient Score", BPM: 72, Key: "D minor", Description: "Wide blooming pads, warm resonant bass anchors, delicate felt-piano motifs, and airy master glue.", Tracks: []string{"bass", "pad", "keys", "strings"}},
					{ID: "ukg", Title: "Classic UK Garage", Genre: "UK Garage", BPM: 132, Key: "G minor", Description: "61% swung 2-step drums, M1 organ bass, soulful Rhodes chords, and deep sub glue.", Tracks: []string{"drums", "bass", "organ", "keys", "pad"}},
					{ID: "liquid-jungle", Title: "Liquid Jungle", Genre: "Jungle / DnB", BPM: 170, Key: "F minor", Description: "170 BPM chopped breakbeat, booming FM sub, lush atmospheric pad, and shimmering glass keys.", Tracks: []string{"drums", "bass", "keys", "pad"}},
					{ID: "velvet-neosoul", Title: "Velvet Neo-Soul", Genre: "Neo-Soul / R&B", BPM: 86, Key: "Eb minor", Description: "86 BPM swung pocket drums, lush Rhodes 9th/11th voicings, deep warm bass, and tape space.", Tracks: []string{"drums", "bass", "keys", "pad"}},
					{ID: "midnight-trap", Title: "Midnight Trap", Genre: "Trap / 808", BPM: 142, Key: "C minor", Description: "142 BPM booming 808 sub, crisp hi-hat rolls, dark bell melody, and punchy bus glue.", Tracks: []string{"drums", "bass", "keys", "pad"}},
				},
			})
		case "/api/create/starter", "/api/create/shape", "/api/create/progression", "/api/create/polish", "/api/create/prompt":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			paths = append(paths, r.URL.Path)
			payloads = append(payloads, body)
			_ = json.NewEncoder(w).Encode(map[string]any{"request_id": body["request_id"], "outcome": "committed", "revision": "rev-2", "valid": true})
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	t.Cleanup(audio.Close)

	b, err := newBackend(audio.URL)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := newApp(b)
	if err != nil {
		t.Fatal(err)
	}
	app := httptest.NewServer(handler)
	t.Cleanup(app.Close)

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return app.URL, client, &paths, &payloads
}

func extractInputValue(body, formID, fieldName string) string {
	idx := strings.Index(body, `id="`+formID+`"`)
	if idx < 0 {
		return ""
	}
	sub := body[idx:]
	if end := strings.Index(sub, `</form>`); end > 0 {
		sub = sub[:end]
	}
	re := regexp.MustCompile(`name="` + regexp.QuoteMeta(fieldName) + `"[^>]*value="([^"]*)"`)
	if m := re.FindStringSubmatch(sub); len(m) == 2 {
		return m[1]
	}
	return ""
}

func TestStudioCreateTabAndManagedActions(t *testing.T) {
	baseURL, client, paths, payloads := createTestServer(t)

	resp, err := client.Get(baseURL + "/studio?tab=create")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	body := string(raw)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /studio?tab=create status=%d", resp.StatusCode)
	}
	for _, want := range []string{
		`id="view-tab-create"`,
		`aria-selected="true"`,
		`id="create-mode"`,
		`data-create-section="coproducer"`,
		`id="create-prompt-form"`,
		`id="create-prompt-chips"`,
		`action="/__actions/create-prompt"`,
		`data-create-starter="midnight-lofi"`,
		`data-create-starter="acid-warehouse"`,
		`data-create-starter="dreamy-synthpop"`,
		`data-create-starter="warm-acoustic"`,
		`data-create-starter="funk-groove"`,
		`data-create-starter="cinematic-ambient"`,
		`data-create-starter="ukg"`,
		`data-create-starter="liquid-jungle"`,
		`data-create-starter="velvet-neosoul"`,
		`data-create-starter="midnight-trap"`,
		`UK Garage · 132 BPM · G minor`,
		`Jungle / DnB · 170 BPM · F minor`,
		`Neo-Soul / R&amp;B · 86 BPM · Eb minor`,
		`Trap / 808 · 142 BPM · C minor`,
		`Load UK garage`,
		`Load liquid jungle`,
		`Load neo-soul`,
		`Load midnight trap`,
		`action="/__actions/create-starter"`,
		`action="/__actions/create-progression"`,
		`action="/__actions/create-shape"`,
		`action="/__actions/create-polish"`,
		`Fix My Mix`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Create tab HTML missing %s", want)
		}
	}

	startersResp, err := client.Get(baseURL + "/api/create/starters")
	if err != nil {
		t.Fatal(err)
	}
	defer startersResp.Body.Close()
	if startersResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/create/starters status=%d", startersResp.StatusCode)
	}

	csrf := extractInputValue(body, "create-polish-form", "csrf_token")
	if csrf == "" {
		t.Fatal("missing csrf_token in create-polish-form")
	}

	submit := func(action string, values url.Values) {
		t.Helper()
		values.Set("csrf_token", csrf)
		values.Set("revision", "rev-1")
		values.Set("generation", "0")
		values.Set("source_revision", "src-1")
		values.Set("__gosx_return_to", "/studio?tab=create")
		res, err := client.PostForm(baseURL+"/__actions/"+action, values)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusSeeOther && res.StatusCode != http.StatusOK {
			msg, _ := io.ReadAll(res.Body)
			t.Fatalf("POST /__actions/%s status=%d body=%s", action, res.StatusCode, string(msg))
		}
	}

	submit("create-starter", url.Values{"id": {"midnight-lofi"}})
	submit("create-starter", url.Values{"id": {"ukg"}})
	submit("create-progression", url.Values{"source_revision": {"src-1"}, "pattern": {"chords_a"}, "preset": {"dreamy"}})
	submit("create-shape", url.Values{"track": {"bass"}, "direction": {"brighter"}, "strength": {"medium"}})
	submit("create-polish", url.Values{})
	submit("create-prompt", url.Values{"source_revision": {"src-1"}, "track": {"bass"}, "pattern": {"chords_a"}, "prompt": {"make bass brighter"}})
	submit("create-prompt", url.Values{"source_revision": {"src-1"}, "track": {"bass"}, "pattern": {"chords_a"}, "prompt": {"Load UK garage"}})

	wantPaths := []string{
		"/api/create/starter",
		"/api/create/starter",
		"/api/create/progression",
		"/api/create/shape",
		"/api/create/polish",
		"/api/create/prompt",
		"/api/create/prompt",
	}
	if len(*paths) != len(wantPaths) {
		t.Fatalf("backend paths = %v, want %v", *paths, wantPaths)
	}
	for i, want := range wantPaths {
		if (*paths)[i] != want {
			t.Fatalf("path[%d] = %s, want %s", i, (*paths)[i], want)
		}
	}
	if (*payloads)[1]["id"] != "ukg" {
		t.Fatalf("ukg starter payload mismatch: %+v", (*payloads)[1])
	}
	if (*payloads)[2]["source_revision"] != "src-1" {
		t.Fatalf("progression missing source_revision: %+v", (*payloads)[2])
	}
	if (*payloads)[3]["direction"] != "brighter" {
		t.Fatalf("shape missing direction: %+v", (*payloads)[3])
	}
	if (*payloads)[5]["prompt"] != "make bass brighter" || (*payloads)[5]["track"] != "bass" || (*payloads)[5]["pattern"] != "chords_a" {
		t.Fatalf("prompt payload mismatch: %+v", (*payloads)[5])
	}
	if (*payloads)[6]["prompt"] != "Load UK garage" {
		t.Fatalf("ukg prompt payload mismatch: %+v", (*payloads)[6])
	}
}
