package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"

	"m31labs.dev/cicada/project"
)

type macroGestureError struct {
	code string
	error
}

// Called with the Studio lock held. All three sources (the curve editor,
// a Live slider and an agent) share a sixteenth, take ID and recovery file.
func (s *studio) performMacroLocked(name string, value float64, source []byte) error {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > 1 {
		return fmt.Errorf("macro value must be between 0 and 1")
	}
	take := s.automationRecording
	recording := take != nil && take.Active && !take.Saving && take.Macro != "" && take.Macro == name
	var tick int64
	if recording {
		state := s.transport.snapshot()
		tick = automationTick(state, take.End)
		n := len(take.Points)
		if !state.Playing || state.Pending || state.MIDIClockEpoch != take.Epoch || n > 0 && tick < take.Points[n-1].Tick || n >= 1024 && tick > take.Points[n-1].Tick {
			s.finishMacroPass(take, false)
			take.Active = false
			finalizeAutomationRecording(take)
			if err := s.persistAutomationRecording(true); err != nil {
				return err
			}
			return fmt.Errorf("playback changed or the macro pass is full, keep or discard it")
		}
	}
	if source != nil {
		if code, err := s.transport.setAgentMacro(source, name, float32(value)); err != nil {
			return &macroGestureError{code, err}
		}
	} else {
		player := s.livePlayer()
		if player == nil {
			return fmt.Errorf("audio transport is not running")
		}
		if err := player.SetMacro(name, float32(value)); err != nil {
			return err
		}
	}
	if !recording {
		return nil
	}
	pt := recordedAutomationPoint{tick, value}
	if n := len(take.Points); n > 0 && take.Points[n-1].Tick == tick {
		take.Points[n-1] = pt
	} else {
		take.Points = append(take.Points, pt)
		take.Points = simplifyFinalizedAutomationPoints(take.Points)
	}
	return s.persistAutomationRecording(false)
}

func (s *studio) finishMacroPass(take *studioAutomationRecording, discard bool) {
	if take == nil || take.Macro == "" || !take.Active {
		return
	}
	if p := s.livePlayer(); p != nil {
		if discard {
			if _, hasLane := macroLane(take.Project, take.Macro); !hasLane {
				_ = p.SetMacro(take.Macro, take.BeforeMacro)
			}
		}
		p.WriteMacro("")
	}
}

func macroLane(p *project.Project, name string) (project.AutomationLane, bool) {
	if p != nil {
		for _, l := range p.Automation {
			if l.Path == project.MacroPath(name) {
				return l, true
			}
		}
	}
	return project.AutomationLane{}, false
}

type soundRequest struct {
	ProfileID      string             `json:"profile_id,omitempty"`
	Input          string             `json:"input,omitempty"`
	InputGain      *float64           `json:"input_gain,omitempty"`
	PlanID         string             `json:"plan_id,omitempty"`
	Resolve        map[int]rackChoice `json:"resolve,omitempty"`
	Library        bool               `json:"library,omitempty"`
	PluginKey      string             `json:"plugin_key,omitempty"`
	PluginID       string             `json:"plugin_id,omitempty"`
	Query          string             `json:"query,omitempty"`
	Preset         string             `json:"preset,omitempty"`
	Mode           string             `json:"mode,omitempty"`
	Value          *float64           `json:"value,omitempty"`
	Bypass         *bool              `json:"bypass,omitempty"`
	Step           int                `json:"step,omitempty"`
	RackID         string             `json:"rack_id,omitempty"`
	Resume         *bool              `json:"resume,omitempty"`
	BindingID      string             `json:"binding_id,omitempty"`
	SlotGeneration uint64             `json:"slot_generation,omitempty"`
	InsertID       uint64             `json:"insert_id,omitempty"`
	ParamID        *uint32            `json:"param_id,omitempty"`
	From           *float64           `json:"from,omitempty"`
	To             *float64           `json:"to,omitempty"`
	Curve          string             `json:"curve,omitempty"`
	Track          string             `json:"track,omitempty"`
	PresetA        string             `json:"preset_a,omitempty"`
	PresetB        string             `json:"preset_b,omitempty"`
	Position       float64            `json:"position,omitempty"`
	SmoothMS       *float64           `json:"smooth_ms,omitempty"`
	Action         string             `json:"action"`
	Macro          string             `json:"macro,omitempty"`
	PartSeconds    float64            `json:"part_seconds,omitempty"`
	TakeID         string             `json:"take_id,omitempty"`
	Replace        bool               `json:"replace,omitempty"`
	Revision       string             `json:"revision,omitempty"`
	SourceRevision string             `json:"source_revision,omitempty"`
	Generation     string             `json:"generation,omitempty"`
	RequestID      string             `json:"request_id,omitempty"`
}

func (s *studio) soundCommand(w http.ResponseWriter, r *http.Request) {
	var req soundRequest
	if !studioSameOrigin(r) {
		studioPluginError(w, 403, "origin", "cross-origin sound control refused")
		return
	}
	if !decodePluginJSON(w, r, 64<<10, &req) {
		return
	}
	switch req.Action {
	case "calibration":
		if req.Mode == "" {
			req.Mode = "status"
		}
		s.runAudioCalibration(w, r, studioCalibrateRequest{Mode: req.Mode, ProfileID: req.ProfileID})
	case "wingbeat":
		s.wingbeatRequest(w, r, req)
	case "plugins", "inspect_plugin":
		s.pluginCatalog(w, req)
	case "rack_files":
		names, err := s.rackFiles(req.Library)
		if err != nil {
			studioPluginError(w, 422, "rack_file", err.Error())
			return
		}
		studioJSON(w, 200, map[string]any{"library": req.Library, "presets": names})
	case "plan_import", "import_rack", "export_rack", "load_rack", "save_rack", "close_rack", "forget_rack",
		"load_plugin", "load_preset", "save_preset", "add_insert", "move_insert", "remove_insert", "set_param", "bypass", "restart":
		s.rackCommand(w, r, req)
	case "rack", "restore_binding", "forget", "bind", "plan_bind", "bind_presets", "print", "unbind":
		s.soundPlugin(w, req)
	case "presets", "plan_morph", "morph", "new_macro":
		s.presetMorph(w, r, req)
	case "status":
		s.mu.Lock()
		defer s.mu.Unlock()
		s.restoreAutomationRecording()
		data := map[string]any{"active": false}
		if take := s.automationRecording; take != nil && take.Macro != "" {
			data["take_id"], data["active"], data["macro"], data["points"] = take.ID, take.Active, take.Macro, take.Points
		}
		studioJSON(w, 200, data)
	case "record", "keep", "discard":
		edit := studioEdit{Action: req.Action, Name: req.TakeID, Revision: req.Revision, SourceRevision: req.SourceRevision, Generation: req.Generation, RequestID: req.RequestID}
		if req.Action == "record" {
			if req.Macro == "" || req.TakeID != "" {
				studioPluginError(w, 400, "usage", "record needs a macro name")
				return
			}
			edit.Action, edit.Path = "start", project.MacroPath(req.Macro)
			edit.Value, _ = json.Marshal(map[string]bool{"replace": req.Replace})
		} else if req.TakeID == "" {
			studioPluginError(w, 400, "usage", "keep and discard need take_id")
			return
		}
		// Use Studio's admission and replay receipts, including a retry after
		// the take was removed by a successful write.
		body, err := json.Marshal(edit)
		if err != nil {
			studioPluginError(w, 400, "usage", err.Error())
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		s.admitStudioWrite("automation-recording", s.automationRecordingCommand)(w, r)
	default:
		studioPluginError(w, 400, "usage", "unknown sound action")
	}
}
