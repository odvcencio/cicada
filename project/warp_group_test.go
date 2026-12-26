package project

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/limits"
)

const roomGroupSource = `clip room a { start = 3000frames end = 45000frames warp_guide = "close" fade_out = 81000frames }
clip close a { end = 42000frames warp = "8000:13500,42000:90000" warp_guide = "close" }
clip other a { end = 42000frames }`

func TestWarpGroupRoundTrip(t *testing.T) {
	p, ds := clipPlanProject(t, clipPlanSource(roomGroupSource, " place room-play vox room { at = 0ticks length = 480ticks offset = 81000frames }"))
	if p == nil || hasErrors(ds) {
		t.Fatal(ds)
	}
	room, close := p.Clips[0], p.Clips[1]
	if room.WarpGuide != "close" || room.Warp != close.Warp || close.WarpGuide != "close" || room.PlaybackFrames() != 90000 {
		t.Fatal(room, close)
	}
	group := ClipWarpGroup(p, room)
	if len(group) != 2 || group[0].Name != "close" || group[1].Name != "room" || len(ClipWarpGroup(p, p.Clips[2])) != 1 {
		t.Fatal(group)
	}
	src, err := ToSource(p)
	if err != nil || bytes.Count(src, []byte("warp = ")) != 1 || bytes.Count(src, []byte(`warp_guide = "close"`)) != 2 {
		t.Fatal(string(src), err)
	}
	again, ds := clipPlanProject(t, string(src))
	if again == nil || hasErrors(ds) {
		t.Fatal(ds)
	}
	a, err := CanonicalJSON(p)
	if err != nil {
		t.Fatal(err)
	}
	b, err := CanonicalJSON(again)
	if err != nil || !bytes.Equal(a, b) {
		t.Fatal("warp group lost in score round trip", err)
	}
	decoded, err := DecodeJSON(a)
	if err != nil || decoded.Clips[0].WarpGuide != "close" || decoded.Clips[0].Warp != close.Warp {
		t.Fatal("warp group lost in project round trip", err)
	}
	decoded.Clips[0].Warp = "42000:91000"
	if err := validateAudioProject(decoded); err == nil {
		t.Fatal("accepted contradictory group timing in project")
	}
}

func TestWarpGroupRefusals(t *testing.T) {
	const guide = `clip guide a { warp = "48000:61000" warp_guide = "guide" }`
	const follower = `clip follow a { warp_guide = "guide" }`
	rate := `asset b "b.wav" { sha256 = "` + clipPlanHash + `" format = wav frames = 48000 rate = 44100Hz channels = 1 }`
	for _, tc := range []struct{ name, source, want string }{
		{"empty", `clip guide a { warp_guide = "" }`, "quoted"},
		{"missing", follower, "guide"},
		{"solo", guide, "aligned clips"},
		{"no-map", `clip guide a { warp_guide = "guide" }` + "\n" + follower, "map"},
		{"own-map", guide + "\n" + `clip follow a { warp_guide = "guide" warp = "48000:60000" }`, "guide"},
		{"direction", guide + "\n" + `clip follow a { warp_guide = "guide" reverse = on }`, "direction"},
		{"length", guide + "\n" + `clip follow a { warp_guide = "guide" start = 1frames }`, "length"},
		{"rate", rate + "\n" + guide + "\n" + `clip follow b { warp_guide = "guide" }`, "rate"},
		{"cycle", `clip guide a { warp_guide = "follow" }
clip follow a { warp_guide = "guide" }`, "guide"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, ds := clipPlanProject(t, clipPlanSource(tc.source, ""))
			for _, d := range ds {
				if d.Severity == "error" && d.Code == "CICADA-CLIP-RANGE" && strings.Contains(d.Message, tc.want) && d.Position.Line > 0 {
					return
				}
			}
			t.Fatalf("missing diagnostic with %q: %v", tc.want, ds)
		})
	}
	group := guide
	for i := 0; i < limits.NativeMaxTracks; i++ {
		group += fmt.Sprintf("\nclip mic%d a { warp_guide = \"guide\" }", i)
		if i == limits.NativeMaxTracks-2 {
			if _, ds := clipPlanProject(t, clipPlanSource(group, " place g vox guide { at = 0ticks length = 480ticks }")); hasErrors(ds) {
				t.Fatal("maximum group", ds)
			}
		}
	}
	if _, ds := clipPlanProject(t, clipPlanSource(group, " place g vox guide { at = 0ticks length = 480ticks }")); !hasErrors(ds) {
		t.Fatal("accepted oversized group")
	}
}
