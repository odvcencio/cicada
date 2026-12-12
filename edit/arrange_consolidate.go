package edit

import (
	"bytes"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	gts "github.com/odvcencio/gotreesitter"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
)

// ConsolidatePlacements merges two or more contiguous pattern placements on the
// same track into one unified pattern and one placement, removing the original
// placements in one revision-checked Undo step.
//
// Example: {"kind":"consolidateplacements","placements":["intro","verse"]}
// Example: {"kind":"consolidateplacements","placements":["intro","verse"],"name":"intro-verse"}
type ConsolidatePlacements struct {
	Placements []string `json:"placements" cicada:"required"` // two or more contiguous placement names on one track
	Name       string   `json:"name,omitempty"`               // optional name for the unified pattern
}

func (ConsolidatePlacements) Kind() string { return "consolidateplacements" }

func init() {
	Register("consolidateplacements", func() Intent { return &ConsolidatePlacements{} })
	Handle("consolidateplacements", consolidatePlacements)
}

func consolidatePlacements(ctx *Context, intent Intent) error {
	in := intent.(*ConsolidatePlacements)
	if len(in.Placements) < 2 {
		return refuse("invalid_selection", "placements", "select at least two contiguous placements to consolidate")
	}
	source, file, err := arrangementFile(ctx)
	if err != nil {
		return err
	}
	score, ds, err := ctx.ParseProject()
	if err != nil {
		return err
	}
	if score == nil || hasErrors(ds) {
		return refuse("score_invalid", "", "score must validate before consolidating placements")
	}
	plan, err := ctx.CurrentPlan()
	if err != nil {
		return err
	}
	placementsByID := make(map[string]Placement, len(plan.Placements))
	for _, p := range plan.Placements {
		placementsByID[p.ID] = p
	}
	patternsByID := make(map[string]Pattern, len(plan.Patterns))
	for _, pat := range plan.Patterns {
		patternsByID[pat.ID] = pat
	}
	sourcePatterns := make(map[string]notation.Pattern, len(score.Patterns))
	for _, pat := range score.Patterns {
		sourcePatterns[pat.Name] = pat
	}
	tracks := make(map[string]string, len(plan.Tracks))
	for _, t := range plan.Tracks {
		tracks[t.ID] = t.Kind
	}

	seen := make(map[string]bool, len(in.Placements))
	selected := make([]Placement, 0, len(in.Placements))
	trackID := ""
	for _, id := range in.Placements {
		p, ok := placementsByID[id]
		if !ok {
			return refuse("unknown_placement", "placements", "placement %q is missing from the arrangement", id)
		}
		if seen[id] {
			return refuse("duplicate_placement", "placements", "placement %q is selected more than once", id)
		}
		seen[id] = true
		if trackID == "" {
			trackID = p.Track
		} else if p.Track != trackID {
			return refuse("different_tracks", "placements", "consolidate requires placements on the same track (%s vs %s)", trackID, p.Track)
		}
		if tracks[trackID] == "audio" {
			return refuse("audio_unsupported", "placements", "audio clip placements cannot be consolidated into a pattern")
		}
		if _, ok := patternsByID[p.Content]; !ok {
			return refuse("audio_unsupported", "placements", "placement %q does not reference a pattern", id)
		}
		selected = append(selected, p)
	}
	sort.Slice(selected, func(i, j int) bool {
		if selected[i].AtTick != selected[j].AtTick {
			return selected[i].AtTick < selected[j].AtTick
		}
		return selected[i].ID < selected[j].ID
	})
	for i := 1; i < len(selected); i++ {
		prev := selected[i-1]
		curr := selected[i]
		if prev.AtTick+prev.LengthTicks != curr.AtTick {
			return refuse("non_contiguous", "placements", "selected placements on %s must be contiguous (gap or overlap between %s and %s)", trackID, prev.ID, curr.ID)
		}
	}

	startTick := selected[0].AtTick
	endTick := selected[len(selected)-1].AtTick + selected[len(selected)-1].LengthTicks
	totalTicks := endTick - startTick

	patternNameChoice := strings.TrimSpace(in.Name)
	if patternNameChoice != "" {
		if err := patternCopyName(plan, patternNameChoice); err != nil {
			return refuse("invalid_name", "name", "%s", err.Error())
		}
	} else {
		patternNameChoice = boundedName(trackID+"-consolidated", func(name string) bool {
			return plan.Names[name] || bytes.Contains(ctx.Source, []byte(name))
		})
	}

	declText, err := consolidatedPatternDecl(score, plan, patternsByID, sourcePatterns, trackID, patternNameChoice, selected, startTick, totalTicks)
	if err != nil {
		return err
	}
	if decls, parseErr := textDeclarations([]byte(declText)); parseErr != nil || len(decls) != 1 || !declarationMatches(decls[0].kind, "pattern") {
		return fmt.Errorf("consolidated pattern could not be parsed: %v", parseErr)
	}

	keepID := selected[0].ID
	removeIDs := make(map[string]bool, len(selected)-1)
	for _, p := range selected[1:] {
		removeIDs[p.ID] = true
	}

	st := newStaged(ctx)
	entryUpdated := appendPatternCopy(ctx.Source, declText)
	st.set(ctx.Options.Path, entryUpdated)

	arrSource := st.source(file)
	arrUpdated, err := patchConsolidatedArrange(ctx.MeterMap(), arrSource, file, keepID, patternNameChoice, totalTicks, removeIDs)
	if err != nil {
		return err
	}
	st.set(file, arrUpdated)

	diag, err := stagedDiagnostics(st)
	if err != nil {
		return err
	}
	if errs := errorsOf(diag); len(errs) > 0 {
		return fmt.Errorf("consolidated score is invalid: %s", diagnosticText(ctx, errs[0]))
	}

	if ctx.Options.RenderCheck != nil {
		check, err := renderCheckFor(ctx)
		if err != nil {
			return err
		}
		if file == ctx.Options.Path {
			same, err := ctx.compareRenders("ConsolidatePlacements", check, ctx.Source, st.source(ctx.Options.Path))
			if err != nil {
				return err
			}
			if !same {
				return &RefusalError{Intent: "ConsolidatePlacements", Cause: "consolidating these placements changes the rendered song"}
			}
		} else {
			same, err := ctx.compareSourceRenders("ConsolidatePlacements", check, file, source, arrUpdated)
			if err != nil {
				return err
			}
			if !same {
				return &RefusalError{Intent: "ConsolidatePlacements", Cause: "consolidating these placements changes the rendered song"}
			}
		}
	}

	st.commit()
	ctx.SetLabel(fmt.Sprintf("Consolidated %d placements into %s", len(selected), patternNameChoice))
	ctx.Respond("pattern", patternNameChoice)
	ctx.Respond("placement", keepID)
	return nil
}

func patternAttr(sp notation.Pattern, name string) (string, bool) {
	for _, a := range sp.Attrs {
		if a.Name == name {
			return a.Value, true
		}
	}
	return "", false
}

func consolidatedPatternDecl(
	score *notation.Score,
	plan *Plan,
	patternsByID map[string]Pattern,
	sourcePatterns map[string]notation.Pattern,
	trackID, newName string,
	selected []Placement,
	startTick, totalTicks int64,
) (string, error) {
	for _, place := range selected {
		if sp, ok := sourcePatterns[place.Content]; ok {
			for _, attr := range sp.Attrs {
				if _, _, feel := notation.FeelAttr(attr.Name); feel {
					return "", refuse("feel_unsupported", "placements", "pattern %s uses nudge or lane swing, which consolidate does not carry", sp.Name)
				}
			}
		}
	}
	firstPat := patternsByID[selected[0].Content]
	canStep := true
	stepTicks := firstPat.StepTicksOrDefault()
	kind := firstPat.Kind
	var swing, gate, humanize string
	if sp, ok := sourcePatterns[firstPat.ID]; ok {
		if v, ok := patternAttr(sp, "swing"); ok {
			swing = v
		}
		if v, ok := patternAttr(sp, "gate"); ok {
			gate = v
		}
		if v, ok := patternAttr(sp, "humanize"); ok {
			humanize = v
		}
	}
	for _, place := range selected {
		pat := patternsByID[place.Content]
		if pat.Performance != nil || pat.Kind != kind || pat.StepTicksOrDefault() != stepTicks ||
			len(pat.Expression) > 0 || place.LengthTicks%stepTicks != 0 {
			canStep = false
			break
		}
		if sp, ok := sourcePatterns[pat.ID]; ok {
			var pSwing, pGate, pHumanize string
			if v, ok := patternAttr(sp, "swing"); ok {
				pSwing = v
			}
			if v, ok := patternAttr(sp, "gate"); ok {
				pGate = v
			}
			if v, ok := patternAttr(sp, "humanize"); ok {
				pHumanize = v
			}
			if pSwing != swing || pGate != gate || pHumanize != humanize {
				canStep = false
				break
			}
		}
	}
	if canStep {
		totalSteps := totalTicks / stepTicks
		if totalSteps >= 1 && totalSteps <= 64 {
			if decl, err := buildStepPatternDecl(newName, kind, stepTicks, swing, gate, humanize, totalSteps, patternsByID, selected); err == nil {
				return decl, nil
			} else if kind == "drums" {
				return "", err
			}
		} else if kind == "drums" {
			return "", refuse("too_long", "placements", "consolidated drum pattern requires %d steps (max 64); select fewer clips", totalSteps)
		}
	}
	if kind == "drums" || isDrumTrack(score, trackID) {
		return "", refuse("too_long", "placements", "consolidated drum pattern exceeds 64 steps or uses mismatched step timing")
	}
	return buildPerformancePatternDecl(newName, patternsByID, sourcePatterns, selected, startTick, totalTicks)
}

func isDrumTrack(score *notation.Score, trackID string) bool {
	for _, t := range score.Tracks {
		if t.Name == trackID {
			if t.Kind == "drums" {
				return true
			}
			for _, kit := range score.Kits {
				if kit.Name == t.Kind {
					return true
				}
			}
		}
	}
	return false
}

func buildStepPatternDecl(
	name, kind string,
	stepTicks int64,
	swing, gate, humanize string,
	totalSteps int64,
	patternsByID map[string]Pattern,
	selected []Placement,
) (string, error) {
	var out strings.Builder
	out.WriteString("pattern " + name)
	if kind == "drums" || kind == "acid" || kind == "notes" {
		out.WriteString(" " + kind)
	}
	out.WriteString(" {\n")
	if stepTicks != seq.TicksPerStep {
		out.WriteString("  step = " + strconv.FormatInt(stepTicks, 10) + "/3840\n")
	}
	if swing != "" {
		out.WriteString("  swing = " + swing + "\n")
	}
	if gate != "" {
		out.WriteString("  gate = " + gate + "\n")
	}
	if humanize != "" {
		out.WriteString("  humanize = " + humanize + "\n")
	}
	if kind == "drums" {
		laneSet := map[string]bool{}
		for _, place := range selected {
			for lane := range patternsByID[place.Content].Lanes {
				laneSet[lane] = true
			}
		}
		var lanes []string
		for lane := range laneSet {
			lanes = append(lanes, lane)
		}
		sort.Strings(lanes)
		if len(lanes) == 0 {
			return "", refuse("empty_pattern", "placements", "selected drum placements contain no drum lanes")
		}
		for _, lane := range lanes {
			var hits []string
			for _, place := range selected {
				pat := patternsByID[place.Content]
				count := int(place.LengthTicks / stepTicks)
				laneSteps := pat.Lanes[lane]
				for s := 0; s < count; s++ {
					var step *Step
					if len(laneSteps) > 0 {
						step = laneSteps[s%len(laneSteps)]
					}
					tok, err := consolidatedDrumToken(step)
					if err != nil {
						return "", err
					}
					hits = append(hits, tok)
				}
			}
			out.WriteString("  " + lane + ": " + notation.FormatDrumHits(hits) + "\n")
		}
		out.WriteByte('}')
		return out.String(), nil
	}

	notes := make([]string, 0, totalSteps)
	velocities := make([]string, 0, totalSteps)
	needsVelocity := false
	for _, place := range selected {
		pat := patternsByID[place.Content]
		count := int(place.LengthTicks / stepTicks)
		if len(pat.Data) == 0 {
			for s := 0; s < count; s++ {
				notes = append(notes, ".")
				velocities = append(velocities, "100")
			}
			continue
		}
		for s := 0; s < count; s++ {
			step := pat.Data[s%len(pat.Data)]
			tok, err := consolidatedNoteToken(step, int(pat.Transpose))
			if err != nil {
				return "", err
			}
			notes = append(notes, tok)
			vel := 100
			if step != nil && step.Velocity > 0 {
				vel = int(step.Velocity)
			}
			if vel != 100 {
				needsVelocity = true
			}
			velocities = append(velocities, strconv.Itoa(vel))
		}
	}
	out.WriteString("  " + strings.Join(notes, " ") + "\n")
	if needsVelocity {
		out.WriteString("  velocity: " + strings.Join(velocities, " ") + "\n")
	}
	out.WriteByte('}')
	return out.String(), nil
}

func consolidatedNoteToken(step *Step, transpose int) (string, error) {
	if step == nil {
		return ".", nil
	}
	if step.Tie {
		return "-", nil
	}
	clampPitch := func(p int) (uint8, error) {
		if p < 0 || p > 127 {
			return 0, refuse("pitch_range", "placements", "transposed pitch %d is out of MIDI range", p)
		}
		return uint8(p), nil
	}
	var text string
	if len(step.Notes) > 0 {
		pitches := make([]string, len(step.Notes))
		for i, n := range step.Notes {
			p, err := clampPitch(n + transpose)
			if err != nil {
				return "", err
			}
			pitches[i] = consolidatedAbsolutePitch(p)
		}
		text = "[" + strings.Join(pitches, " ") + "]"
	} else {
		p, err := clampPitch(int(step.Note) + transpose)
		if err != nil {
			return "", err
		}
		text = consolidatedAbsolutePitch(p)
	}
	if step.Accent {
		text += "^"
	}
	if step.Slide {
		text += "~"
	}
	if step.Ratchet > 1 {
		text += "*" + strconv.Itoa(int(step.Ratchet))
	}
	if step.Probability > 0 && step.Probability != 100 {
		text += "?" + strconv.Itoa(int(step.Probability))
	}
	return text, nil
}

func consolidatedDrumToken(step *Step) (string, error) {
	if step == nil {
		return ".", nil
	}
	text := "x"
	if step.Accent && step.Velocity == 127 {
		text = "X"
	} else if step.Velocity != 100 && step.Velocity > 0 {
		if !step.Accent && step.Velocity%14 == 0 && step.Velocity >= 14 && step.Velocity <= 126 {
			text += strconv.Itoa(int(step.Velocity / 14))
		} else {
			return "", fmt.Errorf("drum velocity %d cannot be spelled in step notation", step.Velocity)
		}
	}
	if step.Ratchet > 1 {
		text += "*" + strconv.Itoa(int(step.Ratchet))
	}
	if step.Probability > 0 && step.Probability != 100 {
		text += "?" + strconv.Itoa(int(step.Probability))
	}
	return text, nil
}

var consolidatedPitchNames = [12]string{"c", "cs", "d", "ds", "e", "f", "fs", "g", "gs", "a", "as", "b"}

func consolidatedAbsolutePitch(note uint8) string {
	pc := consolidatedPitchNames[note%12]
	octave := int(note)/12 - 1
	if octave < 0 {
		return pc + "0" + strings.Repeat(",", -octave)
	}
	if octave > 6 {
		return pc + "6" + strings.Repeat("'", octave-6)
	}
	return pc + strconv.Itoa(octave)
}

func buildPerformancePatternDecl(
	name string,
	patternsByID map[string]Pattern,
	sourcePatterns map[string]notation.Pattern,
	selected []Placement,
	startTick, totalTicks int64,
) (string, error) {
	perf := seq.Performance{LengthTicks: totalTicks}
	for _, place := range selected {
		pat := patternsByID[place.Content]
		offset := place.AtTick - startTick
		if pat.Performance != nil {
			if len(pat.Performance.Groups) > 0 {
				return "", refuse("shared_gestures", "placements", "pattern %s uses shared gestures that cannot be consolidated", pat.ID)
			}
			unit := pat.Performance.LengthTicks
			if unit <= 0 {
				continue
			}
			for base := int64(0); base < place.LengthTicks; base += unit {
				for _, note := range pat.Performance.Notes {
					at, off := base+note.Tick, base+note.EndTick
					if at >= place.LengthTicks || off <= 0 {
						continue
					}
					n := note
					n.Tick = offset + max(int64(0), at)
					n.EndTick = offset + min(place.LengthTicks, off)
					if n.EndTick <= n.Tick {
						continue
					}
					pitched := int(n.Note) + int(pat.Transpose)
					if pitched < 0 || pitched > 127 {
						return "", refuse("pitch_range", "placements", "transposed pitch %d is out of MIDI range", pitched)
					}
					n.Note = uint8(pitched)
					n.Group = 0
					for i, pt := range n.Expressions {
						if pt.Tick > n.EndTick-n.Tick {
							n.Expressions = n.Expressions[:i]
							break
						}
					}
					perf.Notes = append(perf.Notes, n)
				}
			}
			continue
		}
		// Materialize step pattern into performed notes across the placement length.
		gate := int64(55)
		if sp, ok := sourcePatterns[pat.ID]; ok {
			if p, ok := patternAttr(sp, "gate"); ok {
				if v, err := strconv.ParseInt(strings.TrimSuffix(p, "%"), 10, 64); err == nil && v >= 10 && v <= 100 {
					gate = v
				}
			}
		}
		stepTicks := pat.StepTicksOrDefault()
		if len(pat.Data) == 0 || stepTicks <= 0 {
			continue
		}
		count := int((place.LengthTicks + stepTicks - 1) / stepTicks)
		for s := 0; s < count; {
			step := pat.Data[s%len(pat.Data)]
			if step == nil || step.Tie {
				s++
				continue
			}
			ties := 0
			for s+ties+1 < count {
				next := pat.Data[(s+ties+1)%len(pat.Data)]
				if next == nil || !next.Tie {
					break
				}
				ties++
			}
			noteStart := int64(s) * stepTicks
			if noteStart >= place.LengthTicks {
				break
			}
			spanTicks := int64(ties+1) * stepTicks
			dur := spanTicks * gate / 100
			if ties > 0 {
				dur = int64(ties)*stepTicks + stepTicks*gate/100
			}
			dur = max(int64(1), dur)
			noteEnd := min(place.LengthTicks, noteStart+dur)
			if noteEnd <= noteStart {
				s += ties + 1
				continue
			}
			vel := step.Velocity
			if vel == 0 {
				vel = 100
			}
			if step.Accent && vel < 127 {
				vel = min(127, uint8(int(vel)+27))
			}
			pitches := step.Notes
			if len(pitches) == 0 {
				pitches = []int{int(step.Note)}
			}
			for _, rawPitch := range pitches {
				pitched := rawPitch + int(pat.Transpose)
				if pitched < 0 || pitched > 127 {
					return "", refuse("pitch_range", "placements", "transposed pitch %d is out of MIDI range", pitched)
				}
				perf.Notes = append(perf.Notes, seq.PerformedNote{
					Tick:     offset + noteStart,
					EndTick:  offset + noteEnd,
					Note:     uint8(pitched),
					Velocity: vel,
				})
			}
			s += ties + 1
		}
	}
	if len(perf.Notes) == 0 {
		return "", refuse("empty_pattern", "placements", "selected placements contain no notes to consolidate into a performance pattern")
	}
	if len(perf.Notes) > seq.MaxPerformanceNotes {
		return "", refuse("too_many_notes", "placements", "consolidated pattern has %d notes (max %d); select fewer placements", len(perf.Notes), seq.MaxPerformanceNotes)
	}
	sort.Slice(perf.Notes, func(i, j int) bool {
		if perf.Notes[i].Tick != perf.Notes[j].Tick {
			return perf.Notes[i].Tick < perf.Notes[j].Tick
		}
		return perf.Notes[i].Note < perf.Notes[j].Note
	})
	if err := perf.Validate(); err != nil {
		return "", refuse("invalid_performance", "placements", "consolidated notes are invalid: %s", err.Error())
	}
	var text strings.Builder
	fmt.Fprintf(&text, "pattern %s performance length=%dticks {\n", name, perf.LengthTicks)
	for _, note := range perf.Notes {
		text.WriteString(notation.PerformedNoteSource(note))
	}
	text.WriteByte('}')
	return text.String(), nil
}

func patchConsolidatedArrange(
	meterMap seq.MeterMap,
	source []byte,
	file string,
	keepID, newPattern string,
	totalTicks int64,
	removeIDs map[string]bool,
) ([]byte, error) {
	root, walker, err := notation.ParseTree(source)
	if err != nil {
		return nil, err
	}
	var arrange *gts.Node
	for i := 0; i < root.NamedChildCount(); i++ {
		child := root.NamedChild(i)
		if walker.Type(child) == "arrange_decl" {
			arrange = child
			break
		}
	}
	if arrange == nil {
		return nil, fmt.Errorf("arrangement block not found")
	}
	var spans []Span
	updatedKeep := false
	removed := 0
	for i := 0; i < arrange.NamedChildCount(); i++ {
		decl := arrange.NamedChild(i)
		if walker.Type(decl) != "place_decl" {
			continue
		}
		id := walker.Text(walker.Field(decl, "name"))
		if id == keepID {
			var atTick int64
			// Read start tick for length formatting.
			for j := 0; j < decl.NamedChildCount(); j++ {
				param := decl.NamedChild(j)
				if walker.Type(param) == "param_decl" && walker.Text(walker.Field(param, "name")) == "at" {
					if t, err := notation.MusicalTicks(meterMap, walker.Text(walker.Field(param, "value")), true); err == nil {
						atTick = t
					}
				}
			}
			content := walker.Field(decl, "content")
			if content == nil {
				return nil, fmt.Errorf("placement %q has no pattern field", keepID)
			}
			spans = append(spans, Span{int(content.StartByte()), int(content.EndByte()), newPattern, file})
			lenText := FormatLength(meterMap, atTick, totalTicks)
			foundLen := false
			for j := 0; j < decl.NamedChildCount(); j++ {
				param := decl.NamedChild(j)
				if walker.Type(param) == "param_decl" && walker.Text(walker.Field(param, "name")) == "length" {
					val := walker.Field(param, "value")
					spans = append(spans, Span{int(val.StartByte()), int(val.EndByte()), lenText, file})
					foundLen = true
					break
				}
			}
			if !foundLen {
				return nil, fmt.Errorf("placement %q has no length field", keepID)
			}
			updatedKeep = true
			continue
		}
		if removeIDs[id] {
			start, end := int(decl.StartByte()), int(decl.EndByte())
			lineStart := bytes.LastIndexByte(source[:start], '\n') + 1
			lineEnd := end
			for lineEnd < len(source) && source[lineEnd] != '\n' {
				lineEnd++
			}
			if len(bytes.TrimSpace(source[lineStart:start])) == 0 && len(bytes.TrimSpace(source[end:lineEnd])) == 0 {
				start = attachedCommentStart(source, start, int(arrange.StartByte()))
				if lineEnd < len(source) {
					lineEnd++
				}
				end = lineEnd
			}
			spans = append(spans, Span{start, end, "", file})
			removed++
		}
	}
	if !updatedKeep || removed != len(removeIDs) {
		return nil, fmt.Errorf("selected placements could not be located in arrange")
	}
	// Ensure spans are sorted and non-overlapping before PatchSpans.
	slices.SortFunc(spans, func(a, b Span) int { return a.Start - b.Start })
	return PatchSpans(source, file, spans)
}
