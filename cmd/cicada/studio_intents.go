package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/edition"
	"m31labs.dev/cicada/migration"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// studioCompile is the compile step shared by the edit service and the commit
// tail: it compiles a state's bytes (once; the state remembers the result).
// Tests wrap it to count compiles or to act during one.
var studioCompile = func(state *project.State) (*project.Project, error) {
	p, _, _, err := studioDetailed(state, false)
	return p, err
}

// studioCompiler compiles a candidate for the edit service with the same
// checks Studio applies before it writes a score. It is an edits.StateCompiler:
// each set of bytes is compiled once, through a project.State. It keeps its
// latest successful compile so the commit tail can reuse it instead of
// compiling the same bytes again.
type studioCompiler struct {
	// validationFiles supplies host-prepared pins during candidate validation.
	// They are still committed only when finish adds them to the result. A
	// compiler with validation files keeps no states (State returns nil),
	// because its compiles see files the project's parse does not.
	validationFiles map[string][]byte
	path            string
	source          []byte
	files           map[string][]byte
	project         *project.Project
	state           *project.State
	review          *project.NotationSnapshot
}

func (c *studioCompiler) Compile(source []byte, files map[string][]byte) (*edits.Plan, error) {
	overrides := make(map[string][]byte, len(files)+len(c.validationFiles))
	for path, data := range c.validationFiles {
		overrides[path] = data
	}
	for path, data := range files {
		overrides[path] = data
	}
	return studioState{State: newStudioState(c.path, source, overrides), compiler: c}.Plan()
}

// State is the compiled state of source with files staged (edits.StateCompiler).
func (c *studioCompiler) State(source []byte, files map[string][]byte) (edits.State, error) {
	if len(c.validationFiles) > 0 {
		return nil, nil
	}
	return studioState{State: newStudioState(c.path, source, files), compiler: c}, nil
}

// compiled returns the project from the latest compile when it was made from
// exactly this source and these auxiliary files, and nil otherwise.
func (c *studioCompiler) compiled(source []byte, files []edits.File) *project.Project {
	p, _ := c.compiledState(source, files)
	return p
}

// compiledState is compiled, with the state the project came from.
func (c *studioCompiler) compiledState(source []byte, files []edits.File) (*project.Project, *project.State) {
	if c.project == nil || !bytes.Equal(c.source, source) || len(c.files) != len(files) {
		return nil, nil
	}
	for _, file := range files {
		if data, ok := c.files[file.Path]; !ok || !bytes.Equal(data, file.After) {
			return nil, nil
		}
	}
	// A matching score cannot prove that samples or pack manifests
	// still match. Only the notation can be shared with a fresh compile.
	if len(c.project.Assets) != 0 || len(c.project.Samplers) != 0 {
		return nil, c.state
	}
	return c.project, c.state
}

// studioState is a project.State whose plan is compiled through studioCompile,
// so the seam sees every compile the edit service asks for; it records each
// successful compile in its compiler for the commit tail.
type studioState struct {
	*project.State
	compiler *studioCompiler
}

func (s studioState) Plan() (*edits.Plan, error) {
	p, err := studioCompile(s.State)
	if err != nil {
		return nil, err
	}
	plan, err := s.State.Plan()
	if err != nil {
		return nil, err
	}
	if c := s.compiler; c != nil {
		c.source, c.files, c.project, c.state = s.Source(), s.Files(), p, s.State
	}
	return plan, nil
}

func (s studioState) With(files map[string][]byte) (edits.State, error) {
	next, err := s.State.With(files)
	if err != nil {
		return nil, err
	}
	state := next.(*project.State)
	if s.compiler != nil {
		state.ReuseNotation(s.compiler.review)
	}
	return studioState{State: state, compiler: s.compiler}, nil
}

func (s studioState) Rollback() (edits.State, error) {
	previous, err := s.State.Rollback()
	if err != nil {
		return nil, err
	}
	return studioState{State: previous.(*project.State), compiler: s.compiler}, nil
}

// keptState returns the compiled state of source as the edit service has just
// read the project (sources, read with source over the entry and nothing
// else): the kept state when it holds exactly these bytes and its compile read
// nothing besides them, else a new state on sources, which the studio keeps
// from now on. The caller holds s.mu.
func (s *studio) keptState(source []byte, sources *project.Sources) *project.State {
	if kept := s.kept; kept != nil && len(kept.Files()) == 0 && bytes.Equal(kept.Source(), source) && kept.SameSources(sources) && kept.SelfContained() {
		return kept
	}
	next := project.NewStateFromSources(s.path, source, sources, studioStateOptions)
	if next != nil {
		next.ReuseNotation(s.kept.Notation())
	}
	s.kept = next
	return s.kept
}

// keptEditOptions is editOptions for a route that holds s.mu and edits the
// saved score: its Base is the kept compiled state of source (keptState), so
// an edit does not parse or compile the unchanged score again.
func (s *studio) keptEditOptions(source []byte) (edits.Options, error) {
	opts, sources, err := s.editOptionsWithSources(source, nil)
	if err != nil {
		return opts, err
	}
	if kept := s.keptState(source, sources); kept != nil {
		compiler := opts.Compiler.(*studioCompiler)
		if snap := s.compileCache; snap != nil && snap.splitReview != nil {
			compiler.review = snap.splitReview.notation
		}
		opts.Base = studioState{State: kept, compiler: compiler}
	}
	return opts, nil
}

// keep records the state of a score the studio has just written or found
// unchanged, as the next edit's base. The caller holds s.mu.
func (s *studio) keep(state *project.State) {
	if state != nil {
		s.kept = state.Kept()
	}
}

// upgradeEdition is the Options.UpgradeEdition hook: the edition-1 to 2
// rewrite Studio's mixer route performs (migration.FixSource, notation.Format,
// then a header or a manifest change), returning the manifest change as a file.
func (s *studio) upgradeEdition(manifestPath string) func([]byte, map[string][]byte) ([]byte, []edits.File, error) {
	return func(source []byte, staged map[string][]byte) ([]byte, []edits.File, error) {
		fixed, _, err := migration.FixSource(bytes.Clone(source))
		if err != nil {
			return nil, nil, err
		}
		document, err := notation.ParseDocument(fixed)
		if err != nil {
			return nil, nil, err
		}
		working, err := notation.Format(document)
		if err != nil {
			return nil, nil, err
		}
		if manifestPath == "" {
			if !bytes.HasPrefix(working, []byte("cicada 2\n")) {
				working = append([]byte("cicada 2\n\n"), working...)
			}
			return working, nil, nil
		}
		before, ok := staged[manifestPath]
		if !ok {
			before, err = os.ReadFile(manifestPath)
			if err != nil {
				return nil, nil, err
			}
		}
		after, changed, err := edition.UpgradeManifestEdition(before)
		if err != nil {
			return nil, nil, err
		}
		var files []edits.File
		if changed {
			files = append(files, edits.File{Path: manifestPath, Before: before, After: after})
		}
		return working, files, nil
	}
}

// editOptions supplies the complete project inputs for every intent route.
// source is the current entry buffer; files holds acceptance-time candidates.
func (s *studio) editOptions(source []byte, files map[string][]byte) (edits.Options, error) {
	opts, _, err := s.editOptionsWithSources(source, files)
	return opts, err
}

// editOptionsWithSources is editOptions, also returning the project sources
// it read.
func (s *studio) editOptionsWithSources(source []byte, files map[string][]byte) (edits.Options, *project.Sources, error) {
	editionNumber, manifestPath, err := scoreEdition(s.path)
	if err != nil {
		return edits.Options{}, nil, err
	}
	// ScoreEdition's loose-file default is a fallback, not an inherited
	// manifest edition. Let Parse resolve an explicit header in a loose file.
	if manifestPath == "" {
		editionNumber = 0
	}
	absolute, err := filepath.Abs(s.path)
	if err != nil {
		return edits.Options{}, nil, err
	}
	overrides := make(map[string][]byte, len(files)+1)
	for path, data := range files {
		overrides[path] = data
	}
	overrides[absolute] = source
	sources, err := project.ReadSources(s.path, overrides)
	if err != nil {
		return edits.Options{}, nil, err
	}
	opts := edits.Options{Compiler: &studioCompiler{path: s.path}, RenderCheck: s.renderCheck, Path: s.path, Edition: editionNumber, ManifestPath: manifestPath, Sources: sources.Files, Now: time.Now, UpgradeEdition: s.upgradeEdition(manifestPath), MixerGuard: s.mixerCaptureGuard, CaptureGuard: s.automationCaptureGuard}
	// The structural intents name every problem cicada check finds in a
	// change.
	opts.Diagnose = func(candidate []byte, files map[string][]byte) ([]notation.Diagnostic, error) {
		staged := make(map[string][]byte, len(files)+1)
		for path, data := range files {
			staged[path] = data
		}
		staged[absolute] = candidate
		inspection, err := inspectScoreWith(s.path, staged)
		return inspection.diagnostics, err
	}
	// A voice change compares all of cicada check before and after it, the
	// sampler packs' zones included: a new voice can move notes out of a
	// pack's keys. It reads the packs' audio, which only a voice change pays.
	opts.CheckAll = func(candidate []byte, files map[string][]byte) ([]notation.Diagnostic, error) {
		// Library insertion prepares pins before the edit and commits them with
		// the result. Compare diagnostics against that same pinned view.
		validationFiles := opts.Compiler.(*studioCompiler).validationFiles
		staged := make(map[string][]byte, len(validationFiles)+len(files)+1)
		for path, data := range validationFiles {
			staged[path] = data
		}
		for path, data := range files {
			staged[path] = data
		}
		staged[absolute] = candidate
		inspection, err := inspectScoreWith(s.path, staged)
		if err != nil || hasDiagnosticErrors(inspection.diagnostics) {
			return inspection.diagnostics, err
		}
		packs, _ := checkSamplerPacks(s.path, inspection, 0)
		return append(inspection.diagnostics, packs...), nil
	}
	if manifestPath != "" {
		var supplied bool
		opts.Manifest, supplied = overrides[manifestPath]
		if !supplied {
			opts.Manifest, err = os.ReadFile(manifestPath)
		}
		if err != nil {
			return edits.Options{}, nil, err
		}
		manifest, err := edition.ParseProjectManifest(opts.Manifest)
		if err != nil {
			return edits.Options{}, nil, err
		}
		opts.Edition = manifest.Edition
	}
	opts.ParseProject = func(source []byte, files map[string][]byte) (*notation.Score, []notation.Diagnostic, error) {
		absolute, err := filepath.Abs(s.path)
		if err != nil {
			return nil, nil, err
		}
		if files == nil {
			files = make(map[string][]byte)
		}
		files[absolute] = source
		return project.LoadScore(s.path, files)
	}
	return opts, sources, nil
}

// auxiliaryFiles turns edit-service files into Studio's commit files; new
// files get mode 0o644.
func auxiliaryFiles(files []edits.File) ([]studioAuxiliaryFile, error) {
	result := make([]studioAuxiliaryFile, 0, len(files))
	for _, file := range files {
		mode := os.FileMode(0o644)
		info, err := os.Stat(file.Path)
		if err == nil {
			mode = info.Mode().Perm()
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		result = append(result, studioAuxiliaryFile{Path: file.Path, Before: file.Before, After: file.After, Mode: mode})
	}
	return result, nil
}

var errMixerDuringCapture = errors.New("Finish the take before editing the mix.")

// mixerCaptureGuard is the writer-level form of the /api/mixer refusal: edits
// resolves the writer for each intent, so a batch that reaches the mixer
// writer by any path is refused whole. The caller holds s.mu.
func (s *studio) mixerCaptureGuard() error {
	if s.captureID != "" {
		return errMixerDuringCapture
	}
	return nil
}

var errAutomationDuringCapture = errors.New("finish the recording before editing automation")

// errNotesDuringCapture refuses note batches while a take is captured. The
// service cannot tell which pattern a capture will write, so any running
// capture blocks them, as it blocks mixer and automation edits.
var errNotesDuringCapture = errors.New("Finish the take before editing notes.")

func editsNotes(env edits.Envelope) bool {
	for _, intent := range env.Intents {
		if _, ok := intent.(*edits.EditNotes); ok {
			return true
		}
	}
	return false
}

// intentErrorResponse is the 422 body for a refused intent. A note refusal
// also names its note as data: code CICADA-NOTES, the reason and the note's
// start, step, pitch or lane.
func intentErrorResponse(err error) map[string]any {
	response := map[string]any{"error": err.Error()}
	var refusal *edits.NoteError
	if errors.As(err, &refusal) {
		response["code"], response["reason"], response["note"] = "CICADA-NOTES", refusal.Code, refusal.Note()
	}
	// A refusal with a reason gives its code and its uses, as cicada apply
	// --json does, so the page can show what a change would do and offer the
	// flag that accepts it.
	var reason *edits.ReasonError
	if errors.As(err, &reason) {
		response["reason"] = reason.Reason
		if len(reason.Uses) > 0 {
			response["uses"] = reason.Uses
		}
	}
	return response
}

// automationCaptureGuard refuses automation point edits while a take is open,
// with the text /api/automation always used. The caller holds s.mu.
func (s *studio) automationCaptureGuard() error {
	if s.captureID != "" {
		return errAutomationDuringCapture
	}
	return nil
}

// applyIntents is the intent-side twin of applyWithResult: the same prologue,
// then edits.Apply, then the shared commit tail.
func (s *studio) applyIntents(w http.ResponseWriter, edit studioEdit, env edits.Envelope, writer edits.ParamWriter, beforeSwap func()) {
	s.applyPreparedIntents(w, edit, env, writer, nil, nil, beforeSwap)
}

func (s *studio) intents(w http.ResponseWriter, r *http.Request) {
	if !studioSameOrigin(r) {
		studioJSON(w, http.StatusForbidden, map[string]any{"error": "cross-origin edits are not allowed"})
		return
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		studioJSON(w, http.StatusUnsupportedMediaType, map[string]any{"error": "expected JSON"})
		return
	}
	var env edits.Envelope
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&env); err != nil {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": "expected one JSON request"})
		return
	}
	if env.Revision == "" {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": "missing revision"})
		return
	}
	edit := studioEdit{Revision: env.Revision, SourceRevision: r.Header.Get("X-Cicada-Source-Revision"), Author: env.Author, Session: env.Session}
	for _, intent := range env.Intents {
		if _, ok := intent.(*edits.RecordOverdub); ok && !env.DryRun {
			edit.recordedTake = true
		}
	}
	// A full render comparison can outlive the request. Check for cancellation
	// after preparing the edit and before committing it to the score and history.
	s.applyPreparedIntents(w, edit, env, edits.ParamWriterAuto, nil, func(*edits.Result) error {
		return r.Context().Err()
	}, nil)
}

// Pattern edits can replace declarations in owned secondary sources. The
// entry revision alone cannot prove that the musician saw those source bytes.
func sourceReceiptRequired(env edits.Envelope) bool {
	if env.DryRun {
		return false
	}
	for _, intent := range env.Intents {
		switch intent.(type) {
		case *edits.ToggleStep, *edits.SetPitch, *edits.ToggleModifier, *edits.CycleStep,
			*edits.SetDrumVelocity, *edits.SetStep, *edits.SetChord, *edits.SetPatternSettings, *edits.SetPatternMIDIFX, *edits.EditNotes,
			*edits.SetRange, *edits.ResizePattern, *edits.RecordTake, *edits.RecordOverdub, *edits.InstallSamplePack, *edits.UpdateSoundpack, *edits.AddInstrument, *edits.SetPerformedNote, *edits.ResizePerformance, *edits.SetPerformedExpression, *edits.DrawPerformedExpression,
			*edits.SetPerformanceGroup, *edits.BindPerformedGroup, *edits.SetSharedExpression,
			*edits.ScalePerformance, *edits.ShapePerformancePitch, *edits.ApplyGroove,
			*edits.SetSectionSize, *edits.PickChords, *edits.DevelopMotif, *edits.ShapeTouch, *edits.SingSyllables,
			*edits.AddModulator, *edits.EditModulator, *edits.ModulationRoute, *edits.SetMIDIMapping,
			*edits.EditPlacementSelection, *edits.EditTimelineTime, *edits.ConsolidatePlacements, *edits.RenameEntity:
			return true
		}
	}
	return false
}

func sourceConflictMessage(env edits.Envelope, message string) string {
	if sourceReceiptRequired(env) && strings.Contains(message, edits.ErrProjectChanged.Error()) {
		return "Saved project files or libraries changed. Refresh Studio before saving this edit."
	}
	return message
}

// intentDiff includes auxiliary changes so a dry run shows the whole batch.
// intentDiff writes the batch's unified diff: the entry under name, and each
// other file by its path relative to the entry's folder (root), the folder
// the project's relative paths are read from.
func intentDiff(before []byte, result *edits.Result, name string, root ...string) string {
	diff := studioUnifiedDiff(before, result.Source)
	diff = strings.Replace(diff, "--- a/score.cicada\n+++ b/score.cicada\n", "--- a/"+name+"\n+++ b/"+name+"\n", 1)
	for _, file := range result.Files {
		name := filepath.Base(file.Path)
		if len(root) > 0 {
			if relative, err := filepath.Rel(root[0], file.Path); err == nil && !strings.HasPrefix(relative, "..") {
				name = filepath.ToSlash(relative)
			}
		}
		fileDiff := studioUnifiedDiff(file.Before, file.After)
		fileDiff = strings.Replace(fileDiff, "--- a/score.cicada\n+++ b/score.cicada\n", "--- a/"+name+"\n+++ b/"+name+"\n", 1)
		diff += fileDiff
	}
	return diff
}

// applyPreparedIntents keeps host IO around the pure text edit. prepare may
// resolve library items or supply auxiliary source bytes; finish may prepare
// pins and response data after Apply, before the shared commit tail.
func (s *studio) applyPreparedIntents(w http.ResponseWriter, edit studioEdit, env edits.Envelope, writer edits.ParamWriter, prepare func([]byte, *edits.Options) (edits.Envelope, error), finish func(*edits.Result) error, beforeSwap func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// The envelope's source_revision is the same receipt as the
	// X-Cicada-Source-Revision header; either one arms the checks below.
	if edit.SourceRevision == "" {
		edit.SourceRevision = env.SourceRevision
	}
	if sourceReceiptRequired(env) && edit.SourceRevision == "" {
		studioJSON(w, http.StatusConflict, map[string]any{"error": "refresh Studio before editing the project"})
		return
	}
	if writer == edits.ParamWriterMixer && s.captureID != "" {
		studioJSON(w, http.StatusConflict, map[string]any{"error": errMixerDuringCapture.Error()})
		return
	}
	if s.captureID != "" && editsNotes(env) {
		studioJSON(w, http.StatusConflict, map[string]any{"error": errNotesDuringCapture.Error()})
		return
	}
	if s.captureID != "" && !env.DryRun {
		for _, intent := range env.Intents {
			if _, ok := intent.(*edits.EditPlacementSelection); ok {
				studioJSON(w, http.StatusConflict, map[string]any{"error": "Finish the take before editing the clip selection."})
				return
			}
		}
	}
	if err := studioRecoveryConflict(s.path); err != nil {
		studioJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
		return
	}
	current, err := os.ReadFile(s.path)
	if err != nil {
		studioJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if s.history != nil {
		bar, step := s.historyPosition()
		s.history.setMultiFile(studioProjectHasSeveralFiles(s.path))
		s.history.observe(current, bar, step)
	}
	if studioRevision(current) != edit.Revision {
		// The body also carries the canonical state for clients that queue edits.
		studioJSON(w, http.StatusConflict, map[string]any{"error": "score changed on disk; reload before saving", "revision": studioRevision(current), "source": string(current), "playingRevision": studioRevision(s.lastGoodSource)})
		return
	}
	if err := checkStudioSourceRevision(s.path, edit.SourceRevision); err != nil {
		studioJSON(w, http.StatusConflict, map[string]any{"error": sourceConflictMessage(env, err.Error())})
		return
	}
	// Capture the project revision preparation is about to read, so the
	// commit tail can recheck the saved definitions immediately before
	// writing even when the caller sent no receipt.
	capturedSourceRevision, err := capturedScoreRevision(s.path, current)
	if err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
		return
	}
	if edit.SourceRevision == "" {
		edit.SourceRevision = capturedSourceRevision
	}
	opts, err := s.keptEditOptions(current)
	if err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
		return
	}
	opts.ParamWriter = writer
	if prepare != nil {
		env, err = prepare(current, &opts)
		if err != nil {
			studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
	}
	if err := s.trackRenameGuard(env); err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error(), "code": "track_identity_busy"})
		return
	}
	env.Version, env.Revision = edits.EnvelopeVersion, edit.Revision
	if len(env.Revisions) == 0 {
		env.Revisions = edit.Revisions
	}
	// Other files the intents were computed against, as cicada apply checks.
	if err := checkFileRevisions(opts, env.Revisions); err != nil {
		studioJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "code": "revision_mismatch", "revision": studioRevision(current), "revisions": fileRevisions(opts), "source_revision": capturedSourceRevision})
		return
	}
	if err := checkSourceRevision(capturedSourceRevision, env.SourceRevision); err != nil {
		studioJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "code": "revision_mismatch", "revision": studioRevision(current), "source_revision": capturedSourceRevision, "revisions": fileRevisions(opts)})
		return
	}
	if env.Author == "" {
		env.Author = edit.Author
	}
	if env.Session == "" {
		env.Session = edit.Session
	}
	// Only the read-only, linked audio split path can reuse a large
	// review. Writes always prepare the real edit again.
	var review *studioSplitReview
	if env.DryRun && writer == edits.ParamWriterAuto && prepare == nil && opts.Base != nil {
		review = s.splitReview(current, capturedSourceRevision, env)
		if review != nil && review.diff != "" {
			// Audio and sampler pins are outside the text revision. Check
			// the original project on every page, including its media.
			if _, err := opts.Base.Plan(); err == nil {
				studioJSON(w, http.StatusOK, studioReviewResponse(current, capturedSourceRevision, review.generation, review.diff, opts))
				return
			}
			review = nil
		}
	}
	compiler := opts.Compiler.(*studioCompiler)
	result, err := edits.Apply(current, env, opts)
	if errors.Is(err, errMixerDuringCapture) {
		studioJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
		return
	}
	if cause, refused := conversionRefusal(env, err); refused && env.DryRun {
		// A dry run asks whether the conversion is safe, so a refusal is an answer, not a failure.
		studioJSON(w, http.StatusOK, map[string]any{"convertible": false, "cause": cause, "revision": studioRevision(current), "dryRun": true})
		return
	}
	if err != nil {
		// The revisions a resend must carry, so a yes to a refusal answers
		// exactly the state the refusal described.
		response := intentErrorResponse(err)
		var reason *edits.ReasonError
		if errors.As(err, &reason) && reason.Reason == "voice_changes_sound" {
			response["revision"], response["revisions"] = studioRevision(current), fileRevisions(opts)
		}
		studioJSON(w, http.StatusUnprocessableEntity, response)
		return
	}
	if !env.DryRun {
		replacesText := false
		for _, intent := range env.Intents {
			if _, ok := intent.(*edits.ReplaceText); ok {
				replacesText = true
				break
			}
		}
		refresh, refreshErr := s.vocalRefreshIntents(current, result, edit.SourceRevision, replacesText)
		if refreshErr != nil {
			status := http.StatusUnprocessableEntity
			if errors.Is(refreshErr, edits.ErrProjectChanged) || errors.Is(refreshErr, errVocalCompDuringCapture) {
				status = http.StatusConflict
			}
			studioJSON(w, status, map[string]any{"error": refreshErr.Error()})
			return
		}
		if len(refresh) > 0 {
			env.Intents = append(env.Intents, refresh...)
			result, err = edits.Apply(current, env, opts)
			if err != nil {
				studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
				return
			}
		}
	}
	if env.DryRun && result.RenderChecked {
		// A dry run reports that the change is safe, so it needs the same freshness.
		if err := s.verifyRenderIdentity(true, result.RenderIdentity, result.RenderRecheck); err != nil {
			if envelopeConverts(env) {
				studioJSON(w, http.StatusOK, map[string]any{"convertible": false, "cause": err.Error(), "revision": studioRevision(current), "dryRun": true})
			} else {
				studioJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "revision": studioRevision(current), "source": string(current)})
			}
			return
		}
	}
	if env.DryRun {
		diff := intentDiff(current, result, "score.cicada", filepath.Dir(s.path))
		gen := readGenerationBestEffort(s.path)
		response := studioReviewResponse(current, capturedSourceRevision, gen, diff, opts)
		if review != nil && !result.RenderChecked && review.generation == gen && len(diff) >= mcpResultCap/2 && len(diff) <= 4<<20 {
			review.diff = diff
			// A later apply still runs the intents and every external
			// check. Only reuse the parse if they produce identical text.
			if len(result.Source) <= 4<<20 {
				review.notation = compiler.state.Notation()
			}
			s.compileCache.splitReview = review
		}
		if envelopeConverts(env) {
			response["convertible"] = true
		}
		studioJSON(w, http.StatusOK, response)
		return
	}
	if finish != nil {
		if err := finish(result); err != nil {
			studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
	}
	if edit.Label == "" && result.Label != "" {
		edit.Label = result.Label
	}
	files, err := auxiliaryFiles(result.Files)
	if err != nil {
		studioJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	// Changes a flag accepted (reseed and acceptchanges) are listed in the
	// reply's warnings, as cicada apply --json lists them per intent; the
	// Library panel shows them, and no other page does yet.
	var warnings []string
	for _, list := range result.Warnings {
		warnings = append(warnings, list...)
	}
	if len(warnings) > 0 {
		response := map[string]any{}
		for key, value := range result.Response {
			response[key] = value
		}
		response["warnings"] = warnings
		result.Response = response
	}
	mutation := studioMutation{Source: result.Source, Response: result.Response, Files: files, RenderChecked: result.RenderChecked, RenderIdentity: result.RenderIdentity, RenderRecheck: result.RenderRecheck}
	compiled, state := compiler.compiledState(result.Source, result.Files)
	outcome := s.commitMutationLocked(edit, current, mutation, beforeSwap, studioHistoryWriteNew, 0, commitHook{admission: studioAdmission(w), envelope: &env, compiled: compiled, state: state})
	if outcome.Status == http.StatusConflict {
		if message, ok := outcome.Response["error"].(string); ok {
			outcome.Response["error"] = sourceConflictMessage(env, message)
		}
		if latest, err := os.ReadFile(s.path); err == nil {
			outcome.Response["revision"], outcome.Response["source"] = studioRevision(latest), string(latest)
		}
		outcome.Response["playingRevision"] = studioRevision(s.lastGoodSource)
	}
	outcome.write(w)
}

type stagedProposal struct {
	proposal edits.Proposal
	staged   *edits.Staged
	// mixer records that a mixer writer ran while staging, so acceptance can
	// apply the same capture guard to a proposal staged before the recording.
	mixer bool
	// capture records that an automation point edit ran while staging.
	capture bool
	// renderIdentity is the render identity verified at staging, recorded
	// when an intent consulted the render check. Empty with rendered set means
	// the inputs could not be identified, so acceptance always reapplies.
	rendered       bool
	renderIdentity string
}

func (s *studio) stageProposal(w http.ResponseWriter, r *http.Request) {
	if !studioSameOrigin(r) {
		studioJSON(w, http.StatusForbidden, map[string]any{"error": "cross-origin edits are not allowed"})
		return
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		studioJSON(w, http.StatusUnsupportedMediaType, map[string]any{"error": "expected JSON"})
		return
	}
	var proposal edits.Proposal
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&proposal); err != nil {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": "expected one JSON request"})
		return
	}
	if proposal.Envelope.Revision == "" {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": "missing revision"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.proposalSource(w, proposal.Envelope.Revision)
	if !ok {
		return
	}
	opts, err := s.keptEditOptions(current)
	if err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
		return
	}
	touchedMixer, touchedCapture := false, false
	opts.CaptureGuard = func() error {
		touchedCapture = true
		return s.automationCaptureGuard()
	}
	opts.MixerGuard = func() error {
		touchedMixer = true
		return s.mixerCaptureGuard()
	}
	staged, err := edits.Stage(current, proposal, opts)
	if errors.Is(err, errMixerDuringCapture) {
		studioJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
		return
	}
	if err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
		return
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		studioJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	proposal.ID = hex.EncodeToString(raw[:])
	proposal.Label = staged.Result.Label
	if s.proposals == nil {
		s.proposals = make(map[string]stagedProposal)
	}
	// The identity verified around the renders, not one taken afterwards: a
	// change during the check must not be recorded as verified.
	entry := stagedProposal{proposal: proposal, staged: staged, mixer: touchedMixer, capture: touchedCapture, rendered: staged.Result.RenderChecked, renderIdentity: staged.Result.RenderIdentity}
	s.proposals[proposal.ID] = entry
	s.previewProposal = proposal.ID
	s.transport.applyPreview(staged.Ops)
	studioJSON(w, http.StatusOK, map[string]any{"id": proposal.ID, "diff": staged.Diff, "ops": staged.Ops})
}

// proposalSource checks the revision fixed at staging, never one supplied by
// an accept request. The caller holds s.mu; read-only staging adds no history.
func (s *studio) proposalSource(w http.ResponseWriter, revision string) ([]byte, bool) {
	if err := studioRecoveryConflict(s.path); err != nil {
		studioJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
		return nil, false
	}
	current, err := os.ReadFile(s.path)
	if err != nil {
		studioJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return nil, false
	}
	if studioRevision(current) != revision {
		studioJSON(w, http.StatusConflict, map[string]any{"error": "score changed on disk; reload before saving", "revision": studioRevision(current), "source": string(current)})
		return nil, false
	}
	return current, true
}

func (s *studio) acceptProposal(w http.ResponseWriter, r *http.Request) {
	if !studioSameOrigin(r) {
		studioJSON(w, http.StatusForbidden, map[string]any{"error": "cross-origin edits are not allowed"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id := r.PathValue("id")
	staged, ok := s.proposals[id]
	if !ok {
		studioJSON(w, http.StatusNotFound, map[string]any{"error": "unknown proposal"})
		return
	}
	proposal, result := staged.proposal, staged.staged.Result
	commitEnvelope := proposal.Envelope
	commitEnvelope.DryRun = false
	if err := s.trackRenameGuard(commitEnvelope); err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error(), "code": "track_identity_busy"})
		return
	}
	if staged.mixer {
		if err := s.mixerCaptureGuard(); err != nil {
			studioJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
			return
		}
	}
	if staged.capture {
		if err := s.automationCaptureGuard(); err != nil {
			studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
	}
	current, ok := s.proposalSource(w, proposal.Envelope.Revision)
	if !ok {
		return
	}
	// Refuse changed auxiliary inputs before exchanging the entry source.
	for _, file := range result.Files {
		latest, err := os.ReadFile(file.Path)
		if errors.Is(err, os.ErrNotExist) && file.Before == nil {
			continue
		}
		if err != nil || !bytes.Equal(latest, file.Before) {
			studioJSON(w, http.StatusConflict, map[string]any{"error": "proposal file changed on disk; stage the proposal again", "revision": studioRevision(current), "source": string(current)})
			return
		}
	}
	// A render-checked candidate is only as good as the inputs its render saw.
	// If any changed since staging (peers, manifests, assets), run the intents
	// again, including their render checks, and accept only the same candidate.
	verified, recheck := staged.renderIdentity, result.RenderRecheck
	if staged.rendered {
		if identity, ok := currentRenderIdentity(result); !ok || identity != staged.renderIdentity {
			again, status, err := s.restageForAccept(current, proposal)
			if err != nil {
				studioJSON(w, status, map[string]any{"error": err.Error()})
				return
			}
			if !sameCandidate(result, again.Result) {
				studioJSON(w, http.StatusConflict, map[string]any{"error": "project inputs changed since staging and the proposal now produces a different result; stage the proposal again", "revision": studioRevision(current), "source": string(current)})
				return
			}
			verified, recheck = again.Result.RenderIdentity, again.Result.RenderRecheck
		}
	}
	files, err := auxiliaryFiles(result.Files)
	if err != nil {
		studioJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	overrides := make(map[string][]byte, len(result.Files))
	for _, file := range result.Files {
		overrides[file.Path] = file.After
	}
	opts, err := s.editOptions(result.Source, overrides)
	if err == nil {
		_, err = opts.Compiler.Compile(result.Source, overrides)
	}
	// Compilation can read assets introduced by the batch. If those inputs
	// changed during validation, the render approval has expired even when
	// compilation itself failed. The publication step checks again before swap.
	if identityErr := s.verifyRenderIdentity(staged.rendered, verified, recheck); identityErr != nil {
		studioJSON(w, http.StatusConflict, map[string]any{"error": identityErr.Error()})
		return
	}
	if err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
		return
	}
	if s.history != nil {
		bar, step := s.historyPosition()
		s.history.observe(current, bar, step)
	}
	edit := studioEdit{Revision: proposal.Envelope.Revision, Label: proposal.Label, Author: proposal.Envelope.Author, Session: proposal.Envelope.Session}
	mutation := studioMutation{Source: result.Source, Files: files, Response: result.Response, RenderChecked: staged.rendered, RenderIdentity: verified, RenderRecheck: recheck}
	// Revalidate at acceptance, including project dependencies that may have
	// changed since staging. The tail commits this candidate once.
	compiled, state := opts.Compiler.(*studioCompiler).compiledState(result.Source, result.Files)
	outcome := s.commitMutationLocked(edit, current, mutation, nil, studioHistoryWriteNew, 0, commitHook{admission: studioAdmission(w), envelope: &proposal.Envelope, compiled: compiled, state: state})
	if outcome.Status == http.StatusOK {
		s.removeProposal(id)
		if outcome.Written && s.previewProposal != "" {
			s.previewProposal = ""
			s.transport.applyPreview(nil)
		}
	} else if outcome.Status == http.StatusConflict {
		if latest, err := os.ReadFile(s.path); err == nil {
			outcome.Response["revision"], outcome.Response["source"] = studioRevision(latest), string(latest)
		}
	}
	outcome.write(w)
}

func (s *studio) discardProposal(w http.ResponseWriter, r *http.Request) {
	if !studioSameOrigin(r) {
		studioJSON(w, http.StatusForbidden, map[string]any{"error": "cross-origin edits are not allowed"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id := r.PathValue("id")
	if _, ok := s.proposals[id]; !ok {
		studioJSON(w, http.StatusNotFound, map[string]any{"error": "unknown proposal"})
		return
	}
	s.removeProposal(id)
	studioJSON(w, http.StatusOK, map[string]any{"id": id, "discarded": true})
}

func (s *studio) removeProposal(id string) {
	delete(s.proposals, id)
	if s.previewProposal == id {
		s.previewProposal = ""
		s.transport.applyPreview(nil)
	}
}

// applyPreview is the edit-service seam. The engine lane supplies live
// overrides; this stub retains only the last resolved operations.
func (t *studioTransport) applyPreview(ops []edits.PreviewOp) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.previewOps = append([]edits.PreviewOp(nil), ops...)
}

func envelopeConverts(env edits.Envelope) bool {
	for _, intent := range env.Intents {
		if _, ok := intent.(*edits.ConvertSongToArrange); ok {
			return true
		}
	}
	return false
}

// conversionRefusal reports the named cause when a song conversion was refused
// or could not be checked.
func conversionRefusal(env edits.Envelope, err error) (string, bool) {
	if err == nil || !envelopeConverts(env) {
		return "", false
	}
	var refusal *edits.RefusalError
	if errors.As(err, &refusal) && refusal.Intent == "ConvertSongToArrange" {
		return refusal.Cause, true
	}
	if errors.Is(err, edits.ErrNoRenderCheck) {
		return err.Error(), true
	}
	return "", false
}

// restageForAccept reruns a staged envelope against the current inputs. The
// status is the HTTP status for a returned error.
func (s *studio) restageForAccept(current []byte, proposal edits.Proposal) (*edits.Staged, int, error) {
	opts, err := s.keptEditOptions(current)
	if err != nil {
		return nil, http.StatusUnprocessableEntity, err
	}
	opts.MixerGuard = s.mixerCaptureGuard
	again, err := edits.Stage(current, proposal, opts)
	if errors.Is(err, errMixerDuringCapture) {
		return nil, http.StatusConflict, err
	}
	if err != nil {
		return nil, http.StatusUnprocessableEntity, err
	}
	return again, 0, nil
}

// sameCandidate compares the source and every auxiliary file of two results.
func sameCandidate(a, b *edits.Result) bool {
	if !bytes.Equal(a.Source, b.Source) || len(a.Files) != len(b.Files) {
		return false
	}
	for i := range a.Files {
		if a.Files[i].Path != b.Files[i].Path || !bytes.Equal(a.Files[i].After, b.Files[i].After) {
			return false
		}
	}
	return true
}

// verifyRenderIdentity compares the identity verified around a mutation's
// renders with the project right now, recomputed from the same working sources
// and staged files the renders used. It is the one comparison: the commit tail
// runs it under the commit lock before writing, and cicada apply, which writes
// through its own exchange, runs it just before that. A mutation that was
// render-checked but has no verified identity is refused.
func (s *studio) verifyRenderIdentity(checked bool, verified string, recheck func() (string, bool)) error {
	if !checked {
		return nil
	}
	if recheck == nil || verified == "" {
		return edits.ErrProjectChanged
	}
	if identity, ok := recheck(); !ok || identity != verified {
		return edits.ErrProjectChanged
	}
	return nil
}

// currentRenderIdentity recomputes a result's render identity now.
func currentRenderIdentity(result *edits.Result) (string, bool) {
	if result.RenderRecheck == nil {
		return "", false
	}
	return result.RenderRecheck()
}
