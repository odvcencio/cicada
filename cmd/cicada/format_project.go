package main

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"m31labs.dev/cicada/edition"
	"m31labs.dev/cicada/internal/filetarget"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

type projectFormatEdit struct {
	path      string
	before    []byte
	formatted []byte
}

// formatProjectCommand formats the nearest Cicada project, or the current
// directory when no manifest exists. It prepares every score before writing
// any, so a malformed score cannot leave a partly formatted project.
func formatProjectCommand(check bool, stdout, stderr io.Writer) error {
	root, err := projectRoot()
	if err != nil {
		return err
	}
	return formatProject(root, check, stdout, stderr)
}

func projectRoot() (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	target, err := filetarget.Resolve(cwd, filetarget.Existing)
	if err != nil {
		return "", err
	}
	cwd = target.Logical
	_, manifest, err := scoreEdition(filepath.Join(cwd, "main.cicada"))
	if err != nil {
		return "", err
	}
	if manifest != "" {
		return filepath.Dir(manifest), nil
	}
	return cwd, nil
}

func formatProject(root string, check bool, stdout, stderr io.Writer) error {
	edits, err := collectProjectFormatEdits(root)
	if err != nil {
		return err
	}
	if len(edits) > 0 {
		overrides := make(map[string][]byte, len(edits))
		for _, edit := range edits {
			overrides[edit.path] = edit.formatted
		}
		if err := checkFormattedEquivalent(projectFormatEntry(root), overrides); err != nil {
			return err
		}
	}
	if check {
		for _, edit := range edits {
			fmt.Fprintf(stderr, "--- %s\n+++ %s (formatted)\n%s", edit.path, edit.path, simpleDiff(edit.before, edit.formatted))
		}
		if len(edits) != 0 {
			return fmt.Errorf("%d score(s) need formatting", len(edits))
		}
		return nil
	}
	for _, edit := range edits {
		if err := writeProjectFormatEdit(edit); err != nil {
			return fmt.Errorf("%s: %w", edit.path, err)
		}
		fmt.Fprintln(stdout, edit.path)
	}
	return nil
}

func collectProjectFormatEdits(root string) ([]projectFormatEdit, error) {
	paths, err := projectScorePaths(root)
	if err != nil {
		return nil, err
	}
	var edits []projectFormatEdit
	for _, path := range paths {
		path, err := projectFormatRecoveryPath(path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		document, err := notation.ParseDocument(source)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		formatted, err := notation.Format(document)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if !bytes.Equal(source, formatted) {
			edits = append(edits, projectFormatEdit{path: path, before: source, formatted: formatted})
		}
	}
	return edits, nil
}

func projectScorePaths(root string) ([]string, error) {
	data, err := os.ReadFile(filepath.Join(root, "cicada.mod"))
	if err == nil {
		manifest, err := edition.ParseProjectManifest(data)
		if err != nil {
			return nil, err
		}
		if manifest.ExplicitSources() {
			sources, err := project.ReadSources(filepath.Join(root, filepath.FromSlash(manifest.Entry)), nil)
			if err != nil {
				return nil, err
			}
			var paths []string
			for _, file := range sources.Files {
				if file.Library == "" {
					paths = append(paths, file.Path)
				}
			}
			return paths, nil
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}

	var paths []string
	directory, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer directory.Close()
	err = fs.WalkDir(directory.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		path := filepath.Join(root, name)
		if entry.IsDir() {
			if path == root {
				return nil
			}
			if entry.Name() == "lib" {
				return filepath.SkipDir
			}
			if entry.Name() == ".git" {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(path, "cicada.mod")); err == nil {
				return filepath.SkipDir
			} else if !os.IsNotExist(err) {
				return err
			}
			return nil
		}
		if filepath.Ext(path) != ".cicada" || !entry.Type().IsRegular() {
			return nil
		}
		paths = append(paths, path)
		return nil
	})
	return paths, err
}

// Use the same revision check and recovery files as Studio. A formatter must
// not replace changes saved after collection, including writes to open handles.
func writeProjectFormatEdit(edit projectFormatEdit) error {
	path, err := projectFormatRecoveryPath(edit.path)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	saved, _, err := studioWriteIfRevision(path, edit.formatted, info.Mode().Perm(), studioRevision(edit.before), nil)
	if err != nil {
		return err
	}
	if !saved {
		return fmt.Errorf("format refused: score changed on disk")
	}
	return nil
}

// Check recovery files even when the current source needs no format change.
// A late write through a displaced handle can arrive after a prior run exits.
func projectFormatRecoveryPath(path string) (string, error) {
	target, err := filetarget.Resolve(path, filetarget.Existing)
	if err != nil {
		return "", err
	}
	if err := studioRecoveryConflict(target.Logical); err != nil {
		return "", err
	}
	return target.Logical, nil
}

// projectFormatEntry returns the score that loads the whole project rooted
// at root, for the semantic equivalence check in checkFormattedEquivalent.
func projectFormatEntry(root string) string {
	if data, err := os.ReadFile(filepath.Join(root, "cicada.mod")); err == nil {
		if manifest, err := edition.ParseProjectManifest(data); err == nil {
			if paths := manifest.SourcePaths(); len(paths) > 0 {
				return filepath.Join(root, filepath.FromSlash(paths[0]))
			}
		}
	}
	return filepath.Join(root, "main.cicada")
}

// checkFormattedEquivalent reparses the formatted candidates in their
// complete project context and refuses them when they do not mean the same
// as the project on disk. When the project does not load cleanly (or has no
// canonical form), no complete context is available and the check is
// skipped: notation.Format has already reparsed the formatted syntax, and a
// formatter must still be able to format a work-in-progress score.
func checkFormattedEquivalent(entry string, overrides map[string][]byte) error {
	if entry == "" {
		return nil
	}
	normalized := make(map[string][]byte, len(overrides)*2)
	for path, data := range overrides {
		normalized[path] = data
		if absolute, err := filepath.Abs(path); err == nil {
			normalized[absolute] = data
		}
	}
	before, ok := loadCanonicalProject(entry, nil)
	if !ok {
		return nil
	}
	after, ok := loadCanonicalProject(entry, normalized)
	if !ok {
		return fmt.Errorf("format refused: formatted score does not load as the same project")
	}
	if !project.SemanticEqual(before, after) {
		return fmt.Errorf("format refused: formatted score is not semantically equivalent to the original")
	}
	return nil
}

func loadCanonicalProject(entry string, overrides map[string][]byte) (*project.Project, bool) {
	score, diagnostics, err := project.LoadScore(entry, overrides)
	if err != nil || score == nil || hasDiagnosticErrors(diagnostics) {
		return nil, false
	}
	compiled, more := project.FromScore(score)
	if compiled == nil || hasDiagnosticErrors(more) {
		return nil, false
	}
	if _, err := project.CanonicalJSON(compiled); err != nil {
		return nil, false
	}
	return compiled, true
}
