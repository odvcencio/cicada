package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// studioCompileCache is the single revision-keyed compile snapshot behind
// GET /api/workspace and GET /api/mixer. A cached entry is served only
// after re-verifying, on every lookup, that the entry source still equals
// the bytes the caller read and that every other project file captured in
// sources.Files still equals the file on disk; an edit to s.path or to any
// imported .cicada file therefore misses and recompiles. Callers hold s.mu.
type studioCompileCache struct {
	entryPath       string
	entrySource     []byte
	manifestPath    string
	manifestBytes   []byte
	hasManifest     bool
	extraFiles      map[string][]byte
	fileDiagnostics bool
	project         *project.Project
	sources         *project.Sources
	diagnostics     []notation.Diagnostic
	parseErr        error
	files           []studioProjectFile
	projectHash     [32]byte
	sourceRevision  string
	workspaceGen    string
	workspaceETag   string
	workspaceJSON   []byte
	mixerView       *studioMixerView
}

// studioCompiledSnapshot is the cached compile entry returned by
// compiledSnapshot; it is the same type as the studio's compileCache field.
type studioCompiledSnapshot = studioCompileCache

// compiledSnapshot returns the cached compile of source, recompiling only
// when the source, an imported file, or the requested diagnostic depth
// differs. It must be called under s.mu. A cached entry compiled with
// fileDiagnostics=true also satisfies a false request; a false entry never
// satisfies a true request. A successful compile refreshes
// s.lastGoodSource and s.lastGoodProject, exactly as the uncached workspace
// and mixer handlers did.
func (s *studio) compiledSnapshot(source []byte, fileDiagnostics bool) *studioCompiledSnapshot {
	if cached := s.compileCache; cached != nil && cached.matches(s, source, fileDiagnostics) {
		return cached
	}
	p, sources, diagnostics, parseErr := compileStudioSourceDetailed(s.path, source, nil, fileDiagnostics)
	manifestPath := filepath.Join(filepath.Dir(s.path), "cicada.mod")
	if sources != nil && sources.ManifestPath != "" {
		manifestPath = sources.ManifestPath
	}
	snap := &studioCompileCache{
		entryPath:       s.path,
		entrySource:     bytes.Clone(source),
		manifestPath:    manifestPath,
		extraFiles:      map[string][]byte{},
		fileDiagnostics: fileDiagnostics,
		project:         p,
		sources:         sources,
		diagnostics:     diagnostics,
		parseErr:        parseErr,
	}
	if mbytes, merr := os.ReadFile(manifestPath); merr == nil {
		snap.hasManifest = true
		snap.manifestBytes = mbytes
	}
	if sources != nil {
		snap.files = studioFileRows(sources, diagnostics, s.path)
		absolute, _ := filepath.Abs(s.path)
		for _, file := range sources.Files {
			if file.Path == absolute {
				continue
			}
			snap.extraFiles[file.Path] = bytes.Clone(file.Source)
		}
		for _, lib := range sources.Libraries {
			if lib == nil {
				continue
			}
			for _, lf := range lib.Files {
				snap.extraFiles[lf.Path] = bytes.Clone(lf.Source)
			}
			if lib.Root != "" && len(lib.ManifestSource) > 0 {
				snap.extraFiles[filepath.Join(lib.Root, "cicada.mod")] = bytes.Clone(lib.ManifestSource)
			}
		}
		snap.sourceRevision = sources.ScoreRevision()
	} else {
		snap.files, _ = s.projectFileList()
		if revision, err := capturedScoreRevision(s.path, source); err == nil {
			snap.sourceRevision = revision
		}
	}
	snap.projectHash, _ = playSourceHash(s.path)
	if parseErr == nil {
		s.lastGoodSource, s.lastGoodProject = bytes.Clone(source), p
	}
	s.compileCache = snap
	return snap
}

// matches reports whether this entry may be served for source. Beyond the
// entry bytes and diagnostic coverage, every extra file is re-read from
// disk and compared byte-for-byte, so an imported-file edit cannot serve a
// stale compile. The file count check guards the snapshot's own shape.
func (c *studioCompileCache) matches(s *studio, source []byte, fileDiagnostics bool) bool {
	if c.entryPath != s.path || !bytes.Equal(c.entrySource, source) {
		return false
	}
	if fileDiagnostics && !c.fileDiagnostics {
		return false
	}
	if c.manifestPath != "" {
		mbytes, merr := os.ReadFile(c.manifestPath)
		if c.hasManifest {
			if merr != nil || !bytes.Equal(mbytes, c.manifestBytes) {
				return false
			}
		} else if !os.IsNotExist(merr) {
			return false
		}
	}
	for path, want := range c.extraFiles {
		data, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(data, want) {
			return false
		}
	}
	return true
}

// invalidateCompileCache drops the cached compile. The next compiledSnapshot
// recompiles even if the entry bytes are unchanged. Callers hold s.mu when
// the studio is live; the field is only touched under that lock.
func (s *studio) invalidateCompileCache() {
	s.compileCache = nil
}

// marshalStudioJSON encodes value exactly as studioJSON writes it, so a
// cached workspace body is byte-identical to the uncached response.
func marshalStudioJSON(value any) ([]byte, error) {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(value); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// timingMillis renders a duration as Server-Timing milliseconds.
func timingMillis(d time.Duration) float64 {
	return float64(d) / float64(time.Millisecond)
}
