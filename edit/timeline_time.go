package edit

import (
	"fmt"
	"strconv"
	"strings"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/taproot/walk"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
)

// EditTimelineTime inserts, deletes, or duplicates whole bars across every
// track of a named arrangement, including its markers and controls.
//
// Example: {"kind":"edittimelinetime","action":"duplicate","bar":1,"bars":2}
type EditTimelineTime struct {
	Action string `json:"action" cicada:"required"` // insert, delete, or duplicate
	Bar    int    `json:"bar" cicada:"required"`    // one-based first bar
	Bars   int    `json:"bars" cicada:"required"`   // length of the edit, in bars
}

func (EditTimelineTime) Kind() string { return "edittimelinetime" }

func init() {
	Register("edittimelinetime", func() Intent { return &EditTimelineTime{} })
	Handle("edittimelinetime", func(ctx *Context, intent Intent) error {
		return editTimelineTime(ctx, intent.(*EditTimelineTime))
	})
}

const timelineLimit = 1<<53 - 1
const timelineEnd = timelineLimit + 1

// Each part transfers a half-open interval of the old arrangement to a new
// location. Copied parts keep the material but receive new placement IDs.
type timelinePart struct {
	start, end, shift int64
	copy              bool
}

type timelineTime struct {
	action     string
	start, end int64
	meter      seq.MeterMap
	parts      []timelinePart
}

func (p timelinePart) contains(tick int64) bool { return p.start <= tick && tick < p.end }

func timelineForEdit(in *EditTimelineTime, meter seq.MeterMap, songEnd int64) (timelineTime, error) {
	if in.Bar < 1 || in.Bar > 1<<20 || in.Bars < 1 || in.Bars > 1<<20 || in.Bar-1+in.Bars > 1<<20 {
		return timelineTime{}, refuse("time_range", "", "choose a first bar and a positive number of bars within the score time limit")
	}
	first, after := int64(in.Bar-1), int64(in.Bar-1+in.Bars)
	start, end := meter.BarStart(first), meter.BarStart(after)
	if start >= songEnd || in.Action != "insert" && after > meter.BarsUntil(songEnd) {
		return timelineTime{}, refuse("time_range", "", "choose bars within the arrangement")
	}
	t := timelineTime{action: in.Action, start: start, end: end, meter: meter}
	duration := end - start
	if in.Action != "delete" && songEnd > timelineLimit-duration {
		return timelineTime{}, refuse("time_range", "bars", "the edited arrangement would exceed the score time limit")
	}
	switch in.Action {
	case "insert":
		t.parts = []timelinePart{{end: start}, {start: start, end: timelineEnd, shift: duration}}
	case "delete":
		t.parts = []timelinePart{{end: start}, {start: end, end: timelineEnd, shift: -duration}}
	case "duplicate":
		t.parts = []timelinePart{{end: end}, {start: start, end: end, shift: duration, copy: true}, {start: end, end: timelineEnd, shift: duration}}
	default:
		return timelineTime{}, refuse("invalid_action", "action", "choose Insert bars, Delete bars, or Duplicate bars")
	}
	return t, nil
}

type timelineChanges struct {
	moved, copied, split, removed int
	phaseChanged                  bool
	end                           int64
}

func editTimelineTime(ctx *Context, in *EditTimelineTime) error {
	if ctx.Options.CaptureGuard != nil {
		if err := ctx.Options.CaptureGuard(); err != nil {
			return err
		}
	}
	plan, err := ctx.CurrentPlan()
	if err != nil {
		return err
	}
	if !plan.HasArrange {
		return refuse("requires_named_arrangement", "", "time edits need a named arrangement")
	}
	score, _, err := ctx.ParseProject()
	if err != nil {
		return err
	}
	if score == nil || score.Arrange == nil {
		return fmt.Errorf("fix the arrange block before editing its time")
	}
	var songEnd int64
	for _, p := range score.Arrange.Placements {
		songEnd = max(songEnd, p.AtTick+p.LengthTicks)
	}
	t, err := timelineForEdit(in, score.MeterMap(), songEnd)
	if err != nil {
		return err
	}
	file := timelineOwner(ctx, score.Arrange.Position)
	before, ok := ctx.FileSource(file)
	if !ok {
		return fmt.Errorf("arrangement is outside the editable project sources")
	}
	after, changes, err := patchTimelineArrangement(before, file, score, plan, t)
	if err != nil {
		return err
	}
	ctx.Source, ctx.plan = stageProjectSource(ctx, file, before, after), nil
	if err := patchTimelineAutomation(ctx, score, plan, t, changes.end); err != nil {
		return err
	}
	if changes.phaseChanged {
		ctx.warn("Song-phased patterns follow their new bar positions. Their phase or seeded passes can change.")
	}
	word := map[string]string{"insert": "Inserted", "delete": "Deleted", "duplicate": "Duplicated"}[in.Action]
	unit := "bars"
	if in.Bars == 1 {
		unit = "bar"
	}
	label := fmt.Sprintf("%s %d %s at bar %d", word, in.Bars, unit, in.Bar)
	ctx.SetLabel(label)
	ctx.Respond("message", label)
	ctx.Respond("moved", changes.moved)
	ctx.Respond("copied", changes.copied)
	ctx.Respond("split", changes.split)
	ctx.Respond("removed", changes.removed)
	if changes.split != 0 {
		ctx.warn("Clips were cut at the edited bar lines. Notes, seeded repeats and effect tails can restart at the joins.")
	}
	return nil
}

func timelineOwner(ctx *Context, position notation.Position) string {
	if position.File != "" {
		return position.File
	}
	return ctx.Options.Path
}

func patchTimelineArrangement(source []byte, file string, score *notation.Score, plan *Plan, t timelineTime) ([]byte, timelineChanges, error) {
	var changes timelineChanges
	root, walker, err := notation.ParseTree(source)
	if err != nil {
		return nil, changes, err
	}
	var block *gts.Node
	for i := 0; i < root.NamedChildCount(); i++ {
		if n := root.NamedChild(i); walker.Type(n) == "arrange_decl" {
			block = n
			break
		}
	}
	if block == nil || root.HasError() {
		return nil, changes, fmt.Errorf("fix the arrange block before editing its time")
	}
	taken := make(map[string]bool)
	placements := make(map[string]notation.Placement)
	for _, p := range score.Arrange.Placements {
		taken[p.Name], placements[p.Name] = true, p
	}
	markers := make(map[string]int64)
	for _, m := range score.Arrange.Markers {
		taken[m.Name], markers[m.Name] = true, m.AtTick
	}
	name := func(base string) string {
		next := boundedName(base, func(id string) bool { return taken[id] || plan.Names[id] })
		taken[next] = true
		return next
	}
	nl := Newline(source)
	var spans []Span
	var copies, content strings.Builder
	var end int64
	keptClips := 0
	for i := 0; i < block.NamedChildCount(); i++ {
		n := block.NamedChild(i)
		kind := walker.Type(n)
		if kind != "place_decl" && kind != "marker_decl" {
			continue
		}
		id := walker.Text(walker.Field(n, "name"))
		var keep bool
		var zeroOffset bool
		for _, part := range t.parts {
			settings := PlacementSettings{}
			if kind == "marker_decl" {
				at := markers[id]
				if !part.contains(at) {
					continue
				}
				if at+part.shift > timelineLimit {
					return nil, changes, refuse("time_range", "bars", "marker %s would move beyond the score time limit", id)
				}
				if part.shift != 0 {
					settings.At = FormatPosition(t.meter, at+part.shift)
				}
			} else {
				p := placements[id]
				start, stop := max(p.AtTick, part.start), min(p.AtTick+p.LengthTicks, part.end)
				if start >= stop {
					continue
				}
				zeroOffset = false
				if start != p.AtTick || stop != p.AtTick+p.LengthTicks {
					clip, declaration, err := timelineClipWindow(score, plan, t.meter, p, start, stop, name)
					if err != nil {
						return nil, changes, err
					}
					settings.Length = strconv.FormatInt(stop-start, 10) + "ticks"
					settings.Content = clip
					// The new clip window starts where the offset and the cut put it.
					zeroOffset = declaration != "" && p.OffsetFrames != 0
					if declaration != "" {
						content.WriteString(nl + strings.ReplaceAll(declaration, "\n", nl) + nl)
					}
					changes.split++
				}
				if start+part.shift != p.AtTick {
					settings.At = FormatPosition(t.meter, start+part.shift)
				}
				if p.SongPhase() && part.shift != 0 {
					changes.phaseChanged = true
				}
				end = max(end, stop+part.shift)
				keptClips++
			}
			if part.copy || keep {
				row, err := timelineCopyRegion(source, n, walker, name(id), &settings, zeroOffset)
				if err != nil {
					return nil, changes, err
				}
				copies.WriteString("  " + row + nl)
				if kind == "place_decl" && part.copy {
					changes.copied++
				}
				continue
			}
			keep = true
			patches, err := placementFieldSpans(n, walker, &settings, 0, file)
			if err != nil {
				return nil, changes, err
			}
			spans = append(spans, patches...)
			if zeroOffset {
				if span, ok := placementOffsetSpan(n, walker, 0, file); ok {
					spans = append(spans, span)
				}
			}
			if kind == "place_decl" && part.shift != 0 {
				changes.moved++
			}
		}
		if !keep {
			spans = append(spans, Span{int(n.StartByte()), int(n.EndByte()), "", file})
			if kind == "place_decl" {
				changes.removed++
			}
		}
	}
	if keptClips == 0 {
		return nil, changes, refuse("empty_arrangement", "", "the edit would remove every clip from the arrangement")
	}
	changes.end = end
	tempo, err := timelineTempoSpans(source, file, block, walker, plan, t, end)
	if err != nil {
		return nil, changes, err
	}
	spans = append(spans, tempo...)
	if copies.Len() > 0 {
		at := int(block.EndByte()) - 1
		spans = append(spans, Span{at, at, nl + copies.String(), file})
	}
	if content.Len() > 0 {
		at := int(block.EndByte())
		spans = append(spans, Span{at, at, content.String(), file})
	}
	updated, err := PatchSpans(source, file, spans)
	return updated, changes, err
}

// placementOffsetSpan rewrites a placement's offset to zero: a cut that moved
// the offset into a new clip window leaves none for the placement to skip.
func placementOffsetSpan(node *gts.Node, walker *walk.Walker, offset int, file string) (Span, bool) {
	for i := 0; i < node.NamedChildCount(); i++ {
		param := node.NamedChild(i)
		if walker.Type(param) == "param_decl" && walker.Text(walker.Field(param, "name")) == "offset" {
			value := walker.Field(param, "value")
			return Span{int(value.StartByte()) - offset, int(value.EndByte()) - offset, "0frames", file}, true
		}
	}
	return Span{}, false
}

func timelineCopyRegion(source []byte, node *gts.Node, walker *walk.Walker, name string, settings *PlacementSettings, zeroOffset bool) (string, error) {
	start := int(node.StartByte())
	patches, err := placementFieldSpans(node, walker, settings, start, "")
	if err != nil {
		return "", err
	}
	if zeroOffset {
		if span, ok := placementOffsetSpan(node, walker, start, ""); ok {
			patches = append(patches, span)
		}
	}
	id := walker.Field(node, "name")
	patches = append(patches, Span{int(id.StartByte()) - start, int(id.EndByte()) - start, name, ""})
	text, err := PatchSpans(source[start:node.EndByte()], "", patches)
	return string(text), err
}
