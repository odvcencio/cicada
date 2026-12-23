package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

func (s *studio) presetMorph(w http.ResponseWriter, r *http.Request, req soundRequest) {
	handle := func(w http.ResponseWriter, r *http.Request) {
		source, err := os.ReadFile(s.path)
		if err != nil {
			studioPluginError(w, 422, "unavailable", err.Error())
			return
		}
		p, err := compileStudioSource(s.path, source)
		if err != nil {
			studioPluginError(w, 422, "invalid_score", err.Error())
			return
		}
		score, _ := notation.ParseEdition(source, p.Edition)
		if score == nil || p.Edition != 2 {
			studioPluginError(w, 422, "edition", "live macros require a valid cicada 2 score")
			return
		}
		if req.Action == "presets" {
			studioJSON(w, 200, map[string]any{"tracks": project.PresetPairings(p, score), "revision": studioRevision(source)})
			return
		}
		blank := req.Action == "new_macro"
		hasPair := req.Track != "" && req.PresetA != "" && req.PresetB != ""
		if (!blank && !hasPair) || (blank && (req.Track != "" || req.PresetA != "" || req.PresetB != "")) {
			studioPluginError(w, 400, "usage", "morph needs track, preset_a and preset_b. Omit all three for new_macro.")
			return
		}
		if req.Action != "plan_morph" && studioRevision(source) != req.Revision {
			studioPluginError(w, 409, "revision_mismatch", "refresh the score before saving")
			return
		}
		smooth := 120.0
		if req.SmoothMS != nil {
			smooth = *req.SmoothMS
		}
		plan, err := project.PlanMorph(p, score, string(source), req.Track, req.PresetA, req.PresetB, req.Macro, req.Position, smooth)
		if err == nil {
			_, err = compileStudioSource(s.path, []byte(plan.Source))
		}
		if err != nil {
			studioJSON(w, 422, map[string]any{"error": err.Error(), "code": "invalid_morph", "skipped": plan.Skipped})
			return
		}
		if req.Action == "plan_morph" {
			studioJSON(w, 200, plan)
			return
		}
		edit := studioEdit{Label: "Create macro " + req.Macro, Revision: req.Revision, SourceRevision: req.SourceRevision, Generation: req.Generation, RequestID: req.RequestID}
		s.applyIntents(w, edit, edits.Envelope{Intents: []edits.Intent{&edits.ReplaceText{Source: plan.Source}}}, edits.ParamWriterAuto, nil)
	}
	if req.Action == "morph" || req.Action == "new_macro" {
		body, _ := json.Marshal(req)
		r.Body = io.NopCloser(bytes.NewReader(body))
		s.admitStudioWrite("sound-morph", handle)(w, r)
		return
	}
	handle(w, r)
}
