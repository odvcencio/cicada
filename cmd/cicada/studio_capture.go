package main

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"time"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/internal/audiobackend"
	"m31labs.dev/cicada/kernel/seq"
)

// Manual correction is the residual after reported device timing, pinned to
// the currently opened device. Wait only on the control side for its first
// clock observation; the capture/render callback never waits.
func (t *studioTransport) recordingCalibration() (capture.Calibration, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.recordingCalibrationLocked()
}

func (t *studioTransport) recordingCalibrationLocked() (capture.Calibration, error) {
	ms := t.audioOptions.RecordingOffsetMS
	if t.audio != nil && len(t.profiles) > 0 {
		ms = profileOffset(ms, t.profiles, openedRoute(t.audio), t.audio.Snapshot().PeriodFrames)
	}
	if ms == 0 {
		return capture.Calibration{}, nil
	}
	device, ok := t.audio.(interface{ CaptureDeviceEpoch() uint64 })
	if !ok {
		return capture.Calibration{}, fmt.Errorf("recording timing correction requires a native input clock")
	}
	deadline := time.Now().Add(250 * time.Millisecond)
	for {
		if epoch := device.CaptureDeviceEpoch(); epoch != 0 {
			return capture.Calibration{DeviceEpoch: epoch, RemainingFrames: vocalMillisecondsFrames(ms, t.sampleRate), Valid: true}, nil
		}
		if !time.Now().Before(deadline) {
			return capture.Calibration{}, fmt.Errorf("microphone clock is not ready; retry recording timing correction")
		}
		time.Sleep(time.Millisecond)
	}
}

// The backing can end before the mapped input reaches punch-out. Keep duplex
// callbacks running through that tail; the recorder stops on its input boundary.
func (t *studioTransport) captureRunningLocked() bool {
	if t.audio == nil {
		return false
	}
	snapshot := t.audio.Snapshot()
	return snapshot.Capture != nil && snapshot.Capture.Recording
}

// armCapture admits a prepared ring/writer and opens the device without starting
// the score. The native take writer supplies this Recorder; browser capture is
// a separate host. Mono/stereo input must use the existing duplex device clock.
func (t *studioTransport) armCapture(recorder *capture.Recorder, preparedMode ...string) error {
	t.pollMu.Lock()
	defer t.pollMu.Unlock()
	rate, err := t.ensureSampleRate()
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.audioOptions.InputEnabled {
		return fmt.Errorf("enable duplex input before arming capture")
	}
	t.stopPreviewLocked()
	opened := false
	if t.audio == nil {
		open := t.takeInputOpener
		if open == nil {
			open = openStudioRecordingAudio
		}
		t.audio, err = open(t.stream, t.audioOptions, t.selectedAudioBackend(), rate)
		if err != nil {
			return err
		}
		opened = true
	}
	if len(preparedMode) > 0 {
		device, ok := t.audio.(interface{ SetPreparedCaptureMode(string) })
		if !ok {
			if opened {
				_ = t.audio.Close()
				t.audio = nil
			}
			return fmt.Errorf("this audio backend cannot select the prepared input channel")
		}
		device.SetPreparedCaptureMode(preparedMode[0])
		defer device.SetPreparedCaptureMode("")
	}
	if err := t.audio.ArmCapture(recorder); err != nil {
		if opened {
			_ = t.audio.Close()
			t.audio = nil
		}
		return err
	}
	t.preparedCapture = len(preparedMode) > 0
	return nil
}

// startCapture uses the score's tempo and declared count-in, or one bar by default.
// Calibration is the residual after
// clock mapping, never the full measured round-trip offset.
func (t *studioTransport) startCapture(calibration capture.Calibration) error {
	t.mu.Lock()
	if t.audio == nil || !t.audio.Armed() {
		t.mu.Unlock()
		return fmt.Errorf("arm capture before recording")
	}
	if t.playing {
		t.mu.Unlock()
		return fmt.Errorf("pause playback before starting count-in")
	}
	// A paused armed device can have an advanced playback cursor. Discard that
	// stream so count-in placement is relative to a fresh recording origin.
	t.stopLocked()
	t.pendingCapture = &calibration
	t.mu.Unlock()
	if err := t.start(); err != nil {
		t.mu.Lock()
		t.pendingCapture = nil
		t.mu.Unlock()
		return err
	}
	return nil
}

// prepareCaptureLocked takes the meter map of the stream that will play,
// because a fresh stream is stored on t only after its count-in is prepared.
func (t *studioTransport) prepareCaptureLocked(audio studioAudioDevice, meterMap seq.MeterMap, bpmMilli int64, bars int) error {
	if t.pendingCapture == nil {
		return nil
	}
	calibration := *t.pendingCapture
	t.pendingCapture = nil
	if !calibration.Valid {
		var err error
		calibration, err = t.recordingCalibrationLocked()
		if err != nil {
			return err
		}
	}
	countIn, err := capture.NewCountIn(meterMap, t.sampleRate, bpmMilli, bars)
	if err != nil {
		return err
	}
	return audio.BeginCapture(countIn, calibration)
}

func (t *studioTransport) disarmCapture() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.preparedCapture = false
	if t.audio == nil {
		return nil
	}
	err := t.audio.DisarmCapture()
	t.lastInput = t.audio.Snapshot()
	if !t.playing && t.audio.StopClosesDevice() {
		closeErr := t.audio.Close()
		t.audio = nil
		if err == nil {
			err = closeErr
		}
	}
	return err
}

type studioCalibrateRequest struct {
	Mode      string `json:"mode,omitempty"`
	ProfileID string `json:"profile_id,omitempty"`
	Apply     bool   `json:"apply"`
	Order     int    `json:"order"`
}

func (s *studio) audioCalibrateGet(w http.ResponseWriter, _ *http.Request) {
	var res *capture.LoopbackResult
	var status calibrationStatus
	if s.transport != nil {
		inv := s.transport.calibrationInventory()
		s.transport.mu.Lock()
		status = s.transport.calibrationStatusLocked(inventoryRoute(inv, s.transport.audioOptions))
		if s.transport.lastLoopback != nil {
			cp := *s.transport.lastLoopback
			res = &cp
		}
		s.transport.mu.Unlock()
	}
	w.Header().Set("Cache-Control", "no-store")
	studioJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"measured": res != nil, "calibration": status,
		"result": res,
	})
}

func (s *studio) audioCalibratePost(w http.ResponseWriter, r *http.Request) {
	if !studioSameOrigin(r) {
		studioJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin loopback calibration is not allowed"})
		return
	}
	var req studioCalibrateRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil && err != io.EOF {
		studioJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if dec.Decode(new(any)) != io.EOF {
		studioPluginError(w, 400, "usage", "expected one calibration request")
		return
	}
	s.runAudioCalibration(w, r, req)
}

func (s *studio) runAudioCalibration(w http.ResponseWriter, r *http.Request, req studioCalibrateRequest) {
	if req.Mode == "status" {
		s.audioCalibrateGet(w, r)
		return
	}
	if req.Mode != "" && (req.Mode != "auto" && req.Mode != "check" && req.Mode != "forget" || req.ProfileID == "" || req.Apply || req.Order != 0) {
		studioPluginError(w, 400, "usage", "choose auto, check or forget with profile_id from calibration status")
		return
	}
	if req.Order != 0 && (req.Order < 10 || req.Order > 15) {
		studioJSON(w, http.StatusBadRequest, map[string]string{"error": "loopback order must be between 10 and 15"})
		return
	}
	t := s.transport
	if t == nil || s.browserAudio || t.audioNull || t.selectedAudioBackend() == "browser" || t.selectedAudioBackend() == string(audiobackend.Null) {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "loopback calibration requires a native duplex audio backend"})
		return
	}

	t.pollMu.Lock()
	defer t.pollMu.Unlock()

	if req.Mode == "forget" {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.calibrationBlockedLocked() {
			studioPluginError(w, 409, "busy", "stop playback and capture before changing calibration")
			return
		}
		if matchingProfile(t.profiles, req.ProfileID) == nil {
			studioPluginError(w, 404, "profile", "unknown calibration profile")
			return
		}
		if err := t.replaceProfileLocked(req.ProfileID, nil); err != nil {
			studioPluginError(w, 500, "settings", err.Error())
			return
		}
		t.lastLoopback = nil
		studioJSON(w, 200, map[string]any{"ok": true, "forgotten": req.ProfileID})
		return
	}
	rate, err := t.ensureSampleRate()
	if err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		return
	}

	t.mu.Lock()
	options := t.audioOptions
	if options == (studioAudioOptions{}) {
		options = defaultStudioAudioOptions()
	}
	options = normalizeStudioAudioOptions(options)
	if !options.InputEnabled {
		t.mu.Unlock()
		studioJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "enable duplex input before measuring loopback latency"})
		return
	}
	if t.calibrationBlockedLocked() {
		t.mu.Unlock()
		studioJSON(w, http.StatusConflict, map[string]string{"error": "stop playback and capture before measuring loopback latency"})
		return
	}
	dev := t.audio
	opened := false
	if dev == nil {
		open := t.takeInputOpener
		if open == nil {
			open = openStudioRecordingAudio
		}
		dev, err = open(t.stream, options, t.selectedAudioBackend(), rate)
		if err != nil {
			t.mu.Unlock()
			studioJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			return
		}
		opened = true
	}
	if opened {
		defer dev.Close()
	}
	route := openedRoute(dev)
	if req.Mode != "" && (route.ID != req.ProfileID || route.Rate != rate) {
		t.mu.Unlock()
		studioPluginError(w, 409, "profile", "device or sample rate changed, refresh calibration status")
		return
	}
	if req.Mode == "check" && matchingProfile(t.profiles, route.ID) == nil {
		t.mu.Unlock()
		studioPluginError(w, 422, "profile", "calibrate this route before checking it")
		return
	}
	if !opened && dev.StopClosesDevice() {
		// Calibration pauses the device. Native streams cannot restart once paused.
		defer func() {
			t.mu.Lock()
			if t.audio == dev {
				t.audio = nil
			}
			t.mu.Unlock()
			_ = dev.Close()
		}()
	}
	t.calibrationBusy = true
	t.mu.Unlock()
	defer func() { t.mu.Lock(); t.calibrationBusy = false; t.mu.Unlock() }()
	passes := 1
	cfg := capture.LoopbackConfig{SampleRate: rate, Order: req.Order}
	if req.Mode != "" {
		cfg = profileProbe(rate)
		if req.Mode == "auto" {
			passes = 3
		}
	}
	results, err := measureTiming(r.Context(), dev, cfg, passes)
	if err != nil {
		code := 422
		if r.Context().Err() != nil {
			code = 408
		}
		studioPluginError(w, code, "measurement", err.Error())
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := r.Context().Err(); err != nil {
		studioPluginError(w, 408, "cancelled", err.Error())
		return
	}
	result := results[len(results)/2]
	t.lastLoopback = &result
	applied := false
	period := dev.Snapshot().PeriodFrames
	if req.Mode != "" {
		if err := validateProbes(results); err != nil {
			studioPluginError(w, 422, "unreliable", err.Error())
			return
		}
		if req.Mode == "auto" {
			p := timingProfile{calibrationRoute: route, Measured: time.Now().UTC(), Period: period, OffsetMS: math.Round(result.RemainingMS*100) / 100, RoundTripMS: result.TotalMS, SNR: result.SNRDB, Spread: results[len(results)-1].RemainingMS - results[0].RemainingMS}
			if err := t.replaceProfileLocked(route.ID, &p); err != nil {
				studioPluginError(w, 500, "settings", err.Error())
				return
			}
			applied = true
		} else {
			saved := matchingProfile(t.profiles, route.ID)
			delta := result.RemainingMS - saved.OffsetMS
			t.timingCheck = &timingCheck{ID: route.ID, Delta: delta, Drift: math.Abs(delta) >= 2 || period != saved.Period}
		}
	} else if req.Apply && result.Calibration.Valid {
		options.RecordingOffsetMS = math.Round(max(-500, min(500, result.RemainingMS))*100) / 100
		if err := t.saveTimingLocked(options, t.profiles); err != nil {
			studioPluginError(w, 500, "settings", err.Error())
			return
		}
		applied = true
	}
	status := t.calibrationStatusLocked(route)
	w.Header().Set("Cache-Control", "no-store")
	studioJSON(w, 200, map[string]any{"ok": true, "applied": applied, "recording_offset_ms": status.Offset, "result": result, "passes": passes, "calibration": status})
}
