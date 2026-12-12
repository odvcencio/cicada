package graph

import (
	"testing"

	"m31labs.dev/cicada/kernel/dsp/subnormal"
	"m31labs.dev/cicada/kernel/dsp/subnormal/subnormaltest"
)

// A legacy Envelope released at the 30 ms gate coefficient stalls at a
// subnormal number of ulps once its state decays below 2^-126, because
// env*coefficient rounds back to env there. The voice sweeps each Envelope
// node's env every subnormal.SweepFrames processing samples. With the build
// tag cicada_noflush the case must reach the stall, and the float32 output
// differs in the subnormal tail samples, which the flush turns to zero.
func TestGraphEnvelopeIsNeverSubnormal(t *testing.T) {
	const rate = 48000
	program := Program{Len: 6, Output: 5, Nodes: [MaxNodes]Node{
		{Op: Pitch}, {Op: Sine, A: 0}, {Op: Gate}, {Op: Constant, Value: 30000},
		{Op: Envelope, A: 2, B: 3}, {Op: Multiply, A: 1, B: 4},
	}}
	v, err := NewVoice(program, rate)
	if err != nil {
		t.Fatal(err)
	}
	v.NoteOn(60, 100, false)
	swept := false
	subnormaltest.Run(t, subnormaltest.Case{
		Name: "graph envelope release", Rate: rate, Seconds: 2, State: &v.states,
		Swept: func() bool { return swept },
		Next: func(frame int) (float32, float32) {
			swept = (frame+1)%subnormal.SweepFrames == 0
			if frame == rate/10 {
				v.NoteOff()
			}
			out := v.Next()
			return out, out
		},
		Stalls:             []string{"[4].env"},
		Pinned:             pinnedGraphEnvelopeHash,
		PinnedWithoutFlush: pinnedGraphEnvelopeHashWithoutFlush,
	})
}

// pinnedGraphEnvelopeHash is the float32 output of
// TestGraphEnvelopeIsNeverSubnormal with flushing; the subnormal tail samples
// are signed zeros. pinnedGraphEnvelopeHashWithoutFlush is its output with
// cicada_noflush, where the envelope stalls at a subnormal residue.
const (
	pinnedGraphEnvelopeHash             = 0x299260044f3a005d
	pinnedGraphEnvelopeHashWithoutFlush = 0xd8fe8977283ac331
)
