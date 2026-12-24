package main

import (
	"context"
	"os"
	"testing"
	"time"

	"m31labs.dev/cicada/internal/audiobackend"
)

// Opt in on the target machine. The monitor stays muted. Only timing
// statistics leave this process. No preferences or audio files are written.
func TestCalibrationDevice(t *testing.T) {
	if os.Getenv("CICADA_CALIBRATION_DEVICE") != "1" {
		t.Skip("set CICADA_CALIBRATION_DEVICE=1 for a real duplex clock check")
	}
	name := string(audiobackend.Tymbal)
	opt := defaultStudioAudioOptionsFor(audiobackend.Tymbal)
	opt.InputEnabled, opt.MonitorMuted = true, true
	if os.Getenv("CICADA_CALIBRATION_PERMISSION") == "1" {
		ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
		defer cancel()
		if err := requestStudioInputAccess(ctx, name); err != nil {
			t.Fatal(err)
		}
	}
	inv, err := enumerateStudioAudio(name)
	if err != nil {
		t.Fatal(err)
	}
	route := inventoryRoute(inv, opt)
	rate, err := studioAudioSampleRate(name, opt)
	if err != nil {
		t.Fatal(err)
	}
	dev, err := openStudioRecordingAudio(zeroAudioSource{}, opt, name, rate)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	actual := openedRoute(dev)
	if route.ID == "" || actual.ID != route.ID {
		t.Fatalf("route mismatch %+v %+v", route, actual)
	}
	if err = dev.Play(); err != nil {
		t.Fatal(err)
	}
	defer dev.Pause()
	t.Logf("%s %s %d Hz -> %s %d Hz, buffer %d, granted %d", route.Host, route.Input, route.InputRate, route.Output, route.Rate, route.Buffer, dev.Snapshot().PeriodFrames)
	observe := os.Getenv("CICADA_CALIBRATION_LONG") == "1"
	deadline := time.Now().Add(15 * time.Second)
	if observe {
		deadline = time.Now().Add(32 * time.Second)
	}
	next := time.Now().Add(11 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(250 * time.Millisecond)
		if err := dev.Err(); err != nil {
			t.Fatal(err)
		}
		d := dev.Snapshot().ClockDrift
		if observe && time.Now().After(next) {
			t.Logf("clock window %+v", d)
			next = next.Add(4 * time.Second)
		}
		if !observe && (d.State == "stable" || d.State == "drift") {
			break
		}
	}
	snap := dev.Snapshot()
	t.Logf("drift %+v, callbacks %d, dropouts %d", snap.ClockDrift, snap.Callbacks, snap.Dropouts)
	if snap.ClockDrift.WindowMS == 0 || snap.Callbacks == 0 {
		t.Error("no continuous timestamp window")
	}
	if os.Getenv("CICADA_CALIBRATION_PROBE") != "1" {
		return
	}
	results, err := measureTiming(t.Context(), dev, profileProbe(rate), 3)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range results {
		t.Logf("return %.3f ms, residual %.3f ms, SNR %.1f dB, echo warning %t", r.TotalMS, r.RemainingMS, r.SNRDB, r.AcousticWarning)
	}
	if err := validateProbes(results); err != nil {
		t.Fatal(err)
	}
}
