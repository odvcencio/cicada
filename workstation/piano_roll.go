package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/workstation/ui"
	"m31labs.dev/gosx"
)

func rollNoteJSON(note edit.NoteRef) string {
	data, _ := json.Marshal(note)
	return string(data)
}

func pianoRollEdit(v workspace, csrf, target, pattern string, played bool) gosx.Node {
	if strings.Contains(pattern, ".") {
		return gosx.Fragment()
	}
	var expr gosx.Node = gosx.Fragment()
	if played {
		expr = gosx.El("div", gosx.Attrs(gosx.BoolAttr("hidden"), gosx.BoolAttr("data-roll-expr-edit")),
			ui.Form(ui.FormProps{Action: "/__actions/pattern", CSRF: csrf, Revision: v.Revision, ReturnTo: target, Class: "action-form"},
				hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation), hidden("action", "performed-gesture-batch"),
				hidden("pattern", pattern), hidden("lane", "bend"), hidden("samples", "")))
	}
	return gosx.Fragment(
		gosx.El("div", gosx.Attrs(gosx.BoolAttr("hidden"), gosx.BoolAttr("data-roll-edit")),
			ui.Form(ui.FormProps{Action: "/__actions/notes", CSRF: csrf, Revision: v.Revision, ReturnTo: target, Class: "action-form"},
				hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation), hidden("pattern", pattern), hidden("edit", ""), hidden("op", ""),
				hidden("roll_at", ""), hidden("roll_pitch", ""), hidden("roll_step", ""))),
		expr)
}

func pianoRollTools(played, readOnly bool) gosx.Node {
	button := func(action, label string) gosx.Node {
		return gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-roll-view", action)), gosx.Text(label))
	}
	var snap gosx.Node = gosx.Fragment()
	if played && !readOnly {
		snap = gosx.El("label", gosx.Attrs(gosx.Attr("class", "roll-snap")), gosx.Text("Snap"),
			gosx.El("select", gosx.Attrs(gosx.BoolAttr("data-roll-snap"), gosx.Attr("aria-label", "Note snap")),
				gosx.El("option", gosx.Attrs(gosx.Attr("value", "240")), gosx.Text("1/16")),
				gosx.El("option", gosx.Attrs(gosx.Attr("value", "120")), gosx.Text("1/32")),
				gosx.El("option", gosx.Attrs(gosx.Attr("value", "1")), gosx.Text("Off"))))
	}
	var draw gosx.Node = gosx.Fragment()
	if played && !readOnly {
		draw = gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-roll-view", "draw"), gosx.Attr("aria-pressed", "false")), gosx.Text("Draw notes"))
	}
	var allOverlaps gosx.Node = gosx.Fragment()
	if played && !readOnly {
		// Off (the default): a selected note takes a drawn stroke alone.
		// On: the stroke applies to every note it overlaps.
		allOverlaps = gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.BoolAttr("data-roll-expr-all"), gosx.Attr("aria-pressed", "false"), gosx.Attr("title", "Draw on the selected note only, or on every overlapping note")), gosx.Text("All overlapping notes"))
	}
	var strips gosx.Node = gosx.Fragment()
	if played {
		stripBtn := func(lane, label string, active bool) gosx.Node {
			return gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-roll-strip", lane),
				gosx.Attr("aria-pressed", strconv.FormatBool(active))), gosx.Text(label))
		}
		strips = gosx.El("div", gosx.Attrs(gosx.Attr("class", "roll-strip-tabs"), gosx.Attr("role", "group"), gosx.Attr("aria-label", "Controller lanes")),
			stripBtn("velocity", "Velocity", true),
			stripBtn("bend", "Pitch Bend", false),
			stripBtn("pressure", "Pressure", false),
			stripBtn("timbre", "Timbre", false))
	}
	return gosx.El("div", gosx.Attrs(gosx.Attr("class", "roll-view"), gosx.BoolAttr("data-roll-tools"), gosx.BoolAttr("hidden")),
		button("fit", "Fit clip"), button("zoom", "Zoom in"), button("expand", "Expand roll"), draw, allOverlaps, snap, strips)
}

func rollPlaybackAttrs(p project.Pattern, song *project.Project, track, placement string) gosx.AttrList {
	at, stop, phase := rollPhase(song, placement)
	return gosx.Attrs(gosx.Attr("data-roll-length", p.DurationTicks()), gosx.Attr("data-roll-meter", meterName(song.Meter)),
		gosx.Attr("data-roll-track", track), gosx.Attr("data-roll-placement", placement), gosx.Attr("data-roll-origin", at),
		gosx.Attr("data-roll-stop", stop), gosx.Attr("data-roll-phase", phase))
}

func rollPhase(p *project.Project, placement string) (at, stop, phase int64) {
	if placement != "" && p.Arrange != nil {
		for _, place := range p.Arrange.Placements {
			if place.ID == placement {
				if place.SongPhase {
					phase = place.AtTick
				}
				return place.AtTick, place.AtTick + place.LengthTicks, phase
			}
		}
	}
	return 0, 0, 0
}

func rollPosition(tick, length int64) string {
	return strconv.FormatFloat(100*float64(tick)/float64(length), 'f', 8, 64) + "%"
}

func performedRoll(v workspace, csrf string, p project.Pattern, selected int, track, placement, target string, noteURL func(int) string) gosx.Node {
	performance := p.Performance
	meter := v.Project.MeterMap()
	length := performance.LengthTicks
	readOnly := strings.Contains(p.ID, ".")
	var byPitch [128][]gosx.Node
	var bars, velocity, guides []gosx.Node
	exprByLane := map[string][]gosx.Node{}
	// Mark bars at any loop length. Add beats where they can be read and
	// bound the number of rendered guides independently of the score length.
	barStride := max(int64(1), (meter.BarsUntil(length)+63)/64)
	for bar := int64(0); meter.BarStart(bar) < length; bar += barStride {
		start := meter.BarStart(bar)
		bars = append(bars, gosx.El("span", gosx.Attrs(gosx.Attr("style", "left:"+rollPosition(start, length))), gosx.Text(strconv.FormatInt(bar+1, 10))))
		beats := int64(1)
		if barStride == 1 && meter.BarsUntil(length) <= 8 {
			beats = meter.BeatsInBar(bar)
		}
		for beat := int64(0); beat < beats; beat++ {
			tick := start + beat*meter.BeatTicks(bar)
			if tick < length {
				guides = append(guides, gosx.El("i", gosx.Attrs(gosx.Attr("style", "left:"+rollPosition(tick, length)), gosx.Attr("data-bar", beat == 0))))
			}
		}
	}
	low, high := 127, 0
	for i, note := range performance.Notes {
		pitch := int(note.Note) + int(p.Transpose)
		if pitch < 0 || pitch > 127 {
			continue
		}
		low, high = min(low, pitch), max(high, pitch)
		ref := edit.NoteRef{At: note.Tick, Pitch: int(note.Note), Length: note.EndTick - note.Tick, Velocity: int(note.Velocity)}
		raw := rollNoteJSON(ref)
		label := fmt.Sprintf("%s · %s · velocity %d", performancePitch(pitch), performancePosition(meter, note.Tick), note.Velocity)
		attrs := gosx.Attrs(gosx.Attr("class", "performed-roll-note"), gosx.Attr("href", noteURL(i)), gosx.Attr("aria-label", label),
			gosx.Attr("title", label), gosx.Attr("draggable", "false"), gosx.Attr("style", "left:"+rollPosition(note.Tick, length)+";width:"+rollPosition(ref.Length, length)),
			gosx.Attr("data-roll-note", raw), gosx.Attr("data-roll-end", "true"), gosx.Attr("data-pitch", pitch))
		if selected == i {
			attrs = append(attrs, gosx.Attr("aria-current", "true"))
		}
		byPitch[pitch] = append(byPitch[pitch], gosx.El("a", attrs))
		for _, lane := range []string{"bend", "pressure", "timbre"} {
			exprAttrs := gosx.Attrs(
				gosx.Attr("class", "played-expr-note"),
				gosx.Attr("style", "left:"+rollPosition(note.Tick, length)+";width:"+rollPosition(ref.Length, length)),
				gosx.Attr("data-note-index", i),
				gosx.Attr("data-note-start", note.Tick),
				gosx.Attr("data-note-end", note.EndTick),
				// Stored pitch (before pattern transpose): the identity a drawn
				// stroke captures alongside index, onset and end.
				gosx.Attr("data-note-pitch", int(note.Note)))
			if selected == i {
				exprAttrs = append(exprAttrs, gosx.Attr("data-note-selected", "true"))
			}
			exprNode := gosx.El("div", exprAttrs)
			if len(note.Expressions) > 0 {
				exprNode = gosx.El("div", exprAttrs,
					gosx.El("svg", gosx.Attrs(gosx.Attr("viewBox", "0 0 100 100"), gosx.Attr("preserveAspectRatio", "none"), gosx.Attr("aria-hidden", "true")),
						gosx.El("polyline", gosx.Attrs(gosx.Attr("fill", "none"), gosx.Attr("stroke", "currentColor"), gosx.Attr("stroke-width", "2"), gosx.Attr("vector-effect", "non-scaling-stroke"), gosx.Attr("points", exprNotePoints(lane, note))))))
			}
			exprByLane[lane] = append(exprByLane[lane], exprNode)
		}
		if readOnly {
			continue
		}
		slider := gosx.El("input", gosx.Attrs(gosx.Attr("type", "range"), gosx.Attr("name", "velocity"), gosx.Attr("min", "1"), gosx.Attr("max", "127"),
			gosx.Attr("value", note.Velocity), gosx.Attr("aria-label", "Velocity for "+label), gosx.Attr("aria-orientation", "vertical"), gosx.Attr("data-commit", "settle")))
		velocity = append(velocity, gosx.El("div", gosx.Attrs(gosx.Attr("class", "velocity-cell performed-velocity"), gosx.Attr("data-selected", selected == i),
			gosx.Attr("style", "left:"+rollPosition(note.Tick, length)+";--velocity:"+strconv.Itoa(int(note.Velocity))),
			gosx.Attr("data-value", note.Velocity), gosx.Attr("data-velocity-note", raw), gosx.Attr("data-note-index", i)), ui.Form(ui.FormProps{Action: "/__actions/notes", CSRF: csrf, Revision: v.Revision, ReturnTo: noteURL(i), Class: "action-form"},
			hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation), hidden("pattern", p.ID), hidden("op", "velocity"), hidden("note", raw), slider)))
	}
	low, high = max(0, low-1), min(127, high+1)
	low = max(0, min(low, high-11))
	high = min(127, max(high, low+11))
	var rows []gosx.Node
	keys := func(label string) gosx.Node {
		return gosx.El("span", gosx.Attrs(gosx.Attr("class", "roll-label")), gosx.Text(label))
	}
	rows = append(rows, gosx.El("div", gosx.Attrs(gosx.Attr("class", "roll-row played-ruler")), keys("BAR"), gosx.El("div", gosx.Attrs(gosx.Attr("class", "roll-time")), gosx.Fragment(bars...))))
	for pitch := high; pitch >= low; pitch-- {
		class := "roll-row"
		if strings.Contains(noteNames[pitch%12], "♯") {
			class += " black-key"
		}
		rows = append(rows, gosx.El("div", gosx.Attrs(gosx.Attr("class", class), gosx.Attr("data-roll-pitch", pitch)),
			keys(performancePitch(pitch)), gosx.El("div", gosx.Attrs(gosx.Attr("class", "roll-time")), gosx.Fragment(byPitch[pitch]...))))
	}
	rows = append(rows, gosx.El("div", gosx.Attrs(gosx.Attr("class", "roll-row played-velocity"), gosx.Attr("data-roll-strip-panel", "velocity"), gosx.Attr("role", "group"), gosx.Attr("aria-label", "Note velocity")),
		keys("Velocity"), gosx.El("div", gosx.Attrs(gosx.Attr("class", "roll-time")), gosx.Fragment(velocity...))))
	for _, lane := range []struct{ id, label string }{{"bend", "Pitch Bend"}, {"pressure", "Pressure"}, {"timbre", "Timbre"}} {
		rows = append(rows, gosx.El("div", gosx.Attrs(
			gosx.Attr("class", "roll-row played-expr-lane"),
			gosx.Attr("data-roll-strip-panel", lane.id),
			gosx.Attr("data-roll-expr-lane", lane.id),
			gosx.Attr("role", "group"),
			gosx.Attr("aria-label", lane.label),
			gosx.BoolAttr("hidden")),
			keys(lane.label),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "roll-time")), gosx.Fragment(exprByLane[lane.id]...))))
	}
	attrs := append(rollPlaybackAttrs(p, v.Project, track, placement), gosx.Attr("class", "grid-scroll piano-roll played-roll clip-pitched-roll"),
		gosx.Attr("role", "group"), gosx.Attr("aria-label", "Piano roll"), gosx.Attr("data-pattern-kind", "performance"), gosx.Attr("data-pattern-id", p.ID),
		gosx.Attr("data-roll-transpose", p.Transpose), gosx.Attr("style", "--roll-rows:"+strconv.Itoa(high-low+1)))
	return gosx.El("div", gosx.Attrs(gosx.Attr("class", "clip-roll-wrap")),
		pianoRollTools(true, readOnly),
		gosx.El("div", attrs, gosx.El("div", gosx.Attrs(gosx.Attr("class", "played-world"), gosx.BoolAttr("data-roll-world")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "played-guides"), gosx.Attr("aria-hidden", "true")), gosx.Fragment(guides...)),
			gosx.Fragment(rows...), rollPlayhead())),
		pianoRollEdit(v, csrf, target, p.ID, true))
}

func exprNotePoints(lane string, note project.PerformedNote) string {
	dur := note.EndTick - note.Tick
	if dur <= 0 {
		dur = 1
	}
	yFor := func(p project.NoteExpression) float64 {
		var norm float64
		switch lane {
		case "bend":
			norm = (float64(p.PitchCents) + 1200.0) / 2400.0
		case "pressure":
			norm = float64(p.Pressure)
		default:
			norm = float64(p.Timbre)
		}
		if norm < 0 {
			norm = 0
		} else if norm > 1 {
			norm = 1
		}
		return (1.0 - norm) * 100.0
	}
	baseY := yFor(project.NoteExpression{Timbre: 0.5})
	if len(note.Expressions) == 0 {
		return fmt.Sprintf("0,%.2f 100,%.2f", baseY, baseY)
	}
	var pts []string
	lastY := baseY
	if note.Expressions[0].Tick > 0 {
		pts = append(pts, fmt.Sprintf("0,%.2f", baseY))
	}
	for _, ex := range note.Expressions {
		x := 100.0 * float64(ex.Tick) / float64(dur)
		if x < 0 {
			x = 0
		} else if x > 100 {
			x = 100
		}
		y := yFor(ex.Value)
		pts = append(pts, fmt.Sprintf("%.2f,%.2f", x, y))
		lastY = y
	}
	if note.Expressions[len(note.Expressions)-1].Tick < dur {
		pts = append(pts, fmt.Sprintf("100,%.2f", lastY))
	}
	return strings.Join(pts, " ")
}

func rollPlayhead() gosx.Node {
	return gosx.El("i", gosx.Attrs(gosx.Attr("class", "roll-playhead"), gosx.BoolAttr("data-roll-playhead"), gosx.Attr("aria-hidden", "true"), gosx.BoolAttr("hidden")))
}
