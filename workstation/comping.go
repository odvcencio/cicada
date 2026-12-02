package main

import (
	"fmt"
	"math"
	"strconv"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/workstation/control"
	"m31labs.dev/gosx"
)

const compLaneColorCount = 8

type compCrossfadeBadge struct {
	Tick        int64
	CrossfadeMS float64
	LeftTake    string
	RightTake   string
}

func compTakeColorMap(lanes []vocalLane) map[string]int {
	colors := make(map[string]int, len(lanes))
	for i, lane := range lanes {
		colors[lane.ID] = i % compLaneColorCount
	}
	return colors
}

func compPhraseCrossfadeMS(seg control.VocalPhrase) float64 {
	if seg.CrossfadeMS == nil || math.IsNaN(*seg.CrossfadeMS) || math.IsInf(*seg.CrossfadeMS, 0) {
		return 0
	}
	return max(0.0, min(100.0, *seg.CrossfadeMS))
}

func compCrossfadeBadges(segments []control.VocalPhrase, end int64) []compCrossfadeBadge {
	var badges []compCrossfadeBadge
	for i := 1; i < len(segments); i++ {
		prev, cur := segments[i-1], segments[i]
		if cur.Start < prev.End || cur.Start > prev.End+1 || cur.Start >= end {
			continue
		}
		ms := compPhraseCrossfadeMS(cur)
		if cur.CrossfadeMS == nil && prev.CrossfadeMS != nil {
			ms = compPhraseCrossfadeMS(prev)
		}
		badges = append(badges, compCrossfadeBadge{
			Tick:        cur.Start,
			CrossfadeMS: ms,
			LeftTake:    prev.Take,
			RightTake:   cur.Take,
		})
	}
	return badges
}

func compSwipeSelection(anchor, head, laneStart, laneEnd, songEnd, grid int64) control.VocalRange {
	hi := min(laneEnd, songEnd)
	if hi <= laneStart {
		return control.VocalRange{Start: laneStart, End: laneStart}
	}
	return control.SelectVocalRange(anchor, head, laneStart, hi, grid)
}

func compCycleTake(lanes []vocalLane, currentID string, region control.VocalRange, end int64, dir int) (string, control.VocalRange, bool) {
	if len(lanes) < 2 {
		return "", control.VocalRange{}, false
	}
	step := 1
	if dir < 0 {
		step = -1
	}
	idx := 0
	for i, lane := range lanes {
		if lane.ID == currentID {
			idx = i
			break
		}
	}
	n := len(lanes)
	for off := 1; off < n; off++ {
		cand := lanes[(idx+off*step+n*2)%n]
		hi := min(cand.End, end)
		if hi <= cand.Start {
			continue
		}
		if cand.Start < region.End && hi > region.Start {
			start := max(cand.Start, region.Start)
			stop := min(hi, region.End)
			if stop > start {
				return cand.ID, control.VocalRange{Start: start, End: stop}, true
			}
		}
	}
	span := max(int64(1), region.End-region.Start)
	for off := 1; off < n; off++ {
		cand := lanes[(idx+off*step+n*2)%n]
		hi := min(cand.End, end)
		if hi <= cand.Start {
			continue
		}
		stop := min(hi, cand.Start+span)
		return cand.ID, control.VocalRange{Start: cand.Start, End: stop}, true
	}
	return "", control.VocalRange{}, false
}

func compSummaryStripRow(meterMap seq.MeterMap, track string, lanes []vocalLane, comps []vocalCompProjection, colors map[string]int, end int64) gosx.Node {
	percent := func(tick int64) string {
		return fmt.Sprintf("%.6f%%", 100*float64(tick)/float64(max(int64(1), end)))
	}
	names := make(map[string]string, len(lanes))
	for _, lane := range lanes {
		names[lane.ID] = lane.Label
	}
	var regions []gosx.Node
	var segCount int
	for _, comp := range comps {
		if comp.Track != track {
			continue
		}
		segCount = len(comp.Segments)
		for _, seg := range comp.Segments {
			colorIdx := colors[seg.Take]
			xfade := compPhraseCrossfadeMS(seg)
			label := names[seg.Take] + " · " + vocalPosition(meterMap, seg.Start) + " → " + vocalPosition(meterMap, seg.End) + " · " + control.VocalGainText(seg.GainDB)
			text := names[seg.Take] + " · " + control.VocalGainText(seg.GainDB)
			if xfade > 0 {
				text += fmt.Sprintf(" · ×%.0fms", xfade)
			}
			regions = append(regions, gosx.El("button", gosx.Attrs(
				gosx.Attr("type", "button"),
				gosx.Attr("class", "vocal-comp-region"),
				gosx.Attr("data-comp-color", strconv.Itoa(colorIdx)),
				gosx.Attr("data-vocal-pick", seg.Take),
				gosx.Attr("data-vocal-start", seg.Start),
				gosx.Attr("data-vocal-end", seg.End),
				gosx.Attr("data-vocal-gain-db", seg.GainDB),
				gosx.Attr("data-comp-crossfade-ms", strconv.FormatFloat(xfade, 'f', -1, 64)),
				gosx.Attr("style", "left:"+percent(seg.Start)+";width:"+percent(seg.End-seg.Start)),
				gosx.Attr("title", label),
				gosx.Attr("aria-label", "Choose "+label),
			), gosx.Text(text)))
			regions = append(regions, gosx.El("button", gosx.Attrs(
				gosx.Attr("type", "button"),
				gosx.Attr("class", "vocal-comp-audition"),
				gosx.Attr("data-comp-color", strconv.Itoa(colorIdx)),
				gosx.Attr("data-vocal-audition-segment", seg.Take),
				gosx.Attr("data-vocal-start", seg.Start),
				gosx.Attr("data-vocal-end", seg.End),
				gosx.Attr("data-vocal-gain-db", seg.GainDB),
				gosx.Attr("style", "left:"+percent(seg.End)),
				gosx.Attr("title", "Audition "+label),
				gosx.Attr("aria-label", "Audition "+label),
			), gosx.Text("▶")))
		}
		for _, badge := range compCrossfadeBadges(comp.Segments, end) {
			badgeText := fmt.Sprintf("⇄ %.0fms", badge.CrossfadeMS)
			regions = append(regions, gosx.El("button", gosx.Attrs(
				gosx.Attr("type", "button"),
				gosx.Attr("class", "vocal-comp-xfade-badge"),
				gosx.Attr("data-vocal-xfade-badge", badge.RightTake),
				gosx.Attr("data-vocal-start", badge.Tick),
				gosx.Attr("data-comp-xfade-ms", strconv.FormatFloat(badge.CrossfadeMS, 'f', -1, 64)),
				gosx.Attr("style", "left:"+percent(badge.Tick)),
				gosx.Attr("title", fmt.Sprintf("Join crossfade %.0f ms — click to adjust", badge.CrossfadeMS)),
				gosx.Attr("aria-label", fmt.Sprintf("Join crossfade %.0f ms", badge.CrossfadeMS)),
			), gosx.Text(badgeText)))
		}
	}
	regions = append(regions, gosx.El("div", gosx.Attrs(
		gosx.Attr("class", "vocal-comp-swipe-ghost"),
		gosx.Attr("data-vocal-swipe-ghost", ""),
		gosx.BoolAttr("hidden"),
		gosx.Attr("aria-hidden", "true"),
	)))
	countLabel := "No phrases yet"
	if segCount == 1 {
		countLabel = "1 phrase"
	} else if segCount > 1 {
		countLabel = fmt.Sprintf("%d phrases", segCount)
	}
	return gosx.El("div", gosx.Attrs(gosx.Attr("class", "vocal-lane-row vocal-comp-row")),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "vocal-lane-label")),
			gosx.Text("Chosen vocal"),
			gosx.El("small", gosx.Text(countLabel)),
		),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "vocal-lane-track vocal-comp-track"), gosx.Attr("data-vocal-comp-track", "")), gosx.Fragment(regions...)),
	)
}

func compQuickCrossfadeBar(crossfadeMS float64, active bool) gosx.Node {
	var presets []gosx.Node
	for _, ms := range []float64{0, 5, 15, 30, 50} {
		label := fmt.Sprintf("%.0f ms", ms)
		presets = append(presets, gosx.El("button", gosx.Attrs(
			gosx.Attr("type", "button"),
			gosx.Attr("class", "vocal-xfade-preset"),
			gosx.Attr("data-vocal-xfade-preset", strconv.FormatFloat(ms, 'f', -1, 64)),
			gosx.Attr("aria-pressed", strconv.FormatBool(math.Abs(crossfadeMS-ms) < 0.05)),
			gosx.Attr("disabled", active),
		), gosx.Text(label)))
	}
	return gosx.El("div", gosx.Attrs(gosx.Attr("class", "vocal-comp-xfade-bar"), gosx.Attr("role", "group"), gosx.Attr("aria-label", "Quick crossfade controls")),
		gosx.El("span", gosx.Attrs(gosx.Attr("class", "vocal-xfade-title")), gosx.Text("Join crossfade")),
		gosx.El("strong", gosx.Attrs(gosx.Attr("class", "vocal-xfade-readout"), gosx.Attr("data-vocal-xfade-readout", "")), gosx.Text(fmt.Sprintf("%.0f ms", crossfadeMS))),
		gosx.Fragment(presets...),
		gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-vocal-xfade-step", "-5"), gosx.Attr("disabled", active), gosx.Attr("aria-label", "Decrease crossfade by 5 ms")), gosx.Text("−5 ms")),
		gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-vocal-xfade-step", "5"), gosx.Attr("disabled", active), gosx.Attr("aria-label", "Increase crossfade by 5 ms")), gosx.Text("+5 ms")),
		gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("class", "vocal-xfade-apply"), gosx.Attr("data-vocal-xfade-apply", ""), gosx.Attr("disabled", active)), gosx.Text("Apply crossfade")),
		gosx.El("span", gosx.Attrs(gosx.Attr("class", "muted vocal-xfade-hint")), gosx.Text("Drag across lanes to swipe · [ / ] cycle takes")),
	)
}
