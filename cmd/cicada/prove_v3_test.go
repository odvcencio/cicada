package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// third-harmonic voice: sine(pitch)*0.05 + sine(pitch*3), the fundamental 26 dB
// under the third harmonic.
const proveThirdHarmonicVoice = `cicada 2
title "third harmonic"
tempo 100
key c major
seed 2026
instrument v {
  voice poly {
    let e = adsr(gate, 5ms, 100ms, 0.8, 80ms)
    out = (sine(pitch) * 0.05 + sine(pitch * 3)) * e * velocity * 0.2
  }
}
track keys v { level = -6dB }
`

func proveThirdHarmonicScore(pattern string) string {
	return proveThirdHarmonicVoice + "pattern p notes {\n  gate = 90%\n  " + pattern + "\n}\nscene s { keys = p }\nsong { s*4 }\n"
}

// A note whose third harmonic is 26 dB over its fundamental fails when it plays
// alone; the same voice in triads and fourths is shared on every note, so the
// track is not measured and not proved, and --unmeasured accepts it and lists it.
func TestProveThirdHarmonicVoiceFailsAloneAndIsNotMeasuredInChords(t *testing.T) {
	code, doc, out := proveJSON(t, proveScorePath("third_harmonic_alone.cicada"))
	if code != 3 {
		t.Fatalf("alone: exit %d\n%s", code, out)
	}
	if row := doc.row(t, "pitch.loudest_is_written", "keys"); row.Proved || row.Failed == 0 || row.Shared != 0 || row.State != "measured" {
		t.Errorf("alone: %+v, want failed notes and none shared", row)
	}
	for _, name := range []string{"third_harmonic_triads.cicada", "third_harmonic_fourths.cicada"} {
		path := proveScorePath(name)
		code, doc, out := proveJSON(t, path)
		if code != 3 {
			t.Fatalf("%s: exit %d\n%s", name, code, out)
		}
		row := doc.row(t, "pitch.loudest_is_written", "keys")
		if row.State != "not_measured" || row.Measured != 0 || row.Shared == 0 || row.SharePercent != nil || row.Proved || len(row.Witnesses) != 1 {
			t.Errorf("%s: %+v, want every note shared, not_measured, no share", name, row)
		}
		if !strings.Contains(row.Witnesses[0].Message, "none of its") || !strings.Contains(row.Witnesses[0].Message, "could be judged for this statement") || !strings.Contains(row.Witnesses[0].Message, "or name the track in --unmeasured") {
			t.Errorf("%s: witness = %q", name, row.Witnesses[0].Message)
		}
		code, doc, out = proveJSON(t, path, "--unmeasured", "keys")
		if code != 0 || !doc.Proved || len(doc.Declared.Unmeasured) != 1 || doc.Declared.Unmeasured[0] != "keys" {
			t.Errorf("%s --unmeasured keys: exit %d\n%s", name, code, out)
		}
	}
}

// After a ringing note a fifth above, the third harmonic is the harmonic of the
// ringing note too: the note is shared, never passed.
func TestProveThirdHarmonicAfterARingingFifthIsShared(t *testing.T) {
	path := proveTempScore(t, proveThirdHarmonicScore("g4 - - - c4 - - -"))
	code, doc, out := proveJSON(t, path)
	if code != 3 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	row := doc.row(t, "pitch.loudest_is_written", "keys")
	if row.Shared != 8 || row.Measured-row.Failed != 0 {
		t.Errorf("row = %+v, want the 8 C4 notes shared and none passed", row)
	}
}

// The inharmonic partial at 4.37 times the note behind a 5 ms release on a fast
// arpeggio is not explained by the notes before it: not proved at the default tail.
func TestProveInharmonicArpIsNotProvedAtTheDefaultTail(t *testing.T) {
	for _, name := range []string{"inharmonic_arp_dry.cicada", "inharmonic_arp.cicada"} {
		code, doc, out := proveJSON(t, proveScorePath(name))
		if code != 3 || doc.Proved {
			t.Errorf("%s: exit %d\n%s", name, code, out)
			continue
		}
		if g := doc.guarantee(t, "pitch.harmonic_partials"); g.Proved || g.Failed == 0 {
			t.Errorf("%s: pitch.harmonic_partials = %+v", name, g)
		}
	}
}

// The sync lead on a fifths-and-octaves hook is not proved at the default tail.
func TestProveSyncLeadHookIsNotProved(t *testing.T) {
	code, doc, out := proveJSON(t, proveScorePath("sync_lead_hook.cicada"))
	if code != 3 || doc.Proved {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if row := doc.row(t, "pitch.loudest_is_written", "lead"); row.Proved || row.Failed == 0 {
		t.Errorf("row = %+v", row)
	}
}

// A harmonic pad in triads passes strictly; the first chord ringing under the
// second still passes, and explained_by_ringing counts the notes it helps.
func TestProveHarmonicPadInTriadsPassesAndCountsRinging(t *testing.T) {
	code, doc, out := proveJSON(t, proveScorePath("release.cicada"))
	if code != 0 || !doc.Proved {
		t.Fatalf("exit %d\n%s", code, out)
	}
	for _, id := range proveNoteIDs {
		row := doc.row(t, id, "pad")
		if row.Failed != 0 || row.Shared != 0 || row.Measured != 12 {
			t.Errorf("%s: %+v, want 12 passed, none shared", id, row)
		}
	}
	row := doc.row(t, "pitch.harmonic_partials", "pad")
	if row.ExplainedByRinging == nil || *row.ExplainedByRinging != 9 {
		t.Errorf("explained_by_ringing = %v, want 9", row.ExplainedByRinging)
	}
}

// The quarter rule, on both sides of its boundary: a track is not measured when
// its judged notes are fewer than a quarter of its judged and shared notes.
func TestProveQuarterRuleBoundary(t *testing.T) {
	item := func(skip string) measuredItem {
		return measuredItem{skip: skip, pass: true, witness: func() proveWitness { return proveWitness{} }}
	}
	build := func(measured, shared int) proveTrackRow {
		g := newGuarantee("pitch.loudest_is_written")
		g.noun = "notes"
		var items []measuredItem
		for i := 0; i < measured; i++ {
			items = append(items, item(""))
		}
		for i := 0; i < shared; i++ {
			items = append(items, item("shared"))
		}
		return fillRow(&g, "t", items, 90, false, 220)
	}
	if row := build(1, 3); row.State != "measured" || !row.Proved || row.Shared != 3 {
		t.Errorf("1 judged and 3 shared (exactly a quarter): %+v, want measured and proved", row)
	}
	row := build(1, 4)
	if row.State != "not_measured" || row.Proved || len(row.Witnesses) != 1 || row.SharePercent == nil || *row.SharePercent != 100 {
		t.Errorf("1 judged and 4 shared: %+v, want not_measured, failing, share 100", row)
	}
	if want := "t: only 1 of its 5 notes could be judged, fewer than a quarter (4 shared); play one note of this track alone for at least 16 cycles, or name the track in --unmeasured"; row.Witnesses[0].Message != want {
		t.Errorf("witness = %q, want %q", row.Witnesses[0].Message, want)
	}
	// Measured notes that fail stay failing, with their witnesses.
	g := newGuarantee("pitch.loudest_is_written")
	g.noun = "notes"
	items := []measuredItem{{pass: false, witness: func() proveWitness { return proveWitness{Message: "bad"} }}, item("shared"), item("shared"), item("shared"), item("shared")}
	if row := fillRow(&g, "t", items, 90, false, 220); row.Proved || len(row.Witnesses) != 1 || row.Witnesses[0].Message != "bad" {
		t.Errorf("a failing measured note: %+v", row)
	}
	// --unmeasured waives the majority case, not a failing measured note.
	g = newGuarantee("pitch.loudest_is_written")
	g.noun = "notes"
	if row := fillRow(&g, "t", []measuredItem{item(""), item("shared"), item("shared"), item("shared"), item("shared")}, 90, true, 220); !row.Proved || row.State != "not_measured" {
		t.Errorf("waived: %+v", row)
	}
	g = newGuarantee("pitch.loudest_is_written")
	g.noun = "notes"
	if row := fillRow(&g, "t", items, 90, true, 220); row.Proved {
		t.Errorf("a failing measured note is not waived: %+v", row)
	}
}

// h3_fourths: 8 notes pass and 8 are shared on pitch.harmonic_partials; h3_tri
// has 12 passed and 36 shared, exactly a quarter: both are measured. Its
// loudest statement has none judged and 48 shared, which is not.
func TestProveQuarterRuleOnTheReviewScores(t *testing.T) {
	_, doc, _ := proveJSON(t, proveScorePath("third_harmonic_fourths.cicada"))
	if row := doc.row(t, "pitch.harmonic_partials", "keys"); row.State != "measured" || !row.Proved || row.Measured != 8 || row.Shared != 8 {
		t.Errorf("fourths: %+v", row)
	}
	_, doc, _ = proveJSON(t, proveScorePath("third_harmonic_triads.cicada"))
	if row := doc.row(t, "pitch.harmonic_partials", "keys"); row.State != "measured" || !row.Proved || row.Measured != 12 || row.Shared != 36 {
		t.Errorf("triads: %+v", row)
	}
	if row := doc.row(t, "pitch.loudest_is_written", "keys"); row.State != "not_measured" || row.Proved || row.Measured != 0 || row.Shared != 48 {
		t.Errorf("triads, loudest: %+v", row)
	}
}

// The kick must have settled: a sweep that still moves in the window has no one
// pitch.
func TestProveKickSweepStillMovingIsUnsettled(t *testing.T) {
	for _, name := range []string{"kick_sweep_60ms.cicada", "kick_sweep_80ms.cicada", "kick_41_80ms_sweep.cicada"} {
		code, doc, out := proveJSON(t, proveScorePath(name))
		if code != 3 {
			t.Errorf("%s: exit %d\n%s", name, code, out)
			continue
		}
		g := doc.guarantee(t, "pitch.kick_in_key")
		if g.Proved || g.SkippedByReason["unsettled"] == 0 || g.Checked != 0 {
			t.Errorf("%s: %+v, want hits skipped as unsettled and none measured", name, g)
			continue
		}
		row := doc.row(t, "pitch.kick_in_key", "kit")
		if row.State != "not_measured" || len(row.Witnesses) != 1 || !strings.Contains(row.Witnesses[0].Message, "unsettled); shorten the kick's sweep, or name the track in --unmeasured") {
			t.Errorf("%s: row = %+v", name, row)
		}
	}
	// A short sweep settles: the kick keeps its verdict.
	if code, doc, out := proveJSON(t, proveScorePath("kick_in_key.cicada")); code != 0 || doc.guarantee(t, "pitch.kick_in_key").Checked == 0 {
		t.Errorf("kick_in_key: exit %d\n%s", code, out)
	}
	if code, _, out := proveJSON(t, proveScorePath("kick_off_key.cicada")); code != 3 {
		t.Errorf("kick_off_key: exit %d\n%s", code, out)
	}
}

// An unmuted track whose voice never sounds fails pitch.sounds_written; a muted
// one fails nothing.
func TestProveSilentUnmutedTrackFails(t *testing.T) {
	code, doc, out := proveJSON(t, proveScorePath("silent_voice.cicada"))
	if code != 3 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	g := doc.guarantee(t, "pitch.sounds_written")
	if g.Proved || g.Failed != 16 || len(g.Witnesses) == 0 || g.Witnesses[0].Message != "keys, bar 1 beat 1, written C4: no sound in the note's window" {
		t.Errorf("pitch.sounds_written = %+v", g)
	}
	// The other two statements do not judge those notes.
	for _, id := range []string{"pitch.loudest_is_written", "pitch.harmonic_partials"} {
		if row := doc.row(t, id, "keys"); row.Failed != 0 || row.Measured != 0 || !row.Proved {
			t.Errorf("%s: %+v", id, row)
		}
	}
	// The muted track of skips.cicada fails nothing.
	_, doc, _ = proveJSON(t, proveScorePath("skips.cicada"))
	for _, id := range proveNoteIDs {
		if row := doc.row(t, id, "quiet"); !row.Proved || row.Failed != 0 {
			t.Errorf("%s: muted track %+v", id, row)
		}
	}
}

// --unmeasured on a drum track: accepted when it has kick hits and none was
// measured; refused when a kick hit was measured; refused when there is nothing
// to measure.
func TestProveUnmeasuredOnADrumTrack(t *testing.T) {
	code, doc, out := proveJSON(t, proveScorePath("kick_sweep_60ms.cicada"), "--unmeasured", "kit")
	if code != 0 || !doc.Proved || len(doc.Declared.Unmeasured) != 1 {
		t.Errorf("unsettled kick: exit %d\n%s", code, out)
	}
	if row := doc.row(t, "pitch.kick_in_key", "kit"); row.State != "not_measured" || !row.Proved {
		t.Errorf("row = %+v", row)
	}
	code, doc, out = proveJSON(t, proveScorePath("kick_in_key.cicada"), "--unmeasured", "kit")
	if code != 2 || doc.Error == nil || doc.Error.Code != "measured_track" {
		t.Errorf("measured kick: exit %d\n%s", code, out)
	}
	hat := strings.Replace(proveSource(t, "kick_in_key.cicada"), "bd: x... x... x... x...", "cb: x.x. x.x. x.x. x.x.", 1)
	code, doc, out = proveJSON(t, proveTempScore(t, hat), "--unmeasured", "kit")
	if code != 2 || doc.Error == nil || doc.Error.Code != "nothing_to_measure" {
		t.Errorf("no kick hit: exit %d\n%s", code, out)
	}
}

// Every error document carries every top-level key, with no null list.
func TestProveErrorDocumentsCarryEveryKey(t *testing.T) {
	_, full, _ := proveJSON(t, proveScorePath("glass_bell.cicada"))
	var want map[string]json.RawMessage
	_, out, _ := runProve(proveScorePath("glass_bell.cicada"), "--json")
	if err := json.Unmarshal([]byte(out), &want); err != nil {
		t.Fatal(err)
	}
	_ = full
	cases := [][]string{
		{"--json"},
		{"--cents", "x", "score.cicada", "--json"},
		{"--cents", "7", "--partial-floor", "-20", "--tail", "250", "--json", proveScorePath("missing.cicada")},
		{proveScorePath("glass_bell.cicada"), "--unmeasured", "nope", "--json"},
	}
	for _, args := range cases {
		code, out, _ := runProve(args...)
		if code == 0 {
			t.Fatalf("%v: exit 0", args)
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal([]byte(out), &raw); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		for key := range want {
			if _, ok := raw[key]; !ok {
				t.Errorf("%v: error document lacks %q", args, key)
			}
		}
		for _, key := range []string{"noted", "voices", "kicks", "unpitched_by_voice", "limits", "guarantees"} {
			if string(raw[key]) == "null" {
				t.Errorf("%v: %s is null", args, key)
			}
		}
		var decl struct {
			Timelines  json.RawMessage `json:"timelines"`
			Roles      json.RawMessage `json:"roles"`
			SceneKeys  json.RawMessage `json:"scene_keys"`
			Unpitched  json.RawMessage `json:"unpitched"`
			Unmeasured json.RawMessage `json:"unmeasured"`
		}
		if err := json.Unmarshal(raw["declared"], &decl); err != nil {
			t.Fatal(err)
		}
		for _, l := range []json.RawMessage{decl.Timelines, decl.Roles, decl.SceneKeys, decl.Unpitched, decl.Unmeasured} {
			if string(l) == "null" {
				t.Errorf("%v: a declared list is null: %s", args, raw["declared"])
			}
		}
	}
	// The thresholds in force: the flags that could be read.
	_, doc, _ := proveJSON(t, "--cents", "7", "--partial-floor", "-20", "--tail", "250", proveScorePath("missing.cicada"))
	if doc.Thresholds.Cents != 7 || doc.Thresholds.PartialFloorDB != -20 || doc.Thresholds.TailMs != 250 || doc.Thresholds.MinCycles != 16 {
		t.Errorf("thresholds = %+v, want the flags in force", doc.Thresholds)
	}
	_, doc, _ = proveJSON(t, "--cents", "x")
	if doc.Thresholds.Cents != 25 || doc.Thresholds.KickCents != 35 {
		t.Errorf("thresholds = %+v, want the defaults", doc.Thresholds)
	}
}
