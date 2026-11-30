package edit

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/taproot/walk"
	"m31labs.dev/cicada/notation"
)

type timelineRow struct {
	node, position *gts.Node
	tick           int64
	value, shape   string
}

type movedTimelineRow struct {
	index int // -1 for an inserted control value
	tick  int64
	copy  bool
	text  string // replacement for a new row or a discontinuity
}

func readTimelineRows(block *gts.Node, walker *walk.Walker, kind string, t timelineTime) ([]timelineRow, error) {
	var rows []timelineRow
	for i := 0; i < block.NamedChildCount(); i++ {
		n := block.NamedChild(i)
		if walker.Type(n) != kind {
			continue
		}
		at := walker.Field(n, "at")
		tick, err := notation.PositionTick(t.meter, walker.Text(at))
		if err != nil {
			return nil, err
		}
		rows = append(rows, timelineRow{n, at, tick, walker.Text(walker.Field(n, "value")), walker.Text(walker.Field(n, "shape"))})
	}
	return rows, nil
}

func timelineTempoSpans(source []byte, file string, block *gts.Node, walker *walk.Walker, plan *Plan, t timelineTime, end int64) ([]Span, error) {
	rows, err := readTimelineRows(block, walker, "arrangement_tempo", t)
	if err != nil {
		return nil, err
	}
	var moved []movedTimelineRow
	current := plan.TempoMilli
	for _, part := range t.parts {
		if part.start >= part.end || part.start+part.shift >= end {
			continue
		}
		wanted := plan.TempoMilli
		for _, step := range plan.TempoChanges {
			at := t.meter.BarStart(int64(step.Bar))
			if at > part.start {
				break
			}
			wanted = step.BPMMilli
		}
		explicit := slices.ContainsFunc(rows, func(row timelineRow) bool { return row.tick == part.start })
		if wanted != current && !explicit {
			tick := part.start + part.shift
			moved = append(moved, movedTimelineRow{index: -1, tick: tick,
				text: "tempo " + notation.TickPosition(t.meter, tick) + " " + strconv.FormatFloat(float64(wanted)/1000, 'f', -1, 64)})
			current = wanted
		}
		for i, row := range rows {
			if part.contains(row.tick) && row.tick+part.shift < end {
				moved = append(moved, movedTimelineRow{index: i, tick: row.tick + part.shift, copy: part.copy})
				value, _ := strconv.ParseFloat(row.value, 64)
				current = int(float64(value*1000) + .5)
			}
		}
	}
	return patchTimelineRows(source, file, block, t, rows, moved)
}

// Retained controls stay in their source order. Inserted copies go before
// the next retained control, keeping comments attached to the original rows.
func patchTimelineRows(source []byte, file string, block *gts.Node, t timelineTime, rows []timelineRow, moved []movedTimelineRow) ([]Span, error) {
	var spans []Span
	var inserts strings.Builder
	kept := make([]bool, len(rows))
	nl := Newline(source)
	insertText := func(at int) string {
		prefix := ""
		if at > 0 && source[at-1] != '\n' {
			prefix = nl
		}
		return prefix + inserts.String()
	}
	for _, next := range moved {
		if next.index < 0 {
			inserts.WriteString("  " + next.text + nl)
			continue
		}
		row := rows[next.index]
		start, stop := int(row.node.StartByte()), int(row.node.EndByte())
		if next.copy || next.text != "" || inserts.Len() > 0 {
			text := next.text
			if text == "" {
				text = string(source[start:stop])
				if row.tick != next.tick {
					at, end := int(row.position.StartByte())-start, int(row.position.EndByte())-start
					text = text[:at] + notation.TickPosition(t.meter, next.tick) + text[end:]
				}
			}
			if next.copy {
				inserts.WriteString("  " + text + nl)
				continue
			}
			if inserts.Len() > 0 {
				at := attachedCommentStart(source, start, int(block.StartByte()))
				if at == start {
					text = insertText(at) + "  " + text
				} else {
					spans = append(spans, Span{at, at, insertText(at), file})
				}
				inserts.Reset()
			}
			if text != string(source[start:stop]) {
				spans = append(spans, Span{start, stop, text, file})
			}
		} else if row.tick != next.tick {
			spans = append(spans, Span{int(row.position.StartByte()), int(row.position.EndByte()), notation.TickPosition(t.meter, next.tick), file})
		}
		if kept[next.index] {
			return nil, fmt.Errorf("a timeline edit would retain the same control twice")
		}
		kept[next.index] = true
	}
	if inserts.Len() > 0 {
		at := closeBraceLineStart(source, int(block.StartByte()), int(block.EndByte()))
		spans = append(spans, Span{at, at, insertText(at), file})
	}
	for i, row := range rows {
		if !kept[i] {
			spans = append(spans, Span{int(row.node.StartByte()), int(row.node.EndByte()), "", file})
		}
	}
	return spans, nil
}
