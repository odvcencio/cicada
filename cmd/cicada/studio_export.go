package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/render"
)

type studioExportRequest struct {
	ProjectDir     string  `json:"-"`
	Revision       string  `json:"revision,omitempty"`
	SourceRevision string  `json:"source_revision,omitempty"`
	TargetLUFS     float64 `json:"target_lufs"`
	TruePeakMax    float64 `json:"true_peak_max"`
	Tolerance      float64 `json:"tolerance"`
	Rate           int     `json:"rate"`
	Bits           int     `json:"bits"`
	Jobs           int     `json:"-"`
}

type studioExportStatus struct {
	// ID names the current or most recent job; every start gets a new one.
	// ArtifactID names the downloadable delivery, which stays the previous
	// job's while a replacement renders or after it fails.
	ID                    string `json:"id"`
	ArtifactID            string `json:"artifact_id,omitempty"`
	Revision              string `json:"revision"`
	SourceRevision        string `json:"source_revision,omitempty"`
	JobSourceRevision     string `json:"job_source_revision,omitempty"`
	CurrentSourceRevision string `json:"current_source_revision,omitempty"`
	State                 string `json:"state"`
	// Path is the controller-owned private artifact path, never the friendly
	// download name; FileName is the name published at download time.
	Path          string              `json:"path"`
	FileName      string              `json:"file_name,omitempty"`
	ArtifactState string              `json:"artifact_state,omitempty"`
	Downloadable  bool                `json:"downloadable,omitempty"`
	TargetLUFS    float64             `json:"target_lufs,omitempty"`
	Pass          int                 `json:"pass,omitempty"`
	PassLimit     int                 `json:"pass_limit,omitempty"`
	Report        *loudnessFileReport `json:"report,omitempty"`
	Error         string              `json:"error"`
}

// The artifact fields describe the last completed delivery. They survive a
// later queued, running, or failed job and are replaced only when a new
// delivery succeeds; artifactPath is then the only file the controller may
// retire, because it created it in a private per-job directory.
type studioExportController struct {
	mu            sync.Mutex
	active        bool
	sequence      uint64
	status        studioExportStatus
	artifactID    string
	artifactPath  string
	artifactState string
	artifactName  string
	artifactOwned bool
	render        func(*notation.Score, string, render.Options, renderTargetOptions, func(int)) (loudnessFileReport, error)
}

func newStudioExportController() *studioExportController {
	return &studioExportController{
		status: studioExportStatus{State: "idle"}, render: renderStudioLoudnessFileReport,
	}
}

func (c *studioExportController) snapshot() studioExportStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	status := c.status
	if c.artifactID != "" {
		status.ArtifactID = c.artifactID
		status.Path = c.artifactPath
		status.FileName = c.artifactName
		status.ArtifactState = c.artifactState
		status.Downloadable = true
	} else if status.State == "succeeded" || status.State == "shortfall" {
		// A completed status seeded without going through start has no owned
		// artifact record; describe it as its own downloadable delivery.
		status.ArtifactState = status.State
		status.Downloadable = status.ID != "" && status.Path != ""
		if status.Downloadable {
			status.ArtifactID = status.ID
		}
		if status.FileName == "" {
			status.FileName = filepath.Base(status.Path)
		}
	}
	return status
}

// completedArtifactLocked returns the downloadable delivery identity. It
// trusts only the controller's own artifact record, or a completed status
// in its final state, never a filename a caller supplied.
func (c *studioExportController) completedArtifactLocked() (id, path, name, state string, ok bool) {
	if c.artifactID != "" {
		return c.artifactID, c.artifactPath, c.artifactName, c.artifactState, true
	}
	if c.status.ID != "" && c.status.Path != "" &&
		(c.status.State == "succeeded" || c.status.State == "shortfall") {
		name = c.status.FileName
		if name == "" {
			name = filepath.Base(c.status.Path)
		}
		return c.status.ID, c.status.Path, name, c.status.State, true
	}
	return "", "", "", "", false
}

// adoptCompletedLocked promotes a completed status seeded without start
// (its file is not controller-owned) to the retained artifact, so a new job
// does not discard its identity before the replacement succeeds.
func (c *studioExportController) adoptCompletedLocked() {
	if c.artifactID != "" {
		return
	}
	id, path, name, state, ok := c.completedArtifactLocked()
	if !ok {
		return
	}
	c.artifactID, c.artifactPath, c.artifactName, c.artifactState = id, path, name, state
	c.artifactOwned = false
}

// start launches a job rendering into a private per-job directory inside
// the exports folder. path supplies only the friendly download name and
// that folder; the renderer never writes to either the friendly path or
// its shortfall sibling, so files there that this controller did not
// create are never touched. The previous completed artifact (if any)
// stays downloadable until this job publishes a replacement.
func (c *studioExportController) start(score *notation.Score, path string, request studioExportRequest) bool {
	c.mu.Lock()
	if c.active {
		c.mu.Unlock()
		return false
	}
	c.active = true
	c.sequence++
	sequence := c.sequence
	c.adoptCompletedLocked()
	jobID := rand.Text()
	friendlyName := filepath.Base(path)
	exportsDir := filepath.Dir(path)
	if c.artifactID != "" {
		// Keep the completed delivery's identity and report; only the
		// job state and its source revision describe the new attempt.
		c.status.ID = jobID
		c.status.State = "queued"
		c.status.Error = ""
		c.status.Pass = 0
		c.status.JobSourceRevision = request.SourceRevision
	} else {
		c.status = studioExportStatus{
			ID: jobID, Revision: request.Revision, SourceRevision: request.SourceRevision,
			JobSourceRevision: request.SourceRevision, State: "queued",
			FileName: friendlyName, TargetLUFS: request.TargetLUFS, PassLimit: loudnessPassLimit,
		}
	}
	runner := c.render
	c.mu.Unlock()

	options := render.Options{AssetRoot: request.ProjectDir, AssetDir: request.ProjectDir, SampleRate: request.Rate, Bits: request.Bits, TailSec: 3, Jobs: request.Jobs}
	target := renderTargetOptions{LoudnessTarget: request.TargetLUFS, TruePeakMaxDBTP: request.TruePeakMax, Tolerance: request.Tolerance}
	go func() {
		c.update(sequence, func(status *studioExportStatus) { status.State = "rendering" })
		if err := os.MkdirAll(exportsDir, 0755); err != nil {
			c.fail(sequence, nil, err)
			return
		}
		stage, err := os.MkdirTemp(exportsDir, ".cicada-export-*")
		if err != nil {
			c.fail(sequence, nil, err)
			return
		}
		targetPath := filepath.Join(stage, "export.wav")
		report, err := runner(score, targetPath, options, target, func(pass int) {
			c.update(sequence, func(status *studioExportStatus) { status.Pass = pass })
		})
		if err == nil {
			c.publish(sequence, request, friendlyName, targetPath, "succeeded", &report, nil)
			return
		}
		var shortfall *loudnessShortfallError
		if errors.As(err, &shortfall) {
			// The renderer wrote its best pass beside the target inside
			// this job's private directory; publish that shortfall file.
			c.publish(sequence, request, friendlyName, studioShortfallPath(targetPath), "shortfall", &report, err)
			return
		}
		_ = os.RemoveAll(stage)
		c.fail(sequence, &report, err)
	}()
	return true
}

func (c *studioExportController) update(sequence uint64, update func(*studioExportStatus)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if sequence == c.sequence {
		update(&c.status)
	}
}

// publish installs a completed artifact (a success or a shortfall render)
// as the downloadable delivery, then retires the previous controller-owned
// artifact. An already-open download keeps its file handle.
func (c *studioExportController) publish(sequence uint64, request studioExportRequest, friendlyName, artifactPath, state string, report *loudnessFileReport, publishErr error) {
	c.mu.Lock()
	if sequence != c.sequence {
		c.mu.Unlock()
		_ = os.RemoveAll(filepath.Dir(artifactPath))
		return
	}
	previousPath, previousOwned := "", false
	if c.artifactID != "" {
		previousPath, previousOwned = c.artifactPath, c.artifactOwned
	}
	name := friendlyName
	if state == "shortfall" {
		name = studioShortfallName(friendlyName)
	}
	// The delivery keeps the identity of the job that produced it.
	id := c.status.ID
	c.artifactID, c.artifactPath, c.artifactState, c.artifactName, c.artifactOwned = id, artifactPath, state, name, true
	status := studioExportStatus{
		ID: id, ArtifactID: id, Revision: request.Revision, SourceRevision: request.SourceRevision,
		JobSourceRevision: request.SourceRevision, State: state, Path: artifactPath,
		FileName: name, ArtifactState: state, Downloadable: true,
		TargetLUFS: request.TargetLUFS, PassLimit: loudnessPassLimit,
	}
	if publishErr != nil {
		status.Error = publishErr.Error()
	}
	if report != nil && report.Passes > 0 {
		status.Report = report
		status.Pass = report.Passes
	}
	c.status = status
	c.active = false
	c.mu.Unlock()
	removeOwnedArtifact(previousPath, previousOwned)
}

// fail ends a job without a new delivery. The previous completed artifact,
// if any, remains the downloadable delivery with its identity and report.
func (c *studioExportController) fail(sequence uint64, report *loudnessFileReport, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if sequence != c.sequence {
		return
	}
	c.active = false
	c.status.State = "failed"
	c.status.Error = err.Error()
	if c.artifactID == "" && report != nil && report.Passes > 0 {
		c.status.Report = report
		c.status.Pass = report.Passes
	}
}

// removeOwnedArtifact removes only a file this controller created inside
// its own per-job directory, and that directory when it has emptied. It
// never follows from a filename alone.
func removeOwnedArtifact(path string, owned bool) {
	if !owned || path == "" {
		return
	}
	_ = os.Remove(path)
	_ = os.Remove(filepath.Dir(path))
}

func (s *studio) exportStatus(w http.ResponseWriter, _ *http.Request) {
	studioJSON(w, http.StatusOK, s.exportSnapshot())
}

func (s *studio) exportSnapshot() studioExportStatus {
	status := s.exports.snapshot()
	if status.ID == "" && status.JobSourceRevision == "" {
		return status
	}
	// Load score files and library pins without compiling the engine on each
	// progress poll. A missing source must not hide an otherwise completed
	// render or imply that it matches the saved score.
	if revision, err := project.ReadScoreRevision(s.path); err == nil {
		status.CurrentSourceRevision = revision
	}
	return status
}

// A client supplies an opaque completed job ID, never a filesystem path.
// The last completed delivery stays downloadable while a replacement runs
// or after it fails; it is replaced only by a successful new delivery.
// The friendly filename is published here, at download time.
func (s *studio) exportFile(w http.ResponseWriter, r *http.Request) {
	c := s.exports
	c.mu.Lock()
	id, path, name, _, ok := c.completedArtifactLocked()
	if !ok || r.PathValue("id") == "" || r.PathValue("id") != id {
		c.mu.Unlock()
		studioJSON(w, http.StatusConflict, map[string]string{"error": "this render is unavailable; refresh Export for the current completed job"})
		return
	}
	file, err := os.Open(path)
	c.mu.Unlock()
	if err != nil {
		studioJSON(w, http.StatusNotFound, map[string]string{"error": "the rendered WAV is no longer on disk"})
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		studioJSON(w, http.StatusNotFound, map[string]string{"error": "rendered WAV is unavailable"})
		return
	}
	if name == "" {
		name = filepath.Base(path)
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	http.ServeContent(w, r, name, info.ModTime(), file)
}

func (s *studio) startExport(w http.ResponseWriter, r *http.Request) {
	if !studioSameOrigin(r) {
		studioJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin exports are not allowed"})
		return
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		studioJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "expected JSON"})
		return
	}
	var input studioExportRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		studioJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		studioJSON(w, http.StatusBadRequest, map[string]string{"error": "expected one JSON request"})
		return
	}
	if err := validateStudioExportRequest(input); err != nil {
		studioJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	inspection, err := inspectScore(s.path)
	if err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		return
	}
	if input.Revision != "" && input.Revision != studioRevision(inspection.source) {
		studioJSON(w, http.StatusConflict, map[string]string{"error": "score changed; reload before rendering"})
		return
	}
	sourceRevision := inspection.sources.ScoreRevision()
	if input.SourceRevision != "" && input.SourceRevision != sourceRevision {
		studioJSON(w, http.StatusConflict, map[string]string{"error": "Saved score files or libraries changed. Refresh Studio before rendering again."})
		return
	}
	if hasDiagnosticErrors(inspection.diagnostics) {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": diagnosticError(inspection.diagnostics).Error()})
		return
	}
	input.Revision = studioRevision(inspection.source)
	input.SourceRevision = sourceRevision
	input.ProjectDir = inspection.root(s.path)
	input.Jobs = studioExportJobs(s)
	targetText := studioTargetFilename(input.TargetLUFS)
	scoreName := strings.TrimSuffix(filepath.Base(s.path), filepath.Ext(s.path))
	path := filepath.Join(filepath.Dir(s.path), "exports", scoreName+"-"+targetText+"LUFS.wav")
	if !s.exports.start(inspection.score, path, input) {
		studioJSON(w, http.StatusConflict, map[string]any{"error": "an export is already running", "job": s.exportSnapshot()})
		return
	}
	studioJSON(w, http.StatusAccepted, s.exportSnapshot())
}

func studioExportJobs(s *studio) int {
	if s == nil {
		return 0
	}
	transportBusy := false
	if s.transport != nil {
		t := s.transport
		t.mu.Lock()
		transportBusy = t.playing || t.browserPlaying || t.monitorWrite || t.audio != nil && t.audio.Armed()
		t.mu.Unlock()
	}
	s.mu.Lock()
	captureBusy := s.captureID != "" || s.captureInstrument || s.automationRecording != nil || s.vocalLoop != nil
	if s.captureRecorder != nil {
		captureBusy = captureBusy || s.captureRecorder.Snapshot().Recording
	}
	s.mu.Unlock()
	if transportBusy || captureBusy {
		return 0
	}
	return render.AutoJobs
}

func studioTargetFilename(target float64) string {
	if target == 0 {
		return "0"
	}
	value := strconv.FormatFloat(math.Abs(target), 'f', -1, 64)
	if target < 0 {
		return "minus" + value
	}
	return "plus" + value
}

func studioShortfallPath(path string) string {
	extension := filepath.Ext(path)
	return strings.TrimSuffix(path, extension) + "-shortfall" + extension
}

// studioShortfallName derives the friendly shortfall download name from the
// friendly success name; it is a label for download time, never a file path
// the controller reads, writes, or removes.
func studioShortfallName(name string) string {
	extension := filepath.Ext(name)
	base := strings.TrimSuffix(name, extension)
	if strings.HasSuffix(base, "-shortfall") {
		return name
	}
	return base + "-shortfall" + extension
}

func validateStudioExportRequest(request studioExportRequest) error {
	if math.IsNaN(request.TargetLUFS) || math.IsInf(request.TargetLUFS, 0) || request.TargetLUFS < -70 || request.TargetLUFS > 0 {
		return fmt.Errorf("target_lufs must be between -70 and 0 LUFS")
	}
	if math.IsNaN(request.TruePeakMax) || math.IsInf(request.TruePeakMax, 0) || request.TruePeakMax < -24 || request.TruePeakMax > 0 {
		return fmt.Errorf("true_peak_max must be between -24 and 0 dBTP")
	}
	if math.IsNaN(request.Tolerance) || math.IsInf(request.Tolerance, 0) || request.Tolerance < 0 || request.Tolerance > 10 {
		return fmt.Errorf("tolerance must be between 0 and 10 LU")
	}
	if request.Rate != 44_100 && request.Rate != 48_000 && request.Rate != 96_000 {
		return fmt.Errorf("rate must be 44100, 48000, or 96000 Hz")
	}
	if request.Bits != 16 && request.Bits != 24 && request.Bits != 32 {
		return fmt.Errorf("bits must be 16, 24, or 32")
	}
	return nil
}
