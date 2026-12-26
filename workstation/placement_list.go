package main

import (
	"encoding/json"
	"fmt"
	"net/url"

	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/workstation/internal/placementlist"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
)

// Keep the full native table for small projects and the standalone panel.
// A long Studio timeline already contains every selectable block. Send its
// list as display values, then build only the page the user actually opens.
func placementList(ctx *server.Context, p *project.Project, placements []project.Placement) gosx.Node {
	compact := len(placements) > placementlist.MaxInline && ctx != nil && ctx.Request != nil && ctx.Request.URL.Path == "/studio"
	meter := p.MeterMap()
	tracks := make(map[string]string, len(p.Tracks))
	for _, track := range p.Tracks {
		tracks[track.ID] = track.Kind
	}
	var query url.Values
	var records []placementlist.Row
	if compact {
		query = ctx.Request.URL.Query()
		records = make([]placementlist.Row, 0, len(placements))
	}
	var rows []gosx.Node
	type sourceKey struct {
		content string
		audio   bool
	}
	sources := make(map[sourceKey]string)
	for _, place := range placements {
		audio := tracks[place.Track] == "audio"
		key := sourceKey{place.Content, audio}
		source, found := sources[key]
		if !found {
			if audio {
				source = "/?panel=takes&clip=" + url.QueryEscape(place.Content)
			} else {
				source = patternURL(place.Content, 1, "", "")
			}
			if compact {
				source = shellDestinationFrom(query, source, true, true)
			}
			sources[key] = source
		}
		at := placementPosition(meter, place.AtTick)
		end := placementPosition(meter, place.AtTick+place.LengthTicks)
		length := fmt.Sprintf("%d ticks", place.LengthTicks)
		if bars, whole := meter.WholeBars(place.AtTick, place.LengthTicks); whole {
			length = fmt.Sprintf("%d bars", bars)
		}
		if compact {
			var pattern string
			if !audio {
				pattern = shellDestinationFrom(query, placementPatternLink(place), true, true)
			}
			records = append(records, placementlist.Row{
				placementlist.ID: place.ID, placementlist.Track: place.Track, placementlist.Content: place.Content,
				placementlist.Start: at, placementlist.End: end, placementlist.Length: length,
				placementlist.Source: source, placementlist.Pattern: pattern,
			})
			continue
		}
		rows = append(rows, gosx.El("tr", gosx.Attrs(gosx.Attr("data-placement-id", place.ID)),
			gosx.El("th", gosx.Attrs(gosx.Attr("scope", "row")), gosx.Text(place.ID)),
			gosx.El("td", gosx.Text(place.Track)),
			gosx.El("td", gosx.El("a", gosx.Attrs(gosx.Attr("href", source)), gosx.Text(place.Content))),
			gosx.El("td", gosx.Text(at)), gosx.El("td", gosx.Text(end)), gosx.El("td", gosx.Text(length))))
	}
	var headers []gosx.Node
	for _, label := range []string{"Placement", "Track", "Pattern or clip", "Start", "End", "Length"} {
		headers = append(headers, gosx.El("th", gosx.Attrs(gosx.Attr("scope", "col")), gosx.Text(label)))
	}
	toolbar := gosx.Fragment()
	if compact {
		data, _ := json.Marshal(records) // arrays of strings
		page := func(step, label string) gosx.Node {
			return gosx.El("button", gosx.Attrs(gosx.Attr("type", "button"), gosx.Attr("data-placement-page", step)), gosx.Text(label))
		}
		toolbar = gosx.Fragment(
			gosx.El("template", gosx.Attrs(gosx.BoolAttr("data-placement-rows")), gosx.Text(string(data))),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "placement-search")),
				gosx.El("input", gosx.Attrs(gosx.Attr("type", "search"), gosx.BoolAttr("data-placement-filter"), gosx.BoolAttr("data-studio-view-control"), gosx.Attr("aria-label", "Filter placements"), gosx.Attr("placeholder", "Placement, track or source"), gosx.Attr("autocomplete", "off"))),
				gosx.El("span", gosx.Attrs(gosx.BoolAttr("data-placement-count"), gosx.Attr("role", "status"))),
				page("previous", "Previous"), page("next", "Next")))
	}
	return gosx.El("details", gosx.Attrs(gosx.Attr("class", "placement-list")),
		gosx.El("summary", gosx.Text("Placement list")), toolbar,
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "grid-scroll")), gosx.El("table", gosx.Attrs(gosx.Attr("aria-label", "Named placement timeline")),
			gosx.El("thead", gosx.El("tr", gosx.Fragment(headers...))), gosx.El("tbody", gosx.Fragment(rows...)))))
}
