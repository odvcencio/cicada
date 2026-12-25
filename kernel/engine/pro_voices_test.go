//go:build !tinygo

package engine

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/dsp/granular"
	"m31labs.dev/cicada/kernel/dsp/wavetable"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/analog"
	"m31labs.dev/cicada/kernel/voice/solo"
)

func TestProVoicesEngineRenderAndAutomation(t *testing.T) {
	wt := wavetable.DefaultParams()
	wt.Table = wavetable.TableReese
	wt.Unison = 3
	gran := granular.DefaultParams()
	gran.Source = granular.SourceShimmer

	pack := func(note, vel uint8) uint32 {
		v, err := seq.PackStep(seq.Step{Note: note, Gate: true, Ratchet: 1, Probability: 100, Velocity: vel})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	var patWT, patGran seq.Pattern
	patWT.Len = 4
	patWT.StepTicks = 480
	patWT.GatePercent = 80
	patWT.Steps[0] = pack(48, 100)
	patWT.Chords[0] = seq.ChordStep{Notes: [4]uint8{48, 55, 60}, Count: 3}
	patWT.Steps[2] = pack(50, 100)
	patWT.Chords[2] = seq.ChordStep{Notes: [4]uint8{50, 57, 62}, Count: 3}

	patGran.Len = 4
	patGran.StepTicks = 480
	patGran.GatePercent = 80
	patGran.Steps[0] = pack(60, 95)
	patGran.Chords[0] = seq.ChordStep{Notes: [4]uint8{60, 64, 67}, Count: 3}

	cfg := Config{
		SampleRate: 48000,
		MaxBlock:   128,
		Tracks:     2,
		MaxVoices:  18,
		BPMMilli:   120000,
		Track: [MaxTracks]TrackConfig{
			{Kind: VoiceWavetable, GainDB: -6, GainSet: true, trackProVoices: trackProVoices{Wavetable: &wt}},
			{Kind: VoiceGranular, GainDB: -6, GainSet: true, trackProVoices: trackProVoices{Granular: &gran}},
		},
		Patterns: []PatternBank{
			{Slots: [16]seq.Pattern{patWT}},
			{Slots: [16]seq.Pattern{patGran}},
		},
		Scenes: []Scene{
			{Track: [MaxTracks]SceneBinding{{Mode: SceneSlot, Slot: 0}, {Mode: SceneSlot, Slot: 0}}},
		},
		Song: []SongEntry{{Scene: 0, Bars: 1}},
		Automation: []cmd.Command{
			{Op: cmd.OpSetParam, Track: 0, Index: uint16(kernel.ParamWavetableMorph), Arg0: math.Float32bits(0.85), Tick: 240},
			{Op: cmd.OpSetParam, Track: 1, Index: uint16(kernel.ParamGranularPosition), Arg0: math.Float32bits(0.75), Tick: 240},
		},
	}

	e, err := New(cfg)
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	if !e.TrackPolyphonic(0) || !e.TrackPolyphonic(1) {
		t.Fatal("expected wavetable and granular tracks to report polyphonic")
	}
	if !e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff}) {
		t.Fatal("failed to start playback")
	}

	var left, right [128]float32
	energy := 0.0
	for b := 0; b < 32; b++ {
		e.Render(left[:], right[:])
		for i := range left {
			l, r := float64(left[i]), float64(right[i])
			if math.IsNaN(l) || math.IsInf(l, 0) || math.IsNaN(r) || math.IsInf(r, 0) {
				t.Fatalf("non-finite sample at block %d frame %d", b, i)
			}
			energy += l*l + r*r
		}
	}
	if e.faulted {
		t.Fatal("engine faulted during wavetable/granular render")
	}
	if energy < 0.01 {
		t.Fatalf("expected non-zero render energy, got %v", energy)
	}
}

func TestStudioVoicesLiveAutomationZeroAllocAndSpectralShift(t *testing.T) {
	an := analog.DefaultParams()
	an.Model = analog.ModelProphet
	an.Tone = 0.12
	an.Res = 0.25
	an.Chorus = 0.10

	so := solo.DefaultParams()
	so.Model = solo.ModelViolin
	so.Tone = 0.15
	so.Vibrato = 0.25

	gr := granular.DefaultParams()
	gr.Source = granular.SourceCloud
	gs := granular.DefaultStudioParams()
	gs.Shimmer = 0.0
	gs.Warmth = 0.10
	gs.Width = 0.0

	pack := func(note, vel uint8) uint32 {
		v, err := seq.PackStep(seq.Step{Note: note, Gate: true, Ratchet: 1, Probability: 100, Velocity: vel})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	var patChord, patLead seq.Pattern
	patChord.Len = 4
	patChord.StepTicks = 960
	patChord.GatePercent = 90
	patChord.Steps[0] = pack(57, 100)
	patChord.Chords[0] = seq.ChordStep{Notes: [4]uint8{57, 60, 64}, Count: 3}
	patChord.Steps[2] = pack(57, 100)
	patChord.Chords[2] = seq.ChordStep{Notes: [4]uint8{57, 60, 64}, Count: 3}

	patLead.Len = 4
	patLead.StepTicks = 960
	patLead.GatePercent = 90
	patLead.Steps[0] = pack(69, 100)
	patLead.Steps[2] = pack(69, 100)

	makeCfg := func() Config {
		return Config{
			SampleRate: 48000,
			MaxBlock:   128,
			Tracks:     3,
			MaxVoices:  20,
			BPMMilli:   120000,
			Seed:       42,
			Track: [MaxTracks]TrackConfig{
				{Kind: VoiceAnalog, GainDB: -6, GainSet: true, trackProVoices: trackProVoices{Analog: &an}},
				{Kind: VoiceSolo, GainDB: -6, GainSet: true, trackProVoices: trackProVoices{SoloVoice: &so}},
				{Kind: VoiceGranular, GainDB: -6, GainSet: true, trackProVoices: trackProVoices{Granular: &gr, GranularStudio: &gs}},
			},
			Patterns: []PatternBank{
				{Slots: [16]seq.Pattern{patChord}},
				{Slots: [16]seq.Pattern{patLead}},
				{Slots: [16]seq.Pattern{patChord}},
			},
			Scenes: []Scene{
				{
					Track: [MaxTracks]SceneBinding{
						{Mode: SceneSlot, Slot: 0},
						{Mode: SceneSlot, Slot: 0},
						{Mode: SceneSlot, Slot: 0},
					},
				},
				{
					Track: [MaxTracks]SceneBinding{
						{Mode: SceneSlot, Slot: 0},
						{Mode: SceneSlot, Slot: 0},
						{Mode: SceneSlot, Slot: 0},
					},
					Settings: []SceneSetting{
						{Track: 0, ID: kernel.ParamAnalogTone, Value: 0.92},
						{Track: 0, ID: kernel.ParamAnalogChorus, Value: 0.85},
						{Track: 1, ID: kernel.ParamSoloTone, Value: 0.92},
						{Track: 2, ID: kernel.ParamGranularShimmer, Value: 0.85},
						{Track: 2, ID: kernel.ParamGranularWidth, Value: 0.90},
					},
				},
			},
			Song: []SongEntry{{Scene: 0, Bars: 1}, {Scene: 1, Bars: 1}},
			Automation: []cmd.Command{
				{Op: cmd.OpSetParam, Track: 0, Index: uint16(kernel.ParamAnalogRes), Arg0: math.Float32bits(0.70), Tick: 3840},
				{Op: cmd.OpSetParam, Track: 1, Index: uint16(kernel.ParamSoloVibrato), Arg0: math.Float32bits(0.85), Tick: 3840},
				{Op: cmd.OpSetParam, Track: 2, Index: uint16(kernel.ParamGranularWarmth), Arg0: math.Float32bits(0.70), Tick: 3840},
			},
		}
	}

	e1, err := New(makeCfg())
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	e2, err := New(makeCfg())
	if err != nil {
		t.Fatalf("engine.New(2): %v", err)
	}
	e1.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	e2.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})

	const barBlocks = 750 // 96000 frames / 128 = 750 blocks per bar at 120 BPM
	var l1, r1, l2, r2 [128]float32
	var sum1, diff1, side1, sum2, diff2, side2 float64
	for b := 0; b < barBlocks*2; b++ {
		e1.Render(l1[:], r1[:])
		e2.Render(l2[:], r2[:])
		for i := range l1 {
			if math.Float32bits(l1[i]) != math.Float32bits(l2[i]) || math.Float32bits(r1[i]) != math.Float32bits(r2[i]) {
				t.Fatalf("non-deterministic output at block %d frame %d", b, i)
			}
			lf, rf := float64(l1[i]), float64(r1[i])
			sq := 0.5 * (lf*lf + rf*rf)
			sd := 0.5 * (lf - rf)
			var df float64
			if i > 0 {
				dl := lf - float64(l1[i-1])
				dr := rf - float64(r1[i-1])
				df = 0.5 * (dl*dl + dr*dr)
			}
			if b < barBlocks {
				sum1 += sq
				diff1 += df
				side1 += sd * sd
			} else {
				sum2 += sq
				diff2 += df
				side2 += sd * sd
			}
		}
	}
	if e1.faulted {
		t.Fatal("engine faulted during studio live automation render")
	}
	hi1, hi2 := math.Sqrt(diff1/sum1), math.Sqrt(diff2/sum2)
	st1, st2 := math.Sqrt(side1/sum1), math.Sqrt(side2/sum2)
	if hi2 <= hi1*1.15 {
		t.Fatalf("expected brighter spectrum in bar 2 after tone/shimmer automation: hi1=%.4f hi2=%.4f", hi1, hi2)
	}
	if st2 <= st1*1.10 {
		t.Fatalf("expected wider stereo image in bar 2 after chorus/width automation: st1=%.4f st2=%.4f", st1, st2)
	}

	// Zero heap allocations during live parameter automation render.
	eAlloc, err := New(makeCfg())
	if err != nil {
		t.Fatalf("engine.New(alloc): %v", err)
	}
	eAlloc.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	eAlloc.Render(l1[:], r1[:])
	allocs := testing.AllocsPerRun(64, func() {
		eAlloc.Push(cmd.Command{Op: cmd.OpSetParam, Track: 0, Index: uint16(kernel.ParamAnalogTone), Arg0: math.Float32bits(0.65)})
		eAlloc.Push(cmd.Command{Op: cmd.OpSetParam, Track: 1, Index: uint16(kernel.ParamSoloExpression), Arg0: math.Float32bits(0.75)})
		eAlloc.Push(cmd.Command{Op: cmd.OpSetParam, Track: 2, Index: uint16(kernel.ParamGranularShimmer), Arg0: math.Float32bits(0.50)})
		eAlloc.Render(l1[:], r1[:])
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs/op during studio voice live automation, got %v", allocs)
	}
}
