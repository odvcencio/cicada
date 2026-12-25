// Package project lowers Cicada notation to fixed-size kernel data.
package project

import (
	"fmt"
	"strconv"
	"strings"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/kernel/voice/modal"
	"m31labs.dev/cicada/notation"
)

var scaleIntervals = map[string][7]int{
	"major":    {0, 2, 4, 5, 7, 9, 11},
	"minor":    {0, 2, 3, 5, 7, 8, 10},
	"dorian":   {0, 2, 3, 5, 7, 9, 10},
	"phrygian": {0, 1, 3, 5, 7, 8, 10},
	"harmonic": {0, 2, 3, 5, 7, 8, 11},
	"mixo":     {0, 2, 4, 5, 7, 9, 10},
	"pent":     {0, 0, 3, 5, 7, 0, 10},
	"blues":    {0, 0, 3, 5, 7, 0, 10},
	"lydian":   {0, 2, 4, 6, 7, 9, 11},
	"locrian":  {0, 1, 3, 5, 6, 8, 10},
	"melodic":  {0, 2, 3, 5, 7, 9, 11},
	"majpent":  {0, 2, 4, 0, 7, 9, 0},
}

var chromatic = map[byte]int{'c': 0, 'd': 2, 'e': 4, 'f': 5, 'g': 7, 'a': 9, 'b': 11}

func parseOctaveLiteral(value string) (int, error) {
	n, err := strconv.Atoi(value)
	if err != nil || n < 0 || n > 6 {
		return 0, fmt.Errorf("invalid octave %q: expected integer 0 to 6", value)
	}
	return n, nil
}

// notationBandInstrument reports whether a source instrument (or a track
// override of it) declares a band_section in 1..11. Such instruments play
// chords through their native band voice, so their fallback graph mode
// does not gate chord steps.
func notationBandInstrument(inst notation.Instrument, track notation.Track) bool {
	value, found := "", false
	for _, param := range inst.Params {
		if param.Name == "band_section" {
			value, found = param.Default, true
		}
	}
	for _, param := range track.Params {
		if param.Name == "band_section" {
			value, found = param.Value, true
		}
	}
	if !found {
		return false
	}
	n, _, err := parseBaseValue(value)
	return err == nil && n >= 1 && n <= 11 && n == float64(int(n))
}

var drumNotes = func() map[string]uint8 {
	notes := make(map[string]uint8, drum.LaneCount)
	for lane, name := range drum.Names {
		notes[name] = drum.MIDINotes[lane]
	}
	return notes
}()

type CompiledPattern struct {
	Name    string
	Kind    string
	Lane    string // set for drums
	Pattern seq.Pattern
}

type patternCompileError struct {
	position notation.Position
	err      error
}

func (e *patternCompileError) Error() string { return e.err.Error() }
func (e *patternCompileError) Unwrap() error { return e.err }

// CompilePattern lowers one validated source pattern. Drum lanes become one
// kernel pattern each, so the engine can assign a voice to each lane.
func CompilePattern(score *notation.Score, source notation.Pattern, track notation.Track) ([]CompiledPattern, error) {
	compiled, err := compileRawPattern(score, source, track)
	if err != nil {
		return nil, err
	}
	if source.Kind != "drums" && len(compiled) > 0 {
		if err := ApplyMIDIFX(score, source, &compiled[0].Pattern); err != nil {
			return nil, err
		}
		if err := compiled[0].Pattern.Validate(); err != nil {
			return nil, err
		}
	}
	return compiled, nil
}

func compileRawPattern(score *notation.Score, source notation.Pattern, track notation.Track) ([]CompiledPattern, error) {
	kitTrack := false
	for _, kit := range score.Kits {
		if kit.Name == track.Kind {
			kitTrack = true
			break
		}
	}
	drumTrack := track.Kind == "drums" || kitTrack || (track.Kind == "handperc" && !sourceHasDeclared(score, track.Kind))
	compatible := (drumTrack && source.Kind == "drums") ||
		(track.Kind == "acid" && (source.Kind == "acid" || source.Kind == "notes")) ||
		(track.Kind != "acid" && !drumTrack && source.Kind == "notes")
	if !compatible {
		return nil, fmt.Errorf("pattern %s kind differs from track %s", source.Name, track.Name)
	}
	if source.Performance != nil {
		return compilePerformance(score, source)
	}
	// On a monophonic acid track brackets subdivide one cell. Polyphonic
	// notes patterns retain their existing chord meaning.
	var groupGrid uint16
	if track.Kind == "acid" {
		var err error
		source, groupGrid, err = expandTuplets(source)
		if err != nil {
			return nil, err
		}
	}
	count := len(source.Steps)
	if source.Kind == "drums" && len(source.Lanes) > 0 {
		count = len(source.Lanes[0].Hits)
	}
	if count < 1 || count > 64 {
		return nil, fmt.Errorf("pattern %s must have 1 to 64 steps", source.Name)
	}
	if score.Seed > 1<<32-1 {
		return nil, fmt.Errorf("project seed exceeds 32-bit kernel seed")
	}
	base := seq.Pattern{Len: uint8(count), GatePercent: 55, Seed: uint32(score.Seed)}
	if len(source.Expression) > 0 {
		if kind := unsupportedSourceExpression(score, track.Kind); kind != "" {
			return nil, &patternCompileError{position: source.Expression[0].Position, err: fmt.Errorf("CICADA-UNSUPPORTED: %s track %s cannot play note expression in pattern %s", kind, track.Name, source.Name)}
		}
	}
	if err := compileExpression(source, &base); err != nil {
		return nil, err
	}
	if row, message, ignored := ignoredExpressionRow(score, track, source); ignored {
		return nil, &patternCompileError{position: row.Position, err: fmt.Errorf("%s", message)}
	}
	if track.Kind == "acid" {
		for _, param := range track.Params {
			if param.Name == "gate" {
				value, err := strconv.Atoi(strings.TrimSuffix(param.Value, "%"))
				if err != nil || value < 10 || value > 100 {
					return nil, fmt.Errorf("invalid track gate %q", param.Value)
				}
				base.GatePercent = uint8(value)
			}
		}
	}
	for _, attr := range source.Attrs {
		switch attr.Name {
		case "step":
			var err error
			base.StepTicks, err = notation.GridTicks(attr.Value)
			if err != nil {
				return nil, err
			}
			if base.StepTicks == uint16(seq.TicksPerStep) {
				base.StepTicks = 0
			}
		case "swing":
			percent100, err := parsePercent100(attr.Value)
			if err != nil {
				return nil, err
			}
			base.SwingPermille, err = seq.SwingFromPercent100(percent100)
			if err != nil {
				return nil, err
			}
		case "gate":
			n, err := strconv.Atoi(strings.TrimSuffix(attr.Value, "%"))
			if err != nil || n < 10 || n > 100 {
				return nil, fmt.Errorf("invalid gate %q", attr.Value)
			}
			base.GatePercent = uint8(n)
		case "transpose":
			n, err := strconv.Atoi(attr.Value)
			if err != nil || n < -24 || n > 24 {
				return nil, fmt.Errorf("invalid transpose %q", attr.Value)
			}
			base.Transpose = int8(n)
		case "humanize":
			n, err := strconv.Atoi(attr.Value)
			if err != nil || n < 0 || n > notation.MaxHumanize {
				return nil, fmt.Errorf("invalid humanize %q", attr.Value)
			}
			base.Humanize = uint8(n)
		case "seed":
			n, err := strconv.ParseUint(attr.Value, 10, 32)
			if err != nil {
				return nil, fmt.Errorf("invalid seed %q", attr.Value)
			}
			base.Seed = uint32(n)
		}
	}
	if groupGrid != 0 {
		base.StepTicks = groupGrid
	}
	if source.Kind == "acid" || source.Kind == "notes" {
		octave := notation.DefaultAcidOctave
		if _, ok := modal.ParseTrackKind(track.Kind); ok {
			octave = 4
		} else if !sourceHasDeclared(score, track.Kind) && (track.Kind == "pluck" || track.Kind == "choir" || track.Kind == "wind" || track.Kind == "orch" || track.Kind == "analog" || track.Kind == "solo") {
			octave = 4
		}
		for _, sampler := range score.Samplers {
			if sampler.Name == track.Kind {
				octave = sampler.RootMIDI/12 - 1
			}
		}
		octaveIsParameter := false
		for _, inst := range score.Instruments {
			if inst.Name == track.Kind {
				octave = inst.Octave
				for _, param := range inst.Params {
					if param.Name == "octave" {
						octaveIsParameter = true
						break
					}
				}
				break
			}
		}
		for _, param := range track.Params {
			if param.Name == "octave" && !octaveIsParameter {
				n, err := parseOctaveLiteral(param.Value)
				if err != nil {
					return nil, err
				}
				octave = n
			}
		}
		poly := (!sourceHasDeclared(score, track.Kind) && (track.Kind == "piano" || track.Kind == "bowed" || track.Kind == "brass" || track.Kind == "bass" || track.Kind == "pluck" || track.Kind == "choir" || track.Kind == "wind" || track.Kind == "orch" || track.Kind == "analog" || track.Kind == "solo")) || track.Kind == "wavetable" || track.Kind == "granular" || notationKeysBuiltin(score, track.Kind) || track.Kind == "unused_notes" && track.Name == ""
		for _, sampler := range score.Samplers {
			if sampler.Name == track.Kind {
				// Sampler voices own several slots, so a chord step starts one
				// slot per pitch and releases them together.
				poly = true
			}
		}
		for _, inst := range score.Instruments {
			if inst.Name == track.Kind {
				poly = inst.Mode == "poly" || notationBandInstrument(inst, track)
			}
		}
		for i, token := range source.Steps {
			if strings.HasPrefix(strings.TrimSpace(token.Text), "[") {
				if !poly || source.Kind != "notes" {
					return nil, &patternCompileError{position: token.Position, err: fmt.Errorf("chords require a voice poly instrument and a notes pattern")}
				}
				step, chord, err := chordStep(score, token, octave, token.Transpose)
				if err != nil {
					return nil, &patternCompileError{position: token.Position, err: err}
				}
				base.Steps[i], err = seq.PackStep(step)
				if err != nil {
					return nil, &patternCompileError{position: token.Position, err: err}
				}
				base.Chords[i] = chord
				continue
			}
			step, err := acidStep(score, token.Text, octave, token.Transpose)
			if err != nil {
				return nil, &patternCompileError{position: token.Position, err: err}
			}
			base.Steps[i], err = seq.PackStep(step)
			if err != nil {
				return nil, &patternCompileError{position: token.Position, err: err}
			}
		}
		if source.Velocity != nil {
			if len(source.Velocity) != count {
				// Point at the velocity row, where the counts part: its first
				// value past the note row's length, or its last value.
				at := source.VelocityPosition
				if len(source.Velocity) > 0 {
					at = source.Velocity[len(source.Velocity)-1].Position
				}
				if len(source.Velocity) > count {
					at = source.Velocity[count].Position
				}
				return nil, &patternCompileError{position: at, err: fmt.Errorf("CICADA-ROW: pattern %s: velocity row has %d values, the note row expands to %d cells; the velocity row must match the expanded pattern length", source.Name, len(source.Velocity), count)}
			}
			velocity := 0
			for i, token := range source.Velocity {
				if token.Text != "." {
					n, err := strconv.Atoi(token.Text)
					if err != nil || n < 1 || n > 127 {
						return nil, &patternCompileError{position: token.Position, err: fmt.Errorf("CICADA-ROW: velocity must be 1..127 or a holding dot")}
					}
					velocity = n
				}
				step, _ := seq.UnpackStep(base.Steps[i])
				if velocity == 0 {
					if !step.Gate || step.Tie {
						continue
					}
					return nil, &patternCompileError{position: token.Position, err: fmt.Errorf("CICADA-ROW: a velocity dot needs an earlier value")}
				}
				step.Velocity = uint8(velocity)
				base.Steps[i], _ = seq.PackStep(step)
			}
		}
		if err := base.Validate(); err != nil {
			return nil, err
		}
		return []CompiledPattern{{Name: source.Name, Kind: source.Kind, Pattern: base}}, nil
	}
	compiled := make([]CompiledPattern, 0, len(source.Lanes))
	for _, lane := range source.Lanes {
		if _, ok := drumLane(lane.Name); !ok {
			return nil, fmt.Errorf("unsupported drum lane %s", lane.Name)
		}
		note, ok := drumNotes[lane.Name]
		if !ok {
			return nil, fmt.Errorf("unknown drum lane %s", lane.Name)
		}
		p := base
		for i, token := range lane.Hits {
			step, err := drumStep(token.Text, note)
			if err != nil {
				return nil, &patternCompileError{position: token.Position, err: err}
			}
			p.Steps[i], err = seq.PackStep(step)
			if err != nil {
				return nil, &patternCompileError{position: token.Position, err: err}
			}
		}
		compiled = append(compiled, CompiledPattern{Name: source.Name, Kind: "drums", Lane: lane.Name, Pattern: p})
	}
	return compiled, nil
}

func chordStep(score *notation.Score, token notation.StepToken, octave, transpose int) (seq.Step, seq.ChordStep, error) {
	var chord seq.ChordStep
	pitches := make([]string, len(token.ChordPitches))
	for i, pitch := range token.ChordPitches {
		pitches[i] = pitch.Text
	}
	if len(pitches) < 2 || len(pitches) > 4 {
		return seq.Step{}, chord, fmt.Errorf("chord must have 2 to 4 distinct pitches")
	}
	chord.Count = uint8(len(pitches))
	var step seq.Step
	for i, pitch := range pitches {
		note, err := acidStep(score, pitch, octave, transpose)
		if err != nil {
			return seq.Step{}, chord, err
		}
		if !note.Gate || note.Tie || note.Accent || note.Slide || note.Ratchet != 1 || note.Probability != 100 {
			return seq.Step{}, chord, fmt.Errorf("chord pitches cannot carry individual modifiers")
		}
		chord.Notes[i] = note.Note
		if i == 0 {
			step = note
		}
	}
	shared, err := acidStep(score, pitches[0]+token.ChordModifiers, octave, transpose)
	if err != nil {
		return seq.Step{}, chord, err
	}
	step.Accent, step.Slide, step.Ratchet, step.Probability = shared.Accent, shared.Slide, shared.Ratchet, shared.Probability
	return step, chord, chord.Validate(step)
}

func acidStep(score *notation.Score, token string, octave, transpose int) (seq.Step, error) {
	s := seq.Step{Ratchet: 1, Probability: 100, Velocity: 100}
	if token == "." {
		return s, nil
	}
	if token == "-" {
		s.Gate, s.Tie = true, true
		return s, nil
	}
	if token == "" {
		return s, fmt.Errorf("empty note step")
	}
	note, consumed, err := parsePitch(score, token, octave)
	if err != nil {
		return s, err
	}
	for consumed < len(token) {
		switch token[consumed] {
		case '\'':
			note += 12
			consumed++
		case ',':
			note -= 12
			consumed++
		case '^':
			s.Accent = true
			consumed++
		case '~':
			s.Slide = true
			consumed++
		case '*', '%', '?':
			kind := token[consumed]
			consumed++
			start := consumed
			for consumed < len(token) && token[consumed] >= '0' && token[consumed] <= '9' {
				consumed++
			}
			n, err := strconv.Atoi(token[start:consumed])
			if err != nil {
				return s, fmt.Errorf("invalid modifier in %q", token)
			}
			if kind == '*' {
				if n < 2 || n > 8 {
					return s, fmt.Errorf("ratchet must be 2 to 8")
				}
				s.Ratchet = uint8(n)
			} else {
				if n < 1 || n > 99 {
					return s, fmt.Errorf("probability must be 1 to 99")
				}
				s.Probability = uint8(n)
			}
		default:
			return s, fmt.Errorf("invalid note modifier in %q", token)
		}
	}
	note += transpose
	if note < 0 || note > 127 {
		return s, fmt.Errorf("pitch %q outside MIDI range", token)
	}
	s.Note, s.Gate = uint8(note), true
	return s, nil
}

func parsePitch(score *notation.Score, token string, octave int) (note, consumed int, err error) {
	first := token[0]
	consumed = 1
	if first >= '1' && first <= '7' {
		intervals, ok := scaleIntervals[score.Scale]
		if !ok {
			return 0, 0, fmt.Errorf("unknown scale %q", score.Scale)
		}
		if (score.Scale == "pent" || score.Scale == "blues") && (first == '2' || first == '6') {
			return 0, 0, fmt.Errorf("scale %s has no degree %c", score.Scale, first)
		}
		if score.Scale == "majpent" && (first == '4' || first == '7') {
			return 0, 0, fmt.Errorf("scale %s has no degree %c", score.Scale, first)
		}
		root := chromatic[score.KeyRoot[0]]
		if len(score.KeyRoot) == 2 {
			if score.KeyRoot[1] == '#' {
				root++
			} else {
				root--
			}
		}
		note = 12*(octave+1) + root + intervals[int(first-'1')]
	} else {
		semi, ok := chromatic[first]
		if !ok {
			return 0, 0, fmt.Errorf("invalid pitch %q", token)
		}
		note = 12*(octave+1) + semi
	}
	if consumed < len(token) && (token[consumed] == '#' || token[consumed] == 'b') {
		if token[consumed] == '#' {
			note++
		} else {
			note--
		}
		consumed++
	}
	if first >= 'a' && first <= 'g' && consumed < len(token) && token[consumed] >= '0' && token[consumed] <= '6' {
		note = note - 12*(octave+1) + 12*int(token[consumed]-'0'+1)
		consumed++
	}
	return note, consumed, nil
}

func drumStep(token string, note uint8) (seq.Step, error) {
	s := seq.Step{Note: note, Ratchet: 1, Probability: 100}
	if token == "." {
		return s, nil
	}
	if token == "" || (token[0] != 'x' && token[0] != 'X') {
		return s, fmt.Errorf("invalid drum hit %q", token)
	}
	s.Gate = true
	s.Velocity = 100
	if token[0] == 'X' {
		s.Accent, s.Velocity = true, 127
	}
	i := 1
	if i < len(token) && token[i] >= '1' && token[i] <= '9' {
		s.Velocity = uint8(token[i]-'0') * 14
		i++
	}
	for i < len(token) {
		kind := token[i]
		if kind != '*' && kind != '%' && kind != '?' {
			return s, fmt.Errorf("invalid drum modifier in %q", token)
		}
		i++
		start := i
		for i < len(token) && token[i] >= '0' && token[i] <= '9' {
			i++
		}
		n, err := strconv.Atoi(token[start:i])
		if err != nil {
			return s, fmt.Errorf("invalid drum modifier in %q", token)
		}
		if kind == '*' {
			if n < 2 || n > 8 {
				return s, fmt.Errorf("ratchet must be 2 to 8")
			}
			s.Ratchet = uint8(n)
		} else {
			if n < 1 || n > 99 {
				return s, fmt.Errorf("probability must be 1 to 99")
			}
			s.Probability = uint8(n)
		}
	}
	return s, nil
}

func parsePercent100(s string) (uint16, error) {
	s = strings.TrimSuffix(s, "%")
	parts := strings.SplitN(s, ".", 2)
	whole, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, fmt.Errorf("invalid swing %q", s)
	}
	frac := 0
	if len(parts) == 2 {
		if len(parts[1]) > 2 {
			return 0, fmt.Errorf("swing supports at most two decimals")
		}
		frac, err = strconv.Atoi(parts[1])
		if err != nil {
			return 0, fmt.Errorf("invalid swing %q", s)
		}
		if len(parts[1]) == 1 {
			frac *= 10
		}
	}
	return uint16(whole*100 + frac), nil
}
