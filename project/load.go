package project

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/cicada/edition"
	"m31labs.dev/cicada/notation"
)

// SourceError reports manifest and source loading failures with a stable code
// and source location. Unwrap retains the underlying filesystem error.
type SourceError struct {
	Diagnostic notation.Diagnostic
	Cause      error
}

func (e *SourceError) Error() string {
	return e.Diagnostic.Error()
}
func (e *SourceError) Unwrap() error { return e.Cause }

// Sources holds exact file bytes in load order, including editor overrides.
type Sources struct {
	Root         string
	ManifestPath string
	Manifest     edition.Manifest
	Files        []notation.SourceFile
	Libraries    map[string]*Library
	LibraryOrder []string
	Imports      []notation.Import
	Bindings     map[string]map[string]string
	librarySum   []byte
	revisionOnly bool
	files        ProjectFiles // where the sources were read; nil is OSFiles
}

// VerifiesAssets reports whether Parse checks the score's audio files against
// their declarations (VerifyAssets). It is false for a project read from
// memory (MemoryFiles), which holds no audio: such a score trusts the hash,
// frames, rate and channels it declares, and the host verifies them when it
// commits. A caller shows that, for example "audio verified at commit".
func (s *Sources) VerifiesAssets() bool {
	verifier, ok := s.reader().(AssetVerifier)
	return !ok || verifier.VerifiesAssets()
}

func describeFiles(files ProjectFiles) string {
	if _, ok := files.(MemoryFiles); ok {
		return "memory"
	}
	return "this source"
}

// reader is where the project's other files are read from.
func (s *Sources) reader() ProjectFiles {
	if s.files == nil {
		return OSFiles{}
	}
	return s.files
}

// ReadSources loads the closest explicit manifest, or the requested loose or
// legacy single-file score. Overrides are indexed by absolute file path and
// can include cicada.mod and cicada.sum for validation before an editor
// commits manifest changes or new pins.
func ReadSources(path string, overrides map[string][]byte) (*Sources, error) {
	return ReadSourcesIn(OSFiles{}, path, overrides)
}

// ReadSourcesIn is ReadSources with every project file read from files, such
// as MemoryFiles for a project held in memory. Overrides follow the same rule
// as on disk: they replace a file that files holds and cannot add one.
func ReadSourcesIn(files ProjectFiles, path string, overrides map[string][]byte) (*Sources, error) {
	return readSourcesMode(files, path, overrides, nil, false)
}

// Resolution pins which manifest governs a score, so a caller that has already
// resolved the project (and captured its sources) is not affected by manifests
// that appear or disappear on disk afterwards. ManifestPath is "" for a score
// with no manifest.
type Resolution struct{ ManifestPath string }

// ReadSourcesPinned is ReadSources without manifest discovery: the project is
// the one in resolution.
func ReadSourcesPinned(path string, overrides map[string][]byte, resolution Resolution) (*Sources, error) {
	return readSources(path, overrides, &resolution)
}

// LoadScorePinned is LoadScore with a pinned manifest resolution.
func LoadScorePinned(path string, overrides map[string][]byte, resolution Resolution) (*notation.Score, []notation.Diagnostic, error) {
	sources, err := readSources(path, overrides, &resolution)
	if err != nil {
		return nil, nil, err
	}
	score, diagnostics := sources.Parse()
	return score, diagnostics, nil
}

func readSources(path string, overrides map[string][]byte, pin *Resolution) (*Sources, error) {
	return readSourcesMode(OSFiles{}, path, overrides, pin, false)
}

func readSourcesMode(files ProjectFiles, path string, overrides map[string][]byte, pin *Resolution, revisionOnly bool) (*Sources, error) {
	switch files.(type) {
	case OSFiles, *OSFiles:
	default:
		// Only the disk has a working folder to resolve a relative path in.
		if !filepath.IsAbs(path) {
			return nil, sourceError(path, 1, 1, "CICADA-SOURCE-PATH", "a score read from "+describeFiles(files)+" is named by an absolute path", nil)
		}
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	var manifestPath string
	if pin != nil {
		manifestPath = pin.ManifestPath
	} else {
		_, manifestPath, err = edition.ScoreEditionWith(files.ReadFile, absolute)
		if err != nil {
			var manifestError *edition.ManifestError
			if errors.As(err, &manifestError) {
				return nil, sourceError(manifestPath, manifestError.Line, manifestError.Column, manifestError.Code, manifestError.Message, err)
			}
			return nil, err
		}
	}
	set := &Sources{Root: filepath.Dir(absolute), ManifestPath: manifestPath, revisionOnly: revisionOnly, files: files}
	paths := []string{absolute}
	if manifestPath != "" {
		set.Root = filepath.Dir(manifestPath)
		data, ok := overrides[manifestPath]
		if !ok {
			data, err = files.ReadFile(manifestPath)
			if err != nil {
				return nil, err
			}
		}
		set.Manifest, err = edition.ParseProjectManifest(data)
		if err != nil {
			return nil, err
		}
		if set.Manifest.Library != "" {
			// A vendored library source belongs to the containing score for
			// tooling. Load that score only if it actually imports this file.
			dir := filepath.Dir(set.Root)
			for {
				data, readErr := files.ReadFile(filepath.Join(dir, "cicada.mod"))
				if readErr == nil {
					parent, parseErr := edition.ParseProjectManifest(data)
					if parseErr != nil {
						return nil, parseErr
					}
					if parent.Project != "" && parent.Entry != "" {
						containing, loadErr := readSourcesMode(files, filepath.Join(dir, filepath.FromSlash(parent.Entry)), overrides, nil, revisionOnly)
						if loadErr != nil {
							return nil, loadErr
						}
						for _, file := range containing.Files {
							if file.Path == absolute {
								return containing, nil
							}
						}
						return nil, sourceError(path, 1, 1, "CICADA-SOURCE-PATH", "library source is not imported by the project", nil)
					}
				}
				next := filepath.Dir(dir)
				if next == dir {
					break
				}
				dir = next
			}
		}
		if set.Manifest.ExplicitSources() {
			paths = nil
			listed := false
			for _, name := range set.Manifest.SourcePaths() {
				full := filepath.Join(set.Root, filepath.FromSlash(name))
				paths = append(paths, full)
				listed = listed || full == absolute
			}
			if !listed {
				return nil, sourceError(path, 1, 1, "CICADA-SOURCE-PATH", "score is not listed in cicada.mod", nil)
			}
		}
	}
	if !set.Manifest.ExplicitSources() {
		set.librarySum = overrides[filepath.Join(set.Root, "cicada.sum")]
		data, ok := overrides[absolute]
		if !ok {
			data, err = files.ReadFile(absolute)
			if err != nil {
				return nil, sourceError(path, 1, 1, "CICADA-SOURCE-MISSING", "cannot read score: "+err.Error(), err)
			}
		}
		set.Files = []notation.SourceFile{{Path: path, Source: data}}
		if err := set.readLibraries(overrides); err != nil {
			return nil, err
		}
		return set, nil
	}
	root, err := files.OpenRoot(set.Root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	for _, full := range paths {
		name, err := filepath.Rel(set.Root, full)
		if err != nil {
			return nil, err
		}
		// Resolve through os.Root even for open editor buffers. An override must
		// not turn an escaping symlink into a valid project source.
		data, readErr := root.ReadFile(name)
		if readErr != nil {
			code := "CICADA-SOURCE-MISSING"
			if !errors.Is(readErr, os.ErrNotExist) && !errors.Is(readErr, os.ErrPermission) {
				code = "CICADA-SOURCE-PATH"
			}
			where, line := full, 1
			if set.Manifest.ExplicitSources() {
				where, line = manifestPath, set.Manifest.Lines[filepath.ToSlash(name)]
			}
			return nil, sourceError(where, line, 1, code, fmt.Sprintf("cannot load source %q: %v", filepath.ToSlash(name), readErr), readErr)
		}
		if replacement, ok := overrides[full]; ok {
			data = replacement
		}
		set.Files = append(set.Files, notation.SourceFile{Path: full, Source: data})
	}
	set.librarySum = overrides[filepath.Join(set.Root, "cicada.sum")]
	if err := set.readLibraries(overrides); err != nil {
		return nil, err
	}
	return set, nil
}

func sourceError(file string, line, col int, code, message string, cause error) *SourceError {
	return &SourceError{Diagnostic: notation.Diagnostic{Code: code, Severity: "error", Message: message, Position: notation.Position{File: file, Line: line, Column: col}}, Cause: cause}
}

// Parse resolves all project declarations before validating references and
// assets. A manifest without entry/source keeps the legacy parsing behavior.
func (s *Sources) Parse() (*notation.Score, []notation.Diagnostic) {
	parsed := s.parseDetailed()
	return parsed.Score, parsed.Diagnostics
}

// parseDetailed is Parse, also returning what the parse saw
// (notation.Parsed): Parse's diagnostics are parsed.Diagnostics.
func (s *Sources) parseDetailed() notation.Parsed {
	return s.parseWithPins(context.Background(), nil)
}

// ParseForPreview checks an interactive read against the session's verified
// audio pins. The regular Parse and edit paths always check complete files.
func (s *Sources) ParseForPreview(ctx context.Context, pins *audioasset.PreviewPins) (*notation.Score, []notation.Diagnostic) {
	parsed := s.parseWithPins(ctx, pins)
	return parsed.Score, parsed.Diagnostics
}

func (s *Sources) parseWithPins(ctx context.Context, pins *audioasset.PreviewPins) notation.Parsed {
	return s.checkNotation(ctx, s.lowerNotation(), pins)
}

// Only notation depends exclusively on the source inputs. Libraries and
// recordings can change while a score stays byte for byte identical.
func (s *Sources) lowerNotation() notation.Parsed {
	if s.ManifestPath == "" && len(s.Libraries) == 0 {
		return notation.ParseSourceDetailed(s.Files[0])
	}
	return notation.ParseFilesDetailed(s.Files, s.sourceEdition())
}

func (s *Sources) checkNotation(ctx context.Context, parsed notation.Parsed, pins *audioasset.PreviewPins) notation.Parsed {
	// Keep external diagnostics out of the reusable syntax result.
	score, diagnostics := parsed.Score, clip(parsed.Diagnostics)
	diagnostics = append(diagnostics, s.verifyLibraries()...)
	if s.VerifiesAssets() {
		diagnostics = append(diagnostics, verifyAssets(ctx, score, s.Root, pins)...)
	}
	if score != nil && s.Root != "" {
		for i := range score.Assets {
			if score.Assets[i].Root == "" {
				score.Assets[i].Root = s.Root
			}
		}
	}
	// notation.Validate does not read an asset's Root, so parsed.Validation
	// still equals Validate(score).
	parsed.Diagnostics = diagnostics
	return parsed
}

// LoadScore is shared by commands and editors. Compilation remains a separate
// stage so tools can inspect the positioned source model.
func LoadScore(path string, overrides map[string][]byte) (*notation.Score, []notation.Diagnostic, error) {
	score, diagnostics, _, err := LoadScoreIn(OSFiles{}, path, overrides)
	return score, diagnostics, err
}

// LoadScoreIn is LoadScore with every project file read from files.
//
// assetsVerified says whether the diagnostics include the check of the score's
// audio files against their declarations (VerifyAssets). It is false for files
// held in memory, which hold no audio: the score's asset declarations are then
// trusted, and a host verifies them when it commits. A caller that shows the
// result says so, for example "audio verified at commit"; one that does not
// care discards it with _, which a review can see.
func LoadScoreIn(files ProjectFiles, path string, overrides map[string][]byte) (score *notation.Score, diagnostics []notation.Diagnostic, assetsVerified bool, err error) {
	sources, err := ReadSourcesIn(files, path, overrides)
	if err != nil {
		return nil, nil, false, err
	}
	score, diagnostics = sources.Parse()
	return score, diagnostics, sources.VerifiesAssets(), nil
}

func (s *Sources) sourceEdition() int {
	if s.Manifest.Edition != 0 {
		return s.Manifest.Edition
	}
	return notation.SourceEdition(s.Files[0])
}
