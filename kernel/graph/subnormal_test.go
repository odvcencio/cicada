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

// Saw * env(gate, 30 s) into a lowpass and into a ladder at 800 Hz, released
// at 0.1 s (after release the envelope time is capped at 30 ms) and run for
// 10 s. Once the envelope is flushed to zero the filter
// state decays on a zero input until rounding stalls it in the subnormal
// range, so the sweep must flush the filter state too: s.filter[0] for
// Lowpass (and Highpass) and s.filter[0..3] for Ladder (and Diode). Every path
// from these states to the output is continuous at zero (linear stages and
// Tanh32), so the float32 output differs from cicada_noflush only below 2^-126
// in magnitude (the flushed states change the decaying tail), never in a 16-
// or 24-bit sample. Delay and comb rings are
// deliberately not flushed (flushing a whole ring every sweep costs too
// much); their recirculating subnormals are not covered by this test.
func TestGraphFilterIsNeverSubnormal(t *testing.T) {
	const rate = 48000
	with := func(nodes ...Node) [MaxNodes]Node {
		var all [MaxNodes]Node
		base := [7]Node{
			{Op: Pitch}, {Op: Saw, A: 0}, {Op: Gate}, {Op: Constant, Value: 30000},
			{Op: Envelope, A: 2, B: 3}, {Op: Multiply, A: 1, B: 4},
			{Op: Constant, Value: 800},
		}
		copy(all[:], base[:])
		copy(all[7:], nodes)
		return all
	}
	cases := []struct {
		name    string
		program Program
		stalls  []string
		pinned  uint64
		noFlush uint64
	}{
		{name: "graph lowpass release", pinned: pinnedGraphLowpassHash, noFlush: pinnedGraphLowpassHashWithoutFlush, stalls: []string{"[4].env", "[7].filter[0]"},
			program: Program{Len: 8, Output: 7, Nodes: with(Node{Op: Lowpass, A: 5, B: 6})}},
		{name: "graph ladder release", pinned: pinnedGraphLadderHash, noFlush: pinnedGraphLadderHashWithoutFlush, stalls: []string{"[4].env", "[8].filter[0]", "[8].filter[1]", "[8].filter[2]", "[8].filter[3]"},
			program: Program{Len: 9, Output: 8, Nodes: with(Node{Op: Constant}, Node{Op: Ladder, A: 5, B: 6, C: 7})}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v, err := NewVoice(c.program, rate)
			if err != nil {
				t.Fatal(err)
			}
			v.NoteOn(60, 100, false)
			swept := false
			subnormaltest.Run(t, subnormaltest.Case{
				Name: c.name, Rate: rate, Seconds: 10, State: &v.states,
				Swept: func() bool { return swept },
				Next: func(frame int) (float32, float32) {
					swept = (frame+1)%subnormal.SweepFrames == 0
					if frame == rate/10 {
						v.NoteOff()
					}
					out := v.Next()
					return out, out
				},
				Stalls:             c.stalls,
				Pinned:             c.pinned,
				PinnedWithoutFlush: c.noFlush,
			})
		})
	}
}

// pinnedGraphEnvelopeHash is the float32 output of
// TestGraphEnvelopeIsNeverSubnormal with flushing; the subnormal tail samples
// are signed zeros. pinnedGraphEnvelopeHashWithoutFlush is its output with
// cicada_noflush, where the envelope stalls at a subnormal residue.
const (
	pinnedGraphEnvelopeHash             = 0x299260044f3a005d
	pinnedGraphEnvelopeHashWithoutFlush = 0xd8fe8977283ac331
)

// pinnedGraphLowpassHash, pinnedGraphLadderHash and their WithoutFlush
// counterparts pin TestGraphFilterIsNeverSubnormal's float32 output in both
// builds; the two differ only below 2^-126 in magnitude, never in a 16- or
// 24-bit sample.
const (
	pinnedGraphLowpassHash             = 0xba5f11752b55db5d
	pinnedGraphLowpassHashWithoutFlush = 0x4ad0d67a379c7059
	pinnedGraphLadderHash              = 0x052af55d69cee919
	pinnedGraphLadderHashWithoutFlush  = 0xe46daf12be80333d
)
