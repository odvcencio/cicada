package main

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/edit/editlog"
	"m31labs.dev/cicada/host/elastic"
	"m31labs.dev/cicada/host/sampleasset"
	"m31labs.dev/cicada/internal/warp"
	"m31labs.dev/cicada/project"
)

const transientsSchema = "cicada.transients.v1"

type clipAnalysis struct {
	Placement      string                 `json:"placement,omitempty"`
	Cuts           []project.TransientCut `json:"cuts,omitempty"`
	SplitRequest   *edits.Envelope        `json:"split_request,omitempty"`
	Schema         string                 `json:"schema"`
	OK             bool                   `json:"ok"`
	Error          *clipNormalizeError    `json:"error,omitempty"`
	Clip           string                 `json:"clip"`
	Revision       string                 `json:"revision,omitempty"`
	SourceRevision string                 `json:"source_revision,omitempty"`
	Rate           int                    `json:"rate_hz"`
	Frames         int64                  `json:"source_frames"`
	Duration       int64                  `json:"playback_frames"`
	Map            string                 `json:"map,omitempty"`
	Grid           string                 `json:"grid"`
	Strength       int                    `json:"strength"`
	TempoMilli     int                    `json:"tempo_milli"`
	Hits           []warp.Hit             `json:"hits"`
	Peaks          []float32              `json:"peaks,omitempty"`
	Request        *edits.Envelope        `json:"request,omitempty"`
}

func analyzeClip(ctx context.Context, path, name, grid, strength, placement string, waveform bool) clipAnalysis {
	d := clipAnalysis{Schema: transientsSchema, Clip: name, Grid: grid}
	refuse := func(code string, err error) clipAnalysis {
		d.Error = &clipNormalizeError{Code: code, Message: err.Error()}
		return d
	}
	div, err := strconv.Atoi(strings.TrimPrefix(grid, "1/"))
	if err != nil || grid != "1/"+strconv.Itoa(div) || div < 1 || div > 32 || div&(div-1) != 0 {
		return refuse("usage", fmt.Errorf("grid must be 1/1, 1/2, 1/4, 1/8, 1/16 or 1/32"))
	}
	d.Strength, err = strconv.Atoi(strength)
	if err != nil || d.Strength < 0 || d.Strength > 100 {
		return refuse("usage", fmt.Errorf("strength must be 0 to 100 percent"))
	}
	ins, err := inspectScore(path)
	if err != nil {
		return refuse("read", err)
	}
	for _, diag := range ins.diagnostics {
		if diag.Severity == "error" {
			return refuse("invalid_score", fmt.Errorf("%s: %s", diag.Code, diag.Message))
		}
	}
	if ins.semantic == nil {
		return refuse("invalid_score", fmt.Errorf("check the score before analyzing a clip"))
	}
	d.Revision = edits.Revision(ins.source)
	d.SourceRevision = ins.sources.ScoreRevision()
	d.TempoMilli = int(ins.semantic.TempoMilli)
	var c project.Clip
	for _, clip := range ins.semantic.Clips {
		if clip.Name == name {
			c = clip
			break
		}
	}
	if c.Name == "" {
		return refuse("unknown_clip", fmt.Errorf("no clip named %q", name))
	}
	var a project.Asset
	for _, asset := range ins.semantic.Assets {
		if asset.Name == c.Asset {
			a = asset
			break
		}
	}
	d.Frames = c.EndFrame - c.StartFrame
	d.Rate = a.RateHz
	m, err := warp.Parse(c.Warp, d.Frames)
	if err != nil {
		return refuse("invalid_map", err)
	}
	d.Duration, d.Map = m.Duration(), m.String()
	if d.Duration > 1<<30 {
		return refuse("region_too_long", fmt.Errorf("select a shorter clip region"))
	}
	stream, err := sampleasset.OpenStream(ins.root(path), a)
	if err != nil {
		return refuse("asset", err)
	}
	defer stream.Close()
	read := stream.RegionReader(c)
	if waveform {
		d.Peaks = make([]float32, min(512, d.Frames))
		region := read
		read = func(ctx context.Context, at int64, l, r []float32) error {
			if err := region(ctx, at, l, r); err != nil {
				return err
			}
			for i, v := range l {
				k := (at + int64(i)) * int64(len(d.Peaks)) / d.Frames
				d.Peaks[k] = max(d.Peaks[k], float32(math.Abs(float64(v))), float32(math.Abs(float64(r[i]))))
			}
			return nil
		}
	}
	hits, err := elastic.Detect(ctx, d.Rate, d.Frames, read, 1<<17)
	if err != nil {
		return refuse("analysis", err)
	}
	proposed, details, err := m.Snap(hits, d.Rate, d.TempoMilli, div, d.Strength)
	if err != nil {
		return refuse("grid", err)
	}
	d.Hits = details
	request := func(intents []edits.Intent) (*edits.Envelope, error) {
		generation, err := editlog.ReadGeneration(path)
		if err != nil {
			return nil, err
		}
		id, err := freshRequestID()
		if err != nil {
			return nil, err
		}
		return &edits.Envelope{Version: edits.EnvelopeVersion, Revision: d.Revision, SourceRevision: d.SourceRevision, RequestID: id, Generation: generation, Intents: intents}, nil
	}
	if placement != "" {
		d.Placement = placement
		d.Cuts, err = project.TransientCuts(ins.semantic, c, placement, d.Rate, details)
		if err != nil {
			return refuse("placement", err)
		}
		if len(d.Cuts) > 0 {
			// Work backwards so the original placement always owns the next cut.
			var intents []edits.Intent
			for i := len(d.Cuts) - 1; i >= 0; i-- {
				intents = append(intents, &edits.SplitClip{Entity: edits.EntityID("placement:" + placement), AtTick: d.Cuts[i].Tick})
			}
			d.SplitRequest, err = request(intents)
			if err != nil {
				return refuse("request", err)
			}
		}
	}
	for _, h := range details {
		if h.Status != "moved" {
			continue
		}
		d.Request, err = request([]edits.Intent{&edits.WarpClip{Entity: edits.EntityID("clip:" + name), Map: proposed.String()}})
		if err != nil {
			return refuse("request", err)
		}
		break
	}
	d.OK = true
	return d
}

func clipTransientsCommand(args []string, stdout, stderr io.Writer) int {
	grid, strength := "1/8", "100"
	var placement string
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
		case "--grid", "--strength", "--placement":
			if !eq {
				i++
				if i >= len(args) {
					problem = key + " needs a value"
					break
				}
				v = args[i]
			}
			if key == "--placement" {
				placement = v
				if placement == "" {
					problem = "choose a placement"
				}
			} else if key == "--grid" {
				grid = v
			} else {
				strength = v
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
		problem = "usage: cicada clip transients <score.cicada> <clip> [--grid 1/8] [--strength 100] [--placement id] [--json]"
	}
	d := clipAnalysis{Schema: transientsSchema}
	if problem != "" {
		d.Error = &clipNormalizeError{Code: "usage", Message: problem}
	} else {
		d = analyzeClip(context.Background(), positional[0], positional[1], grid, strength, placement, false)
	}
	if hasJSONFlag(args) {
		if err := writeAgentJSON(stdout, d); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	} else if d.Error != nil {
		fmt.Fprintln(stderr, d.Error.Message)
	} else {
		fmt.Fprintf(stdout, "%s · %d Hz · %s at %g BPM · %d%%\n", d.Clip, d.Rate, d.Grid, float64(d.TempoMilli)/1000, d.Strength)
		for _, h := range d.Hits {
			fmt.Fprintf(stdout, "%d  %d → %d  %s\n", h.Source, h.Current, h.Target, h.Status)
		}
		for _, cut := range d.Cuts {
			fmt.Fprintf(stdout, "Split %s at %d ticks (%d frames before attack %d)\n", d.Placement, cut.Tick, cut.LeadFrames, cut.Source)
		}
		if d.Request != nil {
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
	d := analyzeClip(r.Context(), s.path, q.Get("clip"), q.Get("grid"), q.Get("strength"), q.Get("placement"), true)
	status := http.StatusOK
	if !d.OK {
		status = http.StatusUnprocessableEntity
	}
	studioJSON(w, status, d)
}
