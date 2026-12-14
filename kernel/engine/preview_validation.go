package engine

import (
	"math"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/graph"
	"m31labs.dev/cicada/kernel/voice/drum"
)

// PreviewParamValidator holds detached validation context for prepared drums.
// Other track controls use the registry's float32 bounds directly.
type PreviewParamValidator struct {
	drums       bool
	ampValid    bool
	chorusValid bool
	eqValid     bool
	driveValid  bool
	insertParamValidator
	targets [drum.LaneCount]drum.Params
	lanes   [drum.LaneCount]drum.LiveParamValidator
}

// PreviewParamValidator must be captured before the engine starts rendering.
// Hosts may then validate previews without reading the playing engine.
func (e *Engine) PreviewParamValidator(track int) PreviewParamValidator {
	var validator PreviewParamValidator
	if track < 0 || track >= e.tracks {
		return validator
	}
	v := &e.voices[track]
	if v.drums != nil {
		validator = preparedDrumParamValidator(v.drums)
		validator.targets = v.drumTargets
	}
	validator.ampValid = v.chain.hasAmp()
	if chorusEnabled {
		_, validator.chorusValid = v.chain.chorusParams()
	}
	if serialChainLiveEnabled {
		validator.eqValid = v.chain.hasEQ()
		validator.driveValid = v.chain.hasDrive()
	}
	if insertParamsEnabled {
		validator.setInsertValid(v.chain, nil)
	}
	return validator
}

// PrepareParamValidators prepares detached command validation before playback.
// It uses the same kit preparation as Engine, including remapped recipes.
// Callers retain the result, not the temporary kits or any playing engine.
func PrepareParamValidators(cfg *Config) ([MaxTracks]PreviewParamValidator, error) {
	var validators [MaxTracks]PreviewParamValidator
	if cfg == nil || cfg.Tracks < 1 || cfg.Tracks > len(validators) {
		return validators, engineError("parameter validation track count is out of range")
	}
	for track := 0; track < cfg.Tracks; track++ {
		spec := &cfg.Track[track]
		count := 0
		for _, stage := range spec.InsertChain {
			if stage.Kind == TrackEffectAmpCab {
				count++
			}
		}
		if cfg.Track[track].Kind == VoiceDrums {
			kit, _, err := prepareDrumKit(&cfg.Track[track], cfg.SampleRate, cfg.Seed, true)
			if err != nil {
				return validators, err
			}
			validators[track] = preparedDrumParamValidator(kit)
		}
		validators[track].ampValid = count == 1
		if chorusEnabled {
			validators[track].chorusValid = ChorusControlFits(spec)
		}
		if serialChainLiveEnabled {
			validators[track].eqValid = EqControlFits(spec)
			validators[track].driveValid = DriveControlFits(spec)
		}
		if insertParamsEnabled {
			validators[track].setInsertValid(nil, spec)
		}
	}
	return validators, nil
}

// diagUint renders a small unsigned diagnostic number without importing
// fmt/strconv into the kernel. Cold paths only.
func diagUint(v uint64) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	for i := len(buf); v > 0; {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
		if v == 0 {
			return string(buf[i:])
		}
	}
	return "0"
}

// samplerLaneError wraps a sampler-lane preparation failure with the kit
// binding: lane name, sampler ID, note and source manifest. Cold path only.
func samplerLaneError(lane drum.Lane, binding *KitLaneBinding, err error) error {
	name := binding.Sampler
	manifest := ""
	if binding.Pack != nil {
		if name == "" {
			name = binding.Pack.SamplerName
		}
		manifest = binding.Pack.ManifestPath
	}
	if name == "" {
		name = "unknown sampler"
	}
	if manifest == "" {
		manifest = "unknown manifest"
	}
	laneName := "unknown lane"
	if lane < drum.LaneCount {
		laneName = drum.Names[lane]
	}
	return engineError("sampler kit lane " + laneName + " (sampler \"" + name + "\", manifest \"" + manifest +
		"\") note " + diagUint(uint64(binding.SampleNote)) + ": " + err.Error())
}

func preparedDrumParamValidator(kit *drum.Kit) PreviewParamValidator {
	validator := PreviewParamValidator{drums: true}
	for lane := drum.Lane(0); lane < drum.LaneCount; lane++ {
		validator.targets[lane] = kit.Params(lane)
		validator.lanes[lane] = kit.LiveParamValidator(lane)
	}
	return validator
}

// Validate checks command bounds and the prepared recipe using OpSetParam's
// value conversion. Callers must first resolve track voice applicability.
// Errors are static values; this also runs on the render thread.
func (v *PreviewParamValidator) Validate(id kernel.ParamID, value float32) error {
	spec, _ := kernel.Param(id)
	// The shared registry gate, with this layer's wording per failure.
	switch kernel.ValidateParamValue(id, value) {
	case kernel.ParamUnknown, kernel.ParamNotLive:
		return engineError("parameter is unknown or not live")
	case kernel.ParamNotFinite, kernel.ParamOutOfRange:
		return engineError("parameter value is out of range")
	case kernel.ParamNotToggle:
		return engineError("toggle parameter must be zero or one")
	case kernel.ParamNotWhole:
		return engineError("parameter must be a whole number")
	}
	off := kernel.ParamValueOff(spec, value)
	if id >= kernel.ParamAmpDrive && id <= kernel.ParamAmpOutput && !v.ampValid {
		return engineError("amp controls require exactly one amp insert")
	}
	if chorusEnabled && id >= kernel.ParamChorusRate && id <= kernel.ParamChorusMix && !v.chorusValid {
		return engineError("chorus controls require exactly one chorus insert")
	}
	if serialChainLiveEnabled && id >= kernel.ParamTrackEqFrequency && id <= kernel.ParamTrackEqGain && !v.eqValid {
		return engineError("eq controls require exactly one eq insert")
	}
	if serialChainLiveEnabled && id >= kernel.ParamTrackDriveGain && id <= kernel.ParamTrackDriveMix && !v.driveValid {
		return engineError("drive controls require exactly one drive insert")
	}
	if insertParamsEnabled {
		if err := v.insertError(id, value); err != nil {
			return err
		}
	}

	lane, control, ok := drumParamControl(id)
	if !ok {
		return nil
	}
	if !v.drums {
		return engineError("drum control requires a drum track")
	}
	params := drumParamValue(v.targets[lane], control, value, off)
	return v.lanes[lane].Validate(params)
}

// prepareDrumKit is the single cold preparation path for render voices and
// detached parameter validation. It preserves the effective lane parameters.
// prepareDrumKit builds one track's kit. A sampler lane needs its loaded pack
// unless unloaded is set, which parameter validation uses before the host has
// attached packs; that lane stays silent because validation plays nothing.
func prepareDrumKit(spec *TrackConfig, sampleRate int, seed uint32, unloaded bool) (*drum.Kit, int, error) {
	kit, err := drum.New(sampleRate, seed)
	if err != nil {
		return nil, 0, err
	}
	voices := 0
	// One bank per distinct pack in this kit; a kit has at most LaneCount lanes.
	var banks [drum.LaneCount]struct {
		pack *PackFactory
		bank *drum.SamplerBank
	}
	bankCount := 0
	for lane := drum.Lane(0); lane < drum.LaneCount; lane++ {
		if spec.Kit != nil {
			binding := &spec.Kit[lane]
			switch binding.Kind {
			case KitLaneOff:
				err = kit.Disable(lane)
			case KitLaneBuiltin:
				err = kit.SetRecipe(lane, binding.Recipe)
			case KitLaneGraph:
				if graph.HasLFO(&binding.Program) {
					return nil, 0, engineError("graph LFO is not supported inside drum kits")
				}
				err = kit.SetGraphFromProgram(lane, &binding.Program)
				if err == nil && (binding.GraphLevelSet || binding.GraphPan != 0) {
					p := kit.Params(lane)
					if binding.GraphLevelSet {
						p.LevelDB = binding.GraphLevelDB
					}
					p.Pan = binding.GraphPan
					err = kit.SetParams(lane, p)
				}
			case KitLaneBattery:
				if !bandVoicesEnabled {
					return nil, 0, engineError("unknown kit lane kind")
				}
				err = kit.BindBattery(lane, binding.BatteryRole, binding.BatteryLevelDB, binding.BatteryPan, binding.BatteryRollEnabled)
			case KitLaneModeled:
				err = kit.SetModeled(lane, binding.Model, binding.ModelParams, binding.ModelLevelDB, binding.ModelPan)
			case KitLaneSampler:
				if !kitSamplerEnabled {
					return nil, 0, engineError("sampler kit lanes are not available in portable kernels")
				}
				if binding.Pack == nil {
					if !unloaded {
						return nil, 0, engineError("sampler kit lane has no loaded pack")
					}
					err = kit.Disable(lane)
					break
				}
				var bank *drum.SamplerBank
				for i := 0; i < bankCount; i++ {
					if banks[i].pack == binding.Pack {
						bank = banks[i].bank
					}
				}
				if bank == nil {
					bank, err = binding.Pack.NewSamplerBank(sampleRate)
					if err != nil {
						return nil, 0, samplerLaneError(lane, binding, err)
					}
					banks[bankCount].pack, banks[bankCount].bank = binding.Pack, bank
					bankCount++
					// Each distinct bank owns an instrument with the sampler's whole voice pool.
					voices += binding.Pack.VoiceCount()
				}
				if bank.SamplerName == "" {
					bank.SamplerName = binding.Sampler
				}
				if bank.ManifestPath == "" {
					bank.ManifestPath = binding.Pack.ManifestPath
				}
				err = kit.SetSampler(lane, bank, binding.SampleNote, binding.SampleLevelDB, binding.SamplePan)
				if err != nil {
					err = samplerLaneError(lane, binding, err)
				}
			default:
				return nil, 0, engineError("unknown kit lane kind")
			}
			if binding.Kind != KitLaneOff && binding.Kind != KitLaneSampler {
				voices++
			}
		} else if lane >= drum.LT && spec.Drums[lane] == (drum.Params{}) {
			// Zero params leave added lanes off. Legacy lanes retain their defaults.
			err = kit.Disable(lane)
		} else {
			voices++
			if spec.Drums[lane] != (drum.Params{}) {
				err = kit.SetParams(lane, spec.Drums[lane])
			}
		}
		if err != nil {
			return nil, 0, err
		}
	}
	return kit, voices, nil
}

// CommittedValue reports the prepared kit's effective value in registry units.
// Recipe remapping and modeled level/pan can differ from descriptor defaults.
func (v *PreviewParamValidator) CommittedValue(id kernel.ParamID) (float64, bool) {
	lane, control, ok := drumParamControl(id)
	if !ok || !v.drums {
		return 0, false
	}
	params := v.targets[lane]
	switch control {
	case drumTune:
		return params.Tune, true
	case drumDecay:
		return params.Decay * 1000, true
	case drumLevel:
		if params.LevelDB == -1000 {
			return math.Inf(-1), true
		}
		return params.LevelDB, true
	case drumPan:
		return params.Pan, true
	}
	return 0, false
}

func drumParamValue(params drum.Params, control drumParamField, value float32, off bool) drum.Params {
	switch control {
	case drumTune:
		params.Tune = float64(value)
	case drumDecay:
		params.Decay = float64(value) / 1000
	case drumLevel:
		params.LevelDB = float64(value)
		if off {
			params.LevelDB = -1000
		}
	case drumPan:
		params.Pan = float64(value)
	}
	return params
}
