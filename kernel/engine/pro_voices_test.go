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
		MaxVoices:  16,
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
