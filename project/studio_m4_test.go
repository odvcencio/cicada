package project

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/fx/chorus"
	"m31labs.dev/cicada/kernel/voice/analog"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/kernel/voice/perc"
	"m31labs.dev/cicada/notation"
)

func TestStudioM4OrchHandPercAnalogModernKitsAndFXEndToEnd(t *testing.T) {
	source := `cicada 2
tempo 104
key c minor
seed 101

fx echo delay {
  mode = tape
  time = 3/16
  feedback = 0.42
  damp = 5200Hz
  mod = 0.35
  duck = 0.45
  drive = 0.30
  width = 0.80
  mix = 1
}
fx inline_echo delay {
  mode = shimmer
  time = 1/8
  feedback = 0.38
  mod = 0.30
  width = 0.75
  mix = 0.25
}
fx juno_ch chorus {
  mode = juno
  rate = 0.65Hz
  depth = 3.2ms
  spread = 0.85
  warmth = 0.45
  feedback = 0.15
  mix = 0.55
}
fx bus_ens chorus {
  mode = dimension
  warmth = 0.30
  mix = 0.40
}

bus keys_bus {
  insert = bus_ens
  send echo = -10dB
  level = 0dB
}

track kit drums {
  kit = trap
  room = 0.28
  punch = 0.55
  tightness = 0.58
  tone = 0.52
  width = 0.68
  level = -4dB
}
track perc handperc {
  kit = studio
  room = 0.36
  tightness = 0.52
  tone = 0.56
  width = 0.78
  level = -6dB
}
track harp orch {
  model = harp
  tone = 0.60
  body = 0.58
  decay = 0.62
  width = 0.65
  insert = inline_echo
  level = -6dB
}
track keys analog {
  model = rhodes
  tone = 0.58
  res = 0.20
  warmth = 0.52
  chorus = 0.48
  attack = 8ms
  release = 320ms
  width = 0.68
  glide = 25ms
  insert = juno_ch
  out = keys_bus
  level = -5dB
}

pattern p_kit drums steps=16 {
  bd: x... .... ..x. ....
  sd: .... x... .... x...
  ch: x.x. x.x. x.x. x.xx
}
pattern p_perc drums steps=16 {
  bd: x... .... .... ....
  sd: .... ..x. .... ..x.
  ch: x.x. x.x. x.x. x.x.
  cp: .... x... .... x...
  lt: ..x. .... .x.. ....
  mt: .... ...x .... .x..
}
pattern p_harp notes steps=16 {
  gate = 90%
  [c4 eb4 g4] . . . [g4 c5 eb5] . . . [f3 ab3 c4] . . . [g3 b3 d4] . . .
}
pattern p_keys notes steps=16 {
  gate = 92%
  [c3 eb3 g3 bb3] - - - - - - . [ab2 c3 eb3 g3] - - - g3~ bb3 - .
  pressure: 0.25 0.35 0.45 0.55 0.62 0.70 0.65 0.55 0.30 0.40 0.50 0.60 0.68 0.75 0.65 0.50
}

scene main {
  kit = p_kit
  perc = p_perc
  harp = p_harp
  keys = p_keys
}
song { main }
`
	score, diags := notation.Parse([]byte(source))
	for _, d := range diags {
		if d.Severity == "error" {
			t.Fatalf("parse error: %s: %s", d.Code, d.Message)
		}
	}
	p, diags := FromScore(score)
	for _, d := range diags {
		if d.Severity == "error" {
			t.Fatalf("from score error: %s: %s", d.Code, d.Message)
		}
	}
	cfg, err := CompileEngine(p, 48_000, 128)
	if err != nil {
		t.Fatalf("CompileEngine: %v", err)
	}
	if cfg.DelayA == nil || cfg.DelayAStudio == nil || cfg.DelayAStudio.Mode != fx.DelayTape || cfg.DelayAStudio.Width != 0.80 {
		t.Fatalf("delay return studio miscompiled: %+v", cfg.DelayAStudio)
	}
	if cfg.Track[0].Kind != engine.VoiceDrums || cfg.Track[0].DrumStudio == nil || cfg.Track[0].DrumStudio.Kit != drum.KitTrap {
		t.Fatalf("trap drums miscompiled: %+v", cfg.Track[0].DrumStudio)
	}
	if cfg.Track[1].Kind != engine.VoiceHandPerc || cfg.Track[1].HandPerc == nil || cfg.Track[1].HandPerc.Kit != perc.HandStudio {
		t.Fatalf("handperc track miscompiled: %+v", cfg.Track[1].HandPerc)
	}
	if cfg.Patterns[1].Drums == nil {
		t.Fatal("handperc track missing drum pattern bank")
	}
	if cfg.Track[2].Kind != engine.VoiceOrch || cfg.Track[2].Orch == nil || cfg.Track[2].Orch.Model != perc.OrchHarp {
		t.Fatalf("orch track miscompiled: %+v", cfg.Track[2].Orch)
	}
	if len(cfg.Track[2].InsertChain) != 1 || cfg.Track[2].InsertChain[0].DelayStudio == nil || cfg.Track[2].InsertChain[0].DelayStudio.Mode != fx.DelayShimmer {
		t.Fatalf("inline delay studio missing: %+v", cfg.Track[2].InsertChain)
	}
	if cfg.Track[3].Kind != engine.VoiceAnalog || cfg.Track[3].Analog == nil || cfg.Track[3].Analog.Model != analog.ModelRhodes {
		t.Fatalf("analog track miscompiled: %+v", cfg.Track[3].Analog)
	}
	if len(cfg.Track[3].InsertChain) != 1 || cfg.Track[3].InsertChain[0].ChorusStudio == nil || cfg.Track[3].InsertChain[0].ChorusStudio.Mode != chorus.ModeJuno {
		t.Fatalf("track chorus studio missing: %+v", cfg.Track[3].InsertChain)
	}
	if len(cfg.GroupBuses) != 1 || len(cfg.GroupBuses[0].InsertChain) != 1 || cfg.GroupBuses[0].InsertChain[0].ChorusStudio == nil || cfg.GroupBuses[0].InsertChain[0].ChorusStudio.Mode != chorus.ModeDimension {
		t.Fatalf("bus chorus studio missing: %+v", cfg.GroupBuses)
	}

	rms, faults := renderProjectRMS(t, source, 48_000*2)
	if faults != 0 {
		t.Fatalf("expected 0 faults, got %d", faults)
	}
	if rms < 0.01 || rms > 0.95 {
		t.Fatalf("unexpected render RMS %f", rms)
	}
}

func TestStudioM4ModernDrumKitsCompile(t *testing.T) {
	for _, tc := range []struct {
		name string
		want drum.StudioKit
	}{
		{"trap", drum.KitTrap},
		{"club", drum.KitClub},
		{"lofi", drum.KitLoFi},
		{"cinematic", drum.KitCinematic},
	} {
		src := `cicada 2
tempo 120
track d drums { kit = ` + tc.name + ` }
pattern p drums steps=4 { bd: x... sd: ..x. ch: xxxx }
scene s { d = p }
song { s }
`
		score, diags := notation.Parse([]byte(src))
		for _, d := range diags {
			if d.Severity == "error" {
				t.Fatalf("%s parse error: %s: %s", tc.name, d.Code, d.Message)
			}
		}
		p, diags := FromScore(score)
		for _, d := range diags {
			if d.Severity == "error" {
				t.Fatalf("%s from score error: %s: %s", tc.name, d.Code, d.Message)
			}
		}
		cfg, err := CompileEngine(p, 48_000, 128)
		if err != nil {
			t.Fatalf("%s compile: %v", tc.name, err)
		}
		if cfg.Track[0].DrumStudio == nil || cfg.Track[0].DrumStudio.Kit != tc.want {
			t.Fatalf("%s: got %+v, want %v", tc.name, cfg.Track[0].DrumStudio, tc.want)
		}
	}
}

func TestStudioM4LegacyDelayWidthStaysLegacy(t *testing.T) {
	src := `cicada 2
tempo 120
fx echo delay { width = 0.5 }
track a acid { send echo = -12dB }
pattern p { 1 . 5 . }
scene s { a = p }
song { s }
`
	score, diags := notation.Parse([]byte(src))
	for _, d := range diags {
		if d.Severity == "error" {
			t.Fatalf("parse error: %s: %s", d.Code, d.Message)
		}
	}
	p, diags := FromScore(score)
	for _, d := range diags {
		if d.Severity == "error" {
			t.Fatalf("from score error: %s: %s", d.Code, d.Message)
		}
	}
	cfg, err := CompileEngine(p, 48_000, 128)
	if err != nil {
		t.Fatalf("CompileEngine: %v", err)
	}
	if cfg.DelayA == nil || cfg.DelayA.Width != 0.5 {
		t.Fatalf("legacy delay width not set: %+v", cfg.DelayA)
	}
	if cfg.DelayAStudio != nil {
		t.Fatalf("legacy delay with only width should stay legacy (DelayAStudio == nil), got %+v", cfg.DelayAStudio)
	}
}

func TestStudioM4DeclaredOverridesBuiltins(t *testing.T) {
	src := `cicada 2
tempo 120
instrument orch {
  voice poly {
    out = sine(pitch) * env(gate, 120ms) * 0.25
  }
}
instrument analog {
  voice mono {
    out = saw(pitch) * env(gate, 120ms) * 0.25
  }
}
instrument handperc {
  voice mono {
    out = sine(pitch) * env(gate, 80ms) * 0.25
  }
}
track t1 orch {}
track t2 analog {}
track t3 handperc {}
pattern p1 notes steps=4 { [c4 e4] . . . }
pattern p2 notes steps=4 { c3 . g3 . }
scene s { t1 = p1 t2 = p2 t3 = p2 }
song { s }
`
	score, diags := notation.Parse([]byte(src))
	for _, d := range diags {
		if d.Severity == "error" {
			t.Fatalf("parse error: %s: %s", d.Code, d.Message)
		}
	}
	p, diags := FromScore(score)
	for _, d := range diags {
		if d.Severity == "error" {
			t.Fatalf("from score error: %s: %s", d.Code, d.Message)
		}
	}
	cfg, err := CompileEngine(p, 48_000, 128)
	if err != nil {
		t.Fatalf("CompileEngine: %v", err)
	}
	if cfg.Track[0].Kind != engine.VoiceGraphPoly && cfg.Track[0].Kind != engine.VoiceGraph {
		t.Fatalf("declared orch should compile to graph, got %v", cfg.Track[0].Kind)
	}
	if cfg.Track[1].Kind != engine.VoiceGraph {
		t.Fatalf("declared analog should compile to graph, got %v", cfg.Track[1].Kind)
	}
	if cfg.Track[2].Kind != engine.VoiceGraph {
		t.Fatalf("declared handperc should compile to graph, got %v", cfg.Track[2].Kind)
	}
}

func TestStudioM4ExpressionGuards(t *testing.T) {
	badOrch := `cicada 2
tempo 120
track h orch { model = harp }
pattern p notes steps=4 {
  c4 - d4 -
  pressure: 0.5 0.6 0.7 0.8
}
scene s { h = p }
song { s }
`
	scoreBadOrch, _ := notation.Parse([]byte(badOrch))
	_, diagsBadOrch := FromScore(scoreBadOrch)
	foundOrch := false
	for _, d := range diagsBadOrch {
		if d.Severity == "error" && strings.Contains(d.Message, "cannot play note expression") {
			foundOrch = true
		}
	}
	if !foundOrch {
		t.Fatalf("expected orch expression refusal, got %+v", diagsBadOrch)
	}

	badAnalog := `cicada 2
tempo 120
track k analog { model = juno }
pattern p notes steps=4 {
  c4 - d4 -
  timbre: 0.9 0.9 0.9 0.9
}
scene s { k = p }
song { s }
`
	scoreBadAnalog, _ := notation.Parse([]byte(badAnalog))
	_, diagsBadAnalog := FromScore(scoreBadAnalog)
	foundAnalog := false
	for _, d := range diagsBadAnalog {
		if d.Severity == "error" && strings.Contains(d.Message, "pressure expression only") {
			foundAnalog = true
		}
	}
	if !foundAnalog {
		t.Fatalf("expected analog pressure-only refusal, got %+v", diagsBadAnalog)
	}
}
