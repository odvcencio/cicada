package main

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/workstation/internal/placementlist"
	"m31labs.dev/cicada/workstation/ui"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
)

func placementURL(id string) string { return "/?panel=session&placement=" + url.QueryEscape(id) }

func (s *studioApp) placementForm(v workspace, csrf, id string, children ...gosx.Node) gosx.Node {
	children = append([]gosx.Node{hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation)}, children...)
	return ui.Form(ui.FormProps{Action: "/__actions/arrange", CSRF: csrf, Revision: v.Revision, ReturnTo: placementURL(id), Class: "action-form"}, children...)
}

// The ruler and the Section picker use the same revision-checked transport
// action. Markers at one tick share their space and keep their own names.
func (s *studioApp) placementMarkerLane(v workspace, csrf, selected string, sections []project.Section, ticks int64) gosx.Node {
	var groups []gosx.Node
	meter := v.Project.MeterMap()
	for first := 0; first < len(sections); {
		next := first + 1
		for next < len(sections) && sections[next].AtTick == sections[first].AtTick {
			next++
		}
		start, limit := sections[first].AtTick, ticks
		if next < len(sections) {
			limit = sections[next].AtTick
		}
		if sections[first].EndTick > start {
			limit = sections[first].EndTick
		}
		var marks []gosx.Node
		for _, mark := range sections[first:next] {
			name := mark.ID + " " + placementPosition(meter, start)
			if mark.EndTick == start {
				marks = append(marks, gosx.El("span", gosx.Attrs(gosx.Attr("class", "placement-marker"), gosx.Attr("title", name)), gosx.Text(mark.ID)))
				continue
			}
			name = "Loop " + mark.ID + " from " + placementPosition(meter, start) + " to " + placementPosition(meter, mark.EndTick)
			button := gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("class", "placement-marker"), gosx.Attr("data-loop-section", mark.ID), gosx.Attr("aria-label", name), gosx.Attr("title", name)), gosx.Text(mark.ID))
			marks = append(marks, s.listeningForm(v, csrf, selected, hidden("action", "loopSection"), hidden("section", mark.ID), button))
		}
		style := fmt.Sprintf("left:%.6f%%;width:%.6f%%", 100*float64(start)/float64(ticks), 100*float64(limit-start)/float64(ticks))
		groups = append(groups, gosx.El("div", gosx.Attrs(gosx.Attr("class", "placement-marker-group"), gosx.Attr("style", style)), gosx.Fragment(marks...)))
		first = next
	}
	return gosx.Fragment(groups...)
}

func (s *studioApp) placementTimeline(v workspace, csrf string, placements []project.Placement, selected string, selection []string, end int64, rail func(string) gosx.Node, sections []project.Section) gosx.Node {
	p := v.Project
	meterMap := p.MeterMap()
	editTime := timelineTimeControls(v, csrf, selected, end, sections)
	for _, marker := range p.Arrange.Markers {
		end = max(end, marker.AtTick+meterMap.BarsTicks(marker.AtTick, 1))
	}
	bars := max(int64(1), meterMap.BarsUntil(end))
	ticks := meterMap.BarStart(bars)
	position := func(at int64) string { return strconv.FormatFloat(float64(at)*100/float64(ticks), 'f', 6, 64) + "%" }
	var ruler []gosx.Node
	// Keep the ruler bounded even for long arrangements; its scale remains
	// exact and the horizontally scrolling lanes still show every region.
	stride := max(int64(1), (bars+63)/64)
	for bar := int64(0); bar < bars; bar += stride {
		ruler = append(ruler, gosx.El("span", gosx.Attrs(gosx.Attr("class", "placement-bar"), gosx.Attr("data-placement-bar", strconv.FormatInt(bar+1, 10)), gosx.Attr("style", "left:"+position(meterMap.BarStart(bar)))), gosx.Text(strconv.FormatInt(bar+1, 10))))
	}
	ruler = append(ruler, s.placementMarkerLane(v, csrf, selected, sections, ticks))
	ruler = append(ruler, gosx.El("div", gosx.Attrs(gosx.Attr("class", "placement-loop-range"), gosx.BoolAttr("hidden"), gosx.Attr("aria-hidden", "true"))))
	ruler = append(ruler, gosx.El("div", gosx.Attrs(gosx.Attr("class", "placement-edit-range"), gosx.BoolAttr("hidden"), gosx.Attr("aria-hidden", "true"))))
	if rail == nil {
		rail = func(string) gosx.Node { return gosx.Fragment() }
	}
	// The corner above the track rail carries the same "Tracks" label as the
	// scene arrangement. It sits in an element, not a bare text node: the rail
	// cell is a grid whose first column is the 6 px colour bar, and bare text
	// would be laid out in that column, one letter to a line.
	rows := []gosx.Node{gosx.El("div", gosx.Attrs(gosx.Attr("class", "placement-row")), gosx.El("span", gosx.Attrs(gosx.Attr("class", "placement-track placement-ruler-label")), gosx.El("small", gosx.Text("Tracks"))), gosx.El("div", gosx.Attrs(gosx.Attr("class", "placement-ruler"), gosx.Attr("role", "group"), gosx.Attr("aria-label", "Bars")), gosx.Fragment(ruler...)))}
	byTrack := make(map[string][]int, len(p.Tracks))
	for i := range placements {
		name := placements[i].Track
		byTrack[name] = append(byTrack[name], i)
	}
	marked := make(map[string]bool, len(selection))
	for _, id := range selection {
		marked[id] = true
	}
	var audio *timelineAudio
	for trackIndex, track := range p.Tracks {
		placementHint := "Select this pattern placement to edit it. Drag to move; Option/Alt-drag copies. Shift-drag moves freely. Arrow keys use Snap step; Shift changes one bar. Escape cancels."
		placementAction := "pattern"
		if track.Kind == "audio" {
			placementHint = "Select this audio placement to edit it. Drag to move; Option/Alt-drag copies. Shift-drag moves freely. Arrow keys use Snap step; Shift changes one bar. Escape cancels."
			placementAction = "audio clip"
		}
		members := byTrack[track.ID]
		blocks := make([]gosx.Node, 0, len(members))
		var laneEnds []int64
		for _, i := range members {
			placement := placements[i]
			lane := 0
			for lane < len(laneEnds) && laneEnds[lane] > placement.AtTick {
				lane++
			}
			if lane == len(laneEnds) {
				laneEnds = append(laneEnds, 0)
			}
			laneEnds[lane] = placement.AtTick + placement.LengthTicks
			var phase int64
			if placement.SongPhase {
				phase = placement.AtTick
			}
			var overlay gosx.Node = gosx.Fragment()
			blockAttrs := gosx.Attrs(
				gosx.Attr("class", "placement-block"), gosx.Attr("data-placement-block", placement.ID),
				gosx.Attr("data-placement-at", strconv.FormatInt(placement.AtTick, 10)),
				gosx.Attr("data-placement-kind", track.Kind), gosx.Attr("data-placement-track", placement.Track), gosx.Attr("data-placement-content", placement.Content), gosx.Attr("data-placement-length", strconv.FormatInt(placement.LengthTicks, 10)),
				gosx.Attr("data-placement-selected", strconv.FormatBool(placement.ID == selected)),
				gosx.Attr("style", fmt.Sprintf("left:%s;width:%s;top:%dpx", position(placement.AtTick), position(placement.LengthTicks), 8+lane*68)))
			if len(placements) > placementlist.MaxInline {
				blockAttrs = append(blockAttrs, gosx.Attr("id", "studio-placement-block-"+placement.ID), gosx.Attr("data-placement-index", strconv.Itoa(i)))
			}
			if track.Kind == "audio" {
				var extraAttrs gosx.AttrList
				if audio == nil {
					audio = newTimelineAudio(p)
				}
				overlay, extraAttrs = audio.overlay(placement)
				blockAttrs = append(blockAttrs, extraAttrs...)
			}
			blocks = append(blocks, gosx.El("div", blockAttrs,
				placementSelectionItem(placement.ID, track.ID, marked[placement.ID]),
				gosx.El("a", gosx.Attrs(gosx.Attr("class", "placement-select"), gosx.Attr("href", placementURL(placement.ID)), gosx.Attr("draggable", "false"), gosx.Attr("title", placementHint), gosx.Attr("aria-label", "Edit placement "+placement.ID+": "+placementAction+" "+placement.Content)), gosx.El("strong", gosx.Text(placement.ID)), gosx.El("span", gosx.Text(placement.Content)), clipPreview(p, placement.Content, phase, placement.LengthTicks)),
				overlay,
				gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.BoolAttr("data-placement-resize"), gosx.Attr("aria-label", "Resize placement "+placement.ID), gosx.Attr("title", "Drag or use arrow keys to resize")), gosx.El("span", gosx.Attrs(gosx.Attr("aria-hidden", "true")), gosx.Text("⋮")))))
		}
		rows = append(rows, gosx.El("div", gosx.Attrs(gosx.Attr("class", "placement-row"), gosx.Attr("data-arrange-kind", track.Kind), gosx.Attr("data-track-color", strconv.Itoa(trackIndex%trackColors))),
			gosx.El("span", gosx.Attrs(gosx.Attr("class", "placement-track")), gosx.El("strong", gosx.Attrs(gosx.Attr("title", track.ID)), gosx.Text(track.ID)), gosx.El("small", gosx.Attrs(gosx.Attr("title", track.Kind)), gosx.Text(track.Kind)), rail(track.ID)),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "placement-lane"), gosx.Attr("data-draw-track", track.ID), gosx.Attr("data-placement-ticks", strconv.FormatInt(ticks, 10)), gosx.Attr("style", fmt.Sprintf("height:%dpx", max(1, len(laneEnds))*68+8)), gosx.Attr("role", "group"), gosx.Attr("aria-label", track.ID+" placements")), gosx.Fragment(blocks...))))
	}

	navigation := gosx.Attrs(gosx.BoolAttr("data-placement-navigation"), gosx.Attr("data-timeline-meter", meterName(p.Meter)), gosx.Attr("data-placement-bars", strconv.FormatInt(bars, 10)), gosx.Attr("data-timeline-ticks", strconv.FormatInt(ticks, 10)))
	meter := meterName(p.Meter)
	return gosx.El("section", navigation,
		arrangementTools(p, true, meterMap.BarTicks(0), meterMap.BeatTicks(0), meter),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "placement-edit-tools")), placementSelectionBar(v, csrf, selected, selection), editTime),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "grid-scroll placement-scroll"), gosx.Attr("aria-label", "Placement editor")),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "placement-timeline"), gosx.Attr("style", fmt.Sprintf("--placement-bars:%d", bars))),
				gosx.El("div", gosx.Attrs(gosx.Attr("class", "placement-playhead"), gosx.BoolAttr("data-placement-playhead"), gosx.BoolAttr("hidden"), gosx.Attr("aria-hidden", "true"))), gosx.Fragment(rows...))))
}

// Keep the selected inspector ready on first paint. Closed inspectors can
// each contain hundreds of fields and menu options, so cap the initial set
// in the Studio shell. The standalone workspace keeps its native forms.
const eagerPlacementCount = 16

type placementCatalog struct {
	tracks, contents []string
	kinds            map[string]string
	names            map[string]bool
	ends             map[string]int64
	meter            seq.MeterMap
}

func newPlacementCatalog(p *project.Project) placementCatalog {
	c := placementCatalog{
		kinds: make(map[string]string, len(p.Tracks)),
		names: make(map[string]bool, len(p.Arrange.Placements)+len(p.Arrange.Markers)),
		ends:  make(map[string]int64, len(p.Tracks)),
		meter: p.MeterMap(),
	}
	for _, track := range p.Tracks {
		c.tracks = append(c.tracks, track.ID)
		c.kinds[track.ID] = track.Kind
	}
	for _, pattern := range p.Patterns {
		c.contents = append(c.contents, pattern.ID)
	}
	for _, clip := range p.Clips {
		c.contents = append(c.contents, clip.Name)
	}
	for _, place := range p.Arrange.Placements {
		c.names[place.ID] = true
		c.ends[place.Track] = max(c.ends[place.Track], place.AtTick+place.LengthTicks)
	}
	for _, marker := range p.Arrange.Markers {
		c.names[marker.ID] = true
	}
	return c
}

func (c placementCatalog) newName(base string) string {
	if len(base) > 55 {
		base = base[:55]
	}
	name := base
	for i := 2; c.names[name]; i++ {
		name = fmt.Sprintf("%s-%d", base, i)
	}
	return name
}

func placementPatternLink(placement project.Placement) string {
	contentURL := patternContextURL(patternURL(placement.Content, 1, "", ""), placement.Track, "")
	return contentURL + "&placement=" + url.QueryEscape(placement.ID)
}

func (c placementCatalog) openLink(placement project.Placement) gosx.Node {
	contentURL := placementPatternLink(placement)
	attrs := gosx.Attrs(gosx.Attr("href", contentURL), gosx.BoolAttr("data-placement-open"))
	if c.kinds[placement.Track] == "audio" {
		attrs = gosx.Attrs(gosx.Attr("href", "/?panel=takes&clip="+url.QueryEscape(placement.Content)))
	}
	return gosx.El("a", attrs, gosx.Text("Edit "+placement.Content))
}

func (s *studioApp) placementFields(ctx *server.Context, v workspace, csrf string, placement project.Placement, c placementCatalog) gosx.Node {
	p := v.Project
	tracks, contents, newName := c.tracks, c.contents, c.newName
	copyStart := c.ends[placement.Track]
	copyStart = (copyStart + seq.TicksPerStep - 1) / seq.TicksPerStep * seq.TicksPerStep
	update := s.placementForm(v, csrf, placement.ID, hidden("action", "update"), hidden("name", placement.ID),
		field("Track", selectInput("track", placement.Track, tracks)), field("Pattern or clip", selectInput("content", placement.Content, contents)),
		field("Start", textInput("at", placementLiteral(c.meter, placement.AtTick, true))), field("Length", textInput("length", placementLiteral(c.meter, placement.LengthTicks, false))), submit("", "", "Update placement"))
	duplicate := s.placementForm(v, csrf, placement.ID, hidden("action", "duplicate"), hidden("name", placement.ID),
		field("Copy name", textInput("newName", newName(placement.ID+"-copy"))), field("Copy start", textInput("at", placementLiteral(c.meter, copyStart, true))),
		gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("data-placement-command", "duplicate"), gosx.Attr("data-placement-copy-name", newName(placement.ID+"-copy"))), gosx.Text("Duplicate placement")))
	removeAttrs := gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("name", "action"), gosx.Attr("value", "delete"), gosx.Attr("data-placement-command", "delete"))
	if len(p.Arrange.Placements) == 1 {
		removeAttrs = append(removeAttrs, gosx.BoolAttr("disabled"), gosx.Attr("title", "Keep at least one placement in the arrangement"))
	}
	remove := s.placementForm(v, csrf, "", hidden("name", placement.ID), gosx.El("button", removeAttrs, gosx.Text("Remove placement")))
	var split gosx.Node = gosx.Fragment()
	kind, found := c.kinds[placement.Track]
	audioTrack := kind == "audio"
	stepTrack := found && !audioTrack
	if audioTrack {
		for _, clip := range p.Clips {
			if clip.Name != placement.Content || placement.LengthTicks < 2 {
				continue
			}
			midpoint := placement.AtTick + placement.LengthTicks/2
			picker := gosx.El("input", gosx.Attrs(gosx.Attr("type", "number"), gosx.Attr("name", "at_tick"), gosx.Attr("value", strconv.FormatInt(midpoint, 10)), gosx.Attr("min", strconv.FormatInt(placement.AtTick+1, 10)), gosx.Attr("max", strconv.FormatInt(placement.AtTick+placement.LengthTicks-1, 10)), gosx.Attr("step", "1"), gosx.BoolAttr("required"), gosx.BoolAttr("data-studio-view-control"), gosx.Attr("aria-label", "Split position in ticks")))
			form := ui.Form(ui.FormProps{Action: "/__actions/split-placement", CSRF: csrf, Revision: v.Revision, ReturnTo: placementURL(placement.ID), Class: "action-form"}, hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation), hidden("name", placement.ID), targetField(placementTargetKey(placement)), field("Split position (ticks)", picker), submit("", "", "Split placement"))
			split = gosx.El("details", gosx.Attrs(gosx.Attr("class", "placement-split")), gosx.El("summary", gosx.Text("Split placement")), gosx.El("p", gosx.Text("Enter any whole tick strictly inside this audio placement. The split follows the recording within one source frame; it is exact only when the render rate matches the recording rate.")), form)
			break
		}
	}
	for _, pattern := range p.Patterns {
		if !stepTrack || pattern.ID != placement.Content {
			continue
		}
		step := int64(pattern.StepTicks)
		if step == 0 {
			step = seq.TicksPerStep
		}
		length := int64(pattern.Steps) * step
		if pattern.Performance != nil {
			length = pattern.Performance.LengthTicks
		}
		if length <= 0 || length >= placement.LengthTicks {
			break
		}
		// Bound rendering for very long placements; each option carries the
		// exact absolute tick while its label uses the score's meter map.
		count := (placement.LengthTicks - 1) / length
		var options []gosx.Node
		more := false
		for n := int64(1); n <= count; n++ {
			at := placement.AtTick + n*length
			if len(options) == 128 {
				more = true
				break
			}
			bar, beat, step, remainder := c.meter.Position(at)
			label := fmt.Sprintf("@%d.%d.%d", bar, beat, step)
			if remainder != 0 {
				label += fmt.Sprintf(" + %d ticks", remainder)
			}
			options = append(options, gosx.El("option", gosx.Attrs(gosx.Attr("value", strconv.FormatInt(at, 10))), gosx.Text(label)))
		}
		if len(options) == 0 {
			break
		}
		placeholder := gosx.El("option", gosx.Attrs(gosx.Attr("value", ""), gosx.BoolAttr("disabled"), gosx.BoolAttr("selected")), gosx.Text("Choose a position"))
		options = append([]gosx.Node{placeholder}, options...)
		picker := gosx.El("select", gosx.Attrs(gosx.Attr("name", "at_tick"), gosx.BoolAttr("data-studio-view-control"), gosx.BoolAttr("required"), gosx.Attr("aria-label", "Split position")), gosx.Fragment(options...))
		form := ui.Form(ui.FormProps{Action: "/__actions/split-placement", CSRF: csrf, Revision: v.Revision, ReturnTo: placementURL(placement.ID), Class: "action-form"}, hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation), hidden("name", placement.ID), targetField(placementTargetKey(placement)), field("Split position", picker), submit("", "", "Split placement"))
		help := "Choose a pattern boundary inside this placement. Studio compares the audio before saving."
		if more {
			help += " Showing the first 128 boundaries."
		}
		split = gosx.El("details", gosx.Attrs(gosx.Attr("class", "placement-split")), gosx.El("summary", gosx.Text("Split placement")), gosx.El("p", gosx.Text(help)), form)
		break
	}
	var clipSettings gosx.Node = gosx.Fragment()
	if audioTrack {
		clipSettings = placementClipSettingsEditor(p, v, csrf, placement)
		if clip, _, ok := findProjectClip(p, placement.Content); ok {
			clipSettings = gosx.Fragment(clipSettings, s.clipWarpEditor(ctx, v, csrf, clip, placement.ID))
		}
	}
	return gosx.Fragment(
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "editor-fields")), update),
		clipSettings,
		s.placementListening(v, csrf, placement.ID),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "actions")), c.openLink(placement), gosx.El("a", gosx.Attrs(gosx.Attr("href", "/?panel=sampler&placement="+url.QueryEscape(placement.ID))), gosx.Text("Sample into pads")), remove),
		s.placementVariation(ctx, v, csrf, placement),
		split,
		gosx.El("details", gosx.Attrs(gosx.Attr("class", "placement-copy")), gosx.El("summary", gosx.Text("Make a copy")), gosx.El("div", gosx.Attrs(gosx.Attr("class", "editor-fields")), duplicate)))
}

func (s *studioApp) placementEditors(ctx *server.Context, v workspace, csrf string, placements []project.Placement, selected string, end int64) gosx.Node {
	p := v.Project
	c := newPlacementCatalog(p)
	tracks, contents, newName := c.tracks, c.contents, c.newName
	deferred := len(placements) > eagerPlacementCount && ctx != nil && ctx.Request != nil && ctx.Request.URL.Path == "/studio"
	list := gosx.Attrs(gosx.Attr("class", "placement-editors"))
	if deferred {
		// The digest must also cover fields loaded after first paint. Force
		// a fresh inspector if its source or a project dependency changes.
		list = append(list, gosx.Attr("data-placement-source", v.SourceRevision), gosx.Attr("data-placement-project", v.ProjectRevision))
	}
	compact := deferred && len(placements) > placementlist.MaxInline
	count := len(placements)
	if compact {
		count = 1
		list = append(list, gosx.BoolAttr("data-placement-compact"))
	}
	editors := make([]gosx.Node, 0, count)
	for _, placement := range placements {
		if compact && placement.ID != selected {
			continue
		}
		attrs := gosx.Attrs(gosx.Attr("class", "placement-inspector"), gosx.Attr("data-placement-inspector", placement.ID), gosx.Attr("id", "placement-"+placement.ID))
		if placement.ID == selected {
			attrs = append(attrs, gosx.BoolAttr("open"))
		}
		var fields gosx.Node
		if !deferred || placement.ID == selected {
			fields = s.placementFields(ctx, v, csrf, placement, c)
		} else {
			fields = gosx.El("div", gosx.Attrs(gosx.BoolAttr("data-placement-deferred"), gosx.Attr("class", "actions")),
				gosx.El("a", gosx.Attrs(gosx.Attr("href", placementURL(placement.ID)+"#placement-"+placement.ID)), gosx.Text("Open placement controls")),
				c.openLink(placement))
		}
		editors = append(editors, gosx.El("details", attrs, gosx.El("summary", gosx.El("strong", gosx.Text(placement.ID)), gosx.El("span", gosx.Text(fmt.Sprintf("%s · %s → %s", placement.Track, placementPosition(c.meter, placement.AtTick), placementPosition(c.meter, placement.AtTick+placement.LengthTicks))))),
			fields))
	}
	var markerForms []gosx.Node
	for _, marker := range p.Arrange.Markers {
		markerForms = append(markerForms, s.placementForm(v, csrf, selected, hidden("name", marker.ID), field(marker.ID, textInput("at", placementLiteral(c.meter, marker.AtTick, true))), submit("action", "marker", "Move marker"), submit("action", "delete-marker", "Remove marker")))
	}
	markerForms = append(markerForms, s.placementForm(v, csrf, selected, hidden("action", "append-marker"), field("Marker name", textInput("newName", newName("new-section"))), field("Marker start", textInput("at", placementLiteral(c.meter, end, true))), submit("", "", "Add marker")))
	var add gosx.Node
	if len(placements) > 0 {
		first := placements[0]
		start := (end + seq.TicksPerStep - 1) / seq.TicksPerStep * seq.TicksPerStep
		add = s.placementForm(v, csrf, selected, hidden("action", "append"), field("Placement name", textInput("newName", newName("new-placement"))), field("Track", selectInput("track", first.Track, tracks)), field("Pattern or clip", selectInput("content", first.Content, contents)), field("Start", textInput("at", placementLiteral(c.meter, start, true))), field("Length", textInput("length", "4bars")), submit("", "", "Add placement"))
	}
	draw := s.placementForm(v, csrf, selected, hidden("action", "append"), hidden("newName", newName("new-placement")), hidden("at", ""), hidden("length", ""), hidden("track", ""), hidden("content", ""))
	return gosx.Fragment(gosx.El("div", gosx.Attrs(gosx.BoolAttr("data-arrange-write"), gosx.BoolAttr("hidden")), draw), gosx.El("div", list, gosx.Fragment(editors...)),
		gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Start uses @bar.beat.step or exact ticks. Length accepts 4bars, 1/8, or 320ticks. Pattern placements on the same track must not overlap.")),
		gosx.El("details", gosx.Attrs(gosx.Attr("class", "placement-management")), gosx.El("summary", gosx.Text("Add a placement")), gosx.El("div", gosx.Attrs(gosx.Attr("class", "editor-fields")), add)),
		gosx.El("details", gosx.Attrs(gosx.Attr("class", "placement-management")), gosx.El("summary", gosx.Text("Edit markers")), gosx.El("div", gosx.Attrs(gosx.Attr("class", "editor-fields")), gosx.Fragment(markerForms...))))
}

func placementLiteral(meterMap seq.MeterMap, tick int64, position bool) string {
	if position {
		return strings.ReplaceAll(placementPosition(meterMap, tick), " ticks", "ticks")
	}
	if bars, whole := meterMap.WholeBars(0, tick); whole {
		return strconv.FormatInt(bars, 10) + "bars"
	}
	return strconv.FormatInt(tick, 10) + "ticks"
}
