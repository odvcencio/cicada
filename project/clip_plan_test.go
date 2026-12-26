package project

import (
	"bytes"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
)

const clipPlanHash = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func clipPlanSource(clip, places string) string {
	return `cicada 2
tempo 120
asset a "a.wav" { sha256 = "` + clipPlanHash + `" format = wav frames = 48000 rate = 48000Hz channels = 2 }
` + clip + `
track vox audio {}
track bass acid {}
pattern hit { c3 }
arrange {
` + places + `
 marker end { at = 1920ticks }
}
`
}

func clipPlanProject(t *testing.T, source string) (*Project, []notation.Diagnostic) {
	t.Helper()
	score, ds := notation.Parse([]byte(source))
	if score == nil {
		return nil, ds
	}
	p, more := FromScore(score)
	return p, append(ds, more...)
}

func TestClipPlanWithoutNewFieldsIsTheDeclaredClips(t *testing.T) {
	p, ds := clipPlanProject(t, clipPlanSource(
		"clip c a { start = 100frames end = 20000frames gain = -3dB fade_in = 10frames fade_out = 20frames }\nclip d a { start = 0frames end = 500frames }",
		" place one vox c { at = 0ticks length = 480ticks }\n place two vox d { at = 480ticks length = 480ticks }"))
	if p == nil {
		t.Fatal(ds)
	}
	plan, err := ClipPlan(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 2 || plan[0].Derived || plan[1].Derived {
		t.Fatalf("plan %+v: want the two declared clips", plan)
	}
	if plan[0].StartFrame != 100 || plan[0].EndFrame != 20000 || plan[0].GainDB != -3 || plan[0].FadeInFrames != 10 || plan[0].FadeOutFrames != 20 {
		t.Fatalf("declared clip changed: %+v", plan[0])
	}
	index, err := PlacementClips(p)
	if err != nil || len(index) != 2 || index[0] != 0 || index[1] != 1 {
		t.Fatalf("placement clip indexes %v, %v: want 0, 1", index, err)
	}
	if field := UsesClipSettings(p); field != "" {
		t.Fatalf("a project without the fields reports %q", field)
	}
	data, err := CanonicalJSON(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"warp", "fade_in_shape", "fade_out_shape", "reverse", "gain_db\":", "offset_frames"} {
		if key == "gain_db\":" {
			// A clip's own gain_db stays; a placement has none.
			if strings.Count(string(data), key) != 2 {
				t.Fatalf("expected the two clip gains only in %s", data)
			}
			continue
		}
		if bytes.Contains(data, []byte(key)) {
			t.Fatalf("a project that uses no new field has %q in its JSON: %s", key, data)
		}
	}
}

func TestClipPlanDerivedEntries(t *testing.T) {
	p, ds := clipPlanProject(t, clipPlanSource(
		"clip c a { start = 1000frames end = 9000frames gain = -3dB fade_in = 100frames fade_out = 200frames fade_in_shape = power fade_out_shape = smooth }\nclip r a { start = 0frames end = 4000frames fade_in = 50frames reverse = on }",
		` place p1 vox c { at = 0ticks length = 480ticks gain = -6dB }
 place p2 vox c { at = 480ticks length = 480ticks gain = -6dB offset = 500frames }
 place p3 vox c { at = 960ticks length = 480ticks gain = -6dB }
 place p4 vox r { at = 1440ticks length = 480ticks offset = 10ms }`))
	if p == nil {
		t.Fatal(ds)
	}
	plan, err := ClipPlan(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 5 {
		t.Fatalf("plan has %d entries, want 2 declared and 3 derived... got %+v", len(plan), plan)
	}
	// p1 and p3 share one entry; p2 and p4 have their own.
	index, _ := PlacementClips(p)
	if index[0] != 2 || index[2] != 2 || index[1] != 3 || index[3] != 4 {
		t.Fatalf("placement indexes %v", index)
	}
	first := plan[2]
	if !first.Derived || first.GainDB != -9 || first.StartFrame != 1000 || first.FadeInFrames != 100 || first.FadeInShape != 1 || first.FadeOutShape != 2 {
		t.Fatalf("gain entry %+v", first)
	}
	second := plan[3]
	if second.StartFrame != 1500 || second.EndFrame != 9000 || second.FadeInFrames != 0 || second.FadeOutFrames != 200 || second.GainDB != -9 {
		t.Fatalf("offset entry %+v: want start 1500, no fade-in, fade-out kept", second)
	}
	reversed := plan[1]
	if !reversed.Reverse || reversed.StartFrame != 0 || reversed.EndFrame != 4000 || reversed.RegionStart != 0 {
		t.Fatalf("declared reversed entry %+v", reversed)
	}
	moved := plan[4]
	if !moved.Reverse || moved.StartFrame != 480 || moved.EndFrame != 4000 || moved.FadeInFrames != 0 {
		t.Fatalf("reversed entry with offset %+v: want start 480 (10ms) of 4000, no fade-in", moved)
	}
}

func TestClipPlanSourceRoundTrip(t *testing.T) {
	p, ds := clipPlanProject(t, clipPlanSource(
		"clip c a { start = 0frames end = 9000frames fade_in = 100frames fade_in_shape = smooth fade_out_shape = power reverse = on warp = \"4200:4400,9000:10000\" }",
		" place one vox c { at = 0ticks length = 480ticks gain = -4.5dB offset = 250frames }"))
	if p == nil {
		t.Fatal(ds)
	}
	if p.Arrange.Placements[0].GainDB == nil || *p.Arrange.Placements[0].GainDB != -4.5 || p.Arrange.Placements[0].OffsetFrames != 250 {
		t.Fatalf("placement %+v", p.Arrange.Placements[0])
	}
	source, err := ToSource(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`warp = "4200:4400,9000:10000"`, "fade_in_shape = smooth", "fade_out_shape = power", "reverse = on", "gain = -4.5dB", "offset = 250frames"} {
		if !strings.Contains(string(source), want) {
			t.Fatalf("source lacks %q:\n%s", want, source)
		}
	}
	again, ds := clipPlanProject(t, string(source))
	if again == nil {
		t.Fatalf("%v\n%s", ds, source)
	}
	first, _ := CanonicalJSON(p)
	second, _ := CanonicalJSON(again)
	if !bytes.Equal(first, second) {
		t.Fatalf("round trip changed the project:\n%s\n%s", first, second)
	}
	decoded, err := DecodeJSON(first)
	if err != nil {
		t.Fatal(err)
	}
	if out, _ := CanonicalJSON(decoded); !bytes.Equal(out, first) {
		t.Fatal("JSON round trip changed the project")
	}
}

func TestClipPlanRefusals(t *testing.T) {
	clip := "clip c a { start = 0frames end = 1000frames gain = 20dB }"
	for _, tc := range []struct {
		name, clip, places, code, text string
	}{
		{"warp playback limit", `clip c a { warp = "48000:1073741825" }`, " place one vox c { at = 0ticks length = 480ticks }", "CICADA-CLIP-RANGE", "playback limit"},
		{"warp incomplete", `clip c a { warp = "1000:1000" }`, " place one vox c { at = 0ticks length = 480ticks }", "CICADA-CLIP-RANGE", "last warp marker"},
		{"fade beyond warp", `clip c a { warp = "48000:24000" fade_out = 28000frames }`, " place one vox c { at = 0ticks length = 480ticks }", "CICADA-CLIP-RANGE", "fades"},
		{"offset at warped end", `clip c a { warp = "48000:24000" }`, " place one vox c { at = 0ticks length = 480ticks offset = 24000frames }", "CICADA-CLIP-RANGE", "0..23999"},
		{"unknown shape", "clip c a { start = 0frames end = 1000frames fade_in_shape = cosine }", " place one vox c { at = 0ticks length = 480ticks }", "CICADA-CLIP-RANGE", "linear, power, or smooth"},
		{"bad reverse", "clip c a { start = 0frames end = 1000frames reverse = yes }", " place one vox c { at = 0ticks length = 480ticks }", "CICADA-CLIP-RANGE", "reverse on or off"},
		{"gain too high", clip, " place one vox c { at = 0ticks length = 480ticks gain = 25dB }", "CICADA-CLIP-RANGE", "not in -60..24dB"},
		{"gain sum too high", clip, " place one vox c { at = 0ticks length = 480ticks gain = 6dB }", "CICADA-CLIP-RANGE", "clip gain 20dB plus placement gain 6dB"},
		{"gain without unit", clip, " place one vox c { at = 0ticks length = 480ticks gain = 3 }", "CICADA-CLIP-RANGE", "not in -60..24dB"},
		{"offset at the end", clip, " place one vox c { at = 0ticks length = 480ticks offset = 1000frames }", "CICADA-CLIP-RANGE", "0..999"},
		{"offset inside the fade-in", "clip c a { start = 0frames end = 1000frames fade_in = 100frames }", " place one vox c { at = 0ticks length = 480ticks offset = 10frames }", "CICADA-CLIP-RANGE", "offset 10 frames is inside the 100-frame fade-in of clip c"},
		{"offset inexact", clip, " place one vox c { at = 0ticks length = 480ticks offset = 0.01frames }", "CICADA-CLIP-RANGE", "exact number of source frames"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, ds := clipPlanProject(t, clipPlanSource(tc.clip, tc.places))
			for _, d := range ds {
				if d.Code == tc.code && strings.Contains(d.Message, tc.text) {
					return
				}
			}
			t.Fatalf("want %s with %q, got %v", tc.code, tc.text, ds)
		})
	}
	t.Run("pattern placement", func(t *testing.T) {
		source := `cicada 2
track bass acid {}
pattern hit { c3 }
arrange { place p bass hit { at = 0ticks length = 240ticks gain = -3dB } marker m { at = 960ticks } }
`
		_, ds := clipPlanProject(t, source)
		for _, d := range ds {
			if d.Code == "CICADA-ARRANGEMENT" && strings.Contains(d.Message, "gain and offset need an audio placement") {
				return
			}
		}
		t.Fatalf("got %v", ds)
	})
}

func TestClipPlanTableLimit(t *testing.T) {
	p := &Project{Clips: []Clip{{Name: "c", Asset: "a", EndFrame: 100000}}, Arrange: &Arrangement{}}
	for i := 0; i < MaxClipTable; i++ {
		gain := float64(i%80) / 10
		p.Arrange.Placements = append(p.Arrange.Placements, Placement{ID: "p", Content: "c", GainDB: &gain, OffsetFrames: int64(i + 1)})
	}
	if _, err := ClipPlan(p); err == nil || !strings.Contains(err.Error(), "CICADA-LIMIT") {
		t.Fatalf("got %v, want CICADA-LIMIT", err)
	}
}

func TestClipPlanOffsetAtOrPastTheFadeInIsAccepted(t *testing.T) {
	for _, offset := range []string{"100frames", "500frames"} {
		p, ds := clipPlanProject(t, clipPlanSource("clip c a { start = 0frames end = 1000frames fade_in = 100frames }", " place one vox c { at = 0ticks length = 480ticks offset = "+offset+" }"))
		if p == nil {
			t.Fatal(offset, ds)
		}
	}
}
