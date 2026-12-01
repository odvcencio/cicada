package edit_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/edit/editlog"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

const busBaseScore = `cicada 2
tempo 120
key a minor
fx room reverb {}

track kick acid {}
track bass acid {}
pattern p1 acid { 1 . 5 . }
scene main { kick = p1 bass = p1 }
song { main }
`

type busProjectCompiler struct{}

func (busProjectCompiler) Compile(source []byte, _ map[string][]byte) (*edits.Plan, error) {
	score, ds := notation.Parse(source)
	for _, d := range ds {
		if d.Severity == "error" {
			return nil, errors.New(d.Message)
		}
	}
	p, ds := project.FromScore(score)
	if p == nil {
		return nil, errors.New("project compile failed")
	}
	for _, d := range ds {
		if d.Severity == "error" {
			return nil, errors.New(d.Message)
		}
	}
	if err := project.ValidateProject(p); err != nil {
		return nil, err
	}
	return project.EditPlan(p, source), nil
}

func applyBusIntent(t *testing.T, source string, intent edits.Intent, upgrade bool) (*edits.Result, error) {
	t.Helper()
	opts := edits.Options{Compiler: busProjectCompiler{}}
	if upgrade {
		opts.Edition = 1
		opts.UpgradeEdition = func(src []byte, _ map[string][]byte) ([]byte, []edits.File, error) {
			return bytes.Replace(src, []byte("cicada 1\n"), []byte("cicada 2\n"), 1), nil, nil
		}
	}
	return edits.Apply([]byte(source), edits.Envelope{Version: 1, Revision: edits.Revision([]byte(source)), Intents: []edits.Intent{intent}}, opts)
}

func TestAddAndRemoveBus(t *testing.T) {
	for _, newline := range []string{"\n", "\r\n"} {
		src := strings.ReplaceAll(busBaseScore, "\n", newline)
		res, err := applyBusIntent(t, src, &edits.AddBus{Name: "drums"}, false)
		if err != nil {
			t.Fatalf("%q: AddBus failed: %v", newline, err)
		}
		got := string(res.Source)
		if !strings.Contains(got, "bus drums {"+newline+"  out = master"+newline+"}") {
			t.Fatalf("%q: unexpected bus declaration:\n%s", newline, got)
		}
		if res.Label != "Mix: bus drums added (out = master)" {
			t.Fatalf("unexpected label %q", res.Label)
		}
		// Route to music with initial level, then remove by Bus and by Entity.
		resMusic, err := applyBusIntent(t, got, &edits.AddBus{Name: "synths", Out: "music", Level: json.RawMessage(`"-3.47dB"`)}, false)
		if err != nil {
			t.Fatalf("AddBus synths failed: %v", err)
		}
		if !strings.Contains(string(resMusic.Source), "bus synths {"+newline+"  level = -3.47dB"+newline+"  out = music"+newline+"}") {
			t.Fatalf("unexpected synths declaration:\n%s", resMusic.Source)
		}
		// Remove by Bus name.
		rem1, err := applyBusIntent(t, string(resMusic.Source), &edits.RemoveBus{Bus: "synths"}, false)
		if err != nil || strings.Contains(string(rem1.Source), "bus synths") {
			t.Fatalf("RemoveBus by name failed: %v\n%s", err, rem1.Source)
		}
		// Remove by EntityID.
		rem2, err := applyBusIntent(t, string(rem1.Source), &edits.RemoveBus{Entity: "bus:drums"}, false)
		if err != nil || string(rem2.Source) != src {
			t.Fatalf("RemoveBus by entity failed: %v\ngot:\n%q\nwant:\n%q", err, rem2.Source, src)
		}
	}
}

func TestAddBusValidationLimitsReservedAndDuplicates(t *testing.T) {
	// Reserved names.
	for _, reserved := range []string{"music", "sfx", "master"} {
		_, err := applyBusIntent(t, busBaseScore, &edits.AddBus{Name: reserved}, false)
		var reason *edits.ReasonError
		if !errors.As(err, &reason) || reason.Reason != "reserved_name" {
			t.Fatalf("reserved %q: got %v (%+v)", reserved, err, reason)
		}
	}
	// Duplicate bus.
	withBus, err := applyBusIntent(t, busBaseScore, &edits.AddBus{Name: "drums"}, false)
	if err != nil {
		t.Fatal(err)
	}
	_, err = applyBusIntent(t, string(withBus.Source), &edits.AddBus{Name: "drums"}, false)
	var reason *edits.ReasonError
	if !errors.As(err, &reason) || reason.Reason != "already_exists" {
		t.Fatalf("duplicate bus: got %v (%+v)", err, reason)
	}
	// Name taken by track.
	_, err = applyBusIntent(t, busBaseScore, &edits.AddBus{Name: "kick"}, false)
	if !errors.As(err, &reason) || reason.Reason != "name_taken" {
		t.Fatalf("track collision: got %v (%+v)", err, reason)
	}
	// Enforce MaxGroupBuses = 8.
	cur := busBaseScore
	for i := 0; i < engine.MaxGroupBuses; i++ {
		res, err := applyBusIntent(t, cur, &edits.AddBus{Name: "grp_" + string(rune('a'+i))}, false)
		if err != nil {
			t.Fatalf("bus %d: %v", i, err)
		}
		cur = string(res.Source)
	}
	_, err = applyBusIntent(t, cur, &edits.AddBus{Name: "grp_ninth"}, false)
	if !errors.As(err, &reason) || reason.Reason != "bus_limit" {
		t.Fatalf("9th bus should fail with bus_limit, got %v (%+v)", err, reason)
	}
}

func TestAddBusEdition1Gate(t *testing.T) {
	ed1 := `cicada 1
tempo 120
track kick acid {}
pattern p1 acid { 1 . 5 . }
scene main { kick = p1 }
song { main }
`
	_, err := applyBusIntent(t, ed1, &edits.AddBus{Name: "drums"}, true)
	var reason *edits.ReasonError
	if !errors.As(err, &reason) || reason.Reason != "edition_upgrade_needed" {
		t.Fatalf("expected edition_upgrade_needed, got %v (%+v)", err, reason)
	}
	res, err := applyBusIntent(t, ed1, &edits.AddBus{Name: "drums", ConfirmUpgrade: true}, true)
	if err != nil {
		t.Fatalf("confirmed upgrade failed: %v", err)
	}
	if !strings.HasPrefix(string(res.Source), "cicada 2\n") || !strings.Contains(string(res.Source), "bus drums {") {
		t.Fatalf("unexpected upgraded score:\n%s", res.Source)
	}
}

func TestRemoveBusRefusesStillUsed(t *testing.T) {
	used := `cicada 2
tempo 120
key a minor
fx pump comp { sidechain = kick }
bus drums {
  out = master
  insert = pump
}
track kick acid {}
track bass acid { out = drums }
pattern p1 acid { 1 . 5 . }
scene main { kick = p1 bass = p1 }
song { main }
`
	_, err := applyBusIntent(t, used, &edits.RemoveBus{Bus: "drums"}, false)
	var reason *edits.ReasonError
	if !errors.As(err, &reason) || reason.Reason != "still_used" {
		t.Fatalf("expected still_used, got %v (%+v)", err, reason)
	}
	joined := strings.Join(reason.Uses, "\n")
	for _, want := range []string{"track bass out", "effect pump insert"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("Uses missing %q:\n%s", want, joined)
		}
	}
}

func TestGroupBusInsertsSidechainSendsAndLevelOff(t *testing.T) {
	res, err := applyBusIntent(t, busBaseScore, &edits.AddBus{Name: "drums"}, false)
	if err != nil {
		t.Fatal(err)
	}
	cur := string(res.Source)
	// All 11 track-route kinds can be inserted on a user group bus (up to 8 per chain; verify all kinds individually first).
	for _, kind := range []string{"drive", "eq", "comp", "deesser", "ampcab", "chorus", "transient", "width", "multiband", "phaser", "delay", "tape", "reverb"} {
		name := "fx_" + kind
		added, err := applyBusIntent(t, cur, &edits.AddEffect{Name: name, EffectKind: kind, InsertOn: "drums"}, false)
		if err != nil {
			t.Fatalf("AddEffect %s on group bus failed: %v", kind, err)
		}
		if !strings.Contains(string(added.Source), "insert = "+name) {
			t.Fatalf("%s not inserted on drums:\n%s", kind, added.Source)
		}
		// RemoveEffect cleans up the insert and declaration.
		removed, err := applyBusIntent(t, string(added.Source), &edits.RemoveEffect{Name: name}, false)
		if err != nil {
			t.Fatalf("RemoveEffect %s on group bus failed: %v", kind, err)
		}
		if string(removed.Source) != cur {
			t.Fatalf("RemoveEffect %s did not restore score:\n%s", kind, removed.Source)
		}
	}
	// Master-only kinds are refused on group bus.
	for _, kind := range []string{"limiter", "convolution"} {
		_, err := applyBusIntent(t, cur, &edits.AddEffect{Name: "bad_" + kind, EffectKind: kind, InsertOn: "drums"}, false)
		var reason *edits.ReasonError
		if !errors.As(err, &reason) || reason.Reason != "effect_route" {
			t.Fatalf("%s on group bus: got %v (%+v)", kind, err, reason)
		}
	}
	// Max 8 inserts on group bus.
	chainSrc := cur
	for i := 0; i < 8; i++ {
		name := "st_" + string(rune('a'+i))
		r, err := applyBusIntent(t, chainSrc, &edits.AddEffect{Name: name, EffectKind: "drive", InsertOn: "drums"}, false)
		if err != nil {
			t.Fatalf("stage %d: %v", i, err)
		}
		chainSrc = string(r.Source)
	}
	_, err = applyBusIntent(t, chainSrc, &edits.AddEffect{Name: "st_9", EffectKind: "drive", InsertOn: "drums"}, false)
	var reason *edits.ReasonError
	if !errors.As(err, &reason) || reason.Reason != "insert_chain_full" {
		t.Fatalf("9th insert: got %v (%+v)", err, reason)
	}
	// Before/After anchor resolution without InsertOn finds the group bus chain.
	placed, err := applyBusIntent(t, chainSrc, &edits.RemoveEffect{Name: "st_h"}, false)
	if err != nil {
		t.Fatal(err)
	}
	beforeRes, err := applyBusIntent(t, string(placed.Source), &edits.AddEffect{Name: "mid_eq", EffectKind: "eq", Before: "st_b"}, false)
	if err != nil || !strings.Contains(string(beforeRes.Source), "st_a -> mid_eq -> st_b") {
		t.Fatalf("Before anchor on group bus failed: %v\n%s", err, beforeRes.Source)
	}
	// Compressor on group bus: accepts track sidechain, rejects music/sfx, clears with "none".
	compRes, err := applyBusIntent(t, cur, &edits.AddEffect{Name: "bus_glue", EffectKind: "comp", InsertOn: "drums", Settings: map[string]json.RawMessage{"sidechain": json.RawMessage(`"kick"`)}}, false)
	if err != nil || !strings.Contains(string(compRes.Source), "sidechain = kick") {
		t.Fatalf("group bus comp sidechain failed: %v\n%s", err, compRes.Source)
	}
	if _, err := applyBusIntent(t, string(compRes.Source), &edits.SetParam{Entity: "param:bus_glue.sidechain", Value: json.RawMessage(`"music"`)}, false); !errors.As(err, &reason) || reason.Reason != "sidechain_unavailable" {
		t.Fatalf("group bus comp should refuse music sidechain, got %v", err)
	}
	cleared, err := applyBusIntent(t, string(compRes.Source), &edits.SetParam{Entity: "param:bus_glue.sidechain", Value: json.RawMessage(`"none"`)}, false)
	if err != nil || strings.Contains(string(cleared.Source), "sidechain") {
		t.Fatalf("clearing sidechain with none failed: %v\n%s", err, cleared.Source)
	}
	// Group bus level = off and send work cleanly.
	offRes, err := applyBusIntent(t, cur, &edits.SetParam{Entity: "param:drums.level", Value: json.RawMessage(`"off"`)}, false)
	if err != nil || !strings.Contains(string(offRes.Source), "level = off") || strings.Contains(string(offRes.Source), "mute =") {
		t.Fatalf("group bus level off failed: %v\n%s", err, offRes.Source)
	}
	sendRes, err := applyBusIntent(t, string(offRes.Source), &edits.SetParam{Entity: "param:drums.send.room", Value: json.RawMessage(`"-12dB"`)}, false)
	if err != nil || !strings.Contains(string(sendRes.Source), "send room = -12dB") {
		t.Fatalf("group bus send failed: %v\n%s", err, sendRes.Source)
	}
}

func TestBusUndoRedoRoundTrip(t *testing.T) {
	scorePath := filepath.Join(t.TempDir(), "main.cicada")
	v0 := []byte(busBaseScore)
	addRes, err := applyBusIntent(t, string(v0), &edits.AddBus{Name: "drums"}, false)
	if err != nil {
		t.Fatal(err)
	}
	v1 := addRes.Source
	fxRes, err := applyBusIntent(t, string(v1), &edits.AddEffect{Name: "bus_eq", EffectKind: "eq", InsertOn: "drums"}, false)
	if err != nil {
		t.Fatal(err)
	}
	v2 := fxRes.Source

	now := time.Now().UTC()
	if err := editlog.RecordApply(scorePath, v0, v1, addRes.Label, "studio", "", now); err != nil {
		t.Fatal(err)
	}
	if err := editlog.RecordApply(scorePath, v1, v2, fxRes.Label, "studio", "", now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}

	_, undo1, err := editlog.PeekUndo(scorePath, v2)
	if err != nil || !bytes.Equal(undo1, v1) {
		t.Fatalf("PeekUndo v2->v1: err=%v", err)
	}
	if err := editlog.CommitUndo(scorePath); err != nil {
		t.Fatal(err)
	}
	_, undo0, err := editlog.PeekUndo(scorePath, v1)
	if err != nil || !bytes.Equal(undo0, v0) {
		t.Fatalf("PeekUndo v1->v0: err=%v", err)
	}
	if err := editlog.CommitUndo(scorePath); err != nil {
		t.Fatal(err)
	}
	_, redo1, err := editlog.PeekRedo(scorePath, v0)
	if err != nil || !bytes.Equal(redo1, v1) {
		t.Fatalf("PeekRedo v0->v1: err=%v", err)
	}
	if err := editlog.CommitRedo(scorePath); err != nil {
		t.Fatal(err)
	}
	_, redo2, err := editlog.PeekRedo(scorePath, v1)
	if err != nil || !bytes.Equal(redo2, v2) {
		t.Fatalf("PeekRedo v1->v2: err=%v", err)
	}
}
