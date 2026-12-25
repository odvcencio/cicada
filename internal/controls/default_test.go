package controls_test

import (
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/controls"
	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel/dsp/granular"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/fx/ampcab"
	"m31labs.dev/cicada/kernel/fx/chorus"
	"m31labs.dev/cicada/kernel/fx/pro"
	"m31labs.dev/cicada/kernel/voice/piano"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// value reads a source literal as the typed project does.
func value(literal string) project.Value {
	n, unit, err := paramdefs.ParseBase(literal)
	if err != nil {
		return project.Value{Unit: "enum", Text: literal}
	}
	return project.Value{Unit: unit, Number: &n}
}

// compiled returns what a compiler builds from one setting, or from none
// when literal is empty. ok is false for an owner this test does not cover.
func compiled(owner controls.Owner, c controls.Control, literal string) (any, bool, error) {
	values := map[string]project.Value{}
	params := []notation.Param{}
	if literal != "" {
		values[c.Name] = value(literal)
		params = append(params, notation.Param{Name: c.Name, Value: literal})
	}
	effect := map[string]func(map[string]project.Value) (any, error){
		"drive": func(v map[string]project.Value) (any, error) {
			p, err := project.DriveParamsFromValues(v)
			if err != nil {
				return nil, err
			}
			s, err := project.DriveStudioFromValues(v)
			return struct {
				Params fx.DriveParams
				Studio *fx.DriveStudioParams
			}{Params: p, Studio: s}, err
		},
		"delay": func(v map[string]project.Value) (any, error) {
			p, err := project.DelayParamsFromValues(v)
			if err != nil {
				return nil, err
			}
			s, err := project.DelayStudioFromValues(v)
			return struct {
				Params fx.DelayParams
				Studio *fx.DelayStudioParams
			}{Params: p, Studio: s}, err
		},
		"reverb": func(v map[string]project.Value) (any, error) { return project.ReverbParamsFromValues(v) },
		"chorus": func(v map[string]project.Value) (any, error) {
			p, err := project.ChorusParamsFromValues(v)
			if err != nil {
				return nil, err
			}
			s, err := project.ChorusStudioFromValues(v)
			return struct {
				Params chorus.Params
				Studio *chorus.StudioParams
			}{Params: p, Studio: s}, err
		},
		"deesser": func(v map[string]project.Value) (any, error) { return project.DeesserParamsFromValues(v) },
		"ampcab": func(v map[string]project.Value) (any, error) {
			p, err := project.AmpCabParamsFromValues(v)
			if err != nil {
				return nil, err
			}
			s, err := project.AmpCabStudioFromValues(v)
			return struct {
				Params ampcab.Params
				Studio *ampcab.StudioParams
			}{Params: p, Studio: s}, err
		},
		"tape":      func(v map[string]project.Value) (any, error) { return project.TapeParamsFromValues(v) },
		"multiband": func(v map[string]project.Value) (any, error) { return project.MultibandParamsFromValues(v) },
		"phaser": func(v map[string]project.Value) (any, error) {
			p, err := project.PhaserParamsFromValues(v)
			if err != nil {
				return nil, err
			}
			s, err := project.PhaserStudioFromValues(v)
			return struct {
				Params pro.PhaserParams
				Studio *pro.PhaserStudioParams
			}{Params: p, Studio: s}, err
		},
		"bitcrush": func(v map[string]project.Value) (any, error) { return project.BitcrushParamsFromValues(v) },
		"clipper":  func(v map[string]project.Value) (any, error) { return project.ClipperParamsFromValues(v) },
		"gate": func(v map[string]project.Value) (any, error) {
			p, _, err := project.GateParamsFromValues(v)
			return p, err
		},
		"comp": func(v map[string]project.Value) (any, error) {
			p, _, err := project.CompSpecFromValues(v)
			if err != nil {
				return nil, err
			}
			s, err := project.CompStudioFromValues(v)
			return struct {
				Params fx.CompParams
				Studio *fx.CompStudioParams
			}{Params: p, Studio: s}, err
		},
	}
	switch owner.Kind {
	case controls.KindPatch:
		if c.Name == "octave" {
			return nil, false, nil
		}
		spec, err := project.KeysSpecFromValues(owner.Name, values)
		return spec, true, err
	case controls.KindEffect:
		compile, ok := effect[owner.Name]
		if !ok || c.Name == "sidechain" {
			return nil, false, nil
		}
		v, err := compile(values)
		return v, true, err
	case controls.KindVoice:
		track := notation.Track{Kind: owner.Name, Params: params}
		switch owner.Name {
		case "acid":
			if c.Name == "octave" {
				return nil, false, nil
			}
			v, err := project.CompileAcidParams(track)
			return v, true, err
		case "drums":
			v, err := project.CompileDrumParams(track)
			return v, true, err
		case "guitar":
			if c.Name == "octave" || c.Name == "experimental" {
				return nil, false, nil
			}
			track.Params = append(track.Params, notation.Param{Name: "experimental", Value: "on"})
			v, err := project.CompileGuitarParams(track)
			return v, true, err
		case "wavetable":
			if c.Name == "octave" {
				return nil, false, nil
			}
			v, err := project.CompileWavetableParams(track)
			return v, true, err
		case "granular":
			if c.Name == "octave" {
				return nil, false, nil
			}
			p, err := project.CompileGranularParams(track)
			if err != nil {
				return nil, true, err
			}
			s, err := project.CompileGranularStudio(track)
			return struct {
				Params granular.Params
				Studio *granular.StudioParams
			}{Params: p, Studio: s}, true, err
		case "bowed", "brass":
			if c.Name == "octave" {
				return nil, false, nil
			}
			cfg, err := project.CompileEnsembleConfig(track)
			return cfg, true, err
		case "bass", "pluck":
			if c.Name == "octave" {
				return nil, false, nil
			}
			cfg, err := project.CompilePluckedParams(track)
			return cfg, true, err
		case "choir":
			if c.Name == "octave" {
				return nil, false, nil
			}
			cfg, err := project.CompileChoirParams(track)
			return cfg, true, err
		case "wind":
			if c.Name == "octave" {
				return nil, false, nil
			}
			cfg, err := project.CompileWindParams(track)
			return cfg, true, err
		case "orch":
			if c.Name == "octave" {
				return nil, false, nil
			}
			cfg, err := project.CompileOrchParams(track)
			return cfg, true, err
		case "handperc":
			cfg, err := project.CompileHandPercParams(track)
			return cfg, true, err
		case "analog":
			if c.Name == "octave" {
				return nil, false, nil
			}
			cfg, err := project.CompileAnalogParams(track)
			return cfg, true, err
		case "solo":
			if c.Name == "octave" {
				return nil, false, nil
			}
			cfg, err := project.CompileSoloParams(track)
			return cfg, true, err
		case "piano":
			if c.Name == "octave" {
				return nil, false, nil
			}
			sustain, params, err := project.CompilePianoParams(track)
			return struct {
				Sustain float32
				Params  *piano.Params
			}{Sustain: sustain, Params: params}, true, err
		}
		if strings.HasPrefix(owner.Name, "model_") && c.Name == "sustain" {
			v, err := project.CompileModalSustain(track)
			return v, true, err
		}
	}
	return nil, false, nil
}

// Writing a control at the default the catalog states builds exactly what
// leaving it out builds, so the default an agent reads is the one in effect.
func TestCatalogDefaultsAreTheDefaultsInEffect(t *testing.T) {
	catalog := controls.All()
	checked := 0
	for _, c := range catalog.Controls {
		owner, _ := catalog.Owner(c.Owner)
		if c.Default == nil || c.Refused {
			continue
		}
		without, covered, err := compiled(owner, c, "")
		if !covered {
			continue
		}
		if err != nil {
			t.Fatalf("%s: the owner does not build without settings: %v", c.ID, err)
		}
		with, _, err := compiled(owner, c, controls.Example(c))
		if err != nil {
			t.Errorf("%s = %s: %v", c.ID, controls.Example(c), err)
			continue
		}
		if !reflect.DeepEqual(with, without) {
			t.Errorf("%s: the catalog default %s builds something other than leaving it out", c.ID, controls.Example(c))
		}
		checked++
	}
	if checked < 600 {
		t.Fatalf("only %d defaults checked", checked)
	}
	t.Logf("%d defaults checked against their compilers", checked)
}

// The clipper's settings that a macro, a lane or a scene refuses as "no live
// controls yet" are the controls the catalog lists for it.
func TestStaticClipperSettingsMatchTheCatalog(t *testing.T) {
	var names []string
	for _, c := range controls.All().Controls {
		if c.Owner == "clipper" {
			names = append(names, c.Name)
		}
	}
	if !reflect.DeepEqual(names, paramdefs.StaticEffectSettings["clipper"]) {
		t.Fatalf("catalog %v, paramdefs %v", names, paramdefs.StaticEffectSettings["clipper"])
	}
}
