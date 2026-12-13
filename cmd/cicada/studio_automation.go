package main

import (
	"encoding/json"
	"net/http"

	edits "m31labs.dev/cicada/edit"
)

func (s *studio) editAutomation(w http.ResponseWriter, r *http.Request) {
	edit, ok := studioRequest(w, r)
	if !ok {
		return
	}
	if edit.Action == "mod-source-add" || edit.Action == "mod-source-edit" || edit.Action == "mod-route" {
		var intent edits.Intent
		if edit.Action == "mod-source-add" {
			var source edits.AddModulator
			if err := json.Unmarshal(edit.Value, &source); err != nil {
				studioJSON(w, http.StatusBadRequest, map[string]string{"error": "choose a modulation source"})
				return
			}
			intent = &source
		} else if edit.Action == "mod-source-edit" {
			var source edits.EditModulator
			if err := json.Unmarshal(edit.Value, &source); err != nil {
				studioJSON(w, http.StatusBadRequest, map[string]string{"error": "choose a modulation source"})
				return
			}
			intent = &source
		} else {
			var route edits.ModulationRoute
			if err := json.Unmarshal(edit.Value, &route); err != nil {
				studioJSON(w, http.StatusBadRequest, map[string]string{"error": "choose a modulation route"})
				return
			}
			intent = &route
		}
		s.applyIntents(w, edit, edits.Envelope{Intents: []edits.Intent{intent}}, edits.ParamWriterAuto, nil)
		return
	}
	if edit.Action == "automation-point-set" || edit.Action == "automation-point-remove" {
		edition, err := mixerSourceEdition(s.path)
		if err != nil || edition < 2 {
			studioJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "continuous automation needs an edition-2 score"})
			return
		}
		var point studioCurvePoint
		if err := json.Unmarshal(edit.Value, &point); err != nil {
			studioJSON(w, http.StatusBadRequest, map[string]string{"error": "choose an automation point"})
			return
		}
		env := edits.Envelope{Intents: []edits.Intent{curvePointIntent(edit.Path, point, edit.Action == "automation-point-remove")}}
		edit.Label = studioEditLabel(edit)
		s.applyPreparedIntents(w, edit, env, edits.ParamWriterAuto, func([]byte, *edits.Options) (edits.Envelope, error) {
			if err := s.automationCaptureGuard(); err != nil {
				return edits.Envelope{}, err
			}
			return env, nil
		}, nil, nil)
		return
	}
	if edit.Action == "automation-splice" {
		edition, err := mixerSourceEdition(s.path)
		if err != nil || edition < 2 {
			studioJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "continuous automation needs an edition-2 score"})
			return
		}
		var splice studioCurveSplice
		if err := json.Unmarshal(edit.Value, &splice); err != nil {
			studioJSON(w, http.StatusBadRequest, map[string]string{"error": "choose an automation splice"})
			return
		}
		intent := &edits.SpliceAutomationLane{Entity: edits.EntityID("param:" + edit.Path), StartAt: splice.StartAt, EndAt: splice.EndAt, Replace: splice.Replace, Points: splice.Points}
		env := edits.Envelope{Intents: []edits.Intent{intent}}
		edit.Label = studioEditLabel(edit)
		s.applyPreparedIntents(w, edit, env, edits.ParamWriterAuto, func([]byte, *edits.Options) (edits.Envelope, error) {
			if err := s.automationCaptureGuard(); err != nil {
				return edits.Envelope{}, err
			}
			return env, nil
		}, nil, nil)
		return
	}
	if edit.Action != "automation-set" && edit.Action != "automation-remove" {
		studioJSON(w, http.StatusBadRequest, map[string]string{"error": "choose an automation operation"})
		return
	}
	_, err := mixerSourceEdition(s.path)
	if err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		return
	}
	entity := edits.EntityID("setting:" + edit.Scene + "/" + edit.Path)
	var intent edits.Intent = &edits.SetSceneSetting{Entity: entity, Value: edit.Value}
	if edit.Action == "automation-remove" {
		intent = &edits.RemoveSceneSetting{Entity: entity}
	}
	edit.Label = studioEditLabel(edit)
	s.applyIntents(w, edit, edits.Envelope{Intents: []edits.Intent{intent}}, edits.ParamWriterAuto, nil)
}

// studioCurveSplice is an automation-splice request: points spliced into
// one parameter lane in a single edit (one Undo step).
type studioCurveSplice struct {
	StartAt string                      `json:"startAt"`
	EndAt   string                      `json:"endAt"`
	Replace bool                        `json:"replace"`
	Points  []edits.AutomationPointSpec `json:"points"`
}

// curvePointIntent maps one automation point request to its intent.
func curvePointIntent(path string, point studioCurvePoint, remove bool) edits.Intent {
	entity := edits.EntityID("param:" + path)
	if remove {
		return &edits.RemoveAutomationPoint{Entity: entity, OldAt: point.OldAt, At: point.At, Shape: point.Shape, Curve: point.Curve}
	}
	return &edits.SetAutomationPoint{Entity: entity, OldAt: point.OldAt, At: point.At, Value: point.Value, Shape: point.Shape, Curve: point.Curve}
}
