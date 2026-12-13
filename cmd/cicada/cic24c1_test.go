package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/edit/editlog"
)

// cic24c1Doc mirrors the write-receipt fields of cicada.apply.v1 added by
// CIC-24c1. cic24c1Run calls the CLI directly (no test-helper completion of
// preconditions), so missing-field and replay cases are exercised literally.
type cic24c1Doc struct {
	OK                  bool     `json:"ok"`
	Outcome             string   `json:"outcome"`
	RequestID           string   `json:"request_id"`
	Replayed            bool     `json:"replayed"`
	Written             bool     `json:"written"`
	Published           bool     `json:"published"`
	HistoryRecorded     bool     `json:"history_recorded"`
	LogAppended         bool     `json:"log_appended"`
	OperationID         string   `json:"operation_id"`
	RecoveryPending     bool     `json:"recovery_pending"`
	RevisionBefore      string   `json:"revision_before"`
	RevisionAfter       string   `json:"revision_after"`
	SourceRevision      string   `json:"source_revision"`
	SourceRevisionAfter string   `json:"source_revision_after"`
	Generation          string   `json:"generation"`
	GenerationAfter     string   `json:"generation_after"`
	CurrentGeneration   string   `json:"current_generation"`
	Changed             bool     `json:"changed"`
	Files               []string `json:"files"`
	Recovered           *struct {
		OperationID string `json:"operation_id"`
		Outcome     string `json:"outcome"`
		Settled     []struct {
			OperationID string `json:"operation_id"`
			Outcome     string `json:"outcome"`
			RequestID   string `json:"request_id"`
		} `json:"settled"`
	} `json:"recovered"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func cic24c1Run(t *testing.T, args ...string) (cic24c1Doc, error) {
	t.Helper()
	var stdout bytes.Buffer
	err := applyCommandWithHooks(append(append([]string(nil), args...), "--json"), &stdout, nil)
	var doc cic24c1Doc
	if decErr := json.Unmarshal(stdout.Bytes(), &doc); decErr != nil {
		t.Fatalf("apply --json is not one JSON document: %v\n%s", decErr, stdout.String())
	}
	return doc, err
}

func cic24c1ID(t *testing.T) string {
	t.Helper()
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b[:])
}

// cic24c1BareEnvelope writes an envelope with intents only (a preview shape).
func cic24c1BareEnvelope(t *testing.T, dir, name, intents string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(`{"version":1,"intents":[`+intents+`]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// cic24c1WriteEnvelope builds a full write envelope from a preview, with the
// given request_id (fresh when empty).
func cic24c1WriteEnvelope(t *testing.T, dir, name, intents string, preview cic24c1Doc, id string) string {
	t.Helper()
	if id == "" {
		id = cic24c1ID(t)
	}
	doc := map[string]any{
		"version":         1,
		"request_id":      id,
		"revision":        preview.RevisionBefore,
		"source_revision": preview.SourceRevision,
		"generation":      preview.Generation,
		"intents":         json.RawMessage("[" + intents + "]"),
	}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func cic24c1Preview(t *testing.T, score, intents string) (cic24c1Doc, string) {
	t.Helper()
	env := cic24c1BareEnvelope(t, filepath.Dir(score), "c1-preview.json", intents)
	doc, err := cic24c1Run(t, score, env)
	if err != nil || !doc.OK {
		t.Fatalf("preview: %v %+v", err, doc.Error)
	}
	return doc, env
}

func cic24c1UndoPreview(t *testing.T, score string) cic24c1Doc {
	t.Helper()
	doc, err := cic24c1Run(t, score, "--undo")
	if err != nil || !doc.OK {
		t.Fatalf("undo preview: %v %+v", err, doc.Error)
	}
	return doc
}

func cic24c1CursorArgs(flag string, preview cic24c1Doc, id string) []string {
	return []string{flag, "--write", "--request-id", id, "--revision", preview.RevisionBefore,
		"--source-revision", preview.SourceRevision, "--generation", preview.Generation}
}

// cic24c1WriteOK previews intents and writes them with a fresh request;
// a recovered reply (an earlier pending operation settled first) resends
// the identical request until it executes or replays.
func cic24c1ResendUntilOK(t *testing.T, score string, args func() []string) cic24c1Doc {
	t.Helper()
	var doc cic24c1Doc
	for i := 0; i < 5; i++ {
		var err error
		doc, err = cic24c1Run(t, append([]string{score}, args()...)...)
		if err != nil && doc.Error != nil && doc.Error.Code == "recovered" {
			continue
		}
		if err != nil || !doc.OK {
			t.Fatalf("resend loop: %v %+v", err, doc.Error)
		}
		return doc
	}
	t.Fatalf("resend loop never finished: %+v", doc.Error)
	return doc
}

func cic24c1ValidApply(t *testing.T, score, intents string) cic24c1Doc {
	t.Helper()
	preview, _ := cic24c1Preview(t, score, intents)
	env := cic24c1WriteEnvelope(t, filepath.Dir(score), "c1-write.json", intents, preview, "")
	return cic24c1ResendUntilOK(t, score, func() []string { return []string{env, "--write"} })
}

func cic24c1ValidCursor(t *testing.T, score, flag string) (cic24c1Doc, []string, string) {
	t.Helper()
	var preview cic24c1Doc
	if flag == "--undo" {
		preview = cic24c1UndoPreview(t, score)
	} else {
		var err error
		preview, err = cic24c1Run(t, score, "--redo")
		if err != nil || !preview.OK {
			t.Fatalf("redo preview: %v %+v", err, preview.Error)
		}
	}
	id := cic24c1ID(t)
	args := cic24c1CursorArgs(flag, preview, id)
	doc := cic24c1ResendUntilOK(t, score, func() []string { return append([]string(nil), args...) })
	return doc, args, id
}

func cic24c1Generation(t *testing.T, score string) string {
	t.Helper()
	gen, err := editlog.ReadGeneration(score)
	if err != nil {
		t.Fatal(err)
	}
	return gen
}

func cic24c1LogCount(t *testing.T, score string) int {
	t.Helper()
	records, _, err := editlog.ReadLog(editlog.Path(score))
	if err != nil {
		t.Fatal(err)
	}
	return len(records)
}

func cic24c1AuxProject(t *testing.T) (dir, score, parts string) {
	t.Helper()
	dir = writeProject(t, map[string]string{
		"cicada.mod":          "project mf\ncicada 2\nentry \"main.cicada\"\nsource \"main.cicada\"\nsource \"parts/tracks.cicada\"\n",
		"main.cicada":         "tempo 120\nscene main { bass = riff }\nsong { main*2 }\n",
		"parts/tracks.cicada": "track bass acid {}\npattern riff { a1 . c2 . }\n",
	})
	return dir, filepath.Join(dir, "main.cicada"), filepath.Join(dir, "parts", "tracks.cicada")
}

func TestCIC24c1MissingPreconditionsRefuseAndPreviewCreatesNothing(t *testing.T) {
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	dir, score, _ := cic24c1AuxProject(t)
	intent := `{"kind":"togglestep","entity":"step:riff/1"}`
	preview, bare := cic24c1Preview(t, score, intent)
	if preview.Generation != "0" {
		t.Fatalf("preview generation = %q, want 0", preview.Generation)
	}
	if _, err := os.Stat(filepath.Join(dir, ".cicada")); !os.IsNotExist(err) {
		t.Fatalf("preview created .cicada (stat err %v)", err)
	}
	id := cic24c1ID(t)
	cases := []struct {
		name string
		env  map[string]any
		want string
	}{
		{"revision only", map[string]any{"version": 1, "revision": preview.RevisionBefore}, "request_id"},
		{"request and revision", map[string]any{"version": 1, "request_id": id, "revision": preview.RevisionBefore}, "source_revision"},
		{"no generation", map[string]any{"version": 1, "request_id": id, "revision": preview.RevisionBefore, "source_revision": preview.SourceRevision}, "generation"},
		{"malformed generation", map[string]any{"version": 1, "request_id": id, "revision": preview.RevisionBefore, "source_revision": preview.SourceRevision, "generation": "01"}, "generation"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			docMap := map[string]any{"intents": json.RawMessage("[" + intent + "]")}
			for k, v := range tc.env {
				docMap[k] = v
			}
			data, err := json.Marshal(docMap)
			if err != nil {
				t.Fatal(err)
			}
			env := filepath.Join(dir, "c1-missing.json")
			if err := os.WriteFile(env, data, 0o644); err != nil {
				t.Fatal(err)
			}
			doc, _ := cic24c1Run(t, score, env, "--write")
			if doc.OK || doc.Error == nil || doc.Error.Code != "usage" || doc.Outcome != "refused" || !strings.Contains(doc.Error.Message, tc.want) {
				t.Fatalf("missing %s: got %+v err=%+v", tc.want, doc, doc.Error)
			}
		})
	}
	// Undo flags follow the same rule.
	doc, _ := cic24c1Run(t, score, "--undo", "--write", "--revision", preview.RevisionBefore)
	if doc.OK || doc.Error == nil || doc.Error.Code != "usage" || !strings.Contains(doc.Error.Message, "request_id") {
		t.Fatalf("undo missing preconditions: %+v err=%+v", doc, doc.Error)
	}
	if _, err := os.Stat(filepath.Join(dir, ".cicada")); !os.IsNotExist(err) {
		t.Fatalf("refused writes created .cicada (stat err %v)", err)
	}
	if _, err := os.Stat(editlog.HistoryPath(score)); !os.IsNotExist(err) {
		t.Fatalf("refused writes created history (stat err %v)", err)
	}
	if n := cic24c1LogCount(t, score); n != 0 {
		t.Fatalf("refused writes added %d log records, want 0", n)
	}
	_ = bare
}

func TestCIC24c1AuxOnlyInterruptedStagedOtherCommitsOriginalRefuses(t *testing.T) {
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	_, score, parts := cic24c1AuxProject(t)
	intent := `{"kind":"togglestep","entity":"step:riff/1"}`
	preview, _ := cic24c1Preview(t, score, intent)
	env := cic24c1WriteEnvelope(t, filepath.Dir(score), "c1-mine.json", intent, preview, "")

	cic24FailAt(t, "staged")
	first, _ := cic24c1Run(t, score, env, "--write")
	if first.OK || first.Error == nil || first.Error.Code != "write" || first.Outcome != "unknown" {
		t.Fatalf("interrupted write: %+v err=%+v", first, first.Error)
	}
	// Another writer commits a different auxiliary-only edit.
	other := cic24c1ValidApply(t, score, `{"kind":"togglestep","entity":"step:riff/3"}`)
	if !other.Written {
		t.Fatalf("other writer did not write: %+v", other)
	}
	afterOther := readFileString(t, parts)
	// The original request never arrived; its generation is now stale.
	again, _ := cic24c1Run(t, score, env, "--write")
	if again.OK || again.Error == nil || again.Error.Code != "revision_mismatch" || again.Outcome != "refused" || again.Replayed {
		t.Fatalf("original resend after other commit: %+v err=%+v", again, again.Error)
	}
	if got := readFileString(t, parts); got != afterOther {
		t.Fatalf("original resend changed the auxiliary file:\n%s\nwant:\n%s", got, afterOther)
	}
}

func TestCIC24c1RevisionOnlyAuxUndoRefused(t *testing.T) {
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	_, score, _ := undoMultiProject(t)
	cic24c1ValidApply(t, score, cic24Rename)
	cic24c1ValidApply(t, score, `{"kind":"rename","entity":"track:keys","name":"organ"}`)
	if c, _, _ := cic24State(t, score); c != 2 {
		t.Fatalf("setup cursor = %d, want 2", c)
	}
	preview := cic24c1UndoPreview(t, score)
	if preview.RevisionBefore != preview.RevisionAfter {
		t.Fatalf("setup: aux-only undo preview before=%s after=%s, want equal entry revisions", preview.RevisionBefore, preview.RevisionAfter)
	}
	id := cic24c1ID(t)
	doc, _ := cic24c1Run(t, score, "--undo", "--write", "--request-id", id, "--revision", preview.RevisionBefore)
	if doc.OK || doc.Error == nil || doc.Error.Code != "usage" || !strings.Contains(doc.Error.Message, "source_revision") {
		t.Fatalf("revision-only aux undo: %+v err=%+v", doc, doc.Error)
	}
	doc, _ = cic24c1Run(t, score, "--undo", "--write", "--request-id", id, "--revision", preview.RevisionBefore, "--source-revision", preview.SourceRevision)
	if doc.OK || doc.Error == nil || doc.Error.Code != "usage" || !strings.Contains(doc.Error.Message, "generation") {
		t.Fatalf("generationless aux undo: %+v err=%+v", doc, doc.Error)
	}
	if c, _, l := cic24State(t, score); c != 2 || len(l) != 2 {
		t.Fatalf("refused undo moved cursor/log: cursor=%d log=%d, want 2/2", c, len(l))
	}
}

func TestCIC24c1ApplyReplayAfterOtherUndo(t *testing.T) {
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	_, score, _ := undoMultiProject(t)
	preview, _ := cic24c1Preview(t, score, cic24Rename)
	env := cic24c1WriteEnvelope(t, filepath.Dir(score), "c1-apply.json", cic24Rename, preview, "")
	first, err := cic24c1Run(t, score, env, "--write")
	if err != nil || !first.OK || !first.Written || first.Outcome != "committed" || first.Replayed || first.Generation != "0" || first.GenerationAfter != "1" {
		t.Fatalf("apply: %v %+v err=%+v", err, first, first.Error)
	}
	// Another writer undoes it; the reply to the first apply is lost.
	cic24c1ValidCursor(t, score, "--undo")
	if c, _, _ := cic24State(t, score); c != 0 {
		t.Fatalf("setup undo cursor = %d, want 0", c)
	}
	genBefore := cic24c1Generation(t, score)
	logBefore := cic24c1LogCount(t, score)
	again, err := cic24c1Run(t, score, env, "--write")
	if err != nil || !again.OK || !again.Replayed || again.Written || again.Outcome != "committed" ||
		again.GenerationAfter != first.GenerationAfter || again.CurrentGeneration != genBefore {
		t.Fatalf("replay: %v %+v err=%+v", err, again, again.Error)
	}
	if c, _, _ := cic24State(t, score); c != 0 {
		t.Fatalf("replay moved cursor to %d, want undone 0", c)
	}
	if got := cic24c1Generation(t, score); got != genBefore {
		t.Fatalf("replay advanced generation %s -> %s", genBefore, got)
	}
	if n := cic24c1LogCount(t, score); n != logBefore {
		t.Fatalf("replay added log records: %d -> %d", logBefore, n)
	}
}

func TestCIC24c1UndoReplayAfterOtherRedo(t *testing.T) {
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	_, score, _ := undoMultiProject(t)
	cic24c1ValidApply(t, score, cic24Rename)
	cic24c1ValidApply(t, score, `{"kind":"rename","entity":"track:sub","name":"subby"}`)
	preview := cic24c1UndoPreview(t, score)
	id := cic24c1ID(t)
	args := cic24c1CursorArgs("--undo", preview, id)
	first, err := cic24c1Run(t, append([]string{score}, args...)...)
	if err != nil || !first.OK || !first.Written {
		t.Fatalf("undo: %v %+v err=%+v", err, first, first.Error)
	}
	// Another writer redoes it.
	cic24c1ValidCursor(t, score, "--redo")
	if c, _, _ := cic24State(t, score); c != 2 {
		t.Fatalf("setup redo cursor = %d, want 2", c)
	}
	genBefore := cic24c1Generation(t, score)
	logBefore := cic24c1LogCount(t, score)
	again, err := cic24c1Run(t, append([]string{score}, args...)...)
	if err != nil || !again.OK || !again.Replayed || again.Written || again.Outcome != "committed" || again.GenerationAfter != first.GenerationAfter {
		t.Fatalf("undo replay: %v %+v err=%+v", err, again, again.Error)
	}
	if c, _, _ := cic24State(t, score); c != 2 {
		t.Fatalf("replay moved cursor to %d, want redone 2", c)
	}
	if got := cic24c1Generation(t, score); got != genBefore {
		t.Fatalf("replay advanced generation %s -> %s", genBefore, got)
	}
	if n := cic24c1LogCount(t, score); n != logBefore {
		t.Fatalf("replay added log records: %d -> %d", logBefore, n)
	}
}

func TestCIC24c1NeverArrivedABARefused(t *testing.T) {
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	_, score, _ := undoMultiProject(t)
	preview, _ := cic24c1Preview(t, score, cic24Rename)
	env := cic24c1WriteEnvelope(t, filepath.Dir(score), "c1-never.json", cic24Rename, preview, "")
	// Other writers change both hashes and restore them (apply, then undo).
	cic24c1ValidApply(t, score, cic24Rename)
	cic24c1ValidCursor(t, score, "--undo")
	if c, _, _ := cic24State(t, score); c != 0 {
		t.Fatalf("setup cursor = %d, want 0", c)
	}
	doc, _ := cic24c1Run(t, score, env, "--write")
	if doc.OK || doc.Error == nil || doc.Error.Code != "revision_mismatch" || doc.Outcome != "refused" {
		t.Fatalf("never-arrived resend after ABA: %+v err=%+v", doc, doc.Error)
	}
	if c, _, _ := cic24State(t, score); c != 0 {
		t.Fatalf("refused resend moved cursor to %d", c)
	}
}

func TestCIC24c1SameIDDifferentBodyConflict(t *testing.T) {
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	_, score, _ := undoMultiProject(t)
	preview, _ := cic24c1Preview(t, score, cic24Rename)
	id := cic24c1ID(t)
	env := cic24c1WriteEnvelope(t, filepath.Dir(score), "c1-apply.json", cic24Rename, preview, id)
	first, err := cic24c1Run(t, score, env, "--write")
	if err != nil || !first.OK {
		t.Fatalf("apply: %v %+v", err, first.Error)
	}
	cursor, _, logs := cic24State(t, score)
	// Same id, different intent.
	otherEnv := cic24c1WriteEnvelope(t, filepath.Dir(score), "c1-other.json", `{"kind":"rename","entity":"track:sub","name":"subby"}`, preview, id)
	doc, _ := cic24c1Run(t, score, otherEnv, "--write")
	if doc.OK || doc.Error == nil || doc.Error.Code != "request_id_conflict" || doc.Outcome != "conflict" {
		t.Fatalf("same id different intent: %+v err=%+v", doc, doc.Error)
	}
	// Same id, same intent, different revision precondition.
	docMap := map[string]any{
		"version": 1, "request_id": id, "revision": "0000000000000000000000000000000000000000000000000000000000000000",
		"source_revision": preview.SourceRevision, "generation": preview.Generation,
		"intents": json.RawMessage("[" + cic24Rename + "]"),
	}
	data, _ := json.Marshal(docMap)
	revEnv := filepath.Join(filepath.Dir(score), "c1-rev.json")
	if err := os.WriteFile(revEnv, data, 0o644); err != nil {
		t.Fatal(err)
	}
	doc, _ = cic24c1Run(t, score, revEnv, "--write")
	if doc.OK || doc.Error == nil || doc.Error.Code != "request_id_conflict" || doc.Outcome != "conflict" {
		t.Fatalf("same id different revision: %+v err=%+v", doc, doc.Error)
	}
	if c, _, l := cic24State(t, score); c != cursor || len(l) != len(logs) {
		t.Fatalf("conflicts executed: cursor %d->%d log %d->%d", cursor, c, len(logs), len(l))
	}
}

func TestCIC24c1FailpointsResendExactlyOnce(t *testing.T) {
	stages := []string{"staged", "entry", "auxiliary", "cursor", "log", "before-receipt", "before-generation"}
	for _, stage := range stages {
		t.Run("apply/"+stage, func(t *testing.T) {
			t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
			_, score, parts := undoMultiProject(t)
			preview, _ := cic24c1Preview(t, score, cic24Rename)
			env := cic24c1WriteEnvelope(t, filepath.Dir(score), "c1_apply.json", cic24Rename, preview, "")
			cic24FailAt(t, stage)
			doc, _ := cic24c1Run(t, score, env, "--write")
			if doc.OK || doc.Error == nil || doc.Error.Code != "write" {
				t.Fatalf("interrupted apply: %+v err=%+v", doc, doc.Error)
			}
			final := cic24c1ResendUntilOK(t, score, func() []string { return []string{env, "--write"} })
			_ = final
			if c, n, l := cic24State(t, score); c != 1 || n != 1 || len(l) != 1 {
				t.Fatalf("state cursor=%d entries=%d log=%d, want 1/1/1", c, n, len(l))
			}
			if gen := cic24c1Generation(t, score); gen != "1" {
				t.Fatalf("generation = %s, want 1", gen)
			}
			if cic24Pending(t, score) {
				t.Fatal("pending record left after resend")
			}
			if !strings.Contains(readFileString(t, parts), "track sub") {
				t.Fatalf("apply did not land in parts:\n%s", readFileString(t, parts))
			}
			// One more identical resend is a replay, not a second write.
			again, err := cic24c1Run(t, score, env, "--write")
			if err != nil || !again.OK || !again.Replayed || again.Written {
				t.Fatalf("extra resend: %v %+v err=%+v", err, again, again.Error)
			}
			if c, n, l := cic24State(t, score); c != 1 || n != 1 || len(l) != 1 {
				t.Fatalf("extra resend moved state: cursor=%d entries=%d log=%d", c, n, len(l))
			}
		})
		t.Run("auxapply/"+stage, func(t *testing.T) {
			t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
			_, score, parts := cic24c1AuxProject(t)
			intent := `{"kind":"togglestep","entity":"step:riff/1"}`
			preview, _ := cic24c1Preview(t, score, intent)
			env := cic24c1WriteEnvelope(t, filepath.Dir(score), "c1_aux.json", intent, preview, "")
			cic24FailAt(t, stage)
			doc, _ := cic24c1Run(t, score, env, "--write")
			if doc.OK || doc.Error == nil || doc.Error.Code != "write" {
				t.Fatalf("interrupted aux apply: %+v err=%+v", doc, doc.Error)
			}
			cic24c1ResendUntilOK(t, score, func() []string { return []string{env, "--write"} })
			if c, n, l := cic24State(t, score); c != 1 || n != 1 || len(l) != 1 {
				t.Fatalf("state cursor=%d entries=%d log=%d, want 1/1/1", c, n, len(l))
			}
			if gen := cic24c1Generation(t, score); gen != "1" {
				t.Fatalf("generation = %s, want 1", gen)
			}
			if cic24Pending(t, score) {
				t.Fatal("pending record left after resend")
			}
			if readFileString(t, parts) == "track bass acid {}\npattern riff { a1 . c2 . }\n" {
				t.Fatal("aux apply did not land (parts unchanged)")
			}
		})
		t.Run("undo/"+stage, func(t *testing.T) {
			t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
			_, score, _ := undoMultiProject(t)
			cic24c1ValidApply(t, score, cic24Rename)
			preview := cic24c1UndoPreview(t, score)
			args := cic24c1CursorArgs("--undo", preview, cic24c1ID(t))
			cic24FailAt(t, stage)
			doc, _ := cic24c1Run(t, append([]string{score}, args...)...)
			if doc.OK || doc.Error == nil || doc.Error.Code != "write" {
				t.Fatalf("interrupted undo: %+v err=%+v", doc, doc.Error)
			}
			cic24c1ResendUntilOK(t, score, func() []string { return append([]string(nil), args...) })
			if c, n, l := cic24State(t, score); c != 0 || n != 1 || len(l) != 2 {
				t.Fatalf("state cursor=%d entries=%d log=%d, want 0/1/2", c, n, len(l))
			}
			if gen := cic24c1Generation(t, score); gen != "2" {
				t.Fatalf("generation = %s, want 2", gen)
			}
			if cic24Pending(t, score) {
				t.Fatal("pending record left after resend")
			}
		})
		t.Run("redo/"+stage, func(t *testing.T) {
			t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
			_, score, _ := undoMultiProject(t)
			cic24c1ValidApply(t, score, cic24Rename)
			cic24c1ValidCursor(t, score, "--undo")
			preview, err := cic24c1Run(t, score, "--redo")
			if err != nil || !preview.OK {
				t.Fatalf("redo preview: %v %+v", err, preview.Error)
			}
			args := cic24c1CursorArgs("--redo", preview, cic24c1ID(t))
			cic24FailAt(t, stage)
			doc, _ := cic24c1Run(t, append([]string{score}, args...)...)
			if doc.OK || doc.Error == nil || doc.Error.Code != "write" {
				t.Fatalf("interrupted redo: %+v err=%+v", doc, doc.Error)
			}
			cic24c1ResendUntilOK(t, score, func() []string { return append([]string(nil), args...) })
			if c, n, l := cic24State(t, score); c != 1 || n != 1 || len(l) != 3 {
				t.Fatalf("state cursor=%d entries=%d log=%d, want 1/1/3", c, n, len(l))
			}
			if gen := cic24c1Generation(t, score); gen != "3" {
				t.Fatalf("generation = %s, want 3", gen)
			}
			if cic24Pending(t, score) {
				t.Fatal("pending record left after resend")
			}
		})
	}
}

func TestCIC24c1CheckPreviewsReceiptsAndHelpReportGeneration(t *testing.T) {
	t.Setenv("CICADA_PUBLICATION_LOCK_DIR", filepath.Join(t.TempDir(), "locks"))
	_, score, _ := undoMultiProject(t)
	checkGen := func() string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if err := checkCommand([]string{"--json", score}, &stdout, &stderr); err != nil {
			t.Fatalf("check: %v %s", err, stderr.String())
		}
		var doc struct {
			Scores []struct {
				Generation     string `json:"generation"`
				SourceRevision string `json:"source_revision"`
			} `json:"scores"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil || len(doc.Scores) == 0 {
			t.Fatalf("check decode: %v %s", err, stdout.String())
		}
		return doc.Scores[0].Generation
	}
	if gen := checkGen(); gen != "0" {
		t.Fatalf("check generation before writes = %q, want 0", gen)
	}
	preview, _ := cic24c1Preview(t, score, cic24Rename)
	env := cic24c1WriteEnvelope(t, filepath.Dir(score), "c1-apply.json", cic24Rename, preview, "")
	doc, err := cic24c1Run(t, score, env, "--write")
	if err != nil || !doc.OK || doc.Generation != "0" || doc.GenerationAfter != "1" || doc.RequestID == "" {
		t.Fatalf("committed receipt: %v %+v err=%+v", err, doc, doc.Error)
	}
	if gen := checkGen(); gen != "1" {
		t.Fatalf("check generation after apply = %q, want 1", gen)
	}
	up := cic24c1UndoPreview(t, score)
	if up.Generation != "1" {
		t.Fatalf("undo preview generation = %q, want 1", up.Generation)
	}
	// An unchanged write gets a terminal receipt without advancing: apply
	// a pattern-settings change, then send the same intent again.
	cic24c1ValidApply(t, score, `{"kind":"setpatternsettings","entity":"pattern:riff","swing100":5500,"gate":55}`)
	unIntent := `{"kind":"setpatternsettings","entity":"pattern:riff","swing100":5500,"gate":55}`
	unPreview, _ := cic24c1Preview(t, score, unIntent)
	if unPreview.Changed {
		t.Fatalf("unchanged probe preview reports changed (before=%s after=%s)", unPreview.RevisionBefore, unPreview.RevisionAfter)
	}
	unEnv := cic24c1WriteEnvelope(t, filepath.Dir(score), "c1-unchanged.json", unIntent, unPreview, "")
	cursor, _, logs := cic24State(t, score)
	un, err := cic24c1Run(t, score, unEnv, "--write")
	if err != nil || !un.OK || un.Outcome != "unchanged" || un.Written || un.GenerationAfter != un.Generation {
		t.Fatalf("unchanged receipt: %v %+v err=%+v", err, un, un.Error)
	}
	if c, _, l := cic24State(t, score); c != cursor || len(l) != len(logs) {
		t.Fatalf("unchanged write recorded history/log: cursor %d->%d log %d->%d", cursor, c, len(logs), len(l))
	}
	again, err := cic24c1Run(t, score, unEnv, "--write")
	if err != nil || !again.OK || !again.Replayed || again.Outcome != "unchanged" || again.Written {
		t.Fatalf("unchanged replay: %v %+v err=%+v", err, again, again.Error)
	}
	// Help catalog and help --json agree on the new flags.
	entry, found := findCommandHelp("apply")
	if !found {
		t.Fatal("no apply help entry")
	}
	for _, flag := range []string{"--request-id", "--revision", "--source-revision", "--generation"} {
		if !strings.Contains(entry.flags, flag) || !strings.Contains(entry.usage, flag) && flag == "--request-id" {
			t.Fatalf("help entry lacks %s in flags/usage:\n%s\n%s", flag, entry.usage, entry.flags)
		}
	}
	var stdout, stderr bytes.Buffer
	handled, code := handleCLIHelp([]string{"help", "apply", "--json"}, &stdout, &stderr)
	if !handled || code != 0 {
		t.Fatalf("help --json apply: handled=%t code=%d stderr=%s", handled, code, stderr.String())
	}
	for _, flag := range []string{"--request-id", "--revision", "--source-revision", "--generation"} {
		if !strings.Contains(stdout.String(), flag) {
			t.Fatalf("help --json apply lacks %s:\n%s", flag, stdout.String())
		}
	}
}

// --- test-helper completion (existing suites) ---
//
// The pre-CIC-24 suites drive writes through a handful of helpers with
// bare envelopes and bare undo/redo flags. Those helpers now complete a
// write the way a well-behaved client does: read a preview, then send
// all four preconditions with a fresh request_id. An envelope file is
// completed in place exactly once, so resending the same file keeps the
// same request_id and preconditions (replay/recovered/mismatch keep
// their meaning). Explicitly supplied preconditions are never touched.

type cic24c1PreviewData struct {
	RevisionBefore string `json:"revision_before"`
	SourceRevision string `json:"source_revision"`
	Generation     string `json:"generation"`
}

func cic24c1Contains(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

func cic24c1Positionals(args []string) []string {
	valueFlags := map[string]bool{
		"--author": true, "--session": true, "--revision": true, "--source-revision": true,
		"--request-id": true, "--generation": true,
	}
	var out []string
	for i := 0; i < len(args); i++ {
		if valueFlags[args[i]] {
			i++
			continue
		}
		if strings.HasPrefix(args[i], "--") || strings.HasPrefix(args[i], "-") && args[i] != "-" {
			continue
		}
		out = append(out, args[i])
	}
	return out
}

func cic24c1PreviewFields(t *testing.T, args []string) cic24c1PreviewData {
	t.Helper()
	var stdout bytes.Buffer
	_ = applyCommandWithHooks(append(append([]string(nil), args...), "--json"), &stdout, nil)
	var fields cic24c1PreviewData
	_ = json.Unmarshal(stdout.Bytes(), &fields)
	return fields
}

// cic24c1FillEnvelopeFile completes the envelope at envelopePath in place
// (once): fields already present are kept, missing ones come from a
// preview of the same envelope against score.
func cic24c1FillEnvelopeFile(t *testing.T, score, envelopePath string) {
	t.Helper()
	data, err := os.ReadFile(envelopePath)
	if err != nil {
		return
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		return
	}
	present := func(key string) bool {
		raw, ok := doc[key]
		if !ok {
			return false
		}
		var s string
		return json.Unmarshal(raw, &s) == nil && s != ""
	}
	if present("request_id") && present("revision") && present("source_revision") && present("generation") {
		return
	}
	preview := cic24c1PreviewFields(t, []string{score, envelopePath})
	set := func(key, value string) {
		if !present(key) && value != "" {
			raw, _ := json.Marshal(value)
			doc[key] = raw
		}
	}
	set("revision", preview.RevisionBefore)
	set("source_revision", preview.SourceRevision)
	set("generation", preview.Generation)
	if !present("revision") || !present("source_revision") || !present("generation") {
		// A preview refused before it could name every field (a stale
		// revision, say): compute the missing fields directly, keeping
		// any field the envelope already carries.
		if before, rerr := os.ReadFile(score); rerr == nil {
			if current, ferr := fillWritePreconditions(score, before); ferr == nil {
				set("revision", current.Revision)
				set("source_revision", current.SourceRevision)
				set("generation", current.Generation)
			}
		}
	}
	if !present("request_id") {
		id := cic24c1ID(t)
		raw, _ := json.Marshal(id)
		doc["request_id"] = raw
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return
	}
	_ = os.WriteFile(envelopePath, out, 0o644)
}

// cic24c1AutofillArgs completes a bare write's preconditions (see above).
// Args already carrying explicit precondition flags are returned as-is.
func cic24c1AutofillArgs(t *testing.T, args []string) []string {
	t.Helper()
	if !cic24c1Contains(args, "--write") {
		return args
	}
	if cic24c1Contains(args, "--request-id") || cic24c1Contains(args, "--generation") ||
		cic24c1Contains(args, "--revision") || cic24c1Contains(args, "--source-revision") {
		return args
	}
	positional := cic24c1Positionals(args)
	if len(positional) == 0 {
		return args
	}
	score := positional[0]
	if cic24c1Contains(args, "--undo") || cic24c1Contains(args, "--redo") {
		flag := "--undo"
		if cic24c1Contains(args, "--redo") {
			flag = "--redo"
		}
		preview := cic24c1PreviewFields(t, []string{score, flag})
		out := append([]string(nil), args...)
		out = append(out, "--request-id", cic24c1ID(t), "--revision", preview.RevisionBefore,
			"--source-revision", preview.SourceRevision, "--generation", preview.Generation)
		return out
	}
	if len(positional) < 2 {
		return args
	}
	cic24c1FillEnvelopeFile(t, score, positional[1])
	return args
}

// cic24c1ChildApplyArgs completes a child-process apply write's missing
// precondition flags from the project in dir (the child runs the real
// binary in that folder). Fields already present are kept.
func cic24c1ChildApplyArgs(t *testing.T, dir string, args []string) []string {
	t.Helper()
	if len(args) == 0 || args[0] != "apply" || !cic24c1Contains(args, "--write") {
		return args
	}
	positional := cic24c1Positionals(args[1:])
	if len(positional) == 0 {
		return args
	}
	score := positional[0]
	if !filepath.IsAbs(score) {
		score = filepath.Join(dir, score)
	}
	before, err := os.ReadFile(score)
	if err != nil {
		return args
	}
	pre, err := fillWritePreconditions(score, before)
	if err != nil {
		return args
	}
	out := append([]string(nil), args...)
	add := func(flag, value string) {
		if !cic24c1Contains(out, flag) {
			out = append(out, flag, value)
		}
	}
	add("--request-id", pre.RequestID)
	add("--revision", pre.Revision)
	add("--source-revision", pre.SourceRevision)
	add("--generation", pre.Generation)
	return out
}
