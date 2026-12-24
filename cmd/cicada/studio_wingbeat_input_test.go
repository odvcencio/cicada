package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/host/liveplay"
	"m31labs.dev/cicada/internal/audiobackend"
	"m31labs.dev/cicada/internal/wingbeat"
)

// Use the built-in calibration signal as the program on the left. The
// right channel in the movie contains only the selected microphone.
type wingbeatProbe struct {
	dev            *backendStudioAudio
	stage          *wingbeat.Stage
	runner         *capture.LoopbackRunner
	signal, silent []float32
}

func (p *wingbeatProbe) Read(dst []byte) (int, error) {
	a := p.dev
	n := len(dst) / 8
	if n > len(p.signal) {
		return 0, io.ErrShortBuffer
	}
	clear(p.signal)
	if p.runner != nil {
		p.runner.Capture(a.periodClock, a.periodInput)
		p.runner.Render([][]float32{p.signal[:n]})
	}
	clear(dst)
	for i, v := range p.signal[:n] {
		// Send the probe to both physical speakers. Keep one movie
		// channel free of program audio to isolate the microphone.
		binary.LittleEndian.PutUint32(dst[8*i:], math.Float32bits(v))
		binary.LittleEndian.PutUint32(dst[8*i+4:], math.Float32bits(v))
	}
	for start := 0; start < n; start += 256 {
		end := min(start+256, n)
		a.observeWingbeat(p.stage, liveplay.Performance{Rate: a.actual.SampleRate}, p.signal[start:end], p.silent[start:end])
	}
	return len(dst), nil
}

// Follow QuickTime chunk offsets instead of assuming PCM placement.
func inputMovieChannels(t *testing.T, data []byte, rate int, samples int64) ([]float32, []float32) {
	t.Helper()
	off := bytes.LastIndex(data, []byte("co64"))
	if off < 0 || !bytes.Contains(data, []byte("lpcm")) {
		t.Fatal("missing live sample tables")
	}
	table := data[off+8:]
	count := int(binary.BigEndian.Uint32(table))
	step := int64(rate / wingbeat.FPS)
	if int64(count) != (samples+step-1)/step {
		t.Fatal("misaligned pictures", count, samples)
	}
	var l, r []float32
	for i := 0; i < count; i++ {
		pos := binary.BigEndian.Uint64(table[4+8*i:])
		for range min(step, samples-int64(i)*step) {
			l = append(l, math.Float32frombits(binary.LittleEndian.Uint32(data[pos:])))
			r = append(r, math.Float32frombits(binary.LittleEndian.Uint32(data[pos+4:])))
			pos += 8
		}
	}
	return l, r
}

func TestWingbeatDeviceRates(t *testing.T) {
	devices := []studioAudioDeviceInfo{
		{Inputs: 2, DefaultInput: true, SampleRate: 48000},
		{Outputs: 2, DefaultOutput: true, SampleRate: 44100},
		{ID: "other", Outputs: 2, SampleRate: 48000},
	}
	var d wingbeatInputDevice
	if m := d.fromDevices(devices, studioAudioOptions{}, "windows"); m.Channels != 2 || m.SourceRate != 48000 || m.Rate != 44100 || m.Reason != "" {
		t.Fatal(m)
	}
	if m := d.fromDevices(devices, studioAudioOptions{OutputDevice: "other"}, "windows"); m.Channels != 2 || m.Reason != "" {
		t.Fatal(m)
	}
	if m := d.fromDevices(devices, studioAudioOptions{}, "darwin"); m.Channels != 2 || m.Reason != "" {
		t.Fatal(m)
	}
}

func TestMCPWingbeatInput(t *testing.T) {
	agentProject(t)
	b := openBindingSession(t)
	v := b.visual("", "")
	req := map[string]any{"action": "wingbeat", "mode": "record", "input": "mono2", "input_gain": .5, "source_revision": v.SourceRevision}
	b.refuse(req, "input")
	a := &backendStudioAudio{actual: audiobackend.Format{CaptureChannels: 2, SampleRate: 48000, FramesPerPeriod: 480}, pcm: make([]byte, 480*8), inputName: "Interface"}
	tr := b.s.transport
	tr.mu.Lock()
	tr.audioNull = false
	tr.audioBackend = string(audiobackend.Tymbal)
	tr.audioOptions = defaultStudioAudioOptionsFor(audiobackend.Tymbal)
	tr.audioOptions.InputEnabled = true
	tr.audio = a
	tr.mu.Unlock()
	t.Cleanup(func() { tr.mu.Lock(); tr.audio = nil; tr.mu.Unlock() })
	a.reader = &wingbeatProbe{dev: a, stage: &tr.performance, signal: make([]float32, 480), silent: make([]float32, 480)}
	a.playing.Store(true)
	a.SetMonitor(studioAudioMonitor{Muted: true})
	if got := b.visual("", "").Input; got.Channels != 2 || got.Name != "Interface" {
		t.Fatal(got)
	}
	req["input_gain"] = 3.
	b.refuse(req, "input")
	req["input_gain"] = .5
	b.call("studio_sound", req)
	active := b.visual("", "")
	if in := active.Movie.Input; in == nil || in.Source != "mono2" || in.Gain != .5 {
		t.Fatal(in)
	}
	opts := tr.audioOptions
	opts.InputDevice = "changed"
	if tr.checkAudioConfigurationLocked(opts) == nil {
		t.Fatal("device could change during capture")
	}
	in, out := [][]float32{make([]float32, 480), make([]float32, 480)}, [][]float32{make([]float32, 480), make([]float32, 480)}
	in[0][20], in[1][340] = .75, .5
	for i := 0; i < 4; i++ {
		a.captureInput(capture.Block{SampleRate: 48000, Frames: 480, DeviceEpoch: 1, InputLatencyValid: true, OutputLatencyValid: true, InputLatencyNano: 2000000}, in)
		if err := a.renderPeriod(in, out); err != nil {
			t.Fatal(err)
		}
		if out[0][340] != 0 || out[1][340] != 0 {
			t.Fatal("changed muted monitor")
		}
	}
	b.visual("finish", active.Movie.ID)
	done := b.awaitVisual(10*time.Second, func(v visualStatus) bool { return v.Movie.State == "ready" })
	if d := done.Movie.Input; d == nil || d.Timing != "reported" || d.Advance != 96 || d.Peak != .25 {
		t.Fatal(d)
	}
	data, err := os.ReadFile(done.Artifact.Path)
	if err != nil {
		t.Fatal(err)
	}
	l, r := inputMovieChannels(t, data, 48000, 1920)
	for i := range l {
		var want float32
		if i%480 == 244 {
			want = .25
		}
		if l[i] != want || r[i] != want {
			t.Fatal("wrong channel, gain or timing", i, l[i], r[i])
		}
	}
	req["mode"] = "multitrack"
	b.call("studio_sound", req)
	multi := b.visual("", "").Movie
	if !multi.Multitrack || multi.State != "recording" {
		t.Fatal(multi)
	}
	a.captureInput(capture.Block{SampleRate: 48000, Frames: 480, DeviceEpoch: 1, InputLatencyValid: true, OutputLatencyValid: true}, in)
	if err := a.renderPeriod(in, out); err != nil {
		t.Fatal(err)
	}
	b.call("studio_sound", map[string]any{"action": "wingbeat", "mode": "finish_audio", "take_id": multi.ID})
	b.waitExport()
	audio := b.visual("", "")
	if audio.Movie.State != "ready" || len(audio.Movie.Files) != 2 || audio.Artifact.ID != done.Artifact.ID {
		t.Fatal(audio.Movie)
	}
	data, err = os.ReadFile(audio.Movie.Files[1])
	if err != nil || !strings.HasSuffix(audio.Movie.Files[1], "/input-2.wav") || len(data) != 44+480*4 || math.Float32frombits(binary.LittleEndian.Uint32(data[44+340*4:])) != .5 {
		t.Fatal("lost dry mono 2 or applied movie gain", err)
	}
}

func TestWingbeatDeviceInput(t *testing.T) {
	if os.Getenv("CICADA_WINGBEAT_LOOPBACK") != "1" {
		t.Skip("enable physical input and acoustic calibration with CICADA_WINGBEAT_LOOPBACK=1")
	}
	opt := defaultStudioAudioOptionsFor(audiobackend.Tymbal)
	opt.InputEnabled, opt.MonitorMuted = true, true
	name := string(audiobackend.Tymbal)
	if os.Getenv("CICADA_WINGBEAT_PERMISSION") == "1" {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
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
	cfg := capture.LoopbackConfig{SampleRate: rate, Order: 15, LeadInMS: 650, TailMS: 1000, MaxLagMS: 1000, Amplitude: .075}
	runner, err := capture.NewLoopbackRunner(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p := &wingbeatProbe{runner: runner, stage: &stage}
	dev, err := openStudioRecordingAudio(p, opt, name, rate)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	a := dev.(*backendStudioAudio)
	if a.actual.CaptureChannels < 1 {
		t.Fatal("no native input")
	}
	t.Logf("input %s, output %s (%d Hz), converter source %d Hz", a.actual.CaptureDevice, a.actual.Device, rate, a.actual.CaptureRate)
	n := a.actual.FramesPerPeriod
	p.dev, p.signal, p.silent = a, make([]float32, n), make([]float32, n)
	// Apply a previous measurement only to this test, never to Studio's
	// saved device settings. Verify against another physical round trip.
	offset := os.Getenv("CICADA_WINGBEAT_OFFSET_MS")
	if offset != "" {
		opt.RecordingOffsetMS, err = strconv.ParseFloat(offset, 64)
		if err != nil {
			t.Fatal(err)
		}
	}
	take, err := stage.RecordInput(wingbeat.DefaultMix(), &wingbeat.InputMix{Source: "mono1", Gain: 1, OffsetMS: opt.RecordingOffsetMS})
	if err != nil {
		t.Fatal(err)
	}
	defer take.Close()
	if err = a.Play(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for !runner.Done() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond * 10)
	}
	a.Pause()
	take.Stop()
	if !runner.Done() {
		t.Fatal("device stalled", a.Err())
	}
	left, mic, progress := decodedInputTake(t, take, rate)
	var peak float32
	for _, v := range mic {
		peak = max(peak, v, -v)
	}
	status := take.InputStatus()
	t.Logf("%s %d Hz period %d, captured %d samples / %d pictures, timing %s advance %d, dropouts %d, input peak %.5f", a.actual.Host, rate, n, len(mic), progress.Frames, status.Timing, status.Advance, status.Dropouts, peak)
	probe := capture.GenerateMLS(cfg.Order, cfg.Amplitude)
	start := rate * cfg.LeadInMS / 1000
	for i, x := range probe {
		if math.Abs(float64(left[start+i]-mic[start+i]-x)) > 1e-6 {
			t.Fatal("program moved in movie", i)
		}
	}
	r, err := runner.Result()
	if err != nil {
		for i := 0; i+rate/2 <= len(mic); i += rate / 2 {
			var power float64
			for _, v := range mic[i : i+rate/2] {
				power += float64(v) * float64(v)
			}
			t.Logf("mic %.1f s RMS %.5f", float64(i)/float64(rate), math.Sqrt(power/float64(rate/2)))
		}
		t.Fatalf("program and movie clock verified, acoustic round trip unverified: %v (peak %.1f dBFS, SNR %.1f dB)", err, r.PeakDBFS, r.SNRDB)
	}
	t.Logf("acoustic round trip %.3f ms, SNR %.1f dB", r.TotalMS, r.SNRDB)
	// Include negative residuals by starting 100 ms before the program.
	from := start - rate/10
	aligned, err := capture.AnalyzeLoopback(cfg, probe, mic[from:], nil, 0)
	if err != nil {
		t.Fatal("no reliable return in decoded movie", err)
	}
	residual := aligned.TotalFrames - int64(rate/10)
	t.Logf("decoded movie residual %d frames (%.3f ms)", residual, float64(residual)*1000/float64(rate))
	if offset != "" && math.Abs(float64(residual)) > float64(n) {
		t.Fatalf("calibrated residual exceeds one %d-frame device period", n)
	}
	if residual != r.TotalFrames-int64(status.Advance) {
		t.Fatal("movie shift differs from measured timing")
	}
}

func decodedInputTake(t *testing.T, take *wingbeat.Take, rate int) ([]float32, []float32, wingbeat.Progress) {
	t.Helper()
	out, err := os.CreateTemp(t.TempDir(), "loopback-*.mov")
	if err != nil {
		t.Fatal(err)
	}
	err = take.Movie(t.Context(), out, nil)
	closeErr := out.Close()
	if err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}
	data, err := os.ReadFile(out.Name())
	if err != nil {
		t.Fatal(err)
	}
	progress, _ := take.Progress()
	left, mic := inputMovieChannels(t, data, rate, progress.Samples)
	return left, mic, progress
}

// Replay timing alone, never microphone audio. Both cases exercise the
// two-decimal millisecond correction Studio saves, across block boundaries.
func TestWingbeatRecordingCorrection(t *testing.T) {
	for _, tc := range []struct {
		rate, period, mapped, residual int
		offsetMS                       float64
	}{
		{44100, 441, 2194, 13524, 306.67},
		{48000, 256, 1629, 1766, 36.79},
	} {
		var stage wingbeat.Stage
		take, err := stage.RecordInput(wingbeat.DefaultMix(), &wingbeat.InputMix{Source: "mono1", Gain: 1, OffsetMS: tc.offsetMS})
		if err != nil {
			t.Fatal(err)
		}
		defer take.Close()
		input := capture.Timestamp{Nano: 1e9, Valid: true, Domain: capture.ClockHostMonotonic, Reference: capture.ReferenceFirstFrame}
		output := input
		output.Nano += int64(tc.mapped) * 1e9 / int64(tc.rate)
		output.Reference = capture.ReferenceEstimatedFirstFrame
		clock := capture.Block{SampleRate: tc.rate, Period: tc.period, Frames: tc.period, InputTime: input, OutputTime: output}
		delay := tc.mapped + tc.residual
		const marker = 319
		n := delay + 2*tc.period + marker
		program, mic, silent := make([]float32, n), make([]float32, n), make([]float32, n)
		program[marker], mic[marker+delay] = .5, .25
		program[n-1] = .125
		for pos := 0; pos < n; pos += tc.period {
			end := min(n, pos+tc.period)
			for start := pos; start < end; start += 256 {
				stop := min(end, start+256)
				stage.ObserveInput(liveplay.Performance{Rate: tc.rate}, program[start:stop], silent[start:stop], clock, 1, [][]float32{mic[pos:end]}, start-pos)
			}
		}
		take.Stop()
		l, r, progress := decodedInputTake(t, take, tc.rate)
		if progress.Samples != int64(n) || take.InputStatus().Advance != delay || l[n-1] != .125 || r[n-1] != 0 {
			t.Fatalf("%d Hz: wrong duration, tail or shift: %+v, %+v", tc.rate, progress, take.InputStatus())
		}
		for i := range n - 1 {
			if l[i] != program[i]*1.5 || r[i] != program[i]*.5 {
				t.Fatalf("%d Hz: shifted marker at %d: %v, %v", tc.rate, i, l[i], r[i])
			}
		}
	}
}

func TestWingbeatProfileOnResume(t *testing.T) {
	tx := newStudioTransport("")
	tx.audioOptions.InputEnabled = true
	device := func(id string) *backendStudioAudio {
		a, _ := simulatedCaptureAudio(256, zeroAudioSource{})
		a.actual.Host = "wasapi"
		a.actual.CaptureID, a.actual.DeviceID = id, "speaker"
		a.actual.CaptureRate = 48000
		a.requestedPeriodFrames = 256
		return a
	}
	first := device("mic")
	route := openedRoute(first)
	tx.profiles = []timingProfile{{calibrationRoute: route, Period: 256, OffsetMS: 2}}
	take, err := tx.recordWingbeat(wingbeat.DefaultMix(), &wingbeat.InputMix{Source: "mono1", Gain: 1, OffsetMS: 2}, wingbeatInputDevice{profileRoute: route, OffsetMS: 2}, t.TempDir(), "test", false)
	if err != nil {
		t.Fatal(err)
	}
	defer take.Close()
	observe := tx.observePerformance
	silent := make([]float32, 256)
	for i, dev := range []*backendStudioAudio{first, device("mic")} {
		tx.audio = dev
		if err := tx.playPerformanceAudio(dev); err != nil {
			t.Fatal(err)
		}
		dev.periodInput = [][]float32{make([]float32, 256)}
		dev.periodInput[0][100] = float32(i+1) / 4
		dev.periodClock = capture.Block{SampleRate: 48000, DeviceEpoch: uint64(i + 1)}
		observe(liveplay.Performance{Rate: 48000}, silent, silent)
		tx.pause()
		if tx.performanceInput.Load() != nil {
			t.Fatal("paused input still attached")
		}
	}
	if tx.playPerformanceAudio(device("other")) == nil {
		t.Fatal("new default inherited a different microphone's profile")
	}
	take.Stop()
	l, r, _ := decodedInputTake(t, take, 48000)
	if len(l) != 512 || l[4] != .25 || r[260] != .5 || take.InputStatus().Advance != 96 {
		t.Fatal("resume lost the device or correction", take.InputStatus())
	}
}
