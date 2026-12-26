package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"

	"m31labs.dev/cicada/internal/studiohttp"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// This route can only check caller-supplied source. The agent credential
// never grants access to /api/files writes or another editor's private copy.
func (s *studio) checkDraft(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if origin := r.Header.Get("Origin"); origin != "" {
		parsed, err := url.Parse(origin)
		if err != nil || parsed.Host != r.Host || parsed.Scheme != "http" {
			studioJSON(w, http.StatusForbidden, map[string]any{"error": "cross-origin checks are not allowed"})
			return
		}
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		studioJSON(w, http.StatusUnsupportedMediaType, map[string]any{"error": "expected JSON"})
		return
	}
	var in studiohttp.FileCheck
	// Each byte of a 2 MiB buffer can be escaped as six JSON bytes.
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, (12<<20)+8192))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || dec.Decode(new(any)) != io.EOF || in.Version != 1 || in.File == "" || in.Source == nil || len(*in.Source) > 2<<20 {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": "expected version 1, a project file and source up to 2 MiB"})
		return
	}
	// Admit the path through the project loader. Loading with an override
	// also resolves imports in the new text, even if the file on disk
	// had none. A draft never replaces the running score or a library.
	at, err := s.fileLocation(in.File)
	if err != nil {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": "file is not a project source"})
		return
	}
	path := filepath.Join(at.root, at.name)
	score, diagnostics, err := project.LoadScore(s.path, map[string][]byte{path: []byte(*in.Source)})
	if err != nil {
		var sourceErr *project.SourceError
		if !errors.As(err, &sourceErr) {
			studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		diagnostics = []notation.Diagnostic{sourceErr.Diagnostic}
	} else if score != nil {
		_, more := project.FromScore(score)
		diagnostics = append(diagnostics, more...)
	}
	studioJSON(w, http.StatusOK, fileCheckResult(at.root, s.path, in.File, diagnostics))
}

func checkFileName(root, path string) string {
	if path == "" {
		return ""
	}
	name, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(name) {
		return ""
	}
	return filepath.ToSlash(name)
}

func fileCheckResult(root, entry, name string, diagnostics []notation.Diagnostic) studiohttp.FileCheckResult {
	result := studiohttp.FileCheckResult{
		Schema: studiohttp.FileCheckSchema, File: name, Valid: true, Issues: []studiohttp.FileIssue{},
	}
	position := func(p notation.Position) studiohttp.FileLocation {
		if p.File == "" && p.Line > 0 {
			p.File = entry
		}
		return studiohttp.FileLocation{File: checkFileName(root, p.File), Line: p.Line, Column: p.Column}
	}
	// Notation and project validation can report the very same problem.
	// Preserve first appearance and distinct related positions.
	seen := make(map[notation.Diagnostic]bool)
	for _, d := range diagnostics {
		if seen[d] {
			continue
		}
		seen[d] = true
		issue := studiohttp.FileIssue{
			FileLocation: position(d.Position), Code: d.Code, Severity: d.Severity, Message: d.Message,
			Expected: d.Expected, Found: d.Found,
		}
		if d.Related.Line != 0 {
			at := position(d.Related)
			issue.Related = &at
		}
		result.Issues = append(result.Issues, issue)
		if d.Severity == "error" {
			result.Valid = false
		}
	}
	return result
}
