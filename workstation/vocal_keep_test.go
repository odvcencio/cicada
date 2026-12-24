package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/internal/vocalstudio"
)

func TestVocalKeep(t *testing.T) {
	t.Setenv("CICADA_BACKEND_TOKEN", "vocal-keep-private")

	// A short, repeatable generated take: all samples are exact binary
	// fractions, so the render fixture does not depend on host math routines.
	pattern := []float32{0, .125, .25, .125, 0, -.125, -.25, -.125}
	pcm := make([]float32, 2400)
	for i := range pcm {
		pcm[i] = pattern[i%len(pattern)]
	}
	take := recording.EncodeWAV(pcm, 24000)
	expected := vocalstudio.Session{
		Schema:   "cicada.vocals.v1",
		Seed:     2112,
		Duration: 500,
		Room:     35,
		Bank:     map[string][]vocalstudio.Take{"lead": {{File: "generated.wav", Root: 60, Velocity: 92}}},
		Cues: []vocalstudio.Cue{{
			Voice: "lead", At: 40, Note: 64, Velocity: 100, Start: 10, End: 80,
			Pitch: 125, Length: 90, Gain: -3, Pan: 20, People: 1,
			Spread: 15, Width: 65, Detune: 25,
		}},
	}
	sessionJSON, err := json.Marshal(expected)
	if err != nil {
		t.Fatal(err)
	}

	var postedWAV []byte
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer vocal-keep-private" {
			t.Errorf("backend Authorization = %q, want authorized credential", got)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/workspace":
			_ = json.NewEncoder(w).Encode(workspace{
				Revision: "rev-1", SourceRevision: "sources-1", Generation: "0",
				Project: nil,
			})
		case "/api/arrange/place-audio":
			if r.Method != http.MethodPost {
				t.Errorf("place-audio method = %s, want POST", r.Method)
			}
			if got := r.Header.Get("Content-Type"); got != "audio/wav" {
				t.Errorf("place-audio Content-Type = %q, want audio/wav", got)
			}
			postedWAV, _ = io.ReadAll(r.Body)
			var placement map[string]string
			encoded := r.Header.Get("X-Cicada-Placement")
			decoded, decodeErr := base64.RawStdEncoding.DecodeString(encoded)
			if decodeErr != nil {
				t.Errorf("decode placement metadata: %v", decodeErr)
			} else if err := json.Unmarshal(decoded, &placement); err != nil {
				t.Errorf("decode placement JSON: %v", err)
			}
			if placement["name"] != "vocal-part" || placement["track"] != "vocals-audio" || placement["at"] != "@1.1.1" {
				t.Errorf("unexpected placement metadata: %#v", placement)
			}
			var request struct {
				Revision       string `json:"revision"`
				SourceRevision string `json:"source_revision"`
				Generation     string `json:"generation"`
				RequestID      string `json:"request_id"`
			}
			if err := json.Unmarshal(decoded, &request); err != nil {
				t.Errorf("decode write preconditions: %v", err)
			}
			if request.Revision != "rev-1" || request.SourceRevision != "sources-1" || request.Generation != "0" || request.RequestID == "" {
				t.Errorf("unexpected write preconditions: %+v", request)
			}
			_ = json.NewEncoder(w).Encode(map[string]string{
				"request_id": request.RequestID, "outcome": "committed", "revision": "rev-2",
			})
		default:
			// Workspace page rendering also reads auxiliary resources; they are
			// irrelevant to this focused keep request.
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer backend.Close()

	b, err := newBackend(backend.URL)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := newApp(b)
	if err != nil {
		t.Fatal(err)
	}
	app := httptest.NewServer(handler)
	defer app.Close()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	jarClient := &http.Client{Jar: jar}

	// Open the same editing session as the user.
	page := getPage(t, jarClient, app.URL+vocalPath)
	csrf := tokenFromPage(t, page)
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for name, value := range map[string]string{
		"csrf_token":      csrf,
		"session":         string(sessionJSON),
		"revision":        "rev-1",
		"source_revision": "sources-1",
		"generation":      "0",
		"keep_name":       "vocal-part",
		"keep_track":      "vocals-audio",
		"keep_at":         "@1.1.1",
		"keep":            "1",
	} {
		if err := writer.WriteField(name, value); err != nil {
			t.Fatal(err)
		}
	}
	file, err := writer.CreateFormFile("takes", "generated.wav")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(take); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(http.MethodPost, app.URL+vocalRenderPath, &body)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.Header.Set("Origin", app.URL)
	response, err := jarClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	responseBody, readErr := io.ReadAll(response.Body)
	response.Body.Close()
	if readErr != nil {
		t.Fatal(readErr)
	}
	if response.StatusCode != http.StatusOK || !strings.Contains(string(responseBody), "Kept in song") {
		t.Fatalf("vocal keep response = %d %q", response.StatusCode, responseBody)
	}
	if len(postedWAV) == 0 {
		t.Fatal("vocal renderer did not post a WAV to the authorized backend")
	}

	kind, recipe, err := audioasset.ReadRecipe(bytes.NewReader(postedWAV))
	if err != nil {
		t.Fatalf("read recipe from posted WAV: %v", err)
	}
	if kind != "vocal" {
		t.Fatalf("posted WAV recipe kind = %q, want vocal", kind)
	}
	got, err := vocalstudio.Parse(bytes.NewReader(recipe))
	if err != nil {
		t.Fatalf("parse embedded vocal settings: %v", err)
	}
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("embedded session settings differ:\n got: %#v\nwant: %#v", got, expected)
	}
}
