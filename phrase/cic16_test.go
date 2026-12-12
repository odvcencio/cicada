package phrase

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
)

func cic16GeneratorBar(t *testing.T) (Params, seq.Pattern) {
	t.Helper()
	params := DefaultParams()
	params.Structure = A
	base, err := Generate(params)
	if err != nil {
		t.Fatal(err)
	}
	return params, base.Bars[0]
}

func cic16LockedAll(p seq.Pattern) uint64 {
	if p.Len >= 64 {
		return ^uint64(0)
	}
	return (uint64(1) << p.Len) - 1
}

func TestCIC16MutationRefusesFieldsTheGeneratorCannotReproduce(t *testing.T) {
	params, original := cic16GeneratorBar(t)
	locked := cic16LockedAll(original)

	cases := []struct {
		name   string
		mutate func(*seq.Pattern)
		want   []string
	}{
		{"step ticks", func(p *seq.Pattern) { p.StepTicks = 480 }, []string{"StepTicks"}},
		{"humanize", func(p *seq.Pattern) { p.Humanize = 7 }, []string{"Humanize"}},
		{"nudge", func(p *seq.Pattern) { seq.SetFeel(p, 6, 0) }, []string{"nudge"}},
		{"lane swing", func(p *seq.Pattern) { seq.SetFeel(p, 0, 481) }, []string{"lane swing"}},
		{"transpose", func(p *seq.Pattern) { p.Transpose = 1 }, []string{"Transpose"}},
		{"chords", func(p *seq.Pattern) {
			for i := uint8(0); i < p.Len; i++ {
				step, err := seq.UnpackStep(p.Steps[i])
				previous, prevErr := seq.UnpackStep(p.Steps[(int(i)+int(p.Len)-1)%int(p.Len)])
				if err != nil || prevErr != nil || !step.Gate || step.Tie || step.Slide || step.Ratchet != 1 || step.Note > 120 || previous.Slide {
					continue
				}
				p.Chords[i] = seq.ChordStep{Notes: [4]uint8{step.Note, step.Note + 4}, Count: 2}
				return
			}
			t.Fatal("generated bar has no chord-capable step")
		}, []string{"Chords"}},
		{"probability", func(p *seq.Pattern) {
			step, _ := seq.UnpackStep(p.Steps[0])
			step.Probability = 50
			p.Steps[0], _ = seq.PackStep(step)
		}, []string{"Probability"}},
		{"velocity", func(p *seq.Pattern) {
			step, _ := seq.UnpackStep(p.Steps[0])
			step.Velocity = 90
			p.Steps[0], _ = seq.PackStep(step)
		}, []string{"Velocity"}},
		{"combined timing and humanize", func(p *seq.Pattern) {
			p.StepTicks = 480
			p.Humanize = 7
		}, []string{"StepTicks", "Humanize"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			candidate := original
			tc.mutate(&candidate)
			result, err := Mutate(params, candidate, nil, locked)
			if err == nil {
				t.Fatalf("no-operation mutation accepted unsupported bar: %+v", result.Bars)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("refusal %q does not name %q", err.Error(), want)
				}
			}
			if len(result.Bars) != 0 || result.Notation != "" {
				t.Fatalf("refusal returned a result: %+v", result)
			}
			if _, err := Evolve(params, candidate, 1, 0); err == nil {
				t.Fatal("evolve accepted the unsupported bar Mutate refused")
			}
		})
	}
}

func TestCIC16MutationRefusesEachExpressionField(t *testing.T) {
	params, original := cic16GeneratorBar(t)
	cases := []struct {
		name  string
		field seq.Expression
		want  string
	}{
		{"PitchCents", seq.Expression{PitchCents: 25}, "PitchCents"},
		{"Pressure", seq.Expression{Pressure: .5}, "Pressure"},
		{"Timbre", seq.Expression{Timbre: .9}, "Timbre"},
		{"VibratoRateHz", seq.Expression{VibratoRateHz: 5}, "VibratoRateHz"},
		{"VibratoDepthCents", seq.Expression{VibratoDepthCents: 30}, "VibratoDepthCents"},
		{"Set", seq.Expression{Set: true}, "Set"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			candidate := original
			candidate.Expression = new([64]seq.Expression)
			candidate.Expression[0] = tc.field
			result, err := Mutate(params, candidate, nil, cic16LockedAll(original))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expression field %s: result %+v err %v, want refusal naming %q", tc.name, result, err, tc.want)
			}
			if len(result.Bars) != 0 || result.Notation != "" {
				t.Fatalf("refusal returned a result: %+v", result)
			}
		})
	}
}

func TestCIC16MutationRefusesPerformance(t *testing.T) {
	params, _ := cic16GeneratorBar(t)
	pattern := seq.Pattern{Len: 1, GatePercent: 55}
	pattern.Steps[0], _ = seq.PackStep(seq.Step{Ratchet: 1, Probability: 100, Velocity: 100})
	pattern.Performance = &seq.Performance{
		LengthTicks: 3840,
		Notes:       []seq.PerformedNote{{Tick: 0, EndTick: 240, Note: 60, Velocity: 100}},
	}
	if err := pattern.Validate(); err != nil {
		t.Fatalf("performance fixture invalid: %v", err)
	}
	result, err := Mutate(params, pattern, nil, 0)
	if err == nil || !strings.Contains(err.Error(), "Performance") {
		t.Fatalf("performance mutation: result %+v err %v, want refusal naming Performance", result, err)
	}
}

func TestCIC16NoOperationMutationPreservesSupportedBar(t *testing.T) {
	params, original := cic16GeneratorBar(t)
	result, err := Mutate(params, original, nil, cic16LockedAll(original))
	if err != nil {
		t.Fatal(err)
	}
	if result.Bars[0] != original {
		t.Fatalf("no-operation mutation changed the bar:\ngot  %+v\nwant %+v", result.Bars[0], original)
	}
	score, diagnostics := notation.Parse([]byte(result.Notation))
	for _, d := range diagnostics {
		if d.Severity == "error" {
			t.Fatalf("mutation source: %+v", d)
		}
	}
	compiled, err := compiledScenePattern(score, "a")
	if err != nil || compiled != result.Bars[0] {
		t.Fatalf("mutation source parity: %v", err)
	}

	// The default grid written explicitly is the same grid as zero.
	explicit := original
	explicit.StepTicks = uint16(seq.TicksPerStep)
	result, err = Mutate(params, explicit, nil, cic16LockedAll(original))
	if err != nil {
		t.Fatalf("explicit default grid refused: %v", err)
	}
	if result.Bars[0].GridTicks() != explicit.GridTicks() || result.Bars[0].Steps != original.Steps {
		t.Fatalf("explicit default grid changed music: %+v", result.Bars[0])
	}
}
