package instrument

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"m31labs.dev/cicada/kernel/graph"
)

// Lower translates the checked instrument graph to the fixed-size kernel
// program. overrides are per-track parameter values in Cicada notation.
func Lower(program *Program, overrides map[string]string) (graph.Program, error) {
	return LowerWithModulators(program, overrides, nil)
}

// LowerForValidation checks graph structure before project sources are bound.
// Its result must not be used for playback.
func LowerForValidation(program *Program, overrides map[string]string) (graph.Program, error) {
	names := make(map[string]int)
	if program != nil {
		for _, node := range program.Nodes {
			if node.Op == "mod" {
				names[node.Name] = 0
			}
		}
	}
	return LowerWithModulators(program, overrides, names)
}

// LowerWithModulators binds named sources to their project declaration order.
func LowerWithModulators(program *Program, overrides map[string]string, modulators map[string]int) (graph.Program, error) {
	out := graph.Program{GlideMS: 60}
	if program == nil || len(program.Nodes) == 0 || len(program.Nodes) > graph.MaxNodes || program.Output < 0 {
		return out, fmt.Errorf("invalid instrument program")
	}
	out.Vibrato = program.Vibrato
	if program.AcousticMode {
		if math.IsNaN(float64(program.AcousticReleaseMS)) || math.IsInf(float64(program.AcousticReleaseMS), 0) || program.AcousticReleaseMS < 0 {
			return out, fmt.Errorf("invalid acoustic release time")
		}
		out.Flags |= graph.FlagAcousticMode
		out.AcousticReleaseMS = program.EffectiveAcousticReleaseMS()
	}
	declared := make(map[string]bool)
	for _, node := range program.Nodes {
		if node.Op == "param" {
			declared[node.Name] = true
		}
	}
	keys := make([]string, 0, len(overrides))
	for name := range overrides {
		keys = append(keys, name)
	}
	sort.Strings(keys)
	for _, name := range keys {
		if !declared[name] {
			return out, fmt.Errorf("unknown instrument parameter %s", name)
		}
	}
	out.Len = uint8(len(program.Nodes))
	out.Output = uint8(program.Output)
	for i, node := range program.Nodes {
		op, err := kernelOp(node)
		if err != nil {
			return out, err
		}
		kn := graph.Node{Op: op}
		if node.Op == "lfo" {
			waves := map[string]uint8{"sine": 0, "triangle": 1, "square": 2, "sample-hold": 3}
			wave, ok := waves[node.Name]
			if !ok || node.Mode != "" && node.Mode != "note" {
				return out, fmt.Errorf("invalid graph LFO waveform or mode")
			}
			kn.A = wave
			if node.Mode == "note" {
				kn.B = 1
			}
			kn.Value, err = numericLiteral(node.Literal)
			if err != nil {
				return out, err
			}
		}
		if node.Op == "mod" {
			index, ok := modulators[node.Name]
			if !ok || index < 0 || index >= graph.MaxModulators {
				return out, fmt.Errorf("unknown modulator %s", node.Name)
			}
			kn.Value = float32(index)
		}
		if len(node.Inputs) > 0 {
			kn.A = uint8(node.Inputs[0])
		}
		if len(node.Inputs) > 1 {
			kn.B = uint8(node.Inputs[1])
		}
		if len(node.Inputs) > 2 {
			kn.C = uint8(node.Inputs[2])
		}
		if len(node.Inputs) > 3 {
			if node.Op == "comb" {
				kn.Value = float32(node.Inputs[3])
			} else {
				kn.D = uint8(node.Inputs[3])
			}
		}
		if len(node.Inputs) > 4 {
			kn.E = uint8(node.Inputs[4])
		}
		if node.Op == "literal" || node.Op == "param" {
			literal := node.Literal
			if node.Op == "param" {
				if replacement, ok := overrides[node.Name]; ok {
					literal = replacement
				}
			}
			typ, err := literalType(literal)
			if err != nil || typ != node.Type {
				return out, fmt.Errorf("value for %s has wrong unit", node.Name)
			}
			kn.Value, err = numericLiteral(literal)
			if err != nil {
				return out, err
			}
		}
		out.Nodes[i] = kn
	}
	return out, graph.Validate(out, 48_000)
}

func kernelOp(n Node) (graph.Op, error) {
	switch n.Op {
	case "lfo":
		return graph.LFO, nil
	case "mod":
		return graph.Modulator, nil
	case "input":
		switch n.Name {
		case "pitch":
			return graph.Pitch, nil
		case "gate":
			return graph.Gate, nil
		case "velocity":
			return graph.Velocity, nil
		case "pitch_bend":
			return graph.PitchBend, nil
		case "pressure":
			return graph.Pressure, nil
		case "timbre":
			return graph.Timbre, nil
		case "sample_rate":
			return graph.SampleRate, nil
		}
	case "literal", "param":
		return graph.Constant, nil
	case "+":
		return graph.Add, nil
	case "-":
		return graph.Subtract, nil
	case "*":
		return graph.Multiply, nil
	case "/":
		return graph.Divide, nil
	case "period":
		return graph.Period, nil
	case "saw":
		return graph.Saw, nil
	case "square":
		return graph.Square, nil
	case "sine":
		return graph.Sine, nil
	case "pm":
		return graph.PM, nil
	case "noise":
		return graph.Noise, nil
	case "ddsp":
		return graph.DDSP, nil
	case "env":
		return graph.Envelope, nil
	case "adsr":
		return graph.ADSR, nil
	case "pulse":
		return graph.Pulse, nil
	case "svf":
		return graph.SVF, nil
	case "ladder":
		return graph.Ladder, nil
	case "diode":
		return graph.Diode, nil
	case "lowpass":
		return graph.Lowpass, nil
	case "delay":
		return graph.Delay, nil
	case "comb":
		return graph.Comb, nil
	case "neural_amp":
		return graph.NeuralAmp, nil
	case "highpass":
		return graph.Highpass, nil
	case "mix":
		return graph.Mix, nil
	case "tanh":
		return graph.Tanh, nil
	case "exp2":
		return graph.Exp2, nil
	case "clamp":
		return graph.Clamp, nil
	case "bandpass":
		return graph.Bandpass, nil
	case "crowd":
		return graph.Crowd, nil
	}
	return 0, fmt.Errorf("unsupported graph operation %q", n.Op)
}

func numericLiteral(text string) (float32, error) {
	scale := 1.0
	for _, suffix := range []struct {
		suffix string
		scale  float64
	}{{"khz", 1000}, {"hz", 1}, {"ms", 1}, {"db", 1}, {"s", 1000}, {"%", 0.01}} {
		if strings.HasSuffix(strings.ToLower(text), suffix.suffix) {
			text = text[:len(text)-len(suffix.suffix)]
			scale = suffix.scale
			break
		}
	}
	n, err := strconv.ParseFloat(text, 32)
	if err != nil {
		return 0, err
	}
	return float32(n * scale), nil
}
