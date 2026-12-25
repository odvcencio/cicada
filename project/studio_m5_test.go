package project

import (
	"math"
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/fx/ampcab"
	"m31labs.dev/cicada/kernel/fx/pro"
	"m31labs.dev/cicada/notation"
)

func renderProjectStereo(t *testing.T, source string, frames int) ([]float32, []float32, uint16) {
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
		t.Fatalf("CompileEngine: %v", err)
	}
	master, err := PrepareMaster(p, 48_000)
	if err != nil {
		t.Fatalf("PrepareMaster: %v", err)
	}
	cfg.MasterProcessor = master
	eng, err := engine.New(cfg)
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	if !eng.Push(cmd.Command{Op: cmd.OpPlay, Track: 255}) {
		t.Fatal("OpPlay rejected")
	}
	left := make([]float32, frames)
	right := make([]float32, frames)
	for off := 0; off < frames; off += 128 {
		n := 128
		if off+n > frames {
			n = frames - off
		}
		eng.Render(left[off:off+n], right[off:off+n])
	}
	var faults uint16
	var msg cmd.Message
	for eng.Poll(&msg) {
		if msg.Kind == cmd.Fault {
			faults |= msg.A
		}
	}
	if master != nil && master.Fault() {
		faults |= 1
	}
	return left, right, faults
}

func TestStudioM5AmpCabAndAnalogEQEndToEnd(t *testing.T) {
	source := `cicada 2
tempo 110
key e minor
seed 505

fx svt_rig ampcab {
  model = svt
  drive = 0.35
  tone = 0.50
  presence = 0.45
  mic = 0.45
  output = 0dB
}
fx twin_rig ampcab {
  model = twin
  drive = 0.25
  tone = 0.55
  presence = 0.60
  spring = 0.45
  mic = 0.50
  output = 0dB
}
fx brit_rig ampcab {
  model = british
  drive = 0.60
  tone = 0.55
  presence = 0.55
  mic = 0.40
  output = -2dB
}
fx neve_ch eq {
  character = neve
  type = peak
  frequency = 1200Hz
  q = 1.2
  gain = 2.5dB
  warmth = 0.35
}
fx ssl_bus eq {
  character = ssl
  type = high_shelf
  frequency = 4000Hz
  gain = 1.5dB
  warmth = 0.20
}
fx pultec_m eq {
  character = pultec
  punch = 0.50
}
fx air_m eq {
  character = air
  air = 0.45
  warmth = 0.25
}

bus gtr_bus {
  insert = ssl_bus
  level = 0dB
}
master {
  insert = pultec_m -> air_m
}

track kit drums {
  kit = rock
  level = -4dB
}
track bass bass {
  model = pick_bass
  insert = svt_rig
  level = -5dB
}
track clean_gtr pluck {
  model = clean
  insert = twin_rig -> neve_ch
  out = gtr_bus
  level = -6dB
}
track crunch_gtr pluck {
  model = clean
  insert = brit_rig
  out = gtr_bus
  level = -7dB
}

pattern p_kit drums steps=16 {
  bd: x... .... x... ....
  sd: .... x... .... x...
  ch: x.x. x.x. x.x. x.x.
}
pattern p_bass notes steps=16 {
  e1 . e1 . g1 . a1 . b1 . a1 . g1 . d1 .
}
pattern p_gtr notes steps=16 {
  gate = 90%
  [e3 g3 b3] - - . [c3 e3 g3] - - . [g3 b3 d4] - - . [d3 f#3 a3] - - .
}

scene main {
  kit = p_kit
  bass = p_bass
  clean_gtr = p_gtr
  crunch_gtr = p_gtr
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
	if len(cfg.Track[1].InsertChain) != 1 || cfg.Track[1].InsertChain[0].AmpCabStudio == nil || cfg.Track[1].InsertChain[0].AmpCabStudio.Model != ampcab.AmpSVT {
		t.Fatalf("bass SVT amp studio miscompiled: %+v", cfg.Track[1].InsertChain)
	}
	if len(cfg.Track[2].InsertChain) != 2 || cfg.Track[2].InsertChain[0].AmpCabStudio == nil || cfg.Track[2].InsertChain[0].AmpCabStudio.Model != ampcab.AmpTwin || cfg.Track[2].InsertChain[0].AmpCabStudio.Spring != 0.45 {
		t.Fatalf("clean guitar Twin amp studio miscompiled: %+v", cfg.Track[2].InsertChain)
	}
	if cfg.Track[2].InsertChain[1].EQStudio == nil || cfg.Track[2].InsertChain[1].EQStudio.Character != pro.EQNeve || cfg.Track[2].InsertChain[1].EQStudio.Warmth != 0.35 {
		t.Fatalf("clean guitar Neve EQ studio miscompiled: %+v", cfg.Track[2].InsertChain[1].EQStudio)
	}
	if len(cfg.Track[3].InsertChain) != 1 || cfg.Track[3].InsertChain[0].AmpCabStudio == nil || cfg.Track[3].InsertChain[0].AmpCabStudio.Model != ampcab.AmpBritish {
		t.Fatalf("crunch guitar British amp studio miscompiled: %+v", cfg.Track[3].InsertChain)
	}
	if len(cfg.GroupBuses) != 1 || len(cfg.GroupBuses[0].InsertChain) != 1 || cfg.GroupBuses[0].InsertChain[0].EQStudio == nil || cfg.GroupBuses[0].InsertChain[0].EQStudio.Character != pro.EQSSL {
		t.Fatalf("guitar bus SSL EQ studio miscompiled: %+v", cfg.GroupBuses)
	}

	left, right, faults := renderProjectStereo(t, source, 48_000*2)
	if faults != 0 {
		t.Fatalf("expected 0 faults, got %d", faults)
	}
	var sum float64
	for i := range left {
		sum += float64(left[i])*float64(left[i]) + float64(right[i])*float64(right[i])
	}
	rms := math.Sqrt(sum / float64(len(left)*2))
	if rms < 0.01 || rms > 0.95 {
		t.Fatalf("unexpected render RMS %f", rms)
	}
}

func TestStudioM5AllAmpModelsAndEQCharactersCompile(t *testing.T) {
	for _, model := range []struct {
		name string
		want ampcab.AmpModel
	}{
		{"twin", ampcab.AmpTwin},
		{"tweed", ampcab.AmpTweed},
		{"british", ampcab.AmpBritish},
		{"modern", ampcab.AmpModern},
		{"svt", ampcab.AmpSVT},
	} {
		src := `cicada 2
tempo 120
fx amp ampcab { model = ` + model.name + ` presence = 0.6 spring = 0.2 mic = 0.4 }
track g pluck { model = clean insert = amp }
pattern p notes steps=4 { e3 . g3 . }
scene s { g = p }
song { s }
`
		score, diags := notation.Parse([]byte(src))
		for _, d := range diags {
			if d.Severity == "error" {
				t.Fatalf("%s parse error: %s: %s", model.name, d.Code, d.Message)
			}
		}
		p, diags := FromScore(score)
		for _, d := range diags {
			if d.Severity == "error" {
				t.Fatalf("%s from score error: %s: %s", model.name, d.Code, d.Message)
			}
		}
		cfg, err := CompileEngine(p, 48_000, 128)
		if err != nil {
			t.Fatalf("%s compile: %v", model.name, err)
		}
		if cfg.Track[0].InsertChain[0].AmpCabStudio == nil || cfg.Track[0].InsertChain[0].AmpCabStudio.Model != model.want {
			t.Fatalf("%s: got %+v, want %v", model.name, cfg.Track[0].InsertChain[0].AmpCabStudio, model.want)
		}
	}

	for _, ch := range []struct {
		name string
		want pro.EQCharacter
	}{
		{"pultec", pro.EQPultec},
		{"neve", pro.EQNeve},
		{"ssl", pro.EQSSL},
		{"air", pro.EQAir},
	} {
		src := `cicada 2
tempo 120
fx tone eq { character = ` + ch.name + ` air = 0.25 punch = 0.25 warmth = 0.25 }
master { insert = tone }
track a acid { insert = tone }
pattern p acid steps=4 { 1 . 5 . }
scene s { a = p }
song { s }
`
		score, diags := notation.Parse([]byte(src))
		for _, d := range diags {
			if d.Severity == "error" {
				t.Fatalf("%s parse error: %s: %s", ch.name, d.Code, d.Message)
			}
		}
		p, diags := FromScore(score)
		for _, d := range diags {
			if d.Severity == "error" {
				t.Fatalf("%s from score error: %s: %s", ch.name, d.Code, d.Message)
			}
		}
		cfg, err := CompileEngine(p, 48_000, 128)
		if err != nil {
			t.Fatalf("%s compile: %v", ch.name, err)
		}
		if cfg.Track[0].InsertChain[0].EQStudio == nil || cfg.Track[0].InsertChain[0].EQStudio.Character != ch.want {
			t.Fatalf("%s: got %+v, want %v", ch.name, cfg.Track[0].InsertChain[0].EQStudio, ch.want)
		}
		if _, err := PrepareMaster(p, 48_000); err != nil {
			t.Fatalf("%s PrepareMaster: %v", ch.name, err)
		}
	}
}

func TestStudioM5LegacyDefaultsBitIdentical(t *testing.T) {
	omitted := `cicada 2
tempo 120
seed 7
fx amp ampcab { drive = 0.45 tone = 0.6 output = -1dB cabinet = 1 }
fx teq eq { type = peak frequency = 1200Hz q = 1.4 gain = 3dB }
fx meq eq { type = high_shelf frequency = 6000Hz gain = 2dB }
master { insert = meq }
track a acid { insert = amp -> teq }
pattern p acid steps=8 { 1 . 3 . 5 . 7 . }
scene s { a = p }
song { s }
`
	explicit := `cicada 2
tempo 120
seed 7
fx amp ampcab { model = legacy presence = 0.5 spring = 0 mic = 0.5 drive = 0.45 tone = 0.6 output = -1dB cabinet = 1 }
fx teq eq { character = clean air = 0 punch = 0 warmth = 0 type = peak frequency = 1200Hz q = 1.4 gain = 3dB }
fx meq eq { character = clean air = 0 punch = 0 warmth = 0 type = high_shelf frequency = 6000Hz gain = 2dB }
master { insert = meq }
track a acid { insert = amp -> teq }
pattern p acid steps=8 { 1 . 3 . 5 . 7 . }
scene s { a = p }
song { s }
`
	scoreE, _ := notation.Parse([]byte(explicit))
	pE, diags := FromScore(scoreE)
	for _, d := range diags {
		if d.Severity == "error" {
			t.Fatalf("explicit defaults error: %s: %s", d.Code, d.Message)
		}
	}
	cfgE, err := CompileEngine(pE, 48_000, 128)
	if err != nil {
		t.Fatalf("CompileEngine explicit defaults: %v", err)
	}
	if cfgE.Track[0].InsertChain[0].AmpCabStudio != nil {
		t.Fatalf("expected nil AmpCabStudio for legacy defaults, got %+v", cfgE.Track[0].InsertChain[0].AmpCabStudio)
	}
	if cfgE.Track[0].InsertChain[1].EQStudio != nil {
		t.Fatalf("expected nil EQStudio for legacy defaults, got %+v", cfgE.Track[0].InsertChain[1].EQStudio)
	}

	l1, r1, f1 := renderProjectStereo(t, omitted, 48_000)
	l2, r2, f2 := renderProjectStereo(t, explicit, 48_000)
	if f1 != 0 || f2 != 0 {
		t.Fatalf("unexpected faults: %d vs %d", f1, f2)
	}
	for i := range l1 {
		if math.Float32bits(l1[i]) != math.Float32bits(l2[i]) || math.Float32bits(r1[i]) != math.Float32bits(r2[i]) {
			t.Fatalf("sample %d differs between omitted and explicit legacy defaults: (%g,%g) vs (%g,%g)", i, l1[i], r1[i], l2[i], r2[i])
		}
	}
}

func TestStudioM5EQCharacterConflictRefusals(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "track mid channel with studio character",
			src: `cicada 2
tempo 120
fx e eq { channel = mid character = pultec punch = 0.4 }
track a acid { insert = e }
pattern p acid steps=4 { 1 . 5 . }
scene s { a = p }
song { s }
`,
			want: "studio character",
		},
		{
			name: "track dynamic band with studio character",
			src: `cicada 2
tempo 120
fx e eq { dyn_thresh = -20dB dyn_range = -4dB character = neve warmth = 0.3 }
track a acid { insert = e }
pattern p acid steps=4 { 1 . 5 . }
scene s { a = p }
song { s }
`,
			want: "studio character",
		},
		{
			name: "master side channel with studio character",
			src: `cicada 2
tempo 120
fx e eq { channel = side character = air air = 0.4 }
master { insert = e }
track a acid {}
pattern p acid steps=4 { 1 . 5 . }
scene s { a = p }
song { s }
`,
			want: "studio character",
		},
		{
			name: "master dynamic band with studio character",
			src: `cicada 2
tempo 120
fx e eq { dyn_thresh = -18dB dyn_range = -3dB character = ssl }
master { insert = e }
track a acid {}
pattern p acid steps=4 { 1 . 5 . }
scene s { a = p }
song { s }
`,
			want: "studio character",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			score, _ := notation.Parse([]byte(tc.src))
			_, diags := FromScore(score)
			found := false
			for _, d := range diags {
				if d.Severity == "error" && strings.Contains(d.Message, tc.want) {
					found = true
				}
			}
			if !found {
				t.Fatalf("expected error containing %q, got %+v", tc.want, diags)
			}
		})
	}
}

func TestStudioM5CopperHorizonJSONRoundTrip(t *testing.T) {
	score, ds, err := LoadScore("../examples/songs/copper-horizon.cicada", nil)
	if err != nil {
		t.Fatal(err)
	}
	if hasProjectErrors(ds) {
		t.Fatalf("%+v", ds)
	}
	p, ds := FromScore(score)
	if p == nil || hasProjectErrors(ds) {
		t.Fatalf("%+v", ds)
	}
	data, err := CanonicalJSON(p)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeJSON(data)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := CompileEngine(p, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	decodedCfg, err := CompileEngine(decoded, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MasterProcessor != nil && decodedCfg.MasterProcessor != nil {
		a, b := cfg.MasterProcessor, decodedCfg.MasterProcessor
		for i := 0; i < max(1024, 2*a.LatencyFrames()+32); i++ {
			left, right := float32(.6*math.Sin(float64(i)*.017)), float32(.4*math.Cos(float64(i)*.031))
			a.Process(left, right)
			b.Process(left, right)
		}
		mcA, mcB := a.(*masterChain), b.(*masterChain)
		for i := range mcA.stages {
			if !reflect.DeepEqual(mcA.stages[i], mcB.stages[i]) {
				t.Errorf("stage %d (%T) differs:\n  a=%#v\n  b=%#v", i, mcA.stages[i], mcA.stages[i], mcB.stages[i])
			}
		}
	}
	if !reflect.DeepEqual(cfg, decodedCfg) {
		t.Fatalf("cfg != decodedCfg")
	}
}
