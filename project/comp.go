package project

import (
	"fmt"
	"m31labs.dev/cicada/internal/paramdefs"
	"math"
	"strings"

	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/fx/pro"
)

// CompSpecFromValues lowers a built-in music-bus compressor declaration.
// An empty sidechain uses the music bus itself; a named track is external.
func CompSpecFromValues(values map[string]Value) (fx.CompParams, string, error) {
	params := fx.DefaultCompParams()
	var sidechain string
	for _, name := range sortedKeys(values) {
		value := values[name]
		switch name {
		case "detect":
			if value.Unit != "enum" || value.Number != nil {
				return params, sidechain, fmt.Errorf("compressor detect requires peak or rms")
			}
			switch value.Text {
			case "peak":
				params.Detect = fx.PeakDetector
			case "rms":
				params.Detect = fx.RMSDetector
			default:
				return params, sidechain, fmt.Errorf("compressor detect requires peak or rms")
			}
		case "threshold":
			if value.Unit != "db" || value.Number == nil {
				return params, sidechain, fmt.Errorf("compressor threshold requires dB")
			}
			params.Threshold = *value.Number
		case "ratio":
			if value.Unit != "unit" || value.Number == nil {
				return params, sidechain, fmt.Errorf("compressor ratio requires a unitless value")
			}
			params.Ratio = *value.Number
		case "knee":
			if value.Unit != "db" || value.Number == nil {
				return params, sidechain, fmt.Errorf("compressor knee requires dB")
			}
			params.Knee = *value.Number
		case "attack":
			if value.Unit != "ms" || value.Number == nil {
				return params, sidechain, fmt.Errorf("compressor attack requires milliseconds")
			}
			params.AttackMs = *value.Number
		case "release":
			if value.Unit != "ms" || value.Number == nil {
				return params, sidechain, fmt.Errorf("compressor release requires milliseconds")
			}
			params.ReleaseMs = *value.Number
		case "makeup":
			if value.Unit == "enum" && value.Number == nil && value.Text == "auto" {
				params.MakeupAuto, params.MakeupDB = true, 0
			} else if value.Unit == "db" && value.Number != nil {
				params.MakeupAuto, params.MakeupDB = false, *value.Number
			} else {
				return params, sidechain, fmt.Errorf("compressor makeup requires auto or dB")
			}
		case "sidechain":
			if value.Unit != "enum" || value.Number != nil || !validID(value.Text) {
				return params, sidechain, fmt.Errorf("compressor sidechain requires a track ID")
			}
			sidechain = value.Text
		case "mix":
			if value.Unit != "unit" || value.Number == nil {
				return params, sidechain, fmt.Errorf("compressor mix requires a unitless value")
			}
			params.Mix = *value.Number
		case "key_highpass", "key_lowpass":
			// The key filter belongs to the track or group bus stage, not to
			// fx.CompParams: CompKeyFromValues reads it, and
			// CompKeyPlacementError refuses it anywhere else.
			if _, err := compKeyHz(name, value); err != nil {
				return params, sidechain, err
			}
		case "character", "sc_highpass", "warmth":
			// Native studio analog compressor options: validated here and
			// lowered by CompStudioFromValues.
			if _, err := CompStudioFromValues(map[string]Value{name: value}); err != nil {
				return params, sidechain, err
			}
		default:
			return params, sidechain, fmt.Errorf("unknown compressor parameter %s", name)
		}
	}
	if err := params.Validate(); err != nil {
		return params, sidechain, err
	}
	return params, sidechain, nil
}

// CompStudioFromValues lowers optional native studio analog compressor
// settings. It returns nil when all studio settings are at legacy defaults.
func CompStudioFromValues(values map[string]Value) (*fx.CompStudioParams, error) {
	studio := fx.DefaultCompStudioParams()
	for _, name := range sortedKeys(values) {
		value := values[name]
		switch name {
		case "character":
			if value.Unit != "enum" || value.Number != nil {
				return nil, fmt.Errorf("compressor character requires clean, vca, opto or fet")
			}
			ch, ok := fx.ParseCompCharacter(value.Text)
			if !ok {
				return nil, fmt.Errorf("compressor character %s is not one of clean, vca, opto, fet", value.Text)
			}
			studio.Character = ch
		case "sc_highpass":
			if value.Unit != "hz" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return nil, fmt.Errorf("compressor sc_highpass requires Hz")
			}
			studio.SCHighpassHz = *value.Number
		case "warmth":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) {
				return nil, fmt.Errorf("compressor warmth requires a unitless value")
			}
			studio.Warmth = *value.Number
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

// compKeyHz reads one key filter setting: off (0) or a frequency in hertz
// within the filter's range.
func compKeyHz(name string, v Value) (float64, error) {
	lo, hi := float64(pro.KeyHighpassMinHz), float64(pro.KeyHighpassMaxHz)
	if name == "key_lowpass" {
		lo, hi = pro.KeyLowpassMinHz, pro.KeyLowpassMaxHz
	}
	if v.Unit == "enum" && v.Number == nil && v.Text == "off" {
		return 0, nil
	}
	if v.Unit != "hz" || v.Number == nil || v.Text != "" || math.IsNaN(*v.Number) || math.IsInf(*v.Number, 0) {
		return 0, fmt.Errorf("compressor %s requires off or hertz", name)
	}
	if *v.Number < lo || *v.Number > hi {
		return 0, fmt.Errorf("compressor %s must be off or %g to %g Hz", name, lo, hi)
	}
	return *v.Number, nil
}

// CompKeyFromValues lowers the key filter settings of a compressor on a track
// or a group bus. It returns nil when neither setting is on, so a compressor
// without a key filter keeps its detector exactly.
func CompKeyFromValues(values map[string]Value) (*pro.KeyFilterParams, error) {
	var key pro.KeyFilterParams
	for _, name := range []string{"key_highpass", "key_lowpass"} {
		v, ok := values[name]
		if !ok {
			continue
		}
		hz, err := compKeyHz(name, v)
		if err != nil {
			return nil, err
		}
		if name == "key_highpass" {
			key.HighpassHz = hz
		} else {
			key.LowpassHz = hz
		}
	}
	if !key.Active() {
		return nil, nil
	}
	if key.Validate() != nil {
		return nil, fmt.Errorf("compressor key_highpass must be below key_lowpass")
	}
	return &key, nil
}

// compKeyName returns the first key filter setting an effect writes with a
// value other than off, or "". Writing the default, off, is writing nothing.
func compKeyName(values map[string]Value) string {
	for _, name := range []string{"key_highpass", "key_lowpass"} {
		if v, ok := values[name]; ok && !(v.Unit == "enum" && v.Number == nil && v.Text == "off") {
			return name
		}
	}
	return ""
}

// CompKeyPlacementError refuses a key filter on a compressor that is not on a
// track or a group bus, one that has no sidechain track to filter, and a
// high-pass that is not below the low-pass. The music-bus compressor is keyed
// inside the core kernel and the master compressor takes no key. The error
// starts with its diagnostic code and names the effect.
func CompKeyPlacementError(p *Project, effect Effect) error {
	name := compKeyName(effect.Params)
	if name == "" {
		return nil
	}
	if musicHasInsert(p, effect.ID) || MasterHasInsert(p, effect.ID) || !trackHasInsert(p, effect.ID) && !groupBusHasInsert(p, effect.ID) {
		return fmt.Errorf("CICADA-UNSUPPORTED: effect %s: %s is for a compressor on a track or a group bus", effect.ID, name)
	}
	if _, err := CompKeyFromValues(effect.Params); err != nil {
		return fmt.Errorf("CICADA-PARAM: effect %s: %w", effect.ID, err)
	}
	if _, ok := effect.Params["sidechain"]; !ok {
		return fmt.Errorf("CICADA-PARAM: effect %s: %s needs a sidechain track: add sidechain = <track>", effect.ID, name)
	}
	return nil
}

// onMusicBus reports whether a compressor is the music bus's compressor: it is
// inserted on bus music, or it is declared and inserted nowhere (the music bus
// takes it). A master compressor and a track or group-bus compressor are not.
func onMusicBus(p *Project, effect Effect) bool {
	return musicHasInsert(p, effect.ID) || !trackHasInsert(p, effect.ID) && !groupBusHasInsert(p, effect.ID) && !MasterHasInsert(p, effect.ID)
}

// CompMusicLimitError refuses a written threshold, ratio or attack on the
// music bus's compressor outside that compressor's live rows (fx.comp.*, in
// the core table: -40 dB to 0 dB, 1 to 20, 0.1 ms to 100 ms).
//
// The invariant: where a live row exists for a setting, a written value is
// inside that row's range. At each loop wrap the engine returns a lane's
// control to its authored value through the row check, and a written value the
// row refuses stops the transport (FaultParam). A compressor on a track or a
// group bus has live rows that take the wider native range
// (track.comp.*), so only the music bus is held to the old limits. The error
// starts with its diagnostic code.
func CompMusicLimitError(p *Project, effect Effect) error {
	if semanticEffectKind(effect) != "comp" || !onMusicBus(p, effect) {
		return nil
	}
	number := func(name string) (float64, bool) {
		v, ok := effect.Params[name]
		if !ok || v.Number == nil {
			return 0, false
		}
		return *v.Number, true
	}
	// Every setting out of range is named, in one sentence.
	var is, takes, way []string
	if v, ok := number("threshold"); ok && v < fx.CompPortableThresholdMinDB {
		is, takes, way = append(is, fmt.Sprintf("threshold is %g dB", v)), append(takes, fmt.Sprintf("%g dB to 0 dB", fx.CompPortableThresholdMinDB)), append(way, "-60 dB")
	}
	if v, ok := number("ratio"); ok && v > fx.CompPortableRatioMax {
		is, takes, way = append(is, fmt.Sprintf("ratio is %g", v)), append(takes, fmt.Sprintf("1 to %g", fx.CompPortableRatioMax)), append(way, "a ratio up to 100")
	}
	if v, ok := number("attack"); ok && v < fx.CompPortableAttackMinMs {
		is, takes, way = append(is, fmt.Sprintf("attack is %g ms", v)), append(takes, fmt.Sprintf("%g ms to 100 ms", fx.CompPortableAttackMinMs)), append(way, "0.01 ms")
	}
	if len(is) == 0 {
		return nil
	}
	// The sentence starts "effect <name>:" so a diagnostic is placed at the
	// effect's setting, as every other effect refusal is.
	return fmt.Errorf("CICADA-PARAM: effect %s: %s; the music bus's compressor takes %s; %s %s", effect.ID, strings.Join(is, " and "), strings.Join(takes, " and "), musicWayOut, strings.Join(way, " and "))
}

// musicWayOut is the advice that ends a music-bus limit refusal. It is true
// for a native build; a portable image takes no wider range on any track.
const musicWayOut = "put the compressor on a track or a group bus for"

// PortableMusicLimitMessage rewrites a music-bus limit refusal for the browser
// profile, where the advice is false: a portable image refuses a track
// compressor outside -40 dB to 0 dB, 1 to 20 and 0.1 ms to 100 ms as well. Any
// other message comes back unchanged.
func PortableMusicLimitMessage(message string) string {
	i := strings.Index(message, "; "+musicWayOut)
	if i < 0 || !strings.Contains(message, "the music bus's compressor takes") {
		return message
	}
	return message[:i] + "; portable images take these limits on every compressor (-40 dB to 0 dB, 1 to 20, 0.1 ms to 100 ms)"
}

// PortableMasterMessage rewrites the refusal of a live control on a master
// effect for the browser profile, where a group bus is no way out.
func PortableMasterMessage(message string) string { return paramdefs.PortableMasterMessage(message) }

// PortableCompRefusals lists what keeps a compressor effect out of a portable
// browser image: a threshold, ratio or attack outside the portable kernel's
// range (fx.CompPortableThresholdMinDB and its two neighbours), and a key
// filter. A compressor that sits only on the master chain is not part of the
// image. Each message names the effect and the setting.
func PortableCompRefusals(p *Project, effect Effect) []string {
	if semanticEffectKind(effect) != "comp" {
		return nil
	}
	if MasterHasInsert(p, effect.ID) && !trackHasInsert(p, effect.ID) && !groupBusHasInsert(p, effect.ID) && !musicHasInsert(p, effect.ID) {
		return nil
	}
	var messages []string
	number := func(name string) (float64, bool) {
		v, ok := effect.Params[name]
		if !ok || v.Number == nil {
			return 0, false
		}
		return *v.Number, true
	}
	if v, ok := number("threshold"); ok && v < fx.CompPortableThresholdMinDB {
		messages = append(messages, fmt.Sprintf("effect %s sets threshold %g dB; portable images take %g dB to 0 dB", effect.ID, v, fx.CompPortableThresholdMinDB))
	}
	if v, ok := number("ratio"); ok && v > fx.CompPortableRatioMax {
		messages = append(messages, fmt.Sprintf("effect %s sets ratio %g; portable images take 1 to %g", effect.ID, v, fx.CompPortableRatioMax))
	}
	if v, ok := number("attack"); ok && v < fx.CompPortableAttackMinMs {
		messages = append(messages, fmt.Sprintf("effect %s sets attack %g ms; portable images take %g ms to 100 ms", effect.ID, v, fx.CompPortableAttackMinMs))
	}
	if key, err := CompKeyFromValues(effect.Params); err == nil && key != nil {
		messages = append(messages, fmt.Sprintf("effect %s filters its key, which portable images do not have", effect.ID))
	}
	if studio, err := CompStudioFromValues(effect.Params); err == nil && studio != nil {
		messages = append(messages, fmt.Sprintf("effect %s uses studio compressor options, which portable images do not have", effect.ID))
	}
	return messages
}
