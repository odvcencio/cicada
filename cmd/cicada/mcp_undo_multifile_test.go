package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mcpKeyedWrite previews tool on score (previewExtra is a JSON fragment
// such as the intents, or ""), then builds the write arguments carrying
// all four preconditions from that preview with a fresh request_id.
// writeExtra is the fragment the write itself needs beyond them.
func mcpKeyedWrite(t *testing.T, tool, score, previewExtra, writeExtra string) string {
	t.Helper()
	// A preview can refuse (e.g. an undo preview over a hand-edited file)
	// yet still report the current preconditions; the write then names the
	// refusal itself. Only a preview lacking the fields cannot key a write.
	preview, _ := mcpDocument(t, tool, fmt.Sprintf(`{"score":%q,"write":false%s}`, score, previewExtra))
	revision, _ := preview["revision_before"].(string)
	source, _ := preview["source_revision"].(string)
	generation, _ := preview["generation"].(string)
	if revision == "" || source == "" || generation == "" {
		t.Fatalf("%s preview lacks preconditions: %v", tool, preview)
	}
	return fmt.Sprintf(`{"score":%q,"write":true,"request_id":%q,"revision":%q,"source_revision":%q,"generation":%q%s}`,
		score, cic24c1ID(t), revision, source, generation, writeExtra)
}

// TestMCPUndoRedoRestoreEveryFileOfAMultiFileEdit runs the rename round trip
// through the MCP apply, undo and redo tools.
func TestMCPUndoRedoRestoreEveryFileOfAMultiFileEdit(t *testing.T) {
	dir, score, parts := undoMultiProject(t)
	t.Setenv("CICADA_LIBRARY", t.TempDir())
	startMCPIn(t, dir, false)
	t.Chdir(dir)

	intents := `,"intents":[{"kind":"rename","entity":"track:bass","name":"sub"}]`
	applied, isError := mcpDocument(t, "apply", mcpKeyedWrite(t, "apply", "main.cicada", intents, intents))
	if isError || applied["written"] != true || applied["outcome"] != "committed" {
		t.Fatalf("apply: %v", applied)
	}
	renamedMain, renamedParts := readFileString(t, score), readFileString(t, parts)

	// A hand edit of the auxiliary file refuses the undo and changes nothing.
	if err := os.WriteFile(parts, []byte(renamedParts+"// hand\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	refused, isError := mcpDocument(t, "undo", mcpKeyedWrite(t, "undo", "main.cicada", "", ""))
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

	undone, isError := mcpDocument(t, "undo", mcpKeyedWrite(t, "undo", "main.cicada", "", ""))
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

	redone, isError := mcpDocument(t, "redo", mcpKeyedWrite(t, "redo", "main.cicada", "", ""))
	if isError || redone["written"] != true {
		t.Fatalf("redo: %v", redone)
	}
	if readFileString(t, score) != renamedMain || readFileString(t, parts) != renamedParts {
		t.Fatal("MCP redo did not restore both files")
	}
	requireValid(t, score)
}
