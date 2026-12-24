package main

import (
	"context"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"m31labs.dev/cicada/internal/audiobackend"
	"m31labs.dev/cicada/internal/wingbeat"
)

// This opt-in hardware check uses a silent program with monitoring muted.
// Private temporary files live only for the duration of the test.
func TestWingbeatRecoveryDevice(t *testing.T) {
	if os.Getenv("CICADA_WINGBEAT_RECOVERY_DEVICE") != "1" {
		t.Skip("set CICADA_WINGBEAT_RECOVERY_DEVICE=1 to check native input recovery")
	}
	opt := defaultStudioAudioOptionsFor(audiobackend.Tymbal)
	opt.InputEnabled, opt.MonitorMuted = true, true
	name := string(audiobackend.Tymbal)
	if os.Getenv("CICADA_WINGBEAT_PERMISSION") == "1" {
		ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
		defer cancel()
		if err := requestStudioInputAccess(ctx, name); err != nil {
			t.Fatal(err)
		}
	}
	rate, err := studioAudioSampleRate(name, opt)
	if err != nil {
		t.Fatal(err)
	}
	var stage wingbeat.Stage
	p := &wingbeatProbe{stage: &stage}
	dev, err := openStudioRecordingAudio(p, opt, name, rate)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	a := dev.(*backendStudioAudio)
	n := a.actual.FramesPerPeriod
	p.dev, p.signal, p.silent = a, make([]float32, n), make([]float32, n)
	if a.actual.CaptureChannels < 1 {
		t.Fatal("no native input")
	}
	source := "mono1"
	if a.actual.CaptureChannels >= 2 {
		source = "stereo"
	}
	dir := t.TempDir()
	take, err := stage.RecordSession(wingbeat.DefaultMix(), &wingbeat.InputMix{Source: source, Gain: 1}, dir, "hardware", true)
	if err != nil {
		t.Fatal(err)
	}
	if err = dev.Play(); err != nil {
		take.Close()
		t.Fatal(err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for take.SavedSamples() < int64(rate) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	dev.Pause()
	if err = take.Release(true); err != nil {
		t.Fatal(err)
	}
	status := take.InputStatus()
	t.Logf("%s %s at %d Hz, output %s at %d Hz, %s, dropouts %d", a.actual.Host, a.actual.CaptureDevice, a.actual.CaptureRate, a.actual.Device, rate, source, status.Dropouts)
	path := filepath.Join(dir, take.RecordingID()+".wbr")
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Tear the last packet after closing the real device so the test can
	// safely clean up even when recovery fails.
	if err = os.Truncate(path, st.Size()-3); err != nil {
		t.Fatal(err)
	}
	restored, info, err := wingbeat.Recover(dir, take.RecordingID())
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if !info.Torn || info.Rate != int64(rate) || info.Samples < int64(rate) || info.Samples >= take.SavedSamples() {
		t.Fatal(info, take.SavedSamples())
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	files, err := restored.WriteTracks(t.Context(), root, nil)
	if err != nil || len(files) != 1+min(2, a.actual.CaptureChannels) {
		t.Fatal(files, err)
	}
	left, right, prog := decodedInputTake(t, restored, rate)
	var peak float32
	for i, file := range files {
		data, err := root.ReadFile(file)
		channels := 1
		if i == 0 {
			channels = 2
		}
		if err != nil || int64(len(data)) != 44+info.Samples*int64(channels)*4 {
			t.Fatal(file, len(data), err)
		}
		for j := range left {
			frame := data[44+4*j*channels:]
			x := math.Float32frombits(binary.LittleEndian.Uint32(frame))
			if i == 0 {
				if x != 0 || binary.LittleEndian.Uint32(frame[4:]) != 0 {
					t.Fatal("monitor leaked into program", j)
				}
				continue
			}
			if i == 1 && left[j] != x || i == 2 && right[j] != x || source == "mono1" && right[j] != x {
				t.Fatal("input differs between WAV and movie", i, j)
			}
			peak = max(peak, x, -x)
		}
	}
	t.Logf("recovered %d frames, %d pictures, %d aligned tracks, peak %.6f", info.Samples, prog.Frames, len(files), peak)
	if peak == 0 {
		t.Error("input remained silent")
	}
}
