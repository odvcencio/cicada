package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/studiohttp"
	"m31labs.dev/cicada/notation"
)

func TestStudioCheckDraftAgainstOtherFiles(t *testing.T) {
	path := copyStudioProject(t)
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.shutdown()
	h := s.routes()
	const route = "/api/files/check"
	const file = "parts/patterns.cicada"
	filePath := filepath.Join(filepath.Dir(path), filepath.FromSlash(file))
	initial, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatal(err)
	}
	check := func(source string, valid bool) studiohttp.FileCheckResult {
		t.Helper()
		res := studioCall(t, h, route, studiohttp.FileCheck{Version: 1, File: file, Source: &source})
		var result studiohttp.FileCheckResult
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &result) != nil || result.Valid != valid ||
			result.Schema != studiohttp.FileCheckSchema || result.File != file || result.Issues == nil ||
			res.Header().Get("Cache-Control") != "no-store" || bytes.Contains(res.Body.Bytes(), []byte(filepath.Dir(path))) {
			t.Fatalf("check %d: %.480s", res.Code, res.Body.String())
		}
		return result
	}
	check(string(initial), true)
	bad := check("// 🎧\npattern riff { nonsense }\n", false)
	found := false
	for _, issue := range bad.Issues {
		if issue.File == file && issue.Line == 2 && issue.Column > 0 && issue.Severity == "error" {
			found = true
		}
	}
	if !found {
		t.Errorf("missing position in secondary file: %+v", bad)
	}
	// Empty is a real draft. Removing definitions referenced by another
	// file must produce issues in that file, without a jump into this one.
	missing := check("", false)
	found = false
	for _, issue := range missing.Issues {
		if issue.File == "main.cicada" && issue.Line > 0 {
			found = true
		}
	}
	if !found {
		t.Errorf("missing cross-file diagnostic: %+v", missing)
	}
	for _, payload := range []string{
		`{"version":1,"file":"parts/patterns.cicada"}`,
		`{"version":2,"file":"parts/patterns.cicada","source":"bad"}`,
		`{"version":1,"file":"../escape.cicada","source":"bad"}`,
		`{"version":1,"file":"parts/patterns.cicada","source":"bad","action":"save"}`,
		`{"version":1,"file":"parts/patterns.cicada","source":""}{}`,
	} {
		req := httptest.NewRequest(http.MethodPost, route, strings.NewReader(payload))
		req.Host = "127.0.0.1:1234"
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected rejection of %s, got HTTP %d", payload, rec.Code)
		}
	}
	if got, err := os.ReadFile(filePath); err != nil || !bytes.Equal(got, initial) {
		t.Fatal("the draft check changed disk", err)
	}
}

func TestStudioCheckIssuesKeepRelatedLocations(t *testing.T) {
	root := t.TempDir()
	entry := filepath.Join(root, "main.cicada")
	d := notation.Diagnostic{
		Severity: "error", Code: "CICADA-DUPLICATE", Message: "duplicate pattern",
		Position: notation.Position{File: filepath.Join(root, "parts", "a.cicada"), Line: 2, Column: 13},
		Related:  notation.Position{File: entry, Line: 3, Column: 4},
	}
	other := d
	other.Related.Line++
	result := fileCheckResult(root, entry, "parts/a.cicada", []notation.Diagnostic{d, d, other})
	if result.Valid || len(result.Issues) != 2 || result.Issues[0].File != "parts/a.cicada" ||
		result.Issues[0].Column != 13 || result.Issues[1].Related == nil || result.Issues[1].Related.File != "main.cicada" ||
		result.Issues[1].Related.Line != 4 {
		t.Fatalf("lost distinct locations: %+v", result)
	}
}

func TestMCPStudioCheckFile(t *testing.T) {
	agentProject(t)
	openAgentProject(t)
	before, failed := mcpDocument(t, "studio_status", "{}")
	if failed {
		t.Fatal(before)
	}
	check := func(text, page string) (map[string]any, bool) {
		return mcpDocument(t, "studio_check_file", string(mustMarshal(map[string]any{"file": "mix.cicada", "source": text, "page": page})))
	}
	if result, failed := check(agentSong, ""); failed || result["valid"] != true || result["schema"] != studiohttp.FileCheckSchema {
		t.Fatal(result)
	}
	source := agentSong + strings.Repeat("\ntrack bass acid {}", 108)
	first, failed := check(source, "")
	if failed || first["valid"] != false || first["schema"] != studiohttp.FileCheckSchema {
		t.Fatal(first)
	}
	next, _ := first["next_page"].(string)
	if next == "" {
		t.Fatalf("expected a page of diagnostics, got count %v", first["issue_count"])
	}
	if changed, failed := check(source+"\n// typing", next); !failed || documentError(changed) != "usage" {
		t.Fatal("a cursor from another draft was accepted")
	}
	total := len(first["issues"].([]any))
	for pages := 1; next != ""; pages++ {
		if pages > 10 {
			t.Fatal("the continuation did not advance")
		}
		more, failed := check(source, next)
		if failed {
			t.Fatal(more)
		}
		total += len(more["issues"].([]any))
		next, _ = more["next_page"].(string)
	}
	if float64(total) != first["issue_count"] {
		t.Fatalf("paged %d of %v issues", total, first["issue_count"])
	}
	after, failed := mcpDocument(t, "studio_status", "{}")
	if failed || before["revision"] != after["revision"] || before["generation"] != after["generation"] || before["source_revision"] != after["source_revision"] {
		t.Fatal("agent check changed the song or history")
	}
}
