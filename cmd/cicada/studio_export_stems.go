package main

import (
	"archive/zip"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/render"
)

const studioStemsFormat = "stereo float32 WAV"
const studioStemsTailSeconds = 3

type studioStemsExportRequest struct {
	Revision       string `json:"revision"`
	SourceRevision string `json:"source_revision"`
	Rate           int    `json:"rate"`
	Jobs           int    `json:"-"`
}

// Artifact fields describe the last successful delivery, even while a new
// attempt is running or has failed. An ID is never reassigned to other bytes.
type studioStemsExportStatus struct {
	ID                    string `json:"id"`
	Revision              string `json:"revision"`
	SourceRevision        string `json:"source_revision"`
	CurrentSourceRevision string `json:"current_source_revision"`
	JobSourceRevision     string `json:"job_source_revision"`
	State                 string `json:"state"`
	Error                 string `json:"error"`
	Tracks                int    `json:"tracks"`
	Files                 int    `json:"files"` // WAV files in the ZIP; the ZIP also contains manifest.json.
	// Returns, ExtraReturns, and GroupBuses are derived from the completed
	// manifest and ZIP contents, never estimated from the track count.
	Returns        []string             `json:"returns,omitempty"`
	ExtraReturns   []string             `json:"extra_returns,omitempty"`
	GroupBuses     []studioStemGroupBus `json:"group_buses,omitempty"`
	Reconstruction string               `json:"reconstruction,omitempty"`
	Rate           int                  `json:"rate"`
	Frames         int64                `json:"frames"`
	TailSeconds    int                  `json:"tail_seconds"`
	Format         string               `json:"format"`
}

// studioStemGroupBus describes one processed group-bus stem in a delivery.
type studioStemGroupBus struct {
	ID         string `json:"id"`
	File       string `json:"file"`
	Out        string `json:"out"`
	HasInserts bool   `json:"has_inserts,omitempty"`
	HasSends   bool   `json:"has_sends,omitempty"`
}

// studioStemsDelivery is what the finished ZIP actually contains, read back
// from the packaged archive and its manifest.json.
type studioStemsDelivery struct {
	Files          int
	Tracks         int
	Returns        []string
	ExtraReturns   []string
	GroupBuses     []studioStemGroupBus
	Reconstruction string
}

type studioStemsExportController struct {
	mu     sync.Mutex
	active bool
	status studioStemsExportStatus
	path   string
	render func(*notation.Score, render.Options, string) (render.Report, error)
}

func (c *studioStemsExportController) snapshot() studioStemsExportStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	status := c.status
	if status.State == "" {
		status.State = "idle"
	}
	status.Format = studioStemsFormat
	status.TailSeconds = studioStemsTailSeconds
	return status
}

func (s *studio) stemsExportStatus(w http.ResponseWriter, _ *http.Request) {
	studioJSON(w, http.StatusOK, s.stemsExportSnapshot())
}

func (s *studio) stemsExportSnapshot() studioStemsExportStatus {
	status := s.stemsExport.snapshot()
	if status.ID != "" || status.JobSourceRevision != "" {
		status.CurrentSourceRevision, _ = project.ReadScoreRevision(s.path)
	}
	return status
}

func (s *studio) startStemsExport(w http.ResponseWriter, r *http.Request) {
	if !studioSameOrigin(r) {
		studioJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin exports are not allowed"})
		return
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		studioJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "expected JSON"})
		return
	}
	var input studioStemsExportRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	err := decoder.Decode(&input)
	var extra any
	if err != nil || decoder.Decode(&extra) != io.EOF || input.SourceRevision == "" {
		studioJSON(w, http.StatusBadRequest, map[string]string{"error": "Refresh Studio to load the saved song before exporting stems."})
		return
	}
	if input.Rate != 44_100 && input.Rate != 48_000 && input.Rate != 96_000 {
		studioJSON(w, http.StatusBadRequest, map[string]string{"error": "rate must be 44100, 48000, or 96000 Hz"})
		return
	}
	inspection, err := inspectScore(s.path)
	if err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		return
	}
	if input.SourceRevision != inspection.sources.ScoreRevision() || input.Revision != "" && input.Revision != studioRevision(inspection.source) {
		studioJSON(w, http.StatusConflict, map[string]string{"error": "Saved score files or libraries changed. Refresh Studio before exporting stems again."})
		return
	}
	if hasDiagnosticErrors(inspection.diagnostics) {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": diagnosticError(inspection.diagnostics).Error()})
		return
	}
	input.Revision = studioRevision(inspection.source)
	input.Jobs = studioExportJobs(s)
	if !s.stemsExport.start(inspection.score, s.path, input, len(inspection.semantic.Tracks)) {
		studioJSON(w, http.StatusConflict, map[string]string{"error": "Stems are already being exported. Wait for the current job to finish."})
		return
	}
	studioJSON(w, http.StatusAccepted, s.stemsExportSnapshot())
}

func (c *studioStemsExportController) start(score *notation.Score, scorePath string, request studioStemsExportRequest, tracks int) bool {
	c.mu.Lock()
	if c.active {
		c.mu.Unlock()
		return false
	}
	c.active = true
	c.status.State, c.status.Error = "queued", ""
	c.status.JobSourceRevision = request.SourceRevision
	runner := c.render
	if runner == nil {
		runner = render.Stems
	}
	c.mu.Unlock()

	go func() {
		path, report, delivery, err := c.deliver(score, scorePath, request, runner)
		c.mu.Lock()
		defer c.mu.Unlock()
		c.active = false
		if err != nil {
			c.status.State, c.status.Error = "failed", err.Error()
			return
		}
		previousPath := c.path
		c.path = path
		trackCount := tracks
		if delivery.Tracks > 0 {
			trackCount = delivery.Tracks
		}
		c.status = studioStemsExportStatus{
			ID:       strings.TrimSuffix(filepath.Base(path), ".zip"),
			Revision: request.Revision, SourceRevision: request.SourceRevision, JobSourceRevision: request.SourceRevision,
			State: "succeeded", Tracks: trackCount, Files: delivery.Files,
			Returns: delivery.Returns, ExtraReturns: delivery.ExtraReturns,
			GroupBuses: delivery.GroupBuses, Reconstruction: delivery.Reconstruction,
			Rate: report.SampleRate, Frames: report.Frames,
			Format: studioStemsFormat, TailSeconds: studioStemsTailSeconds,
		}
		// Only retire the exact previous archive this controller published, and
		// only after its replacement is complete. An already-open download keeps
		// its file handle. Windows may refuse to unlink it until that download
		// closes; retain that file rather than failing the new delivery.
		if previousPath != "" && previousPath != path {
			_ = os.Remove(previousPath)
		}
	}()
	return true
}

func (c *studioStemsExportController) deliver(score *notation.Score, scorePath string, request studioStemsExportRequest, runner func(*notation.Score, render.Options, string) (render.Report, error)) (string, render.Report, studioStemsDelivery, error) {
	var report render.Report
	// Audio and sampler packs resolve from the project folder; the archive goes
	// beside the score that Studio has open.
	root, err := studioProjectRoot(scorePath)
	if err != nil {
		return "", report, studioStemsDelivery{}, err
	}
	output := filepath.Join(filepath.Dir(scorePath), "exports")
	if err := os.MkdirAll(output, 0755); err != nil {
		return "", report, studioStemsDelivery{}, err
	}
	stage, err := os.MkdirTemp(output, ".cicada-stems-export-*")
	if err != nil {
		return "", report, studioStemsDelivery{}, err
	}
	defer os.RemoveAll(stage)
	c.mu.Lock()
	c.status.State = "rendering"
	c.mu.Unlock()
	dir := filepath.Join(stage, "stems")
	// Tracks and returns retain their authored processing and levels. There is
	// no independent normalization, dither, or loudness targeting per stem.
	options := render.Options{AssetRoot: root, AssetDir: root, SampleRate: request.Rate, Bits: 32, TailSec: studioStemsTailSeconds, Jobs: request.Jobs}
	report, err = runner(score, options, dir)
	if err != nil {
		return "", report, studioStemsDelivery{}, err
	}
	c.mu.Lock()
	c.status.State = "packaging"
	c.mu.Unlock()
	archive := filepath.Join(stage, "delivery.zip")
	if err := studioZipStems(dir, archive); err != nil {
		return "", report, studioStemsDelivery{}, err
	}
	// Counts, returns, and group routing come from the packaged ZIP and the
	// manifest inside it, so the status can never promise files the
	// renderer did not write (extra returns, group buses) or vice versa.
	delivery, err := studioStemsInfo(archive)
	if err != nil {
		return "", report, studioStemsDelivery{}, err
	}
	// The random delivery name is independent of user input and previous files.
	// Publishing never overwrites an unrelated file in the exports directory.
	path := filepath.Join(output, "stems-"+rand.Text()+".zip")
	if err := os.Rename(archive, path); err != nil {
		return "", report, studioStemsDelivery{}, err
	}
	return path, report, delivery, nil
}

// studioStemManifest mirrors the routing fields of the renderer's
// manifest.json (render/stems.go, version 2). The format is unchanged;
// this only reads it back from the packaged ZIP.
type studioStemManifest struct {
	Tracks []struct {
		ID  string `json:"id"`
		Bus string `json:"bus"`
	} `json:"tracks"`
	ExtraReturns []string `json:"extra_returns,omitempty"`
	GroupBuses   []struct {
		ID         string  `json:"id"`
		Out        string  `json:"out"`
		GainDB     float64 `json:"gain_db"`
		HasInserts bool    `json:"has_inserts,omitempty"`
		HasSends   bool    `json:"has_sends,omitempty"`
	} `json:"group_buses,omitempty"`
	Returns []struct {
		File   string `json:"file"`
		Effect string `json:"effect"`
	} `json:"returns,omitempty"`
}

// studioStemsInfo reads a completed stems ZIP and derives the delivery
// summary from its actual entries and manifest: the WAV count, the return
// files present (including extra returns beyond return-a/return-b), the
// group buses with their routing, and how a collaborator reconstructs the
// mix without doubling overlapping signals.
func studioStemsInfo(archivePath string) (studioStemsDelivery, error) {
	var delivery studioStemsDelivery
	archive, err := zip.OpenReader(archivePath)
	if err != nil {
		return delivery, err
	}
	defer archive.Close()
	present := map[string]bool{}
	var manifestData []byte
	for _, entry := range archive.File {
		present[entry.Name] = true
		if strings.HasSuffix(entry.Name, ".wav") {
			delivery.Files++
			if strings.HasPrefix(entry.Name, "return-") {
				delivery.Returns = append(delivery.Returns, entry.Name)
			}
		}
		if entry.Name == "manifest.json" {
			file, err := entry.Open()
			if err != nil {
				return delivery, err
			}
			manifestData, err = io.ReadAll(io.LimitReader(file, 1<<20))
			file.Close()
			if err != nil {
				return delivery, err
			}
		}
	}
	if manifestData == nil {
		// No manifest to read routing from: report only what the ZIP
		// entries themselves prove (file and return counts, bus files).
		// The track count falls back to the delivered job's count.
		for _, entry := range archive.File {
			if strings.HasPrefix(entry.Name, "bus-") && strings.HasSuffix(entry.Name, ".wav") {
				id := strings.TrimSuffix(strings.TrimPrefix(entry.Name, "bus-"), ".wav")
				delivery.GroupBuses = append(delivery.GroupBuses, studioStemGroupBus{ID: id, File: entry.Name})
			}
		}
		delivery.Reconstruction = studioStemsReconstruction(delivery, nil)
		return delivery, nil
	}
	var manifest studioStemManifest
	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		return delivery, fmt.Errorf("read stems manifest: %w", err)
	}
	delivery.Tracks = len(manifest.Tracks)
	for _, name := range manifest.ExtraReturns {
		if present[name] {
			delivery.ExtraReturns = append(delivery.ExtraReturns, name)
		}
	}
	for _, bus := range manifest.GroupBuses {
		file := "bus-" + bus.ID + ".wav"
		if !present[file] {
			continue
		}
		delivery.GroupBuses = append(delivery.GroupBuses, studioStemGroupBus{
			ID: bus.ID, File: file, Out: bus.Out,
			HasInserts: bus.HasInserts, HasSends: bus.HasSends,
		})
	}
	effects := map[string]string{}
	for _, ret := range manifest.Returns {
		effects[ret.File] = ret.Effect
	}
	delivery.Reconstruction = studioStemsReconstruction(delivery, effects)
	return delivery, nil
}

func studioStemsReconstruction(delivery studioStemsDelivery, effects map[string]string) string {
	label := func(file string) string {
		if effect := effects[file]; effect != "" {
			return file + " (" + effect + ")"
		}
		return file
	}
	labels := func(files []string) string {
		parts := make([]string, len(files))
		for i, file := range files {
			parts[i] = label(file)
		}
		return strings.Join(parts, ", ")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Import the %d numbered track stems", delivery.Tracks)
	if len(delivery.Returns) > 0 {
		fmt.Fprintf(&b, " and the %d return stems (%s) together at the same start; together they reconstruct the mix", len(delivery.Returns), labels(delivery.Returns))
	} else {
		b.WriteString(" together at the same start; together they reconstruct the mix")
	}
	b.WriteString(" without the bus processing.")
	if len(delivery.ExtraReturns) > 0 {
		fmt.Fprintf(&b, " Extra returns %s are additional shared-effect returns beyond return-a.wav and return-b.wav: import them with the tracks too.", labels(delivery.ExtraReturns))
	}
	if len(delivery.GroupBuses) > 0 {
		parts := make([]string, len(delivery.GroupBuses))
		for i, bus := range delivery.GroupBuses {
			part := bus.File
			if bus.Out != "" || bus.HasInserts {
				part += " ("
				if bus.Out != "" {
					part += "out " + bus.Out
				}
				if bus.HasInserts {
					if bus.Out != "" {
						part += ", "
					}
					part += "with its bus inserts"
				}
				part += ")"
			}
			parts[i] = part
		}
		fmt.Fprintf(&b, " Group bus stems %s are processed sums of the tracks routed to them and overlap those track signals; a nested bus already includes the buses inside it. Use a group bus instead of the tracks it sums, do not stack both.", strings.Join(parts, ", "))
	}
	b.WriteString(" music.wav and sfx.wav are summed bus alternatives and master.wav is the compressed and limited reference: do not stack the buses or master on top of the individual tracks and returns.")
	return b.String()
}

func studioZipStems(dir, path string) (err error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
	}()
	archive := zip.NewWriter(file)
	archiveClosed := false
	defer func() {
		if !archiveClosed {
			if closeErr := archive.Close(); err == nil {
				err = closeErr
			}
		}
	}()
	buffer := make([]byte, 64<<10)
	for _, entry := range files {
		name := entry.Name()
		if entry.Type()&os.ModeSymlink != 0 || strings.ContainsAny(name, "/\\") || name != "manifest.json" && !strings.HasSuffix(name, ".wav") {
			return fmt.Errorf("unexpected stem output %q", name)
		}
		input, openErr := os.Open(filepath.Join(dir, name))
		if openErr != nil {
			return openErr
		}
		info, statErr := input.Stat()
		if statErr != nil || !info.Mode().IsRegular() {
			input.Close()
			return fmt.Errorf("stem output %q is not a regular file", name)
		}
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetMode(0644)
		writer, writeErr := archive.CreateHeader(header)
		if writeErr == nil {
			_, writeErr = io.CopyBuffer(writer, input, buffer)
		}
		closeErr := input.Close()
		if writeErr != nil {
			return writeErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	err = archive.Close()
	archiveClosed = true
	if err != nil {
		return err
	}
	return file.Sync()
}

func (s *studio) stemsExportFile(w http.ResponseWriter, r *http.Request) {
	c := &s.stemsExport
	c.mu.Lock()
	if c.status.ID == "" || r.PathValue("id") != c.status.ID {
		c.mu.Unlock()
		studioJSON(w, http.StatusConflict, map[string]string{"error": "this stems file is unavailable; refresh Export for the latest completed ZIP"})
		return
	}
	file, err := os.Open(c.path)
	c.mu.Unlock()
	if err != nil {
		studioJSON(w, http.StatusNotFound, map[string]string{"error": "the stems ZIP is no longer on disk"})
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		studioJSON(w, http.StatusNotFound, map[string]string{"error": "the stems ZIP is unavailable"})
		return
	}
	name := strings.TrimSuffix(filepath.Base(s.path), filepath.Ext(s.path)) + "-stems.zip"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	http.ServeContent(w, r, name, info.ModTime(), file)
}
