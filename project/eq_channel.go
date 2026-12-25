package project

import (
	"fmt"
	"math"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/fx/pro"
)

// EQChannelOf reads the channel setting of an eq effect: stereo (the default),
// mid or side. A channel other than stereo takes no dynamic band, so a score
// that sets both is refused here, on the track, the group bus and the master.
func EQChannelOf(effect Effect) (pro.EQChannel, error) {
	v, ok := effect.Params["channel"]
	if !ok {
		return pro.EQChannelStereo, nil
	}
	if v.Unit != "enum" || v.Number != nil {
		return 0, fmt.Errorf("CICADA-PARAM: eq channel must be stereo, mid or side")
	}
	var channel pro.EQChannel
	switch v.Text {
	case "stereo":
		channel = pro.EQChannelStereo
	case "mid":
		channel = pro.EQChannelMid
	case "side":
		channel = pro.EQChannelSide
	default:
		return 0, fmt.Errorf("CICADA-PARAM: eq channel must be stereo, mid or side")
	}
	if channel != pro.EQChannelStereo && EffectHasDynamicEQ(effect) {
		what := "a dynamic band"
		if !hasDynamicBandSetting(effect) {
			what = "sidechain"
		}
		return 0, fmt.Errorf("CICADA-UNSUPPORTED: eq %s sets channel and %s; split them into two eq effects", effect.ID, what)
	}
	return channel, nil
}

// noLiveEQControls is why a lone dynamic EQ, or an EQ on the mid or side
// channel, takes no scene setting, lane or macro: it has no plain eq stage for
// them to move. It is the sentence the insert-slot refusal gives.
const noLiveEQControls = "a dynamic EQ, or an EQ on the mid or side channel, has no live controls"

// EffectHasMidSideEQ reports whether an eq effect filters the mid or the side
// channel. A malformed channel counts as stereo; the compiler refuses it.
func EffectHasMidSideEQ(effect Effect) bool {
	if semanticEffectKind(effect) != "eq" {
		return false
	}
	v, ok := effect.Params["channel"]
	return ok && v.Unit == "enum" && (v.Text == "mid" || v.Text == "side")
}

// prepareMasterMidSideEQ builds the master stage of an eq that filters the mid
// or the side channel. The stage is a *pro.MSEQ, which already is an
// engine.StereoProcessor with no latency.
func prepareMasterMidSideEQ(effect Effect, channel pro.EQChannel, rate int) (engine.StereoProcessor, error) {
	params, err := masterEffectParams(effect)
	if err != nil {
		return nil, err
	}
	stage, err := pro.NewMSEQ(rate, params.EQ, channel)
	if err != nil {
		return nil, fmt.Errorf("CICADA-PARAM: %w", err)
	}
	return stage, nil
}

// hasDynamicBandSetting reports whether an eq writes a dyn_thresh or dyn_range
// on any band, as opposed to a sidechain alone.
func hasDynamicBandSetting(effect Effect) bool {
	for name := range effect.Params {
		if _, field, ok := eqBandParam(name); ok && (field == "dyn_thresh" || field == "dyn_range") {
			return true
		}
	}
	return false
}

func isEQStudioParam(name string) bool {
	switch name {
	case "character", "air", "punch", "warmth":
		return true
	}
	return false
}

// EQStudioFromValues lowers optional native studio analog mastering and console
// EQ settings. It returns nil when all studio settings are at legacy defaults.
func EQStudioFromValues(values map[string]Value) (*pro.EQStudioParams, error) {
	studio := pro.DefaultEQStudioParams()
	for _, name := range sortedKeys(values) {
		v := values[name]
		switch name {
		case "character":
			if v.Unit != "enum" || v.Number != nil {
				return nil, fmt.Errorf("eq character requires clean, pultec, neve, ssl or air")
			}
			ch, ok := pro.ParseEQCharacter(v.Text)
			if !ok {
				return nil, fmt.Errorf("eq character %s is not one of clean, pultec, neve, ssl, air", v.Text)
			}
			studio.Character = ch
		case "air":
			if v.Unit != "unit" || v.Number == nil || math.IsNaN(*v.Number) || math.IsInf(*v.Number, 0) {
				return nil, fmt.Errorf("eq air requires a unitless value")
			}
			studio.Air = *v.Number
		case "punch":
			if v.Unit != "unit" || v.Number == nil || math.IsNaN(*v.Number) || math.IsInf(*v.Number, 0) {
				return nil, fmt.Errorf("eq punch requires a unitless value")
			}
			studio.Punch = *v.Number
		case "warmth":
			if v.Unit != "unit" || v.Number == nil || math.IsNaN(*v.Number) || math.IsInf(*v.Number, 0) {
				return nil, fmt.Errorf("eq warmth requires a unitless value")
			}
			studio.Warmth = *v.Number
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

type masterStudioEQ struct {
	eq    *pro.EQ
	fault bool
}

func (e *masterStudioEQ) Process(l, r float32) (float32, float32) {
	if e.fault || math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
		e.fault = true
		return 0, 0
	}
	outL, outR := e.eq.Process(l, r)
	if math.IsNaN(float64(outL)) || math.IsInf(float64(outL), 0) || math.IsNaN(float64(outR)) || math.IsInf(float64(outR), 0) {
		e.fault = true
		return 0, 0
	}
	return outL, outR
}

func (e *masterStudioEQ) Reset() {
	e.eq.Reset()
	e.fault = false
}

func (e *masterStudioEQ) Fault() bool        { return e.fault }
func (e *masterStudioEQ) LatencyFrames() int { return 0 }

func prepareMasterStudioEQ(bands [4]pro.Band, studio pro.EQStudioParams, rate int) (engine.StereoProcessor, error) {
	eq, err := pro.NewEQ(rate, bands)
	if err != nil {
		return nil, fmt.Errorf("CICADA-PARAM: %w", err)
	}
	if err := eq.SetStudio(studio); err != nil {
		return nil, fmt.Errorf("CICADA-PARAM: %w", err)
	}
	eq.Reset()
	return &masterStudioEQ{eq: eq}, nil
}
