package project

import (
	"fmt"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/fx/ampcab"
	"m31labs.dev/cicada/kernel/fx/chorus"
	"m31labs.dev/cicada/kernel/fx/pro"
	"math"
)

func ChorusParamsFromValues(values map[string]Value) (chorus.Params, error) {
	p := chorus.DefaultParams()
	for _, name := range sortedKeys(values) {
		v := values[name]
		switch name {
		case "mode", "warmth", "feedback":
			if _, err := ChorusStudioFromValues(map[string]Value{name: v}); err != nil {
				return p, err
			}
			continue
		}
		if v.Number == nil || v.Text != "" || math.IsNaN(*v.Number) || math.IsInf(*v.Number, 0) {
			return p, fmt.Errorf("invalid chorus %s", name)
		}
		unit := "unit"
		switch name {
		case "voices":
			if v.Unit != unit || math.Trunc(*v.Number) != *v.Number || *v.Number < 1 || *v.Number > 3 {
				return p, fmt.Errorf("chorus voices must be an integer from 1 to 3")
			}
			p.Voices = int(*v.Number)
			continue
		case "rate":
			unit = "hz"
			p.Rate = *v.Number
		case "depth":
			unit = "ms"
			p.Depth = *v.Number
		case "spread":
			p.Spread = *v.Number
		case "mix":
			p.Mix = *v.Number
		default:
			return p, fmt.Errorf("unknown chorus parameter %s", name)
		}
		if v.Unit != unit {
			return p, fmt.Errorf("chorus %s requires %s", name, unit)
		}
	}
	return p, p.Validate()
}

// ChorusStudioFromValues lowers optional native studio analog chorus, ensemble,
// and flanger settings. It returns nil when all studio settings are at legacy defaults.
func ChorusStudioFromValues(values map[string]Value) (*chorus.StudioParams, error) {
	studio := chorus.DefaultStudioParams()
	for _, name := range sortedKeys(values) {
		v := values[name]
		switch name {
		case "mode":
			if v.Unit != "enum" || v.Number != nil {
				return nil, fmt.Errorf("chorus mode requires legacy, juno, dimension, ensemble or flanger")
			}
			mode, ok := chorus.ParseStudioMode(v.Text)
			if !ok {
				return nil, fmt.Errorf("chorus mode %s is not one of legacy, juno, dimension, ensemble, flanger", v.Text)
			}
			studio.Mode = mode
		case "warmth":
			if v.Unit != "unit" || v.Number == nil || math.IsNaN(*v.Number) || math.IsInf(*v.Number, 0) {
				return nil, fmt.Errorf("chorus warmth requires a unitless value")
			}
			studio.Warmth = *v.Number
		case "feedback":
			if v.Unit != "unit" || v.Number == nil || math.IsNaN(*v.Number) || math.IsInf(*v.Number, 0) {
				return nil, fmt.Errorf("chorus feedback requires a unitless value")
			}
			studio.Feedback = *v.Number
		}
	}
	if err := studio.Validate(); err != nil {
		return nil, err
	}
	if studio.IsLegacy() {
		return nil, nil
	}
	return &studio, nil
}

func trackChorusParams(p *Project, track Track) (chorus.Params, error) {
	effect, err := uniqueTrackInsertEffect(p, track, "chorus")
	if err != nil {
		return chorus.Params{}, err
	}
	return ChorusParamsFromValues(effect.Params)
}

func trackEQParams(p *Project, track Track) (pro.Band, error) {
	effect, err := uniqueTrackInsertEffect(p, track, "eq")
	if err != nil {
		return pro.Band{}, err
	}
	if EffectHasMidSideEQ(*effect) || EffectHasDynamicEQ(*effect) {
		return pro.Band{}, fmt.Errorf("effect %s has no live controls: %s", effect.ID, noLiveEQControls)
	}
	m, err := masterEffectParams(*effect)
	if err != nil {
		return pro.Band{}, err
	}
	return m.EQ[0], nil
}

func trackDriveParams(p *Project, track Track) (fx.DriveParams, error) {
	if len(mixerInsertIDs(track.Mixer)) <= 1 {
		return fx.DriveParams{}, fmt.Errorf("track drive controls require drive inside a multi-stage insert chain; use the effect name for single-stage drive")
	}
	effect, err := uniqueTrackInsertEffect(p, track, "drive")
	if err != nil {
		return fx.DriveParams{}, err
	}
	return DriveParamsFromValues(effect.Params)
}

// trackCompParams checks that the track's chain holds exactly one compressor
// with settings that parse, and returns them.
func trackCompParams(p *Project, track Track) (fx.CompParams, error) {
	effect, err := uniqueTrackInsertEffect(p, track, "comp")
	if err != nil {
		return fx.CompParams{}, err
	}
	params, _, err := CompSpecFromValues(effect.Params)
	return params, err
}

func uniqueTrackInsertEffect(p *Project, track Track, kind string) (*Effect, error) {
	var effect *Effect
	for _, name := range mixerInsertIDs(track.Mixer) {
		for i := range p.Effects {
			e := &p.Effects[i]
			if e.ID == name && semanticEffectKind(*e) == kind {
				if effect != nil {
					return nil, fmt.Errorf("%s controls require exactly one %s insert", kind, kind)
				}
				effect = e
			}
		}
	}
	if effect == nil {
		return nil, fmt.Errorf("%s controls require exactly one %s insert", kind, kind)
	}
	return effect, nil
}

func DeesserParamsFromValues(values map[string]Value) (fx.DeesserParams, error) {
	p := fx.DefaultDeesserParams()
	for _, name := range sortedKeys(values) {
		v := values[name]
		var dst *float64
		unit := "unit"
		switch name {
		case "frequency":
			dst, unit = &p.FrequencyHz, "hz"
		case "threshold":
			dst, unit = &p.ThresholdDB, "db"
		case "ratio":
			dst = &p.Ratio
		case "range":
			dst, unit = &p.RangeDB, "db"
		case "attack":
			dst, unit = &p.AttackMs, "ms"
		case "release":
			dst, unit = &p.ReleaseMs, "ms"
		case "mix":
			dst = &p.Mix
		default:
			return p, fmt.Errorf("unknown de-esser parameter %s", name)
		}
		if v.Number == nil || v.Text != "" || v.Unit != unit || math.IsNaN(*v.Number) || math.IsInf(*v.Number, 0) {
			return p, fmt.Errorf("de-esser %s requires %s", name, unit)
		}
		*dst = *v.Number
	}
	return p, p.Validate()
}

// AmpCabParamsFromValues parses saved track-insert controls.
func AmpCabParamsFromValues(values map[string]Value) (ampcab.Params, error) {
	p := ampcab.DefaultParams()
	for _, name := range sortedKeys(values) {
		v := values[name]
		switch name {
		case "model", "presence", "spring", "mic":
			if _, err := AmpCabStudioFromValues(map[string]Value{name: v}); err != nil {
				return p, err
			}
			continue
		}
		if name == "bypass" {
			if v.Unit != "enum" || (v.Text != "on" && v.Text != "off" && v.Text != "true" && v.Text != "false") {
				return p, fmt.Errorf("ampcab bypass requires on or off")
			}
			p.Bypass = v.Text == "on" || v.Text == "true"
			continue
		}
		if v.Number == nil || v.Text != "" || math.IsNaN(*v.Number) || math.IsInf(*v.Number, 0) {
			return p, fmt.Errorf("invalid ampcab %s", name)
		}
		switch name {
		case "drive":
			if v.Unit != "unit" {
				return p, fmt.Errorf("ampcab drive requires unitless value")
			}
			p.Drive = *v.Number
		case "tone":
			if v.Unit != "unit" {
				return p, fmt.Errorf("ampcab tone requires unitless value")
			}
			p.Tone = *v.Number
		case "output":
			if v.Unit != "db" {
				return p, fmt.Errorf("ampcab output requires dB")
			}
			p.Output = *v.Number
		case "cabinet":
			if v.Unit != "unit" || math.Trunc(*v.Number) != *v.Number {
				return p, fmt.Errorf("ampcab cabinet requires integer")
			}
			p.Cabinet = int(*v.Number)
		default:
			return p, fmt.Errorf("unknown ampcab parameter %s", name)
		}
	}
	return p, p.Validate()
}

// AmpCabStudioFromValues lowers optional native studio guitar/bass amp,
// cabinet mic, and mechanical spring reverb settings. It returns nil when all
// studio settings are at legacy defaults.
func AmpCabStudioFromValues(values map[string]Value) (*ampcab.StudioParams, error) {
	studio := ampcab.DefaultStudioParams()
	for _, name := range sortedKeys(values) {
		v := values[name]
		switch name {
		case "model":
			if v.Unit != "enum" || v.Number != nil {
				return nil, fmt.Errorf("ampcab model requires legacy, twin, tweed, british, modern or svt")
			}
			model, ok := ampcab.ParseAmpModel(v.Text)
			if !ok {
				return nil, fmt.Errorf("ampcab model %s is not one of legacy, twin, tweed, british, modern, svt", v.Text)
			}
			studio.Model = model
		case "presence":
			if v.Unit != "unit" || v.Number == nil || math.IsNaN(*v.Number) || math.IsInf(*v.Number, 0) {
				return nil, fmt.Errorf("ampcab presence requires a unitless value")
			}
			studio.Presence = *v.Number
		case "spring":
			if v.Unit != "unit" || v.Number == nil || math.IsNaN(*v.Number) || math.IsInf(*v.Number, 0) {
				return nil, fmt.Errorf("ampcab spring requires a unitless value")
			}
			studio.Spring = *v.Number
		case "mic":
			if v.Unit != "unit" || v.Number == nil || math.IsNaN(*v.Number) || math.IsInf(*v.Number, 0) {
				return nil, fmt.Errorf("ampcab mic requires a unitless value")
			}
			studio.Mic = *v.Number
		}
	}
	if err := studio.Validate(); err != nil {
		return nil, err
	}
	if studio.IsLegacy() {
		return nil, nil
	}
	return &studio, nil
}
func compileTrackEffect(effect Effect, rate int) (engine.TrackEffectConfig, error) {
	p, _, err := compileTrackEffectWithSidechain(effect, rate)
	return p, err
}

func compileTrackEffectWithSidechain(effect Effect, rate int) (engine.TrackEffectConfig, string, error) {
	var p engine.TrackEffectConfig
	switch semanticEffectKind(effect) {
	case "drive":
		v, err := DriveParamsFromValues(effect.Params)
		p.Kind, p.Drive = engine.TrackEffectDrive, &v
		if err == nil {
			p.DriveStudio, err = DriveStudioFromValues(effect.Params)
		}
		return p, "", err
	case "eq":
		channel, err := EQChannelOf(effect)
		if err != nil {
			return p, "", err
		}
		eqStudio, err := EQStudioFromValues(effect.Params)
		if err != nil {
			return p, "", err
		}
		dynBands, sidechain, hasDyn, err := eqSpecFromValues(effect.Params)
		if err != nil {
			return p, "", err
		}
		if eqStudio != nil {
			if channel != pro.EQChannelStereo {
				return p, "", fmt.Errorf("CICADA-UNSUPPORTED: eq %s sets studio character options with channel; split them into two eq effects", effect.ID)
			}
			if hasDyn {
				return p, "", fmt.Errorf("CICADA-UNSUPPORTED: eq %s sets studio character options with a dynamic band; split them into two eq effects", effect.ID)
			}
		}
		p.Kind = engine.TrackEffectEQ
		p.EQChannel = channel
		p.EQ = &dynBands[0].Band
		p.EQBands = [3]pro.Band{dynBands[1].Band, dynBands[2].Band, dynBands[3].Band}
		p.EQStudio = eqStudio
		dynOptions, err := EQDynOptionsOf(effect)
		if err != nil {
			return p, "", err
		}
		if hasDyn {
			p.DynamicEQ = &dynBands
			p.DynOptions = dynOptions
		}
		for i, b := range dynBands {
			if (i == 0 || b.Enabled) && (b.FrequencyHz < 10 || b.FrequencyHz > 19845) {
				return p, "", fmt.Errorf("track EQ frequency must be 10 to 19845 Hz")
			}
		}
		return p, sidechain, p.Validate(rate)
	case "delay":
		v, err := DelayParamsFromValues(effect.Params)
		if _, hasMix := effect.Params["mix"]; !hasMix {
			v.Mix = 0.25
		}
		p.Kind, p.Delay = engine.TrackEffectDelay, &v
		if err == nil {
			p.DelayStudio, err = DelayStudioFromValues(effect.Params)
		}
		if err != nil {
			return p, "", err
		}
		return p, "", p.Validate(rate)
	case "tape":
		v, err := TapeParamsFromValues(effect.Params)
		p.Kind, p.Tape = engine.TrackEffectTape, &v
		if err != nil {
			return p, "", err
		}
		return p, "", p.Validate(rate)
	case "reverb":
		v, err := ReverbParamsFromValues(effect.Params)
		if _, hasMix := effect.Params["mix"]; !hasMix {
			v.Mix = 0.25
		}
		p.Kind, p.Reverb = engine.TrackEffectReverb, &v
		if err != nil {
			return p, "", err
		}
		return p, "", p.Validate(rate)
	case "comp":
		v, sidechain, err := CompSpecFromValues(effect.Params)
		p.Kind, p.Comp = engine.TrackEffectComp, &v
		if err == nil {
			p.CompStudio, err = CompStudioFromValues(effect.Params)
		}
		if err == nil {
			p.CompKey, err = CompKeyFromValues(effect.Params)
			if err == nil && p.CompKey != nil && sidechain == "" {
				err = fmt.Errorf("CICADA-PARAM: %s needs a sidechain track: add sidechain = <track>", compKeyName(effect.Params))
			}
		}
		return p, sidechain, err
	case "ampcab":
		v, err := AmpCabParamsFromValues(effect.Params)
		p.Kind, p.AmpCab = engine.TrackEffectAmpCab, &v
		if err == nil {
			p.AmpCabStudio, err = AmpCabStudioFromValues(effect.Params)
		}
		return p, "", err
	case "deesser":
		v, err := DeesserParamsFromValues(effect.Params)
		p.Kind, p.Deesser = engine.TrackEffectDeesser, &v
		return p, "", err
	case "chorus":
		v, err := ChorusParamsFromValues(effect.Params)
		p.Kind, p.Chorus = engine.TrackEffectChorus, &v
		if err == nil {
			p.ChorusStudio, err = ChorusStudioFromValues(effect.Params)
		}
		return p, "", err
	case "transient":
		v, err := masterEffectParams(effect)
		if err != nil {
			return p, "", err
		}
		p.Kind, p.Transient = engine.TrackEffectTransient, &v.Transient
		return p, "", p.Validate(rate)
	case "width":
		v, err := masterEffectParams(effect)
		if err != nil {
			return p, "", err
		}
		p.Kind, p.Width = engine.TrackEffectWidth, &v.Width
		return p, "", p.Validate(rate)
	case "multiband":
		v, err := MultibandParamsFromValues(effect.Params)
		if err != nil {
			return p, "", err
		}
		p.Kind, p.Multiband = engine.TrackEffectMultiband, &v
		return p, "", p.Validate(rate)
	case "phaser":
		v, err := PhaserParamsFromValues(effect.Params)
		if err != nil {
			return p, "", err
		}
		p.Kind, p.Phaser = engine.TrackEffectPhaser, &v
		p.PhaserStudio, err = PhaserStudioFromValues(effect.Params)
		if err != nil {
			return p, "", err
		}
		return p, "", p.Validate(rate)
	case "gate":
		v, sidechain, err := GateParamsFromValues(effect.Params)
		if err != nil {
			return p, "", err
		}
		p.Kind, p.Gate = engine.TrackEffectGate, &v
		return p, sidechain, p.Validate(rate)
	case "bitcrush":
		v, err := BitcrushParamsFromValues(effect.Params)
		if err != nil {
			return p, "", err
		}
		p.Kind, p.Bitcrush = engine.TrackEffectBitcrush, &v
		return p, "", p.Validate(rate)
	case "clipper":
		v, err := ClipperParamsFromValues(effect.Params)
		if err != nil {
			return p, "", err
		}
		p.Kind, p.Clipper = engine.TrackEffectClipper, &v
		return p, "", p.Validate(rate)
	case "convolution":
		v, err := convolutionInsertParams(effect)
		if err != nil {
			return p, "", err
		}
		p.Kind, p.Convolution = engine.TrackEffectConvolution, &v
		return p, "", p.Validate(rate)
	}
	return p, "", fmt.Errorf("CICADA-UNSUPPORTED: %s as a track insert is not implemented", semanticEffectKind(effect))
}
func trackHasInsert(p *Project, id string) bool {
	for _, t := range p.Tracks {
		for _, name := range mixerInsertIDs(t.Mixer) {
			if name == id {
				return true
			}
		}
	}
	return false
}
func mixerInsertIDs(m Mixer) []string {
	if m.Inserts != nil {
		return m.Inserts
	}
	if m.Insert != "none" && m.Insert != "" {
		return []string{m.Insert}
	}
	return nil
}
func musicHasInsert(p *Project, id string) bool {
	for _, bus := range p.Buses {
		if bus.ID == "music" {
			for _, name := range mixerInsertIDs(bus.Mixer) {
				if name == id {
					return true
				}
			}
		}
	}
	return false
}

func groupBusHasInsert(p *Project, id string) bool {
	for _, bus := range p.Buses {
		if bus.ID != "music" && bus.ID != "sfx" {
			for _, name := range mixerInsertIDs(bus.Mixer) {
				if name == id {
					return true
				}
			}
		}
	}
	return false
}

// TrackHasInsert reports whether the declaration is routed to a track.
func TrackHasInsert(p *Project, id string) bool { return trackHasInsert(p, id) }

// GroupBusHasInsert reports whether the declaration is routed to a user group bus.
func GroupBusHasInsert(p *Project, id string) bool { return groupBusHasInsert(p, id) }

func isInlineInsert(p *Project, id string) bool {
	return trackHasInsert(p, id) || groupBusHasInsert(p, id)
}
