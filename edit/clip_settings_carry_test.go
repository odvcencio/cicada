package edit_test

import (
	"fmt"
	"testing"

	"m31labs.dev/cicada/project"
)

// carrySource has a clip with every new field and a placement with gain and offset.
func carrySource(reverse bool, offset string) string {
	clip := "clip voice raw { start=4800frames end=480000frames gain=-2dB fade_in=240frames fade_out=480frames fade_in_shape=power fade_out_shape=smooth"
	if reverse {
		clip += " reverse=on"
	}
	clip += " }"
	extra := " gain = -3dB"
	if offset != "" {
		extra += " offset = " + offset
	}
	return fmt.Sprintf(`cicada 2
tempo 120
asset raw "voice.wav" { sha256="aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" format=wav frames=480000 rate=48000Hz channels=1 }
%s
track vox audio {}
arrange {
  place take vox voice { at = @1.1.1 length = 3bars%s }
}
`, clip, extra)
}

func TestTimelineCutKeepsClipAndPlacementSettings(t *testing.T) {
	const insert = `{"kind":"edittimelinetime","action":"insert","bar":2,"bars":1}`
	// One bar is 96000 frames at 120 bpm and 48 kHz.
	for _, tc := range []struct {
		name            string
		reverse         bool
		offset          string
		clip            string
		placement       string
		start, end, off int64 // the second half's plan entry
	}{
		{"forward", false, "", "clip voice-2 raw { start = 100800frames end = 480000frames gain = -2dB fade_in = 0frames fade_out = 480frames fade_out_shape = smooth }", "place take-2 vox voice-2 { at = @3.1.1 length = 7680ticks gain = -3dB }", 100800, 480000, 0},
		{"forward with offset", false, "2400frames", "clip voice-2 raw { start = 103200frames end = 480000frames gain = -2dB fade_in = 0frames fade_out = 480frames fade_out_shape = smooth }", "place take-2 vox voice-2 { at = @3.1.1 length = 7680ticks gain = -3dB offset = 0frames }", 103200, 480000, 0},
		{"reverse", true, "", "clip voice-2 raw { start = 4800frames end = 384000frames gain = -2dB fade_in = 0frames fade_out = 480frames fade_out_shape = smooth reverse = on }", "place take-2 vox voice-2 { at = @3.1.1 length = 7680ticks gain = -3dB }", 0, 379200, 0},
		{"reverse with offset", true, "2400frames", "clip voice-2 raw { start = 4800frames end = 381600frames gain = -2dB fade_in = 0frames fade_out = 480frames fade_out_shape = smooth reverse = on }", "place take-2 vox voice-2 { at = @3.1.1 length = 7680ticks gain = -3dB offset = 0frames }", 0, 376800, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := carrySource(tc.reverse, tc.offset)
			result, err := applyMeterIntent(t, before, insert)
			if err != nil {
				t.Fatal(err)
			}
			timelineSourceHas(t, result.Source, tc.clip, tc.placement)
			// The first half keeps its clip, gain and offset as they were.
			want := "place take vox voice { at = @1.1.1 length = 3840ticks gain = -3dB"
			if tc.offset != "" {
				want += " offset = " + tc.offset
			}
			timelineSourceHas(t, result.Source, want)
			// The clip table: the second half's clip plays the audio the original
			// placement would have played from the cut onwards.
			plan, err := project.ClipPlan(timelineProject(t, result.Source))
			if err != nil {
				t.Fatal(err)
			}
			got := plan[1]
			if got.Clip != "voice-2" || got.StartFrame != tc.start || got.EndFrame != tc.end || got.FadeInFrames != 0 || got.FadeInShape != 0 || got.FadeOutShape != 2 || got.Reverse != tc.reverse {
				t.Fatalf("second half plan entry %+v", got)
			}
			// Clip and placement settings survive a second cut.
			if _, err := applyMeterIntent(t, string(result.Source), `{"kind":"edittimelinetime","action":"insert","bar":4,"bars":1}`); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCopyPlacementKeepsGainAndOffset(t *testing.T) {
	result, err := applyMeterIntent(t, carrySource(true, "2400frames"), `{"kind":"copyplacement","entity":"placement:take","name":"take-b","settings":{"at":"@5.1.1"}}`)
	if err != nil {
		t.Fatal(err)
	}
	timelineSourceHas(t, result.Source, "place take-b vox voice { at = @5.1.1 length = 3bars gain = -3dB offset = 2400frames }", "reverse=on")
}
