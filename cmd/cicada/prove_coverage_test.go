package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestProveRequireMeasured(t *testing.T) {
	// Only the first note is measurable. It passes, even at a 100% pass threshold.
	inTune := strings.NewReplacer("1.03", "1.00", "2.06", "2.00", "3.09", "3.00").Replace(proofDetunedBass)
	startMCPIn(t, filepath.Dir(proveTempScore(t, inTune)), false)
	code, normal, _ := proveJSON(t, "main.cicada", "--share", "100")
	if code != 0 || !normal.Proved {
		t.Fatalf("ordinary proof: exit %d, error %+v", code, normal.Error)
	}
	doc, bad := mcpDocument(t, "prove", `{"score":"main.cicada","require_measured":["bass"]}`)
	if bad || doc["ok"] != true || doc["proved"] != false {
		t.Fatalf("coverage proof: %.500s", mustMarshal(doc))
	}
	var proof proveDocument
	if err := json.Unmarshal(mustMarshal(doc), &proof); err != nil {
		t.Fatal(err)
	}
	if strings.Join(proof.Declared.RequireMeasured, ",") != "bass" {
		t.Fatal(proof.Declared)
	}
	checked := 0
	for _, g := range proof.Guarantees {
		if !strings.HasPrefix(g.ID, "pitch.") || g.ID == "pitch.kick_in_key" {
			continue
		}
		checked++
		if g.Proved || g.Failed != 0 || g.Skipped != 1 || g.Checked != 1 || len(g.Witnesses) != 1 || len(g.Tracks) != 1 {
			t.Fatalf("%s: %+v", g.ID, g)
		}
		r, w := g.Tracks[0], g.Witnesses[0]
		if r.Proved || r.SharePercent == nil || *r.SharePercent != 100 || w.Tick == nil || *w.Tick != 1920 || w.Note == "" || w.SkipReason != "short" || w.Loudest != nil {
			t.Errorf("coverage row %+v witness %+v", r, w)
		}
	}
	if checked != 3 {
		t.Fatalf("checked %d guarantees", checked)
	}
	if code, text, _ := runProve("main.cicada", "--require-measured", "bass"); code != 3 || !strings.Contains(text, "1 of 2 notes measured, 0 failed") || !strings.Contains(text, "first reason: short") {
		t.Errorf("exit %d: %s", code, text)
	}
}

func TestProveRequireMeasuredKicks(t *testing.T) {
	code, doc, _ := proveJSON(t, proveScorePath("kick_in_key.cicada"), "--require-measured", "kit")
	if code != 0 || !doc.Proved {
		t.Fatalf("measured kicks: exit %d, error %+v", code, doc.Error)
	}
	code, doc, _ = proveJSON(t, proveScorePath("kick_sweep_60ms.cicada"), "--require-measured", "kit")
	r := doc.row(t, "pitch.kick_in_key", "kit")
	if code != 3 || r.Proved || r.Failed != 0 || r.Skipped == 0 || len(r.Witnesses) != 1 || r.Witnesses[0].SkipReason != "unsettled" {
		t.Errorf("unsettled kicks: exit %d %+v", code, r)
	}
}

func TestProveRequireMeasuredNeedsEvents(t *testing.T) {
	hat := strings.Replace(proveSource(t, "kick_in_key.cicada"), "bd: x... x... x... x...", "cb: x.x. x.x. x.x. x.x.", 1)
	code, doc, _ := proveJSON(t, proveTempScore(t, hat), "--require-measured", "kit")
	if code != 2 || doc.Error == nil || doc.Error.Code != "nothing_to_measure" {
		t.Errorf("no kicks: exit %d error %+v", code, doc.Error)
	}
}

func TestProveRequireMeasuredKeepsFailure(t *testing.T) {
	code, doc, _ := proveJSON(t, proveTempScore(t, proofDetunedBass), "--require-measured", "bass")
	r := doc.row(t, "pitch.sounds_written", "bass")
	if code != 3 || r.Failed != 1 || r.Skipped != 1 || len(r.Witnesses) != 2 || r.Witnesses[0].SkipReason != "short" || r.Witnesses[1].OffsetCents == nil {
		t.Errorf("exit %d: %+v", code, r)
	}
}
