package main

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"m31labs.dev/cicada/host/capture"
)

type calibrateFakeStream struct {
	mu      sync.Mutex
	audio   *backendStudioAudio
	lag     int
	silent  bool
	running bool
	stopCh  chan struct{}
	doneCh  chan struct{}
}

func (s *calibrateFakeStream) Play() error {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return nil
	}
	s.running = true
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	s.stopCh = stopCh
	s.doneCh = doneCh
	audio := s.audio
	lag := s.lag
	silent := s.silent
	s.mu.Unlock()

	go func() {
		defer close(doneCh)
		const period = 256
		const rate = 48000
		history := make([]float32, 0, rate*2)
		in := [][]float32{make([]float32, period), make([]float32, period)}
		out := [][]float32{make([]float32, period), make([]float32, period)}
		var frame uint64
		for {
			select {
			case <-stopCh:
				return
			default:
			}
			for i := 0; i < period; i++ {
				var s0 float32
				if !silent {
					idx := int(frame) + i - lag
					if idx >= 0 && idx < len(history) {
						s0 = history[idx]
					}
				}
				in[0][i] = s0
				in[1][i] = s0
			}
			audio.captureInput(capture.Block{
				DeviceEpoch:        1,
				DeviceFrame:        frame,
				SampleRate:         rate,
				Period:             period,
				Frames:             period,
				Layout:             capture.LayoutStereo,
				InputLatencyNano:   2_083_333,
				InputLatencyValid:  true,
				OutputLatencyNano:  2_083_333,
				OutputLatencyValid: true,
			}, in)
			if err := audio.renderPeriod(in, out); err != nil {
				return
			}
			history = append(history, out[0]...)
			frame += period
			time.Sleep(150 * time.Microsecond)
		}
	}()
	return nil
}

func (s *calibrateFakeStream) Pause() {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	s.running = false
	stopCh := s.stopCh
	doneCh := s.doneCh
	s.mu.Unlock()
	close(stopCh)
	<-doneCh
}

func (s *calibrateFakeStream) Close() error {
	s.Pause()
	return nil
}

type calibrateFakeDevice struct {
	*backendStudioAudio
	stream *calibrateFakeStream
}

func (d *calibrateFakeDevice) Play() error {
	d.backendStudioAudio.playing.Store(true)
	return d.stream.Play()
}

func (d *calibrateFakeDevice) Pause() {
	d.backendStudioAudio.playing.Store(false)
	d.stream.Pause()
}

func (d *calibrateFakeDevice) Close() error {
	d.Pause()
	return d.backendStudioAudio.Close()
}

func newCalibrateTestDevice(lag int, silent bool) *calibrateFakeDevice {
	audio, _ := simulatedCaptureAudio(256, zeroAudioSource{})
	st := &calibrateFakeStream{audio: audio, lag: lag, silent: silent}
	return &calibrateFakeDevice{backendStudioAudio: audio, stream: st}
}

func studioCalibrateCall(t *testing.T, handler http.Handler, method, target, rawBody, origin string) *httptest.ResponseRecorder {
	t.Helper()
	var bodyReader io.Reader
	if rawBody != "" {
		bodyReader = bytes.NewBufferString(rawBody)
	}
	if strings.HasPrefix(target, "/") {
		target = "http://127.0.0.1" + target
	}
	req := httptest.NewRequest(method, target, bodyReader)
	if rawBody != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestStudioAudioCalibrateMeasureApplyAndHealth(t *testing.T) {
	s, url := newHealthStudio(t)
	_ = url
	s.transport.sampleRate = 48000
	s.transport.audioNull = false
	s.transport.audioBackend = "tymbal"
	s.transport.audioOptions.InputEnabled = true
	s.transport.audioSettingsPath = filepath.Join(t.TempDir(), "audio-settings.json")
	s.transport.takeInputOpener = func(io.Reader, studioAudioOptions, string, int) (studioAudioDevice, error) {
		return newCalibrateTestDevice(317, false), nil
	}

	// Before measurement: GET returns measured=false.
	getBefore := studioCalibrateCall(t, s.routes(), http.MethodGet, "/api/audio/calibrate", "", "")
	if getBefore.Code != http.StatusOK {
		t.Fatalf("GET calibrate before = %d %s", getBefore.Code, getBefore.Body)
	}
	var beforeDoc struct {
		OK       bool                    `json:"ok"`
		Measured bool                    `json:"measured"`
		Result   *capture.LoopbackResult `json:"result"`
	}
	if err := json.Unmarshal(getBefore.Body.Bytes(), &beforeDoc); err != nil {
		t.Fatal(err)
	}
	if !beforeDoc.OK || beforeDoc.Measured || beforeDoc.Result != nil {
		t.Fatalf("unexpected initial GET calibrate: %+v", beforeDoc)
	}

	// Measure with 317-frame duplex loopback delay and apply residual offset.
	postResp := studioCalibrateCall(t, s.routes(), http.MethodPost, "/api/audio/calibrate", `{"apply":true,"order":10}`, "")
	if postResp.Code != http.StatusOK {
		t.Fatalf("POST calibrate = %d %s", postResp.Code, postResp.Body)
	}
	var postDoc struct {
		OK                bool                   `json:"ok"`
		Applied           bool                   `json:"applied"`
		RecordingOffsetMS float64                `json:"recording_offset_ms"`
		Result            capture.LoopbackResult `json:"result"`
	}
	if err := json.Unmarshal(postResp.Body.Bytes(), &postDoc); err != nil {
		t.Fatal(err)
	}
	if !postDoc.OK || !postDoc.Applied {
		t.Fatalf("POST calibrate expected ok+applied, got %+v", postDoc)
	}
	if postDoc.Result.TotalFrames != 317 {
		t.Fatalf("TotalFrames = %d, want 317", postDoc.Result.TotalFrames)
	}
	if postDoc.Result.ReportedRTLFrames != 200 || postDoc.Result.RemainingFrames != 117 {
		t.Fatalf("Reported=%d Remaining=%d, want 200/117", postDoc.Result.ReportedRTLFrames, postDoc.Result.RemainingFrames)
	}
	if !postDoc.Result.Calibration.Valid || postDoc.Result.SNRDB < 18 {
		t.Fatalf("unexpected calibration/SNR: %+v", postDoc.Result)
	}
	wantOffsetMS := math.Round(postDoc.Result.RemainingMS*100) / 100
	if postDoc.RecordingOffsetMS != wantOffsetMS || s.transport.audioOptions.RecordingOffsetMS != wantOffsetMS {
		t.Fatalf("RecordingOffsetMS = %v (stored %v), want %v", postDoc.RecordingOffsetMS, s.transport.audioOptions.RecordingOffsetMS, wantOffsetMS)
	}

	// GET persists the measured result.
	getAfter := studioCalibrateCall(t, s.routes(), http.MethodGet, "/api/audio/calibrate", "", "")
	if getAfter.Code != http.StatusOK {
		t.Fatalf("GET calibrate after = %d", getAfter.Code)
	}
	var afterDoc struct {
		OK       bool                    `json:"ok"`
		Measured bool                    `json:"measured"`
		Result   *capture.LoopbackResult `json:"result"`
	}
	if err := json.Unmarshal(getAfter.Body.Bytes(), &afterDoc); err != nil {
		t.Fatal(err)
	}
	if !afterDoc.Measured || afterDoc.Result == nil || afterDoc.Result.TotalFrames != 317 {
		t.Fatalf("GET calibrate after = %+v, want persisted 317", afterDoc)
	}

	// GET /api/health exposes loopback telemetry.
	healthResp := studioCalibrateCall(t, s.routes(), http.MethodGet, "/api/health", "", "")
	if healthResp.Code != http.StatusOK {
		t.Fatalf("GET /api/health = %d", healthResp.Code)
	}
	var healthDoc studioHealthDocument
	if err := json.Unmarshal(healthResp.Body.Bytes(), &healthDoc); err != nil {
		t.Fatal(err)
	}
	if healthDoc.Loopback == nil || healthDoc.Loopback.TotalFrames != 317 {
		t.Fatalf("GET /api/health loopback = %+v, want TotalFrames=317", healthDoc.Loopback)
	}
}

func TestStudioAudioCalibrateRefusals(t *testing.T) {
	s, _ := newHealthStudio(t)
	s.transport.sampleRate = 48000
	s.transport.audioNull = false
	s.transport.audioBackend = "tymbal"
	s.transport.audioOptions.InputEnabled = false
	s.transport.takeInputOpener = func(io.Reader, studioAudioOptions, string, int) (studioAudioDevice, error) {
		return newCalibrateTestDevice(317, true), nil
	}

	// Cross-origin blocked.
	if resp := studioCalibrateCall(t, s.routes(), http.MethodPost, "/api/audio/calibrate", `{}`, "https://evil.example"); resp.Code != http.StatusForbidden {
		t.Fatalf("cross-origin = %d, want 403", resp.Code)
	}
	// Unknown JSON field rejected.
	if resp := studioCalibrateCall(t, s.routes(), http.MethodPost, "/api/audio/calibrate", `{"bogus":1}`, ""); resp.Code != http.StatusBadRequest {
		t.Fatalf("unknown field = %d, want 400", resp.Code)
	}
	// Bad order rejected.
	if resp := studioCalibrateCall(t, s.routes(), http.MethodPost, "/api/audio/calibrate", `{"order":9}`, ""); resp.Code != http.StatusBadRequest {
		t.Fatalf("bad order = %d, want 400", resp.Code)
	}
	// Disabled input -> 422.
	if resp := studioCalibrateCall(t, s.routes(), http.MethodPost, "/api/audio/calibrate", `{}`, ""); resp.Code != http.StatusUnprocessableEntity {
		t.Fatalf("input disabled = %d, want 422 (%s)", resp.Code, resp.Body)
	}
	// Already playing -> 409.
	s.transport.audioOptions.InputEnabled = true
	s.transport.playing = true
	if resp := studioCalibrateCall(t, s.routes(), http.MethodPost, "/api/audio/calibrate", `{}`, ""); resp.Code != http.StatusConflict {
		t.Fatalf("playing = %d, want 409 (%s)", resp.Code, resp.Body)
	}
	// Null/browser backend -> 422.
	s.transport.playing = false
	s.transport.audioNull = true
	if resp := studioCalibrateCall(t, s.routes(), http.MethodPost, "/api/audio/calibrate", `{}`, ""); resp.Code != http.StatusUnprocessableEntity {
		t.Fatalf("audioNull = %d, want 422 (%s)", resp.Code, resp.Body)
	}
	// Silent/no loopback signal -> 422.
	s.transport.audioNull = false
	resp := studioCalibrateCall(t, s.routes(), http.MethodPost, "/api/audio/calibrate", `{"order":10}`, "")
	if resp.Code != http.StatusUnprocessableEntity || !strings.Contains(resp.Body.String(), "not detected") {
		t.Fatalf("silent loopback = %d %s, want 422 not detected", resp.Code, resp.Body)
	}
}
