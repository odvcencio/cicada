package edit

import (
	"fmt"
	"slices"

	"m31labs.dev/cicada/kernel/seq"
)

// ApplyGroove draws timing and accents from another played pattern, or
// swings alternate grid steps. Empty guide steps leave the phrase alone.
// Every note keeps its pitch, gate, articulation and note-relative gestures.
//
// Example: {"kind":"applygroove","entity":"pattern:phrase","guide":"pocket","step_ticks":240,"timing":75,"velocity":40}
// Example: {"kind":"applygroove","entity":"pattern:phrase","swing":58,"step_ticks":240,"timing":100}
type ApplyGroove struct {
	Entity    EntityID `json:"entity" cicada:"required"`                  // the played pattern to change, as pattern:<name>
	Guide     string   `json:"guide,omitempty"`                           // name of another played pattern whose full loop repeats over the target, instead of swing
	Swing     int      `json:"swing,omitempty"`                           // first step's share of each pair, 50 (straight) to 75 percent, instead of guide
	StepTicks int64    `json:"step_ticks" unit:"ticks" cicada:"required"` // grid interval, 60, 120, 160, 240, 320, 480 or 960 ticks
	Timing    int      `json:"timing"`                                    // percent of the timing difference to apply, 0–100
	Velocity  int      `json:"velocity,omitempty"`                        // percent of the guide's velocity difference to apply, 0–100
}

func (ApplyGroove) Kind() string { return "applygroove" }

func init() {
	Register("applygroove", func() Intent { return &ApplyGroove{} })
	ruleKind("applygroove", fieldRules{oneOf: []FieldGroup{
		{Fields: []string{"guide", "swing"}}, {Fields: []string{"timing", "velocity"}},
	}})
	Handle("applygroove", editGroove)
}

func editGroove(ctx *Context, intent Intent) error {
	in := intent.(*ApplyGroove)
	id, err := patternTarget(in.Entity)
	if err != nil {
		return err
	}
	plan, err := ctx.CurrentPlan()
	if err != nil {
		return err
	}
	var target, guide *seq.Performance
	for _, p := range plan.Patterns {
		if p.ID == id {
			target = p.Performance
		}
		if p.ID == in.Guide {
			guide = p.Performance
		}
	}
	out, err := in.Preview(target, guide)
	if err != nil {
		return err
	}
	if err := replaceProjectPerformance(ctx, id, out, true); err != nil {
		return err
	}
	ctx.SetLabel(fmt.Sprintf("Groove · %s · timing %d%% · velocity %d%%", id, in.Timing, in.Velocity))
	return nil
}

// A sparse map keeps the work proportional to the number of notes, even
// for a long loop. Use the closest attack as the timing anchor and move
// the entire cluster together, retaining the spread of a roll or strum.
type grooveCell struct {
	offset, total, count, quietest, loudest int64
}

func (c grooveCell) mean() int64 { return (c.total + c.count/2) / c.count }

func grooveIndex(tick, step int64) int64 {
	// A 75% swung offbeat falls halfway to the following beat.
	return (tick + (step-1)/2) / step
}

func grooveCells(p *seq.Performance, step, period int64) map[int64]grooveCell {
	cells := make(map[int64]grooveCell)
	for _, note := range p.Notes {
		index := grooveIndex(note.Tick, step)
		offset := note.Tick - index*step
		if period != 0 {
			index %= period
		}
		c := cells[index]
		if c.count == 0 || offset*offset < c.offset*c.offset || offset == -c.offset && offset < 0 {
			c.offset = offset
		}
		velocity := int64(note.Velocity)
		if c.count == 0 || velocity < c.quietest {
			c.quietest = velocity
		}
		c.loudest = max(c.loudest, velocity)
		c.total += velocity
		c.count++
		cells[index] = c
	}
	return cells
}

// Round half ticks away from zero for both pushes and delays.
func grooveAmount(delta int64, percent int) int64 {
	n := delta * int64(percent)
	if n < 0 {
		return (n - 50) / 100
	}
	return (n + 50) / 100
}

// Preview computes exactly the notes that the edit will write. The inputs
// and all expression lanes are read-only. The result owns its note slice.
func (in ApplyGroove) Preview(target, guide *seq.Performance) (*seq.Performance, error) {
	if target == nil {
		return nil, refuse("not_performance", "entity", "choose a played pattern for the groove")
	}
	if err := target.Validate(); err != nil {
		return nil, err
	}
	step := in.StepTicks
	switch step {
	case 60, 120, 160, 240, 320, 480, 960:
	default:
		return nil, refuse("invalid_grid", "step_ticks", "choose a groove grid of 60, 120, 160, 240, 320, 480 or 960 ticks")
	}
	if in.Timing < 0 || in.Timing > 100 || in.Velocity < 0 || in.Velocity > 100 || in.Timing+in.Velocity == 0 {
		return nil, refuse("invalid_amount", "timing", "use 0–100 percent for timing and velocity, with at least one above zero")
	}
	var template map[int64]grooveCell
	var period int64
	if in.Guide != "" {
		if in.Swing != 0 || in.Guide == in.Entity.Name() || guide == nil {
			return nil, refuse("invalid_guide", "guide", "choose a different played pattern as the guide and omit swing")
		}
		if err := guide.Validate(); err != nil {
			return nil, err
		}
		if guide.LengthTicks%step != 0 {
			return nil, refuse("invalid_grid", "step_ticks", "choose a grid that divides the guide's %d-tick loop", guide.LengthTicks)
		}
		period = guide.LengthTicks / step
		template = grooveCells(guide, step, period)
	} else if in.Swing < 50 || in.Swing > 75 || in.Velocity != 0 {
		return nil, refuse("invalid_guide", "swing", "choose a played guide, or set swing to 50–75 percent with velocity at zero")
	}

	cells := grooveCells(target, step, 0)
	out := *target
	out.Notes = slices.Clone(target.Notes)
	changed := false
	for i, n := range target.Notes {
		index := grooveIndex(n.Tick, step)
		cell := cells[index]
		var offset, accent int64
		if template != nil {
			ref, ok := template[index%period]
			if !ok {
				continue
			}
			offset = ref.offset
			// Limit the common change once so even the loudest and softest
			// notes retain their relative dynamics.
			accent = grooveAmount(ref.mean()-cell.mean(), in.Velocity)
			accent = max(1-cell.quietest, min(127-cell.loudest, accent))
		} else if index%2 == 1 {
			offset = grooveAmount(2*step, in.Swing-50)
		}
		shift := grooveAmount(offset-cell.offset, in.Timing)
		if n.Tick+shift < 0 || n.EndTick+shift > target.LengthTicks {
			return nil, refuse("outside_loop", "timing", "note %d (pitch %d) would leave the loop at ticks %d–%d. Reduce timing or shorten its gate", i+1, n.Note, n.Tick+shift, n.EndTick+shift)
		}
		out.Notes[i].Tick += shift
		out.Notes[i].EndTick += shift
		out.Notes[i].Velocity = uint8(int64(n.Velocity) + accent)
		changed = changed || shift != 0 || accent != 0
	}
	if !changed {
		return nil, refuse("unchanged", "entity", "no matching step would change. Try a different groove or grid")
	}
	for i, n := range out.Notes {
		if i > 0 && target.Notes[i-1].Tick < target.Notes[i].Tick && out.Notes[i-1].Tick >= n.Tick {
			return nil, refuse("onset_collision", "timing", "notes %d and %d would merge or change order. Reduce timing or use a finer grid", i, i+1)
		}
	}
	if err := out.Validate(); err != nil {
		return nil, refuse("overlap", "timing", "the groove would cause overlapping notes. Reduce timing or shorten the gates: %v", err)
	}
	return &out, nil
}
