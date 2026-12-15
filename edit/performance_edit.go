package edit

import (
	"fmt"
	"math"
	"slices"
	"sort"

	"m31labs.dev/cicada/kernel/expression"
	"m31labs.dev/cicada/kernel/seq"
)

// SetPerformedNote edits, adds or removes one note of a performance pattern.
// Index equal to the note count appends. Pitch is the stored MIDI pitch,
// before an authored pattern transpose.
//
// Example: {"kind":"setperformednote","entity":"pattern:phrase","index":1,"tick":960,"end_tick":1920,"pitch":62,"velocity":100}
type SetPerformedNote struct {
	Entity       EntityID `json:"entity" cicada:"required"`                // the performance pattern, as pattern:<name>
	Index        int      `json:"index"`                                   // the note's index, from 0, in start order
	Tick         int64    `json:"tick" unit:"ticks"`                       // the note's start in the loop, 960 per beat
	EndTick      int64    `json:"end_tick" unit:"ticks" cicada:"required"` // the note's end
	Pitch        int      `json:"pitch"`                                   // MIDI pitch 0–127
	Velocity     int      `json:"velocity" cicada:"required"`              // MIDI velocity 1–127
	Articulation string   `json:"articulation,omitempty"`                  // sample-pack playing technique; omission keeps it
	Remove       bool     `json:"remove,omitempty"`                        // remove the note instead
}

func (SetPerformedNote) Kind() string { return "setperformednote" }

// ResizePerformance changes the loop length of a performance pattern. Notes
// keep their ticks; a resize that would cut a note or gesture is refused.
//
// Example: {"kind":"resizeperformance","entity":"pattern:phrase","length_ticks":7680}
type ResizePerformance struct {
	Entity      EntityID `json:"entity" cicada:"required"`                    // the performance pattern, as pattern:<name>
	LengthTicks int64    `json:"length_ticks" unit:"ticks" cicada:"required"` // the new loop length, 30 ticks or more
}

func (ResizePerformance) Kind() string { return "resizeperformance" }

// SetPerformedExpression edits one note-owned controller sample. Index equal
// to the sample count appends; edits preserve every other note and gesture.
//
// Example: {"kind":"setperformedexpression","entity":"pattern:phrase","note_index":0,"index":1,"tick":240,"pitch_cents":50,"pressure":0.6,"timbre":0.7,"vibrato_depth_cents":0,"vibrato_rate_hz":5}
type SetPerformedExpression struct {
	Entity            EntityID `json:"entity" cicada:"required"`            // the performance pattern, as pattern:<name>
	NoteIndex         int      `json:"note_index"`                          // the note's index, from 0
	Index             int      `json:"index"`                               // the sample's index within the note, from 0
	Tick              int64    `json:"tick" unit:"ticks" cicada:"required"` // the sample's time from the note's start, within its held length
	PitchCents        float64  `json:"pitch_cents" unit:"cents"`            // bend, −9600 to 9600
	Pressure          float64  `json:"pressure"`                            // 0 to 1
	Timbre            float64  `json:"timbre"`                              // 0 to 1
	VibratoDepthCents float64  `json:"vibrato_depth_cents" unit:"cents"`    // 0 to 9600
	VibratoRateHz     float64  `json:"vibrato_rate_hz" unit:"Hz"`           // 0 to 100
	Remove            bool     `json:"remove,omitempty"`                    // remove the sample instead
}

func (SetPerformedExpression) Kind() string { return "setperformedexpression" }

// SetPerformanceGroup adds, renames or removes one shared gesture lane of a
// performance pattern. Index equal to the lane count appends.
//
// Example: {"kind":"setperformancegroup","entity":"pattern:phrase","index":1,"name":"swell"}
type SetPerformanceGroup struct {
	Entity EntityID `json:"entity" cicada:"required"` // the performance pattern, as pattern:<name>
	Index  int      `json:"index"`                    // the lane's index, from 0
	Name   string   `json:"name" cicada:"required"`   // the lane's name
	Remove bool     `json:"remove,omitempty"`         // remove the lane instead
}

func (SetPerformanceGroup) Kind() string { return "setperformancegroup" }

// BindPerformedGroup binds one note of a performance pattern to a shared
// gesture lane, or unbinds it.
//
// Example: {"kind":"bindperformedgroup","entity":"pattern:phrase","note_index":1,"group":1}
type BindPerformedGroup struct {
	Entity    EntityID `json:"entity" cicada:"required"` // the performance pattern, as pattern:<name>
	NoteIndex int      `json:"note_index"`               // the note's index, from 0
	Group     int      `json:"group"`                    // the lane's index counted from 1; 0 unbinds the note
}

func (BindPerformedGroup) Kind() string { return "bindperformedgroup" }

// SetSharedExpression edits, adds or removes one point of a shared gesture
// lane. Index equal to the point count appends.
//
// Example: {"kind":"setsharedexpression","entity":"pattern:phrase","group_index":0,"index":1,"tick":960,"pitch_cents":100,"pressure":0.8,"timbre":0.9}
type SetSharedExpression struct {
	Entity     EntityID `json:"entity" cicada:"required"`            // the performance pattern, as pattern:<name>
	GroupIndex int      `json:"group_index"`                         // the lane's index, from 0
	Index      int      `json:"index"`                               // the point's index, from 0
	Tick       int64    `json:"tick" unit:"ticks" cicada:"required"` // the point's time in the loop, before its end
	PitchCents float64  `json:"pitch_cents" unit:"cents"`            // bend, −9600 to 9600
	Pressure   float64  `json:"pressure"`                            // 0 to 1
	Timbre     float64  `json:"timbre"`                              // 0 to 1
	Remove     bool     `json:"remove,omitempty"`                    // remove the point instead
}

func (SetSharedExpression) Kind() string { return "setsharedexpression" }

// ExpressionSample is one drawn controller sample on a performed note. The
// optional target identity (note_tick, note_end_tick, note_pitch, captured
// together) names the note the sample was drawn on: a stroke carrying it is
// refused whole when the note at note_index no longer matches, so a note
// inserted or deleted while the stroke was queued cannot redirect it onto
// the note that took the index. Samples without an identity keep the
// historical index-only meaning.
type ExpressionSample struct {
	NoteIndex   int     `json:"note_index"`                           // the note's index, from 0
	Tick        int64   `json:"tick" unit:"ticks"`                    // offset from the note's start, within its held length
	Value       float64 `json:"value"`                                // bend in cents (-9600..9600), or pressure/timbre (0..1)
	NoteTick    *int64  `json:"note_tick,omitempty" unit:"ticks"`     // captured onset of the target note; with note_end_tick and note_pitch
	NoteEndTick *int64  `json:"note_end_tick,omitempty" unit:"ticks"` // captured end of the target note
	NotePitch   *int    `json:"note_pitch,omitempty"`                 // captured stored pitch (before pattern transpose) of the target note
}

// DrawPerformedExpression draws or updates a batch of expression samples for
// one controller lane (bend, pressure or timbre) on a performance pattern.
//
// Example: {"kind":"drawperformedexpression","entity":"pattern:phrase","lane":"bend","samples":[{"note_index":0,"tick":0,"value":0},{"note_index":0,"tick":240,"value":200}]}
// Example: {"kind":"drawperformedexpression","entity":"pattern:phrase","lane":"pressure","samples":[{"note_index":0,"tick":0,"value":0.3},{"note_index":0,"tick":240,"value":0.9}]}
// Example: {"kind":"drawperformedexpression","entity":"pattern:phrase","lane":"timbre","samples":[{"note_index":0,"tick":0,"value":0.2},{"note_index":0,"tick":240,"value":0.8}]}
type DrawPerformedExpression struct {
	Entity  EntityID           `json:"entity" cicada:"required"`                                // the performance pattern, as pattern:<name>
	Lane    string             `json:"lane" values:"expression-lane" cicada:"required,selects"` // controller lane: bend, pressure, or timbre
	Samples []ExpressionSample `json:"samples" cicada:"required"`                               // samples to apply, 1 to 1024
}

func (DrawPerformedExpression) Kind() string { return "drawperformedexpression" }

var expressionLanes = valueList("expression-lane", "bend", "pressure", "timbre")

func init() {
	Register("setperformednote", func() Intent { return &SetPerformedNote{} })
	Register("resizeperformance", func() Intent { return &ResizePerformance{} })
	Register("setperformedexpression", func() Intent { return &SetPerformedExpression{} })
	Register("drawperformedexpression", func() Intent { return &DrawPerformedExpression{} })
	Register("setperformancegroup", func() Intent { return &SetPerformanceGroup{} })
	Register("bindperformedgroup", func() Intent { return &BindPerformedGroup{} })
	Register("setsharedexpression", func() Intent { return &SetSharedExpression{} })
	Handle("setperformednote", editPerformance)
	Handle("resizeperformance", editPerformance)
	Handle("setperformedexpression", editPerformance)
	Handle("drawperformedexpression", editPerformance)
	Handle("setperformancegroup", editPerformance)
	Handle("bindperformedgroup", editPerformance)
	Handle("setsharedexpression", editPerformance)
}

func editPerformance(ctx *Context, intent Intent) error {
	var entity EntityID
	switch in := intent.(type) {
	case *ShapeTouch:
		entity = in.Entity
	case *PickChords:
		entity = in.Entity
	case *DevelopMotif:
		entity = in.Entity
	case *SingSyllables:
		entity = in.Entity
	case *SetPerformedNote:
		entity = in.Entity
	case *ResizePerformance:
		entity = in.Entity
	case *ScalePerformance:
		entity = in.Entity
	case *ShapePerformancePitch:
		entity = in.Entity
	case *SetPerformedExpression:
		entity = in.Entity
	case *DrawPerformedExpression:
		entity = in.Entity
	case *SetPerformanceGroup:
		entity = in.Entity
	case *BindPerformedGroup:
		entity = in.Entity
	case *SetSharedExpression:
		entity = in.Entity
	}
	id, err := patternTarget(entity)
	if err != nil {
		return err
	}
	plan, err := ctx.CurrentPlan()
	if err != nil {
		return err
	}
	var performance *seq.Performance
	var transpose int
	for _, pattern := range plan.Patterns {
		if pattern.ID == id && pattern.Performance != nil {
			copy := *pattern.Performance
			copy.Notes = append([]seq.PerformedNote(nil), copy.Notes...)
			copy.Groups = append([]seq.ControlGroup(nil), copy.Groups...)
			for i := range copy.Groups {
				copy.Groups[i].Points = append([]seq.GroupPoint(nil), copy.Groups[i].Points...)
			}
			for i := range copy.Notes {
				copy.Notes[i].Expressions = append([]seq.PerformedExpression(nil), copy.Notes[i].Expressions...)
			}
			performance = &copy
			transpose = int(pattern.Transpose)
			break
		}
	}
	if performance == nil {
		return fmt.Errorf("pattern %q is not a played-timing performance", id)
	}
	switch in := intent.(type) {
	case *ShapeTouch:
		err = shapeTouch(performance, in.StartVelocity, in.EndVelocity, in.Looseness, in.Accent, in.Seed)
	case *PickChords:
		err = pickChords(performance, in.Direction, in.Spacing, in.Mute)
	case *DevelopMotif:
		err = developMotif(performance, transpose, in.Operation, in.Semitones, in.Delay)
	case *SingSyllables:
		err = singSyllables(performance, in.Lyrics, in.Glide)
	case *ShapePerformancePitch:
		if err := shapePerformancePitch(performance, transpose, in); err != nil {
			return err
		}
		if err := replaceProjectPerformance(ctx, id, performance, true); err != nil {
			return err
		}
		ctx.SetLabel("Performance · " + id + " pitch shaped")
		return nil
	case *ScalePerformance:
		if err := scalePerformance(performance, in.Numerator, in.Denominator); err != nil {
			return err
		}
		if err := replaceProjectPerformance(ctx, id, performance, true); err != nil {
			return err
		}
		ctx.SetLabel(fmt.Sprintf("Performance · %s duration scaled %d/%d", id, in.Numerator, in.Denominator))
		return nil
	case *SetPerformanceGroup:
		if in.Index < 0 || in.Index > len(performance.Groups) || in.Remove && in.Index == len(performance.Groups) {
			return fmt.Errorf("shared gesture lane is out of range")
		}
		if in.Remove {
			for _, note := range performance.Notes {
				if int(note.Group) == in.Index+1 {
					return fmt.Errorf("unbind this lane's notes before removing it")
				}
			}
			performance.Groups = append(performance.Groups[:in.Index], performance.Groups[in.Index+1:]...)
			for i := range performance.Notes {
				if int(performance.Notes[i].Group) > in.Index+1 {
					performance.Notes[i].Group--
				}
			}
		} else if in.Index == len(performance.Groups) {
			performance.Groups = append(performance.Groups, seq.ControlGroup{Name: in.Name, Points: []seq.GroupPoint{{Value: expression.Controls{Timbre: .5}}}})
		} else {
			performance.Groups[in.Index].Name = in.Name
		}
	case *BindPerformedGroup:
		if in.NoteIndex < 0 || in.NoteIndex >= len(performance.Notes) || in.Group < 0 || in.Group > len(performance.Groups) {
			return fmt.Errorf("note or shared gesture lane is out of range")
		}
		performance.Notes[in.NoteIndex].Group = uint16(in.Group)
	case *SetSharedExpression:
		if in.GroupIndex < 0 || in.GroupIndex >= len(performance.Groups) {
			return fmt.Errorf("shared gesture lane is out of range")
		}
		group := &performance.Groups[in.GroupIndex]
		if in.Index < 0 || in.Index > len(group.Points) || in.Remove && in.Index == len(group.Points) {
			return fmt.Errorf("shared gesture point is out of range")
		}
		if in.Remove {
			group.Points = append(group.Points[:in.Index], group.Points[in.Index+1:]...)
		} else {
			raw := TakeExpression{Tick: in.Tick, PitchCents: in.PitchCents, Pressure: in.Pressure, Timbre: in.Timbre}
			if err := validateTakeExpression(TakeNote{EndTick: performance.LengthTicks - 1, Expressions: []TakeExpression{raw}}); err != nil {
				return err
			}
			point := seq.GroupPoint{Tick: in.Tick, Value: expression.Controls{PitchCents: float32(in.PitchCents), Pressure: float32(in.Pressure), Timbre: float32(in.Timbre)}}
			if in.Index == len(group.Points) {
				group.Points = append(group.Points, point)
			} else {
				group.Points[in.Index] = point
			}
			sort.Slice(group.Points, func(i, j int) bool { return group.Points[i].Tick < group.Points[j].Tick })
		}
	case *SetPerformedExpression:
		if in.NoteIndex < 0 || in.NoteIndex >= len(performance.Notes) {
			return fmt.Errorf("performed gesture note is out of range")
		}
		note := &performance.Notes[in.NoteIndex]
		if in.Index < 0 || in.Index > len(note.Expressions) || in.Remove && in.Index == len(note.Expressions) {
			return fmt.Errorf("performed gesture sample is out of range")
		}
		if in.Remove {
			note.Expressions = append(note.Expressions[:in.Index], note.Expressions[in.Index+1:]...)
		} else {
			raw := TakeExpression{Tick: in.Tick, PitchCents: in.PitchCents, Pressure: in.Pressure, Timbre: in.Timbre, VibratoDepthCents: &in.VibratoDepthCents}
			if err := validateTakeExpression(TakeNote{EndTick: note.EndTick - note.Tick, Expressions: []TakeExpression{raw}}); err != nil {
				return err
			}
			point := seq.PerformedExpression{Tick: in.Tick, Params: seq.Expression{Set: true, PitchCents: float32(in.PitchCents), Pressure: float32(in.Pressure), Timbre: float32(in.Timbre), VibratoDepthCents: float32(in.VibratoDepthCents)}}
			if math.IsNaN(in.VibratoRateHz) || math.IsInf(in.VibratoRateHz, 0) || in.VibratoRateHz < 0 || in.VibratoRateHz > 100 {
				return fmt.Errorf("gesture vibrato rate must be 0 to 100Hz")
			}
			point.Params.VibratoRateHz = float32(in.VibratoRateHz)
			if in.Index == len(note.Expressions) {
				note.Expressions = append(note.Expressions, point)
			} else {
				note.Expressions[in.Index] = point
			}
			sort.Slice(note.Expressions, func(i, j int) bool { return note.Expressions[i].Tick < note.Expressions[j].Tick })
		}
	case *DrawPerformedExpression:
		if !containsString(expressionLanes, in.Lane) {
			return fmt.Errorf("choose bend, pressure, or timbre")
		}
		if len(in.Samples) == 0 || len(in.Samples) > 1024 {
			return fmt.Errorf("draw 1 to 1024 expression samples")
		}
		byNote := map[int][]ExpressionSample{}
		for _, sample := range in.Samples {
			if sample.NoteIndex < 0 || sample.NoteIndex >= len(performance.Notes) {
				return fmt.Errorf("performed gesture note is out of range")
			}
			targetNote := performance.Notes[sample.NoteIndex]
			if sample.NoteTick != nil || sample.NoteEndTick != nil || sample.NotePitch != nil {
				if sample.NoteTick == nil || sample.NoteEndTick == nil || sample.NotePitch == nil {
					return fmt.Errorf("expression target for note %d is incomplete: capture note_tick, note_end_tick and note_pitch together", sample.NoteIndex)
				}
				if *sample.NoteTick != targetNote.Tick || *sample.NoteEndTick != targetNote.EndTick || *sample.NotePitch != int(targetNote.Note) {
					return fmt.Errorf("expression target conflict for note %d: captured onset %d end %d pitch %d, but that index now holds onset %d end %d pitch %d; the whole stroke is refused", sample.NoteIndex, *sample.NoteTick, *sample.NoteEndTick, *sample.NotePitch, targetNote.Tick, targetNote.EndTick, targetNote.Note)
				}
			}
			note := performance.Notes[sample.NoteIndex]
			dur := note.EndTick - note.Tick
			if sample.Tick < 0 || sample.Tick > dur {
				return fmt.Errorf("gesture tick %d is outside the note duration %d", sample.Tick, dur)
			}
			if math.IsNaN(sample.Value) || math.IsInf(sample.Value, 0) {
				return fmt.Errorf("gesture value must be finite")
			}
			switch in.Lane {
			case "bend":
				if sample.Value < -9600 || sample.Value > 9600 {
					return fmt.Errorf("bend must be -9600 to 9600 cents")
				}
			case "pressure", "timbre":
				if sample.Value < 0 || sample.Value > 1 {
					return fmt.Errorf("%s must be 0 to 1", in.Lane)
				}
			}
			byNote[sample.NoteIndex] = append(byNote[sample.NoteIndex], sample)
		}
		for noteIdx, drawn := range byNote {
			note := &performance.Notes[noteIdx]
			// Merge the union of the original and drawn ticks: every
			// original point survives with its other lanes, and the drawn
			// lane follows the stroke across its span. A drawn tick sets
			// the lane in the point at that tick (made from the preceding
			// point when none exists); an original point strictly inside
			// the span takes the stroke's value held from the last drawn
			// tick before it. Drawing one lane never erases another lane's
			// change inside the stroke interval.
			merged := map[int64]seq.PerformedExpression{}
			for _, pt := range note.Expressions {
				merged[pt.Tick] = pt
			}
			precedingAt := func(t int64) seq.Expression {
				base := seq.Expression{Set: true, Timbre: 0.5, VibratoRateHz: 5}
				for _, pt := range note.Expressions {
					if pt.Tick <= t {
						base = pt.Params
					}
				}
				return base
			}
			setLane := func(params *seq.Expression, value float64) {
				params.Set = true
				switch in.Lane {
				case "bend":
					params.PitchCents = float32(value)
				case "pressure":
					params.Pressure = float32(value)
				case "timbre":
					params.Timbre = float32(value)
				}
			}
			strokeAt := map[int64]float64{} // drawn tick -> value; the last sample at a tick wins
			for _, s := range drawn {
				pt, exists := merged[s.Tick]
				if !exists {
					pt = seq.PerformedExpression{Tick: s.Tick, Params: precedingAt(s.Tick)}
				}
				setLane(&pt.Params, s.Value)
				merged[s.Tick] = pt
				strokeAt[s.Tick] = s.Value
			}
			strokeTicks := make([]int64, 0, len(strokeAt))
			for tick := range strokeAt {
				strokeTicks = append(strokeTicks, tick)
			}
			slices.Sort(strokeTicks)
			first, last := strokeTicks[0], strokeTicks[len(strokeTicks)-1]
			for tick, pt := range merged {
				if _, drawnHere := strokeAt[tick]; drawnHere || tick <= first || tick >= last {
					continue
				}
				i, _ := slices.BinarySearch(strokeTicks, tick)
				setLane(&pt.Params, strokeAt[strokeTicks[i-1]])
				merged[tick] = pt
			}
			ordered := make([]seq.PerformedExpression, 0, len(merged))
			for _, pt := range merged {
				ordered = append(ordered, pt)
			}
			sort.Slice(ordered, func(i, j int) bool { return ordered[i].Tick < ordered[j].Tick })
			note.Expressions = ordered
		}
	case *ResizePerformance:
		performance.LengthTicks = in.LengthTicks
	case *SetPerformedNote:
		if in.Index < 0 || in.Index > len(performance.Notes) || in.Remove && in.Index == len(performance.Notes) {
			return fmt.Errorf("performed note index is out of range")
		}
		if in.Remove {
			performance.Notes = append(performance.Notes[:in.Index], performance.Notes[in.Index+1:]...)
		} else {
			if in.Pitch < 0 || in.Pitch > 127 || in.Velocity < 1 || in.Velocity > 127 {
				return fmt.Errorf("performed pitch must be 0 to 127 and velocity 1 to 127")
			}
			note := seq.PerformedNote{Tick: in.Tick, EndTick: in.EndTick, Note: uint8(in.Pitch), Velocity: uint8(in.Velocity)}
			if in.Articulation != "" {
				articulation, ok := expression.ParsePerformanceArticulation(in.Articulation)
				if !ok {
					return fmt.Errorf(expression.PerformanceChoices)
				}
				note.Articulation = articulation
			}
			if in.Index == len(performance.Notes) {
				performance.Notes = append(performance.Notes, note)
			} else {
				note.Expressions = performance.Notes[in.Index].Expressions
				note.Group = performance.Notes[in.Index].Group
				if in.Articulation == "" {
					note.Articulation = performance.Notes[in.Index].Articulation
				}
				performance.Notes[in.Index] = note
			}
		}
	}
	if err != nil {
		return err
	}
	if err := performance.Validate(); err != nil {
		return err
	}
	if err := replaceProjectPerformance(ctx, id, performance, true); err != nil {
		return err
	}
	ctx.SetLabel("Performance · " + id + " edited")
	return nil
}
