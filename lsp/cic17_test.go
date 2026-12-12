package lsp

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"
)

type cic17Edit struct {
	Range   region `json:"range"`
	NewText string `json:"newText"`
}

type cic17WorkspaceEdit struct {
	Changes         map[string][]cic17Edit `json:"changes"`
	DocumentChanges []struct {
		TextDocument struct {
			URI     string `json:"uri"`
			Version *int   `json:"version"`
		} `json:"textDocument"`
		Edits []cic17Edit `json:"edits"`
	} `json:"documentChanges"`
}

// cic17UTF16Column is the expected LSP character offset of word in line:
// the count of UTF-16 code units before it. A non-BMP rune such as
// U+1F3B5 counts as two units, not one rune or four bytes.
func cic17UTF16Column(line, word string) (units, runes int) {
	idx := strings.Index(line, word)
	if idx < 0 {
		panic("word not in line")
	}
	for _, r := range line[:idx] {
		units += utf16.RuneLen(r)
		runes++
	}
	return units, runes
}

func cic17Decode(t *testing.T, result any) cic17WorkspaceEdit {
	t.Helper()
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var edit cic17WorkspaceEdit
	if err := json.Unmarshal(encoded, &edit); err != nil {
		t.Fatalf("decode workspace edit %s: %v", encoded, err)
	}
	return edit
}

// A rename across two open files at different versions returns one
// WorkspaceEdit whose versioned documentChanges carry the versions the
// rename was computed against, even if a buffer changes afterwards.
func TestCIC17ProjectRenameVersionedDocumentChanges(t *testing.T) {
	s, main, part := multifileServer(t)
	const emoji = "\U0001F3B5" // non-BMP: 1 rune, 4 bytes, 2 UTF-16 units
	mainSource := "title \"" + emoji + "\" scene verse { bass = pulse bass.cutoff = 900Hz }\nsong { verse }\n"
	// Only one title is allowed in a project, so the peer file carries no
	// emoji; its edit range is checked against its plain column below. The
	// single-file test puts an emoji before a definition range.
	partSource := "track bass acid {}\npattern pulse { 1 . 5 . }\n"
	s.documents[main] = []byte(mainSource)
	s.documents[part] = []byte(partSource)
	mainVersion, partVersion := 3, 7
	s.versions[main] = &mainVersion
	s.versions[part] = &partVersion
	s.canEditDocuments = true

	at := utf16Position(s.documents[main], bytes.Index(s.documents[main], []byte("pulse")))
	result := s.projectRename(main, at, "hook")
	if result == nil {
		t.Fatal("rename across open files returned nil")
	}
	edit := cic17Decode(t, result)
	if len(edit.Changes) != 0 {
		t.Fatalf("versioned rename also carried legacy changes: %+v", edit.Changes)
	}
	if len(edit.DocumentChanges) != 2 {
		t.Fatalf("documentChanges = %d entries, want one per edited file: %+v", len(edit.DocumentChanges), edit)
	}
	versions := map[string]int{}
	for _, change := range edit.DocumentChanges {
		if change.TextDocument.Version == nil {
			t.Fatalf("documentChange for %s has no version", change.TextDocument.URI)
		}
		versions[change.TextDocument.URI] = *change.TextDocument.Version
		if len(change.Edits) != 1 || change.Edits[0].NewText != "hook" {
			t.Fatalf("%s edits = %+v, want one hook edit", change.TextDocument.URI, change.Edits)
		}
	}
	if versions[main] != 3 || versions[part] != 7 {
		t.Fatalf("versions = %v, want {%s:3 %s:7}", versions, main, part)
	}

	// The emoji sits before the renamed word on its line in the entry file,
	// so that edit range must start at the UTF-16 column (emoji = 2 units);
	// the peer file's range starts at its plain column.
	sources := map[string]string{main: mainSource, part: partSource}
	for _, change := range edit.DocumentChanges {
		lines := strings.Split(sources[change.TextDocument.URI], "\n")
		for _, e := range change.Edits {
			wantUnits, wantRunes := cic17UTF16Column(lines[e.Range.Start.Line], "pulse")
			if change.TextDocument.URI == main && wantUnits != wantRunes+1 {
				t.Fatalf("test setup: emoji did not add a UTF-16 unit on %s line %d (%d units vs %d runes)", change.TextDocument.URI, e.Range.Start.Line, wantUnits, wantRunes)
			}
			if got := e.Range.Start.Character; got != wantUnits {
				t.Fatalf("%s edit start character = %d, want UTF-16 column %d (runes %d, bytes %d)", change.TextDocument.URI, got, wantUnits, wantRunes, len(lines[e.Range.Start.Line][:strings.Index(lines[e.Range.Start.Line], "pulse")]))
			}
			if utf8.RuneCountInString(lines[e.Range.Start.Line][:strings.Index(lines[e.Range.Start.Line], "pulse")]) != wantRunes {
				t.Fatal("test setup: rune count mismatch")
			}
		}
	}

	// A buffer change before the client applies the edit must not move the
	// versions the edit targets: the snapshot was captured with the sources.
	mainVersion, partVersion = 4, 8
	s.versions[main] = &mainVersion
	s.versions[part] = &partVersion
	s.documents[main] = []byte(strings.Replace(mainSource, "900Hz", "800Hz", 1))
	encoded, _ := json.Marshal(result)
	if !bytes.Contains(encoded, []byte(`"version":3`)) || !bytes.Contains(encoded, []byte(`"version":7`)) {
		t.Fatalf("returned edit no longer targets its original versions after a buffer change: %s", encoded)
	}
	if bytes.Contains(encoded, []byte(`"version":4`)) || bytes.Contains(encoded, []byte(`"version":8`)) {
		t.Fatalf("returned edit followed the later buffer versions: %s", encoded)
	}
}

// Clients without workspaceEdit.documentChanges support keep the legacy
// unversioned changes map.
func TestCIC17ProjectRenameLegacyFallback(t *testing.T) {
	s, main, part := multifileServer(t)
	mainVersion, partVersion := 3, 7
	s.versions[main] = &mainVersion
	s.versions[part] = &partVersion
	s.canEditDocuments = false

	at := utf16Position(s.documents[main], bytes.Index(s.documents[main], []byte("pulse")))
	edit := cic17Decode(t, s.projectRename(main, at, "hook"))
	if len(edit.DocumentChanges) != 0 {
		t.Fatalf("legacy client got documentChanges: %+v", edit.DocumentChanges)
	}
	if len(edit.Changes[main]) != 1 || len(edit.Changes[part]) != 1 {
		t.Fatalf("legacy changes = %+v, want one edit in each file", edit.Changes)
	}
	for _, edits := range edit.Changes {
		if edits[0].NewText != "hook" {
			t.Fatalf("legacy edit = %+v", edits)
		}
	}
}

// The single-file rename path (no source set) is versioned too when the
// client supports documentChanges.
func TestCIC17SingleFileRenameVersioned(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "main.cicada")
	const emoji = "\U0001F3B5"
	source := "cicada 2\ntitle \"" + emoji + "\" track bass acid {}\npattern riff { a1 . }\nscene main { bass=riff }\nsong { main }\n"
	if err := os.WriteFile(path, []byte(source), 0644); err != nil {
		t.Fatal(err)
	}
	uri := fileURI(path)
	version := 5
	s := &server{
		out:              &bytes.Buffer{},
		documents:        map[string][]byte{uri: []byte(source)},
		versions:         map[string]*int{uri: &version},
		canEditDocuments: true,
	}
	at := utf16Position([]byte(source), bytes.Index([]byte(source), []byte("bass acid")))
	result := s.projectRename(uri, at, "low")
	if result == nil {
		t.Fatal("single-file rename returned nil")
	}
	edit := cic17Decode(t, result)
	if len(edit.Changes) != 0 || len(edit.DocumentChanges) != 1 {
		t.Fatalf("single-file edit = %+v, want one versioned documentChange", edit)
	}
	change := edit.DocumentChanges[0]
	if change.TextDocument.URI != uri || change.TextDocument.Version == nil || *change.TextDocument.Version != 5 {
		t.Fatalf("documentChange = %+v, want %s at version 5", change.TextDocument, uri)
	}
	if len(change.Edits) != 2 {
		t.Fatalf("edits = %+v, want definition and scene reference", change.Edits)
	}
	definition := change.Edits[0]
	wantUnits, _ := cic17UTF16Column(strings.Split(source, "\n")[definition.Range.Start.Line], "bass")
	if definition.Range.Start.Character != wantUnits {
		t.Fatalf("definition start character = %d, want UTF-16 column %d", definition.Range.Start.Character, wantUnits)
	}
	// Mutating through the stored pointer must not rewrite the snapshot.
	version = 6
	s.documents[uri] = []byte("cicada 2\ntrack bass acid {}\n")
	encoded, _ := json.Marshal(result)
	if !bytes.Contains(encoded, []byte(`"version":5`)) || bytes.Contains(encoded, []byte(`"version":6`)) {
		t.Fatalf("single-file edit did not keep its captured version: %s", encoded)
	}
}
