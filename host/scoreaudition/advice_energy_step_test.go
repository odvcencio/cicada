package scoreaudition

import (
	"strings"
	"testing"
)

func energySection(name string, from, to int, lufs float64) SectionReport {
	return SectionReport{Name: name, FromBar: from, ToBar: to, IntegratedLUFS: fptr(lufs)}
}

func energyStepAdvice(sections []SectionReport) []Advice {
	r := &Report{Score: Facts{FromBar: 1}, Loudness: &LoudnessReport{}, Sections: sections}
	var out []Advice
	for _, a := range buildAdvice(r, nil) {
		if a.Code == "energy_step_flat" {
			out = append(out, a)
		}
	}
	return out
}

// TestEnergyStepFlatIgnoresSectionsUnderFourBars guards the rule that the
// integrated loudness of a short section is not compared: a one-bar fill that
// is the loudest section must not be named, and the step is taken between the
// sections of at least minEnergyStepBars bars. The case is trial/garage/a0.json
// of the skill audit: groove (7 bars) and a one-bar edit that was 0.5 LU
// above it.
func TestEnergyStepFlatIgnoresSectionsUnderFourBars(t *testing.T) {
	if minEnergyStepBars != 4 {
		t.Fatalf("minEnergyStepBars = %d, want 4", minEnergyStepBars)
	}
	t.Run("a one-bar fill is never the loudest section", func(t *testing.T) {
		got := energyStepAdvice([]SectionReport{
			energySection("intro", 1, 4, -26.3),
			energySection("groove", 5, 11, -26.2),
			energySection("edit", 12, 12, -25.7), // one bar, loudest overall
			energySection("break", 13, 15, -33.5),
		})
		if len(got) != 1 {
			t.Fatalf("advice = %+v, want one energy_step_flat", got)
		}
		if got[0].Where.Section != "groove" || got[0].Measured == nil || *got[0].Measured != 0.1 {
			t.Fatalf("advice names %+v measured %v; want groove, 0.1 LU above intro", got[0].Where, got[0].Measured)
		}
		if strings.Contains(got[0].Message, "edit") || !strings.Contains(got[0].Message, "intro") {
			t.Fatalf("message %q names the fill or omits the compared section", got[0].Message)
		}
	})
	t.Run("a short section between two long ones is skipped", func(t *testing.T) {
		got := energyStepAdvice([]SectionReport{
			energySection("verse", 1, 8, -14),
			energySection("lift", 9, 10, -30), // two bars, skipped
			energySection("chorus", 11, 18, -13.5),
		})
		if len(got) != 1 || got[0].Where.Section != "chorus" || !strings.Contains(got[0].Message, "section verse") {
			t.Fatalf("advice = %+v, want chorus compared with verse", got)
		}
	})
	t.Run("exactly four bars qualifies", func(t *testing.T) {
		got := energyStepAdvice([]SectionReport{energySection("a", 1, 4, -14), energySection("b", 5, 8, -13)})
		if len(got) != 1 || got[0].Where.Section != "b" {
			t.Fatalf("advice = %+v, want b compared with a", got)
		}
	})
	t.Run("three bars does not", func(t *testing.T) {
		got := energyStepAdvice([]SectionReport{energySection("a", 1, 4, -14), energySection("b", 5, 7, -13)})
		if len(got) != 0 {
			t.Fatalf("advice = %+v, want none: the only longer section has nothing before it", got)
		}
	})
	t.Run("a clear step gives no advice", func(t *testing.T) {
		got := energyStepAdvice([]SectionReport{energySection("a", 1, 8, -20), energySection("b", 9, 16, -14)})
		if len(got) != 0 {
			t.Fatalf("advice = %+v, want none for a 6 LU step", got)
		}
	})
	t.Run("only short sections give no advice", func(t *testing.T) {
		got := energyStepAdvice([]SectionReport{energySection("a", 1, 2, -14), energySection("b", 3, 3, -13)})
		if len(got) != 0 {
			t.Fatalf("advice = %+v, want none", got)
		}
	})
}
