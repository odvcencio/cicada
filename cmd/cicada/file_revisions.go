package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// revisionRoot is the folder a project's file revisions are named from: the
// manifest's folder, or the score's when there is none.
func revisionRoot(opts edits.Options) string {
	base := opts.Path
	if opts.ManifestPath != "" {
		base = opts.ManifestPath
	}
	root, err := filepath.Abs(filepath.Dir(base))
	if err != nil {
		return filepath.Dir(base)
	}
	return root
}

// fileRevisions lists the revision of every project-owned source file apart
// from libraries, and the manifest when the project has one, each by its
// path relative to the project folder with forward slashes, as cicada apply
// --json and Studio report them. Imported library definitions are covered
// by the project revision (see capturedScoreRevision), not listed here.
func fileRevisions(opts edits.Options) []edits.FileRevision {
	root := revisionRoot(opts)
	var revisions []edits.FileRevision
	if opts.ManifestPath != "" && opts.Manifest != nil {
		revisions = append(revisions, edits.FileRevision{Path: projectRelative(root, opts.ManifestPath), Revision: edits.Revision(opts.Manifest)})
	}
	for _, file := range opts.Sources {
		if file.Library != "" {
			continue
		}
		revisions = append(revisions, edits.FileRevision{Path: projectRelative(root, file.Path), Revision: edits.Revision(file.Source)})
	}
	return revisions
}

func projectRelative(root, path string) string {
	if relative, err := filepath.Rel(root, path); err == nil && !strings.HasPrefix(relative, "..") {
		return filepath.ToSlash(relative)
	}
	return filepath.ToSlash(path)
}

// fileRevisionError is an envelope revision that does not hold: the file
// changed since, or it is not a source of the project.
type fileRevisionError struct {
	Path      string
	Want, Got string
	Unknown   bool
}

func (e *fileRevisionError) Error() string {
	if e.Unknown {
		return fmt.Sprintf("%s is not a source file of this project", e.Path)
	}
	return fmt.Sprintf("%s changed; intents target revision %s, file is at %s", e.Path, e.Want, e.Got)
}

// projectRevisionError is a project revision that does not hold. Path names
// the first saved definition the re-read found different from the captured
// preparation ("" when the difference is only in a library manifest or the
// parsed manifest); FileWant/FileGot are that file's revisions when named.
type projectRevisionError struct {
	Path              string
	FileWant, FileGot string
	Want, Got         string // project (source) revisions
}

func (e *projectRevisionError) Error() string {
	if e.Path != "" && e.FileWant != "" {
		return fmt.Sprintf("%s changed; intents target revision %s, file is at %s (project source revision %s, now %s)", e.Path, e.FileWant, e.FileGot, e.Want, e.Got)
	}
	if e.Path != "" {
		return fmt.Sprintf("%s changed; intents target project source revision %s, project is at %s", e.Path, e.Want, e.Got)
	}
	return fmt.Sprintf("project sources changed; intents target project source revision %s, project is at %s", e.Want, e.Got)
}

// Is reports a project revision that no longer holds as
// edits.ErrProjectChanged, so callers that answer a concurrent change with a
// conflict keep recognising it while the message still names the file.
func (e *projectRevisionError) Is(target error) bool { return target == edits.ErrProjectChanged }

// capturedScoreRevision captures the project revision of the saved
// definitions as preparation reads them: the score files, the manifest and
// the imported library definitions, sample payloads excluded
// (project.Sources.ScoreRevision). source, when not nil, replaces the entry
// score's saved bytes, as editOptions reads it.
func capturedScoreRevision(path string, source []byte) (string, error) {
	var overrides map[string][]byte
	if source != nil {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}
		overrides = map[string][]byte{absolute: source}
	}
	return project.ReadScoreRevisionWithOverrides(path, overrides)
}

// checkSourceRevision compares an envelope's project revision with the
// revision captured during preparation.
func checkSourceRevision(captured, want string) error {
	if want != "" && want != captured {
		return &projectRevisionError{Want: want, Got: captured}
	}
	return nil
}

// namedProjectChange re-reads every saved definition preparation captured
// (project sources, library sources and the manifest) and names the first
// whose bytes differ.
func namedProjectChange(opts edits.Options) (path, want, got string) {
	root := revisionRoot(opts)
	type capturedFile struct {
		path   string
		source []byte
	}
	var files []capturedFile
	if opts.ManifestPath != "" && opts.Manifest != nil {
		files = append(files, capturedFile{opts.ManifestPath, opts.Manifest})
	}
	for _, file := range opts.Sources {
		files = append(files, capturedFile{file.Path, file.Source})
	}
	for _, file := range files {
		data, err := os.ReadFile(file.path)
		if err != nil || !bytes.Equal(data, file.source) {
			got := ""
			if err == nil {
				got = edits.Revision(data)
			}
			return projectRelative(root, file.path), edits.Revision(file.source), got
		}
	}
	return "", "", ""
}

// verifyProjectUnchanged is the exchange veto's project check: it re-reads
// the saved definitions immediately before the write and refuses when they
// differ from the revision captured during preparation, when they differ
// from the envelope's project revision, or when a listed per-file revision
// no longer holds. Per-file conflicts are named first; a project-only
// difference (a library manifest, say) falls back to naming it generically.
func verifyProjectUnchanged(path, captured, wantProject string, opts edits.Options, wantFiles []edits.FileRevision) error {
	fresh, err := project.ReadScoreRevision(path)
	if err != nil {
		return fmt.Errorf("%w: saved project definitions could not be re-read: %v", edits.ErrProjectChanged, err)
	}
	root := revisionRoot(opts)
	for _, revision := range wantFiles {
		filePath := filepath.FromSlash(revision.Path)
		if !filepath.IsAbs(filePath) {
			filePath = filepath.Join(root, filePath)
		}
		data, readErr := os.ReadFile(filepath.Clean(filePath))
		if readErr != nil {
			return &fileRevisionError{Path: revision.Path, Want: revision.Revision}
		}
		if got := edits.Revision(data); got != revision.Revision {
			return &fileRevisionError{Path: revision.Path, Want: revision.Revision, Got: got}
		}
	}
	if fresh == captured && (wantProject == "" || wantProject == fresh) {
		return nil
	}
	change := &projectRevisionError{Want: wantProject, Got: fresh}
	if change.Want == "" {
		change.Want = captured
	}
	if fresh != captured {
		change.Path, change.FileWant, change.FileGot = namedProjectChange(opts)
	}
	return change
}

// candidateSourceRevision is the project revision the candidate files
// would leave behind: the saved definitions with the edit's files laid
// over them, as a written apply reports it (source_revision_after).
func candidateSourceRevision(path string, result *edits.Result) (string, error) {
	overrides := map[string][]byte{}
	if result != nil && result.Source != nil {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}
		overrides[absolute] = result.Source
		for _, file := range result.Files {
			if file.After == nil {
				return "", fmt.Errorf("candidate removes %s", file.Path)
			}
			overrides[file.Path] = file.After
		}
	}
	return project.ReadScoreRevisionWithOverrides(path, overrides)
}

// revisionErrorFile writes a conflicted file's name as documents name
// paths: project-relative paths pass through, absolute ones go through
// jsonPath.
func revisionErrorFile(path string) string {
	if path == "" || !filepath.IsAbs(path) {
		return path
	}
	return jsonPath(path)
}

// checkFileRevisions compares an envelope's revisions with the bytes the
// apply read. A path is read relative to the project folder; one that is not
// a source of the project (the manifest included) is refused rather than
// read. The CLI and Studio both check through here.
func checkFileRevisions(opts edits.Options, want []edits.FileRevision) error {
	root := revisionRoot(opts)
	byPath := map[string]notation.SourceFile{}
	for _, file := range opts.Sources {
		if file.Library == "" {
			absolute, err := filepath.Abs(file.Path)
			if err == nil {
				byPath[absolute] = file
			}
		}
	}
	if opts.ManifestPath != "" && opts.Manifest != nil {
		if absolute, err := filepath.Abs(opts.ManifestPath); err == nil {
			byPath[absolute] = notation.SourceFile{Path: opts.ManifestPath, Source: opts.Manifest}
		}
	}
	for _, revision := range want {
		path := filepath.FromSlash(revision.Path)
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}
		file, ok := byPath[filepath.Clean(path)]
		if !ok {
			return &fileRevisionError{Path: revision.Path, Unknown: true}
		}
		if got := edits.Revision(file.Source); got != revision.Revision {
			return &fileRevisionError{Path: revision.Path, Want: revision.Revision, Got: got}
		}
	}
	return nil
}
