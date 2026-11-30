package main

import (
	"encoding/json"
	"html"
	"io"
	"m31labs.dev/cicada/kernel/seq"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
)

func TestSceneClipsOpenTheirTrackAndOnlyDirectScene(t *testing.T) {
	source := []byte("cicada 2\ntrack keys piano {}\ntrack upper piano {}\npattern shared notes { c4 . e4 . }\nscene main { keys=shared upper=shared }\nscene carry { keys=keep upper=keep }\nsong { main carry }\n")
	score, diagnostics := notation.Parse(source)
	p, more := project.FromScore(score)
	if p == nil || len(diagnostics) != 0 || len(more) != 0 {
		t.Fatalf("fixture: %v %v", diagnostics, more)
	}
	address, client, _ := testAppWorkspace(t, &workspace{Source: string(source), Revision: "current", SourceRevision: "sources", Valid: true, Project: p})
	for _, pageURL := range []string{"/?panel=session", "/studio?tab=arrange&dock=device&region=center"} {
		page := getPage(t, client, address+pageURL)
		for _, tc := range []struct{ title, track, scene string }{
			{"main / keys", "keys", "main"}, {"main / upper", "upper", "main"},
			{"carry / keys", "keys", ""}, {"carry / upper", "upper", ""},
		} {
			match := regexp.MustCompile(`<a[^>]*title="` + regexp.QuoteMeta(tc.title) + `"[^>]*>`).FindString(page)
			href := regexp.MustCompile(`href="([^"]+)"`).FindStringSubmatch(match)
			if len(href) != 2 || !strings.Contains(match, "data-scene-pattern-open") {
				t.Fatalf("%s: no opening link for %s: %q", pageURL, tc.title, match)
			}
			u, err := url.Parse(html.UnescapeString(href[1]))
			if err != nil || u.Query().Get("pattern") != "shared" || u.Query().Get("track") != tc.track || u.Query().Get("scene") != tc.scene || u.Query().Get("dock") != "clip" || u.Query().Get("region") != "detail" {
				t.Fatalf("%s: wrong context for %s: %q (%v)", pageURL, tc.title, href[1], err)
			}
		}
	}
}

func TestNamedPlacementSessionShowsActualArrangement(t *testing.T) {
	source, err := os.ReadFile("../examples/songs/tidal-glass.cicada")
	if err != nil {
		t.Fatal(err)
	}
	score, ds := notation.Parse(source)
	if len(ds) != 0 {
		t.Fatal(ds)
	}
	p, ds := project.FromScore(score)
	if p == nil || len(ds) != 0 {
		t.Fatal(ds)
	}
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/workspace" {
			_ = json.NewEncoder(w).Encode(workspace{Source: string(source), Filename: "tidal-glass.cicada", Revision: "current", SourceRevision: "all-project-sources", Valid: true, Project: p})
		} else {
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	t.Cleanup(service.Close)
	b, err := newBackend(service.URL)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := newApp(b)
	if err != nil {
		t.Fatal(err)
	}
	app := httptest.NewServer(handler)
	t.Cleanup(app.Close)
	page := getPage(t, app.Client(), app.URL+"/?panel=session")
	assertArrangementViewTools(t, page, true)
	// The corner above the track rail is an element in the rail cell's text
	// column; bare text there is laid out one letter to a line (issue 400).
	if !regexp.MustCompile(`<span class="placement-track(?: [^"]*)?"><small>Tracks</small></span>`).MatchString(page) {
		t.Error("the placement rail's corner label is missing or is bare text")
	}
	for _, want := range []string{`name="source_revision" value="all-project-sources"`, `name="gosx-page-cache" content="no-store"`, `aria-label="Named placement timeline"`, `aria-label="Placement editor"`, "24 bars", "1:12 at 80.0 BPM", "9 placements", `data-placement-id="far-in"`, "@5.2.1", "@9.2.1", "shore @1.1.1", "open-water @9.1.1", `data-placement-block="far-in"`, `data-placement-inspector="far-in"`, `aria-label="Resize placement far-in"`, "Update placement", "Duplicate placement", "Add placement", "Edit markers", "Project settings"} {
		if !strings.Contains(page, want) {
			t.Errorf("placement session missing %q", want)
		}
	}
	for _, unwanted := range []string{"0 bars", "Add to arrangement", "Replace scene", "Duplicate block", "Scene launch matrix", "Edit placements and markers in Score"} {
		if strings.Contains(page, unwanted) {
			t.Errorf("placement session offers song control %q", unwanted)
		}
	}
	for _, want := range []string{"Session listening", "Loop section", "Loop an exact range", "Play full song", "Stop listening", "Audition solo", "Audition in song", "Loop solo", "Loop in song", `name="placement" value="far-in"`, `data-gosx-live-bind="listeningStatus"`} {
		if !strings.Contains(page, want) {
			t.Errorf("placement listening missing %q", want)
		}
	}
	if strings.Index(page, `data-placement-id="pad-in"`) > strings.Index(page, `data-placement-id="far-in"`) {
		t.Error("placements are not in chronological order")
	}
	if !strings.Contains(page, `href="/?panel=patterns&amp;pattern=ripple`) {
		t.Error("pattern content is not linked to its editor")
	}
}

func TestPlacementPositionRetainsExactTicks(t *testing.T) {
	if got := placementPosition(seq.MeterMap{}, 480); got != "@1.1.3" {
		t.Fatalf("sixteenth position: %s", got)
	}
	if got := placementPosition(seq.MeterMap{}, 320); got != "320 ticks" {
		t.Fatalf("triplet position was rounded: %s", got)
	}
}

func TestNamedPlacementTempoStepsShowTheirTiming(t *testing.T) {
	source, err := os.ReadFile("../examples/arrangement-tempo.cicada")
	if err != nil {
		t.Fatal(err)
	}
	score, ds := notation.Parse(source)
	p, more := project.FromScore(score)
	if p == nil || len(ds) > 0 || len(more) > 0 {
		t.Fatal(ds, more)
	}
	page := gosx.RenderHTML((&studioApp{}).placementArrangement(nil, workspace{Project: p, Revision: "current", SourceRevision: "sources"}, "csrf", ""))
	for _, want := range []string{`data-arrangement-tempos`, `id="arrangement-tempos"`, `data-gosx-collapsible="$tempoStepsOpen"`, `data-gosx-key="tempo-step-@3.1.1"`, `name="oldat" value="@3.1.1"`, "Save tempo step", "Remove step", "Add tempo step", "Tempo steps · 3", "@3.1.1 · 96 BPM", "@5.1.1 · 137.333 BPM", "tempo changes", "0:12 at 120.0 BPM"} {
		if !strings.Contains(page, want) {
			t.Fatal("tempo display missing", want)
		}
	}
}

func TestPlacementTimelineShowsOverlappingAudioOnSeparateRows(t *testing.T) {
	placements := []project.Placement{
		{ID: "first", Track: "voice", Content: "take-a", AtTick: 0, LengthTicks: 3840},
		{ID: "second", Track: "voice", Content: "take-b", AtTick: 320, LengthTicks: 3840},
	}
	p := &project.Project{Tracks: []project.Track{{ID: "voice", Kind: "audio"}}, Arrange: &project.Arrangement{Placements: placements}}
	page := gosx.RenderHTML((&studioApp{}).placementTimeline(workspace{Project: p}, "", placements, "second", nil, 4160, nil, nil))
	for _, want := range []string{`data-placement-block="first"`, `data-placement-block="second"`, `data-placement-at="320"`, `top:8px`, `top:76px`, `height:144px`} {
		if !strings.Contains(page, want) {
			t.Fatalf("overlapping audio timeline missing %s: %s", want, page)
		}
	}
}

func assertArrangementViewTools(t *testing.T, page string, placement bool) {
	t.Helper()
	class := "arrange-view-tools"
	if placement {
		class = "placement-navigation"
	}
	start := strings.Index(page, `class="`+class+`"`)
	if start < 0 {
		t.Fatal("missing view strip", class)
	}
	strip := page[start:]
	end := strings.Index(strip, "</div>")
	if end < 0 {
		t.Fatal("unterminated view strip")
	}
	strip = strip[:end]
	for _, want := range []string{"Timeline zoom", "Fit song", "Follow song", `value="select">Select`, `value="draw"`, `aria-label="Pattern to draw"`} {
		if !strings.Contains(strip, want) {
			t.Errorf("strip missing %s", want)
		}
	}
	// The engine writes the paused state into this label; without the hook it has nowhere to write.
	if !strings.Contains(strip, `<span data-follow-label>Follow song</span>`) {
		t.Errorf("the Follow label lacks its hook: %s", strip)
	}
	for _, tag := range regexp.MustCompile(`<(?:input|select|button)\b[^>]*>`).FindAllString(strip, -1) {
		if !strings.Contains(tag, "data-studio-view-control") {
			t.Errorf("unmarked control: %s", tag)
		}
	}
	for _, want := range []string{"Snap step", "Copy drag", "Show selected"} {
		if strings.Contains(strip, want) != placement {
			t.Errorf("unexpected %s in %s", want, class)
		}
	}
	if !placement && !strings.Contains(strip, "Snap: whole bars") {
		t.Error("missing scene snap label")
	}
}

func TestSectionRulerGroupsCoincidentMarkersAndLabelsSongEnd(t *testing.T) {
	p := &project.Project{Arrange: &project.Arrangement{Markers: []project.Marker{
		{ID: "alias", AtTick: 0}, {ID: "intro", AtTick: 0}, {ID: "after-end", AtTick: 7680},
	}}}
	html := gosx.RenderHTML((&studioApp{}).placementMarkerLane(workspace{Project: p, Revision: "r1"}, "csrf", "intro-1", p.Arrange.Sections(3840), 11520))
	if strings.Count(html, `class="placement-marker-group"`) != 2 || strings.Count(html, `data-loop-section=`) != 2 || strings.Contains(html, `data-loop-section="after-end"`) {
		t.Fatalf("unexpected section targets: %s", html)
	}
	for _, want := range []string{`Loop alias from @1.1.1 to @2.1.1`, `Loop intro from @1.1.1 to @2.1.1`, `width:33.333333%`, `title="after-end @3.1.1"`, `value="r1"`} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestSessionPointsPlacementOnlyScoresToArrange(t *testing.T) {
	p := &project.Project{Tracks: []project.Track{{ID: "keys"}}, Arrange: &project.Arrangement{Placements: []project.Placement{{ID: "intro"}}}}
	render := func(shell bool) string {
		return gosx.RenderHTML((&studioApp{}).liveLaunch(workspace{Project: p}, "csrf", shell))
	}
	if got := render(false); !strings.Contains(got, `colspan="2"`) || !strings.Contains(got, `href="/?panel=session">Open arrangement</a>`) {
		t.Fatal("missing route from empty scene matrix to the placement lanes")
	}
	if !strings.Contains(render(true), `data-gosx-command="view.arrange"`) {
		t.Fatal("shell must switch the mounted view")
	}
	p.Scenes = []project.Scene{{ID: "head"}}
	if strings.Contains(render(true), "Open arrangement") {
		t.Fatal("a populated launch matrix showed the empty state")
	}
}
