package render

import (
	"bytes"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"os"
	"path/filepath"
	"testing"
)

const trackEffectsRenderScore = `cicada 2
tempo 120
fx warm drive { mix = 0 }
fx edge drive { mix = 0 }
fx hp eq { type = highpass frequency = 80Hz q = 0.707 }
fx leveler comp { threshold = -18dB ratio = 3 makeup = 0dB }
fx sibilance deesser {}
fx punch transient { attack = 1dB }
master { insert = punch }
track lead acid { insert = warm -> edge -> hp -> leveler -> sibilance }
track double acid { level = -12dB }
pattern line acid { 1 . 3 . 5 . 3 . }
scene main { lead = line double = line }
song { main*2 }
`

func TestTrackEffectsWAVPreservesNativeProcessingLatencyAndBlocks(t *testing.T) {
	score, ds := notation.Parse([]byte(trackEffectsRenderScore))
	p, ds := project.FromScore(score)
	if p == nil {
		t.Fatal(ds)
	}
	cfg, err := project.CompileEngine(p, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	e, err := engine.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	native := driftEngine(t, cfg, 1, .1, e.LatencyFrames())
	offline := driftOffline(t, score, 1, .1, 128)
	peak, _ := driftDelta(t, offline, native)
	if peak > 1e-6 {
		t.Fatalf("track effects export/native difference %g", peak)
	}
	var reference []byte
	for _, block := range []int{16, 128, 4096} {
		var out bytes.Buffer
		dither := false
		report, err := WAV(score, Options{SampleRate: 48000, Bits: 32, Bars: 1, TailSec: .1, Block: block, Dither: &dither}, &out)
		if err != nil {
			t.Fatal(err)
		}
		if report.Frames != 100800 {
			t.Fatal("track/master latency changed exported length")
		}
		if reference == nil {
			reference = bytes.Clone(out.Bytes())
		} else if !bytes.Equal(reference, out.Bytes()) {
			t.Fatalf("export changed across block size %d", block)
		}
	}
}

func TestSingleStageTrackTransientAndWidthUseScheduledEngine(t *testing.T) {
	for _, fxDecl := range []string{
		"fx snap transient { attack = 3dB }\ntrack lead acid { insert = snap }\n",
		"fx spread width { amount = 1.5 bass_mono = 120Hz }\ntrack lead acid { insert = spread }\n",
	} {
		source := "cicada 2\ntempo 120\n" + fxDecl + "pattern line acid { 1 . 3 . 5 . 3 . }\nscene main { lead = line }\nsong { main }\n"
		score, ds := notation.Parse([]byte(source))
		for _, d := range ds {
			if d.Severity == "error" {
				t.Fatalf("parse error: %+v", d)
			}
		}
		if !UsesScheduledEngine(score, Options{}) {
			t.Fatalf("expected single-stage insert to route through scheduled engine: %s", fxDecl)
		}
		p, _ := project.FromScore(score)
		cfg, err := project.CompileEngine(p, 48000, 128)
		if err != nil {
			t.Fatal(err)
		}
		e, err := engine.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		native := driftEngine(t, cfg, 1, .1, e.LatencyFrames())
		offline := driftOffline(t, score, 1, .1, 128)
		peak, _ := driftDelta(t, offline, native)
		if peak > 1e-6 {
			t.Fatalf("single-stage track effect export/native difference %g", peak)
		}
	}
}

func Test4BandEQAndInlineTimeFXWAVAndStems(t *testing.T) {
	source := `cicada 2
tempo 128
fx strip eq {
  type = highpass frequency = 90Hz q = 0.7
  band2_frequency = 450Hz band2_gain = -3dB
  band3_frequency = 3.2kHz band3_q = 1.5 band3_gain = 2.5dB
  band4_type = high_shelf band4_frequency = 9kHz band4_gain = 1.5dB
}
fx slap delay { time = 1/16 feedback = 0.2 }
fx dub tape { time = 1/8 saturation = 0.25 }
fx plate reverb { decay = 1.1s }
bus kit { insert = dub -> plate }
track lead acid { insert = strip -> slap out = kit }
pattern line acid { 1 . 3 . 5 . 3 . }
scene main { lead = line }
song { main }
`
	score, ds := notation.Parse([]byte(source))
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("parse error: %+v", d)
		}
	}
	if !UsesScheduledEngine(score, Options{}) {
		t.Fatal("expected inline FX score to use scheduled engine")
	}
	var ref []byte
	dither := false
	for _, block := range []int{16, 128, 1024} {
		var out bytes.Buffer
		if _, err := WAV(score, Options{SampleRate: 48000, Bits: 32, Bars: 1, TailSec: .05, Block: block, Dither: &dither}, &out); err != nil {
			t.Fatalf("WAV block %d: %v", block, err)
		}
		if ref == nil {
			ref = bytes.Clone(out.Bytes())
		} else if !bytes.Equal(ref, out.Bytes()) {
			t.Fatalf("WAV output changed across block size %d", block)
		}
	}
	stemsDir := filepath.Join(t.TempDir(), "stems")
	if _, err := Stems(score, Options{SampleRate: 48000, Bits: 32, Bars: 1, TailSec: .05, Block: 128, Dither: &dither}, stemsDir); err != nil {
		t.Fatalf("Stems: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stemsDir, "return-c.wav")); !os.IsNotExist(err) {
		t.Fatalf("inline reverb must not allocate extra return stem return-c.wav (err=%v)", err)
	}
}
