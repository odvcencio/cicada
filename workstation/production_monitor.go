package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"

	"m31labs.dev/cicada/internal/monitor"
	"m31labs.dev/cicada/internal/production"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/engine"
	"m31labs.dev/gosx/server"
	"m31labs.dev/gosx/session"
)

const productionMonitorPath = "/media/production/compare"

func (s *studioApp) deskMonitor(w http.ResponseWriter, r *http.Request) {
	select {
	case deskRenders <- struct{}{}:
		defer func() { <-deskRenders }()
	case <-r.Context().Done():
		return
	}
	if r.PostFormValue("mode") == "patch" {
		patch, err := s.patchFromDesk(r, deskSubmission(r.PostForm))
		if err != nil {
			http.Error(w, err.Error(), 422)
			return
		}
		if len(patch.Effects()) == 0 && patch.PlateDB <= -60 && patch.DelayDB <= -60 {
			http.Error(w, "The patch is already dry. Choose an insert chain or turn up a send.", 422)
			return
		}
		wet, err := production.WAV(patch)
		if err != nil {
			http.Error(w, err.Error(), 422)
			return
		}
		if r.Context().Err() != nil {
			return
		}
		patch.Chain, patch.Inserts, patch.Rack, patch.PlateDB, patch.DelayDB = "dry", nil, nil, -60, -60
		dry, err := production.WAV(patch)
		if err != nil {
			http.Error(w, err.Error(), 422)
			return
		}
		pair, err := production.MonitorPair(r.Context(), wet, dry)
		if err != nil {
			http.Error(w, err.Error(), 422)
			return
		}
		production.ServePair(w, pair, wet, dry)
		return
	}
	_, role := s.collaboration.member(r, false)
	if role != "editor" && role != "owner" {
		http.Error(w, "Editing access required.", 403)
		return
	}
	saved, ok := s.draft(r.PostFormValue("review"), workspaceOwner(r))
	var input production.Preview
	if ok && saved.Kind == grooveReviewKind {
		input, ok = reviewedGroove(saved)
	} else {
		var d deskReview
		ok = ok && saved.Kind == "desk-review" && json.Unmarshal([]byte(saved.Source), &d) == nil
		input = production.Preview{Patch: d.Patch, Target: d.Target, Revision: d.Revision, SourceRevision: d.SourceRevision, Generation: d.Generation}
	}
	if !ok {
		http.Error(w, "Preview the edit again before comparing.", 409)
		return
	}
	bar, e1 := strconv.Atoi(r.PostFormValue("bar"))
	bars, e2 := strconv.Atoi(r.PostFormValue("bars"))
	if e1 != nil || e2 != nil || bar < 1 || bar > 512 || bars < 1 || bars > 4 {
		http.Error(w, "Choose a starting bar from 1 to 512 and a length of 1 to 4 bars.", 400)
		return
	}
	input.Bar, input.Bars = bar, bars
	resp, err := s.backend.request(r.Context(), http.MethodPost, "/api/production/preview", input)
	if err != nil {
		http.Error(w, "The preview service could not render this passage. Try fewer bars.", 502)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var problem struct{ Error string }
		if json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&problem) != nil || problem.Error == "" {
			problem.Error = "The preview service could not render this passage."
		}
		http.Error(w, problem.Error, resp.StatusCode)
		return
	}
	var pair monitor.Pair
	meta := resp.Header.Get(monitor.Header)
	if json.Unmarshal([]byte(meta), &pair) != nil || !pair.Valid() || resp.ContentLength != int64(pair.ABytes+pair.BBytes) {
		http.Error(w, "The preview service returned an incomplete comparison.", 502)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Length", strconv.Itoa(pair.ABytes+pair.BBytes))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set(monitor.Header, meta)
	_, _ = io.CopyN(w, resp.Body, resp.ContentLength)
}

func deskMonitorPanel(ctx *server.Context, review string) gosx.Node {
	a, as, el, txt := gosx.Attr, gosx.Attrs, gosx.El, gosx.Text
	class := func(s string) gosx.AttrList { return as(a("class", s)) }
	button := func(id, label string) gosx.Node {
		return el("button", as(a("type", "button"), a("data-ab", id)), txt(label))
	}
	check := func(id, label string) gosx.Node {
		return el("label", el("input", as(a("type", "checkbox"), a("data-ab", id), gosx.BoolAttr("checked"))), txt(label))
	}
	side := func(id, label string) gosx.Node {
		return el("button", as(a("type", "button"), a("data-ab", id), a("aria-pressed", strconv.FormatBool(id == "a"))), txt(label), el("small"))
	}
	mode, heading, left, right := "patch", "Compare processing", "A · Patch", "B · Dry"
	var rangeInputs gosx.Node
	if review != "" {
		mode, heading, left, right = "session", "Listen in this session", "A · Saved", "B · Preview"
		rangeInputs = gosx.Fragment(field("Start bar", numberInput("bar", "1", "1", "512")), field("Bars", selectInput("bars", "1", []string{"1", "2", "3", "4"})))
	}
	panel := el("section", as(a("class", "ab-monitor"), a("aria-label", heading), a("data-mode", mode), a("data-url", productionMonitorPath), gosx.BoolAttr("hidden")),
		hidden("csrf_token", session.Token(ctx.Request)), hidden("review", review),
		el("div", class("ab-heading"), el("h3", txt(heading)), rangeInputs, button("load", "Prepare A/B")),
		el("p", as(a("role", "status"), a("aria-live", "polite")), txt("Switch at the same moment with loudness matched. Playback starts only when you press Play.")),
		el("div", as(a("class", "ab-player"), gosx.BoolAttr("hidden")),
			el("div", class("ab-sides"), side("a", left), side("b", right), side("diff", "Difference")),
			el("div", class("ab-track"), el("canvas", as(a("width", "1600"), a("height", "104"), a("aria-hidden", "true"))),
				el("input", as(a("aria-label", "Comparison position"), a("data-ab", "position"), a("type", "range"), a("min", "0"), a("max", "1"), a("step", "0.001"), a("value", "0")))),
			el("div", class("ab-transport"), button("play", "Play"), button("reset", "Rewind"), el("output", txt("0.00 s")), check("loop", "Loop"), check("match", "Level match"), field("Monitor", selectInput("listen", "Stereo", []string{"Stereo", "Mono", "Sides"})))))
	return meterEngine(ctx, engine.Config{Name: "CicadaAB", Kind: engine.KindSurface, MountID: "cicada-ab", Runtime: engine.RuntimeGoWASM, RequiredCapabilities: []engine.Capability{engine.CapWASM, engine.CapFetch}}, panel)
}
