package project

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/engine"
)

func TestBitcrushParams(t *testing.T) {
	p, err := BitcrushParamsFromValues(map[string]Value{"bits": num(8, "unit"), "rate": num(11025, "hz"), "mix": num(.5, "unit")})
	if err != nil || p.Bits != 8 || p.RateHz != 11025 || p.Mix != .5 {
		t.Fatalf("settings not read: %+v %v", p, err)
	}
	d, err := BitcrushParamsFromValues(map[string]Value{})
	if err != nil || d.Bits != 12 || d.RateHz != 26040 || d.Mix != 1 {
		t.Fatalf("defaults wrong: %+v %v", d, err)
	}
	for _, edge := range []map[string]Value{{"bits": num(4, "unit")}, {"bits": num(16, "unit")}, {"rate": num(2000, "hz")}, {"rate": num(48000, "hz")}, {"mix": num(0, "unit")}, {"mix": num(1, "unit")}} {
		if _, err := BitcrushParamsFromValues(edge); err != nil {
			t.Errorf("%v: %v", edge, err)
		}
	}
	for _, tc := range []struct {
		name  string
		value Value
		want  string
	}{
		{"bits", num(3, "unit"), "CICADA-PARAM: bitcrush bits must be a whole number from 4 to 16"},
		{"bits", num(17, "unit"), "CICADA-PARAM: bitcrush bits must be a whole number from 4 to 16"},
		{"bits", num(11.5, "unit"), "CICADA-PARAM: bitcrush bits must be a whole number from 4 to 16"},
		{"rate", num(1999, "hz"), "CICADA-PARAM: bitcrush rate must be 2000 to 48000 Hz"},
		{"rate", num(48001, "hz"), "CICADA-PARAM: bitcrush rate must be 2000 to 48000 Hz"},
		{"rate", num(26040, "unit"), "CICADA-PARAM: bitcrush rate requires hertz, such as 26040Hz"},
		{"rate", num(26040, "ms"), "CICADA-PARAM: bitcrush rate requires hertz, such as 26040Hz"},
		{"bits", num(12, "hz"), "CICADA-PARAM: bitcrush bits requires a plain number, such as 12"},
		{"mix", num(.5, "ms"), "CICADA-PARAM: bitcrush mix requires a plain number from 0 to 1"},
		{"mix", num(-.1, "unit"), "CICADA-PARAM: bitcrush mix must be 0 to 1"},
		{"mix", num(1.1, "unit"), "CICADA-PARAM: bitcrush mix must be 0 to 1"},
		{"depth", num(1, "unit"), "CICADA-PARAM: unknown bitcrush parameter depth"},
	} {
		_, err := BitcrushParamsFromValues(map[string]Value{tc.name: tc.value})
		if err == nil || err.Error() != tc.want {
			t.Errorf("%s: error = %v, want %q", tc.name, err, tc.want)
		}
	}
}

func TestBitcrushCompilesOntoTrackAndBusAndRefusesMaster(t *testing.T) {
	source := `cicada 2
fx crush bitcrush { bits = 10 rate = 20000Hz }
fx grit bitcrush { mix = 0.5 }
bus pads { insert = grit }
track lead acid { insert = crush  out = pads }
pattern phrase acid { 1 . 3 . }
scene main { lead = phrase }
song { main }
`
	p := masterProject(t, source)
	cfg, err := CompileEngine(p, 48000, 128)
	if err != nil {
		t.Fatalf("CompileEngine: %v", err)
	}
	stage := cfg.Track[0].InsertChain[0]
	if stage.Kind != engine.TrackEffectBitcrush || stage.Bitcrush == nil || stage.Bitcrush.Bits != 10 || stage.Bitcrush.RateHz != 20000 {
		t.Fatalf("bitcrush stage = %+v", stage)
	}
	if len(cfg.GroupBuses) != 1 || cfg.GroupBuses[0].InsertChain[0].Kind != engine.TrackEffectBitcrush || cfg.GroupBuses[0].InsertChain[0].Bitcrush.Mix != .5 {
		t.Fatalf("bus bitcrush missing: %+v", cfg.GroupBuses)
	}
	for _, bad := range []struct{ name, source, want string }{
		{"master", "cicada 2\nfx g bitcrush {}\ntrack t acid {}\npattern p acid { 1 }\nscene m { t = p }\nsong { m }\nmaster { insert = g }\n", "master"},
		{"bits", "cicada 2\nfx g bitcrush { bits = 2 }\ntrack t acid { insert = g }\npattern p acid { 1 }\nscene m { t = p }\nsong { m }\n", "bitcrush bits must be a whole number from 4 to 16"},
		{"unknown", "cicada 2\nfx g bitcrush { cutoff = 1 }\ntrack t acid { insert = g }\npattern p acid { 1 }\nscene m { t = p }\nsong { m }\n", "unknown bitcrush parameter cutoff"},
	} {
		if got := validateText(t, bad.source); !strings.Contains(got, bad.want) {
			t.Errorf("%s: got %q, want %q", bad.name, got, bad.want)
		}
	}
}
