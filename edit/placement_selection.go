package edit

import (
	"fmt"
	"strconv"
	"strings"

	gts "github.com/odvcencio/gotreesitter"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
)

// EditPlacementSelection moves or duplicates named placements together on
// their tracks. The earliest selected placement starts at At. A duplicate
// without At starts after the whole selection on the first compatible tick.
//
// Example: {"kind":"editplacementselection","placements":["drum-verse","bass-verse"],"action":"duplicate","at":"@9.1.1"}
type EditPlacementSelection struct {
	Placements []string `json:"placements" cicada:"required"` // selected placement names
	Action     string   `json:"action" cicada:"required"`     // move or duplicate
	At         string   `json:"at,omitempty"`                 // destination of the earliest placement
}

func (EditPlacementSelection) Kind() string { return "editplacementselection" }

func init() {
	Register("editplacementselection", func() Intent { return &EditPlacementSelection{} })
	Handle("editplacementselection", func(ctx *Context, intent Intent) error {
		return editPlacementSelection(ctx, intent.(*EditPlacementSelection))
	})
}

func editPlacementSelection(ctx *Context, in *EditPlacementSelection) error {
	duplicate := in.Action == "duplicate"
	if !duplicate && in.Action != "move" {
		return fmt.Errorf("choose Move or Duplicate")
	}
	if len(in.Placements) == 0 {
		return fmt.Errorf("select at least one clip in Arrange")
	}
	source, file, err := arrangementFile(ctx)
	if err != nil {
		return err
	}
	plan, err := ctx.CurrentPlan()
	if err != nil {
		return err
	}
	placements := make(map[string]Placement, len(plan.Placements))
	for _, place := range plan.Placements {
		placements[place.ID] = place
	}
	tracks := make(map[string]string, len(plan.Tracks))
	for _, track := range plan.Tracks {
		tracks[track.ID] = track.Kind
	}
	const maxTick = 1<<53 - 1
	start, end, step := int64(maxTick), int64(0), int64(1)
	selected := make(map[string]Placement, len(in.Placements))
	for _, id := range in.Placements {
		p, ok := placements[id]
		if !ok {
			return fmt.Errorf("placement %q is missing from the arrangement", id)
		}
		if _, seen := selected[id]; seen {
			return fmt.Errorf("placement %q is selected more than once", id)
		}
		selected[id] = p
		start, end = min(start, p.AtTick), max(end, p.AtTick+p.LengthTicks)
		if tracks[p.Track] != "audio" {
			step = seq.TicksPerStep
		}
	}
	offset := (end - start + step - 1) / step * step
	if at := strings.TrimSpace(in.At); at != "" {
		tick, err := notation.MusicalTicks(ctx.MeterMap(), at, true)
		if err != nil {
			return fmt.Errorf("start position: %w", err)
		}
		offset = tick - start
	} else if !duplicate {
		return fmt.Errorf("enter a Start at position to move the selection")
	}
	if offset%step != 0 {
		return fmt.Errorf("shift the selection by a multiple of %d ticks to keep its pattern clips on the grid", step)
	}
	if !duplicate && offset == 0 {
		return fmt.Errorf("the selection is already at that position")
	}
	if end+offset > maxTick {
		return fmt.Errorf("the last clip in the selection would end past the last tick")
	}
	updated, ids, err := patchPlacementSelection(source, file, plan, selected, offset, duplicate)
	if err != nil {
		return err
	}
	ctx.Source, ctx.plan = stageProjectSource(ctx, file, source, updated), nil
	verb := "Moved"
	if duplicate {
		verb = "Duplicated"
	}
	ctx.SetLabel(fmt.Sprintf("%s %d clips", verb, len(ids)))
	ctx.Respond("placements", ids)
	return nil
}

// Patch the whole selection against the same CST, then let Apply validate the
// finished arrangement. A move may overlap its former position.
func patchPlacementSelection(source []byte, file string, plan *Plan, selected map[string]Placement, offset int64, duplicate bool) ([]byte, []string, error) {
	root, walker, err := notation.ParseTree(source)
	if err != nil {
		return nil, nil, err
	}
	var arrange *gts.Node
	for i := 0; i < root.NamedChildCount(); i++ {
		if child := root.NamedChild(i); walker.Type(child) == "arrange_decl" {
			arrange = child
			break
		}
	}
	if arrange == nil || root.HasError() {
		return nil, nil, fmt.Errorf("fix the arrange block before editing the selection")
	}
	taken := make(map[string]bool)
	for _, p := range plan.Placements {
		taken[p.ID] = true
	}
	for _, marker := range plan.Markers {
		taken[marker.ID] = true
	}
	var spans []Span
	ids := make([]string, 0, len(selected))
	var copies strings.Builder
	newline := Newline(source)
	for i := 0; i < arrange.NamedChildCount(); i++ {
		decl := arrange.NamedChild(i)
		if walker.Type(decl) != "place_decl" {
			continue
		}
		id := walker.Text(walker.Field(decl, "name"))
		p, chosen := selected[id]
		if !chosen {
			continue
		}
		at := strconv.FormatInt(p.AtTick+offset, 10) + "ticks"
		if duplicate {
			id = boundedName(id, func(name string) bool { return taken[name] || plan.Names[name] })
			taken[id] = true
			text, err := placementCopy(source, decl, walker, id, at, strconv.FormatInt(p.LengthTicks, 10)+"ticks")
			if err != nil {
				return nil, nil, err
			}
			copies.WriteString("  " + text + newline)
		} else {
			fields, err := placementFieldSpans(decl, walker, &PlacementSettings{At: at}, 0, file)
			if err != nil {
				return nil, nil, err
			}
			spans = append(spans, fields...)
		}
		ids = append(ids, id)
	}
	if len(ids) != len(selected) {
		return nil, nil, fmt.Errorf("the selected declarations are no longer in the arrange block")
	}
	if duplicate {
		at := int(arrange.EndByte()) - 1
		prefix := ""
		if source[at-1] != '\n' {
			prefix = newline
		}
		spans = append(spans, Span{at, at, prefix + copies.String(), file})
	}
	updated, err := PatchSpans(source, file, spans)
	return updated, ids, err
}
