package production

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

func (s Synth) validate() error {
	if !slices.Contains([]string{"mono", "poly"}, s.Mode) {
		return errors.New("synth mode must be mono or poly")
	}
	if len(s.Sources) < 1 || len(s.Sources) > 3 {
		return errors.New("synth sources must contain 1 to 3 oscillators")
	}

	audible := false
	for i, source := range s.Sources {
		if !slices.Contains([]string{"sine", "saw", "square", "pulse", "noise"}, source.Wave) {
			return fmt.Errorf("synth source %d wave must be sine, saw, square, pulse, or noise", i+1)
		}
		if source.Semitones < -24 || source.Semitones > 24 {
			return fmt.Errorf("synth source %d semitones must be between -24 and 24", i+1)
		}
		if source.Cents < -100 || source.Cents > 100 {
			return fmt.Errorf("synth source %d cents must be between -100 and 100", i+1)
		}
		if math.IsNaN(source.Level) || math.IsInf(source.Level, 0) {
			return fmt.Errorf("synth source %d level must be finite", i+1)
		}
		if source.Level < 0 || source.Level > 1 {
			return fmt.Errorf("synth source %d level must be between 0 and 1", i+1)
		}
		if source.Level > 0 {
			audible = true
		}
	}
	if !audible {
		return errors.New("synth sources must include at least one audible source")
	}

	if !slices.Contains([]string{"svf", "ladder", "bandpass", "highpass"}, s.Filter) {
		return errors.New("synth filter must be svf, ladder, bandpass, or highpass")
	}
	if math.IsNaN(s.Resonance) || math.IsInf(s.Resonance, 0) {
		return errors.New("synth resonance must be finite")
	}
	if s.Resonance < 0 || s.Resonance > 0.85 {
		return errors.New("synth resonance must be between 0 and 0.85")
	}
	if s.DecayMS < 1 || s.DecayMS > 3000 {
		return errors.New("synth decay (ms) must be between 1 and 3000")
	}
	if math.IsNaN(s.Sustain) || math.IsInf(s.Sustain, 0) {
		return errors.New("synth sustain must be finite")
	}
	if s.Sustain < 0 || s.Sustain > 1 {
		return errors.New("synth sustain must be between 0 and 1")
	}
	if math.IsNaN(s.RateHz) || math.IsInf(s.RateHz, 0) {
		return errors.New("synth rate (Hz) must be finite")
	}
	if s.RateHz < 0.05 || s.RateHz > 18 {
		return errors.New("synth rate (Hz) must be between 0.05 and 18")
	}
	if !slices.Contains([]string{"pitch", "filter", "volume"}, s.Route) {
		return errors.New("synth route must be pitch, filter, or volume")
	}
	if math.IsNaN(s.Sweep) || math.IsInf(s.Sweep, 0) {
		return errors.New("synth sweep must be finite")
	}
	if s.Sweep < -3 || s.Sweep > 3 {
		return errors.New("synth sweep must be between -3 and 3 octaves")
	}

	return nil
}

// body emits only bounded parameters and known oscillators. Call Validate first.
func (s Synth) body() string {
	lines := []string{
		"  param colour = 0.5",
		"  param motion = 0.2",
		"  param attack = 10ms",
		"  param release = 300ms",
		"  voice " + s.Mode + " {",
		"    let amplitude = adsr(gate, attack, " + strconv.Itoa(s.DecayMS) + "ms, " + number(s.Sustain) + ", release)",
		"    let wobble = lfo(" + number(s.RateHz) + "Hz, sine, note) * motion",
	}

	levelSum := 0.0
	for _, source := range s.Sources {
		levelSum += source.Level
	}
	normalizer := max(1.0, levelSum)

	mixTerms := make([]string, 0, len(s.Sources))
	for i, source := range s.Sources {
		if source.Level == 0 {
			continue
		}
		offset := float64(100*source.Semitones+source.Cents) / 1200
		exponent := number(offset)
		if s.Route == "pitch" {
			exponent += " + wobble * 0.035"
		}
		frequency := "pitch * exp2(clamp(" + exponent + ", -4, 4))"

		var oscillator string
		switch source.Wave {
		case "pulse":
			oscillator = "pulse(" + frequency + ", 0.28)"
		case "noise":
			oscillator = "noise()"
		default:
			oscillator = source.Wave + "(" + frequency + ")"
		}

		name := "osc" + strconv.Itoa(i)
		lines = append(lines, "    let "+name+" = "+oscillator)
		mixTerms = append(mixTerms, "("+name+" * "+number(source.Level)+")")
	}

	lines = append(lines, "    let osc = ("+strings.Join(mixTerms, " + ")+") * "+number(1.0/normalizer))

	cutoffExponent := "colour * 7 + (velocity - 0.7) * 0.6 + pressure * 0.5 + timbre * 0.5 + amplitude * " + number(s.Sweep)
	if s.Route == "filter" {
		cutoffExponent += " + wobble"
	}
	lines = append(lines, "    let cutoff = 100Hz * exp2(clamp("+cutoffExponent+", 0, 7))")

	filtered := "highpass(osc, cutoff)"
	if s.Filter != "highpass" {
		filtered = s.Filter + "(osc, cutoff, " + number(s.Resonance) + ")"
	}
	lines = append(lines, "    let filtered = "+filtered)

	out := "filtered * amplitude * velocity * 0.42"
	if s.Route == "volume" {
		out += " * (1 + (wobble - motion) * 0.48)"
	}
	lines = append(lines, "    out = "+out, "  }")

	return " {\n" + strings.Join(lines, "\n") + "\n}"
}
