package edit

import (
	"fmt"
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
		group := seq.ControlGroup{Name: fmt.Sprintf("%s-%d", prefix, index+1)}
		for _, point := range captured.Points {
			value := seq.GroupPoint{Tick: max(0, point.Tick-origin), Value: expression.Controls{PitchCents: float32(point.PitchCents), Pressure: float32(point.Pressure), Timbre: float32(point.Timbre)}}
			if last := len(group.Points) - 1; last >= 0 && group.Points[last].Tick == value.Tick {
				group.Points[last] = value
			} else {
				group.Points = append(group.Points, value)
			}
		}
		performance.Groups = append(performance.Groups, group)
		groups[index+1] = uint16(len(performance.Groups))
	}
	for _, note := range recording.Notes {
		articulation, ok := expression.ParseArticulation(note.Articulation)
		if !ok {
			return nil, fmt.Errorf("choose sustain, legato, or staccato")
		}
		performed := seq.PerformedNote{Tick: note.Tick - origin, EndTick: max(note.EndTick, note.Tick+1) - origin, Note: uint8(note.Note), Velocity: uint8(note.Velocity), Group: groups[note.Group], Articulation: articulation}
		for _, point := range note.Expressions {
			value := seq.PerformedExpression{Tick: point.Tick - note.Tick, Params: seq.Expression{Set: true, PitchCents: float32(point.PitchCents), Pressure: float32(point.Pressure), Timbre: float32(point.Timbre)}}
			if point.VibratoDepthCents != nil && *point.VibratoDepthCents != 0 {
				value.Params.VibratoDepthCents, value.Params.VibratoRateHz = float32(*point.VibratoDepthCents), 5
			}
			if last := len(performed.Expressions) - 1; last >= 0 && performed.Expressions[last].Tick == value.Tick {
				performed.Expressions[last] = value
			} else {
				performed.Expressions = append(performed.Expressions, value)
			}
		}
		performance.Notes = append(performance.Notes, performed)
	}
	if err := performance.Validate(); err != nil {
		return nil, err
	}
	return performance, nil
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
