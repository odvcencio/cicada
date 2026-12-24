package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
)

type exportView struct {
	ID                    string `json:"id"`
	ArtifactID            string `json:"artifact_id,omitempty"`
	Revision              string `json:"revision"`
	SourceRevision        string `json:"source_revision"`
	JobSourceRevision     string `json:"job_source_revision"`
	CurrentSourceRevision string `json:"current_source_revision"`
	// Downloadable and ArtifactState describe the last completed delivery,
	// which stays available while a replacement renders or after it fails.
	Downloadable  bool   `json:"downloadable,omitempty"`
	ArtifactState string `json:"artifact_state,omitempty"`
	DownloadName  string `json:"file_name"`
	State         string `json:"state"`
	Path          string `json:"path,omitempty"`
	FileName      string `json:"fileName"`
	Error         string `json:"error"`
	Pass          int    `json:"pass"`
	PassLimit     int    `json:"pass_limit"`
	Report        *struct {
		Target   float64 `json:"target_lufs"`
		Achieved float64 `json:"achieved_lufs"`
		TruePeak float64 `json:"true_peak_dbtp"`
		Gain     float64 `json:"applied_gain_db"`
		Limiter  float64 `json:"largest_limiter_reduction_db"`
	} `json:"report"`
	Busy           bool   `json:"busy"`
	DownloadHidden bool   `json:"downloadHidden"`
	DownloadURL    string `json:"downloadURL"`
	DownloadLabel  string `json:"downloadLabel"`
	Quality        string `json:"quality"`
	Progress       string `json:"progress"`
	Version        string `json:"version"`
}

func (v *exportView) project() {
	// The private render service needs a local path, but the browser only
	// needs the delivered file name. Do not expose workstation directories.
	v.FileName = ""
	if v.DownloadName != "" {
		// The friendly name the backend publishes at download time.
		v.FileName = path.Base(strings.ReplaceAll(v.DownloadName, "\\", "/"))
		v.DownloadName = ""
	} else if v.Path != "" {
		v.FileName = path.Base(strings.ReplaceAll(v.Path, "\\", "/"))
	}
	v.Path = ""
	v.Busy = v.State == "queued" || v.State == "rendering"
	completed := v.State == "succeeded" || v.State == "shortfall"
	// The job id changes with every render; downloads name the delivery,
	// which a running or failed replacement leaves in place.
	download := v.ArtifactID
	if download == "" && completed {
		download = v.ID
	}
	v.DownloadHidden = download == "" || !(completed || v.Downloadable)
	v.DownloadLabel, v.DownloadURL, v.Progress = "Download WAV", "", v.State
	if v.Busy && v.Pass > 0 {
		v.Progress = fmt.Sprintf("Rendering · pass %d of %d", v.Pass, v.PassLimit)
	}
	switch v.State {
	case "", "idle":
		v.Progress = "Ready to render"
	case "queued":
		v.Progress = "Render queued"
	case "rendering":
		if v.Pass == 0 {
			v.Progress = "Rendering WAV"
		}
	case "succeeded":
		v.Progress = "Render complete · WAV ready"
	case "shortfall":
		v.Progress = "Render complete · loudness target not reached"
	case "failed":
		v.Progress = "Render failed"
	}
	if !v.DownloadHidden {
		v.DownloadURL = "/media/exports/" + url.PathEscape(download) + ".wav"
	}
	v.Quality = "The completed render will show its measured loudness and true peak here."
	if r := v.Report; r != nil {
		v.Quality = fmt.Sprintf("%.1f LUFS (target %.1f) · %.1f dBTP · gain %+.1f dB · maximum limiting %.1f dB", r.Achieved, r.Target, r.TruePeak, r.Gain, r.Limiter)
	}
	if v.State == "shortfall" || v.ArtifactState == "shortfall" && v.Downloadable && (v.Busy || v.State == "failed") {
		v.Quality = "Loudness target was not reached. Inspect the shortfall render before delivery. " + v.Quality
		if v.State == "shortfall" {
			v.DownloadLabel = "Download shortfall WAV"
		}
	}
	if v.Downloadable && (v.Busy || v.State == "failed") && v.Report != nil {
		v.Quality = "Last completed render: " + v.Quality
	}
	v.Version = ""
	if v.ID != "" {
		switch {
		case v.SourceRevision == "" || v.CurrentSourceRevision == "":
			v.Version = "This render's saved score version cannot be checked."
			v.DownloadLabel += " (version unverified)"
		case v.SourceRevision != v.CurrentSourceRevision:
			v.Version = "The score has changed since this render. Render again to include your latest saved edits."
			if v.Busy && v.JobSourceRevision != "" && v.JobSourceRevision == v.CurrentSourceRevision {
				v.Version = "The score has changed since the last completed render. Rendering the saved score."
			} else if v.Busy {
				v.Version = "Rendering an earlier saved version. Render again after this job finishes to include your latest edits."
			}
			v.DownloadLabel = "Download earlier render"
			if v.State == "shortfall" {
				v.DownloadLabel = "Download earlier shortfall WAV"
			}
		case v.Busy:
			v.Version = "Rendering the saved score."
		default:
			v.Version = "This render matches the saved score."
		}
		if v.Downloadable && (v.Busy || v.State == "failed") &&
			v.SourceRevision != "" && v.SourceRevision == v.CurrentSourceRevision {
			if v.ArtifactState == "shortfall" {
				v.DownloadLabel = "Download previous shortfall WAV"
			} else {
				v.DownloadLabel = "Download previous WAV"
			}
		}
	}
}

func (s *studioApp) currentExport(ctx context.Context) (exportView, error) {
	var status exportView
	err := s.backend.call(ctx, http.MethodGet, "/api/export", nil, &status)
	if err != nil {
		return exportView{}, err
	}
	status.project()
	return status, nil
}

func exportArtifactID(v exportView) string {
	id := v.ArtifactID
	if id == "" && (v.State == "succeeded" || v.State == "shortfall") {
		id = v.ID
	}
	if !validExportArtifactID(id) {
		return ""
	}
	return id
}

func validExportArtifactID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return id != "." && id != ".."
}

func exportArtifactAvailable(v exportView) bool {
	return exportArtifactID(v) != "" && (v.State == "succeeded" || v.State == "shortfall" || v.Downloadable)
}

// exportAudioBytes obtains the same authorized Studio artifact as the normal
// download route, but bounds memory before Master Check analyzes it.
func (s *studioApp) exportAudioBytes(ctx context.Context, id string) ([]byte, int, error) {
	if !validExportArtifactID(id) {
		return nil, http.StatusBadRequest, fmt.Errorf("choose a completed Studio export")
	}
	response, err := s.backend.request(ctx, http.MethodGet, "/api/export/file/"+id, nil)
	if err != nil {
		return nil, http.StatusServiceUnavailable, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, response.StatusCode, fmt.Errorf("the Studio export is no longer available")
	}
	if response.Header.Get("Content-Type") != "audio/wav" {
		return nil, http.StatusBadGateway, fmt.Errorf("the export service returned an unexpected file format")
	}
	if response.ContentLength > masterCheckMaxFileBytes {
		return nil, http.StatusRequestEntityTooLarge, fmt.Errorf("choose a stereo WAV up to 64 MiB")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, masterCheckMaxFileBytes+1))
	if err != nil {
		return nil, http.StatusBadGateway, fmt.Errorf("could not read the Studio export")
	}
	if int64(len(data)) > masterCheckMaxFileBytes {
		return nil, http.StatusRequestEntityTooLarge, fmt.Errorf("choose a stereo WAV up to 64 MiB")
	}
	return data, http.StatusOK, nil
}

func (s *studioApp) exportStatus(w http.ResponseWriter, r *http.Request) {
	var status exportView
	if err := s.backend.call(r.Context(), http.MethodGet, "/api/export", nil, &status); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	status.project()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(status)
}

func (s *studioApp) exportAudio(w http.ResponseWriter, r *http.Request) {
	s.exportDownload(w, r, ".wav", "/api/export/file/", "audio/wav")
}

func (s *studioApp) exportMIDI(w http.ResponseWriter, r *http.Request) {
	s.exportDownload(w, r, ".mid", "/api/export/midi/file/", "audio/midi")
}

func (s *studioApp) exportDownload(w http.ResponseWriter, r *http.Request, extension, backendPath, contentType string) {
	id := strings.TrimSuffix(r.PathValue("id"), extension)
	if id == "" || len(id) > 64 || strings.ContainsAny(id, "/\\") {
		http.Error(w, "choose a completed render", http.StatusBadRequest)
		return
	}
	// The native regular file and request context bound streaming. Long
	// deliveries are not cut off by the JSON client's whole-request timeout.
	stream := s.backend.withTimeout(0)
	response, err := stream.request(r.Context(), http.MethodGet, backendPath+id, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(response.Body, 16<<10)).Decode(&failure)
		http.Error(w, failure.Error, response.StatusCode)
		return
	}
	if response.Header.Get("Content-Type") != contentType {
		http.Error(w, "the export service returned an unexpected file format", http.StatusBadGateway)
		return
	}
	for _, header := range []string{"Content-Type", "Content-Disposition", "Content-Length", "X-Content-Type-Options"} {
		if value := response.Header.Get(header); value != "" {
			w.Header().Set(header, value)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.Copy(w, response.Body)
}
