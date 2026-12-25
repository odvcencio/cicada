package project_test

import (
	"bytes"
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/render"
)

func TestBuiltinBowedBrassAndStudioDrumsCompileAndRender(t *testing.T) {
	source := []byte(`cicada 2
title "Ensemble and Studio Drums"
tempo 96
key d minor
seed 101

track kit drums {
  kit = studio
  room = 0.45
  punch = 0.5
  width = 0.8
  tightness = 0.55
  tone = 0.52
}

track strings bowed {
  section = violin
  desks = 4
  dynamic = mf
  spread = 0.75
  cohesion = 0.4
  level = -6dB
}

track horns brass {
  section = french_horn
  desks = 4
  dynamic = mf
  spread = 0.65
  cohesion = 0.35
  level = -7dB
}

pattern beat drums {
  bd: X... .... ..x. ....
  sd: .... x9... .... x9...
  ch: x6.x4. x6.x4. x6.x4. x6.x4.
  cb: x5... .... x5... ....
}

pattern chords notes steps=16 {
  gate = 95%
  [d4 f4 a4] - - - - - - . [bb3 d4 f4] - - - - - - .
}

pattern horn_line notes steps=16 {
  gate = 90%
  [d3 a3] - - - - - - . [f3 c4] - - - - - - .
}

scene main {
  kit = beat
  strings = chords
  horns = horn_line
}

song { main*2 }
`)
	// Fix cell count on ch lane (x6.x4. is 4 cells per beat? x6,.,x4,. = 4 cells).
	// Validate via notation + project.
	score, diags := notation.Parse(source)
	for _, d := range diags {
		if d.Severity == "error" {
			t.Fatalf("parse diagnostic: %+v", d)
		}
	}
	proj, diags := project.FromScore(score)
	if proj == nil {
		t.Fatalf("FromScore failed: %+v", diags)
	}
	for _, d := range diags {
		if d.Severity == "error" {
			t.Fatalf("FromScore diagnostic: %+v", d)
		}
	}
	if err := project.ValidateProject(proj); err != nil {
		t.Fatalf("ValidateProject: %v", err)
	}
	cfg, err := project.CompileEngine(proj, 48_000, 128)
	if err != nil {
		t.Fatalf("CompileEngine: %v", err)
	}
	if cfg.Track[0].DrumStudio == nil || cfg.Track[0].DrumStudio.Kit != drum.KitStudio {
		t.Fatalf("expected studio drums config, got %+v", cfg.Track[0].DrumStudio)
	}
	if cfg.Track[1].Kind != engine.VoiceBrassSection || cfg.Track[1].Brass == nil || cfg.Track[1].Brass.Profile != 16 {
		t.Fatalf("expected bowed violin config (profile 16), got kind=%v brass=%+v", cfg.Track[1].Kind, cfg.Track[1].Brass)
	}
	if cfg.Track[2].Kind != engine.VoiceBrassSection || cfg.Track[2].Brass == nil || cfg.Track[2].Brass.Profile != 4 {
		t.Fatalf("expected french_horn brass config (profile 4), got kind=%v brass=%+v", cfg.Track[2].Kind, cfg.Track[2].Brass)
	}

	opts := render.Options{SampleRate: 48_000, Bits: 24, Block: 128}
	if !render.UsesScheduledEngine(score, opts) {
		t.Fatal("expected built-in bowed/brass score to route through scheduled engine")
	}
	var wav bytes.Buffer
	rep, err := render.WAV(score, opts, &wav)
	if err != nil {
		t.Fatalf("render.WAV: %v", err)
	}
	if rep.Frames == 0 || wav.Len() < 1000 {
		t.Fatalf("expected non-empty WAV render, got frames=%d bytes=%d", rep.Frames, wav.Len())
	}
	if math.IsNaN(float64(rep.OutputPeak)) || rep.OutputPeak < 0.01 {
		t.Fatalf("expected audible rendered peak, got %v", rep.OutputPeak)
	}
}

func TestDeclaredBrassOverridesBuiltin(t *testing.T) {
	source := []byte(`cicada 2
tempo 120
instrument brass {
  voice mono {
    out = saw(pitch) * adsr(gate, 5ms, 100ms, 0.5, 50ms) * 0.2
  }
}
track lead brass {}
pattern p notes steps=4 { c4 d4 e4 g4 }
scene s { lead = p }
song { s }
`)
	score, diags := notation.Parse(source)
	for _, d := range diags {
		if d.Severity == "error" {
			t.Fatalf("parse diagnostic: %+v", d)
		}
	}
	proj, diags := project.FromScore(score)
	if proj == nil {
		t.Fatalf("FromScore failed: %+v", diags)
	}
	for _, d := range diags {
		if d.Severity == "error" {
			t.Fatalf("FromScore diagnostic: %+v", d)
		}
	}
	if err := project.ValidateProject(proj); err != nil {
		t.Fatalf("ValidateProject: %v", err)
	}
	cfg, err := project.CompileEngine(proj, 48_000, 128)
	if err != nil {
		t.Fatalf("CompileEngine: %v", err)
	}
	if cfg.Track[0].Kind != engine.VoiceGraph {
		t.Fatalf("expected declared instrument brass to remain VoiceGraph, got %v", cfg.Track[0].Kind)
	}
}
