package project

import (
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"m31labs.dev/cicada/instrument"
	"m31labs.dev/cicada/internal/applycount"
	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel/dsp/granular"
	"m31labs.dev/cicada/kernel/dsp/wavetable"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/graph"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/modal"
	"m31labs.dev/cicada/notation"
)

// MaxRenderTailSeconds is the longest render tail, in seconds, an export
// block or the render commands take (render.MaxTailSeconds).
const MaxRenderTailSeconds = 60

var acceptedScales = map[string]bool{
	"minor": true, "major": true, "dorian": true, "phrygian": true,
	"harmonic": true, "pent": true, "mixo": true, "blues": true,
	"lydian": true, "locrian": true, "melodic": true, "majpent": true,
}

func validateOctaveValue(value Value) error {
	if value.Unit != "unit" || value.Number == nil || !finite(*value.Number) || *value.Number < 0 || *value.Number > 6 || math.Trunc(*value.Number) != *value.Number {
		return fmt.Errorf("octave must be a unitless integer 0 to 6")
	}
	return nil
}

func validateGlideValue(value Value) error {
	if value.Unit != "ms" || value.Number == nil || !finite(*value.Number) || *value.Number < 0 || *value.Number > 10000 {
		return fmt.Errorf("glide must be a duration from 0 to 10000ms")
	}
	return nil
}

// ValidateProject checks the semantic interchange records after source lowering
// or JSON decoding. It does not yet load audio into the runtime engine.
func ValidateProject(p *Project) error {
	return validateProject(p, nil)
}

// validateProject is ValidateProject; cache, when not nil, compiles each
// instrument once per declared value.
func validateProject(p *Project, cache *instrumentCache) error {
	if applycount.Enabled {
		applycount.ProjectValidation()
	}
	if p == nil || !((p.Format == FormatID && p.Version == 1) || (p.Format == FormatID2 && p.Version == 2) || (p.Format == FormatID3 && p.Version == 3)) {
		return fmt.Errorf("unsupported project format or version")
	}
	if p.Meter != nil {
		if p.Format != FormatID3 {
			return fmt.Errorf("CICADA-VERSION: a meter requires cicada.project/3")
		}
		if err := validMeter(p.Meter); err != nil {
			return err
		}
	}
	if err := validateArrangementProject(p); err != nil {
		return err
	}
	if err := validateAudioProject(p); err != nil {
		return err
	}
	if p.Live != nil {
		if p.Edition != 2 || !p.formatAtLeast2() {
			return fmt.Errorf("CICADA-VERSION: live controls require edition 2 and cicada.project/2")
		}
		if p.Live.Macros == nil || p.Live.Layers == nil {
			return fmt.Errorf("CICADA-LIVE-BLOCK: live arrays must be explicit")
		}
		for _, layers := range p.Live.Layers {
			if layers.Rules == nil {
				return fmt.Errorf("CICADA-LIVE-BLOCK: layer rules must be explicit")
			}
		}
		tracks := make([]notation.Track, len(p.Tracks))
		for i, track := range p.Tracks {
			tracks[i].Name = track.ID
		}
		if ds := notation.ValidateLive(liveToScore(p.Live), tracks); len(ds) > 0 {
			return fmt.Errorf("%s: %s", ds[0].Code, ds[0].Message)
		}
		if err := validateMappedMacrosProject(p); err != nil {
			return err
		}
		if err := validateDirectorProject(p, tracks); err != nil {
			return err
		}
		for _, macro := range p.Live.Macros {
			if !validID(macro.Name) {
				return fmt.Errorf("CICADA-LIVE-MACRO: invalid macro name %s", macro.Name)
			}
		}
	}
	if p.Format == FormatID && projectHasSceneSettings(p) {
		return fmt.Errorf("scene settings require cicada.project/2")
	}
	if err := validateAutomation(p); err != nil {
		return err
	}
	if err := validateModulators(p); err != nil {
		return err
	}
	if err := validateMidiProject(p); err != nil {
		return err
	}
	if p.Edition != 1 && p.Edition != 2 {
		return fmt.Errorf("CICADA-VERSION: only cicada 1 and 2 are supported")
	}
	if p.Format == FormatID && (len(p.Buses) > 0 || p.Master != nil || len(p.Exports) > 0) {
		return fmt.Errorf("cicada.project/2 is required for buses, master, and exports")
	}
	if !utf8.ValidString(p.Title) || utf8.RuneCountInString(p.Title) > 120 {
		return fmt.Errorf("title must contain at most 120 UTF-8 characters")
	}
	if p.TempoMilli < 20_000 || p.TempoMilli > 300_000 || p.Key.Root > 11 || !acceptedScales[p.Key.Scale] {
		return fmt.Errorf("invalid tempo or key")
	}
	if p.Instruments == nil || p.Kits == nil || p.Tracks == nil || p.Patterns == nil || p.Scenes == nil || p.Song == nil || p.Effects == nil {
		return fmt.Errorf("project arrays must be explicit")
	}
	effects := map[string]Effect{}
	kindCounts := map[string]int{}
	for _, effect := range p.Effects {
		kind := semanticEffectKind(effect)
		if kind != "drive" && kind != "delay" && kind != "reverb" && kind != "comp" && kind != "eq" && kind != "transient" && kind != "width" && kind != "limiter" && kind != "convolution" && kind != "deesser" && kind != "ampcab" && kind != "chorus" && kind != "tape" && kind != "multiband" && kind != "phaser" && kind != "gate" && kind != "bitcrush" && kind != "clipper" {
			return fmt.Errorf("CICADA-UNSUPPORTED: effect kind %s is not implemented", kind)
		}
		if effect.ID == "music" || effect.ID == "sfx" || !validID(effect.ID) {
			return fmt.Errorf("effect %s conflicts with a built-in bus or has an invalid ID", effect.ID)
		}
		if _, exists := effects[effect.ID]; exists || effect.Params == nil {
			return fmt.Errorf("duplicate or incomplete effect %s", effect.ID)
		}
		effects[effect.ID] = effect
		inserted := isInlineInsert(p, effect.ID)
		if !MasterHasInsert(p, effect.ID) && !(inserted && (kind == "delay" || kind == "tape" || kind == "reverb")) {
			kindCounts[kind]++
		}
		if inserted && (kind == "delay" || kind == "tape" || kind == "reverb") && !p.formatAtLeast2() {
			return fmt.Errorf("CICADA-VERSION: inline %s insert needs edition 2", kind)
		}
		if kind == "limiter" {
			if !MasterHasInsert(p, effect.ID) {
				return fmt.Errorf("CICADA-UNSUPPORTED: effect %s must be inserted on master", effect.ID)
			}
		}
		if kind == "convolution" {
			if !MasterHasInsert(p, effect.ID) && !trackHasInsert(p, effect.ID) && !groupBusHasInsert(p, effect.ID) {
				return fmt.Errorf("CICADA-UNSUPPORTED: effect %s must be inserted on a track, bus, or master", effect.ID)
			}
			if trackHasInsert(p, effect.ID) || groupBusHasInsert(p, effect.ID) || musicHasInsert(p, effect.ID) {
				if err := validateConvolutionInsert(p, effect); err != nil {
					return fmt.Errorf("effect %s: %w", effect.ID, err)
				}
			}
		}
		if kind == "transient" || kind == "width" || kind == "multiband" {
			if !MasterHasInsert(p, effect.ID) && !trackHasInsert(p, effect.ID) && !groupBusHasInsert(p, effect.ID) {
				return fmt.Errorf("CICADA-UNSUPPORTED: effect %s must be inserted on a track, bus, or master", effect.ID)
			}
		}
		if kind == "phaser" {
			if MasterHasInsert(p, effect.ID) {
				return fmt.Errorf("CICADA-UNSUPPORTED: %s as a master insert is not implemented", kind)
			}
			if !trackHasInsert(p, effect.ID) && !groupBusHasInsert(p, effect.ID) {
				return fmt.Errorf("CICADA-UNSUPPORTED: effect %s must be inserted on a track or bus", effect.ID)
			}
		}
		if kind == "gate" {
			if MasterHasInsert(p, effect.ID) || musicHasInsert(p, effect.ID) {
				return fmt.Errorf("CICADA-UNSUPPORTED: a gate is supported only as a track or group bus insert")
			}
			if !trackHasInsert(p, effect.ID) && !groupBusHasInsert(p, effect.ID) {
				return fmt.Errorf("CICADA-UNSUPPORTED: effect %s must be inserted on a track or bus", effect.ID)
			}
			if _, _, err := GateParamsFromValues(effect.Params); err != nil {
				return fmt.Errorf("effect %s: %w", effect.ID, err)
			}
		}
		if kind == "bitcrush" {
			if MasterHasInsert(p, effect.ID) || musicHasInsert(p, effect.ID) {
				return fmt.Errorf("CICADA-UNSUPPORTED: a bitcrush is supported only as a track or group bus insert")
			}
			if !trackHasInsert(p, effect.ID) && !groupBusHasInsert(p, effect.ID) {
				return fmt.Errorf("CICADA-UNSUPPORTED: effect %s must be inserted on a track or bus", effect.ID)
			}
			if _, err := BitcrushParamsFromValues(effect.Params); err != nil {
				return fmt.Errorf("effect %s: %w", effect.ID, err)
			}
		}
		if kind == "clipper" {
			if musicHasInsert(p, effect.ID) {
				return fmt.Errorf("CICADA-UNSUPPORTED: bus music insert must be a compressor")
			}
			if !MasterHasInsert(p, effect.ID) && !trackHasInsert(p, effect.ID) && !groupBusHasInsert(p, effect.ID) {
				return fmt.Errorf("CICADA-UNSUPPORTED: effect %s must be inserted on a track, bus, or master", effect.ID)
			}
			if _, err := ClipperParamsFromValues(effect.Params); err != nil {
				return fmt.Errorf("effect %s: %w", effect.ID, err)
			}
		}
		if kind == "drive" {
			if _, err := DriveParamsFromValues(effect.Params); err != nil {
				return fmt.Errorf("effect %s: %w", effect.ID, err)
			}
		} else if kind == "delay" {
			params, err := DelayParamsFromValues(effect.Params)
			if err != nil {
				return fmt.Errorf("effect %s: %w", effect.ID, err)
			}
			if err := params.ValidateTempo(int64(SlowestTempoMilli(p))); err != nil {
				return fmt.Errorf("effect %s: %w", effect.ID, err)
			}
		} else if kind == "tape" {
			if MasterHasInsert(p, effect.ID) {
				return fmt.Errorf("CICADA-UNSUPPORTED: tape is supported only as the delay return")
			}
			params, err := TapeParamsFromValues(effect.Params)
			if err != nil {
				return fmt.Errorf("effect %s: %w", effect.ID, err)
			}
			if err := params.ValidateTempo(int64(SlowestTempoMilli(p))); err != nil {
				return fmt.Errorf("effect %s: %w", effect.ID, err)
			}
		} else if kind == "reverb" {
			if _, err := ReverbParamsFromValues(effect.Params); err != nil {
				return fmt.Errorf("effect %s: %w", effect.ID, err)
			}
		} else if kind == "ampcab" {
			if _, err := AmpCabParamsFromValues(effect.Params); err != nil {
				return fmt.Errorf("effect %s: %w", effect.ID, err)
			}
		} else if kind == "deesser" {
			if _, err := DeesserParamsFromValues(effect.Params); err != nil {
				return fmt.Errorf("effect %s: %w", effect.ID, err)
			}
		} else if kind == "chorus" {
			if MasterHasInsert(p, effect.ID) {
				return fmt.Errorf("CICADA-UNSUPPORTED: chorus is supported only as a track or bus insert")
			}
			if _, err := ChorusParamsFromValues(effect.Params); err != nil {
				return fmt.Errorf("effect %s: %w", effect.ID, err)
			}
		} else if kind == "eq" {
			if err := EQDynOptionsError(p, effect); err != nil {
				return err
			}
			if !MasterHasInsert(p, effect.ID) {
				if _, err := compileTrackEffect(effect, 48000); err != nil {
					return fmt.Errorf("effect %s: %w", effect.ID, err)
				}
			}
		} else if kind == "comp" {
			if _, _, err := CompSpecFromValues(effect.Params); err != nil {
				return fmt.Errorf("effect %s: %w", effect.ID, err)
			}
			if err := CompMusicLimitError(p, effect); err != nil {
				return err
			}
			if err := CompKeyPlacementError(p, effect); err != nil {
				return err
			}
		} else if kind == "multiband" {
			if _, err := MultibandParamsFromValues(effect.Params); err != nil {
				return fmt.Errorf("effect %s: %w", effect.ID, err)
			}
		} else if kind == "phaser" {
			if _, err := PhaserParamsFromValues(effect.Params); err != nil {
				return fmt.Errorf("effect %s: %w", effect.ID, err)
			}
		}
	}
	if err := validateConvolutionInsertLimit(p); err != nil {
		return err
	}
	if kindCounts["delay"]+kindCounts["tape"] > 1 {
		return fmt.Errorf("CICADA-UNSUPPORTED: multiple delay instances are not implemented (a tape echo is the delay return)")
	}
	// The first reverb is return slot B; later ones take slots C to H. The
	// legacy project format addresses returns by kind and keeps one.
	if kindCounts["reverb"] > 1 && p.Format != FormatID2 {
		return fmt.Errorf("CICADA-VERSION: a second reverb return needs edition 2")
	}
	if kindCounts["reverb"] > engine.MaxReturns-1 {
		return fmt.Errorf("CICADA-LIMIT: a score has at most %d reverb returns (slot B and slots C to H)", engine.MaxReturns-1)
	}
	// A return named like a built-in send path segment must be the return that
	// path addresses; this sees preset-resolved kinds that notation does not.
	first := firstReverbName(p)
	for _, effect := range p.Effects {
		kind := semanticEffectKind(effect)
		if (kind != "delay" && kind != "tape" && kind != "reverb") || MasterHasInsert(p, effect.ID) || isInlineInsert(p, effect.ID) {
			continue
		}
		if message := paramdefs.ReturnNameCollision(effect.ID, kind, effect.ID == first); message != "" {
			return fmt.Errorf("CICADA-DUPLICATE: %s", message)
		}
	}
	if len(p.Tracks) < 1 || len(p.Tracks) > engine.MaxTracks || len(p.Patterns) == 0 && len(p.Clips) == 0 || len(p.Song) == 0 && p.Arrange == nil {
		return fmt.Errorf("project needs 1 to %d tracks, patterns, and a song", engine.MaxTracks)
	}
	instruments := map[string]*instrument.Program{}
	trackGraphs := map[string]graph.Program{}
	seenInstruments := map[string]bool{}
	for _, inst := range p.Instruments {
		if inst.ID == "guitar" || inst.ID == "wavetable" || inst.ID == "granular" || p.Edition == 2 && inst.ID == "audio" {
			return fmt.Errorf("instrument name is reserved: %s", inst.ID)
		}
		if _, ok := modal.ParseTrackKind(inst.ID); ok {
			return fmt.Errorf("instrument name is reserved: %s", inst.ID)
		}
		if inst.Octave == nil || *inst.Octave < 0 || *inst.Octave > 6 {
			return fmt.Errorf("instrument %s octave must be 0 to 6", inst.ID)
		}
		if inst.GlideMS != nil && (!finite(*inst.GlideMS) || *inst.GlideMS < 0 || *inst.GlideMS > 10000) {
			return fmt.Errorf("instrument %s glide must be 0 to 10000ms", inst.ID)
		}
		for _, setting := range []struct {
			name  string
			value *float64
			max   float64
		}{{"vibrato", inst.VibratoDepthCents, 9600}, {"vibrato_rate", inst.VibratoRateHz, 100}, {"vibrato_delay", inst.VibratoDelayMS, 10000}} {
			if setting.value != nil && (!finite(*setting.value) || *setting.value < 0 || *setting.value > setting.max) {
				return fmt.Errorf("instrument %s %s is out of range", inst.ID, setting.name)
			}
		}
		if err := uniqueID(inst.ID, seenInstruments); err != nil {
			return fmt.Errorf("instrument: %w", err)
		}
		if (inst.Mode != "mono" && inst.Mode != "poly") || inst.Params == nil || inst.Lets == nil {
			return fmt.Errorf("instrument %s uses an unsupported voice mode or incomplete fields", inst.ID)
		}
		params := map[string]bool{}
		for _, param := range inst.Params {
			if err := uniqueID(param.ID, params); err != nil {
				return fmt.Errorf("instrument %s parameter: %w", inst.ID, err)
			}
			if !validNumericUnit(param.Unit) || !finite(param.Default) {
				return fmt.Errorf("instrument %s parameter %s has invalid unit or value", inst.ID, param.ID)
			}
		}
		bindings := map[string]bool{}
		for _, binding := range inst.Lets {
			if err := uniqueID(binding.ID, bindings); err != nil {
				return fmt.Errorf("instrument %s binding: %w", inst.ID, err)
			}
			if _, err := validateExpr(binding.Value, 0); err != nil {
				return fmt.Errorf("instrument %s binding %s: %w", inst.ID, binding.ID, err)
			}
		}
		if _, err := validateExpr(inst.Out, 0); err != nil {
			return fmt.Errorf("instrument %s output: %w", inst.ID, err)
		}
		if _, _, _, err := bandInstrumentSpec(inst, nil); err != nil {
			return fmt.Errorf("instrument %s: %w", inst.ID, err)
		}
		if _, _, _, err := acousticInstrumentSpec(inst, nil); err != nil {
			return fmt.Errorf("instrument %s: %w", inst.ID, err)
		}
		program, err := cache.compile(inst)
		if err != nil {
			return fmt.Errorf("instrument %s: %w", inst.ID, err)
		}
		modulators := make(map[string]int, len(p.Modulators))
		for i, source := range p.Modulators {
			modulators[source.ID] = i
		}
		if _, err := instrument.LowerWithModulators(program, nil, modulators); err != nil {
			return fmt.Errorf("instrument %s: %w", inst.ID, err)
		}
		instruments[inst.ID] = program
	}
	kits := map[string]Kit{}
	for _, kit := range p.Kits {
		if !validID(kit.ID) || kit.ID == "acid" || kit.ID == "drums" || kit.ID == "guitar" || kit.ID == "wavetable" || kit.ID == "granular" || p.Edition == 2 && kit.ID == "audio" || instruments[kit.ID] != nil {
			return fmt.Errorf("kit %s has an invalid or reserved ID", kit.ID)
		}
		if _, exists := kits[kit.ID]; exists {
			return fmt.Errorf("duplicate kit %s", kit.ID)
		}
		if _, err := CompileKitWithSamplers(kit, instruments, p.SamplerPackSet(), 48_000); err != nil {
			return err
		}
		kits[kit.ID] = kit
	}
	samplers := map[string]Sampler{}
	for _, sampler := range p.Samplers {
		samplers[sampler.Name] = sampler
	}
	clips := map[string]Clip{}
	for _, clip := range p.Clips {
		clips[clip.Name] = clip
	}
	tracks := map[string]Track{}
	for _, track := range p.Tracks {
		if _, exists := tracks[track.ID]; exists || !validID(track.ID) || track.ID == "music" || track.ID == "sfx" {
			return fmt.Errorf("duplicate or invalid track ID %q", track.ID)
		}
		tracks[track.ID] = track
		_, isKit := kits[track.Kind]
		_, isModal := modal.ParseTrackKind(track.Kind)
		if !isModal && !isModeledKeys(p, track.Kind) && !isBuiltinBowed(p, track.Kind) && !isBuiltinBrass(p, track.Kind) && !isBuiltinBass(p, track.Kind) && !isBuiltinPluck(p, track.Kind) && !isBuiltinChoir(p, track.Kind) && !isBuiltinWind(p, track.Kind) && !isBuiltinOrch(p, track.Kind) && !isBuiltinHandPerc(p, track.Kind) && !isBuiltinAnalog(p, track.Kind) && !isBuiltinSolo(p, track.Kind) && track.Kind != "acid" && track.Kind != "drums" && track.Kind != "piano" && track.Kind != "guitar" && track.Kind != "wavetable" && track.Kind != "granular" && !(p.Edition == 2 && track.Kind == "audio") && samplers[track.Kind].Name == "" && !isKit && instruments[track.Kind] == nil {
			return fmt.Errorf("track %s has unknown instrument %s", track.ID, track.Kind)
		}
		if (p.Edition == 2 && track.Kind == "audio" || samplers[track.Kind].Name != "") && len(track.Params) > 0 {
			return fmt.Errorf("audio and sampler tracks accept mixer settings only")
		}
		if track.Params == nil {
			return fmt.Errorf("track %s params must be explicit", track.ID)
		}
		if track.Kind == "guitar" {
			if p.Edition != 2 {
				return fmt.Errorf("CICADA-VERSION: experimental guitar requires edition 2")
			}
			if _, err := guitarParamsFromValues(track.Params); err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
		}
		if isModal {
			if _, err := ModalSustainFromValues(track.Params); err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
		}
		if track.Kind == "wavetable" {
			if _, err := wavetableParamsFromValues(track.Params); err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
		}
		if track.Kind == "granular" {
			if _, err := granularParamsFromValues(track.Params); err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
			if _, err := GranularStudioFromValues(track.Params); err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
		}
		if track.Kind == "acid" {
			if _, err := acidParamsFromValues(track.Params); err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
			if _, err := trackVibratoSettings(nil, track.Params, nil); err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
		}
		if track.Kind == "drums" {
			if _, err := drumParamsFromValues(track.Params); err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
			if _, err := drumStudioFromValues(track.Params); err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
		}
		if isBuiltinBowed(p, track.Kind) {
			if _, err := BowedConfigFromValues(track.Params); err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
		}
		if isBuiltinBrass(p, track.Kind) {
			if _, err := BrassConfigFromValues(track.Params); err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
		}
		if isBuiltinBass(p, track.Kind) {
			if _, err := BassParamsFromValues(track.Params); err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
		}
		if isBuiltinPluck(p, track.Kind) {
			if _, err := PluckParamsFromValues(track.Params); err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
		}
		if isBuiltinChoir(p, track.Kind) {
			if _, err := ChoirParamsFromValues(track.Params); err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
		}
		if isBuiltinWind(p, track.Kind) {
			if _, err := WindParamsFromValues(track.Params); err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
		}
		if isBuiltinOrch(p, track.Kind) {
			if _, err := OrchParamsFromValues(track.Params); err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
		}
		if isBuiltinHandPerc(p, track.Kind) {
			if _, err := HandPercParamsFromValues(track.Params); err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
		}
		if isBuiltinAnalog(p, track.Kind) {
			if _, err := AnalogParamsFromValues(track.Params); err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
		}
		if isBuiltinSolo(p, track.Kind) {
			if _, err := SoloParamsFromValues(track.Params); err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
		}
		if isModeledKeys(p, track.Kind) {
			if _, err := KeysSpecFromValues(track.Kind, track.Params); err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
		}
		if isModeledPiano(p, track.Kind) {
			if _, err := PianoSustainFromValues(track.Params); err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
		}
		if isKit {
			if _, err := CompileKitTrackWithSamplers(kits[track.Kind], instruments, p.SamplerPackSet(), track.Params, 48_000); err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
		}
		for name, value := range track.Params {
			if name == "level" || name == "pan" {
				return fmt.Errorf("track %s must store %s in mixer", track.ID, name)
			}
			if !validID(name) || !validValue(value) {
				return fmt.Errorf("track %s has invalid parameter %s", track.ID, name)
			}
		}
		if instDecl, ok := projectInstrument(p, track.Kind); ok {
			if _, _, _, err := bandInstrumentSpec(instDecl, track.Params); err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
			if _, _, _, err := acousticInstrumentSpec(instDecl, track.Params); err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
		}
		if program := instruments[track.Kind]; program != nil {
			for _, node := range program.Nodes {
				for _, source := range p.Modulators {
					if node.Op == "mod" && node.Name == source.ID && source.Kind == notation.ModEnvelope && source.Source == track.ID {
						return fmt.Errorf("CICADA-ROUTE: envelope %s follows %s and would modulate its own input", source.ID, track.ID)
					}
				}
			}
			overrides := make(map[string]string, len(track.Params))
			for name, value := range track.Params {
				if notation.IsVibratoSetting(name) && !program.HasParameter(name) {
					continue
				}
				if name == "glide" && !program.HasParameter("glide") {
					if err := validateGlideValue(value); err != nil {
						return fmt.Errorf("track %s: %w", track.ID, err)
					}
					continue
				}
				if name == "octave" && !program.HasParameter("octave") {
					if err := validateOctaveValue(value); err != nil {
						return fmt.Errorf("track %s: %w", track.ID, err)
					}
					continue
				}
				if isBandDescriptorParam(name) && !program.HasParameter(name) {
					continue
				}
				literal, err := valueSource(value)
				if err != nil {
					return fmt.Errorf("track %s parameter %s: %w", track.ID, name, err)
				}
				overrides[name] = literal
			}
			lowered, err := instrument.LowerForValidation(program, overrides)
			if err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
			lowered.Vibrato, err = trackVibratoSettings(program.Vibrato, track.Params, program)
			if err != nil {
				return fmt.Errorf("track %s: %w", track.ID, err)
			}
			trackGraphs[track.ID] = lowered
		}
		if p.Format == FormatID && track.Mixer.Solo {
			return fmt.Errorf("project/1 does not support solo")
		}
		if err := validateMixer(track.Mixer); err != nil {
			return fmt.Errorf("track %s: %w", track.ID, err)
		}
		if track.Mixer.Stereo == "dual" {
			path := track.ID + ".pan"
			for _, scene := range p.Scenes {
				for _, setting := range scene.Settings {
					if setting.Path == path {
						return fmt.Errorf("track %s: scene %s moves pan, and the track is in stereo = dual; place the channels with pan_left and pan_right", track.ID, scene.ID)
					}
				}
			}
			for _, lane := range p.Automation {
				if lane.Path == path {
					return fmt.Errorf("track %s: an automate lane moves pan, and the track is in stereo = dual; place the channels with pan_left and pan_right", track.ID)
				}
			}
		}
		if track.Mixer.Bus != "music" && track.Mixer.Bus != "sfx" {
			foundBus := false
			for _, bus := range p.Buses {
				if bus.ID == track.Mixer.Bus {
					foundBus = true
					break
				}
			}
			if !foundBus {
				return fmt.Errorf("CICADA-UNSUPPORTED: output bus %s is not implemented", track.Mixer.Bus)
			}
		}
		if err := validateMixerLevel(track.Mixer); err != nil {
			return fmt.Errorf("track %s: %w", track.ID, err)
		}
		inserts := track.Mixer.Inserts
		if inserts == nil && track.Mixer.Insert != "none" {
			inserts = []string{track.Mixer.Insert}
		}
		if len(inserts) > engine.MaxTrackInserts {
			return fmt.Errorf("CICADA-LIMIT: track insert chain exceeds eight stages")
		}
		seenInserts := map[string]bool{}
		for _, name := range inserts {
			if seenInserts[name] {
				return fmt.Errorf("CICADA-DUPLICATE: track %s repeats effect %s", track.ID, name)
			}
			seenInserts[name] = true
			effect, exists := effects[name]
			if !exists {
				return fmt.Errorf("track %s references undeclared insert %s", track.ID, name)
			}
			if _, err := compileTrackEffect(effect, 48000); err != nil {
				return fmt.Errorf("track %s effect %s: %w", track.ID, name, err)
			}
		}
		if track.Mixer.SendA > 0 && !hasReturnKind(p, effects, "delay", "tape") {
			return fmt.Errorf("track %s requires a declared delay for send_a", track.ID)
		}
		if track.Mixer.SendB > 0 && !hasReturnKind(p, effects, "reverb") {
			return fmt.Errorf("track %s requires a declared reverb for send_b", track.ID)
		}
		if p.formatAtLeast2() {
			seenSends := map[string]bool{}
			seenBusSends := map[string]bool{}
			for _, send := range track.Mixer.Sends {
				if isGroupBusID(p, send.To) {
					out := track.Mixer.Bus
					if track.Mixer.Out != nil {
						out = *track.Mixer.Out
					}
					if err := validateGroupBusSend("track "+track.ID, track.ID, out, send, seenBusSends); err != nil {
						return err
					}
					continue
				}
				effect, exists := effects[send.To]
				if !exists {
					return fmt.Errorf("track %s send references unknown effect %s", track.ID, send.To)
				}
				kind := semanticEffectKind(effect)
				if !isDelayReturnKind(kind) && kind != "reverb" {
					return fmt.Errorf("CICADA-UNSUPPORTED: send to %s effect is not implemented", kind)
				}
				if isInlineInsert(p, send.To) {
					return fmt.Errorf("CICADA-UNSUPPORTED: send to inserted %s effect %s is not implemented", kind, send.To)
				}
				// One send per return: the delay or tape is return A, and each
				// reverb is a return of its own.
				key := "delay"
				if kind == "reverb" {
					key = "reverb:" + send.To
				}
				if seenSends[key] {
					return fmt.Errorf("track %s has multiple sends to %s", track.ID, send.To)
				}
				seenSends[key] = true
				if !validValue(send.Level) || send.Level.Number == nil || send.Tap != "" && send.Tap != "pre" && send.Tap != "post" {
					return fmt.Errorf("track %s has invalid send", track.ID)
				}
				unit, value := send.Level.Unit, *send.Level.Number
				if unit == "ratio" || unit == "unit" {
					if value < 0 || value > 1 {
						return fmt.Errorf("track %s linear send is outside 0..1", track.ID)
					}
				} else if unit != "db" || value < -60 || value > 0 {
					return fmt.Errorf("CICADA-UNSUPPORTED: track %s send level is outside the engine range", track.ID)
				}
			}
		}
	}
	namespace := map[string]string{}
	for id := range tracks {
		namespace[id] = "track"
	}
	for id := range effects {
		if previous := namespace[id]; previous != "" {
			return fmt.Errorf("duplicate mixer namespace ID %s (%s and effect)", id, previous)
		}
		namespace[id] = "effect"
	}
	seenBuses := map[string]bool{}
	for _, bus := range p.Buses {
		if !validID(bus.ID) || seenBuses[bus.ID] || namespace[bus.ID] != "" {
			return fmt.Errorf("duplicate or invalid bus ID %q", bus.ID)
		}
		seenBuses[bus.ID] = true
		namespace[bus.ID] = "bus"
	}
	if p.formatAtLeast2() {
		groupBusCount := 0
		for _, bus := range p.Buses {
			if err := validateMixer(bus.Mixer); err != nil {
				return fmt.Errorf("bus %s: %w", bus.ID, err)
			}
			if name := bus.Mixer.firstStripSetting(); name != "" {
				return fmt.Errorf("bus %s: %s is a track setting", bus.ID, name)
			}
			if err := validateMixerLevel(bus.Mixer); err != nil {
				return fmt.Errorf("bus %s: %w", bus.ID, err)
			}
			if bus.ID != "music" && bus.ID != "sfx" {
				groupBusCount++
				if groupBusCount > engine.MaxGroupBuses {
					return fmt.Errorf("CICADA-LIMIT: a project has at most %d group buses", engine.MaxGroupBuses)
				}
				if bus.Mixer.Solo {
					return fmt.Errorf("CICADA-UNSUPPORTED: bus %s solo is not implemented", bus.ID)
				}
				if bus.Mixer.Out != nil && *bus.Mixer.Out != "music" && *bus.Mixer.Out != "master" {
					out := *bus.Mixer.Out
					if !seenBuses[out] || out == "music" || out == "sfx" {
						return fmt.Errorf("CICADA-UNSUPPORTED: bus %s output %s is not implemented", bus.ID, out)
					}
				}
				if err := validateGroupBusInsertsAndSends(p, bus, effects); err != nil {
					return err
				}
				continue
			}
			if len(bus.Mixer.Sends) != 0 || bus.Mixer.SendA != 0 || bus.Mixer.SendB != 0 {
				return fmt.Errorf("CICADA-UNSUPPORTED: sends from bus %s are not implemented", bus.ID)
			}
			if bus.Mixer.Out != nil && *bus.Mixer.Out != bus.ID {
				return fmt.Errorf("CICADA-UNSUPPORTED: bus %s output routing is not implemented", bus.ID)
			}
			if bus.Mixer.Pan != 0 || bus.Mixer.panSet {
				return fmt.Errorf("CICADA-UNSUPPORTED: bus %s pan is not implemented", bus.ID)
			}
			if bus.Mixer.Level != nil {
				off := bus.Mixer.Level.Unit == "enum" && bus.Mixer.Level.Text == "off"
				if !off && (bus.ID != "music" || bus.Mixer.Level.Unit != "db" || bus.Mixer.Level.Number == nil || *bus.Mixer.Level.Number != -3) {
					return fmt.Errorf("CICADA-UNSUPPORTED: bus %s level is not implemented", bus.ID)
				}
			}
			if bus.Mixer.GainDB != -3 && bus.ID == "music" || bus.Mixer.GainDB != 0 && bus.ID == "sfx" {
				return fmt.Errorf("CICADA-UNSUPPORTED: bus %s level is not implemented", bus.ID)
			}
			inserts := bus.Mixer.Inserts
			if inserts == nil && bus.Mixer.Insert != "none" {
				inserts = []string{bus.Mixer.Insert}
			}
			if len(inserts) > 1 {
				return fmt.Errorf("CICADA-UNSUPPORTED: bus %s insert chain is not implemented", bus.ID)
			}
			if len(inserts) == 1 {
				effect, exists := effects[inserts[0]]
				if bus.ID != "music" || !exists || semanticEffectKind(effect) != "comp" {
					return fmt.Errorf("CICADA-UNSUPPORTED: bus music insert must be a compressor")
				}
			}
		}
		if _, err := ValidateGroupBusDAG(p.Buses); err != nil {
			return err
		}
		if p.Master != nil {
			if len(p.Master.Mixer.Inserts) > 16 {
				return fmt.Errorf("CICADA-LIMIT: master supports at most 16 inserts")
			}
			seen := map[string]bool{}
			for _, name := range p.Master.Mixer.Inserts {
				effect, ok := effects[name]
				if !ok {
					return fmt.Errorf("CICADA-REFERENCE: unknown master effect %s", name)
				}
				if seen[name] {
					return fmt.Errorf("CICADA-DUPLICATE: master repeats effect %s", name)
				}
				seen[name] = true
				if err := validateMasterEffect(p, effect); err != nil {
					return fmt.Errorf("master effect %s: %w", name, err)
				}
			}
		}
		if p.Master != nil {
			if err := validateMixer(p.Master.Mixer); err != nil {
				return fmt.Errorf("master: %w", err)
			}
			if name := p.Master.Mixer.firstStripSetting(); name != "" {
				return fmt.Errorf("master: %s is a track setting", name)
			}
			if err := validateMixerLevel(p.Master.Mixer); err != nil {
				return fmt.Errorf("master: %w", err)
			}
			if len(p.Master.Mixer.Sends) > 0 || p.Master.Mixer.SendA != 0 || p.Master.Mixer.SendB != 0 || p.Master.Mixer.Out != nil {
				return fmt.Errorf("CICADA-UNSUPPORTED: master sends and output routing are not implemented")
			}
			if p.Master.Mixer.Pan != 0 || p.Master.Mixer.panSet {
				return fmt.Errorf("CICADA-UNSUPPORTED: master pan is not implemented")
			}
		}
		for _, effect := range p.Effects {
			if semanticEffectKind(effect) != "comp" {
				continue
			}
			placed := MasterHasInsert(p, effect.ID) || trackHasInsert(p, effect.ID) || groupBusHasInsert(p, effect.ID)
			for _, bus := range p.Buses {
				onBus := bus.ID == "music" && len(bus.Mixer.Inserts) == 1 && bus.Mixer.Inserts[0] == effect.ID
				if onBus && MasterHasInsert(p, effect.ID) {
					return fmt.Errorf("CICADA-UNSUPPORTED: compressor %s cannot be shared by music and master", effect.ID)
				}
				placed = placed || onBus
			}
			if !placed {
				return fmt.Errorf("CICADA-UNSUPPORTED: compressor %s must be inserted on a track, bus, or master", effect.ID)
			}
		}
		if err := validateExports(p.Exports); err != nil {
			return err
		}
	}
	for _, effect := range p.Effects {
		kind := semanticEffectKind(effect)
		if kind != "comp" && kind != "eq" && kind != "gate" {
			continue
		}
		var sc string
		if kind == "comp" {
			_, sc, _ = CompSpecFromValues(effect.Params)
		} else if kind == "gate" {
			_, sc, _ = GateParamsFromValues(effect.Params)
		} else {
			_, sc, _, _ = eqSpecFromValues(effect.Params)
		}
		if sc != "" && sc != "music" && sc != "sfx" {
			if _, ok := tracks[sc]; !ok {
				return fmt.Errorf("%s sidechain references unknown track %s", kind, sc)
			}
		}
	}
	if err := validateTrackAndBusSidechains(p, tracks, effects); err != nil {
		return err
	}
	allocatedVoices := 0
	for _, track := range p.Tracks {
		if sampler := samplers[track.Kind]; sampler.Name != "" {
			allocatedVoices += sampler.Voices
		} else if isModeledKeys(p, track.Kind) {
			spec, err := KeysSpecFromValues(track.Kind, track.Params)
			if err != nil {
				return err
			}
			allocatedVoices += int(spec.Controls[127])
		} else if isModeledPiano(p, track.Kind) {
			allocatedVoices += pianoVoiceCount(track.Params)
		} else if isBuiltinBowed(p, track.Kind) || isBuiltinBrass(p, track.Kind) {
			allocatedVoices += ensembleVoiceCount(track.Params)
		} else if isBuiltinBass(p, track.Kind) || isBuiltinPluck(p, track.Kind) {
			allocatedVoices += pluckedVoiceCount(track.Kind)
		} else if isBuiltinChoir(p, track.Kind) {
			allocatedVoices += choirVoiceCount(track.Params)
		} else if isBuiltinWind(p, track.Kind) {
			allocatedVoices += windVoiceCount()
		} else if isBuiltinOrch(p, track.Kind) {
			allocatedVoices += orchVoiceCount()
		} else if isBuiltinHandPerc(p, track.Kind) {
			allocatedVoices += handPercVoiceCount()
		} else if isBuiltinAnalog(p, track.Kind) {
			allocatedVoices += analogVoiceCount()
		} else if isBuiltinSolo(p, track.Kind) {
			allocatedVoices += soloVoiceCount()
		} else if track.Kind == "wavetable" {
			allocatedVoices += wavetable.MaxVoices
		} else if track.Kind == "granular" {
			allocatedVoices += granular.MaxVoices
		} else if _, ok := modal.ParseTrackKind(track.Kind); ok {
			allocatedVoices += modal.MaxVoices
		} else if track.Kind == "drums" {
			allocatedVoices += drumVoiceCount(projectDrumLanes(p, track))
		} else if kit, ok := kits[track.Kind]; ok {
			allocatedVoices += kitVoiceCount(p, kit)
		} else if inst := instruments[track.Kind]; inst != nil && inst.Mode == "poly" {
			allocatedVoices += GraphPolyphony(p, track.Kind)
		} else {
			allocatedVoices++
		}
	}
	if allocatedVoices > engine.MaxVoices {
		return fmt.Errorf("project exceeds %d allocated voices", engine.MaxVoices)
	}
	patterns := map[string]Pattern{}
	for _, pattern := range p.Patterns {
		if _, exists := patterns[pattern.ID]; exists || !validID(pattern.ID) {
			return fmt.Errorf("duplicate or invalid pattern ID %q", pattern.ID)
		}
		patterns[pattern.ID] = pattern
		if pattern.Performance != nil {
			if pattern.Kind != "notes" && pattern.Kind != "acid" || pattern.Steps != 1 || pattern.StepTicks != 0 || pattern.SwingPercent100 != 5000 || len(pattern.Expression) != 0 || len(pattern.Data) != 1 || pattern.Data[0] != nil || len(pattern.Lanes) != 0 {
				return fmt.Errorf("performance pattern %s cannot contain step-grid notes or timing", pattern.ID)
			}
			compiled := seq.Pattern{Len: 1, GatePercent: pattern.GatePercent, Transpose: pattern.Transpose, Performance: pattern.Performance.Kernel()}
			if err := compiled.Validate(); err != nil {
				return fmt.Errorf("performance pattern %s: %w", pattern.ID, err)
			}
		}
		if pattern.StepTicks != 0 && (pattern.StepTicks < 30 || pattern.StepTicks > 3840) {
			return fmt.Errorf("pattern %s has invalid grid", pattern.ID)
		}
		if pattern.Steps < 1 || pattern.Steps > 64 || pattern.SwingPercent100 < 5000 || pattern.SwingPercent100 > 7500 || pattern.GatePercent < 10 || pattern.GatePercent > 100 || pattern.Transpose < -24 || pattern.Transpose > 24 || pattern.Humanize > notation.MaxHumanize {
			return fmt.Errorf("pattern %s has invalid timing or length", pattern.ID)
		}
		if err := validatePatternFeelFields(pattern); err != nil {
			return err
		}
		if err := validatePatternEffects(pattern, int64(p.TempoMilli)); err != nil {
			return err
		}
		if pattern.Data == nil || pattern.Lanes == nil {
			return fmt.Errorf("pattern %s needs explicit data and lanes", pattern.ID)
		}
		if err := validatePatternExpression(pattern); err != nil {
			return fmt.Errorf("pattern %s: %w", pattern.ID, err)
		}
		if pattern.Kind == "drums" {
			if pattern.Transpose != 0 {
				return fmt.Errorf("drum pattern %s cannot transpose lanes", pattern.ID)
			}
			if len(pattern.Data) != 0 || len(pattern.Lanes) != len(laneOrder) {
				return fmt.Errorf("drum pattern %s needs all eleven lane arrays", pattern.ID)
			}
			for _, lane := range laneOrder {
				steps, ok := pattern.Lanes[lane]
				if !ok || len(steps) != int(pattern.Steps) {
					return fmt.Errorf("drum pattern %s lane %s has wrong length", pattern.ID, lane)
				}
				for _, step := range steps {
					if step != nil && len(step.Notes) > 0 {
						return fmt.Errorf("drum pattern %s cannot contain chords", pattern.ID)
					}
				}
				if err := validateSteps(steps); err != nil {
					return fmt.Errorf("drum pattern %s lane %s: %w", pattern.ID, lane, err)
				}
			}
		} else if pattern.Kind == "acid" || pattern.Kind == "notes" {
			if len(pattern.Data) != int(pattern.Steps) || len(pattern.Lanes) != 0 {
				return fmt.Errorf("note pattern %s has wrong data length", pattern.ID)
			}
			for i, step := range pattern.Data {
				if step != nil && len(step.Notes) > 0 {
					if pattern.Kind != "notes" {
						return fmt.Errorf("chords require a notes pattern")
					}
					previous := pattern.Data[(i+len(pattern.Data)-1)%len(pattern.Data)]
					if previous != nil && previous.Slide {
						return fmt.Errorf("a slide cannot target a chord")
					}
				}
			}
			if err := validateSteps(pattern.Data); err != nil {
				return fmt.Errorf("note pattern %s: %w", pattern.ID, err)
			}
		} else {
			return fmt.Errorf("pattern %s has unknown kind", pattern.ID)
		}
	}
	if err := validatePatternFeel(p); err != nil {
		return err
	}
	for _, track := range p.Tracks {
		if len(track.Chain) > 32 {
			return fmt.Errorf("CICADA-CHAIN: chain exceeds 32 patterns")
		}
		for _, id := range track.Chain {
			assigned := false
			for _, slot := range track.Slots {
				assigned = assigned || slot != nil && *slot == id
			}
			if !assigned {
				return fmt.Errorf("CICADA-REFERENCE: chain pattern %s has no slot on %s", id, track.ID)
			}
		}
		seen := map[string]bool{}
		if p.Edition == 2 && track.Kind == "audio" {
			if _, err := ClipSlots(p, track); err != nil {
				return err
			}
			for _, slot := range track.Slots {
				if slot == nil {
					continue
				}
				if _, ok := clips[*slot]; !ok || seen[*slot] {
					return fmt.Errorf("audio track %s has invalid or duplicate clip slot %s", track.ID, *slot)
				}
				seen[*slot] = true
			}
			continue
		}
		for _, slot := range track.Slots {
			if slot == nil {
				continue
			}
			pattern, ok := patterns[*slot]
			if !ok || seen[*slot] || !compatible(p, track.Kind, pattern.Kind, kits) {
				return fmt.Errorf("track %s has invalid or duplicate slot %s", track.ID, *slot)
			}
			if err := validatePatternSound(p, track, pattern, instruments[track.Kind] != nil && instruments[track.Kind].Mode == "poly", samplers[track.Kind].Name != ""); err != nil {
				return err
			}
			seen[*slot] = true
			if program := trackGraphs[track.ID]; program.DelaySamples() > 0 {
				if err := validateProjectGraphDelayPattern(program, 48_000, pattern); err != nil {
					return fmt.Errorf("CICADA-PARAM: track %s pattern %s: %w", track.ID, pattern.ID, err)
				}
			}
		}
	}
	scenes := map[string]Scene{}
	for _, scene := range p.Scenes {
		if _, exists := scenes[scene.ID]; exists || !validID(scene.ID) || scene.Bindings == nil {
			return fmt.Errorf("duplicate or invalid scene %q", scene.ID)
		}
		scenes[scene.ID] = scene
		for trackID, patternID := range scene.Bindings {
			track, ok := tracks[trackID]
			if !ok {
				return fmt.Errorf("scene %s references unknown track %s", scene.ID, trackID)
			}
			if patternID == "keep" || patternID == "off" {
				continue
			}
			if p.Edition == 2 && track.Kind == "audio" {
				if _, ok := clips[patternID]; !ok {
					return fmt.Errorf("scene %s references unknown clip %s", scene.ID, patternID)
				}
				continue
			}
			pattern, ok := patterns[patternID]
			if !ok || !compatible(p, track.Kind, pattern.Kind, kits) || !hasSlot(track, patternID) {
				return fmt.Errorf("scene %s cannot bind %s to %s", scene.ID, trackID, patternID)
			}
		}
		seenSettings := make(map[string]bool, len(scene.Settings))
		seenControls := make(map[resolvedControlKey]string, len(scene.Settings))
		for _, setting := range scene.Settings {
			if setting.Path == "" || seenSettings[setting.Path] {
				return fmt.Errorf("scene %s has an empty or duplicate setting path %q", scene.ID, setting.Path)
			}
			seenSettings[setting.Path] = true
			resolved, err := ResolveParameterPath(p, setting.Path)
			if err != nil {
				return err
			}
			// Two spellings of one control, such as a.send.hall and
			// a.send.reverb, would set it twice.
			if first, duplicate := recordResolvedPath(seenControls, resolved, setting.Path); duplicate {
				return fmt.Errorf("CICADA-DUPLICATE: scene %s sets one control twice: %s and %s are the same %s (%s)", scene.ID, first, setting.Path, resolved.Descriptor.Path, resolved.Descriptor.ID)
			}
			if !resolved.Descriptor.Live && !notation.SceneTempoPath(resolved.Descriptor.ID) {
				return fmt.Errorf("CICADA-UNSUPPORTED: scene setting %s is not live", setting.Path)
			}
			if setting.Value.Number != nil && (setting.Value.Unit == "enum" || setting.Value.Text != "") || setting.Value.Number == nil && (setting.Value.Unit != "enum" || setting.Value.Text == "") {
				return fmt.Errorf("scene %s setting %s has an invalid value variant", scene.ID, setting.Path)
			}
			if err := validateParameterValue(resolved.Descriptor, setting.Value.projectValue()); err != nil {
				return fmt.Errorf("scene %s setting %s: %w", scene.ID, setting.Path, err)
			}
			if setting.Value.Number != nil {
				if _, err := ParameterFloat32Value(resolved.Descriptor.Min, resolved.Descriptor.Max, *setting.Value.Number); err != nil {
					return fmt.Errorf("scene %s setting %s: %w", scene.ID, setting.Path, err)
				}
			}
			if _, _, err := sceneSettingKernelValue(p, setting, resolved); err != nil {
				return fmt.Errorf("scene %s setting %s: %w", scene.ID, setting.Path, err)
			}
		}
	}
	active := map[string]string{}
	for _, entry := range p.Song {
		if entry.Bars < 1 || entry.Bars > 999 {
			return fmt.Errorf("song entry has invalid bar count")
		}
		scene, ok := scenes[entry.Scene]
		if !ok {
			return fmt.Errorf("song references unknown scene %s", entry.Scene)
		}
		for track, pattern := range scene.Bindings {
			if pattern == "off" {
				delete(active, track)
			} else if pattern != "keep" {
				active[track] = pattern
			}
		}
		voices := 0
		for trackID := range active {
			kind := tracks[trackID].Kind
			if sampler := samplers[kind]; sampler.Name != "" {
				voices += sampler.Voices
			} else if isModeledKeys(p, kind) {
				spec, err := KeysSpecFromValues(kind, tracks[trackID].Params)
				if err != nil {
					return err
				}
				voices += int(spec.Controls[127])
			} else if isModeledPiano(p, kind) {
				voices += pianoVoiceCount(tracks[trackID].Params)
			} else if isBuiltinBowed(p, kind) || isBuiltinBrass(p, kind) {
				voices += ensembleVoiceCount(tracks[trackID].Params)
			} else if isBuiltinBass(p, kind) || isBuiltinPluck(p, kind) {
				voices += pluckedVoiceCount(kind)
			} else if isBuiltinChoir(p, kind) {
				voices += choirVoiceCount(tracks[trackID].Params)
			} else if isBuiltinWind(p, kind) {
				voices += windVoiceCount()
			} else if isBuiltinOrch(p, kind) {
				voices += orchVoiceCount()
			} else if isBuiltinHandPerc(p, kind) {
				voices += handPercVoiceCount()
			} else if isBuiltinAnalog(p, kind) {
				voices += analogVoiceCount()
			} else if isBuiltinSolo(p, kind) {
				voices += soloVoiceCount()
			} else if kind == "wavetable" {
				voices += wavetable.MaxVoices
			} else if kind == "granular" {
				voices += granular.MaxVoices
			} else if _, ok := modal.ParseTrackKind(kind); ok {
				voices += modal.MaxVoices
			} else if kind == "drums" {
				voices += drumVoiceCount(projectDrumLanes(p, tracks[trackID]))
			} else if kit, ok := kits[kind]; ok {
				voices += kitVoiceCount(p, kit)
			} else if inst := instruments[kind]; inst != nil && inst.Mode == "poly" {
				voices += GraphPolyphony(p, kind)
			} else {
				voices++
			}
		}
		if voices > engine.MaxVoices {
			return fmt.Errorf("scene %s exceeds %d simultaneous voices", scene.ID, engine.MaxVoices)
		}
	}
	return nil
}

func validateGroupBusInsertsAndSends(p *Project, bus Bus, effects map[string]Effect) error {
	inserts := mixerInsertIDs(bus.Mixer)
	if len(inserts) > engine.MaxTrackInserts {
		return fmt.Errorf("CICADA-LIMIT: bus %s insert chain exceeds eight stages", bus.ID)
	}
	seenInserts := map[string]bool{}
	for _, name := range inserts {
		if seenInserts[name] {
			return fmt.Errorf("CICADA-DUPLICATE: bus %s repeats effect %s", bus.ID, name)
		}
		seenInserts[name] = true
		effect, exists := effects[name]
		if !exists {
			return fmt.Errorf("bus %s references undeclared insert %s", bus.ID, name)
		}
		if _, err := compileTrackEffect(effect, 48000); err != nil {
			return fmt.Errorf("bus %s effect %s: %w", bus.ID, name, err)
		}
	}
	if bus.Mixer.SendA > 0 && !hasReturnKind(p, effects, "delay", "tape") {
		return fmt.Errorf("bus %s requires a declared delay for send_a", bus.ID)
	}
	if bus.Mixer.SendB > 0 && !hasReturnKind(p, effects, "reverb") {
		return fmt.Errorf("bus %s requires a declared reverb for send_b", bus.ID)
	}
	seenSends := map[string]bool{}
	seenBusSends := map[string]bool{}
	for _, send := range bus.Mixer.Sends {
		if isGroupBusID(p, send.To) {
			if err := validateGroupBusSend("bus "+bus.ID, bus.ID, busOutID(bus), send, seenBusSends); err != nil {
				return err
			}
			continue
		}
		effect, exists := effects[send.To]
		if !exists {
			return fmt.Errorf("bus %s send references unknown effect %s", bus.ID, send.To)
		}
		kind := semanticEffectKind(effect)
		if !isDelayReturnKind(kind) && kind != "reverb" {
			return fmt.Errorf("CICADA-UNSUPPORTED: send to %s effect is not implemented", kind)
		}
		if isInlineInsert(p, send.To) {
			return fmt.Errorf("CICADA-UNSUPPORTED: send to inserted %s effect %s is not implemented", kind, send.To)
		}
		if seenSends[send.To] {
			return fmt.Errorf("CICADA-DUPLICATE: bus %s duplicates send to %s", bus.ID, send.To)
		}
		seenSends[send.To] = true
		if send.Tap != "" && send.Tap != "pre" && send.Tap != "post" {
			return fmt.Errorf("bus %s send tap %q is invalid", bus.ID, send.Tap)
		}
		if send.Level.Number == nil || send.Level.Text != "" || !finite(*send.Level.Number) {
			return fmt.Errorf("bus %s send to %s needs a numeric level", bus.ID, send.To)
		}
		unit, value := send.Level.Unit, *send.Level.Number
		if unit == "ratio" || unit == "unit" {
			if value < 0 || value > 1 {
				return fmt.Errorf("bus %s linear send is outside 0..1", bus.ID)
			}
		} else if unit != "db" || value < -60 || value > 0 {
			return fmt.Errorf("CICADA-UNSUPPORTED: bus %s send level is outside the engine range", bus.ID)
		}
	}
	return nil
}

func validateTrackAndBusSidechains(p *Project, tracks map[string]Track, effects map[string]Effect) error {
	deps := make(map[string][]string, len(p.Tracks))
	effectSidechain := func(effect Effect) string {
		switch semanticEffectKind(effect) {
		case "comp":
			_, sc, _ := CompSpecFromValues(effect.Params)
			return sc
		case "eq":
			_, sc, _, _ := eqSpecFromValues(effect.Params)
			return sc
		case "gate":
			_, sc, _ := GateParamsFromValues(effect.Params)
			return sc
		default:
			return ""
		}
	}
	for _, bus := range p.Buses {
		if bus.ID == "music" || bus.ID == "sfx" {
			continue
		}
		for _, name := range mixerInsertIDs(bus.Mixer) {
			effect := effects[name]
			sc := effectSidechain(effect)
			if sc == "music" || sc == "sfx" {
				return fmt.Errorf("CICADA-UNSUPPORTED: bus %s %s sidechain must name a track", bus.ID, semanticEffectKind(effect))
			}
		}
	}
	for _, track := range p.Tracks {
		for _, name := range mixerInsertIDs(track.Mixer) {
			effect := effects[name]
			sc := effectSidechain(effect)
			if sc == "" {
				continue
			}
			kind := semanticEffectKind(effect)
			if sc == "music" || sc == "sfx" {
				return fmt.Errorf("CICADA-UNSUPPORTED: track %s %s sidechain must name a track", track.ID, kind)
			}
			if sc == track.ID {
				return fmt.Errorf("track %s %s cannot sidechain off itself", track.ID, kind)
			}
			if _, ok := tracks[sc]; !ok {
				return fmt.Errorf("%s sidechain references unknown track %s", kind, sc)
			}
			deps[track.ID] = append(deps[track.ID], sc)
		}
	}
	state := make(map[string]uint8, len(p.Tracks))
	var visit func(string) error
	visit = func(id string) error {
		state[id] = 1
		for _, dep := range deps[id] {
			if state[dep] == 1 {
				return fmt.Errorf("track compressor sidechain cycle involving %s", dep)
			}
			if state[dep] == 0 {
				if err := visit(dep); err != nil {
					return err
				}
			}
		}
		state[id] = 2
		return nil
	}
	for _, track := range p.Tracks {
		if state[track.ID] == 0 {
			if err := visit(track.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateMixerLevel(mixer Mixer) error {
	if mixer.Level == nil {
		return nil
	}
	level := mixer.Level
	if level.Unit == "enum" && level.Text == "off" && level.Number == nil {
		if !mixer.Mute {
			return fmt.Errorf("level off must also set mute")
		}
		return nil
	}
	if level.Unit != "db" || level.Number == nil || !finite(*level.Number) || *level.Number < -60 || *level.Number > 6 || level.Text != "" {
		return fmt.Errorf("mixer level must be dB from -60 to +6 or off")
	}
	return nil
}

func validID(id string) bool {
	if strings.Contains(id, ".") {
		if len(id) > 64 {
			return false
		}
		for _, part := range strings.Split(id, ".") {
			if !validID(part) {
				return false
			}
		}
		return true
	}
	if len(id) < 1 || len(id) > 64 || !(id[0] == '_' || id[0] >= 'a' && id[0] <= 'z') {
		return false
	}
	for i := 1; i < len(id); i++ {
		if id[i] != '_' && id[i] != '-' && !(id[i] >= 'a' && id[i] <= 'z') && !(id[i] >= '0' && id[i] <= '9') {
			return false
		}
	}
	return true
}

func uniqueID(id string, seen map[string]bool) error {
	if !validID(id) || seen[id] {
		return fmt.Errorf("duplicate or invalid ID %q", id)
	}
	seen[id] = true
	return nil
}

func validNumericUnit(unit string) bool {
	return unit == "unit" || unit == "ratio" || unit == "hz" || unit == "ms" || unit == "db" || unit == "ct" || unit == "lu" || unit == "lufs" || unit == "dbtp"
}

func semanticEffectKind(effect Effect) string {
	if effect.Kind != "" {
		return effect.Kind
	}
	return effect.ID
}

func hasEffectKind(effects map[string]Effect, kind string) bool {
	for _, effect := range effects {
		if semanticEffectKind(effect) == kind {
			return true
		}
	}
	return false
}

func hasReturnKind(p *Project, effects map[string]Effect, kinds ...string) bool {
	for _, effect := range effects {
		if MasterHasInsert(p, effect.ID) || isInlineInsert(p, effect.ID) {
			continue
		}
		got := semanticEffectKind(effect)
		for _, want := range kinds {
			if got == want {
				return true
			}
		}
	}
	return false
}

func validateExports(exports []Export) error {
	seen := map[string]bool{}
	for _, export := range exports {
		if !validID(export.ID) || seen[export.ID] {
			return fmt.Errorf("duplicate or invalid export ID %q", export.ID)
		}
		seen[export.ID] = true
		if export.Rate != nil && *export.Rate != 44100 && *export.Rate != 48000 && *export.Rate != 96000 {
			return fmt.Errorf("CICADA-UNSUPPORTED: export %s rate %dHz is not supported by the renderer", export.ID, *export.Rate)
		}
		if export.Bits != nil && *export.Bits != 16 && *export.Bits != 24 && *export.Bits != 32 {
			return fmt.Errorf("export %s bits must be 16, 24, or 32", export.ID)
		}
		if export.Tail != nil && (!validValue(*export.Tail) || export.Tail.Number == nil || export.Tail.Unit != "ms" || *export.Tail.Number < 0 || *export.Tail.Number > MaxRenderTailSeconds*1000) {
			return exportTailRangeError(export.ID, *export.Tail)
		}
		if export.Loudness != nil && (!validValue(*export.Loudness) || export.Loudness.Number == nil || export.Loudness.Unit != "lufs" && export.Loudness.Unit != "lu" || *export.Loudness.Number < -70 || *export.Loudness.Number > 0) {
			return fmt.Errorf("export %s loudness must be -70 to 0 LUFS", export.ID)
		}
		if export.TruePeak != nil && (!validValue(*export.TruePeak) || export.TruePeak.Number == nil || export.TruePeak.Unit != "dbtp" || *export.TruePeak.Number < -20 || *export.TruePeak.Number > 0) {
			return fmt.Errorf("export %s true_peak must be -20 to 0 dBTP", export.ID)
		}
		if export.Normalize != nil && *export.Normalize && export.Loudness != nil {
			return fmt.Errorf("CICADA-UNSUPPORTED: export %s cannot combine loudness targeting and normalize", export.ID)
		}
	}
	return nil
}

func validValue(value Value) bool {
	if value.Number != nil {
		return validNumericUnit(value.Unit) && value.Text == "" && finite(*value.Number)
	}
	return value.Unit == "enum" && value.Text != ""
}

func finite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

func validateExpr(expr Expr, depth int) (int, error) {
	if depth > 64 {
		return 0, fmt.Errorf("expression exceeds depth 64")
	}
	if expr.Literal != nil {
		if expr.Name != "" || expr.Op != "" || expr.Args != nil || !finite(*expr.Literal) {
			return 0, fmt.Errorf("invalid expression literal")
		}
		return 1, nil
	}
	if expr.Name != "" {
		if !validID(expr.Name) || expr.Op != "" || expr.Args != nil {
			return 0, fmt.Errorf("invalid expression name")
		}
		return 1, nil
	}
	if expr.Op == "" || expr.Args == nil {
		return 0, fmt.Errorf("invalid expression operation")
	}
	if !validExprArity(expr.Op, len(expr.Args)) {
		return 0, fmt.Errorf("unsupported expression operation %s", expr.Op)
	}
	if expr.Op == "mod" && expr.Args[0].Name == "" {
		return 0, fmt.Errorf("mod requires one named modulator")
	}
	if expr.Op == "lfo" {
		wave := expr.Args[1].Name
		if expr.Args[0].Literal == nil || *expr.Args[0].Literal < .01 || *expr.Args[0].Literal > 20 || (wave != "sine" && wave != "triangle" && wave != "square" && wave != "sample-hold") || len(expr.Args) == 3 && expr.Args[2].Name != "note" {
			return 0, fmt.Errorf("lfo requires a fixed 0.01–20 Hz rate, waveform, and optional note mode")
		}
	}
	count := 1
	for _, child := range expr.Args {
		n, err := validateExpr(child, depth+1)
		if err != nil {
			return 0, err
		}
		count += n
	}
	if count > 128 {
		return 0, fmt.Errorf("expression exceeds 128 nodes")
	}
	return count, nil
}

func validExprArity(op string, n int) bool {
	switch op {
	case "lfo":
		return n == 2 || n == 3
	case "+", "-", "*", "/", "period", "env", "lowpass", "highpass", "delay", "neural_amp", "pulse", "ddsp":
		return n == 2
	case "saw", "square", "sine", "tanh", "exp2", "mod":
		return n == 1
	case "noise":
		return n == 0
	case "ladder", "diode", "mix", "clamp", "pm", "svf", "formant", "crowd_formant", "brass_edge", "crowd", "bandpass":
		return n == 3
	case "adsr":
		return n == 5
	case "comb":
		return n == 4
	}
	return false
}

func validateSteps(steps []*Step) error {
	for index, step := range steps {
		if step == nil {
			continue
		}
		if step.Note > 127 || step.Ratchet < 1 || step.Ratchet > 8 || step.Probability > 100 || step.Velocity > 127 {
			return fmt.Errorf("step %d has invalid note or modifiers", index)
		}
		if step.Notes != nil {
			if len(step.Notes) < 2 || len(step.Notes) > 4 {
				return fmt.Errorf("step %d chord needs 2 to 4 pitches", index)
			}
			chord := seq.ChordStep{Count: uint8(len(step.Notes))}
			for i, note := range step.Notes {
				if note < 0 || note > 127 {
					return fmt.Errorf("step %d chord pitch is out of range", index)
				}
				chord.Notes[i] = uint8(note)
			}
			if err := chord.Validate(seq.Step{Note: step.Note, Gate: true, Tie: step.Tie, Slide: step.Slide, Ratchet: step.Ratchet}); err != nil {
				return fmt.Errorf("step %d: %w", index, err)
			}
		}
		if step.Tie && (step.Note != 0 || step.Ratchet != 1 || step.Probability != 100) {
			return fmt.Errorf("step %d has invalid tie encoding", index)
		}
	}
	return nil
}

func compatible(p *Project, trackKind, patternKind string, kits map[string]Kit) bool {
	if trackKind == "drums" || (p != nil && isBuiltinHandPerc(p, trackKind)) || kits[trackKind].Lanes != nil {
		return patternKind == "drums"
	}
	if trackKind == "acid" {
		return patternKind == "acid" || patternKind == "notes"
	}
	return patternKind == "notes"
}

func hasSlot(track Track, patternID string) bool {
	for _, slot := range track.Slots {
		if slot != nil && *slot == patternID {
			return true
		}
	}
	return false
}

// PatternTrackCompatible reports voice compatibility for an already valid
// pattern and project. Project validation still checks routing, assets and budgets.
func PatternTrackCompatible(p *Project, pattern Pattern, track Track) bool {
	if p.Edition == 2 && track.Kind == "audio" {
		return false
	}
	kind := track.Kind
	for _, kit := range p.Kits {
		if kit.ID == kind {
			kind = "drums"
			break
		}
	}
	if !compatible(p, kind, pattern.Kind, nil) {
		return false
	}
	polyphonic := false
	for _, instrument := range p.Instruments {
		if instrument.ID == track.Kind {
			polyphonic = instrument.Mode == "poly"
			break
		}
	}
	sampler := false
	for _, voice := range p.Samplers {
		sampler = sampler || voice.Name == track.Kind
	}
	return validatePatternSound(p, track, pattern, polyphonic, sampler) == nil
}

func validatePatternSound(p *Project, track Track, pattern Pattern, polyphonic, sampler bool) error {
	if err := validatePerformedTrack(p, track, pattern); err != nil {
		return err
	}
	// A band_section instrument plays chords through its native band
	// voice even when its fallback graph declares voice mono.
	if !polyphonic && isBandInstrument(p, track) {
		polyphonic = true
	}
	// The acid voice ignores velocity, so humanize would be stored and do nothing.
	if track.Kind == "acid" && pattern.Humanize != 0 {
		return fmt.Errorf("CICADA-UNSUPPORTED: track %s is an acid voice, which ignores velocity, so pattern %s cannot use humanize", track.ID, pattern.ID)
	}
	if sampler {
		for _, voice := range p.Samplers {
			if voice.Name == track.Kind && voice.Pack != "" && len(pattern.Expression) > 0 {
				return fmt.Errorf("CICADA-UNSUPPORTED: sample packs cannot play note expression")
			}
		}
		for _, voice := range p.Samplers {
			if voice.Name != track.Kind {
				continue
			}
			for i, step := range pattern.Data {
				if step != nil && len(step.Notes) > voice.Voices {
					return fmt.Errorf("CICADA-PARAM: track %s pattern %s step %d plays a %d-note chord, but sampler %s has voices = %d; the chord would steal its own notes", track.ID, pattern.ID, i+1, len(step.Notes), voice.Name, voice.Voices)
				}
			}
		}
		// A sampler keeps one voice handle per step, so expression would bend only
		// the last note of a chord.
		for i, expression := range pattern.Expression {
			if i < len(pattern.Data) && pattern.Data[i] != nil && len(pattern.Data[i].Notes) > 0 && expression != (NoteExpression{Timbre: .5}) {
				return fmt.Errorf("CICADA-UNSUPPORTED: sampler track %s cannot play note expression on the chord at step %d of pattern %s", track.ID, i+1, pattern.ID)
			}
		}
		for _, expression := range pattern.Expression {
			if expression.Timbre != .5 {
				return fmt.Errorf("CICADA-UNSUPPORTED: sampler timbre expression is not supported")
			}
		}
	}
	if isModeledKeys(p, track.Kind) && len(pattern.Expression) > 0 {
		return fmt.Errorf("CICADA-UNSUPPORTED: modeled keyboard track %s cannot play note expression in pattern %s", track.ID, pattern.ID)
	}
	if isModeledPiano(p, track.Kind) && len(pattern.Expression) > 0 {
		return fmt.Errorf("CICADA-UNSUPPORTED: modeled piano track %s cannot play note expression in pattern %s", track.ID, pattern.ID)
	}
	if (track.Kind == "wavetable" || track.Kind == "granular" || isBuiltinOrch(p, track.Kind)) && len(pattern.Expression) > 0 {
		return fmt.Errorf("CICADA-UNSUPPORTED: %s track %s cannot play note expression in pattern %s", track.Kind, track.ID, pattern.ID)
	}
	if (isBuiltinBowed(p, track.Kind) || isBuiltinBrass(p, track.Kind) || isBuiltinChoir(p, track.Kind) || isBuiltinWind(p, track.Kind) || isBuiltinAnalog(p, track.Kind)) && len(pattern.Expression) > 0 {
		for _, expr := range pattern.Expression {
			if expr.Timbre != .5 || expr.PitchCents != 0 || expr.VibratoDepthCents != 0 {
				return fmt.Errorf("CICADA-UNSUPPORTED: %s track %s supports pressure expression only in pattern %s", track.Kind, track.ID, pattern.ID)
			}
		}
	}
	if (isBuiltinBass(p, track.Kind) || isBuiltinPluck(p, track.Kind)) && len(pattern.Expression) > 0 {
		for _, expr := range pattern.Expression {
			if expr.Timbre != .5 || expr.Pressure != 0 || expr.VibratoDepthCents != 0 {
				return fmt.Errorf("CICADA-UNSUPPORTED: %s track %s supports bend expression only in pattern %s", track.Kind, track.ID, pattern.ID)
			}
		}
	}
	if isBuiltinSolo(p, track.Kind) && len(pattern.Expression) > 0 {
		for _, expr := range pattern.Expression {
			if expr.Timbre != .5 || expr.VibratoDepthCents != 0 {
				return fmt.Errorf("CICADA-UNSUPPORTED: %s track %s supports pressure and bend expression only in pattern %s", track.Kind, track.ID, pattern.ID)
			}
		}
	}
	for _, step := range pattern.Data {
		if step != nil && len(step.Notes) > 0 {
			if !isModeledPiano(p, track.Kind) && !isModeledKeys(p, track.Kind) && !isBuiltinBowed(p, track.Kind) && !isBuiltinBrass(p, track.Kind) && !isBuiltinBass(p, track.Kind) && !isBuiltinPluck(p, track.Kind) && !isBuiltinChoir(p, track.Kind) && !isBuiltinWind(p, track.Kind) && !isBuiltinOrch(p, track.Kind) && !isBuiltinAnalog(p, track.Kind) && !isBuiltinSolo(p, track.Kind) && track.Kind != "wavetable" && track.Kind != "granular" && !polyphonic && !sampler || pattern.Kind != "notes" {
				return fmt.Errorf("chords require a voice poly instrument and a notes pattern")
			}
		}
	}
	if isModeledPiano(p, track.Kind) || isModeledKeys(p, track.Kind) {
		for _, step := range pattern.Data {
			if step == nil || step.Tie {
				continue
			}
			notes := step.Notes
			if len(notes) == 0 {
				notes = []int{int(step.Note)}
			}
			for _, note := range notes {
				if note+int(pattern.Transpose) < 21 || note+int(pattern.Transpose) > 108 {
					return fmt.Errorf("track %s pattern %s: keyboard notes must be MIDI 21 to 108", track.ID, pattern.ID)
				}
			}
		}
	}
	return nil
}

// kitVoiceCount counts the voices an authored kit track allocates: one for each
// lane that is not a sampler lane, and the whole voice pool of each distinct
// sampler, because the lanes that name one sampler share one instrument.
func kitVoiceCount(p *Project, kit Kit) int {
	declared := p.SamplerPackSet()
	voices := map[string]int{}
	for _, sampler := range p.Samplers {
		voices[sampler.Name] = sampler.Voices
	}
	count := 0
	pools := map[string]bool{}
	for _, target := range kit.Lanes {
		if name, _, ok := isSamplerTarget(target, declared); ok && declared[name] {
			if !pools[name] {
				pools[name] = true
				count += voices[name]
			}
			continue
		}
		count++
	}
	return count
}
