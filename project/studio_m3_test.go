package project

import (
	"math"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/voice/plucked"
	"m31labs.dev/cicada/kernel/voice/vocalwind"
	"m31labs.dev/cicada/notation"
)

func renderProjectRMS(t *testing.T, source string, frames int) (float64, uint16) {
	t.Helper()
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
		t.Fatalf("compile engine: %v", err)
	}
	eng, err := engine.New(cfg)
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	if !eng.Push(cmd.Command{Op: cmd.OpPlay, Track: 255}) {
		t.Fatal("OpPlay rejected")
	}
	left := make([]float32, 128)
	right := make([]float32, 128)
	var sumSq float64
	rendered := 0
	for rendered < frames {
		n := min(128, frames-rendered)
		eng.Render(left[:n], right[:n])
		for i := 0; i < n; i++ {
			l, r := float64(left[i]), float64(right[i])
			if math.IsNaN(l) || math.IsNaN(r) || math.IsInf(l, 0) || math.IsInf(r, 0) {
				t.Fatalf("non-finite sample at frame %d", rendered+i)
			}
			sumSq += 0.5 * (l*l + r*r)
		}
		rendered += n
	}
	var faults uint16
	var msg cmd.Message
	for eng.Poll(&msg) {
		if msg.Kind == cmd.Fault {
			faults |= msg.A
		}
	}
	return math.Sqrt(sumSq / float64(frames)), faults
}

func TestStudioPluckedVocalWindAndAnalogFXEndToEnd(t *testing.T) {
	source := `cicada 2
tempo 100
key a minor
seed 42

fx bus_comp comp {
  character = vca
  threshold = -14dB
  ratio = 3
  attack = 12ms
  release = 110ms
  sc_highpass = 100Hz
  warmth = 0.28
}
fx bus_tape drive {
  mode = tape
  gain = 4dB
  head_bump = 0.30
  bias = 0.22
  air = 0.56
  mix = 0.65
}
fx track_drive drive {
  mode = tube
  gain = 5dB
  bias = 0.35
  air = 0.52
  mix = 0.5
}
fx master_comp comp {
  character = opto
  threshold = -16dB
  ratio = 2.5
  attack = 20ms
  release = 160ms
  sc_highpass = 85Hz
  warmth = 0.20
}
fx master_console drive {
  mode = console
  gain = 2.5dB
  bias = 0.18
  air = 0.60
  mix = 0.55
}
bus inst {
  insert = bus_comp -> bus_tape
  level = 0dB
}
master {
  insert = master_comp -> master_console
}

track low bass {
  model = pbass
  tone = 0.55
  body = 0.56
  pluck = 0.48
  damping = 0.42
  fret_noise = 0.34
  width = 0.22
  glide = 45ms
  out = inst
  level = -5dB
}
track gtr pluck {
  model = steel
  tone = 0.62
  body = 0.55
  pluck = 0.58
  damping = 0.40
  fret_noise = 0.30
  width = 0.50
  insert = track_drive
  out = inst
  level = -6dB
}
track vox choir {
  section = mixed
  vowel = swell
  desks = 4
  breath = 0.35
  vibrato = 0.48
  warmth = 0.58
  spread = 0.78
  attack = 120ms
  release = 280ms
  out = inst
  level = -6dB
}
track lead wind {
  model = alto_sax
  breath = 0.42
  vibrato = 0.50
  brightness = 0.58
  glide = 35ms
  spread = 0.28
  out = inst
  level = -5dB
}

pattern p_bass notes steps=16 {
  gate = 82%
  a1 - - . a1 . c2~ d2 - - . e2 - . g1 .
  bend: 0ct . . . 0ct . 0ct 15ct . . . 0ct . . 0ct .
}
pattern p_gtr notes steps=16 {
  gate = 88%
  [a3 c4 e4] - - . . . [g3 b3 d4] - - . . . [f3 a3 c4] - - .
}
pattern p_vox notes steps=16 {
  gate = 95%
  [a3 e4 c5] - - - - - - . [g3 d4 b4] - - - - - - .
  pressure: 0.35 0.45 0.55 0.65 0.75 0.85 0.80 0.70 0.40 0.50 0.62 0.74 0.82 0.88 0.78 0.65
}
pattern p_lead notes steps=16 {
  gate = 90%
  e4 - - g4~ a4 - - . c5 - b4~ a4 g4 - e4 .
  pressure: 0.50 0.60 0.72 0.80 0.86 0.82 0.74 0.66 0.88 0.84 0.78 0.72 0.66 0.60 0.54 0.48
}

scene main {
  low = p_bass
  gtr = p_gtr
  vox = p_vox
  lead = p_lead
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
	if cfg.Track[0].Kind != engine.VoicePlucked || cfg.Track[0].Plucked == nil || cfg.Track[0].Plucked.Profile != plucked.ProfilePBass {
		t.Fatalf("bass track miscompiled: %+v", cfg.Track[0].Kind)
	}
	if cfg.Track[1].Kind != engine.VoicePlucked || cfg.Track[1].Plucked == nil || cfg.Track[1].Plucked.Profile != plucked.ProfileSteel {
		t.Fatalf("pluck track miscompiled: %+v", cfg.Track[1].Kind)
	}
	if cfg.Track[1].DriveStudio == nil || cfg.Track[1].DriveStudio.Mode != fx.DriveTube {
		t.Fatalf("single track drive studio missing: %+v", cfg.Track[1].DriveStudio)
	}
	if cfg.Track[2].Kind != engine.VoiceChoir || cfg.Track[2].Choir == nil || cfg.Track[2].Choir.Vowel != vocalwind.VowelSwell {
		t.Fatalf("choir track miscompiled: %+v", cfg.Track[2].Kind)
	}
	if cfg.Track[3].Kind != engine.VoiceWind || cfg.Track[3].Wind == nil || cfg.Track[3].Wind.Model != vocalwind.WindAltoSax {
		t.Fatalf("wind track miscompiled: %+v", cfg.Track[3].Kind)
	}
	if len(cfg.GroupBuses) != 1 || len(cfg.GroupBuses[0].InsertChain) != 2 {
		t.Fatalf("group bus inserts missing: %+v", cfg.GroupBuses)
	}
	if cfg.GroupBuses[0].InsertChain[0].CompStudio == nil || cfg.GroupBuses[0].InsertChain[0].CompStudio.Character != fx.CompVCA {
		t.Fatalf("bus comp studio missing: %+v", cfg.GroupBuses[0].InsertChain[0].CompStudio)
	}
	if cfg.GroupBuses[0].InsertChain[1].DriveStudio == nil || cfg.GroupBuses[0].InsertChain[1].DriveStudio.Mode != fx.DriveTape {
		t.Fatalf("bus drive studio missing: %+v", cfg.GroupBuses[0].InsertChain[1].DriveStudio)
	}

	rms, faults := renderProjectRMS(t, source, 48_000*2)
	if faults != 0 {
		t.Fatalf("expected 0 faults, got %d", faults)
	}
	if rms < 0.01 || rms > 0.95 {
		t.Fatalf("unexpected render RMS %f", rms)
	}
}

func TestDeclaredBassAndPluckOverrideBuiltins(t *testing.T) {
	source := `cicada 2
tempo 120
instrument bass {
  octave = 2
  voice mono {
    out = saw(pitch) * env(gate, 120ms) * 0.3
  }
}
instrument pluck {
  octave = 4
  voice poly {
    out = sine(pitch) * env(gate, 160ms) * 0.25
  }
}
track low bass { level = -6dB }
track top pluck { level = -6dB }
pattern p_low notes steps=4 { c2 . g2 . }
pattern p_top notes steps=4 { [c4 e4] . [d4 f4] . }
scene s {
  low = p_low
  top = p_top
}
song { s }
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
	if cfg.Track[0].Kind != engine.VoiceGraph {
		t.Fatalf("declared instrument bass should compile to VoiceGraph, got %v", cfg.Track[0].Kind)
	}
	if cfg.Track[1].Kind != engine.VoiceGraphPoly && cfg.Track[1].Kind != engine.VoiceGraph {
		t.Fatalf("declared instrument pluck should compile to graph voice, got %v", cfg.Track[1].Kind)
	}
}

func TestStudioMusicBusCompAndExpressionGuards(t *testing.T) {
	source := `cicada 2
tempo 120
fx glue comp {
  character = fet
  threshold = -14dB
  ratio = 4
  sc_highpass = 120Hz
  warmth = 0.25
}
bus music { insert = glue }
track lead wind { model = flute }
pattern p notes steps=4 { c4 - d4~ e4 }
scene s { lead = p }
song { s }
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
	if cfg.CompMusic == nil || cfg.CompMusicStudio == nil || cfg.CompMusicStudio.Character != fx.CompFET || cfg.CompMusicStudio.SCHighpassHz != 120 {
		t.Fatalf("music bus studio comp not compiled: %+v", cfg.CompMusicStudio)
	}

	// Verify unsupported timbre expression on choir is rejected cleanly.
	bad := `cicada 2
tempo 120
track v choir {}
pattern p notes steps=4 {
  c4 - d4 -
  timbre: 0.9 0.9 0.9 0.9
}
scene s { v = p }
song { s }
`
	scoreBad, _ := notation.Parse([]byte(bad))
	_, diagsBad := FromScore(scoreBad)
	foundErr := false
	for _, d := range diagsBad {
		if d.Severity == "error" && strings.Contains(d.Message, "pressure expression only") {
			foundErr = true
		}
	}
	if !foundErr {
		t.Fatalf("expected pressure-only refusal for choir timbre expression, got %+v", diagsBad)
	}
}
