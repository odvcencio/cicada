package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"m31labs.dev/cicada/host/capture"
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
	mix := &wingbeat.InputMix{Source: source, Gain: 1}
	routed := os.Getenv("CICADA_TEST_ROUTING") == "1"
	if routed {
		d := wingbeatInputDevice{Channels: a.actual.CaptureChannels}
		if inv, e := enumerateStudioAudio(name); e == nil {
			for _, dev := range inv.Devices {
				if dev.Inputs > 0 {
					t.Logf("available input %s, %d channels", dev.Name, dev.Inputs)
				}
			}
		}
		r := studioRouting{path: filepath.Join(dir, "routes.json")}
		for i := d.Channels; i >= 0; i-- {
			if i == 0 && d.Channels == capture.MaxInputChannels {
				break
			}
			track := fmt.Sprintf("mic%d", i)
			gain := 1 / float64(d.Channels)
			if err = r.edit(soundRequest{Mode: "route", Track: track, Input: strconv.Itoa(max(i, 1)), InputGain: &gain}, d); err != nil {
				t.Fatal(err)
			}
			// Leave the extra copy disarmed. It must never become a WAV.
			if i > 0 {
				if err = r.edit(soundRequest{Mode: "arm", Track: track}, d); err != nil {
					t.Fatal(err)
				}
			}
		}
		mix, err = r.mix(d)
		if err != nil {
			t.Fatal(err)
		}
		source = fmt.Sprintf("%d armed, %d disarmed", len(mix.Routes), len(r.Tracks)-len(mix.Routes))
	}
	take, err := stage.RecordSession(wingbeat.DefaultMix(), mix, dir, "hardware", true)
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
	expected := 1 + min(2, a.actual.CaptureChannels)
	if routed {
		expected = 1 + a.actual.CaptureChannels
	}
	if err != nil || len(files) != expected {
		t.Fatal(files, err)
	}
	left, right, prog := decodedInputTake(t, restored, rate)
	var peak float32
	sum := make([]float32, len(left))
	for i, file := range files {
		if routed && i > 0 && !strings.HasSuffix(file, fmt.Sprintf("-mic%d.wav", expected-i)) {
			t.Fatal(file)
		}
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
			if routed {
				sum[j] += x * mix.Routes[i-1].Gain
			} else if i == 1 && left[j] != x || i == 2 && right[j] != x || source == "mono1" && right[j] != x {
				t.Fatal("input differs between WAV and movie", i, j)
			}
			peak = max(peak, x, -x)
		}
	}
	if routed {
		for j := range sum {
			if left[j] != sum[j] || right[j] != sum[j] {
				t.Fatal("recovered mix mismatch", j)
			}
		}
	}
	t.Logf("recovered %d frames, %d pictures, %d aligned tracks, peak %.6f", info.Samples, prog.Frames, len(files), peak)
	if routed && os.Getenv("CICADA_TEST_LANES") == "1" {
		// Use the recovered mic audio and the real agent bridge in a fresh
		// temporary score. Never audition, export or log the private PCM.
		agentProject(t)
		b := openBindingSession(t)
		id := b.publishLanes(restored, .5)
		g := b.lanes().Groups[0]
		if g.Parts < 2 || g.Frames != info.Samples || len(g.PartFrames) < 2 || g.PartFrames[0] != int64(rate)/2 {
			t.Fatal("missing split recording", g)
		}
		edit := b.laneEdit("place", id)
		edit["from"], edit["to"] = 120, 1680
		b.call("studio_sound", edit)
		edit = b.laneEdit("comp", id)
		edit["from"], edit["to"], edit["value"] = 720, 1200, -6
		b.call("studio_sound", edit)
		src, err := os.ReadFile(b.s.path)
		if err != nil {
			t.Fatal(err)
		}
		comps, err := vocalComps(src)
		if err != nil || len(comps) != len(mix.Routes) {
			t.Fatal("wrong lane count", len(comps), err)
		}
		project, err := compileStudioSource(b.s.path, src)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range comps {
			if len(c.Segments) != 3 || c.Segments[0].Start != 120 || c.Segments[1].Start != 720 || c.Segments[1].End != 1200 || c.Segments[2].End != 1680 {
				t.Fatal("incorrect punch boundaries", c)
			}
			take, err := b.s.takes.Get(c.Segments[0].Take)
			if err != nil || take.Timeline.Wingbeat != id || int64(take.Frames) != info.Samples {
				t.Fatal("take selection lost its clock", err)
			}
			matches := 0
			for i, route := range mix.Routes {
				if route.Track != c.Track {
					continue
				}
				original, err := root.ReadFile(files[i+1])
				if err != nil {
					t.Fatal(err)
				}
				retained, err := os.ReadFile(filepath.Join(takeRoot(b.s.path), take.Asset.Path))
				if err != nil || !bytes.Equal(original, retained) {
					t.Fatal("joined capture differs from unsplit WAV", err)
				}
				matches++
			}
			if matches != 1 {
				t.Fatal("lost microphone route", c.Track)
			}
			if len(project.Assets) != len(comps) {
				t.Fatal("missing arrangement prints")
			}
		}
		t.Logf("joined %d parts on %d recovered microphone lanes, matched unsplit WAVs byte for byte and verified a punch at 120–1680 ticks with a -6 dB comp across the split at 720–1200", g.Parts, len(comps))
	}
	if peak == 0 {
		t.Error("input remained silent")
	}
}
