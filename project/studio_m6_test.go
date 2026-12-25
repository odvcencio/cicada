package project

import (
	"math"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/dsp/granular"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/fx/pro"
	"m31labs.dev/cicada/kernel/voice/solo"
	"m31labs.dev/cicada/notation"
)

func renderEngineBars(t *testing.T, source string, bars int) (left, right []float32) {
	t.Helper()
	score, diags := notation.Parse([]byte(source))
	for _, d := range diags {
		if d.Severity == "error" {
			t.Fatalf("parse diagnostic: %+v", d)
		}
	}
	p, diags := FromScore(score)
	if p == nil {
		t.Fatalf("FromScore failed: %+v", diags)
	}
	if err := ValidateProject(p); err != nil {
		t.Fatalf("ValidateProject: %v", err)
	}
	cfg, err := CompileEngine(p, 48_000, 128)
	if err != nil {
		t.Fatalf("CompileEngine: %v", err)
	}
	e, err := engine.New(cfg)
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	if !e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff}) {
		t.Fatal("OpPlay rejected")
	}
	// 120 BPM => 2.0 s/bar => 96,000 frames/bar; scale for arbitrary tempo.
	framesPerBar := int(math.Round(48_000.0 * 4.0 * 60_000.0 / float64(p.TempoMilli)))
	total := framesPerBar * bars
	left = make([]float32, total)
	right = make([]float32, total)
	for off := 0; off < total; off += 128 {
		n := min(128, total-off)
		e.Render(left[off:off+n], right[off:off+n])
	}
	var msg cmd.Message
	for e.Poll(&msg) {
		if msg.Kind == cmd.Fault {
			t.Fatalf("engine faulted: %d", msg.A)
		}
	}
	return left, right
}

func rmsAndHighRatio(l, r []float32) (rms, highRatio, sideRatio float64) {
	var sumSq, diffSq, midSq, sideSq float64
	for i := range l {
		lf, rf := float64(l[i]), float64(r[i])
		if math.IsNaN(lf) || math.IsInf(lf, 0) || math.IsNaN(rf) || math.IsInf(rf, 0) {
			return math.NaN(), math.NaN(), math.NaN()
		}
		sumSq += 0.5 * (lf*lf + rf*rf)
		mid := 0.5 * (lf + rf)
		side := 0.5 * (lf - rf)
		midSq += mid * mid
		sideSq += side * side
		if i > 0 {
			dl := lf - float64(l[i-1])
			dr := rf - float64(r[i-1])
			diffSq += 0.5 * (dl*dl + dr*dr)
		}
	}
	n := float64(max(1, len(l)))
	rms = math.Sqrt(sumSq / n)
	if sumSq > 1e-18 {
		highRatio = math.Sqrt(diffSq / sumSq)
	}
	if midSq > 1e-18 {
		sideRatio = math.Sqrt(sideSq / midSq)
	}
	return rms, highRatio, sideRatio
}

func TestSoloAllModelsSlidesExpressionChordsAndShadowing(t *testing.T) {
	for _, model := range []struct {
		name string
		want solo.Model
	}{
		{"violin", solo.ModelViolin},
		{"cello", solo.ModelCello},
		{"erhu", solo.ModelErhu},
		{"mandolin", solo.ModelMandolin},
		{"koto", solo.ModelKoto},
		{"oud", solo.ModelOud},
		{"sitar", solo.ModelSitar},
	} {
		t.Run(model.name, func(t *testing.T) {
			src := `cicada 2
tempo 120
key d minor
seed 7
track lead solo {
  model = ` + model.name + `
  tone = 0.62
  body = 0.58
  vibrato = 0.48
  expression = 0.60
  width = 0.40
  glide = 45ms
  octave = 4
  level = -6dB
}
pattern p notes steps=8 step=1/8 {
  d4 - f4~ - [a4 c5] - g4 -
  pressure: 0.35 0.55 0.80 0.70 0.65 0.50 0.45 0.30
  bend: 0ct 0ct +50ct +0ct 0ct 0ct -35ct 0ct
}
scene main { lead = p }
song { main }
`
			score, diags := notation.Parse([]byte(src))
			for _, d := range diags {
				if d.Severity == "error" {
					t.Fatalf("%s parse error: %+v", model.name, d)
				}
			}
			p, diags := FromScore(score)
			if p == nil {
				t.Fatalf("%s FromScore error: %+v", model.name, diags)
			}
			cfg, err := CompileEngine(p, 48_000, 128)
			if err != nil {
				t.Fatalf("%s CompileEngine: %v", model.name, err)
			}
			if cfg.Track[0].Kind != engine.VoiceSolo || cfg.Track[0].SoloVoice == nil || cfg.Track[0].SoloVoice.Model != model.want {
				t.Fatalf("%s miscompiled: kind=%v solo=%+v", model.name, cfg.Track[0].Kind, cfg.Track[0].SoloVoice)
			}
			if got := TrackVoices(&cfg.Track[0]); got != 4 {
				t.Fatalf("%s TrackVoices=%d, want 4", model.name, got)
			}
			l, r := renderEngineBars(t, src, 1)
			rms, _, _ := rmsAndHighRatio(l, r)
			if math.IsNaN(rms) || rms < 0.005 {
				t.Fatalf("%s rendered near-silent/invalid audio: rms=%v", model.name, rms)
			}
		})
	}

	// Declared `instrument solo` must shadow the built-in solo voice.
	shadowSrc := `cicada 2
tempo 120
instrument solo {
  voice mono {
    out = sine(pitch) * env(gate, 120ms)
  }
}
track lead solo { level = -6dB }
pattern p notes steps=4 step=1/4 { c4 d4 e4 f4 }
scene main { lead = p }
song { main }
`
	score, diags := notation.Parse([]byte(shadowSrc))
	for _, d := range diags {
		if d.Severity == "error" {
			t.Fatalf("shadow parse error: %+v", d)
		}
	}
	p, diags := FromScore(score)
	if p == nil {
		t.Fatalf("shadow FromScore: %+v", diags)
	}
	cfg, err := CompileEngine(p, 48_000, 128)
	if err != nil {
		t.Fatalf("shadow CompileEngine: %v", err)
	}
	if cfg.Track[0].Kind != engine.VoiceGraph {
		t.Fatalf("declared instrument solo did not shadow builtin solo: got kind=%v", cfg.Track[0].Kind)
	}
}

func TestGranularStudioCloudsAndLegacyParity(t *testing.T) {
	for _, srcName := range []struct {
		name string
		want granular.SourcePreset
	}{
		{"cloud", granular.SourceCloud},
		{"tape_pad", granular.SourceTapePad},
		{"crystal", granular.SourceCrystal},
		{"sub_drone", granular.SourceSubDrone},
		{"vocal_halo", granular.SourceVocalHalo},
	} {
		src := `cicada 2
tempo 120
key d minor
track pad granular {
  source = ` + srcName.name + `
  shimmer = 0.45
  warmth = 0.35
  width = 0.80
  level = -6dB
}
pattern p notes steps=4 step=1/4 { [d3 f3 a3] - - - }
scene main { pad = p }
song { main }
`
		score, diags := notation.Parse([]byte(src))
		for _, d := range diags {
			if d.Severity == "error" {
				t.Fatalf("%s parse error: %+v", srcName.name, d)
			}
		}
		p, _ := FromScore(score)
		cfg, err := CompileEngine(p, 48_000, 128)
		if err != nil {
			t.Fatalf("%s CompileEngine: %v", srcName.name, err)
		}
		if cfg.Track[0].Granular == nil || cfg.Track[0].Granular.Source != srcName.want {
			t.Fatalf("%s source miscompiled: %+v", srcName.name, cfg.Track[0].Granular)
		}
		if cfg.Track[0].GranularStudio == nil || cfg.Track[0].GranularStudio.Shimmer != 0.45 || cfg.Track[0].GranularStudio.Warmth != 0.35 || cfg.Track[0].GranularStudio.Width != 0.80 {
			t.Fatalf("%s studio miscompiled: %+v", srcName.name, cfg.Track[0].GranularStudio)
		}
		l, r := renderEngineBars(t, src, 1)
		rms, _, sideRatio := rmsAndHighRatio(l, r)
		if math.IsNaN(rms) || rms < 0.002 {
			t.Fatalf("%s near-silent: rms=%v", srcName.name, rms)
		}
		if sideRatio < 0.05 {
			t.Fatalf("%s expected stereo dispersion with width=0.80, sideRatio=%v", srcName.name, sideRatio)
		}
	}

	// Legacy defaults must leave GranularStudio nil.
	legacySrc := `cicada 2
tempo 120
track pad granular { source = shimmer shimmer = 0 warmth = 0 width = 0 }
pattern p notes steps=4 step=1/4 { c4 - - - }
scene main { pad = p }
song { main }
`
	score, _ := notation.Parse([]byte(legacySrc))
	p, _ := FromScore(score)
	cfg, err := CompileEngine(p, 48_000, 128)
	if err != nil {
		t.Fatalf("legacy granular CompileEngine: %v", err)
	}
	if cfg.Track[0].GranularStudio != nil {
		t.Fatalf("legacy granular defaults should keep GranularStudio nil, got %+v", cfg.Track[0].GranularStudio)
	}
}

func TestStudioLimiterAndPhaserCompilationAndRender(t *testing.T) {
	src := `cicada 2
tempo 120
key a minor
fx ph phaser {
  mode = biphase
  rate = 0.6Hz
  depth = 0.80
  center = 900Hz
  feedback = 0.45
  stereo = 0.85
  warmth = 0.45
  mix = 0.65
}
fx lim limiter {
  mode = punch
  ceiling = -1.0dBTP
  lookahead = 3ms
  release = 80ms
  clip = 0.35
  link = 0.75
}
bus keys_bus {
  out = master
  insert = ph
}
track keys analog {
  model = rhodes
  out = keys_bus
  level = -3dB
}
master {
  insert = lim
}
pattern p notes steps=4 step=1/4 { [a3 c4 e4] - [f3 a3 c4] - }
scene main { keys = p }
song { main }
`
	score, diags := notation.Parse([]byte(src))
	for _, d := range diags {
		if d.Severity == "error" {
			t.Fatalf("parse error: %+v", d)
		}
	}
	p, diags := FromScore(score)
	if p == nil {
		t.Fatalf("FromScore: %+v", diags)
	}
	cfg, err := CompileEngine(p, 48_000, 128)
	if err != nil {
		t.Fatalf("CompileEngine: %v", err)
	}
	if len(cfg.GroupBuses) != 1 || cfg.GroupBuses[0].InsertChain[0].PhaserStudio == nil || cfg.GroupBuses[0].InsertChain[0].PhaserStudio.Mode != pro.PhaserBiPhase || cfg.GroupBuses[0].InsertChain[0].PhaserStudio.Warmth != 0.45 {
		t.Fatalf("bus PhaserStudio miscompiled: %+v", cfg.GroupBuses[0].InsertChain[0].PhaserStudio)
	}
	if cfg.MasterLimiterStudio == nil || cfg.MasterLimiterStudio.Mode != pro.LimiterPunch || cfg.MasterLimiterStudio.Clip != 0.35 || cfg.MasterLimiterStudio.Link != 0.75 {
		t.Fatalf("MasterLimiterStudio miscompiled: %+v", cfg.MasterLimiterStudio)
	}
	if cfg.MasterProcessor == nil || cfg.MasterProcessor.LatencyFrames() <= 0 {
		t.Fatalf("expected master studio limiter processor with lookahead latency")
	}
	limReader, ok := cfg.MasterProcessor.(interface{ LimiterGainReductionDB() float64 })
	if !ok {
		t.Fatal("master studio limiter chain must expose LimiterGainReductionDB")
	}
	exportReader, ok := cfg.MasterProcessor.(interface{ ExportLimiterGainReductionDB() float64 })
	if !ok {
		t.Fatal("master studio limiter chain must expose ExportLimiterGainReductionDB")
	}
	// Drive hot signal through master chain and verify gain reduction reports > 0 dB and never exceeds ceiling.
	cfg.MasterProcessor.Reset()
	maxGR, maxExpGR := 0.0, 0.0
	for i := 0; i < 4096; i++ {
		s := float32(1.5 * math.Sin(2*math.Pi*440*float64(i)/48_000))
		outL, outR := cfg.MasterProcessor.Process(s, s)
		if math.Abs(float64(outL)) > 1.0 || math.Abs(float64(outR)) > 1.0 {
			t.Fatalf("studio master limiter exceeded 0 dBFS: L=%v R=%v", outL, outR)
		}
		maxGR = max(maxGR, limReader.LimiterGainReductionDB())
		maxExpGR = max(maxExpGR, exportReader.ExportLimiterGainReductionDB())
	}
	if maxGR < 1.0 || maxExpGR < 1.0 {
		t.Fatalf("expected active limiter GR > 1 dB, got maxGR=%v maxExpGR=%v", maxGR, maxExpGR)
	}

	// Render full song cleanly.
	l, r := renderEngineBars(t, src, 1)
	rms, _, _ := rmsAndHighRatio(l, r)
	if math.IsNaN(rms) || rms < 0.005 {
		t.Fatalf("rendered studio phaser+limiter near-silent: rms=%v", rms)
	}

	// Legacy defaults must stay nil.
	legacySrc := strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(src,
		"mode = biphase", "mode = legacy"),
		"warmth = 0.45", "warmth = 0"),
		"mode = punch", "mode = legacy"),
		"clip = 0.35", "clip = 0"),
		"link = 0.75", "link = 1")
	ls, _ := notation.Parse([]byte(legacySrc))
	lp, _ := FromScore(ls)
	lcfg, err := CompileEngine(lp, 48_000, 128)
	if err != nil {
		t.Fatalf("legacy CompileEngine: %v", err)
	}
	if lcfg.GroupBuses[0].InsertChain[0].PhaserStudio != nil || lcfg.MasterLimiterStudio != nil {
		t.Fatalf("expected nil studio structs for legacy defaults, got phaser=%+v limiter=%+v", lcfg.GroupBuses[0].InsertChain[0].PhaserStudio, lcfg.MasterLimiterStudio)
	}
}

func TestStudioVoicesLiveAutomationAndSceneOverrides(t *testing.T) {
	cases := []struct {
		name      string
		trackDecl string
		note      string
		param     string
		lo        string
		hi        string
		checkSide bool
	}{
		{"analog_tone", "track t analog { model = prophet tone = 0.15 res = 0.25 chorus = 0.10 level = -6dB }", "[a3 c4 e4]", "tone", "0.10", "0.95", false},
		{"analog_b3_chorus", "track t analog { model = b3 tone = 0.70 chorus = 0.05 width = 0.85 level = -6dB }", "[a3 c4 e4]", "chorus", "0.0", "0.95", true},
		{"bass_tone", "track t bass { model = jbass tone = 0.15 level = -6dB }", "a2", "tone", "0.10", "0.95", false},
		{"pluck_tone", "track t pluck { model = steel tone = 0.15 level = -6dB }", "[a3 c4 e4]", "tone", "0.10", "0.95", false},
		{"choir_warmth", "track t choir { section = mixed vowel = eeh warmth = 0.90 level = -6dB }", "[a3 c4 e4]", "warmth", "0.95", "0.05", false},
		{"choir_spread", "track t choir { section = mixed vowel = aah spread = 0.05 level = -6dB }", "[a3 c4 e4]", "spread", "0.05", "0.95", true},
		{"wind_brightness", "track t wind { model = alto_sax brightness = 0.15 level = -6dB }", "a4", "brightness", "0.10", "0.95", false},
		{"orch_tone", "track t orch { model = harp tone = 0.15 level = -6dB }", "[a3 c4 e4]", "tone", "0.10", "0.95", false},
		{"solo_tone", "track t solo { model = violin tone = 0.15 vibrato = 0.30 level = -6dB }", "a4", "tone", "0.10", "0.95", false},
		{"granular_shimmer", "track t granular { source = cloud shimmer = 0.0 width = 0.0 level = -6dB }", "[a3 c4 e4]", "shimmer", "0.0", "0.95", false},
		{"granular_width", "track t granular { source = cloud shimmer = 0.30 width = 0.0 level = -6dB }", "[a3 c4 e4]", "width", "0.0", "0.95", true},
	}

	for _, tc := range cases {
		t.Run("automate/"+tc.name, func(t *testing.T) {
			src := `cicada 2
tempo 120
key a minor
seed 11
` + tc.trackDecl + `
pattern p notes steps=4 step=1/4 { ` + tc.note + ` - ` + tc.note + ` - }
scene a { t = p }
automate t.` + tc.param + ` {
  @1.1.1 ` + tc.lo + `
  @1.4.4 ` + tc.lo + `
  @2.1.1 ` + tc.hi + `
  @2.4.4 ` + tc.hi + `
}
song { a*2 }
`
			l1, r1 := renderEngineBars(t, src, 2)
			l2, r2 := renderEngineBars(t, src, 2)
			// Exact bit-determinism.
			for i := range l1 {
				if math.Float32bits(l1[i]) != math.Float32bits(l2[i]) || math.Float32bits(r1[i]) != math.Float32bits(r2[i]) {
					t.Fatalf("%s not bit-deterministic at frame %d", tc.name, i)
				}
			}
			half := len(l1) / 2
			rms1, hi1, side1 := rmsAndHighRatio(l1[:half], r1[:half])
			rms2, hi2, side2 := rmsAndHighRatio(l1[half:], r1[half:])
			if rms1 < 0.002 || rms2 < 0.002 {
				t.Fatalf("%s near-silent bars: rms1=%v rms2=%v", tc.name, rms1, rms2)
			}
			// Check click-free transitions (no huge single-sample discontinuity).
			maxJump := 0.0
			for i := 1; i < len(l1); i++ {
				jl := math.Abs(float64(l1[i] - l1[i-1]))
				jr := math.Abs(float64(r1[i] - r1[i-1]))
				maxJump = max(maxJump, max(jl, jr))
			}
			if maxJump > 0.65 {
				t.Fatalf("%s suspicious click jump: %v", tc.name, maxJump)
			}
			if tc.checkSide {
				if math.Abs(side2-side1) < 0.03 && math.Abs(hi2-hi1) < 0.01 {
					t.Fatalf("%s automation had negligible stereo/spectral shift: bar1(hi=%.4f, side=%.4f) bar2(hi=%.4f, side=%.4f)", tc.name, hi1, side1, hi2, side2)
				}
			} else {
				relRMS := math.Abs(rms2-rms1) / max(rms1, rms2)
				if math.Abs(hi2-hi1) < 0.008 && relRMS < 0.05 {
					t.Fatalf("%s automation had negligible spectral shift: bar1(rms=%.4f, hi=%.4f) bar2(rms=%.4f, hi=%.4f)", tc.name, rms1, hi1, rms2, hi2)
				}
			}
		})
	}

	// Verify scene overrides + scene restoration on analog.chorus and solo.tone.
	sceneSrc := `cicada 2
tempo 120
key a minor
seed 13
track organ analog {
  model = b3
  tone = 0.65
  chorus = 0.05
  width = 0.85
  level = -6dB
}
track lead solo {
  model = cello
  tone = 0.20
  vibrato = 0.35
  level = -6dB
}
pattern ch notes steps=4 step=1/4 { [a3 c4 e4] - - - }
pattern mel notes steps=4 step=1/4 { a3 - e4 - }
scene a {
  organ = ch
  lead = mel
}
scene b {
  organ = ch
  lead = mel
  organ.chorus = 0.90
  lead.tone = 0.90
}
song {
  a
  b
  a
}
`
	l, r := renderEngineBars(t, sceneSrc, 3)
	barLen := len(l) / 3
	_, hiA1, sideA1 := rmsAndHighRatio(l[:barLen], r[:barLen])
	_, hiB, sideB := rmsAndHighRatio(l[barLen:2*barLen], r[barLen:2*barLen])
	_, hiA2, _ := rmsAndHighRatio(l[2*barLen:], r[2*barLen:])
	if math.Abs(hiB-hiA1) < 0.01 && math.Abs(sideB-sideA1) < 0.03 {
		t.Fatalf("scene b override did not shift sound: barA(hi=%.4f, side=%.4f) barB(hi=%.4f, side=%.4f)", hiA1, sideA1, hiB, sideB)
	}
	if hiA2 >= hiB {
		t.Fatalf("returning to scene a did not restore darker tone: barB=%.4f barA2=%.4f", hiB, hiA2)
	}
}
