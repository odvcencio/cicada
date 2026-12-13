package edit

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel/seq"

	gts "github.com/odvcencio/gotreesitter"
	"m31labs.dev/cicada/notation"
)

// SetAutomationPoint adds or edits one point of a parameter's automation lane
// (an `automate <path> { ... }` block). OldAt names the point being moved; it
// is empty for a new point. Shape is linear, step, smooth, exponential or
// curve and defaults to linear; Curve is the tension and only applies to curve.
// Shape controls the incoming segment, the one ending at this point, not the
// one starting there: with points at @1.1.1, @2.1.1 and @3.1.1, step on the
// @2.1.1 point holds the @1.1.1 value until @2.1.1, and the segment from
// @2.1.1 to @3.1.1 keeps the @3.1.1 point's shape.
// A lane that does not exist yet is created. A send lane is
// param:<track>.send.delay or param:<track>.send.reverb, or
// param:<track>.send.<name> with the declared name of the delay, tape or
// reverb effect. Its points are all in dB (-60dB to 0dB, or off for silence),
// and then the lane ramps in dB, or all linear gains from 0 to 1, and then it
// ramps in gain.
//
// Example: {"kind":"setautomationpoint","entity":"param:bass.cutoff","at":"@4.1.1","value":"2kHz","shape":"smooth"}
// Example: {"kind":"setautomationpoint","entity":"param:bass.cutoff","at":"@4.1.1","value":"2kHz","shape":"linear"}
// Example: {"kind":"setautomationpoint","entity":"param:bass.cutoff","at":"@4.1.1","value":"2kHz","shape":"step"}
// Example: {"kind":"setautomationpoint","entity":"param:bass.cutoff","at":"@4.1.1","value":"2kHz","shape":"exponential"}
// Example: {"kind":"setautomationpoint","entity":"param:bass.cutoff","at":"@4.1.1","value":"2kHz","shape":"curve","curve":2}
type SetAutomationPoint struct {
	Entity EntityID `json:"entity" cicada:"required"`                                                // the parameter, as param:<owner>.<field>
	OldAt  string   `json:"oldat,omitempty"`                                                         // the position of the point to move, such as "@3.1.1"
	At     string   `json:"at" cicada:"required"`                                                    // the point's position, such as "@4.1.1" (bar.beat.step)
	Value  string   `json:"value" cicada:"required"`                                                 // the value with its unit, such as "2kHz" or "-6dB"
	Shape  string   `json:"shape,omitempty" values:"automation-shape" cicada:"selects" when:"curve"` // shape of the incoming segment, from the previous point to this point
	Curve  float64  `json:"curve,omitempty"`                                                         // tension −8 to 8, for shape curve
}

func (SetAutomationPoint) Kind() string { return "setautomationpoint" }

// automationShapes are the shapes SetAutomationPoint accepts.
var automationShapes = valueList("automation-shape", "linear", "step", "smooth", "exponential", "curve")

// RemoveAutomationPoint removes the point at At (or at OldAt when given) and
// removes the lane when it was the lane's last point.
//
// Example: {"kind":"removeautomationpoint","entity":"param:bass.cutoff","at":"@3.1.1"}
type RemoveAutomationPoint struct {
	Entity EntityID `json:"entity" cicada:"required"` // the parameter, as param:<owner>.<field>
	OldAt  string   `json:"oldat,omitempty"`          // the point's position, when it differs from at
	At     string   `json:"at" cicada:"required"`     // the point's position, such as "@3.1.1"
	Shape  string   `json:"shape,omitempty"`          // ignored; kept so a removal can carry the point it removes
	Curve  float64  `json:"curve,omitempty"`          // ignored, as shape
}

func (RemoveAutomationPoint) Kind() string { return "removeautomationpoint" }

// AutomationPointSpec is one point of a SpliceAutomationLane. Shape is
// linear, step, smooth, exponential or curve and defaults to linear; Curve
// is the tension and only applies to curve. Shape controls the incoming
// segment, the one ending at this point, not the one starting there.
type AutomationPointSpec struct {
	At     string  `json:"at" cicada:"required"`                                                    // the point's position, such as "@4.1.1" (bar.beat.step)
	Value  string  `json:"value" cicada:"required"`                                                 // the value with its unit, such as "2kHz" or "-6dB"
	Shape  string  `json:"shape,omitempty" values:"automation-shape" cicada:"selects" when:"curve"` // shape of the incoming segment, from the previous point to this point
	Curve  float64 `json:"curve,omitempty"`                                                         // tension -8 to 8, for shape curve
}

// SpliceAutomationLane splices points into a parameter's automation lane
// (an `automate <path> { ... }` block) in one edit. Without Replace, the
// points replace the existing points in [StartAt, EndAt]; when neither is
// given and Points is given, the window is the span of Points. Points before
// and after the window are kept in their authored form. With Replace, the
// lane's points become exactly Points. Existing recall lines at or after the
// merged lane's first point are kept unless Recalls is given, which replaces
// them. When the merged lane has no points, its automate block is removed.
// A lane that does not exist yet is created when the merged lane has points.
//
// Example: {"kind":"spliceautomationlane","entity":"param:bass.cutoff","start_at":"@2.1.1","end_at":"@4.1.1","points":[{"at":"@2.1.1","value":"900Hz","shape":"smooth"},{"at":"@4.1.1","value":"2kHz","shape":"smooth"}]}
// Example: {"kind":"spliceautomationlane","entity":"param:bass.cutoff","start_at":"@2.1.1","end_at":"@4.1.1","points":[{"at":"@2.1.1","value":"900Hz","shape":"linear"},{"at":"@4.1.1","value":"2kHz","shape":"linear"}]}
// Example: {"kind":"spliceautomationlane","entity":"param:bass.cutoff","start_at":"@2.1.1","end_at":"@4.1.1","points":[{"at":"@2.1.1","value":"900Hz","shape":"step"},{"at":"@4.1.1","value":"2kHz","shape":"step"}]}
// Example: {"kind":"spliceautomationlane","entity":"param:bass.cutoff","start_at":"@2.1.1","end_at":"@4.1.1","points":[{"at":"@2.1.1","value":"900Hz","shape":"exponential"},{"at":"@4.1.1","value":"2kHz","shape":"exponential"}]}
// Example: {"kind":"spliceautomationlane","entity":"param:bass.cutoff","start_at":"@2.1.1","end_at":"@4.1.1","points":[{"at":"@2.1.1","value":"900Hz","shape":"curve","curve":2},{"at":"@4.1.1","value":"2kHz","shape":"curve","curve":2}]}
type SpliceAutomationLane struct {
	Entity  EntityID              `json:"entity" cicada:"required"`      // the parameter, as param:<owner>.<field>
	StartAt string                `json:"start_at,omitempty"`            // window start, such as "@2.1.1"; defaults to the first point or the song start
	EndAt   string                `json:"end_at,omitempty"`              // window end, such as "@4.1.1"; defaults to the last point or the song end
	Replace bool                  `json:"replace,omitempty"`             // replace every point of the lane with Points, ignoring the window
	Points  []AutomationPointSpec `json:"points,omitempty"`              // the points to splice in, in increasing position order
	Recalls []string              `json:"recalls,omitempty"`             // replacement recall positions, such as "@3.1.1"; omitted keeps existing recalls
}

func (SpliceAutomationLane) Kind() string { return "spliceautomationlane" }

func init() {
	Register("setautomationpoint", func() Intent { return &SetAutomationPoint{} })
	Register("removeautomationpoint", func() Intent { return &RemoveAutomationPoint{} })
	Register("spliceautomationlane", func() Intent { return &SpliceAutomationLane{} })
	Handle("setautomationpoint", editAutomationPoint)
	Handle("removeautomationpoint", editAutomationPoint)
	Handle("spliceautomationlane", editSpliceAutomationLane)
}

type automationPoint struct {
	oldAt, at, value, shape string
	curve                   float64
}

func editAutomationPoint(ctx *Context, intent Intent) error {
	var entity EntityID
	var point automationPoint
	remove := false
	switch in := intent.(type) {
	case *SetAutomationPoint:
		entity, point = in.Entity, automationPoint{in.OldAt, in.At, in.Value, in.Shape, in.Curve}
	case *RemoveAutomationPoint:
		entity, point, remove = in.Entity, automationPoint{in.OldAt, in.At, "", in.Shape, in.Curve}, true
	}
	if ctx.Options.CaptureGuard != nil {
		if err := ctx.Options.CaptureGuard(); err != nil {
			return err
		}
	}
	if _, err := ParseEntityID(string(entity)); err != nil {
		return entityError(err)
	}
	if entity.Kind() != KindParam {
		return entityError(fmt.Errorf("automation points need a param entity, got %q", entity))
	}
	updated, err := automationPointSource(ctx, entity.Name(), point, remove)
	if err != nil {
		return err
	}
	ctx.Source, ctx.plan = updated, nil
	action := "set"
	if remove {
		action = "removed"
	}
	ctx.SetLabel(fmt.Sprintf("Automation · %s point %s %s", entity.Name(), point.at, action))
	return nil
}

// automationPointSource edits one authored point; comments and all other
// declarations keep their bytes. It ports curvePointSource.
func automationPointSource(ctx *Context, path string, point automationPoint, remove bool) ([]byte, error) {
	source, file := ctx.Source, ctx.Options.Path
	score, ds, err := ctx.ParseProject()
	if err != nil {
		return nil, err
	}
	if score == nil || hasErrors(ds) {
		return nil, fmt.Errorf("score must validate before editing automation")
	}

	plan, err := ctx.CurrentPlan()
	if err != nil || plan == nil || plan.ResolveParam == nil {
		return nil, fmt.Errorf("score parameters must validate before editing automation")
	}
	samePath := func(a, b string) bool { return a == b || plan.SameParameterPath != nil && plan.SameParameterPath(a, b) }
	for _, lane := range score.Automation {
		if samePath(lane.Path, path) {
			file = lane.Position.File
			if file == "" {
				file = ctx.Options.Path
			}
			var supplied bool
			source, supplied = ctx.FileSource(file)
			if !supplied {
				return nil, fmt.Errorf("automation %s is outside the editable project sources", path)
			}
			break
		}
	}
	patch := func(span Span) ([]byte, error) {
		after, err := ReplaceSpan(source, file, span)
		if err != nil {
			return nil, err
		}
		return stageProjectSource(ctx, file, source, after), nil
	}

	resolved, err := plan.ResolveParam(path)
	if err != nil {
		return nil, err
	}
	d := resolved.Descriptor
	if !d.Live || !d.Automatable || d.Curve == "toggle" || d.Unit == "enum" {
		return nil, fmt.Errorf("%s has no continuous numeric automation", path)
	}
	tick, text, err := formatAutomationPointLine(ctx, d, point, remove)
	if err != nil {
		return nil, err
	}
	old := tick
	if point.oldAt != "" {
		old, err = notation.MusicalTicks(ctx.MeterMap(), point.oldAt, true)
		if err != nil {
			return nil, err
		}
	}
	root, w, err := notation.ParseTree(source)
	if err != nil {
		return nil, err
	}
	var lane *gts.Node
	for i := 0; i < root.NamedChildCount(); i++ {
		n := root.NamedChild(i)
		if w.Type(n) == "automate_decl" && samePath(w.Text(w.Field(n, "path")), path) {
			lane = n
			break
		}
	}
	nl := Newline(source)
	if lane == nil {
		if remove || point.oldAt != "" {
			return nil, fmt.Errorf("automation point no longer exists")
		}
		after := append(append([]byte(nil), source...), []byte(nl+"automate "+path+" {"+nl+"  "+text+nl+"}"+nl)...)
		return stageProjectSource(ctx, file, source, after), nil
	}
	var found *gts.Node
	count := 0
	insert := int(lane.EndByte()) - 1
	for i := 0; i < lane.NamedChildCount(); i++ {
		n := lane.NamedChild(i)
		if w.Type(n) != "automation_point" {
			continue
		}
		count++
		at, e := notation.MusicalTicks(ctx.MeterMap(), w.Text(w.Field(n, "at")), true)
		if e != nil {
			return nil, e
		}
		if at == old {
			found = n
		}
		if at == tick && old != tick {
			return nil, fmt.Errorf("another automation point already occupies that position")
		}
		if at > tick && insert == int(lane.EndByte())-1 {
			insert = int(n.StartByte())
		}
	}
	if found != nil {
		if remove {
			if count == 1 {
				return patch(Span{int(lane.StartByte()), int(lane.EndByte()), "", file})
			}
			return patch(Span{int(found.StartByte()), int(found.EndByte()), "", file})
		}
		// Moving across neighbors is rejected by project validation; dragging in
		// Session clamps between them and keeps the lane's authored order.
		return patch(Span{int(found.StartByte()), int(found.EndByte()), text, file})
	}
	if remove || point.oldAt != "" {
		return nil, fmt.Errorf("automation point no longer exists")
	}
	return patch(Span{insert, insert, "  " + text + nl, file})
}

// formatAutomationPointLine validates one point's position, shape, curve
// tension and value literal against its descriptor, and renders its source
// line without leading indentation. A point with an empty value (a removal)
// validates position, shape and curve and renders no line.
func formatAutomationPointLine(ctx *Context, d paramdefs.Descriptor, point automationPoint, skipValue bool) (int64, string, error) {
	tick, err := notation.MusicalTicks(ctx.MeterMap(), point.at, true)
	if err != nil || tick < 0 || tick%240 != 0 {
		return 0, "", fmt.Errorf("choose a sixteenth-note position within the song")
	}
	if plan, perr := ctx.CurrentPlan(); perr == nil && plan != nil && tick > arrangementEnd(ctx.MeterMap(), plan) {
		return 0, "", fmt.Errorf("choose a sixteenth-note position within the song")
	}
	shape := point.shape
	if shape == "" {
		shape = "linear"
	}
	if !containsString(automationShapes, shape) {
		return 0, "", fmt.Errorf("choose linear, step, smooth, exponential or curve")
	}
	if math.IsNaN(point.curve) || math.IsInf(point.curve, 0) || math.Abs(point.curve) > 8 || shape != "curve" && point.curve != 0 {
		return 0, "", fmt.Errorf("curve tension must be −8 to +8 and only applies to curve")
	}
	if skipValue {
		return tick, "", nil
	}
	d.DisplayStep = 0
	raw, _ := json.Marshal(point.value)
	var literal string
	if paramdefs.IsTrackSend(d) && point.value == "off" {
		literal = "off"
	} else if paramdefs.IsTrackSend(d) && strings.HasSuffix(strings.ToLower(point.value), "db") {
		literal, err = canonicalSendLiteral(raw)
		if err == nil {
			number, _ := strconv.ParseFloat(point.value[:len(point.value)-2], 64)
			literal = strconv.FormatFloat(number, 'f', -1, 64) + "dB"
		}
	} else {
		literal, err = CanonicalMixerLiteral(d, raw)
	}
	if err != nil {
		return 0, "", err
	}
	text := FormatPosition(ctx.MeterMap(), tick) + " " + literal + " " + shape
	if shape == "curve" {
		text += " " + strconv.FormatFloat(point.curve, 'f', -1, 64)
	}
	return tick, text, nil
}

func editSpliceAutomationLane(ctx *Context, intent Intent) error {
	in, ok := intent.(*SpliceAutomationLane)
	if !ok {
		return fmt.Errorf("splice automation lane needs a SpliceAutomationLane intent")
	}
	if ctx.Options.CaptureGuard != nil {
		if err := ctx.Options.CaptureGuard(); err != nil {
			return err
		}
	}
	if _, err := ParseEntityID(string(in.Entity)); err != nil {
		return entityError(err)
	}
	if in.Entity.Kind() != KindParam {
		return entityError(fmt.Errorf("automation points need a param entity, got %q", in.Entity))
	}
	updated, err := spliceAutomationLaneSource(ctx, in)
	if err != nil {
		return err
	}
	ctx.Source, ctx.plan = updated, nil
	ctx.SetLabel(fmt.Sprintf("Automation \u00b7 %s lane spliced", in.Entity.Name()))
	return nil
}

// spliceAutomationLaneSource splices a window of points into one lane: it
// patches the single automate block with one span (or appends a block),
// leaving every surrounding comment and declaration untouched.
func spliceAutomationLaneSource(ctx *Context, in *SpliceAutomationLane) ([]byte, error) {
	path := in.Entity.Name()
	source, file := ctx.Source, ctx.Options.Path
	score, ds, err := ctx.ParseProject()
	if err != nil {
		return nil, err
	}
	if score == nil || hasErrors(ds) {
		return nil, fmt.Errorf("score must validate before editing automation")
	}
	plan, err := ctx.CurrentPlan()
	if err != nil || plan == nil || plan.ResolveParam == nil {
		return nil, fmt.Errorf("score parameters must validate before editing automation")
	}
	samePath := func(a, b string) bool { return a == b || plan.SameParameterPath != nil && plan.SameParameterPath(a, b) }
	var lane *notation.Automation
	for i := range score.Automation {
		if samePath(score.Automation[i].Path, path) {
			lane = &score.Automation[i]
			file = lane.Position.File
			if file == "" {
				file = ctx.Options.Path
			}
			var supplied bool
			source, supplied = ctx.FileSource(file)
			if !supplied {
				return nil, fmt.Errorf("automation %s is outside the editable project sources", path)
			}
			break
		}
	}
	patch := func(span Span) ([]byte, error) {
		after, err := ReplaceSpan(source, file, span)
		if err != nil {
			return nil, err
		}
		return stageProjectSource(ctx, file, source, after), nil
	}
	resolved, err := plan.ResolveParam(path)
	if err != nil {
		return nil, err
	}
	d := resolved.Descriptor
	if !d.Live || !d.Automatable || d.Curve == "toggle" || d.Unit == "enum" {
		return nil, fmt.Errorf("%s has no continuous numeric automation", path)
	}
	songEnd := arrangementEnd(ctx.MeterMap(), plan)
	parsePos := func(text string) (int64, error) {
		tick, err := notation.MusicalTicks(ctx.MeterMap(), text, true)
		if err != nil || tick < 0 || tick > songEnd || tick%240 != 0 {
			return 0, fmt.Errorf("choose a sixteenth-note position within the song")
		}
		return tick, nil
	}
	windowSet := in.StartAt != "" || in.EndAt != ""
	var startTick, endTick int64
	if in.StartAt != "" {
		if startTick, err = parsePos(in.StartAt); err != nil {
			return nil, err
		}
	}
	if in.EndAt != "" {
		if endTick, err = parsePos(in.EndAt); err != nil {
			return nil, err
		}
	} else if windowSet {
		endTick = songEnd
	}
	if windowSet && startTick > endTick {
		return nil, fmt.Errorf("splice window start must not be after its end")
	}
	type spliceLine struct {
		tick int64
		text string
	}
	newLines := make([]spliceLine, 0, len(in.Points))
	for _, spec := range in.Points {
		if spec.Value == "" {
			return nil, fmt.Errorf("automation point needs a value")
		}
		tick, text, err := formatAutomationPointLine(ctx, d, automationPoint{at: spec.At, value: spec.Value, shape: spec.Shape, curve: spec.Curve}, false)
		if err != nil {
			return nil, err
		}
		if len(newLines) > 0 && tick <= newLines[len(newLines)-1].tick {
			return nil, fmt.Errorf("splice points must increase and not collide")
		}
		newLines = append(newLines, spliceLine{tick, text})
	}
	if !in.Replace && !windowSet && len(newLines) == 0 && len(in.Recalls) == 0 {
		return nil, fmt.Errorf("splice automation lane needs a window, points or recalls")
	}
	if !in.Replace && !windowSet && len(newLines) > 0 {
		startTick, endTick, windowSet = newLines[0].tick, newLines[len(newLines)-1].tick, true
	}
	if windowSet && !in.Replace {
		for _, line := range newLines {
			if line.tick < startTick || line.tick > endTick {
				return nil, fmt.Errorf("splice points must lie within the window")
			}
		}
	}
	var existingLines []spliceLine
	var existingRecalls []int64
	if lane != nil {
		for _, point := range lane.Points {
			tick, err := notation.MusicalTicks(ctx.MeterMap(), point.At, true)
			if err != nil {
				return nil, err
			}
			text := point.At + " " + point.Value
			if point.Shape != "" {
				text += " " + point.Shape
			}
			if point.Curve != "" {
				text += " " + point.Curve
			}
			existingLines = append(existingLines, spliceLine{tick, text})
		}
		for _, recall := range lane.Recalls {
			tick, err := notation.MusicalTicks(ctx.MeterMap(), recall.At, true)
			if err != nil {
				return nil, err
			}
			existingRecalls = append(existingRecalls, tick)
		}
	}
	finalLines := make([]spliceLine, 0, len(existingLines)+len(newLines))
	switch {
	case in.Replace:
		finalLines = append(finalLines, newLines...)
	case windowSet:
		for _, line := range existingLines {
			if line.tick < startTick {
				finalLines = append(finalLines, line)
			}
		}
		finalLines = append(finalLines, newLines...)
		for _, line := range existingLines {
			if line.tick > endTick {
				finalLines = append(finalLines, line)
			}
		}
	default:
		finalLines = append(finalLines, existingLines...)
	}
	sort.SliceStable(finalLines, func(i, j int) bool { return finalLines[i].tick < finalLines[j].tick })
	for i := 1; i < len(finalLines); i++ {
		if finalLines[i].tick <= finalLines[i-1].tick {
			return nil, fmt.Errorf("splice points collide with an existing automation point")
		}
	}
	if len(finalLines) > 1024 {
		return nil, fmt.Errorf("automation %s would exceed the 1024 point limit", path)
	}
	var finalRecalls []int64
	if len(in.Recalls) > 0 {
		seen := map[int64]bool{}
		for _, text := range in.Recalls {
			tick, err := parsePos(text)
			if err != nil {
				return nil, err
			}
			if len(finalLines) > 0 && tick < finalLines[0].tick {
				return nil, fmt.Errorf("recall %s must not precede the first automation point", text)
			}
			if !seen[tick] {
				seen[tick] = true
				finalRecalls = append(finalRecalls, tick)
			}
		}
		sort.Slice(finalRecalls, func(i, j int) bool { return finalRecalls[i] < finalRecalls[j] })
	} else if len(finalLines) > 0 {
		for _, tick := range existingRecalls {
			if tick >= finalLines[0].tick {
				finalRecalls = append(finalRecalls, tick)
			}
		}
	}
	if len(finalLines) == 0 && len(finalRecalls) > 0 {
		return nil, fmt.Errorf("splice recalls need automation points")
	}
	nl := Newline(source)
	root, w, err := notation.ParseTree(source)
	if err != nil {
		return nil, err
	}
	var laneNode *gts.Node
	blockPath := path
	for i := 0; i < root.NamedChildCount(); i++ {
		n := root.NamedChild(i)
		if w.Type(n) == "automate_decl" && samePath(w.Text(w.Field(n, "path")), path) {
			laneNode = n
			blockPath = w.Text(w.Field(n, "path"))
			break
		}
	}
	if len(finalLines) == 0 {
		if laneNode == nil {
			return stageProjectSource(ctx, file, source, source), nil
		}
		return patch(Span{int(laneNode.StartByte()), int(laneNode.EndByte()), "", file})
	}
	var block strings.Builder
	block.WriteString("automate " + blockPath + " {" + nl)
	for _, line := range finalLines {
		block.WriteString("  " + line.text + nl)
	}
	for _, tick := range finalRecalls {
		block.WriteString("  recall " + FormatPosition(ctx.MeterMap(), tick) + nl)
	}
	block.WriteString("}")
	if laneNode != nil {
		return patch(Span{int(laneNode.StartByte()), int(laneNode.EndByte()), block.String(), file})
	}
	after := append(append([]byte(nil), source...), []byte(nl+block.String()+nl)...)
	return stageProjectSource(ctx, file, source, after), nil
}

// arrangementEnd is the last tick of the arrangement: the end of the last
// placement, or the summed song blocks for a score without an arrange block.
func arrangementEnd(meterMap seq.MeterMap, plan *Plan) int64 {
	var end int64
	if len(plan.Placements) > 0 {
		for _, place := range plan.Placements {
			end = max(end, place.AtTick+place.LengthTicks)
		}
		return end
	}
	for _, entry := range plan.Song {
		end += meterMap.BarsTicks(end, int64(entry.Bars))
	}
	return end
}
