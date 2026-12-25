package project

import (
	"fmt"
	"math"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/notation"
)

func isDeclaredVoice(p *Project, kind string) bool {
	for _, inst := range p.Instruments {
		if inst.ID == kind {
			return true
		}
	}
	for _, kit := range p.Kits {
		if kit.ID == kind {
			return true
		}
	}
	for _, sampler := range p.Samplers {
		if sampler.Name == kind {
			return true
		}
	}
	return false
}

func isBuiltinBowed(p *Project, kind string) bool {
	return kind == "bowed" && !isDeclaredVoice(p, kind)
}

func isBuiltinBrass(p *Project, kind string) bool {
	return kind == "brass" && !isDeclaredVoice(p, kind)
}

var bowedSectionMap = map[string]struct {
	profile uint8
	rank    uint8
}{
	"violin":     {16, 0},
	"viola":      {17, 1},
	"cello":      {18, 1},
	"contrabass": {19, 2},
}

var brassSectionMap = map[string]struct {
	profile uint8
	rank    uint8
}{
	"trumpet":     {0, 0},
	"mellophone":  {1, 1},
	"trombone":    {2, 2},
	"sousaphone":  {3, 2},
	"french_horn": {4, 1},
	"tuba":        {5, 2},
}

var ensembleDynamicMap = map[string]uint8{
	"p":  0,
	"mf": 1,
	"f":  2,
	"ff": 3,
}

func ensembleVoiceCount(params map[string]Value) int {
	if value, ok := params["desks"]; ok && value.Number != nil && !math.IsNaN(*value.Number) && !math.IsInf(*value.Number, 0) {
		n := int(*value.Number)
		if n >= 1 && n <= 8 {
			return n
		}
	}
	return 4
}

func compileEnsembleValues(kind string, values map[string]Value) (*engine.BrassSectionConfig, error) {
	cfg := &engine.BrassSectionConfig{
		Desks:          4,
		Spread:         0.7,
		CorrelationRho: 0.35,
		Dynamic:        1,
	}
	if kind == "bowed" {
		cfg.Profile = 16 // violin
		cfg.RankGroup = 0
	} else {
		cfg.Profile = 0 // trumpet
		cfg.RankGroup = 0
	}
	for _, name := range sortedKeys(values) {
		value := values[name]
		switch name {
		case "section":
			if value.Unit != "enum" || value.Number != nil {
				return nil, fmt.Errorf("%s section requires a section name", kind)
			}
			if kind == "bowed" {
				entry, ok := bowedSectionMap[value.Text]
				if !ok {
					return nil, fmt.Errorf("bowed section %s is not one of violin, viola, cello, contrabass", value.Text)
				}
				cfg.Profile = entry.profile
				cfg.RankGroup = entry.rank
			} else {
				entry, ok := brassSectionMap[value.Text]
				if !ok {
					return nil, fmt.Errorf("brass section %s is not one of trumpet, mellophone, trombone, sousaphone, french_horn, tuba", value.Text)
				}
				cfg.Profile = entry.profile
				cfg.RankGroup = entry.rank
			}
		case "desks":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) ||
				math.Trunc(*value.Number) != *value.Number || *value.Number < 1 || *value.Number > 8 {
				return nil, fmt.Errorf("%s desks must be an integer from 1 to 8", kind)
			}
			cfg.Desks = uint8(*value.Number)
		case "dynamic":
			if value.Unit != "enum" || value.Number != nil {
				return nil, fmt.Errorf("%s dynamic requires p, mf, f or ff", kind)
			}
			dyn, ok := ensembleDynamicMap[value.Text]
			if !ok {
				return nil, fmt.Errorf("%s dynamic %s is not one of p, mf, f, ff", kind, value.Text)
			}
			cfg.Dynamic = dyn
		case "spread":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) || *value.Number < 0 || *value.Number > 1 {
				return nil, fmt.Errorf("%s spread must be a unitless value from 0 to 1", kind)
			}
			cfg.Spread = float32(*value.Number)
		case "cohesion":
			if value.Unit != "unit" || value.Number == nil || math.IsNaN(*value.Number) || math.IsInf(*value.Number, 0) || *value.Number < 0 || *value.Number > 1 {
				return nil, fmt.Errorf("%s cohesion must be a unitless value from 0 to 1", kind)
			}
			cfg.CorrelationRho = float32(*value.Number)
		case "octave":
			if err := validateOctaveValue(value); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("unknown %s parameter %s", kind, name)
		}
	}
	return cfg, nil
}

// BowedConfigFromValues compiles built-in bowed track settings into an ensemble configuration.
func BowedConfigFromValues(values map[string]Value) (*engine.BrassSectionConfig, error) {
	return compileEnsembleValues("bowed", values)
}

// BrassConfigFromValues compiles built-in brass track settings into an ensemble configuration.
func BrassConfigFromValues(values map[string]Value) (*engine.BrassSectionConfig, error) {
	return compileEnsembleValues("brass", values)
}

// CompileEnsembleConfig validates a source bowed or brass track.
func CompileEnsembleConfig(track notation.Track) (*engine.BrassSectionConfig, error) {
	values := make(map[string]Value, len(track.Params))
	for _, param := range track.Params {
		if isMixerSourceParam(param.Name) {
			continue
		}
		v, err := projectValue(param.Value)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", param.Name, err)
		}
		values[param.Name] = v
	}
	return compileEnsembleValues(track.Kind, values)
}
