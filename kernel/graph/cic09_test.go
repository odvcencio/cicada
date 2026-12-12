package graph

import (
	"fmt"
	"math"
	"testing"
)

// cic09Programs builds DDSP(440 Hz via note 69, velocity loudness) alone and
// combined with each 2x-quality trigger (ADSR, SVF) the graph executor has.
func cic09DDSPProgram(kind string) Program {
	var p Program
	p.Nodes[0] = Node{Op: Pitch}
	p.Nodes[1] = Node{Op: Velocity}
	p.Nodes[2] = Node{Op: DDSP, A: 0, B: 1}
	next := uint8(3)
	audio := uint8(2)
	if kind == "svf" || kind == "both" {
		p.Nodes[next] = Node{Op: Constant, Value: 8000}
		p.Nodes[next+1] = Node{Op: Constant, Value: 0.1}
		p.Nodes[next+2] = Node{Op: SVF, A: audio, B: next, C: next + 1}
		audio = next + 2
		next += 3
	}
	if kind == "adsr" || kind == "both" {
		p.Nodes[next] = Node{Op: Gate}
		p.Nodes[next+1] = Node{Op: Constant, Value: 1}
		p.Nodes[next+2] = Node{Op: Constant, Value: 1}
		p.Nodes[next+3] = Node{Op: Constant, Value: 1}
		p.Nodes[next+4] = Node{Op: Constant, Value: 5}
		p.Nodes[next+5] = Node{Op: ADSR, A: next, B: next + 1, C: next + 2, D: next + 3, E: next + 4}
		p.Nodes[next+6] = Node{Op: Multiply, A: audio, B: next + 5}
		audio = next + 6
		next += 7
	}
	p.Len, p.Output = next, audio
	return p
}

func cic09Power(samples []float64, hz float64, rate int) float64 {
	step := 2 * math.Pi * hz / float64(rate)
	c, s := math.Cos(step), math.Sin(step)
	var re, im float64
	for _, x := range samples {
		re, im = re*c-im*s+x, im*c+re*s
	}
	return re*re + im*im
}

// A 440 Hz DDSP carrier must stay at 440 Hz in every graph shape, at every
// supported output rate. Before the CIC-09 fix the quality (2x) graphs
// advanced DDSP twice per output frame, so ADSR/SVF graphs sounded ~880 Hz.
func TestCIC09DDSPFundamentalInQualityGraphs(t *testing.T) {
	for _, rate := range []int{44_100, 48_000, 96_000} {
		for _, kind := range []string{"alone", "adsr", "svf", "both"} {
			t.Run(fmt.Sprintf("%s/%d", kind, rate), func(t *testing.T) {
				v, err := NewVoice(cic09DDSPProgram(kind), rate)
				if err != nil {
					t.Fatal(err)
				}
				v.NoteOn(69, 127, false)
				for range rate / 4 {
					v.Next()
				}
				frames := rate / 10 // Whole 440 Hz cycles at every supported rate.
				samples := make([]float64, frames)
				var energy float64
				for i := range samples {
					x := float64(v.Next())
					samples[i] = x
					energy += x * x
				}
				if rms := math.Sqrt(energy / float64(frames)); rms < 0.01 {
					t.Fatalf("DDSP voice inaudible: rms=%g", rms)
				}
				p440 := cic09Power(samples, 440, rate)
				p880 := cic09Power(samples, 880, rate)
				t.Logf("power440=%g power880=%g ratio=%g", p440, p880, p440/p880)
				if p440 < 4*p880 {
					t.Fatalf("fundamental is not 440 Hz: power440=%g power880=%g", p440, p880)
				}
			})
		}
	}
}

func cic09DelayProgram(ms float32, quality bool) Program {
	var p Program
	p.Nodes[0] = Node{Op: Gate}
	p.Nodes[1] = Node{Op: Constant, Value: ms}
	p.Nodes[2] = Node{Op: Delay, A: 0, B: 1}
	p.Len, p.Output = 3, 2
	if quality {
		p.Nodes[3] = Node{Op: Constant, Value: 1}
		p.Nodes[4] = Node{Op: Constant, Value: 1}
		p.Nodes[5] = Node{Op: Constant, Value: 1}
		p.Nodes[6] = Node{Op: Constant, Value: 5}
		p.Nodes[7] = Node{Op: ADSR, A: 0, B: 3, C: 4, D: 5, E: 6}
		p.Len = 8
	}
	return p
}

// Delay validation is against the processing (ring storage) rate: the output
// rate in legacy graphs and twice it in 2x-quality graphs (ADSR/Pulse/SVF).
func TestCIC09DelayValidationAgainstStorageRate(t *testing.T) {
	cases := []struct {
		rate    int
		quality bool
		ms      float32
		valid   bool
	}{
		{48_000, false, 60, true},
		{48_000, false, 86, false},
		{96_000, false, 42, true},
		{96_000, false, 43, false},
		{44_100, true, 46, true},
		{44_100, true, 47, false},
		{48_000, true, 42, true},
		{48_000, true, 43, false},
		{48_000, true, 60, false},
		{96_000, true, 21, true},
		{96_000, true, 22, false},
	}
	for _, tc := range cases {
		err := ValidateDelayPitch(cic09DelayProgram(tc.ms, tc.quality), tc.rate, 0)
		if tc.valid && err != nil {
			t.Errorf("rate=%d quality=%v ms=%g: rejected %v", tc.rate, tc.quality, tc.ms, err)
		}
		if !tc.valid && err == nil {
			t.Errorf("rate=%d quality=%v ms=%g: accepted, want rejection", tc.rate, tc.quality, tc.ms)
		}
	}
}

// The gate step reaches the output after the programmed delay in output
// frames, in a 2x graph as well: 10 ms more delay is 480 frames later at
// 48 kHz, regardless of the downsampler's fixed latency.
func TestCIC09QualityDelayStepTiming(t *testing.T) {
	onset := func(ms float32) int {
		v, err := NewVoice(cic09DelayProgram(ms, true), 48_000)
		if err != nil {
			t.Fatal(err)
		}
		v.NoteOn(69, 127, false)
		for i := 0; i < 4096; i++ {
			if math.Abs(float64(v.Next())) > 0.25 {
				return i
			}
		}
		t.Fatalf("no step within 4096 frames for %g ms", ms)
		return -1
	}
	got := onset(20) - onset(10)
	if math.Abs(float64(got-480)) > 15 {
		t.Fatalf("10 ms at 48 kHz in a quality graph is %d output frames later, want ~480", got)
	}
}

// A pitch-tuned comb in a 2x graph keeps its 440 Hz period in wall-clock
// time even though its ring advances at twice the output rate.
func TestCIC09QualityCombTuning(t *testing.T) {
	var p Program
	p.Nodes[0] = Node{Op: Constant, Value: 1}
	p.Nodes[1] = Node{Op: Pitch}
	p.Nodes[2] = Node{Op: Period, A: 0, B: 1}
	p.Nodes[3] = Node{Op: Constant, Value: 0.995}
	p.Nodes[4] = Node{Op: Constant, Value: 0.5}
	p.Nodes[5] = Node{Op: Noise}
	p.Nodes[6] = Node{Op: Comb, A: 5, B: 2, C: 3, Value: 4}
	p.Nodes[7] = Node{Op: Gate}
	p.Nodes[8] = Node{Op: Constant, Value: 1}
	p.Nodes[9] = Node{Op: Constant, Value: 1}
	p.Nodes[10] = Node{Op: Constant, Value: 1}
	p.Nodes[11] = Node{Op: Constant, Value: 5}
	p.Nodes[12] = Node{Op: ADSR, A: 7, B: 8, C: 9, D: 10, E: 11}
	p.Len, p.Output = 13, 6
	for _, rate := range []int{44_100, 48_000, 96_000} {
		v, err := NewVoice(p, rate)
		if err != nil {
			t.Fatal(err)
		}
		v.NoteOn(69, 127, false)
		for range rate / 4 {
			v.Next()
		}
		window := make([]float64, rate/2)
		for i := range window {
			window[i] = float64(v.Next()) * (0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(len(window)-1)))
		}
		lo, hi := 440*0.99, 440*1.01
		for range 48 {
			left, right := lo+(hi-lo)/3, hi-(hi-lo)/3
			if cic09Power(window, left, rate) < cic09Power(window, right, rate) {
				lo = left
			} else {
				hi = right
			}
		}
		measured := (lo + hi) / 2
		cents := 1200 * math.Log2(measured/440)
		t.Logf("rate=%d measured=%.3f Hz cents=%+.2f", rate, measured, cents)
		if math.Abs(cents) > 5 {
			t.Fatalf("quality comb tuning off by %g cents at %d Hz", cents, rate)
		}
	}
}

// The processing rate is the output rate except in graphs containing an
// ADSR, Pulse or SVF node, where it doubles. Delay/comb validation and the
// SampleRate node use this processing rate.
func TestCIC09ProcessingRateDefinition(t *testing.T) {
	for _, rate := range []int{44_100, 48_000, 96_000} {
		legacy := cic09DDSPProgram("alone")
		if got := legacy.ProcessingRate(rate); got != rate {
			t.Errorf("legacy rate=%d: processing=%d", rate, got)
		}
		for _, kind := range []string{"adsr", "svf", "both"} {
			p := cic09DDSPProgram(kind)
			if got := p.ProcessingRate(rate); got != 2*rate {
				t.Errorf("%s rate=%d: processing=%d want %d", kind, rate, got, 2*rate)
			}
		}
		qualityDelay := cic09DelayProgram(10, true)
		if got := qualityDelay.ProcessingRate(rate); got != 2*rate {
			t.Errorf("quality delay rate=%d: processing=%d", rate, got)
		}
		legacyDelay := cic09DelayProgram(10, false)
		if got := legacyDelay.ProcessingRate(rate); got != rate {
			t.Errorf("legacy delay rate=%d: processing=%d", rate, got)
		}
	}
}
