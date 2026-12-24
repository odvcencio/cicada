package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/host/scoreaudition"
	"m31labs.dev/cicada/host/scoretheory"
)

// proveScorePath is the path of a test score under testdata/prove.
func proveScorePath(name string) string { return filepath.Join("testdata", "prove", name) }

func runProve(args ...string) (code int, stdout, stderr string) {
	var out, errs bytes.Buffer
	code = proveCommand(args, &out, &errs)
	return code, out.String(), errs.String()
}

// proveDoc is the part of cicada.prove.v1 the tests read.
type proveDoc struct {
	Schema string `json:"schema"`
	OK     bool   `json:"ok"`
	Proved bool   `json:"proved"`
	Score  struct {
		Path     string `json:"path"`
		Revision string `json:"revision"`
		BarsRead int    `json:"bars_read"`
	} `json:"score"`
	Declared struct {
		Unpitched  []string `json:"unpitched"`
		Unmeasured []string `json:"unmeasured"`
	} `json:"declared"`
	Thresholds struct {
		Cents              float64 `json:"cents"`
		FundamentalFloorDB float64 `json:"fundamental_floor_db"`
		PartialFloorDB     float64 `json:"partial_floor_db"`
		SharePercent       float64 `json:"share_percent"`
		PartialCents       float64 `json:"partial_cents"`
		TailMs             float64 `json:"tail_ms"`
		MinCycles          int     `json:"min_cycles"`
		SoloMinCycles      int     `json:"solo_min_cycles"`
		SoloStabilityCents float64 `json:"solo_stability_cents"`
		KickCents          float64 `json:"kick_cents"`
		Strict             bool    `json:"strict"`
	} `json:"thresholds"`
	Guarantees []proveGuaranteeDoc `json:"guarantees"`
	Noted      []struct {
		Code     string `json:"code"`
		Severity string `json:"severity"`
		Count    int    `json:"count"`
	} `json:"noted"`
	Voices []struct {
		Track                    string   `json:"track"`
		Notes                    int      `json:"notes"`
		CentsMedian              *float64 `json:"cents_median"`
		WrittenVsLoudestDBMedian *float64 `json:"written_vs_loudest_db_median"`
		LoudestRatio             float64  `json:"loudest_ratio"`
	} `json:"voices"`
	Kicks []struct {
		Track       string   `json:"track"`
		Hits        int      `json:"hits"`
		Measured    int      `json:"measured"`
		HzMedian    *float64 `json:"hz_median"`
		Name        *string  `json:"name"`
		CentsMedian *float64 `json:"cents_median"`
		Degree      *int     `json:"degree"`
	} `json:"kicks"`
	UnpitchedByVoice []struct {
		Track string `json:"track"`
		Voice string `json:"voice"`
	} `json:"unpitched_by_voice"`
	Limits []string `json:"limits"`
	Error  *struct {
		Code        string   `json:"code"`
		Message     string   `json:"message"`
		ValidTracks []string `json:"valid_tracks"`
	} `json:"error"`
}

type proveGuaranteeDoc struct {
	ID              string         `json:"id"`
	Kind            string         `json:"kind"`
	Statement       string         `json:"statement"`
	Proved          bool           `json:"proved"`
	Checked         int            `json:"checked"`
	Failed          int            `json:"failed"`
	Skipped         int            `json:"skipped"`
	SkippedByReason map[string]int `json:"skipped_by_reason"`
	Witnesses       []proveWitness `json:"witnesses"`
	Tracks          []proveRowDoc  `json:"tracks"`
}

type proveRowDoc struct {
	Track              string         `json:"track"`
	State              string         `json:"state"`
	Measured           int            `json:"measured"`
	ShortWindows       int            `json:"short_windows"`
	PeriodWindows      int            `json:"period_windows"`
	SkippedByReason    map[string]int `json:"skipped_by_reason"`
	Failed             int            `json:"failed"`
	Skipped            int            `json:"skipped"`
	Shared             int            `json:"shared"`
	SharePercent       *float64       `json:"share_percent"`
	Proved             bool           `json:"proved"`
	ExplainedByRinging *int           `json:"explained_by_ringing"`
	Witnesses          []proveWitness `json:"witnesses"`
}

func (d proveDoc) row(t *testing.T, id, track string) proveRowDoc {
	t.Helper()
	for _, row := range d.guarantee(t, id).Tracks {
		if row.Track == track {
			return row
		}
	}
	t.Fatalf("%s has no row for track %s", id, track)
	return proveRowDoc{}
}

func proveJSON(t *testing.T, args ...string) (int, proveDoc, string) {
	t.Helper()
	code, out, errs := runProve(append(args, "--json")...)
	var doc proveDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("exit %d: stdout is not a document: %v\nstdout: %s\nstderr: %s", code, err, out, errs)
	}
	return code, doc, out
}

func (d proveDoc) guarantee(t *testing.T, id string) proveGuaranteeDoc {
	t.Helper()
	for _, g := range d.Guarantees {
		if g.ID == id {
			return g
		}
	}
	t.Fatalf("no guarantee %s", id)
	return proveGuaranteeDoc{}
}

var proveGuaranteeIDs = []string{
	"rhythm.explained", "rhythm.order", "rhythm.reasons", "melody.key", "melody.reasons", "harmony.rules",
	"pitch.sounds_written", "pitch.loudest_is_written", "pitch.harmonic_partials", "pitch.kick_in_key",
}

// proveNoteIDs are the three guarantees measured on notes.
var proveNoteIDs = proveGuaranteeIDs[6:9]

// near compares a measured number with a pinned one to the 0.1 it is printed at.
func near(got *float64, want float64) bool { return got != nil && *got > want-0.05 && *got < want+0.05 }

// proveTempScore writes a score into a temporary folder and returns its path.
// The folder holds the cicada.mod and cicada.sum of testdata/prove, so a score
// may import the standard libraries the tests use.
func proveTempScore(t *testing.T, source string) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"cicada.mod", "cicada.sum"} {
		data, err := os.ReadFile(proveScorePath(name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "main.cicada")
	if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// proveSource reads a test score.
func proveSource(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(proveScorePath(name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The two test scores: the same melody on a voice whose peaks are harmonic
// (presets.glass-bell, as glass_bell.cicada writes it out) and on one whose are
// not (bell_keys with its default settings).

func TestProveGlassBellIsProved(t *testing.T) {
	code, doc, out := proveJSON(t, proveScorePath("glass_bell.cicada"))
	if code != 0 || !doc.OK || !doc.Proved {
		t.Fatalf("exit %d, proved %v:\n%s", code, doc.Proved, out)
	}
	if doc.Schema != "cicada.prove.v1" {
		t.Errorf("schema = %q", doc.Schema)
	}
	if len(doc.Guarantees) != len(proveGuaranteeIDs) {
		t.Fatalf("%d guarantees, want %d", len(doc.Guarantees), len(proveGuaranteeIDs))
	}
	for i, id := range proveGuaranteeIDs {
		g := doc.Guarantees[i]
		if g.ID != id || !g.Proved || g.Failed != 0 {
			t.Errorf("guarantee %d = %s proved %v failed %d, want %s proved", i, g.ID, g.Proved, g.Failed, id)
		}
		wantKind := "exact"
		if strings.HasPrefix(id, "pitch.") {
			wantKind = "measured"
		}
		if g.Kind != wantKind || g.Statement == "" {
			t.Errorf("%s: kind %q statement %q", id, g.Kind, g.Statement)
		}
	}
	// Pinned: 14 notes, all measured, every one on the written pitch.
	for _, id := range proveNoteIDs {
		g := doc.guarantee(t, id)
		if g.Checked != 14 || g.Skipped != 0 || len(g.Tracks) != 1 || g.Tracks[0].Track != "hook" || g.Tracks[0].State != "measured" || g.Tracks[0].SharePercent == nil || *g.Tracks[0].SharePercent != 100 {
			t.Errorf("%s: %+v", id, g)
		}
	}
	// No kick drum: the guarantee holds with nothing checked, and the list is empty.
	if g := doc.guarantee(t, "pitch.kick_in_key"); !g.Proved || g.Checked != 0 || len(g.Tracks) != 0 || len(doc.Kicks) != 0 {
		t.Errorf("pitch.kick_in_key with no kick = %+v, kicks %v", g, doc.Kicks)
	}
	if len(doc.Voices) != 1 {
		t.Fatalf("voices = %+v", doc.Voices)
	}
	v := doc.Voices[0]
	if v.Track != "hook" || v.Notes != 14 || !near(v.CentsMedian, 0.0) || !near(v.WrittenVsLoudestDBMedian, 0.0) || v.LoudestRatio != 1 {
		t.Errorf("voice = %+v (cents %v, level %v), want hook, 14 notes, 0.0 cents, 0.0 dB, ratio 1.00", v, v.CentsMedian, v.WrittenVsLoudestDBMedian)
	}
	data, _ := os.ReadFile(proveScorePath("glass_bell.cicada"))
	if doc.Score.Revision != edits.Revision(data) {
		t.Errorf("revision %s, want %s", doc.Score.Revision, edits.Revision(data))
	}
	// A voice panned hard left reads at half its level and is still proved.
	panned := proveTempScore(t, strings.Replace(proveSource(t, "glass_bell.cicada"), "level = -6dB", "level = -6dB\n  pan = -1", 1))
	if code, doc, out := proveJSON(t, panned); code != 0 || doc.guarantee(t, "pitch.sounds_written").Checked != 14 {
		t.Errorf("a hard-panned glass bell: exit %d\n%s", code, out)
	}
}

func TestProveBellKeysIsNotProved(t *testing.T) {
	code, doc, out := proveJSON(t, proveScorePath("bell_keys.cicada"))
	if code != 3 || !doc.OK || doc.Proved {
		t.Fatalf("exit %d, ok %v, proved %v, want exit 3:\n%s", code, doc.OK, doc.Proved, out)
	}
	for _, id := range proveGuaranteeIDs {
		failing := id == "pitch.harmonic_partials"
		if g := doc.guarantee(t, id); g.Proved == failing {
			t.Errorf("%s: proved %v, want %v: %+v", id, g.Proved, !failing, g)
		}
	}
	// 5 of the 14 notes pass the strict reading and 9 are shared: 5 is more than
	// a quarter of 14, so the track is measured for this statement and holds.
	g := doc.guarantee(t, "pitch.loudest_is_written")
	if !g.Proved || g.Checked != 5 || g.Failed != 0 || g.SkippedByReason["shared"] != 9 || len(g.Tracks) != 1 {
		t.Fatalf("pitch.loudest_is_written = %+v, want 5 passed, 9 shared", g)
	}
	if r := g.Tracks[0]; r.State != "measured" || r.Shared != 9 || r.SharePercent == nil || *r.SharePercent != 100 {
		t.Errorf("loudest row = %+v, want measured with 9 shared and share 100", r)
	}

	g = doc.guarantee(t, "pitch.harmonic_partials")
	if g.Proved || g.Checked != 14 || g.Failed != 14 || len(g.Tracks) != 1 {
		t.Fatalf("pitch.harmonic_partials = %+v, want 14 of 14 notes failed on one track", g)
	}
	row := g.Tracks[0]
	if row.Track != "hook" || row.Proved || row.Measured != 14 || row.Failed != 14 || row.SharePercent == nil || *row.SharePercent != 0 || len(row.Witnesses) != 8 {
		t.Errorf("track row = %+v, want hook, 14 measured, 14 failed, 0 percent, 8 witnesses", row)
	}
	if row.ExplainedByRinging == nil || *row.ExplainedByRinging != 0 {
		t.Errorf("explained_by_ringing = %v, want 0", row.ExplainedByRinging)
	}
	if len(g.Witnesses) != 8 {
		t.Errorf("guarantee witnesses = %d, want 8", len(g.Witnesses))
	}
	// Pinned: the first note is a written C5 whose loudest partial is B6, 9.0 cents
	// flat of that note, at 3.756 times the written frequency.
	w := row.Witnesses[0]
	if w.Track != "hook" || w.Bar != 1 || w.Beat != 1 || w.Note != "C5" || w.WrittenHz != 523.25 {
		t.Errorf("witness = %+v, want hook bar 1 beat 1 C5 523.25 Hz", w)
	}
	if w.Loudest == nil || w.Loudest.Name != "B6" || w.Loudest.Cents != -9.0 || w.Loudest.Ratio != 3.756 {
		t.Errorf("loudest partial = %+v, want B6 -9.0 cents, ratio 3.756", w.Loudest)
	}
	if !near(w.OffsetCents, 0.0) || !near(w.WrittenVsLoudestDB, -12.6) {
		t.Errorf("written peak: offset %v cents, level %v dB, want 0.0 and -12.6", w.OffsetCents, w.WrittenVsLoudestDB)
	}
	want := "hook, bar 1 beat 1, written C5: the loudest partial is B6 -9.0 cents (3.756 times the note), and it belongs to no harmonic series of a sounding or ringing note"
	if w.Message != want {
		t.Errorf("sentence = %q, want %q", w.Message, want)
	}
	// Pinned voice summary: the loudest partial sits at 1.76 times the written pitch.
	v := doc.Voices[0]
	if v.Notes != 14 || !near(v.CentsMedian, 0.0) || !near(v.WrittenVsLoudestDBMedian, -12.4) || v.LoudestRatio != 1.76 {
		t.Errorf("voice = %+v (cents %v, level %v), want 14 notes, 0.0 cents, -12.4 dB, ratio 1.76", v, v.CentsMedian, v.WrittenVsLoudestDBMedian)
	}
}

func TestProveBellKeysText(t *testing.T) {
	code, out, _ := runProve(proveScorePath("bell_keys.cicada"))
	if code != 3 {
		t.Fatalf("exit %d", code)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	// Ten guarantee lines, three witness lines under one, one verdict line.
	if len(lines) != 10+3+1 {
		t.Fatalf("%d lines, want 14:\n%s", len(lines), out)
	}
	if !strings.HasPrefix(lines[0], "proved      rhythm.explained") {
		t.Errorf("first line = %q", lines[0])
	}
	if !strings.HasPrefix(lines[7], "proved      pitch.loudest_is_written  5 notes in 1 track, 9 skipped (9 shared)") {
		t.Errorf("loudest line = %q", lines[7])
	}
	if !strings.HasPrefix(lines[8], "NOT PROVED  pitch.harmonic_partials   1 of 1 tracks fails: hook 14 of 14 notes") {
		t.Errorf("failing line = %q", lines[8])
	}
	if !strings.HasPrefix(lines[9], "            hook, bar 1 beat 1, written C5: the loudest partial is B6 -9.0 cents (3.756 times the note)") {
		t.Errorf("witness line = %q", lines[10])
	}
	if lines[12] != "proved      pitch.kick_in_key         no kick drum hit to measure" {
		t.Errorf("kick line = %q", lines[12])
	}
	if !strings.HasPrefix(lines[13], "not proved: 1 of 10 guarantees fail (testdata/prove/bell_keys.cicada, revision ") {
		t.Errorf("verdict line = %q", lines[13])
	}
}

func TestProveGlassBellText(t *testing.T) {
	code, out, _ := runProve(proveScorePath("glass_bell.cicada"))
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if code != 0 || len(lines) != 11 || !strings.HasPrefix(lines[10], "proved: all 10 guarantees hold (testdata/prove/glass_bell.cicada, revision ") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if lines[6] != "proved      pitch.sounds_written      14 notes in 1 track" {
		t.Errorf("line = %q", lines[6])
	}
}

func TestProveOutsideKeyFailsMelodyKey(t *testing.T) {
	code, doc, out := proveJSON(t, proveScorePath("outside_key.cicada"))
	if code != 3 || doc.Proved {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	key := doc.guarantee(t, "melody.key")
	if key.Proved || key.Failed != 1 || key.Checked != 14 || len(key.Witnesses) != 1 {
		t.Fatalf("melody.key = %+v, want 1 of 14 notes failed", key)
	}
	if w := key.Witnesses[0]; w.Track != "hook" || w.Bar != 1 || w.Note != "f#5" || !strings.Contains(w.Message, "note_outside_key") {
		t.Errorf("witness = %+v", w)
	}
	// The note has no stated reason either, and every other statement holds.
	for _, g := range doc.Guarantees {
		wantProved := g.ID != "melody.key" && g.ID != "melody.reasons"
		if g.Proved != wantProved {
			t.Errorf("%s proved = %v, want %v", g.ID, g.Proved, wantProved)
		}
	}
}

// A voice the binary does not list (here the score's own riser) fails without
// --unpitched, and --unpitched leaves its track out.
func TestProveUnpitchedSkipsTheRiser(t *testing.T) {
	path := proveScorePath("riser.cicada")
	code, doc, out := proveJSON(t, path)
	if code != 3 {
		t.Fatalf("without --unpitched the riser must fail: exit %d\n%s", code, out)
	}
	g := doc.guarantee(t, "pitch.harmonic_partials")
	if g.Proved || len(g.Tracks) != 2 || g.Tracks[1].Track != "lift" || g.Tracks[1].Proved || g.Tracks[0].Track != "hook" || !g.Tracks[0].Proved {
		t.Errorf("pitch.harmonic_partials = %+v, want the track lift to fail and hook to pass", g)
	}
	if len(doc.UnpitchedByVoice) != 0 {
		t.Errorf("the score's own instrument is not one the binary lists: %+v", doc.UnpitchedByVoice)
	}
	code, doc, out = proveJSON(t, path, "--unpitched", "lift")
	if code != 0 || !doc.Proved {
		t.Fatalf("with --unpitched lift: exit %d\n%s", code, out)
	}
	if len(doc.Declared.Unpitched) != 1 || doc.Declared.Unpitched[0] != "lift" {
		t.Errorf("declared.unpitched = %v", doc.Declared.Unpitched)
	}
	for _, id := range proveNoteIDs {
		if g := doc.guarantee(t, id); len(g.Tracks) != 1 || g.Tracks[0].Track != "hook" {
			t.Errorf("%s tracks = %+v, want only hook", id, g.Tracks)
		}
	}
}

// A shaker and a riser of std/transitions are left out by their voice, with no
// --unpitched; the document lists both, and declared.unpitched stays empty.
func TestProveUnpitchedByVoice(t *testing.T) {
	code, doc, out := proveJSON(t, proveScorePath("by_voice.cicada"))
	if code != 0 || !doc.Proved {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if len(doc.UnpitchedByVoice) != 2 || doc.UnpitchedByVoice[0].Track != "shake" || doc.UnpitchedByVoice[0].Voice != "model_shaker" ||
		doc.UnpitchedByVoice[1].Track != "lift" || doc.UnpitchedByVoice[1].Voice != "std.transitions.riser" {
		t.Errorf("unpitched_by_voice = %+v, want shake (model_shaker) and lift (std.transitions.riser)", doc.UnpitchedByVoice)
	}
	if len(doc.Declared.Unpitched) != 0 {
		t.Errorf("declared.unpitched = %v, want what the flag named: nothing", doc.Declared.Unpitched)
	}
	for _, id := range proveNoteIDs {
		if g := doc.guarantee(t, id); len(g.Tracks) != 1 || g.Tracks[0].Track != "hook" {
			t.Errorf("%s tracks = %+v, want only hook", id, g.Tracks)
		}
	}
	// A voice that is pitched is not left out: the same shaker as a marimba is measured.
	marimba := proveTempScore(t, strings.Replace(proveSource(t, "by_voice.cicada"), "model_shaker", "model_marimba", 1))
	_, doc, _ = proveJSON(t, marimba)
	if len(doc.UnpitchedByVoice) != 1 || doc.UnpitchedByVoice[0].Track != "lift" {
		t.Errorf("model_marimba is pitched: unpitched_by_voice = %+v", doc.UnpitchedByVoice)
	}
	if g := doc.guarantee(t, "pitch.sounds_written"); len(g.Tracks) != 2 {
		t.Errorf("hook and shake are measured: %+v", g.Tracks)
	}
}

func TestProveUnpitchedUnknownNameIsRefused(t *testing.T) {
	code, doc, out := proveJSON(t, proveScorePath("riser.cicada"), "--unpitched", "nope")
	if code != 2 || doc.OK || doc.Proved || doc.Error == nil || doc.Error.Code != "unknown_track" {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if strings.Join(doc.Error.ValidTracks, ",") != "hook,lift" || !strings.Contains(doc.Error.Message, `"nope"`) {
		t.Errorf("error = %+v, want the message to name nope and valid_tracks hook,lift", doc.Error)
	}
	if doc.Schema != "cicada.prove.v1" {
		t.Errorf("schema = %q", doc.Schema)
	}
	if code, _, errs := runProve(proveScorePath("riser.cicada"), "--unpitched", "hook,hook"); code != 2 || !strings.Contains(errs, "listed twice") {
		t.Errorf("a track listed twice: exit %d, stderr %q", code, errs)
	}
}

func TestProveStrictTurnsANotedFindingIntoAFailure(t *testing.T) {
	path := proveScorePath("clash.cicada")
	code, doc, out := proveJSON(t, path)
	if code != 0 || !doc.Proved {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if len(doc.Noted) != 1 || doc.Noted[0].Code != "clash_semitone" || doc.Noted[0].Severity != "info" || doc.Noted[0].Count != 2 {
		t.Fatalf("noted = %+v, want clash_semitone info x2", doc.Noted)
	}
	code, doc, out = proveJSON(t, path, "--strict")
	if code != 3 || doc.Proved || !doc.Thresholds.Strict {
		t.Fatalf("--strict: exit %d\n%s", code, out)
	}
	g := doc.guarantee(t, "harmony.rules")
	if g.Proved || g.Failed != 2 || len(g.Witnesses) == 0 || !strings.Contains(g.Witnesses[0].Message, "clash_semitone") {
		t.Errorf("harmony.rules = %+v, want 2 failures that name clash_semitone", g)
	}
	if len(doc.Noted) != 0 {
		t.Errorf("noted = %+v, want none under --strict", doc.Noted)
	}
}

// Notes that are skipped are counted by reason. A track none of whose notes was
// measured has no share and is not proved, unless every note was silent.
func TestProveSkipsAreCountedByReason(t *testing.T) {
	code, doc, out := proveJSON(t, proveScorePath("skips.cicada"))
	if code != 3 {
		t.Fatalf("exit %d, want 3: the track close measures nothing\n%s", code, out)
	}
	// 6 notes are measured; 16 sound nothing (muted track), 12 stand a semitone
	// from a note that sounds with them in a window under 4 periods of their
	// beat, 4 have a window under 16 cycles, and 2 start with a slide.
	for _, id := range proveNoteIDs {
		g := doc.guarantee(t, id)
		if g.Checked != 6 || g.Skipped != 34 || g.SkippedByReason["silent"] != 16 || g.SkippedByReason["unresolved"] != 12 || g.SkippedByReason["short"] != 4 || g.SkippedByReason["slide"] != 2 {
			t.Errorf("%s: checked %d, skipped %d %v", id, g.Checked, g.Skipped, g.SkippedByReason)
		}
		if g.Proved {
			t.Errorf("%s: the track close has no measured note and must fail", id)
		}
		slid := doc.row(t, id, "slid")
		if !slid.Proved || slid.State != "measured" || slid.SharePercent == nil || *slid.SharePercent != 100 {
			t.Errorf("%s: slid = %+v", id, slid)
		}
		closeRow := doc.row(t, id, "close")
		if closeRow.Proved || closeRow.State != "not_measured" || closeRow.SharePercent != nil || closeRow.Measured != 0 || closeRow.Skipped != 16 || len(closeRow.Witnesses) != 1 {
			t.Errorf("%s: close = %+v", id, closeRow)
		}
		if w := closeRow.Witnesses[0].Message; !strings.HasPrefix(w, "close: none of its 16 notes could be measured (12 unresolved, 4 short); hold one note of this track for at least 16 cycles (") || !strings.HasSuffix(w, "or name the track in --unmeasured (in --unpitched if it is an effect)") {
			t.Errorf("%s: witness %q", id, w)
		}
		quiet := doc.row(t, id, "quiet")
		if !quiet.Proved || quiet.State != "not_measured" || quiet.SharePercent != nil || quiet.Skipped != 16 || len(quiet.Witnesses) != 0 {
			t.Errorf("%s: a track whose notes are all silent has nothing to prove: %+v", id, quiet)
		}
	}
	// Naming the track in --unpitched is the way to accept it, and the document records that.
	code, doc, out = proveJSON(t, proveScorePath("skips.cicada"), "--unpitched", "close")
	if code != 0 || len(doc.Declared.Unpitched) != 1 || doc.Declared.Unpitched[0] != "close" {
		t.Errorf("--unpitched close: exit %d, declared %v\n%s", code, doc.Declared.Unpitched, out)
	}
}

func TestProveThresholdsAreEchoed(t *testing.T) {
	_, doc, _ := proveJSON(t, proveScorePath("glass_bell.cicada"))
	th := doc.Thresholds
	if th.Cents != 25 || th.FundamentalFloorDB != -6 || th.PartialFloorDB != -12 || th.SharePercent != 95 || th.PartialCents != 35 || th.TailMs != 1000 || th.MinCycles != 16 || th.KickCents != 35 || th.Strict {
		t.Errorf("defaults = %+v", th)
	}
	_, doc, _ = proveJSON(t, proveScorePath("glass_bell.cicada"), "--cents", "40", "--fundamental-floor", "-10", "--partial-floor=-20", "--share", "80", "--partial-cents", "50", "--tail=2500", "--kick-cents", "20")
	th = doc.Thresholds
	if th.Cents != 40 || th.FundamentalFloorDB != -10 || th.PartialFloorDB != -20 || th.SharePercent != 80 || th.PartialCents != 50 || th.TailMs != 2500 || th.KickCents != 20 {
		t.Errorf("given = %+v", th)
	}
}

// Every error document carries the ten guarantees, none proved.
func TestProveUsageErrorsPrintADocument(t *testing.T) {
	path := proveScorePath("glass_bell.cicada")
	cases := [][]string{
		{},
		{path, "--cents", "0"},
		{path, "--cents", "101"},
		{path, "--fundamental-floor", "1"},
		{path, "--partial-floor", "-2"},
		{path, "--partial-floor", "-31"},
		{path, "--share", "49"},
		{path, "--share", "x"},
		{path, "--partial-cents", "9"},
		{path, "--partial-cents", "101"},
		{path, "--tail", "-1"},
		{path, "--tail", "10001"},
		{path, "--kick-cents", "4"},
		{path, "--kick-cents", "51"},
		{path, "--fail-on", "warn"},
		{path, "--fix-plan"},
		{path, "--nope"},
		{path, "--profile", "jazz"},
		{path, path},
		{path, "--jobs", "0"},
	}
	for _, args := range cases {
		code, doc, out := proveJSON(t, args...)
		if code != 2 || doc.OK || doc.Proved || doc.Error == nil || doc.Error.Code == "" || doc.Schema != "cicada.prove.v1" {
			t.Errorf("%v: exit %d:\n%s", args, code, out)
		}
		if _, _, errs := runProve(args...); errs == "" {
			t.Errorf("%v: nothing on stderr", args)
		}
		checkErrorGuarantees(t, args, doc)
	}
	code, doc, _ := proveJSON(t, path, "--cents", "0")
	if doc.Error == nil || doc.Error.Code != "usage" {
		t.Errorf("--cents 0: error = %+v, want code usage (exit %d)", doc.Error, code)
	}
	// An unreadable score is exit 1, not a usage error, and so is an invalid one.
	code, doc, _ = proveJSON(t, filepath.Join("testdata", "prove", "missing.cicada"))
	if code != 1 || doc.OK || doc.Error == nil || doc.Error.Code != "unreadable_score" {
		t.Errorf("missing score: exit %d, error %+v", code, doc.Error)
	}
	checkErrorGuarantees(t, []string{"missing"}, doc)
	broken := proveTempScore(t, "cicada 2\ntrack hook nosuchvoice {}\n")
	code, doc, _ = proveJSON(t, broken)
	if code != 1 || doc.Error == nil || doc.Error.Code != "invalid_score" {
		t.Errorf("invalid score: exit %d, error %+v", code, doc.Error)
	}
	checkErrorGuarantees(t, []string{"invalid"}, doc)
	// A song over 256 bars cannot be rendered whole: the render failure also carries the guarantees.
	long := proveTempScore(t, strings.Replace(proveSource(t, "glass_bell.cicada"), "song { tune*2 }", "song { tune*300 }", 1))
	code, doc, out := proveJSON(t, long)
	if code != 1 || doc.Error == nil || doc.Error.Code != "prove_failed" || !strings.Contains(doc.Error.Message, "1 to 256 bars") {
		t.Fatalf("a song over 256 bars: exit %d\n%s", code, out)
	}
	checkErrorGuarantees(t, []string{"long"}, doc)
	// ...and --from and --bars prove it in ranges.
	if code, doc, out := proveJSON(t, long, "--from", "1", "--bars", "8"); code != 0 || !doc.Proved {
		t.Errorf("--from 1 --bars 8 of the long song: exit %d\n%s", code, out)
	}
}

func checkErrorGuarantees(t *testing.T, args []string, doc proveDoc) {
	t.Helper()
	if len(doc.Guarantees) != len(proveGuaranteeIDs) {
		t.Errorf("%v: %d guarantees in the error document, want %d", args, len(doc.Guarantees), len(proveGuaranteeIDs))
		return
	}
	for i, g := range doc.Guarantees {
		if g.ID != proveGuaranteeIDs[i] || g.Proved || g.Checked != 0 || g.Failed != 0 || g.Skipped != 0 || g.Witnesses == nil || g.Tracks == nil || g.SkippedByReason == nil || g.Statement == "" || g.Kind == "" {
			t.Errorf("%v: guarantee %d = %+v, want %s unproved with nothing checked and empty lists", args, i, g, proveGuaranteeIDs[i])
		}
	}
}

func TestProveDocumentListsAreNeverNull(t *testing.T) {
	// A median or a share that has nothing to read is null, and so is nothing else.
	nullable := map[string]bool{"cents_median": true, "written_vs_loudest_db_median": true, "share_percent": true, "hz_median": true, "name": true, "degree": true}
	for _, name := range []string{"glass_bell.cicada", "bell_keys.cicada", "riser.cicada", "skips.cicada", "kick_off_key.cicada", "by_voice.cicada"} {
		_, _, out := proveJSON(t, proveScorePath(name))
		var generic map[string]any
		if err := json.Unmarshal([]byte(out), &generic); err != nil {
			t.Fatal(err)
		}
		var walk func(path string, v any)
		walk = func(path string, v any) {
			switch x := v.(type) {
			case map[string]any:
				for k, child := range x {
					if child == nil && !nullable[k] {
						t.Errorf("%s: %s.%s is null", name, path, k)
					}
					walk(path+"."+k, child)
				}
			case []any:
				for _, child := range x {
					walk(path+"[]", child)
				}
			}
		}
		walk("", generic)
		doc := struct {
			Declared map[string]any `json:"declared"`
			Kicks    []any          `json:"kicks"`
			ByVoice  []any          `json:"unpitched_by_voice"`
		}{}
		_ = json.Unmarshal([]byte(out), &doc)
		for _, key := range []string{"timelines", "roles", "scene_keys", "unpitched"} {
			if _, ok := doc.Declared[key].([]any); !ok {
				t.Errorf("%s: declared.%s is %T, want a list", name, key, doc.Declared[key])
			}
		}
		if doc.Kicks == nil || doc.ByVoice == nil {
			t.Errorf("%s: kicks %v and unpitched_by_voice %v must be lists", name, doc.Kicks, doc.ByVoice)
		}
	}
}

func TestProveLimitsAreStated(t *testing.T) {
	_, doc, _ := proveJSON(t, proveScorePath("glass_bell.cicada"))
	if len(doc.Limits) != 11 {
		t.Fatalf("limits = %v", doc.Limits)
	}
	joined := strings.Join(doc.Limits, "\n")
	for _, want := range []string{
		"drums other than the kick", "unpitched_by_voice", "sample instruments are measured",
		"A note that ended within the tail explains a partial only when its own pitch is heard in the window",
		"An echo that arrives later than the tail is not explained; raise --tail or put the echo on a send.",
		"a copy 40 cents off is seen from about G3 (215 Hz) up and missed below.",
		"name its track in --unpitched.",
		"not pinned bit for bit across architectures.",
		"is skipped as shared and not proved",
		"A note doubled at the octave above another is shown present by a peak that the lower note also has.",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("the limits do not say %q:\n%s", want, joined)
		}
	}
	if !strings.Contains(doc.Limits[10], "does not prove that a listener will like it") {
		t.Errorf("last limit = %q", doc.Limits[10])
	}
}

func TestProveHelp(t *testing.T) {
	var out, errs bytes.Buffer
	handled, code := handleCLIHelp([]string{"help", "prove"}, &out, &errs)
	if !handled || code != 0 || !strings.Contains(out.String(), "cicada prove <score.cicada>") || !strings.Contains(out.String(), "--unpitched") || !strings.Contains(out.String(), "--kick-cents") {
		t.Errorf("help prove: handled %v exit %d\n%s", handled, code, out.String())
	}
}

// TestProveInlineGlassBellIsThePreset keeps the score the manual shows (the
// settings written out) equal to the score that names presets.glass-bell.
func TestProveInlineGlassBellIsThePreset(t *testing.T) {
	_, inline, _ := proveJSON(t, proveScorePath("glass_bell.cicada"))
	code, preset, out := proveJSON(t, proveScorePath("glass_bell_preset.cicada"))
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	a, _ := json.Marshal(inline.Voices)
	b, _ := json.Marshal(preset.Voices)
	if string(a) != string(b) {
		t.Errorf("inline voices %s, preset voices %s", a, b)
	}
	for i := range inline.Guarantees {
		if inline.Guarantees[i].Checked != preset.Guarantees[i].Checked || inline.Guarantees[i].Failed != preset.Guarantees[i].Failed {
			t.Errorf("%s differs between the inline score and the preset", inline.Guarantees[i].ID)
		}
	}
}

// TestProveWitnessSentences pins the sentence of each measured guarantee for a
// note built to fail it.
func TestProveWitnessSentences(t *testing.T) {
	args := proveArgs{opts: scoreaudition.PitchOptions{Cents: 25, FundamentalFloorDB: -6, PartialFloorDB: -12}}
	own := scoreaudition.Partial{Hz: 1965.33, Ratio: 3.756, Name: "B6", Cents: -9, LevelDB: 0}
	note := scoreaudition.PitchNote{
		Track: "lead", Bar: 17, Beat: 1, Name: "C5", WrittenHz: 523.25,
		HasWritten: true, OffsetCents: 41.2, OffsetName: "C5", WrittenVsLoudestDB: -3.0,
		Loudest:    own,
		OwnLoudest: &own, WrittenVsOwnDB: -3.0,
	}
	specs := measuredSpecs(args)
	want := map[string]string{
		"pitch.sounds_written":     "no peak within 25 cents of C5 (523.25 Hz) or of an octave of it; the nearest peak is +41.2 cents from C5, 3.0 dB under the loudest partial",
		"pitch.loudest_is_written": "the loudest partial of its own series is B6 -9.0 cents (3.756 times the note); the loudest octave of the written note is 3.0 dB under it (the limit is 6.0 dB)",
	}
	for _, spec := range specs[:2] {
		if got := spec.witness(note, args); got != want[spec.id] {
			t.Errorf("%s: %q, want %q", spec.id, got, want[spec.id])
		}
	}
	stray := scoreaudition.Partial{Hz: 920, Ratio: 1.758, Name: "A#5", Cents: -22.4, LevelDB: -2.1}
	note.Stray = &stray
	if got, want := specs[2].witness(note, args), "a partial at A#5 -22.4 cents (1.758 times the note) is 2.1 dB under the loudest and belongs to no harmonic series of a sounding or ringing note"; got != want {
		t.Errorf("pitch.harmonic_partials: %q, want %q", got, want)
	}
	note.Stray = &note.Loudest
	if got, want := specs[2].witness(note, args), "the loudest partial is B6 -9.0 cents (3.756 times the note), and it belongs to no harmonic series of a sounding or ringing note"; got != want {
		t.Errorf("pitch.harmonic_partials: %q, want %q", got, want)
	}
	note.HasWritten, note.OwnLoudest = false, nil
	if got, want := specs[0].witness(note, args), "no peak within 100 cents of C5 (523.25 Hz) or its octaves; the loudest partial is B6 -9.0 cents (3.756 times the note)"; got != want {
		t.Errorf("pitch.sounds_written without a peak: %q, want %q", got, want)
	}
	if got, want := specs[1].witness(note, args), "no peak within 25 cents of C5 (523.25 Hz) or its octaves to compare; the loudest partial is B6 -9.0 cents (3.756 times the note)"; got != want {
		t.Errorf("pitch.loudest_is_written without a peak: %q, want %q", got, want)
	}
}

// ---- --share ----

// A track passes at --share percent of its measured notes, the share rounded to
// 0.1 first.
func TestProveShareDecidesATrack(t *testing.T) {
	items := func(pass, fail int) []measuredItem {
		var out []measuredItem
		for i := 0; i < pass; i++ {
			out = append(out, measuredItem{pass: true})
		}
		for i := 0; i < fail; i++ {
			out = append(out, measuredItem{witness: func() proveWitness { return proveWitness{Message: "a note"} }})
		}
		return out
	}
	cases := []struct {
		pass, fail int
		share      float64
		wantPct    float64
		wantProved bool
	}{
		{9, 1, 90, 90, true},
		{9, 1, 95, 90, false},
		{19, 1, 95, 95, true},
		{18, 1, 95, 94.7, false}, // 94.74 rounds to 94.7
		{20, 0, 100, 100, true},
		{19, 1, 100, 95, false},
		{1, 2, 50, 33.3, false},
		{1, 1, 50, 50, true},
	}
	for _, c := range cases {
		g := newGuarantee("pitch.sounds_written")
		row := fillRow(&g, "t", items(c.pass, c.fail), c.share, false, 0)
		if row.SharePercent == nil || *row.SharePercent != c.wantPct || row.Proved != c.wantProved || row.State != "measured" {
			t.Errorf("%d pass, %d fail, --share %v: %+v (share %v), want %v percent, proved %v", c.pass, c.fail, c.share, row, row.SharePercent, c.wantPct, c.wantProved)
		}
	}
}

// ---- the ringing tail ----

// A voice with a release of 1.4 s plays two chords with no common note. The
// first chord still rings under the second: it explains the partials with the
// default tail and not with --tail 0.
func TestProveRingingTailExplainsTheChordBefore(t *testing.T) {
	path := proveScorePath("release.cicada")
	code, doc, out := proveJSON(t, path)
	if code != 0 || !doc.Proved {
		t.Fatalf("exit %d\n%s", code, out)
	}
	row := doc.row(t, "pitch.harmonic_partials", "pad")
	if row.ExplainedByRinging == nil || *row.ExplainedByRinging != 9 {
		t.Errorf("explained_by_ringing = %v, want 9 of the 12 notes", row.ExplainedByRinging)
	}
	code, doc, out = proveJSON(t, path, "--tail", "0")
	if code != 3 {
		t.Fatalf("--tail 0: exit %d\n%s", code, out)
	}
	g := doc.guarantee(t, "pitch.harmonic_partials")
	if g.Proved || g.Failed != 9 {
		t.Errorf("--tail 0: pitch.harmonic_partials = %+v, want 9 of 12 notes failed", g)
	}
	if !strings.Contains(g.Witnesses[0].Message, "belongs to no harmonic series of a sounding or ringing note") {
		t.Errorf("witness = %q", g.Witnesses[0].Message)
	}
	for _, id := range []string{"pitch.sounds_written", "pitch.loudest_is_written"} {
		if !doc.guarantee(t, id).Proved {
			t.Errorf("--tail 0: %s must still hold", id)
		}
	}
}

// ---- the kick ----

func TestProveKickInKey(t *testing.T) {
	code, doc, out := proveJSON(t, proveScorePath("kick_in_key.cicada"))
	if code != 0 || !doc.Proved {
		t.Fatalf("exit %d\n%s", code, out)
	}
	g := doc.guarantee(t, "pitch.kick_in_key")
	if g.Checked != 8 || g.Skipped != 0 || len(g.Tracks) != 1 || g.Tracks[0].Track != "kit" {
		t.Errorf("pitch.kick_in_key = %+v, want 8 kick hits on kit", g)
	}
	if len(doc.Kicks) != 1 {
		t.Fatalf("kicks = %+v", doc.Kicks)
	}
	k := doc.Kicks[0]
	if k.Track != "kit" || k.Hits != 8 || k.Measured != 8 || k.Name == nil || *k.Name != "G1" || k.Degree == nil || *k.Degree != 1 || k.HzMedian == nil || k.CentsMedian == nil || *k.CentsMedian < 0 || *k.CentsMedian > 25 {
		t.Errorf("kick = %+v (name %v degree %v hz %v cents %v), want kit, 8 hits, G1, degree 1", k, k.Name, k.Degree, k.HzMedian, k.CentsMedian)
	}

	// Tuned to F sharp in G minor: exit 3, this guarantee only.
	code, doc, out = proveJSON(t, proveScorePath("kick_off_key.cicada"))
	if code != 3 || doc.Proved {
		t.Fatalf("off the key: exit %d\n%s", code, out)
	}
	for _, g := range doc.Guarantees {
		if wantProved := g.ID != "pitch.kick_in_key"; g.Proved != wantProved {
			t.Errorf("%s proved = %v, want %v", g.ID, g.Proved, wantProved)
		}
	}
	g = doc.guarantee(t, "pitch.kick_in_key")
	if g.Failed != 8 || len(g.Witnesses) != 8 {
		t.Fatalf("pitch.kick_in_key = %+v, want 8 of 8 failed", g)
	}
	w := g.Witnesses[0]
	if w.Track != "kit" || w.Bar != 1 || w.Beat != 1 || w.Name != "F#1" || w.Hz == nil || w.Cents == nil || string(w.Degree) != "null" || !strings.HasSuffix(w.Message, "F# is not a note of g minor") {
		t.Errorf("witness = %+v (degree %s)", w, w.Degree)
	}
	// A kick in the scale carries its degree in the witness when it is too far from the note.
	// (A tighter --kick-cents also tightens the settling test, so a kick that
	// settles 45 cents off A1 is tuned off by changing the score.)
	far := proveTempScore(t, strings.Replace(proveSource(t, "kick_in_key.cicada"), "bd_tune = 49Hz", "bd_tune = 53.2Hz", 1))
	code, doc, out = proveJSON(t, far)
	if code != 3 {
		t.Fatalf("a kick 45 cents from A1: exit %d\n%s", code, out)
	}
	if w := doc.guarantee(t, "pitch.kick_in_key").Witnesses[0]; string(w.Degree) != "2" || !strings.Contains(w.Message, "44.6 cents from the note, more than the 35 cents allowed") {
		t.Errorf("witness = %+v (degree %s)", w, w.Degree)
	}
	// A kick tuned to the tonic of another key fails in that key (--scene-key is read too).
	other := proveTempScore(t, strings.Replace(proveSource(t, "kick_in_key.cicada"), "key g minor", "key f# minor", 1))
	if code, _, out := proveJSON(t, other); code != 3 {
		t.Errorf("G1 in F# minor: exit %d, want 3\n%s", code, out)
	}
	if code, _, out := proveJSON(t, proveScorePath("kick_in_key.cicada"), "--scene-key", "groove=f#-minor"); code != 3 {
		t.Errorf("G1 in a scene in F# minor: exit %d, want 3\n%s", code, out)
	}
	// --unpitched leaves a drum track out.
	if code, doc, _ := proveJSON(t, proveScorePath("kick_off_key.cicada"), "--unpitched", "kit"); code != 0 || len(doc.guarantee(t, "pitch.kick_in_key").Tracks) != 0 {
		t.Errorf("--unpitched kit: exit %d", code)
	}
}

// judgeKick reads a measured pitch against the key in force.
func TestProveJudgeKickAgainstTheKey(t *testing.T) {
	source := proveSource(t, "kick_in_key.cicada")
	g1 := scoreaudition.KickHit{Track: "kit", Tick: 0, Hz: 49, Pitch: 31, Name: "G1", Cents: 0}
	f1sharp := scoreaudition.KickHit{Track: "kit", Tick: 0, Hz: 46.25, Pitch: 30, Name: "F#1", Cents: 0}
	args := proveArgs{opts: scoreaudition.PitchOptions{KickCents: 35}}
	cases := []struct {
		key     string
		hit     scoreaudition.KickHit
		pass    bool
		degree  int
		cents   float64
		kickMax float64
	}{
		{"g minor", g1, true, 1, 0, 35},
		{"f# minor", g1, false, 0, 0, 35}, // G is not in F sharp minor
		{"f major", f1sharp, false, 0, 0, 35},
		{"f# minor", f1sharp, true, 1, 0, 35},
		{"g minor", g1, false, 1, 40, 35},
		{"g minor", g1, true, 1, 40, 45},
		{"g minor", g1, true, 1, -35, 35},
		{"c dorian", g1, true, 5, 0, 35},
	}
	for _, c := range cases {
		report := proveReport(t, proveTempScore(t, strings.Replace(source, "key g minor", "key "+c.key, 1)))
		hit := c.hit
		hit.Cents = c.cents
		args.opts.KickCents = c.kickMax
		v := judgeKick(report, hit, args)
		if v.pass != c.pass || v.degree != c.degree {
			t.Errorf("%s in %s at %+v cents (limit %v): pass %v degree %d, want pass %v degree %d", hit.Name, c.key, c.cents, c.kickMax, v.pass, v.degree, c.pass, c.degree)
		}
	}
}

// ---- the exact guarantees ----

// proveReport reads a score as cicada prove does and returns the theory report.
func proveReport(t *testing.T, path string) *scoretheory.Report {
	t.Helper()
	inspection, err := inspectScore(path)
	if err != nil || inspection.semantic == nil {
		t.Fatalf("%s: %v", path, err)
	}
	report, err := scoretheory.ReadProject(inspection.score, inspection.semantic, scoretheory.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return report
}

const proveFeelScore = `cicada 2
title "feel"
tempo 100
key c major
seed 2026
track hook bell_keys {
  level = -6dB
}
pattern melody notes {
  gate = 80%
  FEEL
  c5 d5 e5 d5 c5 d5 e5 g5 e5 d5 c5 d5 e5 g5 e5 c5
}
scene tune { hook = melody }
song { tune*2 }
`

// A swing of 66 percent moves the odd steps 77 ticks of 240, and the largest
// swing the language allows, 75 percent, moves them exactly half a step, 120
// ticks. A hit at the midpoint keeps its order: only more than half fails.
func TestProveRhythmOrderAtTheMaximumSwing(t *testing.T) {
	for _, swing := range []string{"66%", "75%"} {
		path := proveTempScore(t, strings.Replace(proveFeelScore, "FEEL", "swing = "+swing, 1))
		_, doc, out := proveJSON(t, path)
		if g := doc.guarantee(t, "rhythm.order"); !g.Proved || g.Checked != 32 || g.Failed != 0 {
			t.Fatalf("swing %s: %+v\n%s", swing, g, out)
		}
	}
}

// Events the exact guarantees do not test are counted as skipped, with a reason.
func TestProveUntestedEventsAreSkipped(t *testing.T) {
	code, doc, out := proveJSON(t, proveScorePath("glass_bell.cicada"), "--role", "melody=free")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	for _, id := range []string{"melody.key", "melody.reasons", "harmony.rules"} {
		g := doc.guarantee(t, id)
		if g.Checked != 0 || g.Skipped != 14 || g.SkippedByReason["free_pattern"] != 14 {
			t.Errorf("%s: checked %d, skipped %d %v, want 14 skipped as free_pattern", id, g.Checked, g.Skipped, g.SkippedByReason)
		}
	}
	// Drum hits with no written step are skipped from rhythm.reasons, and an
	// event with no written step is skipped from rhythm.order.
	report := proveReport(t, proveScorePath("odd_hit.cicada"))
	report.Events[0].Step = -1
	exact := map[string]proveGuarantee{}
	for _, g := range exactGuarantees(report, proveArgs{}) {
		exact[g.ID] = g
	}
	if exact["rhythm.order"].SkippedByReason["no_written_step"] != 1 {
		t.Errorf("rhythm.order = %+v, want one event skipped with no_written_step", exact["rhythm.order"])
	}
}

// proveExact runs the exact guarantees of a report, by id.
func proveExact(report *scoretheory.Report, args proveArgs) map[string]proveGuarantee {
	out := map[string]proveGuarantee{}
	for _, g := range exactGuarantees(report, args) {
		out[g.ID] = g
	}
	return out
}

// TestProveExplainedAndOrderCountEvents shows that rhythm.explained and
// rhythm.order see an event the reading could not name or that playback moved:
// the repository's scores have none, so the report is edited here.
func TestProveExplainedAndOrderCountEvents(t *testing.T) {
	report := proveReport(t, proveScorePath("glass_bell.cicada"))
	if g := proveExact(report, proveArgs{}); !g["rhythm.explained"].Proved || !g["rhythm.order"].Proved || g["rhythm.explained"].Checked != 14 {
		t.Fatalf("before the edit: %+v", g)
	}
	report.Events[0].Named, report.Events[0].Origin = false, ""
	report.Events[3].Tick += 130 // more than half of a 240-tick step
	g := proveExact(report, proveArgs{})
	if e := g["rhythm.explained"]; e.Proved || e.Failed != 1 || len(e.Witnesses) != 1 || !strings.Contains(e.Witnesses[0].Message, "no written step of its pattern and has no stated origin") {
		t.Errorf("rhythm.explained = %+v", e)
	}
	if o := g["rhythm.order"]; o.Proved || o.Failed != 1 || !strings.Contains(o.Witnesses[0].Message, "moves it 130 ticks") || !strings.Contains(o.Witnesses[0].Message, "a move may be at most 120 ticks") {
		t.Errorf("rhythm.order = %+v", o)
	}
	// Exactly half a step keeps its order, and so does less.
	report.Events[3].Tick -= 10 // 120 ticks
	if o := proveExact(report, proveArgs{})["rhythm.order"]; !o.Proved {
		t.Errorf("a move of exactly 120 ticks of 240 keeps its order: %+v", o)
	}
	report.Events[3].Tick -= 1 // 119 ticks
	if o := proveExact(report, proveArgs{})["rhythm.order"]; !o.Proved {
		t.Errorf("a move of 119 ticks of 240 must pass: %+v", o)
	}
	report.Events[3].Tick += 2 // 121 ticks
	if o := proveExact(report, proveArgs{})["rhythm.order"]; o.Proved {
		t.Errorf("a move of 121 ticks of 240 must fail: %+v", o)
	}
}

// A drum hit that no rule explains has the reason none: rhythm.reasons fails
// and its witness names the hit. A hit gets that reason when its lane is nearly a
// repeating cell and the hit stands outside it, is no pickup, no fill and no
// ghost note (host/scoretheory/justify_drums.go, the end of the pass two).
func TestProveRhythmReasonsFailsOnAnUnexplainedHit(t *testing.T) {
	code, doc, out := proveJSON(t, proveScorePath("odd_hit.cicada"))
	if code != 3 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	g := doc.guarantee(t, "rhythm.reasons")
	if g.Proved || g.Checked != 28 || g.Failed != 2 || len(g.Witnesses) != 2 {
		t.Fatalf("rhythm.reasons = %+v, want 2 of 28 hits failed", g)
	}
	want := "kit, bar 1 beat 3.5, pattern beat step 11, cb: a hit with no stated reason"
	if g.Witnesses[0].Message != want || g.Witnesses[0].Pattern != "beat" || g.Witnesses[0].Note != "cb" {
		t.Errorf("witness = %+v, want %q", g.Witnesses[0], want)
	}
	for _, other := range doc.Guarantees {
		if other.ID != "rhythm.reasons" && !other.Proved {
			t.Errorf("%s fails: %+v", other.ID, other)
		}
	}
}

// --strict does not count a hit twice: a hit of reason none is one failure, and
// the hit_outside_cell finding that names it adds nothing.
func TestProveStrictCountsAHitOnce(t *testing.T) {
	report := proveReport(t, proveScorePath("odd_hit.cicada"))
	plain := proveExact(report, proveArgs{})["rhythm.reasons"]
	report.Findings = append(report.Findings, scoretheory.Finding{Code: "hit_outside_cell", Severity: scoretheory.SeverityInfo, Where: scoretheory.Where{Occurrences: 2}, Message: "two hits outside the cell"})
	strict := proveExact(report, proveArgs{strict: true})["rhythm.reasons"]
	if plain.Failed != 2 || strict.Failed != plain.Failed || strict.Failed > strict.Checked {
		t.Errorf("failed without --strict %d, with --strict %d of %d checked; want the same", plain.Failed, strict.Failed, strict.Checked)
	}
}

// The three scores of the review of the first pass. Each was proved false by
// a fault of the measure, not of the voice, and each is proved now:
//   - stacc128: a note whose gate is shorter than the 15 ms before its window
//     was missing from its own set of sounding notes;
//   - strum60: a held note was cut off at its end by the next note of the
//     strum, so the tail of its own sound was read as a stray partial;
//   - echo: a delay insert repeats earlier notes in the window.
func TestProveReviewScoresAreProved(t *testing.T) {
	// With --tail 0 no note rings, so the two faults of the measure cannot hide
	// behind the tail: the short note must be in its own sounding set, and the
	// held notes of the strum must still sound under the notes after them.
	for _, name := range []string{"stacc128.cicada", "strum60.cicada"} {
		if code, doc, out := proveJSON(t, proveScorePath(name), "--tail", "0"); code != 0 || !doc.Proved {
			t.Errorf("%s with --tail 0: exit %d\n%s", name, code, out)
		}
	}
	for _, name := range []string{"stacc128.cicada", "strum60.cicada", "echo.cicada"} {
		code, doc, out := proveJSON(t, proveScorePath(name))
		if code != 0 || !doc.Proved {
			t.Errorf("%s: exit %d\n%s", name, code, out)
			continue
		}
		for _, id := range proveNoteIDs {
			if g := doc.guarantee(t, id); g.Checked == 0 || g.Failed != 0 {
				t.Errorf("%s: %s = checked %d failed %d", name, id, g.Checked, g.Failed)
			}
		}
	}
}

// ---- --unmeasured and the starter song ----

// proveStarter is the score `cicada new` writes; sixteenth is the same score
// with the bass of all sixteenth notes the starter had before its last note was
// held. At 120 BPM a sixteenth is 125 ms, about 11 cycles of the lowest bass
// note, so no bass note has a window of 16 cycles.
func proveStarter(sixteenth bool) string {
	source := "title \"starter\"\n" + starterBody
	if sixteenth {
		source = strings.Replace(source, "6, . . 6, . . 7, -", "6, . . 6, . . 7, .", 1)
	}
	return source
}

func TestProveStarterIsProvedWithNoFlag(t *testing.T) {
	code, doc, out := proveJSON(t, proveTempScore(t, proveStarter(false)))
	if code != 0 || !doc.Proved {
		t.Fatalf("the starter must be proved with no flag: exit %d\n%s", code, out)
	}
	row := doc.row(t, "pitch.sounds_written", "bass")
	if row.State != "measured" || row.Measured == 0 {
		t.Errorf("bass = %+v, want some measured notes", row)
	}
}

func TestProveSideStreetKeys(t *testing.T) {
	path := filepath.Join(repositoryRoot(), "examples", "detail", "side-street.cicada")
	code, doc, out := proveJSON(t, path, "--unpitched", "shaker", "--pitch-detail", "keys", "--require-measured", "keys")
	if code != 0 || !doc.Proved {
		t.Fatalf("keys proof exit %d: %.400s", code, out)
	}
	for _, id := range proveNoteIDs {
		row := doc.row(t, id, "keys")
		if row.Measured != 84 || row.ShortWindows != 8 || row.Skipped != 0 || row.Failed != 0 || !row.Proved {
			t.Fatalf("keys %s: %+v", id, row)
		}
	}
	var result proveDocument
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	if result.PitchDetail == nil || len(result.PitchDetail.Notes) != 84 {
		t.Fatal("missing keys")
	}
	chords, separated := 0, 0
	for _, n := range result.PitchDetail.Notes {
		if n.PianoResidualDB != nil {
			separated++
			if *n.PianoResidualDB > -30 {
				t.Errorf("poor fit: %+v", n)
			}
		}
		if n.SoundsWritten != "pass" || n.LoudestIsWritten != "pass" || n.HarmonicPartials != "pass" {
			t.Errorf("missing verdict: %+v", n)
		}
		if n.Method == "chord" {
			chords++
			if n.FundamentalHz <= 0 || n.SpreadCents == nil || *n.SpreadCents > 5 || n.SoundsWritten != "pass" {
				t.Errorf("bad chord reading %+v", n)
			}
		}
	}
	if chords != 8 || separated != 56 {
		t.Fatalf("%d short chord readings, %d separated", chords, separated)
	}
}

func TestProveSideStreetBass(t *testing.T) {
	path := filepath.Join(repositoryRoot(), "examples", "detail", "side-street.cicada")
	code, doc, out := proveJSON(t, path, "--unpitched", "shaker", "--pitch-detail", "bass", "--require-measured", "bass")
	if code != 0 || !doc.Proved {
		t.Fatalf("Side Street exit %d: %.1200s", code, out)
	}
	for _, id := range proveNoteIDs {
		row := doc.row(t, id, "bass")
		if row.Measured != 32 || row.ShortWindows != 32 || row.PeriodWindows != 18 || row.Failed != 0 || row.Skipped != 0 || !row.Proved {
			t.Errorf("%s: %+v", id, row)
		}
	}
	var result proveDocument
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	d := result.PitchDetail
	if d == nil || d.Track != "bass" || len(d.Notes) != 32 {
		t.Fatalf("pitch detail: %+v", d)
	}
	counts := map[string]int{}
	for _, n := range d.Notes {
		counts[n.Method]++
		if n.SoundsWritten != "pass" || n.LoudestIsWritten != "pass" || n.HarmonicPartials != "pass" || n.OffsetCents == nil || n.LoudestHz <= 0 || n.Note == "" || n.Bar < 1 {
			t.Errorf("missing evidence: %+v", n)
		}
		if n.Method == "period" {
			if n.PeriodHz <= 0 || n.SpreadCents == nil || *n.SpreadCents > 5 || n.Correlation < 0.995 || n.Harmonics < 2 {
				t.Errorf("weak period: %+v", n)
			}
		} else if n.SpreadCents != nil || n.PeriodHz != 0 {
			t.Errorf("unexpected period: %+v", n)
		}
	}
	if counts["period"] != 18 || counts["overlap"] != 14 {
		t.Fatal(counts)
	}
}

func TestProveShortBassPassAndFail(t *testing.T) {
	const score = `cicada 2
tempo 120
key a minor
instrument sub {
 voice poly { out = sine(pitch * 1.0) * env(gate,300ms) * 0.12 }
}
track bass sub {}
pattern pulse performance length=3840ticks {
 note 33 at=0ticks length=408ticks velocity=96;
 note 33 at=1920ticks length=120ticks velocity=96;
}
scene a { bass=pulse }
song { a }
`
	for _, sharp := range []bool{false, true} {
		src := score
		if sharp {
			src = strings.Replace(src, "* 1.0", "* 1.03", 1)
		}
		path := proveTempScore(t, src)
		code, doc, out := proveJSON(t, path)
		wantExit, wantFailed := 0, 0
		if sharp {
			wantExit, wantFailed = 3, 1
		}
		if code != wantExit || doc.Proved == sharp {
			t.Fatalf("sharp=%v exit %d: %.1200s", sharp, code, out)
		}
		row := doc.row(t, "pitch.sounds_written", "bass")
		if row.Measured != 1 || row.ShortWindows != 1 || row.Skipped != 1 || row.SkippedByReason["short"] != 1 || row.Proved == sharp || row.Failed != wantFailed || doc.Thresholds.SoloMinCycles != 8 || doc.Thresholds.SoloStabilityCents != 5 {
			t.Errorf("sharp=%v %+v %+v", sharp, row, doc.Thresholds)
		}
		if sharp {
			if len(row.Witnesses) != 1 || !strings.Contains(row.Witnesses[0].Message, "no peak within") {
				t.Errorf("missing detuning witness %+v", row)
			}
			code, doc, _ = proveJSON(t, path, "--unmeasured", "bass")
			if code != 2 || doc.Error == nil || doc.Error.Code != "measured_track" {
				t.Fatal("waived a measured failure", code, doc.Error)
			}
		} else if code, text, _ := runProve(path); code != 0 || !strings.Contains(text, "1 measured in short windows") {
			t.Errorf("missing coverage: %s", text)
		}
	}
}

func TestProveUnmeasuredAcceptsATrackTheGateCannotMeasure(t *testing.T) {
	path := proveTempScore(t, proveStarter(true))
	code, doc, out := proveJSON(t, path)
	if code != 3 || doc.Proved {
		t.Fatalf("a bass of sixteenth notes is not proved: exit %d\n%s", code, out)
	}
	row := doc.row(t, "pitch.sounds_written", "bass")
	if row.State != "not_measured" || row.Proved || row.SharePercent != nil || row.Skipped != 48 || len(row.Witnesses) != 1 {
		t.Fatalf("bass = %+v", row)
	}
	want := "bass: none of its 48 notes could be measured (16 short, 32 unstable); hold one note of this track for at least 16 cycles (204 ms at its lowest note), or name the track in --unmeasured (in --unpitched if it is an effect)"
	if row.Witnesses[0].Message != want {
		t.Errorf("witness = %q, want %q", row.Witnesses[0].Message, want)
	}
	code, doc, out = proveJSON(t, path, "--unmeasured", "bass")
	if code != 0 || !doc.Proved {
		t.Fatalf("--unmeasured bass: exit %d\n%s", code, out)
	}
	if len(doc.Declared.Unmeasured) != 1 || doc.Declared.Unmeasured[0] != "bass" || len(doc.Declared.Unpitched) != 0 {
		t.Errorf("declared = %+v", doc.Declared)
	}
	for _, id := range proveNoteIDs {
		row := doc.row(t, id, "bass")
		if row.State != "not_measured" || row.SharePercent != nil || !row.Proved || len(row.Witnesses) != 0 {
			t.Errorf("%s: bass = %+v, want not_measured, no share, accepted", id, row)
		}
	}
}

func TestProveUnmeasuredOnAMeasuredTrackIsRefused(t *testing.T) {
	code, doc, out := proveJSON(t, proveTempScore(t, proveStarter(false)), "--unmeasured", "bass")
	if code != 2 || doc.OK || doc.Error == nil || doc.Error.Code != "measured_track" || !strings.Contains(doc.Error.Message, `track "bass" has `) || !strings.Contains(doc.Error.Message, " measured notes") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	checkErrorGuarantees(t, []string{"--unmeasured bass"}, doc)
	// The flag cannot hide a failing track either: the sync lead fails and is measured for all three statements.
	code, doc, out = proveJSON(t, proveScorePath("sync_lead.cicada"), "--unmeasured", "hook")
	if code != 2 || doc.Error == nil || doc.Error.Code != "measured_track" {
		t.Errorf("a failing measured track: exit %d\n%s", code, out)
	}
	code, doc, out = proveJSON(t, proveTempScore(t, proveStarter(true)), "--unmeasured", "nope")
	if code != 2 || doc.Error == nil || doc.Error.Code != "unknown_track" || !strings.Contains(strings.Join(doc.Error.ValidTracks, ","), "bass") {
		t.Errorf("unknown track: exit %d\n%s", code, out)
	}
}

// The plain sync_lead voice has a third harmonic more than 6 dB over every
// octave of the written note: the one score of the repository that fails
// pitch.loudest_is_written.
func TestProveSyncLeadIsNotProved(t *testing.T) {
	path := proveScorePath("sync_lead.cicada")
	code, doc, out := proveJSON(t, path)
	if code != 3 || doc.Proved {
		t.Fatalf("exit %d\n%s", code, out)
	}
	for _, g := range doc.Guarantees {
		if wantProved := g.ID != "pitch.loudest_is_written"; g.Proved != wantProved {
			t.Errorf("%s proved = %v, want %v", g.ID, g.Proved, wantProved)
		}
	}
	g := doc.guarantee(t, "pitch.loudest_is_written")
	row := g.Tracks[0]
	if g.Checked != 10 || g.Failed != 10 || row.Track != "hook" || row.Measured != 10 || row.Failed != 10 || row.Shared != 4 || row.SharePercent == nil || *row.SharePercent != 0 {
		t.Fatalf("pitch.loudest_is_written = %+v, want hook 10 of 10 failed, 4 shared, 0 percent", g)
	}
	w := row.Witnesses[0]
	if w.Note != "C4" || w.OwnLoudest == nil || w.OwnLoudest.Name != "G5" || w.OwnLoudest.Ratio != 3 || !near(w.WrittenVsOwnDB, -6.6) {
		t.Errorf("witness = %+v, own %+v, against it %v dB; want C4, G5 at 3.000 times, -6.6 dB", w, w.OwnLoudest, w.WrittenVsOwnDB)
	}
	// A floor of -12 dB passes the ten notes; 6 judged against 8 shared is
	// more than a quarter, so the track is measured and the score passes.
	code, doc, out = proveJSON(t, path, "--fundamental-floor", "-12")
	if row := doc.row(t, "pitch.loudest_is_written", "hook"); code != 0 || row.Failed != 0 || row.State != "measured" || row.Shared != 8 || row.Measured != 6 {
		t.Errorf("--fundamental-floor -12: exit %d, row %+v\n%s", code, row, out)
	}
}
