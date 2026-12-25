package project

import (
	"errors"
	"fmt"
	"reflect"
	"strings"

	"m31labs.dev/cicada/instrument"
	"m31labs.dev/cicada/kernel/dsp/granular"
	"m31labs.dev/cicada/kernel/dsp/wavetable"
	"m31labs.dev/cicada/kernel/graph"
	"m31labs.dev/cicada/kernel/limits"
	"m31labs.dev/cicada/kernel/voice/modal"
	"m31labs.dev/cicada/kernel/voice/piano"
	"m31labs.dev/cicada/notation"
)

// Check compiles every declared instrument and every track/pattern pair used
// by a scene. It catches failures that syntax and reference checks cannot see.
func Check(score *notation.Score) (map[string]*instrument.Program, []notation.Diagnostic) {
	programs := make(map[string]*instrument.Program)
	if score == nil {
		return programs, nil
	}
	score, diagnostics := notation.ResolvePresets(score)
	modulators := make(map[string]bool, len(score.Modulators))
	for _, source := range score.Modulators {
		modulators[source.Name] = true
	}
	for _, definition := range score.Instruments {
		program, ds := instrument.Compile(definition)
		diagnostics = append(diagnostics, ds...)
		if program != nil {
			for _, node := range program.Nodes {
				if node.Op == "mod" && !modulators[node.Name] {
					diagnostics = append(diagnostics, notation.Diagnostic{Code: "CICADA-REFERENCE", Severity: "error", Message: "unknown modulator " + node.Name, Position: node.Position})
				}
			}
			programs[definition.Name] = program
		}
	}
	for _, source := range score.Kits {
		kit := Kit{ID: source.Name, Lanes: map[string]string{}}
		for _, binding := range source.Bindings {
			kit.Lanes[binding.Lane] = binding.Target
		}
		if _, err := CompileKitWithSamplers(kit, programs, scoreSamplerSet(score), 48_000); err != nil {
			diagnostics = append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: source.Position})
		}
	}
	tracks := make(map[string]notation.Track, len(score.Tracks))
	kits := make(map[string]Kit, len(score.Kits))
	for _, definition := range score.Kits {
		kit := Kit{ID: definition.Name, Lanes: map[string]string{}}
		for _, binding := range definition.Bindings {
			kit.Lanes[binding.Lane] = binding.Target
		}
		kits[kit.ID] = kit
	}
	rangeDiagnostics, flagged := checkParamRanges(score)
	diagnostics = append(diagnostics, rangeDiagnostics...)
	for _, authored := range score.Tracks {
		track := withoutFlagged(authored, flagged)
		tracks[authored.Name] = track // pattern compiles must not repeat a reported setting
		if _, err := CompileMixerParams(TrackMixerSource(score, track)); err != nil {
			position := parameterErrorPosition(track, func(single notation.Track) error {
				_, err := CompileMixerParams(single)
				return err
			})
			diagnostics = append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: position})
		}
		if track.Kind == "guitar" {
			if _, err := CompileGuitarParams(track); err != nil {
				position := track.Position
				for _, param := range track.Params {
					single := notation.Track{Params: []notation.Param{{Name: "experimental", Value: "on"}, param}}
					if _, singleErr := CompileGuitarParams(single); singleErr != nil {
						position = param.ValuePosition
						break
					}
				}
				diagnostics = append(diagnostics, notation.Diagnostic{Code: projectDiagnosticCode(err), Severity: "error", Message: err.Error(), Position: position})
			}
		}
		if _, ok := modal.ParseTrackKind(track.Kind); ok {
			for _, param := range track.Params {
				if param.Name == "octave" {
					if _, err := parseOctaveLiteral(param.Value); err != nil {
						diagnostics = append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: param.ValuePosition})
					}
				}
			}
		}
		if track.Kind == "wavetable" {
			if _, err := CompileWavetableParams(track); err != nil {
				position := parameterErrorPosition(track, func(single notation.Track) error {
					_, err := CompileWavetableParams(single)
					return err
				})
				diagnostics = append(diagnostics, notation.Diagnostic{
					Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: position,
				})
			}
		}
		if track.Kind == "granular" {
			if _, err := CompileGranularParams(track); err != nil {
				position := parameterErrorPosition(track, func(single notation.Track) error {
					_, err := CompileGranularParams(single)
					return err
				})
				diagnostics = append(diagnostics, notation.Diagnostic{
					Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: position,
				})
			}
			if _, err := CompileGranularStudio(track); err != nil {
				position := parameterErrorPosition(track, func(single notation.Track) error {
					_, err := CompileGranularStudio(single)
					return err
				})
				diagnostics = append(diagnostics, notation.Diagnostic{
					Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: position,
				})
			}
		}
		if track.Kind == "acid" {
			if _, err := CompileAcidParams(track); err != nil {
				position := parameterErrorPosition(track, func(single notation.Track) error {
					_, err := CompileAcidParams(single)
					return err
				})
				diagnostics = append(diagnostics, notation.Diagnostic{
					Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: position,
				})
			}
		}
		if track.Kind == "drums" {
			if _, err := CompileDrumParams(track); err != nil {
				position := parameterErrorPosition(track, func(single notation.Track) error {
					_, err := CompileDrumParams(single)
					return err
				})
				diagnostics = append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: position})
			}
			if _, err := CompileDrumStudio(track); err != nil {
				position := parameterErrorPosition(track, func(single notation.Track) error {
					_, err := CompileDrumStudio(single)
					return err
				})
				diagnostics = append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: position})
			}
		}
		if (track.Kind == "bowed" || track.Kind == "brass") && !sourceHasDeclared(score, track.Kind) {
			if _, err := CompileEnsembleConfig(track); err != nil {
				position := parameterErrorPosition(track, func(single notation.Track) error {
					_, err := CompileEnsembleConfig(single)
					return err
				})
				diagnostics = append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: position})
			}
		}
		if (track.Kind == "bass" || track.Kind == "pluck") && !sourceHasDeclared(score, track.Kind) {
			if _, err := CompilePluckedParams(track); err != nil {
				position := parameterErrorPosition(track, func(single notation.Track) error {
					_, err := CompilePluckedParams(single)
					return err
				})
				diagnostics = append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: position})
			}
		}
		if track.Kind == "choir" && !sourceHasDeclared(score, track.Kind) {
			if _, err := CompileChoirParams(track); err != nil {
				position := parameterErrorPosition(track, func(single notation.Track) error {
					_, err := CompileChoirParams(single)
					return err
				})
				diagnostics = append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: position})
			}
		}
		if track.Kind == "wind" && !sourceHasDeclared(score, track.Kind) {
			if _, err := CompileWindParams(track); err != nil {
				position := parameterErrorPosition(track, func(single notation.Track) error {
					_, err := CompileWindParams(single)
					return err
				})
				diagnostics = append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: position})
			}
		}
		if track.Kind == "orch" && !sourceHasDeclared(score, track.Kind) {
			if _, err := CompileOrchParams(track); err != nil {
				position := parameterErrorPosition(track, func(single notation.Track) error {
					_, err := CompileOrchParams(single)
					return err
				})
				diagnostics = append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: position})
			}
		}
		if track.Kind == "handperc" && !sourceHasDeclared(score, track.Kind) {
			if _, err := CompileHandPercParams(track); err != nil {
				position := parameterErrorPosition(track, func(single notation.Track) error {
					_, err := CompileHandPercParams(single)
					return err
				})
				diagnostics = append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: position})
			}
		}
		if track.Kind == "analog" && !sourceHasDeclared(score, track.Kind) {
			if _, err := CompileAnalogParams(track); err != nil {
				position := parameterErrorPosition(track, func(single notation.Track) error {
					_, err := CompileAnalogParams(single)
					return err
				})
				diagnostics = append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: position})
			}
		}
		if track.Kind == "solo" && !sourceHasDeclared(score, track.Kind) {
			if _, err := CompileSoloParams(track); err != nil {
				position := parameterErrorPosition(track, func(single notation.Track) error {
					_, err := CompileSoloParams(single)
					return err
				})
				diagnostics = append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: position})
			}
		}
		if kit, ok := kits[track.Kind]; ok {
			check := func(source notation.Track) error {
				values := make(map[string]Value, len(source.Params))
				for _, param := range source.Params {
					if isMixerSourceParam(param.Name) {
						continue
					}
					value, err := projectValue(param.Value)
					if err != nil {
						return err
					}
					values[param.Name] = value
				}
				_, err := CompileKitTrackWithSamplers(kit, programs, scoreSamplerSet(score), values, 48_000)
				return err
			}
			if err := check(track); err != nil {
				diagnostics = append(diagnostics, notation.Diagnostic{
					Code: "CICADA-PARAM", Severity: "error", Message: err.Error(),
					Position: parameterErrorPosition(track, check),
				})
			}
		}
		program := programs[track.Kind]
		if program == nil {
			continue
		}
		for _, param := range track.Params {
			if notation.IsVibratoSetting(param.Name) && !program.HasParameter(param.Name) {
				continue
			}
			if param.Name == "glide" && !program.HasParameter("glide") {
				continue
			}
			if param.Name == "octave" && !program.HasParameter("octave") {
				if _, err := parseOctaveLiteral(param.Value); err != nil {
					diagnostics = append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: err.Error(), Position: param.ValuePosition})
				}
			}
		}
		overrides := make(map[string]string, len(track.Params))
		for _, param := range track.Params {
			if notation.IsVibratoSetting(param.Name) && !program.HasParameter(param.Name) {
				continue
			}
			if param.Name == "glide" && !program.HasParameter("glide") {
				continue
			}
			if param.Name == "octave" && !program.HasParameter("octave") {
				continue
			}
			if isMixerSourceParam(param.Name) && !(IsStripSetting(param.Name) && program.HasParameter(param.Name)) {
				continue
			}
			overrides[param.Name] = param.Value
		}
		if _, err := instrument.LowerForValidation(program, overrides); err != nil {
			code := "CICADA-UNIT"
			var parameter *graph.ParameterError
			if errors.As(err, &parameter) {
				code = "CICADA-PARAM"
			}
			position := parameterErrorPosition(track, func(single notation.Track) error {
				param := single.Params[0]
				if notation.IsVibratoSetting(param.Name) && !program.HasParameter(param.Name) {
					return nil
				}
				if param.Name == "glide" && !program.HasParameter("glide") {
					return nil
				}
				if param.Name == "octave" && !program.HasParameter("octave") {
					return nil
				}
				if isMixerSourceParam(param.Name) && !(IsStripSetting(param.Name) && program.HasParameter(param.Name)) {
					return nil
				}
				_, err := instrument.LowerForValidation(program, map[string]string{param.Name: param.Value})
				return err
			})
			diagnostics = append(diagnostics, notation.Diagnostic{
				Code: code, Severity: "error", Message: err.Error(), Position: position,
			})
		}
	}
	patterns := make(map[string]notation.Pattern, len(score.Patterns))
	for _, pattern := range score.Patterns {
		patterns[pattern.Name] = pattern
	}
	checked := make(map[[2]string]bool)
	reached := make(map[string]bool, len(score.Patterns))
	compiledByPattern := make(map[string][]CompiledPattern)
	firstTrack := make(map[string]string)
	scenes := append([]notation.Scene(nil), score.Scenes...)
	if score.Arrange != nil {
		for _, p := range score.Arrange.Placements {
			scenes = append(scenes, notation.Scene{Bindings: []notation.Binding{{Track: p.Track, Pattern: p.Content, Position: p.Position}}})
		}
	}
	for _, scene := range scenes {
		for _, binding := range scene.Bindings {
			if binding.Pattern == "off" || binding.Pattern == "keep" || binding.Pattern == "stop" && !scoreHasPattern(score, "stop") {
				continue
			}
			pair := [2]string{binding.Track, binding.Pattern}
			if checked[pair] {
				continue
			}
			checked[pair] = true
			track, trackOK := tracks[binding.Track]
			pattern, patternOK := patterns[binding.Pattern]
			if !trackOK || !patternOK {
				continue // reference validation reports these errors
			}
			reached[pattern.Name] = true
			compiled, err := CompilePattern(score, pattern, track)
			if err != nil {
				diagnostics = append(diagnostics, patternCompileDiagnostic(err, binding.Position))
				continue
			}
			diagnostics = append(diagnostics, checkDelayNotes(programs[track.Kind], track, compiled, binding.Position)...)
			if previous, exists := compiledByPattern[pattern.Name]; exists {
				if !reflect.DeepEqual(previous, compiled) {
					diagnostics = append(diagnostics, notation.Diagnostic{
						Code: "CICADA-USE", Severity: "error",
						Message:  "pattern " + pattern.Name + " resolves to different notes on tracks " + firstTrack[pattern.Name] + " and " + track.Name,
						Position: binding.Position,
					})
				}
			} else {
				compiledByPattern[pattern.Name] = compiled
				firstTrack[pattern.Name] = track.Name
			}
		}
	}
	for _, pattern := range score.Patterns {
		if reached[pattern.Name] {
			continue
		}
		if _, err := CompilePattern(score, pattern, representativeTrack(score, pattern)); err != nil {
			diagnostics = append(diagnostics, patternCompileDiagnostic(err, pattern.Position))
		}
	}
	diagnostics = append(diagnostics, checkSourceVoiceBudget(score, tracks)...)
	return programs, diagnostics
}

func checkDelayNotes(program *instrument.Program, track notation.Track, patterns []CompiledPattern, position notation.Position) []notation.Diagnostic {
	if program == nil || program.DelaySamples == 0 {
		return nil
	}
	overrides := map[string]string{}
	for _, param := range track.Params {
		if isMixerSourceParam(param.Name) && !(IsStripSetting(param.Name) && program.HasParameter(param.Name)) || (param.Name == "octave" || param.Name == "glide" || notation.IsVibratoSetting(param.Name)) && !program.HasParameter(param.Name) {
			continue
		}
		overrides[param.Name] = param.Value
	}
	lowered, err := instrument.LowerForValidation(program, overrides)
	if err != nil {
		return nil
	} // the track parameter check already reports it
	values := make(map[string]Value)
	for _, param := range track.Params {
		if notation.IsVibratoSetting(param.Name) && !program.HasParameter(param.Name) {
			value, err := projectValue(param.Value)
			if err == nil {
				values[param.Name] = value
			}
		}
	}
	lowered.Vibrato, err = trackVibratoSettings(program.Vibrato, values, program)
	if err != nil {
		return nil
	}
	for _, pattern := range patterns {
		if err := ValidateGraphDelayPattern(lowered, 48_000, pattern.Pattern); err != nil {
			return []notation.Diagnostic{{Code: "CICADA-PARAM", Severity: "error", Position: position, Message: err.Error()}}
		}
	}
	return nil
}

// The typed project has the same ceiling. Check it here as well so source
// validation can point to the song entry that activates too many voices.
func checkSourceVoiceBudget(score *notation.Score, tracks map[string]notation.Track) []notation.Diagnostic {
	scenes := make(map[string]notation.Scene, len(score.Scenes))
	for _, scene := range score.Scenes {
		scenes[scene.Name] = scene
	}
	kitVoices := make(map[string]int, len(score.Kits))
	for _, kit := range score.Kits {
		kitVoices[kit.Name] = len(kit.Bindings)
	}
	for _, inst := range score.Instruments {
		if inst.Mode == "poly" {
			kitVoices[inst.Name] = graph.PolyVoices
			for _, scene := range score.Scenes {
				for _, binding := range scene.Bindings {
					if tracks[binding.Track].Kind != inst.Name {
						continue
					}
					for _, pattern := range score.Patterns {
						if pattern.Name == binding.Pattern {
							for _, step := range pattern.Steps {
								if len(step.ChordPitches) > 1 {
									kitVoices[inst.Name] = graph.MaxPolyphony
								}
							}
						}
					}
				}
			}
		}
	}
	drumVoices := make(map[string]int, len(tracks))
	for id, track := range tracks {
		if track.Kind == "drums" {
			drumVoices[id] = drumVoiceCount(BuiltinDrumLanes(score, track))
		}
	}
	active := make(map[string]string, len(tracks))
	for _, entry := range score.Song {
		scene, ok := scenes[entry.Scene]
		if !ok {
			continue // reference validation reports this error
		}
		for _, binding := range scene.Bindings {
			switch binding.Pattern {
			case "off":
				delete(active, binding.Track)
			case "stop":
				if scoreHasPattern(score, "stop") {
					active[binding.Track] = binding.Pattern
				} else {
					delete(active, binding.Track)
				}
			case "keep":
			default:
				active[binding.Track] = binding.Pattern
			}
		}
		voices := 0
		for trackID := range active {
			kind := tracks[trackID].Kind
			if _, ok := modal.ParseTrackKind(kind); ok {
				voices += modal.MaxVoices
			} else if kind == "piano" && notation.BuiltinVoice(score.Version, kind) && !sourceHasDeclared(score, kind) {
				pv := piano.MaxVoices
				if _, params, err := CompilePianoParams(tracks[trackID]); err == nil && params != nil && params.Voices > pv {
					pv = params.Voices
				}
				voices += pv
			} else if (kind == "bowed" || kind == "brass") && notation.BuiltinVoice(score.Version, kind) && !sourceHasDeclared(score, kind) {
				if cfg, err := CompileEnsembleConfig(tracks[trackID]); err == nil && cfg != nil && cfg.Desks > 0 {
					voices += int(cfg.Desks)
				} else {
					voices += 4
				}
			} else if (kind == "bass" || kind == "pluck") && notation.BuiltinVoice(score.Version, kind) && !sourceHasDeclared(score, kind) {
				voices += pluckedVoiceCount(kind)
			} else if kind == "choir" && notation.BuiltinVoice(score.Version, kind) && !sourceHasDeclared(score, kind) {
				if cfg, err := CompileChoirParams(tracks[trackID]); err == nil && cfg.Desks > 0 {
					voices += cfg.Desks
				} else {
					voices += 4
				}
			} else if kind == "wind" && notation.BuiltinVoice(score.Version, kind) && !sourceHasDeclared(score, kind) {
				voices += windVoiceCount()
			} else if kind == "orch" && notation.BuiltinVoice(score.Version, kind) && !sourceHasDeclared(score, kind) {
				voices += orchVoiceCount()
			} else if kind == "handperc" && notation.BuiltinVoice(score.Version, kind) && !sourceHasDeclared(score, kind) {
				voices += handPercVoiceCount()
			} else if kind == "analog" && notation.BuiltinVoice(score.Version, kind) && !sourceHasDeclared(score, kind) {
				voices += analogVoiceCount()
			} else if kind == "solo" && notation.BuiltinVoice(score.Version, kind) && !sourceHasDeclared(score, kind) {
				voices += soloVoiceCount()
			} else if kind == "wavetable" {
				voices += wavetable.MaxVoices
			} else if kind == "granular" {
				voices += granular.MaxVoices
			} else if kind == "drums" {
				voices += drumVoices[trackID]
			} else if count, ok := kitVoices[kind]; ok {
				voices += count
			} else if sourceTrackIsPoly(score, kind) {
				voices += 4
			} else {
				voices++
			}
		}
		if voices > limits.MaxVoices {
			return []notation.Diagnostic{{
				Code: "CICADA-LIMIT", Severity: "error", Position: entry.Position,
				Message: fmt.Sprintf("scene %s exceeds %d simultaneous voices", scene.Name, limits.MaxVoices),
			}}
		}
	}
	return nil
}

// Parameter compilers report the first invalid value but do not carry source
// spans. Retry only after a failure to locate the authored value. A failure
// caused by the combination of otherwise valid values stays on the track.
func parameterErrorPosition(track notation.Track, check func(notation.Track) error) notation.Position {
	for _, param := range track.Params {
		single := track
		single.Params = []notation.Param{param}
		if check(single) != nil {
			return param.ValuePosition
		}
	}
	return track.Position
}

func patternCompileDiagnostic(err error, position notation.Position) notation.Diagnostic {
	var stepError *patternCompileError
	if errors.As(err, &stepError) {
		position = stepError.position
	}
	code := "CICADA-PARAM"
	if strings.HasPrefix(err.Error(), "CICADA-UNSUPPORTED:") {
		code = "CICADA-UNSUPPORTED"
	} else if strings.Contains(err.Error(), "seed") {
		code = "CICADA-SEED"
	} else if strings.Contains(err.Error(), "has no degree") {
		code = "CICADA-SCALE-DEGREE"
	}
	return notation.Diagnostic{Code: code, Severity: "error", Message: err.Error(), Position: position}
}

func sourceTrackIsPoly(score *notation.Score, kind string) bool {
	for _, inst := range score.Instruments {
		if inst.Name == kind {
			return inst.Mode == "poly"
		}
	}
	return false
}

func sourceHasDeclared(score *notation.Score, kind string) bool {
	for _, inst := range score.Instruments {
		if inst.Name == kind {
			return true
		}
	}
	for _, kit := range score.Kits {
		if kit.Name == kind {
			return true
		}
	}
	for _, sampler := range score.Samplers {
		if sampler.Name == kind {
			return true
		}
	}
	return false
}

// scoreSamplerSet lists the sampler names a score declares and whether each is
// a sample pack.
func scoreSamplerSet(score *notation.Score) map[string]bool {
	set := make(map[string]bool, len(score.Samplers))
	for _, sampler := range score.Samplers {
		set[sampler.Name] = sampler.Pack != ""
	}
	return set
}
