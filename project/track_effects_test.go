package project

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/notation"
	"testing"
)

const vocalChainScore = `cicada 2
fx hp eq { type = highpass frequency = 80Hz q = 0.707 }
fx body eq { type = peak frequency = 350Hz q = 1 gain = -2dB }
fx vocal_comp comp { threshold = -18dB ratio = 3 makeup = 0dB }
fx deess deesser { frequency = 6000Hz threshold = -24dB ratio = 4 range = 9dB }
fx glue comp { threshold = -12dB ratio = 2 makeup = 0dB }
bus music { insert = glue }
track lead acid { insert = hp -> body -> vocal_comp -> deess }
track double acid { insert = hp -> vocal_comp -> deess }
pattern phrase acid { 1 . 3 . 5 . 3 . }
scene main { lead = phrase double = phrase }
song { main*2 }
`

func TestTrackChainSourceJSONAndImagePreserveRender(t *testing.T) {
	p := masterProject(t, vocalChainScore)
	source, err := ToSource(p)
	if err != nil {
		t.Fatal(err)
	}
	p2 := masterProject(t, string(source))
	if !SemanticEqual(p, p2) {
		t.Fatal("source lost track stages")
	}
	js, err := CanonicalJSON(p)
	if err != nil {
		t.Fatal(err)
	}
	p2, err = DecodeJSON(js)
	if err != nil || !SemanticEqual(p, p2) {
		t.Fatalf("JSON lost track stages %v", err)
	}
	for _, rate := range []int{44100, 48000, 96000} {
		cfg, err := CompileEngine(p, rate, 128)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.CompMusic == nil || cfg.CompMusic.Threshold != -12 || len(cfg.Track[0].InsertChain) != 4 || len(cfg.Track[1].InsertChain) != 3 {
			t.Fatal("track compression leaked to music bus")
		}
		image, err := kernelimage.Encode(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if binary.LittleEndian.Uint16(image[30:32])&kernelimage.TrackEffectsCapability == 0 {
			t.Fatal("missing track effect capability")
		}
		decoded, err := kernelimage.Decode(image, rate, 128)
		if err != nil {
			t.Fatal(err)
		}
		a, err := engine.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		b, err := engine.New(decoded)
		if err != nil {
			t.Fatal(err)
		}
		a.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
		b.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
		var al, ar, bl, br [128]float32
		for i := 0; i < 1000; i++ {
			a.Render(al[:], ar[:])
			b.Render(bl[:], br[:])
			if al != bl || ar != br {
				t.Fatalf("native/image render differed at rate %d block %d", rate, i)
			}
		}
		bits := binary.LittleEndian.Uint16(image[30:32])
		binary.LittleEndian.PutUint16(image[30:32], bits&^kernelimage.TrackEffectsCapability)
		if _, err := kernelimage.Decode(image, rate, 128); err == nil {
			t.Fatal("chain accepted without capability")
		}
	}
	if !bytes.Contains(source, []byte("hp -> body -> vocal_comp -> deess")) {
		t.Fatal("authored chain order missing")
	}
}

func TestTrackTransientAndWidthRoundTripAndImage(t *testing.T) {
	source := `cicada 2
fx snap transient { attack = 3dB sustain = -2dB }
fx mono_bass width { amount = 1.25 bass_mono = 120Hz mono_guard = 2.5dB }
track bass acid { insert = snap -> mono_bass }
pattern phrase acid { 1 . 3 . 5 . 3 . }
scene main { bass = phrase }
song { main*2 }
`
	p := masterProject(t, source)
	cfg, err := CompileEngine(p, 48000, 128)
	if err != nil {
		t.Fatalf("CompileEngine: %v", err)
	}
	if len(cfg.Track[0].InsertChain) != 2 || cfg.Track[0].InsertChain[0].Kind != engine.TrackEffectTransient || cfg.Track[0].InsertChain[1].Kind != engine.TrackEffectWidth {
		t.Fatalf("unexpected track insert chain: %+v", cfg.Track[0].InsertChain)
	}
	image, err := kernelimage.Encode(cfg)
	if err != nil {
		t.Fatalf("kernelimage.Encode: %v", err)
	}
	decoded, err := kernelimage.Decode(image, 48000, 128)
	if err != nil {
		t.Fatalf("kernelimage.Decode: %v", err)
	}
	if w := decoded.Track[0].InsertChain[1].Width; w == nil || w.MonoGuardDB != 2.5 {
		t.Fatalf("lost mono guard on image round trip: %+v", w)
	}
	a, err := engine.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	b, err := engine.New(decoded)
	if err != nil {
		t.Fatal(err)
	}
	a.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	b.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	var al, ar, bl, br [128]float32
	for i := 0; i < 64; i++ {
		a.Render(al[:], ar[:])
		b.Render(bl[:], br[:])
		if al != bl || ar != br {
			t.Fatalf("native/image render differed at block %d", i)
		}
	}
}
func TestTrackChainRejectsInvalidRoutesAndValues(t *testing.T) {
	for _, mutation := range []struct{ from, to string }{
		{"insert = hp -> body -> vocal_comp -> deess", "insert = hp -> hp"},
		{"frequency = 6000Hz", "frequency = 16000Hz"},
		{"range = 9dB", "range = 30dB"},
		{"makeup = 0dB }\nfx deess", "makeup = 0dB sidechain = double }\nfx deess"},
	} {
		source := bytes.Replace([]byte(vocalChainScore), []byte(mutation.from), []byte(mutation.to), 1)
		score, ds := notation.Parse(source)
		if hasTestErrors(ds) {
			continue
		}
		p, ds := FromScore(score)
		if p != nil && !hasTestErrors(ds) {
			t.Fatalf("accepted invalid chain %s", mutation.to)
		}
	}
	p := masterProject(t, vocalChainScore)
	if _, err := ResolveParameterPath(p, "vocal_comp.threshold"); err == nil {
		t.Fatal("track comp incorrectly advertised global live automation")
	}
}
func hasTestErrors(ds []notation.Diagnostic) bool {
	for _, d := range ds {
		if d.Severity == "error" {
			return true
		}
	}
	return false
}

func TestTrack4BandEQAndInlineTimeFXCompileAndRoute(t *testing.T) {
	source := `cicada 2
tempo 128
fx strip eq {
  type = highpass frequency = 80Hz q = 0.7
  band2_frequency = 400Hz band2_q = 2 band2_gain = -3dB
  band3_type = peak band3_frequency = 3kHz band3_gain = 2dB
  band4_type = high_shelf band4_frequency = 10kHz band4_gain = 1.5dB
}
fx slap delay { time = 1/16 feedback = 0.25 }
fx dub tape { time = 1/8 saturation = 0.3 }
fx hall reverb { decay = 1.2s }
fx room reverb { decay = 2.4s }
bus kit { insert = dub -> hall }
track lead acid { insert = strip -> slap out = kit }
track pad acid { send room = -6dB }
pattern p acid steps=4 { c3 . . . }
scene main { lead=p pad=p }
song { main }
`
	score, ds := notation.Parse([]byte(source))
	if hasTestErrors(ds) {
		t.Fatalf("Parse diagnostics: %+v", ds)
	}
	if got := ReverbReturns(score); fmt.Sprint(got) != "[room]" {
		t.Fatalf("ReverbReturns = %v, want [room]", got)
	}
	p := masterProject(t, source)
	if FirstReverbName(p) != "room" {
		t.Fatalf("FirstReverbName = %q, want room", FirstReverbName(p))
	}
	cfg, err := CompileEngine(p, 48000, 128)
	if err != nil {
		t.Fatalf("CompileEngine: %v", err)
	}
	if cfg.DelayA != nil || cfg.TapeA != nil {
		t.Fatalf("inline delay/tape must not allocate slot A: delayA=%v tapeA=%v", cfg.DelayA, cfg.TapeA)
	}
	if cfg.ReverbB == nil || (cfg.Routing != nil && len(cfg.Routing.Returns) != 0) {
		t.Fatalf("expected only send reverb room in slot B: reverbB=%v returns=%v", cfg.ReverbB, cfg.Routing)
	}
	if len(cfg.Track[0].InsertChain) != 2 {
		t.Fatalf("expected 2 stages on lead, got %d", len(cfg.Track[0].InsertChain))
	}
	eqStage := cfg.Track[0].InsertChain[0]
	if eqStage.Kind != engine.TrackEffectEQ || !eqStage.EQBands[0].Enabled || !eqStage.EQBands[1].Enabled || !eqStage.EQBands[2].Enabled {
		t.Fatalf("expected 4 active EQ bands, got %+v", eqStage)
	}
	if eqStage.EQBands[1].Type != 0 || eqStage.EQBands[1].Q != 1 {
		t.Fatalf("unexpected default band3 init: %+v", eqStage.EQBands[1])
	}
	delayStage := cfg.Track[0].InsertChain[1]
	if delayStage.Kind != engine.TrackEffectDelay || delayStage.Delay == nil || delayStage.Delay.Mix != 0.25 {
		t.Fatalf("expected inline delay default mix=0.25, got %+v", delayStage)
	}
	if len(cfg.GroupBuses) != 1 || len(cfg.GroupBuses[0].InsertChain) != 2 {
		t.Fatalf("expected group bus chain, got %+v", cfg.GroupBuses)
	}
	if cfg.GroupBuses[0].InsertChain[1].Kind != engine.TrackEffectReverb || cfg.GroupBuses[0].InsertChain[1].Reverb.Mix != 0.25 {
		t.Fatalf("expected inline reverb default mix=0.25, got %+v", cfg.GroupBuses[0].InsertChain[1])
	}

	// Track EQ band 2..4 must still respect track upper frequency bound (19845Hz)
	// and inserted FX cannot be send targets.
	for _, bad := range []string{
		"cicada 2\ntempo 120\nfx strip eq { band2_frequency = 20500Hz }\ntrack lead acid { insert = strip }\npattern p acid steps=1 { c3 }\nscene main { lead=p }\nsong { main }\n",
		"cicada 2\ntempo 120\nfx slap delay {}\ntrack lead acid { insert = slap }\ntrack pad acid { send slap = -6dB }\npattern p acid steps=1 { c3 }\nscene main { lead=p pad=p }\nsong { main }\n",
	} {
		s, ds := notation.Parse([]byte(bad))
		if hasTestErrors(ds) {
			continue
		}
		if proj, pds := FromScore(s); proj != nil && !hasTestErrors(pds) && ValidateProject(proj) == nil {
			t.Fatalf("accepted invalid score:\n%s", bad)
		}
	}
}
