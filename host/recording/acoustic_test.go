package recording

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"testing"

	"m31labs.dev/cicada/host/instrumentpack"
)

func TestAcousticMappingKeepsLoopTuningAndPerKeyDynamics(t *testing.T) {
	const rate = 48000
	body := EncodeWAV(makeTone(rate/5), rate)
	soft := acousticSource{Path: "soft.wav", SHA256: Digest(body), Bytes: int64(len(body)),
		Root: 60, Start: 120, LoopStart: 780, LoopEnd: 7200, Crossfade: 220, TuneCents: 8.4}
	loud := soft
	loud.Path, loud.Layer = "loud.wav", 1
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
		if !z.Loop || z.LoopStart != soft.LoopStart || z.LoopEnd != soft.LoopEnd || z.Crossfade != soft.Crossfade ||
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

func TestAcousticCatalogRootsAndTakes(t *testing.T) {
	for _, sound := range AcousticSounds() {
		t.Run(sound.ID, func(t *testing.T) {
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
				if take.Start < 0 || take.LoopEnd != 0 && (take.LoopStart <= take.Start || take.Crossfade <= 0 || take.Crossfade*2 > take.LoopEnd-take.LoopStart) {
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
