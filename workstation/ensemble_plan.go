package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/project"
)

// All tools produce ordinary score edits. Studio previews and applies the same
// envelope, so there is no parallel song state for the player to interpret.
func ensemblePlan(p *project.Project, f url.Values) ([]edit.Intent, error) {
	var bad error
	number := func(key string) int {
		n, err := strconv.Atoi(f.Get(key))
		if err != nil && bad == nil {
			bad = fmt.Errorf("Enter a whole number for %s.", key)
		}
		return n
	}
	mode := f.Get("mode")
	switch mode {
	case "recorded":
		players, voices := number("players"), number("voices")
		if bad != nil {
			return nil, bad
		}
		op := &edit.SetSectionSize{Name: f.Get("sampler"), Players: players, Voices: voices}
		for _, c := range []struct {
			key  string
			dest **float64
		}{
			{"pressure_depth", &op.PressureDepth}, {"breath", &op.Breath}, {"independence", &op.Independence},
		} {
			if !f.Has(c.key) {
				continue
			}
			n, err := strconv.ParseFloat(f.Get(c.key), 64)
			if err != nil || !(n >= 0 && n <= 1) {
				return nil, fmt.Errorf("Enter a number from 0 to 1 for %s.", c.key)
			}
			*c.dest = &n
		}
		return []edit.Intent{op}, nil
	case "conductor":
		first, last, start, end, low, high := number("first"), number("last"), number("start"), number("end"), number("low"), number("high")
		if bad != nil {
			return nil, bad
		}
		return conductorPlan(p, first, last, start, end, f.Get("curve"), f["part"], low, high)
	case "stage":
		center, width, depth := number("center"), number("width"), number("depth")
		if bad != nil {
			return nil, bad
		}
		return seatingPlan(p, f["part"], f.Get("room"), center, width, depth)
	}
	var perf *project.Performance
	id := f.Get("pattern")
	for _, pattern := range p.Patterns {
		if pattern.ID == id {
			perf = pattern.Performance
			break
		}
	}
	if perf == nil {
		return nil, fmt.Errorf("Choose a played pattern first.")
	}
	target := edit.EntityID("pattern:" + id)
	var ops []edit.Intent
	switch mode {
	case "touch":
		ops = append(ops, &edit.ShapeTouch{Entity: target, StartVelocity: number("start"), EndVelocity: number("end"), Looseness: number("looseness"), Accent: number("accent"), Seed: number("seed")})
	case "motif":
		ops = append(ops, &edit.DevelopMotif{Entity: target, Operation: f.Get("operation"), Semitones: number("semitones"), Delay: int64(number("delay"))})
	case "voice", "guitar", "section":
		preset := f.Get("preset")
		count, spread := 1, 0
		switch mode {
		case "voice":
			preset = "cantabile"
		case "guitar":
			if !slices.Contains([]string{"bridge-pick", "palm-stack"}, preset) {
				return nil, fmt.Errorf("Choose a guitar.")
			}
		case "section":
			count, spread = number("players"), number("spread")
			if count < 1 || count > 4 || spread < 0 || spread > 200 || !slices.Contains([]string{"bow-desk", "cane-reed"}, preset) {
				return nil, fmt.Errorf("Choose a string or reed section with 1–4 players and a spread of 0–200.")
			}
		}
		// Copy one region into independent tracks. A repeated use of the source
		// elsewhere in the arrangement must never acquire the new part.
		place := f.Get("placement")
		var start string
		if p.Arrange != nil {
			for _, x := range p.Arrange.Placements {
				if x.ID == place && x.Content == id {
					start = strconv.FormatInt(x.AtTick, 10) + "ticks"
					break
				}
			}
		}
		if start == "" {
			return nil, fmt.Errorf("Choose a placement of %s in the arrangement.", id)
		}
		for player := 0; player < count; player++ {
			base := preset
			if count > 1 {
				base += "-" + strconv.Itoa(player+1)
			}
			track := availableInstrumentTrack(p, base)
			pattern := availablePatternName(p, track)
			region := track + "-take"
			voice := &edit.AddPreset{Instrument: availableInstrumentName(p, base+"-sound"), Track: track, Preset: preset}
			ops = append(ops, voice,
				&edit.DuplicatePattern{Entity: target, Name: pattern},
				&edit.CopyPlacement{Entity: edit.EntityID("placement:" + place), Name: region, Settings: &edit.PlacementSettings{At: start, Track: track, Content: pattern}})
			part := edit.EntityID("pattern:" + pattern)
			set := func(owner, key string, v float64) {
				ops = append(ops, &edit.SetParam{Entity: edit.EntityID("param:" + owner + "." + key), Value: json.RawMessage(strconv.FormatFloat(v, 'f', 4, 64))})
			}
			switch mode {
			case "section":
				// Vary attacks independently of score time. This keeps a player's
				// held notes on the grid while softening the common bow or reed onset.
				bright, attack := 1800, 170
				if preset == "cane-reed" {
					bright, attack = 1550, 42
				}
				voice.Params = map[string]float64{"attack": float64(attack + player*19), "brightness": float64(bright + []int{0, 154, -112, 61}[player])}
				if preset == "bow-desk" {
					voice.Params["vibrato_depth"] = 0.004 + 0.0015*float64(player)
				}
				if count > 1 {
					set(track, "pan", float64(spread)*(float64(player)/float64(count-1)-.5)/100)
				}
				set(track, "level", []float64{-5, -8, -11, -13}[count-1])
			case "voice":
				if shift := number("harmony"); shift != 0 {
					ops = append(ops, &edit.ShapePerformancePitch{Entity: part, Operation: "transpose", Semitones: shift})
				}
				ops = append(ops, &edit.SingSyllables{Entity: part, Lyrics: f.Get("lyrics"), Glide: number("glide")})
			case "guitar":
				bend, drive := number("bend"), number("drive")
				if bend < -200 || bend > 200 || drive < 0 || drive > 100 {
					return nil, fmt.Errorf("Bend must be within two semitones and drive within 0–100.")
				}
				if bend != 0 {
					// Draw before picking. The strum scales gestures with their strings.
					draw := &edit.DrawPerformedExpression{Entity: part, Lane: "bend"}
					for i, note := range perf.Notes {
						if len(note.Expressions) > 0 || note.Group != 0 {
							return nil, fmt.Errorf("Choose zero bend to keep the existing gestures.")
						}
						draw.Samples = append(draw.Samples, edit.ExpressionSample{NoteIndex: i, Tick: 0}, edit.ExpressionSample{NoteIndex: i, Tick: max(1, (note.EndTick-note.Tick)/3), Value: float64(bend)})
					}
					ops = append(ops, draw)
				}
				ops = append(ops, &edit.PickChords{Entity: part, Direction: f.Get("direction"), Spacing: number("spacing"), Mute: number("mute")})
				if drive > 0 {
					amp := track + "-amp"
					ops = append(ops, &edit.AddEffect{Name: amp, EffectKind: "ampcab", InsertOn: track})
					set(amp, "drive", float64(drive)/100)
					set(amp, "output", -5)
				}
			}
		}
	default:
		return nil, fmt.Errorf("Choose an ensemble tool.")
	}
	if bad != nil {
		return nil, bad
	}
	return ops, nil
}
