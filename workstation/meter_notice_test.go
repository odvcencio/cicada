package main

import (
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

func TestMeterNoticeNamesTheSongMeter(t *testing.T) {
	if _, ok := meterNotice(nil); ok {
		t.Fatal("a song without a meter got a notice")
	}
	if _, ok := meterNotice(&project.Meter{Numerator: 4, Denominator: 4}); ok {
		t.Fatal("a 4/4 song got a notice")
	}
	message, ok := meterNotice(&project.Meter{Numerator: 6, Denominator: 8, Groups: []int{3, 3}})
	if !ok || !strings.Contains(message, "in 6/8") || !strings.Contains(message, "in 4/4") {
		t.Fatalf("notice: %q", message)
	}
}

// In a song whose meter is not 4/4, the Studio gestures that would store music
// somewhere other than where the user put it are off, each with its reason
// (#358 review): the curve editor's drawing, dragging and recording (it places
// points on a 4/4 grid), a Bar snap the browser's 4/4 grid would treat as a
// sixteenth, and Shift+Arrow, which moves by a 4/4 bar. A 4/4 song keeps them.
func TestGesturesThatMoveMusicAreOffInAnotherMeter(t *testing.T) {
	for _, c := range []struct {
		meter string
		off   bool
	}{{"", false}, {"meter 3/4\n", true}} {
		source := "cicada 2\n" + c.meter + "track bass acid {}\npattern riff { c3 . c4 . }\narrange {\n  place verse bass riff { at = @1.1.1 length = 2bars }\n}\nautomate bass.cutoff {\n  @1.1.1 400Hz\n  @2.1.1 800Hz\n}\n"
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
		curveOff := strings.Contains(curve, "data-automation-curve-off") && strings.Contains(curve, "Drawing, dragging and recording points are off in this 3/4 song") && !strings.Contains(curve, "CicadaAutomationCurve") && regexp.MustCompile(`data-automation-new[^>]*disabled`).MatchString(curve)
		barOff := strings.Contains(timeline, "Bar (off until Studio draws 3/4)") && !strings.Contains(timeline, "Beat (off")
		shiftOff := strings.Contains(timeline, "data-placement-bar-moves-off") && strings.Contains(timeline, "Shift+Arrow moves by a 4/4 bar, so it is off in this 3/4 song")
		if c.off != curveOff || c.off != barOff || c.off != shiftOff {
			t.Fatalf("meter %q: curve editing off %v, Bar snap off %v, Shift+Arrow off %v; want %v", c.meter, curveOff, barOff, shiftOff, c.off)
		}
		if !c.off && (!strings.Contains(curve, "CicadaAutomationCurve") || strings.Contains(timeline, "(off until")) {
			t.Fatal("a 4/4 song lost a gesture")
		}
	}
}

func TestMeterDisablesVocalLanesAndLiveRecording(t *testing.T) {
	punch := gosx.RenderHTML(vocalPunchInput("recordStart", "@1.1.1", true))
	if !strings.Contains(punch, "disabled") || !strings.Contains(punch, `data-meter-unavailable="true"`) {
		t.Fatalf("punch input: %s", punch)
	}
	p := &project.Project{Meter: &project.Meter{Numerator: 3, Denominator: 4}}
	ctx := &server.Context{Request: httptest.NewRequest("GET", "http://localhost/studio", nil)}
	v := workspace{Project: p, Revision: "r"}
	button := func(_, label string, disabled bool) gosx.Node {
		return gosx.El("button", gosx.Attrs(gosx.Attr("disabled", disabled)), gosx.Text(label))
	}
	lanes := gosx.RenderHTML((&studioApp{}).vocalLanes(ctx, v, "csrf", "vox", nil, nil, vocalLanesProps{End: 2880}, false, button))
	if !strings.Contains(lanes, "<fieldset disabled") || !strings.Contains(lanes, "Vocal region gestures") || strings.Contains(lanes, "CicadaVocalLanes") {
		t.Fatalf("vocal lanes: %s", lanes)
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
	if !strings.Contains(live, `data-record-unavailable="true"`) || !strings.Contains(live, "live note recording are off") {
		t.Fatalf("live recording: %s", live)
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
	html := gosx.RenderHTML((&studioApp{}).placementTimeline(workspace{Project: p}, "", p.Arrange.Placements, "", nil, 5*2880, nil, nil))
	if !strings.Contains(html, `data-placement-ticks="14400"`) {
		t.Fatalf("missing real span: %s", html)
	}
}
