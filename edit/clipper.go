package edit

import (
	"encoding/json"
	"strings"

	"m31labs.dev/cicada/internal/paramdefs"
)

// clipperSettingNames are the settings of a clipper, in the order the manual
// lists them. The ranges are in kernel/fx/pro/clipper.go
// (ClipperParams.Validate) and the sentences in project/clipper.go; a test in
// this package compares them.
var clipperSettingNames = []string{"ceiling", "shape", "knee", "oversample", "mix"}

// clipperDescriptor describes one clipper setting for addeffect and setparam.
func clipperDescriptor(field string) (paramdefs.Descriptor, bool) {
	d := paramdefs.Descriptor{ID: "fx.clipper." + field, Source: field, Scope: "global", Curve: "linear", DisplayStep: 0.01}
	switch field {
	case "ceiling":
		d.Unit, d.Min, d.Max = "dB", -24, 12
	case "shape":
		d.Curve, d.Values = "enum", []string{"hard", "soft"}
	case "knee":
		d.Unit, d.Min, d.Max = "dB", 0, 12
	case "oversample":
		d.Curve, d.Values = "enum", []string{"on", "off"}
	case "mix":
		d.Min, d.Max = 0, 1
	default:
		return paramdefs.Descriptor{}, false
	}
	return d, true
}

// ClipperSettingNames lists the clipper's settings, for tests.
func ClipperSettingNames() []string { return append([]string{}, clipperSettingNames...) }

// ClipperSettingDescriptor describes one clipper setting, for tests.
func ClipperSettingDescriptor(field string) (paramdefs.Descriptor, bool) {
	return clipperDescriptor(field)
}

// clipperSentences are the refusals of project.ClipperParamsFromValues, which
// is what cicada check prints, so an edit and a check refuse a value in the
// same words.
var clipperSentences = map[string]struct{ unit, rng string }{
	"ceiling":    {"clipper ceiling requires decibels, such as -4dB", "clipper ceiling must be -24 to 12 dB"},
	"shape":      {"clipper shape must be hard or soft", "clipper shape must be hard or soft"},
	"knee":       {"clipper knee requires decibels, such as 3dB", "clipper knee must be 0 to 12 dB"},
	"oversample": {"clipper oversample must be on or off", "clipper oversample must be on or off"},
	"mix":        {"clipper mix requires a plain number from 0 to 1", "clipper mix must be 0 to 1"},
}

// clipperLiteral turns one JSON value into the text of a clipper setting, or
// refuses it with the sentence check prints.
func clipperLiteral(descriptor paramdefs.Descriptor, raw json.RawMessage) (string, error) {
	sentence := clipperSentences[descriptor.Source]
	if descriptor.Curve == "enum" {
		// oversample also takes true and false, as the toggles do.
		if descriptor.Source == "oversample" {
			if on, err := jsonBool(raw); err == nil {
				if on {
					return "on", nil
				}
				return "off", nil
			}
		}
		value, err := jsonStringOrNumber(raw)
		if err != nil || !containsMixerString(descriptor.Values, value) {
			return "", invalidValue("%s", sentence.rng)
		}
		return value, nil
	}
	unit := ""
	if strings.EqualFold(descriptor.Unit, "db") {
		unit = "dB"
	}
	value, err := jsonStringOrNumber(raw)
	if err != nil {
		return "", invalidValue("%s", sentence.unit)
	}
	number, suffix, err := parseMixerUnitValue(value, unit)
	if err != nil || suffix != "" && suffix != unit {
		return "", invalidValue("%s", sentence.unit)
	}
	if number < descriptor.Min || number > descriptor.Max {
		return "", outOfRange(descriptor.Source, value, descriptor.Min, descriptor.Max, unit, sentence.rng)
	}
	return formatMixerNumber(roundMixer(number, descriptor.DisplayStep)) + unit, nil
}
