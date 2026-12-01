package project

import (
	"m31labs.dev/cicada/host/keyboard"
	"strings"

	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/notation"
)

// checkParamRanges compares every voice, drum, effect, master-chain and track-EQ
// setting in a score with the host parameter table (package paramdefs: the
// registry plus HostOnly). It runs before the kernel compilers, reports every
// out-of-range setting in the score, and names the parameter, the value as
// written and the allowed range. The kernel Validate functions stay as the
// backstop; a test keeps the table and the kernel in agreement.
//
// The returned set holds the value position of each reported setting, so the
// compilers that follow can skip those settings and not repeat the error in
// less specific words.
func checkParamRanges(score *notation.Score) ([]notation.Diagnostic, map[notation.Position]bool) {
	var diagnostics []notation.Diagnostic
	flagged := map[notation.Position]bool{}
	report := func(param notation.Param, descriptor paramdefs.Descriptor, label, patch string, keyboard bool) {
		if strings.HasPrefix(param.Value, "\"") {
			return
		}
		message := ""
		if keyboard {
			message = keysRangeMessage(patch, descriptor, label+" "+param.Name, param.Name, param.Value)
		} else {
			message = paramdefs.RangeMessage(descriptor, label+" "+param.Name, param.Value)
		}
		if message == "" {
			return
		}
		position := param.ValuePosition
		if position.Line == 0 {
			position = param.Position
		}
		flagged[param.ValuePosition] = true
		diagnostics = append(diagnostics, notation.Diagnostic{Code: "CICADA-PARAM", Severity: "error", Message: message, Position: position})
	}
	customKits := make(map[string]bool, len(score.Kits))
	for _, kit := range score.Kits {
		customKits[kit.Name] = true
	}
	for _, track := range score.Tracks {
		if customKits[track.Kind] {
			continue // lane bindings give these tracks their own parameter names
		}
		voice := notation.ParameterVoiceKind(score, track.Kind)
		if voice == "instrument" {
			continue // authored parameters declare no bounds
		}
		// A modeled keyboard track is compiled by KeysSpecFromValues for every
		// setting it accepts, the ones it inherits from the piano included.
		keyboard := false
		switch voice {
		case "ep", "clav", "organ", "fm", "analog", "strings":
			keyboard = true
		}
		for _, param := range track.Params {
			if param.Name == "octave" {
				continue // checked with the instrument octave rules
			}
			if descriptor, ok := paramdefs.TrackParam(voice, param.Name); ok {
				report(param, descriptor, track.Kind, track.Kind, keyboard)
			}
		}
	}
	master := map[string]bool{}
	for _, param := range score.Master {
		if param.Name == "insert" {
			for _, name := range strings.Fields(param.Value) {
				master[name] = true
			}
		}
	}
	for _, effect := range score.Effects {
		kind := effect.Kind
		if kind == "" {
			kind = effect.Name
		}
		for _, param := range effect.Params {
			if param.Name == "sidechain" {
				continue // names a bus, which a score can declare
			}
			lookup := param.Name
			if kind == "eq" {
				if _, field, ok := eqBandParam(param.Name); ok {
					lookup = field
				}
			}
			if descriptor, ok := paramdefs.DeviceParam(kind, lookup, master[effect.Name]); ok {
				report(param, descriptor, kind, "", false)
			}
		}
	}
	return diagnostics, flagged
}

// withoutFlagged returns the track without the settings that the range check
// already reported.
func withoutFlagged(track notation.Track, flagged map[notation.Position]bool) notation.Track {
	if len(flagged) == 0 {
		return track
	}
	kept := make([]notation.Param, 0, len(track.Params))
	for _, param := range track.Params {
		if !flagged[param.ValuePosition] {
			kept = append(kept, param)
		}
	}
	track.Params = kept
	return track
}

// keysRangeMessage is the pre-check for a setting on a modeled keyboard track.
// It reads the value and compares it with the functions KeysSpecFromValues and
// host/keyboard.Validate use, so it differs from the compiler only in the
// message text. A value that is not a plain number in the parameter's unit is
// left to the compiler, which reports it.
func keysRangeMessage(patch string, descriptor paramdefs.Descriptor, label, name, literal string) string {
	value, err := projectValue(literal)
	if err != nil || value.Unit == "enum" {
		return ""
	}
	for _, p := range keyboard.Parameters(patch) {
		if p.Name != name {
			continue
		}
		n, err := keysNumber(p, name, value)
		if err != nil {
			return ""
		}
		low, high := keysOutsideTolerance(p, n)
		if !low && !high {
			low, high = keyboard.OutsideFloat32(p, float32(n))
		}
		if low || high {
			return paramdefs.RangeText(descriptor, label, literal, low)
		}
	}
	return ""
}
