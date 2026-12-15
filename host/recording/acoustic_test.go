package recording

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/render"
)

func TestAcousticMappingKeepsLoopTuningAndPerKeyDynamics(t *testing.T) {
	const rate = 48000
	body := EncodeWAV(makeTone(rate/5), rate)
	soft := acousticSource{Path: "soft.wav", SHA256: Digest(body), Bytes: int64(len(body)),
		Root: 60, Start: 120, LoopStart: 780, LoopEnd: 7200, Crossfade: 220, TuneCents: 8.4}
	loud := soft
	loud.Path, loud.Layer = "loud.wav", 1
	loud.Gain = 1.375
	high := soft
	high.Path, high.Root = "high.wav", 67
	sound := AcousticSound{ID: "fixture", Name: "Fixture", low: 60, high: 69, alternates: 1, releaseMS: 220}
	pack, err := buildAcoustic(sound, []acousticSource{soft, loud, high}, func(acousticSource) ([]byte, error) {
		return body, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	wantVelocities := [][2]int{{1, 63}, {64, 127}, {1, 127}}
	for i, z := range pack.Manifest.Zones {
		if z.Gain != []float64{1, loud.Gain, 1}[i] || !z.Loop || z.LoopStart != soft.LoopStart || z.LoopEnd != soft.LoopEnd || z.Crossfade != soft.Crossfade ||
			z.Start != soft.Start || z.End != soft.LoopEnd || z.TuneCents != soft.TuneCents || [2]int{z.VelocityLow, z.VelocityHigh} != wantVelocities[i] {
			t.Fatalf("zone %d %+v", i, z)
		}
	}
	asset := pack.Manifest.Assets[0]
	r, err := gzip.NewReader(bytes.NewReader(pack.Files[asset.Path]))
	if err != nil {
		t.Fatal(err)
	}
	cropped, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil || asset.SourceSHA256 != soft.SHA256 || asset.WAVSHA256 != Digest(cropped) ||
		!bytes.Equal(cropped[44:], body[44:44+4*soft.LoopEnd]) {
		t.Fatal("cropping the loop changed the retained PCM or lost its source pin")
	}
	dir := filepath.Join(t.TempDir(), "instrument")
	if err := pack.Write(dir); err != nil {
		t.Fatal(err)
	}
	bank, err := instrumentpack.Load(dir, "manifest.json", pack.Pin)
	if err != nil {
		t.Fatal(err)
	}
	voice, err := bank.New(rate)
	if err != nil {
		t.Fatal(err)
	}
	note, err := voice.NoteOn(60, 64)
	if err != nil {
		t.Fatal(err)
	}
	left, right := make([]float32, rate), make([]float32, rate)
	voice.Render(left, right)
	hasSound := func(samples []float32) bool {
		return slices.ContainsFunc(samples, func(sample float32) bool { return sample != 0 })
	}
	if !hasSound(left[rate/2:]) {
		t.Fatal("the sustained note ended with its source recording")
	}
	voice.NoteOff(note)
	clear(left)
	clear(right)
	voice.Render(left, right)
	if !hasSound(left[:rate/5]) || hasSound(left[rate/3:]) {
		t.Fatal("the loop did not release on key-up")
	}
}

func makeTone(frames int) []float32 {
	pcm := make([]float32, frames)
	for i := range pcm {
		pcm[i] = float32(i%120-60) / 500
	}
	return pcm
}

func TestAcousticSectionSharesRecordingsAndPlaysOnePattern(t *testing.T) {
	wav := EncodeWAV(makeTone(12000), 48000)
	var sources []acousticSource
	for layer := range 3 {
		for alt := range 2 {
			sources = append(sources, acousticSource{
				Path: fmt.Sprintf("take%d%d.wav", layer, alt), SHA256: Digest(wav), Bytes: int64(len(wav)),
				Root: 60, Layer: layer, Alt: alt, Start: layer*120 + alt, Gain: .7 + .1*float64(layer),
			})
		}
	}
	for _, players := range []int{2, 3} {
		sound := AcousticSound{ID: "section_fixture", Name: "Section", low: 58, high: 62, alternates: 2, players: players}
		p, err := buildAcoustic(sound, sources, func(acousticSource) ([]byte, error) { return wav, nil })
		if err != nil {
			t.Fatal(err)
		}
		for player := 2; player <= players; player++ {
			m, err := instrumentpack.DecodeManifest(p.Files[fmt.Sprintf("player%d.json", player)])
			if err != nil || !slices.Equal(m.Assets, p.Manifest.Assets) || m.Config.Humanize.DelayMS == 0 {
				t.Fatalf("player %d lost the source assets or entrance timing: %v", player, err)
			}
			lead, other := p.Manifest.Zones[4], m.Zones[4]
			if lead.Position != 0 || lead.Start != 240 || other.VelocityLow != lead.VelocityLow ||
				player == 2 && other.Position != 1 ||
				player == 3 && (other.Start != 120 || other.Asset != p.Manifest.Zones[2].Asset) {
				t.Fatalf("wrong chair mapping for player %d: %+v", player, other)
			}
		}
		parent := t.TempDir()
		if err := os.WriteFile(filepath.Join(parent, "cicada.mod"), []byte("project march\ncicada 2\nentry \"march.cicada\"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(parent, "pack")
		if err := p.Write(dir); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"instrument.cicada", "section.cicada"} {
			sources, err := project.ReadSources(filepath.Join(dir, name), nil)
			if err != nil || sources.Root != dir {
				t.Fatalf("cannot open %s independently of the containing song: %v", name, err)
			}
		}
		score, ds := notation.Parse(p.Files["section.cicada"])
		if len(ds) > 0 || len(score.Samplers) != players || len(score.Patterns) != 1 {
			t.Fatalf("invalid section starter: %v", ds)
		}
		report, err := render.WAV(score, render.Options{AssetDir: dir, SampleRate: 48000, Bits: 32, Bars: 1}, io.Discard)
		if err != nil || report.OutputPeak <= 0 {
			t.Fatalf("section playback failed: %v", err)
		}
	}
}

func TestAcousticCacheChecksPins(t *testing.T) {
	source := acousticIndex["trumpet_short"][0]
	cache := fstest.MapFS{source.Path: &fstest.MapFile{Data: make([]byte, source.Bytes)}}
	if _, err := BuildAcousticFromFS(cache, "trumpet_short"); err == nil || !strings.Contains(err.Error(), "catalog pin") {
		t.Fatalf("expected bad recording pin, got %v", err)
	}
}

func TestAcousticCatalogRootsAndTakes(t *testing.T) {
	for _, sound := range AcousticSounds() {
		t.Run(sound.ID, func(t *testing.T) {
			if sound.section != "" {
				var total int64
				for _, part := range []string{"section", "pizzicato", "spiccato", "tremolo"} {
					sources := acousticIndex[sound.section+"_"+part]
					if len(sources) == 0 {
						t.Fatalf("missing recordings for %s", part)
					}
					for _, take := range sources {
						total += take.Bytes
					}
				}
				if total != sound.DownloadBytes {
					t.Fatalf("combined download = %d, want %d", sound.DownloadBytes, total)
				}
				return
			}
			sources := acousticIndex[sound.ID]
			if len(sources) == 0 || sound.DownloadBytes <= 0 {
				t.Fatal("missing catalog recordings")
			}
			expectRoot, expectLayer, expectTake := -1, 0, 0
			for _, take := range sources {
				if take.Root > expectRoot && expectTake == 0 {
					expectRoot, expectLayer = take.Root, 0
				}
				if take.Root != expectRoot || take.Layer != expectLayer || take.Alt != expectTake || take.Root < sound.low || take.Root > sound.high {
					t.Fatal("broken mapping for " + fmt.Sprint(take))
				}
				if take.Gain < 0 || take.Gain > 16 {
					t.Fatalf("invalid gain for %s", take.Path)
				}
				if take.Start < 0 || take.LoopEnd != 0 && (sound.oneShot || take.LoopStart <= take.Start || take.Crossfade <= 0 || take.Crossfade*2 > take.LoopEnd-take.LoopStart) {
					t.Fatalf("invalid loop metadata for %s", take.Path)
				}
				expectTake++
				if expectTake == sound.alternates {
					expectTake = 0
					expectLayer++
				}
			}
			if expectTake != 0 {
				t.Fatal("incomplete alternate takes")
			}
		})
	}
}
