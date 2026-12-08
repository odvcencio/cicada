package project

import (
	"fmt"

	"m31labs.dev/cicada/notation"
)

// The voices that play each expression row. A score that carries a row the
// track's voice ignores would pass check and sound as if the row were absent,
// so compile refuses it and names these voices.
const (
	bendVibratoVoices = "acid tracks, voice mono instruments, voice poly instruments whose patterns play a chord, and single-asset sampler tracks"
	pressureVoices    = "voice mono instruments, voice poly instruments whose patterns play a chord, and single-asset sampler tracks"
	timbreVoices      = "voice mono instruments and voice poly instruments whose patterns play a chord"
)

// ignoredExpressionRow returns the first row of source that the voice of track
// ignores, with the sentence that names the voice. A row whose every value is
// the neutral one (0ct, 0, timbre 0.5) changes no voice, so it never counts.
// Voices that refuse every row (keyboards, piano, packs, wavetable, granular)
// are refused earlier by unsupportedSourceExpression.
func ignoredExpressionRow(score *notation.Score, track notation.Track, source notation.Pattern) (notation.ExpressionRow, string, bool) {
	if len(source.Expression) == 0 || source.Kind == "drums" {
		return notation.ExpressionRow{}, "", false
	}
	for _, row := range source.Expression {
		if !rowMovesAnything(row) {
			continue
		}
		if voice, ignored := notation.VoiceIgnoresExpressionRow(score, track.Kind, row.Name); ignored {
			applies := bendVibratoVoices
			switch row.Name {
			case "pressure":
				applies = pressureVoices
			case "timbre":
				applies = timbreVoices
			}
			return row, fmt.Sprintf("CICADA-UNSUPPORTED: track %s plays %s, which ignores %s: rows, so the row would not change the sound; %s: rows are played by %s", track.Name, voice, row.Name, row.Name, applies), true
		}
	}
	return notation.ExpressionRow{}, "", false
}

// rowMovesAnything reports whether any value of the row differs from the
// default a missing row would give.
func rowMovesAnything(row notation.ExpressionRow) bool {
	neutral := float32(0)
	if row.Name == "timbre" {
		neutral = 0.5
	}
	for _, cell := range row.Values {
		if cell.Text == "." {
			continue
		}
		value, err := notation.ExpressionValue(row.Name, cell.Text)
		if err != nil || value != neutral {
			return true // a malformed cell is reported by compileExpression
		}
	}
	return false
}
