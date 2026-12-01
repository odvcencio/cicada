package project

import (
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/controls"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/notation"
)

func TestKitGraphLaneOverridesAndMixControls(t *testing.T) {
	source := `cicada 2
tempo 120
instrument thump {
  param freq = 60Hz
  param decay = 180ms
  voice mono {
    let env = adsr(gate, 1ms, decay, 0, 20ms)
    out = sine(freq * (1 + env * 2)) * env * velocity * 0.5
  }
}
instrument hat_gr {
  param tone = 6000Hz
  voice mono {
    let env = adsr(gate, 1ms, 50ms, 0, 10ms)
    out = highpass(noise(), tone) * env * velocity * 0.4
  }
}
kit custom {
  bd = thump
  ch = hat_gr
}
track drums custom {
  bd_level = -3dB
  bd_pan = -0.5
  bd_freq = 50Hz
  bd_decay = 240ms
  ch_level = -9dB
  ch_pan = 0.6
  ch_tone = 8000Hz
}
pattern beat drums {
  bd: x . x .
  ch: x x x x
}
scene main { drums = beat }
song { main }
`
	score, ds := notation.Parse([]byte(source))
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("unexpected parse diagnostic: %+v", d)
		}
	}
	_, checkDiags := Check(score)
	for _, d := range checkDiags {
		if d.Severity == "error" {
			t.Fatalf("unexpected check diagnostic: %+v", d)
		}
	}
	p, fromDiags := FromScore(score)
	if p == nil {
		t.Fatalf("FromScore failed: %+v", fromDiags)
	}
	cfg, err := CompileEngine(p, 48000, 128)
	if err != nil {
		t.Fatalf("CompileEngine: %v", err)
	}
	bd := cfg.Track[0].Kit[drum.BD]
	if bd.Kind != engine.KitLaneGraph || !bd.GraphLevelSet || bd.GraphLevelDB != -3 || bd.GraphPan != -0.5 {
		t.Fatalf("unexpected bd binding: %+v", bd)
	}
	ch := cfg.Track[0].Kit[drum.CH]
	if ch.Kind != engine.KitLaneGraph || !ch.GraphLevelSet || ch.GraphLevelDB != -9 || ch.GraphPan != 0.6 {
		t.Fatalf("unexpected ch binding: %+v", ch)
	}

	view, err := controls.ForTrack(score, "drums")
	if err != nil {
		t.Fatalf("controls.ForTrack: %v", err)
	}
	found := map[string]controls.TrackControl{}
	for _, c := range view.Controls {
		found[c.Name] = c
	}
	for _, name := range []string{"bd_level", "bd_pan", "bd_freq", "bd_decay", "ch_level", "ch_pan", "ch_tone"} {
		tc, ok := found[name]
		if !ok || !tc.Overridden {
			t.Fatalf("expected overridden track control %s, got %+v (present=%v)", name, tc, ok)
		}
	}

	// Render with overrides vs zero-valued defaults to verify audio impact.
	eOverride, err := engine.New(cfg)
	if err != nil {
		t.Fatalf("engine.New override: %v", err)
	}
	eOverride.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	var l1, r1 [128]float32
	eOverride.Render(l1[:], r1[:])
	if l1 == ([128]float32{}) && r1 == ([128]float32{}) {
		t.Fatal("override kit rendered silence")
	}

	baseSource := strings.Replace(source, "  bd_level = -3dB\n  bd_pan = -0.5\n  bd_freq = 50Hz\n  bd_decay = 240ms\n  ch_level = -9dB\n  ch_pan = 0.6\n  ch_tone = 8000Hz\n", "", 1)
	baseScore, _ := notation.Parse([]byte(baseSource))
	baseP, _ := FromScore(baseScore)
	baseCfg, err := CompileEngine(baseP, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	eBase, err := engine.New(baseCfg)
	if err != nil {
		t.Fatal(err)
	}
	eBase.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	var l2, r2 [128]float32
	eBase.Render(l2[:], r2[:])
	if l1 == l2 && r1 == r2 {
		t.Fatal("kit graph lane overrides had no effect on rendered audio")
	}
}

func TestKitGraphLaneOverrideValidation(t *testing.T) {
	p, err := CompileKitTrackWithSamplers(
		Kit{ID: "k", Lanes: map[string]string{"bd": "thump"}},
		nil,
		nil,
		nil,
		48000,
	)
	_ = p
	_ = err

	source := `cicada 2
instrument thump {
  param freq = 60Hz
  voice mono {
    let env = adsr(gate, 1ms, 100ms, 0, 20ms)
    out = sine(freq) * env * velocity * 0.4
  }
}
kit k { bd = thump }
track d k { PLACEHOLDER }
pattern p drums { bd: x . . . }
scene main { d = p }
song { main }
`
	for _, tc := range []struct {
		name, setting, want string
	}{
		{"unknown suffix", "bd_bogus = 1", "CICADA-PARAM"},
		{"wrong unit on freq", "bd_freq = 100ms", "CICADA-PARAM"},
		{"wrong unit on level", "bd_level = 0", "CICADA-PARAM"},
		{"level out of range", "bd_level = 12dB", "CICADA-PARAM"},
		{"pan out of range", "bd_pan = 1.5", "CICADA-PARAM"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			txt := strings.Replace(source, "PLACEHOLDER", tc.setting, 1)
			score, ds := notation.Parse([]byte(txt))
			_, checkDs := Check(score)
			ds = append(ds, checkDs...)
			found := false
			for _, d := range ds {
				if d.Code == tc.want {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("expected diagnostic %s, got %+v", tc.want, ds)
			}
		})
	}
	_ = filepath.Base
}
