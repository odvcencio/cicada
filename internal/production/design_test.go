package production

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/edit"
)

func TestDesignedSounds(t *testing.T) {
	b := Blank()
	b.Synth.Sources = []Oscillator{{"saw", -7, 14, 0.9}, {"pulse", 0, -8, 0.5}, {"square", 12, 2, 0.2}}
	b.Motion = 0.41
	for _, filter := range []string{"svf", "ladder", "bandpass", "highpass"} {
		for _, route := range []string{"pitch", "volume", "filter"} {
			b.Synth.Filter, b.Synth.Route, b.Synth.Sweep = filter, route, -1.5
			if _, _, err := projectFiles(b); err != nil {
				t.Fatalf("%s %s: %v", filter, route, err)
			}
		}
	}
	b.Synth.Sources[2].Wave = "noise"
	b.Synth.Mode = "mono"
	for _, spec := range StageSpecs {
		t.Run(spec.ID, func(t *testing.T) {
			p := b
			for _, bound := range []string{"min", "default", "max"} {
				s := NewStage(spec.ID)
				for _, d := range spec.Controls {
					if bound == "min" {
						s.Values[d.ID] = d.Min
					}
					if bound == "max" {
						s.Values[d.ID] = d.Max
					}
				}
				p.Rack = []Stage{s}
				if _, _, err := projectFiles(p); err != nil {
					t.Fatalf("%s: %v", bound, err)
				}
			}
		})
	}
}

func TestEditableFactoryRacks(t *testing.T) {
	for id, ids := range Chains {
		p := Presets[0]
		p.Chain = id
		rack, err := p.EditableRack()
		if err != nil || len(rack) != len(ids) {
			t.Fatalf("%s: %v", id, err)
		}
		if len(ids) == 0 {
			continue
		}
		before, err := WAV(p)
		if err != nil {
			t.Fatal(err)
		}
		p.Chain, p.Rack = "rack", rack
		after, err := WAV(p)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatalf("%s changed audio after conversion: %v", id, err)
		}
	}
}

func TestDesignedRackInSession(t *testing.T) {
	p := Blank()
	p.Rack = []Stage{NewStage("peak"), NewStage("bitcrush"), NewStage("peak"), NewStage("drive")}
	p.Rack[1].Bypass = true
	p.Rack[2].Values["frequency"] = 440
	z, err := ZIP(p)
	if err != nil {
		t.Fatal(err)
	}
	q, err := ReadPatch(bytes.NewReader(z))
	if err != nil || !reflect.DeepEqual(p, q) {
		t.Fatalf("round trip: %v", err)
	}
	a, err := WAV(q)
	if err != nil {
		t.Fatal(err)
	}
	q.Rack[1].Bypass = false
	b, err := WAV(q)
	if err != nil || bytes.Equal(a, b) {
		t.Fatalf("bypass did not change audio: %v", err)
	}
	const score = "cicada 2\ntempo 108\ntrack keys piano {}\npattern motif { c4 . e4 . }\nscene first { keys = motif }\nsong { first*4 }\n"
	for _, mode := range []string{"voice", "rack", "new"} {
		track := "keys"
		if mode == "new" {
			track = "other"
		}
		env, err := SessionEdit(p, Target{Mode: mode, Track: track, Prefix: "mine"})
		if err != nil {
			t.Fatal(err)
		}
		result, err := edit.Apply([]byte(score), env, edit.Options{Compiler: sessionCompiler{}})
		if err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
		src := string(result.Source)
		if strings.Contains(src, "bitcrush") || strings.Contains(src, "instrument mine_synth") != (mode != "rack") || strings.Contains(src, "insert = mine_fx1_peak -> mine_fx3_peak -> mine_fx4_drive") != (mode != "voice") || strings.Contains(src, "frequency = 440Hz") != (mode != "voice") {
			t.Fatalf("%s: %s", mode, src)
		}
	}
}
