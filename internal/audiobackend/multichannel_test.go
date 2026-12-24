//go:build linux || windows || darwin

package audiobackend

import (
	"math"
	"testing"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/tymbal"
)

func TestMultichannelDuplex(t *testing.T) {
	cfg := Config{Channels: 2, SampleRate: 48000, FramesPerPeriod: 128, CaptureChannels: capture.MaxInputChannels}
	for _, count := range []int{1, 2, 3, 8, 16, 64} {
		d := tymbal.Device{ID: "interface", Name: "interface", Inputs: count, Outputs: 2, SampleRates: []int{48000}, Default: tymbal.Input | tymbal.Output}
		host, ctrl := tymbal.NewFakeHost(tymbal.FakeConfig{Manual: true, Devices: []tymbal.Device{d}})
		blocks := 0
		cfg.Capture = func(b capture.Block, in [][]float32) {
			if int(b.Layout) != count || len(in) != count || len(in[count-1]) != 128 {
				t.Errorf("layout %d, channels %d", b.Layout, len(in))
			}
			blocks++
		}
		stream, err := (tymbalBackend{host: host}).Open(cfg, func(in, out [][]float32) error { return nil })
		if err != nil {
			t.Fatal(count, err)
		}
		if err = stream.Start(); err != nil {
			t.Fatal(err)
		}
		if err = ctrl.Advance(3); err != nil {
			t.Fatal(err)
		}
		stream.Pause()
		if err = stream.Close(); err != nil || blocks != 3 || stream.Format().CaptureChannels != count {
			t.Fatal(count, blocks, err)
		}
	}
	cfg.CaptureChannels++
	if audioConfigError(cfg) == nil {
		t.Fatal("accepted unbounded input count")
	}
}

func TestMultichannelRateBridge(t *testing.T) {
	for _, count := range []int{3, 8, 64} {
		b := testBridge(48000, 44100, count)
		in := make([][]float32, count)
		for c := range in {
			in[c] = make([]float32, 480)
			for i := range in[c] {
				in[c][i] = float32(c+1) / 128
			}
		}
		var stamp tymbal.Time
		for range 3 {
			b.capture(stamp, in, nil)
		}
		step := func() {
			b.capture(stamp, in, nil)
			b.read(&stamp)
		}
		if n := testing.AllocsPerRun(24, step); n != 0 {
			t.Fatalf("converter allocates %f", n)
		}
		if stamp.Discontinuity || stamp.Dropouts != 0 {
			t.Fatal(stamp)
		}
		for c, out := range b.samples {
			for i, v := range out {
				if math.Abs(float64(v-in[c][0])) > 1e-6 {
					t.Fatal(count, c, i, v)
				}
			}
		}
	}
}
