package kernelimage_test

import (
	"math"
	"testing"

	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/host/schedule"
	"m31labs.dev/cicada/internal/testband"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
)

func renderBlocks(t *testing.T, cfg engine.Config, blocks int) []float32 {
	t.Helper()
	e, err := engine.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff}) {
		t.Fatal("play refused")
	}
	var out []float32
	l, r := make([]float32, cfg.MaxBlock), make([]float32, cfg.MaxBlock)
	for i := 0; i < blocks; i++ {
		e.Render(l, r)
		out = append(out, l...)
		out = append(out, r...)
	}
	return out
}

func TestBandImageKeepsNoPCMAndRendersTheSameAsTheWholePack(t *testing.T) {
	p, dir := testband.Project(t)
	cfg, err := schedule.CompileResident(p, dir, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	// The portable image refuses what a band plays.
	if _, err := kernelimage.Encode(cfg); err == nil {
		t.Fatal("a portable image accepted sampler chords or kit lanes bound to packs")
	}
	image, needs, err := kernelimage.EncodeBand(cfg, kernelimage.Options{ExternalPCM: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(needs) == 0 || len(needs) >= 8 {
		t.Fatalf("the image needs %d assets; the two packs hold 8 and the score plays fewer", len(needs))
	}
	var pcmBytes int
	byID := map[uint64]kernelimage.Need{}
	for _, n := range needs {
		pcmBytes += 4 * n.Frames
		byID[n.ID] = n
	}
	if len(image) > 4096 || len(image) > pcmBytes/4 {
		t.Fatalf("the image holds %d bytes for %d bytes of PCM; it should hold no audio", len(image), pcmBytes)
	}
	kernelimage.ExternalPCM = func(id uint64, rate, frames int, stereo bool) ([]float32, []float32, bool) {
		n, ok := byID[id]
		if !ok || n.Rate != rate || n.Frames != frames || n.Stereo != stereo {
			return nil, nil, false
		}
		return n.Left, n.Right, true
	}
	t.Cleanup(func() { kernelimage.ExternalPCM = nil })
	var decoded engine.Config
	if err := kernelimage.DecodeInto(image, 48000, 128, &decoded); err != nil {
		t.Fatal(err)
	}
	want, got := renderBlocks(t, cfg, 300), renderBlocks(t, decoded, 300)
	var peak float32
	for i := range want {
		if math.Float32bits(want[i]) != math.Float32bits(got[i]) {
			t.Fatalf("the pruned band image differs from the whole packs at sample %d: %g and %g", i, want[i], got[i])
		}
		peak = max(peak, float32(math.Abs(float64(got[i]))))
	}
	if peak == 0 {
		t.Fatal("the band rendered silence")
	}
	if decoded.MaxVoices != cfg.MaxVoices {
		t.Fatalf("voices: decoded %d, compiled %d", decoded.MaxVoices, cfg.MaxVoices)
	}
}

func TestRecordedTechniquesSurvivePortableAndPrunedBandImages(t *testing.T) {
	p, dir := testband.Strings(t)
	cfg, err := schedule.CompileResident(p, dir, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	want := renderBlocks(t, cfg, 400)
	for _, band := range []bool{false, true} {
		var image []byte
		if band {
			image, _, err = kernelimage.EncodeBand(cfg, kernelimage.Options{})
		} else {
			image, err = kernelimage.Encode(cfg)
		}
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := kernelimage.Decode(image, 48000, 128)
		if err != nil {
			t.Fatal(err)
		}
		zones := decoded.Track[0].Prepared.(*engine.PackFactory).Zones
		for i, note := range decoded.Patterns[0].Slots[0].Performance.Notes {
			if note.Articulation != zones[i].Articulation || len(zones[i].Region.Left) != 2048 {
				t.Fatalf("lost map %d for %s", i, note.Articulation)
			}
		}
		if (len(zones[4].Region.Left) == 1) != band {
			t.Fatal("only a pruned image should stub the unused tremolo")
		}
		for i, v := range renderBlocks(t, decoded, 400) {
			if math.Float32bits(v) != math.Float32bits(want[i]) {
				t.Fatalf("band=%t frame %d changed %g to %g", band, i, want[i], v)
			}
		}
	}
}

func TestBandImageRefusesAnAssetTheHostDidNotFill(t *testing.T) {
	p, dir := testband.Project(t)
	cfg, err := schedule.CompileResident(p, dir, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	image, needs, err := kernelimage.EncodeBand(cfg, kernelimage.Options{ExternalPCM: true})
	if err != nil {
		t.Fatal(err)
	}
	skip := needs[len(needs)-1].ID
	byID := map[uint64]kernelimage.Need{}
	for _, n := range needs {
		byID[n.ID] = n
	}
	for name, provider := range map[string]kernelimage.PCMProvider{
		"none": nil,
		"missing one": func(id uint64, rate, frames int, stereo bool) ([]float32, []float32, bool) {
			if id == skip {
				return nil, nil, false
			}
			return byID[id].Left, nil, true
		},
		"wrong length": func(id uint64, rate, frames int, stereo bool) ([]float32, []float32, bool) {
			return byID[id].Left[:frames-1], nil, true
		},
	} {
		kernelimage.ExternalPCM = provider
		var decoded engine.Config
		if err := kernelimage.DecodeInto(image, 48000, 128, &decoded); err == nil {
			t.Errorf("%s: the image decoded without all of its audio", name)
		}
	}
	kernelimage.ExternalPCM = nil
}

func TestBandImageHoldsMoreThanThirtyTwoVoices(t *testing.T) {
	p, dir := testband.Project(t)
	for i := range p.Samplers {
		p.Samplers[i].Voices = 32
	}
	cfg, err := schedule.CompileResident(p, dir, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxVoices <= 32 {
		t.Fatalf("fixture reserves %d voices, want more than 32", cfg.MaxVoices)
	}
	if _, _, err := kernelimage.EncodeBand(cfg, kernelimage.Options{ExternalPCM: true}); err != nil {
		t.Fatalf("a band image refused %d voices: %v", cfg.MaxVoices, err)
	}
	cfg.MaxVoices = 129
	if _, _, err := kernelimage.EncodeBand(cfg, kernelimage.Options{ExternalPCM: true}); err == nil {
		t.Fatal("a band image accepted 129 voices")
	}
}
