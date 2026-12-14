//go:build !tinygo || band

package kernelimage_test

import (
	"bytes"
	"encoding/binary"
	"math"
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/graph"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/spatial"
	"m31labs.dev/cicada/kernel/voice/brass"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/kernel/voice/modeledkit"
	"m31labs.dev/cicada/kernel/voice/sample"
)

func bandSubstratePackStep(note, vel uint8, slide, accent bool) uint32 {
	v, err := seq.PackStep(seq.Step{Note: note, Gate: true, Ratchet: 1, Probability: 100, Velocity: vel, Slide: slide, Accent: accent})
	if err != nil {
		panic(err)
	}
	return v
}

func bandSubstrateConfig(t *testing.T) engine.Config {
	t.Helper()

	// Attack pack for the brass section: stereo, far longer than the
	// external-inline threshold, covering every played pitch.
	const frames = 480
	left := make([]float32, frames)
	right := make([]float32, frames)
	for i := range left {
		left[i] = float32(frames-i) / frames * 0.30
		right[i] = float32(i+1) / frames * 0.20
	}
	attackCfg := sample.DefaultInstrumentConfig()
	attackCfg.Voices = 4
	attackPack := &engine.PackFactory{
		Config: attackCfg,
		Zones: []sample.Zone{{
			Region:       sample.Region{Left: left, Right: right, SampleRate: 48000, RootKey: 48, End: frames},
			KeyLow:       24,
			KeyHigh:      72,
			VelocityLow:  1,
			VelocityHigh: 127,
			Layer:        64,
			Count:        1,
			Gain:         1,
			OneShot:      true,
			ChokeGroup:   0,
			ChokeSustain: true,
		}},
	}

	var patBrass, patChimes, patGraph seq.Pattern
	patBrass.Len = 4
	patBrass.StepTicks = 120
	patBrass.GatePercent = 80
	patBrass.Steps[0] = bandSubstratePackStep(48, 110, false, true)
	patBrass.Chords[0] = seq.ChordStep{Notes: [4]uint8{48, 55, 60, 64}, Count: 4}
	patBrass.Steps[1] = bandSubstratePackStep(50, 100, true, false)
	patBrass.Steps[2] = bandSubstratePackStep(52, 100, false, false)

	patChimes.Len = 4
	patChimes.StepTicks = 120
	patChimes.GatePercent = 80
	patChimes.Steps[0] = bandSubstratePackStep(72, 100, false, false)
	patChimes.Chords[0] = seq.ChordStep{Notes: [4]uint8{72, 76, 79}, Count: 3}
	patChimes.Steps[2] = bandSubstratePackStep(84, 105, false, false)

	patGraph.Len = 4
	patGraph.StepTicks = 120
	patGraph.GatePercent = 80
	patGraph.Steps[0] = bandSubstratePackStep(60, 100, false, false)
	patGraph.Steps[2] = bandSubstratePackStep(64, 100, false, false)

	drums := new([16][drum.LaneCount]seq.Pattern)
	for lane := drum.Lane(0); lane < drum.LaneCount; lane++ {
		drums[0][lane].Len = 4
		drums[0][lane].StepTicks = 120
		drums[0][lane].GatePercent = 80
	}
	drums[0][drum.BD].Steps[0] = bandSubstratePackStep(uint8(drum.BD), 110, false, false)
	drums[0][drum.BD].Steps[3] = bandSubstratePackStep(uint8(drum.BD), 100, false, false)
	drums[0][drum.SD].Steps[1] = bandSubstratePackStep(uint8(drum.SD), 110, false, false)
	drums[0][drum.SD].Steps[2] = bandSubstratePackStep(uint8(drum.SD), 100, false, false)

	kit := &[drum.LaneCount]engine.KitLaneBinding{}
	kit[drum.SD] = engine.KitLaneBinding{Kind: engine.KitLaneBattery, BatteryRole: modeledkit.BandDrumSnare, BatteryLevelDB: -6, BatteryPan: 0.25, BatteryRollEnabled: true}
	kit[drum.BD] = engine.KitLaneBinding{Kind: engine.KitLaneBattery, BatteryRole: modeledkit.BandDrumBass1, BatteryLevelDB: -3.5, BatteryPan: -0.5, BatteryRollEnabled: false}
	kit[drum.CB] = engine.KitLaneBinding{Kind: engine.KitLaneBattery, BatteryRole: modeledkit.BandDrumCrash, BatteryLevelDB: -9, BatteryPan: 0.75, BatteryRollEnabled: true}

	acousticGraph := graph.Program{
		Len: 6, Output: 5, Flags: graph.FlagAcousticMode, AcousticReleaseMS: 70,
		Nodes: [graph.MaxNodes]graph.Node{
			{Op: graph.Pitch}, {Op: graph.Sine, A: 0}, {Op: graph.Gate},
			{Op: graph.Constant, Value: 10000}, {Op: graph.Envelope, A: 2, B: 3},
			{Op: graph.Multiply, A: 1, B: 4},
		},
	}

	cfg := engine.Config{
		SampleRate: 48000,
		MaxBlock:   128,
		Tracks:     4,
		MaxVoices:  64,
		BPMMilli:   120000,
		Seed:       4242,
		Track: [engine.MaxTracks]engine.TrackConfig{
			{Kind: engine.VoiceBrassSection, GainDB: -6, GainSet: true, Brass: &engine.BrassSectionConfig{
				Profile: uint8(brass.ProfileTrumpet), Desks: 4, Spread: 0.7, CorrelationRho: 0.35,
				RankGroup: uint8(spatial.RankLead), Dynamic: uint8(brass.DynamicF), AttackPack: attackPack,
			}},
			{Kind: engine.VoiceBandChimes, GainDB: -9, GainSet: true, Brass: &engine.BrassSectionConfig{
				RankGroup: uint8(spatial.RankBattery),
			}},
			{Kind: engine.VoiceDrums, GainDB: -6, GainSet: true, Kit: kit},
			{Kind: engine.VoiceGraph, GainDB: -6, GainSet: true, Graph: acousticGraph},
		},
		Patterns: []engine.PatternBank{
			{Slots: [16]seq.Pattern{patBrass}},
			{Slots: [16]seq.Pattern{patChimes}},
			{Slots: [16]seq.Pattern{{Len: 4, StepTicks: 120, GatePercent: 80}}, Drums: drums},
			{Slots: [16]seq.Pattern{patGraph}},
		},
		Scenes: []engine.Scene{
			{Track: [engine.MaxTracks]engine.SceneBinding{
				{Mode: engine.SceneSlot, Slot: 0}, {Mode: engine.SceneSlot, Slot: 0},
				{Mode: engine.SceneSlot, Slot: 0}, {Mode: engine.SceneSlot, Slot: 0},
			}},
		},
		Song: []engine.SongEntry{{Scene: 0, Bars: 1}},
		BandStage: &engine.BandStageConfig{
			Enabled: true,
			Seats: [4]spatial.SeatConfig{
				{Group: spatial.RankLead, DistanceMeters: 2.5, Pan: -0.25, BellAngleDeg: 30, ExplicitMute: false, EarlyGain: 0.8, HighShelfDB: 1.5},
				{Group: spatial.RankInner, DistanceMeters: 3.5, Pan: 0.1, BellAngleDeg: 15, ExplicitMute: false, EarlyGain: 0.6, HighShelfDB: -2},
				{Group: spatial.RankLow, DistanceMeters: 5, Pan: 0, BellAngleDeg: 0, ExplicitMute: true, EarlyGain: 0.4, HighShelfDB: 0},
				{Group: spatial.RankBattery, DistanceMeters: 7, Pan: 0.5, BellAngleDeg: 45, ExplicitMute: false, EarlyGain: 0.9, HighShelfDB: 3},
			},
			Field:              spatial.DefaultFieldConfig(spatial.FieldViewNearStand),
			DriveLatencyFrames: 37,
		},
	}
	// The field stage config must round-trip field-for-field, so use
	// non-default values in every field.
	cfg.BandStage.Field.DistanceMeters = 12.5
	cfg.BandStage.Field.StandReturnGain = 0.42
	cfg.BandStage.Field.LateDecaySec = 1.2
	cfg.BandStage.Field.LateDampHz = 5000
	cfg.BandStage.Field.Width = 1.05
	if _, err := engine.New(cfg); err != nil {
		t.Fatalf("band substrate source config does not play: %v", err)
	}
	return cfg
}

func bandFloat32Bits(samples []float32) []byte {
	var buf bytes.Buffer
	for _, s := range samples {
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], math.Float32bits(s))
		buf.Write(b[:])
	}
	return buf.Bytes()
}

func TestBandSubstrateRoundTripRendersBitIdentical(t *testing.T) {
	cfg := bandSubstrateConfig(t)

	image, needs, err := kernelimage.EncodeBand(cfg, kernelimage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(needs) != 0 {
		t.Fatalf("inline band image needs %d external assets, want none", len(needs))
	}
	if flags := binary.LittleEndian.Uint32(image[8:12]); flags&kernelimage.BandSubstrateFlag == 0 {
		t.Fatalf("band substrate image header flags %#x lack BandSubstrateFlag", flags)
	}

	decoded, err := kernelimage.Decode(image, cfg.SampleRate, cfg.MaxBlock)
	if err != nil {
		t.Fatal(err)
	}

	// Field-for-field checks on every substrate record.
	if decoded.Track[0].Brass == nil {
		t.Fatal("decoded brass track lost its Brass config")
	}
	brassCfg := decoded.Track[0].Brass
	wantBrass := cfg.Track[0].Brass
	if brassCfg.Profile != wantBrass.Profile || brassCfg.Desks != wantBrass.Desks ||
		brassCfg.Spread != wantBrass.Spread || brassCfg.CorrelationRho != wantBrass.CorrelationRho ||
		brassCfg.RankGroup != wantBrass.RankGroup || brassCfg.Dynamic != wantBrass.Dynamic {
		t.Fatalf("decoded brass config %+v, want %+v", brassCfg, wantBrass)
	}
	if brassCfg.AttackPack == nil || len(brassCfg.AttackPack.Zones) != 1 {
		t.Fatal("decoded brass track lost its attack pack")
	}
	if !reflect.DeepEqual(brassCfg.AttackPack.Zones[0].Region.Left, wantBrass.AttackPack.Zones[0].Region.Left) ||
		!reflect.DeepEqual(brassCfg.AttackPack.Zones[0].Region.Right, wantBrass.AttackPack.Zones[0].Region.Right) {
		t.Fatal("decoded brass attack pack PCM differs from the source")
	}
	if decoded.Track[1].Brass == nil || decoded.Track[1].Brass.RankGroup != uint8(spatial.RankBattery) {
		t.Fatalf("decoded chime rank group %+v, want RankBattery", decoded.Track[1].Brass)
	}
	bd := decoded.Track[2].Kit[drum.BD]
	if bd.Kind != engine.KitLaneBattery || bd.BatteryRole != modeledkit.BandDrumBass1 ||
		bd.BatteryLevelDB != -3.5 || bd.BatteryPan != -0.5 || bd.BatteryRollEnabled {
		t.Fatalf("decoded bass-drum battery lane %+v", bd)
	}
	sd := decoded.Track[2].Kit[drum.SD]
	if sd.Kind != engine.KitLaneBattery || sd.BatteryRole != modeledkit.BandDrumSnare ||
		sd.BatteryLevelDB != -6 || sd.BatteryPan != 0.25 || !sd.BatteryRollEnabled {
		t.Fatalf("decoded snare battery lane %+v", sd)
	}
	if decoded.Track[3].Graph.Flags != graph.FlagAcousticMode || decoded.Track[3].Graph.AcousticReleaseMS != 70 {
		t.Fatalf("decoded acoustic graph flags %#x release %v, want acoustic/70",
			decoded.Track[3].Graph.Flags, decoded.Track[3].Graph.AcousticReleaseMS)
	}
	if !reflect.DeepEqual(decoded.BandStage, cfg.BandStage) {
		t.Fatalf("decoded band stage %+v, want %+v", decoded.BandStage, cfg.BandStage)
	}

	want := renderBlocks(t, cfg, 96)
	got := renderBlocks(t, decoded, 96)
	if !bytes.Equal(bandFloat32Bits(want), bandFloat32Bits(got)) {
		for i := range want {
			if math.Float32bits(want[i]) != math.Float32bits(got[i]) {
				t.Fatalf("band substrate render diverged at sample %d (frame %d): %v and %v", i, i/2, want[i], got[i])
			}
		}
		t.Fatal("band substrate renders differ")
	}
	var energy float64
	for _, s := range got {
		energy += float64(s) * float64(s)
	}
	if energy < 0.001 {
		t.Fatalf("band substrate render is silent (energy %v)", energy)
	}
}

func TestBandSubstrateAttackPackNeedsFlowIntoExternalImage(t *testing.T) {
	cfg := bandSubstrateConfig(t)

	image, needs, err := kernelimage.EncodeBand(cfg, kernelimage.Options{ExternalPCM: true})
	if err != nil {
		t.Fatal(err)
	}
	// The only external asset is the brass attack pack's stereo region.
	if len(needs) != 1 {
		t.Fatalf("external band image needs %d assets, want the 1 attack-pack asset", len(needs))
	}
	need := needs[0]
	wantFrames := len(cfg.Track[0].Brass.AttackPack.Zones[0].Region.Left)
	if need.Rate != 48000 || need.Frames != wantFrames || !need.Stereo {
		t.Fatalf("attack need rate %d frames %d stereo %v, want 48000/%d/true", need.Rate, need.Frames, need.Stereo, wantFrames)
	}
	if !reflect.DeepEqual(need.Left, cfg.Track[0].Brass.AttackPack.Zones[0].Region.Left) {
		t.Fatal("attack need PCM is not the brass attack pack audio")
	}

	byID := map[uint64]kernelimage.Need{need.ID: need}
	kernelimage.ExternalPCM = func(id uint64, rate, frames int, stereo bool) ([]float32, []float32, bool) {
		n, ok := byID[id]
		if !ok || n.Rate != rate || n.Frames != frames || n.Stereo != stereo {
			return nil, nil, false
		}
		return n.Left, n.Right, true
	}
	t.Cleanup(func() { kernelimage.ExternalPCM = nil })

	decoded, err := kernelimage.Decode(image, cfg.SampleRate, cfg.MaxBlock)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Track[0].Brass == nil || decoded.Track[0].Brass.AttackPack == nil {
		t.Fatal("external decode lost the brass attack pack")
	}
	want := renderBlocks(t, cfg, 96)
	got := renderBlocks(t, decoded, 96)
	if !bytes.Equal(bandFloat32Bits(want), bandFloat32Bits(got)) {
		t.Fatal("external band substrate render differs from the source render")
	}
}

func TestPortableEncodeRefusesBandSubstrate(t *testing.T) {
	base := bandSubstrateConfig(t)
	base.MaxVoices = 16
	cases := []struct {
		name   string
		mutate func(cfg *engine.Config)
	}{
		{"brass section", func(cfg *engine.Config) {
			cfg.BandStage = nil
		}},
		{"band chimes", func(cfg *engine.Config) {
			cfg.BandStage = nil
			cfg.Track[0].Kind = engine.VoiceOff
			cfg.Track[0].Brass = nil
		}},
		{"battery lanes", func(cfg *engine.Config) {
			cfg.BandStage = nil
			cfg.Track[0].Kind = engine.VoiceOff
			cfg.Track[0].Brass = nil
			cfg.Track[1].Kind = engine.VoiceOff
			cfg.Track[1].Brass = nil
		}},
		{"band stage", func(cfg *engine.Config) {
			cfg.Track[0].Kind = engine.VoiceOff
			cfg.Track[0].Brass = nil
			cfg.Track[1].Kind = engine.VoiceOff
			cfg.Track[1].Brass = nil
			cfg.Track[2].Kind = engine.VoiceOff
			cfg.Track[2].Kit = nil
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.mutate(&cfg)
			_, err := kernelimage.Encode(cfg)
			if err == nil {
				t.Fatalf("portable Encode accepted a %s", tc.name)
			}
			if !strings.Contains(err.Error(), "band") {
				t.Fatalf("portable refusal %q does not name the band kernel", err)
			}
		})
	}
}

func TestLegacyNonBandImageKeepsItsBytes(t *testing.T) {
	cfg := firstAcidConfig(t)
	for track := 0; track < cfg.Tracks; track++ {
		if cfg.Track[track].Graph.Flags != 0 {
			t.Skip("legacy fixture carries a flagged graph")
		}
	}
	encoded, err := kernelimage.Encode(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if flags := binary.LittleEndian.Uint32(encoded[8:12]); flags&kernelimage.BandSubstrateFlag != 0 {
		t.Fatalf("legacy image header flags %#x gained BandSubstrateFlag", flags)
	}
	decoded, err := kernelimage.Decode(encoded, cfg.SampleRate, cfg.MaxBlock)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.BandStage != nil {
		t.Fatalf("legacy image decoded a BandStage %+v", decoded.BandStage)
	}
	again, err := kernelimage.Encode(decoded)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(encoded, again) {
		t.Fatal("legacy image does not re-encode to its own bytes")
	}
	// A legacy graph (Flags == 0) never sets the output byte's flag bit, so
	// its record is the unchanged legacy record: decoding a re-encoded
	// zero-flags program through EncodeBand also adds no band flag when the
	// config uses no substrate feature.
	bandImage, _, err := kernelimage.EncodeBand(decoded, kernelimage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if flags := binary.LittleEndian.Uint32(bandImage[8:12]); flags&kernelimage.BandSubstrateFlag != 0 {
		t.Fatalf("substrate-free band image header flags %#x gained BandSubstrateFlag", flags)
	}
}
