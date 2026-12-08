package notation

import "strings"

// A pitch writes its accidental before its octave mark: 3b' is the flat third
// an octave up. The grammar reads steps without a separator (135 is three
// steps), so 3'b is the step 3' followed by the step b, the note B. Nothing is
// flattened, and the pattern gains a step, or a chord gains a pitch. The
// validator refuses it and says what to write.

// accidentalAfterOctave reports each step or chord pitch that ends in an
// octave mark and is followed, with no space, by a lone b. The seen set keeps a
// phrase that patterns share from being reported once per use.
func accidentalAfterOctave(steps []StepToken, seen map[Position]bool, add func(code, message, severity string, p Position)) {
	report := func(first, second string, at Position) {
		if seen[at] {
			return
		}
		seen[at] = true
		add("CICADA-SYNTAX", "accidental after the octave mark in "+first+second+": write the accidental before the octave mark"+accidentalFix(first, second), "error", at)
	}
	for i, step := range steps {
		for j := 0; j+1 < len(step.ChordPitches); j++ {
			a, b := step.ChordPitches[j], step.ChordPitches[j+1]
			if a.End == b.Start && endsInOctaveMark(a.Text) && isLoneFlat(b.Text) {
				at := step.Position
				if a.Start <= len(step.Text) && !strings.Contains(step.Text[:a.Start], "\n") {
					at.Column += a.Start
				}
				report(a.Text, b.Text, at)
			}
		}
		if i+1 == len(steps) || len(step.ChordPitches) > 0 {
			continue
		}
		next := steps[i+1]
		if next.Position.Line == step.Position.Line && next.Position.Column == step.Position.Column+len(step.Text) && endsInOctaveMark(step.Text) && isLoneFlat(next.Text) {
			report(step.Text, next.Text, step.Position)
		}
	}
}

func endsInOctaveMark(text string) bool {
	return strings.HasSuffix(text, "'") || strings.HasSuffix(text, ",")
}

// isLoneFlat reports whether a step is b alone, or b with only modifiers, so
// that it could be an accidental. A step such as bb or b4 is a real pitch.
func isLoneFlat(text string) bool {
	if !strings.HasPrefix(text, "b") {
		return false
	}
	if len(text) == 1 {
		return true
	}
	return strings.ContainsRune("^~*?%',", rune(text[1]))
}

// accidentalFix writes the corrected spelling when the pitch has no accidental
// yet, such as 3'b -> 3b' and e4'b -> eb4'.
func accidentalFix(first, second string) string {
	if len(first) < 2 || first[1] == '#' || first[1] == 'b' {
		return ""
	}
	return ": " + first[:1] + "b" + first[1:] + second[1:]
}
