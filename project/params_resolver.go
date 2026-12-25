package project

import (
	"fmt"
	"math"
	"strings"

	"m31labs.dev/cicada/host/keyboard"
	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/voice/modal"
)

// ResolvedParam names the registry row and concrete kernel slot for one P1
// path. Track is 0xff for a project-level parameter.
type ResolvedParam struct {
	Path       string
	OwnerKind  string
	Owner      string
	Track      uint8
	ID         kernel.ParamID
	Descriptor paramdefs.Descriptor
}

// resolvedControlKey identifies one concrete kernel control: a track slot
// (0xff for a project-level parameter) and a param address. Two spellings of
// one control, such as a.send.hall and a.send.reverb, share a key.
type resolvedControlKey struct {
	track uint8
	id    uint16
}

// recordResolvedPath remembers path as the first spelling seen for its
// resolved control. It reports the earlier spelling when path is a different
// spelling of a control already recorded, so scene settings and automation
// lanes name both original paths in their duplicate diagnostics. A repeat of
// the identical path is left to each caller's literal-path check.
func recordResolvedPath(seen map[resolvedControlKey]string, resolved ResolvedParam, path string) (string, bool) {
	key := resolvedControlKey{resolved.Track, uint16(resolved.ID)}
	if first, ok := seen[key]; ok && first != path {
		return first, true
	}
	seen[key] = path
	return "", false
}

// SameParameterPath reports whether both paths resolve to the same control.
func SameParameterPath(p *Project, a, b string) bool {
	if a == b {
		return true
	}
	x, err := ResolveParameterPath(p, a)
	if err != nil {
		return false
	}
	y, err := ResolveParameterPath(p, b)
	return err == nil && x.Track == y.Track && x.ID == y.ID
}

type PathError struct {
	Code string
	Text string
}

func (e *PathError) Error() string { return e.Text }

// ResolveParameterPath resolves source paths in the shared track/effect
// namespace. Effect paths omit the old fx. prefix; sends name their return.
func ResolveParameterPath(p *Project, path string) (ResolvedParam, error) {
	fail := func(code, message string) (ResolvedParam, error) {
		return ResolvedParam{}, &PathError{Code: code, Text: message}
	}
	if p == nil {
		return fail("CICADA-REFERENCE", "cannot resolve a path without a project")
	}
	parts := strings.Split(path, ".")
	if len(parts) == 1 {
		for _, descriptor := range paramdefs.Registry {
			if descriptor.Scope == "global" && descriptor.Path == path {
				id, ok := kernel.FindParam(descriptor.ID)
				if !ok {
					return fail("CICADA-PARAM", "registry has no kernel address for "+path)
				}
				return ResolvedParam{Path: path, OwnerKind: "global", Owner: path, Track: 0xff, ID: id, Descriptor: descriptor}, nil
			}
		}
		return fail("CICADA-REFERENCE", "unknown parameter path "+path)
	}
	owner := parts[0]
	for _, effect := range p.Effects {
		if strings.HasPrefix(path, effect.ID+".") && len(effect.ID) > len(owner) {
			owner = effect.ID
		}
	}
	parts = append([]string{owner}, strings.Split(strings.TrimPrefix(path, owner+"."), ".")...)
	trackIndex, trackOK := -1, false
	for i, track := range p.Tracks {
		if track.ID == owner {
			trackIndex, trackOK = i, true
			break
		}
	}
	effectOK := false
	effectKind := ""
	var slotHit *insertSlot   // the slot of an effect that no by-kind row addresses
	var busHit *insertBusSlot // the slot of an effect inserted on one group bus
	for _, effect := range p.Effects {
		if effect.ID == owner {
			if MasterHasInsert(p, owner) {
				return fail("CICADA-UNSUPPORTED", paramdefs.MasterEffectRefusal(owner))
			}
			kind := semanticEffectKind(effect)
			if groupBusHasInsert(p, owner) {
				// An effect inserted on exactly one group bus resolves to a bus slot by
				// its position in the bus's chain; the refusal says why none does.
				slot, refusal := resolveBusInsertSlot(p, effect, strings.Join(parts[1:], "."))
				if refusal != "" {
					return fail("CICADA-UNSUPPORTED", refusal)
				}
				busHit = &slot
			}
			if busHit == nil && trackHasInsert(p, owner) {
				// Legacy single drive and uniquely-inserted track EQ/drive controls
				// resolve live; other serial chain controls stay fixed until recompiled.
				setting := strings.Join(parts[1:], ".")
				legacy := kind == "drive"
				for _, track := range p.Tracks {
					names := mixerInsertIDs(track.Mixer)
					for _, name := range names {
						if name == owner && len(names) != 1 {
							legacy = false
						}
					}
				}
				_, _, uniqueTrack := uniqueSerialTrackInsert(p, owner, kind)
				_, serialSupported := serialInsertPathForEffect(kind, setting)
				if !legacy && !(uniqueTrack && serialSupported) || kind == "eq" && (EffectHasMidSideEQ(effect) || EffectHasDynamicEQ(effect)) {
					// No by-kind row answers: the effect's position in its track's
					// insert chain picks a slot row, or the refusal says why none does.
					slot, refusal := resolveInsertSlot(p, effect, setting)
					if refusal != "" {
						return fail("CICADA-UNSUPPORTED", refusal)
					}
					slotHit = &slot
				}
			}
			effectOK = true
			effectKind = semanticEffectKind(effect)
			// A reverb's controls address the reverb return by kind, which is
			// slot B, the first reverb. A later reverb (slots C to H) would move
			// slot B instead of itself, so its controls stay fixed for now.
			if effectKind == "reverb" && slotHit == nil && busHit == nil && !firstReverb(p, effect.ID) {
				return fail("CICADA-UNSUPPORTED", "the controls of reverb "+effect.ID+" cannot change while it plays: scenes, automation, routes and macros reach only the first reverb, "+firstReverbName(p))
			}
			break
		}
	}
	busOK := owner == "music" || owner == "sfx"
	for _, bus := range p.Buses {
		busOK = busOK || bus.ID == owner
	}
	if trackOK && effectOK {
		return fail("CICADA-REFERENCE", "ambiguous path owner "+owner+"; hint: rename the track or effect so this path resolves to one owner")
	}
	var descriptor paramdefs.Descriptor
	found := false
	if trackOK {
		setting := strings.Join(parts[1:], ".")
		kind := parameterVoiceKind(p, p.Tracks[trackIndex].Kind)
		if name, ok := strings.CutPrefix(setting, "send."); ok && name != "delay" && name != "reverb" {
			if isGroupBusID(p, name) {
				return fail("CICADA-UNSUPPORTED", "send to bus "+name+" is fixed until the score is recompiled")
			}
			first := firstReverbName(p)
			for _, effect := range p.Effects {
				if effect.ID == name {
					kind := semanticEffectKind(effect)
					if (kind == "delay" || kind == "tape" || kind == "reverb") && isInlineInsert(p, name) {
						return fail("CICADA-UNSUPPORTED", "send to inserted "+kind+" effect "+name+" is not implemented")
					}
					if kind == "reverb" && first != "" && name != first && !MasterHasInsert(p, name) {
						return fail("CICADA-UNSUPPORTED", paramdefs.LaterReverbSendMessage(path, name, first))
					}
				}
			}
		}
		// Resolve an effect-name alias to its return send.
		if target, ok, refusal := paramdefs.SendTarget(setting, projectEffectKind(p)); refusal != "" {
			return fail("CICADA-PARAM", "unknown setting in parameter path "+path+": "+refusal)
		} else if ok {
			setting = target
		}
		for _, candidate := range paramdefs.Registry {
			if candidate.Scope == "track" && candidate.Path == setting && paramdefs.HasVoice(candidate, kind) && !instrumentShadowsInsertRow(p, p.Tracks[trackIndex], candidate) {
				descriptor, found = candidate, true
				break
			}
		}
		if !found {
			// An authored instrument's own parameter is live through the
			// instrument.p slot of its declaration order.
			for _, inst := range p.Instruments {
				if inst.ID != p.Tracks[trackIndex].Kind {
					continue
				}
				for slot, param := range inst.Params {
					if param.ID != setting {
						continue
					}
					if slot >= paramdefs.InstrumentParamSlots {
						return fail("CICADA-UNSUPPORTED", fmt.Sprintf("parameter %s of instrument %s cannot change while it plays: only the first %d parameters an instrument declares can, and %s is number %d", param.ID, inst.ID, paramdefs.InstrumentParamSlots, param.ID, slot+1))
					}
					descriptor, found = paramdefs.InstrumentParamDescriptor(slot, param.ID, param.Unit, param.Default), true
				}
			}
		}
		if !found {
			return fail("CICADA-PARAM", "unknown setting in parameter path "+path)
		}
		if strings.HasPrefix(descriptor.ID, "amp.") {
			if _, err := trackAmpParams(p, p.Tracks[trackIndex]); err != nil {
				return fail("CICADA-UNSUPPORTED", err.Error())
			}
		}
		if strings.HasPrefix(descriptor.ID, "chorus.") {
			if _, err := trackChorusParams(p, p.Tracks[trackIndex]); err != nil {
				return fail("CICADA-UNSUPPORTED", err.Error())
			}
		}
		if strings.HasPrefix(descriptor.ID, "track.eq.") {
			if _, err := trackEQParams(p, p.Tracks[trackIndex]); err != nil {
				return fail("CICADA-UNSUPPORTED", err.Error())
			}
		}
		if strings.HasPrefix(descriptor.ID, "track.drive.") {
			if _, err := trackDriveParams(p, p.Tracks[trackIndex]); err != nil {
				return fail("CICADA-UNSUPPORTED", err.Error())
			}
		}
		if strings.HasPrefix(descriptor.ID, "track.comp.") {
			if _, err := trackCompParams(p, p.Tracks[trackIndex]); err != nil {
				return fail("CICADA-UNSUPPORTED", err.Error())
			}
		}
		if strings.HasPrefix(descriptor.ID, "drum.") {
			laneControl := strings.SplitN(descriptor.Source, "_", 2)
			if len(laneControl) == 2 && (laneControl[1] == "level" || laneControl[1] == "pan") {
				// A sampler lane's level and pan are fixed when the track compiles; a live
				// path would be accepted and then change nothing.
				for _, kit := range p.Kits {
					if kit.ID != p.Tracks[trackIndex].Kind {
						continue
					}
					if _, _, sampler := isSamplerTarget(kit.Lanes[laneControl[0]], p.SamplerPackSet()); sampler {
						return fail("CICADA-UNSUPPORTED", "sampler kit lane level and pan must be set in the track block, not live: "+path)
					}
				}
			}
			if len(laneControl) == 2 && laneControl[1] != "level" && laneControl[1] != "pan" {
				for _, kit := range p.Kits {
					if kit.ID == p.Tracks[trackIndex].Kind && strings.HasPrefix(kit.Lanes[laneControl[0]], "model.") {
						return fail("CICADA-UNSUPPORTED", "modeled kit synthesis controls must be set on the track: "+path)
					}
				}
			}
		}
	} else if effectOK {
		setting := strings.Join(parts[1:], ".")
		if busHit != nil {
			descriptor, found = busHit.descriptor, true
		} else if slotHit != nil {
			descriptor, found = slotHit.descriptor, true
			trackOK, trackIndex, owner = true, slotHit.track, p.Tracks[slotHit.track].ID
		} else if tIdx, chainLen, ok := uniqueSerialTrackInsert(p, owner, effectKind); ok && (effectKind != "drive" || chainLen > 1) {
			if trackPath, ok := serialInsertPathForEffect(effectKind, setting); ok {
				for _, candidate := range paramdefs.Registry {
					if candidate.Scope == "track" && candidate.Path == trackPath {
						descriptor, found = candidate, true
						trackOK, trackIndex, owner = true, tIdx, p.Tracks[tIdx].ID
						break
					}
				}
			}
		}
		if !found {
			for _, candidate := range paramdefs.Registry {
				if candidate.Scope == "global" && strings.TrimPrefix(candidate.Path, effectKind+".") == setting && strings.HasPrefix(candidate.ID, "fx."+effectKind+".") {
					descriptor, found = candidate, true
					break
				}
			}
		}
		if !found {
			return fail("CICADA-PARAM", "unknown setting in parameter path "+path)
		}
	} else if owner == "master" || busOK {
		setting := strings.Join(parts[1:], ".")
		scope := "bus"
		if owner == "master" {
			scope = "master"
			if p.Master == nil {
				if setting == "level" {
					return fail("CICADA-UNSUPPORTED", "master.level needs a master block: add master { level = 0dB }")
				}
				for _, candidate := range paramdefs.Registry {
					if candidate.Scope == "master" && candidate.Path == setting {
						return fail("CICADA-UNSUPPORTED", path+" needs a master block: add a master block that sets it")
					}
				}
				return fail("CICADA-UNSUPPORTED", "master parameter paths are reserved for named mixer pieces")
			}
		}
		if name, ok := strings.CutPrefix(setting, "send."); ok && scope == "bus" && isGroupBusID(p, name) {
			return fail("CICADA-UNSUPPORTED", "send to bus "+name+" is fixed until the score is recompiled")
		}
		for _, candidate := range paramdefs.Registry {
			if candidate.Scope == scope && candidate.Path == setting && !paramdefs.IsInsertSlot(candidate) {
				descriptor, found = candidate, true
				break
			}
		}
		if !found {
			return fail("CICADA-PARAM", "unknown setting in parameter path "+path)
		}
	} else {
		return fail("CICADA-REFERENCE", "unknown parameter path owner "+owner)
	}
	id, ok := kernel.FindParam(descriptor.ID)
	if !ok {
		return fail("CICADA-PARAM", "registry has no kernel address for "+path)
	}
	result := ResolvedParam{Path: path, Owner: owner, ID: id, Descriptor: descriptor, Track: 0xff}
	if trackOK {
		result.OwnerKind, result.Track = "track", uint8(trackIndex)
	} else if busHit != nil {
		result.OwnerKind, result.Owner, result.Track = "bus", busHit.busID, uint8(busHit.bus)
	} else if owner == "master" {
		result.OwnerKind = "master"
	} else if busOK {
		result.OwnerKind = "bus"
		if owner == "music" || owner == "sfx" {
			if result.Descriptor.ID == "mix.bus.level" || result.Descriptor.ID == "mix.bus.pan" {
				result.Descriptor.Live, result.Descriptor.Automatable = false, false
			}
		} else {
			busIdx := 0
			for _, bus := range p.Buses {
				if bus.ID == "music" || bus.ID == "sfx" {
					continue
				}
				if bus.ID == owner {
					result.Track = uint8(busIdx)
					break
				}
				busIdx++
			}
		}
	} else {
		result.OwnerKind = "effect"
	}
	return result, nil
}

func uniqueSerialTrackInsert(p *Project, effectID, kind string) (trackIdx, chainLen int, ok bool) {
	if MasterHasInsert(p, effectID) || groupBusHasInsert(p, effectID) || musicHasInsert(p, effectID) {
		return 0, 0, false
	}
	foundIdx := -1
	foundLen := 0
	for ti, track := range p.Tracks {
		inserts := mixerInsertIDs(track.Mixer)
		hasEffect := false
		kindCount := 0
		for _, name := range inserts {
			if name == effectID {
				hasEffect = true
			}
			for _, e := range p.Effects {
				if e.ID == name && semanticEffectKind(e) == kind {
					kindCount++
				}
			}
		}
		if hasEffect {
			if foundIdx >= 0 || kindCount != 1 {
				return 0, 0, false
			}
			foundIdx, foundLen = ti, len(inserts)
		}
	}
	return foundIdx, foundLen, foundIdx >= 0
}

func serialInsertPathForEffect(kind, setting string) (string, bool) {
	switch kind {
	case "eq":
		switch setting {
		case "frequency", "q", "gain":
			return "eq_" + setting, true
		}
	case "drive":
		switch setting {
		case "gain", "tone", "mix":
			return "drive_" + setting, true
		}
	case "comp":
		switch setting {
		case "threshold", "ratio", "attack", "release":
			return "comp_" + setting, true
		case "makeup":
			return "comp_gain", true
		}
	case "ampcab":
		switch setting {
		case "drive", "tone", "output":
			return "amp_" + setting, true
		}
	case "chorus":
		switch setting {
		case "rate", "depth", "spread", "mix":
			return "chorus_" + setting, true
		}
	}
	return "", false
}

// compInsertRefusalDetail says why a compressor inserted on a track has no live
// control for setting, and what to write instead. It returns "" for any other
// kind of effect.
func compInsertRefusalDetail(p *Project, effectID, kind, setting string) string {
	if kind != "comp" {
		return ""
	}
	var owners []string
	chains := map[string][]string{}
	for _, track := range p.Tracks {
		inserted := false
		for _, name := range mixerInsertIDs(track.Mixer) {
			if name == effectID {
				inserted = true
			}
		}
		if !inserted {
			continue
		}
		owners = append(owners, track.ID)
		for _, name := range mixerInsertIDs(track.Mixer) {
			for _, e := range p.Effects {
				if e.ID == name && semanticEffectKind(e) == "comp" {
					chains[track.ID] = append(chains[track.ID], name)
				}
			}
		}
	}
	_, live := serialInsertPathForEffect(kind, setting)
	return paramdefs.CompInsertRefusalDetail(effectID, owners, chains, musicHasInsert(p, effectID), live, setting)
}

// projectEffectKind reports the kind of a declared effect of the project.
func projectEffectKind(p *Project) func(string) (string, bool) {
	return func(name string) (string, bool) {
		for _, effect := range p.Effects {
			if effect.ID == name {
				return semanticEffectKind(effect), true
			}
		}
		return "", false
	}
}

func parameterVoiceKind(p *Project, kind string) string {
	switch kind {
	case "guitar":
		return "guitar"
	case "acid":
		return "acid"
	case "drums":
		return "drums"
	case "wavetable":
		return "wavetable"
	case "granular":
		return "granular"
	}
	for _, kit := range p.Kits {
		if kit.ID == kind {
			return "drums"
		}
	}
	if isModeledPiano(p, kind) {
		return "piano"
	}
	if isModeledKeys(p, kind) {
		return keyboard.FamilyName(kind)
	}
	if isBuiltinAnalog(p, kind) {
		return "studio_analog"
	}
	if isBuiltinBass(p, kind) {
		return "bass"
	}
	if isBuiltinPluck(p, kind) {
		return "pluck"
	}
	if isBuiltinChoir(p, kind) {
		return "choir"
	}
	if isBuiltinWind(p, kind) {
		return "wind"
	}
	if isBuiltinOrch(p, kind) {
		return "orch"
	}
	if isBuiltinSolo(p, kind) {
		return "solo"
	}
	if _, ok := modal.ParseTrackKind(kind); ok {
		return "modal"
	}
	return "instrument"
}

func parseParameterValue(descriptor paramdefs.Descriptor, source string) (Value, error) {
	if source == "off" && descriptor.Off {
		return Value{Unit: "enum", Text: "off"}, nil
	}
	if descriptor.Curve == "toggle" {
		switch source {
		case "on", "true":
			number := float64(1)
			return Value{Unit: "unit", Number: &number}, nil
		case "off", "false":
			number := float64(0)
			return Value{Unit: "unit", Number: &number}, nil
		}
	}
	value, err := projectValue(source)
	if err != nil {
		return Value{}, err
	}
	if paramdefs.IsTrackSend(descriptor) && value.Unit == "db" && value.Number != nil {
		// A send takes dB as a track block's send line does, with the same
		// conversion; the lane then holds, and interpolates, linear gain.
		db := *value.Number
		if math.IsNaN(db) || db < paramdefs.SendMinDB || db > paramdefs.SendMaxDB {
			return Value{}, fmt.Errorf("send level %s is outside %ddB to %ddB", source, paramdefs.SendMinDB, paramdefs.SendMaxDB)
		}
		gain := paramdefs.SendGainFromDB(db)
		return Value{Unit: "unit", Number: &gain}, nil
	}
	if value.Number == nil {
		for _, candidate := range descriptor.Values {
			if value.Text == candidate {
				return value, nil
			}
		}
		return Value{}, fmt.Errorf("invalid enum value %q", source)
	}
	if err := validateParameterValue(descriptor, value); err != nil {
		return Value{}, err
	}
	return value, nil
}

func validateParameterValue(descriptor paramdefs.Descriptor, value Value) error {
	if value.Unit == "enum" {
		if descriptor.Off && value.Text == "off" {
			return nil
		}
		for _, candidate := range descriptor.Values {
			if value.Text == candidate {
				return nil
			}
		}
		return fmt.Errorf("invalid enum value %q", value.Text)
	}
	if value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
		return fmt.Errorf("expected a finite numeric value")
	}
	want := strings.ToLower(descriptor.Unit)
	if want == "" || want == "ratio" || want == "semitone" || want == "cent" || want == "bpm" {
		want = "unit"
	}
	if value.Unit != want {
		return fmt.Errorf("expected %s; got %s", paramdefs.UnitExpectation(descriptor), paramdefs.ValueWithUnit(*value.Number, value.Unit))
	}
	if *value.Number < descriptor.Min || *value.Number > descriptor.Max {
		return fmt.Errorf("value is outside %g..%g", descriptor.Min, descriptor.Max)
	}
	if descriptor.Type == "integer" && *value.Number != math.Trunc(*value.Number) {
		return fmt.Errorf("value must be a whole number")
	}
	if descriptor.Curve == "toggle" && *value.Number != 0 && *value.Number != 1 {
		return fmt.Errorf("toggle value must be on or off")
	}
	return nil
}

// firstReverb reports whether name is the first reverb return the project
// declares, the one in return slot B.
func firstReverb(p *Project, name string) bool {
	return firstReverbName(p) == name
}

// FirstReverbName names the reverb in return slot B: the first reverb the
// project declares outside the master chain, as the engine compiler takes it.
// Every later reverb takes a slot from C to H. It is "" without a reverb.
func FirstReverbName(p *Project) string { return firstReverbName(p) }

func firstReverbName(p *Project) string {
	for _, effect := range p.Effects {
		if semanticEffectKind(effect) == "reverb" && !MasterHasInsert(p, effect.ID) && !isInlineInsert(p, effect.ID) {
			return effect.ID
		}
	}
	return ""
}

// instrumentShadowsInsertRow reports whether a track's authored instrument
// declares a parameter with the name of a track insert row (comp_threshold,
// eq_gain, drive_mix) while the track has no such insert: the name is then the
// instrument's own parameter, as it was before those rows existed.
func instrumentShadowsInsertRow(p *Project, track Track, row paramdefs.Descriptor) bool {
	var unused bool
	switch {
	case strings.HasPrefix(row.ID, "track.comp."):
		_, err := trackCompParams(p, track)
		unused = err != nil
	case strings.HasPrefix(row.ID, "track.eq."):
		_, err := trackEQParams(p, track)
		unused = err != nil
	case strings.HasPrefix(row.ID, "track.drive."):
		_, err := trackDriveParams(p, track)
		unused = err != nil
	default:
		return false
	}
	if !unused {
		return false
	}
	for _, inst := range p.Instruments {
		if inst.ID != track.Kind {
			continue
		}
		for _, param := range inst.Params {
			if param.ID == row.Path {
				return true
			}
		}
	}
	return false
}
