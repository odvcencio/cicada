//go:build !tinygo && !js

package wingbeat

import (
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"testing"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/host/liveplay"
)

func TestRoutedSession(t *testing.T) {
	for _, shift := range []int{0, -3, 3} {
		t.Run(fmt.Sprint(shift), func(t *testing.T) {
			dir := t.TempDir()
			var stage Stage
			m := InputMix{Source: "routed", Gain: 1, OffsetMS: float64(shift) / 48, Routes: []InputRoute{
				{Track: "keys", Channel: 8, Right: 3, Gain: .25},
				{Track: "voice", Channel: 6, Gain: .5},
			}}
			take, err := stage.RecordSession(DefaultMix(), &m, dir, "original", true)
			if err != nil {
				t.Fatal(err)
			}
			m.Routes[0].Channel = 1
			in := make([][]float32, 8)
			for ch := range in {
				in[ch] = make([]float32, 480)
				in[ch][261] = float32(ch+1) / 16
			}
			// An unselected, broken channel cannot reach meters or recordings.
			in[0][261] = float32(math.NaN())
			program := make([]float32, 480)
			program[261] = .125
			send := func() {
				for _, start := range []int{0, 240} {
					stage.ObserveInput(liveplay.Performance{Rate: 48000}, program[start:start+240], program[start:start+240], capture.Block{SampleRate: 48000}, 1, in, start)
				}
			}
			if n := testing.AllocsPerRun(55, send); n != 0 {
				t.Fatal("callback allocations", n)
			}
			if s := take.InputStatus(); !slices.Equal(s.TrackPeaks, []float32{.125, .1875}) {
				t.Fatal(s)
			}
			clear(in[7])
			if err = take.Release(true); err != nil {
				t.Fatal(err)
			}
			recovered, info, err := Recover(dir, take.RecordingID())
			if err != nil {
				t.Fatal(err)
			}
			defer recovered.Close()
			if info.Samples != 56*480 || info.Input.Routes[0].Channel != 8 {
				t.Fatal(info)
			}
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			files, err := recovered.WriteTracks(t.Context(), root, nil)
			if err != nil || !slices.Equal(files, []string{"program.wav", "track-01-keys.wav", "track-02-voice.wav"}) {
				t.Fatal(files, err)
			}
			pcm, err := io.ReadAll(recovered.journal.reader())
			if err != nil || len(pcm) != 56*480*8 {
				t.Fatal(len(pcm), err)
			}
			for i, f := range files {
				data, err := root.ReadFile(f)
				stride := []int{2, 2, 1}[i]
				if err != nil || len(data) != 44+56*480*stride*4 {
					t.Fatal(f, len(data), err)
				}
				for k := range 56 * 480 {
					pos := k % 480
					var prog, l, r, v float32
					if pos == 261 {
						prog = .125
					}
					if pos == 261-shift {
						l = .5
						r = .1875
						v = .375
					}
					want := [][]float32{{prog, prog}, {l, r}, {v}}[i]
					for ch, x := range want {
						if sample(data[44:], k*stride+ch) != x {
							t.Fatalf("%s frame %d channel %d", f, k, ch)
						}
					}
					if sample(pcm, k*2) != prog+l*.25+v*.5 || sample(pcm, k*2+1) != prog+r*.25+v*.5 {
						t.Fatal("wrong movie mix", k)
					}
				}
			}
		})
	}
}

func TestRoutedLimits(t *testing.T) {
	var routes []InputRoute
	var in [][]float32
	for i := 1; i <= capture.MaxInputChannels; i++ {
		routes = append(routes, InputRoute{Track: fmt.Sprintf("in%d", i), Channel: i, Gain: 1})
		in = append(in, []float32{float32(i) / 128})
	}
	for _, bad := range []InputRoute{{Track: "../escape", Channel: 1, Gain: 1}, {Track: "a", Channel: 65, Gain: 1}, {Track: "a", Channel: 1, Right: 1, Gain: 1}, {Track: "a", Channel: 1, Gain: 0}} {
		if bad.Validate(64) == nil {
			t.Fatal("accepted", bad)
		}
	}
	if ValidateRoutes(append(routes, InputRoute{Track: "extra", Channel: 1, Gain: 1}), 64) == nil || ValidateRoutes(append(routes[:1:1], routes[0]), 64) == nil {
		t.Fatal("invalid route group")
	}
	var s Stage
	take, err := s.RecordSession(DefaultMix(), &InputMix{Source: "routed", Routes: routes, Gain: 1}, t.TempDir(), "r", true)
	if err != nil {
		t.Fatal(err)
	}
	defer take.Close()
	s.ObserveInput(liveplay.Performance{Rate: 48000}, []float32{0}, []float32{0}, capture.Block{SampleRate: 48000}, 1, in, 0)
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	files, err := take.WriteTracks(t.Context(), root, nil)
	if err != nil || len(files) != 65 {
		t.Fatal(files, err)
	}
	for i, f := range files[1:] {
		raw, err := root.ReadFile(f)
		if err != nil || sample(raw[44:], 0) != in[i][0] {
			t.Fatal(i, err)
		}
	}
}

func TestRoutedPeakHold(t *testing.T) {
	var meter trackMeter
	meter.observe(.875, 256, 48000)
	for range 100 {
		meter.observe(.125, 240, 48000)
	}
	if meter.peak() != .875 || meter.peak() != .875 {
		t.Fatal("transient lost or consumed")
	}
	for range 52 {
		meter.observe(.125, 240, 48000)
	}
	if meter.peak() != .125 {
		t.Fatal("peak never expired")
	}
}

func TestRoutedDirectInput(t *testing.T) {
	var stage Stage
	mix := InputMix{Source: "mono8", Gain: 1}
	take, err := stage.RecordSession(DefaultMix(), &mix, t.TempDir(), "rev", true)
	if err != nil {
		t.Fatal(err)
	}
	defer take.Close()
	input := make([][]float32, 8)
	input[7] = []float32{.25}
	stage.ObserveInput(liveplay.Performance{Rate: 48000}, []float32{0}, []float32{0}, capture.Block{SampleRate: 48000}, 1, input, 0)
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	files, err := take.WriteTracks(t.Context(), root, nil)
	if err != nil || !slices.Equal(files, []string{"program.wav", "input-8.wav"}) {
		t.Fatal(files, err)
	}
	data, err := root.ReadFile(files[1])
	if err != nil || sample(data[44:], 0) != .25 {
		t.Fatal(err)
	}
}
