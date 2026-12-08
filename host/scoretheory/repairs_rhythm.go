package scoretheory

import (
	"encoding/json"
	"fmt"
	"strings"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/internal/musicmath"
)

// the repairs of the rhythm findings, as edit intents.

// toggleMax is the most steps a timeline_broken repair may change by single
// toggles before the whole lane is written again: a moved hit changes two.
const toggleMax = 2

func hasIntentKind(kind string) bool {
	for _, k := range edit.Kinds() {
		if k == kind {
			return true
		}
	}
	return false
}

func intentJSON(v map[string]any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return data
}

func stepEntity(pattern, lane string, step int) string {
	return fmt.Sprintf("step:%s/%s/%d", pattern, lane, step)
}

// restIntent removes the hit at a step.
func restIntent(pattern, lane string, step int) json.RawMessage {
	return intentJSON(map[string]any{"kind": "setstep", "entity": stepEntity(pattern, lane, step), "mode": "rest", "ratchet": 1, "chance": 100})
}

// hitIntent writes a hit at a step with the given spelling of its velocity.
func hitIntent(pattern, lane string, step int, velocity string, ratchet, chance int) json.RawMessage {
	return intentJSON(map[string]any{"kind": "setstep", "entity": stepEntity(pattern, lane, step), "mode": "hit", "velocity": velocity, "ratchet": ratchet, "chance": chance})
}

func toggleIntent(pattern, lane string, step int) json.RawMessage {
	return intentJSON(map[string]any{"kind": "togglestep", "entity": stepEntity(pattern, lane, step)})
}

// hitDetails reads the spelling, ratchet and chance of the hit written at a
// step, so that a moved hit keeps them.
func (c *readCtx) hitDetails(pattern, lane string, step int) (velocity string, ratchet, chance int) {
	velocity, ratchet, chance = "x", 1, 100
	proj := c.pattern(pattern)
	if proj == nil {
		return
	}
	steps := proj.Lanes[lane]
	if step >= len(steps) || steps[step] == nil {
		return
	}
	st := steps[step]
	if st.Ratchet >= 2 {
		ratchet = int(st.Ratchet)
	}
	if st.Probability >= 1 && st.Probability < 100 {
		chance = int(st.Probability)
	}
	laneIndex := laneIndex(lane)
	return writtenVelocity(c.written(pattern, step, laneIndex), st), ratchet, chance
}

func (c *readCtx) timelineBrokenRepairs(x Rhythm, row drumRow) []Repair {
	state := row.Timeline
	tl := state.Timeline
	bits := bitsOf(x)
	var extra, missing []int // hits the timeline does not have; strokes the lane lacks
	for _, s := range state.Diff {
		if bits>>uint(s)&1 == 1 {
			extra = append(extra, s)
		} else {
			missing = append(missing, s)
		}
	}
	var repairs []Repair
	if len(state.Diff) <= toggleMax {
		var intents []json.RawMessage
		for _, s := range state.Diff {
			intents = append(intents, toggleIntent(x.Pattern, x.Lane, s))
		}
		var label string
		switch {
		case len(extra) == 1 && len(missing) == 1:
			label = fmt.Sprintf("move step %d to step %d", extra[0]+1, missing[0]+1)
		case len(extra) > 0 && len(missing) == 0:
			label = fmt.Sprintf("remove the %s at %s %s", plural(len(extra), "hit", "hits"), plural(len(extra), "step", "steps"), stepList(extra))
		case len(missing) > 0 && len(extra) == 0:
			label = fmt.Sprintf("add the %s at %s %s", plural(len(missing), "hit", "hits"), plural(len(missing), "step", "steps"), stepList(missing))
		default:
			label = fmt.Sprintf("toggle steps %s", stepList(state.Diff))
		}
		repairs = append(repairs, Repair{Label: label, Intents: intents})
	}
	if hasIntentKind("setrhythm") {
		repairs = append(repairs, Repair{
			Label:   fmt.Sprintf("write the lane as %s", timelineWords(tl.Name)),
			Intents: []json.RawMessage{intentJSON(map[string]any{"kind": "setrhythm", "entity": "pattern:" + x.Pattern, "lane": x.Lane, "timeline": tl.ID})},
		})
	} else if len(state.Diff) > toggleMax {
		var intents []json.RawMessage
		for _, s := range extra {
			intents = append(intents, restIntent(x.Pattern, x.Lane, s))
		}
		for _, s := range missing {
			intents = append(intents, hitIntent(x.Pattern, x.Lane, s, "x", 1, 100))
		}
		repairs = append(repairs, Repair{Label: fmt.Sprintf("write the lane as %s", timelineWords(tl.Name)), Intents: intents})
	}
	return repairs
}

func (c *readCtx) timelineRotatedRepairs(x Rhythm, row drumRow) []Repair {
	if !hasIntentKind("varyrhythm") {
		return nil
	}
	amount := ((-row.Timeline.Rotation)%x.Steps + x.Steps) % x.Steps
	return []Repair{{
		Label:   fmt.Sprintf("rotate the lane by %d steps to start on the timeline's first stroke", amount),
		Intents: []json.RawMessage{intentJSON(map[string]any{"kind": "varyrhythm", "entity": "pattern:" + x.Pattern, "lane": x.Lane, "operation": "rotate", "amount": amount})},
	}}
}

func (c *readCtx) hitOutsideRepairs(x Rhythm, row drumRow, none []int) []Repair {
	var repairs []Repair
	n := x.Nearest
	// Smallest first: when the hits outside are the whole of what separates the
	// lane from its cell and the cell lacks as many as the lane has too many,
	// move each hit to the step it should be on.
	if n != nil && len(n.Extra) == len(none) && len(n.Extra) == len(n.Missing) {
		same := true
		for i := range none {
			same = same && none[i] == n.Extra[i]
		}
		if same {
			_, pairs := musicmath.CircleMatch(x.Steps, n.Extra, n.Missing)
			var intents []json.RawMessage
			var words []string
			for _, p := range pairs {
				velocity, ratchet, chance := c.hitDetails(x.Pattern, x.Lane, p[0])
				intents = append(intents, restIntent(x.Pattern, x.Lane, p[0]), hitIntent(x.Pattern, x.Lane, p[1], velocity, ratchet, chance))
				words = append(words, fmt.Sprintf("step %d to step %d", p[0]+1, p[1]+1))
			}
			repairs = append(repairs, Repair{Label: "move " + strings.Join(words, " and "), Intents: intents})
		}
	}
	var remove []json.RawMessage
	for _, s := range none {
		remove = append(remove, restIntent(x.Pattern, x.Lane, s))
	}
	repairs = append(repairs, Repair{Label: fmt.Sprintf("remove the %d hits", len(none)), Intents: remove})
	if intent, words, ok := nearestSetRhythm(x); ok && hasIntentKind("setrhythm") {
		repairs = append(repairs, Repair{Label: fmt.Sprintf("write the lane as %s", words), Intents: []json.RawMessage{intent}})
	}
	return repairs
}

// nearestSetRhythm writes the lane's nearest cell as a setrhythm intent.
func nearestSetRhythm(x Rhythm) (json.RawMessage, string, bool) {
	n := x.Nearest
	if n == nil {
		return nil, "", false
	}
	entity := "pattern:" + x.Pattern
	switch n.Class {
	case "euclidean":
		if n.Euclid == nil {
			return nil, "", false
		}
		words := fmt.Sprintf("E(%d,%d)", n.Euclid.K, n.Euclid.N)
		if n.Euclid.Rotation != 0 {
			words += fmt.Sprintf(" delayed %d", n.Euclid.Rotation)
		}
		return intentJSON(map[string]any{"kind": "setrhythm", "entity": entity, "lane": x.Lane, "onsets": n.Euclid.K, "period": n.Euclid.N, "rotate": n.Euclid.Rotation}), words, true
	case "pulse":
		offset := strings.IndexByte(n.Cell, 'x')
		if offset < 0 {
			return nil, "", false
		}
		words := fmt.Sprintf("a hit every %d steps", len(n.Cell))
		if offset != 0 {
			words += fmt.Sprintf(" from step %d", offset+1)
		}
		return intentJSON(map[string]any{"kind": "setrhythm", "entity": entity, "lane": x.Lane, "onsets": 1, "period": len(n.Cell), "rotate": offset}), words, true
	case "timeline":
		tl, ok := musicmath.TimelineByID(n.Timeline)
		if !ok {
			return nil, "", false
		}
		base := tl.Rhythm()
		for s := 0; s < base.N; s++ {
			if base.Rotate(s).String() == n.Cell {
				words := timelineWords(tl.Name)
				if s != 0 {
					words += fmt.Sprintf(" delayed %d", s)
				}
				return intentJSON(map[string]any{"kind": "setrhythm", "entity": entity, "lane": x.Lane, "timeline": tl.ID, "rotate": s}), words, true
			}
		}
	}
	return nil, "", false
}
