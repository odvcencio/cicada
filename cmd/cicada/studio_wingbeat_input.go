package main

import (
	"fmt"
	"runtime"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/host/liveplay"
	"m31labs.dev/cicada/internal/audiobackend"
	"m31labs.dev/cicada/internal/wingbeat"
)

type wingbeatInputDevice struct {
	SourceRate    int     `json:"source_rate,omitempty"`
	Rate          int     `json:"rate,omitempty"`
	Name          string  `json:"name,omitempty"`
	Channels      int     `json:"channels"`
	OffsetMS      float64 `json:"offset_ms"`
	Reason        string  `json:"reason,omitempty"`
	deviceID      string
	route         string
	profileRoute  calibrationRoute
	profilePeriod int
}

// Discovery is read-only. Only Studio's normal audio settings flow can
// request microphone permission or enable a native input device.
func (s *studio) wingbeatInput(refresh bool) wingbeatInputDevice {
	t := s.transport
	t.mu.Lock()
	opts, name := t.audioOptions, t.selectedAudioBackend()
	a := nativeInputDevice(t.audio)
	cached := t.wingbeatInventory
	profiles := t.profiles
	t.mu.Unlock()
	d := wingbeatInputDevice{OffsetMS: opts.RecordingOffsetMS, route: opts.InputDevice}
	if s.browserAudio || name != string(audiobackend.Tymbal) {
		d.Reason = "Choose native audio to record an input"
		return d
	}
	if !opts.InputEnabled {
		d.Reason = "Enable input in Studio audio settings"
		return d
	}
	if a != nil {
		d.profileRoute, d.profilePeriod = a.calibrationRoute(), a.actual.FramesPerPeriod
		d.OffsetMS = profileOffset(opts.RecordingOffsetMS, profiles, d.profileRoute, d.profilePeriod)
		d.deviceID = a.actual.CaptureID
		d.Name, d.Channels = a.inputName, a.actual.CaptureChannels
		d.SourceRate, d.Rate = a.actual.CaptureRate, a.actual.SampleRate
		if d.Channels == 0 {
			d.Reason = "No input is open. Check Studio audio settings"
		}
		return d
	}
	// Share explicit Audio device refreshes. Slider moves and status polls
	// reuse the inventory. Always recheck before arming a physical input.
	if cached == nil || refresh {
		inv, err := enumerateStudioAudio(name)
		if err != nil {
			d.Reason = "Cannot read Studio input devices"
			return d
		}
		t.mu.Lock()
		if t.wingbeatInventory == cached {
			t.wingbeatInventory = &inv
		}
		t.mu.Unlock()
		cached = &inv
	}
	inv := cached
	if inv.InputAccess != audiobackend.InputAccessGranted {
		d.Reason = "Allow microphone access in Studio audio settings"
		return d
	}
	d.profileRoute = inventoryRoute(*inv, opts)
	d.OffsetMS = profileOffset(opts.RecordingOffsetMS, profiles, d.profileRoute, 0)
	return d.fromDevices(inv.Devices, opts, runtime.GOOS)
}

// Report the separate device clocks before arming a converted WASAPI input.
func (d wingbeatInputDevice) fromDevices(devices []studioAudioDeviceInfo, opts studioAudioOptions, goos string) wingbeatInputDevice {
	var in, out int
	for _, dev := range devices {
		if dev.Inputs > 0 && ((opts.InputDevice == "" && dev.DefaultInput) || (opts.InputDevice != "" && dev.ID == opts.InputDevice)) {
			d.deviceID = dev.ID
			d.Name, d.Channels = dev.Name, min(capture.MaxInputChannels, dev.Inputs)
			in = dev.SampleRate
		}
		if dev.Outputs > 0 && ((opts.OutputDevice == "" && dev.DefaultOutput) || (opts.OutputDevice != "" && dev.ID == opts.OutputDevice)) {
			out = dev.SampleRate
		}
	}
	if d.Channels == 0 {
		d.Reason = "No recording input is available"
	} else if goos == "windows" && in > 0 && out > 0 && in != out {
		d.SourceRate, d.Rate = in, out
	}
	return d
}

func (d wingbeatInputDevice) selection(req soundRequest) (*wingbeat.InputMix, error) {
	if req.Input == "" {
		if req.InputGain != nil {
			return nil, fmt.Errorf("input_gain needs an explicit input channel")
		}
		return nil, nil
	}
	mix := wingbeat.InputMix{Source: req.Input, Gain: 1, OffsetMS: d.OffsetMS}
	if req.InputGain != nil {
		mix.Gain = float32(*req.InputGain)
	}
	if err := mix.Validate(); err != nil {
		return nil, err
	}
	if d.Reason != "" {
		return nil, fmt.Errorf("%s", d.Reason)
	}
	if mix.MonoChannel() > d.Channels || req.Input == "stereo" && d.Channels < 2 {
		return nil, fmt.Errorf("selected input %s is unavailable on the current device", req.Input)
	}
	return &mix, nil
}

func (t *studioTransport) recordWingbeat(m wingbeat.Mix, in *wingbeat.InputMix, d wingbeatInputDevice, dir, revision string, tracks bool) (*wingbeat.Take, error) {
	if in == nil {
		return t.performance.RecordSession(m, nil, dir, revision, tracks)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	opts := t.audioOptions
	if t.calibrationBusy || !opts.InputEnabled || opts.InputDevice != d.route || profileOffset(opts.RecordingOffsetMS, t.profiles, d.profileRoute, d.profilePeriod) != d.OffsetMS {
		return nil, fmt.Errorf("audio settings changed, refresh Wingbeat")
	}
	take, err := t.performance.RecordSession(m, in, dir, revision, tracks)
	if err == nil {
		t.wingbeatRoute, t.wingbeatOffset = d.profileRoute.ID, d.OffsetMS
	}
	return take, err
}

// The player survives Pause but a native input stream may not. Keep one
// observer on the player and bind the current device before every Play.
func (t *studioTransport) playPerformanceAudio(dev studioAudioDevice) error {
	native := nativeInputDevice(dev)
	if t.performance.RecordingInput() && t.wingbeatRoute != "" {
		r := openedRoute(dev)
		if r.ID != t.wingbeatRoute || profileOffset(t.audioOptions.RecordingOffsetMS, t.profiles, r, dev.Snapshot().PeriodFrames) != t.wingbeatOffset {
			return fmt.Errorf("audio route or timing changed, rearm Wingbeat")
		}
	}
	t.performanceInput.Store(native)
	if err := dev.Play(); err != nil {
		t.performanceInput.Store(nil)
		return err
	}
	return nil
}

func (t *studioTransport) observePerformance(p liveplay.Performance, l, r []float32) {
	if native := t.performanceInput.Load(); native != nil && !native.rawOutput {
		native.observeWingbeat(&t.performance, p, l, r)
	} else {
		t.performance.Observe(p, l, r)
	}
}
