package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
)

func TestWarpEditorRevisions(t *testing.T) {
	calls := 0
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/api/clip/transients" || r.URL.Query().Get("clip") != "pulse" || r.URL.Query().Get("overview") != "1" || r.URL.Query().Get("placement") != "take" {
			t.Error(r.URL)
		}
		group := `"aligned":["bleed"],"linkable":["room"]`
		if calls == 2 {
			group = `"members":["room","pulse"]`
		}
		w.Write([]byte(`{"schema":"cicada.clip_overview.v1","revision":"a","source_revision":"b","rate_hz":48000,"attack_frames":[10500],"map":"10500:12000,48000:60000","envelope":"451",` + group + "}"))
	}))
	defer backend.Close()
	b, err := newBackend(backend.URL)
	if err != nil {
		t.Fatal(err)
	}
	s := &studioApp{backend: b}
	v := workspace{Project: &project.Project{TempoMilli: 120000, Arrange: &project.Arrangement{Placements: []project.Placement{{ID: "take", Content: "pulse", LengthTicks: 3840}}}}, Revision: "a", SourceRevision: "b", Generation: "1"}
	clip := project.Clip{Name: "pulse", StartFrame: 1000, EndFrame: 49000, Warp: "10500:12000,48000:60000"}
	ctx := &server.Context{Request: httptest.NewRequest("GET", "/studio?placement=take&warp=pulse", nil)}
	render := func(id string) string { return gosx.RenderHTML(s.clipWarpEditor(ctx, v, "csrf", clip, id)) }
	if !strings.Contains(render("another"), "Edit warp") || calls != 0 {
		t.Fatal("analyzed collapsed clip")
	}
	html := render("take")
	for _, want := range []string{`data-warp-pin="10500"`, `left:20.000000%`, "Reset warp", `value="10500:12000,48000:60000"`, `value="bleed"`, `value="room"`, `name="warpPlacement"`, `data-warp-peer`} {
		if !strings.Contains(html, want) {
			t.Fatalf("missing %q in %s", want, html)
		}
	}
	html = render("take")
	if strings.Contains(html, "warpPlacement") || strings.Contains(html, "data-warp-peer") {
		t.Fatal("cannot split a member out of a group by editing a placement")
	}
	for _, want := range []string{"Guide · room", "Solo · pulse", "Unlink", "Save group", "Reset group"} {
		if !strings.Contains(html, want) {
			t.Fatalf("missing %q", want)
		}
	}
	v.SourceRevision = "stale"
	if !strings.Contains(render("take"), "Refresh Studio") {
		t.Fatal("stale analysis accepted")
	}
	v.Project.Clips = []project.Clip{clip}
	env, ok := newTimelineAudio(v.Project).envelope(project.Placement{Content: clip.Name})
	if !ok || env.RegionFrames != 60000 || env.StartFrame != 1000 || env.EndFrame != 49000 {
		t.Fatalf("warp envelope %+v", env)
	}
}

func TestWarpAction(t *testing.T) {
	address, client, edits := testApp(t)
	csrf := tokenFromPage(t, getPage(t, client, address+"/?panel=code"))
	form := url.Values{"csrf_token": {csrf}, "revision": {"current"}, "generation": {"0"}, "action": {"warp-clip"}, "pattern": {"pulse"}, "warpMap": {" 48000:60000 "}, "__gosx_return_to": {"/?panel=takes&clip=pulse"}}
	response := post(t, client, address+"/__actions/clip", form, false, address)
	if response.StatusCode != 303 || len(*edits) != 1 || (*edits)[0]["warpMap"] != "48000:60000" || (*edits)[0]["pattern"] != "pulse" {
		t.Fatal(response.StatusCode, *edits)
	}
	form.Set("warpPlacement", "take")
	form.Set("warpReset", "1")
	if post(t, client, address+"/__actions/clip", form, false, address).StatusCode != 303 || len(*edits) != 2 || (*edits)[1]["warpMap"] != "off" || (*edits)[1]["warpPlacement"] != "take" {
		t.Fatal("placement reset", *edits)
	}
	form.Del("warpReset")
	form.Set("warpLink", "room,far")
	if post(t, client, address+"/__actions/clip", form, false, address).StatusCode != 303 || len(*edits) != 3 || fmt.Sprint((*edits)[2]["warpLink"]) != "[room far]" {
		t.Fatal("group", *edits)
	}
	form.Del("warpPlacement")
	form.Set("warpUnlink", "1")
	if post(t, client, address+"/__actions/clip", form, false, address).StatusCode != 303 || len(*edits) != 4 || (*edits)[3]["warpMap"] != "unlink" || (*edits)[3]["warpLink"] != nil {
		t.Fatal("unlink", *edits)
	}
	form.Set("revision", "old")
	if post(t, client, address+"/__actions/clip", form, true, address).StatusCode != 409 {
		t.Fatal("stale warp accepted")
	}
}
