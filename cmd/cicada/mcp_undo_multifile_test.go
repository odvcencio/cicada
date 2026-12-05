package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMCPUndoRedoRestoreEveryFileOfAMultiFileEdit runs the rename round trip
// through the MCP apply, undo and redo tools.
func TestMCPUndoRedoRestoreEveryFileOfAMultiFileEdit(t *testing.T) {
	dir, score, parts := undoMultiProject(t)
	t.Setenv("CICADA_LIBRARY", t.TempDir())
	startMCPIn(t, dir, false)
	t.Chdir(dir)

	applied, isError := mcpDocument(t, "apply", `{"score":"main.cicada","write":true,"intents":[{"kind":"rename","entity":"track:bass","name":"sub"}]}`)
	if isError || applied["written"] != true {
		t.Fatalf("apply: %v", applied)
	}
	renamedMain, renamedParts := readFileString(t, score), readFileString(t, parts)

	// A hand edit of the auxiliary file refuses the undo and changes nothing.
	if err := os.WriteFile(parts, []byte(renamedParts+"// hand\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	refused, isError := mcpDocument(t, "undo", `{"score":"main.cicada","write":true}`)
	if !isError || documentError(refused) != "revision_mismatch" {
		t.Fatalf("undo after a hand edit: isError=%v %v", isError, refused)
	}
	if message := refused["error"].(map[string]any)["message"].(string); !strings.Contains(message, filepath.ToSlash(filepath.Join("parts", "tracks.cicada"))) {
		t.Fatalf("message does not name the file: %s", message)
	}
	if readFileString(t, score) != renamedMain || readFileString(t, parts) != renamedParts+"// hand\n" {
		t.Fatal("a refused undo changed a file")
	}
	if err := os.WriteFile(parts, []byte(renamedParts), 0o644); err != nil {
		t.Fatal(err)
	}

	undone, isError := mcpDocument(t, "undo", `{"score":"main.cicada","write":true}`)
	if isError || undone["ok"] != true || undone["written"] != true {
		t.Fatalf("undo: %v", undone)
	}
	if readFileString(t, score) != undoMultiMain || readFileString(t, parts) != undoMultiParts {
		t.Fatal("MCP undo did not restore both files")
	}
	requireValid(t, score)
	if files, _ := undone["files"].([]any); len(files) != 1 {
		t.Fatalf("undo files: %v", undone["files"])
	}
	if undone["label"] == nil || undone["label"] == "" {
		t.Fatalf("undo has no label: %v", undone)
	}

	redone, isError := mcpDocument(t, "redo", `{"score":"main.cicada","write":true}`)
	if isError || redone["written"] != true {
		t.Fatalf("redo: %v", redone)
	}
	if readFileString(t, score) != renamedMain || readFileString(t, parts) != renamedParts {
		t.Fatal("MCP redo did not restore both files")
	}
	requireValid(t, score)
}
