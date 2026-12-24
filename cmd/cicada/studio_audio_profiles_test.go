package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/internal/audiobackend"
)

// The fake stream, unlike a one-shot native stream, can play again after pause.
func (*calibrateFakeDevice) StopClosesDevice() bool { return false }

func TestMCPAudioProfiles(t *testing.T) {
	agentProject(t)
	b := openBindingSession(t)
	t.Setenv("CICADA_AUDIO_SETTINGS_DIR", t.TempDir())
	path, err := studioAudioSettingsPath(audiobackend.Tymbal)
	if err != nil {
		t.Fatal(err)
	}
	dev := newCalibrateTestDevice(440, false)
	dev.actual.Host = "wasapi"
	dev.actual.CaptureRate = 48000
	dev.actual.CaptureID, dev.actual.DeviceID = "mic1", "out1"
	dev.actual.CaptureDevice, dev.actual.Device = "Interface", "Speakers"
	dev.requestedPeriodFrames = 256
	tx := b.s.transport
	tx.mu.Lock()
	tx.audio, tx.sampleRate, tx.audioNull, tx.audioBackend = dev, 48000, false, "tymbal"
	tx.audioOptions = defaultStudioAudioOptionsFor(audiobackend.Tymbal)
	tx.audioOptions.InputEnabled = true
	tx.audioSettingsPath = path
	tx.mu.Unlock()
	t.Cleanup(func() { tx.mu.Lock(); tx.audio = nil; tx.mu.Unlock(); dev.Close() })
	args := map[string]any{"action": "calibration", "mode": "status"}
	status := b.call("studio_sound", args)["calibration"].(map[string]any)
	route := openedRoute(dev)
	if status["schema"] != "cicada.calibration.v1" || status["route"].(map[string]any)["profile_id"] != route.ID || status["active"] != nil {
		t.Fatal(status)
	}
	args["mode"] = "auto"
	args["profile_id"] = "different"
	b.refuse(args, "profile")
	args["profile_id"] = route.ID
	res := b.call("studio_sound", args)
	if res["passes"] != float64(3) || res["applied"] != true || res["recording_offset_ms"] != float64(5) {
		t.Fatal(res)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	other := newStudioTransport("another.cicada")
	if err := other.initializeAudio(audiobackend.Tymbal); err != nil {
		t.Fatal(err)
	}
	if len(other.profiles) != 1 || other.audioOptions.RecordingOffsetMS != 0 || other.audio != nil {
		t.Fatal("profile leaked to global timing or opened audio")
	}
	other.audio, other.sampleRate = dev, 48000
	c, err := other.recordingCalibration()
	if err != nil || !c.Valid || c.RemainingFrames != 240 {
		t.Fatal(c, err)
	}
	if got := b.visual("", "").Input.OffsetMS; got != 5 {
		t.Fatal("Wingbeat did not use profile", got)
	}
	dev.stream.lag = 680
	args["mode"] = "check"
	res = b.call("studio_sound", args)
	check := res["calibration"].(map[string]any)["check"].(map[string]any)
	if check["drift"] != true || res["applied"] != false || res["recording_offset_ms"] != float64(5) {
		t.Fatal(res)
	}
	dev.stream.silent = true
	args["mode"] = "auto"
	b.refuse(args, "measurement")
	after, err := os.ReadFile(path)
	if err != nil || string(before) != string(after) {
		t.Fatal("recheck or failed calibration overwrote settings")
	}
	args["mode"] = "forget"
	if got := b.call("studio_sound", args)["forgotten"]; got != route.ID {
		t.Fatal(got)
	}
	if err := other.initializeAudio(audiobackend.Tymbal); err != nil || len(other.profiles) != 0 {
		t.Fatal("forgotten profile remained", err)
	}
}

func TestTimingProfileIdentity(t *testing.T) {
	inv := studioAudioInventory{Host: "wasapi", Devices: []studioAudioDeviceInfo{
		{ID: "a", Name: "Mic", Inputs: 1, DefaultInput: true, SampleRate: 48000},
		{ID: "b", Name: "Mic", Inputs: 1, SampleRate: 48000},
		{ID: "c", Name: "Output", Outputs: 2, SampleRate: 44100, DefaultOutput: true},
	}}
	var options studioAudioOptions
	original := inventoryRoute(inv, options)
	if original.ID == "" {
		t.Fatal(original)
	}
	profiles := []timingProfile{{calibrationRoute: original, Period: 441, OffsetMS: 15}}
	inv.Devices[0].Name = "Renamed"
	if inventoryRoute(inv, options).ID != original.ID {
		t.Fatal("renamed device lost profile")
	}
	options.InputDevice = "b"
	if profileOffset(0, profiles, inventoryRoute(inv, options), 441) != 0 {
		t.Fatal("different device with same name")
	}
	options.InputDevice = ""
	options.PeriodFrames = 128
	if inventoryRoute(inv, options).ID == original.ID {
		t.Fatal("buffer change reused profile")
	}
	options.PeriodFrames = 0
	inv.Devices[2].SampleRate = 48000
	if inventoryRoute(inv, options).ID == original.ID {
		t.Fatal("rate change reused profile")
	}
	inv.Devices[2].SampleRate = 44100
	inv.Devices[0].DefaultInput, inv.Devices[1].DefaultInput = false, true
	if inventoryRoute(inv, options).ID == original.ID {
		t.Fatal("changed default reused profile")
	}
	if profileOffset(0, profiles, original, 480) != 0 || profileOffset(-1, profiles, original, 441) != -1 {
		t.Fatal("period or manual override ignored")
	}
}

func TestTimingProfileRejectsUnstable(t *testing.T) {
	good := capture.LoopbackResult{SNRDB: 30, PeakDBFS: -12, Calibration: capture.Calibration{Valid: true}, RemainingMS: 1}
	bad := good
	bad.RemainingMS = 4
	if validateProbes([]capture.LoopbackResult{good, good, bad}) == nil {
		t.Fatal("unstable result")
	}
	bad = good
	bad.AcousticWarning = true
	if validateProbes([]capture.LoopbackResult{bad}) == nil {
		t.Fatal("ambiguous peak")
	}
	tx := newStudioTransport("")
	p := timingProfile{calibrationRoute: calibrationRoute{ID: "123456789012345678901234", Rate: 48000, InputRate: 48000, Buffer: 256}, Period: 256, Measured: time.Now(), SNR: 40}
	block := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(block, nil, 0600); err != nil {
		t.Fatal(err)
	}
	tx.audioSettingsPath = filepath.Join(block, "settings")
	if tx.replaceProfileLocked(p.ID, &p) == nil || len(tx.profiles) != 0 {
		t.Fatal("profile published after failed write")
	}
}
