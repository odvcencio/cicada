package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"
	"unicode/utf8"

	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// The agent only needs names, musical context and live controls. Keep
// this shape compatible with a full workspace from an older Studio.
type workspaceName struct {
	ID string `json:"id"`
}

type workspaceOverview struct {
	Title      string          `json:"title"`
	TempoMilli int             `json:"tempo_milli"`
	Key        project.Key     `json:"key"`
	Tracks     []workspaceName `json:"tracks"`
	Patterns   []workspaceName `json:"patterns"`
	Scenes     []workspaceName `json:"scenes"`
	Live       *project.Live   `json:"live,omitempty"`
}

func workspaceNames(p *project.Project) *workspaceOverview {
	if p == nil {
		return nil
	}
	out := &workspaceOverview{Title: p.Title, TempoMilli: p.TempoMilli, Key: p.Key,
		Tracks: make([]workspaceName, len(p.Tracks)), Patterns: make([]workspaceName, len(p.Patterns)), Scenes: make([]workspaceName, len(p.Scenes))}
	for i := range p.Tracks {
		out.Tracks[i].ID = p.Tracks[i].ID
	}
	for i := range p.Patterns {
		out.Patterns[i].ID = p.Patterns[i].ID
	}
	for i := range p.Scenes {
		out.Scenes[i].ID = p.Scenes[i].ID
	}
	if p.Live != nil {
		out.Live = &project.Live{Macros: p.Live.Macros}
	}
	return out
}

// workspace is the atomic score snapshot consumed by the GoSX workstation.
// Mutations pass through the intent commit tail and its revision/file checks.
// The compile is revision-keyed (see compiledSnapshot): repeat reads of an
// unchanged project reuse the cached compile and, when the generation is
// unchanged too, the cached JSON body, and an unchanged valid snapshot
// answers If-None-Match with 304.
func (s *studio) workspace(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	s.observeHistory()
	s.mu.Lock()
	defer s.mu.Unlock()
	source, err := os.ReadFile(s.path)
	if err != nil {
		studioJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	compileStart := time.Now()
	snap := s.compiledSnapshot(source, true)
	compileDur := time.Since(compileStart)

	revision := studioRevision(source)
	gen := readGenerationBestEffort(s.path)
	etag := fmt.Sprintf("\"%s-%s-%s\"", revision, snap.sourceRevision, gen)
	statusOnly := r.URL.Query().Get("view") == "status"
	if statusOnly {
		etag = `"status-` + etag[1:]
	} else {
		snap.workspaceETag = etag
	}
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-store")

	if r.Header.Get("If-None-Match") == etag && snap.parseErr == nil {
		w.Header().Set("Server-Timing", fmt.Sprintf("compile;dur=%.3f, total;dur=%.3f",
			timingMillis(compileDur), timingMillis(time.Since(start))))
		w.WriteHeader(http.StatusNotModified)
		return
	}

	message := ""
	if snap.parseErr != nil {
		message = snap.parseErr.Error()
	}
	// A large arrangement can exceed the local bridge limit. Never
	// serialize the score or replace the full workspace cache for status.
	if statusOnly {
		studioJSON(w, http.StatusOK, map[string]any{
			"revision": revision, "source_revision": snap.sourceRevision, "generation": gen,
			"valid": snap.parseErr == nil, "error": message, "filename": filepath.Base(s.path),
			"project": workspaceNames(s.lastGoodProject),
		})
		return
	}

	serializeStart := time.Now()
	body := snap.workspaceJSON
	if snap.workspaceGen != gen || len(body) == 0 {
		encoded, err := marshalStudioJSON(map[string]any{
			"files": snap.files, "projectRevision": fmt.Sprintf("%x", snap.projectHash),
			"source": string(source), "revision": revision,
			"source_revision": snap.sourceRevision, "generation": gen,
			"project": s.lastGoodProject, "valid": snap.parseErr == nil,
			"packArticulations": studioPackArticulations(s.path, s.lastGoodProject),
			"error":             message, "filename": filepath.Base(s.path),
		})
		if err != nil {
			studioJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		snap.workspaceJSON, snap.workspaceGen = encoded, gen
		body = encoded
	}
	serializeDur := time.Since(serializeStart)

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Server-Timing", fmt.Sprintf("compile;dur=%.3f, serialize;dur=%.3f, total;dur=%.3f",
		timingMillis(compileDur), timingMillis(serializeDur), timingMillis(time.Since(start))))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// Read the small manifest once per sampler on a workspace cache miss.
// Missing audio and invalid pins are diagnosed by the score checker.
func studioPackArticulations(path string, p *project.Project) map[string][]string {
	if p == nil || len(p.Samplers) == 0 {
		return nil
	}
	root, err := studioProjectRoot(path)
	if err != nil {
		return nil
	}
	return packArticulations(root, p)
}

func packArticulations(root string, p *project.Project) map[string][]string {
	byTrack := make(map[string][]string)
	for _, sampler := range p.Samplers {
		if sampler.Pack == "" {
			continue
		}
		pack, err := instrumentpack.Open(root, sampler.Pack, sampler.SHA256)
		if err != nil {
			continue
		}
		var names []string
		for _, zone := range pack.Manifest().Zones {
			if !zone.Release && zone.Articulation != "" && !slices.Contains(names, zone.Articulation) {
				names = append(names, zone.Articulation)
			}
		}
		if len(names) > 0 {
			for _, track := range p.Tracks {
				if track.Kind == sampler.Name {
					byTrack[track.ID] = names
				}
			}
		}
	}
	return byTrack
}

// workspaceCompile is compileStudioSourceDetailed for workspace and mixer reads,
// through the kept state when it still holds exactly the project on disk, so
// a workspace read and the next edit compile the score once between them.
// The caller holds s.mu.
func (s *studio) workspaceCompile(source []byte, fileDiagnostics bool) (*project.Project, *project.Sources, []notation.Diagnostic, error) {
	if !utf8.Valid(source) {
		return compileStudioSourceDetailed(s.path, source, nil, fileDiagnostics)
	}
	absolute, err := filepath.Abs(s.path)
	if err != nil {
		return compileStudioSourceDetailed(s.path, source, nil, fileDiagnostics)
	}
	sources, err := project.ReadSources(s.path, map[string][]byte{absolute: source})
	if err != nil {
		return compileStudioSourceDetailed(s.path, source, nil, fileDiagnostics)
	}
	state := s.keptState(source, sources)
	if state == nil {
		return compileStudioSourceDetailed(s.path, source, nil, fileDiagnostics)
	}
	return studioDetailed(state, fileDiagnostics)
}
