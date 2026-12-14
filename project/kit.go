package project

import (
	"fmt"
	"strings"

	"m31labs.dev/cicada/instrument"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/kernel/voice/modeledkit"
)

// CompileKit resolves an authored kit to bounded lane bindings. Missing lanes
// remain off. Instrument defaults are lowered once, before audio playback.
func CompileKit(kit Kit, programs map[string]*instrument.Program) (*[drum.LaneCount]engine.KitLaneBinding, error) {
	return CompileKitAtSampleRate(kit, programs, 48_000)
}

// CompileKitAtSampleRate validates graph delays against each lane's fixed
// trigger pitch at the playback or export rate before binding the graph.
func CompileKitAtSampleRate(kit Kit, programs map[string]*instrument.Program, sampleRate int) (*[drum.LaneCount]engine.KitLaneBinding, error) {
	return CompileKitWithSamplers(kit, programs, nil, sampleRate)
}

// CompileKitWithSamplers also resolves lanes bound to a sample pack note.
// samplers maps each declared sampler name to whether it is a pack.
func CompileKitWithSamplers(kit Kit, programs map[string]*instrument.Program, samplers map[string]bool, sampleRate int) (*[drum.LaneCount]engine.KitLaneBinding, error) {
	bindings := new([drum.LaneCount]engine.KitLaneBinding)
	if kit.Lanes == nil {
		return nil, fmt.Errorf("kit %s lanes must be explicit", kit.ID)
	}
	samplerLanes, err := KitSamplerLanes(kit, programs, samplers)
	if err != nil {
		return nil, err
	}
	isSamplerLane := map[drum.Lane]bool{}
	for _, sl := range samplerLanes {
		isSamplerLane[sl.Lane] = true
		// The host attaches the loaded pack to Pack when it compiles the track.
		bindings[sl.Lane] = engine.KitLaneBinding{Kind: engine.KitLaneSampler, Sampler: sl.Sampler, SampleNote: sl.Note}
	}
	for _, source := range sortedKeys(kit.Lanes) {
		target := kit.Lanes[source]
		if lane, ok := drumLane(source); ok && isSamplerLane[lane] {
			continue
		}
		lane, ok := drumLane(source)
		if !ok {
			return nil, fmt.Errorf("kit %s has unknown lane %s", kit.ID, source)
		}
		if strings.HasPrefix(target, "builtin.") {
			recipe, ok := drumLane(strings.TrimPrefix(target, "builtin."))
			if !ok {
				return nil, fmt.Errorf("kit %s has unknown built-in drum %s", kit.ID, target)
			}
			bindings[lane] = engine.KitLaneBinding{Kind: engine.KitLaneBuiltin, Recipe: recipe}
			continue
		}
		if strings.HasPrefix(target, "model.") && programs[target] == nil {
			// An imported declared instrument named model.* wins over the
			// modeled profile of the same name (handled by the graph path
			// below); otherwise resolve the modeled profile, including
			// the band names snare_grace / crowd_stand / crowd_shout.
			name := strings.TrimPrefix(target, "model.")
			if role, ok := modeledkit.BandRoleForName(name); ok {
				bindings[lane] = engine.KitLaneBinding{
					Kind: engine.KitLaneBattery, BatteryRole: role,
					BatteryLevelDB: -6,
					BatteryRollEnabled: role == modeledkit.BandDrumSnare ||
						role == modeledkit.BandDrumConcertSnare ||
						role == modeledkit.BandDrumTimpani1 ||
						role == modeledkit.BandDrumTimpani2 ||
						role == modeledkit.BandDrumTimpani3,
				}
				continue
			}
			if profile, grace, crowd, ok := modeledkit.ParseBandModel(name); ok {
				params := modeledkit.DefaultParams()
				if grace {
					params = modeledkit.GraceSnareParams()
				} else {
					params = modeledkit.CrowdParams(crowd)
				}
				bindings[lane] = engine.KitLaneBinding{
					Kind: engine.KitLaneModeled, Model: profile,
					ModelParams: params, ModelLevelDB: -6,
				}
				continue
			}
			profile, ok := modeledkit.ParseProfile(name)
			if !ok {
				return nil, fmt.Errorf("kit %s has unknown modeled drum %s", kit.ID, target)
			}
			bindings[lane] = engine.KitLaneBinding{
				Kind: engine.KitLaneModeled, Model: profile,
				ModelParams: modeledkit.DefaultParams(), ModelLevelDB: -6,
			}
			continue
		}
		program := programs[target]
		if program == nil || program.Mode != "mono" {
			return nil, fmt.Errorf("kit %s has unknown mono instrument %s", kit.ID, target)
		}
		for _, node := range program.Nodes {
			if node.Op == "mod" || node.Op == "lfo" {
				return nil, fmt.Errorf("CICADA-UNSUPPORTED: kit %s lane %s plays instrument %s, which reads %s(); graph modulators and LFOs are not supported inside drum kits, so play the instrument on its own track to modulate it", kit.ID, source, target, node.Op)
			}
		}
		graph, err := instrument.Lower(program, nil)
		if err != nil {
			return nil, fmt.Errorf("kit %s lane %s: %w", kit.ID, source, err)
		}
		if graph.Vibrato != nil {
			return nil, fmt.Errorf("CICADA-UNSUPPORTED: instrument vibrato is not supported inside drum kits")
		}
		if graph.DelaySamples() > 0 {
			if err := validateGraphDelayNote(graph, sampleRate, int(drum.MIDINotes[lane])); err != nil {
				return nil, fmt.Errorf("CICADA-PARAM: kit %s lane %s: %w", kit.ID, source, err)
			}
		}
		bindings[lane] = engine.KitLaneBinding{Kind: engine.KitLaneGraph, Program: graph}
	}
	return bindings, nil
}

// CompileKitTrack applies controls to modeled pieces in an authored kit. The
// lane prefix names the source lane, regardless of its modeled articulation.
// Tune and decay are multipliers; position and humanize are unitless controls.
func CompileKitTrack(kit Kit, programs map[string]*instrument.Program, params map[string]Value) (*[drum.LaneCount]engine.KitLaneBinding, error) {
	return CompileKitTrackAtSampleRate(kit, programs, params, 48_000)
}

// CompileKitTrackAtSampleRate preserves modeled controls and validates graph
// delay bindings at the requested playback or export rate.
func CompileKitTrackAtSampleRate(kit Kit, programs map[string]*instrument.Program, params map[string]Value, sampleRate int) (*[drum.LaneCount]engine.KitLaneBinding, error) {
	return CompileKitTrackWithSamplers(kit, programs, nil, params, sampleRate)
}

// CompileKitTrackWithSamplers is CompileKitTrackAtSampleRate for a kit that may
// bind lanes to sample pack notes.
func CompileKitTrackWithSamplers(kit Kit, programs map[string]*instrument.Program, samplers map[string]bool, params map[string]Value, sampleRate int) (*[drum.LaneCount]engine.KitLaneBinding, error) {
	bindings, err := CompileKitWithSamplers(kit, programs, samplers, sampleRate)
	if err != nil {
		return nil, err
	}
	var graphOverrides [drum.LaneCount]map[string]Value
	for _, name := range sortedKeys(params) {
		parts := strings.SplitN(name, "_", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("kit %s has unknown parameter %s", kit.ID, name)
		}
		lane, ok := drumLane(parts[0])
		if ok && bindings[lane].Kind == engine.KitLaneSampler {
			if err := applySamplerLaneParam(kit.ID, name, parts[1], params[name], &bindings[lane]); err != nil {
				return nil, err
			}
			continue
		}
		if ok && bindings[lane].Kind == engine.KitLaneBattery {
			if err := applyBatteryLaneParam(kit.ID, name, parts[1], params[name], &bindings[lane]); err != nil {
				return nil, err
			}
			continue
		}
		if ok && bindings[lane].Kind == engine.KitLaneGraph {
			target := kit.Lanes[drum.Names[lane]]
			program := programs[target]
			if err := applyGraphLaneParam(kit.ID, name, drum.Names[lane], parts[1], params[name], program, &bindings[lane], &graphOverrides[lane]); err != nil {
				return nil, err
			}
			continue
		}
		if !ok || bindings[lane].Kind != engine.KitLaneModeled {
			return nil, fmt.Errorf("kit %s parameter %s requires a modeled lane", kit.ID, name)
		}
		value := params[name]
		if value.Number == nil || !finite(*value.Number) || value.Text != "" {
			return nil, fmt.Errorf("kit %s parameter %s requires a finite number", kit.ID, name)
		}
		unit := "unit"
		if parts[1] == "level" {
			unit = "db"
		}
		if parts[1] == "tune_hz" {
			unit = "hz"
		}
		if value.Unit != unit {
			return nil, fmt.Errorf("kit %s parameter %s requires %s, got %s", kit.ID, name, unit, value.Unit)
		}
		binding := &bindings[lane]
		number := *value.Number
		switch parts[1] {
		case "tune":
			binding.ModelParams.Tune = number
		case "tune_hz":
			// Absolute Hz tuning: Tune = hz / baseFreq, monotonic in hz
			// and range-checked by ModelParams.Validate below.
			if number <= 0 {
				return nil, fmt.Errorf("kit %s parameter %s requires a positive Hz value", kit.ID, name)
			}
			base := modeledkit.BaseFreq(binding.Model)
			if base <= 0 {
				return nil, fmt.Errorf("kit %s parameter %s: modeled profile has no base frequency", kit.ID, name)
			}
			binding.ModelParams.Tune = number / base
		case "decay":
			binding.ModelParams.Decay = number
		case "position":
			binding.ModelParams.Position = number
		case "humanize":
			binding.ModelParams.Humanize = number
		case "level":
			if number < -60 || number > 6 {
				return nil, fmt.Errorf("kit %s parameter %s requires -60..+6 dB", kit.ID, name)
			}
			binding.ModelLevelDB = number
		case "pan":
			if number < -1 || number > 1 {
				return nil, fmt.Errorf("kit %s parameter %s requires -1..1", kit.ID, name)
			}
			binding.ModelPan = number
		default:
			return nil, fmt.Errorf("kit %s has unknown modeled parameter %s", kit.ID, name)
		}
		if err := binding.ModelParams.Validate(); err != nil {
			return nil, fmt.Errorf("kit %s parameter %s: %w", kit.ID, name, err)
		}
	}
	for lane := drum.Lane(0); lane < drum.LaneCount; lane++ {
		overrides := graphOverrides[lane]
		if len(overrides) == 0 {
			continue
		}
		source := drum.Names[lane]
		program := programs[kit.Lanes[source]]
		literals := make(map[string]string, len(overrides))
		for paramName, val := range overrides {
			literal, err := valueSource(val)
			if err != nil {
				return nil, fmt.Errorf("CICADA-PARAM: kit %s lane %s parameter %s: %w", kit.ID, source, paramName, err)
			}
			literals[paramName] = literal
		}
		lowered, err := instrument.Lower(program, literals)
		if err != nil {
			return nil, fmt.Errorf("CICADA-PARAM: kit %s lane %s: %w", kit.ID, source, err)
		}
		if lowered.DelaySamples() > 0 {
			if err := validateGraphDelayNote(lowered, sampleRate, int(drum.MIDINotes[lane])); err != nil {
				return nil, fmt.Errorf("CICADA-PARAM: kit %s lane %s: %w", kit.ID, source, err)
			}
		}
		bindings[lane].Program = lowered
	}
	return bindings, nil
}

func applyGraphLaneParam(kit, name, laneName, control string, value Value, program *instrument.Program, binding *engine.KitLaneBinding, overrides *map[string]Value) error {
	if value.Number == nil || !finite(*value.Number) || value.Text != "" {
		return fmt.Errorf("CICADA-PARAM: kit %s parameter %s requires a finite number", kit, name)
	}
	number := *value.Number
	switch control {
	case "level":
		if value.Unit != "db" {
			return fmt.Errorf("CICADA-PARAM: kit %s parameter %s requires db, got %s", kit, name, value.Unit)
		}
		if number < -60 || number > 6 {
			return fmt.Errorf("CICADA-PARAM: kit %s parameter %s requires -60..+6 dB", kit, name)
		}
		binding.GraphLevelSet = true
		binding.GraphLevelDB = number
		return nil
	case "pan":
		if value.Unit != "unit" {
			return fmt.Errorf("CICADA-PARAM: kit %s parameter %s requires unit, got %s", kit, name, value.Unit)
		}
		if number < -1 || number > 1 {
			return fmt.Errorf("CICADA-PARAM: kit %s parameter %s requires -1..1", kit, name)
		}
		binding.GraphPan = number
		return nil
	default:
		if program == nil || !program.HasParameter(control) {
			return fmt.Errorf("CICADA-PARAM: kit %s lane %s has unknown parameter %s", kit, laneName, name)
		}
		if *overrides == nil {
			*overrides = make(map[string]Value)
		}
		(*overrides)[control] = value
		return nil
	}
}

// applyBatteryLaneParam applies <lane>_level and <lane>_pan to a marching
// battery lane. Synthesis controls belong to modeled drums, so a battery
// lane refuses them.
func applyBatteryLaneParam(kit, name, control string, value Value, binding *engine.KitLaneBinding) error {
	if value.Number == nil || !finite(*value.Number) || value.Text != "" {
		return fmt.Errorf("kit %s parameter %s requires a finite number", kit, name)
	}
	number := *value.Number
	switch control {
	case "level":
		if value.Unit != "db" {
			return fmt.Errorf("kit %s parameter %s requires db, got %s", kit, name, value.Unit)
		}
		if number < -60 || number > 6 {
			return fmt.Errorf("kit %s parameter %s requires -60..+6 dB", kit, name)
		}
		binding.BatteryLevelDB = number
	case "pan":
		if value.Unit != "unit" {
			return fmt.Errorf("kit %s parameter %s requires unit, got %s", kit, name, value.Unit)
		}
		if number < -1 || number > 1 {
			return fmt.Errorf("kit %s parameter %s requires -1..1", kit, name)
		}
		binding.BatteryPan = number
	default:
		return fmt.Errorf("CICADA-UNSUPPORTED: kit %s parameter %s: a battery lane supports only level and pan", kit, name)
	}
	return nil
}

// applySamplerLaneParam applies <lane>_level and <lane>_pan to a sampler lane.
// Tune, decay, position and humanize belong to modeled drums and the pack's own
// envelope, so a sampler lane refuses them.
func applySamplerLaneParam(kit, name, control string, value Value, binding *engine.KitLaneBinding) error {
	if value.Number == nil || !finite(*value.Number) || value.Text != "" {
		return fmt.Errorf("kit %s parameter %s requires a finite number", kit, name)
	}
	number := *value.Number
	switch control {
	case "level":
		if value.Unit != "db" {
			return fmt.Errorf("kit %s parameter %s requires db, got %s", kit, name, value.Unit)
		}
		if number < -60 || number > 6 {
			return fmt.Errorf("kit %s parameter %s requires -60..+6 dB", kit, name)
		}
		binding.SampleLevelDB = number
	case "pan":
		if value.Unit != "unit" {
			return fmt.Errorf("kit %s parameter %s requires unit, got %s", kit, name, value.Unit)
		}
		if number < -1 || number > 1 {
			return fmt.Errorf("kit %s parameter %s requires -1..1", kit, name)
		}
		binding.SamplePan = number
	default:
		return fmt.Errorf("CICADA-UNSUPPORTED: kit %s parameter %s: a sampler lane supports only level and pan", kit, name)
	}
	return nil
}
