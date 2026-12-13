package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	edits "m31labs.dev/cicada/edit"
)

type applyJSONResult struct {
	Schema          string            `json:"schema"`
	OK              bool              `json:"ok"`
	Outcome         string            `json:"outcome"`
	RequestID       string            `json:"request_id"`
	Replayed        bool              `json:"replayed"`
	Generation      string            `json:"generation"`
	GenerationAfter string            `json:"generation_after"`
	SourceRevision  string            `json:"source_revision"`
	Written         bool              `json:"written"`
	Published       bool              `json:"published"`
	HistoryRecorded bool              `json:"history_recorded"`
	LogAppended     bool              `json:"log_appended"`
	OperationID     string            `json:"operation_id"`
	RecoveryPending bool              `json:"recovery_pending"`
	DryRun          bool              `json:"dry_run"`
	Changed         bool              `json:"changed"`
	RevisionBefore  string            `json:"revision_before"`
	RevisionAfter   string            `json:"revision_after"`
	Intents         []applyIntentJSON `json:"intents"`
	Diff            string            `json:"diff"`
	Error           *applyErrorJSON   `json:"error"`
}

const applyJSONScore = "cicada 2\ntempo 120\ntrack bass acid { cutoff = 620Hz }\ntrack lead piano {}\npattern riff { a1 . c2 . e2 . a1 . }\npattern take performance length=3840ticks {\n  note 60 at=960ticks length=480ticks velocity=90;\n}\nscene main { bass = riff lead = take }\nsong { main*2 }\n"

func runApplyJSON(t *testing.T, intents string, extra ...string) (applyJSONResult, error, string) {
	t.Helper()
	dir := t.TempDir()
	score := filepath.Join(dir, "song.cicada")
	if err := os.WriteFile(score, []byte(applyJSONScore), 0o644); err != nil {
		t.Fatal(err)
	}
	envelope := filepath.Join(dir, "intents.json")
	if err := os.WriteFile(envelope, []byte(`{"version":1,"intents":[`+intents+`]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, a := range extra {
		if a == "--write" {
			cic24c1FillEnvelopeFile(t, score, envelope)
		}
	}
	var stdout bytes.Buffer
	err := applyCommandWithHooks(append([]string{score, envelope, "--json"}, extra...), &stdout, nil)
	var result applyJSONResult
	if decodeErr := json.Unmarshal(stdout.Bytes(), &result); decodeErr != nil {
		t.Fatalf("apply --json stdout is not one JSON document: %v\n%s", decodeErr, stdout.String())
	}
	if result.Schema != applySchema {
		t.Fatalf("schema %q", result.Schema)
	}
	return result, err, score
}

func TestApplyJSONReportsTheWrittenRevision(t *testing.T) {
	result, err, score := runApplyJSON(t, `{"kind":"setparam","entity":"param:bass.cutoff","value":"900Hz"},{"kind":"setpatternsettings","entity":"pattern:riff","swing100":5600,"gate":60,"transpose":0}`, "--write")
	if err != nil || !result.OK || !result.Written || !result.Published || !result.HistoryRecorded || !result.LogAppended || result.OperationID != "" || result.RecoveryPending || !result.Changed || result.Error != nil {
		t.Fatalf("apply --json --write: %v %+v", err, result)
	}
	written, readErr := os.ReadFile(score)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if result.RevisionBefore != edits.Revision([]byte(applyJSONScore)) || result.RevisionAfter != edits.Revision(written) || !strings.Contains(result.Diff, "+track bass acid { cutoff = 900Hz }") {
		t.Fatalf("revisions or diff: %+v", result)
	}
	if len(result.Intents) != 2 || result.Intents[0].Kind != "setparam" || result.Intents[1].Index != 1 || result.Intents[1].Label == "" {
		t.Fatalf("intents: %+v", result.Intents)
	}
}

func TestApplyJSONDryRunWritesNothing(t *testing.T) {
	result, err, score := runApplyJSON(t, `{"kind":"setparam","entity":"param:bass.cutoff","value":"900Hz"}`)
	unchanged, _ := os.ReadFile(score)
	if err != nil || !result.OK || result.Written || !result.Changed || string(unchanged) != applyJSONScore || result.Diff == "" {
		t.Fatalf("dry run: %v %+v", err, result)
	}
}

// TestApplyErrorsNameTheFailingIntent checks the prose and the JSON of a
// decoding error, a handler error and a note refusal.
func TestApplyErrorsNameTheFailingIntent(t *testing.T) {
	for _, tc := range []struct {
		name, intents, stage, kind, field, reason, prose string
	}{
		{"decode", `{"kind":"setparam","entity":"param:bass.cutoff","value":"900Hz"},{"kind":"setpatternsettings","entity":"pattern:riff","swing100":"wide"}`, "decode", "setpatternsettings", "swing100", "", "intents[1].swing100 (setpatternsettings): "},
		{"entity", `{"kind":"setparam","entity":"param:bass.cutoff","value":"900Hz"},{"kind":"togglestep","entity":"step:nosuch/0"}`, "intent_refused", "togglestep", "entity", "", `intents[1].entity (togglestep): unknown pattern "nosuch"`},
		{"note", `{"kind":"editnotes","entity":"pattern:take","op":"insert","insert":[{"at":1200,"pitch":60,"length":240,"velocity":100}]}`, "intent_refused", "editnotes", "", "overlap", "intents[0] (editnotes): "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err, score := runApplyJSON(t, tc.intents, "--write")
			if err == nil || !strings.HasPrefix(err.Error(), tc.prose) {
				t.Fatalf("prose error %q, want the prefix %q", err, tc.prose)
			}
			failure := result.Error
			if result.OK || result.Written || failure == nil || failure.Code != tc.stage || failure.Index == nil || failure.Kind != tc.kind || failure.Field != tc.field || failure.Reason != tc.reason {
				t.Fatalf("JSON error: %+v", failure)
			}
			if tc.reason != "" && (failure.Diagnostic != "CICADA-NOTES" || failure.Note["pitch"] != float64(60)) {
				t.Fatalf("note refusal as data: %+v", failure)
			}
			if data, _ := os.ReadFile(score); string(data) != applyJSONScore {
				t.Fatal("a failed batch changed the score")
			}
		})
	}
}

// TestApplyRefusesAnEffectNoChainHolds declares a comp and a limiter without
// inserton and without a later intent that inserts them: the addeffect is
// refused by name after the last intent, and nothing is written. With the
// insert chains set in the same envelope it applies.
func TestApplyRefusesAnEffectNoChainHolds(t *testing.T) {
	for _, intent := range []string{`{"kind":"addeffect","name":"glue","effectkind":"comp"}`, `{"kind":"setparam","entity":"param:bass.level","value":"-3dB"},{"kind":"addeffect","name":"ceiling","effectkind":"limiter"}`} {
		result, err, score := runApplyJSON(t, intent, "--write")
		failure := result.Error
		if err == nil || result.OK || failure == nil || failure.Code != "intent_refused" || failure.Reason != "effect_needs_insert" || failure.Field != "inserton" || failure.Kind != "addeffect" || failure.Index == nil || *failure.Index != strings.Count(intent, `"kind"`)-1 {
			t.Fatalf("%s: %v %+v", intent, err, result.Error)
		}
		if data, _ := os.ReadFile(score); string(data) != applyJSONScore {
			t.Fatal("a failed batch changed the score")
		}
	}
	result, err, _ := runApplyJSON(t, `{"kind":"addeffect","name":"glue","effectkind":"comp"},{"kind":"setparam","entity":"param:bass.insert","value":"glue"},{"kind":"addeffect","name":"ceiling","effectkind":"limiter"},{"kind":"setparam","entity":"param:master.insert","value":"ceiling"}`, "--write")
	if err != nil || !result.OK {
		t.Fatalf("declare then route: %v %+v", err, result.Error)
	}
}

func TestApplyJSONUndoRedoRoundTripAndMismatch(t *testing.T) {
	dir := t.TempDir()
	score := filepath.Join(dir, "song.cicada")
	orig := "// header comment\n" + applyJSONScore
	if err := os.WriteFile(score, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	runCmd := func(args ...string) (applyJSONResult, error) {
		var stdout bytes.Buffer
		err := applyCommandWithHooks(append(cic24c1AutofillArgs(t, args), "--json"), &stdout, nil)
		var res applyJSONResult
		if decErr := json.Unmarshal(stdout.Bytes(), &res); decErr != nil {
			t.Fatalf("apply --json output invalid: %v\n%s", decErr, stdout.String())
		}
		return res, err
	}

	// Undo with no history fails with nothing_to_undo.
	if res, err := runCmd(score, "--undo"); err == nil || res.Error == nil || res.Error.Code != "nothing_to_undo" {
		t.Fatalf("empty undo got err=%v res=%+v", err, res.Error)
	}

	// Apply an edit on disk.
	envPath := filepath.Join(dir, "edit.json")
	if err := os.WriteFile(envPath, []byte(`{"version":1,"intents":[{"kind":"setparam","entity":"param:bass.cutoff","value":"900Hz"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := runCmd(score, envPath, "--write")
	if err != nil || !res.OK || !res.Written {
		t.Fatalf("apply write failed: %v %+v", err, res.Error)
	}
	afterEdit, _ := os.ReadFile(score)
	if !strings.Contains(string(afterEdit), "900Hz") {
		t.Fatalf("score missing 900Hz:\n%s", afterEdit)
	}

	// Preview undo (no --write) leaves disk unchanged.
	preview, err := runCmd(score, "--undo")
	if err != nil || !preview.OK || preview.Written || !preview.Changed || preview.Diff == "" {
		t.Fatalf("undo preview: %v %+v", err, preview)
	}
	stillEdited, _ := os.ReadFile(score)
	if string(stillEdited) != string(afterEdit) {
		t.Fatal("undo preview modified disk")
	}

	// Write undo restores exact original bytes.
	undone, err := runCmd(score, "--undo", "--write")
	if err != nil || !undone.OK || !undone.Written || undone.RevisionAfter != edits.Revision([]byte(orig)) {
		t.Fatalf("undo write: %v %+v", err, undone)
	}
	restored, _ := os.ReadFile(score)
	if string(restored) != orig {
		t.Fatalf("undo did not restore byte-exact source:\n%s", restored)
	}

	// Write redo restores exact edited bytes.
	redone, err := runCmd(score, "--redo", "--write")
	if err != nil || !redone.OK || !redone.Written || redone.RevisionAfter != edits.Revision(afterEdit) {
		t.Fatalf("redo write: %v %+v", err, redone)
	}
	reapplied, _ := os.ReadFile(score)
	if string(reapplied) != string(afterEdit) {
		t.Fatalf("redo did not restore byte-exact edited source:\n%s", reapplied)
	}

	// External modification triggers revision_mismatch on undo.
	if err := os.WriteFile(score, []byte(orig+"// tampered\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if mismatch, err := runCmd(score, "--undo", "--write"); err == nil || mismatch.Error == nil || mismatch.Error.Code != "revision_mismatch" {
		t.Fatalf("expected revision_mismatch, got err=%v res=%+v", err, mismatch.Error)
	}
}
