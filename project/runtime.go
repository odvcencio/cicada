package project

import (
	"fmt"
	"math"
	"slices"

	"m31labs.dev/cicada/instrument"
	"m31labs.dev/cicada/internal/applycount"
	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/dsp/granular"
	"m31labs.dev/cicada/kernel/dsp/wavetable"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/fx/tape"
	"m31labs.dev/cicada/kernel/graph"
	"m31labs.dev/cicada/kernel/limits"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/spatial"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/kernel/voice/modal"
	"m31labs.dev/cicada/kernel/voice/piano"
	"m31labs.dev/cicada/notation"
)

// CompileEngine lowers a validated semantic project into immutable engine
// configuration. Compilation happens outside the audio callback; New copies
// every pattern and arrangement table before playback.
func CompileEngine(p *Project, sampleRate, maxBlock int) (engine.Config, error) {
	return compileEngine(p, sampleRate, maxBlock, nil, nil, compilePlayback)
}

// CompileEngineWithAssets accepts immutable decoded PCM prepared by the host.
func CompileEngineWithAssets(p *Project, sampleRate, maxBlock int, assets []engine.AudioAsset) (engine.Config, error) {
	return compileEngine(p, sampleRate, maxBlock, assets, nil, compilePlayback)
}

// CompilePortableEngine plans effect storage before constructing portable DSP.
func CompilePortableEngine(p *Project, sampleRate, maxBlock int) (engine.Config, error) {
	return compileEngine(p, sampleRate, maxBlock, nil, nil, compilePortable)
}

// CompilePortableEngineWithAssets is the resident-audio portable variant.
func CompilePortableEngineWithAssets(p *Project, sampleRate, maxBlock int, assets []engine.AudioAsset) (engine.Config, error) {
	return compileEngine(p, sampleRate, maxBlock, assets, nil, compilePortable)
}

// CompileEnginePrepared accepts host-verified immutable native audio factories.
func CompileEnginePrepared(p *Project, sampleRate, maxBlock int, prepared []engine.StereoVoiceFactory) (engine.Config, error) {
	return compileEngine(p, sampleRate, maxBlock, nil, prepared, compilePlayback)
}

type engineCompilePurpose uint8

const (
	compilePlayback engineCompilePurpose = iota
	compileNotes
	compilePortable
)

// Band/acoustic substrate descriptors are ordinary authored instrument
// parameters (see bandInstrumentSpec). They need no grammar or params.json
// entry: an instrument declares e.g. `param band_section = 1`, and a track
// may override it. Descriptor names that are not also graph parameters are
// consumed here and never reach instrument lowering.
var bandDescriptorParams = map[string]bool{
	"band_section": true, "band_desks": true, "band_spread": true,
	"band_rho": true, "band_rank": true, "band_dynamic": true,
	"band_stage": true, "acoustic_mode": true, "acoustic_release": true,
}

func isBandDescriptorParam(name string) bool { return bandDescriptorParams[name] }

func projectInstrument(p *Project, id string) (Instrument, bool) {
	if p == nil {
		return Instrument{}, false
	}
	for _, inst := range p.Instruments {
		if inst.ID == id {
			return inst, true
		}
	}
	return Instrument{}, false
}

// descriptorValue resolves a band/acoustic descriptor: a track override
// wins over the instrument parameter default.
func descriptorValue(inst Instrument, trackParams map[string]Value, name string) (float64, bool, error) {
	if value, ok := trackParams[name]; ok {
		if value.Number == nil || value.Text != "" || !finite(*value.Number) {
			return 0, true, fmt.Errorf("instrument %s parameter %s requires a finite number", inst.ID, name)
		}
		return *value.Number, true, nil
	}
	for _, param := range inst.Params {
		if param.ID == name {
			if !finite(param.Default) {
				return 0, true, fmt.Errorf("instrument %s parameter %s requires a finite number", inst.ID, name)
			}
			return param.Default, true, nil
		}
	}
	return 0, false, nil
}

func descriptorInt(inst Instrument, trackParams map[string]Value, name string, fallback int64) (int64, error) {
	value, present, err := descriptorValue(inst, trackParams, name)
	if err != nil || !present {
		return fallback, err
	}
	if value != math.Trunc(value) {
		return 0, fmt.Errorf("instrument %s parameter %s must be an integer, got %v", inst.ID, name, value)
	}
	return int64(value), nil
}

func descriptorFloat(inst Instrument, trackParams map[string]Value, name string, fallback float64) (float64, error) {
	value, present, err := descriptorValue(inst, trackParams, name)
	if err != nil || !present {
		return fallback, err
	}
	return value, nil
}

// bandInstrumentSpec maps the band_section descriptor (and its optional
// companions) to a native band voice. Sections 1..4 are brass profiles
// trumpet/mellophone/trombone/sousaphone; 5 is the band chimes. Without a
// band_section descriptor the instrument is not a band instrument.
func bandInstrumentSpec(inst Instrument, trackParams map[string]Value) (kind engine.VoiceKind, brass *engine.BrassSectionConfig, isBand bool, err error) {
	sectionValue, present, err := descriptorValue(inst, trackParams, "band_section")
	if err != nil {
		return 0, nil, false, err
	}
	if !present {
		return 0, nil, false, nil
	}
	if sectionValue != math.Trunc(sectionValue) || sectionValue < 1 || sectionValue > 11 {
		return 0, nil, false, fmt.Errorf("instrument %s band_section must be an integer 1..11, got %v", inst.ID, sectionValue)
	}
	section := int64(sectionValue)
	defaultRank := map[int64]uint8{
		1: 0, 2: 1, 3: 2, 4: 2, 5: 3,
		6: 0, 7: 1, 8: 1, 9: 2,
		10: 1, 11: 2,
	}[section]
	desks, err := descriptorInt(inst, trackParams, "band_desks", 4)
	if err != nil {
		return 0, nil, false, err
	}
	if desks < 1 || desks > 8 {
		return 0, nil, false, fmt.Errorf("instrument %s band_desks must be 1..8, got %d", inst.ID, desks)
	}
	rank, err := descriptorInt(inst, trackParams, "band_rank", int64(defaultRank))
	if err != nil {
		return 0, nil, false, err
	}
	if rank < 0 || rank > 3 {
		return 0, nil, false, fmt.Errorf("instrument %s band_rank must be 0..3, got %d", inst.ID, rank)
	}
	dynamic, err := descriptorInt(inst, trackParams, "band_dynamic", 1)
	if err != nil {
		return 0, nil, false, err
	}
	if dynamic < 0 || dynamic > 3 {
		return 0, nil, false, fmt.Errorf("instrument %s band_dynamic must be 0..3, got %d", inst.ID, dynamic)
	}
	spread, err := descriptorFloat(inst, trackParams, "band_spread", 0.7)
	if err != nil {
		return 0, nil, false, err
	}
	if spread < 0 || spread > 1 {
		return 0, nil, false, fmt.Errorf("instrument %s band_spread must be 0..1, got %v", inst.ID, spread)
	}
	rho, err := descriptorFloat(inst, trackParams, "band_rho", 0.35)
	if err != nil {
		return 0, nil, false, err
	}
	if rho < 0 || rho > 1 {
		return 0, nil, false, fmt.Errorf("instrument %s band_rho must be 0..1, got %v", inst.ID, rho)
	}
	brass = &engine.BrassSectionConfig{
		Desks: uint8(desks), Spread: float32(spread), CorrelationRho: float32(rho),
		RankGroup: uint8(rank), Dynamic: uint8(dynamic),
	}
	if section == 5 {
		return engine.VoiceBandChimes, brass, true, nil
	}
	switch {
	case section >= 6 && section <= 9:
		brass.Profile = uint8(16 + (section - 6))
	case section == 10 || section == 11:
		brass.Profile = uint8(4 + (section - 10))
	default:
		brass.Profile = uint8(section - 1)
	}
	return engine.VoiceBrassSection, brass, true, nil
}

// isBandInstrument reports whether a track's instrument resolves to a
// native band voice. Invalid descriptors report false here; validation
// surfaces the underlying error.
func isBandInstrument(p *Project, track Track) bool {
	inst, ok := projectInstrument(p, track.Kind)
	if !ok {
		return false
	}
	_, _, isBand, err := bandInstrumentSpec(inst, track.Params)
	return err == nil && isBand
}

// acousticInstrumentSpec resolves the acoustic_mode / acoustic_release
// descriptors for an ordinary graph instrument.
func acousticInstrumentSpec(inst Instrument, trackParams map[string]Value) (enabled bool, releaseMS float32, hasRelease bool, err error) {
	mode, present, err := descriptorValue(inst, trackParams, "acoustic_mode")
	if err != nil {
		return false, 0, false, err
	}
	release, releasePresent, err := descriptorValue(inst, trackParams, "acoustic_release")
	if err != nil {
		return false, 0, false, err
	}
	if releasePresent {
		if release < 0 {
			return false, 0, false, fmt.Errorf("instrument %s acoustic_release must be >= 0, got %v", inst.ID, release)
		}
		releaseMS, hasRelease = float32(release), true
	}
	return present && mode > 0, releaseMS, hasRelease, nil
}

// bandStageMode reports 0 when no band_stage > 0 is requested, 1 for the
// stadium marching band stage, and 2 for the symphonic concert hall stage.
func bandStageMode(inst Instrument, trackParams map[string]Value) int {
	value, present, err := descriptorValue(inst, trackParams, "band_stage")
	if err != nil || !present || value <= 0 {
		return 0
	}
	if value >= 2 {
		return 2
	}
	return 1
}

// bandStageRequested reports an explicit band_stage > 0 descriptor on the
// instrument or track; without one BandStage stays nil and the plain mix
// path is bit-identical.
func bandStageRequested(inst Instrument, trackParams map[string]Value) bool {
	return bandStageMode(inst, trackParams) > 0
}

func defaultBandStageConfig() *engine.BandStageConfig {
	return &engine.BandStageConfig{
		Enabled: true,
		Seats:   spatial.DefaultBandSeats(),
		Field:   spatial.DefaultBandFieldConfig(),
	}
}

func bandStageConfigFor(mode int) *engine.BandStageConfig {
	if mode == 2 {
		return &engine.BandStageConfig{
			Enabled: true,
			Seats:   spatial.DefaultOrchestraSeats(),
			Field:   spatial.DefaultConcertHallConfig(),
		}
	}
	return defaultBandStageConfig()
}

func compileEngine(p *Project, sampleRate, maxBlock int, assets []engine.AudioAsset, prepared []engine.StereoVoiceFactory, purpose engineCompilePurpose) (engine.Config, error) {
	return compileEngineWith(p, sampleRate, maxBlock, assets, prepared, purpose, engineInputs{})
}

// engineInputs is what a caller of compileEngineWith already has.
type engineInputs struct {
	// validated says that ValidateProject accepted p and p has not changed
	// since, so the engine build does not validate it again.
	validated bool
	// instruments, when not nil, compiles each instrument once per declared
	// value.
	instruments *instrumentCache
}

func compileEngineWith(p *Project, sampleRate, maxBlock int, assets []engine.AudioAsset, prepared []engine.StereoVoiceFactory, purpose engineCompilePurpose, in engineInputs) (engine.Config, error) {
	if applycount.Enabled {
		applycount.EngineBuild()
	}
	var cfg engine.Config
	if !in.validated {
		if err := validateProject(p, in.instruments); err != nil {
			return cfg, err
		}
	}
	// The project ValidateProject has now accepted; CompileSchedule need not
	// validate it again unless p is replaced by a changed copy below.
	validated := p
	if purpose != compileNotes && p.NeedsSampleEngine() && len(prepared) != len(p.Tracks) && len(assets) != len(p.Assets) {
		return cfg, fmt.Errorf("CICADA-UNSUPPORTED: audio clips require prepared assets")
	}
	if purpose == compilePortable && p.Master != nil && len(p.Master.Mixer.Inserts) != 0 {
		for _, effect := range p.Effects {
			if semanticEffectKind(effect) == "chorus" && TrackHasInsert(p, effect.ID) {
				return cfg, fmt.Errorf("CICADA-UNSUPPORTED: portable chorus cannot account for a prepared master effect")
			}
		}
	}
	if len(prepared) == len(p.Tracks) && p.HasAudio() {
		copy := *p
		copy.Tracks = slices.Clone(p.Tracks)
		for i, track := range copy.Tracks {
			if p.Edition == 2 && track.Kind == "audio" {
				var err error
				copy.Tracks[i].Slots, err = ClipSlots(p, track)
				if err != nil {
					return cfg, err
				}
			}
		}
		p = &copy
	}
	if len(p.Scenes) > 1<<16 || len(p.Song) > 1<<16 {
		return cfg, fmt.Errorf("arrangement exceeds the kernel index range")
	}
	cfg = engine.Config{
		SampleRate: sampleRate, MaxBlock: maxBlock, Tracks: len(p.Tracks), MaxVoices: 32,
		BPMMilli: int64(p.TempoMilli), Seed: p.Seed,
		Patterns: make([]engine.PatternBank, len(p.Tracks)),
		Scenes:   make([]engine.Scene, len(p.Scenes)),
		Song:     make([]engine.SongEntry, len(p.Song)),
	}
	cfg.Assets = assets
	clipIndex := map[string]uint16{}
	assetIndex := map[string]uint16{}
	for i, a := range p.Assets {
		assetIndex[a.Name] = uint16(i)
	}
	for i, c := range p.Clips {
		clipIndex[c.Name] = uint16(i)
	}
	if len(assets) > 0 {
		// The clip table is the project's clip plan: declared clips, then
		// one entry for each placement gain or offset (clip_plan.go).
		plan, err := ClipPlan(p)
		if err != nil {
			return cfg, err
		}
		for _, c := range plan {
			clip := engine.ClipConfig{Asset: assetIndex[c.Asset], StartFrame: c.StartFrame, EndFrame: c.EndFrame, FadeInFrames: c.FadeInFrames, FadeOutFrames: c.FadeOutFrames, GainDB: c.GainDB}
			engine.SetClipFadeShapes(&clip, c.FadeInShape, c.FadeOutShape)
			cfg.Clips = append(cfg.Clips, clip)
		}
	} else if field := UsesClipSettings(p); field != "" && len(prepared) > 0 {
		return cfg, fmt.Errorf("CICADA-UNSUPPORTED: %s needs the clip table, which this host does not build", field)
	}
	patterns := make(map[string]Pattern, len(p.Patterns))
	for _, pattern := range p.Patterns {
		patterns[pattern.ID] = pattern
	}
	// feelShift starts every step pattern late so that no nudge is negative.
	feelShift := feelBase(p)
	feelOn := false
	for _, pattern := range p.Patterns {
		feelOn = feelOn || patternHasFeel(pattern)
	}
	programs := make(map[string]*instrument.Program, len(p.Instruments))
	modulators := make(map[string]int, len(p.Modulators))
	for i, source := range p.Modulators {
		modulators[source.ID] = i
	}
	instrumentGlides := make(map[string]*float64, len(p.Instruments))
	for _, inst := range p.Instruments {
		instrumentGlides[inst.ID] = inst.GlideMS
		program, err := in.instruments.compile(inst)
		if err != nil {
			return cfg, fmt.Errorf("instrument %s: %w", inst.ID, err)
		}
		programs[inst.ID] = program
	}
	kits := make(map[string]Kit, len(p.Kits))
	for _, kit := range p.Kits {
		kits[kit.ID] = kit
	}
	effectsByID := make(map[string]Effect, len(p.Effects))
	var delayParams *fx.DelayParams
	var delayStudio *fx.DelayStudioParams
	var tapeParams *tape.Params
	var reverbParams *fx.ReverbParams
	// returnSlots maps each reverb to its slot: the first declared reverb is
	// slot B (ReverbB); later ones take slots C to H in declaration order.
	returnSlots := map[string]uint8{}
	var routing engine.RoutingConfig
	var compParams *fx.CompParams
	var compStudio *fx.CompStudioParams
	var compSidechain string
	for _, effect := range p.Effects {
		effectsByID[effect.ID] = effect
		if MasterHasInsert(p, effect.ID) {
			continue
		}
		kind := semanticEffectKind(effect)
		if (kind == "delay" || kind == "tape" || kind == "reverb") && isInlineInsert(p, effect.ID) {
			continue
		}
		if kind == "delay" {
			params, err := DelayParamsFromValues(effect.Params)
			if err != nil {
				return cfg, err
			}
			studio, err := DelayStudioFromValues(effect.Params)
			if err != nil {
				return cfg, err
			}
			delayParams, delayStudio = &params, studio
		} else if kind == "tape" {
			params, err := TapeParamsFromValues(effect.Params)
			if err != nil {
				return cfg, err
			}
			tapeParams = &params
		} else if kind == "reverb" {
			params, err := ReverbParamsFromValues(effect.Params)
			if err != nil {
				return cfg, err
			}
			if reverbParams == nil {
				reverbParams = &params
				returnSlots[effect.ID] = 1
			} else {
				slot := uint8(2 + len(routing.Returns))
				routing.Returns = append(routing.Returns, engine.ReturnConfig{Name: effect.ID, Slot: slot, Reverb: &params})
				returnSlots[effect.ID] = slot
			}
		} else if kind == "comp" && (!trackHasInsert(p, effect.ID) && !groupBusHasInsert(p, effect.ID) || musicHasInsert(p, effect.ID)) {
			params, sidechain, err := CompSpecFromValues(effect.Params)
			if err != nil {
				return cfg, err
			}
			studio, err := CompStudioFromValues(effect.Params)
			if err != nil {
				return cfg, err
			}
			if err := CompMusicLimitError(p, effect); err != nil {
				return cfg, err
			}
			compParams, compStudio, compSidechain = &params, studio, sidechain
		}
	}
	var masterErr error
	cfg.MasterProcessor, masterErr = PrepareMaster(p, sampleRate)
	if masterErr != nil {
		return cfg, masterErr
	}
	if p.Master != nil {
		for _, name := range p.Master.Mixer.Inserts {
			if effect, ok := effectsByID[name]; ok && semanticEffectKind(effect) == "limiter" {
				if limStudio, err := LimiterStudioFromValues(effect.Params); err != nil {
					return cfg, err
				} else if limStudio != nil {
					cfg.MasterLimiterStudio = limStudio
				}
			}
		}
	}
	cfg.CompMusic = compParams
	cfg.CompMusicStudio = compStudio
	cfg.DelayA = delayParams
	cfg.DelayAStudio = delayStudio
	cfg.TapeA = tapeParams
	cfg.ReverbB = reverbParams
	trackIndex := make(map[string]int, len(p.Tracks))
	for ti, track := range p.Tracks {
		trackIndex[track.ID] = ti
	}
	if _, err := ValidateGroupBusDAG(p.Buses); err != nil {
		return cfg, err
	}
	groupBusIndex := make(map[string]uint8, len(p.Buses))
	for _, bus := range p.Buses {
		if bus.ID != "music" && bus.ID != "sfx" {
			groupBusIndex[bus.ID] = uint8(len(groupBusIndex) + 1)
		}
	}
	for _, bus := range p.Buses {
		switch bus.ID {
		case "music":
			cfg.MusicBusMute, cfg.MusicBusSolo = bus.Mixer.Mute, bus.Mixer.Solo
		case "sfx":
			cfg.SFXBusMute, cfg.SFXBusSolo = bus.Mixer.Mute, bus.Mixer.Solo
		default:
			var outGroupBus uint8
			if bus.Mixer.Out != nil {
				outGroupBus = groupBusIndex[*bus.Mixer.Out]
			}
			gb := engine.GroupBusConfig{
				Name:        bus.ID,
				GainDB:      bus.Mixer.GainDB,
				GainSet:     true,
				Off:         busLevelOff(bus),
				Mute:        bus.Mixer.Mute && !busLevelOff(bus),
				Pan:         bus.Mixer.Pan,
				OutMaster:   GroupBusRootOut(p.Buses, bus.ID) == "master",
				OutGroupBus: outGroupBus,
				SendA:       bus.Mixer.SendA,
				SendB:       bus.Mixer.SendB,
				SendAPre:    bus.Mixer.SendPre,
				SendBPre:    bus.Mixer.SendPre,
			}
			for _, send := range bus.Mixer.Sends {
				if target := groupBusIndex[send.To]; target > 0 && send.Level.Number != nil {
					for len(routing.BusBusSends) <= len(cfg.GroupBuses) {
						routing.BusBusSends = append(routing.BusBusSends, nil)
					}
					routing.BusBusSends[len(cfg.GroupBuses)] = append(routing.BusBusSends[len(cfg.GroupBuses)],
						engine.BusSendConfig{Bus: target, Gain: sendGainLinear(send), Pre: send.Tap == "pre"})
					continue
				}
				effect, ok := effectsByID[send.To]
				if !ok || send.Level.Number == nil {
					continue
				}
				gain := *send.Level.Number
				if send.Level.Unit == "db" {
					gain = paramdefs.SendGainFromDB(gain)
				}
				switch semanticEffectKind(effect) {
				case "delay", "tape":
					gb.SendA = gain
					gb.SendAPre = send.Tap == "pre"
				case "reverb":
					if slot := returnSlots[send.To]; slot >= 2 {
						gb.ExtraSends = append(gb.ExtraSends, engine.SendConfig{Slot: slot, Gain: gain, Pre: send.Tap == "pre"})
						continue
					}
					gb.SendB = gain
					gb.SendBPre = send.Tap == "pre"
				}
			}
			for _, name := range mixerInsertIDs(bus.Mixer) {
				effect := effectsByID[name]
				stage, sc, err := compileTrackEffectWithSidechain(effect, sampleRate)
				if err != nil {
					return cfg, fmt.Errorf("bus %s effect %s: %w", bus.ID, name, err)
				}
				if sc != "" {
					scIdx, ok := trackIndex[sc]
					if !ok {
						return cfg, fmt.Errorf("bus %s effect %s: unknown sidechain track %s", bus.ID, name, sc)
					}
					stage.SidechainTrack = scIdx + 1
				}
				gb.InsertChain = append(gb.InsertChain, stage)
			}
			cfg.GroupBuses = append(cfg.GroupBuses, gb)
			groupBusIndex[bus.ID] = uint8(len(cfg.GroupBuses))
		}
	}
	if p.Master != nil {
		cfg.MasterMute = p.Master.Mixer.Mute
		cfg.MasterSolo = p.Master.Mixer.Solo
		if p.Master.Mixer.Level != nil && p.Master.Mixer.Level.Number != nil && p.Master.Mixer.Level.Unit == "db" {
			cfg.MasterGainDB = *p.Master.Mixer.Level.Number
			cfg.MasterLevelDB = cfg.MasterGainDB // the part a live master level moves
		}
	}
	if compSidechain == "sfx" {
		cfg.CompSidechainTrack = engine.SFXSidechain
	} else if compSidechain != "" && compSidechain != "music" {
		for index, track := range p.Tracks {
			if track.ID == compSidechain {
				cfg.CompSidechainTrack = index + 1
				break
			}
		}
	}
	// paramNodes holds, per authored-instrument track, the graph node of each
	// declared parameter in declaration order.
	paramNodes := make([][]int, len(p.Tracks))
	for ti, track := range p.Tracks {
		config := &cfg.Track[ti]
		config.GainDB, config.GainSet, config.Pan = track.Mixer.GainDB, true, track.Mixer.Pan
		config.Mute, config.Solo = track.Mixer.Mute, track.Mixer.Solo
		config.SendA, config.SendB, config.SendPre = track.Mixer.SendA, track.Mixer.SendB, track.Mixer.SendPre
		for _, send := range track.Mixer.Sends {
			if target := groupBusIndex[send.To]; target > 0 && send.Level.Number != nil {
				for len(routing.TrackBusSends) <= ti {
					routing.TrackBusSends = append(routing.TrackBusSends, nil)
				}
				routing.TrackBusSends[ti] = append(routing.TrackBusSends[ti],
					engine.BusSendConfig{Bus: target, Gain: sendGainLinear(send), Pre: send.Tap == "pre"})
				continue
			}
			effect, ok := effectsByID[send.To]
			if !ok || send.Level.Number == nil {
				continue
			}
			gain := *send.Level.Number
			if send.Level.Unit == "db" {
				gain = paramdefs.SendGainFromDB(gain)
			}
			switch semanticEffectKind(effect) {
			case "delay", "tape":
				config.SendA = gain
				config.SendAPre = send.Tap == "pre"
			case "reverb":
				if slot := returnSlots[send.To]; slot >= 2 {
					for len(routing.TrackSends) <= ti {
						routing.TrackSends = append(routing.TrackSends, nil)
					}
					routing.TrackSends[ti] = append(routing.TrackSends[ti], engine.SendConfig{Slot: slot, Gain: gain, Pre: send.Tap == "pre"})
					continue
				}
				config.SendB = gain
				config.SendBPre = send.Tap == "pre"
			}
		}
		if track.Mixer.HasStrip() {
			trim, invert, stereo, panLeft, panRight := track.Mixer.StripSettings()
			if !config.SetStrip(trim, invert, stereo, panLeft, panRight) {
				return cfg, fmt.Errorf("track %s: this build has no channel strip (trim, polarity, stereo mode)", track.ID)
			}
		}
		config.BusSFX = track.Mixer.Bus == "sfx"
		config.GroupBus = groupBusIndex[track.Mixer.Bus]
		inserts := track.Mixer.Inserts
		if len(inserts) == 0 && track.Mixer.Insert != "none" {
			inserts = []string{track.Mixer.Insert}
		}
		for _, name := range inserts {
			effect := effectsByID[name]
			stage, sc, err := compileTrackEffectWithSidechain(effect, sampleRate)
			if err != nil {
				return cfg, fmt.Errorf("track %s effect %s: %w", track.ID, name, err)
			}
			if sc != "" {
				scIdx, ok := trackIndex[sc]
				if !ok {
					return cfg, fmt.Errorf("track %s effect %s: unknown sidechain track %s", track.ID, name, sc)
				}
				stage.SidechainTrack = scIdx + 1
			}
			if len(inserts) == 1 && stage.Kind == engine.TrackEffectDrive {
				config.InsertDrive = stage.Drive
				config.DriveStudio = stage.DriveStudio
			} else {
				config.InsertChain = append(config.InsertChain, stage)
			}
		}
		if len(prepared) == len(p.Tracks) && prepared[ti] != nil {
			config.Kind, config.Prepared = engine.VoicePrepared, prepared[ti]
			config.PreparedClip = p.Edition == 2 && track.Kind == "audio"
		} else {
			kind := track.Kind
			if kind == "piano" && !isModeledPiano(p, kind) ||
				kind == "bowed" && !isBuiltinBowed(p, kind) ||
				kind == "brass" && !isBuiltinBrass(p, kind) ||
				kind == "bass" && !isBuiltinBass(p, kind) ||
				kind == "pluck" && !isBuiltinPluck(p, kind) ||
				kind == "choir" && !isBuiltinChoir(p, kind) ||
				kind == "wind" && !isBuiltinWind(p, kind) ||
				kind == "orch" && !isBuiltinOrch(p, kind) ||
				kind == "handperc" && !isBuiltinHandPerc(p, kind) ||
				kind == "analog" && !isBuiltinAnalog(p, kind) ||
				kind == "solo" && !isBuiltinSolo(p, kind) ||
				kind == "audio" && p.Edition != 2 {
				kind = "declared"
			}
			switch kind {
			case "bowed":
				config.Kind = engine.VoiceBrassSection
				brassCfg, err := BowedConfigFromValues(track.Params)
				if err != nil {
					return cfg, fmt.Errorf("track %s: %w", track.ID, err)
				}
				config.Brass = brassCfg
			case "brass":
				config.Kind = engine.VoiceBrassSection
				brassCfg, err := BrassConfigFromValues(track.Params)
				if err != nil {
					return cfg, fmt.Errorf("track %s: %w", track.ID, err)
				}
				config.Brass = brassCfg
			case "bass":
				config.Kind = engine.VoicePlucked
				params, err := BassParamsFromValues(track.Params)
				if err != nil {
					return cfg, fmt.Errorf("track %s: %w", track.ID, err)
				}
				config.Plucked = &params
			case "pluck":
				config.Kind = engine.VoicePlucked
				params, err := PluckParamsFromValues(track.Params)
				if err != nil {
					return cfg, fmt.Errorf("track %s: %w", track.ID, err)
				}
				config.Plucked = &params
			case "choir":
				config.Kind = engine.VoiceChoir
				params, err := ChoirParamsFromValues(track.Params)
				if err != nil {
					return cfg, fmt.Errorf("track %s: %w", track.ID, err)
				}
				config.Choir = &params
			case "wind":
				config.Kind = engine.VoiceWind
				params, err := WindParamsFromValues(track.Params)
				if err != nil {
					return cfg, fmt.Errorf("track %s: %w", track.ID, err)
				}
				config.Wind = &params
			case "orch":
				config.Kind = engine.VoiceOrch
				params, err := OrchParamsFromValues(track.Params)
				if err != nil {
					return cfg, fmt.Errorf("track %s: %w", track.ID, err)
				}
				config.Orch = &params
			case "handperc":
				config.Kind = engine.VoiceHandPerc
				params, err := HandPercParamsFromValues(track.Params)
				if err != nil {
					return cfg, fmt.Errorf("track %s: %w", track.ID, err)
				}
				config.HandPerc = &params
				cfg.Patterns[ti].Drums = new([16][drum.LaneCount]seq.Pattern)
			case "analog":
				config.Kind = engine.VoiceAnalog
				params, err := AnalogParamsFromValues(track.Params)
				if err != nil {
					return cfg, fmt.Errorf("track %s: %w", track.ID, err)
				}
				config.Analog = &params
			case "solo":
				config.Kind = engine.VoiceSolo
				params, err := SoloParamsFromValues(track.Params)
				if err != nil {
					return cfg, fmt.Errorf("track %s: %w", track.ID, err)
				}
				config.SoloVoice = &params
			case "piano":
				config.Kind = engine.VoicePiano
				sustain, pianoParams, err := PianoParamsFromValues(track.Params)
				if err != nil {
					return cfg, fmt.Errorf("track %s: %w", track.ID, err)
				}
				config.PianoSustain = sustain
				config.Piano = pianoParams
			case "guitar":
				config.Kind, config.Experimental = engine.VoiceGuitar, true
				params, err := guitarParamsFromValues(track.Params)
				if err != nil {
					return cfg, fmt.Errorf("track %s: %w", track.ID, err)
				}
				config.Guitar = params
			case "audio":
				config.Kind = engine.VoiceAudio
			case "wavetable":
				config.Kind = engine.VoiceWavetable
				params, err := wavetableParamsFromValues(track.Params)
				if err != nil {
					return cfg, fmt.Errorf("track %s: %w", track.ID, err)
				}
				config.Wavetable = &params
			case "granular":
				config.Kind = engine.VoiceGranular
				params, err := granularParamsFromValues(track.Params)
				if err != nil {
					return cfg, fmt.Errorf("track %s: %w", track.ID, err)
				}
				studioParams, err := GranularStudioFromValues(track.Params)
				if err != nil {
					return cfg, fmt.Errorf("track %s: %w", track.ID, err)
				}
				config.Granular = &params
				config.GranularStudio = studioParams
			case "acid":
				config.Kind = engine.VoiceAcid
				params, err := acidParamsFromValues(track.Params)
				if err != nil {
					return cfg, fmt.Errorf("track %s: %w", track.ID, err)
				}
				config.Acid = params
				config.Vibrato, err = trackVibratoSettings(nil, track.Params, nil)
				if err != nil {
					return cfg, fmt.Errorf("track %s: %w", track.ID, err)
				}
			case "drums":
				config.Kind = engine.VoiceDrums
				params, err := drumParamsFromValues(track.Params)
				if err != nil {
					return cfg, fmt.Errorf("track %s: %w", track.ID, err)
				}
				config.Drums = params
				studioDrums, err := drumStudioFromValues(track.Params)
				if err != nil {
					return cfg, fmt.Errorf("track %s: %w", track.ID, err)
				}
				config.DrumStudio = studioDrums
				for lane, enabled := range projectDrumLanes(p, track) {
					if !enabled {
						config.Drums[lane] = drum.Params{}
					}
				}
				cfg.Patterns[ti].Drums = new([16][drum.LaneCount]seq.Pattern)
			default:
				if isModeledKeys(p, kind) {
					config.Kind = engine.VoiceKeys
					spec, err := KeysSpecFromValues(kind, track.Params)
					if err != nil {
						return cfg, fmt.Errorf("track %s: %w", track.ID, err)
					}
					config.Keys = &spec
					break
				}
				if kit, ok := kits[track.Kind]; ok {
					config.Kind = engine.VoiceDrums
					bindings, err := CompileKitTrackWithSamplers(kit, programs, p.SamplerPackSet(), track.Params, sampleRate)
					if err != nil {
						return cfg, fmt.Errorf("track %s: %w", track.ID, err)
					}
					config.Kit = bindings
					cfg.Patterns[ti].Drums = new([16][drum.LaneCount]seq.Pattern)
					break
				}
				for _, sampler := range p.Samplers {
					if sampler.Name == track.Kind {
						config.Kind = engine.VoiceSample
						config.Sample = &engine.SamplerConfig{Asset: assetIndex[sampler.Asset], RootKey: uint8(sampler.RootMIDI), Voices: uint8(sampler.Voices), Loop: sampler.Mode == "loop"}
						break
					}
				}
				if config.Kind == engine.VoiceSample {
					break
				}
				if profile, ok := modal.ParseTrackKind(track.Kind); ok {
					config.Kind, config.Modal = engine.VoiceModal, profile
					sustain, err := ModalSustainFromValues(track.Params)
					if err != nil {
						return cfg, fmt.Errorf("track %s: %w", track.ID, err)
					}
					config.PianoSustain = sustain
					break
				}
				config.Kind = engine.VoiceGraph
				program := programs[track.Kind]
				if program == nil {
					return cfg, fmt.Errorf("track %s has no compiled instrument", track.ID)
				}
				instDecl, _ := projectInstrument(p, track.Kind)
				bandKind, brass, isBand, err := bandInstrumentSpec(instDecl, track.Params)
				if err != nil {
					return cfg, fmt.Errorf("track %s: %w", track.ID, err)
				}
				if isBand {
					// Native band voice: the fallback graph is not lowered
					// into config.Graph. Mixer/insert/send handling above
					// and below is unchanged.
					config.Kind = bandKind
					config.Brass = brass
					if stageMode := bandStageMode(instDecl, track.Params); stageMode > 0 {
						if stageMode == 2 || cfg.BandStage == nil {
							cfg.BandStage = bandStageConfigFor(stageMode)
						}
					}
				} else {
					acousticOn, releaseMS, hasRelease, err := acousticInstrumentSpec(instDecl, track.Params)
					if err != nil {
						return cfg, fmt.Errorf("track %s: %w", track.ID, err)
					}
					effectiveProgram := program
					if acousticOn {
						clone := *program
						clone.AcousticMode = true
						if hasRelease {
							clone.AcousticReleaseMS = releaseMS
						}
						effectiveProgram = &clone
					}
					overrides := map[string]string{}
					for name, value := range track.Params {
						if notation.IsVibratoSetting(name) && !program.HasParameter(name) {
							continue
						}
						if name == "glide" && !program.HasParameter("glide") {
							continue
						}
						if name == "octave" && !program.HasParameter("octave") {
							continue
						}
						if isBandDescriptorParam(name) && !program.HasParameter(name) {
							continue
						}
						literal, err := valueSource(value)
						if err != nil {
							return cfg, fmt.Errorf("track %s parameter %s: %w", track.ID, name, err)
						}
						overrides[name] = literal
					}
					graph, err := instrument.LowerWithModulators(effectiveProgram, overrides, modulators)
					if err != nil {
						return cfg, fmt.Errorf("track %s: %w", track.ID, err)
					}
					if value := instrumentGlides[track.Kind]; value != nil {
						graph.GlideMS = *value
					}
					if value, ok := track.Params["glide"]; ok && !program.HasParameter("glide") {
						graph.GlideMS = *value.Number
					}
					graph.Vibrato, err = trackVibratoSettings(program.Vibrato, track.Params, program)
					if err != nil {
						return cfg, fmt.Errorf("track %s: %w", track.ID, err)
					}
					config.Vibrato = graph.Vibrato
					config.Graph = graph
					for i, node := range program.Nodes {
						if node.Op == "param" {
							paramNodes[ti] = append(paramNodes[ti], i)
						}
					}
					if program.Mode == "poly" {
						if GraphPolyphony(p, track.Kind) == 4 {
							config.Polyphony = 4
						} else {
							config.Kind = engine.VoiceGraphPoly
						}
					}
				}
			}
		}
		for slot, patternID := range track.Slots {
			if config.Kind == engine.VoiceAudio || patternID == nil {
				continue
			}
			if config.PreparedClip {
				cfg.Patterns[ti].Slots[slot] = seq.Pattern{Len: 16, GatePercent: 50, Seed: p.Seed}
				continue
			}
			pattern := patterns[*patternID]
			base, err := kernelPattern(pattern)
			if err != nil {
				return cfg, fmt.Errorf("pattern %s: %w", pattern.ID, err)
			}
			if feelOn && base.Performance == nil {
				delay, _, err := feelKernel(feelShift, int64(pattern.NudgeTicks), LaneFeel{})
				if err != nil {
					return cfg, fmt.Errorf("pattern %s: %w", pattern.ID, err)
				}
				seq.SetFeel(&base, delay, 0)
			}
			if config.Kind == engine.VoiceDrums || config.Kind == engine.VoiceHandPerc {
				if pattern.Transpose != 0 {
					return cfg, fmt.Errorf("drum pattern %s cannot transpose lanes", pattern.ID)
				}
				for lane := drum.Lane(0); lane < drum.LaneCount; lane++ {
					compiled := base
					if feelOn {
						delay, laneSwing, err := feelKernel(feelShift, laneNudge(pattern, drum.Names[lane]), pattern.LaneFeel[drum.Names[lane]])
						if err != nil {
							return cfg, fmt.Errorf("pattern %s lane %s: %w", pattern.ID, drum.Names[lane], err)
						}
						seq.SetFeel(&compiled, delay, laneSwing)
					}
					for step, source := range pattern.Lanes[drum.Names[lane]] {
						compiled.Steps[step], err = packProjectStep(source, true, uint8(lane))
						if err != nil {
							return cfg, fmt.Errorf("pattern %s lane %s: %w", pattern.ID, drum.Names[lane], err)
						}
					}
					cfg.Patterns[ti].Drums[slot][lane] = compiled
				}
			} else if base.Performance == nil {
				for step, source := range pattern.Data {
					if source != nil && len(source.Notes) > 0 {
						base.Chords[step].Count = uint8(len(source.Notes))
						for i, note := range source.Notes {
							base.Chords[step].Notes[i] = uint8(note)
						}
					}
					base.Steps[step], err = packProjectStep(source, false, 0)
					if err != nil {
						return cfg, fmt.Errorf("pattern %s: %w", pattern.ID, err)
					}
				}
			}
			if err := base.Validate(); err != nil {
				return cfg, fmt.Errorf("pattern %s: %w", pattern.ID, err)
			}
			if config.Kind == engine.VoiceGraph || config.Kind == engine.VoiceGraphPoly {
				if err := ValidateGraphDelayPattern(config.Graph, sampleRate, base); err != nil {
					return cfg, fmt.Errorf("CICADA-PARAM: track %s pattern %s: %w", track.ID, pattern.ID, err)
				}
			}
			cfg.Patterns[ti].Slots[slot] = base
		}
	}
	for ti, track := range p.Tracks {
		for _, id := range track.Chain {
			for slot, stored := range track.Slots {
				if stored != nil && *stored == id {
					cfg.Patterns[ti].Chain = append(cfg.Patterns[ti].Chain, uint8(slot))
					break
				}
			}
		}
	}

	sceneIndex := make(map[string]uint16, len(p.Scenes))
	for si, scene := range p.Scenes {
		sceneIndex[scene.ID] = uint16(si)
		for trackID, patternID := range scene.Bindings {
			ti := trackIndex[trackID]
			binding := &cfg.Scenes[si].Track[ti]
			switch patternID {
			case "keep":
				binding.Mode = engine.SceneKeep
			case "off":
				binding.Mode = engine.SceneOff
			default:
				if cfg.Track[ti].Kind == engine.VoiceAudio {
					binding.Mode = engine.SceneClip
					binding.Clip = clipIndex[patternID]
					continue
				}
				binding.Mode = engine.SceneSlot
				for slot, stored := range p.Tracks[ti].Slots {
					if stored != nil && *stored == patternID {
						binding.Slot = uint8(slot)
						break
					}
				}
			}
		}
		var err error
		cfg.Scenes[si].Settings, err = CompileSceneSettings(p, scene)
		if err != nil {
			return cfg, err
		}
	}
	for i, entry := range p.Song {
		cfg.Song[i] = engine.SongEntry{Scene: sceneIndex[entry.Scene], Bars: entry.Bars}
	}
	if m := p.Meter; m != nil {
		cfg.Meters = []seq.MeterChange{{Meter: seq.Meter{Beats: int64(m.Numerator), Unit: int64(m.Denominator)}}}
	}
	var automationErr error
	cfg.Automation, automationErr = CompileAutomation(p)
	if automationErr != nil {
		return cfg, automationErr
	}
	if err := compileModulation(p, &cfg); err != nil {
		return cfg, err
	}
	if p.Live != nil {
		for id, macro := range p.Live.Macros {
			for _, mapping := range macro.Mappings() {
				resolved, err := ResolveParameterPath(p, mapping.Target)
				if err != nil {
					return cfg, err
				}
				if mapping.Min.Number == nil || mapping.Max.Number == nil {
					return cfg, fmt.Errorf("CICADA-LIVE-MACRO: numeric range required")
				}
				cfg.MacroMappings = append(cfg.MacroMappings, engine.MacroMapping{Macro: uint8(id), Track: resolved.Track, Param: uint16(resolved.ID), Min: float32(*mapping.Min.Number), Max: float32(*mapping.Max.Number), Exponential: mapping.Curve == "exp"})
			}
		}
	}
	if p.Arrange != nil {
		cfg.Song = nil
		var scheduleErr error
		if p == validated {
			cfg.Schedule, scheduleErr = compileSchedule(p)
		} else {
			cfg.Schedule, scheduleErr = CompileSchedule(p)
		}
		if scheduleErr != nil {
			return cfg, scheduleErr
		}
	}
	if err := bindLiveParams(p, &cfg, paramNodes); err != nil {
		return cfg, err
	}
	cfg.MaxVoices = runtimeVoiceCapacity(&cfg)
	validators, err := engine.PrepareParamValidators(&cfg)
	if err != nil {
		return cfg, fmt.Errorf("prepare parameter validation: %w", err)
	}
	for si, scene := range cfg.Scenes {
		for pi, setting := range scene.Settings {
			if kernel.Params[setting.ID].Scope == "bus" {
				if int(setting.Track) >= len(cfg.GroupBuses) {
					return cfg, fmt.Errorf("scene %s path %s: unknown group bus %d", p.Scenes[si].ID, p.Scenes[si].Settings[pi].Path, setting.Track)
				}
				continue
			}
			if setting.Track != 0xff {
				if err := validators[setting.Track].ValidateAuthored(setting.ID, setting.Value); err != nil {
					return cfg, fmt.Errorf("scene %s path %s: %w", p.Scenes[si].ID, p.Scenes[si].Settings[pi].Path, err)
				}
			}
		}
	}
	for _, control := range cfg.Automation {
		if control.Op == cmd.OpSetMacro {
			continue
		}
		if kernel.Params[control.Index].Scope == "bus" {
			if int(control.Track) >= len(cfg.GroupBuses) {
				return cfg, fmt.Errorf("automation %s tick %d: unknown group bus %d", kernel.Params[control.Index].Path, control.Tick, control.Track)
			}
			continue
		}
		if control.Track != 0xff {
			if err := validators[control.Track].ValidateAuthored(kernel.ParamID(control.Index), math.Float32frombits(control.Arg0)); err != nil {
				return cfg, fmt.Errorf("automation %s.%s tick %d: %w", p.Tracks[control.Track].ID, kernel.Params[control.Index].Path, control.Tick, err)
			}
		}
	}
	if len(routing.Returns) > 0 || len(routing.TrackBusSends) > 0 || len(routing.BusBusSends) > 0 {
		cfg.Routing = &routing
	}
	if purpose == compilePortable {
		cfg.PortableEffectsBudget = true
		if err := engine.ValidatePortableEffectBudget(&cfg); err != nil {
			return cfg, err
		}
	}
	return cfg, nil
}

// runtimeVoiceCapacity keeps small projects compatible with the 32-voice
// portable image while reserving the complete bounded native voice budget.
func runtimeVoiceCapacity(cfg *engine.Config) int {
	voices := 0
	for ti := 0; ti < cfg.Tracks; ti++ {
		voices += TrackVoices(&cfg.Track[ti])
	}
	return max(limits.PortableMaxVoices, voices)
}

// TrackVoices is the number of voices a compiled track reserves, whether or not
// it is sounding. runtimeVoiceCapacity sums it, so the portable image's voice
// limit and any report of per-track reservations count the same voices.
func TrackVoices(v *engine.TrackConfig) int {
	voices := 0
	switch v.Kind {
	case engine.VoiceOff:
	case engine.VoiceDrums:
		// A sampler-bound lane shares its pack's whole voice pool with the other
		// lanes on that pack, as prepareDrumKit reserves it: count it once per pack.
		var banks [drum.LaneCount]*engine.PackFactory
		bankCount := 0
		for lane := drum.Lane(0); lane < drum.LaneCount; lane++ {
			if v.Kit != nil {
				binding := v.Kit[lane]
				if binding.Kind == engine.KitLaneSampler && binding.Pack != nil {
					seen := false
					for _, bank := range banks[:bankCount] {
						seen = seen || bank == binding.Pack
					}
					if !seen {
						banks[bankCount] = binding.Pack
						bankCount++
						voices += binding.Pack.VoiceCount()
					}
				} else if binding.Kind != engine.KitLaneOff {
					voices++
				}
			} else if lane < drum.LT || v.Drums[lane] != (drum.Params{}) {
				voices++
			}
		}
	case engine.VoicePiano:
		if v.Piano != nil && v.Piano.Voices > piano.MaxVoices {
			voices += v.Piano.Voices
		} else {
			voices += piano.MaxVoices
		}
	case engine.VoiceWavetable:
		voices += wavetable.MaxVoices
	case engine.VoiceGranular:
		voices += granular.MaxVoices
	case engine.VoiceModal:
		voices += modal.MaxVoices
	case engine.VoiceGraphPoly:
		voices += graph.PolyVoices
	case engine.VoiceGraph:
		voices += max(1, int(v.Polyphony))
	case engine.VoiceKeys:
		voices += int(v.Keys.Controls[127])
	case engine.VoiceSample:
		voices += int(v.Sample.Voices)
	case engine.VoicePrepared:
		voices += v.Prepared.VoiceCount()
	case engine.VoiceBrassSection:
		desks := 4
		if v.Brass != nil && v.Brass.Desks > 0 {
			desks = int(v.Brass.Desks)
		}
		if desks > 8 {
			desks = 8
		}
		voices += desks
	case engine.VoiceBandChimes:
		voices += 8
	case engine.VoicePlucked:
		if v.Plucked == nil || v.Plucked.Profile.IsBass() {
			voices += 4
		} else {
			voices += 6
		}
	case engine.VoiceChoir:
		desks := 4
		if v.Choir != nil && v.Choir.Desks > 0 {
			desks = v.Choir.Desks
		}
		if desks > 8 {
			desks = 8
		}
		voices += desks
	case engine.VoiceWind:
		voices += windVoiceCount()
	case engine.VoiceOrch:
		voices += orchVoiceCount()
	case engine.VoiceHandPerc:
		voices += handPercVoiceCount()
	case engine.VoiceAnalog:
		voices += analogVoiceCount()
	case engine.VoiceSolo:
		voices += soloVoiceCount()
	default:
		voices++
	}
	return voices
}

// CompileSceneSettings resolves scene settings in source order to the same
// float32 values and delay divisions for playback and offline rendering.
func CompileSceneSettings(p *Project, scene Scene) ([]engine.SceneSetting, error) {
	settings := make([]engine.SceneSetting, 0, len(scene.Settings))
	for _, setting := range scene.Settings {
		resolved, err := ResolveParameterPath(p, setting.Path)
		if err != nil {
			return nil, err
		}
		value, division, err := sceneSettingKernelValue(p, setting, resolved)
		if err != nil {
			return nil, fmt.Errorf("scene %s path %s: %w", scene.ID, setting.Path, err)
		}
		compiled := engine.SceneSetting{Track: resolved.Track, ID: resolved.ID, Value: value, Division: division}
		if resolved.ID == kernel.ParamGlobalTempo {
			// The new tempo applies first, so a delay division in the same
			// scene fades once, to its final length.
			settings = append([]engine.SceneSetting{compiled}, settings...)
			continue
		}
		settings = append(settings, compiled)
	}
	return settings, nil
}

func sceneSettingKernelValue(p *Project, setting SceneSetting, resolved ResolvedParam) (float32, fx.DelayDivision, error) {
	value := setting.Value.projectValue()
	if value.Unit == "enum" {
		if value.Text == "off" && resolved.Descriptor.Off {
			return float32(math.Inf(-1)), fx.FreeDelay, nil
		}
		if resolved.Descriptor.ID == "fx.tape.time" {
			division, err := fx.ParseDelayDivision(value.Text)
			if err != nil || division == fx.FreeDelay {
				return 0, fx.FreeDelay, fmt.Errorf("CICADA-UNSUPPORTED: scene setting %s value %q has no engine representation", setting.Path, value.Text)
			}
			for _, effect := range p.Effects {
				if effect.ID != resolved.Owner {
					continue
				}
				params, err := TapeParamsFromValues(effect.Params)
				if err != nil {
					return 0, fx.FreeDelay, err
				}
				params.Division, params.TimeMs = division, 0
				if err := params.ValidateTempo(int64(SlowestTempoMilli(p))); err != nil {
					return 0, fx.FreeDelay, fmt.Errorf("CICADA-PARAM: scene setting %s value %q: %w", setting.Path, value.Text, err)
				}
				return 0, division, nil
			}
			return 0, fx.FreeDelay, fmt.Errorf("CICADA-REFERENCE: scene setting %s has no tape effect", setting.Path)
		}
		if resolved.Descriptor.ID == "fx.delay.time" {
			division, err := fx.ParseDelayDivision(value.Text)
			if err != nil || division == fx.FreeDelay {
				return 0, fx.FreeDelay, fmt.Errorf("CICADA-UNSUPPORTED: scene setting %s value %q has no engine representation", setting.Path, value.Text)
			}
			for _, effect := range p.Effects {
				if effect.ID != resolved.Owner {
					continue
				}
				params, err := DelayParamsFromValues(effect.Params)
				if err != nil {
					return 0, fx.FreeDelay, err
				}
				params.Division, params.TimeMs = division, 0
				if err := params.ValidateTempo(int64(SlowestTempoMilli(p))); err != nil {
					return 0, fx.FreeDelay, fmt.Errorf("CICADA-PARAM: scene setting %s value %q: %w", setting.Path, value.Text, err)
				}
				return 0, division, nil
			}
			return 0, fx.FreeDelay, fmt.Errorf("CICADA-REFERENCE: scene setting %s has no delay effect", setting.Path)
		}
		if resolved.Descriptor.Curve == "toggle" {
			switch value.Text {
			case "false", "off":
				return 0, fx.FreeDelay, nil
			case "true", "on":
				return 1, fx.FreeDelay, nil
			}
			for n, candidate := range resolved.Descriptor.Values {
				if n < 2 && candidate == value.Text {
					return float32(n), fx.FreeDelay, nil
				}
			}
		}
		if value.Text == "auto" && resolved.Descriptor.ID == "fx.comp.makeup" {
			for _, effect := range p.Effects {
				if effect.ID == resolved.Owner {
					return float32(automaticMakeup(effect.Params)), fx.FreeDelay, nil
				}
			}
		}
		return 0, fx.FreeDelay, fmt.Errorf("CICADA-UNSUPPORTED: scene setting %s value %q has no engine representation", setting.Path, value.Text)
	}
	if value.Number == nil {
		return 0, fx.FreeDelay, fmt.Errorf("setting has no numeric value")
	}
	number := *value.Number
	if resolved.ID == kernel.ParamGlobalTempo {
		number = CanonicalTempo(number) // the kernel reads back exactly these milli-BPM
	}
	compiled, err := ParameterFloat32Value(resolved.Descriptor.Min, resolved.Descriptor.Max, number)
	if err != nil {
		return 0, fx.FreeDelay, err
	}
	return compiled, fx.FreeDelay, nil
}

// ParameterFloat32Value preserves authored bounds when compiling command values.
// A bound rounded outside its float64 range moves one float32 step inward.
func ParameterFloat32Value(minimum, maximum, value float64) (float32, error) {
	compiled := float32(value)
	if float64(compiled) < minimum {
		if value != minimum {
			return 0, fmt.Errorf("value rounds outside float32 range %g..%g", minimum, maximum)
		}
		compiled = math.Nextafter32(compiled, float32(math.Inf(1)))
	}
	if float64(compiled) > maximum {
		if value != maximum {
			return 0, fmt.Errorf("value rounds outside float32 range %g..%g", minimum, maximum)
		}
		compiled = math.Nextafter32(compiled, float32(math.Inf(-1)))
	}
	if float64(compiled) < minimum || float64(compiled) > maximum {
		return 0, fmt.Errorf("float32 boundary step is outside range %g..%g", minimum, maximum)
	}
	return compiled, nil
}

func kernelPattern(pattern Pattern) (seq.Pattern, error) {
	if pattern.hasMIDIFX && pattern.midiFXPerf != nil {
		return seq.Pattern{
			Len:         1,
			GatePercent: pattern.GatePercent,
			Seed:        pattern.Seed,
			Performance: pattern.midiFXPerf.Kernel(),
		}, nil
	}
	swing, err := seq.SwingFromPercent100(pattern.SwingPercent100)
	if err != nil {
		return seq.Pattern{}, err
	}
	compiled := seq.Pattern{
		Len: pattern.Steps, StepTicks: pattern.StepTicks, SwingPermille: swing, GatePercent: pattern.GatePercent,
		Transpose: pattern.Transpose, Seed: pattern.Seed, Humanize: pattern.Humanize, Performance: pattern.Performance.Kernel(),
	}
	if len(pattern.Expression) > 0 {
		compiled.Expression = new([64]seq.Expression)
	}
	for i, expression := range pattern.Expression {
		compiled.Expression[i] = kernelExpression(expression)
	}
	return compiled, nil
}

func packProjectStep(source *Step, isDrum bool, drumLane uint8) (uint32, error) {
	if source == nil {
		return seq.PackStep(seq.Step{Note: drumLane, Ratchet: 1, Probability: 100})
	}
	note := source.Note
	if isDrum {
		note = drumLane
	}
	return seq.PackStep(seq.Step{
		Note: note, Accent: source.Accent, Slide: source.Slide, Gate: true,
		Tie: source.Tie, Ratchet: source.Ratchet, Probability: source.Probability, Velocity: source.Velocity,
	})
}

// bindLiveParams lists, for each authored-instrument track, the parameter
// slots that scene settings, automation, routes, macros or MIDI controls move,
// so the engine drives those graph nodes. A track nothing moves gets no
// binding and renders exactly as before.
func bindLiveParams(p *Project, cfg *engine.Config, paramNodes [][]int) error {
	used := make([]uint8, len(p.Tracks)) // one bit per slot
	mark := func(track uint8, id kernel.ParamID) {
		if engine.IsLiveParam(id) && int(track) < len(used) {
			used[track] |= 1 << (id - kernel.ParamInstrumentP1)
		}
	}
	for _, scene := range cfg.Scenes {
		for _, setting := range scene.Settings {
			mark(setting.Track, setting.ID)
		}
	}
	for _, control := range cfg.Automation {
		if control.Op == cmd.OpSetMacro {
			continue
		}
		mark(control.Track, kernel.ParamID(control.Index))
	}
	for _, route := range cfg.Routes {
		mark(route.Track, kernel.ParamID(route.Param))
	}
	for _, mapping := range cfg.MacroMappings {
		mark(mapping.Track, kernel.ParamID(mapping.Param))
	}
	for ti := range p.Tracks {
		for slot := 0; slot < paramdefs.InstrumentParamSlots; slot++ {
			if used[ti]&(1<<slot) == 0 {
				continue
			}
			if slot >= len(paramNodes[ti]) {
				return fmt.Errorf("track %s has no instrument parameter %d to move", p.Tracks[ti].ID, slot+1)
			}
			binding := engine.LiveParam{Track: uint8(ti), Slot: uint8(slot), Node: uint8(paramNodes[ti][slot])}
			if err := validateLiveReach(p, cfg, binding); err != nil {
				return err
			}
			cfg.LiveParams = append(cfg.LiveParams, binding)
		}
	}
	return nil
}

// validateLiveReach checks the graph at the lowest and highest values that
// scene settings, automation, routes and macros can give a live parameter, as
// a track's static setting is checked: a delay time or comb feedback out of
// range is refused here instead of being clamped while it plays.
func validateLiveReach(p *Project, cfg *engine.Config, b engine.LiveParam) error {
	id := kernel.ParamInstrumentP1 + kernel.ParamID(b.Slot)
	authored := cfg.Track[b.Track].Graph.Nodes[b.Node].Value
	lo, hi := authored, authored
	reach := func(v float32) { lo, hi = min(lo, v), max(hi, v) }
	for _, scene := range cfg.Scenes {
		for _, setting := range scene.Settings {
			if setting.Track == b.Track && setting.ID == id {
				reach(setting.Value)
			}
		}
	}
	for _, control := range cfg.Automation {
		if control.Op == cmd.OpSetMacro {
			continue
		}
		if control.Track == b.Track && kernel.ParamID(control.Index) == id {
			reach(math.Float32frombits(control.Arg0))
		}
	}
	for _, mapping := range cfg.MacroMappings {
		if mapping.Track == b.Track && kernel.ParamID(mapping.Param) == id {
			reach(mapping.Min)
			reach(mapping.Max)
		}
	}
	for _, route := range cfg.Routes {
		if route.Track != b.Track || kernel.ParamID(route.Param) != id {
			continue
		}
		// A source swings from -1 to 1, so a multiply route scales by a factor
		// from 1-depth to 1+depth, and an add route offsets by up to depth.
		depth := float32(math.Abs(float64(route.Depth)))
		if route.Multiply {
			a, b, c, d := lo*(1-depth), lo*(1+depth), hi*(1-depth), hi*(1+depth)
			lo, hi = min(a, b, c, d), max(a, b, c, d)
		} else {
			lo, hi = lo-depth, hi+depth
		}
	}
	name, unit := fmt.Sprintf("parameter %d", b.Slot+1), ""
	for _, inst := range p.Instruments {
		if inst.ID == p.Tracks[b.Track].Kind && int(b.Slot) < len(inst.Params) {
			name = inst.Params[b.Slot].ID
			unit = map[string]string{"hz": "Hz", "ms": "ms", "db": "dB"}[inst.Params[b.Slot].Unit]
		}
	}
	for _, value := range [...]float32{lo, hi} {
		program := cfg.Track[b.Track].Graph
		program.Nodes[b.Node].Value = value
		if err := graph.ValidateProgram(&program, cfg.SampleRate); err != nil {
			return fmt.Errorf("CICADA-PARAM: track %s can move %s to %g%s, where %w", p.Tracks[b.Track].ID, name, value, unit, err)
		}
		for slot := range cfg.Patterns[b.Track].Slots {
			pattern := cfg.Patterns[b.Track].Slots[slot]
			if pattern.Len == 0 {
				continue
			}
			if err := ValidateGraphDelayPattern(program, cfg.SampleRate, pattern); err != nil {
				return fmt.Errorf("CICADA-PARAM: track %s can move %s to %g%s, where %w", p.Tracks[b.Track].ID, name, value, unit, err)
			}
		}
	}
	return nil
}
