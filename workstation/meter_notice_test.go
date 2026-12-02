package main

import (
	"html"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
)

func TestMeterNoticeClearsForSupportedMeters(t *testing.T) {
	for _, m := range []*project.Meter{
		nil,
		{Numerator: 4, Denominator: 4},
		{Numerator: 3, Denominator: 4},
		{Numerator: 6, Denominator: 8, Groups: []int{3, 3}},
		{Numerator: 5, Denominator: 4},
		{Numerator: 7, Denominator: 8, Groups: []int{2, 2, 3}},
	} {
		if msg, ok := meterNotice(m); ok || msg != "" {
			t.Fatalf("meterNotice(%+v) = (%q, %v), want empty/false", m, msg, ok)
		}
	}
}

func TestNonFourFourGesturesAreEnabledWithSongMeter(t *testing.T) {
	cases := []struct {
		name     string
		meter    string
		wantSnap []string
	}{
		{"4/4", "", []string{`value="3840"`, `value="960"`}},
		{"3/4", "meter 3/4\n", []string{`value="2880"`, `value="960"`}},
		{"6/8", "meter 6/8\n", []string{`value="2880"`, `value="1440"`, `value="480"`}},
		{"5/4", "meter 5/4\n", []string{`value="4800"`, `value="960"`}},
		{"7/8", "meter 7/8\n", []string{`value="3360"`, `value="480"`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := "cicada 2\n" + tc.meter + "track bass acid {}\npattern riff { c3 . c4 . }\narrange {\n  place verse bass riff { at = @1.1.1 length = 2bars }\n}\nautomate bass.cutoff {\n  @1.1.1 400Hz\n  @2.1.1 800Hz\n}\n"
			score, ds := notation.Parse([]byte(source))
			if score == nil {
				t.Fatal(ds)
			}
			p, ds := project.FromScore(score)
			if p == nil {
				t.Fatal(ds)
			}
			ctx := &server.Context{Request: httptest.NewRequest("GET", "http://localhost/studio", nil)}
			curve := gosx.RenderHTML((&studioApp{}).continuousAutomation(ctx, workspace{Project: p, Revision: "r", SourceRevision: "s"}, "csrf"))
			timeline := gosx.RenderHTML((&studioApp{}).placementTimeline(workspace{Project: p}, "", p.Arrange.Placements, "verse", nil, p.MeterMap().BarStart(2), nil, nil))
			if strings.Contains(curve, "data-automation-curve-off") || !strings.Contains(curve, "CicadaAutomationCurve") || regexp.MustCompile(`data-automation-new[^>]*disabled`).MatchString(curve) {
				t.Fatalf("automation curve disabled in %s:\n%s", tc.name, curve)
			}
			if !strings.Contains(html.UnescapeString(curve), `"meter":"`+tc.name+`"`) {
				t.Fatalf("automation curve props missing meter %s:\n%s", tc.name, curve)
			}
			if strings.Contains(timeline, "(off until") || strings.Contains(timeline, "data-placement-bar-moves-off") {
				t.Fatalf("timeline gestures disabled in %s:\n%s", tc.name, timeline)
			}
			for _, want := range tc.wantSnap {
				if !strings.Contains(timeline, want) {
					t.Fatalf("timeline %s missing snap option %s:\n%s", tc.name, want, timeline)
				}
			}
		})
	}
}

func TestMeterEnablesVocalLanesPunchAndLiveRecording(t *testing.T) {
	punch := gosx.RenderHTML(vocalPunchInput("recordStart", "@1.1.1", false))
	if strings.Contains(punch, "disabled") || strings.Contains(punch, `data-meter-unavailable="true"`) {
		t.Fatalf("punch input disabled: %s", punch)
	}
	p := &project.Project{
		Edition: 2,
		Meter:   &project.Meter{Numerator: 3, Denominator: 4},
		Tracks:  []project.Track{{ID: "keys", Kind: "acid"}},
		Arrange: &project.Arrangement{Placements: []project.Placement{{ID: "p1", Track: "keys", Content: "riff", AtTick: 0, LengthTicks: 2880}}},
	}
	if overdubPlacement(p, "p1") == nil {
		t.Fatal("overdubPlacement returned nil in 3/4")
	}
	ctx := &server.Context{Request: httptest.NewRequest("GET", "http://localhost/studio", nil)}
	v := workspace{Project: p, Revision: "r"}
	button := func(_, label string, disabled bool) gosx.Node {
		return gosx.El("button", gosx.Attrs(gosx.Attr("disabled", disabled)), gosx.Text(label))
	}
	lanes := gosx.RenderHTML((&studioApp{}).vocalLanes(ctx, v, "csrf", "vox", nil, nil, vocalLanesProps{End: 2880, Meter: "3/4"}, false, button))
	if strings.Contains(lanes, "<fieldset disabled") || !strings.Contains(lanes, "CicadaVocalLanes") || !strings.Contains(html.UnescapeString(lanes), `"meter":"3/4"`) {
		t.Fatalf("vocal lanes not enabled in 3/4: %s", lanes)
	}
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer service.Close()
	backend, err := newBackend(service.URL)
	if err != nil {
		t.Fatal(err)
	}
	live := gosx.RenderHTML((&studioApp{backend: backend}).live(ctx, v, "csrf"))
	if strings.Contains(live, `data-record-unavailable="true"`) || !strings.Contains(live, `data-record-unavailable="false"`) {
		t.Fatalf("live recording not enabled in 3/4: %s", live)
	}
}

func TestPlacementTimelineRealTickLength(t *testing.T) {
	score, ds := notation.Parse([]byte("cicada 2\nmeter 3/4\ntrack bass acid {}\npattern riff { c3 . c4 . }\narrange {\n  place verse bass riff { at = @1.1.1 length = 5bars }\n}\n"))
	if score == nil {
		t.Fatal(ds)
	}
	p, ds := project.FromScore(score)
	if p == nil {
		t.Fatal(ds)
	}
	html := gosx.RenderHTML((&studioApp{}).placementTimeline(workspace{Project: p}, "", p.Arrange.Placements, "verse", nil, 5*2880, nil, nil))
	if !strings.Contains(html, `data-placement-ticks="14400"`) {
		t.Fatalf("missing real span: %s", html)
	}
}
