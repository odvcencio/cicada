package production

import (
	"maps"
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestStageDomain(t *testing.T) {
	if len(StageSpecs) == 0 {
		t.Fatal("StageSpecs is empty")
	}

	reject := func(label string, stage Stage) {
		t.Helper()
		stage.Bypass = true
		if _, err := stage.definition(); err == nil {
			t.Errorf("%s: accepted invalid stage with bypass", label)
		}
	}

	seenStages := make(map[string]bool, len(StageSpecs))
	for si, spec := range StageSpecs {
		if spec.ID == "" || strings.TrimSpace(spec.ID) != spec.ID {
			t.Errorf("StageSpecs[%d] has invalid ID %q", si, spec.ID)
		}
		if seenStages[spec.ID] {
			t.Errorf("duplicate stage ID %q", spec.ID)
		}
		seenStages[spec.ID] = true

		if got, ok := LookupStage(spec.ID); !ok || !reflect.DeepEqual(got, spec) {
			t.Errorf("LookupStage(%q) = (%#v, %v), want (%#v, true)", spec.ID, got, ok, spec)
		}

		dialIDs := make(map[string]bool, len(spec.Controls))
		defaults := make(map[string]float64, len(spec.Controls))
		wantSettings := append([]setting(nil), spec.Fixed...)
		for di, dial := range spec.Controls {
			if dial.ID == "" || strings.TrimSpace(dial.ID) != dial.ID ||
				strings.ContainsAny(dial.ID, " \t\r\n") {
				t.Errorf("%s control %d has invalid dial ID %q", spec.ID, di, dial.ID)
			}
			if dialIDs[dial.ID] {
				t.Errorf("%s has duplicate dial ID %q", spec.ID, dial.ID)
			}
			dialIDs[dial.ID] = true

			if math.IsNaN(dial.Min) || math.IsInf(dial.Min, 0) ||
				math.IsNaN(dial.Max) || math.IsInf(dial.Max, 0) ||
				math.IsNaN(dial.Default) || math.IsInf(dial.Default, 0) ||
				!(dial.Min < dial.Max) || dial.Default < dial.Min || dial.Default > dial.Max {
				t.Errorf("%s dial %q has invalid range/default: %v..%v default %v",
					spec.ID, dial.ID, dial.Min, dial.Max, dial.Default)
			}

			defaults[dial.ID] = dial.Default
			wantSettings = append(wantSettings, setting{name: dial.ID, value: number(dial.Default) + dial.Unit})
		}

		stage := NewStage(spec.ID)
		if stage.Kind != spec.ID {
			t.Errorf("NewStage(%q).Kind = %q", spec.ID, stage.Kind)
		}
		if stage.Bypass {
			t.Errorf("NewStage(%q) defaults to bypass", spec.ID)
		}
		if !maps.Equal(stage.Values, defaults) {
			t.Errorf("NewStage(%q).Values = %#v, want defaults %#v", spec.ID, stage.Values, defaults)
		}

		before := maps.Clone(stage.Values)
		def, err := stage.definition()
		if err != nil {
			t.Errorf("NewStage(%q).definition(): %v", spec.ID, err)
		} else {
			if def.kind != spec.Kind {
				t.Errorf("%s definition kind = %q, want %q", spec.ID, def.kind, spec.Kind)
			}
			if len(def.settings) != len(wantSettings) {
				t.Errorf("%s definition has %d settings, want %d", spec.ID, len(def.settings), len(wantSettings))
			} else {
				for i, want := range wantSettings {
					if def.settings[i] != want {
						t.Errorf("%s definition setting %d = %#v, want %#v", spec.ID, i, def.settings[i], want)
					}
				}
			}
		}
		if !maps.Equal(stage.Values, before) {
			t.Errorf("%s definition mutated stage defaults", spec.ID)
		}

		extraID := "__stage_domain_extra__"
		for dialIDs[extraID] {
			extraID += "_"
		}
		extra := NewStage(spec.ID)
		if extra.Values == nil {
			extra.Values = make(map[string]float64)
		}
		extra.Values[extraID] = 0
		reject(spec.ID+" extra setting", extra)

		for _, dial := range spec.Controls {
			missing := NewStage(spec.ID)
			delete(missing.Values, dial.ID)
			reject(spec.ID+" missing "+dial.ID, missing)

			for _, bad := range []struct {
				label string
				value float64
			}{
				{"below minimum", math.Nextafter(dial.Min, math.Inf(-1))},
				{"above maximum", math.Nextafter(dial.Max, math.Inf(1))},
				{"+Inf", math.Inf(1)},
				{"-Inf", math.Inf(-1)},
				{"NaN", math.NaN()},
			} {
				invalid := NewStage(spec.ID)
				if invalid.Values == nil {
					invalid.Values = make(map[string]float64)
				}
				invalid.Values[dial.ID] = bad.value
				reject(spec.ID+" "+dial.ID+" "+bad.label, invalid)
			}
		}

		if len(spec.Controls) > 0 {
			dial := spec.Controls[0]
			first, second := NewStage(spec.ID), NewStage(spec.ID)
			if first.Values == nil {
				first.Values = make(map[string]float64)
			}
			first.Values[dial.ID] = math.NaN()
			if !maps.Equal(second.Values, defaults) {
				t.Errorf("NewStage(%q) instances share mutable defaults", spec.ID)
			}
			if fresh := NewStage(spec.ID); !maps.Equal(fresh.Values, defaults) {
				t.Errorf("mutating a %q stage changed future defaults", spec.ID)
			}
			first.Values[dial.ID] = defaults[dial.ID]
		}
	}

	unknown := "stage-domain-test-unknown"
	for seenStages[unknown] {
		unknown += "_"
	}
	if _, ok := LookupStage(unknown); ok {
		t.Errorf("LookupStage accepted unknown ID %q", unknown)
	}
	reject("unknown stage", Stage{Kind: unknown})
}

func TestSynthDomain(t *testing.T) {
	source := func(wave string, semitones, cents int, level float64) Oscillator {
		return Oscillator{Wave: wave, Semitones: semitones, Cents: cents, Level: level}
	}
	newValid := func() Synth {
		return Synth{
			Mode:      "mono",
			Sources:   []Oscillator{source("sine", 0, 0, 1)},
			Filter:    "svf",
			Resonance: 0.4,
			DecayMS:   100,
			Sustain:   0.5,
			RateHz:    1,
			Route:     "pitch",
		}
	}

	type testCase struct {
		name    string
		edit    func(*Synth)
		wantErr bool
	}
	tests := []testCase{
		{name: "defaults"},
		{
			name: "minimum boundaries",
			edit: func(s *Synth) {
				s.Sources[0] = source("sine", -24, -100, 1)
				s.Resonance, s.DecayMS, s.Sustain = 0, 1, 0
				s.RateHz, s.Sweep = 0.05, -3
			},
		},
		{
			name: "maximum boundaries",
			edit: func(s *Synth) {
				s.Mode = "poly"
				s.Sources[0] = source("noise", 24, 100, 1)
				s.Filter, s.Resonance = "highpass", 0.85
				s.DecayMS, s.Sustain, s.RateHz = 3000, 1, 18
				s.Route, s.Sweep = "volume", 3
			},
		},
		{
			name: "three sources with muted peers",
			edit: func(s *Synth) {
				s.Mode = "poly"
				s.Sources = []Oscillator{
					source("sine", -24, -100, 0),
					source("saw", 0, 0, 1),
					source("noise", 24, 100, 0),
				}
			},
		},
		{
			name: "poly mode",
			edit: func(s *Synth) { s.Mode = "poly" },
		},
		{
			name: "saw wave",
			edit: func(s *Synth) { s.Sources[0].Wave = "saw" },
		},
		{
			name: "square wave",
			edit: func(s *Synth) { s.Sources[0].Wave = "square" },
		},
		{
			name: "pulse wave",
			edit: func(s *Synth) { s.Sources[0].Wave = "pulse" },
		},
		{
			name: "noise wave",
			edit: func(s *Synth) { s.Sources[0].Wave = "noise" },
		},
		{
			name: "ladder filter",
			edit: func(s *Synth) { s.Filter = "ladder" },
		},
		{
			name: "bandpass filter",
			edit: func(s *Synth) { s.Filter = "bandpass" },
		},
		{
			name: "highpass filter",
			edit: func(s *Synth) { s.Filter = "highpass" },
		},
		{
			name: "filter route",
			edit: func(s *Synth) { s.Route = "filter" },
		},
		{
			name: "volume route",
			edit: func(s *Synth) { s.Route = "volume" },
		},
		{
			name:    "no sources",
			edit:    func(s *Synth) { s.Sources = nil },
			wantErr: true,
		},
		{
			name: "four sources",
			edit: func(s *Synth) {
				s.Sources = make([]Oscillator, 4)
				for i := range s.Sources {
					s.Sources[i] = source("sine", 0, 0, 1)
				}
			},
			wantErr: true,
		},
		{
			name: "long source list",
			edit: func(s *Synth) {
				s.Sources = make([]Oscillator, 64)
				for i := range s.Sources {
					s.Sources[i] = source("sine", 0, 0, 1)
				}
			},
			wantErr: true,
		},
		{
			name: "all sources silent",
			edit: func(s *Synth) {
				s.Sources = []Oscillator{source("sine", 0, 0, 0)}
			},
			wantErr: true,
		},
		{name: "empty mode", edit: func(s *Synth) { s.Mode = "" }, wantErr: true},
		{name: "unknown mode", edit: func(s *Synth) { s.Mode = "duo" }, wantErr: true},
		{name: "mode whitespace", edit: func(s *Synth) { s.Mode = " poly" }, wantErr: true},
		{name: "mode injection", edit: func(s *Synth) { s.Mode = "poly;panic()" }, wantErr: true},
		{name: "unknown wave", edit: func(s *Synth) { s.Sources[0].Wave = "triangle" }, wantErr: true},
		{name: "wave whitespace", edit: func(s *Synth) { s.Sources[0].Wave = "sine " }, wantErr: true},
		{name: "wave injection", edit: func(s *Synth) { s.Sources[0].Wave = "saw;panic()" }, wantErr: true},
		{name: "unknown filter", edit: func(s *Synth) { s.Filter = "comb" }, wantErr: true},
		{name: "filter whitespace", edit: func(s *Synth) { s.Filter = " svf" }, wantErr: true},
		{name: "filter injection", edit: func(s *Synth) { s.Filter = "svf;panic()" }, wantErr: true},
		{name: "unknown route", edit: func(s *Synth) { s.Route = "velocity" }, wantErr: true},
		{name: "route whitespace", edit: func(s *Synth) { s.Route = "pitch\t" }, wantErr: true},
		{name: "route injection", edit: func(s *Synth) { s.Route = "pitch;panic()" }, wantErr: true},
		{name: "semitones below minimum", edit: func(s *Synth) { s.Sources[0].Semitones = -25 }, wantErr: true},
		{name: "semitones above maximum", edit: func(s *Synth) { s.Sources[0].Semitones = 25 }, wantErr: true},
		{name: "cents below minimum", edit: func(s *Synth) { s.Sources[0].Cents = -101 }, wantErr: true},
		{name: "cents above maximum", edit: func(s *Synth) { s.Sources[0].Cents = 101 }, wantErr: true},
		{name: "level below minimum", edit: func(s *Synth) { s.Sources[0].Level = -0.001 }, wantErr: true},
		{name: "level above maximum", edit: func(s *Synth) { s.Sources[0].Level = 1.001 }, wantErr: true},
		{name: "resonance below minimum", edit: func(s *Synth) { s.Resonance = -0.001 }, wantErr: true},
		{name: "resonance above maximum", edit: func(s *Synth) { s.Resonance = 0.851 }, wantErr: true},
		{name: "decay below minimum", edit: func(s *Synth) { s.DecayMS = 0 }, wantErr: true},
		{name: "decay above maximum", edit: func(s *Synth) { s.DecayMS = 3001 }, wantErr: true},
		{name: "sustain below minimum", edit: func(s *Synth) { s.Sustain = -0.001 }, wantErr: true},
		{name: "sustain above maximum", edit: func(s *Synth) { s.Sustain = 1.001 }, wantErr: true},
		{name: "rate below minimum", edit: func(s *Synth) { s.RateHz = 0.049 }, wantErr: true},
		{name: "rate above maximum", edit: func(s *Synth) { s.RateHz = 18.001 }, wantErr: true},
		{name: "sweep below minimum", edit: func(s *Synth) { s.Sweep = -3.001 }, wantErr: true},
		{name: "sweep above maximum", edit: func(s *Synth) { s.Sweep = 3.001 }, wantErr: true},
	}

	maxInt := int(^uint(0) >> 1)
	minInt := -maxInt - 1
	tests = append(tests,
		testCase{name: "semitones minimum integer", edit: func(s *Synth) { s.Sources[0].Semitones = minInt }, wantErr: true},
		testCase{name: "semitones maximum integer", edit: func(s *Synth) { s.Sources[0].Semitones = maxInt }, wantErr: true},
		testCase{name: "cents minimum integer", edit: func(s *Synth) { s.Sources[0].Cents = minInt }, wantErr: true},
		testCase{name: "cents maximum integer", edit: func(s *Synth) { s.Sources[0].Cents = maxInt }, wantErr: true},
		testCase{name: "decay minimum integer", edit: func(s *Synth) { s.DecayMS = minInt }, wantErr: true},
		testCase{name: "decay maximum integer", edit: func(s *Synth) { s.DecayMS = maxInt }, wantErr: true},
	)

	nonFinite := []struct {
		name  string
		value float64
	}{
		{name: "NaN", value: math.NaN()},
		{name: "+Inf", value: math.Inf(1)},
		{name: "-Inf", value: math.Inf(-1)},
	}
	floatFields := []struct {
		name string
		set  func(*Synth, float64)
	}{
		{name: "level", set: func(s *Synth, v float64) { s.Sources[0].Level = v }},
		{name: "resonance", set: func(s *Synth, v float64) { s.Resonance = v }},
		{name: "sustain", set: func(s *Synth, v float64) { s.Sustain = v }},
		{name: "rate", set: func(s *Synth, v float64) { s.RateHz = v }},
		{name: "sweep", set: func(s *Synth, v float64) { s.Sweep = v }},
	}
	for _, field := range floatFields {
		field := field
		for _, value := range nonFinite {
			value := value
			tests = append(tests, testCase{
				name:    field.name + " " + value.name,
				edit:    func(s *Synth) { field.set(s, value.value) },
				wantErr: true,
			})
		}
	}

	for _, tc := range tests {

		t.Run(tc.name, func(t *testing.T) {
			s := newValid()
			if tc.edit != nil {
				tc.edit(&s)
			}
			err := s.validate()
			if (err != nil) != tc.wantErr {
				t.Fatalf("validate() error = %v, wantErr %t", err, tc.wantErr)
			}
		})
	}
}
