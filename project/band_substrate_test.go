package project

import (
	"math"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/graph"
	"m31labs.dev/cicada/kernel/spatial"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/kernel/voice/modeledkit"
	"m31labs.dev/cicada/notation"
)

const bandSubstrateScore = `
instrument trumpet {
  param band_section = 1
  param band_desks = 2
  param band_stage = 1
  voice mono {
    out = saw(pitch) * env(gate, 90ms) * velocity * 0.3
  }
}
instrument chimes {
  param band_section = 5
  voice mono {
    out = sine(pitch) * env(gate, 300ms) * velocity * 0.2
  }
}
instrument glass_acoustic {
  param acoustic_mode = 1
  param acoustic_release = 120ms
  voice poly {
    out = sine(pitch) * env(gate, 200ms) * velocity * 0.15
  }
}
kit battery {
  sd = model.marching_snare
  bd = model.marching_bass1
}
pattern fanfare notes { [c4 e4 g4] e4 g4~ a4 }
pattern chime notes { c6 . [e6 g6 c7] . }
pattern glassline notes { c5 e5 g5 . }
pattern beat drums steps=4 {
  bd: x...
  sd: .x..
}
track brass trumpet {}
track bells chimes {}
track pad glass_acoustic {}
track drums battery { sd_level = -3dB bd_level = -9dB sd_pan = 0.25 }
scene main { brass = fanfare bells = chime pad = glassline drums = beat }
song { main }
`

func TestBandSubstrateScoreRenders(t *testing.T) {
	score, diagnostics := notation.Parse([]byte(bandSubstrateScore))
	for _, diagnostic := range diagnostics {
		if diagnostic.Severity == "error" {
			t.Fatalf("source parse: %+v", diagnostic)
		}
	}
	if score == nil {
		t.Fatal("source parse produced no score")
	}
	p, diagnostics := FromScore(score)
	if p == nil || len(diagnostics) != 0 {
		t.Fatalf("compile: %+v", diagnostics)
	}
	cfg, err := CompileEngine(p, 48_000, 128)
	if err != nil {
		t.Fatal(err)
	}
	// Brass section: trumpet profile 0, two desks, lead rank by default;
	// chords on its mono fallback graph validate via band polyphony.
	brass := cfg.Track[0]
	if brass.Kind != engine.VoiceBrassSection || brass.Brass == nil {
		t.Fatalf("trumpet track is not a brass section: %+v", brass)
	}
	if brass.Brass.Profile != 0 || brass.Brass.Desks != 2 || brass.Brass.RankGroup != 0 {
		t.Fatalf("trumpet section config: %+v", brass.Brass)
	}
	if brass.Brass.Spread != 0.7 || brass.Brass.CorrelationRho != 0.35 || brass.Brass.Dynamic != 1 {
		t.Fatalf("trumpet section defaults: %+v", brass.Brass)
	}
	if cfg.BandStage == nil || !cfg.BandStage.Enabled {
		t.Fatalf("band_stage = 1 did not enable the band stage: %+v", cfg.BandStage)
	}
	// Chimes: section 5, battery rank by default.
	bells := cfg.Track[1]
	if bells.Kind != engine.VoiceBandChimes || bells.Brass == nil || bells.Brass.RankGroup != 3 {
		t.Fatalf("chimes track: kind=%v brass=%+v", bells.Kind, bells.Brass)
	}
	// Acoustic graph instrument: the descriptor reaches the lowered graph.
	pad := cfg.Track[2]
	if pad.Graph.Flags&graph.FlagAcousticMode == 0 {
		t.Fatalf("acoustic_mode did not set FlagAcousticMode: flags=%d", pad.Graph.Flags)
	}
	if pad.Graph.AcousticReleaseMS < 55 {
		t.Fatalf("acoustic release lost in lowering: %v", pad.Graph.AcousticReleaseMS)
	}
	// Battery kit: marching roles, roll only on the snare, lane params applied.
	kit := cfg.Track[3].Kit
	if kit == nil {
		t.Fatal("battery track has no kit bindings")
	}
	snare := kit[drum.SD]
	if snare.Kind != engine.KitLaneBattery || snare.BatteryRole != modeledkit.BandDrumSnare ||
		!snare.BatteryRollEnabled || snare.BatteryLevelDB != -3 || snare.BatteryPan != 0.25 {
		t.Fatalf("snare battery lane: %+v", snare)
	}
	bass := kit[drum.BD]
	if bass.Kind != engine.KitLaneBattery || bass.BatteryRole != modeledkit.BandDrumBass1 ||
		bass.BatteryRollEnabled || bass.BatteryLevelDB != -9 {
		t.Fatalf("bass1 battery lane: %+v", bass)
	}

	e, err := engine.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff}) {
		t.Fatal("play command rejected")
	}
	var left, right [128]float32
	energy := 0.0
	for range 256 {
		e.Render(left[:], right[:])
		for i := range left {
			for _, sample := range [2]float32{left[i], right[i]} {
				if math.IsNaN(float64(sample)) || math.IsInf(float64(sample), 0) {
					t.Fatalf("non-finite sample %v", sample)
				}
				energy += float64(sample) * float64(sample)
			}
		}
		var message cmd.Message
		for e.Poll(&message) {
			if message.Kind == cmd.Fault {
				t.Fatalf("band substrate fault %d", message.A)
			}
		}
	}
	if energy == 0 {
		t.Fatal("band substrate score rendered silence")
	}
}

func TestBandStageDefaultSeatsSpreadRanks(t *testing.T) {
	cfg := defaultBandStageConfig()
	if cfg == nil || !cfg.Enabled {
		t.Fatalf("default band stage not enabled: %+v", cfg)
	}
	if cfg.Seats != spatial.DefaultBandSeats() {
		t.Fatalf("default seats = %+v, want spatial.DefaultBandSeats() %+v", cfg.Seats, spatial.DefaultBandSeats())
	}
	for _, seat := range cfg.Seats {
		if seat.Pan == 0 {
			t.Fatalf("rank %v: Pan = 0, want stereo section spread (non-centre)", seat.Group)
		}
	}
	if cfg.Field != spatial.DefaultBandFieldConfig() {
		t.Fatalf("default field = %+v, want spatial.DefaultBandFieldConfig() %+v", cfg.Field, spatial.DefaultBandFieldConfig())
	}
}

func TestBandSectionDescriptorValidation(t *testing.T) {
	inst := Instrument{ID: "bad", Params: []InstrumentParam{{ID: "band_section", Unit: "unit", Default: 99}}}
	if _, _, _, err := bandInstrumentSpec(inst, nil); err == nil || !strings.Contains(err.Error(), "band_section") {
		t.Fatalf("band_section 99 accepted: %v", err)
	}
	inst.Params[0].Default = 2
	kind, brass, isBand, err := bandInstrumentSpec(inst, nil)
	if err != nil || !isBand || kind != engine.VoiceBrassSection || brass.Profile != 1 || brass.RankGroup != 1 {
		t.Fatalf("mellophone spec: kind=%v brass=%+v isBand=%v err=%v", kind, brass, isBand, err)
	}
	// A track override wins over the instrument default.
	section := 5.0
	trackParams := map[string]Value{"band_section": {Unit: "unit", Number: &section}}
	kind, brass, isBand, err = bandInstrumentSpec(inst, trackParams)
	if err != nil || !isBand || kind != engine.VoiceBandChimes || brass.RankGroup != 3 {
		t.Fatalf("chimes override: kind=%v brass=%+v isBand=%v err=%v", kind, brass, isBand, err)
	}
	// No descriptor: an ordinary instrument.
	if _, _, isBand, err := bandInstrumentSpec(Instrument{ID: "plain"}, nil); err != nil || isBand {
		t.Fatalf("plain instrument marked band: isBand=%v err=%v", isBand, err)
	}
}

func TestBandSubstrateInvalidSectionRejected(t *testing.T) {
	source := strings.Replace(bandSubstrateScore, "param band_section = 1", "param band_section = 99", 1)
	// Drop the chord so source compilation succeeds and the rejection is
	// attributable to band_section validation alone.
	source = strings.Replace(source, "[c4 e4 g4] e4 g4~ a4", "c4 e4 g4 a4", 1)
	score, diagnostics := notation.Parse([]byte(source))
	for _, diagnostic := range diagnostics {
		if diagnostic.Severity == "error" {
			t.Fatalf("source parse: %+v", diagnostic)
		}
	}
	p, diagnostics := FromScore(score)
	if p == nil {
		found := false
		for _, d := range diagnostics {
			if strings.Contains(d.Message, "band_section") && d.Severity == "error" {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected band_section diagnostic, got: %+v", diagnostics)
		}
		return
	}
	if err := ValidateProject(p); err == nil || !strings.Contains(err.Error(), "band_section") {
		t.Fatalf("band_section 9 passed validation: %v", err)
	}
}

const orchestraScore = `
instrument violins {
  param band_section = 6
  param band_desks = 6
  param band_stage = 2
  voice mono {
    out = saw(pitch) * env(gate, 90ms) * velocity * 0.2
  }
}
instrument cellos {
  param band_section = 8
  param band_desks = 4
  voice mono {
    out = saw(pitch) * env(gate, 90ms) * velocity * 0.2
  }
}
instrument horns {
  param band_section = 10
  param band_desks = 4
  voice mono {
    out = saw(pitch) * env(gate, 90ms) * velocity * 0.2
  }
}
instrument tuba {
  param band_section = 11
  param band_desks = 2
  voice mono {
    out = saw(pitch) * env(gate, 90ms) * velocity * 0.2
  }
}
kit orch_perc {
  sd = model.concert_snare
  bd = model.timpani1
  cy = model.orch_crash
}
pattern melody notes { [d4 f4 a4] e4 f4~ g4 }
pattern bass notes { d3 . c3 . }
pattern hornline notes { a3 c4 d4 . }
pattern lowtuba notes { d2 . a1 . }
pattern perc drums steps=4 {
  bd: x.x.
  sd: .x..
  cy: x...
}
track vln violins {}
track vlc cellos {}
track hn horns {}
track tba tuba {}
track drums orch_perc {}
scene main { vln = melody vlc = bass hn = hornline tba = lowtuba drums = perc }
song { main }
`

func TestOrchestraScoreRendersAndEncodes(t *testing.T) {
	score, diagnostics := notation.Parse([]byte(orchestraScore))
	for _, diagnostic := range diagnostics {
		if diagnostic.Severity == "error" {
			t.Fatalf("source parse: %+v", diagnostic)
		}
	}
	p, diagnostics := FromScore(score)
	if p == nil || len(diagnostics) != 0 {
		t.Fatalf("compile: %+v", diagnostics)
	}
	cfg, err := CompileEngine(p, 48_000, 128)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Track[0].Kind != engine.VoiceBrassSection || cfg.Track[0].Brass.Profile != 16 || cfg.Track[0].Brass.Desks != 6 || cfg.Track[0].Brass.RankGroup != 0 {
		t.Fatalf("violin track config: %+v", cfg.Track[0].Brass)
	}
	if cfg.Track[1].Brass.Profile != 18 || cfg.Track[1].Brass.RankGroup != 1 {
		t.Fatalf("cello track config: %+v", cfg.Track[1].Brass)
	}
	if cfg.Track[2].Brass.Profile != 4 || cfg.Track[2].Brass.RankGroup != 1 {
		t.Fatalf("horn track config: %+v", cfg.Track[2].Brass)
	}
	if cfg.Track[3].Brass.Profile != 5 || cfg.Track[3].Brass.RankGroup != 2 {
		t.Fatalf("tuba track config: %+v", cfg.Track[3].Brass)
	}
	if cfg.BandStage == nil || !cfg.BandStage.Enabled || cfg.BandStage.Field.View != spatial.FieldViewConcertHall || cfg.BandStage.Seats != spatial.DefaultOrchestraSeats() {
		t.Fatalf("band_stage = 2 config: %+v", cfg.BandStage)
	}
	kit := cfg.Track[4].Kit
	if !kit[drum.BD].BatteryRollEnabled || kit[drum.BD].BatteryRole != modeledkit.BandDrumTimpani1 {
		t.Fatalf("timpani lane: %+v", kit[drum.BD])
	}
	if !kit[drum.SD].BatteryRollEnabled || kit[drum.SD].BatteryRole != modeledkit.BandDrumConcertSnare {
		t.Fatalf("concert snare lane: %+v", kit[drum.SD])
	}
	if kit[drum.CY].BatteryRole != modeledkit.BandDrumOrchCrash {
		t.Fatalf("orch crash lane: %+v", kit[drum.CY])
	}

	e, err := engine.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff}) {
		t.Fatal("play command rejected")
	}
	var left, right [128]float32
	energy := 0.0
	for range 128 {
		e.Render(left[:], right[:])
		for i := range left {
			energy += float64(left[i])*float64(left[i]) + float64(right[i])*float64(right[i])
		}
		var message cmd.Message
		for e.Poll(&message) {
			if message.Kind == cmd.Fault {
				t.Fatalf("orchestra fault %d", message.A)
			}
		}
	}
	if energy == 0 {
		t.Fatal("orchestra score rendered silence")
	}

	img, needs, err := kernelimage.EncodeBand(cfg, kernelimage.Options{Band: true})
	if err != nil {
		t.Fatalf("kernelimage.EncodeBand: %v (needs=%v)", err, len(needs))
	}
	decoded, err := kernelimage.Decode(img, 48_000, 128)
	if err != nil {
		t.Fatalf("kernelimage.Decode: %v", err)
	}
	if decoded.BandStage == nil || decoded.BandStage.Field.View != spatial.FieldViewConcertHall {
		t.Fatalf("decoded BandStage: %+v", decoded.BandStage)
	}
	if decoded.Track[0].Brass == nil || decoded.Track[0].Brass.Profile != 16 {
		t.Fatalf("decoded violin track: %+v", decoded.Track[0].Brass)
	}
}
