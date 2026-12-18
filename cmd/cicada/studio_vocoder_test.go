package main

import (
	"math"
	"testing"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/kernel/fx/vocoder"
)

func TestVocoderMonitorKeepsCapturedInputDry(t *testing.T) {
	a, _ := simulatedCaptureAudio(256, zeroAudioSource{})
	a.actual.SampleRate = 48000
	input := [][]float32{make([]float32, 256), make([]float32, 256)}
	out := [][]float32{make([]float32, 256), make([]float32, 256)}
	for i := range input[0] {
		input[0][i] = float32(.23 * math.Sin(float64(i)*math.Pi/32))
		input[1][i] = -.12
	}
	changed, frames := false, 0
	rec, err := capture.NewRecorder(32, 256, 2, func(_ capture.RecordedBlock, b [][]float32) error {
		for j := range b[0] {
			changed = changed || b[0][j] != input[0][frames%256] || b[1][j] != input[1][frames%256]
			frames++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()
	m := studioAudioMonitor{Gain: 1, Mode: "mono1", VocoderEnabled: true, Vocoder: vocoder.Default()}
	a.SetMonitor(m)
	if err = a.ArmCapture(rec); err != nil {
		t.Fatal(err)
	}
	if err = rec.Begin(capture.CountIn{}, capture.Calibration{}); err != nil {
		t.Fatal(err)
	}
	a.playing.Store(true)
	var level, diff float64
	for i := 0; i < 12; i++ {
		simulatedCapturePeriod(t, a, uint64(i*256), input, out)
		for j, s := range out[0] {
			if s != out[1][j] {
				t.Fatal("mono monitor did not reach both ears")
			}
			level += math.Abs(float64(s))
			diff += math.Abs(float64(s - input[0][j]))
		}
	}
	if err = a.DisarmCapture(); err != nil {
		t.Fatal(err)
	}
	if changed || frames != 12*256 || input[1][0] != -.12 {
		t.Fatalf("dry capture changed: %t, %d frames", changed, frames)
	}
	if level < 1 || diff < 1 {
		t.Fatalf("monitor silent or unchanged: level=%v diff=%v", level, diff)
	}
	active := a.monitorState.Load()
	if n := testing.AllocsPerRun(50, func() { mixStudioMonitor(input, out, *active) }); n != 0 {
		t.Fatalf("monitor allocated %g times", n)
	}
	m.Vocoder.Root++
	a.SetMonitor(m)
	if a.monitorState.Load().voice != active.voice {
		t.Fatal("retune discarded oscillator state")
	}
	m.Muted = true
	a.SetMonitor(m)
	if a.monitorState.Load().voice != nil {
		t.Fatal("muting retained voice")
	}
	m.Muted = false
	m.Vocoder.Mix = 0
	a.SetMonitor(m)
	if a.monitorState.Load().voice != nil {
		t.Fatal("dry setting should bypass mono fold and DSP")
	}
}

func TestVocoderMonitorSettings(t *testing.T) {
	p := t.TempDir() + "/audio.json"
	o := defaultStudioAudioOptions()
	o.VocoderEnabled = true
	o.MonitorMuted = false
	o.Vocoder = vocoder.Default()
	if err := saveStudioAudioSettings(p, o); err != nil {
		t.Fatal(err)
	}
	got, err := loadStudioAudioSettings(p, studioAudioOptions{})
	if err != nil || got.Vocoder != o.Vocoder || !got.VocoderEnabled || !got.MonitorMuted {
		t.Fatalf("restore %+v: %v", got, err)
	}
	o.Vocoder.Release = -1
	if validateStudioAudioOptions(o) == nil {
		t.Fatal("accepted invalid release")
	}
}
