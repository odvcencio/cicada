package edit

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode"

	"m31labs.dev/cicada/kernel/seq"
)

// One vowel per onset. Refuse existing gestures rather than replacing
// another performance. A hold continues the target vowel of a diphthong.
func singSyllables(p *seq.Performance, lyrics string, glide int) error {
	if err := p.Validate(); err != nil {
		return fmt.Errorf("singing syllables needs a valid performance: %w; fix the performance first", err)
	}
	if glide < 0 || glide > 100 {
		return fmt.Errorf("glide must be from 0 to 100 cents, got %d; choose how far the pitch scoops below each note on its attack (0 for no scoop)", glide)
	}
	if len(p.Groups) > 0 {
		return fmt.Errorf("the performance already has %d shared gesture lane(s): singing syllables writes per-note gestures and would layer over that grouped data; remove the shared lanes and their note bindings before singing syllables", len(p.Groups))
	}
	for i, note := range p.Notes {
		if len(note.Expressions) > 0 {
			return fmt.Errorf("note %d (pitch %d at tick %d) already has %d gesture point(s): singing syllables would overwrite those edited gestures; remove its expressions before singing syllables", i+1, note.Note, note.Tick, len(note.Expressions))
		}
		if note.Group != 0 {
			return fmt.Errorf("note %d (pitch %d at tick %d) already belongs to shared gesture lane %d: singing syllables would layer over that grouped gesture data; unbind it from the lane before singing syllables", i+1, note.Note, note.Tick, note.Group)
		}
	}

	tokens := singLyricTokens(lyrics)
	if len(tokens) == 0 {
		return fmt.Errorf("lyrics name no syllables: give one syllable per distinct onset, separated with spaces or hyphens (for example \"oo ah ee _\")")
	}
	syllables := make([]singSyllable, len(tokens))
	for i, token := range tokens {
		if token == "_" {
			if i == 0 {
				return fmt.Errorf("syllable %d is \"_\": '_' carries the preceding vowel, but there is no preceding syllable; give a vowel syllable first (for example \"ah _ ee\")", i+1)
			}
			previous := syllables[i-1]
			syllables[i] = singSyllable{start: previous.end, end: previous.end}
			continue
		}
		syllable, ok := parseSingSyllable(token)
		if !ok {
			return fmt.Errorf("syllable %d %q has no vowel: give a syllable with a vowel sound (a, e, i, o, u, oo or ee), such as \"ah\", \"love\" or \"moon\"; a word uses its first written vowel, and '_' only carries a previous vowel", i+1, token)
		}
		syllables[i] = syllable
	}

	onsetTicks := singOnsetTicks(p)
	if len(syllables) != len(onsetTicks) {
		return fmt.Errorf("lyrics name %d syllable(s) for %d distinct onset(s): give exactly one syllable per distinct onset, separating syllables with spaces or hyphens and using '_' to hold the previous vowel; notes that start together share one syllable", len(syllables), len(onsetTicks))
	}

	// Plan every note's curve before touching p, so a refusal leaves the
	// performance unchanged. Assignment is by onset tick, resolved through
	// a lookup built from the sorted ticks, never by slice position.
	onsetIndex := make(map[int64]int, len(onsetTicks))
	for i, tick := range onsetTicks {
		onsetIndex[tick] = i
	}
	trial := *p
	trial.Notes = slices.Clone(p.Notes)
	for i, n := range p.Notes {
		trial.Notes[i].Expressions = singCurve(n, syllables[onsetIndex[n.Tick]], glide)
	}
	if err := trial.Validate(); err != nil {
		return err
	}
	*p = trial
	return nil
}

type singSyllable struct {
	start, end float32
	diphthong  bool
}

// singLyricTokens splits lyrics into syllable tokens on whitespace and
// hyphens. Every '_' becomes a token of its own, even when written against
// its neighbours, so holds need no surrounding separators. Lowercasing
// here makes the vowel scan case-insensitive.
func singLyricTokens(lyrics string) []string {
	lower := strings.ToLower(lyrics)
	var tokens []string
	var current strings.Builder
	flush := func() {
		if current.Len() > 0 {
			tokens = append(tokens, current.String())
			current.Reset()
		}
	}
	for _, r := range lower {
		switch {
		case r == '_':
			flush()
			tokens = append(tokens, "_")
		case r == '-' || unicode.IsSpace(r):
			flush()
		default:
			current.WriteRune(r)
		}
	}
	flush()
	return tokens
}

// parseSingSyllable reads a token's first vowel sound. An immediately
// following, different vowel sound is the second half of a diphthong; a
// doubled vowel ("oo", "ee", "aa") is one long vowel, not a diphthong to
// itself. The second return value is false when the token has no vowel.
func parseSingSyllable(token string) (singSyllable, bool) {
	for i := 0; i < len(token); i++ {
		start, width, ok := singVowelSound(token, i)
		if !ok {
			continue
		}
		syllable := singSyllable{start: start, end: start}
		if next := i + width; next < len(token) {
			if end, _, ok := singVowelSound(token, next); ok && end != start {
				syllable.end = end
				syllable.diphthong = true
			}
		}
		return syllable, true
	}
	return singSyllable{}, false
}

// singVowelSound maps the vowel sound starting at token[i] to its timbre
// anchor and letter width. "oo" and "ee" are single sounds, not two vowels.
func singVowelSound(token string, i int) (anchor float32, width int, ok bool) {
	if i < 0 || i >= len(token) {
		return 0, 0, false
	}
	if strings.HasPrefix(token[i:], "oo") {
		return 0, 2, true
	}
	if strings.HasPrefix(token[i:], "ee") {
		return 1, 2, true
	}
	switch token[i] {
	case 'u':
		return 0, 1, true
	case 'o':
		return .25, 1, true
	case 'a':
		return .5, 1, true
	case 'e':
		return .75, 1, true
	case 'i':
		return 1, 1, true
	}
	return 0, 0, false
}

// singOnsetTicks returns the distinct note starts in tick order. Sorting
// explicitly keeps assignment independent of slice order, as in the other
// performance transforms.
func singOnsetTicks(p *seq.Performance) []int64 {
	seen := make(map[int64]bool, len(p.Notes))
	ticks := make([]int64, 0, len(p.Notes))
	for _, note := range p.Notes {
		if !seen[note.Tick] {
			seen[note.Tick] = true
			ticks = append(ticks, note.Tick)
		}
	}
	sort.Slice(ticks, func(i, j int) bool { return ticks[i] < ticks[j] })
	return ticks
}

// singCurve builds one note's gesture points for its syllable. Pressures
// scale with the note's own velocity, so dynamics survive and chord voices
// keep their balance; every point carries its full pitch/pressure/timbre
// sample with Set, and vibrato stays at its neutral zero.
func singCurve(note seq.PerformedNote, syllable singSyllable, glide int) []seq.PerformedExpression {
	duration := note.EndTick - note.Tick
	sustainPressure := float32(note.Velocity) / 127
	onsetPressure := sustainPressure * .65
	releasePressure := sustainPressure * .8
	scoop := -float32(glide)
	point := func(tick int64, pitchCents, pressure, timbre float32) seq.PerformedExpression {
		return seq.PerformedExpression{
			Tick: tick,
			Params: seq.Expression{
				Set:        true,
				PitchCents: pitchCents,
				Pressure:   pressure,
				Timbre:     timbre,
			},
		}
	}

	// Gates too short for the full curve compress its stages into the
	// ticks available, favouring the vowel anchor and a resolved pitch
	// whenever a second tick exists. Validate guarantees duration >= 1.
	switch {
	case duration <= 1:
		return []seq.PerformedExpression{
			point(0, scoop, sustainPressure, syllable.start),
		}
	case duration == 2:
		return []seq.PerformedExpression{
			point(0, scoop, onsetPressure, syllable.start),
			point(1, 0, sustainPressure, syllable.end),
		}
	case duration == 3:
		return []seq.PerformedExpression{
			point(0, scoop, onsetPressure, syllable.start),
			point(1, 0, sustainPressure, syllable.end),
			point(2, 0, releasePressure, syllable.end),
		}
	}

	scoopTick := max(int64(1), min(duration/4, duration-2))
	releaseTick := duration - 1
	points := []seq.PerformedExpression{
		point(0, scoop, onsetPressure, syllable.start),
		point(scoopTick, 0, sustainPressure, syllable.start),
	}
	if syllable.diphthong {
		diphthongTick := duration / 2
		if diphthongTick <= scoopTick {
			diphthongTick = scoopTick + 1
		}
		if diphthongTick < releaseTick {
			points = append(points, point(diphthongTick, 0, sustainPressure, syllable.end))
		} else {
			// No tick of its own for the second vowel: the sustain point
			// carries it instead, and the start anchor stays at the onset.
			points[1].Params.Timbre = syllable.end
		}
	}
	points = append(points, point(releaseTick, 0, releasePressure, syllable.end))
	return points
}
