package edit

import (
	"encoding/json"
	"fmt"
	"math"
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

func init() {
	Register("setautomationpoint", func() Intent { return &SetAutomationPoint{} })
	Register("removeautomationpoint", func() Intent { return &RemoveAutomationPoint{} })
	Handle("setautomationpoint", editAutomationPoint)
	Handle("removeautomationpoint", editAutomationPoint)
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
	tick, err := notation.MusicalTicks(ctx.MeterMap(), point.at, true)
	if err != nil || tick < 0 || tick > arrangementEnd(ctx.MeterMap(), plan) || tick%240 != 0 {
		return nil, fmt.Errorf("choose a sixteenth-note position within the song")
	}
	old := tick
	if point.oldAt != "" {
		old, err = notation.MusicalTicks(ctx.MeterMap(), point.oldAt, true)
		if err != nil {
			return nil, err
		}
	}
	shape := point.shape
	if shape == "" {
		shape = "linear"
	}
	if !containsString(automationShapes, shape) {
		return nil, fmt.Errorf("choose linear, step, smooth, exponential or curve")
	}
	if math.IsNaN(point.curve) || math.IsInf(point.curve, 0) || math.Abs(point.curve) > 8 || shape != "curve" && point.curve != 0 {
		return nil, fmt.Errorf("curve tension must be −8 to +8 and only applies to curve")
	}
	literal := ""
	if !remove {
		d.DisplayStep = 0
		raw, _ := json.Marshal(point.value)
		if paramdefs.IsTrackSend(d) && point.value == "off" {
			// Silence in a send lane written in dB.
			literal = "off"
		} else if paramdefs.IsTrackSend(d) && strings.HasSuffix(strings.ToLower(point.value), "db") {
			// A send point takes dB as a track's send line does.
			literal, err = canonicalSendLiteral(raw)
			if err == nil {
				number, _ := strconv.ParseFloat(point.value[:len(point.value)-2], 64)
				literal = strconv.FormatFloat(number, 'f', -1, 64) + "dB"
			}
		} else {
			literal, err = CanonicalMixerLiteral(d, raw)
		}
		if err != nil {
			return nil, err
		}
	}
	text := FormatPosition(ctx.MeterMap(), tick) + " " + literal + " " + shape
	if shape == "curve" {
		text += " " + strconv.FormatFloat(point.curve, 'f', -1, 64)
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
