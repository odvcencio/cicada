package main

import (
	"context"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/internal/audiobackend"
)

// Test the output clock separately, even on a Mac awaiting microphone permission.
func TestWingbeatDeviceOutput(t *testing.T) {
	if os.Getenv("CICADA_WINGBEAT_OUTPUT") != "1" {
		t.Skip("set CICADA_WINGBEAT_OUTPUT=1 for a silent output clock test")
	}
	b, err := audiobackend.New(audiobackend.Tymbal)
	if err != nil {
		t.Fatal(err)
	}
	cfg := audiobackend.Config{Channels: 2, FramesPerPeriod: liveBlockFrames}
	cfg.SampleRate, err = b.SampleRate(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var frames atomic.Int64
	var timed atomic.Int64
	cfg.Capture = func(c capture.Block, _ [][]float32) {
		if c.OutputTime.Valid {
			timed.Add(1)
		}
	}
	stream, err := b.Open(cfg, func(_, out [][]float32) error {
		clearStudioAudioOutput(out)
		frames.Add(int64(len(out[0])))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if err := stream.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	start, n := time.Now(), frames.Load()
	time.Sleep(time.Second)
	dur := time.Since(start)
	delta := frames.Load() - n
	stream.Pause()
	f := stream.Format()
	drift := delta - int64(dur.Seconds()*float64(f.SampleRate))
	t.Logf("%s %d Hz period %d, %d frames / %.4f s, deviation %d frames, %d timestamped callbacks", f.Host, f.SampleRate, f.FramesPerPeriod, delta, dur.Seconds(), drift, timed.Load())
	if err := stream.Err(); err != nil {
		t.Fatal(err)
	}
	if tolerance := int64(4 * f.FramesPerPeriod); delta <= 0 || drift < -tolerance || drift > tolerance {
		t.Fatal("output clock did not advance at hardware rate")
	}
}

// Explicit local hardware gate. The existing Studio calibration probe plays
// briefly at -26 dBFS. No microphone recording is written or logged.
func TestWingbeatDeviceClock(t *testing.T) {
	if os.Getenv("CICADA_WINGBEAT_LOOPBACK") != "1" {
		t.Skip("set CICADA_WINGBEAT_LOOPBACK=1 for a physical audio loopback test")
	}
	name := string(audiobackend.Tymbal)
	opt := defaultStudioAudioOptionsFor(audiobackend.Tymbal)
	opt.InputEnabled = true
	opt.MonitorMuted = true
	opt.PeriodFrames = liveBlockFrames
	backend, err := audiobackend.New(audiobackend.Tymbal)
	if err != nil {
		t.Fatal(err)
	}
	access, err := audiobackend.QueryInputAccess(backend)
	t.Logf("%s/%s input access %s", runtime.GOOS, runtime.GOARCH, access)
	if err != nil {
		t.Fatal(err)
	}
	if access == audiobackend.InputAccessPrompt && os.Getenv("CICADA_WINGBEAT_PERMISSION") == "1" {
		ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
		defer cancel()
		if err := audiobackend.RequestInputAccess(ctx, backend); err != nil {
			t.Fatal(err)
		}
	}
	rate, err := studioAudioSampleRate(name, opt)
	if err != nil {
		t.Fatal(err)
	}
	dev, err := openStudioRecordingAudio(nil, opt, name, rate)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	a := dev.(*backendStudioAudio)
	f := a.actual
	t.Logf("%s %d Hz %d frames/period, input channels %d, latency in %v out %v", f.Host, f.SampleRate, f.FramesPerPeriod, f.CaptureChannels, f.CaptureLatency, f.Latency)
	if f.CaptureChannels < 1 {
		t.Fatal("no input endpoint")
	}
	runner, err := capture.NewLoopbackRunner(capture.LoopbackConfig{SampleRate: rate, Order: 14, LeadInMS: 350, TailMS: 450, Amplitude: .05})
	if err != nil {
		t.Fatal(err)
	}
	a.SetLoopbackRunner(runner)
	if err = a.Play(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for !runner.Done() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	a.Pause()
	if !runner.Done() {
		t.Fatal("duplex clock stalled", a.Err())
	}
	t.Logf("duplex callbacks complete, clock available %v", a.CaptureDeviceEpoch() != 0)
	r, err := runner.Result()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("physical round trip %.3f ms (%d frames), reported %d, residual %d, peak %.1f dBFS, SNR %.1f dB", r.TotalMS, r.TotalFrames, r.ReportedRTLFrames, r.RemainingFrames, r.PeakDBFS, r.SNRDB)
	if !r.Calibration.Valid {
		t.Fatal("measurement has no valid timing reference")
	}
}
