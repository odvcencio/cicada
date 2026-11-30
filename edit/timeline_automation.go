package edit

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/taproot/walk"
	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/notation"
)

func patchTimelineAutomation(ctx *Context, score *notation.Score, plan *Plan, t timelineTime, end int64) error {
	lanes := make(map[string]map[string]bool)
	var files []string
	for _, lane := range score.Automation {
		file := timelineOwner(ctx, lane.Position)
		if lanes[file] == nil {
			files = append(files, file)
			lanes[file] = make(map[string]bool)
		}
		lanes[file][lane.Path] = true
	}
	slices.Sort(files)
	for _, file := range files {
		before, ok := ctx.FileSource(file)
		if !ok {
			return fmt.Errorf("automation in %s is outside the editable project sources", file)
		}
		root, walker, err := notation.ParseTree(before)
		if err != nil {
			return err
		}
		var spans []Span
		for i := 0; i < root.NamedChildCount(); i++ {
			n := root.NamedChild(i)
			if walker.Type(n) != "automate_decl" {
				continue
			}
			path := walker.Text(walker.Field(n, "path"))
			if !lanes[file][path] {
				continue
			}
			patches, err := timelineAutomationSpans(before, file, n, walker, path, plan, t, end)
			if err != nil {
				return err
			}
			spans = append(spans, patches...)
			delete(lanes[file], path)
		}
		if len(lanes[file]) != 0 {
			return fmt.Errorf("an automation lane in %s is missing from its source", file)
		}
		if len(spans) != 0 {
			after, err := PatchSpans(before, file, spans)
			if err != nil {
				return err
			}
			ctx.Source, ctx.plan = stageProjectSource(ctx, file, before, after), nil
		}
	}
	return nil
}

func timelineAutomationSpans(source []byte, file string, block *gts.Node, walker *walk.Walker, path string, plan *Plan, t timelineTime, end int64) ([]Span, error) {
	points, err := readTimelineRows(block, walker, "automation_point", t)
	if err != nil {
		return nil, err
	}
	if len(points) == 0 {
		return nil, fmt.Errorf("automation %s needs at least one control point", path)
	}
	// A shaped ramp has only one value at its endpoint. Replacing that value
	// with a splice value would also reshape the music leading up to the cut.
	for i := 1; i < len(points); i++ {
		a, b := points[i-1], points[i]
		if b.shape == "step" || a.value == b.value {
			continue
		}
		if t.action != "insert" && a.tick < t.end && (t.end < b.tick || t.action == "duplicate" && t.end == b.tick) {
			return nil, automationSeam(path, t, t.end)
		}
		if a.tick < t.start && (t.start < b.tick || t.action == "delete" && t.start == b.tick) {
			return nil, automationSeam(path, t, t.start)
		}
	}
	pointAt := func(tick int64) int {
		index := -1
		for i, point := range points {
			if point.tick > tick {
				break
			}
			index = i
		}
		return index
	}
	var moved []movedTimelineRow
	lastValue := ""
	for j, part := range t.parts {
		at := part.start + part.shift
		if part.start >= part.end || at > end {
			continue
		}
		state := pointAt(part.start)
		seam := j > 0 && t.action != "insert"
		if seam && (state < 0 || points[state].tick != part.start) {
			value := ""
			if state >= 0 {
				value = points[state].value
			} else if lastValue != "" {
				value, err = timelineAutomationDefault(path, plan, points[0].value)
				if err != nil {
					return nil, err
				}
			}
			if value != "" && value != lastValue {
				moved = append(moved, movedTimelineRow{index: -1, tick: at, text: notation.TickPosition(t.meter, at) + " " + value + " step"})
				lastValue = value
			}
		}
		for i, point := range points {
			if !part.contains(point.tick) || point.tick+part.shift > end {
				continue
			}
			next := movedTimelineRow{index: i, tick: point.tick + part.shift, copy: part.copy}
			if seam && point.tick == part.start && lastValue != "" && point.shape != "step" {
				next.text = notation.TickPosition(t.meter, next.tick) + " " + point.value + " step"
			}
			if t.action == "insert" && point.tick == t.start && i > 0 && point.shape != "step" && points[i-1].value != point.value {
				// Preserve the ramp to an authored endpoint. The shifted point
				// has the same value, so the new bars hold it until playback resumes.
				moved = append(moved, movedTimelineRow{index: i, tick: point.tick, copy: true})
			}
			moved = append(moved, next)
			lastValue = point.value
		}
	}
	if len(moved) == 0 {
		return []Span{{int(block.StartByte()), int(block.EndByte()), "", file}}, nil
	}
	spans, err := patchTimelineRows(source, file, block, t, points, moved)
	if err != nil {
		return nil, err
	}
	recalls, err := readTimelineRows(block, walker, "automation_recall", t)
	if err != nil {
		return nil, err
	}
	var movedRecalls []movedTimelineRow
	for _, part := range t.parts {
		for i, recall := range recalls {
			tick := recall.tick + part.shift
			if part.contains(recall.tick) && tick >= moved[0].tick && tick <= end {
				movedRecalls = append(movedRecalls, movedTimelineRow{index: i, tick: tick, copy: part.copy})
			}
		}
	}
	patches, err := patchTimelineRows(source, file, block, t, recalls, movedRecalls)
	return append(spans, patches...), err
}

func automationSeam(path string, t timelineTime, tick int64) error {
	return refuse("automation_boundary", "", "automation %s is moving at %s. Choose a bar line where the curve is held", path, FormatPosition(t.meter, tick))
}

func timelineAutomationDefault(path string, plan *Plan, first string) (string, error) {
	missing := fmt.Errorf("automation %s starts during the copied range. Add an initial point to set its value before the copy", path)
	if plan.ResolveParam == nil {
		return "", missing
	}
	param, err := plan.ResolveParam(path)
	if err != nil || param.Value == nil {
		return "", missing
	}
	descriptor, value := param.Descriptor, *param.Value
	if paramdefs.IsTrackSend(descriptor) && (first == "off" || strings.HasSuffix(strings.ToLower(first), "db")) {
		if value == 0 {
			return "off", nil
		}
		value = 20 * detmath.Log10(value)
		if value < paramdefs.SendMinDB || value > paramdefs.SendMaxDB {
			return "", missing
		}
		return strconv.FormatFloat(value, 'f', -1, 64) + "dB", nil
	}
	descriptor.DisplayStep = 0
	return CanonicalMixerLiteral(descriptor, json.RawMessage(strconv.FormatFloat(value, 'f', -1, 64)))
}
