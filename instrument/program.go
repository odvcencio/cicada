// Package instrument compiles custom voice expressions into a typed, bounded
// DSP graph and lowers them to the audio kernel. Compilation never runs code.
package instrument

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"m31labs.dev/cicada/kernel/expression"
	"m31labs.dev/cicada/kernel/graph"
	"m31labs.dev/cicada/notation"
)

type Type string

const (
	Unit  Type = "unit"
	Hz    Type = "hz"
	MS    Type = "ms"
	DB    Type = "db"
	Gate  Type = "gate"
	Audio Type = "audio"
)

type Node struct {
	Op       string
	Type     Type
	Inputs   []int
	Name     string
	Mode     string
	Literal  string
	Position notation.Position
}

type Program struct {
	Name          string
	Mode          string
	Nodes         []Node
	Output        int
	StatefulNodes int
	DelaySamples  int
	Vibrato       *expression.VibratoConfig
	// AcousticMode is opt-in Go-level program metadata (no parser change):
	// when true, Lower carries FlagAcousticMode into the kernel program.
	// The zero value keeps the exact legacy render path.
	AcousticMode bool
	// AcousticReleaseMS is the acoustic smoothstep release length in
	// milliseconds; zero resolves to 85 ms when AcousticMode is true.
	AcousticReleaseMS float32
	// PeriodExpressions identifies the exact divisions converted from Hz to ms.
	PeriodExpressions map[*notation.Expr]bool `json:"-"`
}

// SetAcousticMode enables the opt-in acoustic performance mode on this
// program metadata. releaseMS follows EffectiveAcousticReleaseMS: zero
// means 85 ms and other values clamp to 55..120 ms at lowering time.
func (p *Program) SetAcousticMode(releaseMS float32) {
	p.AcousticMode = true
	p.AcousticReleaseMS = releaseMS
}

// EffectiveAcousticReleaseMS resolves the acoustic release length for
// this program, or 0 when acoustic mode is disabled.
func (p *Program) EffectiveAcousticReleaseMS() float32 {
	if p == nil || !p.AcousticMode {
		return 0
	}
	ms := p.AcousticReleaseMS
	if ms <= 0 {
		return 85
	}
	if ms < 55 {
		return 55
	}
	if ms > 120 {
		return 120
	}
	return ms
}

// HasParameter reports whether the graph declares a synthesis parameter.
func (p *Program) HasParameter(name string) bool {
	for _, node := range p.Nodes {
		if node.Op == "param" && node.Name == name {
			return true
		}
	}
	return false
}

type compiler struct {
	program Program
	symbols map[string]int
	ds      []notation.Diagnostic
}

// Compile checks names, units, function signatures, and graph size. Each let
// may refer only to parameters, built-in inputs, or earlier lets, so the graph
// is acyclic. Stateful DSP primitives reserve state when an executor loads it.
func Compile(src notation.Instrument) (*Program, []notation.Diagnostic) {
	if src.Mode != "mono" && src.Mode != "poly" {
		return nil, []notation.Diagnostic{{Code: "CICADA-PARAM", Severity: "error", Message: "voice mode must be mono or poly", Position: src.Position}}
	}
	c := &compiler{program: Program{Name: src.Name, Mode: src.Mode}, symbols: map[string]int{}}
	if len(src.Vibrato) > 0 {
		value := &expression.VibratoConfig{RateHz: 5}
		for _, setting := range src.Vibrato {
			n, err := notation.VibratoSetting(setting.Name, setting.Value)
			if err != nil {
				c.errorAt("CICADA-PARAM", err.Error(), setting.ValuePosition)
				continue
			}
			switch setting.Name {
			case "vibrato":
				value.DepthCents = float32(n)
			case "vibrato_rate":
				value.RateHz = float32(n)
			case "vibrato_delay":
				value.DelayMS = float32(n)
			}
		}
		c.program.Vibrato = value
	}
	for _, input := range []struct {
		name   string
		typeOf Type
	}{{"pitch", Hz}, {"gate", Gate}, {"velocity", Unit}, {"sample_rate", Hz}} {
		c.symbols[input.name] = c.emit(Node{Op: "input", Name: input.name, Type: input.typeOf})
	}
	// Reserve expression names but emit their inputs only when used, preserving
	// the serialized graph and runtime cost of existing instruments.
	for _, name := range []string{"pitch_bend", "pressure", "timbre"} {
		c.symbols[name] = -1
	}
	for _, param := range src.Params {
		typ := Type(param.Unit)
		if typ == "" {
			typ, _ = literalType(param.Default)
		}
		if _, exists := c.symbols[param.Name]; exists {
			c.errorAt("CICADA-DUPLICATE", "duplicate or reserved symbol "+param.Name, param.Position)
			continue
		}
		literalType, err := literalType(param.Default)
		if err != nil || literalType != typ {
			c.errorAt("CICADA-UNIT", fmt.Sprintf("default for %s must have unit %s", param.Name, typ), param.Position)
			continue
		}
		c.symbols[param.Name] = c.emit(Node{Op: "param", Name: param.Name, Type: typ, Literal: param.Default, Position: param.Position})
	}
	for _, let := range src.Lets {
		if _, exists := c.symbols[let.Name]; exists {
			c.errorAt("CICADA-DUPLICATE", "duplicate or reserved symbol "+let.Name, let.Position)
			continue
		}
		index, _ := c.expr(let.Value)
		if index >= 0 {
			c.symbols[let.Name] = index
		}
	}
	output, typ := c.expr(src.Output)
	if output < 0 || typ != Audio {
		c.errorAt("CICADA-UNIT", "out expression must produce audio", src.Position)
	}
	c.program.Output = output
	if len(c.program.Nodes) > 128 {
		c.errorAt("CICADA-LIMIT", "voice graph exceeds 128 nodes", src.Position)
	}
	if c.program.StatefulNodes > 32 {
		c.errorAt("CICADA-LIMIT", "voice graph exceeds 32 stateful nodes", src.Position)
	}
	if c.program.DelaySamples > graph.MaxVoiceDelaySamples {
		c.errorAt("CICADA-LIMIT", "voice graph exceeds 16384 delay samples (four delay nodes, 65536 bytes per voice)", src.Position)
	}
	if len(c.ds) == 0 {
		if _, err := LowerForValidation(&c.program, nil); err != nil {
			position := src.Position
			var parameter *graph.ParameterError
			if errors.As(err, &parameter) {
				node := c.program.Nodes[parameter.Node]
				position = c.program.Nodes[node.Inputs[parameter.Input]].Position
			}
			c.errorAt("CICADA-PARAM", err.Error(), position)
		}
	}
	if len(c.ds) > 0 {
		return nil, c.ds
	}
	return &c.program, nil
}

func (c *compiler) expr(e *notation.Expr) (int, Type) {
	if e == nil {
		return -1, ""
	}
	switch e.Kind {
	case "number":
		typ, err := literalType(e.Text)
		if err != nil {
			c.errorAt("CICADA-PARAM", err.Error(), e.Position)
			return -1, ""
		}
		return c.emit(Node{Op: "literal", Type: typ, Literal: e.Text, Position: e.Position}), typ
	case "name":
		index, ok := c.symbols[e.Text]
		if !ok {
			c.errorAt("CICADA-REFERENCE", "unknown symbol "+e.Text, e.Position)
			return -1, ""
		}
		if index < 0 {
			index = c.emit(Node{Op: "input", Name: e.Text, Type: Unit})
			c.symbols[e.Text] = index
		}
		return index, c.program.Nodes[index].Type
	case "binary":
		left, leftType := c.expr(e.Left)
		right, rightType := c.expr(e.Right)
		if left < 0 || right < 0 {
			return -1, ""
		}
		result, ok := binaryResult(e.Text, leftType, rightType)
		if !ok {
			c.errorAt("CICADA-UNIT", fmt.Sprintf("cannot apply %s to %s and %s", e.Text, leftType, rightType), e.Position)
			return -1, ""
		}
		op := e.Text
		if op == "/" && leftType == Unit && rightType == Hz {
			op = "period"
			if c.program.PeriodExpressions == nil {
				c.program.PeriodExpressions = make(map[*notation.Expr]bool)
			}
			c.program.PeriodExpressions[e] = true
		}
		return c.emit(Node{Op: op, Type: result, Inputs: []int{left, right}, Position: e.Position}), result
	case "call":
		if e.Text == "lfo" {
			if (len(e.Args) != 2 && len(e.Args) != 3) || e.Args[0] == nil || e.Args[0].Kind != "number" || e.Args[1] == nil || e.Args[1].Kind != "name" {
				c.errorAt("CICADA-PARAM", "lfo requires a fixed Hz rate, waveform, and optional note mode", e.Position)
				return -1, ""
			}
			typ, err := literalType(e.Args[0].Text)
			rate, numberErr := numericLiteral(e.Args[0].Text)
			wave := e.Args[1].Text
			if err != nil || typ != Hz || numberErr != nil || rate < .01 || rate > 20 || (wave != "sine" && wave != "triangle" && wave != "square" && wave != "sample-hold") {
				c.errorAt("CICADA-PARAM", "lfo rate must be 0.01–20 Hz and waveform must be sine, triangle, square or sample-hold", e.Position)
				return -1, ""
			}
			mode := ""
			if len(e.Args) == 3 {
				if e.Args[2] == nil || e.Args[2].Kind != "name" || e.Args[2].Text != "note" {
					c.errorAt("CICADA-PARAM", "lfo third argument must be note", e.Position)
					return -1, ""
				}
				mode = "note"
			}
			c.program.StatefulNodes++
			return c.emit(Node{Op: "lfo", Name: wave, Mode: mode, Literal: e.Args[0].Text, Type: Unit, Position: e.Position}), Unit
		}
		if e.Text == "mod" {
			if len(e.Args) != 1 || e.Args[0] == nil || e.Args[0].Kind != "name" {
				c.errorAt("CICADA-PARAM", "mod requires one named modulator", e.Position)
				return -1, ""
			}
			c.program.StatefulNodes++
			return c.emit(Node{Op: "mod", Name: e.Args[0].Text, Type: Unit, Position: e.Position}), Unit
		}
		inputs := make([]int, 0, len(e.Args))
		types := make([]Type, 0, len(e.Args))
		for _, arg := range e.Args {
			index, typ := c.expr(arg)
			if index < 0 {
				return -1, ""
			}
			inputs = append(inputs, index)
			types = append(types, typ)
		}
		result, stateful, ok := callResult(e.Text, types)
		if IsSharedFunction(e.Text) {
			// Shared graph functions (formant, crowd_formant, brass_edge)
			// validate like any other call, then inline into core graph
			// primitives: no new kernel op, so no new WASM bytes. Stateful
			// accounting happens per emitted primitive in the expansion.
			if err := ValidateSharedFunction(e.Text, types); err != nil || !ok {
				c.errorAt("CICADA-PARAM", fmt.Sprintf("shared function %s does not accept those arguments: %v", e.Text, err), e.Position)
				return -1, ""
			}
			index, expanded := c.expandSharedFunction(e.Text, inputs, e.Position)
			if !expanded {
				c.errorAt("CICADA-PARAM", "unknown shared function "+e.Text, e.Position)
				return -1, ""
			}
			return index, Audio
		}
		if !ok {
			code := "CICADA-PARAM"
			if e.Text == "delay" && len(types) == 2 || e.Text == "comb" && len(types) == 4 || e.Text == "pm" && len(types) == 3 {
				code = "CICADA-UNIT"
			}
			c.errorAt(code, fmt.Sprintf("unknown function or wrong argument types: %s", e.Text), e.Position)
			return -1, ""
		}
		if stateful {
			c.program.StatefulNodes++
		}
		if e.Text == "delay" || e.Text == "comb" {
			c.program.DelaySamples += graph.MaxDelaySamples
		}
		return c.emit(Node{Op: e.Text, Type: result, Inputs: inputs, Position: e.Position}), result
	default:
		c.errorAt("CICADA-PARAM", "invalid expression", e.Position)
		return -1, ""
	}
}

func (c *compiler) emit(n Node) int {
	index := len(c.program.Nodes)
	c.program.Nodes = append(c.program.Nodes, n)
	return index
}

func (c *compiler) errorAt(code, message string, position notation.Position) {
	c.ds = append(c.ds, notation.Diagnostic{Code: code, Message: message, Severity: "error", Position: position})
}

func literalType(text string) (Type, error) {
	suffixes := []struct {
		suffix string
		typeOf Type
	}{{"khz", Hz}, {"hz", Hz}, {"ms", MS}, {"db", DB}, {"s", MS}, {"%", Unit}}
	for _, candidate := range suffixes {
		if strings.HasSuffix(strings.ToLower(text), candidate.suffix) {
			number := text[:len(text)-len(candidate.suffix)]
			if _, err := strconv.ParseFloat(number, 64); err != nil {
				return "", err
			}
			return candidate.typeOf, nil
		}
	}
	if _, err := strconv.ParseFloat(text, 64); err != nil {
		return "", err
	}
	return Unit, nil
}

func binaryResult(op string, left, right Type) (Type, bool) {
	switch op {
	case "+", "-":
		return left, left == right && left != Gate
	case "*":
		// Audio times audio is ring modulation: amplitude-modulated noise,
		// a ratchet's ridges, a bell's sidebands.
		if left == Audio && right == Audio {
			return Audio, true
		}
		if left == Unit && right != Gate {
			return right, true
		}
		if right == Unit && left != Gate {
			return left, true
		}
	case "/":
		if left == Unit && right == Hz {
			return MS, true
		}
		if right == Unit && left != Gate {
			return left, true
		}
		if left == right && left != Audio && left != Gate {
			return Unit, true
		}
	}
	return "", false
}

func callResult(name string, args []Type) (Type, bool, bool) {
	matches := func(want ...Type) bool {
		if len(args) != len(want) {
			return false
		}
		for i, typ := range want {
			if args[i] != typ {
				return false
			}
		}
		return true
	}
	switch name {
	case "saw", "square", "sine":
		return Audio, true, matches(Hz)
	case "pm":
		return Audio, true, matches(Hz, Audio, Unit)
	case "noise":
		return Audio, true, matches()
	case "ddsp":
		return Audio, true, matches(Hz, Unit)
	case "env":
		return Unit, true, matches(Gate, MS)
	case "adsr":
		return Unit, true, matches(Gate, MS, MS, Unit, MS)
	case "pulse":
		return Audio, true, matches(Hz, Unit)
	case "svf":
		return Audio, true, matches(Audio, Hz, Unit)
	case "ladder", "diode":
		return Audio, true, matches(Audio, Hz, Unit)
	case "bandpass":
		return Audio, true, matches(Audio, Hz, Unit)
	case "crowd":
		return Audio, true, matches(Hz, Unit, Unit)
	case "lowpass", "highpass":
		return Audio, true, matches(Audio, Hz)
	case "delay":
		return Audio, true, matches(Audio, MS)
	case "comb":
		return Audio, true, matches(Audio, MS, Unit, Unit)
	case "neural_amp":
		return Audio, true, matches(Audio, Unit)
	case "mix":
		return Audio, false, matches(Audio, Audio, Unit)
	case "tanh":
		return Audio, false, matches(Audio)
	case "exp2":
		return Unit, false, matches(Unit)
	case "clamp":
		return Unit, false, matches(Unit, Unit, Unit)
	case "formant":
		// Expanded inline (see functions.go); stateful flags here only
		// document the call for validation of direct callers.
		return Audio, true, matches(Audio, Hz, Unit)
	case "crowd_formant":
		return Audio, true, matches(Audio, Unit, Unit)
	case "brass_edge":
		return Audio, true, matches(Audio, Unit, Unit)
	}
	return "", false, false
}
