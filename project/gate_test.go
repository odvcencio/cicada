package project

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/notation"
)

func gateValues(settings map[string]Value) map[string]Value { return settings }

func num(n float64, unit string) Value { return Value{Unit: unit, Number: &n} }

func TestGateParamsFromValuesReadsEverySetting(t *testing.T) {
	p, sc, err := GateParamsFromValues(gateValues(map[string]Value{
		"threshold": num(-30, "db"), "range": num(40, "db"), "ratio": num(4, "unit"), "hysteresis": num(6, "db"),
		"attack": num(2, "ms"), "hold": num(20, "ms"), "release": num(200, "ms"), "lookahead": num(3, "ms"),
		"key_highpass": num(150, "hz"), "key_lowpass": num(8000, "hz"),
		"sidechain": {Unit: "enum", Text: "kick"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if sc != "kick" || p.ThresholdDB != -30 || p.RangeDB != 40 || p.Ratio != 4 || p.HysteresisDB != 6 ||
		p.AttackMS != 2 || p.HoldMS != 20 || p.ReleaseMS != 200 || p.LookaheadMS != 3 || p.KeyHighpassHz != 150 || p.KeyLowpassHz != 8000 {
		t.Fatalf("settings not read: %+v sidechain %q", p, sc)
	}
	d, sc, err := GateParamsFromValues(map[string]Value{})
	if err != nil || sc != "" || d.ThresholdDB != -40 || d.RangeDB != 60 || d.Ratio != 100 || d.HysteresisDB != 3 ||
		d.AttackMS != 1 || d.HoldMS != 50 || d.ReleaseMS != 120 || d.LookaheadMS != 0 || d.KeyHighpassHz != 0 || d.KeyLowpassHz != 0 {
		t.Fatalf("defaults wrong: %+v %q %v", d, sc, err)
	}
	off := map[string]Value{"key_highpass": {Unit: "enum", Text: "off"}, "key_lowpass": {Unit: "enum", Text: "off"}}
	if p, _, err := GateParamsFromValues(off); err != nil || p.KeyHighpassHz != 0 || p.KeyLowpassHz != 0 {
		t.Fatalf("off not read: %+v %v", p, err)
	}
}

func TestGateParamsFromValuesRefusesAndNamesTheSetting(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value Value
		want  string
	}{
		{"threshold", num(1, "db"), "gate threshold must be -80 to 0 dB"},
		{"threshold", num(-81, "db"), "gate threshold must be -80 to 0 dB"},
		{"threshold", num(-40, "ms"), "gate threshold requires db"},
		{"range", num(91, "db"), "gate range must be 0 to 90 dB"},
		{"ratio", num(0.5, "unit"), "gate ratio must be 1 to 100"},
		{"ratio", num(101, "unit"), "gate ratio must be 1 to 100"},
		{"hysteresis", num(13, "db"), "gate hysteresis must be 0 to 12 dB"},
		{"attack", num(0.01, "ms"), "gate attack must be 0.05 to 250 ms"},
		{"attack", num(251, "ms"), "gate attack must be 0.05 to 250 ms"},
		{"hold", num(2001, "ms"), "gate hold must be 0 to 2000 ms"},
		{"release", num(4, "ms"), "gate release must be 5 to 4000 ms"},
		{"lookahead", num(11, "ms"), "gate lookahead must be 0 to 10 ms"},
		{"key_highpass", num(19, "hz"), "gate key_highpass must be off or 20 to 2000 Hz"},
		{"key_highpass", num(2001, "hz"), "gate key_highpass must be off or 20 to 2000 Hz"},
		{"key_lowpass", num(199, "hz"), "gate key_lowpass must be off or 200 to 20000 Hz"},
		{"key_lowpass", num(20001, "hz"), "gate key_lowpass must be off or 200 to 20000 Hz"},
		{"key_lowpass", Value{Unit: "enum", Text: "on"}, "gate key_lowpass requires off or hertz"},
		{"sidechain", num(1, "unit"), "gate sidechain requires a track ID"},
		{"mix", num(1, "unit"), "unknown gate parameter mix"},
	} {
		_, _, err := GateParamsFromValues(map[string]Value{tc.name: tc.value})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want %q", tc.name, err, tc.want)
		}
	}
}

func TestGateCompilesOntoTrackAndBusAndRefusesMasterAndMusic(t *testing.T) {
	source := `cicada 2
fx tight gate { threshold = -35dB lookahead = 2ms sidechain = beat }
fx hush gate { ratio = 2 }
bus pads { insert = hush }
track lead acid { insert = tight  out = pads }
track beat drums {}
pattern phrase acid { 1 . 3 . }
pattern kick drums { bd: x... }
scene main { lead = phrase beat = kick }
song { main }
`
	p := masterProject(t, source)
	cfg, err := CompileEngine(p, 48000, 128)
	if err != nil {
		t.Fatalf("CompileEngine: %v", err)
	}
	stage := cfg.Track[0].InsertChain[0]
	if stage.Kind != engine.TrackEffectGate || stage.Gate == nil || stage.Gate.ThresholdDB != -35 || stage.SidechainTrack != 2 {
		t.Fatalf("gate stage = %+v", stage)
	}
	if len(cfg.GroupBuses) != 1 || cfg.GroupBuses[0].InsertChain[0].Kind != engine.TrackEffectGate || cfg.GroupBuses[0].InsertChain[0].Gate.Ratio != 2 {
		t.Fatalf("bus gate missing: %+v", cfg.GroupBuses)
	}
	for _, bad := range []struct{ name, source, want string }{
		{"master", "cicada 2\nfx g gate {}\ntrack t acid {}\npattern p acid { 1 }\nscene m { t = p }\nsong { m }\nmaster { insert = g }\n", "master"},
		{"self", "cicada 2\nfx g gate { sidechain = t }\ntrack t acid { insert = g }\npattern p acid { 1 }\nscene m { t = p }\nsong { m }\n", "cannot sidechain off itself"},
		{"music", "cicada 2\nfx g gate { sidechain = music }\ntrack t acid { insert = g }\npattern p acid { 1 }\nscene m { t = p }\nsong { m }\n", "must name a track"},
	} {
		if got := validateText(t, bad.source); !strings.Contains(got, bad.want) {
			t.Errorf("%s: got %q, want %q", bad.name, got, bad.want)
		}
	}
}

// validateText parses and validates a score and returns the first error text.
func validateText(t *testing.T, source string) string {
	t.Helper()
	score, ds := parseForGate(source)
	for _, d := range ds {
		if d.Severity == "error" {
			return d.Message
		}
	}
	p, ds := FromScore(score)
	for _, d := range ds {
		if d.Severity == "error" {
			return d.Message
		}
	}
	if p == nil {
		return "no project"
	}
	if err := ValidateProject(p); err != nil {
		return err.Error()
	}
	return ""
}

func parseForGate(source string) (*notation.Score, []notation.Diagnostic) {
	return notation.Parse([]byte(source))
}
