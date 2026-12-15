package edit

import (
	"fmt"
	"sort"
	"strings"

	gts "github.com/odvcencio/gotreesitter"
	"m31labs.dev/cicada/kernel/expression"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
)

func recordPerformedTake(ctx *Context, recordings []Recording) error {
	origin, end, count, err := recordingSpan(recordings)
	if err != nil {
		return err
	}
	meterMap := ctx.MeterMap()
	originBar, _ := meterMap.BarAt(origin)
	origin = meterMap.BarStart(originBar)
	length := meterMap.BarsTicks(origin, meterMap.BarsUntil(end)-originBar)
	if length > 1<<40 {
		return fmt.Errorf("performance span exceeds its tick range")
	}
	for _, recording := range recordings {
		performance, err := recordingPerformance(recording, origin, length)
		if err != nil {
			return err
		}
		plan, err := ctx.CurrentPlan()
		if err != nil {
			return err
		}
		assigned := false
		for _, track := range plan.Tracks {
			if track.ID == recording.Track {
				assigned = track.canRecordPattern(recording.Pattern)
			}
		}
		if !assigned {
			return fmt.Errorf("pattern %q is not on track %q", recording.Pattern, recording.Track)
		}
		if err := replaceProjectPerformance(ctx, recording.Pattern, performance, false); err != nil {
			return err
		}
	}
	if err := validateRecordedDestinations(ctx, recordings); err != nil {
		return err
	}
	ctx.SetLabel(fmt.Sprintf("Performance kept · %d notes across %d patterns", count, len(recordings)))
	return nil
}

func recordingSpan(recordings []Recording) (origin, end int64, count int, err error) {
	if len(recordings) == 0 || len(recordings) > 32 {
		return 0, 0, 0, fmt.Errorf("a performance needs 1 to 32 destinations")
	}
	origin = 1 << 60
	points := 0
	seen := map[string]bool{}
	for _, recording := range recordings {
		if recording.Track == "" || recording.Pattern == "" || len(recording.Notes) == 0 || seen[recording.Pattern] {
			return 0, 0, 0, fmt.Errorf("each performed pattern needs one track and at least one note")
		}
		seen[recording.Pattern] = true
		groupPoints, err := validateTakeGroups(recording.Groups)
		if err != nil {
			return 0, 0, 0, err
		}
		points += groupPoints
		for _, group := range recording.Groups {
			if activeTakeGroup(group) {
				origin = min(origin, group.Points[0].Tick)
				end = max(end, group.Points[len(group.Points)-1].Tick+1)
			}
		}
		for _, note := range recording.Notes {
			if note.Tick < 0 || note.EndTick < note.Tick || note.EndTick > 1<<60 || note.Note < 0 || note.Note > 127 || note.Velocity < 1 || note.Velocity > 127 || note.Channel > 15 || note.NoteID == 65535 || int(note.Group) > len(recording.Groups) {
				return 0, 0, 0, fmt.Errorf("performed note range or timing is invalid")
			}
			if err := validateTakeExpression(note); err != nil {
				return 0, 0, 0, err
			}
			origin, end = min(origin, note.Tick), max(end, max(note.EndTick, note.Tick+1))
			count++
			points += len(note.Expressions)
		}
	}
	if count > seq.MaxPerformanceNotes {
		return 0, 0, 0, fmt.Errorf("a performance may contain at most 512 notes")
	}
	if points > seq.MaxPerformanceExpressions {
		return 0, 0, 0, fmt.Errorf("a performance may contain at most %d gesture points", seq.MaxPerformanceExpressions)
	}
	return origin, end, count, nil
}

func recordingPerformance(recording Recording, origin, length int64) (*seq.Performance, error) {
	performance := &seq.Performance{LengthTicks: length}
	groups := make([]uint16, len(recording.Groups)+1)
	for index, captured := range recording.Groups {
		if !activeTakeGroup(captured) {
			continue
		}
		prefix := "mpe"
		if captured.Kind == "channel" {
			prefix = "midi"
		}
		// Clamp pre-origin points to tick 0, keep only points strictly inside
		// the loop, then sort and collapse duplicates at one tick (several
		// pre-origin points collapse at 0) with the latest point winning, so
		// the lane stays strictly ordered for Performance.Validate.
		points := make([]seq.GroupPoint, 0, len(captured.Points))
		for _, point := range captured.Points {
			relative := point.Tick - origin
			if relative < 0 {
				relative = 0
			}
			if relative >= length {
				continue
			}
			points = append(points, seq.GroupPoint{Tick: relative, Value: expression.Controls{PitchCents: float32(point.PitchCents), Pressure: float32(point.Pressure), Timbre: float32(point.Timbre)}})
		}
		sort.SliceStable(points, func(i, j int) bool { return points[i].Tick < points[j].Tick })
		collapsed := points[:0]
		for _, point := range points {
			if last := len(collapsed) - 1; last >= 0 && collapsed[last].Tick == point.Tick {
				collapsed[last] = point // latest wins
			} else {
				collapsed = append(collapsed, point)
			}
		}
		if len(collapsed) == 0 {
			continue
		}
		group := seq.ControlGroup{Name: fmt.Sprintf("%s-%d", prefix, index+1), Points: collapsed}
		performance.Groups = append(performance.Groups, group)
		groups[index+1] = uint16(len(performance.Groups))
	}
	notes := make([]seq.PerformedNote, 0, len(recording.Notes))
	for _, note := range recording.Notes {
		if int(note.Group) > len(recording.Groups) {
			return nil, fmt.Errorf("performed note refers to an unknown shared gesture lane")
		}
		if note.Note < 0 || note.Note > 127 || note.Velocity < 1 || note.Velocity > 127 {
			return nil, fmt.Errorf("performed note range or timing is invalid")
		}
		articulation, ok := expression.ParsePerformanceArticulation(note.Articulation)
		if !ok {
			return nil, fmt.Errorf(expression.PerformanceChoices)
		}
		tick := note.Tick - origin
		if tick < 0 {
			tick = 0
		}
		if tick >= length {
			continue // onset lies outside the loop; nothing representable to keep
		}
		endTick := max(note.EndTick, note.Tick+1) - origin
		if endTick > length {
			endTick = length
		}
		if endTick <= tick {
			endTick = tick + 1
		}
		performed := seq.PerformedNote{Tick: tick, EndTick: endTick, Note: uint8(note.Note), Velocity: uint8(note.Velocity), Group: groups[note.Group], Articulation: articulation}
		for _, point := range note.Expressions {
			relative := point.Tick - note.Tick
			if relative < 0 {
				relative = 0
			}
			value := seq.PerformedExpression{Tick: relative, Params: seq.Expression{Set: true, PitchCents: float32(point.PitchCents), Pressure: float32(point.Pressure), Timbre: float32(point.Timbre)}}
			if point.VibratoDepthCents != nil && *point.VibratoDepthCents != 0 {
				value.Params.VibratoDepthCents, value.Params.VibratoRateHz = float32(*point.VibratoDepthCents), 5
			}
			performed.Expressions = append(performed.Expressions, value)
		}
		sort.SliceStable(performed.Expressions, func(i, j int) bool {
			return performed.Expressions[i].Tick < performed.Expressions[j].Tick
		})
		performed.Expressions = collapsePerformedExpressions(performed.Expressions)
		trimPerformedExpressions(&performed)
		notes = append(notes, performed)
	}
	// Rapid same-pitch retriggers in one group (Group 0, or the same non-zero
	// group) routinely overlap by a tick or two in a played gesture. Walk in
	// onset order and truncate the preceding gate at the new onset instead of
	// rejecting the take. Distinct non-zero groups never truncate each other:
	// they are unison MPE members and validate as overlapping gates.
	sort.SliceStable(notes, func(i, j int) bool { return notes[i].Tick < notes[j].Tick })
	ordered := make([]seq.PerformedNote, 0, len(notes))
	for _, next := range notes {
		for i := 0; i < len(ordered); {
			prev := &ordered[i]
			if prev.Note != next.Note || !samePerformanceGroup(prev.Group, next.Group) || prev.EndTick <= next.Tick {
				i++
				continue
			}
			if prev.Tick < next.Tick {
				if prev.EndTick-next.Tick <= 2 || prev.EndTick == prev.Tick+1 {
					prev.EndTick = next.Tick
					trimPerformedExpressions(prev)
				}
				i++
				continue
			}
			// Same onset (or a previously nudged predecessor past this onset):
			// give the predecessor a one-tick gate and advance this note by
			// one tick when there is room inside the loop, preserving both
			// retriggers. Otherwise drop the predecessor (latest wins).
			target := prev.Tick + 1
			if target < length {
				prev.EndTick = target
				trimPerformedExpressions(prev)
				delta := target - next.Tick
				next.Tick = target
				if next.EndTick < next.Tick+1 {
					next.EndTick = next.Tick + 1
				}
				for j := range next.Expressions {
					next.Expressions[j].Tick -= delta
					if next.Expressions[j].Tick < 0 {
						next.Expressions[j].Tick = 0
					}
				}
				next.Expressions = collapsePerformedExpressions(next.Expressions)
				trimPerformedExpressions(&next)
				continue // recheck this predecessor at the advanced onset
			}
			ordered = append(ordered[:i], ordered[i+1:]...)
		}
		ordered = append(ordered, next)
	}
	performance.Notes = ordered
	if err := performance.Validate(); err != nil {
		return nil, err
	}
	return performance, nil
}

// samePerformanceGroup reports whether two performed notes share a pitch
// identity for overlap purposes: either is ungrouped, or both share a group.
func samePerformanceGroup(a, b uint16) bool { return a == 0 || b == 0 || a == b }

// collapsePerformedExpressions merges samples sharing one tick into a single
// strictly-ordered sample. A non-zero field in the later sample wins; a zero
// field is treated as unset/partial in an intra-tick burst and keeps the
// earlier non-zero transition, so partial bursts do not erase each other.
func collapsePerformedExpressions(points []seq.PerformedExpression) []seq.PerformedExpression {
	collapsed := points[:0]
	for _, point := range points {
		if last := len(collapsed) - 1; last >= 0 && collapsed[last].Tick == point.Tick {
			merged := collapsed[last].Params
			if point.Params.PitchCents != 0 {
				merged.PitchCents = point.Params.PitchCents
			}
			if point.Params.Pressure != 0 {
				merged.Pressure = point.Params.Pressure
			}
			if point.Params.Timbre != 0 {
				merged.Timbre = point.Params.Timbre
			}
			if point.Params.VibratoDepthCents != 0 || point.Params.VibratoRateHz != 0 {
				merged.VibratoDepthCents, merged.VibratoRateHz = point.Params.VibratoDepthCents, point.Params.VibratoRateHz
			}
			merged.Set = true
			collapsed[last].Params = merged
		} else {
			collapsed = append(collapsed, point)
		}
	}
	return collapsed
}

func trimPerformedExpressions(note *seq.PerformedNote) {
	duration := note.EndTick - note.Tick
	kept := note.Expressions[:0]
	for _, point := range note.Expressions {
		if point.Tick <= duration {
			kept = append(kept, point)
		}
	}
	note.Expressions = kept
}

// Unused patterns do not have a scene binding for compilation to validate.
// Recheck the compiler's compatible destinations after writing the take, so
// unsupported captured pitches, chords or expression cannot bypass that check.
func validateRecordedDestinations(ctx *Context, recordings []Recording) error {
	plan, err := ctx.CurrentPlan()
	if err != nil {
		return err
	}
	for _, recording := range recordings {
		valid := false
		for _, track := range plan.Tracks {
			if track.ID == recording.Track {
				valid = track.canRecordPattern(recording.Pattern)
				break
			}
		}
		if !valid {
			return fmt.Errorf("recorded pattern %q cannot play on track %q; choose a compatible sound or pattern", recording.Pattern, recording.Track)
		}
	}
	return nil
}

func activeTakeGroup(group TakeGroup) bool {
	for _, point := range group.Points {
		if point.PitchCents != 0 || point.Pressure != 0 || point.Timbre != .5 {
			return true
		}
	}
	return false
}

func validateTakeGroups(groups []TakeGroup) (int, error) {
	if len(groups) > seq.MaxPerformanceNotes {
		return 0, fmt.Errorf("a recording may contain at most 512 shared gesture lanes")
	}
	count := 0
	for _, group := range groups {
		if group.Kind != "" && group.Kind != "channel" {
			return 0, fmt.Errorf("unknown shared gesture lane kind")
		}
		if len(group.Points) == 0 {
			return 0, fmt.Errorf("shared gesture lanes need controller points")
		}
		if err := validateTakeExpression(TakeNote{EndTick: 1 << 60, Expressions: group.Points}); err != nil {
			return 0, err
		}
		for _, point := range group.Points {
			if point.Tick >= 1<<60 || point.VibratoDepthCents != nil {
				return 0, fmt.Errorf("shared gesture timing is invalid; vibrato belongs to the individual note")
			}
		}
		count += len(group.Points)
	}
	return count, nil
}

func replaceProjectPerformance(ctx *Context, id string, performance *seq.Performance, preserveTranspose bool) error {
	score, diagnostics, err := ctx.ParseProject()
	if err != nil {
		return err
	}
	if score == nil || hasErrors(diagnostics) {
		return fmt.Errorf("score must validate before keeping a performance")
	}
	var authored *notation.Pattern
	for i := range score.Patterns {
		if score.Patterns[i].Name == id {
			authored = &score.Patterns[i]
			break
		}
	}
	if authored == nil {
		return fmt.Errorf("unknown performed pattern %q", id)
	}
	file := authored.Position.File
	if file == "" {
		file = ctx.Options.Path
	}
	for _, source := range ctx.Options.Sources {
		if source.Path == file && source.Library != "" {
			return fmt.Errorf("copy library pattern %q into the project before keeping a performance", id)
		}
	}
	before, ok := ctx.FileSource(file)
	if !ok {
		return fmt.Errorf("authored source for pattern %q is unavailable", id)
	}
	at, err := Offset(before, file, authored.Position)
	if err != nil {
		return err
	}
	// One parse finds the declaration and its comments.
	document, err := notation.ParseDocument(before)
	if err != nil {
		return err
	}
	var target *gts.Node
	for i := 0; i < document.Root.NamedChildCount(); i++ {
		node := document.Root.NamedChild(i)
		if kind := document.Walker.Type(node); kind != "comment" && int(node.StartByte()) == at && declarationMatches(kind, "pattern") {
			target = node
			break
		}
	}
	if target == nil {
		return fmt.Errorf("performed pattern source no longer matches")
	}
	var replacement strings.Builder
	fmt.Fprintf(&replacement, "pattern %s performance length=%dticks", document.Walker.Text(document.Walker.Field(target, "name")), performance.LengthTicks)
	for _, attribute := range authored.Attrs {
		if attribute.Name == "slot" || attribute.Name == "seed" || preserveTranspose && attribute.Name == "transpose" {
			fmt.Fprintf(&replacement, " %s=%s", attribute.Name, attribute.Value)
		}
	}
	replacement.WriteString(" {\n")
	// Retain every authored comment when replacing the grid representation.
	var comments func(*gts.Node)
	comments = func(node *gts.Node) {
		if document.Walker.Type(node) == "comment" {
			replacement.WriteString("  " + strings.TrimRight(document.Walker.Text(node), "\r\n") + "\n")
			return
		}
		for i := 0; i < node.NamedChildCount(); i++ {
			comments(node.NamedChild(i))
		}
	}
	comments(target)
	for _, group := range performance.Groups {
		replacement.WriteString(notation.PerformedGroupSource(group))
	}
	for _, note := range performance.Notes {
		replacement.WriteString(notation.PerformedNoteSource(note, performance.Groups...))
	}
	replacement.WriteString("}")
	text := strings.ReplaceAll(replacement.String(), "\n", Newline(before))
	after, err := ReplaceSpan(before, file, Span{int(target.StartByte()), int(target.EndByte()), text, file})
	if err != nil {
		return err
	}
	ctx.Source, ctx.plan = stageProjectSource(ctx, file, before, after), nil
	return nil
}
