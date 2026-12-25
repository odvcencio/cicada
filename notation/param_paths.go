package notation

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel/voice/keyboard"
	"m31labs.dev/cicada/kernel/voice/modal"
)

// validateSceneSettings resolves the edition-1 path namespace and rejects any
// target that cannot be previewed safely by the live kernel.
func validateSceneSettings(score *Score, add func(string, string, string, Position)) {
	for _, scene := range score.Scenes {
		seen := make(map[string]bool, len(scene.Settings))
		controls := make(map[string]string, len(scene.Settings)) // resolved control -> first path
		for _, setting := range scene.Settings {
			if seen[setting.Path] {
				add("CICADA-DUPLICATE", "scene sets path more than once: "+setting.Path, "error", setting.Position)
			}
			seen[setting.Path] = true
			if effectName := matchingEffectPrefix(score, setting.Path); effectName != "" {
				if effectOnMaster(score, effectName) {
					add("CICADA-UNSUPPORTED", paramdefs.MasterEffectRefusal(effectName), "error", setting.Position)
					continue
				}
				trackName, chainLen, effectKind, multiOwner, nonTrackInsert, dupKindOnTrack := insertedTrackEffectInfo(score, effectName)
				sub := strings.TrimPrefix(setting.Path, effectName+".")
				_, serialSupported := serialInsertEffectParamPath(effectKind, sub)
				legacySingleDrive := effectKind == "drive" && chainLen == 1 && !multiOwner
				liveSerialInsert := serialSupported && trackName != "" && !multiOwner && !dupKindOnTrack
				if busNames := groupBusesInserting(score, effectName); len(busNames) > 0 && !effectOnMaster(score, effectName) {
					// A group bus's insert has live slots, by the effect's name.
					if _, _, refusal := notationBusInsertSlot(score, effectName, effectKind, sub); refusal != "" {
						add("CICADA-UNSUPPORTED", refusal, "error", setting.Position)
						continue
					}
				} else if nonTrackInsert {
					add("CICADA-UNSUPPORTED", "insert effect controls are fixed until the score is recompiled"+compInsertRefusalDetail(score, effectName, effectKind, sub), "error", setting.Position)
					continue
				}
				if trackName != "" && !legacySingleDrive && !liveSerialInsert {
					// No by-kind row answers: a slot row does, or the refusal says why none does.
					if _, _, refusal := notationInsertSlot(score, effectName, effectKind, sub); refusal != "" {
						add("CICADA-UNSUPPORTED", refusal, "error", setting.Position)
						continue
					}
				}
			}
			descriptor, _, owner, code, message := resolveNotationPath(score, setting.Path)
			if code != "" {
				add(code, message, "error", setting.Position)
				continue
			}
			// Two spellings of one control, such as a.send.hall and
			// a.send.reverb, would set it twice.
			control := owner + "\x00" + descriptor.ID
			if first, ok := controls[control]; ok && first != setting.Path {
				add("CICADA-DUPLICATE", "scene "+scene.Name+" sets one control twice: "+first+" and "+setting.Path+" are the same "+descriptor.Path+" of "+owner, "error", setting.Position)
				continue
			}
			controls[control] = setting.Path
			if !descriptor.Live && !SceneTempoPath(descriptor.ID) {
				add("CICADA-UNSUPPORTED", "scene setting "+setting.Path+" is not live", "error", setting.Position)
				continue
			}
			if err := validateSceneValue(descriptor, setting.Path, setting.Value); err != nil {
				var outside sceneRangeError
				if errors.As(err, &outside) {
					add("CICADA-UNIT", string(outside), "error", setting.ValuePosition)
				} else {
					add("CICADA-UNIT", "invalid value for "+setting.Path+": "+err.Error(), "error", setting.ValuePosition)
				}
			}
		}
	}
}

// SceneTempoPath reports whether a registry ID is the one non-live setting a
// scene may carry: global.tempo, applied as a step change at the scene boundary.
func SceneTempoPath(id string) bool { return id == "global.tempo" }

// SceneTempoMilli reads the tempo a scene sets, in thousandths of a BPM. It
// reports false when the scene sets none or the value is not a plain number
// from 20 to 300.
func SceneTempoMilli(scene Scene) (int64, bool) {
	for _, setting := range scene.Settings {
		if setting.Path != "tempo" {
			continue
		}
		value, err := strconv.ParseFloat(setting.Value, 64)
		if err != nil || value < 20 || value > 300 {
			return 0, false
		}
		return int64(math.Round(value * 1000)), true
	}
	return 0, false
}

func resolveNotationPath(score *Score, path string) (paramdefs.Descriptor, string, string, string, string) {
	parts := strings.Split(path, ".")
	if len(parts) == 1 {
		for _, descriptor := range paramdefs.Registry {
			if descriptor.Scope == "global" && descriptor.Path == path {
				return descriptor, "global", path, "", ""
			}
		}
		return paramdefs.Descriptor{}, "", "", "CICADA-REFERENCE", "unknown parameter path owner or setting " + path
	}
	owner := parts[0]
	for _, effect := range score.Effects {
		if strings.HasPrefix(path, effect.Name+".") && len(effect.Name) > len(owner) {
			owner = effect.Name
		}
	}
	parts = append([]string{owner}, strings.Split(strings.TrimPrefix(path, owner+"."), ".")...)
	track, trackOK := Track{}, false
	for _, candidate := range score.Tracks {
		if candidate.Name == owner {
			track, trackOK = candidate, true
			break
		}
	}
	effectOK := false
	effectKind := ""
	for _, effect := range score.Effects {
		if effect.Name == owner {
			effectOK = true
			effectKind = effect.Kind
			break
		}
	}
	busOK := owner == "music" || owner == "sfx"
	for _, bus := range score.Buses {
		busOK = busOK || bus.Name == owner
	}
	if owner == "master" && !score.HasMaster {
		return paramdefs.Descriptor{}, "master", owner, "CICADA-UNSUPPORTED", "scene setting " + path + " requires a master block"
	}
	if trackOK && effectOK {
		return paramdefs.Descriptor{}, "", owner, "CICADA-REFERENCE", "ambiguous path owner " + owner + "; hint: rename the track or effect so this path resolves to one owner"
	}
	if trackOK {
		setting := strings.Join(parts[1:], ".")
		kind := notationParameterVoiceKind(score, track.Kind)
		if name, ok := strings.CutPrefix(setting, "send."); ok && name != "delay" && name != "reverb" {
			if effectInsertedOnTrackOrBus(score, name) {
				for _, effect := range score.Effects {
					if effect.Name == name && (effect.Kind == "delay" || effect.Kind == "tape" || effect.Kind == "reverb") {
						return paramdefs.Descriptor{}, "track", owner, "CICADA-UNSUPPORTED", "send to inserted " + effect.Kind + " effect " + name + " is not implemented"
					}
				}
			}
			if first := firstReverbReturn(score); first != "" && name != first && isReverbReturn(score, name) {
				return paramdefs.Descriptor{}, "track", owner, "CICADA-UNSUPPORTED", paramdefs.LaterReverbSendMessage(path, name, first)
			}
		}
		// Resolve an effect-name alias to its return send.
		if target, ok, refusal := paramdefs.SendTarget(setting, scoreEffectKind(score)); refusal != "" {
			return paramdefs.Descriptor{}, "track", owner, "CICADA-PARAM", "unknown setting in parameter path " + path + ": " + refusal
		} else if ok {
			setting = target
		}
		for _, descriptor := range paramdefs.Registry {
			if descriptor.Scope != "track" || descriptor.Path != setting || !paramdefs.HasVoice(descriptor, kind) {
				continue
			}
			return descriptor, "track", owner, "", ""
		}
		// An authored instrument's own parameter is live through the
		// instrument.p slot of its declaration order.
		for _, inst := range score.Instruments {
			if inst.Name != track.Kind {
				continue
			}
			for slot, param := range inst.Params {
				if param.Name != setting {
					continue
				}
				if slot >= paramdefs.InstrumentParamSlots {
					return paramdefs.Descriptor{}, "track", owner, "CICADA-UNSUPPORTED", fmt.Sprintf("parameter %s of instrument %s cannot change while it plays: only the first %d parameters an instrument declares can, and %s is number %d", param.Name, inst.Name, paramdefs.InstrumentParamSlots, param.Name, slot+1)
				}
				value, unit, _ := paramdefs.ParseBase(param.Default)
				if param.Unit != "" {
					unit = strings.ToLower(param.Unit)
				}
				return paramdefs.InstrumentParamDescriptor(slot, param.Name, unit, value), "track", owner, "", ""
			}
		}
		return paramdefs.Descriptor{}, "track", owner, "CICADA-PARAM", "unknown setting in parameter path " + path
	}
	if effectOK {
		setting := strings.Join(parts[1:], ".")
		if len(groupBusesInserting(score, owner)) > 0 && !effectOnMaster(score, owner) {
			descriptor, bus, refusal := notationBusInsertSlot(score, owner, effectKind, setting)
			if refusal != "" {
				return paramdefs.Descriptor{}, "bus", owner, "CICADA-UNSUPPORTED", refusal
			}
			if bus != "" {
				return descriptor, "bus", bus, "", ""
			}
		}
		trackName, chainLen, _, multiOwner, nonTrackInsert, dupKindOnTrack := insertedTrackEffectInfo(score, owner)
		if trackName != "" && !nonTrackInsert && !multiOwner && !dupKindOnTrack && (effectKind != "drive" || chainLen > 1) {
			if trackPath, ok := serialInsertEffectParamPath(effectKind, setting); ok {
				for _, descriptor := range paramdefs.Registry {
					if descriptor.Scope == "track" && descriptor.Path == trackPath {
						return descriptor, "track", trackName, "", ""
					}
				}
			}
		}
		if trackName != "" && !nonTrackInsert && !(effectKind == "drive" && chainLen == 1 && !multiOwner) {
			if _, ok := serialInsertEffectParamPath(effectKind, setting); !ok || multiOwner || dupKindOnTrack {
				descriptor, track, refusal := notationInsertSlot(score, owner, effectKind, setting)
				if refusal != "" {
					return paramdefs.Descriptor{}, "track", owner, "CICADA-UNSUPPORTED", refusal
				}
				if track != "" {
					return descriptor, "track", track, "", ""
				}
			}
		}
		for _, descriptor := range paramdefs.Registry {
			if descriptor.Scope == "global" && descriptor.Path == effectKind+"."+setting {
				return descriptor, "effect", owner, "", ""
			}
		}
		if paramdefs.IsStaticEffectSetting(effectKind, setting) {
			return paramdefs.Descriptor{}, "effect", owner, "CICADA-PARAM", paramdefs.InsertKindRefusal(owner, effectKind)
		}
		return paramdefs.Descriptor{}, "effect", owner, "CICADA-PARAM", "unknown setting in parameter path " + path
	}
	if owner == "master" || busOK {
		scope := "bus"
		if owner == "master" {
			scope = "master"
		}
		setting := strings.Join(parts[1:], ".")
		for _, descriptor := range paramdefs.Registry {
			if descriptor.Scope == scope && descriptor.Path == setting && !paramdefs.IsInsertSlot(descriptor) {
				if (owner == "music" || owner == "sfx") && (setting == "level" || setting == "pan") {
					descriptor.Live, descriptor.Automatable = false, false
				}
				return descriptor, scope, owner, "", ""
			}
		}
		return paramdefs.Descriptor{}, scope, owner, "CICADA-PARAM", "unknown setting in parameter path " + path
	}
	return paramdefs.Descriptor{}, "", owner, "CICADA-REFERENCE", "unknown parameter path owner " + owner
}

func matchingEffectPrefix(score *Score, path string) string {
	match := ""
	for _, effect := range score.Effects {
		if strings.HasPrefix(path, effect.Name+".") && len(effect.Name) > len(match) {
			match = effect.Name
		}
	}
	return match
}

func insertStageNames(value string) []string {
	if value == "" || value == "none" {
		return nil
	}
	var names []string
	for _, tok := range strings.Fields(value) {
		if tok != "->" {
			names = append(names, tok)
		}
	}
	return names
}

func insertedTrackEffectInfo(score *Score, effectName string) (trackName string, chainLen int, effectKind string, multiOwner, nonTrackInsert, dupKindOnTrack bool) {
	for _, effect := range score.Effects {
		if effect.Name == effectName {
			effectKind = effect.Kind
			break
		}
	}
	for _, param := range score.Master {
		if param.Name == "insert" {
			for _, name := range insertStageNames(param.Value) {
				if name == effectName {
					nonTrackInsert = true
				}
			}
		}
	}
	for _, bus := range score.Buses {
		if bus.Name == "music" || bus.Name == "sfx" {
			continue
		}
		for _, param := range bus.Params {
			if param.Name == "insert" {
				for _, name := range insertStageNames(param.Value) {
					if name == effectName {
						nonTrackInsert = true
					}
				}
			}
		}
	}
	kindByName := make(map[string]string, len(score.Effects))
	for _, e := range score.Effects {
		kindByName[e.Name] = e.Kind
	}
	for _, track := range score.Tracks {
		for _, param := range track.Params {
			if param.Name != "insert" {
				continue
			}
			names := insertStageNames(param.Value)
			hasTarget := false
			kindCount := 0
			for _, name := range names {
				if name == effectName {
					hasTarget = true
				}
				if kindByName[name] == effectKind {
					kindCount++
				}
			}
			if hasTarget {
				if trackName != "" {
					multiOwner = true
				} else {
					trackName = track.Name
					chainLen = len(names)
				}
				if kindCount > 1 {
					dupKindOnTrack = true
				}
			}
		}
	}
	return trackName, chainLen, effectKind, multiOwner, nonTrackInsert, dupKindOnTrack
}

func serialInsertEffectParamPath(effectKind, setting string) (string, bool) {
	switch effectKind {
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

// notationInsertSlot is the slot row that moves a setting of an effect
// inserted on a track, found by the effect's position in the track's insert
// chain, or the refusal that says why there is none. It reads the score as
// written; the project's resolver (project.resolveInsertSlot) makes the same
// choice from the compiled effect and also refuses a dynamic or mid/side EQ.
func notationInsertSlot(score *Score, effectName, kind, setting string) (paramdefs.Descriptor, string, string) {
	if paramdefs.InsertKindControls(kind) == nil {
		return paramdefs.Descriptor{}, "", paramdefs.InsertKindRefusal(effectName, kind)
	}
	var owners []string
	stage := -1
	repeated := false
	for _, track := range score.Tracks {
		for _, param := range track.Params {
			if param.Name != "insert" {
				continue
			}
			for i, name := range insertStageNames(param.Value) {
				if name != effectName {
					continue
				}
				if len(owners) == 0 || owners[len(owners)-1] != track.Name {
					owners = append(owners, track.Name)
				} else {
					repeated = true
				}
				stage = i
			}
		}
	}
	onMusic := false
	for _, bus := range score.Buses {
		if bus.Name != "music" {
			continue
		}
		for _, param := range bus.Params {
			if param.Name == "insert" {
				for _, name := range insertStageNames(param.Value) {
					onMusic = onMusic || name == effectName
				}
			}
		}
	}
	switch {
	case kind == "comp" && (onMusic || len(owners) > 1):
		return paramdefs.Descriptor{}, "", "insert effect controls are fixed until the score is recompiled" + compInsertRefusalDetail(score, effectName, kind, setting)
	case onMusic:
		return paramdefs.Descriptor{}, "", paramdefs.InsertMusicBusRefusal(effectName)
	case len(owners) != 1:
		return paramdefs.Descriptor{}, "", paramdefs.InsertOwnerRefusal(effectName, owners)
	case repeated:
		return paramdefs.Descriptor{}, "", paramdefs.InsertTwiceRefusal(effectName, owners[0])
	}
	if kind == "eq" && notationEQHasNoLiveControls(score, effectName) {
		return paramdefs.Descriptor{}, "", fmt.Sprintf("effect %s has no live controls: a dynamic EQ, or an EQ on the mid or side channel, has no live controls", effectName)
	}
	control, ok := paramdefs.InsertControlIndex(kind, setting)
	if !ok {
		return paramdefs.Descriptor{}, "", paramdefs.InsertSettingRefusal(effectName, kind, setting)
	}
	if stage >= paramdefs.InsertSlotStages {
		return paramdefs.Descriptor{}, "", fmt.Sprintf("effect %s is stage %d of the insert chain of track %s, and only the first %d stages have live controls", effectName, stage+1, owners[0], paramdefs.InsertSlotStages)
	}
	descriptor, _ := paramdefs.InsertSlotDescriptor(kind, stage, control)
	return descriptor, owners[0], ""
}

// notationEQHasNoLiveControls reads the score as written: an eq that writes a
// dynamic band setting (a sidechain alone is refused by the project), or that sets
// its channel to mid or side, has no plain eq stage for a live control to move
// (project.EffectHasDynamicEQ and EffectHasMidSideEQ say the same of the
// compiled effect).
func notationEQHasNoLiveControls(score *Score, effectName string) bool {
	for _, effect := range score.Effects {
		if effect.Name != effectName {
			continue
		}
		for _, param := range effect.Params {
			name := param.Name
			if name == "channel" {
				if v := strings.Trim(param.Value, `"`); v == "mid" || v == "side" {
					return true
				}
				continue
			}
			for _, prefix := range []string{"", "band2_", "band3_", "band4_"} {
				if name == prefix+"dyn_thresh" || name == prefix+"dyn_range" {
					return true
				}
			}
		}
	}
	return false
}

func notationParameterVoiceKind(score *Score, kind string) string {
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
	for _, kit := range score.Kits {
		if kit.Name == kind {
			return "drums"
		}
	}
	if notationModeledPiano(score, kind) {
		return "piano"
	}
	if notationModeledKeys(score, kind) {
		return keyboard.FamilyOf(keyboard.ID(kind)).String()
	}
	if !notationHasDeclaredVoice(score, kind) {
		switch kind {
		case "analog":
			return "studio_analog"
		case "bass", "pluck", "choir", "wind", "orch", "solo":
			return kind
		}
	}
	if _, ok := modal.ParseTrackKind(kind); ok {
		return "modal"
	}
	return "instrument"
}

func notationHasDeclaredVoice(score *Score, kind string) bool {
	if scoreHasSampler(score, kind) {
		return true
	}
	for _, instrument := range score.Instruments {
		if instrument.Name == kind {
			return true
		}
	}
	for _, kit := range score.Kits {
		if kit.Name == kind {
			return true
		}
	}
	return false
}

func notationModeledPiano(score *Score, kind string) bool {
	if kind != "piano" || scoreHasSampler(score, kind) {
		return false
	}
	for _, instrument := range score.Instruments {
		if instrument.Name == kind {
			return false
		}
	}
	for _, kit := range score.Kits {
		if kit.Name == kind {
			return false
		}
	}
	return true
}

// sceneRangeError is a complete range message that names the path and value,
// so it is reported without the "invalid value for" prefix.
type sceneRangeError string

func (e sceneRangeError) Error() string { return string(e) }

// validateSceneValue accepts the values the registry accepts for a live
// setting. The error says what the setting expects in the registry's own terms,
// so it never shows the text of a Go parse error.
func validateSceneValue(descriptor paramdefs.Descriptor, path, source string) error {
	if source == "off" && descriptor.Off {
		return nil
	}
	if descriptor.Curve == "toggle" {
		if source == "on" || source == "off" || source == "true" || source == "false" {
			return nil
		}
	}
	for _, candidate := range descriptor.Values {
		if source == candidate {
			return nil
		}
	}
	value, unit, err := notationBaseValue(source)
	if err != nil {
		return sceneValueMismatch(descriptor, source)
	}
	if paramdefs.IsTrackSend(descriptor) && unit == "db" {
		// A send takes dB as a track block's send line does.
		if math.IsNaN(value) || value < paramdefs.SendMinDB || value > paramdefs.SendMaxDB {
			return fmt.Errorf("%s is outside the send level range %ddB to %ddB", source, paramdefs.SendMinDB, paramdefs.SendMaxDB)
		}
		return nil
	}
	want := strings.ToLower(descriptor.Unit)
	if want == "bpm" || want == "ratio" || want == "" || want == "semitone" || want == "cent" {
		want = "unit"
	}
	if unit != want {
		return sceneValueMismatch(descriptor, source)
	}
	if descriptor.Curve == "toggle" {
		if value != 0 && value != 1 || value < descriptor.Min || value > descriptor.Max {
			return sceneValueMismatch(descriptor, source)
		}
		return nil
	}
	if message := paramdefs.RangeMessage(descriptor, path, source); message != "" {
		return sceneRangeError(message)
	}
	if math.IsNaN(value) || math.IsInf(value, 0) || value < descriptor.Min || value > descriptor.Max {
		return fmt.Errorf("%s is outside the range %s", source, sceneValueRange(descriptor))
	}
	if descriptor.Type == "integer" && value != math.Trunc(value) {
		return fmt.Errorf("%s must be a whole number", source)
	}
	return nil
}

// validateRangeValue keeps macro and MIDI ranges in the control's linear unit.
func validateRangeValue(d paramdefs.Descriptor, path, source string) error {
	if paramdefs.IsTrackSend(d) {
		_, unit, err := notationBaseValue(source)
		if err == nil && unit == "db" {
			return fmt.Errorf("a send range takes linear gain from 0 to 1; got %s", source)
		}
	}
	return validateSceneValue(d, path, source)
}

// sceneValueMismatch reports a value of the wrong kind, such as 5 for a
// frequency or a word for a number.
func sceneValueMismatch(descriptor paramdefs.Descriptor, source string) error {
	return fmt.Errorf("expected %s; got %s", sceneValueExpectation(descriptor), source)
}

// sceneValueExpectation says in plain words what a registered setting accepts.
// The example is the registry default, so it is always inside the range.
func sceneValueExpectation(descriptor paramdefs.Descriptor) string {
	if descriptor.Curve == "toggle" {
		return "on or off"
	}
	words := append([]string(nil), descriptor.Values...)
	if descriptor.Off {
		words = append(words, "off")
	}
	if descriptor.Curve == "enum" {
		return "one of " + strings.Join(words, ", ")
	}
	example := sceneValueNumber(descriptor, descriptor.Default)
	if paramdefs.IsTrackSend(descriptor) {
		return paramdefs.UnitExpectation(descriptor)
	}
	if descriptor.Off && (descriptor.Default < descriptor.Min || descriptor.Default > descriptor.Max) {
		// The default is off, which is no number in the range.
		example = sceneValueNumber(descriptor, descriptor.Min)
	}
	var expected string
	switch strings.ToLower(descriptor.Unit) {
	case "hz":
		expected = "a frequency in Hz or kHz, such as " + example
	case "ms":
		expected = "a time in ms or s, such as " + example
	case "db":
		expected = "a level in dB, such as " + example
	case "semitone":
		expected = "a number of semitones, such as " + example
	case "cent":
		expected = "a number of cents, such as " + example
	default:
		expected = "a plain number, such as " + example
	}
	switch len(words) {
	case 0:
	case 1:
		expected += ", or " + words[0]
	default:
		expected += ", or one of " + strings.Join(words, ", ")
	}
	return expected
}

// sceneValueRange writes the registry range with the setting's unit, such as
// "20Hz to 8000Hz".
func sceneValueRange(descriptor paramdefs.Descriptor) string {
	low, high := strconv.FormatFloat(descriptor.Min, 'f', -1, 64), strconv.FormatFloat(descriptor.Max, 'f', -1, 64)
	switch strings.ToLower(descriptor.Unit) {
	case "hz", "ms", "db":
		return low + descriptor.Unit + " to " + high + descriptor.Unit
	case "semitone":
		return low + " to " + high + " semitones"
	case "cent":
		return low + " to " + high + " cents"
	}
	return low + " to " + high
}

// sceneValueNumber writes one registry number with the setting's unit.
func sceneValueNumber(descriptor paramdefs.Descriptor, value float64) string {
	text := strconv.FormatFloat(value, 'f', -1, 64)
	switch strings.ToLower(descriptor.Unit) {
	case "hz", "ms", "db":
		return text + descriptor.Unit
	}
	return text
}

// notationBaseValue is the shared source-number parser, paramdefs.ParseBase.
func notationBaseValue(source string) (float64, string, error) { return paramdefs.ParseBase(source) }

func contains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

// ParameterVoiceKind names the voice family of a track kind in the parameter
// registry: acid, drums, guitar, piano, a modeled keyboard family, or
// instrument for authored voices.
func ParameterVoiceKind(score *Score, kind string) string {
	return notationParameterVoiceKind(score, kind)
}

// firstReverbReturn names the reverb in return slot B, the first reverb the
// score declares outside the master chain that gets an instance ("" without
// one), as the compiler takes it (project.ReverbReturns).
func firstReverbReturn(score *Score) string {
	for _, effect := range score.Effects {
		if effect.Kind == "reverb" && !effectOnMaster(score, effect.Name) && !effectInsertedOnTrackOrBus(score, effect.Name) && effectGetsInstance(score, effect.Name) {
			return effect.Name
		}
	}
	return ""
}

// isReverbReturn reports whether name is a reverb return of the score.
func isReverbReturn(score *Score, name string) bool {
	for _, effect := range score.Effects {
		if effect.Name == name {
			return effect.Kind == "reverb" && !effectOnMaster(score, name) && !effectInsertedOnTrackOrBus(score, name) && effectGetsInstance(score, name)
		}
	}
	return false
}

func effectInsertedOnTrackOrBus(score *Score, name string) bool {
	for _, track := range score.Tracks {
		for _, param := range track.Params {
			if param.Name == "insert" {
				for _, field := range insertStageNames(param.Value) {
					if field == name {
						return true
					}
				}
			}
		}
	}
	for _, bus := range score.Buses {
		if bus.Name == "music" || bus.Name == "sfx" {
			continue
		}
		for _, param := range bus.Params {
			if param.Name == "insert" {
				for _, field := range insertStageNames(param.Value) {
					if field == name {
						return true
					}
				}
			}
		}
	}
	return false
}

// effectGetsInstance mirrors the compiler's choice of runtime effects
// (project's routedEffects): in edition 2 an effect from a library gets an
// instance only when a track or bus sends to it or inserts it; a scene that
// only addresses it does not.
func effectGetsInstance(score *Score, name string) bool {
	if score.Version == 1 || score.Origins[name].Library == "" {
		return true
	}
	routed := func(params []Param) bool {
		for _, param := range params {
			switch param.Name {
			case "insert":
				for _, field := range strings.Fields(param.Value) {
					if field == name {
						return true
					}
				}
			case "send":
				if param.Target == name {
					return true
				}
			}
		}
		return false
	}
	for _, track := range score.Tracks {
		if routed(track.Params) {
			return true
		}
	}
	for _, bus := range score.Buses {
		if routed(bus.Params) {
			return true
		}
	}
	return false
}

// scoreEffectKind reports the kind of a declared effect of the score.
func scoreEffectKind(score *Score) func(string) (string, bool) {
	return func(name string) (string, bool) {
		for _, effect := range score.Effects {
			if effect.Name == name {
				return effect.Kind, true
			}
		}
		return "", false
	}
}

// compInsertRefusalDetail adds to a scene-setting refusal what the project's
// lane and macro refusals say for a compressor: which tracks insert it and what
// to write instead. It is "" for any other kind of effect.
func compInsertRefusalDetail(score *Score, effectName, effectKind, setting string) string {
	if effectKind != "comp" {
		return ""
	}
	kindByName := make(map[string]string, len(score.Effects))
	for _, e := range score.Effects {
		kindByName[e.Name] = e.Kind
	}
	var owners []string
	chains := map[string][]string{}
	for _, track := range score.Tracks {
		for _, param := range track.Params {
			if param.Name != "insert" {
				continue
			}
			names := insertStageNames(param.Value)
			inserted := false
			for _, name := range names {
				inserted = inserted || name == effectName
			}
			if !inserted {
				continue
			}
			owners = append(owners, track.Name)
			for _, name := range names {
				if kindByName[name] == "comp" {
					chains[track.Name] = append(chains[track.Name], name)
				}
			}
		}
	}
	_, live := serialInsertEffectParamPath(effectKind, setting)
	return paramdefs.CompInsertRefusalDetail(effectName, owners, chains, false, live, setting)
}

// groupBusesInserting names the group buses (not music or sfx) whose insert
// chain holds the effect.
func groupBusesInserting(score *Score, effectName string) []string {
	var names []string
	for _, bus := range score.Buses {
		if bus.Name == "music" || bus.Name == "sfx" {
			continue
		}
		for _, param := range bus.Params {
			if param.Name == "insert" {
				for _, name := range insertStageNames(param.Value) {
					if name == effectName {
						names = append(names, bus.Name)
					}
				}
			}
		}
	}
	return names
}

// notationBusInsertSlot is the bus slot row that moves a setting of an effect
// inserted on exactly one group bus, or the refusal that says why there is
// none. It reads the score as written; the project's resolver
// (project.resolveBusInsertSlot) makes the same choice from the compiled
// effect and refuses what the notation cannot see.
func notationBusInsertSlot(score *Score, effectName, kind, setting string) (paramdefs.Descriptor, string, string) {
	if paramdefs.InsertKindControls(kind) == nil {
		return paramdefs.Descriptor{}, "", paramdefs.InsertKindRefusal(effectName, kind)
	}
	buses := groupBusesInserting(score, effectName)
	var tracks []string
	for _, track := range score.Tracks {
		for _, param := range track.Params {
			if param.Name == "insert" {
				for _, name := range insertStageNames(param.Value) {
					if name == effectName {
						tracks = append(tracks, track.Name)
					}
				}
			}
		}
	}
	onMusic := false
	for _, bus := range score.Buses {
		if bus.Name == "music" {
			for _, param := range bus.Params {
				if param.Name == "insert" {
					for _, name := range insertStageNames(param.Value) {
						onMusic = onMusic || name == effectName
					}
				}
			}
		}
	}
	switch {
	case onMusic:
		return paramdefs.Descriptor{}, "", paramdefs.InsertMusicBusRefusal(effectName)
	case len(buses) != 1 || len(tracks) > 0:
		return paramdefs.Descriptor{}, "", paramdefs.InsertBusOwnerRefusal(effectName, buses, tracks)
	}
	control, ok := paramdefs.InsertControlIndex(kind, setting)
	if !ok {
		return paramdefs.Descriptor{}, "", paramdefs.InsertSettingRefusal(effectName, kind, setting)
	}
	stage := -1
	for _, bus := range score.Buses {
		if bus.Name != buses[0] {
			continue
		}
		for _, param := range bus.Params {
			if param.Name == "insert" {
				for i, name := range insertStageNames(param.Value) {
					if name == effectName {
						stage = i
					}
				}
			}
		}
	}
	if stage < 0 || stage >= paramdefs.InsertSlotStages {
		return paramdefs.Descriptor{}, "", fmt.Sprintf("effect %s is stage %d of the insert chain of bus %s, and only the first %d stages have live controls", effectName, stage+1, buses[0], paramdefs.InsertSlotStages)
	}
	descriptor, _ := paramdefs.InsertBusSlotDescriptor(kind, stage, control)
	return descriptor, buses[0], ""
}
