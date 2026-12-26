package main

import (
	"bytes"
	"encoding/json"
	"io"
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
	splitReview     *studioSplitReview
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
	p, sources, diagnostics, parseErr := s.workspaceCompile(source, fileDiagnostics)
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
	// A failed source read may be missing a dependency from extraFiles. A
	// restored include must be noticed even when the entry did not change.
	if c.sources == nil || c.entryPath != s.path || !bytes.Equal(c.entrySource, source) {
		return false
	}
	if fileDiagnostics && !c.fileDiagnostics {
		return false
	}
	if c.manifestPath != "" {
		matches, err := fileBytesEqual(c.manifestPath, c.manifestBytes)
		if c.hasManifest {
			if err != nil || !matches {
				return false
			}
		} else if !os.IsNotExist(err) {
			return false
		}
	}
	for path, want := range c.extraFiles {
		matches, err := fileBytesEqual(path, want)
		if err != nil || !matches {
			return false
		}
	}
	return true
}

// stateRevision validates the score without changing the playing revision.
// A warm, source-only workspace can answer a poll after checking every file.
// Other projects still resolve library pins and validate media on each poll.
// The caller holds s.mu.
func (s *studio) stateRevision(source []byte) (string, error) {
	if c := s.compileCache; c != nil && c.parseErr == nil && c.project != nil &&
		len(c.project.Assets) == 0 && len(c.project.Samplers) == 0 &&
		c.sources != nil && len(c.sources.Libraries) == 0 && c.matches(s, source, false) {
		return c.sourceRevision, nil
	}
	_, sources, err := compileStudioSourceSnapshot(s.path, source, nil)
	if sources != nil {
		return sources.ScoreRevision(), err
	}
	// Invalid media can fail full resolution even when the text is readable.
	revision, _ := capturedScoreRevision(s.path, source)
	return revision, err
}

// fileBytesEqual checks a disk file against its captured bytes without
// allocating a second buffer proportional to the file size. It still checks
// every byte and propagates open/read errors to the cache validator.
func fileBytesEqual(path string, want []byte) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()

	// Calling File.Read directly keeps this buffer on the stack, even on
	// the hot path that checks a small manifest on every poll.
	var buf [32 * 1024]byte
	for {
		n, err := f.Read(buf[:])
		if err != nil && err != io.EOF {
			return false, err
		}
		if n > len(want) || !bytes.Equal(buf[:n], want[:n]) {
			return false, nil
		}
		want = want[n:]
		if err == io.EOF {
			return len(want) == 0, nil
		}
		if n == 0 {
			return false, io.ErrNoProgress
		}
	}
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
