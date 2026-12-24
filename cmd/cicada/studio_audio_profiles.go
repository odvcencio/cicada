package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"time"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/internal/audiobackend"
)

// Hash resolved device IDs, never the empty system-default selector or the
// display names. Names are labels only and can change after a driver update.
type calibrationRoute struct {
	ID        string `json:"profile_id"`
	Host      string `json:"host"`
	Input     string `json:"input"`
	Output    string `json:"output"`
	InputRate int    `json:"input_rate"`
	Rate      int    `json:"rate"`
	Buffer    int    `json:"buffer"`
}

func (r calibrationRoute) identify(in, out string) calibrationRoute {
	if in == "" || out == "" || r.Host == "" || r.InputRate <= 0 || r.Rate <= 0 {
		return calibrationRoute{}
	}
	data, _ := json.Marshal([]any{r.Host, in, out, r.InputRate, r.Rate, r.Buffer})
	r.ID = fmt.Sprintf("%x", sha256.Sum256(data))[:24]
	return r
}

func inventoryRoute(inv studioAudioInventory, opt studioAudioOptions) calibrationRoute {
	r := calibrationRoute{Host: inv.Host, Buffer: normalizeStudioAudioOptions(opt).PeriodFrames}
	var in, out string
	for _, d := range inv.Devices {
		if d.Inputs > 0 && ((opt.InputDevice == "" && d.DefaultInput) || (opt.InputDevice != "" && opt.InputDevice == d.ID)) {
			in, r.Input, r.InputRate = d.ID, d.Name, d.SampleRate
		}
		if d.Outputs > 0 && ((opt.OutputDevice == "" && d.DefaultOutput) || (opt.OutputDevice != "" && opt.OutputDevice == d.ID)) {
			out, r.Output, r.Rate = d.ID, d.Name, d.SampleRate
		}
	}
	return r.identify(in, out)
}

func (a *backendStudioAudio) nativeInput() *backendStudioAudio { return a }

func (a *backendStudioAudio) calibrationRoute() calibrationRoute {
	f := a.actual
	r := calibrationRoute{Host: f.Host, Input: f.CaptureDevice, Output: f.Device, InputRate: f.CaptureRate, Rate: f.SampleRate, Buffer: a.requestedPeriodFrames}
	return r.identify(f.CaptureID, f.DeviceID)
}

func openedRoute(dev studioAudioDevice) calibrationRoute {
	if a := nativeInputDevice(dev); a != nil {
		return a.calibrationRoute()
	}
	return calibrationRoute{}
}

type timingProfile struct {
	calibrationRoute
	Measured    time.Time `json:"measured_at"`
	Period      int       `json:"period"`
	OffsetMS    float64   `json:"offset_ms"`
	RoundTripMS float64   `json:"round_trip_ms"`
	SNR         float64   `json:"snr_db"`
	Spread      float64   `json:"spread_ms"`
}

type timingCheck struct {
	ID    string  `json:"profile_id"`
	Delta float64 `json:"change_ms"`
	Drift bool    `json:"drift"`
}

const maxTimingProfiles = 32

func validateTimingProfiles(profiles []timingProfile) error {
	if len(profiles) > maxTimingProfiles {
		return fmt.Errorf("all %d timing profiles are in use, forget a profile first", maxTimingProfiles)
	}
	seen := map[string]bool{}
	for _, p := range profiles {
		if len(p.ID) != 24 || seen[p.ID] || p.InputRate <= 0 || p.Rate <= 0 || p.Buffer <= 0 || p.Period <= 0 || p.Measured.IsZero() || math.Abs(p.OffsetMS) > 500 || p.SNR < 18 || p.Spread < 0 || p.Spread > 2 {
			return fmt.Errorf("invalid audio timing profile")
		}
		seen[p.ID] = true
	}
	return nil
}

func matchingProfile(profiles []timingProfile, id string) *timingProfile {
	for i := range profiles {
		if profiles[i].ID == id {
			return &profiles[i]
		}
	}
	return nil
}

// A nonzero manual override wins. A saved profile is never copied into
// the global manual setting, even if the OS switches default endpoints.
func profileOffset(manual float64, profiles []timingProfile, route calibrationRoute, period int) float64 {
	if manual == 0 {
		if p := matchingProfile(profiles, route.ID); p != nil && (period == 0 || period == p.Period) {
			return p.OffsetMS
		}
	}
	return manual
}

// Caller holds t.mu. Publish only after the complete settings write succeeds.
func (t *studioTransport) saveTimingLocked(options studioAudioOptions, profiles []timingProfile) error {
	if t.audioSettingsErr != nil {
		return t.audioSettingsErr
	}
	if err := validateTimingProfiles(profiles); err != nil {
		return err
	}
	if t.audioSettingsPath != "" {
		if err := saveStudioAudioSettings(t.audioSettingsPath, options, profiles...); err != nil {
			return fmt.Errorf("%w: %v", errStudioAudioSettings, err)
		}
		t.audioSettingsWarning = ""
	}
	t.audioOptions, t.profiles = options, profiles
	return nil
}

func (t *studioTransport) replaceProfileLocked(id string, p *timingProfile) error {
	next := make([]timingProfile, 0, len(t.profiles)+1)
	opt := t.audioOptions
	if p != nil {
		next = append(next, *p)
		opt.RecordingOffsetMS = 0
	}
	for _, old := range t.profiles {
		if old.ID != id {
			next = append(next, old)
		}
	}
	if err := t.saveTimingLocked(opt, next); err != nil {
		return err
	}
	t.timingCheck = nil
	return nil
}

type calibrationStatus struct {
	Schema     string           `json:"schema"`
	Route      calibrationRoute `json:"route"`
	Profiles   []timingProfile  `json:"profiles"`
	Active     *timingProfile   `json:"active,omitempty"`
	Offset     float64          `json:"offset_ms"`
	Manual     float64          `json:"manual_ms"`
	Check      *timingCheck     `json:"check,omitempty"`
	Drift      capture.Drift    `json:"clock_drift"`
	Persistent bool             `json:"persistent"`
	Enabled    bool             `json:"enabled"`
}

func (t *studioTransport) calibrationStatusLocked(route calibrationRoute) calibrationStatus {
	d := calibrationStatus{Schema: "cicada.calibration.v1", Profiles: append([]timingProfile{}, t.profiles...), Persistent: t.audioSettingsPath != "", Enabled: t.audioOptions.InputEnabled, Manual: t.audioOptions.RecordingOffsetMS}
	d.Drift.State = "unavailable"
	period := 0
	if t.audio != nil {
		a := t.audio.Snapshot()
		period, d.Drift = a.PeriodFrames, a.ClockDrift
		if actual := openedRoute(t.audio); actual.ID != "" {
			route = actual
		}
	}
	d.Route = route
	if d.Enabled && d.Manual == 0 {
		if p := matchingProfile(d.Profiles, route.ID); p != nil && (period == 0 || p.Period == period) {
			d.Active = p
		}
	}
	d.Offset = d.Manual
	if d.Active != nil {
		d.Offset = d.Active.OffsetMS
	}
	if t.timingCheck != nil && t.timingCheck.ID == route.ID {
		d.Check = t.timingCheck
	}
	return d
}

func (t *studioTransport) calibrationInventory() studioAudioInventory {
	if t.selectedAudioBackend() != string(audiobackend.Tymbal) {
		return studioAudioInventory{}
	}
	inv, _ := enumerateStudioAudio(t.selectedAudioBackend())
	return inv
}

// A system default may change between arming Wingbeat and pressing Play.
func (t *studioTransport) openPlaybackAudio(src io.Reader, rate int) (studioAudioDevice, error) {
	dev, err := openStudioAudio(src, t.audioOptions, t.selectedAudioBackend(), rate)
	if err == nil && t.performance.RecordingInput() && t.wingbeatRoute != "" {
		r := openedRoute(dev)
		if r.ID != t.wingbeatRoute || profileOffset(t.audioOptions.RecordingOffsetMS, t.profiles, r, dev.Snapshot().PeriodFrames) != t.wingbeatOffset {
			_ = dev.Close()
			return nil, fmt.Errorf("audio route or timing changed, rearm Wingbeat")
		}
	}
	return dev, err
}

func (t *studioTransport) calibrationBlockedLocked() bool {
	return t.playing || t.preview != nil || t.preparedCapture || t.captureRunningLocked() || t.performance.RecordingInput() || t.calibrationBusy || (t.audio != nil && t.audio.Armed())
}

func profileProbe(rate int) capture.LoopbackConfig {
	return capture.LoopbackConfig{SampleRate: rate, Order: 15, LeadInMS: 300, TailMS: 650, MaxLagMS: 650, Amplitude: .075}
}

// Keep the same open stream for all passes. Analyze off the callback after
// both halves of each runner finish. Never publish a partial measurement.
func measureTiming(ctx context.Context, dev studioAudioDevice, cfg capture.LoopbackConfig, passes int) ([]capture.LoopbackResult, error) {
	setter, ok := dev.(interface{ SetLoopbackRunner(*capture.LoopbackRunner) })
	if !ok {
		return nil, fmt.Errorf("this audio backend does not support loopback calibration")
	}
	before := dev.Snapshot().Dropouts
	var results []capture.LoopbackResult
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	defer setter.SetLoopbackRunner(nil)
	for i := range passes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		runner, err := capture.NewLoopbackRunner(cfg)
		if err != nil {
			return nil, err
		}
		setter.SetLoopbackRunner(runner)
		if i == 0 {
			if err := dev.Play(); err != nil {
				return nil, err
			}
			defer dev.Pause()
		}
		deadline := time.Now().Add(4 * time.Second)
		for !runner.Done() {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-ticker.C:
			}
			if err := dev.Err(); err != nil {
				return nil, err
			}
			if time.Now().After(deadline) {
				return nil, fmt.Errorf("loopback capture timed out")
			}
		}
		if dev.Snapshot().Dropouts > before {
			return nil, fmt.Errorf("audio dropped out during calibration, retry with a larger buffer")
		}
		result, err := runner.Result()
		if err != nil {
			return nil, fmt.Errorf("pass %d: %w (peak %.1f dBFS, SNR %.1f dB)", i+1, err, result.PeakDBFS, result.SNRDB)
		}
		results = append(results, result)
	}
	slices.SortFunc(results, func(a, b capture.LoopbackResult) int {
		if a.RemainingMS < b.RemainingMS {
			return -1
		}
		if a.RemainingMS > b.RemainingMS {
			return 1
		}
		return 0
	})
	return results, nil
}

func validateProbes(results []capture.LoopbackResult) error {
	for _, r := range results {
		if !r.Calibration.Valid {
			return fmt.Errorf("no reliable clock mapping for recording correction")
		}
		if r.AcousticWarning {
			return fmt.Errorf("ambiguous return, check the hardware loopback cable")
		}
		if math.Abs(r.RemainingMS) > 500 || r.SNRDB < 18 || r.TotalMS < 0 || r.PeakDBFS >= 0 {
			return fmt.Errorf("loopback outside timing or level limits, check the input gain and route")
		}
	}
	if results[len(results)-1].RemainingMS-results[0].RemainingMS > 2 {
		return fmt.Errorf("return times vary by more than 2 ms, check clock routing")
	}
	return nil
}

func nativeInputDevice(dev studioAudioDevice) *backendStudioAudio {
	if d, ok := dev.(interface{ nativeInput() *backendStudioAudio }); ok {
		return d.nativeInput()
	}
	return nil
}
