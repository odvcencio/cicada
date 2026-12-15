package main

import (
	"fmt"
	"math"
	"strconv"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// conductorPlan builds the intents for one conductor gesture over the
// one-based bars first..last inclusive: a tempo step at every bar in the
// range, ramping from fromBPM to toBPM, plus a level point at the first
// and last bar of each selected track, ramping from fromDB to toDB.
//
// The curve is "linear" or "smooth". Tempo steps are individual values,
// so linear interpolates between the endpoints and smooth applies the
// cubic smoothstep 3t²−2t³ to the interpolation fraction; the level
// points carry the same word as their automation shape. Tempo values
// are rounded to the project's milli-BPM precision, so the endpoints
// are exactly fromBPM and toBPM.
//
// A bar that already has a tempo step is updated through OldAt (the
// edit refuses a plain add on an occupied bar), and a level lane point
// already sitting on an endpoint bar is likewise named through OldAt.
// Nothing else in the project is rewritten: a selected level lane that
// holds a point strictly between the first and last bars makes the
// whole plan fail instead of silently erasing that point.
//
// The plan is a pure function of p: it reads the project and returns
// intents, mutating nothing.
func conductorPlan(p *project.Project, first, last, fromBPM, toBPM int, curve string, tracks []string, fromDB, toDB int) ([]edit.Intent, error) {
	if p == nil {
		return nil, fmt.Errorf("conductor plan needs a project")
	}
	if p.Arrange == nil {
		return nil, fmt.Errorf("conductor plan needs an arrangement: the project has no arrange block")
	}
	switch curve {
	case "linear", "smooth":
	default:
		return nil, fmt.Errorf("conductor plan curve %q: choose linear or smooth", curve)
	}
	if fromBPM < 20 || fromBPM > 300 || toBPM < 20 || toBPM > 300 {
		return nil, fmt.Errorf("conductor plan tempo must be 20 to 300 BPM, got %d to %d", fromBPM, toBPM)
	}
	if fromDB < -60 || fromDB > 6 || toDB < -60 || toDB > 6 {
		return nil, fmt.Errorf("conductor plan level must be -60 to +6 dB, got %d to %d dB", fromDB, toDB)
	}
	if first < 1 {
		return nil, fmt.Errorf("conductor plan first bar must be at least 1, got %d", first)
	}
	if last <= first {
		return nil, fmt.Errorf("conductor plan last bar %d must be after first bar %d", last, first)
	}
	// One tempo point per bar, and one gesture rewrites at most 16.
	if points := last - first + 1; points > 16 {
		return nil, fmt.Errorf("conductor plan spans %d tempo points (bars %d..%d); at most 16 points per plan", points, first, last)
	}

	existingTracks := make(map[string]bool, len(p.Tracks))
	for _, track := range p.Tracks {
		existingTracks[track.ID] = true
	}
	selected := make(map[string]bool, len(tracks))
	for _, id := range tracks {
		if id == "" || !existingTracks[id] {
			return nil, fmt.Errorf("conductor plan track %q does not exist in this project", id)
		}
		if selected[id] {
			return nil, fmt.Errorf("conductor plan track %q is listed more than once", id)
		}
		selected[id] = true
	}
	if len(selected) > 6 {
		return nil, fmt.Errorf("conductor plan selects %d distinct tracks; at most 6 per plan", len(selected))
	}

	// A declared meter must be one the song can actually be read on:
	// MeterMap silently falls back to 4/4 for an invalid meter, which
	// would place every bar line at the wrong tick.
	if p.Meter != nil {
		m := p.Meter
		if !seq.ValidMeter(int64(m.Numerator), int64(m.Denominator)) {
			return nil, fmt.Errorf("conductor plan needs a valid meter, got %d/%d", m.Numerator, m.Denominator)
		}
		groups := 0
		for _, group := range m.Groups {
			if group < 1 || group > 32 {
				return nil, fmt.Errorf("conductor plan meter %d/%d has an invalid beat group %d", m.Numerator, m.Denominator, group)
			}
			groups += group
		}
		if len(m.Groups) > 0 && groups != m.Numerator {
			return nil, fmt.Errorf("conductor plan meter %d/%d beat groups add up to %d", m.Numerator, m.Denominator, groups)
		}
	}
	meterMap := p.MeterMap()
	barTick := func(bar int) (int64, error) {
		tick, ok := meterMap.PositionTick(int64(bar), 1, 1)
		if !ok {
			return 0, fmt.Errorf("conductor plan bar %d is not a bar line in the song meter", bar)
		}
		if _, offset := meterMap.BarAt(tick); offset != 0 {
			return 0, fmt.Errorf("conductor plan bar %d is not a bar line in the song meter", bar)
		}
		return tick, nil
	}
	firstTick, err := barTick(first)
	if err != nil {
		return nil, err
	}
	lastTick, err := barTick(last)
	if err != nil {
		return nil, err
	}

	// The song ends where its placements end (markers do not extend
	// it); a scene song's length reads the same way when a fixture
	// carries one instead.
	endTick := p.SongEndTick()
	for _, placement := range p.Arrange.Placements {
		endTick = max(endTick, placement.AtTick+placement.LengthTicks)
	}
	if endTick <= 0 {
		return nil, fmt.Errorf("conductor plan needs a song with at least one bar")
	}
	if lastTick >= endTick {
		return nil, fmt.Errorf("conductor plan bar %d starts at tick %d, at or after the song end tick %d", last, lastTick, endTick)
	}

	tempoAt := make(map[int]bool, len(p.Arrange.Tempos))
	for _, step := range p.Arrange.Tempos {
		tempoAt[step.Bar+1] = true // TempoChange.Bar is zero-based.
	}

	intents := make([]edit.Intent, 0, last-first+1+2*len(tracks))
	span := last - first
	for bar := first; bar <= last; bar++ {
		fraction := float64(bar-first) / float64(span)
		if curve == "smooth" {
			fraction = fraction * fraction * (3 - 2*fraction)
		}
		bpm := float64(fromBPM) + float64(toBPM-fromBPM)*fraction
		bpm = math.Round(bpm*1000) / 1000
		at := fmt.Sprintf("@%d.1.1", bar)
		intent := &edit.SetArrangementTempo{
			At:    at,
			Value: strconv.FormatFloat(bpm, 'f', -1, 64),
		}
		if tempoAt[bar] {
			intent.OldAt = at
		}
		intents = append(intents, intent)
	}

	for _, id := range tracks {
		path := id + ".level"
		var firstExisting, lastExisting bool
		for _, lane := range p.Automation {
			if lane.Path != path {
				continue
			}
			for _, point := range lane.Points {
				switch {
				case point.Tick > firstTick && point.Tick < lastTick:
					return nil, fmt.Errorf("conductor plan refused: %s already has an automation point at %s strictly between bars %d and %d; remove that point or choose a range that ends at it", path, notation.TickPosition(meterMap, point.Tick), first, last)
				case point.Tick == firstTick:
					firstExisting = true
				case point.Tick == lastTick:
					lastExisting = true
				}
			}
		}
		firstPoint := &edit.SetAutomationPoint{
			Entity: edit.EntityID("param:" + path),
			At:     fmt.Sprintf("@%d.1.1", first),
			Value:  strconv.Itoa(fromDB) + "dB",
			Shape:  curve,
		}
		if firstExisting {
			firstPoint.OldAt = firstPoint.At
		}
		intents = append(intents, firstPoint)

		lastPoint := &edit.SetAutomationPoint{
			Entity: edit.EntityID("param:" + path),
			At:     fmt.Sprintf("@%d.1.1", last),
			Value:  strconv.Itoa(toDB) + "dB",
			Shape:  curve,
		}
		if lastExisting {
			lastPoint.OldAt = lastPoint.At
		}
		intents = append(intents, lastPoint)
	}
	return intents, nil
}
