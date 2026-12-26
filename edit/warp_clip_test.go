package edit_test

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/notation"
)

func TestWarpClip(t *testing.T) {
	src := audioIntentSource("at = @1.1.1 length = 6bars")
	req := func(text string) string {
		return fmt.Sprintf(`{"kind":"warpclip","entity":"clip:voice","map":%q}`, text)
	}
	first, err := applyMeterIntent(t, src, req("10000:12000,475200:530000"))
	if err != nil {
		t.Fatal(err)
	}
	assertOneUndo(t, src, first)
	timelineSourceHas(t, first.Source, `warp = "10000:12000,475200:530000"`, "start=4800frames", "gain=-2dB")
	next, err := applyMeterIntent(t, string(first.Source), req("475200:360000"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(next.Source), "warp") != 1 {
		t.Fatal(string(next.Source))
	}
	off, err := applyMeterIntent(t, string(next.Source), req("off"))
	if err != nil || strings.Contains(string(off.Source), "warp") {
		t.Fatal(err)
	}
	for _, bad := range []string{"off", "480000:400000", "12:60,475200:60", "300:300,100:100,475200:475200", "475200:1073741825"} {
		if _, err := applyMeterIntent(t, src, req(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	for _, extreme := range []string{"12:60,475200:475200", "475200:90000", "475200:4752000"} {
		if _, err := applyMeterIntent(t, src, req(extreme)); err != nil {
			t.Fatal(extreme, err)
		}
	}
	// A split in the stretched tail shares the original warp and skips output frames.
	split, err := applyMeterIntent(t, string(first.Source), `{"kind":"splitclip","entity":"placement:take","attick":19200}`)
	if err != nil {
		t.Fatal(err)
	}
	timelineSourceHas(t, split.Source, "offset = 480000frames")
}

func TestWarpClipPlacementCopiesOnlyTiming(t *testing.T) {
	s := audioIntentSource("at = @1.1.1 length = 1bar")
	s = strings.Replace(s, "gain=-2dB", `gain=-2dB reverse=on warp="475200:500000"`, 1)
	s = strings.Replace(s, "  place line", "  place tail vox voice { at = @2.1.1 length = 1bar offset = 450000frames }\n  place line", 1)
	s = strings.Replace(s, "track vox", "clip voice-2 raw { start=0frames end=200frames }\ntrack vox", 1)
	// The other occurrence reaches into the tail past the proposed end.
	if _, err := applyMeterIntent(t, s, `{"kind":"warpclip","entity":"clip:voice","map":"475200:350000"}`); err == nil {
		t.Fatal("truncated a shared offset")
	}
	for _, entity := range []string{"placement:take", "placement:line", "placement:missing", "placement:tail"} {
		result, err := applyMeterIntent(t, s, fmt.Sprintf(`{"kind":"warpclip","entity":%q,"map":"475200:350000"}`, entity))
		if entity != "placement:take" {
			if err == nil || result != nil {
				t.Fatalf("accepted %s", entity)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		assertOneUndo(t, s, result)
		if result.Response["clip"] != "voice-3" {
			t.Fatal(result.Response)
		}
		prefix := strings.Replace(s, "place take vox voice ", "place take vox voice-3 ", 1)
		if !strings.HasPrefix(string(result.Source), prefix) {
			t.Fatal(string(result.Source))
		}
		timelineSourceHas(t, result.Source, `clip voice-3 raw { start=4800frames end=480000frames gain=-2dB reverse=on warp="475200:350000" fade_in=240frames fade_out=480frames }`)
	}
	reset, err := applyMeterIntent(t, s, `{"kind":"warpclip","entity":"placement:take","map":"off"}`)
	if err != nil || strings.Count(string(reset.Source), "warp=") != 1 {
		t.Fatal(err)
	}
	assertOneUndo(t, s, reset)
}

func TestWarpClipPlacementWithSeparateSources(t *testing.T) {
	s := audioIntentSource("at = @1.1.1 length = 1bar")
	before, tail, _ := strings.Cut(s, "arrange {")
	entry := []byte(before)
	part := []byte(strings.ReplaceAll("arrange {"+tail, "\n", "\r\n"))
	files := []notation.SourceFile{{Path: "main.cicada", Source: entry}, {Path: "timeline.cicada", Source: part}}
	compiler := multiFileCompiler{path: files[0].Path, files: files}
	env := edits.Envelope{Version: edits.EnvelopeVersion, Intents: []edits.Intent{&edits.WarpClip{Entity: "placement:take", Map: "475200:500000"}}}
	r, err := edits.Apply(entry, env, edits.Options{Compiler: compiler, Path: files[0].Path, Edition: 2, Sources: files, ParseProject: compiler.parse})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(r.Source, entry) || len(r.Files) != 1 || r.Files[0].Path != "timeline.cicada" || !bytes.Equal(r.Files[0].Before, part) {
		t.Fatal("wrong file changed", r.Files)
	}
	want := strings.Replace(string(part), "place take vox voice ", "place take vox voice-2 ", 1)
	got := string(r.Files[0].After)
	if !strings.HasPrefix(got, want) || !strings.Contains(got, "\r\nclip voice-2 raw { warp = \"475200:500000\"") || strings.Contains(strings.ReplaceAll(got, "\r\n", ""), "\n") {
		t.Fatal(got)
	}
}

func TestWarpClipFadeLimitsUsePlaybackLength(t *testing.T) {
	src := audioIntentSource("at = @1.1.1 length = 6bars")
	stretch := func(s string) string { return strings.Replace(src, "gain=-2dB", `gain=-2dB warp="475200:`+s+`"`, 1) }
	const settings = `{"kind":"setclipsettings","entity":"clip:voice","start":4800,"end":480000,"gaindb":-2,"fadein":240,"fadeout":500000}`
	long := stretch("530000")
	updated, err := applyMeterIntent(t, long, settings)
	if err != nil {
		t.Fatal(err)
	}
	timelineSourceHas(t, updated.Source, `warp="475200:530000"`, "fade_out=500000frames")
	assertOneUndo(t, long, updated)
	if _, err := applyMeterIntent(t, string(updated.Source), `{"kind":"warpclip","entity":"clip:voice","map":"off"}`); err == nil {
		t.Fatal("reset discarded the extended fade")
	}
	if _, err := applyMeterIntent(t, stretch("360000"), strings.Replace(settings, "500000", "400000", 1)); err == nil || !strings.Contains(err.Error(), "playback region") {
		t.Fatal("fade crossed shortened clip", err)
	}
	if _, err := applyMeterIntent(t, long, strings.Replace(settings, "4800,", "4801,", 1)); err == nil {
		t.Fatal("trimmed the warped clip")
	}
}
