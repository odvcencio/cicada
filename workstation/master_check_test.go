package main

import (
	"bytes"
	"encoding/binary"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestMasterCheckLatestExport(t *testing.T) {
	statusJSON := `{"id":"job-2","artifact_id":"artifact-1","revision":"export-rev-1","source_revision":"score-rev-1","current_source_revision":"score-rev-1","state":"succeeded","file_name":"latest.wav"}`
	for _, tc := range []struct {
		name, statusJSON string
		fileSize         int64
		wantStatus       int
		wantAnalysis     bool
		wantDownload     bool
	}{
		{name: "valid with uploaded reference", statusJSON: statusJSON, wantStatus: http.StatusOK, wantAnalysis: true, wantDownload: true},
		{name: "stale export", statusJSON: strings.Replace(statusJSON, `"current_source_revision":"score-rev-1"`, `"current_source_revision":"score-rev-2"`, 1), wantStatus: http.StatusConflict},
		{name: "missing artifact", statusJSON: `{"id":"job-1","state":"idle"}`, wantStatus: http.StatusNotFound},
		{name: "oversize artifact", statusJSON: statusJSON, fileSize: masterCheckMaxFileBytes + 1, wantStatus: http.StatusRequestEntityTooLarge, wantDownload: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CICADA_BACKEND_TOKEN", "master-export-token")
			downloads := 0
			backendServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer master-export-token" {
					t.Error("export request omitted the private backend credential")
				}
				switch r.URL.Path {
				case "/api/export":
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, tc.statusJSON)
				case "/api/export/file/artifact-1":
					downloads++
					w.Header().Set("Content-Type", "audio/wav")
					if tc.fileSize > 0 {
						w.Header().Set("Content-Length", strconv.FormatInt(tc.fileSize, 10))
						return
					}
					_, _ = w.Write(masterCheckTestWAV())
				default:
					t.Errorf("unexpected backend request: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer backendServer.Close()
			backend, err := newBackend(backendServer.URL)
			if err != nil {
				t.Fatal(err)
			}
			handler, err := newApp(backend)
			if err != nil {
				t.Fatal(err)
			}
			appServer := httptest.NewServer(handler)
			defer appServer.Close()
			jar, err := cookiejar.New(nil)
			if err != nil {
				t.Fatal(err)
			}
			client := &http.Client{Jar: jar}
			pageResponse, err := client.Get(appServer.URL + masterCheckPath)
			if err != nil {
				t.Fatal(err)
			}
			pageData, _ := io.ReadAll(pageResponse.Body)
			_ = pageResponse.Body.Close()
			if pageResponse.StatusCode != http.StatusOK {
				t.Fatalf("master check page status %d: %s", pageResponse.StatusCode, pageData)
			}
			token := tokenFromPage(t, string(pageData))
			if tc.wantAnalysis && !strings.Contains(string(pageData), "Analyze latest export") {
				t.Fatal("latest export entry point is missing")
			}
			var body bytes.Buffer
			form := multipart.NewWriter(&body)
			for key, value := range map[string]string{
				"csrf_token": token, "analyze_export": "latest", "artifact_id": "artifact-1",
				"artifact_revision": "export-rev-1", "artifact_source_revision": "score-rev-1",
				"target_lufs": "-14", "ceiling_dbtp": "-1",
			} {
				if err := form.WriteField(key, value); err != nil {
					t.Fatal(err)
				}
			}
			if tc.name == "valid with uploaded reference" {
				part, err := form.CreateFormFile("reference", "reference.wav")
				if err != nil {
					t.Fatal(err)
				}
				_, _ = part.Write(masterCheckTestWAV())
			}
			_ = form.Close()
			request, err := http.NewRequest(http.MethodPost, appServer.URL+masterCheckPath, &body)
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Content-Type", form.FormDataContentType())
			request.Header.Set("Origin", appServer.URL)
			response, err := client.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			result, _ := io.ReadAll(response.Body)
			_ = response.Body.Close()
			if response.StatusCode != tc.wantStatus {
				t.Fatalf("Analyze latest status %d, want %d: %s", response.StatusCode, tc.wantStatus, result)
			}
			if tc.wantAnalysis && (!strings.Contains(string(result), "Master analysis") || !strings.Contains(string(result), "Reference comparison") || !strings.Contains(string(result), "latest.wav")) {
				t.Fatalf("analysis or uploaded reference missing: %s", result)
			}
			if (downloads > 0) != tc.wantDownload {
				t.Fatalf("backend export downloads %d, want download=%t", downloads, tc.wantDownload)
			}
		})
	}
}

func masterCheckTestWAV() []byte {
	const rate = 48000
	const frames = rate / 2
	data := make([]byte, 0, frames*8)
	for i := 0; i < frames; i++ {
		value := float32(.1 * math.Sin(2*math.Pi*1000*float64(i)/rate))
		bits := math.Float32bits(value)
		data = binary.LittleEndian.AppendUint32(data, bits)
		data = binary.LittleEndian.AppendUint32(data, bits)
	}
	return append(wavFloat32Header(uint32(len(data)), rate, 2), data...)
}

func postMasterCheck(t *testing.T, client *http.Client, address, token, target string, wav []byte) (int, string) {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for key, value := range map[string]string{"csrf_token": token, "target_lufs": target, "ceiling_dbtp": "-1"} {
		if err := form.WriteField(key, value); err != nil {
			t.Fatal(err)
		}
	}
	part, err := form.CreateFormFile("wav", "master.wav")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(wav); err != nil {
		t.Fatal(err)
	}
	if err = form.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, address+masterCheckPath, &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("Origin", address)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(out)
}

func TestMasterCheckPage(t *testing.T) {
	address, client, writes := testApp(t)
	page := getPage(t, client, address+masterCheckPath)
	for _, text := range []string{"Master check", "multipart/form-data", "/studio/production", "target_lufs", "ceiling_dbtp"} {
		if !strings.Contains(page, text) {
			t.Fatalf("page missing %q", text)
		}
	}
	token := tokenFromPage(t, page)
	wav := masterCheckTestWAV()
	status, body := postMasterCheck(t, client, address, token, "-14", wav)
	if status != http.StatusOK {
		t.Fatalf("analysis status %d: %s", status, body)
	}
	for _, text := range []string{"Master analysis", "Integrated loudness", "True peak", "Safe static gain", "Mono loss", "Level over time"} {
		if !strings.Contains(body, text) {
			t.Fatalf("analysis missing %q", text)
		}
	}
	if len(*writes) != 0 {
		t.Fatalf("analysis made %d score changes", len(*writes))
	}
	if status, _ = postMasterCheck(t, client, address, "", "-14", wav); status != http.StatusForbidden {
		t.Fatalf("missing CSRF status %d", status)
	}
	if status, _ = postMasterCheck(t, client, address, token, "NaN", wav); status != http.StatusUnprocessableEntity {
		t.Fatalf("invalid target status %d", status)
	}
	if status, body = postMasterCheck(t, client, address, token, "-14", []byte("not a wav")); status != http.StatusUnprocessableEntity || !strings.Contains(body, "invalid WAV") {
		t.Fatalf("invalid WAV status %d: %s", status, body)
	}
}
