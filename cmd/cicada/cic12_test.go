package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/edit/editlog"
	"m31labs.dev/cicada/project"
)

type cic12Receipts struct {
	RevisionBefore string `json:"revision_before"`
	SourceRevision string `json:"source_revision"`
	Generation     string `json:"generation"`
	FileRevisions  []struct {
		Path     string `json:"path"`
		Revision string `json:"revision"`
	} `json:"file_revisions"`
}

func cic12DryReceipts(t *testing.T, score, intents string) cic12Receipts {
	t.Helper()
	var stdout bytes.Buffer
	if err := applyCommandWithHooks([]string{score, intents, "--json"}, &stdout, nil); err != nil {
		t.Fatal(err)
	}
	var receipts cic12Receipts
	if err := json.Unmarshal(stdout.Bytes(), &receipts); err != nil {
		t.Fatalf("dry apply: %v\n%s", err, stdout.String())
	}
	if receipts.SourceRevision == "" {
		t.Fatalf("dry apply reports no source_revision: %s", stdout.String())
	}
	return receipts
}

func cic12Run(t *testing.T, score string, envelope map[string]any, hook func()) (map[string]any, error) {
	t.Helper()
	intents := filepath.Join(filepath.Dir(score), "cic12-intents.json")
	data, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(intents, data, 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	err = applyCommandWithHooks([]string{score, intents, "--write", "--json"}, &stdout, hook)
	var document map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &document); err != nil {
		t.Fatalf("apply --json is not one document: %v\n%s", err, stdout.String())
	}
	return document, err
}

func cic12Error(t *testing.T, document map[string]any) map[string]any {
	t.Helper()
	errObj, _ := document["error"].(map[string]any)
	if errObj == nil {
		t.Fatalf("no error in document: %v", document)
	}
	return errObj
}

func cic12HistoryLen(t *testing.T, score string) int {
	t.Helper()
	records, _, err := editlog.ReadLog(editlog.Path(score))
	if err != nil {
		t.Fatal(err)
	}
	return len(records)
}

// The exchange veto must refuse a write when an untouched secondary file, the
// manifest, or an imported definition changed after preparation.
func TestCIC12ExchangeVetoCoversSecondaryManifestAndLibrary(t *testing.T) {
	renameBass := []any{map[string]any{"kind": "rename", "entity": "track:bass", "name": "sub"}}
	cases := []struct {
		name       string
		setup      func(t *testing.T) (score, target, mutated, wantName string, intents []any)
		editTarget func(target, mutated string) func()
	}{
		{
			name: "secondary pattern file",
			setup: func(t *testing.T) (string, string, string, string, []any) {
				_, score, parts := undoMultiProject(t)
				return score, parts, readFileString(t, parts) + "// hand\n", "parts/tracks.cicada", renameBass
			},
		},
		{
			name: "manifest",
			setup: func(t *testing.T) (string, string, string, string, []any) {
				dir, score, _ := undoMultiProject(t)
				manifest := filepath.Join(dir, "cicada.mod")
				return score, manifest, strings.Replace(readFileString(t, manifest), "project mf", "project mf2", 1), "cicada.mod", renameBass
			},
		},
		{
			name: "imported instrument",
			setup: func(t *testing.T) (string, string, string, string, []any) {
				score, library := revisionImportFixture(t, 1, false)
				return score, library, readFileString(t, library) + "// hand\n", "tone.cicada",
					[]any{map[string]any{"kind": "replacetext", "source": readFileString(t, score) + "// edited\n"}}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateState(t)
			score, target, mutated, wantName, intents := tc.setup(t)
			entryBefore := readFileString(t, score)
			dryPath := filepath.Join(filepath.Dir(score), "cic12-dry.json")
			dry, _ := json.Marshal(map[string]any{"version": 1, "intents": intents})
			if err := os.WriteFile(dryPath, dry, 0o644); err != nil {
				t.Fatal(err)
			}
			receipts := cic12DryReceipts(t, score, dryPath)
			revisionJSON, _ := json.Marshal(receipts.FileRevisions)
			var revisions any
			if err := json.Unmarshal(revisionJSON, &revisions); err != nil {
				t.Fatal(err)
			}
			hook := func() {
				if err := os.WriteFile(target, []byte(mutated), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			document, err := cic12Run(t, score, map[string]any{
				"version":         1,
				"request_id":      cic24c1ID(t),
				"revision":        receipts.RevisionBefore,
				"source_revision": receipts.SourceRevision,
				"generation":      receipts.Generation,
				"revisions":       revisions,
				"intents":         intents,
			}, hook)
			errObj := cic12Error(t, document)
			if err == nil || errObj["code"] != "revision_mismatch" {
				t.Fatalf("error: %v code=%v document=%v", err, errObj["code"], document)
			}
			if message, _ := errObj["message"].(string); !strings.Contains(message, wantName) {
				t.Fatalf("message does not name %s: %s", wantName, message)
			}
			if readFileString(t, score) != entryBefore {
				t.Fatal("refused batch wrote the entry score")
			}
			if readFileString(t, target) != mutated {
				t.Fatalf("external change to %s was not preserved", target)
			}
			if got := cic12HistoryLen(t, score); got != 0 {
				t.Fatalf("refused batch advanced history: %d records", got)
			}
		})
	}
}

func TestCIC12CheckExposesProjectReceipts(t *testing.T) {
	isolateState(t)
	_, score, _ := undoMultiProject(t)
	var stdout, stderr bytes.Buffer
	if err := checkCommand([]string{"--json", score}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if stderr.Len() != 0 {
		t.Fatalf("check --json wrote to stderr:\n%s", stderr.String())
	}
	var document struct {
		Scores []struct {
			SourceRevision string `json:"source_revision"`
			FileRevisions  []struct {
				Path     string `json:"path"`
				Revision string `json:"revision"`
			} `json:"file_revisions"`
		} `json:"scores"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &document); err != nil {
		t.Fatal(err)
	}
	if len(document.Scores) != 1 {
		t.Fatalf("scores: %v", document.Scores)
	}
	want, err := project.ReadScoreRevision(score)
	if err != nil {
		t.Fatal(err)
	}
	if document.Scores[0].SourceRevision != want {
		t.Fatalf("source_revision = %q, want %q", document.Scores[0].SourceRevision, want)
	}
	paths := map[string]bool{}
	for _, file := range document.Scores[0].FileRevisions {
		paths[file.Path] = file.Revision != ""
	}
	for _, path := range []string{"cicada.mod", "main.cicada", "parts/tracks.cicada"} {
		if !paths[path] {
			t.Fatalf("file_revisions lacks %s: %v", path, document.Scores[0].FileRevisions)
		}
	}
}

// MCP apply must carry the preview's per-file and project receipts, so a
// secondary change between preview and commit is a named conflict.
func TestCIC12MCPApplyRefusesChangedSecondaryBetweenPreviewAndCommit(t *testing.T) {
	dir, score, parts := undoMultiProject(t)
	t.Setenv("CICADA_LIBRARY", t.TempDir())
	startMCPIn(t, dir, false)
	t.Chdir(dir)

	preview, isError := mcpDocument(t, "apply", `{"score":"main.cicada","intents":[{"kind":"rename","entity":"track:bass","name":"sub"}]}`)
	if isError {
		t.Fatalf("preview: %v", preview)
	}
	receiptsJSON, _ := json.Marshal(preview)
	var receipts cic12Receipts
	if err := json.Unmarshal(receiptsJSON, &receipts); err != nil {
		t.Fatal(err)
	}
	if receipts.SourceRevision == "" || len(receipts.FileRevisions) == 0 {
		t.Fatalf("preview receipts missing: %v", preview)
	}
	args := func() string {
		envelope := map[string]any{
			"score":           "main.cicada",
			"write":           true,
			"request_id":      cic24c1ID(t),
			"revision":        receipts.RevisionBefore,
			"source_revision": receipts.SourceRevision,
			"generation":      receipts.Generation,
			"revisions":       receipts.FileRevisions,
			"intents":         []any{map[string]any{"kind": "rename", "entity": "track:bass", "name": "sub"}},
		}
		data, _ := json.Marshal(envelope)
		return string(data)
	}

	originalParts := readFileString(t, parts)
	if err := os.WriteFile(parts, []byte(originalParts+"// hand\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	refused, isError := mcpDocument(t, "apply", args())
	if !isError {
		t.Fatalf("stale MCP apply succeeded: %v", refused)
	}
	errObj := cic12Error(t, refused)
	if errObj["code"] != "revision_mismatch" {
		t.Fatalf("code = %v, want revision_mismatch: %v", errObj["code"], refused)
	}
	if errObj["file"] != "parts/tracks.cicada" {
		t.Fatalf("error.file = %v, want parts/tracks.cicada: %v", errObj["file"], refused)
	}
	if message, _ := errObj["message"].(string); !strings.Contains(message, "parts/tracks.cicada changed") {
		t.Fatalf("message does not name the changed file: %s", message)
	}
	if readFileString(t, score) != undoMultiMain || readFileString(t, parts) != originalParts+"// hand\n" {
		t.Fatal("refused MCP apply changed a file")
	}
	if got := cic12HistoryLen(t, score); got != 0 {
		t.Fatalf("refused MCP apply advanced history: %d records", got)
	}

	// Restoring the secondary file makes the same receipts apply cleanly.
	if err := os.WriteFile(parts, []byte(originalParts), 0o644); err != nil {
		t.Fatal(err)
	}
	applied, isError := mcpDocument(t, "apply", args())
	if isError || applied["written"] != true {
		t.Fatalf("MCP apply with fresh receipts: %v", applied)
	}
	if applied["source_revision"] != receipts.SourceRevision || applied["source_revision_after"] == nil || applied["source_revision_after"] == receipts.SourceRevision {
		t.Fatalf("written apply should report the before and new source revisions: %v", applied)
	}
}
