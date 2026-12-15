package edit

import (
	"cmp"
	"fmt"
	"slices"

	"m31labs.dev/cicada/kernel/seq"
)

// Retrograde reflects gates in the loop. Answer and contrary add a quieter
// voice. Keep note-relative gestures attached and shared lanes in score time.
func developMotif(p *seq.Performance, transpose int, operation string, semitones int, delay int64) error {
	if p == nil {
		return fmt.Errorf("develop motif needs a performance; pass the copied performance to develop")
	}
	if err := p.Validate(); err != nil {
		return fmt.Errorf("fix the performance before developing its motif: %w", err)
	}

	switch operation {
	case "retrograde":
		if semitones != 0 || delay != 0 {
			return fmt.Errorf("retrograde only reverses gates: set semitones and delay to 0 (got semitones %d, delay %d); use answer or contrary to shift or delay a copy", semitones, delay)
		}
		if len(p.Groups) > 0 {
			return fmt.Errorf("retrograde refuses %d shared gesture lane(s): shared lanes are in absolute loop time, so reversing gates alone would detach notes from them; remove the shared lanes before retrograding", len(p.Groups))
		}
		reversed := make([]seq.PerformedNote, len(p.Notes))
		for i, note := range p.Notes {
			reversed[i] = note
			reversed[i].Tick = p.LengthTicks - note.EndTick
			reversed[i].EndTick = p.LengthTicks - note.Tick
		}
		return installPhrase(p, reversed, p.LengthTicks)
	case "answer", "contrary":
		if semitones < -48 || semitones > 48 {
			return fmt.Errorf("%s needs a shift from -48 to +48 semitones (got %d); choose a shift in that range", operation, semitones)
		}
		if delay < 0 || delay > p.LengthTicks {
			return fmt.Errorf("%s needs a delay from 0 to the loop length %d ticks (got %d); choose a delay within one loop", operation, p.LengthTicks, delay)
		}
		if len(p.Notes) > seq.MaxPerformanceNotes/2 {
			return fmt.Errorf("%s would append %d notes to %d notes, over the %d-note limit; remove notes or shorten the motif before developing it", operation, len(p.Notes), len(p.Notes), seq.MaxPerformanceNotes)
		}
		expressions := 0
		for _, group := range p.Groups {
			expressions += len(group.Points)
		}
		copiedExpressions := 0
		for _, note := range p.Notes {
			copiedExpressions += len(note.Expressions)
		}
		if expressions+2*copiedExpressions > seq.MaxPerformanceExpressions {
			return fmt.Errorf("%s would duplicate %d note expression points for a total of %d, over the %d-point limit; remove expression points or shorten the motif before developing it", operation, copiedExpressions, expressions+2*copiedExpressions, seq.MaxPerformanceExpressions)
		}
		length := p.LengthTicks
		for _, note := range p.Notes {
			length = max(length, note.EndTick+delay)
		}
		if length > 1<<40 {
			return fmt.Errorf("%s would extend the loop to %d ticks, over the %d-tick limit; choose a shorter delay or shorten the motif", operation, length, int64(1<<40))
		}

		pivot := 0
		if operation == "contrary" {
			earliest := 0
			for i := range p.Notes {
				if p.Notes[i].Tick < p.Notes[earliest].Tick {
					earliest = i
				}
			}
			pivot = int(p.Notes[earliest].Note)
		}

		combined := make([]seq.PerformedNote, len(p.Notes), 2*len(p.Notes))
		copy(combined, p.Notes)
		for i, note := range p.Notes {
			pitch := int(note.Note) + semitones
			if operation == "contrary" {
				pitch = 2*pivot - int(note.Note) + semitones
			}
			if pitch < 0 || pitch > 127 || pitch+transpose < 0 || pitch+transpose > 127 {
				return fmt.Errorf("%s would put the copy of note %d at pitch %d (sounding %d with transpose %+d), outside MIDI 0–127; choose a shift that keeps every copied pitch in range", operation, i+1, pitch, pitch+transpose, transpose)
			}
			velocity := (int(note.Velocity)*80 + 50) / 100
			copied := note
			copied.Tick = note.Tick + delay
			copied.EndTick = note.EndTick + delay
			copied.Note = uint8(pitch)
			copied.Velocity = uint8(velocity)
			copied.Expressions = slices.Clone(note.Expressions)
			combined = append(combined, copied)
		}
		return installPhrase(p, combined, length)
	default:
		return fmt.Errorf("choose retrograde, answer or contrary to develop a motif; got %q", operation)
	}
}

// Changing onset order must preserve voice order within each chord.
func installPhrase(p *seq.Performance, notes []seq.PerformedNote, length int64) error {
	slices.SortStableFunc(notes, func(a, b seq.PerformedNote) int { return cmp.Compare(a.Tick, b.Tick) })
	trial := *p
	trial.Notes, trial.LengthTicks = notes, length
	if err := trial.Validate(); err != nil {
		return err
	}
	*p = trial
	return nil
}
