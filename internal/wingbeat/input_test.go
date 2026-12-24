//go:build !tinygo && !js

package wingbeat

import (
	"encoding/binary"
	"io"
	"math"
	"testing"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/host/liveplay"
)

func TestInputAlignment(t *testing.T) {
	// At 48 kHz these timestamps advance the dry signal by three samples.
	stamp := capture.Timestamp{Valid: true, Domain: capture.ClockHostMonotonic, Reference: capture.ReferenceFirstFrame, Nano: 1000}
	c := capture.Block{DeviceEpoch: 1, SampleRate: Rate, InputTime: stamp, OutputTime: stamp}
	c.OutputTime.Nano += 62500
	for _, tc := range []struct {
		src         string
		offset      float64
		advance     int
		left, right float32
	}{
		{"mono1", 0, 3, .25, .25}, {"mono2", 0, 3, -.125, -.125}, {"stereo", 0, 3, .25, -.125},
		{"mono1", -0.125, -3, .25, .25}, {"mono2", -.0625, 0, -.125, -.125},
	} {
		var stage Stage
		take, err := stage.RecordInput(DefaultMix(), &InputMix{Source: tc.src, Gain: .5, OffsetMS: tc.offset})
		if err != nil {
			t.Fatal(err)
		}
		defer take.Close()
		in := [][]float32{{0, 0, 0, 0, .5, 0, 0, 0}, {0, 0, 0, 0, -.25, 0, 0, 0}}
		dry := []float32{.0625, .0625, .0625, .0625, .0625, .0625, .0625, .0625}
		for j := 0; j < 2; j++ {
			stage.ObserveInput(liveplay.Performance{Rate: Rate}, dry[:4], dry[:4], c, uint64(j+1), in, 0)
			stage.ObserveInput(liveplay.Performance{Rate: Rate}, dry[4:], dry[4:], c, uint64(j+1), in, 4)
		}
		take.Stop()
		<-take.Done()
		if take.err != nil {
			t.Fatal(take.err)
		}
		if s := take.InputStatus(); s.Timing != "timestamps" || s.Advance != tc.advance {
			t.Fatal(s)
		}
		pcm, err := io.ReadAll(io.NewSectionReader(take.audio, 0, 512))
		if err != nil || len(pcm) != 16*8 {
			t.Fatal(err, len(pcm))
		}
		for i := 0; i < 16; i++ {
			l, r := dry[0], dry[0]
			if i%8 == 4-tc.advance {
				l += tc.left
				r += tc.right
			}
			if math.Float32frombits(binary.LittleEndian.Uint32(pcm[i*8:])) != l || math.Float32frombits(binary.LittleEndian.Uint32(pcm[i*8+4:])) != r {
				t.Fatal(tc, i)
			}
		}
	}
}

func TestInputNeverImplicit(t *testing.T) {
	var s Stage
	dry := []float32{0, 0, 0}
	mic := [][]float32{{.25, .125, .0625}}
	for _, src := range []string{"", "mono1", "mono2", "stereo"} {
		var mix *InputMix
		if src != "" {
			mix = &InputMix{Source: src, Gain: 1}
		}
		take, err := s.RecordInput(DefaultMix(), mix)
		if err != nil {
			t.Fatal(err)
		}
		send := func() {
			s.ObserveInput(liveplay.Performance{Rate: Rate}, dry, dry, capture.Block{SampleRate: Rate}, 1, mic, 0)
		}
		if src == "mono1" {
			if n := testing.AllocsPerRun(50, send); n != 0 {
				t.Fatal("audio allocations", n)
			}
		}
		send()
		take.Stop()
		<-take.Done()
		take.Close()
		switch src {
		case "":
			if s.Latest().Level != 0 || take.InputStatus() != nil || take.err != nil {
				t.Fatal("microphone was included by default")
			}
		case "mono1":
			if take.err != nil || take.InputStatus().Timing != "period" || s.Latest().Level != .5 {
				t.Fatal(take.InputStatus(), take.err)
			}
		default:
			if take.err == nil {
				t.Fatal("missing channel was accepted", src)
			}
		}
	}
}
