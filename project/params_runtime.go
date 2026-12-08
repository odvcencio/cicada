package project

import (
	_ "embed"
	"fmt"
	"math"
	"strings"

	"m31labs.dev/cicada/host/keyboard"
	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel/fx"
	keyvoice "m31labs.dev/cicada/kernel/voice/keyboard"
)

//go:embed params.json
var paramsRegistryJSON string

type ParamAddress struct {
	Address string `json:"address"`
	Param   string `json:"param"`
	Track   string `json:"track,omitempty"`
	Value   any    `json:"value"`
}

func ParamsJSON() string { return paramsRegistryJSON }

// ParamAddresses returns the current compiled values for every registry kind
// that exists on this score. Live-only mute and solo start off for the session.
func ParamAddresses(p *Project) []ParamAddress {
	if p == nil {
		return []ParamAddress{}
	}
	addresses := make([]ParamAddress, 0, len(p.Tracks)*8+len(p.Effects)*8)
	for _, track := range p.Tracks {
		kind := parameterVoiceKind(p, track.Kind)
		var keysSpec *keyvoice.Spec
		if isModeledKeys(p, track.Kind) {
			if spec, err := KeysSpecFromValues(track.Kind, track.Params); err == nil {
				keysSpec = &spec
			}
		}
		for _, descriptor := range paramdefs.Registry {
			if descriptor.Scope != "track" || !paramdefs.HasVoice(descriptor, kind) {
				continue
			}
			value := trackParamValue(track, descriptor)
			if strings.HasPrefix(descriptor.ID, "amp.") {
				amp, err := trackAmpParams(p, track)
				if err != nil {
					continue
				}
				switch descriptor.ID {
				case "amp.drive":
					value = amp.Drive
				case "amp.tone":
					value = amp.Tone
				case "amp.output":
					value = amp.Output
				}
			}
			if strings.HasPrefix(descriptor.ID, "chorus.") {
				chorus, err := trackChorusParams(p, track)
				if err != nil {
					continue
				}
				switch descriptor.ID {
				case "chorus.rate":
					value = chorus.Rate
				case "chorus.depth":
					value = chorus.Depth
				case "chorus.spread":
					value = chorus.Spread
				case "chorus.mix":
					value = chorus.Mix
				}
			}
			if strings.HasPrefix(descriptor.ID, "track.eq.") {
				eq, err := trackEQParams(p, track)
				if err != nil {
					continue
				}
				switch descriptor.ID {
				case "track.eq.frequency":
					value = eq.FrequencyHz
				case "track.eq.q":
					value = eq.Q
				case "track.eq.gain":
					value = eq.GainDB
				}
			}
			if strings.HasPrefix(descriptor.ID, "track.drive.") {
				drive, err := trackDriveParams(p, track)
				if err != nil {
					continue
				}
				switch descriptor.ID {
				case "track.drive.gain":
					value = drive.GainDB
				case "track.drive.tone":
					value = drive.ToneHz
				case "track.drive.mix":
					value = drive.Mix
				}
			}
			if strings.HasPrefix(descriptor.ID, "track.comp.") {
				comp, err := trackCompParams(p, track)
				if err != nil {
					continue
				}
				switch descriptor.ID {
				case "track.comp.threshold":
					value = comp.Threshold
				case "track.comp.ratio":
					value = comp.Ratio
				case "track.comp.attack":
					value = comp.AttackMs
				case "track.comp.release":
					value = comp.ReleaseMs
				case "track.comp.gain":
					// Automatic makeup is not a number; reporting 0 dB would
					// hand a host a committed value that is not the score's.
					if comp.MakeupAuto {
						value = nil
					} else {
						value = comp.MakeupDB
					}
				}
			}
			if keysSpec != nil && strings.HasPrefix(descriptor.ID, "keys.") {
				// The patch supplies the value of a control the score leaves unset.
				for _, parameter := range keyboard.Parameters(track.Kind) {
					if parameter.Name == descriptor.Source {
						value = math.Round(float64(keysSpec.Controls[parameter.Index])*1e6) / 1e6
					}
				}
			}
			addresses = append(addresses, ParamAddress{Address: track.ID + "." + descriptor.Path, Param: descriptor.ID, Track: track.ID, Value: value})
		}
	}
	for _, effect := range p.Effects {
		if groupBusHasInsert(p, effect.ID) && !MasterHasInsert(p, effect.ID) {
			// The effect's live settings are the bus's own slot rows.
			if kind := semanticEffectKind(effect); paramdefs.InsertKindControls(kind) != nil {
				addresses = append(addresses, insertBusLiveAddresses(p, effect, kind)...)
			}
		}
		if MasterHasInsert(p, effect.ID) || groupBusHasInsert(p, effect.ID) {
			continue
		}
		kind := semanticEffectKind(effect)
		if paramdefs.InsertKindControls(kind) != nil && trackHasInsert(p, effect.ID) {
			// The effect's live settings are the track's own rows, listed by the
			// effect's name. The by-kind rows of the global effect (the send
			// return, the music bus compressor) are not this effect's.
			live := insertLiveAddresses(p, effect, kind)
			if len(live) > 0 || kind != "drive" {
				addresses = append(addresses, live...)
				continue
			}
		}
		if (kind == "delay" || kind == "tape" || kind == "reverb") && trackHasInsert(p, effect.ID) {
			continue
		}
		if kind == "drive" {
			if _, chainLen, ok := uniqueSerialTrackInsert(p, effect.ID, kind); ok && chainLen > 1 {
				continue
			}
		}
		// A reverb's live controls reach return slot B, the first reverb. A
		// later reverb has no live address, so a change to it rebuilds the
		// score instead of moving slot B.
		if kind == "reverb" && !firstReverb(p, effect.ID) {
			continue
		}
		for _, descriptor := range paramdefs.Registry {
			if descriptor.Scope != "global" || !strings.HasPrefix(descriptor.ID, "fx."+kind+".") {
				continue
			}
			addresses = append(addresses, effectParamAddress(p, effect, kind, descriptor))
		}
	}
	busValues := map[string]Mixer{"music": {GainDB: -3, Bus: "music"}, "sfx": {GainDB: 0, Bus: "sfx"}}
	for _, bus := range p.Buses {
		busValues[bus.ID] = bus.Mixer
	}
	for _, busID := range []string{"music", "sfx"} {
		mixer := busValues[busID]
		for _, descriptor := range paramdefs.Registry {
			if descriptor.Scope == "bus" && !paramdefs.IsInsertSlot(descriptor) {
				addresses = append(addresses, ParamAddress{Address: busID + "." + descriptor.Path, Param: descriptor.ID, Value: mixerParamValue(mixer, descriptor)})
			}
		}
	}
	for _, bus := range p.Buses {
		if bus.ID == "music" || bus.ID == "sfx" {
			continue
		}
		for _, descriptor := range paramdefs.Registry {
			if descriptor.ID == "mix.bus.level" || descriptor.ID == "mix.bus.pan" {
				addresses = append(addresses, ParamAddress{Address: bus.ID + "." + descriptor.Path, Param: descriptor.ID, Value: mixerParamValue(bus.Mixer, descriptor)})
			}
		}
	}
	if p.Master != nil {
		for _, descriptor := range paramdefs.Registry {
			if descriptor.Scope == "master" {
				addresses = append(addresses, ParamAddress{Address: "master." + descriptor.Path, Param: descriptor.ID, Value: mixerParamValue(p.Master.Mixer, descriptor)})
			}
		}
	}
	for _, descriptor := range paramdefs.Registry {
		if descriptor.Scope == "global" && (descriptor.Path == "tempo" || descriptor.Path == "transpose") {
			value := descriptor.Default
			if descriptor.Path == "tempo" {
				value = float64(p.TempoMilli) / 1000
			}
			addresses = append(addresses, ParamAddress{Address: descriptor.Path, Param: descriptor.ID, Value: value})
		}
	}
	return addresses
}

func effectParamAddress(p *Project, effect Effect, kind string, descriptor paramdefs.Descriptor) ParamAddress {
	suffix := strings.TrimPrefix(descriptor.Path, kind+".")
	value := defaultParamValue(descriptor)
	if (descriptor.ID == "fx.delay.time" || descriptor.ID == "fx.tape.time") && p.TempoMilli > 0 {
		// The default source division is 1/8, which lasts half a beat.
		value = 30_000_000 / float64(p.TempoMilli)
	}
	if source, ok := effect.Params[descriptor.Source]; ok {
		if (descriptor.ID == "fx.delay.time" || descriptor.ID == "fx.tape.time") && source.Number == nil {
			value = delayDivisionMilliseconds(source.Text, p.TempoMilli)
		} else if descriptor.ID == "fx.comp.makeup" && source.Text == "auto" {
			value = automaticMakeup(effect.Params)
		} else {
			value = registryValue(descriptor, source)
		}
	} else if descriptor.ID == "fx.comp.makeup" {
		value = automaticMakeup(effect.Params)
	} else if descriptor.ID == "fx.comp.sidechain" {
		value = "music"
	}
	return ParamAddress{Address: effect.ID + "." + suffix, Param: descriptor.ID, Value: value}
}

// EffectParamFields returns descriptor-backed parameter values for an effect
// declared in p, including inserts on group buses or inline time effects that
// have no live ParamAddresses entry.
func EffectParamFields(p *Project, effectID string) []ParamAddress {
	if p == nil {
		return nil
	}
	for _, effect := range p.Effects {
		if effect.ID != effectID {
			continue
		}
		kind := semanticEffectKind(effect)
		var out []ParamAddress
		for _, rows := range [][]paramdefs.Descriptor{paramdefs.Registry, paramdefs.HostOnly} {
			for _, descriptor := range rows {
				if descriptor.Scope != "global" || !strings.HasPrefix(descriptor.ID, "fx."+kind+".") {
					continue
				}
				out = append(out, effectParamAddress(p, effect, kind, descriptor))
			}
		}
		return out
	}
	return nil
}

func automaticMakeup(values map[string]Value) float64 {
	threshold, ratio := -18.0, 4.0
	if value, ok := values["threshold"]; ok && value.Number != nil {
		threshold = *value.Number
	}
	if value, ok := values["ratio"]; ok && value.Number != nil {
		ratio = *value.Number
	}
	return -(threshold * (1 - 1/ratio)) / 2
}

func delayDivisionMilliseconds(division string, tempoMilli int) float64 {
	beats := 0.0
	if parsed, err := fx.ParseDelayDivision(division); err == nil {
		beats = parsed.Beats()
	}
	if beats == 0 || tempoMilli <= 0 {
		return 250
	}
	return beats * 60_000_000 / float64(tempoMilli)
}

func trackParamValue(track Track, descriptor paramdefs.Descriptor) any {
	switch descriptor.ID {
	case "mix.gain":
		return track.Mixer.GainDB
	case "mix.pan":
		return track.Mixer.Pan
	case "mix.trim", "mix.polarity", "mix.stereo", "mix.pan_left", "mix.pan_right":
		trim, invert, stereo, panLeft, panRight := track.Mixer.StripSettings()
		switch descriptor.ID {
		case "mix.trim":
			return trim
		case "mix.polarity":
			if invert {
				return "invert"
			}
			return "normal"
		case "mix.stereo":
			return [...]string{"balance", "mono", "dual"}[stereo]
		case "mix.pan_left":
			return panLeft
		}
		return panRight
	case "mix.send_a":
		return track.Mixer.SendA
	case "mix.send_b":
		return track.Mixer.SendB
	case "mix.mute":
		if track.Mixer.Mute {
			return float64(1)
		}
		return float64(0)
	case "mix.solo":
		if track.Mixer.Solo {
			return float64(1)
		}
		return float64(0)
	case "mix.send_pre":
		if track.Mixer.SendPre {
			return float64(1)
		}
		return float64(0)
	case "mix.bus":
		return track.Mixer.Bus
	case "mix.insert":
		if len(track.Mixer.Inserts) > 0 {
			return track.Mixer.Inserts[0]
		}
		return track.Mixer.Insert
	}
	if value, ok := track.Params[descriptor.Source]; ok {
		return registryValue(descriptor, value)
	}
	return defaultParamValue(descriptor)
}

func mixerParamValue(mixer Mixer, descriptor paramdefs.Descriptor) any {
	switch descriptor.Path {
	case "level":
		return mixer.GainDB
	case "pan":
		return mixer.Pan
	case "mute":
		if mixer.Mute {
			return float64(1)
		}
		return float64(0)
	case "solo":
		if mixer.Solo {
			return float64(1)
		}
		return float64(0)
	case "insert":
		if len(mixer.Inserts) > 0 {
			return mixer.Inserts[0]
		}
		return "none"
	case "out":
		if mixer.Out != nil {
			return *mixer.Out
		}
		return mixer.Bus
	default:
		return float64(0)
	}
}

func defaultParamValue(descriptor paramdefs.Descriptor) any {
	if descriptor.Off && (descriptor.Default < descriptor.Min || descriptor.Default > descriptor.Max) {
		return nil // off by default, as an echo highpass that is not set
	}
	if (descriptor.Curve == "enum" || descriptor.Curve == "toggle") && int(descriptor.Default) >= 0 && int(descriptor.Default) < len(descriptor.Values) {
		if descriptor.Curve == "enum" {
			return descriptor.Values[int(descriptor.Default)]
		}
	}
	return descriptor.Default
}

func registryValue(descriptor paramdefs.Descriptor, value Value) any {
	if value.Number != nil {
		return *value.Number
	}
	if value.Text == "off" && descriptor.Off {
		return nil
	}
	if descriptor.Curve == "toggle" {
		if value.Text == "true" || value.Text == "on" {
			return float64(1)
		}
		return float64(0)
	}
	if descriptor.ID == "piano.sustain" && (value.Text == "on" || value.Text == "off") {
		// A modeled percussion track or a keyboard writes its pedal as on or
		// off. The live plans (cmd/cicada/play.go, studio_liveplan.go) skip a
		// text value, so the address takes the number the word stands for,
		// 1 for on and 0 for off.
		if value.Text == "on" {
			return float64(1)
		}
		return float64(0)
	}
	return value.Text
}

func LookupParamDescriptor(id string) (paramdefs.Descriptor, bool) {
	return paramdefs.Lookup(id)
}

// ParamAddressByName finds the address of a parameter path. A path that names
// a control by another spelling, such as a.send.hall for a.send.reverb when
// hall is the score's reverb, finds that control's address under the name it
// was asked for.
func ParamAddressByName(p *Project, address string) (ParamAddress, error) {
	resolved, err := ResolveParameterPath(p, address)
	if err != nil {
		return ParamAddress{}, err
	}
	for _, candidate := range ParamAddresses(p) {
		if candidate.Address == address {
			return candidate, nil
		}
	}
	for _, candidate := range ParamAddresses(p) {
		if candidate.Param != resolved.Descriptor.ID || resolved.OwnerKind == "track" && candidate.Track != resolved.Owner {
			continue
		}
		if other, err := ResolveParameterPath(p, candidate.Address); err == nil && other.Track == resolved.Track && other.ID == resolved.ID {
			candidate.Address = address
			return candidate, nil
		}
	}
	return ParamAddress{}, fmt.Errorf("unknown parameter address %q", address)
}
