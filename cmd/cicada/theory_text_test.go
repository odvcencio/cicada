package main

import (
	"encoding/json"
	"io/fs"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// internalDocument matches words that name a working document, a file of the
// repository's source or a role in how the command was made: things a user of
// the binary cannot open. The patterns are word-bounded where a legitimate
// word could collide.
var internalDocument = regexp.MustCompile(`(?i)\bowner|\bskill\b|compendium|\bspec\b|\bsection\b|\bitem\b|thresholds\.go|\.md\b|\.py\b|the research|the design|architect`)

// strings walks a decoded JSON value and calls visit with the path and text of
// every string in it.
func walkStrings(path string, value any, visit func(path, text string)) {
	switch v := value.(type) {
	case string:
		visit(path, v)
	case []any:
		for i, item := range v {
			walkStrings(path+"["+itoaText(i)+"]", item, visit)
		}
	case map[string]any:
		for key, item := range v {
			walkStrings(path+"."+key, item, visit)
		}
	}
}

func itoaText(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// TestTheoryTextNamesNoInternalDocument collects every string the command can
// print that is not the user's own text: the table of codes, the table of
// timelines, the usage and help, and, for every fixture and every corpus score
// in every profile, each finding's message, basis, principle and repair label,
// and the limits. None may name a document a user cannot open.
func TestTheoryTextNamesNoInternalDocument(t *testing.T) {
	root := repositoryRoot()
	seen := map[string]bool{}
	check := func(where, text string) {
		if seen[text] {
			return
		}
		seen[text] = true
		if m := internalDocument.FindString(text); m != "" {
			t.Errorf("%s names %q: %s", where, m, text)
		}
	}
	// Whole documents: every string in them is the command's own.
	for _, args := range [][]string{{"--codes", "--json"}, {"--timelines", "--json"}, {"--codes"}, {"--timelines"}, {}} {
		code, out, errs := runTheory(args...)
		if len(args) == 0 {
			check("usage", errs)
			continue
		}
		if code != 0 {
			t.Fatalf("%v: exit %d: %s", args, code, errs)
		}
		if args[len(args)-1] == "--json" {
			var doc any
			if err := json.Unmarshal([]byte(out), &doc); err != nil {
				t.Fatal(err)
			}
			walkStrings(args[0], doc, func(path, text string) { check("theory "+path, text) })
		} else {
			check("theory "+args[0], out)
		}
	}
	check("usage", theoryUsage)
	for _, entry := range commandHelpEntries {
		if entry.name == "theory" {
			check("help usage", entry.usage)
			check("help flags", entry.flags)
			check("help notes", entry.notes)
		}
	}
	// Findings over the fixtures and the corpus.
	var scores []string
	_ = filepath.WalkDir(filepath.Join(root, "host", "scoretheory", "testdata"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, ".cicada") {
			scores = append(scores, p)
		}
		return nil
	})
	_ = filepath.WalkDir(filepath.Join(root, "examples"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, ".cicada") {
			scores = append(scores, p)
		}
		return nil
	})
	starters, _ := filepath.Glob(filepath.Join(root, "internal", "styles", "cards", "styles", "*", "starter.cicada"))
	scores = append(scores, starters...)
	sort.Strings(scores)
	for _, path := range scores {
		for _, profile := range []string{"loop", "voices", "modal"} {
			args := []string{path, "--json", "--profile", profile, "--timeline", "clave/rs=son-clave-3-2"}
			code, out, _ := runTheory(args...)
			if code != 0 && code != 3 {
				args = args[:4]
				code, out, _ = runTheory(args...)
				if code != 0 && code != 3 {
					continue
				}
			}
			var doc struct {
				Findings []struct {
					Message, Source, Principle string
					SourceRef                  string `json:"source_ref"`
					Repairs                    []struct{ Label string }
				}
				Limits []string
			}
			if err := json.Unmarshal([]byte(out), &doc); err != nil {
				t.Fatalf("%s: %v", path, err)
			}
			rel, _ := filepath.Rel(root, path)
			for _, f := range doc.Findings {
				check(rel+" message", f.Message)
				check(rel+" source", f.Source)
				check(rel+" source_ref", f.SourceRef)
				check(rel+" principle", f.Principle)
				for _, r := range f.Repairs {
					check(rel+" repair label", r.Label)
				}
			}
			for _, l := range doc.Limits {
				check(rel+" limit", l)
			}
		}
	}
	if len(seen) < 200 {
		t.Errorf("only %d distinct strings were checked", len(seen))
	}
	t.Logf("%d distinct strings checked", len(seen))
}
