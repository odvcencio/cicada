package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/render"
)

func TestStudioExportRejectsBadInputAndCrossOrigin(t *testing.T) {
	handler, _ := studioTestHandler(t)
	valid := studioExportRequest{TargetLUFS: -14, TruePeakMax: -1, Tolerance: .5, Rate: 48_000, Bits: 24}
	crossOrigin := studioExportCall(t, handler, valid, "https://outside.example")
	if crossOrigin.Code != http.StatusForbidden {
		t.Fatalf("cross-origin export: %d %s", crossOrigin.Code, crossOrigin.Body.String())
	}
	bad := valid
	bad.TargetLUFS = -100
	response := studioExportCall(t, handler, bad, "http://127.0.0.1:1234")
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "target_lufs") {
		t.Fatalf("bad export input: %d %s", response.Code, response.Body.String())
	}
	if status := studioCall(t, handler, "/api/export", nil); status.Code != http.StatusOK || !strings.Contains(status.Body.String(), `"state":"idle"`) {
		t.Fatalf("bad requests should not start a job: %d %s", status.Code, status.Body.String())
	}
}

func TestStudioExportRejectsStaleScoreSnapshot(t *testing.T) {
	handler, _ := studioTestHandler(t)
	request := studioExportRequest{Revision: "stale", TargetLUFS: -16, TruePeakMax: -1, Tolerance: 1, Rate: 48000, Bits: 24}
	response := studioExportCall(t, handler, request, "http://127.0.0.1:1234")
	if response.Code != 409 || !strings.Contains(response.Body.String(), "score changed") {
		t.Fatalf("stale render accepted: %d %s", response.Code, response.Body.String())
	}
}

func TestStudioExportRejectsUnreviewedProjectSources(t *testing.T) {
	for _, name := range []string{"secondary file", "manifest", "library definition"} {
		t.Run(name, func(t *testing.T) {
			path := copyStudioProject(t)
			changedPath := filepath.Join(filepath.Dir(path), "parts/patterns.cicada")
			if name == "manifest" {
				changedPath = filepath.Join(filepath.Dir(path), "cicada.mod")
			}
			updatePins := func() {
				t.Helper()
				sources, err := project.ReadSources(path, nil)
				if err != nil {
					t.Fatal(err)
				}
				pins, _, err := sources.UpdateLibraries("")
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(filepath.Dir(path), "cicada.sum"), pins, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if name == "library definition" {
				t.Setenv("CICADA_LIBRARY", t.TempDir())
				library := filepath.Join(filepath.Dir(path), "lib/demo/tone")
				if err := project.NewLibrary("demo/tone", library); err != nil {
					t.Fatal(err)
				}
				source, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				source = bytes.Replace(source, []byte("cicada 2\n"), []byte("cicada 2\nimport \"demo/tone\"\n"), 1)
				if err := os.WriteFile(path, source, 0600); err != nil {
					t.Fatal(err)
				}
				changedPath = filepath.Join(library, "main.cicada")
				updatePins()
			}
			s, err := newStudio(path)
			if err != nil {
				t.Fatal(err)
			}
			defer s.shutdown()
			handler := s.routes()
			source, _ := os.ReadFile(path)
			seen, err := project.ReadScoreRevision(path)
			if err != nil {
				t.Fatal(err)
			}
			previousWAV := []byte("RIFFpreviousWAVEaccepted-render")
			previousPath := filepath.Join(filepath.Dir(path), "previous.wav")
			if err := os.WriteFile(previousPath, previousWAV, 0600); err != nil {
				t.Fatal(err)
			}
			s.exports.status = studioExportStatus{ID: "previous", State: "succeeded", Path: previousPath, SourceRevision: seen}
			s.exports.render = func(*notation.Score, string, render.Options, renderTargetOptions, func(int)) (loudnessFileReport, error) {
				return loudnessFileReport{Passes: 1}, nil
			}
			changed, err := os.ReadFile(changedPath)
			if err != nil {
				t.Fatal(err)
			}
			if name == "manifest" {
				changed = bytes.Replace(changed, []byte("project studio_project"), []byte("project reviewed_project"), 1)
			} else {
				changed = append(changed, []byte("\n// another editor saved a change\n")...)
			}
			if err := os.WriteFile(changedPath, changed, 0600); err != nil {
				t.Fatal(err)
			}
			if name == "library definition" {
				updatePins()
			}
			request := studioExportRequest{Revision: studioRevision(source), SourceRevision: seen, TargetLUFS: -16, TruePeakMax: -1, Tolerance: 1, Rate: 48000, Bits: 24}
			response := studioExportCall(t, handler, request, "http://127.0.0.1:1234")
			if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "Refresh Studio") {
				if response.Code == http.StatusAccepted {
					waitStudioExport(t, handler, "succeeded")
				}
				t.Fatalf("unreviewed sources accepted: %d %s", response.Code, response.Body.String())
			}
			if status := s.exports.snapshot(); status.ID != "previous" || status.State != "succeeded" {
				t.Fatalf("rejected export replaced the previous job: %+v", status)
			}
			file := studioCall(t, handler, "/api/export/file/previous", nil)
			if file.Code != http.StatusOK || !bytes.Equal(file.Body.Bytes(), previousWAV) {
				t.Fatal("rejected export lost the previous WAV", file.Code)
			}
			var workspace struct {
				Revision       string `json:"revision"`
				SourceRevision string `json:"source_revision"`
			}
			fresh := studioCall(t, handler, "/api/workspace", nil)
			if fresh.Code != http.StatusOK || json.Unmarshal(fresh.Body.Bytes(), &workspace) != nil || workspace.Revision != request.Revision || workspace.SourceRevision == "" || workspace.SourceRevision == seen {
				t.Fatalf("refresh lost the complete source identity: %d %s", fresh.Code, fresh.Body.String())
			}
			request.SourceRevision = workspace.SourceRevision
			response = studioExportCall(t, handler, request, "http://127.0.0.1:1234")
			if response.Code != http.StatusAccepted {
				t.Fatalf("reviewed sources rejected: %d %s", response.Code, response.Body.String())
			}
			if status := waitStudioExport(t, handler, "succeeded"); status.SourceRevision != workspace.SourceRevision || status.ID == "previous" {
				t.Fatalf("render did not capture the reviewed version: %+v", status)
			}
		})
	}
}

func TestStudioExportRejectsInvalidSavedScoreBeforeReplacingDelivery(t *testing.T) {
	_, path := studioTestHandler(t)
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.shutdown()
	if err := os.WriteFile(path, []byte("title \"Broken\"\npattern unfinished {\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s.exports.status = studioExportStatus{ID: "previous", State: "succeeded"}
	// Older API clients can omit the source guard; validation still precedes a job.
	request := studioExportRequest{TargetLUFS: -16, TruePeakMax: -1, Tolerance: 1, Rate: 48000, Bits: 24}
	response := studioExportCall(t, s.routes(), request, "http://127.0.0.1:1234")
	if response.Code != http.StatusUnprocessableEntity || s.exports.snapshot().ID != "previous" {
		t.Fatalf("invalid source replaced delivery: %d %s", response.Code, response.Body.String())
	}
}

func TestStudioExportStatusComparesCapturedAndSavedVersions(t *testing.T) {
	for _, name := range []string{"single file", "secondary score file", "library source"} {
		t.Run(name, func(t *testing.T) {
			var path string
			if name == "secondary score file" {
				path = copyStudioProject(t)
			} else {
				_, path = studioTestHandler(t)
			}
			changedPath := path
			if name == "secondary score file" {
				changedPath = filepath.Join(filepath.Dir(path), "parts/patterns.cicada")
			}
			if name == "library source" {
				t.Setenv("CICADA_LIBRARY", t.TempDir())
				library := filepath.Join(filepath.Dir(path), "lib/demo/tone")
				if err := project.NewLibrary("demo/tone", library); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("cicada 2\nimport \"demo/tone\"\n"+studioScore), 0600); err != nil {
					t.Fatal(err)
				}
				sources, err := project.ReadSources(path, nil)
				if err != nil {
					t.Fatal(err)
				}
				pins, _, err := sources.UpdateLibraries("")
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(filepath.Dir(path), "cicada.sum"), pins, 0600); err != nil {
					t.Fatal(err)
				}
				changedPath = filepath.Join(library, "main.cicada")
			}
			s, err := newStudio(path)
			if err != nil {
				t.Fatal(err)
			}
			defer s.transport.close()
			source, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			original := studioRevision(source)
			before, err := os.ReadFile(changedPath)
			if err != nil {
				t.Fatal(err)
			}
			started, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			s.exports.render = func(*notation.Score, string, render.Options, renderTargetOptions, func(int)) (loudnessFileReport, error) {
				close(started)
				<-release
				return loudnessFileReport{Passes: 1}, nil
			}
			handler := s.routes()
			read := func() studioExportStatus {
				t.Helper()
				response := studioCall(t, handler, "/api/export", nil)
				var status studioExportStatus
				if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &status) != nil {
					t.Fatalf("export status: %d %s", response.Code, response.Body.String())
				}
				return status
			}
			request := studioExportRequest{Revision: original, TargetLUFS: -16, TruePeakMax: -1, Tolerance: 1, Rate: 48000, Bits: 24}
			response := studioExportCall(t, handler, request, "http://127.0.0.1:1234")
			var accepted studioExportStatus
			if response.Code != http.StatusAccepted || json.Unmarshal(response.Body.Bytes(), &accepted) != nil || accepted.Revision != original || accepted.SourceRevision == "" || accepted.CurrentSourceRevision != accepted.SourceRevision {
				t.Fatalf("accepted version: %d %s", response.Code, response.Body.String())
			}
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("render did not start")
			}
			changed := append(append([]byte(nil), before...), []byte("\n// saved during render\n")...)
			if err := os.WriteFile(changedPath, changed, 0600); err != nil {
				t.Fatal(err)
			}
			status := read()
			editedRevision := status.CurrentSourceRevision
			if status.Revision != original || status.SourceRevision != accepted.SourceRevision || editedRevision == "" || editedRevision == accepted.SourceRevision || status.State != "rendering" {
				t.Fatalf("editing changed the captured render version or went unnoticed: %+v", status)
			}
			unblock()
			status = waitStudioExport(t, handler, "succeeded")
			if status.SourceRevision != accepted.SourceRevision || status.CurrentSourceRevision != editedRevision {
				t.Fatalf("completion lost the saved-version comparison: %+v", status)
			}
			if err := os.Remove(changedPath); err != nil {
				t.Fatal(err)
			}
			status = read()
			if status.State != "succeeded" || status.SourceRevision != accepted.SourceRevision || status.CurrentSourceRevision != "" {
				t.Fatalf("unavailable score hid the render or claimed a match: %+v", status)
			}
			if err := os.WriteFile(changedPath, before, 0600); err != nil {
				t.Fatal(err)
			}
			status = read()
			if status.SourceRevision != accepted.SourceRevision || status.CurrentSourceRevision != accepted.SourceRevision {
				t.Fatalf("restoring the saved score did not restore the match: %+v", status)
			}
		})
	}
}

func TestStudioExportDownloadIsBoundToCompletedJob(t *testing.T) {
	_, path := studioTestHandler(t)
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.transport.close()
	output := filepath.Join(filepath.Dir(path), "finished.wav")
	wav := []byte("RIFFfixtureWAVEcompleted-audio")
	if err := os.WriteFile(output, wav, 0600); err != nil {
		t.Fatal(err)
	}
	s.exports.status = studioExportStatus{ID: "completed-job", State: "succeeded", Path: output}
	handler := s.domainRoutes()
	good := studioCall(t, handler, "/api/export/file/completed-job", nil)
	if good.Code != 200 || !bytes.Equal(good.Body.Bytes(), wav) || good.Header().Get("Content-Type") != "audio/wav" || !strings.Contains(good.Header().Get("Content-Disposition"), "attachment") || good.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("download: %d %s", good.Code, good.Body.String())
	}
	unknown := studioCall(t, handler, "/api/export/file/unknown?path="+output, nil)
	if unknown.Code != 409 {
		t.Fatal("a supplied path or unknown job selected a file")
	}
	// A replacement job rendering does not hide the last completed delivery:
	// its artifact stays downloadable until the replacement succeeds, while
	// the in-flight job has no identity of its own yet.
	s.exports.mu.Lock()
	s.exports.active = true
	s.exports.artifactID, s.exports.artifactPath = "completed-job", output
	s.exports.artifactState, s.exports.artifactName, s.exports.artifactOwned = "succeeded", "finished.wav", false
	s.exports.status = studioExportStatus{State: "rendering", Path: output}
	s.exports.mu.Unlock()
	retained := studioCall(t, handler, "/api/export/file/completed-job", nil)
	if retained.Code != 200 || !bytes.Equal(retained.Body.Bytes(), wav) {
		t.Fatal("completed render was hidden by its replacement job")
	}
	if response := studioCall(t, handler, "/api/export/file/new-job", nil); response.Code != 409 {
		t.Fatal("incomplete render was served")
	}
}

func TestStudioExportReturns409ForSecondConcurrentJob(t *testing.T) {
	_, path := studioTestHandler(t)
	studio, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	defer studio.transport.close()
	started, release := make(chan struct{}), make(chan struct{})
	studio.exports.render = func(*notation.Score, string, render.Options, renderTargetOptions, func(int)) (loudnessFileReport, error) {
		close(started)
		<-release
		return loudnessFileReport{}, nil
	}
	handler := studio.routes()
	request := studioExportRequest{TargetLUFS: -14, TruePeakMax: -1, Tolerance: .5, Rate: 48_000, Bits: 24}
	first := studioExportCall(t, handler, request, "http://127.0.0.1:1234")
	if first.Code != http.StatusAccepted {
		t.Fatalf("first export: %d %s", first.Code, first.Body.String())
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("background render did not start")
	}
	second := studioExportCall(t, handler, request, "http://127.0.0.1:1234")
	if second.Code != http.StatusConflict || !strings.Contains(second.Body.String(), "already running") {
		t.Fatalf("second export: %d %s", second.Code, second.Body.String())
	}
	close(release)
	waitStudioExport(t, handler, "succeeded")
}

func TestStudioExportSuccessAtomicFileAndReportFields(t *testing.T) {
	_, path := studioTestHandler(t)
	studio, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	defer studio.transport.close()
	handler := studio.routes()
	request := studioExportRequest{TargetLUFS: -20, TruePeakMax: 0, Tolerance: 10, Rate: 48_000, Bits: 24}
	exportPath := filepath.Join(filepath.Dir(path), "exports", "score-minus20LUFS.wav")
	if err := os.MkdirAll(filepath.Dir(exportPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exportPath, []byte("old-complete-file"), 0600); err != nil {
		t.Fatal(err)
	}
	response := studioExportCall(t, handler, request, "http://127.0.0.1:1234")
	if response.Code != http.StatusAccepted {
		t.Fatalf("export request: %d %s", response.Code, response.Body.String())
	}
	status := waitStudioExport(t, handler, "succeeded")
	if status.Path == exportPath || !strings.Contains(status.Path, ".cicada-export-") || status.FileName != "score-minus20LUFS.wav" || status.Report == nil {
		t.Fatalf("export status omitted the owned artifact path, friendly name, or report: %+v", status)
	}
	// The pre-existing file at the friendly path is not the controller's to
	// replace: the render publishes a private artifact and serves it under
	// the friendly name at download time.
	if kept, err := os.ReadFile(exportPath); err != nil || string(kept) != "old-complete-file" {
		t.Fatalf("unrelated file at the friendly path changed: %q (%v)", kept, err)
	}
	download := studioCall(t, handler, "/api/export/file/"+status.ID, nil)
	if download.Code != 200 || !strings.Contains(download.Header().Get("Content-Disposition"), "score-minus20LUFS.wav") {
		t.Fatalf("download did not publish the friendly name: %d %v", download.Code, download.Header())
	}
	if status.Report.Passes < 1 || status.Report.TargetLUFS != -20 || status.Report.AchievedLUFS == 0 {
		t.Fatalf("incomplete render report: %+v", status.Report)
	}
	data, err := os.ReadFile(status.Path)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < 44 || string(data[:4]) != "RIFF" || bytes.Contains(data, []byte("old-complete-file")) {
		t.Fatalf("owned artifact is not a complete WAV (size %d)", len(data))
	}
	if !bytes.Equal(download.Body.Bytes(), data) {
		t.Fatal("downloaded WAV differs from the owned artifact")
	}
	if rate := binary.LittleEndian.Uint32(data[24:28]); rate != 48_000 {
		t.Fatalf("render sample rate=%d, want 48000", rate)
	}
	entries, err := os.ReadDir(filepath.Dir(status.Path))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), "cicada-loudness-") {
			t.Fatalf("temporary loudness render remains after rename: %s", entry.Name())
		}
	}
	encoded, err := json.Marshal(status.Report)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"achieved_lufs"`, `"true_peak_dbtp"`, `"applied_gain_db"`, `"passes"`, `"largest_limiter_reduction_db"`, `"dc_correction"`} {
		if !bytes.Contains(encoded, []byte(field)) {
			t.Fatalf("render report missing %s: %s", field, encoded)
		}
	}
}

func TestStudioExportShortfallPreservesGoodExportAndReportsRender(t *testing.T) {
	_, path := studioTestHandler(t)
	studio, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	defer studio.transport.close()
	handler := studio.routes()
	request := studioExportRequest{TargetLUFS: -5, TruePeakMax: -24, Tolerance: 0.1, Rate: 48_000, Bits: 24}
	exportPath := filepath.Join(filepath.Dir(path), "exports", "score-minus5LUFS.wav")
	shortfallPath := studioShortfallPath(exportPath)
	if err := os.MkdirAll(filepath.Dir(exportPath), 0755); err != nil {
		t.Fatal(err)
	}
	const goodExport = "existing-good-export"
	if err := os.WriteFile(exportPath, []byte(goodExport), 0600); err != nil {
		t.Fatal(err)
	}
	// A pre-existing file at the friendly shortfall path is unrelated to
	// this controller and must survive every job below.
	if err := os.WriteFile(shortfallPath, []byte("sentinel-shortfall"), 0600); err != nil {
		t.Fatal(err)
	}
	response := studioExportCall(t, handler, request, "http://127.0.0.1:1234")
	if response.Code != http.StatusAccepted {
		t.Fatalf("export request: %d %s", response.Code, response.Body.String())
	}
	status := waitStudioExport(t, handler, "shortfall")
	if status.Path == shortfallPath || !strings.Contains(status.Path, ".cicada-export-") ||
		status.FileName != "score-minus5LUFS-shortfall.wav" || status.ArtifactState != "shortfall" ||
		status.Report == nil || status.Report.Passes < 1 {
		t.Fatalf("shortfall status omitted its owned artifact, friendly name, or report: %+v", status)
	}
	shortfallArtifact, shortfallID := status.Path, status.ID
	if status.Error == "" || status.Report.AchievedLUFS == 0 || status.Report.TruePeakDBTP == 0 {
		t.Fatalf("shortfall status omitted measured loudness or true peak: %+v", status)
	}
	data, err := os.ReadFile(exportPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != goodExport {
		t.Fatalf("shortfall replaced the existing export: %q", data)
	}
	data, err = os.ReadFile(status.Path)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < 44 || string(data[:4]) != "RIFF" {
		t.Fatalf("shortfall render is not a WAV: %d bytes", len(data))
	}
	if kept, err := os.ReadFile(shortfallPath); err != nil || string(kept) != "sentinel-shortfall" {
		t.Fatalf("unrelated file at the friendly shortfall path changed: %q (%v)", kept, err)
	}
	download := studioCall(t, handler, "/api/export/file/"+status.ID, nil)
	if download.Code != 200 || !bytes.Equal(download.Body.Bytes(), data) ||
		!strings.Contains(download.Header().Get("Content-Disposition"), "score-minus5LUFS-shortfall.wav") {
		t.Fatalf("shortfall download did not publish the owned artifact: %d %v", download.Code, download.Header())
	}

	started, release := make(chan struct{}), make(chan struct{})
	studio.exports.render = func(*notation.Score, string, render.Options, renderTargetOptions, func(int)) (loudnessFileReport, error) {
		close(started)
		<-release
		return loudnessFileReport{Passes: 1}, nil
	}
	next := request
	next.TargetLUFS = -16
	if response := studioExportCall(t, handler, next, "http://127.0.0.1:1234"); response.Code != http.StatusAccepted {
		t.Fatalf("new export request: %d %s", response.Code, response.Body.String())
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("new export did not start")
	}
	// Starting another export must not delete the completed shortfall
	// delivery: it stays downloadable until the replacement succeeds.
	if _, err := os.Stat(shortfallArtifact); err != nil {
		t.Fatalf("starting another export removed the completed shortfall artifact: %v", err)
	}
	if response := studioCall(t, handler, "/api/export/file/"+shortfallID, nil); response.Code != 200 {
		t.Fatalf("completed shortfall was hidden during its replacement: %d", response.Code)
	}
	close(release)
	waitStudioExport(t, handler, "succeeded")
	if _, err := os.Stat(shortfallArtifact); !os.IsNotExist(err) {
		t.Fatalf("successful replacement did not retire the owned shortfall artifact: %v", err)
	}
	if kept, err := os.ReadFile(shortfallPath); err != nil || string(kept) != "sentinel-shortfall" {
		t.Fatalf("replacement touched the unrelated friendly shortfall file: %q (%v)", kept, err)
	}
}

func TestStudioExportUsesAutomaticJobsWhenStoppedAndSerialWhenBusy(t *testing.T) {
	_, path := studioTestHandler(t)
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.transport.close()

	if got := studioExportJobs(s); got != render.AutoJobs {
		t.Fatalf("stopped Studio jobs = %d, want AutoJobs (%d)", got, render.AutoJobs)
	}
	encoded, err := json.Marshal(studioExportRequest{Jobs: render.AutoJobs})
	if err != nil || bytes.Contains(encoded, []byte(`"jobs"`)) {
		t.Fatalf("internal lane selection leaked into the Studio API: %s (%v)", encoded, err)
	}
	busy := []struct {
		name string
		set  func()
	}{
		{"playback", func() { s.transport.mu.Lock(); s.transport.playing = true; s.transport.mu.Unlock() }},
		{"browser playback", func() { s.transport.mu.Lock(); s.transport.browserPlaying = true; s.transport.mu.Unlock() }},
		{"live monitoring", func() { s.transport.mu.Lock(); s.transport.monitorWrite = true; s.transport.mu.Unlock() }},
		{"recording", func() { s.mu.Lock(); s.captureID = "recording"; s.mu.Unlock() }},
	}
	for _, tc := range busy {
		t.Run(tc.name, func(t *testing.T) {
			s.transport.mu.Lock()
			s.transport.playing, s.transport.browserPlaying, s.transport.monitorWrite = false, false, false
			s.transport.mu.Unlock()
			s.mu.Lock()
			s.captureID = ""
			s.mu.Unlock()
			tc.set()
			if got := studioExportJobs(s); got != 0 {
				t.Fatalf("active Studio jobs = %d, want serial (0)", got)
			}
		})
	}
}

func TestStudioExportPassesAutomaticJobsToRunner(t *testing.T) {
	_, path := studioTestHandler(t)
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.transport.close()
	inspection, err := inspectScore(path)
	if err != nil {
		t.Fatal(err)
	}
	jobs := studioExportJobs(s)
	gotJobs := make(chan int, 1)
	s.exports.render = func(_ *notation.Score, target string, options render.Options, _ renderTargetOptions, _ func(int)) (loudnessFileReport, error) {
		gotJobs <- options.Jobs
		if err := os.WriteFile(target, []byte("RIFFrunner-test-WAVE"), 0600); err != nil {
			return loudnessFileReport{}, err
		}
		return loudnessFileReport{Passes: 1}, nil
	}
	friendly := filepath.Join(filepath.Dir(path), "exports", "lane-test.wav")
	request := studioExportRequest{ProjectDir: filepath.Dir(path), TargetLUFS: -14, Rate: 48000, Bits: 24, Jobs: jobs}
	if !s.exports.start(inspection.score, friendly, request) {
		t.Fatal("could not start export controller")
	}
	select {
	case got := <-gotJobs:
		if got != render.AutoJobs {
			t.Fatalf("mix runner Jobs = %d, want AutoJobs (%d)", got, render.AutoJobs)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("mix runner did not start")
	}
	deadline := time.Now().Add(3 * time.Second)
	for s.exports.snapshot().State != "succeeded" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if status := s.exports.snapshot(); status.State != "succeeded" {
		t.Fatalf("mix export did not finish: %+v", status)
	}

	s.transport.mu.Lock()
	s.transport.playing = true
	s.transport.mu.Unlock()
	request.Jobs = studioExportJobs(s)
	if request.Jobs != 0 {
		t.Fatalf("playing Studio jobs = %d, want serial (0)", request.Jobs)
	}
	s.exports.render = func(_ *notation.Score, target string, options render.Options, _ renderTargetOptions, _ func(int)) (loudnessFileReport, error) {
		gotJobs <- options.Jobs
		if err := os.WriteFile(target, []byte("RIFFrunner-test-WAVE"), 0600); err != nil {
			return loudnessFileReport{}, err
		}
		return loudnessFileReport{Passes: 1}, nil
	}
	if !s.exports.start(inspection.score, filepath.Join(filepath.Dir(path), "exports", "serial-lane-test.wav"), request) {
		t.Fatal("could not start serial export controller")
	}
	select {
	case got := <-gotJobs:
		if got != 0 {
			t.Fatalf("playing mix runner Jobs = %d, want serial (0)", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("serial mix runner did not start")
	}
	deadline = time.Now().Add(3 * time.Second)
	for s.exports.snapshot().State != "succeeded" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if status := s.exports.snapshot(); status.State != "succeeded" {
		t.Fatalf("serial mix export did not finish: %+v", status)
	}
}

func TestStudioExportTargetFilenameUsesWordsForSigns(t *testing.T) {
	for target, want := range map[float64]string{-14: "minus14", 14: "plus14", 0: "0", -14.5: "minus14.5"} {
		if got := studioTargetFilename(target); got != want {
			t.Errorf("studioTargetFilename(%v) = %q, want %q", target, got, want)
		}
	}
}

func TestRenderLoudnessFileKeepsOldFileWhenRenderFails(t *testing.T) {
	_, path := studioTestHandler(t)
	inspection, err := inspectScore(path)
	if err != nil {
		t.Fatal(err)
	}
	exportPath := filepath.Join(filepath.Dir(path), "score.wav")
	if err := os.WriteFile(exportPath, []byte("preserve-until-rename"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = renderLoudnessFileReport(inspection.score, exportPath, render.Options{SampleRate: 123, Bits: 24, TailSec: 0}, renderTargetOptions{LoudnessTarget: -14, TruePeakMaxDBTP: -1, Tolerance: .5}, nil)
	if err == nil {
		t.Fatal("invalid render unexpectedly succeeded")
	}
	data, readErr := os.ReadFile(exportPath)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(data) != "preserve-until-rename" {
		t.Fatalf("failed render replaced the existing file: %q", data)
	}
}

func studioExportCall(t *testing.T, handler http.Handler, body studioExportRequest, origin string) *httptest.ResponseRecorder {
	t.Helper()
	var input bytes.Buffer
	if err := json.NewEncoder(&input).Encode(body); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/export", &input)
	request.Host = "127.0.0.1:1234"
	request.Header.Set("Origin", origin)
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func waitStudioExport(t *testing.T, handler http.Handler, want string) studioExportStatus {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		request := httptest.NewRequest(http.MethodGet, "/api/export", nil)
		request.Host = "127.0.0.1:1234"
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		var status studioExportStatus
		if err := json.Unmarshal(recorder.Body.Bytes(), &status); err != nil {
			t.Fatal(err)
		}
		if status.State == want {
			return status
		}
		if status.State == "failed" && want != "failed" {
			t.Fatalf("export failed: %+v", status)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("export job did not reach", want)
	return studioExportStatus{}
}
