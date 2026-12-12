// Package fixture exercises integer controls, smoothing, phase and noise with
// identical call schedules on native Go and the TinyGo kernel toolchain.
//
// Cases 0-2 drive the DDSP synth directly at 44.1, 48 and 96 kHz. Case 3
// renders a complete oversampled (quality) graph — DDSP through SVF and
// ADSR, plus a delay tap summed back in — at 48 kHz, so native/WASM parity
// covers the output-rate DDSP interpolation into the two substeps as well
// as the processing-rate delay ring.
package fixture

import (
	"m31labs.dev/cicada/kernel/graph"
	"m31labs.dev/cicada/kernel/voice/ddsp"
)

const Frames = 4096
const Cases = 4

func Render(index, blockSize int, output []float32) bool {
	if index < 0 || index >= Cases || blockSize < 1 || len(output) != Frames {
		return false
	}
	if index == 3 {
		return renderGraph(blockSize, output)
	}
	s, err := ddsp.New([3]int{44100, 48000, 96000}[index])
	if err != nil {
		return false
	}
	for block := 0; block < Frames; block += blockSize {
		end := block + blockSize
		if end > Frames {
			end = Frames
		}
		for i := block; i < end; i++ {
			f0 := uint32(80000 + (i/127)*41000)
			l := uint16(1000 + (i/83)*600)
			if i%991 < 17 {
				l = 0
			}
			if i == 2048 {
				s.Reset()
			}
			if i%2 == 0 {
				output[i] = float32(s.Next(f0, l)) * (1.0 / 32768)
			} else {
				output[i] = s.NextFloat(float32(f0)/1000+0.0005, float32(l)/32767)
			}
		}
	}
	return true
}

func renderGraph(blockSize int, output []float32) bool {
	var p graph.Program
	p.Nodes[0] = graph.Node{Op: graph.Pitch}
	p.Nodes[1] = graph.Node{Op: graph.Velocity}
	p.Nodes[2] = graph.Node{Op: graph.DDSP, A: 0, B: 1}
	p.Nodes[3] = graph.Node{Op: graph.Constant, Value: 4000}
	p.Nodes[4] = graph.Node{Op: graph.Constant, Value: 0.3}
	p.Nodes[5] = graph.Node{Op: graph.SVF, A: 2, B: 3, C: 4}
	p.Nodes[6] = graph.Node{Op: graph.Gate}
	p.Nodes[7] = graph.Node{Op: graph.Constant, Value: 10}
	p.Nodes[8] = graph.Node{Op: graph.Constant, Value: 100}
	p.Nodes[9] = graph.Node{Op: graph.Constant, Value: 0.8}
	p.Nodes[10] = graph.Node{Op: graph.Constant, Value: 50}
	p.Nodes[11] = graph.Node{Op: graph.ADSR, A: 6, B: 7, C: 8, D: 9, E: 10}
	p.Nodes[12] = graph.Node{Op: graph.Multiply, A: 5, B: 11}
	p.Nodes[13] = graph.Node{Op: graph.Constant, Value: 10}
	p.Nodes[14] = graph.Node{Op: graph.Delay, A: 12, B: 13}
	p.Nodes[15] = graph.Node{Op: graph.Add, A: 12, B: 14}
	p.Len, p.Output = 16, 15
	v, err := graph.NewVoice(p, 48000)
	if err != nil {
		return false
	}
	v.NoteOn(69, 127, false)
	for block := 0; block < Frames; block += blockSize {
		end := block + blockSize
		if end > Frames {
			end = Frames
		}
		for i := block; i < end; i++ {
			if i == 2048 {
				v.NoteOff()
			}
			output[i] = v.Next()
		}
	}
	return true
}
