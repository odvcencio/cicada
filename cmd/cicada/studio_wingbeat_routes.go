package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"m31labs.dev/cicada/edit/editlog"
	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/internal/wingbeat"
)

const routingSchema = "cicada.wingbeat.routing.v1"

type studioInputTrack struct {
	wingbeat.InputRoute
	Armed bool `json:"armed"`
}

type studioRouting struct {
	Revision    string             `json:"revision"`
	Tracks      []studioInputTrack `json:"tracks"`
	MaxChannels int                `json:"max_channels"`
	Error       string             `json:"error,omitempty"`
	key         string
	path        string
}

type savedInputRoutes struct {
	Schema string                `json:"schema"`
	Tracks []wingbeat.InputRoute `json:"tracks"`
}

func (r studioRouting) saved() savedInputRoutes {
	data := savedInputRoutes{Schema: routingSchema, Tracks: []wingbeat.InputRoute{}}
	for _, t := range r.Tracks {
		data.Tracks = append(data.Tracks, t.InputRoute)
	}
	return data
}

func (r *studioRouting) refreshRevision() {
	r.Revision = bindingDigest([]any{r.key, r.Tracks})
}

func loadInputRoutes(path string, channels int) ([]studioInputTrack, error) {
	tracks := []studioInputTrack{}
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return tracks, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var doc savedInputRoutes
	raw, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil || len(raw) >= 64<<10 || json.Unmarshal(raw, &doc) != nil || doc.Schema != routingSchema || len(doc.Tracks) > capture.MaxInputChannels {
		return nil, fmt.Errorf("invalid saved input routes")
	}
	seen := map[string]bool{}
	for _, t := range doc.Tracks {
		if err := t.Validate(channels); err != nil {
			return nil, err
		}
		key := strings.ToLower(t.Track)
		if seen[key] {
			return nil, fmt.Errorf("duplicate saved track %s", t.Track)
		}
		seen[key] = true
		tracks = append(tracks, studioInputTrack{InputRoute: t})
	}
	return tracks, nil
}

// v.mu owns the routing snapshot. Rebinding an input or opening a project
// can restore names and channel picks, never permission to record.
func (s *studio) routingLocked(d wingbeatInputDevice) *studioRouting {
	r := &s.wingbeat.routing
	key := bindingDigest([]any{d.deviceID, d.Channels})
	if r.key == key {
		return r
	}
	*r = studioRouting{key: key, Tracks: []studioInputTrack{}, MaxChannels: capture.MaxInputChannels}
	if d.deviceID != "" && d.Channels > 0 {
		dir, err := s.wingbeatDir()
		if err == nil {
			r.path = filepath.Join(dir, "inputs-"+key+".json")
			r.Tracks, err = loadInputRoutes(r.path, d.Channels)
		}
		if err != nil {
			r.Error = "Cannot read saved input routes. Check the Studio profile."
		}
	}
	r.refreshRevision()
	return r
}

func parseInputRoute(req soundRequest, channels int) (wingbeat.InputRoute, error) {
	route := wingbeat.InputRoute{Track: req.Track, Gain: 1}
	if req.InputGain != nil {
		route.Gain = float32(*req.InputGain)
	}
	left, right, pair := strings.Cut(req.Input, "+")
	var err error
	route.Channel, err = strconv.Atoi(left)
	if err == nil && pair {
		route.Right, err = strconv.Atoi(right)
		if route.Right <= 0 {
			return route, fmt.Errorf("select a positive right input")
		}
	}
	if err != nil {
		return route, fmt.Errorf("use a channel number such as 3 or an ordered pair such as 5+6")
	}
	return route, route.Validate(channels)
}

func (r studioRouting) armed() []wingbeat.InputRoute {
	var out []wingbeat.InputRoute
	for _, t := range r.Tracks {
		if t.Armed {
			out = append(out, t.InputRoute)
		}
	}
	return out
}

// Publish only routing changes. Arm state is session-local and cannot be
// revived by loading a file. Reject concurrent edits from a second Studio.
func (r *studioRouting) save(next studioRouting, channels int) error {
	if r.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(r.path), 0700); err != nil {
		return err
	}
	lock, err := editlog.AcquirePublicationLock(r.path)
	if err != nil {
		return err
	}
	defer lock.Close()
	prev, err := loadInputRoutes(r.path, channels)
	if err != nil {
		return err
	}
	if !slices.Equal((studioRouting{Tracks: prev}).saved().Tracks, r.saved().Tracks) {
		r.Tracks = prev
		r.refreshRevision()
		return fmt.Errorf("input routes changed in another Studio, refresh and arm again")
	}
	return publishWorkspaceFile(r.path, func(w io.Writer) error { return json.NewEncoder(w).Encode(next.saved()) })
}

func (r *studioRouting) edit(req soundRequest, d wingbeatInputDevice) error {
	if r.Error != "" {
		return fmt.Errorf("%s", r.Error)
	}
	if d.Reason != "" {
		return fmt.Errorf("%s", d.Reason)
	}
	next := *r
	next.Tracks = slices.Clone(r.Tracks)
	i := slices.IndexFunc(next.Tracks, func(t studioInputTrack) bool { return strings.EqualFold(t.Track, req.Track) })
	if req.Mode == "route" {
		route, err := parseInputRoute(req, d.Channels)
		if err != nil {
			return err
		}
		if i < 0 {
			if len(next.Tracks) >= capture.MaxInputChannels {
				return fmt.Errorf("remove a track before adding another")
			}
			next.Tracks = append(next.Tracks, studioInputTrack{InputRoute: route})
		} else {
			next.Tracks[i] = studioInputTrack{InputRoute: route}
		}
	} else {
		if i < 0 {
			return fmt.Errorf("route track %q before changing its arm state", req.Track)
		}
		switch req.Mode {
		case "arm":
			next.Tracks[i].Armed = true
			if err := wingbeat.ValidateRoutes(next.armed(), d.Channels); err != nil {
				return err
			}
		case "disarm":
			next.Tracks[i].Armed = false
		case "unroute":
			next.Tracks = slices.Delete(next.Tracks, i, i+1)
		default:
			return fmt.Errorf("unknown routing action")
		}
	}
	if req.Mode == "route" || req.Mode == "unroute" {
		if err := r.save(next, d.Channels); err != nil {
			return fmt.Errorf("cannot save input routing: %w", err)
		}
	}
	next.refreshRevision()
	*r = next
	return nil
}

func (r studioRouting) mix(d wingbeatInputDevice) (*wingbeat.InputMix, error) {
	if d.Reason != "" {
		return nil, fmt.Errorf("%s", d.Reason)
	}
	if r.Error != "" {
		return nil, fmt.Errorf("%s", r.Error)
	}
	routes := r.armed()
	if err := wingbeat.ValidateRoutes(routes, d.Channels); err != nil {
		return nil, err
	}
	return &wingbeat.InputMix{Source: "routed", Gain: 1, OffsetMS: d.OffsetMS, Routes: routes}, nil
}
