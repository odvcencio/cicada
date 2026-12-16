package graph

import "testing"

// SetConstant changes what a Constant node feeds the graph, on every voice of
// a pool, and leaves other nodes alone.
func TestSetConstantMovesAConstantNodeOnly(t *testing.T) {
	program := Program{Len: 2, Output: 1, Nodes: [MaxNodes]Node{{Op: Constant, Value: 0.25}, {Op: Multiply, A: 0, B: 0}}}
	v, err := NewVoice(program, 48000)
	if err != nil {
		t.Fatal(err)
	}
	if got := v.Next(); got != 0.0625 {
		t.Fatalf("before: %g, want 0.0625", got)
	}
	v.SetConstant(0, 0.5)
	v.SetConstant(1, 9) // a Multiply node: ignored
	if got := v.Next(); got != 0.25 {
		t.Fatalf("after: %g, want 0.25", got)
	}
	pool, err := NewPool(program, 48000)
	if err != nil {
		t.Fatal(err)
	}
	pool.SetConstant(0, 0.5)
	for i := range pool.slots {
		if pool.slots[i].voice.program.Nodes[0].Value != 0.5 {
			t.Fatalf("pool voice %d kept the old constant", i)
		}
	}
}

func TestConstantAndSampleRateSurviveResetAndCopy(t *testing.T) {
	program := Program{Len: 3, Output: 2, Nodes: [MaxNodes]Node{{Op: SampleRate}, {Op: Constant, Value: .5}, {Op: Multiply, A: 0, B: 1}}}
	newVoice := func() *Voice {
		v, err := NewVoice(program, 48000)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	v, copy := newVoice(), newVoice()
	v.SetConstant(1, .25)
	copy.CopyStateFrom(v)
	v.SetConstant(1, .125)
	for i := 0; i < 2; i++ {
		if got, want := v.Next(), float32(6000); got != want {
			t.Fatalf("original: got %v, want %v", got, want)
		}
		if got, want := copy.Next(), float32(12000); got != want {
			t.Fatalf("copy: got %v, want %v", got, want)
		}
		v.Reset()
		copy.Reset()
	}
}

func TestConstantOnlyProgram(t *testing.T) {
	v, err := NewVoice(Program{Len: 1, Nodes: [MaxNodes]Node{{Op: Constant, Value: 0.75}}}, 48000)
	if err != nil {
		t.Fatal(err)
	}
	if got := v.Next(); got != .75 {
		t.Fatalf("constant output: %v", got)
	}
	v.SetConstant(0, .125)
	if got := v.Next(); got != .125 {
		t.Fatalf("automated output: %v", got)
	}
}
