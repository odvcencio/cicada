package edit_test

import (
	"strings"
	"testing"
)

func TestSplitLinkedWarpGroup(t *testing.T) {
	base := strings.Replace(groupedIntentSource(), "at = 0ticks length = 1bar", "at = 0ticks length = 1bar gain = -2dB", 1)
	base = strings.ReplaceAll(base, "\n", "\r\n")
	warp, err := applyMeterIntent(t, base, groupClipRequest)
	if err != nil {
		t.Fatal(err)
	}
	s := string(warp.Source)
	const split = `{"kind":"splitclip","entity":"placement:ambient","attick":960,"linked":true}`
	change, err := applyMeterIntent(t, s, split)
	if err != nil {
		t.Fatal(err)
	}
	got := string(change.Source)
	timelineSourceHas(t, change.Source,
		"place take-2 vox voice { at = @1.2.1", "place ambient-2 far room { at = @1.2.1",
		"gain = -2dB offset = 24000frames", "place repeat vox voice { at = 2bars length = 1bar }",
		"place distant far room { at = 2bars length = 1bar }")
	if strings.Count(got, "offset = 24000frames") != 2 || strings.Contains(strings.ReplaceAll(got, "\r\n", ""), "\n") || strings.Count(got, `warp_guide = "voice"`) != 2 {
		t.Fatal(got)
	}
	assertOneUndo(t, s, change)
	next, err := applyMeterIntent(t, got, `{"kind":"splitclip","entity":"placement:take-2","attick":1920,"linked":true}`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(next.Source), "offset = 48000frames") != 2 {
		t.Fatal(string(next.Source))
	}
	assertOneUndo(t, got, next)
	only, err := applyMeterIntent(t, s, `{"kind":"splitclip","entity":"placement:take","attick":960}`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(only.Source), "ambient-2") || strings.Count(string(only.Source), "offset = 24000frames") != 1 {
		t.Fatal(string(only.Source))
	}
}

func TestSplitLinkedRefusesUnsafeCut(t *testing.T) {
	s := groupedIntentSource()
	linked, err := applyMeterIntent(t, s, groupClipRequest)
	if err != nil {
		t.Fatal(err)
	}
	src := string(linked.Source)
	for _, tc := range []struct{ name, score, query, reason string }{
		{"unlinked", s, `{"kind":"splitclip","entity":"placement:take","attick":960,"linked":true}`, "phase-locked"},
		{"pattern", src, `{"kind":"splitclip","entity":"placement:line","attick":960,"linked":true}`, "phase-locked"},
		{"other fade", src, `{"kind":"splitclip","entity":"placement:ambient","attick":5,"linked":true}`, "fade-in"},
		{"offset", strings.Replace(src, "0ticks length = 1bar", "0ticks offset = 510frames length = 1bar", 1), `{"kind":"splitclip","entity":"placement:take","attick":960,"linked":true}`, "start and offset"},
		{"short", strings.Replace(src, "0ticks length = 1bar", "0ticks length = 480ticks", 1), `{"kind":"splitclip","entity":"placement:take","attick":960,"linked":true}`, "outside placement ambient"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := applyMeterIntent(t, tc.score, tc.query)
			if err == nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("want %s, got %v", tc.reason, err)
			}
		})
	}
}
