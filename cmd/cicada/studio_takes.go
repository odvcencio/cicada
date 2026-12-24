package main

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/edit/editlog"
	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/host/takejournal"
	"m31labs.dev/cicada/internal/filetarget"
	"m31labs.dev/cicada/project"
)

var errTakeRevision = errors.New("score changed during recording; take retained; reload and recover it against the current revision")

func (s *studio) openTakes() error {
	if s.takes != nil {
		return nil
	}
	store, err := takejournal.Open(s.path)
	if err != nil {
		return err
	}
	s.takes = store
	return store.Recover()
}
func (s *studio) recoverTakesOnOpen() error {
	if _, err := os.Stat(filepath.Join(takeRoot(s.path), takejournal.Namespace(s.path))); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	if err := s.openTakes(); err != nil {
		return err
	}
	for _, t := range s.takes.Takes() {
		if t.Stage != takejournal.Prepared && t.Stage != takejournal.Source {
			continue
		}
		source, err := os.ReadFile(s.path)
		if err != nil {
			return err
		}
		if err := s.recoverTakeReceipts(t); err != nil {
			return err
		}
		files, filesErr := s.pendingTakeFiles(t)
		if filesErr != nil || studioRevision(source) != t.Before && studioRevision(source) != t.After {
			if filesErr != nil {
				if err = s.restoreConflictedTakeSources(t, source); err != nil {
					return err
				}
			}
			if err = s.takes.Mark(t.ID, takejournal.Conflict); err != nil {
				return err
			}
			continue
		}
		for _, file := range t.Files {
			path := filepath.Join(takeRoot(s.path), filepath.FromSlash(file.Path))
			if err := recoverTakeFileReceipts(path, studioRevision(file.Before), studioRevision(file.After)); err != nil {
				return err
			}
		}
		if studioRevision(source) == t.After && len(files) == 0 {
			if err = s.takes.Mark(t.ID, takejournal.Committed); err != nil {
				return err
			}
			continue
		}
		if err = s.commitTakeFiles(t.ID, studioRevision(source), t.Candidate, nil, files, ""); err != nil && !errors.Is(err, errTakeRevision) {
			return err
		}
	}
	return nil
}

// commitTake publishes the asset before preparing source, then uses the same
// atomic revision exchange as other Studio edits. Reopening can distinguish an
// applied source from a pending candidate without replaying an undo.
func (s *studio) commitTake(id, expected string, candidate []byte) error {
	return s.commitTakeWith(id, expected, candidate, nil)
}

// commitTakeWith also takes the envelope that produced the candidate, which the
// edit log records. Without one, a Session take logs no intents: a recovered
// candidate does not carry the intent that built it.
func (s *studio) commitTakeWith(id, expected string, candidate []byte, env *edits.Envelope) error {
	return s.commitTakeFiles(id, expected, candidate, env, nil, "")
}

func (s *studio) commitTakeFiles(id, expected string, candidate []byte, env *edits.Envelope, files []edits.File, expectedSources string, receipt ...func([]byte, string, *project.Project)) error {
	return s.commitAdmittedTake(nil, id, expected, candidate, env, files, expectedSources, receipt...)
}

func (s *studio) commitAdmittedTake(admission *writeAdmission, id, expected string, candidate []byte, env *edits.Envelope, files []edits.File, expectedSources string, receipt ...func([]byte, string, *project.Project)) error {
	current, err := os.ReadFile(s.path)
	if err != nil {
		return err
	}
	if studioRevision(current) != expected {
		if e := s.takes.Mark(id, takejournal.Conflict); e != nil {
			return e
		}
		return errTakeRevision
	}
	t, err := s.takes.Get(id)
	if err != nil {
		return err
	}
	// Recheck the project source receipt (which covers imported sources the
	// entry revision cannot see) before building a candidate from it. A
	// changed imported file is a retained source conflict, never a commit
	// against stale definitions.
	if expectedSources != "" {
		if err := checkStudioSourceRevision(s.path, expectedSources); err != nil {
			if e := s.takes.Mark(id, takejournal.Conflict); e != nil {
				return e
			}
			return fmt.Errorf("%w: %v", errTakeRevision, err)
		}
	}
	var p *project.Project
	if candidate == nil {
		if t.Timeline != nil {
			var built edits.Envelope
			var result *edits.Result
			result, built, err = s.vocalTakeResult(current, t, &studioRecordingSettings{Elastic: s.captureElastic})
			if err == nil {
				candidate, files = result.Source, result.Files
			}
			env = &built
		} else {
			opts, e := s.editOptions(current, nil)
			if e != nil {
				return e
			}
			built := takeSelectionEnvelope(t, expected)
			var result *edits.Result
			result, err = edits.Apply(current, built, opts)
			if err == nil {
				candidate, files, env = result.Source, result.Files, &built
				p = opts.Compiler.(*studioCompiler).compiled(candidate, files)
			}
		}
		if err != nil {
			return err
		}
	}
	overrides := make(map[string][]byte)
	for _, file := range files {
		overrides[file.Path] = file.After
	}
	if p == nil {
		p, err = compileStudioSourceWithOverrides(s.path, candidate, overrides)
		if err != nil {
			return err
		}
	}
	preparedFiles, err := s.prepareTakeFiles(files)
	if err != nil {
		return err
	}
	if err = s.takes.PrepareProject(id, current, candidate, preparedFiles); err != nil {
		return err
	}
	if err = studioRecoveryConflict(s.path); err != nil {
		return err
	}
	if env == nil {
		env = &edits.Envelope{Version: edits.EnvelopeVersion, Revision: expected}
		if t.Timeline == nil {
			built := takeSelectionEnvelope(t, expected)
			env = &built
		}
	}
	auxiliary, err := auxiliaryFiles(files)
	if err != nil {
		return err
	}
	var takeResponse map[string]any
	if admission != nil {
		takes := s.takeProjection()
		for i := range takes {
			if takes[i].ID == id {
				takes[i].Stage = takejournal.Committed
			}
		}
		takeResponse = map[string]any{
			"take":          id,
			"takes":         takes,
			"activeCapture": s.captureID,
		}
		if s.pendingCaptureReceipt != nil {
			rc := *s.pendingCaptureReceipt
			rc.Stage = string(takejournal.Committed)
			rc.Status = captureReceiptCommitted
			rc.AfterRevision = studioRevision(candidate)
			rc.AfterSourceRevision = expectedSources
			takeResponse["captureReceipt"] = &rc
			takeResponse["captureId"] = rc.CaptureID
		}
	}
	outcome := s.commitMutationLocked(studioEdit{Revision: expected, SourceRevision: expectedSources, Label: "Select audio take"}, current, studioMutation{Source: candidate, Files: auxiliary, Response: takeResponse}, nil, studioHistoryWriteNew, 0, commitHook{admission: admission, checkpoint: s.takes.Checkpoint, envelope: env, compiled: p})
	// An already-selected take succeeds without exchanging the source. Both
	// changed and unchanged successes must complete the journal transition.
	if outcome.Status != http.StatusOK {
		if e := s.takes.Mark(id, takejournal.Conflict); e != nil {
			return e
		}
		if message, ok := outcome.Response["error"]; ok {
			if preserved, ok := outcome.Response["preserved"]; ok {
				return fmt.Errorf("%w: %v (source recovery %s)", errTakeRevision, message, preserved)
			}
			return fmt.Errorf("%w: %v", errTakeRevision, message)
		}
		return errTakeRevision
	}
	if err = s.takes.Mark(id, takejournal.Source); err != nil {
		return err
	}
	if err = s.takes.Mark(id, takejournal.Committed); err != nil {
		return err
	}
	if len(receipt) > 0 {
		receipt[0](candidate, outcome.SourceRevision, p)
	}
	return nil
}

// Prepared source remains in the durable journal, never in browser metadata.
func (s *studio) takeProjection() []takejournal.Take {
	if s.takes == nil {
		return nil
	}
	takes := s.takes.Takes()
	for i := range takes {
		takes[i].Candidate = nil
		takes[i].Files = nil
	}
	return takes
}

func (s *studio) takeState(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	takes := s.takeProjection()
	var snapshot *capture.Snapshot
	if s.captureRecorder != nil {
		current := s.captureRecorder.Snapshot()
		snapshot = &current
	}
	source, _ := os.ReadFile(s.path)
	comps, _ := vocalComps(source)
	studioJSON(w, http.StatusOK, map[string]any{"takes": takes, "activeCapture": s.captureID, "capture": snapshot, "comps": comps, "loopRecording": s.vocalLoop.snapshot()})
}

// Capture polling does not serialize retained source candidates or asset paths.
func (s *studio) captureState(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var snapshot *capture.Snapshot
	var rate int
	if s.captureRecorder != nil {
		current := s.captureRecorder.Snapshot()
		snapshot = &current
		if take, err := s.takes.Get(s.captureID); err == nil {
			rate = take.Rate
		}
	}
	studioJSON(w, http.StatusOK, map[string]any{"activeCapture": s.captureID, "sampleRate": rate, "capture": snapshot, "input": s.transport.inputMeter(), "loopRecording": s.vocalLoop.snapshot()})
}

func (s *studio) takeCommand(w http.ResponseWriter, r *http.Request) {
	edit, ok := studioRequestLimit(w, r, 128<<20)
	if !ok {
		return
	}
	var stopPubLock *editlog.PublicationLock
	if edit.Action == "stop" && studioAdmission(w) == nil {
		lock, lockErr := editlog.AcquirePublicationLock(s.path)
		if lockErr != nil {
			if errors.Is(lockErr, editlog.ErrPublicationBusy) {
				studioJSON(w, http.StatusConflict, map[string]any{"error": lockErr.Error(), "code": "publication_busy", "retained": true})
				return
			}
			studioJSON(w, http.StatusInternalServerError, map[string]any{"error": lockErr.Error(), "code": "write", "retained": true})
			return
		}
		stopPubLock = lock
		defer stopPubLock.Close()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if stopPubLock != nil {
		s.pubLockHeld = true
		defer func() { s.pubLockHeld = false }()
	}
	if s.captureInstrument {
		studioJSON(w, http.StatusConflict, map[string]any{"error": "stop instrument recording before changing takes", "retained": true})
		return
	}
	edit.admission = studioAdmission(w)
	responseTake := s.captureID
	var responseReceipt *captureReceipt
	fail := func(err error) {
		status := http.StatusUnprocessableEntity
		if errors.Is(err, errTakeRevision) || errors.Is(err, edits.ErrProjectChanged) || errors.Is(err, errCaptureIDConflict) || errors.Is(err, errCapturePartial) {
			status = http.StatusConflict
		}
		body := map[string]any{"error": err.Error(), "take": responseTake, "retained": true}
		if responseReceipt != nil {
			body["captureReceipt"] = responseReceipt
			body["captureId"] = responseReceipt.CaptureID
		}
		studioJSON(w, status, body)
	}
	if err := s.openTakes(); err != nil {
		fail(err)
		return
	}
	switch edit.Action {
	case "import":
		if s.captureID != "" {
			fail(errors.New("stop native capture before importing a browser take"))
			return
		}
		id, receipt, err := s.importBrowserTake(edit)
		if id != "" {
			responseTake = id
		}
		responseReceipt = receipt
		if err != nil {
			fail(err)
			return
		}
	case "audition":
		if err := s.auditionTake(w, edit); err != nil {
			fail(err)
		}
		return
	case "arm", "record":
		if s.automationRecording != nil && s.automationRecording.Active {
			fail(errors.New("keep or discard the automation pass before recording audio"))
			return
		}
		if s.captureID != "" {
			fail(errors.New("finish the current take before arming another"))
			return
		}
		if pass := s.automationRecording; pass != nil && pass.Prepared {
			if edit.Recording == nil || edit.Recording.Passes > 1 || edit.Recording.Section != "" || !strings.HasPrefix(pass.Path, edit.Track+".") {
				fail(errors.New("prepared live amp Write needs the matching audio track and a single-pass recording range"))
				return
			}
			if err := checkStudioSourceRevision(s.path, pass.SourceRevision); err != nil || edit.Revision != pass.Revision {
				fail(errTakeRevision)
				return
			}
		}
		source, err := os.ReadFile(s.path)
		if err != nil {
			fail(err)
			return
		}
		if studioRevision(source) != edit.Revision {
			fail(errTakeRevision)
			return
		}
		var timeline *takejournal.Timeline
		if edit.Recording != nil {
			p, sources, e := compileStudioSourceSnapshot(s.path, source, nil)
			if e != nil {
				fail(e)
				return
			}
			section := edit.Recording.Section
			if section != "" && (edit.SourceRevision == "" || edit.SourceRevision != sources.ScoreRevision()) {
				fail(fmt.Errorf("%w: refresh Arrange before recording the section", errTakeRevision))
				return
			}
			timeline, err = recordingTimeline(p, edit.Recording)
			if err != nil {
				fail(err)
				return
			}
			found := false
			for _, track := range p.Tracks {
				if track.ID == edit.Track && track.Kind == "audio" {
					found = true
				}
			}
			if !found {
				fail(errors.New("add or choose an audio track for your vocal"))
				return
			}
			edit.Scene = "session"
			if section != "" {
				timeline.Loop = &takejournal.SectionLoop{Marker: section, Pass: 1, SourceRevision: edit.SourceRevision}
			}
			if timeline.Loop != nil || edit.Recording.Passes > 1 {
				// Loop passes use one initial count-in, then repeat only the
				// requested range, without another pre-roll each cycle.
				timeline.PlaybackStartTick = timeline.StartTick
			}
		}
		rate, channels, err := s.transport.prepareTakeInput()
		if err != nil {
			fail(err)
			return
		}
		id, err := s.takes.BeginTimeline(edit.Track, edit.Scene, edit.Revision, rate, channels, timeline)
		if err != nil {
			fail(err)
			return
		}
		responseTake = id
		writer := s.takes.Writer(id)
		var loop *vocalLoopCapture
		if timeline != nil && (timeline.Loop != nil || edit.Recording.Passes > 1) {
			take, _ := s.takes.Get(id)
			loop = newVocalLoopCapture(s.takes, take, max(1, edit.Recording.Passes))
			writer = loop.write
		}
		slots, periodFrames := s.transport.takeCaptureBufferShape(rate)
		recorder, err := capture.NewRecorder(slots, periodFrames, channels, writer)
		if err != nil {
			fail(err)
			return
		}
		var preparedMode []string
		if s.automationRecording != nil && s.automationRecording.Prepared {
			s.transport.mu.Lock()
			preparedMode = append(preparedMode, normalizeStudioAudioOptions(s.transport.audioOptions).MonitorMode)
			s.transport.mu.Unlock()
		}
		if err = s.transport.armCapture(recorder, preparedMode...); err != nil {
			recorder.Close()
			fail(err)
			return
		}
		s.captureID, s.captureRecorder, s.vocalLoop = id, recorder, loop
		s.captureElastic = nil
		if edit.Recording != nil {
			s.captureElastic = edit.Recording.Elastic
		}
		if edit.Action == "record" {
			if err := s.startAudioTake(); err != nil {
				if timeline != nil && timeline.Loop != nil {
					_ = s.finishVocalCapture(id)
				}
				fail(err)
				return
			}
		}
	case "start":
		if s.captureID == "" {
			fail(errors.New("arm a take first"))
			return
		}
		if err := s.startAudioTake(); err != nil {
			if s.vocalLoop != nil && s.vocalLoop.template.Timeline.Loop != nil {
				_ = s.finishVocalCapture(s.captureID)
			}
			fail(err)
			return
		}
	case "stop":
		if s.captureID == "" {
			// The exact punch boundary can finish just before this click.
			break
		}
		id := s.captureID
		loop := s.vocalLoop
		err := s.finishVocalCapture(id)
		if loop != nil {
			loop.mu.Lock()
			responseTake = loop.ids[loop.index]
			loop.mu.Unlock()
		}
		if err != nil {
			fail(err)
			return
		}
	case "recover", "select", "comp", "listen", "listen-loop":
		responseTake = edit.TakeID
		if err := checkStudioSourceRevision(s.path, edit.SourceRevision); err != nil {
			fail(fmt.Errorf("%w: %v", errTakeRevision, err))
			return
		}
		if s.captureID != "" {
			fail(errors.New("stop capture before selecting a take"))
			return
		}
		if err := s.takes.Recover(); err != nil {
			fail(err)
			return
		}
		t, err := s.takes.Get(edit.TakeID)
		if err != nil {
			fail(err)
			return
		}
		if t.Frames == 0 {
			fail(errors.New("take has no durable PCM"))
			return
		}
		if t.Timeline != nil && t.Timeline.Loop != nil && edit.SourceRevision == "" {
			fail(fmt.Errorf("%w: refresh Arrange before choosing a section take", errTakeRevision))
			return
		}
		var candidate []byte
		var files []edits.File
		var built edits.Envelope
		var env *edits.Envelope
		if t.Timeline == nil && (edit.Action == "comp" || edit.Action == "listen" || edit.Action == "listen-loop") {
			fail(errors.New("choose a Session arrangement take for phrase comping"))
			return
		}
		if t.Timeline != nil {
			source, e := os.ReadFile(s.path)
			if e != nil {
				fail(e)
				return
			}
			if studioRevision(source) != edit.Revision {
				fail(errTakeRevision)
				return
			}
			var result *edits.Result
			result, built, err = s.vocalTakeResult(source, t, edit.Recording)
			if err == nil {
				candidate, files = result.Source, result.Files
			}
			if err != nil {
				fail(err)
				return
			}
			env = &built
			if edit.Action == "listen" || edit.Action == "listen-loop" {
				if err = s.listenVocalTake(candidate, source, t, edit.Recording, edit.Action == "listen-loop", files...); err != nil {
					fail(err)
					return
				}
				studioJSON(w, http.StatusOK, map[string]any{"activeCapture": "", "take": t.ID})
				return
			}
		}
		if err = s.commitAdmittedTake(edit.admission, edit.TakeID, edit.Revision, candidate, env, files, edit.SourceRevision); err != nil {
			fail(err)
			return
		}
		s.markCaptureReceiptCommitted(edit.TakeID)
	default:
		fail(errors.New("take action must be arm, record, start, stop, recover, select, comp, listen, listen-loop, import or audition"))
		return
	}
	source, err := os.ReadFile(s.path)
	if err != nil {
		fail(err)
		return
	}
	body := map[string]any{"revision": studioRevision(source), "source": string(source), "take": responseTake, "takes": s.takeProjection(), "activeCapture": s.captureID}
	if responseReceipt != nil {
		body["captureReceipt"] = responseReceipt
		body["captureId"] = responseReceipt.CaptureID
	}
	studioJSON(w, http.StatusOK, body)
}

func takeRoot(score string) string { dir, _ := takejournal.ProjectRoot(score); return dir }

// A crash may leave an exchanged or staged source without its revision receipt.
// Only bytes identified by this prepared transaction gain a receipt; a later
// external write still differs from that receipt and triggers the existing guard.
func (s *studio) recoverTakeReceipts(t takejournal.Take) error {
	return recoverTakeFileReceipts(s.path, t.Before, t.After)
}

func recoverTakeFileReceipts(path, before, after string) error {
	target, err := filetarget.Resolve(path, filetarget.Existing)
	if err != nil {
		return err
	}
	dir, err := studioRecoveryDir(target.Physical)
	if err != nil {
		return err
	}
	for _, dir := range []string{dir, filepath.Dir(target.Physical)} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		prefix := strings.TrimSuffix(studioRecoveryPattern(target.Physical), "*")
		for _, entry := range entries {
			if !strings.HasPrefix(entry.Name(), prefix) || strings.HasSuffix(entry.Name(), ".revision") {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			if _, err := os.Stat(path + ".revision"); !os.IsNotExist(err) {
				continue
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rev := studioRevision(data)
			if rev != before && rev != after {
				continue
			}
			if err = studioKeepRecovery(path, rev); err != nil {
				return err
			}
		}
	}
	return takejournal.SyncDirectory(filepath.Dir(path))
}

// shutdown drains the device writer and preserves a short final batch even
// when the application closes before the explicit Stop command.
func (s *studio) shutdown() error {
	defer s.wingbeat.close()
	defer closeStudioPlugins(s)
	// The live record ends last, after the take is saved and the lock is
	// released, so it cannot delay saving a recorded take.
	defer s.live.end("")
	s.mu.Lock()
	defer s.mu.Unlock()
	// The last reading of the player and the device comes before the stream is
	// closed, and the monitor takes it right after, so the last half second is
	// counted here; the watcher's later flush then adds nothing.
	last, haveLast := s.transport.liveReading()
	s.transport.close()
	if haveLast {
		s.live.flushReading(last)
	}
	if s.takes == nil {
		return nil
	}
	defer s.takes.Close()
	if s.captureRecorder != nil && s.captureID != "" {
		if s.vocalLoop != nil {
			return s.finishVocalCapture(s.captureID)
		}
		id, recorder := s.captureID, s.captureRecorder
		s.captureID, s.captureRecorder = "", nil
		drainErr := recorder.Close()
		snapshot := recorder.Snapshot()
		if err := s.finalizeCaptureTake(id, snapshot, drainErr); err != nil {
			return err
		}
		if err := s.takes.Publish(id); err != nil {
			return err
		}
		if s.captureInstrument {
			return nil
		}
		t, err := s.takes.Get(id)
		if err != nil {
			return err
		}
		return s.commitTake(id, t.Expected, nil)
	}
	return nil
}

// finalizeCaptureTake persists any known trailing loss after the recorder drains.
func (s *studio) finalizeCaptureTake(id string, snapshot capture.Snapshot, drainErr error) error {
	if snapshot.TrailingGap != nil {
		if err := s.takes.Write(id, *snapshot.TrailingGap, nil); err != nil {
			return err
		}
	}
	return s.takes.Finalize(id, snapshot.Incomplete || drainErr != nil)
}
