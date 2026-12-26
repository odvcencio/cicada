package main

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"

	"m31labs.dev/cicada/internal/mcpwire"
	"m31labs.dev/cicada/internal/warp"
	"m31labs.dev/cicada/project"
)

const clipTimingSchema = "cicada.clip_timing.v1"

type clipTimingDocument struct {
	Members         []string               `json:"members,omitempty"`
	Linkable        []string               `json:"linkable,omitempty"`
	PlacementCount  int                    `json:"placement_count"`
	Duration        int64                  `json:"playback_frames"`
	Proposed        int64                  `json:"proposed_frames"`
	Schema          string                 `json:"schema"`
	Revision        string                 `json:"revision"`
	SourceRevision  string                 `json:"source_revision"`
	Generation      string                 `json:"generation,omitempty"`
	Rate            int                    `json:"rate_hz"`
	Map             string                 `json:"map"`
	Hits            []warp.Hit             `json:"hits"`
	Cuts            []project.TransientCut `json:"cuts,omitempty"`
	Next            int                    `json:"next,omitempty"`
	Intents         []json.RawMessage      `json:"intents,omitempty"`
	SplitPlacements []string               `json:"split_placements,omitempty"`
	SplitIntents    []json.RawMessage      `json:"split_intents,omitempty"`
}

func clipTimingTool() mcpTool {
	fields := map[string]any{
		"split_group": map[string]any{"type": "boolean"},
		"link":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"score":       mcpScoreProperty, "clip": map[string]any{"type": "string"},
		"placement": map[string]any{"type": "string"}, "grid": map[string]any{"type": "string"},
		"strength": map[string]any{"type": "integer"}, "beats": map[string]any{"type": "number"},
		"offset": map[string]any{"type": "integer"}, "independent": map[string]any{"type": "boolean"},
	}
	return mcpTool{mcpwire.Tool{Name: "clip_timing", Title: "Clip timing", Description: "Snap, fit, link or split clips." + mcpCapNote,
		InputSchema: inputSchema(fields), OutputSchema: mcpOutputSchema(nil, clipTimingDocument{Schema: clipTimingSchema}), Annotations: readOnly()},
		mcpClipTiming, clipTimingSchema, "choose a shorter clip"}
}

func mcpClipTiming(arguments json.RawMessage) (any, bool) {
	var in struct {
		Link        []string `json:"link"`
		Score       string   `json:"score"`
		Clip        string   `json:"clip"`
		Placement   string   `json:"placement"`
		Grid        string   `json:"grid"`
		Strength    *int     `json:"strength"`
		Beats       *float64 `json:"beats"`
		Offset      int      `json:"offset"`
		SplitGroup  bool     `json:"split_group"`
		Independent bool     `json:"independent"`
	}
	if err := mcpArguments(arguments, &in); err != nil {
		return mcpRefusal(clipTimingSchema, "usage", err)
	}
	if in.Clip == "" || in.Offset < 0 {
		return mcpRefusal(clipTimingSchema, "usage", fmt.Errorf("give a clip name and a nonnegative hit offset"))
	}
	if err := mcpPath(in.Score, ".cicada"); err != nil {
		return mcpRefusal(clipTimingSchema, "path_outside_root", err)
	}
	opts := clipTimingOptions{Link: in.Link, Placement: in.Placement, Grid: in.Grid, Independent: in.Independent, SplitGroup: in.SplitGroup}
	if in.Strength != nil {
		opts.Strength = strconv.Itoa(*in.Strength)
	}
	if in.Beats != nil {
		opts.Beats = strconv.FormatFloat(*in.Beats, 'g', -1, 64)
	}
	a := analyzeClip(context.Background(), in.Score, in.Clip, opts, false)
	if !a.OK {
		return mcpRefusal(clipTimingSchema, a.Error.Code, fmt.Errorf("%s", a.Error.Message))
	}
	if in.Offset > len(a.Hits) {
		return mcpRefusal(clipTimingSchema, "usage", fmt.Errorf("hit offset exceeds %d attacks", len(a.Hits)))
	}
	// Keep the complete warp proposal independent of the analysis page.
	// Only split attacks on this page, in descending order like the CLI.
	end := min(len(a.Hits), in.Offset+256)
	d := clipTimingDocument{
		SplitPlacements: a.SplitPlacements, Members: a.Members, Linkable: a.Linkable, Schema: clipTimingSchema, Revision: a.Revision, SourceRevision: a.SourceRevision, Generation: a.Generation,
		PlacementCount: a.PlacementCount, Rate: a.Rate, Duration: a.Duration, Proposed: a.ProposedFrames, Map: a.Map, Hits: a.Hits[in.Offset:end],
	}
	if end < len(a.Hits) {
		d.Next = end
	}
	if a.Request != nil {
		raw, err := a.Request.RawIntents()
		if err != nil {
			return mcpRefusal(clipTimingSchema, "intents", err)
		}
		d.Intents = raw
	}
	if a.SplitRequest != nil && len(d.Hits) > 0 {
		lo, hi := d.Hits[0].Source, d.Hits[len(d.Hits)-1].Source
		start := sort.Search(len(a.Cuts), func(i int) bool { return a.Cuts[i].Source >= lo })
		stop := sort.Search(len(a.Cuts), func(i int) bool { return a.Cuts[i].Source > hi })
		d.Cuts = a.Cuts[start:stop]
		page := *a.SplitRequest
		page.Intents = page.Intents[len(a.Cuts)-stop : len(a.Cuts)-start]
		raw, err := page.RawIntents()
		if err != nil {
			return mcpRefusal(clipTimingSchema, "intents", err)
		}
		d.SplitIntents = raw
	}
	return d, false
}
