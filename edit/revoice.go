package edit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"m31labs.dev/cicada/internal/musicmath"
	"m31labs.dev/cicada/notation"
)

// RevoiceChords rewrites the chords of a notes pattern so that the voices move
// least from each chord to the next, round the loop. Each chord keeps its
// pitch classes, its note count, its position, its hold, its accent, its
// chance and its velocity. Only the octave of each pitch changes, and a
// pitch keeps the notation the author used: a scale degree stays a degree and
// a letter stays a letter, with its octave mark or digit changed. Low and high
// are the lowest and highest pitch that sounds, which includes the pattern's
// transpose. Keep first (the default) leaves the first chord as written, keep
// bass keeps each chord's lowest pitch class, keep none lets every chord move.
// Steps that are not chords never change. A pattern with MIDI effects is
// refused, because its written chords are not what plays.
//
// Example: {"kind":"revoicechords","entity":"pattern:pad","low":48,"high":72}
// Example: {"kind":"revoicechords","entity":"pattern:pad","low":48,"high":72,"spacing":7,"keep":"bass"}
type RevoiceChords struct {
	Entity       EntityID `json:"entity" cicada:"required"`             // the notes pattern, as pattern:<name>
	Low          int      `json:"low" cicada:"required"`                // lowest MIDI pitch a voice may take
	High         int      `json:"high" cicada:"required"`               // highest MIDI pitch a voice may take
	Spacing      int      `json:"spacing,omitempty" unit:"semitones"`   // largest gap between neighbouring voices, 1 to 24; default 12
	Keep         string   `json:"keep,omitempty" values:"revoice-keep"` // first (default), bass or none
	Shared       string   `json:"shared,omitempty" values:"shared"`     // as for togglestep
	missingRange bool
}

func (RevoiceChords) Kind() string { return "revoicechords" }

var revoiceKeeps = valueList("revoice-keep", "first", "bass", "none")

type revoiceWire struct {
	Entity  EntityID `json:"entity"`
	Low     *int     `json:"low,omitempty"`
	High    *int     `json:"high,omitempty"`
	Spacing int      `json:"spacing,omitempty"`
	Keep    string   `json:"keep,omitempty"`
	Shared  string   `json:"shared,omitempty"`
}

// MarshalJSON leaves out a low or high that the intent was decoded without,
// so that it encodes as it was written.
func (in RevoiceChords) MarshalJSON() ([]byte, error) {
	wire := revoiceWire{Entity: in.Entity, Spacing: in.Spacing, Keep: in.Keep, Shared: in.Shared}
	if !in.missingRange {
		wire.Low, wire.High = &in.Low, &in.High
	}
	return json.Marshal(wire)
}

// UnmarshalJSON notes whether low and high were given, because 0 is a pitch
// and an omitted low must not read as 0.
func (in *RevoiceChords) UnmarshalJSON(data []byte) error {
	var wire revoiceWire
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&wire); err != nil {
		return err
	}
	*in = RevoiceChords{Entity: wire.Entity, Spacing: wire.Spacing, Keep: wire.Keep, Shared: wire.Shared, missingRange: wire.Low == nil || wire.High == nil}
	if wire.Low != nil {
		in.Low = *wire.Low
	}
	if wire.High != nil {
		in.High = *wire.High
	}
	return nil
}

// maxRevoiceWork bounds the search: chords times voicings per chord to the
// third power (to the second when the first chord stays), in Motion calls.
const maxRevoiceWork = 80_000_000

func init() {
	Register("revoicechords", func() Intent { return &RevoiceChords{} })
	Handle("revoicechords", handleRevoiceChords)
}

func handleRevoiceChords(ctx *Context, intent Intent) error {
	in := intent.(*RevoiceChords)
	return withOwnedPattern(ctx, in.Entity, func(working *Context, id string) error {
		return revoiceChords(working, id, in)
	})
}

// revoiceNoteName names a MIDI pitch the way sourcePitch spells it: c3 is 48.
func revoiceNoteName(pitch int) string {
	return sourcePitchNames[((pitch%12)+12)%12] + strconv.Itoa(pitch/12-1)
}

// shiftPitchText moves a chord pitch's spelling by whole octaves and changes
// nothing else. The head (a degree with its accidental, or a letter with its
// accidental and octave digit) stays; a letter's digit takes as much of the
// move as 0 to 6 holds, and the octave marks ' and , take the rest.
func shiftPitchText(text string, octaves int) string {
	end := len(text)
	marks := 0
	for end > 0 && (text[end-1] == '\'' || text[end-1] == ',') {
		if text[end-1] == '\'' {
			marks++
		} else {
			marks--
		}
		end--
	}
	head := text[:end]
	if len(head) >= 2 && head[0] >= 'a' && head[0] <= 'g' {
		if digit := head[len(head)-1]; digit >= '0' && digit <= '6' {
			moved := min(6, max(0, int(digit-'0')+octaves))
			octaves -= moved - int(digit-'0')
			head = head[:len(head)-1] + string(rune('0'+moved))
		}
	}
	marks += octaves
	switch {
	case marks > 0:
		return head + strings.Repeat("'", marks)
	case marks < 0:
		return head + strings.Repeat(",", -marks)
	}
	return head
}

// revoiceAssign pairs each written voice with a new pitch of the same pitch
// class: the lowest written voice of a class takes the lowest new pitch of
// that class, and so on up. It returns each voice's octave move.
func revoiceAssign(written, voicing []int) ([]int, bool) {
	byClass := map[int][]int{}
	for _, pitch := range voicing {
		class := ((pitch % 12) + 12) % 12
		byClass[class] = append(byClass[class], pitch)
	}
	order := make([]int, len(written))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return written[order[a]] < written[order[b]] })
	moves := make([]int, len(written))
	used := map[int]int{}
	for _, voice := range order {
		class := ((written[voice] % 12) + 12) % 12
		pitches := byClass[class]
		if used[class] >= len(pitches) {
			return nil, false
		}
		moves[voice] = (pitches[used[class]] - written[voice]) / 12
		used[class]++
	}
	return moves, true
}

func sortedCopy(values []int) []int {
	out := append([]int(nil), values...)
	sort.Ints(out)
	return out
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// revoiceLargest is the largest single voice move between neighbouring chords
// of a closed loop, and how many neighbouring pairs it could not count
// because their chords differ in note count.
func revoiceLargest(chords [][]int) (largest, skipped int) {
	for i := range chords {
		move := musicmath.MaxMotion(chords[i], chords[(i+1)%len(chords)])
		if move < 0 {
			skipped++
		} else if move > largest {
			largest = move
		}
	}
	return
}

// revoiceMIDIFX names the MIDI effect attribute that makes a pattern's written
// chords differ from what plays, or "".
func revoiceMIDIFX(pattern *notation.Pattern) string {
	for _, attr := range pattern.Attrs {
		for _, name := range midiFXAttrOrder {
			if attr.Name != name {
				continue
			}
			value := strings.TrimSpace(attr.Value)
			if value != "off" && value != "0" && value != "0ms" && value != "0ticks" && value != "" {
				return attr.Name
			}
		}
	}
	return ""
}

func revoiceChords(ctx *Context, id string, in *RevoiceChords) error {
	if in.missingRange {
		return refuse("range_missing", "low", "give low and high, the lowest and highest MIDI pitch a voice may take")
	}
	if in.Low < 0 || in.High > 127 || in.Low >= in.High {
		return refuse("range_invalid", "low", "low must be under high, both from 0 to 127")
	}
	spacing := in.Spacing
	if spacing == 0 {
		spacing = 12
	}
	if spacing < 1 || spacing > 24 {
		return refuse("spacing_invalid", "spacing", "spacing must be 1 to 24")
	}
	keep := in.Keep
	if keep == "" {
		keep = "first"
	}
	if !containsString(revoiceKeeps, keep) {
		return &FieldError{Field: "keep", Err: fmt.Errorf("keep must be %s, or left out", strings.Join(revoiceKeeps, ", "))}
	}
	if in.Shared != "" && !containsString(sharedPolicies, in.Shared) {
		return &FieldError{Field: "shared", Err: fmt.Errorf("shared must be %s, or left out", strings.Join(sharedPolicies, ", "))}
	}
	if err := patternPreflight(ctx); err != nil {
		return err
	}
	needChords := func() error {
		return refuse("not_chord_pattern", "entity", "revoicechords needs a notes pattern with at least 2 chords")
	}
	read := func(c *Context) (*notation.Pattern, *Pattern, error) {
		score, ds := c.Parse()
		if score == nil || hasErrors(ds) {
			return nil, nil, fmt.Errorf("score must validate before revoicing chords")
		}
		plan, err := c.CurrentPlan()
		if err != nil {
			return nil, nil, fmt.Errorf("score must compile before revoicing chords")
		}
		authored := rhythmPattern(score, id)
		if authored == nil {
			return nil, nil, entityError(fmt.Errorf("unknown pattern %q", id))
		}
		for i := range plan.Patterns {
			if plan.Patterns[i].ID == id {
				return authored, &plan.Patterns[i], nil
			}
		}
		return nil, nil, entityError(fmt.Errorf("unknown pattern %q", id))
	}
	authored, planned, err := read(ctx)
	if err != nil {
		return err
	}
	if authored.Kind != "notes" || planned.Performance != nil {
		return needChords()
	}
	var steps []int
	for i, step := range planned.Data {
		if step != nil && !step.Tie && len(step.Notes) > 0 {
			steps = append(steps, i)
		}
	}
	if len(steps) < 2 {
		return needChords()
	}
	if name := revoiceMIDIFX(authored); name != "" {
		return refuse("midi_fx", "entity", "pattern %s has MIDI effects (%s), so the chords as written are not the chords that play; remove them or revoice a copy", id, name)
	}

	// A chord from a shared phrase is resolved as the grid intents do.
	local := ctx.Source
	for _, index := range steps {
		if local, err = resolvePatternRange(sourceContext(ctx, local), id, "", index, index, in.Shared); err != nil {
			return err
		}
	}
	working := sourceContext(ctx, local)
	if working != ctx {
		if authored, planned, err = read(working); err != nil {
			return err
		}
	}

	transpose := int(planned.Transpose)
	opts := musicmath.RevoiceOptions{Low: in.Low - transpose, High: in.High - transpose, Spacing: spacing, Keep: keep}
	written := make([][]int, len(steps))
	widest := 0
	for k, index := range steps {
		written[k] = append([]int(nil), planned.Data[index].Notes...)
		if k == 0 && keep == "first" {
			continue
		}
		voicings := musicmath.Voicings(written[k], opts)
		if len(voicings) == 0 {
			return refuse("no_voicing", "low", "chord at step %d (%s) has no voicing from %s to %s with gaps of at most %d semitones", index+1, strings.Join(strings.Fields(authored.Steps[index].Text), " "), revoiceNoteName(in.Low), revoiceNoteName(in.High), spacing)
		}
		widest = max(widest, len(voicings))
	}
	work := int64(len(steps)) * int64(widest) * int64(widest)
	if keep != "first" {
		work *= int64(widest)
	}
	if work > maxRevoiceWork {
		return refuse("range_too_wide", "high", "%s to %s with gaps of at most %d semitones holds up to %d voicings of a chord, too many to search over %d chords; narrow the range or the spacing, or use keep first", revoiceNoteName(in.Low), revoiceNoteName(in.High), spacing, widest, len(steps))
	}
	out, before, after, err := musicmath.RevoiceSequence(written, opts)
	if err != nil {
		return err
	}

	// The written chords are one of the candidates when they lie inside the
	// limits, so a sum that does not fall means nothing can be gained.
	inside := true
	for k := range written {
		if k == 0 && keep == "first" {
			continue
		}
		found := false
		sorted := sortedCopy(written[k])
		for _, voicing := range musicmath.Voicings(written[k], opts) {
			if equalInts(voicing, sorted) {
				found = true
				break
			}
		}
		inside = inside && found
	}
	if inside && after >= before {
		return refuse("already_least", "entity", "pattern %s already moves least within these limits", id)
	}

	var spans []Span
	starts := map[int]string{}
	changed := 0
	for k, index := range steps {
		if equalInts(out[k], sortedCopy(written[k])) {
			continue
		}
		token := authored.Steps[index]
		if len(token.ChordPitches) != len(written[k]) {
			return fmt.Errorf("chord source no longer matches the projection")
		}
		moves, ok := revoiceAssign(written[k], out[k])
		if !ok {
			return fmt.Errorf("revoiced chord at step %d does not keep its pitch classes", index+1)
		}
		at, err := Offset(local, ctx.Options.Path, token.Position)
		if err != nil {
			return err
		}
		if at+len(token.Text) > len(local) || string(local[at:at+len(token.Text)]) != token.Text {
			return fmt.Errorf("step source no longer matches the projection")
		}
		changed++
		for i, pitch := range token.ChordPitches {
			if moves[i] == 0 {
				continue
			}
			text := shiftPitchText(pitch.Text, moves[i])
			if strings.HasSuffix(text, ",") && pitch.End < len(token.Text) && token.Text[pitch.End] == ']' {
				// cicada fmt writes a space between a closing octave comma and
				// the bracket, so write it, and a formatted score stays formatted.
				text += " "
			}
			start := at + pitch.Start
			if previous, seen := starts[start]; seen {
				if previous != text {
					return refuse("shared_voicing_differs", "shared", "step %d of pattern %s shares its chord with another step that needs a different voicing; set shared to pattern or detach to give each step its own", index+1, id)
				}
				continue
			}
			starts[start] = text
			spans = append(spans, Span{start, at + pitch.End, text, ctx.Options.Path})
		}
	}
	updated, err := PatchSpans(local, ctx.Options.Path, spans)
	if err != nil {
		return err
	}
	beforeLargest, skipped := revoiceLargest(sortedChords(written))
	afterLargest, _ := revoiceLargest(out)
	ctx.Source, ctx.plan = updated, nil
	ctx.SetLabel(fmt.Sprintf("Chords · %s revoiced: motion %d to %d semitones", id, before, after))
	words := fmt.Sprintf("pattern %s: %d of %d chords revoiced; total motion round the loop %d to %d semitones; largest single move %d to %d semitones",
		id, changed, len(steps), before, after, beforeLargest, afterLargest)
	if skipped > 0 {
		words += fmt.Sprintf(" (%d %s of chords with different note counts not counted)", skipped, rhythmWord(skipped, "pair", "pairs"))
	}
	words += "; each chord keeps its pitch classes, its hold, accent, chance and velocity; steps that are not chords are untouched"
	switch keep {
	case "first":
		words += "; the first chord stays as written"
	case "bass":
		words += "; each chord keeps its bass pitch class"
	}
	if transpose != 0 {
		words += fmt.Sprintf("; low and high are sounding pitches, with the pattern's transpose of %+d", transpose)
	}
	ctx.warn("%s", words)
	ctx.Respond("message", words)
	return nil
}

func sortedChords(chords [][]int) [][]int {
	out := make([][]int, len(chords))
	for i, chord := range chords {
		out[i] = sortedCopy(chord)
	}
	return out
}
