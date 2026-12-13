package main

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
)

// workspace is the atomic score snapshot consumed by the GoSX workstation.
// Mutations pass through the intent commit tail and its revision/file checks.
func (s *studio) workspace(w http.ResponseWriter, r *http.Request) {
	s.observeHistory()
	s.mu.Lock()
	defer s.mu.Unlock()
	source, err := os.ReadFile(s.path)
	if err != nil {
		studioJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	p, sources, diagnostics, parseErr := compileStudioSourceDetailed(s.path, source, nil, true)
	if parseErr == nil {
		s.lastGoodSource, s.lastGoodProject = bytes.Clone(source), p
	}
	message := ""
	if parseErr != nil {
		message = parseErr.Error()
	}
	var files []studioProjectFile
	if sources != nil {
		files = studioFileRows(sources, diagnostics, s.path)
	} else {
		files, _ = s.projectFileList()
	}
	projectHash, _ := playSourceHash(s.path)
	sourceRevision := ""
	if sources != nil {
		sourceRevision = sources.ScoreRevision()
	}
	w.Header().Set("Cache-Control", "no-store")
	studioJSON(w, http.StatusOK, map[string]any{
		"files": files, "projectRevision": fmt.Sprintf("%x", projectHash),
		"source": string(source), "revision": studioRevision(source),
		"source_revision": sourceRevision, "generation": readGenerationBestEffort(s.path),
		"project": s.lastGoodProject, "valid": parseErr == nil,
		"error": message, "filename": filepath.Base(s.path),
	})
}
