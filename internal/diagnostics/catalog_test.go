package diagnostics

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	edits "m31labs.dev/cicada/edit"
)

var codePattern = regexp.MustCompile(`CICADA-[A-Z0-9]+(?:-[A-Z0-9]+)*`)

const repositoryRoot = "../.."

// skippedDirs hold no emitting code: build output, history, dependencies,
// documentation, fixtures, and this catalog.
var skippedDirs = map[string]bool{".git": true, "build": true, "node_modules": true, ".recovery": true, "docs": true, "testdata": true, "dist": true}

// partialCodeLiterals are the string literals that hold the CICADA- prefix
// without a whole code, and why each is not a code built at run time. The
// key is the file and the literal.
var partialCodeLiterals = map[string]string{
	"lsp/multifile.go CICADA-LIB-":              "prefix test on a reported code",
	"lsp/multifile.go CICADA-ASSET-":            "prefix test on a reported code",
	"cmd/cicada/fix_libraries.go CICADA-LIB-":   "prefix test on a reported code",
	"cmd/cicada/fix_libraries.go CICADA-ASSET-": "prefix test on a reported code",
	"project/model.go CICADA-":                  "prefix test on an error's code",
	"notation/score.go CICADA-":                 "prefix test on the code a message starts with",
	"cmd/cicada/diagnostics.go CICADA-":         "completes the code a user types for cicada diagnostics",
	// The Mixer shows a refusal's sentence without its code; this pattern
	// removes any reported code from the front of a reason, and builds none.
	"workstation/mixer_view.go " + `^CICADA-[A-Z0-9-]+:?\s*`: "pattern that strips a reported code from a reason shown to a person",
}

// emittedCodes finds every code the repository's code can emit: CICADA-*
// inside a Go string literal of a non-test file, or anywhere in a non-test
// JavaScript, TypeScript (not .d.ts) or HTML file. A CICADA- prefix that does not start a whole code
// (the prefix alone, "CICADA-LIB-" or "CICADA-%s") could build a code at run
// time, so it fails the test unless partialCodeLiterals explains it.
func emittedCodes(t *testing.T) map[string][]string {
	t.Helper()
	catalogDir, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string][]string{}
	add := func(text, where string) {
		for _, at := range codePattern.FindAllStringIndex(text, -1) {
			if at[1] < len(text) && (text[at[1]] == '-' || text[at[1]] == '%') {
				continue
			}
			found[text[at[0]:at[1]]] = append(found[text[at[0]:at[1]]], where)
		}
		for i := strings.Index(text, "CICADA-"); i >= 0; {
			match := codePattern.FindStringIndex(text[i:])
			whole := match != nil && match[0] == 0 && (i+match[1] == len(text) || !strings.ContainsRune("-%", rune(text[i+match[1]])))
			if !whole {
				key := filepath.ToSlash(where) + " " + text
				if _, ok := partialCodeLiterals[key]; !ok {
					t.Errorf("%s: %q holds the CICADA- prefix without a whole code; a code built at run time must be catalogued and listed in partialCodeLiterals", where, text)
				}
			}
			next := strings.Index(text[i+1:], "CICADA-")
			if next < 0 {
				break
			}
			i += 1 + next
		}
	}
	err = filepath.WalkDir(repositoryRoot, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			absolute, _ := filepath.Abs(path)
			if skippedDirs[entry.Name()] || absolute == catalogDir {
				return filepath.SkipDir
			}
			return nil
		}
		name := entry.Name()
		relative, _ := filepath.Rel(repositoryRoot, path)
		switch {
		case strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go"):
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(node ast.Node) bool {
				if literal, ok := node.(*ast.BasicLit); ok && literal.Kind == token.STRING {
					if text, err := strconv.Unquote(literal.Value); err == nil {
						add(text, relative)
					}
				}
				return true
			})
		case (strings.HasSuffix(name, ".js") || strings.HasSuffix(name, ".cjs") || strings.HasSuffix(name, ".mjs") || strings.HasSuffix(name, ".html") || strings.HasSuffix(name, ".ts") || strings.HasSuffix(name, ".cts") || strings.HasSuffix(name, ".mts")) && !strings.Contains(name, ".test.") && !strings.HasSuffix(name, ".d.ts"):
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			add(string(data), relative)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// TestEveryEmittedCodeIsCatalogued fails when code emits a CICADA-* code the
// catalog lacks, or when the catalog keeps a code that nothing emits.
func TestEveryEmittedCodeIsCatalogued(t *testing.T) {
	emitted := emittedCodes(t)
	if len(emitted) < 50 {
		t.Fatalf("found only %d codes; is the repository root right?", len(emitted))
	}
	for code, where := range emitted {
		if _, ok := Lookup(code); !ok {
			t.Errorf("%s is emitted (%s) but missing from the catalog in internal/diagnostics", code, strings.Join(where, ", "))
		}
	}
	for _, entry := range codes {
		if len(emitted[entry.Code]) == 0 {
			t.Errorf("the catalog lists %s, which no code emits", entry.Code)
		}
	}
}

func TestCatalogEntriesAreComplete(t *testing.T) {
	seen := map[string]bool{}
	for i, entry := range codes {
		if seen[entry.Code] {
			t.Errorf("%s is listed twice", entry.Code)
		}
		seen[entry.Code] = true
		if i > 0 && codes[i-1].Code >= entry.Code {
			t.Errorf("%s is out of alphabetical order", entry.Code)
		}
		if entry.Meaning == "" || entry.Fix == "" || len(entry.Severities) == 0 || len(entry.Scopes) == 0 {
			t.Errorf("%s lacks a meaning, fix, severity or scope", entry.Code)
		}
		for _, severity := range entry.Severities {
			if severity != "error" && severity != "warning" {
				t.Errorf("%s: unknown severity %q", entry.Code, severity)
			}
		}
		for _, scope := range entry.Scopes {
			if scope != "score" && scope != "command" && scope != "studio" && scope != "edit" {
				t.Errorf("%s: unknown scope %q", entry.Code, scope)
			}
		}
	}
}

// TestNotesReasonsMatchTheEditor keeps the CICADA-NOTES reasons equal to the
// reasons the edit package can return, and to the ones the manual documents.
func TestNotesReasonsMatchTheEditor(t *testing.T) {
	entry, ok := Lookup("CICADA-NOTES")
	if !ok {
		t.Fatal("CICADA-NOTES is missing")
	}
	var catalogued []string
	for _, reason := range entry.Reasons {
		catalogued = append(catalogued, reason.Reason)
		if reason.Meaning == "" {
			t.Errorf("reason %s has no meaning", reason.Reason)
		}
	}
	if strings.Join(catalogued, " ") != strings.Join(edits.NoteErrorCodes, " ") {
		t.Fatalf("CICADA-NOTES reasons\n%v\ndiffer from edit.NoteErrorCodes\n%v", catalogued, edits.NoteErrorCodes)
	}
	manual, err := os.ReadFile(filepath.Join(repositoryRoot, "docs", "manual", "editors.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, reason := range catalogued {
		if !bytes.Contains(manual, []byte("`"+reason+"`")) {
			t.Errorf("docs/manual/editors.md does not document the reason %s", reason)
		}
	}
}

const referencePage = "docs/manual/diagnostics.md"

// TestDiagnosticsReferenceIsCurrent regenerates docs/manual/diagnostics.md
// from the catalog and fails when the committed page differs.
// CICADA_UPDATE_DIAGNOSTICS_DOC=1 writes it instead.
func TestDiagnosticsReferenceIsCurrent(t *testing.T) {
	want := ReferencePage()
	path := filepath.Join(repositoryRoot, referencePage)
	if os.Getenv("CICADA_UPDATE_DIAGNOSTICS_DOC") == "1" {
		if err := os.WriteFile(path, want, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s is stale; run CICADA_UPDATE_DIAGNOSTICS_DOC=1 go test ./internal/diagnostics -run TestDiagnosticsReferenceIsCurrent", referencePage)
	}
}

// TestDocumentedCodesExist fails when the documentation names a code that the
// catalog does not have, such as a renamed one.
func TestDocumentedCodesExist(t *testing.T) {
	err := filepath.WalkDir(filepath.Join(repositoryRoot, "docs"), func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || filepath.Ext(path) != ".md" {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text := string(data)
		for _, at := range codePattern.FindAllStringIndex(text, -1) {
			code := text[at[0]:at[1]]
			if at[1] < len(text) && text[at[1]] == '-' {
				continue
			}
			if _, ok := Lookup(code); !ok {
				relative, _ := filepath.Rel(repositoryRoot, path)
				t.Errorf("%s names %s, which is not in the catalog", relative, code)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func ExampleLookup() {
	entry, _ := Lookup("CICADA-SLIDE-REST")
	fmt.Println(entry.Severities, entry.Fix)
	// Output: [warning] slide into a note, or remove the slide
}

func TestCatalogIsSorted(t *testing.T) {
	catalog := Catalog()
	if !sort.SliceIsSorted(catalog, func(i, j int) bool { return catalog[i].Code < catalog[j].Code }) || len(catalog) != len(codes) {
		t.Fatal("Catalog is not the sorted catalog")
	}
}

// TestUseCodeCoversEveryCaseThatEmitsIt keeps the CICADA-USE entry as wide as
// its emitters: notation reports a phrase use with a bad repeat or transpose
// (notation/parse.go, notation/expand.go) and project.Check reports a pattern
// placed on two tracks that resolves to different notes (project/check.go).
func TestUseCodeCoversEveryCaseThatEmitsIt(t *testing.T) {
	entry, ok := Lookup("CICADA-USE")
	if !ok {
		t.Fatal("CICADA-USE is missing")
	}
	for _, want := range []string{"phrase use", "repeat", "transpose", "one pattern placed on two tracks", "different notes"} {
		if !strings.Contains(entry.Meaning, want) {
			t.Errorf("the CICADA-USE meaning does not mention %q: %s", want, entry.Meaning)
		}
	}
	for _, want := range []string{"phrase", "pattern"} {
		if !strings.Contains(entry.Fix, want) {
			t.Errorf("the CICADA-USE fix does not mention %q: %s", want, entry.Fix)
		}
	}
}
