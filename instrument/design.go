package instrument

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"m31labs.dev/cicada/notation"
)

// Layer adds a second factory sound to the same voice. Soft and Hard are
// the share of the second sound at the ends of the velocity range.
type Layer struct {
	Patch      Patch
	Params     map[string]float64
	Soft, Hard float64
}

// Shape makes the same declaration for preview and publication. The primary
// patch owns the register and polyphony. Leave old unedited scores byte-exact.
func (p Patch) Shape(name string, params map[string]float64, layer *Layer) (string, error) {
	source, err := p.Source(name)
	if err != nil || layer == nil && len(params) == 0 {
		return source, err
	}
	a, err := ParseDeclaration(source)
	if err != nil {
		return "", err
	}
	var settings, voice strings.Builder
	fmt.Fprintf(&settings, "instrument %s {\n", name)
	if a.OctaveSet {
		fmt.Fprintf(&settings, "  octave = %d\n", a.Octave)
	}
	fmt.Fprintf(&voice, "  voice %s {\n", a.Mode)
	prefix := ""
	if layer != nil {
		if !(layer.Soft >= 0 && layer.Soft <= 1 && layer.Hard >= 0 && layer.Hard <= 1) {
			return "", fmt.Errorf("soft and hard layer mixes must be between 0 and 1")
		}
		// Keep the mix controls in the live automation slots.
		fmt.Fprintf(&settings, "  param soft_mix = %s\n  param hard_mix = %s\n", decimal(layer.Soft), decimal(layer.Hard))
		prefix = "a_"
	}
	if err := writePart(&settings, &voice, a, params, prefix); err != nil {
		return "", err
	}
	if layer != nil {
		raw, err := layer.Patch.Source("second")
		if err != nil {
			return "", err
		}
		b, err := ParseDeclaration(raw)
		if err != nil {
			return "", err
		}
		if err := writePart(&settings, &voice, b, layer.Params, "b_"); err != nil {
			return "", err
		}
		second := "b_signal"
		if a.Mode == "poly" && b.Mode == "mono" {
			// Mono patches have hotter outputs. Reserve chord headroom even
			// at full blend, independent of how many notes are held.
			second += " * 0.4"
		}
		fmt.Fprintf(&voice, "    out = mix(a_signal, %s, soft_mix + (hard_mix - soft_mix) * velocity)\n", second)
	}
	return settings.String() + voice.String() + "  }\n}\n", nil
}

func decimal(value float64) string { return strconv.FormatFloat(value, 'f', -1, 64) }

// Rename only bound symbols. The two graphs share the note inputs, never
// local names or oscillator state. Calls and LFO wave names are untouched.
func writePart(settings, voice *strings.Builder, part notation.Instrument, params map[string]float64, prefix string) error {
	names := make(map[string]string)
	for _, param := range part.Params {
		value := param.Default
		if n, ok := params[param.Name]; ok {
			if math.IsNaN(n) || math.IsInf(n, 0) || math.Abs(n) > math.MaxFloat32 {
				return fmt.Errorf("parameter %s must be finite and representable", param.Name)
			}
			typ, err := literalType(param.Default)
			if err != nil {
				return err
			}
			value = decimal(n)
			switch typ {
			case Hz:
				value += "Hz"
			case MS:
				value += "ms"
			case DB:
				value += "dB"
			}
		}
		names[param.Name] = prefix + param.Name
		fmt.Fprintf(settings, "  param %s = %s\n", names[param.Name], value)
	}
	var unknown []string
	for key := range params {
		if _, ok := names[key]; !ok {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) != 0 {
		sort.Strings(unknown)
		return fmt.Errorf("the sound has no parameter %q", unknown[0])
	}
	for _, let := range part.Lets {
		fmt.Fprintf(voice, "    let %s%s = %s\n", prefix, let.Name, partExpr(let.Value, names, 0))
		names[let.Name] = prefix + let.Name
	}
	out := "out"
	if prefix != "" {
		out = "let " + prefix + "signal"
	}
	fmt.Fprintf(voice, "    %s = %s\n", out, partExpr(part.Output, names, 0))
	return nil
}

// Keep the graph readable without reassociating floating-point operations.
// A right child at the same precedence always needs its parentheses.
func partExpr(expr *notation.Expr, names map[string]string, minimum int) string {
	switch expr.Kind {
	case "binary":
		prec := 1
		if expr.Text == "*" || expr.Text == "/" {
			prec = 2
		}
		s := partExpr(expr.Left, names, prec) + " " + expr.Text + " " + partExpr(expr.Right, names, prec+1)
		if prec < minimum {
			return "(" + s + ")"
		}
		return s
	case "call":
		args := make([]string, len(expr.Args))
		for i, arg := range expr.Args {
			args[i] = partExpr(arg, names, 0)
		}
		return expr.Text + "(" + strings.Join(args, ", ") + ")"
	case "name":
		if name, ok := names[expr.Text]; ok {
			return name
		}
	}
	return expr.Text
}
