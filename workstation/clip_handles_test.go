package main

import (
	"math"
	"net/url"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
)

func TestClipGainMappingRoundTrip(t *testing.T) {
	if got := clipGainYRatio(0); math.Abs(got-0.32) > 1e-6 {
		t.Fatalf("0 dB y-ratio = %f, want 0.32", got)
	}
	if got := clipGainYRatio(24); math.Abs(got-0.08) > 1e-6 {
		t.Fatalf("+24 dB y-ratio = %f, want 0.08", got)
	}
	if got := clipGainYRatio(-60); math.Abs(got-0.92) > 1e-6 {
		t.Fatalf("-60 dB y-ratio = %f, want 0.92", got)
	}
	if got := clipGainDBFromYRatio(0.321); got != 0 {
		t.Fatalf("near unity snapped to %f, want 0", got)
	}
	for _, db := range []float64{-48, -12.5, -3, 6, 18.5, 24} {
		y := clipGainYRatio(db)
		back := clipGainDBFromYRatio(y)
		if math.Abs(back-db) > 0.15 {
			t.Fatalf("round-trip %f dB -> y=%f -> %f dB", db, y, back)
		}
	}
}

func TestClipHandleEnvelopeUsesMeterMapForNonFourFour(t *testing.T) {
	// 3/4 bar at 120 BPM is 3 * 960 = 2880 ticks = 1.5s = 72000 frames at 48 kHz.
	meterMap, err := seq.NewMeterMap([]seq.MeterChange{{Meter: seq.Meter{Beats: 3, Unit: 4}}})
	if err != nil {
		t.Fatal(err)
	}
	p := &project.Project{
		Edition:    2,
		TempoMilli: 120000,
		Meter:      &project.Meter{Numerator: 3, Denominator: 4},
		Assets:     []project.Asset{{Name: "vox_raw", RateHz: 48000, Frames: 144000}},
		Clips: []project.Clip{{
			Name:          "vox_clip",
			Asset:         "vox_raw",
			StartFrame:    0,
			EndFrame:      72000,
			GainDB:        -6,
			FadeInFrames:  7200,  // 10% of 1 bar in 3/4
			FadeOutFrames: 14400, // 20% of 1 bar in 3/4
		}},
		Tracks: []project.Track{{ID: "vox", Kind: "audio"}},
		Arrange: &project.Arrangement{
			Placements: []project.Placement{{
				ID:          "vox-p1",
				Track:       "vox",
				Content:     "vox_clip",
				AtTick:      0,
				LengthTicks: meterMap.BarTicks(0),
			}},
		},
	}
	env, ok := buildClipHandleEnvelope(p, p.Arrange.Placements[0], p.Clips[0], 48000)
	if !ok {
		t.Fatal("expected valid envelope")
	}
	if env.PlacementFrames != 72000 {
		t.Fatalf("placementFrames = %d, want 72000 for 3/4 bar at 120 BPM", env.PlacementFrames)
	}
	if math.Abs(env.FadeInRatio-0.1) > 1e-6 {
		t.Fatalf("fadeInRatio = %f, want 0.1", env.FadeInRatio)
	}
	if math.Abs(env.FadeOutStartRatio-0.8) > 1e-6 || math.Abs(env.FadeOutEndRatio-1.0) > 1e-6 {
		t.Fatalf("fadeOut ratios = [%f, %f], want [0.8, 1.0]", env.FadeOutStartRatio, env.FadeOutEndRatio)
	}

	html := gosx.RenderHTML((&studioApp{}).placementTimeline(workspace{Project: p, Revision: "r1"}, "csrf1", p.Arrange.Placements, "vox-p1", nil, meterMap.BarTicks(0), nil, nil))
	for _, want := range []string{
		`data-clip-name="vox_clip"`,
		`data-clip-placement-frames="72000"`,
		`data-clip-fade-in="7200"`,
		`data-clip-fade-out="14400"`,
		`data-clip-gain-db="-6"`,
		`class="clip-fade-svg"`,
		`data-clip-fade-curve`,
		`data-clip-handle="fadeIn"`,
		`data-clip-handle="fadeOut"`,
		`data-clip-handle="gainDB"`,
		`data-clip-tooltip`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("placementTimeline audio block missing %s", want)
		}
	}

	editorsHTML := gosx.RenderHTML((&studioApp{}).placementEditors(nil, workspace{Project: p, Revision: "r1", SourceRevision: "sr1"}, "csrf1", p.Arrange.Placements, "vox-p1", meterMap.BarTicks(0)))
	for _, want := range []string{
		`data-clip-settings-box="vox_clip"`,
		`action="/__actions/clip"`,
		`name="action" value="clip-settings"`,
		`name="pattern" value="vox_clip"`,
		`Save clip fades &amp; gain`,
	} {
		if !strings.Contains(editorsHTML, want) {
			t.Errorf("placementEditors missing %s", want)
		}
	}
}

func TestClipHandleActionCommitsWithRevisionAndRejectsStale(t *testing.T) {
	address, client, edits := testApp(t)
	csrf := tokenFromPage(t, getPage(t, client, address+"/?panel=code"))
	form := url.Values{
		"csrf_token":      {csrf},
		"revision":        {"current"},
		"action":          {"clip-settings"},
		"pattern":         {"vox_clip"},
		"start":           {"0"},
		"end":             {"72000"},
		"gainDB":          {"-4.5"},
		"fadeIn":          {"2400"},
		"fadeOut":         {"4800"},
		"__gosx_return_to": {"/?panel=session&placement=vox-p1"},
	}
	res := post(t, client, address+"/__actions/clip", form, false, address)
	if res.StatusCode != 303 || len(*edits) != 1 {
		t.Fatalf("clip handle submit status=%d edits=%d", res.StatusCode, len(*edits))
	}
	settings := (*edits)[0]["clipSettings"].(map[string]any)
	if settings["fadeIn"] != float64(2400) || settings["fadeOut"] != float64(4800) || settings["gainDB"] != -4.5 {
		t.Fatalf("unexpected clipSettings payload: %+v", settings)
	}
	form.Set("revision", "stale-rev")
	res = post(t, client, address+"/__actions/clip", form, true, address)
	if res.StatusCode != 409 {
		t.Fatalf("stale clip handle submit status = %d, want 409", res.StatusCode)
	}
}
