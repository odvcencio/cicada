package project

import (
	"strings"

	"m31labs.dev/cicada/notation"
)

// LocateError finds the source position of the declaration or setting that a
// whole-project validation message names. The semantic checks run after source
// lowering and carry no spans, so a diagnostic from them would otherwise sit at
// line 1, column 1 although the score names the cause. The message names an
// entity by a noun and an identifier ("effect glue", "track bars", "bus music");
// the first such pair that the score declares wins, and a setting of that entity
// whose name or value appears in the message narrows the result to the setting.
// The boolean is false when the message names nothing the score declares.
func LocateError(score *notation.Score, message string) (notation.Position, bool) {
	if score == nil {
		return notation.Position{}, false
	}
	words := messageWords(message)
	for i, word := range words {
		if word == "master" && score.HasMaster {
			return locateInParams(score.Master, words, firstParamPosition(score.Master)), true
		}
		if i+1 >= len(words) {
			continue
		}
		position, params, ok := declaration(score, word, words[i+1])
		if !ok {
			continue
		}
		return locateInParams(params, words, position), true
	}
	return notation.Position{}, false
}

// messageWords splits a message into identifier-shaped words. Dots separate
// the parts of a path such as send.reverb.
func messageWords(message string) []string {
	return strings.FieldsFunc(message, func(r rune) bool {
		return !(r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
	})
}

func firstParamPosition(params []notation.Param) notation.Position {
	if len(params) > 0 {
		return params[0].Position
	}
	return notation.Position{}
}

// locateInParams prefers a setting whose value is an identifier in the message
// (insert = glue), then one whose name is a word in the message (level), and
// otherwise keeps the declaration's own position.
func locateInParams(params []notation.Param, words []string, fallback notation.Position) notation.Position {
	named := map[string]bool{}
	for _, word := range words {
		named[word] = true
	}
	for _, param := range params {
		if param.Value != "" && named[param.Value] && param.ValuePosition.Line > 0 {
			return param.ValuePosition
		}
	}
	for _, param := range params {
		if named[param.Name] {
			if param.ValuePosition.Line > 0 {
				return param.ValuePosition
			}
			if param.Position.Line > 0 {
				return param.Position
			}
		}
	}
	return fallback
}

// declaration resolves "noun id" to the declaration the score holds, with the
// settings that belong to it.
func declaration(score *notation.Score, noun, id string) (notation.Position, []notation.Param, bool) {
	switch noun {
	case "effect", "compressor", "insert", "limiter", "reverb", "delay", "return":
		for _, effect := range score.Effects {
			if effect.Name == id && effect.Position.Line > 0 {
				return effect.Position, effect.Params, true
			}
		}
	case "track":
		for _, track := range score.Tracks {
			if track.Name == id && track.Position.Line > 0 {
				return track.Position, track.Params, true
			}
		}
	case "bus":
		for _, bus := range score.Buses {
			if bus.Name == id && bus.Position.Line > 0 {
				return bus.Position, bus.Params, true
			}
		}
	case "export":
		for _, export := range score.Exports {
			if export.Name == id && export.Position.Line > 0 {
				return export.Position, export.Params, true
			}
		}
	case "pattern":
		for _, pattern := range score.Patterns {
			if pattern.Name == id && pattern.Position.Line > 0 {
				return pattern.Position, nil, true
			}
		}
	case "scene":
		for _, scene := range score.Scenes {
			if scene.Name == id && scene.Position.Line > 0 {
				return scene.Position, nil, true
			}
		}
	case "instrument":
		for _, instrument := range score.Instruments {
			if instrument.Name == id && instrument.Position.Line > 0 {
				return instrument.Position, nil, true
			}
		}
	case "kit":
		for _, kit := range score.Kits {
			if kit.Name == id && kit.Position.Line > 0 {
				return kit.Position, nil, true
			}
		}
	case "sampler":
		for _, sampler := range score.Samplers {
			if sampler.Name == id && sampler.Position.Line > 0 {
				return sampler.Position, sampler.Params, true
			}
		}
	case "clip":
		for _, clip := range score.Clips {
			if clip.Name == id && clip.Position.Line > 0 {
				return clip.Position, clip.Params, true
			}
		}
	case "envelope", "lfo", "sway", "contour", "modulator":
		for _, modulator := range score.Modulators {
			if modulator.Name == id && modulator.Position.Line > 0 {
				return modulator.Position, modulator.Params, true
			}
		}
	}
	return notation.Position{}, nil, false
}

// projectErrorPosition is the position FromScore gives a whole-project
// validation failure: the declaration the message names, or the top of the file
// when it names none.
func projectErrorPosition(score *notation.Score, err error) notation.Position {
	if position, ok := LocateError(score, err.Error()); ok {
		return position
	}
	return notation.Position{Line: 1, Column: 1}
}
