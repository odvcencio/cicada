package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"m31labs.dev/cicada/audioasset"
	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/internal/wingbeat"
	"m31labs.dev/cicada/project"
)

const laneSchema = "cicada.wingbeat.lanes.v1"

var exportFolder = regexp.MustCompile("^wingbeat-([A-Za-z0-9]{26})$")
var inputFile = regexp.MustCompile("^(?:track-[0-9]{2}-([A-Za-z0-9][A-Za-z0-9_-]{0,47})|(input-[0-9]{1,2}))[.]wav$")

type laneMetadata struct {
	Schema string          `json:"schema"`
	Clock  string          `json:"clock,omitempty"`
	Start  int64           `json:"start"`
	Punch  *wingbeat.Punch `json:"punch,omitempty"`
	Files  []string        `json:"files"`
}

func laneClock(p *project.Project) string {
	return bindingDigest([]any{p.TempoMilli, project.SongTempoChanges(p), p.Meter})
}

func punchRange(req soundRequest, lo, hi int64) (*wingbeat.Punch, error) {
	if req.From == nil && req.To == nil {
		return nil, nil
	}
	if req.From == nil || req.To == nil || *req.From != math.Trunc(*req.From) || *req.To != math.Trunc(*req.To) || *req.From < float64(lo) || *req.To > float64(hi) || *req.To <= *req.From {
		return nil, fmt.Errorf("choose whole ticks from %d to %d, with punch out after punch in", lo, hi)
	}
	return &wingbeat.Punch{From: int64(*req.From), To: int64(*req.To)}, nil
}

func preparePunch(m *wingbeat.InputMix, p *project.Project, req soundRequest) error {
	if m == nil || p == nil {
		return fmt.Errorf("select recording inputs and a saved score")
	}
	window, err := punchRange(req, 0, studioArrangementEnd(p))
	if err != nil {
		return err
	}
	m.Clock, m.Punch = laneClock(p), window
	return nil
}

// Publish the origin and the selection with the WAVs, including on recovery.
// The first transport tick anchors all tracks. Audio stays on a single linear
// timeline even if the player later jumps or repeats a section.
func saveLaneMetadata(dir *os.Root, t *wingbeat.Take, files []string) error {
	start, err := t.FirstTick()
	if err != nil {
		return err
	}
	in := t.InputStatus()
	doc := laneMetadata{Schema: laneSchema, Start: start, Clock: in.Clock, Punch: in.Punch, Files: files}
	f, err := dir.OpenFile("lanes.json", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	return errors.Join(json.NewEncoder(f).Encode(doc), f.Sync(), f.Close())
}

type inputLane struct {
	Track    string           `json:"track"`
	Channels int              `json:"channels"`
	Take     string           `json:"take_id,omitempty"`
	File     string           `json:"file,omitempty"`
	Selected []wingbeat.Punch `json:"selected,omitempty"`
	asset    project.Asset
}
type laneGroup struct {
	ID       string          `json:"id"`
	Plan     string          `json:"plan_id,omitempty"`
	Date     int64           `json:"created"`
	Start    int64           `json:"start"`
	End      int64           `json:"end"`
	Rate     int             `json:"sample_rate"`
	Punch    *wingbeat.Punch `json:"punch,omitempty"`
	Tracks   []inputLane     `json:"tracks"`
	Retained bool            `json:"retained"`
	Legacy   bool            `json:"legacy,omitempty"`
	Error    string          `json:"error,omitempty"`
}
type laneStatus struct {
	Schema         string       `json:"schema"`
	Revision       string       `json:"revision"`
	SourceRevision string       `json:"source_revision"`
	Generation     string       `json:"generation"`
	End            int64        `json:"end"`
	Groups         []*laneGroup `json:"groups"`
}

func laneTarget(p *project.Project, name string) string {
	name = strings.ToLower(name)
	if name[0] >= '0' && name[0] <= '9' {
		name = "in-" + name
	}
	for _, t := range p.Tracks {
		if t.ID == name && t.Kind != "audio" {
			return name + "-in"
		}
	}
	return name
}

func readLaneHeader(dir *os.Root, name string) (audioasset.WAVHeader, error) {
	var h audioasset.WAVHeader
	info, err := dir.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return h, fmt.Errorf("missing recorded WAV %s", name)
	}
	f, err := dir.Open(name)
	if err != nil {
		return h, err
	}
	defer f.Close()
	h, err = audioasset.ReadWAVHeader(f)
	if err != nil || h.Encoding != "float" || h.BitDepth != 32 || h.Channels < 1 || h.Channels > 2 || h.Frames < 1 {
		return h, fmt.Errorf("invalid Wingbeat WAV %s", name)
	}
	return h, nil
}

func (g *laneGroup) scan(dir *os.Root, p *project.Project) error {
	var doc laneMetadata
	f, err := dir.Open("lanes.json")
	if os.IsNotExist(err) {
		// Earlier Wingbeat exports have no transport origin. Require an explicit
		// placement and show the assumed zero origin before the first write.
		g.Legacy = true
		doc.Files = []string{"program.wav"}
		d, err := dir.Open(".")
		if err != nil {
			return err
		}
		defer d.Close()
		names, err := d.Readdirnames(132)
		if err != nil && err != io.EOF {
			return err
		}
		slices.Sort(names)
		for _, name := range names {
			if inputFile.MatchString(name) {
				doc.Files = append(doc.Files, name)
			}
		}
	} else if err != nil {
		return err
	} else {
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, 128<<10))
		if err != nil || json.Unmarshal(data, &doc) != nil || doc.Schema != laneSchema || doc.Start < 0 || doc.Start > 1<<40 {
			return fmt.Errorf("invalid recording metadata")
		}
	}
	if len(doc.Files) < 2 || len(doc.Files) > capture.MaxInputChannels+1 || doc.Files[0] != "program.wav" {
		return fmt.Errorf("choose an unsplit multitrack export")
	}
	h, err := readLaneHeader(dir, "program.wav")
	if err != nil || h.Channels != 2 {
		return fmt.Errorf("missing stereo program")
	}
	g.Start, g.Rate, g.Punch = doc.Start, h.RateHz, doc.Punch
	clock, err := project.NewTempoMap(p.MeterMap(), g.Rate, int64(p.TempoMilli), project.SongTempoChanges(p))
	if err != nil {
		return err
	}
	end := clock.SampleAtTick(g.Start) + h.Frames
	g.End = min(studioArrangementEnd(p), clock.TickAtSample(end))
	if clock.SampleAtTick(g.End) > end {
		g.End--
	}
	if g.End <= g.Start {
		return fmt.Errorf("recording is outside the arrangement")
	}
	if doc.Clock != "" && doc.Clock != laneClock(p) {
		return fmt.Errorf("restore the recorded tempo and meter before placing takes")
	}
	var stamps []int64
	seen := map[string]bool{}
	width := 0
	for _, file := range doc.Files[1:] {
		parts := inputFile.FindStringSubmatch(file)
		if parts == nil {
			return fmt.Errorf("invalid or split input WAV")
		}
		name := laneTarget(p, parts[1]+parts[2])
		if seen[name] {
			return fmt.Errorf("two inputs target %s", name)
		}
		seen[name] = true
		hdr, err := readLaneHeader(dir, file)
		if err != nil {
			return err
		}
		width += hdr.Channels
		if width > capture.MaxInputChannels || hdr.Frames != h.Frames || hdr.RateHz != h.RateHz {
			return fmt.Errorf("unaligned input %s", file)
		}
		info, err := dir.Stat(file)
		if err != nil {
			return err
		}
		stamps = append(stamps, info.ModTime().UnixNano())
		g.Tracks = append(g.Tracks, inputLane{Track: name, File: file, Channels: hdr.Channels, asset: project.Asset{Format: "wav", Frames: h.Frames, Channels: hdr.Channels, RateHz: g.Rate}})
	}
	g.Plan = bindingDigest([]any{g.ID, doc, g.Tracks, h, stamps})
	return nil
}
func (s *studio) laneGroups(p *project.Project, source []byte) ([]*laneGroup, error) {
	comps, err := vocalComps(source)
	if err != nil {
		return nil, err
	}
	groups := map[string]*laneGroup{}
	for _, t := range s.takeProjection() {
		if t.Timeline == nil || t.Timeline.Wingbeat == "" || t.Asset.Path == "" {
			continue
		}
		id := t.Timeline.Wingbeat
		g := groups[id]
		from, to := t.Coverage()
		if g == nil {
			g = &laneGroup{ID: id, Start: from, End: to, Rate: t.Rate, Date: t.Created.UnixMilli(), Retained: true}
			groups[id] = g
		}
		lane := inputLane{Track: t.Track, Channels: t.Channels, Take: t.ID}
		for _, c := range comps {
			for _, part := range c.Segments {
				if part.Take == t.ID {
					lane.Selected = append(lane.Selected, wingbeat.Punch{From: part.Start, To: part.End})
				}
			}
		}
		if !t.Timeline.SameMeter(p.MeterMap()) || t.Timeline.TempoMilli != int64(p.TempoMilli) || !slices.Equal(t.Timeline.TempoChanges, project.SongTempoChanges(p)) {
			g.Error = "restore the recorded tempo and meter before comping"
		}
		g.Tracks = append(g.Tracks, lane)
	}
	dir, err := os.OpenRoot(filepath.Dir(s.path))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := dir.Open("exports")
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err == nil {
		defer entries.Close()
		folders, err := entries.ReadDir(-1)
		if err != nil {
			return nil, err
		}
		for _, entry := range folders {
			match := exportFolder.FindStringSubmatch(entry.Name())
			if !entry.IsDir() || match == nil {
				continue
			}
			id := match[1]
			sub, err := dir.OpenRoot("exports/" + entry.Name())
			if err != nil {
				continue
			}
			_, mixed := sub.Stat("mix.wav")
			if mixed == nil {
				sub.Close()
				continue
			}
			g := &laneGroup{ID: id}
			if info, e := entry.Info(); e == nil {
				g.Date = info.ModTime().UnixMilli()
			}
			err = g.scan(sub, p)
			sub.Close()
			if err != nil {
				g.Error = err.Error()
			}
			if old := groups[id]; old != nil {
				if err != nil || len(old.Tracks) == len(g.Tracks) {
					continue
				}
				// Recover an import interrupted between lanes. Never add duplicates.
				for _, t := range old.Tracks {
					i := slices.IndexFunc(g.Tracks, func(l inputLane) bool { return l.Track == t.Track })
					if i < 0 {
						g.Error = "retained tracks disagree with this export"
						break
					}
					g.Tracks[i].Take = t.Take
				}
			}
			groups[id] = g
		}
	}
	out := make([]*laneGroup, 0, len(groups))
	for _, g := range groups {
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Date == out[j].Date {
			return out[i].ID < out[j].ID
		}
		return out[i].Date > out[j].Date
	})
	return out, nil
}

func (s *studio) laneStatus() (laneStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out laneStatus
	source, err := os.ReadFile(s.path)
	if err != nil {
		return out, err
	}
	p, err := compileStudioSource(s.path, source)
	if err != nil {
		return out, err
	}
	out = laneStatus{Schema: laneSchema, Revision: studioRevision(source), Generation: readGenerationBestEffort(s.path), End: studioArrangementEnd(p)}
	out.SourceRevision, err = capturedScoreRevision(s.path, source)
	if err != nil {
		return out, err
	}
	out.Groups, err = s.laneGroups(p, source)
	return out, err
}

// Both the private Studio route and studio_sound enter the normal four-field
// write gate. Replaying a receipt never scans an export or copies PCM again.
func (s *studio) wingbeatRequest(w http.ResponseWriter, r *http.Request, req soundRequest) {
	switch req.Mode {
	case "lanes":
		doc, err := s.laneStatus()
		if err != nil {
			studioPluginError(w, 422, "lanes", err.Error())
			return
		}
		studioJSON(w, 200, doc)
	case "place", "comp":
		req.Action = "wingbeat"
		data, err := json.Marshal(req)
		if err != nil {
			studioPluginError(w, 400, "usage", err.Error())
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(data))
		s.admitStudioWrite("wingbeat-lanes", func(w http.ResponseWriter, r *http.Request) {
			state := studioEdit{Action: "wingbeat-lanes", Revision: req.Revision, SourceRevision: req.SourceRevision}
			s.applyPreparedIntents(w, state, edits.Envelope{}, edits.ParamWriterAuto, func(source []byte, _ *edits.Options) (edits.Envelope, error) {
				return s.selectLanes(req, source)
			}, func(_ *edits.Result) error { return r.Context().Err() }, nil)
		})(w, r)
	default:
		s.wingbeatCommand(w, req)
	}
}

func (s *studio) retainLanes(g *laneGroup, p *project.Project, revision string) error {
	timeline, err := recordingTimeline(p, nil)
	if err != nil {
		return err
	}
	timeline.PlaybackStartTick, timeline.StartTick, timeline.EndTick, timeline.Wingbeat = g.Start, g.Start, g.End, g.ID
	base := takeRoot(s.path)
	root, err := os.OpenRoot(base)
	if err != nil {
		return err
	}
	defer root.Close()
	path, err := filepath.Rel(base, filepath.Join(filepath.Dir(s.path), "exports", "wingbeat-"+g.ID))
	if err != nil || !filepath.IsLocal(path) {
		return fmt.Errorf("set must be in the project")
	}
	for i := range g.Tracks {
		lane := &g.Tracks[i]
		a := &lane.asset
		a.Path = filepath.ToSlash(filepath.Join(path, lane.File))
		f, err := root.Open(a.Path)
		if err != nil {
			return err
		}
		a.SHA256, err = audioasset.SHA256(f)
		f.Close()
		if err != nil {
			return err
		}
		if lane.Take != "" {
			prev, err := s.takes.Get(lane.Take)
			if err != nil || prev.Asset.SHA256 != a.SHA256 || prev.Timeline.StartTick != g.Start {
				return fmt.Errorf("export changed since retaining %s", lane.Track)
			}
		}
	}
	for i := range g.Tracks {
		lane := &g.Tracks[i]
		if lane.Take != "" {
			continue
		}
		t, err := s.takes.ImportLane(lane.Track, revision, *timeline, lane.asset)
		if err != nil {
			return err
		}
		lane.Take = t.ID
	}
	return nil
}

func (s *studio) selectLanes(req soundRequest, source []byte) (edits.Envelope, error) {
	var env edits.Envelope
	s.wingbeat.mu.Lock()
	busy := s.wingbeat.cancel != nil
	s.wingbeat.mu.Unlock()
	if busy || s.captureID != "" {
		return env, fmt.Errorf("finish recording or exporting before editing takes")
	}
	p, err := compileStudioSource(s.path, source)
	if err != nil {
		return env, err
	}
	if err = s.openTakes(); err != nil {
		return env, err
	}
	groups, err := s.laneGroups(p, source)
	if err != nil {
		return env, err
	}
	i := slices.IndexFunc(groups, func(g *laneGroup) bool { return g.ID == req.TakeID })
	if i < 0 {
		return env, fmt.Errorf("choose a group id from lanes as take_id")
	}
	g := groups[i]
	if g.Error != "" {
		return env, errors.New(g.Error)
	}
	if req.Mode == "place" {
		if g.Retained || g.Plan == "" || req.PlanID != g.Plan || req.Track != "" {
			return env, fmt.Errorf("refresh lanes and use plan_id on an unplaced group, without track")
		}
	} else if !g.Retained {
		return env, fmt.Errorf("place this group before comping")
	}
	window, err := punchRange(req, g.Start, min(g.End, studioArrangementEnd(p)))
	if err != nil {
		return env, err
	}
	if window == nil {
		window = g.Punch
	}
	if window == nil {
		window = &wingbeat.Punch{From: g.Start, To: g.End}
	}
	if window.From < g.Start || window.To > min(g.End, studioArrangementEnd(p)) || window.To <= window.From {
		return env, fmt.Errorf("punch is outside this recording, choose a covered range")
	}
	gain := 0.
	if req.Value != nil {
		gain = *req.Value
	}
	if err = edits.ValidateVocalGain(gain); err != nil {
		return env, err
	}
	if err = edits.ValidateVocalEdits(0, nil, req.SmoothMS); err != nil {
		return env, err
	}
	comps, err := vocalComps(source)
	if err != nil {
		return env, err
	}
	for _, lane := range g.Tracks {
		if req.Track != "" && lane.Track != req.Track {
			continue
		}
		for _, tr := range p.Tracks {
			if tr.ID == lane.Track && tr.Kind != "audio" {
				return env, fmt.Errorf("%s is no longer an audio track", lane.Track)
			}
		}
	}
	if !g.Retained {
		if err = s.retainLanes(g, p, req.Revision); err != nil {
			return env, err
		}
	}
	for _, lane := range g.Tracks {
		if req.Track != "" && lane.Track != req.Track {
			continue
		}
		next := vocalComp{Track: lane.Track, Tempo: int64(p.TempoMilli), TempoChanges: project.SongTempoChanges(p), Stereo: lane.Channels == 2}
		intent := &edits.PlaceVocalComp{CreateTrack: !slices.ContainsFunc(p.Tracks, func(t project.Track) bool { return t.ID == lane.Track })}
		for _, prev := range comps {
			if prev.Track == lane.Track {
				if prev.Elastic || prev.Tempo != next.Tempo || !slices.Equal(prev.TempoChanges, next.TempoChanges) {
					return env, fmt.Errorf("comp on %s uses a different tempo", lane.Track)
				}
				next.Segments = prev.Segments
				next.Stereo = next.Stereo || prev.Stereo
				intent.Previous = &edits.VocalPrevious{Asset: prev.Asset}
				break
			}
		}
		next.Segments = replaceVocalSegment(next.Segments, vocalSegment{Take: lane.Take, Start: window.From, End: window.To, GainDB: gain, CrossfadeMS: req.SmoothMS})
		a, err := s.printVocalComp(next, g.Rate, p.MeterMap())
		if err != nil {
			return env, fmt.Errorf("%s: %w", lane.Track, err)
		}
		next.Asset = a.Name + "-" + lane.Track
		intent.Comp = next
		intent.Asset = edits.PrintAsset{Path: a.Path, SHA256: a.SHA256, Frames: a.Frames, RateHz: a.RateHz}
		env.Intents = append(env.Intents, intent)
	}
	if len(env.Intents) == 0 {
		return env, fmt.Errorf("choose one of this group's tracks")
	}
	return env, nil
}
