package main

import (
	"context"
	"fmt"
	"io"
	"math"
	"strings"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/internal/audiobackend"
	"m31labs.dev/cicada/kernel/fx/ampcab"
	"m31labs.dev/cicada/kernel/fx/vocoder"
)

type studioAudioOptions struct {
	InputDevice       string           `json:"inputDevice"`
	OutputDevice      string           `json:"outputDevice"`
	InputEnabled      bool             `json:"inputEnabled"`
	MonitorMuted      bool             `json:"monitorMuted"`
	MonitorGain       float32          `json:"monitorGain"`
	MonitorMode       string           `json:"monitorMode"`
	RecordingOffsetMS float64          `json:"recordingOffsetMS"`
	PeriodFrames      int              `json:"periodFrames"`
	VocoderEnabled    bool             `json:"vocoderEnabled,omitempty"`
	Vocoder           vocoder.Settings `json:"vocoder,omitzero"`
	AmpEnabled        bool             `json:"ampEnabled"`
	AmpDrive          float32          `json:"ampDrive"`
	AmpTone           float32          `json:"ampTone"`
	AmpOutput         float32          `json:"ampOutput"`
	AmpCabinet        int              `json:"ampCabinet"`
}

type studioAudioDeviceInfo struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	Inputs            int    `json:"inputs"`
	Outputs           int    `json:"outputs"`
	SampleRate        int    `json:"sampleRate"`
	DefaultInput      bool   `json:"defaultInput"`
	DefaultOutput     bool   `json:"defaultOutput"`
	MinPeriod         int    `json:"minPeriod,omitempty"`
	MaxPeriod         int    `json:"maxPeriod,omitempty"`
	DefaultPeriod     int    `json:"defaultPeriod,omitempty"`
	FundamentalPeriod int    `json:"fundamentalPeriod,omitempty"`
}

type studioAudioInventory struct {
	Supported        bool                     `json:"supported"`
	CaptureSupported bool                     `json:"captureSupported"`
	InputAccess      audiobackend.InputAccess `json:"inputAccess,omitempty"`
	InputMessage     string                   `json:"inputMessage,omitempty"`
	Backend          string                   `json:"backend"`
	BackendName      string                   `json:"backendName"`
	Host             string                   `json:"host,omitempty"`
	Message          string                   `json:"message,omitempty"`
	Devices          []studioAudioDeviceInfo  `json:"devices"`
	BufferChoices    []int                    `json:"bufferChoices"`
}

type studioAudioSnapshot struct {
	ClockDrift             capture.Drift               `json:"clockDrift"`
	Backend                string                      `json:"backend"`
	BackendName            string                      `json:"backendName"`
	Host                   string                      `json:"host,omitempty"`
	InputName              string                      `json:"inputName,omitempty"`
	OutputName             string                      `json:"outputName,omitempty"`
	InputChannels          int                         `json:"inputChannels"`
	OutputChannels         int                         `json:"outputChannels"`
	SampleRate             int                         `json:"sampleRate"`
	PeriodFrames           int                         `json:"periodFrames"`
	InputLatencyMS         float64                     `json:"inputLatencyMs"`
	OutputLatencyMS        float64                     `json:"outputLatencyMs"`
	InputLatencyKnown      bool                        `json:"inputLatencyKnown"`
	OutputLatencyKnown     bool                        `json:"outputLatencyKnown"`
	InputPeakL             float32                     `json:"inputPeakL"`
	InputPeakR             float32                     `json:"inputPeakR"`
	InputHeldL             float32                     `json:"inputHeldL"`
	InputHeldR             float32                     `json:"inputHeldR"`
	InputSession           uint64                      `json:"inputSession"`
	OutputPeakL            float32                     `json:"outputPeakL"`
	OutputPeakR            float32                     `json:"outputPeakR"`
	Dropouts               uint64                      `json:"dropouts"`
	Late                   uint64                      `json:"late"`
	Callbacks              uint64                      `json:"callbacks"`
	CallbackMaxUS          float64                     `json:"callbackMaxUs"`
	RequestedPeriodFrames  int                         `json:"requestedPeriodFrames"`
	PeriodMS               float64                     `json:"periodMs"`
	DevicePeriods          int                         `json:"devicePeriods"`
	ReportedRoundTripMS    float64                     `json:"reportedRoundTripMs"`
	ReportedRoundTripKnown bool                        `json:"reportedRoundTripKnown"`
	MonitorFXLatencyFrames int                         `json:"monitorFXLatencyFrames"`
	AudioPriority          string                      `json:"audioPriority,omitempty"`
	DeadlineKnown          bool                        `json:"deadlineKnown"`
	CallbackBudgetPercent  float64                     `json:"callbackBudgetPercent"`
	Warning                string                      `json:"warning,omitempty"`
	Error                  string                      `json:"error,omitempty"`
	Armed                  bool                        `json:"armed"`
	Capture                *capture.Snapshot           `json:"capture,omitempty"`
	CallbackTime           *audiobackend.TimingSummary `json:"callbackTime,omitempty"`
	WakeLate               *audiobackend.TimingSummary `json:"wakeLate,omitempty"`
	WakeInterval           *audiobackend.TimingSummary `json:"wakeInterval,omitempty"`
	CallbackLoopAllocs     uint64                      `json:"callbackLoopAllocs,omitempty"`
}

type studioAudioState struct {
	Inventory       studioAudioInventory `json:"inventory"`
	Options         studioAudioOptions   `json:"options"`
	Runtime         studioAudioSnapshot  `json:"runtime"`
	Playing         bool                 `json:"playing"`
	Status          string               `json:"status"`
	SettingsWarning string               `json:"settingsWarning,omitempty"`
}

// The active panel refreshes these reports without rediscovering endpoints.
// Polling this projection never opens, arms or reconfigures an audio device.
type studioAudioRuntimeState struct {
	Options studioAudioOptions  `json:"options"`
	Runtime studioAudioSnapshot `json:"runtime"`
	Playing bool                `json:"playing"`
}

func (t *studioTransport) audioRuntimeState() studioAudioRuntimeState {
	t.mu.Lock()
	defer t.mu.Unlock()
	options := t.audioOptions
	if options == (studioAudioOptions{}) {
		options = defaultStudioAudioOptions()
	}
	state := studioAudioRuntimeState{Options: normalizeStudioAudioOptions(options), Playing: t.playing}
	if t.audio != nil {
		state.Runtime = t.audio.Snapshot()
	}
	if state.Runtime.Error == "" {
		state.Runtime.Error = t.errText
	}
	return state
}

func (t *studioTransport) ensureSampleRate() (int, error) {
	t.mu.Lock()
	if t.sampleRate > 0 {
		rate := t.sampleRate
		t.mu.Unlock()
		return rate, nil
	}
	backendName := t.selectedAudioBackend()
	if t.audioOptions == (studioAudioOptions{}) {
		t.audioOptions = defaultStudioAudioOptions()
	}
	options := normalizeStudioAudioOptions(effectiveStudioAudioOptions(backendName, t.audioOptions))
	t.mu.Unlock()
	rate, err := studioAudioSampleRate(backendName, options)
	if err != nil {
		return 0, err
	}
	t.mu.Lock()
	if t.sampleRate == 0 {
		t.sampleRate = rate
	}
	rate = t.sampleRate
	t.mu.Unlock()
	return rate, nil
}

func (t *studioTransport) audioState() studioAudioState {
	inventory, err := enumerateStudioAudio(t.selectedAudioBackend())
	if err != nil {
		inventory.Message = err.Error()
	}
	t.mu.Lock()
	t.wingbeatInventory = &inventory
	options := t.audioOptions
	if options == (studioAudioOptions{}) {
		options = defaultStudioAudioOptions()
	}
	options = normalizeStudioAudioOptions(options)
	state := studioAudioState{Inventory: inventory, Options: options, Playing: t.playing, SettingsWarning: t.audioSettingsWarning}
	if t.audio != nil {
		state.Runtime = t.audio.Snapshot()
	} else {
		state.Runtime.Backend = inventory.Backend
		state.Runtime.BackendName = inventory.BackendName
		state.Runtime.Host = inventory.Host
		state.Runtime.SampleRate = t.sampleRate
		if !inventory.Supported {
			state.Runtime.OutputName = "System default"
			state.Runtime.OutputChannels = 2
			if state.Runtime.SampleRate == 0 {
				state.Runtime.SampleRate = liveSampleRate
			}
		}
	}
	if state.Runtime.Error == "" {
		state.Runtime.Error = t.errText
	}
	if state.Runtime.Error == "" && inventory.Message != "" && inventory.Supported {
		state.Runtime.Error = inventory.Message
	}
	if state.Runtime.Error == "" && inventory.BackendName == "tymbal" && !studioInventoryHasPlayback(inventory, options.OutputDevice) {
		state.Runtime.Error = studioNoPlaybackDeviceMessage(inventory.Host, options.OutputDevice)
	}
	state.Status = studioAudioStatus(state)
	t.mu.Unlock()
	return state
}

func studioInventoryHasPlayback(inventory studioAudioInventory, selected string) bool {
	for _, device := range inventory.Devices {
		if device.Outputs == 0 {
			continue
		}
		if selected != "" && device.ID == selected {
			return true
		}
		if selected == "" && device.DefaultOutput {
			return true
		}
	}
	return false
}

func studioNoPlaybackDeviceMessage(host, selected string) string {
	if host == "alsa" && selected == "" {
		return "no ALSA playback device found; use --audio oto"
	}
	device := selected
	if device == "" {
		device = "default playback device"
	}
	return fmt.Sprintf("Tymbal %s device %q could not be opened; use --audio oto: no active playback endpoint found", strings.ToUpper(host), device)
}

func studioAudioStatus(state studioAudioState) string {
	if state.Runtime.Error != "" {
		return state.Runtime.Error
	}
	backend := state.Runtime.BackendName
	if backend == "" {
		backend = state.Inventory.BackendName
	}
	if backend == "" {
		backend = "oto"
	}
	status := "Audio: " + backend
	host := state.Runtime.Host
	if host == "" {
		host = state.Inventory.Host
	}
	if backend == "tymbal" && host != "" {
		status += " · " + strings.ToUpper(host)
	}
	rate := state.Runtime.SampleRate
	if rate == 0 {
		selected := state.Options.OutputDevice
		for _, device := range state.Inventory.Devices {
			if device.Outputs == 0 || selected != "" && device.ID != selected || selected == "" && !device.DefaultOutput {
				continue
			}
			rate = device.SampleRate
			break
		}
	}
	if rate > 0 {
		if rate%1000 == 0 {
			status += fmt.Sprintf(" · %d kHz", rate/1000)
		} else {
			status += fmt.Sprintf(" · %.1f kHz", float64(rate)/1000)
		}
	}
	return status
}

func (t *studioTransport) configureAudio(options studioAudioOptions) error {
	return t.configureAudioContext(context.Background(), options)
}

func (t *studioTransport) configureAudioContext(ctx context.Context, options studioAudioOptions) error {
	return t.configureAudioAuthorized(ctx, options, enumerateStudioAudio, requestStudioInputAccess)
}

func (t *studioTransport) configureAudioAuthorized(ctx context.Context, options studioAudioOptions, discover func(string) (studioAudioInventory, error), requestAccess func(context.Context, string) error) error {
	t.audioConfigMu.Lock()
	defer t.audioConfigMu.Unlock()
	options = normalizeStudioAudioOptions(options)
	if err := validateStudioAudioOptions(options); err != nil {
		return err
	}
	inventory, err := discover(t.selectedAudioBackend())
	if err != nil {
		return err
	}
	if err := validateStudioAudioDevices(inventory, options); err != nil {
		return err
	}
	// Do not hold transport or render locks while the user answers macOS.
	// Recheck below: playback may have started while the prompt was open.
	t.mu.Lock()
	err = t.checkAudioConfigurationLocked(options)
	t.mu.Unlock()
	if err != nil {
		return err
	}
	if options.InputEnabled {
		if err := requestAccess(ctx, t.selectedAudioBackend()); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	t.pollMu.Lock()
	defer t.pollMu.Unlock()
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.checkAudioConfigurationLocked(options); err != nil {
		return err
	}
	t.wingbeatInventory = nil // Permission or the chosen input may have changed.
	previousOptions := normalizeStudioAudioOptions(t.audioOptions)
	if options.VocoderEnabled && t.audio != nil && !validMonitorRate(t.audio.Snapshot().SampleRate) {
		return fmt.Errorf("vocoder monitoring needs a sample rate between 16 and 192 kHz")
	}
	if options.AmpEnabled && t.audio != nil {
		if _, err := ampcab.New(t.audio.Snapshot().SampleRate, studioAmpParams(studioMonitorOptions(options))); err != nil {
			return fmt.Errorf("amp monitor: %w", err)
		}
	}
	routeChanged := options.InputEnabled != previousOptions.InputEnabled || options.InputDevice != previousOptions.InputDevice || options.OutputDevice != previousOptions.OutputDevice || options.PeriodFrames != previousOptions.PeriodFrames
	if t.audioSettingsErr != nil {
		return fmt.Errorf("%w: %v", errStudioAudioSettings, t.audioSettingsErr)
	}
	if t.audioSettingsPath != "" {
		if err := saveStudioAudioSettings(t.audioSettingsPath, options); err != nil {
			return fmt.Errorf("%w: %v", errStudioAudioSettings, err)
		}
		t.audioSettingsWarning = ""
	}
	t.audioOptions = options
	if routeChanged {
		t.stopPreviewLocked()
	}
	if t.audio != nil {
		t.audio.SetMonitor(studioMonitorOptions(options))
	}
	if !routeChanged {
		return nil
	}
	if t.audio != nil {
		t.audio.Pause()
		t.lastInput = t.audio.Snapshot()
		if err := t.audio.Close(); err != nil {
			t.audio = nil
			return err
		}
		t.audio = nil
	}
	if t.cancel != nil {
		t.cancel()
		t.cancel = nil
	}
	if t.stream != nil {
		t.stream.Close()
		t.stream = nil
	}
	t.sampleRate = 0
	t.playing = false
	t.pending = false
	t.pendingSong = ""
	t.pendingSongID = 0
	t.scene = ""
	t.activeSlots = nil
	t.stoppedTracks = nil
	t.errText = ""
	return nil
}

// Caller holds t.mu. Use before and after any native permission wait.
func (t *studioTransport) checkAudioConfigurationLocked(options studioAudioOptions) error {
	if t.audioSettingsErr != nil {
		return fmt.Errorf("%w: %v", errStudioAudioSettings, t.audioSettingsErr)
	}
	previous := normalizeStudioAudioOptions(t.audioOptions)
	if t.monitorWrite && (options.AmpEnabled != previous.AmpEnabled || options.AmpDrive != previous.AmpDrive || options.AmpTone != previous.AmpTone || options.AmpOutput != previous.AmpOutput || options.AmpCabinet != previous.AmpCabinet || options.MonitorMode != previous.MonitorMode) {
		return fmt.Errorf("finish or discard the bound automation pass before changing amp settings")
	}
	routeChanged := options.InputEnabled != previous.InputEnabled || options.InputDevice != previous.InputDevice || options.OutputDevice != previous.OutputDevice || options.PeriodFrames != previous.PeriodFrames
	if t.playing && routeChanged {
		return fmt.Errorf("stop playback before changing audio devices")
	}
	if t.audio != nil && t.audio.Armed() && routeChanged {
		return fmt.Errorf("disarm capture before changing audio devices")
	}
	if t.performance.RecordingInput() && (routeChanged || options.RecordingOffsetMS != previous.RecordingOffsetMS) {
		return fmt.Errorf("finish or discard the Wingbeat input recording before changing audio devices or timing")
	}
	if t.audio != nil && t.audio.Armed() && options.RecordingOffsetMS != previous.RecordingOffsetMS {
		return fmt.Errorf("finish the take before changing recording timing correction")
	}
	if t.audio != nil && t.audio.Armed() && t.preparedCapture && options.MonitorMode != previous.MonitorMode {
		return fmt.Errorf("finish the take before changing the prepared input channel")
	}
	if t.audio != nil && t.audio.Armed() && (options.AmpEnabled != previous.AmpEnabled || options.AmpEnabled && options.MonitorMode != previous.MonitorMode) {
		return fmt.Errorf("finish the take before changing the amp input channel")
	}
	return nil
}

type studioAudioMonitor struct {
	Muted                        bool
	Gain                         float32
	Mode                         string
	AmpEnabled                   bool
	AmpDrive, AmpTone, AmpOutput float32
	AmpCabinet                   int
	amp                          *ampcab.Processor
	Vocoder                      vocoder.Settings
	VocoderEnabled               bool
	voice                        *studioMonitorVoice
}

type studioAudioDevice interface {
	Play() error
	Pause()
	StopClosesDevice() bool
	Err() error
	Close() error
	SetMonitor(studioAudioMonitor)
	Snapshot() studioAudioSnapshot
	Armed() bool
	ArmCapture(*capture.Recorder) error
	BeginCapture(capture.CountIn, capture.Calibration) error
	DisarmCapture() error
	SetSource(io.Reader)
}

func normalizeStudioAudioOptions(options studioAudioOptions) studioAudioOptions {
	if options.MonitorMode == "" {
		options.MonitorMode = "stereo"
	}
	if options.PeriodFrames == 0 {
		options.PeriodFrames = liveBlockFrames
	}
	return options
}

func studioMonitorOptions(options studioAudioOptions) studioAudioMonitor {
	return studioAudioMonitor{VocoderEnabled: options.VocoderEnabled, Vocoder: options.Vocoder, Muted: options.MonitorMuted, Gain: options.MonitorGain, Mode: options.MonitorMode,
		AmpEnabled: options.AmpEnabled, AmpDrive: options.AmpDrive, AmpTone: options.AmpTone, AmpOutput: options.AmpOutput, AmpCabinet: options.AmpCabinet}
}

func validateStudioAudioOptions(options studioAudioOptions) error {
	switch options.PeriodFrames {
	case 0, 64, 128, 256, 512, 1024:
	default:
		return fmt.Errorf("audio buffer must be 64, 128, 256, 512, or 1024 frames")
	}
	if math.IsNaN(options.RecordingOffsetMS) || math.IsInf(options.RecordingOffsetMS, 0) || options.RecordingOffsetMS < -500 || options.RecordingOffsetMS > 500 {
		return fmt.Errorf("recording timing correction must be finite and between -500 and +500 ms")
	}
	if math.IsNaN(float64(options.MonitorGain)) || math.IsInf(float64(options.MonitorGain), 0) || options.MonitorGain < 0 || options.MonitorGain > 2 {
		return fmt.Errorf("input monitor gain must be between 0 and 2")
	}
	if (options.VocoderEnabled || options.Vocoder != (vocoder.Settings{})) && !options.Vocoder.Valid() {
		return fmt.Errorf("invalid vocoder settings: check the carrier, mix and envelope")
	}
	if err := studioAmpParams(studioMonitorOptions(options)).Validate(); err != nil {
		return fmt.Errorf("invalid amp settings: %w", err)
	}
	switch options.MonitorMode {
	case "stereo", "mono1", "mono2":
	default:
		return fmt.Errorf("input monitor channel mode must be stereo, mono1, or mono2")
	}
	return nil
}

func validateStudioAudioDevices(inventory studioAudioInventory, options studioAudioOptions) error {
	if !inventory.CaptureSupported && options.InputEnabled {
		return fmt.Errorf("recording input is unavailable with this audio backend")
	}
	if !inventory.Supported {
		if options.InputEnabled || options.InputDevice != "" || options.OutputDevice != "" {
			return fmt.Errorf("this audio backend uses the system default output and does not expose selectable input devices")
		}
		return nil
	}
	if options.OutputDevice != "" {
		if _, ok := findStudioAudioDevice(inventory, options.OutputDevice, false); !ok {
			return fmt.Errorf("selected output device is no longer available")
		}
	}
	if options.InputEnabled && options.InputDevice != "" {
		if _, ok := findStudioAudioDevice(inventory, options.InputDevice, true); !ok {
			return fmt.Errorf("selected input device is no longer available")
		}
	}
	return nil
}

func findStudioAudioDevice(inventory studioAudioInventory, id string, input bool) (studioAudioDeviceInfo, bool) {
	for _, device := range inventory.Devices {
		if device.ID != id {
			continue
		}
		if input && device.Inputs > 0 || !input && device.Outputs > 0 {
			return device, true
		}
		return studioAudioDeviceInfo{}, false
	}
	return studioAudioDeviceInfo{}, false
}

func clampStudioAudioSample(value float32) float32 {
	if math.IsNaN(float64(value)) {
		return 0
	}
	if value > 1 {
		return 1
	}
	if value < -1 {
		return -1
	}
	return value
}

func clearStudioAudioOutput(output [][]float32) {
	for _, channel := range output {
		clear(channel)
	}
}

func renderStudioAudioPeriod(reader io.Reader, pcm []byte, input, output [][]float32, monitor studioAudioMonitor) error {
	clearStudioAudioOutput(output)
	if len(output) == 0 {
		return nil
	}
	need := len(output[0]) * 8
	if need > len(pcm) {
		return io.ErrShortBuffer
	}
	if _, err := io.ReadFull(reader, pcm[:need]); err != nil {
		return err
	}
	mixStudioAudio(pcm[:need], input, output, monitor)
	return nil
}

// mixStudioAudio adds a monitored input to the existing stereo Cicada render.
// All buffers are borrowed, period-sized slices and are reused by the driver.
func mixStudioAudio(pcm []byte, input, output [][]float32, monitor studioAudioMonitor) {
	if len(output) == 0 {
		return
	}
	frames := len(output[0])
	if len(pcm) < frames*8 {
		return
	}
	for frame := 0; frame < frames; frame++ {
		left := math.Float32frombits(uint32(pcm[frame*8]) | uint32(pcm[frame*8+1])<<8 | uint32(pcm[frame*8+2])<<16 | uint32(pcm[frame*8+3])<<24)
		right := math.Float32frombits(uint32(pcm[frame*8+4]) | uint32(pcm[frame*8+5])<<8 | uint32(pcm[frame*8+6])<<16 | uint32(pcm[frame*8+7])<<24)
		if len(output) == 1 {
			output[0][frame] = clampStudioAudioSample((left + right) * 0.5)
		} else {
			output[0][frame] = clampStudioAudioSample(left)
			output[1][frame] = clampStudioAudioSample(right)
		}
	}
	mixStudioMonitor(input, output, monitor)
}

// Software monitoring is a direct, period-sized path. Its gain and clipping
// affect only listening; capture already retained the unmodified input.
func mixStudioMonitor(input, output [][]float32, monitor studioAudioMonitor) {
	if len(output) == 0 || monitor.Muted || monitor.Gain == 0 || len(input) == 0 {
		return
	}
	if monitor.voice != nil && monitor.voice.settings != monitor.Vocoder {
		monitor.voice.dsp.Configure(monitor.Vocoder)
		monitor.voice.settings = monitor.Vocoder
	}
	for frame := range output[0] {
		var inLeft, inRight float32
		switch monitor.Mode {
		case "mono1":
			if len(input[0]) > frame {
				inLeft, inRight = input[0][frame], input[0][frame]
			}
		case "mono2":
			if len(input) > 1 && len(input[1]) > frame {
				inLeft, inRight = input[1][frame], input[1][frame]
			}
		default:
			if len(input[0]) > frame {
				inLeft = input[0][frame]
			}
			if len(input) > 1 && len(input[1]) > frame {
				inRight = input[1][frame]
			} else {
				inRight = inLeft
			}
		}
		if monitor.voice != nil {
			inLeft, inRight = monitor.voice.dsp.TickStereo(inLeft, inRight)
		}
		if monitor.amp != nil {
			inLeft, inRight = monitor.amp.Process(inLeft, inRight)
		}
		if len(output) == 1 {
			output[0][frame] = clampStudioAudioSample(output[0][frame] + float32((inLeft+inRight)*0.5*monitor.Gain))
		} else {
			output[0][frame] = clampStudioAudioSample(output[0][frame] + float32(inLeft*monitor.Gain))
			output[1][frame] = clampStudioAudioSample(output[1][frame] + float32(inRight*monitor.Gain))
		}
	}
}

func measureStudioAudioInput(input [][]float32) (peakL, peakR, rmsL, rmsR float32) {
	if len(input) == 0 {
		return 0, 0, 0, 0
	}
	frames := len(input[0])
	if frames == 0 {
		return 0, 0, 0, 0
	}
	var sumL, sumR float64
	for frame := 0; frame < frames; frame++ {
		left := input[0][frame]
		right := left
		if len(input) > 1 && len(input[1]) > frame {
			right = input[1][frame]
		}
		if abs := float32(math.Abs(float64(left))); abs > peakL {
			peakL = abs
		}
		if abs := float32(math.Abs(float64(right))); abs > peakR {
			peakR = abs
		}
		sumL += float64(float64(left) * float64(left))
		sumR += float64(float64(right) * float64(right))
	}
	rmsL = float32(math.Sqrt(sumL / float64(frames)))
	rmsR = float32(math.Sqrt(sumR / float64(frames)))
	return peakL, peakR, rmsL, rmsR
}
