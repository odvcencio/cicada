package edit

import (
	"encoding/json"
	"fmt"

	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/notation"
)

// RhythmFX ducks a track from another track or adds a tempo-synced gate,
// tremolo or auto-pan. The compressor or modulation source and route remain
// ordinary editable score declarations. One intent makes one Undo step.
//
// Example: {"kind":"rhythmfx","effect":"duck","track":"bass","name":"pump","sidechain":"drums"}
// Example: {"kind":"rhythmfx","effect":"gate","track":"bass","name":"chop","rate":"1/8","depth":"36dB"}
// Example: {"kind":"rhythmfx","effect":"tremolo","track":"keys","name":"pulse","rate":"1/4","depth":"9dB"}
// Example: {"kind":"rhythmfx","effect":"autopan","track":"lead","name":"orbit","rate":"2bars","depth":"0.6"}
type RhythmFX struct {
	Effect    string `json:"effect" values:"rhythm-effect" cicada:"required,selects"` // duck follows a track, gate and tremolo attenuate level, autopan moves pan
	Track     string `json:"track" cicada:"required"`                                 // the destination track
	Name      string `json:"name" cicada:"required"`                                  // the new compressor or modulation source
	Sidechain string `json:"sidechain,omitempty" when:"effect=duck"`                  // the other track that triggers compression
	Rate      string `json:"rate,omitempty" when:"effect=gate|tremolo|autopan"`       // period as a note length or bar count, such as 1/8T or 2bars
	Depth     string `json:"depth,omitempty"`                                         // positive attenuation up to 60dB (gate 36dB, tremolo 9dB), or pan distance up to 1 (default 0.75)
}

func (RhythmFX) Kind() string { return "rhythmfx" }

var rhythmEffects = valueList("rhythm-effect", "duck", "gate", "tremolo", "autopan")

func init() {
	Register("rhythmfx", func() Intent { return &RhythmFX{} })
	Handle("rhythmfx", rhythmFX)
}

func rhythmFX(ctx *Context, intent Intent) error {
	in := intent.(*RhythmFX)
	if ctx.Options.CaptureGuard != nil {
		if err := ctx.Options.CaptureGuard(); err != nil {
			return err
		}
	}
	if !containsString(rhythmEffects, in.Effect) {
		return refuse("invalid_effect", "effect", "choose duck, gate, tremolo or autopan")
	}
	if !ValidMixerIdentifier(in.Name) {
		return refuse("invalid_name", "name", "choose a compressor or modulation source name")
	}
	if !modName.MatchString(in.Track) {
		return refuse("invalid_track", "track", "choose a destination track")
	}
	score, ds, err := ctx.ParseProject()
	if err != nil {
		return err
	}
	if score == nil || hasErrors(ds) {
		return fmt.Errorf("score must validate before adding rhythmic effects")
	}
	found := false
	for _, tr := range score.Tracks {
		if tr.Name == in.Track {
			found = true
			break
		}
	}
	if !found {
		return refuse("unknown_track", "track", "no track named %q", in.Track)
	}
	if in.Effect == "duck" {
		if in.Rate != "" || in.Depth != "" {
			return refuse("invalid_setting", "effect", "duck follows the sidechain and takes no rate or depth")
		}
		if !modName.MatchString(in.Sidechain) || in.Sidechain == in.Track {
			return refuse("sidechain_unavailable", "sidechain", "choose a different track to trigger ducking")
		}
		key, _ := json.Marshal(in.Sidechain)
		return addEffect(ctx, &AddEffect{Name: in.Name, EffectKind: "comp", InsertOn: in.Track, Settings: map[string]json.RawMessage{
			"sidechain": key,
			"threshold": json.RawMessage(`"-30dB"`),
			"ratio":     json.RawMessage("8"),
			"attack":    json.RawMessage(`"2ms"`),
			"release":   json.RawMessage(`"120ms"`),
			"makeup":    json.RawMessage(`"0dB"`),
		}})
	}
	if in.Sidechain != "" {
		return refuse("invalid_setting", "sidechain", "only duck takes a sidechain")
	}
	if rate, msg := notation.ParseModRate(ctx.MeterMap(), in.Rate); msg != "" || rate.Free || !safeModValue(in.Rate) {
		return refuse("invalid_period", "rate", "choose a synced note length or bar count, such as 1/8 or 2bars")
	}
	for _, mod := range score.Modulators {
		if mod.Name == in.Name {
			return refuse("source_exists", "name", "a modulation source named %q already exists", in.Name)
		}
	}
	target, depth := in.Track+".level", in.Depth
	var text string
	switch in.Effect {
	case "gate":
		if depth == "" {
			depth = "36dB"
		}
		// Short ramps around both edges keep a held sound free of abrupt gain steps.
		text = fmt.Sprintf("contour %s { period = %s @0 0 @15/32 0 @1/2 -1 smooth @31/32 -1 @1 0 smooth }", in.Name, in.Rate)
	case "tremolo":
		if depth == "" {
			depth = "9dB"
		}
		text = fmt.Sprintf("contour %s { period = %s @0 0 @1/2 -1 smooth @1 0 smooth }", in.Name, in.Rate)
	case "autopan":
		if depth == "" {
			depth = "0.75"
		}
		target = in.Track + ".pan"
		text = fmt.Sprintf("lfo %s { wave = sine rate = %s }", in.Name, in.Rate)
	}
	value, unit, err := paramdefs.ParseBase(depth)
	if in.Effect == "autopan" {
		if err != nil || unit != "unit" || !(value > 0 && value <= 1) {
			return refuse("invalid_depth", "depth", "enter a pan distance above 0 and at most 1")
		}
	} else if err != nil || unit != "db" || !(value > 0 && value <= 60) {
		return refuse("invalid_depth", "depth", "enter an attenuation above 0dB and at most 60dB")
	}
	nl := Newline(ctx.Source)
	ctx.Source = append(append([]byte(nil), ctx.Source...), nl+text+nl...)
	if err := editModulationRoute(ctx, &ModulationRoute{Operation: "add", Source: in.Name, Target: target, Depth: depth, Mode: "add"}); err != nil {
		return err
	}
	ctx.SetLabel("Modulation · " + in.Effect + " on " + in.Track)
	return nil
}
