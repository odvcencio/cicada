package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/edit/editlog"
	"m31labs.dev/cicada/edit/rendercheck"
	"m31labs.dev/cicada/internal/filetarget"
	"m31labs.dev/cicada/internal/runlog"
	"m31labs.dev/cicada/internal/stagetime"
	"m31labs.dev/cicada/notation"
)

const applyUsage = "usage: cicada apply <score.cicada> (<intents.json> | --undo | --redo) [--write] [--json] [--author <name>] [--session <id>]"

func applyCommand(args []string) error {
	return applyCommandWithHooks(args, os.Stdout, nil)
}

// applyResult is what one apply run did, for the text and JSON outputs.
type applyResult struct {
	path                string
	diff                string
	revisionBefore      string
	revisionAfter       string
	sourceRevision      string
	sourceRevisionAfter string
	written, dryRun     bool
	unchanged           bool
	intents             []edits.Intent
	labels              []string
	warnings            [][]string
	files               []string
	sources             []string             // the project's source paths, which messages name as jsonPath does
	fileRevisions       []edits.FileRevision // the revision of each source file the apply read, relative to the project folder
	label               string               // undo and redo: the label of the entry that was undone or redone
}

// pathsAsJSON rewrites the project's source paths in text as jsonPath writes
// them (relative inside the working folder), the longest first.
func pathsAsJSON(text string, paths []string) string {
	sorted := append([]string(nil), paths...)
	sort.Slice(sorted, func(i, j int) bool { return len(sorted[i]) > len(sorted[j]) })
	for _, path := range sorted {
		if path != "" && filepath.IsAbs(path) {
			text = strings.ReplaceAll(text, path, jsonPath(path))
		}
	}
	return text
}

// relativeError is an apply error whose text names the project's files as
// jsonPath does; it unwraps to the error it rewrites.
type relativeError struct {
	err   error
	paths []string
}

func (e *relativeError) Error() string { return pathsAsJSON(e.err.Error(), e.paths) }
func (e *relativeError) Unwrap() error { return e.err }

// applyFailure is an apply error with the stage it happened in.
type applyFailure struct {
	stage string
	err   error
}

func (e *applyFailure) Error() string {
	var located *edits.IntentError
	if errors.As(e.err, &located) {
		return located.Location() + ": " + e.err.Error()
	}
	return e.err.Error()
}

func (e *applyFailure) Unwrap() error { return e.err }

func applyCommandWithHooks(args []string, stdout io.Writer, beforeSwap func()) error {
	var paths []string
	var write, asJSON, undo, redo bool
	var author, session string
	var usageErr error
	for i := 0; i < len(args) && usageErr == nil; i++ {
		switch args[i] {
		case "--write":
			write = true
		case "--json":
			asJSON = true
		case "--undo":
			undo = true
		case "--redo":
			redo = true
		case "--author", "--session":
			flag := args[i]
			i++
			if i == len(args) {
				usageErr = fmt.Errorf("%s needs a value", flag)
				break
			}
			if flag == "--author" {
				author = args[i]
			} else {
				session = args[i]
			}
		default:
			if strings.HasPrefix(args[i], "-") {
				usageErr = fmt.Errorf("unknown apply flag %q", args[i])
				break
			}
			paths = append(paths, args[i])
		}
	}
	if usageErr == nil && undo && redo {
		usageErr = errors.New("--undo and --redo cannot be combined")
	}
	if usageErr == nil && (undo || redo) && len(paths) != 1 {
		usageErr = fmt.Errorf("%s", applyUsage)
	} else if usageErr == nil && !undo && !redo && len(paths) != 2 {
		usageErr = fmt.Errorf("%s", applyUsage)
	}
	var result applyResult
	var err error
	runlog.Current().SetActor(author)
	runlog.Current().SetSession(session)
	if usageErr != nil {
		err = &applyFailure{stage: "usage", err: usageErr}
	} else if undo || redo {
		result, err = runUndoRedo(paths[0], redo, write, author, session, beforeSwap)
	} else {
		result, err = runApply(paths[0], paths[1], write, author, session, beforeSwap)
	}
	recordApplyResult(result, err)
	if asJSON {
		if writeErr := writeApplyJSON(stdout, result, err); writeErr != nil {
			return writeErr
		}
		return err
	}
	// The diff comes before a write, so a failed write still shows it.
	if _, writeErr := io.WriteString(stdout, result.diff); writeErr != nil {
		return writeErr
	}
	return err
}

func runApply(scorePath, intentsPath string, write bool, author, session string, beforeSwap func()) (applyResult, error) {
	result := applyResult{path: scorePath}
	fail := func(stage string, err error) (applyResult, error) {
		return result, &applyFailure{stage: stage, err: err}
	}
	data, err := os.ReadFile(intentsPath)
	if err != nil {
		return fail("read", err)
	}
	var env edits.Envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return fail("decode", err)
	}
	return runApplyEnvelope(scorePath, env, write, author, session, beforeSwap)
}

func runApplyEnvelope(scorePath string, env edits.Envelope, write bool, author, session string, beforeSwap func()) (applyResult, error) {
	result := applyResult{path: scorePath, intents: env.Intents, dryRun: env.DryRun}
	fail := func(stage string, err error) (applyResult, error) {
		return result, &applyFailure{stage: stage, err: err}
	}
	target, err := filetarget.Resolve(scorePath, filetarget.Existing)
	if err != nil {
		return fail("read", err)
	}
	path := target.Logical
	before, err := os.ReadFile(path)
	if err != nil {
		return fail("read", err)
	}
	revision := edits.Revision(before)
	result.revisionBefore = revision
	if env.Revision != "" && env.Revision != revision {
		return fail("revision_mismatch", fmt.Errorf("score changed; intents target revision %s, file is at %s", env.Revision, revision))
	}
	if author != "" {
		env.Author = author
	}
	// CICADA_ACTOR and CICADA_SESSION name the actor and the session when
	// neither a flag nor the envelope does, so the edit log and the run log
	// share them.
	if env.Author == "" {
		env.Author = os.Getenv("CICADA_ACTOR")
	}
	if env.Author == "" {
		env.Author = "cli"
	}
	if session != "" {
		env.Session = session
	}
	if env.Session == "" {
		env.Session = os.Getenv("CICADA_SESSION")
	}
	s := &studio{path: path, renderCheck: rendercheck.New(path)}
	captured, err := capturedScoreRevision(path, before)
	if err != nil {
		return fail("read", err)
	}
	result.sourceRevision = captured
	opts, err := s.editOptions(before, nil)
	if err != nil {
		return fail("read", err)
	}
	for _, file := range opts.Sources {
		result.sources = append(result.sources, file.Path)
	}
	result.fileRevisions = fileRevisions(opts)
	// The envelope's revision covers the entry; revisions covers the other
	// files the intents were computed against.
	if err := checkFileRevisions(opts, env.Revisions); err != nil {
		return fail("revision_mismatch", err)
	}
	if err := checkSourceRevision(captured, env.SourceRevision); err != nil {
		return fail("revision_mismatch", err)
	}
	endPlan := stagetime.Start("apply.plan")
	applied, err := edits.Apply(before, env, opts)
	endPlan()
	if err != nil {
		err = &relativeError{err: err, paths: result.sources}
		var located *edits.IntentError
		if errors.As(err, &located) {
			return fail("intent_refused", err)
		}
		return fail("invalid_result", err)
	}
	root, _ := filepath.Abs(filepath.Dir(path))
	result.diff = intentDiff(before, applied, filepath.Base(path), root)
	result.revisionAfter = edits.Revision(applied.Source)
	result.labels, result.warnings = applied.Labels, applied.Warnings
	for _, file := range applied.Files {
		if fileChanged(file.Before, file.After) {
			result.files = append(result.files, file.Path)
		}
	}
	result.unchanged = bytes.Equal(before, applied.Source) && len(result.files) == 0
	if candidate, err := candidateSourceRevision(path, applied); err == nil {
		result.sourceRevisionAfter = candidate
	}
	if !write || env.DryRun || result.unchanged {
		return result, nil
	}
	files, err := auxiliaryFiles(applied.Files)
	if err != nil {
		return fail("write", err)
	}
	changedFiles := files[:0]
	for _, file := range files {
		if fileChanged(file.Before, file.After) {
			changedFiles = append(changedFiles, file)
		}
	}
	if err := studioRecoveryConflict(path); err != nil {
		return fail("write", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return fail("write", err)
	}
	endWrite := stagetime.Start("apply.write")
	err = writeFixedRevisionChecked(path, before, applied.Source, info.Mode().Perm(), beforeSwap, func() error {
		defer stagetime.Start("apply.render_check")()
		if err := verifyProjectUnchanged(path, captured, env.SourceRevision, opts, env.Revisions); err != nil {
			return err
		}
		return s.verifyRenderIdentity(applied.RenderChecked, applied.RenderIdentity, applied.RenderRecheck)
	})
	endWrite()
	if err != nil {
		var fileErr *fileRevisionError
		var projectErr *projectRevisionError
		if errors.As(err, &fileErr) || errors.As(err, &projectErr) {
			return fail("revision_mismatch", err)
		}
		return fail("write", err)
	}
	if err := studioWriteAuxiliaryFiles(changedFiles); err != nil {
		rollbackErr := writeFixedRevision(path, applied.Source, before, info.Mode().Perm(), nil)
		if rollbackErr != nil {
			return fail("write", fmt.Errorf("source auxiliary write failed: %w; source rollback failed: %v", err, rollbackErr))
		}
		return fail("write", fmt.Errorf("source auxiliary write failed: %w", err))
	}
	result.written = true
	endLog := stagetime.Start("apply.log")
	now := time.Now().UTC()
	record, err := editlog.Commit(env, revision, result.revisionAfter, applied.Label, now)
	if err == nil {
		err = editlog.AppendCommit(editlog.Path(path), record)
	}
	if err == nil {
		changed := make([]editlog.ChangedFile, 0, len(changedFiles))
		for _, file := range changedFiles {
			changed = append(changed, editlog.ChangedFile{Path: file.Path, Before: file.Before, After: file.After})
		}
		err = editlog.RecordApplyFiles(path, before, applied.Source, changed, applied.Label, env.Author, env.Session, now)
	}
	endLog()
	if err != nil {
		return fail("write", fmt.Errorf("score written; edit log failed: %w", err))
	}
	return result, nil
}

func runUndoRedo(scorePath string, redo, write bool, author, session string, beforeSwap func()) (applyResult, error) {
	result := applyResult{path: scorePath}
	fail := func(stage string, err error) (applyResult, error) {
		return result, &applyFailure{stage: stage, err: err}
	}
	target, err := filetarget.Resolve(scorePath, filetarget.Existing)
	if err != nil {
		return fail("read", err)
	}
	path := target.Logical
	before, err := os.ReadFile(path)
	if err != nil {
		return fail("read", err)
	}
	result.revisionBefore = edits.Revision(before)
	// Best effort: a broken project the history can still restore keeps
	// restoring byte-exactly, so a capture failure disables the veto
	// rather than the restore. The per-file history checks still apply.
	captured, _ := capturedScoreRevision(path, before)
	result.sourceRevision = captured

	var entry editlog.HistoryEntry
	var restored []byte
	var auxiliary []editlog.RestoreFile
	if redo {
		entry, restored, auxiliary, err = editlog.PeekRedoFiles(path, before)
	} else {
		entry, restored, auxiliary, err = editlog.PeekUndoFiles(path, before)
	}
	if err != nil {
		var mismatch *editlog.HistoryMismatchError
		switch {
		case errors.Is(err, editlog.ErrNothingToUndo):
			return fail("nothing_to_undo", err)
		case errors.Is(err, editlog.ErrNothingToRedo):
			return fail("nothing_to_redo", err)
		case errors.As(err, &mismatch):
			return fail("revision_mismatch", err)
		default:
			return fail("read", err)
		}
	}
	root, _ := filepath.Abs(filepath.Dir(path))
	restoredFiles := make([]studioAuxiliaryFile, 0, len(auxiliary))
	diffFiles := make([]edits.File, 0, len(auxiliary))
	for _, file := range auxiliary {
		if !fileChanged(file.Current, file.Data) {
			continue
		}
		mode := os.FileMode(0o644)
		if info, err := os.Stat(file.Abs); err == nil {
			mode = info.Mode().Perm()
		}
		restoredFiles = append(restoredFiles, studioAuxiliaryFile{Path: file.Abs, Before: file.Current, After: file.Data, Mode: mode})
		diffFiles = append(diffFiles, edits.File{Path: file.Abs, Before: file.Current, After: file.Data})
		result.files = append(result.files, file.Abs)
	}
	result.diff = intentDiff(before, &edits.Result{Source: restored, Files: diffFiles}, filepath.Base(path), root)
	result.revisionAfter = edits.Revision(restored)
	result.unchanged = bytes.Equal(before, restored) && len(restoredFiles) == 0
	if candidate, err := candidateSourceRevision(path, &edits.Result{Source: restored, Files: diffFiles}); err == nil {
		result.sourceRevisionAfter = candidate
	}
	verb := "undo"
	if redo {
		verb = "redo"
	}
	label := verb
	if entry.Label != "" {
		label = verb + ": " + entry.Label
	}
	result.labels = []string{label}
	result.label = entry.Label
	// An entry that records every changed file restores an exact earlier
	// state, valid or not. An entry written before that recorded the entry
	// score only: if the project is valid now and restoring that one file
	// would break it, the write probably changed other files too, so refuse
	// before writing anything.
	if entry.Journal != editlog.JournalComplete {
		if err := checkPartialRestore(path, restored, verb); err != nil {
			return fail("invalid_result", err)
		}
	}
	if !write || result.unchanged {
		return result, nil
	}
	if err := studioRecoveryConflict(path); err != nil {
		return fail("write", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return fail("write", err)
	}
	var undoVeto func() error
	if captured != "" {
		undoVeto = func() error {
			return verifyProjectUnchanged(path, captured, "", edits.Options{Path: path}, nil)
		}
	}
	if err := writeFixedRevisionChecked(path, before, restored, info.Mode().Perm(), beforeSwap, undoVeto); err != nil {
		var projectErr *projectRevisionError
		if errors.As(err, &projectErr) {
			return fail("revision_mismatch", err)
		}
		return fail("write", err)
	}
	if err := restoreAuxiliaryFiles(restoredFiles); err != nil {
		rollbackErr := writeFixedRevision(path, restored, before, info.Mode().Perm(), nil)
		if rollbackErr != nil {
			return fail("write", fmt.Errorf("%s auxiliary write failed: %w; source rollback failed: %v", verb, err, rollbackErr))
		}
		return fail("write", fmt.Errorf("%s auxiliary write failed: %w", verb, err))
	}
	if redo {
		err = editlog.CommitRedo(path)
	} else {
		err = editlog.CommitUndo(path)
	}
	if err != nil {
		return fail("write", fmt.Errorf("score restored; edit history update failed: %w", err))
	}
	result.written = true
	// An undo or redo names its author and session as a written edit does:
	// the flag, then CICADA_ACTOR and CICADA_SESSION, then "cli" and none.
	if author == "" {
		author = os.Getenv("CICADA_ACTOR")
	}
	if author == "" {
		author = "cli"
	}
	if session == "" {
		session = os.Getenv("CICADA_SESSION")
	}
	env := edits.Envelope{Version: edits.EnvelopeVersion, Author: author, Session: session}
	record, err := editlog.Commit(env, result.revisionBefore, result.revisionAfter, label, time.Now().UTC())
	if err == nil {
		err = editlog.AppendCommit(editlog.Path(path), record)
	}
	if err != nil {
		return fail("write", fmt.Errorf("score restored; edit log failed: %w", err))
	}
	return result, nil
}

// checkPartialRestore refuses a restore of the entry score alone when the
// project compiles now and would not compile after it.
func checkPartialRestore(path string, restored []byte, verb string) error {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	after, err := inspectScoreWith(path, map[string][]byte{absolute: restored})
	if err != nil {
		// Refuse only when the project loads now; a project that is already
		// broken stays restorable.
		if now, nowErr := inspectScoreWith(path, nil); nowErr == nil && !hasErrorDiagnostic(now.diagnostics) {
			return fmt.Errorf("%s would not compile, so nothing was written: %w", verb, err)
		}
		return nil
	}
	var broken *scoreDiagnosticError
	for _, d := range after.diagnostics {
		if d.Severity == "error" {
			broken = &scoreDiagnosticError{d}
			break
		}
	}
	if broken == nil {
		return nil
	}
	now, err := inspectScoreWith(path, nil)
	if err != nil {
		return nil
	}
	for _, d := range now.diagnostics {
		if d.Severity == "error" {
			return nil
		}
	}
	return fmt.Errorf("%s would leave the project invalid, so nothing was written: this history entry was written before undo recorded every file, and the edit probably changed other source files too: %w", verb, broken)
}

func hasErrorDiagnostic(ds []notation.Diagnostic) bool {
	for _, d := range ds {
		if d.Severity == "error" {
			return true
		}
	}
	return false
}

// restoreAuxiliaryFiles writes every file, or none: a failure puts back the
// ones already written. A file whose After is nil did not exist on the
// restored side and is removed.
func restoreAuxiliaryFiles(files []studioAuxiliaryFile) error {
	var written, removed []studioAuxiliaryFile
	var present []studioAuxiliaryFile
	for _, file := range files {
		if file.After == nil {
			removed = append(removed, file)
		} else {
			present = append(present, file)
		}
	}
	if err := studioWriteAuxiliaryFiles(present); err != nil {
		return err
	}
	written = present
	for i, file := range removed {
		current, err := os.ReadFile(file.Path)
		if err == nil && !bytes.Equal(current, file.Before) {
			err = fmt.Errorf("%s changed during undo", filepath.Base(file.Path))
		}
		if err == nil {
			err = os.Remove(file.Path)
		}
		if err != nil {
			for _, done := range removed[:i] {
				_ = os.WriteFile(done.Path, done.Before, done.Mode)
			}
			for _, done := range written {
				done.Before, done.After = done.After, done.Before
				if done.After == nil {
					_ = os.Remove(done.Path)
				} else {
					_ = studioWriteAuxiliaryFile(done)
				}
			}
			return fmt.Errorf("%s: %w", jsonPath(file.Path), err)
		}
	}
	return nil
}

func fileChanged(before, after []byte) bool {
	return !bytes.Equal(before, after) || (before == nil) != (after == nil)
}

// applySchema names the format of cicada apply --json.
const applySchema = "cicada.apply.v1"

type applyDocument struct {
	Schema              string               `json:"schema"`
	Score               string               `json:"score,omitempty"`
	OK                  bool                 `json:"ok"`
	Written             bool                 `json:"written"`
	DryRun              bool                 `json:"dry_run"`
	Changed             bool                 `json:"changed"`
	RevisionBefore      string               `json:"revision_before,omitempty"`
	RevisionAfter       string               `json:"revision_after,omitempty"`
	SourceRevision      string               `json:"source_revision,omitempty"`
	SourceRevisionAfter string               `json:"source_revision_after,omitempty"`
	Label               string               `json:"label,omitempty"`
	Intents             []applyIntentJSON    `json:"intents"`
	Files               []string             `json:"files,omitempty"`
	FileRevisions       []edits.FileRevision `json:"file_revisions,omitempty"`
	Diff                string               `json:"diff"`
	Error               *applyErrorJSON      `json:"error,omitempty"`
}

// applyIntentJSON is one intent of the batch and what it did, in the words of
// the edit history.
type applyIntentJSON struct {
	Index    int      `json:"index"`
	Kind     string   `json:"kind"`
	Label    string   `json:"label,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

// applyErrorJSON says why an apply failed. Code is one of applyErrorCodes.
// Index, kind and field name the intent at fault when the error is about
// one; reason names why an intent was refused when it says (with uses, the
// references that block it, file, the other source file the edit would have
// to change, and range, the bounds a value broke); diagnostic and note carry
// a note refusal of editnotes as data. For an edited score that does not
// compile because of one of its diagnostics, diagnostic is that diagnostic's
// code, and expected and found are its values when it has them.
type applyErrorJSON struct {
	Code       string            `json:"code"`
	Message    string            `json:"message"`
	Index      *int              `json:"index,omitempty"`
	Kind       string            `json:"kind,omitempty"`
	Field      string            `json:"field,omitempty"`
	Diagnostic string            `json:"diagnostic,omitempty"`
	Expected   string            `json:"expected,omitempty"`
	Found      string            `json:"found,omitempty"`
	Reason     string            `json:"reason,omitempty"`
	Note       map[string]any    `json:"note,omitempty"`
	Uses       []string          `json:"uses,omitempty"`
	File       string            `json:"file,omitempty"`
	Range      *edits.ValueRange `json:"range,omitempty"`
}

// applyErrorCodes are the codes of apply --json errors; docs/manual/agents.md
// lists them.
var applyErrorCodes = []string{"usage", "read", "decode", "revision_mismatch", "intent_refused", "invalid_result", "nothing_to_undo", "nothing_to_redo", "write"}

func applyResultDocument(result applyResult, err error) applyDocument {
	document := applyDocument{Schema: applySchema, Score: jsonPath(result.path), OK: err == nil, Written: result.written, DryRun: result.dryRun, Changed: result.revisionAfter != "" && !result.unchanged, RevisionBefore: result.revisionBefore, RevisionAfter: result.revisionAfter, SourceRevision: result.sourceRevision, SourceRevisionAfter: result.sourceRevisionAfter, Label: result.label, Intents: []applyIntentJSON{}, Files: result.files, FileRevisions: result.fileRevisions, Diff: result.diff}
	for i, intent := range result.intents {
		entry := applyIntentJSON{Index: i, Kind: intent.Kind()}
		if i < len(result.labels) {
			entry.Label = result.labels[i]
		}
		if i < len(result.warnings) {
			entry.Warnings = result.warnings[i]
		}
		document.Intents = append(document.Intents, entry)
	}
	for i := range document.Files {
		document.Files[i] = jsonPath(document.Files[i])
	}
	if err != nil {
		failure := &applyErrorJSON{Code: "intent_refused", Message: err.Error()}
		var stage *applyFailure
		if errors.As(err, &stage) {
			failure.Code = stage.stage
		}
		var located *edits.IntentError
		if errors.As(err, &located) {
			index := located.Index
			failure.Index, failure.Kind, failure.Field = &index, located.Kind, located.Field
			failure.Message = pathsAsJSON(located.Err.Error(), result.sources)
		}
		var compiled *scoreDiagnosticError
		if errors.As(err, &compiled) {
			failure.Diagnostic, failure.Expected, failure.Found = compiled.diagnostic.Code, compiled.diagnostic.Expected, compiled.diagnostic.Found
		}
		var fileErr *fileRevisionError
		var projectErr *projectRevisionError
		switch {
		case errors.As(err, &fileErr) && !fileErr.Unknown:
			failure.File, failure.Expected, failure.Found = revisionErrorFile(fileErr.Path), fileErr.Want, fileErr.Got
		case errors.As(err, &projectErr):
			failure.File, failure.Expected, failure.Found = revisionErrorFile(projectErr.Path), projectErr.FileWant, projectErr.FileGot
			if failure.Expected == "" {
				failure.Expected, failure.Found = projectErr.Want, projectErr.Got
			}
		}
		var refusal *edits.NoteError
		if errors.As(err, &refusal) {
			failure.Diagnostic, failure.Reason, failure.Note = "CICADA-NOTES", refusal.Code, refusal.Note()
		}
		var reason *edits.ReasonError
		if errors.As(err, &reason) {
			failure.Reason, failure.Range = reason.Reason, reason.Range
			for _, use := range reason.Uses {
				failure.Uses = append(failure.Uses, pathsAsJSON(use, result.sources))
			}
			if reason.File != "" {
				failure.File = jsonPath(reason.File)
			}
		}
		document.Error = failure
	}
	return document
}

func writeApplyJSON(w io.Writer, result applyResult, err error) error {
	document := applyResultDocument(result, err)
	data, marshalErr := marshalAgentJSON(document)
	if marshalErr != nil {
		return marshalErr
	}
	_, writeErr := fmt.Fprintln(w, string(data))
	return writeErr
}
