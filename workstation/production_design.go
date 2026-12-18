package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"m31labs.dev/cicada/internal/production"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
)

// A form can carry a full design. Only a private draft key follows it into
// redirects, audio URLs and the link back from a review.
func deskSubmission(in url.Values) url.Values {
	q := deskValues(in)
	for k := range in {
		if k == "author" || k == "description" || strings.HasPrefix(k, "synth_") || strings.HasPrefix(k, "fx_") {
			q.Set(k, in.Get(k))
		}
	}
	return q
}

func readDesigner(p *production.Patch, q url.Values) error {
	if q.Has("author") {
		p.Author = strings.TrimSpace(q.Get("author"))
	}
	if q.Has("description") {
		p.Description = strings.TrimSpace(q.Get("description"))
	}
	var problem error
	integer := func(k string) int {
		n, err := strconv.Atoi(q.Get(k))
		if err != nil && problem == nil {
			problem = fmt.Errorf("enter a whole number for %s", k)
		}
		return n
	}
	decimal := func(k string) float64 {
		n, err := strconv.ParseFloat(q.Get(k), 64)
		if err != nil && problem == nil {
			problem = fmt.Errorf("enter a number for %s", k)
		}
		return n
	}
	if p.Instrument != "synth" {
		p.Synth = nil
	} else if q.Has("synth_mode") {
		s := &production.Synth{Mode: q.Get("synth_mode"), Filter: q.Get("synth_filter"), Resonance: decimal("synth_resonance"), DecayMS: integer("synth_decay"), Sustain: decimal("synth_sustain"), Sweep: decimal("synth_sweep"), Route: q.Get("synth_route"), RateHz: decimal("synth_rate")}
		for i := 1; i <= 3; i++ {
			key := fmt.Sprintf("synth_%d_", i)
			wave := q.Get(key + "wave")
			if wave == "off" {
				continue
			}
			s.Sources = append(s.Sources, production.Oscillator{Wave: wave, Semitones: integer(key + "semitones"), Cents: integer(key + "cents"), Level: decimal(key + "level")})
		}
		p.Synth = s
	} else if p.Synth == nil {
		p.Synth = production.Blank().Synth
	}
	if p.Chain != "rack" {
		p.Rack = nil
	} else if q.Has("fx_count") {
		n := integer("fx_count")
		if n < 0 || n > production.MaxInserts {
			return fmt.Errorf("choose up to %d effects", production.MaxInserts)
		}
		p.Rack = nil
		for i := 1; i <= n; i++ {
			key := fmt.Sprintf("fx_%d_", i)
			kind := q.Get(key + "kind")
			spec, ok := production.LookupStage(kind)
			if !ok {
				return fmt.Errorf("choose a supported effect in slot %d", i)
			}
			s := production.NewStage(kind)
			s.Bypass = q.Get(key+"bypass") == "on"
			for _, ctl := range spec.Controls {
				s.Values[ctl.ID] = decimal(key + ctl.ID)
			}
			p.Rack = append(p.Rack, s)
		}
	}
	return problem
}

// The buttons also work as ordinary form submissions without WebAssembly.
func changeDesk(p production.Patch, action string, form url.Values) (production.Patch, error) {
	switch action {
	case "design":
		p.Instrument = "synth"
		p.Synth = production.Blank().Synth
	case "expand":
		rack, err := p.EditableRack()
		if err != nil {
			return p, err
		}
		p.Chain, p.Inserts, p.Rack = "rack", nil, rack
	case "empty":
		p.Chain, p.Inserts, p.Rack = "rack", nil, nil
		p.DelayDB, p.PlateDB = -60, -60
	case "remix-voice", "remix-rack":
		donor, err := production.ReadPatch(strings.NewReader(form.Get("donor")))
		if err != nil {
			return p, fmt.Errorf("paste a valid patch code or JSON. %w", err)
		}
		return production.Remix(p, donor, strings.TrimPrefix(action, "remix-"))
	case "fx-add":
		if p.Chain != "rack" || len(p.Rack) >= production.MaxInserts {
			return p, fmt.Errorf("remove an effect first")
		}
		p.Rack = append(p.Rack, production.NewStage(form.Get("add_kind")))
	case "update", "share", "new", "voice", "rack":
	default:
		parts := strings.Split(action, "-")
		if len(parts) != 3 || parts[0] != "fx" {
			return p, fmt.Errorf("unknown Sound desk action")
		}
		i, err := strconv.Atoi(parts[2])
		i--
		if err != nil || i < 0 || i >= len(p.Rack) {
			return p, fmt.Errorf("choose an existing effect")
		}
		switch {
		case parts[1] == "remove":
			p.Rack = append(p.Rack[:i], p.Rack[i+1:]...)
		case parts[1] == "up" && i > 0:
			p.Rack[i], p.Rack[i-1] = p.Rack[i-1], p.Rack[i]
		case parts[1] == "down" && i+1 < len(p.Rack):
			p.Rack[i], p.Rack[i+1] = p.Rack[i+1], p.Rack[i]
		case parts[1] == "copy" && len(p.Rack) < production.MaxInserts:
			p.Rack = append(p.Rack, production.Stage{})
			copy(p.Rack[i+1:], p.Rack[i:])
			p.Rack[i+1].Values = maps.Clone(p.Rack[i].Values)
		default:
			return p, fmt.Errorf("cannot move this effect there")
		}
	}
	return p, production.Validate(p)
}

func (s *studioApp) deskDraft(r *http.Request, v workspace, p production.Patch, q url.Values) (url.Values, error) {
	data, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	key, err := s.storeFileDraft(string(data), v.Revision, workspaceOwner(r), "desk-patch", p.ID)
	if err != nil {
		return nil, err
	}
	next := url.Values{"patch": {key}}
	for _, k := range []string{"back", "destination", "prefix", "new_track"} {
		if q.Get(k) != "" {
			next.Set(k, q.Get(k))
		}
	}
	return next, nil
}

func (s *studioApp) submitDesk(ctx *server.Context, back string, v workspace, editor bool, p production.Patch, q url.Values) gosx.Node {
	r := ctx.Request
	action := r.PostFormValue("action")
	changed, err := changeDesk(p, action, r.PostForm)
	if err != nil {
		ctx.SetStatus(http.StatusUnprocessableEntity)
		resume := productionPath
		if prev, e := s.deskDraft(r, v, p, q); e == nil {
			resume += "?" + prev.Encode()
		}
		return studioToolPage("Sound desk", back, toolStatus(err.Error()), deskLink(resume, "Keep editing"))
	}
	// Compact, public factory controls still work as bookmarkable links.
	if changed.Synth != nil || changed.Chain == "rack" || changed.Author != "" || changed.Description != "" || q.Get("patch") != "" || action == "share" || strings.HasPrefix(action, "remix-") {
		q, err = s.deskDraft(r, v, changed, q)
		if err != nil {
			ctx.SetStatus(500)
			return studioToolPage("Sound desk", back, toolStatus(err.Error()))
		}
	} else {
		q = deskValues(q)
	}
	if action == "new" || action == "rack" || action == "voice" {
		return s.reviewDeskEdit(ctx, back, v, editor, changed, q)
	}
	anchor := ""
	switch {
	case action == "share":
		q.Set("show", "share")
		anchor = "#desk-share"
	case action == "design":
		anchor = "#desk-synth"
	case action == "expand" || action == "empty" || strings.HasPrefix(action, "fx-"):
		anchor = "#desk-effects"
	}
	ctx.Header().Set("Location", productionPath+"?"+q.Encode()+anchor)
	ctx.SetStatus(http.StatusSeeOther)
	return gosx.Fragment()
}
