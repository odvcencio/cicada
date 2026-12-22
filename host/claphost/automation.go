package claphost

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
)

// Beats are zero-based quarter notes. Values use the plugin's parameter
// range (normalized for VST3). A lane holds its final value through the tail.
type AutomationPoint struct {
	Beat  float64 `json:"beat"`
	Value float64 `json:"value"`
}
type AutomationLane struct {
	ParamID uint32            `json:"param_id"`
	Curve   string            `json:"curve"`
	Points  []AutomationPoint `json:"points"`
	name    string            // optional unresolved CLI name, never read from a score
}

const (
	MaxAutomationLanes  = 8
	MaxAutomationPoints = 128
)

// ParseAutomation accepts a numeric ID or a parameter name. Resolve names
// only after selecting the plugin class in a multi-plugin module.
func ParseAutomation(spec string) (AutomationLane, error) {
	name, raw, ok := strings.Cut(spec, "=")
	name = strings.TrimSpace(name)
	lane := AutomationLane{Curve: "linear"}
	if !ok || name == "" {
		return lane, fmt.Errorf("expected parameter=beat:value,beat:value")
	}
	if id, err := strconv.ParseUint(name, 10, 32); err == nil {
		lane.ParamID = uint32(id)
	} else {
		lane.name = name
	}
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "hold@") {
		lane.Curve = "hold"
		raw = strings.TrimPrefix(raw, "hold@")
	}
	for _, pair := range strings.Split(raw, ",") {
		b, v, ok := strings.Cut(pair, ":")
		beat, errBeat := strconv.ParseFloat(strings.TrimSpace(b), 64)
		value, errValue := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if !ok || errBeat != nil || errValue != nil {
			return lane, fmt.Errorf("expected beat:value in automation point %q", pair)
		}
		lane.Points = append(lane.Points, AutomationPoint{beat, value})
	}
	return lane, lane.validate()
}

func (l AutomationLane) validate() error {
	if l.Curve != "linear" && l.Curve != "hold" {
		return fmt.Errorf("choose a linear or hold curve")
	}
	if len(l.Points) == 0 || len(l.Points) > MaxAutomationPoints {
		return fmt.Errorf("use 1 to %d points per automation lane", MaxAutomationPoints)
	}
	for i, p := range l.Points {
		if !(p.Beat >= 0 && p.Beat <= 1e7) || (i == 0 && p.Beat != 0) || (i > 0 && p.Beat <= l.Points[i-1].Beat) {
			return fmt.Errorf("start automation at beat 0 and enter increasing beat positions up to 10000000")
		}
		if math.IsNaN(p.Value) || math.IsInf(p.Value, 0) {
			return fmt.Errorf("automation point %d needs a finite value", i+1)
		}
	}
	return nil
}

// EncodeAutomation is shared by live edits and offline freeze. Send one
// bounded replacement so the worker can accept or refuse the entire change.
func EncodeAutomation(lanes []AutomationLane) ([]byte, error) {
	if len(lanes) > MaxAutomationLanes {
		return nil, fmt.Errorf("use at most %d automation lanes per plugin", MaxAutomationLanes)
	}
	le := binary.LittleEndian
	buf := le.AppendUint32(nil, uint32(len(lanes)))
	for i, l := range lanes {
		if l.name != "" {
			return nil, fmt.Errorf("unresolved automation parameter %q", l.name)
		}
		if err := l.validate(); err != nil {
			return nil, err
		}
		for _, old := range lanes[:i] {
			if old.ParamID == l.ParamID {
				return nil, fmt.Errorf("duplicate automation for parameter %d", l.ParamID)
			}
		}
		buf = le.AppendUint32(buf, l.ParamID)
		var hold uint32
		if l.Curve == "hold" {
			hold = 1
		}
		buf = le.AppendUint32(buf, hold)
		buf = le.AppendUint32(buf, uint32(len(l.Points)))
		for _, p := range l.Points {
			buf = le.AppendUint64(buf, math.Float64bits(p.Beat))
			buf = le.AppendUint64(buf, math.Float64bits(p.Value))
		}
	}
	return buf, nil
}

func prepareAutomation(worker, path, id string, lanes []AutomationLane) ([]AutomationLane, error) {
	if len(lanes) == 0 {
		return nil, nil
	}
	lanes = slices.Clone(lanes)
	var info *InspectResult
	for i, lane := range lanes {
		if lane.name == "" {
			continue
		}
		if info == nil {
			var err error
			info, err = Inspect(worker, path, id)
			if err != nil {
				return nil, err
			}
		}
		found := false
		for _, p := range info.Parameters {
			if p.Hidden || !strings.EqualFold(p.Name, lane.name) {
				continue
			}
			if found {
				return nil, fmt.Errorf("more than one parameter named %q, use a numeric ID", lane.name)
			}
			lanes[i].ParamID, lanes[i].name = p.ID, ""
			found = true
		}
		if !found {
			return nil, fmt.Errorf("unknown automation parameter %q", lane.name)
		}
	}
	return lanes, nil
}

func automationArgs(args []string, file string, lanes []AutomationLane) ([]string, error) {
	if len(lanes) == 0 {
		return args, nil
	}
	data, err := EncodeAutomation(lanes)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(file, data, 0600); err != nil {
		return nil, err
	}
	return append(args, "-automation", file), nil
}
