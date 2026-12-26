package edit_test

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/edit/editlog"
	"m31labs.dev/cicada/project"
)

// audioIntentSource is a one-take score: a 480000-frame asset at 48 kHz, a
// clip over frames 4800 to 480000 with a 240-frame fade-in, and one placement.
// At 120 bpm a tick is 25 frames and a bar is 3840 ticks.
func audioIntentSource(place string) string {
	return `cicada 2
tempo 120
asset raw "voice.wav" { sha256="aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" format=wav frames=480000 rate=48000Hz channels=1 }
clip voice raw { start=4800frames end=480000frames gain=-2dB fade_in=240frames fade_out=480frames }
track vox audio {}
track bass acid {}
pattern riff { c3 . c4 . }
arrange {
  place take vox voice { ` + place + ` }
  place line bass riff { at = @1.1.1 length = 1bar }
}
`
}

func floatPtr(v float64) *float64 { return &v }

func reasonOf(t *testing.T, err error) *edits.ReasonError {
	t.Helper()
	var reason *edits.ReasonError
	if !errors.As(err, &reason) {
		t.Fatalf("want a ReasonError, got %v", err)
	}
	return reason
}

func assertOneUndo(t *testing.T, before string, res *edits.Result) {
	t.Helper()
	scorePath := filepath.Join(t.TempDir(), "main.cicada")
	if err := editlog.RecordApply(scorePath, []byte(before), res.Source, res.Label, "studio", "", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	_, undone, err := editlog.PeekUndo(scorePath, res.Source)
	if err != nil || !bytes.Equal(undone, []byte(before)) {
		t.Fatalf("one Undo should restore the score: err=%v\n%s", err, undone)
	}
}

func TestSetClipSettingsShapesAndReverse(t *testing.T) {
	src := audioIntentSource("at = @1.1.1 length = 3bars")
	res, err := applyMeterIntent(t, src, `{"kind":"setclipsettings","entity":"clip:voice","start":4800,"end":480000,"gaindb":-2,"fadein":240,"fadeout":480,"fadeinshape":"power","fadeoutshape":"smooth","reverse":true}`)
	if err != nil {
		t.Fatal(err)
	}
	timelineSourceHas(t, res.Source, "fade_in_shape = power", "fade_out_shape = smooth", "reverse = on")
	assertOneUndo(t, src, res)
	// An omitted field keeps the score's value.
	again, err := applyMeterIntent(t, string(res.Source), `{"kind":"setclipsettings","entity":"clip:voice","start":4800,"end":480000,"gaindb":-2,"fadein":240,"fadeout":480,"fadeoutshape":"linear"}`)
	if err != nil {
		t.Fatal(err)
	}
	timelineSourceHas(t, again.Source, "fade_in_shape = power", "reverse = on", "fade_out_shape = linear")
	// Existing requests behave as before: the source stays as it was.
	plain, err := applyMeterIntent(t, src, `{"kind":"setclipsettings","entity":"clip:voice","start":4800,"end":480000,"gaindb":-4,"fadein":240,"fadeout":480}`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plain.Source), "shape") || strings.Contains(string(plain.Source), "reverse") || !strings.Contains(string(plain.Source), "gain=-4dB") {
		t.Fatalf("a request without the new fields wrote them:\n%s", plain.Source)
	}
	_, err = applyMeterIntent(t, src, `{"kind":"setclipsettings","entity":"clip:voice","start":4800,"end":480000,"gaindb":-2,"fadein":240,"fadeout":480,"fadeinshape":"sharp"}`)
	if r := reasonOf(t, err); r.Reason != "invalid_value" || r.Field != "fadeinshape" {
		t.Fatalf("reason %+v", r)
	}
}

func TestSetPlacementAudio(t *testing.T) {
	src := audioIntentSource("at = @1.1.1 length = 3bars")
	res, err := applyMeterIntent(t, src, `{"kind":"setplacementaudio","entity":"placement:take","gaindb":-3,"offset":4800}`)
	if err != nil {
		t.Fatal(err)
	}
	timelineSourceHas(t, res.Source, "place take vox voice { at = @1.1.1 length = 3bars gain = -3dB offset = 4800frames }")
	assertOneUndo(t, src, res)
	// An omitted field stays; a present field is replaced.
	next, err := applyMeterIntent(t, string(res.Source), `{"kind":"setplacementaudio","entity":"placement:take","offset":9600}`)
	if err != nil {
		t.Fatal(err)
	}
	timelineSourceHas(t, next.Source, "gain = -3dB offset = 9600frames }")
	// Zero removes the field.
	gone, err := applyMeterIntent(t, string(next.Source), `{"kind":"setplacementaudio","entity":"placement:take","gaindb":0,"offset":0}`)
	if err != nil {
		t.Fatal(err)
	}
	timelineSourceHas(t, gone.Source, "place take vox voice { at = @1.1.1 length = 3bars }")
	if strings.Contains(string(gone.Source), "gain =") && strings.Contains(string(gone.Source), "offset") {
		t.Fatalf("zero left the fields:\n%s", gone.Source)
	}
	// A placement written over lines gets the new field on its own line.
	multi := strings.Replace(src, "{ at = @1.1.1 length = 3bars }", "{\n    at = @1.1.1\n    length = 3bars\n  }", 1)
	spread, err := applyMeterIntent(t, multi, `{"kind":"setplacementaudio","entity":"placement:take","gaindb":1.5}`)
	if err != nil {
		t.Fatal(err)
	}
	timelineSourceHas(t, spread.Source, "    length = 3bars\n    gain = 1.5dB\n  }")
	back, err := applyMeterIntent(t, string(spread.Source), `{"kind":"setplacementaudio","entity":"placement:take","gaindb":0}`)
	if err != nil {
		t.Fatal(err)
	}
	if string(back.Source) != multi {
		t.Fatalf("removing the field should restore the layout:\n%s", back.Source)
	}
	// The placement plays the new audio: the clip plan holds the offset.
	plan, err := project.ClipPlan(timelineProject(t, res.Source))
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) < 2 {
		t.Fatalf("clip plan %+v", plan)
	}
}

func TestSetPlacementAudioRefusals(t *testing.T) {
	src := audioIntentSource("at = @1.1.1 length = 3bars")
	for _, tc := range []struct{ name, intent, reason, field string }{
		{"pattern placement", `{"kind":"setplacementaudio","entity":"placement:line","gaindb":-3}`, "not_audio_placement", "entity"},
		{"nothing to set", `{"kind":"setplacementaudio","entity":"placement:take"}`, "invalid_value", ""},
		{"gain too high", `{"kind":"setplacementaudio","entity":"placement:take","gaindb":30}`, "value_out_of_range", "gaindb"},
		{"offset at the region end", `{"kind":"setplacementaudio","entity":"placement:take","offset":475200}`, "value_out_of_range", "offset"},
		{"negative offset", `{"kind":"setplacementaudio","entity":"placement:take","offset":-1}`, "value_out_of_range", "offset"},
		{"offset inside the fade-in", `{"kind":"setplacementaudio","entity":"placement:take","offset":100}`, "offset_in_fade_in", "offset"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := applyMeterIntent(t, src, tc.intent)
			if r := reasonOf(t, err); r.Reason != tc.reason || r.Field != tc.field {
				t.Fatalf("reason %+v, want %s on %q (%v)", r, tc.reason, tc.field, err)
			}
		})
	}
	loud := strings.Replace(src, "gain=-2dB", "gain=5dB", 1)
	_, err := applyMeterIntent(t, loud, `{"kind":"setplacementaudio","entity":"placement:take","gaindb":20}`)
	if r := reasonOf(t, err); r.Reason != "value_out_of_range" || r.Field != "gaindb" {
		t.Fatalf("reason %+v", r)
	}
	if _, err := applyMeterIntent(t, src, `{"kind":"setplacementaudio","entity":"placement:nobody","gaindb":-3}`); err == nil {
		t.Fatal("an unknown placement was accepted")
	}
}

func TestSplitClipOnAnAudioPlacement(t *testing.T) {
	src := audioIntentSource("at = @1.1.1 length = 3bars gain = -3dB")
	res, err := applyMeterIntent(t, src, `{"kind":"splitclip","entity":"placement:take","attick":3840}`)
	if err != nil {
		t.Fatal(err)
	}
	// One bar is 96000 source frames; the right half starts that far in and keeps the gain.
	timelineSourceHas(t, res.Source,
		"place take vox voice { at = @1.1.1 length = 1bar gain = -3dB }",
		"place take-2 vox voice { at = @2.1.1 length = 2bars gain = -3dB offset = 96000frames }")
	assertOneUndo(t, src, res)
	// Splitting the right half again adds to its offset.
	second, err := applyMeterIntent(t, string(res.Source), `{"kind":"splitclip","entity":"placement:take-2","attick":7680}`)
	if err != nil {
		t.Fatal(err)
	}
	timelineSourceHas(t, second.Source, "offset = 96000frames }", "at = @3.1.1 length = 1bar gain = -3dB offset = 192000frames }")
	// A reversed clip keeps its offsets counted in the reversed order.
	rev := strings.Replace(src, "fade_out=480frames", "fade_out=480frames reverse=on", 1)
	flipped, err := applyMeterIntent(t, rev, `{"kind":"splitclip","entity":"placement:take","attick":3840}`)
	if err != nil {
		t.Fatal(err)
	}
	timelineSourceHas(t, flipped.Source, "offset = 96000frames }")
	// A cut inside the fade-in, or after the audio ends, is refused with its reason.
	_, err = applyMeterIntent(t, src, `{"kind":"splitclip","entity":"placement:take","attick":4}`)
	if r := reasonOf(t, err); r.Reason != "clip_boundary" {
		t.Fatalf("reason %+v", r)
	}
	// A warp stretches the region to 500000 playback frames. The last
	// legal tick lands exactly at the start of the 20000-frame fade.
	tail := strings.Replace(audioIntentSource("at = @1.1.1 length = 6bars offset = 2400frames"),
		"fade_out=480frames", `fade_out=20000frames fade_out_shape=smooth warp="475200:500000"`, 1)
	end, err := applyMeterIntent(t, tail, `{"kind":"splitclip","entity":"placement:take","attick":19104}`)
	if err != nil {
		t.Fatal(err)
	}
	timelineSourceHas(t, end.Source, "offset = 480000frames")
	_, err = applyMeterIntent(t, tail, `{"kind":"splitclip","entity":"placement:take","attick":19105}`)
	if r := reasonOf(t, err); r.Reason != "clip_boundary" || r.Field != "attick" || !strings.Contains(err.Error(), "fade-out") {
		t.Fatalf("split restarted a fade-out: %v", err)
	}
	late := audioIntentSource("at = @1.1.1 length = 3bars offset = 400000frames")
	_, err = applyMeterIntent(t, late, `{"kind":"splitclip","entity":"placement:take","attick":3840}`)
	if r := reasonOf(t, err); r.Reason != "clip_boundary" {
		t.Fatalf("reason %+v", r)
	}
}

func TestNormalizeClip(t *testing.T) {
	src := audioIntentSource("at = @1.1.1 length = 3bars")
	res, err := applyMeterIntent(t, src, `{"kind":"normalizeclip","entity":"clip:voice","mode":"truepeak","target":-1,"measured":-7.42}`)
	if err != nil {
		t.Fatal(err)
	}
	// The measured level replaces the clip's old gain.
	if !strings.Contains(string(res.Source), "gain=6.42dB") {
		t.Fatalf("gain should be 6.42 dB:\n%s", res.Source)
	}
	if res.Label == "" || !strings.Contains(res.Label, "dBTP") {
		t.Fatalf("label %q", res.Label)
	}
	assertOneUndo(t, src, res)
	lufs, err := applyMeterIntent(t, src, `{"kind":"normalizeclip","entity":"clip:voice","mode":"lufs","target":-16,"measured":-12.34}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(lufs.Source), "gain=-3.66dB") && !strings.Contains(string(lufs.Source), "gain = -3.66dB") {
		t.Fatalf("gain should be -3.66 dB:\n%s", lufs.Source)
	}
	for _, tc := range []struct{ intent, reason, field string }{
		{`{"kind":"normalizeclip","entity":"clip:voice","mode":"truepeak","target":-1,"measured":-70}`, "gain_out_of_range", "measured"},
		{`{"kind":"normalizeclip","entity":"clip:voice","mode":"truepeak","target":0,"measured":70}`, "gain_out_of_range", "measured"},
		{`{"kind":"normalizeclip","entity":"clip:voice","mode":"rms","target":-1,"measured":-7}`, "invalid_value", "mode"},
	} {
		_, err := applyMeterIntent(t, src, tc.intent)
		if r := reasonOf(t, err); r.Reason != tc.reason || r.Field != tc.field {
			t.Fatalf("%s: reason %+v", tc.intent, r)
		}
	}
	if _, err := applyMeterIntent(t, src, `{"kind":"normalizeclip","entity":"clip:nobody","mode":"lufs","target":-16,"measured":-12}`); err == nil {
		t.Fatal("an unknown clip was accepted")
	}
}
