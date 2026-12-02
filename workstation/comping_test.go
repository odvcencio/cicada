package main

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/workstation/control"
	"m31labs.dev/gosx"
)

func TestCompCrossfadeBadgesAndSummaryStrip(t *testing.T) {
	meterMap, err := seq.NewMeterMap([]seq.MeterChange{{Meter: seq.Meter{Beats: 4, Unit: 4}}})
	if err != nil {
		t.Fatal(err)
	}
	bar := meterMap.BarTicks(0)
	xf15 := 15.0
	xf30 := 30.0
	lanes := []vocalLane{
		{ID: "take-1", Label: "Take 1", Start: 0, End: 4 * bar},
		{ID: "take-2", Label: "Take 2", Start: 0, End: 4 * bar},
		{ID: "take-3", Label: "Take 3", Start: bar, End: 3 * bar},
	}
	colors := compTakeColorMap(lanes)
	if colors["take-1"] == colors["take-2"] || colors["take-2"] == colors["take-3"] {
		t.Fatalf("expected distinct lane color indices, got %+v", colors)
	}
	comps := []vocalCompProjection{{
		Track: "vox",
		Segments: []control.VocalPhrase{
			{Take: "take-1", Start: 0, End: bar, GainDB: -1.5},
			{Take: "take-2", Start: bar, End: 2 * bar, GainDB: 0, CrossfadeMS: &xf15},
			{Take: "take-3", Start: 2 * bar, End: 4 * bar, GainDB: 2.0, CrossfadeMS: &xf30},
		},
	}}
	badges := compCrossfadeBadges(comps[0].Segments, 4*bar)
	if len(badges) != 2 {
		t.Fatalf("expected 2 join crossfade badges, got %d", len(badges))
	}
	if badges[0].Tick != bar || badges[0].CrossfadeMS != 15 || badges[0].LeftTake != "take-1" || badges[0].RightTake != "take-2" {
		t.Fatalf("unexpected first badge: %+v", badges[0])
	}
	if badges[1].Tick != 2*bar || badges[1].CrossfadeMS != 30 {
		t.Fatalf("unexpected second badge: %+v", badges[1])
	}

	stripHTML := gosx.RenderHTML(compSummaryStripRow(meterMap, "vox", lanes, comps, colors, 4*bar))
	for _, want := range []string{
		`class="vocal-comp-region"`,
		`data-comp-color="0"`,
		`data-comp-color="1"`,
		`data-comp-color="2"`,
		`data-vocal-xfade-badge="take-2"`,
		`⇄ 15ms`,
		`⇄ 30ms`,
		`data-vocal-swipe-ghost`,
		`3 phrases`,
	} {
		if !strings.Contains(stripHTML, want) {
			t.Errorf("summary strip missing %q: %s", want, stripHTML)
		}
	}
	if strings.Contains(stripHTML, `vocal-comp-audition`) {
		t.Errorf("audition button must stay in summary pills, not over vocal-comp-region: %s", stripHTML)
	}

	barHTML := gosx.RenderHTML(compQuickCrossfadeBar(15, false))
	for _, want := range []string{
		`data-vocal-xfade-readout`,
		`15 ms`,
		`data-vocal-xfade-preset="15" aria-pressed="true"`,
		`data-vocal-xfade-step="-5"`,
		`data-vocal-xfade-step="5"`,
		`data-vocal-xfade-apply`,
	} {
		if !strings.Contains(barHTML, want) {
			t.Errorf("quick crossfade bar missing %q: %s", want, barHTML)
		}
	}
}

func TestCompCycleTakeAndSwipeSelectionMath(t *testing.T) {
	meterMap, err := seq.NewMeterMap([]seq.MeterChange{{Meter: seq.Meter{Beats: 3, Unit: 4}}})
	if err != nil {
		t.Fatal(err)
	}
	bar := meterMap.BarTicks(0)
	step := meterMap.BeatTicks(0) / 4
	lanes := []vocalLane{
		{ID: "take-1", Label: "Take 1", Start: 0, End: 4 * bar},
		{ID: "take-2", Label: "Take 2", Start: bar, End: 3 * bar},
		{ID: "take-3", Label: "Take 3", Start: 0, End: 4 * bar},
	}

	// Swipe right-to-left across a partial lane clamps cleanly to lane bounds.
	r := compSwipeSelection(2*bar, bar/2, lanes[1].Start, lanes[1].End, 4*bar, step)
	if r.Start != bar || r.End != 2*bar {
		t.Fatalf("swipe clamped range = %+v, want [%d, %d]", r, bar, 2*bar)
	}

	// Cycling forward (]) moves take-1 -> take-2 (clamped to take-2) -> take-3 -> take-1.
	nextID, nextRange, ok := compCycleTake(lanes, "take-1", control.VocalRange{Start: 0, End: 2 * bar}, 4*bar, 1)
	if !ok || nextID != "take-2" || nextRange.Start != bar || nextRange.End != 2*bar {
		t.Fatalf("cycle ] from take-1: ok=%v id=%s range=%+v", ok, nextID, nextRange)
	}
	nextID, nextRange, ok = compCycleTake(lanes, "take-2", nextRange, 4*bar, 1)
	if !ok || nextID != "take-3" || nextRange.Start != bar || nextRange.End != 2*bar {
		t.Fatalf("cycle ] from take-2: ok=%v id=%s range=%+v", ok, nextID, nextRange)
	}
	// Cycling backward ([) wraps take-1 -> take-3.
	prevID, prevRange, ok := compCycleTake(lanes, "take-1", control.VocalRange{Start: bar, End: 2 * bar}, 4*bar, -1)
	if !ok || prevID != "take-3" || prevRange.Start != bar || prevRange.End != 2*bar {
		t.Fatalf("cycle [ from take-1: ok=%v id=%s range=%+v", ok, prevID, prevRange)
	}
}
