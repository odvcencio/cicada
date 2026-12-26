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

	"m31labs.dev/cicada/project"
)

func TestSplitPlacementUsesShownTargetAndSourceReceipt(t *testing.T) {
	placement := project.Placement{ID: "verse", Track: "bass", Content: "pulse", AtTick: 0, LengthTicks: 7680}
	score := &project.Project{Edition: 2, Tracks: []project.Track{{ID: "bass", Kind: "acid"}}, Patterns: []project.Pattern{{ID: "pulse", Kind: "acid", Steps: 16}}, Arrange: &project.Arrangement{Placements: []project.Placement{placement}}}
	var calls int
	var intent map[string]any
	var receipt string
	audio := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/workspace":
			_ = json.NewEncoder(w).Encode(workspace{Revision: "current", SourceRevision: "all-sources", Valid: true, Project: score})
		case "/api/intents":
			calls++
			receipt = r.Header.Get("X-Cicada-Source-Revision")
			_ = json.NewDecoder(r.Body).Decode(&intent)
			_ = json.NewEncoder(w).Encode(map[string]any{"revision": "next", "request_id": intent["request_id"], "outcome": "committed"})
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer audio.Close()
	backend, err := newBackend(audio.URL)
	if err != nil {
		t.Fatal(err)
	}
	h, err := newApp(backend)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(h)
	defer server.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	page := getPage(t, client, server.URL+"/?panel=session&placement=verse")
	if !strings.Contains(page, `aria-label="Split position"`) || !strings.Contains(page, `value="3840"`) {
		t.Fatal("eligible split control missing")
	}
	if !strings.Contains(page, "Choose a position") || !strings.Contains(page, "required") {
		t.Fatal("required split placeholder missing")
	}
	form := url.Values{"csrf_token": {tokenFromPage(t, page)}, "revision": {"current"}, "source_revision": {"all-sources"}, "target_key": {placementTargetKey(placement)}, "name": {"verse"}, "at_tick": {"3840"}}
	form.Del("at_tick")
	response := post(t, client, server.URL+"/__actions/split-placement", form, true, server.URL)
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != 422 || calls != 0 || !strings.Contains(string(body), "Choose a split position") {
		t.Fatalf("missing position: status=%d body=%s", response.StatusCode, body)
	}
	form.Set("at_tick", "")
	response = post(t, client, server.URL+"/__actions/split-placement", form, true, server.URL)
	if response.StatusCode != 422 || calls != 0 {
		t.Fatalf("empty position: status=%d", response.StatusCode)
	}
	form.Set("at_tick", "3840")
	response = post(t, client, server.URL+"/__actions/split-placement", form, true, server.URL)
	if response.StatusCode >= 400 || calls != 1 || receipt != "all-sources" {
		t.Fatalf("split: status=%d calls=%d receipt=%q", response.StatusCode, calls, receipt)
	}
	raw := intent["intents"].([]any)[0].(map[string]any)
	if intent["version"] != float64(1) || intent["revision"] != "current" || raw["kind"] != "splitclip" || raw["entity"] != "placement:verse" || raw["attick"] != float64(3840) {
		t.Fatalf("intent=%+v", intent)
	}
	score.Arrange.Placements[0].Content = "other"
	response = post(t, client, server.URL+"/__actions/split-placement", form, true, server.URL)
	if response.StatusCode != 409 || calls != 1 {
		t.Fatalf("replaced target status=%d calls=%d", response.StatusCode, calls)
	}
	form.Del("source_revision")
	response = post(t, client, server.URL+"/__actions/split-placement", form, true, server.URL)
	if response.StatusCode != 409 || calls != 1 {
		t.Fatalf("missing receipt status=%d calls=%d", response.StatusCode, calls)
	}
	form.Set("source_revision", "older-sources")
	response = post(t, client, server.URL+"/__actions/split-placement", form, true, server.URL)
	if response.StatusCode != 409 || calls != 1 {
		t.Fatalf("stale receipt status=%d calls=%d", response.StatusCode, calls)
	}
	form.Set("source_revision", "all-sources")
	score.Arrange.Placements[0] = placement
	form.Set("at_tick", "100")
	response = post(t, client, server.URL+"/__actions/split-placement", form, true, server.URL)
	if response.StatusCode != 422 || calls != 1 {
		t.Fatalf("off-boundary status=%d calls=%d", response.StatusCode, calls)
	}
	score.Patterns[0] = project.Pattern{ID: "pulse", Steps: 16, StepTicks: 160}
	form.Set("at_tick", "2561")
	response = post(t, client, server.URL+"/__actions/split-placement", form, true, server.URL)
	if response.StatusCode != 422 || calls != 1 {
		t.Fatalf("off-grid boundary status=%d calls=%d", response.StatusCode, calls)
	}
	score.Patterns[0] = project.Pattern{ID: "pulse", Kind: "acid", Steps: 16}
	form.Set("at_tick", "3840")
	score.Tracks[0].Kind = "audio"
	score.Clips = []project.Clip{{Name: "pulse"}}
	form.Set("at_tick", "100")
	response = post(t, client, server.URL+"/__actions/split-placement", form, true, server.URL)
	if response.StatusCode >= 400 || calls != 2 {
		t.Fatalf("valid arbitrary audio tick status=%d calls=%d", response.StatusCode, calls)
	}
	form.Set("at_tick", "0")
	response = post(t, client, server.URL+"/__actions/split-placement", form, true, server.URL)
	if response.StatusCode != 422 || calls != 2 {
		t.Fatalf("audio placement boundary status=%d calls=%d", response.StatusCode, calls)
	}
	form.Set("at_tick", "7680")
	response = post(t, client, server.URL+"/__actions/split-placement", form, true, server.URL)
	if response.StatusCode != 422 || calls != 2 {
		t.Fatalf("audio placement end status=%d calls=%d", response.StatusCode, calls)
	}
	form.Set("at_tick", "100")
	form.Set("target_key", placementTargetKey(placement))
	form.Set("revision", "stale-revision")
	response = post(t, client, server.URL+"/__actions/split-placement", form, true, server.URL)
	if response.StatusCode != 409 || calls != 2 {
		t.Fatalf("stale revision status=%d calls=%d", response.StatusCode, calls)
	}
	form.Set("revision", "current")
	form.Set("at_tick", "100.5")
	response = post(t, client, server.URL+"/__actions/split-placement", form, true, server.URL)
	if response.StatusCode != 422 || calls != 2 {
		t.Fatalf("fractional audio tick status=%d calls=%d", response.StatusCode, calls)
	}
	score.Clips = nil
	form.Set("at_tick", "100")
	response = post(t, client, server.URL+"/__actions/split-placement", form, true, server.URL)
	if response.StatusCode != 422 || calls != 2 {
		t.Fatalf("missing audio clip status=%d calls=%d", response.StatusCode, calls)
	}
	score.Tracks[0].Kind = "acid"
	score.Patterns[0] = project.Pattern{ID: "pulse", Kind: "acid", Steps: 16, StepTicks: 160}
	form.Set("at_tick", "2560")
	response = post(t, client, server.URL+"/__actions/split-placement", form, true, server.URL)
	if response.StatusCode >= 400 || calls != 3 {
		t.Fatalf("exact off-grid pattern boundary status=%d calls=%d", response.StatusCode, calls)
	}
	score.Patterns[0] = project.Pattern{ID: "pulse", Kind: "acid", Performance: &project.Performance{LengthTicks: 960}}
	form.Set("at_tick", "960")
	response = post(t, client, server.URL+"/__actions/split-placement", form, true, server.URL)
	if response.StatusCode >= 400 || calls != 4 {
		t.Fatalf("performed pattern boundary status=%d calls=%d", response.StatusCode, calls)
	}
	form.Set("attack_ticks", "960,1920")
	response = post(t, client, server.URL+"/__actions/split-placement", form, true, server.URL)
	if response.StatusCode != 422 || calls != 4 {
		t.Fatalf("accepted audio batch on a pattern: %d calls=%d", response.StatusCode, calls)
	}
	score.Tracks[0].Kind = "audio"
	score.Clips = []project.Clip{{Name: "pulse"}}
	for _, bad := range []string{"", "960", "0,100", "100,100", "960,100", "100,7680", "1,,2", "1.5,2", strings.Repeat("1,", 256) + "2"} {
		form.Set("attack_ticks", bad)
		response = post(t, client, server.URL+"/__actions/split-placement", form, true, server.URL)
		if response.StatusCode != 422 || calls != 4 {
			t.Fatalf("invalid split list %q: %d calls=%d", bad, response.StatusCode, calls)
		}
	}
	form.Set("attack_ticks", "100,505,6900")
	form.Set("linked", "1")
	form.Set("revision", "stale")
	response = post(t, client, server.URL+"/__actions/split-placement", form, true, server.URL)
	if response.StatusCode != 409 || calls != 4 {
		t.Fatal("accepted a stale batch")
	}
	form.Set("revision", "current")
	response = post(t, client, server.URL+"/__actions/split-placement", form, true, server.URL)
	if response.StatusCode >= 400 || calls != 5 || receipt != "all-sources" {
		t.Fatalf("batch: %d calls=%d", response.StatusCode, calls)
	}
	items := intent["intents"].([]any)
	if len(items) != 3 {
		t.Fatal(intent)
	}
	for i, at := range []float64{6900, 505, 100} {
		entry := items[i].(map[string]any)
		if entry["linked"] != true || entry["entity"] != "placement:verse" || entry["attick"] != at || entry["kind"] != "splitclip" {
			t.Fatal(items)
		}
	}
}

func TestSplitControlOffersAudioAndPerformedPatterns(t *testing.T) {
	p := project.Placement{ID: "one", Track: "bass", Content: "p", LengthTicks: 3840}
	projectFor := func(pattern project.Pattern) *project.Project {
		return &project.Project{Edition: 2, Tracks: []project.Track{{ID: "bass", Kind: "acid"}}, Patterns: []project.Pattern{pattern}, Arrange: &project.Arrangement{Placements: []project.Placement{p}}}
	}
	for _, pattern := range []project.Pattern{{ID: "p", Steps: 16}, {ID: "p", Performance: &project.Performance{LengthTicks: 960}}, {ID: "other", Steps: 4}} {
		address, client, _ := testAppWorkspace(t, &workspace{Revision: "current", SourceRevision: "sources", Valid: true, Project: projectFor(pattern)})
		if page := getPage(t, client, address+"/?panel=session"); strings.Contains(page, `/__actions/split-placement`) {
			if pattern.Performance == nil {
				t.Fatalf("unexpected split for %+v", pattern)
			}
		} else if pattern.Performance != nil {
			t.Fatal("performed pattern boundary missing")
		}
	}
	audio := projectFor(project.Pattern{ID: "p", Steps: 4})
	audio.Tracks[0].Kind = "audio"
	audio.Clips = []project.Clip{{Name: "p"}}
	address, client, _ := testAppWorkspace(t, &workspace{Revision: "current", SourceRevision: "sources", Valid: true, Project: audio})
	page := getPage(t, client, address+"/?panel=session")
	for _, want := range []string{"action=\"/__actions/split-placement\"", "name=\"at_tick\"", "value=\"1920\"", "whole tick strictly inside this audio placement", "within one source frame"} {
		if !strings.Contains(page, want) {
			t.Errorf("audio split control missing %q", want)
		}
	}
}

func TestSplitPickerBoundsAndGridPositions(t *testing.T) {
	p := &project.Project{Edition: 2,
		Tracks:   []project.Track{{ID: "bass", Kind: "acid"}},
		Patterns: []project.Pattern{{ID: "p", Steps: 1, StepTicks: 160}},
		Arrange:  &project.Arrangement{Placements: []project.Placement{{ID: "one", Track: "bass", Content: "p", LengthTicks: 160 * 390}}},
	}
	address, client, _ := testAppWorkspace(t, &workspace{Revision: "current", SourceRevision: "sources", Valid: true, Project: p})
	page := getPage(t, client, address+"/?panel=session")
	start := strings.Index(page, `name="at_tick"`)
	if start < 0 {
		t.Fatal("missing split picker")
	}
	end := strings.Index(page[start:], "</select>")
	if end < 0 {
		t.Fatal("unclosed split picker")
	}
	picker := page[start : start+end]
	// One disabled placeholder, then one option per pattern boundary.
	if got := strings.Count(picker, "<option "); got != 129 {
		t.Fatalf("got %d options, want the placeholder and 128 boundaries", got)
	}
	for _, want := range []string{`value="160">@1.1.1 + 160 ticks`, `value="320">@1.1.2 + 80 ticks`, `value="20480"`} {
		if !strings.Contains(picker, want) {
			t.Errorf("missing exact boundary %s", want)
		}
	}
	if !strings.Contains(page, "Showing the first 128 boundaries.") {
		t.Fatal("missing bounded-list explanation")
	}
	p.Arrange.Placements[0].LengthTicks = 160
	address, client, _ = testAppWorkspace(t, &workspace{Revision: "current", SourceRevision: "sources", Valid: true, Project: p})
	if page := getPage(t, client, address+"/?panel=session"); strings.Contains(page, `/__actions/split-placement`) {
		t.Fatal("picker offered with no internal pattern boundary")
	}
}
