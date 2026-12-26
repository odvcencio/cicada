package edit_test

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/notation"
)

func groupedIntentSource() string {
	s := audioIntentSource("at = @1.1.1 length = 1bar")
	s = strings.Replace(s, "track vox audio {}", `clip room raw {start=0frames end=475200frames gain=-3dB fade_out=200frames}
track far audio {}
track vox audio {}`, 1)
	return strings.Replace(s, "  place line", `  place ambient far room { at = 0ticks length = 1bar }
  place repeat vox voice { at = 2bars length = 1bar }
  place distant far room { at = 2bars length = 1bar }
  place line`, 1)
}

const groupClipRequest = `{"kind":"warpclip","entity":"clip:voice","link":["room"],"map":"16500:25800,475200:600000"}`
const groupPlacementRequest = `{"kind":"warpclip","entity":"placement:take","link":["ambient"],"map":"16500:25800,475200:600000"}`

func TestWarpGroupEdit(t *testing.T) {
	s := groupedIntentSource()
	result, err := applyMeterIntent(t, s, groupClipRequest)
	if err != nil {
		t.Fatal(err)
	}
	assertOneUndo(t, s, result)
	linked := string(result.Source)
	if strings.Count(linked, `warp_guide = "voice"`) != 2 || strings.Count(linked, "warp = ") != 1 {
		t.Fatal(linked)
	}
	timelineSourceHas(t, result.Source, `warp = "16500:25800,475200:600000"`, "gain=-3dB", "fade_out=200frames", "place repeat vox voice", "place ambient far room")
	updated, err := applyMeterIntent(t, linked, `{"kind":"warpclip","entity":"clip:room","map":"475200:590000"}`)
	if err != nil {
		t.Fatal(err)
	}
	assertOneUndo(t, linked, updated)
	if string(updated.Source) != strings.Replace(linked, "16500:25800,475200:600000", "475200:590000", 1) {
		t.Fatal("editing the follower changed unrelated bytes", string(updated.Source))
	}
	for _, op := range []string{"off", "unlink"} {
		change, err := applyMeterIntent(t, linked, fmt.Sprintf(`{"kind":"warpclip","entity":"clip:room","map":%q}`, op))
		if err != nil {
			t.Fatal(err)
		}
		assertOneUndo(t, linked, change)
		want := 0
		if op == "unlink" {
			want = 2
		}
		got := string(change.Source)
		if strings.Contains(got, "warp_guide") || strings.Count(got, "16500:25800,475200:600000") != want {
			t.Fatal(op, got)
		}
	}
	for _, bad := range []string{groupPlacementRequest, groupClipRequest, `{"kind":"warpclip","entity":"placement:take","map":"475200:500000"}`} {
		if _, err := applyMeterIntent(t, linked, bad); err == nil || !strings.Contains(err.Error(), "unlink") {
			t.Fatalf("overwrote group with %s: %v", bad, err)
		}
	}
}

func TestWarpGroupIndependentPlacementCopies(t *testing.T) {
	s := groupedIntentSource()
	r, err := applyMeterIntent(t, s, groupPlacementRequest)
	if err != nil {
		t.Fatal(err)
	}
	assertOneUndo(t, s, r)
	timelineSourceHas(t, r.Source, "place take vox voice-2 ", "place ambient far room-2 ", "place repeat vox voice ", "place distant far room ", "clip voice-2 raw ", "clip room-2 raw ", `warp = "16500:25800,475200:600000"`)
	if strings.Count(string(r.Source), `warp_guide = "voice-2"`) != 2 || strings.Count(string(r.Source), "gain=-3dB") != 2 || strings.Count(string(r.Source), "warp = ") != 1 {
		t.Fatal(string(r.Source))
	}
	score, ds := notation.Parse([]byte(s))
	if score == nil {
		t.Fatal(ds)
	}
	clips := edits.WarpCandidates(score, "clip:voice")
	places := edits.WarpCandidates(score, "placement:take")
	if len(clips) != 1 || clips[0].Name() != "room" || len(places) != 1 || places[0].Name() != "ambient" {
		t.Fatal(clips, places)
	}
	// Two placements can refer to exactly the same original clip.
	shared := strings.Replace(s, "ambient far room ", "ambient far voice ", 1)
	both, err := applyMeterIntent(t, shared, groupPlacementRequest)
	if err != nil {
		t.Fatal(err)
	}
	timelineSourceHas(t, both.Source, "place take vox voice-2 ", "place ambient far voice-3 ")
}

func TestWarpGroupEditRefusals(t *testing.T) {
	src := groupedIntentSource()
	for _, tc := range []struct{ label, source, op, want string }{
		{"missing", src, strings.Replace(groupClipRequest, "room", "missing", 1), "unknown clip"},
		{"duplicate", src, strings.Replace(groupClipRequest, `"room"`, `"room","room"`, 1), "only once"},
		{"self", src, strings.Replace(groupClipRequest, `"room"`, `"voice"`, 1), "only once"},
		{"wrong kind", src, strings.Replace(groupPlacementRequest, "ambient", "line", 1), "audio clip"},
		{"unaligned", src, strings.Replace(groupPlacementRequest, "ambient", "distant", 1), "start and offset"},
		{"offset", strings.Replace(src, "room { at = 0ticks", "room { offset = 2frames at = 0ticks", 1), groupPlacementRequest, "start and offset"},
		{"different lengths", strings.Replace(src, "end=475200frames", "end=475199frames", 1), groupClipRequest, "trimmed length"},
		{"different direction", strings.Replace(src, "gain=-3dB", "gain=-3dB reverse=on", 1), groupClipRequest, "direction"},
		{"different map", strings.Replace(src, "gain=-3dB", `gain=-3dB warp="475200:501000"`, 1), groupClipRequest, "different timing"},
		{"fade", strings.Replace(src, "fade_out=200frames", "fade_out=274000frames", 1), strings.Replace(groupClipRequest, "600000", "270000", 1), "fades on clip room"},
		{"placement end", strings.Replace(src, "distant far room {", "distant far room { offset=402000frames", 1), strings.Replace(groupClipRequest, "600000", "270000", 1), "placement distant"},
		{"unlink single", src, `{"kind":"warpclip","entity":"clip:voice","map":"unlink"}`, "saved warp group"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			_, err := applyMeterIntent(t, tc.source, tc.op)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q: %v", tc.want, err)
			}
		})
	}
}

func TestWarpGroupMultipleScoreFiles(t *testing.T) {
	s := groupedIntentSource()
	before, rest, _ := strings.Cut(s, "clip room")
	peer, timeline, _ := strings.Cut("clip room"+rest, "track far")
	crlf := func(s string) []byte { return []byte(strings.ReplaceAll(s, "\n", "\r\n")) }
	files := []notation.SourceFile{{Path: "main.cicada", Source: []byte(before)}, {Path: "other.cicada", Source: crlf(peer)}, {Path: "timeline.cicada", Source: crlf("track far" + timeline)}}
	compiler := multiFileCompiler{path: files[0].Path, files: files}
	for _, local := range []bool{false, true} {
		in := &edits.WarpClip{Entity: "clip:voice", Link: []string{"room"}, Map: "475200:515000"}
		if local {
			in.Entity = "placement:take"
			in.Link = []string{"ambient"}
		}
		env := edits.Envelope{Version: edits.EnvelopeVersion, Intents: []edits.Intent{in}}
		r, err := edits.Apply(files[0].Source, env, edits.Options{Compiler: compiler, Path: files[0].Path, Edition: 2, Sources: files, ParseProject: compiler.parse})
		if err != nil {
			t.Fatal(err)
		}
		target := 1
		if local {
			target = 2
		}
		if !local && (!bytes.Contains(r.Source, []byte(`warp_guide = "voice"`)) || !bytes.Contains(r.Source, []byte(`warp = "475200:515000"`))) {
			t.Fatal(string(r.Source))
		}
		if local && !slices.Equal(r.Source, files[0].Source) {
			t.Fatal("modified shared clips")
		}
		if len(r.Files) != 1 || r.Files[0].Path != files[target].Path || !bytes.Equal(r.Files[0].Before, files[target].Source) {
			t.Fatal("wrong changes", r.Files)
		}
		out := string(r.Files[0].After)
		if strings.Contains(strings.ReplaceAll(out, "\r\n", ""), "\n") || !strings.Contains(out, "warp_guide") {
			t.Fatal(out)
		}
	}
}
