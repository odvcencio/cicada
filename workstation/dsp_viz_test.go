package main

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"m31labs.dev/cicada/host/liveplay"
	"m31labs.dev/cicada/kernel/fx/pro"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/workstation/control"
	"m31labs.dev/gosx"
)

func TestDeviceDockEQAndDynamicsCurves(t *testing.T) {
	source := `cicada 2
tempo 120
track bass acid {
  insert = eq1 -> cmp1
}
fx eq1 eq {
  type = low_shelf
  frequency = 120Hz
  gain = 6dB
  q = 0.8
  band2_type = peak
  band2_frequency = 1200Hz
  band2_gain = -4dB
  band2_q = 2
  band3_type = highpass
  band3_frequency = 45Hz
  band3_q = 0.707
  band4_type = high_shelf
  band4_frequency = 6000Hz
  band4_gain = 3dB
}
fx cmp1 comp {
  threshold = -18dB
  ratio = 4
  knee = 6dB
}
fx lim1 limiter {
  ceiling = -1.5dBTP
}
master { insert = lim1 }
pattern p1 { c3 . e3 . }
scene main { bass = p1 }
song { main }
`
	score, ds := notation.Parse([]byte(source))
	if len(ds) != 0 {
		t.Fatal(ds)
	}
	p, ds := project.FromScore(score)
	if len(ds) != 0 {
		t.Fatal(ds)
	}

	app := &studioApp{}
	v := workspace{Project: p}

	eqSVG := gosx.RenderHTML(app.deviceEffectVisual(v, mixerReturn{Name: "eq1", Kind: "eq"}))
	for _, want := range []string{`<canvas class="dsp-eq-spectrum"`, `data-eq-spectrum=""`, `<svg class="dsp-eq-curve"`, `data-dsp-viz="eq"`, `20 Hz`, `20k`, `+24`, `-24`, `data-eq-band="1"`, `data-eq-band="2"`, `data-eq-band="3"`, `data-eq-band="4"`} {
		if !strings.Contains(eqSVG, want) {
			t.Fatalf("EQ SVG missing %q:\n%s", want, eqSVG)
		}
	}

	// Exact biquad magnitude check: Band 2 at 1200Hz should produce negative dB cut cleanly.
	bands := eqBandsForVisual(p, mixerReturn{Name: "eq1", Kind: "eq"})
	if magAt1200 := eqCascadeMagnitudeDB(bands, 1200, 48000); magAt1200 >= 0 {
		t.Fatalf("expected band2 -4dB cut near 1200Hz, got %v dB", magAt1200)
	}
	// Disabled all-flat band yields 0 dB across spectrum.
	flat := [4]pro.Band{{Enabled: true, Type: pro.Peak, FrequencyHz: 1000, Q: 1, GainDB: 0}}
	if magFlat := eqCascadeMagnitudeDB(flat, 1000, 48000); math.Abs(magFlat) > 1e-6 {
		t.Fatalf("expected 0 dB flat magnitude, got %v", magFlat)
	}

	compSVG := gosx.RenderHTML(app.deviceEffectVisual(v, mixerReturn{Name: "cmp1", Kind: "comp"}))
	for _, want := range []string{`<svg class="dsp-dyn-curve"`, `data-dsp-viz="comp"`, `-18dB 4:1`, `Threshold -18.0 dB`} {
		if !strings.Contains(compSVG, want) {
			t.Fatalf("Compressor SVG missing %q:\n%s", want, compSVG)
		}
	}

	limSVG := gosx.RenderHTML(app.deviceEffectVisual(v, mixerReturn{Name: "lim1", Kind: "limiter"}))
	for _, want := range []string{`<svg class="dsp-dyn-curve"`, `data-dsp-viz="limiter"`, `Ceiling -1.5 dBTP`, `dsp-dyn-ceiling`} {
		if !strings.Contains(limSVG, want) {
			t.Fatalf("Limiter SVG missing %q:\n%s", want, limSVG)
		}
	}
}

func TestDeviceDockModulatorRackRendersAndWiresAtomicIntents(t *testing.T) {
	source := `cicada 2
tempo 120
track bass acid {}
track drums drums {}
lfo wobble { rate = 1/4 wave = sine }
mod wobble -> bass.cutoff depth = 400Hz
pattern p1 { c3 . e3 . }
scene main { bass = p1 }
song { main }
`
	score, ds := notation.Parse([]byte(source))
	if len(ds) != 0 {
		t.Fatal(ds)
	}
	p, ds := project.FromScore(score)
	if len(ds) != 0 {
		t.Fatal(ds)
	}

	var posted []map[string]any
	audio := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/workspace":
			_ = json.NewEncoder(w).Encode(workspace{Source: source, Filename: "main.cicada", Revision: "rev-1", SourceRevision: "src-1", Edition: 2, Valid: true, Project: p})
		case "/api/mixer":
			_ = json.NewEncoder(w).Encode(mixerState{Edition: 2, Revision: "rev-1", Tracks: []mixerStrip{{ID: "bass", Name: "bass"}, {ID: "drums", Name: "drums"}}})
		case "/api/intents":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			posted = append(posted, body)
			_ = json.NewEncoder(w).Encode(map[string]any{"revision": "rev-2", "valid": true, "request_id": body["request_id"], "outcome": "committed"})
		default:
			_, _ = io.WriteString(w, `{}`)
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
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	page := getPage(t, client, app.URL+"/studio?dock=device&deviceTrack=bass")
	for _, want := range []string{`data-mod-rack="bass"`, `data-mod-rack-source="wobble"`, `wobble → cutoff (add)`, `+ Add LFO Route`, `+ Add Envelope Route`, `Remove route`, `action="/__actions/automation"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("Device dock page missing %q", want)
		}
	}

	token := tokenFromPage(t, page)
	// Wire a brand new LFO + route atomically in one /api/intents call.
	resp := post(t, client, app.URL+"/__actions/automation", url.Values{
		"csrf_token":      {token},
		"revision":        {"rev-1"},
		"source_revision": {"src-1"},
		"action":          {"mod-rack-lfo"},
		"track":           {"bass"},
		"source":          {"new"},
		"target":          {"bass.cutoff"},
		"wave":            {"triangle"},
		"rate":            {"1/8"},
		"mode":            {"add"},
		"depth":           {"250Hz"},
	}, true, app.URL)
	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("mod-rack-lfo HTTP %d: %s", resp.StatusCode, body)
	}
	// Wire a new Envelope Follower + route atomically.
	respEnv := post(t, client, app.URL+"/__actions/automation", url.Values{
		"csrf_token":      {token},
		"revision":        {"rev-1"},
		"source_revision": {"src-1"},
		"action":          {"mod-rack-env"},
		"track":           {"bass"},
		"follow":          {"drums"},
		"target":          {"bass.cutoff"},
		"mode":            {"multiply"},
		"depth":           {"0.4"},
	}, true, app.URL)
	if respEnv.StatusCode >= 400 {
		body, _ := io.ReadAll(respEnv.Body)
		t.Fatalf("mod-rack-env HTTP %d: %s", respEnv.StatusCode, body)
	}
	if len(posted) != 2 {
		t.Fatalf("expected 2 /api/intents posts, got %d", len(posted))
	}
	lfoIntents := posted[0]["intents"].([]any)
	if len(lfoIntents) != 2 || lfoIntents[0].(map[string]any)["kind"] != "addmodulator" || lfoIntents[0].(map[string]any)["name"] != "lfo1" || lfoIntents[1].(map[string]any)["kind"] != "modulationroute" {
		t.Fatalf("unexpected LFO atomic envelope: %#v", lfoIntents)
	}
	envIntents := posted[1]["intents"].([]any)
	if len(envIntents) != 2 || envIntents[0].(map[string]any)["kind"] != "addmodulator" || envIntents[0].(map[string]any)["sourcekind"] != "envelope" || envIntents[0].(map[string]any)["source"] != "drums" {
		t.Fatalf("unexpected Envelope atomic envelope: %#v", envIntents)
	}
}

func TestRetiredCommandActionsConsolidateGroupRenameResume(t *testing.T) {
	source := `cicada 2
tempo 120
track bass acid {}
track lead piano {}
bus synth-grp { out = music }
pattern p1 { c3 . e3 . }
pattern p2 { g3 . c4 . }
arrange {
  place c1 bass p1 { at = @1.1.1 length = 1bar }
  place c2 bass p2 { at = @2.1.1 length = 1bar }
}
`
	score, ds := notation.Parse([]byte(source))
	if len(ds) != 0 {
		t.Fatal(ds)
	}
	p, ds := project.FromScore(score)
	if len(ds) != 0 {
		t.Fatal(ds)
	}

	var intentsPosted []map[string]any
	var transportPosted []map[string]any
	audio := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/workspace":
			_ = json.NewEncoder(w).Encode(workspace{Source: source, Filename: "main.cicada", Revision: "rev-1", SourceRevision: "src-1", Edition: 2, Valid: true, Project: p})
		case "/api/intents":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			intentsPosted = append(intentsPosted, body)
			_ = json.NewEncoder(w).Encode(map[string]any{"revision": "rev-2", "valid": true, "request_id": body["request_id"], "outcome": "committed"})
		case "/api/transport":
			if r.Method == http.MethodGet {
				_, _ = io.WriteString(w, `{"playing":false}`)
				return
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			transportPosted = append(transportPosted, body)
			_, _ = io.WriteString(w, `{"playing":true}`)
		default:
			_, _ = io.WriteString(w, `{}`)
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
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	token := tokenFromPage(t, getPage(t, client, app.URL+"/studio"))

	// 1. placement-selection consolidate
	r1 := post(t, client, app.URL+"/__actions/placement-selection", url.Values{
		"csrf_token":       {token},
		"revision":         {"rev-1"},
		"source_revision":  {"src-1"},
		"action":           {"consolidate"},
		"selected-clip:c1": {"on"},
		"selected-clip:c2": {"on"},
	}, true, app.URL)
	if r1.StatusCode >= 400 {
		t.Fatalf("consolidate HTTP %d", r1.StatusCode)
	}

	// 2. arrange-group single track -> atomic AddBus + SetParam out
	r2 := post(t, client, app.URL+"/__actions/arrange-group", url.Values{
		"csrf_token":      {token},
		"revision":        {"rev-1"},
		"source_revision": {"src-1"},
		"track":           {"bass"},
	}, true, app.URL)
	if r2.StatusCode >= 400 {
		t.Fatalf("arrange-group HTTP %d", r2.StatusCode)
	}

	// 3. pattern-rename & bus-rename -> RenameEntity
	r3 := post(t, client, app.URL+"/__actions/pattern-rename", url.Values{
		"csrf_token":      {token},
		"revision":        {"rev-1"},
		"source_revision": {"src-1"},
		"pattern":         {"p1"},
		"name":            {"groove"},
	}, true, app.URL)
	if r3.StatusCode >= 400 {
		t.Fatalf("pattern-rename HTTP %d", r3.StatusCode)
	}
	r4 := post(t, client, app.URL+"/__actions/bus-rename", url.Values{
		"csrf_token":      {token},
		"revision":        {"rev-1"},
		"source_revision": {"src-1"},
		"bus":             {"synth-grp"},
		"name":            {"keys-grp"},
	}, true, app.URL)
	if r4.StatusCode >= 400 {
		t.Fatalf("bus-rename HTTP %d", r4.StatusCode)
	}

	// 4. transport resume with placement
	r5 := post(t, client, app.URL+"/__actions/transport", url.Values{
		"csrf_token": {token},
		"revision":   {"rev-1"},
		"action":     {"resume"},
		"placement":  {"c2"},
	}, true, app.URL)
	if r5.StatusCode >= 400 {
		t.Fatalf("transport resume HTTP %d", r5.StatusCode)
	}

	if len(intentsPosted) != 4 {
		t.Fatalf("expected 4 /api/intents envelopes, got %d", len(intentsPosted))
	}
	if intentsPosted[0]["intents"].([]any)[0].(map[string]any)["kind"] != "consolidateplacements" {
		t.Fatalf("unexpected consolidate intent: %#v", intentsPosted[0])
	}
	groupIntents := intentsPosted[1]["intents"].([]any)
	if len(groupIntents) != 2 || groupIntents[0].(map[string]any)["kind"] != "addbus" || groupIntents[1].(map[string]any)["kind"] != "setparam" {
		t.Fatalf("unexpected group atomic intents: %#v", groupIntents)
	}
	if intentsPosted[2]["intents"].([]any)[0].(map[string]any)["entity"] != "pattern:p1" {
		t.Fatalf("unexpected pattern rename intent: %#v", intentsPosted[2])
	}
	if intentsPosted[3]["intents"].([]any)[0].(map[string]any)["entity"] != "bus:synth-grp" {
		t.Fatalf("unexpected bus rename intent: %#v", intentsPosted[3])
	}
	if len(transportPosted) != 1 || transportPosted[0]["action"] != "resume" || transportPosted[0]["placement"] != "c2" {
		t.Fatalf("unexpected transport resume payload: %#v", transportPosted)
	}
}

func TestNonFourFourMeterPlayheadAndTimelineRegression(t *testing.T) {
	for _, tc := range []struct {
		name      string
		meterLine string
		num       int
		den       int
		bar2Tick  int64
	}{
		{"three_four", "meter 3/4\n", 3, 4, 2880},
		{"six_eight", "meter 6/8\n", 6, 8, 2880},
		{"seven_eight", "meter 7/8 2+2+3\n", 7, 8, 3360},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := "cicada 2\ntempo 120\n" + tc.meterLine + "track bass acid {}\npattern p1 { c3 . c4 }\narrange {\n  place b1 bass p1 { at = @1.1.1 length = 4bars }\n}\n"
			score, ds := notation.Parse([]byte(source))
			if len(ds) != 0 || score == nil {
				t.Fatalf("parse failed: %+v", ds)
			}
			p, ds := project.FromScore(score)
			for _, d := range ds {
				if d.Severity == "error" {
					t.Fatalf("compile failed: %+v", ds)
				}
			}
			if p == nil {
				t.Fatalf("compile returned nil project: %+v", ds)
			}
			mm := p.MeterMap()
			if got := mm.BarStart(1); got != tc.bar2Tick {
				t.Fatalf("bar 2 start tick = %d, want %d", got, tc.bar2Tick)
			}

			// Verify Playhead converts 1-based bar 2 beat 1 tick 0 using the non-4/4 MeterMap.
			frame := liveplay.TransportFrame{Bar: 2, Beat: 1, Tick: 0, TempoMilli: 120000, Playing: true}
			var raw [liveplay.TransportFrameSize]byte
			frame.Encode(raw[:])
			st := control.PlaybackState{Playing: true, Bar: 2, Step: 1}
			st.Frames.Transport = base64.StdEncoding.EncodeToString(raw[:])
			ph := st.Playhead(mm)
			if ph.Tick != tc.bar2Tick {
				t.Fatalf("Playhead tick at bar 2 = %d, want %d", ph.Tick, tc.bar2Tick)
			}
			if got := ph.At(250 * time.Millisecond); got != float64(tc.bar2Tick)+float64(seq.PPQ)/2 {
				t.Fatalf("Playhead advance at 250ms = %v, want %v", got, float64(tc.bar2Tick)+float64(seq.PPQ)/2)
			}

			// Verify rendered placementTimeline preserves real 4-bar end ticks cleanly.
			endTick := mm.BarStart(4)
			html := gosx.RenderHTML((&studioApp{}).placementTimeline(workspace{Project: p}, "", p.Arrange.Placements, "b1", nil, endTick, nil, nil))
			if !strings.Contains(html, "data-placement-ticks=\""+formatInt64(endTick)+"\"") {
				t.Fatalf("placement timeline missing exact non-4/4 tick length %d", endTick)
			}
		})
	}
}

func formatInt64(v int64) string {
	if v == 0 {
		return "0"
	}
	var buf [24]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
