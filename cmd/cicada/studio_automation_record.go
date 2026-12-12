package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/host/liveplay"
	"m31labs.dev/cicada/host/takejournal"
	"m31labs.dev/cicada/project"
)

type studioAutomationPreview struct {
	Player  *liveplay.Player
	Version uint64
}

func releaseAutomationPreview(p studioAutomationPreview) {
	if p.Player != nil && p.Version != 0 {
		go p.Player.CancelPreviewWait(p.Version)
	}
}

type recordedAutomationPoint struct {
	Tick  int64   `json:"tick"`
	Value float64 `json:"value"`
}
type studioAutomationRecording struct {
	Preview         studioAutomationPreview   `json:"-"`
	ID              string                    `json:"id"`
	Path            string                    `json:"path"`
	Revision        string                    `json:"revision"`
	SourceRevision  string                    `json:"sourceRevision"`
	CaptureID       string                    `json:"captureId,omitempty"`
	Monitor         bool                      `json:"monitor,omitempty"`
	MonitorFollower *studioAmpFollower        `json:"-"`
	Invalid         bool                      `json:"invalid,omitempty"`
	Prepared        bool                      `json:"prepared,omitempty"`
	Unit            string                    `json:"unit"`
	Active          bool                      `json:"active"`
	Saving          bool                      `json:"-"`
	End             int64                     `json:"end"`
	Epoch           uint64                    `json:"epoch"`
	Points          []recordedAutomationPoint `json:"points"`
	Project         *project.Project          `json:"-"`
	Written         time.Time                 `json:"-"`
	// Recovery classifies the on-disk draft this recording came from:
	// "recovered" for a readable retained draft, "invalid" or
	// "inaccessible" for a damaged one that must not be overwritten.
	// It is session state only and is never persisted over the draft.
	Recovery      string `json:"-"`
	RecoveryError string `json:"-"`
	RecoveryPath  string `json:"-"`
}

func (r *studioAutomationRecording) damaged() bool {
	return r != nil && (r.Recovery == "invalid" || r.Recovery == "inaccessible")
}

func damagedAutomationRecording(state, relative string, err error) *studioAutomationRecording {
	return &studioAutomationRecording{
		Invalid: true, Points: []recordedAutomationPoint{},
		Recovery: state, RecoveryError: err.Error(), RecoveryPath: relative,
	}
}

func (r *studioAutomationRecording) damagedError() error {
	return fmt.Errorf("automation recovery draft is %s at %s (%s); archive or discard it before recording again, it has not been overwritten", r.Recovery, r.RecoveryPath, r.RecoveryError)
}

// automationPointCollinear reports whether b lies on the straight segment
// from a to c, within the tolerance recording has always used.
func automationPointCollinear(a, b, c recordedAutomationPoint) bool {
	if c.Tick <= a.Tick {
		return false
	}
	slope := a.Value + (c.Value-a.Value)*float64(b.Tick-a.Tick)/float64(c.Tick-a.Tick)
	return math.Abs(b.Value-slope) < 1e-9
}

// simplifyFinalizedAutomationPoints removes collinear points whose value
// and both neighbours can no longer change. The last point is the current
// tick and stays mutable until the transport advances, so a point is only
// decidable once its right neighbour is finalized (second from the end).
// The unsimplified tail stays in Points, and therefore in checkpoints, so
// a later value at the current tick can still rescue a peak.
func simplifyFinalizedAutomationPoints(points []recordedAutomationPoint) []recordedAutomationPoint {
	for len(points) >= 4 {
		n := len(points)
		a, b, c := points[n-4], points[n-3], points[n-2]
		if !automationPointCollinear(a, b, c) {
			break
		}
		points = append(points[:n-3], points[n-2:]...)
	}
	return points
}

// finalizeAutomationPoints simplifies the whole pass once its tail can no
// longer change (Keep, stop, loop termination), after repeated ticks have
// already been resolved by replacing the last point.
func finalizeAutomationPoints(points []recordedAutomationPoint) []recordedAutomationPoint {
	if len(points) < 3 {
		return points
	}
	out := make([]recordedAutomationPoint, 0, len(points))
	for _, p := range points {
		out = append(out, p)
		for len(out) >= 3 && automationPointCollinear(out[len(out)-3], out[len(out)-2], out[len(out)-1]) {
			out = append(out[:len(out)-2], out[len(out)-1])
		}
	}
	return out
}

func finalizeAutomationRecording(r *studioAutomationRecording) {
	if r != nil {
		r.Points = finalizeAutomationPoints(r.Points)
	}
}

func (s *studio) automationDraftRelative() string {
	return takejournal.Namespace(s.path) + "/automation-take.json"
}
func (s *studio) automationDraftPath() string {
	return filepath.Join(takeRoot(s.path), filepath.FromSlash(s.automationDraftRelative()))
}

func (s *studio) removeAutomationDraft() error {
	root, err := os.OpenRoot(takeRoot(s.path))
	if err != nil {
		return err
	}
	defer root.Close()
	err = root.Remove(s.automationDraftRelative())
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// archiveAutomationDraft renames the damaged recovery draft aside,
// preserving its bytes exactly, and returns its take-relative path. It
// never overwrites an existing archive.
func (s *studio) archiveAutomationDraft() (string, error) {
	root, err := os.OpenRoot(takeRoot(s.path))
	if err != nil {
		return "", err
	}
	defer root.Close()
	dir := filepath.ToSlash(filepath.Dir(s.automationDraftRelative()))
	for attempt := 0; attempt < 100; attempt++ {
		archived := fmt.Sprintf("%s/automation-take.damaged-%d.json", dir, time.Now().UnixNano())
		if _, err := root.Stat(archived); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return "", err
		}
		if err := root.Rename(s.automationDraftRelative(), archived); err != nil {
			return "", err
		}
		if err := takejournal.SyncDirectory(filepath.Dir(s.automationDraftPath())); err != nil {
			return "", err
		}
		return archived, nil
	}
	return "", fmt.Errorf("could not find a free name to archive the damaged automation draft")
}

func (s *studio) persistAutomationRecording(force bool) error {
	r := s.automationRecording
	if r.damaged() {
		return r.damagedError()
	}
	if r == nil || !force && time.Since(r.Written) < 250*time.Millisecond {
		return nil
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(takeRoot(s.path))
	if err != nil {
		return err
	}
	defer root.Close()
	if err = root.MkdirAll(filepath.Dir(s.automationDraftRelative()), 0700); err != nil {
		return err
	}
	temporary := fmt.Sprintf("%s/.automation-%s-%d.tmp", filepath.ToSlash(filepath.Dir(s.automationDraftRelative())), r.ID, time.Now().UnixNano())
	f, err := root.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(temporary)
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = root.Rename(temporary, s.automationDraftRelative()); err != nil {
		return err
	}
	if err = takejournal.SyncDirectory(filepath.Dir(s.automationDraftPath())); err != nil {
		return err
	}
	r.Written = time.Now()
	return nil
}

// restoreAutomationRecording loads a retained draft once per studio.
// A missing draft leaves no recording. A readable, valid draft is
// "recovered"; a draft that cannot be read is "inaccessible" and one
// that parses but fails validation (or does not parse) is "invalid".
// Damaged drafts become a placeholder recording so a new pass is blocked
// and the original bytes stay untouched until an explicit archive or
// discard succeeds; see automationRecordingCommand.
func (s *studio) restoreAutomationRecording() {
	if s.automationRecording != nil {
		return
	}
	relative := s.automationDraftRelative()
	if _, err := os.Stat(s.automationDraftPath()); err != nil {
		if os.IsNotExist(err) {
			return
		}
		s.automationRecording = damagedAutomationRecording("inaccessible", relative, err)
		return
	}
	root, err := os.OpenRoot(takeRoot(s.path))
	if err != nil {
		s.automationRecording = damagedAutomationRecording("inaccessible", relative, err)
		return
	}
	defer root.Close()
	f, err := root.Open(relative)
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		s.automationRecording = damagedAutomationRecording("inaccessible", relative, err)
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 256<<10+1))
	if err != nil {
		s.automationRecording = damagedAutomationRecording("inaccessible", relative, err)
		return
	}
	if len(data) > 256<<10 {
		s.automationRecording = damagedAutomationRecording("invalid", relative, fmt.Errorf("automation recovery draft exceeds %d bytes", 256<<10))
		return
	}
	invalid := func(err error) {
		s.automationRecording = damagedAutomationRecording("invalid", relative, err)
	}
	var draft studioAutomationRecording
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&draft); err != nil {
		invalid(err)
		return
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			err = fmt.Errorf("trailing data after automation recovery draft")
		}
		invalid(err)
		return
	}
	if len(draft.ID) != 32 || len(draft.Path) > 512 || len(draft.Points) > 1024 || draft.End < 0 {
		invalid(fmt.Errorf("automation recovery draft header is invalid"))
		return
	}
	previous := int64(-1)
	for _, pt := range draft.Points {
		if pt.Tick < 0 || pt.Tick <= previous || pt.Tick > draft.End || pt.Tick%240 != 0 || math.IsNaN(pt.Value) || math.IsInf(pt.Value, 0) {
			invalid(fmt.Errorf("automation recovery draft has an invalid point at tick %d", pt.Tick))
			return
		}
		previous = pt.Tick
	}
	if draft.Active && draft.Monitor {
		draft.Invalid = true
	}
	draft.Active = false
	draft.Recovery = "recovered"
	draft.RecoveryPath = relative
	s.automationRecording = &draft
}

func (s *studio) automationRecordingState(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.restoreAutomationRecording()
	if recording := s.automationRecording; recording != nil && recording.Active && !recording.Saving {
		state := s.transport.snapshot()
		if !state.Playing || recording.Epoch != 0 && state.MIDIClockEpoch != recording.Epoch || len(recording.Points) > 0 && automationTick(state, recording.End) < recording.Points[len(recording.Points)-1].Tick || recording.MonitorFollower != nil && recording.MonitorFollower.broken.Load() {
			recording.Active = false
			if recording.Monitor && s.captureID != "" {
				recording.Invalid = true
			}
			s.releaseAutomationMonitor(recording)
			// Stop (including loop termination detected here) finalizes
			// the tail before it is checkpointed as a retained draft.
			finalizeAutomationRecording(recording)
			if err := s.persistAutomationRecording(true); err != nil {
				studioJSON(w, 500, map[string]any{"error": err.Error()})
				return
			}
		}
	}
	var projected any
	recoveryState := "missing"
	recovery := map[string]any{"state": recoveryState, "path": s.automationDraftRelative()}
	if recording := s.automationRecording; recording != nil {
		state := "draft"
		switch {
		case recording.damaged():
			state = "damaged"
		case recording.Invalid:
			state = "invalid"
		case recording.Prepared:
			state = "prepared"
		case recording.Active:
			state = "capturing"
		}
		projected = struct {
			*studioAutomationRecording
			State         string `json:"state"`
			Recovery      string `json:"recovery,omitempty"`
			RecoveryError string `json:"recoveryError,omitempty"`
			RecoveryPath  string `json:"recoveryPath,omitempty"`
		}{recording, state, recording.Recovery, recording.RecoveryError, recording.RecoveryPath}
		switch {
		case recording.damaged():
			recoveryState = recording.Recovery
		case recording.Active:
			recoveryState = "active"
		default:
			recoveryState = "recovered"
		}
		recovery["state"] = recoveryState
		if recording.RecoveryError != "" {
			recovery["error"] = recording.RecoveryError
		}
		if recording.damaged() {
			recovery["actions"] = []string{"archive-recovery", "discard"}
		}
	}
	studioJSON(w, 200, map[string]any{"recording": projected, "recovery": recovery})
}

// automationTick is the song tick of a transport snapshot, capped at the song
// end. The snapshot decodes its bar and step on the playing score's meter map,
// which can differ from the file's while an edit is pending.
func automationTick(state transportSnapshot, end int64) int64 {
	return min(end, max(int64(0), state.Tick))
}

func (s *studio) automationRecordingCommand(w http.ResponseWriter, r *http.Request) {
	request, ok := studioRequest(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	s.restoreAutomationRecording()
	fail := func(status int, err error) {
		body := map[string]any{"error": err.Error(), "retained": true}
		if rec := s.automationRecording; rec.damaged() {
			body["recovery"] = rec.Recovery
			body["recoveryError"] = rec.RecoveryError
			body["recoveryPath"] = rec.RecoveryPath
		}
		s.mu.Unlock()
		studioJSON(w, status, body)
	}
	var value struct {
		Number  float64 `json:"number"`
		Replace bool    `json:"replace"`
		Monitor bool    `json:"monitor"`
	}
	if len(request.Value) > 0 && json.Unmarshal(request.Value, &value) != nil {
		fail(400, fmt.Errorf("choose an automation value"))
		return
	}
	if request.Action == "start" || request.Action == "prepare" {
		preparing := request.Action == "prepare"
		if s.automationRecording != nil {
			if s.automationRecording.damaged() {
				fail(409, s.automationRecording.damagedError())
				return
			}
			fail(409, fmt.Errorf("keep or discard the retained automation take first"))
			return
		}
		if preparing && (!value.Monitor || s.captureID != "") {
			fail(409, fmt.Errorf("prepare live amp Write before arming or recording audio"))
			return
		}
		if !preparing && value.Monitor {
			fail(409, fmt.Errorf("prepare live amp Write before starting the audio take"))
			return
		}
		if s.captureID != "" && (s.captureRecorder == nil || !s.captureRecorder.Snapshot().Recording) {
			fail(409, fmt.Errorf("start the audio take before recording automation"))
			return
		}
		source, err := os.ReadFile(s.path)
		if err != nil || studioRevision(source) != request.Revision || request.SourceRevision == "" {
			fail(409, fmt.Errorf("refresh Studio before recording automation"))
			return
		}
		if err = checkStudioSourceRevision(s.path, request.SourceRevision); err != nil {
			fail(409, err)
			return
		}
		p, err := compileStudioSource(s.path, source)
		if err != nil {
			fail(422, err)
			return
		}
		if p.Edition < 2 {
			fail(422, fmt.Errorf("recorded automation requires a Cicada 2 project"))
			return
		}
		resolved, err := project.ResolveParameterPath(p, request.Path)
		if err != nil || !resolved.Descriptor.Live || !resolved.Descriptor.Automatable || resolved.Descriptor.Curve == "toggle" || resolved.Descriptor.Unit == "enum" {
			fail(422, fmt.Errorf("choose a live numeric automation parameter"))
			return
		}
		state := s.transport.snapshot()
		if !preparing && (!state.Playing || state.BrowserPlaying) {
			fail(409, fmt.Errorf("play the song with the native engine before recording movements"))
			return
		}
		initial := 0.
		hasInitial := false
		for _, a := range project.ParamAddresses(p) {
			if a.Address == request.Path {
				if n, ok := a.Value.(float64); ok {
					initial = n
					hasInitial = true
				}
			}
		}
		end := studioArrangementEnd(p)
		tick := automationTick(state, end)
		for _, lane := range p.Automation {
			if project.SameParameterPath(p, lane.Path, request.Path) {
				if !value.Replace {
					fail(409, fmt.Errorf("this parameter has a curve; enable Replace saved curve to record a replacement"))
					return
				}
				if v, ok := project.AutomationValue(p, lane, tick); ok {
					initial = v
					hasInitial = true
				}
			}
		}
		if err = s.openTakes(); err != nil {
			fail(409, err)
			return
		}
		var id [16]byte
		if _, err = rand.Read(id[:]); err != nil {
			fail(500, err)
			return
		}
		s.automationRecording = &studioAutomationRecording{ID: hex.EncodeToString(id[:]), Path: request.Path, Revision: request.Revision, SourceRevision: request.SourceRevision, CaptureID: s.captureID, Unit: resolved.Descriptor.Unit, Active: true, End: end, Epoch: state.MIDIClockEpoch, Project: p}
		if hasInitial {
			s.automationRecording.Points = []recordedAutomationPoint{{tick, initial}}
		}
		if preparing {
			if !strings.HasSuffix(request.Path, ".amp_drive") && !strings.HasSuffix(request.Path, ".amp_tone") && !strings.HasSuffix(request.Path, ".amp_output") {
				s.automationRecording = nil
				fail(422, fmt.Errorf("choose an audio track's amp Drive, Tone, or Output"))
				return
			}
			trackID := strings.Split(request.Path, ".")[0]
			valid := false
			for _, track := range p.Tracks {
				if track.ID == trackID && track.Kind == "audio" {
					valid = true
				}
			}
			if !valid {
				s.automationRecording = nil
				fail(422, fmt.Errorf("choose an audio track's amp parameter"))
				return
			}
			s.automationRecording.Monitor, s.automationRecording.Prepared, s.automationRecording.Active = true, true, false
		}
		if err = s.persistAutomationRecording(true); err != nil {
			s.releaseAutomationMonitor(s.automationRecording)
			s.automationRecording = nil
			fail(500, err)
			return
		}
		s.mu.Unlock()
		studioJSON(w, 200, map[string]any{"ok": true})
		return
	}
	if damaged := s.automationRecording; damaged.damaged() {
		switch request.Action {
		case "archive-recovery":
			archived, err := s.archiveAutomationDraft()
			if err != nil {
				fail(500, err)
				return
			}
			s.automationRecording = nil
			s.mu.Unlock()
			studioJSON(w, 200, map[string]any{"ok": true, "archived": archived, "recoveryPath": damaged.RecoveryPath})
			return
		case "discard":
			if err := s.removeAutomationDraft(); err != nil && !os.IsNotExist(err) {
				fail(500, err)
				return
			}
			s.automationRecording = nil
			s.mu.Unlock()
			studioJSON(w, 200, map[string]any{"ok": true, "recoveryPath": damaged.RecoveryPath})
			return
		default:
			fail(409, damaged.damagedError())
			return
		}
	}
	recording := s.automationRecording
	if recording == nil || request.Name != recording.ID || recording.Saving {
		fail(409, fmt.Errorf("automation take changed; refresh the recording controls"))
		return
	}
	switch request.Action {
	case "value":
		state := s.transport.snapshot()
		if recording.Epoch == 0 {
			recording.Epoch = state.MIDIClockEpoch
		}
		if !recording.Active {
			fail(409, fmt.Errorf("this pass has ended; keep or discard its movements"))
			return
		}
		if !state.Playing || state.MIDIClockEpoch != recording.Epoch || recording.MonitorFollower != nil && recording.MonitorFollower.broken.Load() {
			recording.Active = false
			if recording.Monitor && s.captureID != "" {
				recording.Invalid = true
			}
			s.releaseAutomationMonitor(recording)
			finalizeAutomationRecording(recording)
			_ = s.persistAutomationRecording(true)
			fail(409, fmt.Errorf("playback changed; keep or discard this automation pass"))
			return
		}
		tick := automationTick(state, recording.End)
		if len(recording.Points) > 0 && tick < recording.Points[len(recording.Points)-1].Tick {
			recording.Active = false
			if recording.Monitor && s.captureID != "" {
				recording.Invalid = true
			}
			s.releaseAutomationMonitor(recording)
			finalizeAutomationRecording(recording)
			_ = s.persistAutomationRecording(true)
			fail(409, fmt.Errorf("loop or seek ended this pass; keep or discard its movements"))
			return
		}
		if len(recording.Points) == 1024 && tick > recording.Points[len(recording.Points)-1].Tick {
			recording.Active = false
			// A bound pass keeps its last preview audible until capture ends;
			// do not apply a 1025th value that cannot be saved.
			finalizeAutomationRecording(recording)
			_ = s.persistAutomationRecording(true)
			fail(422, fmt.Errorf("automation take is full; finish recording before keeping this pass"))
			return
		}
		if err := s.applyProjectControlPreview(recording.Project, audioClientMessage{Type: "param", Address: recording.Path, Value: json.RawMessage(strconv.FormatFloat(value.Number, 'g', -1, 64))}, &recording.Preview); err != nil {
			fail(422, err)
			return
		}
		point := recordedAutomationPoint{tick, value.Number}
		if len(recording.Points) > 0 && tick == recording.Points[len(recording.Points)-1].Tick {
			recording.Points[len(recording.Points)-1] = point
		} else {
			recording.Points = append(recording.Points, point)
			// Remove exact constant/straight runs without changing their
			// curve, but only among finalized points: the new last point
			// is the current tick and may still be replaced by another
			// value at the same tick, which could rescue a peak that a
			// straight run through the old value would have removed.
			recording.Points = simplifyFinalizedAutomationPoints(recording.Points)
		}
		if err := s.persistAutomationRecording(false); err != nil {
			fail(500, err)
			return
		}
		s.mu.Unlock()
		studioJSON(w, 200, map[string]any{"ok": true})
		return
	case "discard":
		if err := s.removeAutomationDraft(); err != nil && !os.IsNotExist(err) {
			fail(500, err)
			return
		}
		releaseAutomationPreview(recording.Preview)
		s.releaseAutomationMonitor(recording)
		s.automationRecording = nil
		s.mu.Unlock()
		studioJSON(w, 200, map[string]any{"ok": true})
		return
	case "keep":
		if recording.Prepared {
			fail(409, fmt.Errorf("start the prepared recording or discard this preparation"))
			return
		}
		if recording.Invalid {
			fail(409, fmt.Errorf("the input monitor or playback changed during this pass; discard it before recording again"))
			return
		}
		if s.captureID != "" {
			fail(409, fmt.Errorf("finish the audio take before keeping automation"))
			return
		}
		recording.Active = false
		s.releaseAutomationMonitor(recording)
		// Keep finalizes the tail: repeated ticks are already resolved,
		// so the whole pass can now be simplified against its final
		// values without losing a peak at the last recorded tick.
		finalizeAutomationRecording(recording)
		if err := s.persistAutomationRecording(true); err != nil {
			fail(500, err)
			return
		}
		if recording.Project == nil {
			source, err := os.ReadFile(s.path)
			if err != nil {
				fail(422, err)
				return
			}
			recording.Project, err = compileStudioSource(s.path, source)
			if err != nil {
				fail(422, err)
				return
			}
		}
		var intents []edits.Intent
		for _, lane := range recording.Project.Automation {
			if project.SameParameterPath(recording.Project, lane.Path, recording.Path) {
				for _, point := range lane.Points {
					intents = append(intents, &edits.RemoveAutomationPoint{Entity: edits.EntityID("param:" + recording.Path), At: listeningPosition(recording.Project.MeterMap(), point.Tick)})
				}
			}
		}
		for _, point := range recording.Points {
			intents = append(intents, &edits.SetAutomationPoint{Entity: edits.EntityID("param:" + recording.Path), At: listeningPosition(recording.Project.MeterMap(), point.Tick), Value: strconv.FormatFloat(point.Value, 'g', -1, 64) + automationRecordUnit(recording.Unit), Shape: "linear"})
		}
		recording.Saving = true
		request.Revision, request.SourceRevision, request.Label = recording.Revision, recording.SourceRevision, "Record automation · "+recording.Path
		s.mu.Unlock()
		receipt := &studioRecordingResponse{ResponseWriter: w}
		s.applyPreparedIntents(receipt, request, edits.Envelope{Intents: intents}, edits.ParamWriterAuto, nil, nil, nil)
		s.mu.Lock()
		defer s.mu.Unlock()
		recording.Saving = false
		if receipt.status == 200 && s.automationRecording == recording {
			releaseAutomationPreview(recording.Preview)
			s.automationRecording = nil
			_ = s.removeAutomationDraft()
		}
		return
	default:
		fail(400, fmt.Errorf("choose start, value, keep, discard or archive-recovery"))
		return
	}
}

func automationRecordUnit(unit string) string {
	switch unit {
	case "db", "dB":
		return "dB"
	case "hz", "Hz":
		return "Hz"
	case "ms":
		return "ms"
	}
	return ""
}
