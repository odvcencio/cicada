package edit

import (
	"fmt"
	"regexp"
	"strings"

	"m31labs.dev/cicada/internal/musicmath"
	"m31labs.dev/cicada/notation"
)

// SetRhythm writes one drum lane as a Euclidean rhythm or a named timeline:
// onsets hits spread as evenly as the period's steps allow, delayed by
// rotate steps, repeated to fill the pattern. A step that keeps its hit keeps
// its text (level, ratchet and chance); a new hit is x, or X for the first hit
// of each period with accent first. The pattern's other lanes, its swing,
// nudge, humanize and step size stay as written. A lane the pattern lacks is
// added after its last lane, when the track's kit has that lane. Give onsets or
// a timeline, not both.
//
// Example: {"kind":"setrhythm","entity":"pattern:beat","lane":"ch","onsets":5}
// Example: {"kind":"setrhythm","entity":"pattern:beat","lane":"bd","onsets":3,"period":8,"rotate":2,"accent":"first"}
// Example: {"kind":"setrhythm","entity":"pattern:beat","lane":"rs","timeline":"son-clave-3-2"}
type SetRhythm struct {
	Entity   EntityID `json:"entity" cicada:"required"`                // the drum pattern, as pattern:<name>
	Lane     string   `json:"lane" cicada:"required"`                  // the drum lane
	Onsets   int      `json:"onsets,omitempty"`                        // hits in each period
	Period   int      `json:"period,omitempty" unit:"steps"`           // steps in one period; default the pattern's length
	Rotate   int      `json:"rotate,omitempty" unit:"steps"`           // delay, 0 to period-1
	Timeline string   `json:"timeline,omitempty"`                      // a timeline id from cicada theory --timelines, instead of onsets
	Accent   string   `json:"accent,omitempty" values:"rhythm-accent"` // none (default) or first
}

func (SetRhythm) Kind() string { return "setrhythm" }

// VaryRhythm rotates, reflects or complements one drum lane. Rotate moves
// each step's whole cell (level, ratchet, chance) amount steps later; rotate-onset
// rotates so that onset number amount (from 0) lands on step 0; reflect moves
// the hit at step i to step (n-i) mod n; complement writes x on every rest and
// a rest on every hit, so hit levels, ratchets and chances are not kept.
//
// Example: {"kind":"varyrhythm","entity":"pattern:beat","lane":"rs","operation":"rotate","amount":2}
// Example: {"kind":"varyrhythm","entity":"pattern:beat","lane":"sd","operation":"rotate-onset","amount":1}
// Example: {"kind":"varyrhythm","entity":"pattern:beat","lane":"cp","operation":"reflect"}
// Example: {"kind":"varyrhythm","entity":"pattern:beat","lane":"bd","operation":"complement"}
type VaryRhythm struct {
	Entity    EntityID `json:"entity" cicada:"required"`                                      // the drum pattern, as pattern:<name>
	Lane      string   `json:"lane" cicada:"required"`                                        // the drum lane
	Operation string   `json:"operation" values:"rhythm-operation" cicada:"required,selects"` // what to do with the lane; see the notes
	Amount    int      `json:"amount,omitempty"`                                              // steps to rotate, or the onset to start on (from 0), for rotate and rotate-onset
}

func (VaryRhythm) Kind() string { return "varyrhythm" }

var (
	rhythmAccents    = valueList("rhythm-accent", "none", "first")
	rhythmOperations = valueList("rhythm-operation", "rotate", "rotate-onset", "reflect", "complement")
)

func init() {
	Register("setrhythm", func() Intent { return &SetRhythm{} })
	Register("varyrhythm", func() Intent { return &VaryRhythm{} })
	ruleKind("setrhythm", fieldRules{oneOf: []FieldGroup{{Fields: []string{"onsets", "timeline"}}}})
	Handle("setrhythm", handleSetRhythm)
	Handle("varyrhythm", handleVaryRhythm)
}

func handleSetRhythm(ctx *Context, intent Intent) error {
	in := intent.(*SetRhythm)
	return withOwnedPattern(ctx, in.Entity, func(working *Context, id string) error {
		return setRhythm(working, id, in)
	})
}

func handleVaryRhythm(ctx *Context, intent Intent) error {
	in := intent.(*VaryRhythm)
	return withOwnedPattern(ctx, in.Entity, func(working *Context, id string) error {
		return varyRhythm(working, id, in)
	})
}

// withOwnedPattern runs fn on the source file that declares the pattern, as
// gridSourceEdit does for the grid intents, and stages the result: the entry
// file when it owns the pattern, an auxiliary file otherwise. The label,
// response and warnings fn sets carry over to ctx.
func withOwnedPattern(ctx *Context, entity EntityID, fn func(working *Context, id string) error) error {
	id, err := patternTarget(entity)
	if err != nil {
		return err
	}
	score, ds, err := ctx.ParseProject()
	if err != nil {
		return err
	}
	if score == nil || hasErrors(ds) {
		return fn(ctx, id)
	}
	var authored *notation.Pattern
	for i := range score.Patterns {
		if score.Patterns[i].Name == id {
			authored = &score.Patterns[i]
			break
		}
	}
	if authored == nil {
		return fn(ctx, id)
	}
	path := authored.Position.File
	if path == "" {
		path = ctx.Options.Path
	}
	working, before, err := ownedSourceContext(ctx, path, id)
	if err != nil {
		return err
	}
	if err := fn(working, id); err != nil {
		return err
	}
	ctx.Source = stageProjectSource(ctx, path, before, working.Source)
	ctx.SetLabel(working.label)
	ctx.warnings = working.warnings
	for key, value := range working.response {
		ctx.Respond(key, value)
	}
	return nil
}

// rhythmPattern finds a pattern in the parsed project.
func rhythmPattern(score *notation.Score, id string) *notation.Pattern {
	for i := range score.Patterns {
		if score.Patterns[i].Name == id {
			return &score.Patterns[i]
		}
	}
	return nil
}

// rhythmScore parses the working source and finds the drum pattern, or says
// why the intent cannot go on.
func rhythmScore(ctx *Context, kind, id string) (*notation.Pattern, error) {
	if err := patternPreflight(ctx); err != nil {
		return nil, err
	}
	score, ds := ctx.Parse()
	if score == nil || hasErrors(ds) {
		return nil, fmt.Errorf("score must validate before editing a rhythm")
	}
	pattern := rhythmPattern(score, id)
	if pattern == nil {
		return nil, entityError(fmt.Errorf("unknown pattern %q", id))
	}
	if pattern.Kind != "drums" {
		return nil, refuse("not_drum_pattern", "entity", "%s needs a drum pattern", kind)
	}
	if len(pattern.Lanes) == 0 {
		return nil, refuse("no_lanes", "entity", "pattern %s has no lanes, so it has no length to write a rhythm in", id)
	}
	return pattern, nil
}

// rhythmFeel lists the pattern attributes that shape its timing and feel and
// that a rhythm edit leaves as written.
func rhythmFeel(pattern *notation.Pattern) []string {
	var names []string
	for _, attr := range pattern.Attrs {
		for _, prefix := range []string{"swing", "nudge", "humanize"} {
			if strings.HasPrefix(attr.Name, prefix) {
				names = append(names, attr.Name)
				break
			}
		}
	}
	return names
}

func rhythmFeelNote(pattern *notation.Pattern) string {
	if names := rhythmFeel(pattern); len(names) > 0 {
		return "; kept as written: " + strings.Join(names, ", ")
	}
	return ""
}

// isDrumHit reports whether a lane token is a hit.
func isDrumHit(text string) bool {
	return text != "" && (text[0] == 'x' || text[0] == 'X')
}

func countDrumHits(tokens []notation.StepToken) int {
	count := 0
	for _, token := range tokens {
		if isDrumHit(token.Text) {
			count++
		}
	}
	return count
}

func rhythmWord(count int, one, many string) string {
	if count == 1 {
		return one
	}
	return many
}

// laneSpans replaces the text of each step that differs.
func laneSpans(ctx *Context, tokens []notation.StepToken, texts []string) ([]Span, error) {
	var spans []Span
	for i, token := range tokens {
		if texts[i] == token.Text {
			continue
		}
		at, err := Offset(ctx.Source, ctx.Options.Path, token.Position)
		if err != nil {
			return nil, err
		}
		if at+len(token.Text) > len(ctx.Source) || string(ctx.Source[at:at+len(token.Text)]) != token.Text {
			return nil, fmt.Errorf("step source no longer matches the projection")
		}
		spans = append(spans, Span{at, at + len(token.Text), texts[i], ctx.Options.Path})
	}
	return spans, nil
}

var rhythmLaneName = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

func setRhythm(ctx *Context, id string, in *SetRhythm) error {
	pattern, err := rhythmScore(ctx, "setrhythm", id)
	if err != nil {
		return err
	}
	n := len(pattern.Lanes[0].Hits)
	if in.Accent != "" && !containsString(rhythmAccents, in.Accent) {
		return &FieldError{Field: "accent", Err: fmt.Errorf("accent must be %s, or left out", strings.Join(rhythmAccents, " or "))}
	}
	if in.Timeline != "" && in.Onsets != 0 {
		return refuse("onsets_and_timeline", "timeline", "give onsets or a timeline, not both")
	}
	var target musicmath.Rhythm
	var shape string
	period := in.Period
	if in.Timeline != "" {
		timeline, ok := musicmath.TimelineByID(in.Timeline)
		if !ok {
			return refuse("unknown_timeline", "timeline", "unknown timeline %q; cicada theory --timelines lists them", in.Timeline)
		}
		row := timeline.Rhythm()
		if n%row.N != 0 {
			return refuse("timeline_steps", "timeline", "timeline %s has %d steps, which does not divide the pattern's %d steps", timeline.ID, row.N, n)
		}
		if period != 0 && period != row.N {
			return refuse("period_with_timeline", "period", "timeline %s sets its own period of %d steps; leave period out or give %d", timeline.ID, row.N, row.N)
		}
		period = row.N
		if in.Rotate < 0 || in.Rotate >= period {
			return refuse("rotate_out_of_range", "rotate", "rotate must be 0 to %d", period-1)
		}
		target, shape = row.Rotate(in.Rotate), "timeline "+timeline.ID
	} else {
		if period == 0 {
			period = n
		}
		if period < 1 || n%period != 0 {
			return refuse("period_not_divisor", "period", "period %d does not divide the pattern's %d steps", in.Period, n)
		}
		if in.Onsets < 1 || in.Onsets > period {
			return refuse("onsets_out_of_range", "onsets", "choose onsets from 1 to %d for a period of %d steps", period, period)
		}
		if in.Rotate < 0 || in.Rotate >= period {
			return refuse("rotate_out_of_range", "rotate", "rotate must be 0 to %d", period-1)
		}
		target, shape = musicmath.Euclid(in.Onsets, period).Rotate(in.Rotate), fmt.Sprintf("E(%d,%d)", in.Onsets, period)
	}
	delayed := ""
	if in.Rotate > 0 {
		delayed = fmt.Sprintf(" delayed %d", in.Rotate)
	}
	label := fmt.Sprintf("Rhythm · %s / %s set to %s%s", id, in.Lane, strings.TrimPrefix(shape, "timeline "), delayed)
	words := fmt.Sprintf("lane %s of pattern %s: %s", in.Lane, id, shape)
	if in.Rotate > 0 {
		words += fmt.Sprintf(" delayed by %d", in.Rotate)
	}
	if period < n {
		words += fmt.Sprintf(", repeated %d times", n/period)
	}

	var lane *notation.Lane
	for i := range pattern.Lanes {
		if pattern.Lanes[i].Name == in.Lane {
			lane = &pattern.Lanes[i]
		}
	}
	if lane == nil {
		return addRhythmLane(ctx, id, in, pattern, target, period, n, label, words)
	}
	texts := make([]string, n)
	for i, token := range lane.Hits {
		switch {
		case target.Bits>>uint(i%period)&1 == 0:
			texts[i] = "."
		case isDrumHit(token.Text):
			texts[i] = token.Text
		default:
			texts[i] = "x"
		}
	}
	if in.Accent == "first" {
		for block := 0; block < n; block += period {
			for i := block; i < block+period; i++ {
				if texts[i] == "." {
					continue
				}
				if isDrumHit(lane.Hits[i].Text) {
					texts[i] = "X" + drumSuffix(lane.Hits[i].Text)
				} else {
					texts[i] = "X"
				}
				break
			}
		}
		words += "; the first hit of each period is accented"
	}
	spans, err := laneSpans(ctx, lane.Hits, texts)
	if err != nil {
		return err
	}
	updated, err := PatchSpans(ctx.Source, ctx.Options.Path, spans)
	if err != nil {
		return err
	}
	was := countDrumHits(lane.Hits)
	now := 0
	for _, text := range texts {
		if text != "." {
			now++
		}
	}
	ctx.Source, ctx.plan = updated, nil
	ctx.SetLabel(label)
	words += fmt.Sprintf("; %d %s, was %d", now, rhythmWord(now, "onset", "onsets"), was)
	if len(spans) == 0 {
		words += "; the lane already held this rhythm, so nothing changed"
	} else {
		words += "; a step that stays a hit keeps its level, ratchet and chance"
	}
	words += rhythmFeelNote(pattern)
	ctx.warn("%s", words)
	ctx.Respond("message", words)
	return nil
}

// addRhythmLane writes a lane the pattern lacks after its last lane, in the
// layout of the lanes already there, and checks that the track's kit has it.
func addRhythmLane(ctx *Context, id string, in *SetRhythm, pattern *notation.Pattern, target musicmath.Rhythm, period, n int, label, words string) error {
	notInKit := func() error {
		return refuse("lane_not_in_kit", "lane", "lane %s is not in this track's kit", in.Lane)
	}
	if !rhythmLaneName.MatchString(in.Lane) {
		return notInKit()
	}
	group := 1
	switch {
	case n%4 == 0:
		group = 4
	case n%3 == 0:
		group = 3
	}
	var row strings.Builder
	for i := 0; i < n; i++ {
		if i > 0 && i%group == 0 {
			row.WriteByte(' ')
		}
		switch {
		case target.Bits>>uint(i%period)&1 == 0:
			row.WriteByte('.')
		case in.Accent == "first" && i%period == firstOnset(target):
			row.WriteByte('X')
		default:
			row.WriteByte('x')
		}
	}
	node, walker, err := declaration(ctx.Source, patternTypes, id)
	if err != nil {
		return err
	}
	var last *int
	for i := 0; i < node.NamedChildCount(); i++ {
		if walker.Type(node.NamedChild(i)) == "drum_lane" {
			index := i
			last = &index
		}
	}
	if last == nil {
		return refuse("no_lanes", "entity", "pattern %s has no lanes, so it has no length to write a rhythm in", id)
	}
	lastNode := node.NamedChild(*last)
	start, end := int(lastNode.StartByte()), int(lastNode.EndByte())
	lineStart := start
	for lineStart > 0 && ctx.Source[lineStart-1] != '\n' {
		lineStart--
	}
	indent := string(ctx.Source[lineStart:start])
	lineEnd := end
	for lineEnd < len(ctx.Source) && ctx.Source[lineEnd] != '\n' && ctx.Source[lineEnd] != '\r' {
		lineEnd++
	}
	rest := strings.TrimSpace(string(ctx.Source[end:lineEnd]))
	line := in.Lane + ": " + row.String()
	var span Span
	if strings.TrimSpace(indent) == "" && (rest == "" || strings.HasPrefix(rest, "//")) {
		span = Span{lineEnd, lineEnd, Newline(ctx.Source) + indent + line, ctx.Options.Path}
	} else {
		span = Span{end, end, " " + line, ctx.Options.Path}
	}
	updated, err := PatchSpans(ctx.Source, ctx.Options.Path, []Span{span})
	if err != nil {
		return err
	}
	check := sourceContext(ctx, updated)
	if score, ds := check.Parse(); score == nil || hasErrors(ds) {
		return notInKit()
	}
	if _, err := check.CurrentPlan(); err != nil {
		return notInKit()
	}
	now := target.K() * (n / period)
	ctx.Source, ctx.plan = updated, nil
	ctx.SetLabel(label)
	words += fmt.Sprintf("; new lane added after the last lane; %d %s", now, rhythmWord(now, "onset", "onsets"))
	if in.Accent == "first" {
		words += "; the first hit of each period is accented"
	}
	words += rhythmFeelNote(pattern)
	ctx.warn("%s", words)
	ctx.Respond("message", words)
	return nil
}

// firstOnset is the step of a rhythm's first onset, or -1.
func firstOnset(r musicmath.Rhythm) int {
	if onsets := r.Onsets(); len(onsets) > 0 {
		return onsets[0]
	}
	return -1
}

func varyRhythm(ctx *Context, id string, in *VaryRhythm) error {
	pattern, err := rhythmScore(ctx, "varyrhythm", id)
	if err != nil {
		return err
	}
	if !containsString(rhythmOperations, in.Operation) {
		return &FieldError{Field: "operation", Err: fmt.Errorf("operation must be %s", strings.Join(rhythmOperations, ", "))}
	}
	var lane *notation.Lane
	for i := range pattern.Lanes {
		if pattern.Lanes[i].Name == in.Lane {
			lane = &pattern.Lanes[i]
		}
	}
	if lane == nil {
		return refuse("unknown_lane", "lane", "pattern %s has no lane %s", id, in.Lane)
	}
	hits := lane.Hits
	n := len(hits)
	if n > musicmath.MaxSteps {
		return refuse("too_long", "entity", "lane %s has %d steps; the most a rhythm edit reads is %d", in.Lane, n, musicmath.MaxSteps)
	}
	var current musicmath.Rhythm
	current.N = n
	for i, token := range hits {
		if isDrumHit(token.Text) {
			current.Bits |= uint64(1) << uint(i)
		}
	}
	k := current.K()
	if in.Operation != "complement" && k == 0 {
		return refuse("lane_empty", "lane", "lane %s has no hits to vary", in.Lane)
	}
	texts := make([]string, n)
	rotated := func(shift int) {
		for i, token := range hits {
			texts[(i+shift)%n] = token.Text
		}
	}
	var label, words string
	switch in.Operation {
	case "rotate":
		shift := ((in.Amount % n) + n) % n
		rotated(shift)
		label = fmt.Sprintf("Rhythm · %s / %s rotated %d steps", id, in.Lane, shift)
		words = fmt.Sprintf("lane %s of pattern %s rotated by %d %s", in.Lane, id, shift, rhythmWord(shift, "step", "steps"))
	case "rotate-onset":
		if in.Amount < 0 || in.Amount >= k {
			return refuse("onset_out_of_range", "amount", "lane %s has %d onsets; choose an onset from 0 to %d", in.Lane, k, k-1)
		}
		shift := (n - current.Onsets()[in.Amount]) % n
		rotated(shift)
		label = fmt.Sprintf("Rhythm · %s / %s started on onset %d", id, in.Lane, in.Amount)
		words = fmt.Sprintf("lane %s of pattern %s started on its onset %d (rotated by %d %s)", in.Lane, id, in.Amount, shift, rhythmWord(shift, "step", "steps"))
	case "reflect":
		for i, token := range hits {
			texts[(n-i)%n] = token.Text
		}
		label = fmt.Sprintf("Rhythm · %s / %s reflected", id, in.Lane)
		words = fmt.Sprintf("lane %s of pattern %s reflected: the hit at step i moves to step (%d - i) mod %d", in.Lane, id, n, n)
	default:
		for i, token := range hits {
			if isDrumHit(token.Text) {
				texts[i] = "."
			} else {
				texts[i] = "x"
			}
		}
		label = fmt.Sprintf("Rhythm · %s / %s complemented; hit levels, ratchets and chances are not kept", id, in.Lane)
		words = fmt.Sprintf("lane %s of pattern %s complemented: every rest is a hit and every hit a rest; hit levels, ratchets and chances are not kept", in.Lane, id)
	}
	spans, err := laneSpans(ctx, hits, texts)
	if err != nil {
		return err
	}
	updated, err := PatchSpans(ctx.Source, ctx.Options.Path, spans)
	if err != nil {
		return err
	}
	now := countDrumHits(hits)
	if in.Operation == "complement" {
		now = n - k
		words += fmt.Sprintf("; %d %s, was %d", now, rhythmWord(now, "onset", "onsets"), k)
	} else {
		words += fmt.Sprintf("; %d %s, kept", k, rhythmWord(k, "onset", "onsets"))
		if len(spans) > 0 {
			words += "; each step keeps its level, ratchet and chance"
		}
	}
	if len(spans) == 0 {
		words += "; the lane did not change"
	}
	words += rhythmFeelNote(pattern)
	ctx.Source, ctx.plan = updated, nil
	ctx.SetLabel(label)
	ctx.warn("%s", words)
	ctx.Respond("message", words)
	return nil
}
