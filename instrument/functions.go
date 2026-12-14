package instrument

import (
	"fmt"

	"m31labs.dev/cicada/notation"
)

// SharedFunctionInfo describes a reusable graph function. Shared functions
// are not kernel operations: the compiler expands them into existing core
// graph primitives (see expandSharedFunction), so they add no WebAssembly
// bytes and no new op to kernel/graph. Each expansion is plain nodes, so it
// counts against the same 128-node and 32-stateful-node caps as hand-written
// primitive calls.
type SharedFunctionInfo struct {
	Name      string   `json:"name"`
	Signature string   `json:"signature"`
	Args      []Type   `json:"args"`
	Result    Type     `json:"result"`
	Ops       []string `json:"ops"`
	Meaning   string   `json:"meaning"`
}

var sharedFunctions = []SharedFunctionInfo{
	{
		Name:      "formant",
		Signature: "formant(audio, hz, unit) -> audio",
		Args:      []Type{Audio, Hz, Unit},
		Result:    Audio,
		Ops:       []string{"highpass", "svf", "lowpass", "mix", "*", "+"},
		Meaning:   "Resonant bandpass formant stage: highpass at freq/2, resonant svf at freq with the given bandwidth/control, lowpass at freq*2, normalized gain, mixed with the dry input.",
	},
	{
		Name:      "crowd_formant",
		Signature: "crowd_formant(audio, unit, unit) -> audio",
		Args:      []Type{Audio, Unit, Unit},
		Result:    Audio,
		Ops:       []string{"highpass", "svf", "lowpass", "mix", "*", "+"},
		Meaning:   "Parallel three-band formant vowel filter. vowel (0..1) sweeps the three centers upward, spread is each band's control. Distinct vowel values give distinct stand (low) and shout (bright) crowd buses from the same noise body.",
	},
	{
		Name:      "brass_edge",
		Signature: "brass_edge(audio, unit, unit) -> audio",
		Args:      []Type{Audio, Unit, Unit},
		Result:    Audio,
		Ops:       []string{"tanh", "svf", "mix", "*", "+"},
		Meaning:   "Pressure-coupled brass brilliance shaper: tanh drive grows with pressure, then a resonant svf whose cutoff rises with bright, mixed back against the dry input by a pressure-coupled amount.",
	},
}

// SharedFunctionSignatures returns a copy of every shared graph function
// signature, in declaration order.
func SharedFunctionSignatures() []SharedFunctionInfo {
	out := make([]SharedFunctionInfo, len(sharedFunctions))
	for i, info := range sharedFunctions {
		out[i] = info
		out[i].Args = append([]Type(nil), info.Args...)
		out[i].Ops = append([]string(nil), info.Ops...)
	}
	return out
}

// SharedFunctionSignature looks up one shared function by name.
func SharedFunctionSignature(name string) (SharedFunctionInfo, bool) {
	for _, info := range sharedFunctions {
		if info.Name == name {
			info.Args = append([]Type(nil), info.Args...)
			info.Ops = append([]string(nil), info.Ops...)
			return info, true
		}
	}
	return SharedFunctionInfo{}, false
}

// IsSharedFunction reports whether name is a shared graph function.
func IsSharedFunction(name string) bool {
	_, ok := SharedFunctionSignature(name)
	return ok
}

// ValidateSharedFunction checks a shared-function call against the declared
// signature: the name must be known, the arity must match exactly, and each
// argument type must match. The error names the function and its signature.
func ValidateSharedFunction(name string, args []Type) error {
	info, ok := SharedFunctionSignature(name)
	if !ok {
		return fmt.Errorf("unknown shared function %s", name)
	}
	if len(args) != len(info.Args) {
		return fmt.Errorf("%s expects %d arguments (%s), got %d", name, len(info.Args), info.Signature, len(args))
	}
	for i, want := range info.Args {
		if args[i] != want {
			return fmt.Errorf("%s argument %d must be %s, got %s (%s)", name, i+1, want, args[i], info.Signature)
		}
	}
	return nil
}

// statefulOp reports whether a core op reserves per-voice state, matching
// the stateful flags in callResult.
func statefulOp(op string) bool {
	switch op {
	case "saw", "square", "sine", "pm", "noise", "ddsp", "env", "adsr",
		"pulse", "svf", "ladder", "diode", "lowpass", "highpass",
		"delay", "comb", "neural_amp", "lfo", "mod":
		return true
	}
	return false
}

func (c *compiler) emitLiteral(text string, typ Type, pos notation.Position) int {
	return c.emit(Node{Op: "literal", Type: typ, Literal: text, Position: pos})
}

func (c *compiler) emitOp(op string, typ Type, pos notation.Position, inputs ...int) int {
	if statefulOp(op) {
		c.program.StatefulNodes++
	}
	return c.emit(Node{Op: op, Type: typ, Inputs: append([]int(nil), inputs...), Position: pos})
}

func (c *compiler) mul(a, b int, typ Type, pos notation.Position) int {
	return c.emitOp("*", typ, pos, a, b)
}

func (c *compiler) add(a, b int, typ Type, pos notation.Position) int {
	return c.emitOp("+", typ, pos, a, b)
}

// expandFormant emits highpass -> svf -> lowpass with normalized wet gain,
// mixed against the dry input. freq is Hz, bw is Unit, in/out are Audio.
func (c *compiler) expandFormant(in, freq, bw int, pos notation.Position) int {
	half := c.mul(freq, c.emitLiteral("0.5", Unit, pos), Hz, pos)
	hp := c.emitOp("highpass", Audio, pos, in, half)
	bp := c.emitOp("svf", Audio, pos, hp, freq, bw)
	double := c.mul(freq, c.emitLiteral("2", Unit, pos), Hz, pos)
	lp := c.emitOp("lowpass", Audio, pos, bp, double)
	wet := c.mul(lp, c.emitLiteral("1.5", Unit, pos), Audio, pos)
	return c.emitOp("mix", Audio, pos, in, wet, c.emitLiteral("0.7", Unit, pos))
}

// vowelHz builds base + vowel*span as a Hz node.
func (c *compiler) vowelHz(base, span string, vowel int, pos notation.Position) int {
	scaled := c.mul(vowel, c.emitLiteral(span, Hz, pos), Hz, pos)
	return c.add(c.emitLiteral(base, Hz, pos), scaled, Hz, pos)
}

// expandCrowdFormant emits three parallel formant bands whose centers rise
// with vowel, mixed back together at equal weight.
func (c *compiler) expandCrowdFormant(in, vowel, spread int, pos notation.Position) int {
	f1 := c.vowelHz("400hz", "600hz", vowel, pos)
	f2 := c.vowelHz("1100hz", "1400hz", vowel, pos)
	f3 := c.vowelHz("2600hz", "1800hz", vowel, pos)
	b1 := c.expandFormant(in, f1, spread, pos)
	b2 := c.expandFormant(in, f2, spread, pos)
	b3 := c.expandFormant(in, f3, spread, pos)
	m := c.emitOp("mix", Audio, pos, b1, b2, c.emitLiteral("0.5", Unit, pos))
	return c.emitOp("mix", Audio, pos, m, b3, c.emitLiteral("0.34", Unit, pos))
}

// expandBrassEdge emits tanh(pressure-driven) -> svf(bright-driven) mixed
// against the dry input with a pressure-coupled blend.
func (c *compiler) expandBrassEdge(in, pressure, bright int, pos notation.Position) int {
	drive := c.add(c.emitLiteral("1", Unit, pos), c.mul(pressure, c.emitLiteral("3", Unit, pos), Unit, pos), Unit, pos)
	driven := c.emitOp("tanh", Audio, pos, c.mul(in, drive, Audio, pos))
	edgeFreq := c.vowelHz("800hz", "4200hz", bright, pos)
	shaped := c.emitOp("svf", Audio, pos, driven, edgeFreq, bright)
	blend := c.add(c.emitLiteral("0.55", Unit, pos), c.mul(pressure, c.emitLiteral("0.3", Unit, pos), Unit, pos), Unit, pos)
	return c.emitOp("mix", Audio, pos, in, shaped, blend)
}

// expandSharedFunction inlines a validated shared-function call into core
// graph nodes. inputs are the already-compiled argument node indexes.
func (c *compiler) expandSharedFunction(name string, inputs []int, pos notation.Position) (int, bool) {
	switch name {
	case "formant":
		return c.expandFormant(inputs[0], inputs[1], inputs[2], pos), true
	case "crowd_formant":
		return c.expandCrowdFormant(inputs[0], inputs[1], inputs[2], pos), true
	case "brass_edge":
		return c.expandBrassEdge(inputs[0], inputs[1], inputs[2], pos), true
	}
	return -1, false
}
