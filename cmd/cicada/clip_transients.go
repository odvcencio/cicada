package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/edit/editlog"
	"m31labs.dev/cicada/host/sampleasset"
	"m31labs.dev/cicada/internal/warp"
	"m31labs.dev/cicada/project"
)

const transientsSchema = "cicada.transients.v1"

type clipTimingOptions struct {
	cache                                     *clipTimingCache
	hitOffset                                 *int
	Grid, Strength, Placement, Beats          string
	Detail, Independent, Overview, SplitGroup bool
	Link                                      []string
}

type clipAnalysis struct {
	nextHit         int
	attackFrames    []int64                // Used only by the compact Studio overview.
	Members         []string               `json:"members,omitempty"`
	Linkable        []string               `json:"linkable,omitempty"`
	Aligned         []string               `json:"aligned,omitempty"`
	Generation      string                 `json:"generation,omitempty"`
	PlacementCount  int                    `json:"placement_count"`
	Beats           float64                `json:"beats,omitempty"`
	ProposedFrames  int64                  `json:"proposed_frames,omitempty"`
	Placement       string                 `json:"placement,omitempty"`
	Independent     bool                   `json:"independent,omitempty"`
	Cuts            []project.TransientCut `json:"cuts,omitempty"`
	SplitPlacements []string               `json:"split_placements,omitempty"`
	SplitRequest    *edits.Envelope        `json:"split_request,omitempty"`
	Schema          string                 `json:"schema"`
	OK              bool                   `json:"ok"`
	Error           *clipNormalizeError    `json:"error,omitempty"`
	Clip            string                 `json:"clip"`
	Revision        string                 `json:"revision,omitempty"`
	SourceRevision  string                 `json:"source_revision,omitempty"`
	Rate            int                    `json:"rate_hz"`
	Frames          int64                  `json:"source_frames"`
	Duration        int64                  `json:"playback_frames"`
	Map             string                 `json:"map,omitempty"`
	Grid            string                 `json:"grid"`
	Strength        int                    `json:"strength"`
	TempoMilli      int                    `json:"tempo_milli"`
	Hits            []warp.Hit             `json:"hits"`
	Peaks           []float32              `json:"peaks,omitempty"`
	Request         *edits.Envelope        `json:"request,omitempty"`
}

type inspectedClip struct {
	inspection               scoreInspection
	clip                     project.Clip
	asset                    project.Asset
	revision, sourceRevision string
}

func inspectClip(ctx context.Context, path, name string, cache *clipTimingCache) (inspectedClip, *clipNormalizeError) {
	ins, err := inspectWithPins(ctx, path, nil, cache.pins())
	if ctx.Err() != nil {
		return inspectedClip{}, &clipNormalizeError{Code: "canceled", Message: ctx.Err().Error()}
	}
	if err != nil {
		return inspectedClip{}, &clipNormalizeError{Code: "read", Message: err.Error()}
	}
	for _, diag := range ins.diagnostics {
		if diag.Severity == "error" {
			return inspectedClip{}, &clipNormalizeError{Code: "invalid_score", Message: diag.Code + ": " + diag.Message}
		}
	}
	if ins.semantic == nil {
		return inspectedClip{}, &clipNormalizeError{Code: "invalid_score", Message: "check the score before opening a clip"}
	}
	for _, clip := range ins.semantic.Clips {
		if clip.Name != name {
			continue
		}
		for _, asset := range ins.semantic.Assets {
			if asset.Name == clip.Asset {
				return inspectedClip{ins, clip, asset, edits.Revision(ins.source), ins.sources.ScoreRevision()}, nil
			}
		}
		return inspectedClip{}, &clipNormalizeError{Code: "unknown_asset", Message: fmt.Sprintf("no asset named %q", clip.Asset)}
	}
	return inspectedClip{}, &clipNormalizeError{Code: "unknown_clip", Message: fmt.Sprintf("no clip named %q", name)}
}

func analyzeClip(ctx context.Context, path, name string, opts clipTimingOptions, waveform bool) clipAnalysis {
	grid, strength, placement := opts.Grid, opts.Strength, opts.Placement
	if grid == "" {
		grid = "1/8"
	}
	if strength == "" {
		strength = "100"
	}
	d := clipAnalysis{Schema: transientsSchema, Clip: name, Grid: grid}
	refuse := func(code string, err error) clipAnalysis {
		d.Error = &clipNormalizeError{Code: code, Message: err.Error()}
		return d
	}
	if opts.Independent && placement == "" {
		return refuse("usage", fmt.Errorf("independent timing needs a placement"))
	}
	if opts.SplitGroup && (placement == "" || opts.Independent || len(opts.Link) > 0 || opts.Overview) {
		return refuse("usage", fmt.Errorf("split_group needs a placement of a saved group and cannot be combined with independent, link or overview"))
	}
	d.Independent = opts.Independent
	err := warp.ValidateDivision(grid)
	if err != nil {
		return refuse("usage", err)
	}
	d.Strength, err = strconv.Atoi(strength)
	if err != nil || d.Strength < 0 || d.Strength > 100 {
		return refuse("usage", fmt.Errorf("strength must be 0 to 100 percent"))
	}
	if opts.Beats != "" {
		if opts.Strength != "" || opts.Grid != "" {
			return refuse("usage", fmt.Errorf("choose --beats or grid snapping"))
		}
		d.Beats, err = strconv.ParseFloat(opts.Beats, 64)
		if err != nil || !(d.Beats > 0 && d.Beats <= 1000000) {
			d.Beats = 0
			return refuse("usage", fmt.Errorf("beats must be a positive number up to 1000000"))
		}
		d.Grid, d.Strength = "", 0
	}
	src, problem := inspectClip(ctx, path, name, opts.cache)
	if problem != nil {
		d.Error = problem
		return d
	}
	d.Revision, d.SourceRevision = src.revision, src.sourceRevision
	d.Generation, err = editlog.ReadGeneration(path)
	if err != nil {
		return refuse("request", err)
	}
	ins, c, a := src.inspection, src.clip, src.asset
	if ins.semantic.Arrange != nil {
		for _, p := range ins.semantic.Arrange.Placements {
			if p.Content == name {
				d.PlacementCount++
			}
		}
	}
	d.Frames = c.EndFrame - c.StartFrame
	d.Rate = a.RateHz
	m, err := warp.Parse(c.Warp, d.Frames)
	if err != nil {
		return refuse("invalid_map", err)
	}
	d.Duration, d.Map = m.Duration(), m.String()
	if d.Duration > warp.MaxFrames {
		return refuse("region_too_long", fmt.Errorf("select a shorter clip region"))
	}
	timing, err := project.ClipGrid(ins.semantic, c, placement, d.Rate)
	if err != nil {
		return refuse("placement", err)
	}
	cutGrid := timing
	if opts.SplitGroup {
		cutGrid, d.SplitPlacements, err = project.LinkedCutGrid(ins.semantic, c, placement, timing)
		if err != nil {
			return refuse("split_group", err)
		}
	}
	d.TempoMilli = int(timing.Tempo())
	var proposed warp.Map
	if d.Beats > 0 {
		end, err := timing.Frames(d.Beats)
		if err != nil {
			return refuse("beats", err)
		}
		proposed, err = m.Fit(end)
		if err != nil {
			return refuse("stretch", err)
		}
	}
	sel, err := src.selectGroup(placement, opts.Independent, opts.Link)
	if err != nil {
		return refuse("link", err)
	}
	d.Members = sel.names
	d.Linkable = src.linkable(sel.entity)
	if waveform && placement != "" && !opts.Independent {
		d.Aligned = src.linkable(edits.EntityID("placement:" + placement))
	}
	stream, err := sampleasset.OpenPreviewGroup(ctx, ins.root(path), sel.inputs, opts.cache.pins())
	if err != nil {
		return refuse("asset", err)
	}
	defer stream.Close()
	var bins int64
	if waveform {
		bins = 512
		if opts.Detail {
			// Keep sub-millisecond detail for short takes and a bounded
			// overview for long sessions. Zooming does not reread the file.
			bins = max(bins, min(1<<17, d.Frames*2000/int64(d.Rate)))
		}
		bins = min(bins, d.Frames)
	}
	var hits []int64
	hits, d.Peaks, err = opts.cache.analyze(ctx, sel.inputs, stream.Tracks, int(bins))
	if err != nil {
		return refuse("analysis", err)
	}
	if opts.Overview {
		d.attackFrames, d.OK = hits, true
		return d
	}
	first, end := 0, len(hits)
	if opts.hitOffset != nil {
		first = *opts.hitOffset
		if first < 0 || first > len(hits) {
			return refuse("usage", fmt.Errorf("hit offset exceeds %d attacks", len(hits)))
		}
		end = min(first+256, len(hits))
		if end < len(hits) {
			d.nextHit = end
		}
	}
	changed := false
	if d.Beats > 0 {
		changed = proposed.Duration() != m.Duration()
		d.Hits = make([]warp.Hit, 0, end-first)
		for _, src := range hits[first:end] {
			d.Hits = append(d.Hits, warp.Hit{Source: src, Current: m.Frame(src), Target: proposed.Frame(src), Status: "scaled"})
		}
	} else {
		var stats warp.SnapStats
		proposed, d.Hits, stats, err = timing.SnapWindow(m, hits, grid, d.Strength, first, end)
		if err != nil {
			return refuse("grid", err)
		}
		changed = stats.Moved != 0
	}
	request := func(intents []edits.Intent) (*edits.Envelope, error) {
		id, err := freshRequestID()
		if err != nil {
			return nil, err
		}
		return &edits.Envelope{Version: edits.EnvelopeVersion, Revision: d.Revision, SourceRevision: d.SourceRevision, RequestID: id, Generation: d.Generation, Intents: intents}, nil
	}
	if placement != "" {
		d.Placement = placement
		d.Cuts = project.CutsOnGrid(cutGrid, d.Hits)
		if first > 0 && len(d.Cuts) > 0 {
			// Many compressed attacks can land on a single tick. The
			// preceding page already offered the first cut on that tick.
			if tick, _, ok := cutGrid.Cut(m.Frame(hits[first-1])); ok && d.Cuts[0].Tick == tick {
				d.Cuts = d.Cuts[1:]
			}
		}
		if len(d.Cuts) > 0 {
			// Work backwards so the original placement always owns the next cut.
			intents := make([]edits.Intent, 0, len(d.Cuts))
			target := edits.EntityID("placement:" + placement)
			for i := len(d.Cuts) - 1; i >= 0; i-- {
				intents = append(intents, &edits.SplitClip{Entity: target, AtTick: d.Cuts[i].Tick, Linked: opts.SplitGroup})
			}
			d.SplitRequest, err = request(intents)
			if err != nil {
				return refuse("request", err)
			}
		}
	}
	d.ProposedFrames = proposed.Duration()
	if changed || len(opts.Link) > 0 {
		d.Request, err = request([]edits.Intent{&edits.WarpClip{Entity: sel.entity, Map: proposed.String(), Link: opts.Link}})
		if err != nil {
			return refuse("request", err)
		}
	}
	d.OK = true
	return d
}

func clipTransientsCommand(args []string, stdout, stderr io.Writer) int {
	var opts clipTimingOptions
	var positional []string
	var problem string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		key, v, eq := strings.Cut(arg, "=")
		switch key {
		case "--json":
			if eq {
				problem = "--json takes no value"
			}
		case "--split-group":
			if eq {
				problem = "--split-group takes no value"
			}
			opts.SplitGroup = true
		case "--independent":
			if eq {
				problem = "--independent takes no value"
			}
			opts.Independent = true
		case "--grid", "--strength", "--placement", "--beats", "--link":
			if !eq {
				i++
				if i >= len(args) {
					problem = key + " needs a value"
					break
				}
				v = args[i]
			}
			if v == "" {
				problem = key + " needs a value"
				break
			}
			switch key {
			case "--link":
				opts.Link = append(opts.Link, clipLinks(v)...)
			case "--placement":
				opts.Placement = v
			case "--grid":
				opts.Grid = v
			case "--strength":
				opts.Strength = v
			case "--beats":
				opts.Beats = v
			}
		default:
			if strings.HasPrefix(arg, "--") {
				problem = "unknown option " + arg
			} else {
				positional = append(positional, arg)
			}
		}
	}
	if len(positional) != 2 {
		problem = "usage: cicada clip transients <score.cicada> <clip> [--grid 1/8 --strength 100 | --beats N] [--placement id [--independent | --split-group]] [--link name,...] [--json]"
	}
	d := clipAnalysis{Schema: transientsSchema}
	if problem != "" {
		d.Error = &clipNormalizeError{Code: "usage", Message: problem}
	} else {
		d = analyzeClip(context.Background(), positional[0], positional[1], opts, false)
	}
	if hasJSONFlag(args) {
		if err := writeAgentJSON(stdout, d); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	} else if d.Error != nil {
		fmt.Fprintln(stderr, d.Error.Message)
	} else {
		if d.Beats > 0 {
			fmt.Fprintf(stdout, "%s · %d Hz · %g beats · %d → %d frames\n", d.Clip, d.Rate, d.Beats, d.Duration, d.ProposedFrames)
		} else {
			fmt.Fprintf(stdout, "%s · %d Hz · %s at %g BPM · %d%%\n", d.Clip, d.Rate, d.Grid, float64(d.TempoMilli)/1000, d.Strength)
		}
		for _, h := range d.Hits {
			fmt.Fprintf(stdout, "%d  %d → %d  %s\n", h.Source, h.Current, h.Target, h.Status)
		}
		target := d.Placement
		if len(d.SplitPlacements) > 0 {
			target = strings.Join(d.SplitPlacements, ", ")
		}
		for _, cut := range d.Cuts {
			fmt.Fprintf(stdout, "Split %s at %d ticks (%d frames before attack %d)\n", target, cut.Tick, cut.LeadFrames, cut.Source)
		}
		if len(d.Members) > 1 {
			fmt.Fprintf(stdout, "Phase-locked group · %s guides · %s\n", d.Members[0], strings.Join(d.Members, ", "))
		}
		if d.Request != nil {
			if d.Independent && len(d.Members) > 1 {
				fmt.Fprintln(stdout, "Only the selected placements will use separate clips.")
			} else if d.Independent {
				fmt.Fprintf(stdout, "Only placement %s will use a separate clip.\n", d.Placement)
			} else if len(d.Members) > 1 {
				fmt.Fprintln(stdout, "Timing applies to every use of the linked clips.")
			} else {
				fmt.Fprintf(stdout, "Timing applies to every use of clip %s.\n", d.Clip)
			}
			fmt.Fprintln(stdout, "Use --json for a warpclip request. Preview with cicada apply before writing.")
		}
	}
	if d.Error != nil {
		if d.Error.Code == "usage" {
			return 2
		}
		return 1
	}
	return 0
}

func (s *studio) clipTransients(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var independent, splitGroup bool
	for _, key := range []string{"independent", "split_group"} {
		if !q.Has(key) {
			continue
		}
		v, err := strconv.ParseBool(q.Get(key))
		if err != nil || len(q[key]) != 1 {
			studioJSON(w, http.StatusBadRequest, clipAnalysis{Schema: transientsSchema, Error: &clipNormalizeError{Code: "usage", Message: key + " must be true or false"}})
			return
		}
		if key == "independent" {
			independent = v
		} else {
			splitGroup = v
		}
	}
	var links []string
	for _, names := range q["link"] {
		links = append(links, clipLinks(names)...)
	}
	overview := q.Get("overview") == "1"
	d := analyzeClip(r.Context(), s.path, q.Get("clip"), clipTimingOptions{
		cache: &s.clipTiming, Link: links, Grid: q.Get("grid"), Strength: q.Get("strength"), Placement: q.Get("placement"),
		Beats: q.Get("beats"), Detail: overview || q.Get("detail") == "1", Independent: independent, Overview: overview, SplitGroup: splitGroup,
	}, true)
	if d.OK && overview {
		studioJSON(w, http.StatusOK, warp.Overview{
			Schema: warp.OverviewSchema, Revision: d.Revision, SourceRevision: d.SourceRevision,
			Rate: d.Rate, Map: d.Map, Members: d.Members, Linkable: d.Linkable, Aligned: d.Aligned,
			Attacks: d.attackFrames, Envelope: warp.Peaks(d.Peaks),
		})
		return
	}
	status := http.StatusOK
	if !d.OK {
		status = http.StatusUnprocessableEntity
	}
	studioJSON(w, status, d)
}
