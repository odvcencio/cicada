package liveplay

import (
	"encoding/binary"
	"io"
	"math"
	"testing"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
)

// previewBarBlocks is the number of render blocks in one bar of
// previewRenderScore (20 BPM at 48 kHz: 576000 frames).
const previewBarBlocks = 576_000 / blockFrames

func lastBlockPeak(t *testing.T, p *Player, blocks int) float64 {
	t.Helper()
	pcm := make([]byte, blockFrames*8)
	for i := 0; i < blocks; i++ {
		if _, err := io.ReadFull(p, pcm); err != nil {
			t.Fatal(err)
		}
	}
	peak := 0.0
	for frame := 0; frame < blockFrames; frame++ {
		peak = max(peak, math.Abs(float64(math.Float32frombits(binary.LittleEndian.Uint32(pcm[frame*8:])))))
	}
	return peak
}

// The song enters scene "later" (mix gain -9 dB) at the start of bar 2. A
// patch can land in the block before that boundary, in the boundary block, or
// after it. The render thread applies the patch first in the first two cases
// and the scene second, so the scene value must win everywhere. In the third
// case the patch is last and must win.
func TestAutomaticSceneTransitionOrdersCommittedValueWithEngine(t *testing.T) {
	const scene, patched = -9, -3
	for name, test := range map[string]struct {
		blocksBeforePatch int
		want              float64
	}{
		"patch before the boundary block": {previewBarBlocks - 1, scene},
		"patch in the boundary block":     {previewBarBlocks, scene},
		"patch after the boundary block":  {previewBarBlocks + 1, patched},
	} {
		t.Run(name, func(t *testing.T) {
			p, err := New(previewRenderScore(t, -6), 48_000)
			if err != nil {
				t.Fatal(err)
			}
			registerTestPlayer(t, p)
			defer p.Close()
			if err := p.StartSongEntry(0, "preview"); err != nil {
				t.Fatal(err)
			}
			lastBlockPeak(t, p, test.blocksBeforePatch)
			target, _ := p.ResolvePreviewTrack("bass")
			arena := NewPatchArena(1)
			batch := arena.Begin(1)
			batch.SetResolvedParam(target, kernel.ParamMixGain, patched)
			if err := p.Patch(batch); err != nil {
				t.Fatal(err)
			}
			lastBlockPeak(t, p, 1)
			if test.blocksBeforePatch == previewBarBlocks-1 {
				lastBlockPeak(t, p, 1) // The boundary block itself.
			}
			wantPeak := .125 * math.Pow(10, test.want/20)
			if got := lastBlockPeak(t, p, 64); math.Abs(got-wantPeak) > .002 {
				t.Fatalf("engine peak %g, want %g (%g dB)", got, wantPeak, test.want)
			}
			if value, ok := p.CommittedValue(0, kernel.ParamMixGain); !ok || float64(value) != test.want {
				t.Fatalf("committed value %g/%v, engine plays %g", value, ok, test.want)
			}
			version, err := p.SetResolvedPreview(target, kernel.ParamMixGain, 0)
			if err != nil {
				t.Fatal(err)
			}
			lastBlockPeak(t, p, 64)
			p.CancelPreviewWait(version)
			wantPeak = .125 * math.Pow(10, test.want/20)
			if got := lastBlockPeak(t, p, 64); math.Abs(got-wantPeak) > .002 {
				t.Fatalf("after cancel peak %g, want %g (%g dB)", got, wantPeak, test.want)
			}
		})
	}
}

// settledScenePatch renders until the gain settles, then checks that the
// engine, CommittedValue and the value restored by a preview cancel agree.
func checkScenePatchOrdering(t *testing.T, p *Player, want float64) {
	t.Helper()
	wantPeak := .125 * math.Pow(10, want/20)
	if got := lastBlockPeak(t, p, 64); math.Abs(got-wantPeak) > .002 {
		t.Fatalf("engine peak %g, want %g (%g dB)", got, wantPeak, want)
	}
	if value, ok := p.CommittedValue(0, kernel.ParamMixGain); !ok || float64(value) != want {
		t.Fatalf("committed value %g/%v, engine plays %g", value, ok, want)
	}
	target, _ := p.ResolvePreviewTrack("bass")
	version, err := p.SetResolvedPreview(target, kernel.ParamMixGain, 0)
	if err != nil {
		t.Fatal(err)
	}
	lastBlockPeak(t, p, 64)
	p.CancelPreviewWait(version)
	if got := lastBlockPeak(t, p, 64); math.Abs(got-wantPeak) > .002 {
		t.Fatalf("after cancel peak %g, want %g (%g dB)", got, wantPeak, want)
	}
}

func patchGain(t *testing.T, p *Player, value float32) {
	t.Helper()
	target, _ := p.ResolvePreviewTrack("bass")
	batch := NewPatchArena(1).Begin(1)
	batch.SetResolvedParam(target, kernel.ParamMixGain, value)
	if err := p.Patch(batch); err != nil {
		t.Fatal(err)
	}
}

// Rows of the precedence table in noteSceneCommitted that run before the
// patch (the patch wins), complementing the automatic-transition test above.
func TestScenePrecedenceAgainstPatchDrainedInTheSameBlock(t *testing.T) {
	const patched = -3
	t.Run("song start applies scene then patch", func(t *testing.T) {
		p, err := New(previewRenderScoreScenes(t, -6, 16, true), 48_000)
		if err != nil {
			t.Fatal(err)
		}
		registerTestPlayer(t, p)
		defer p.Close()
		patchGain(t, p, patched)
		lastBlockPeak(t, p, 1)
		checkScenePatchOrdering(t, p, patched)
	})
	t.Run("seek applies scene then patch", func(t *testing.T) {
		p, err := New(previewRenderScore(t, -6), 48_000)
		if err != nil {
			t.Fatal(err)
		}
		registerTestPlayer(t, p)
		defer p.Close()
		lastBlockPeak(t, p, 4)
		patchGain(t, p, patched)
		if err := p.StartSongEntry(1, "later"); err != nil {
			t.Fatal(err)
		}
		lastBlockPeak(t, p, 1)
		checkScenePatchOrdering(t, p, patched)
	})
	t.Run("seek to bar one applies scene then patch", func(t *testing.T) {
		p, err := New(previewRenderScoreScenes(t, -6, 16, true), 48_000)
		if err != nil {
			t.Fatal(err)
		}
		registerTestPlayer(t, p)
		defer p.Close()
		lastBlockPeak(t, p, 4)
		patchGain(t, p, patched)
		if err := p.StartSongEntry(0, "preview"); err != nil {
			t.Fatal(err)
		}
		lastBlockPeak(t, p, 1)
		checkScenePatchOrdering(t, p, patched)
	})
	t.Run("queued launch applies scene then patch", func(t *testing.T) {
		p, err := New(previewRenderScore(t, -6), 48_000)
		if err != nil {
			t.Fatal(err)
		}
		registerTestPlayer(t, p)
		defer p.Close()
		lastBlockPeak(t, p, 4)
		patchGain(t, p, patched)
		if !p.current.Engine.Push(cmd.Command{Op: cmd.OpLaunchScene, Track: 0xff, Index: 1}) {
			t.Fatal("launch rejected")
		}
		lastBlockPeak(t, p, 1)
		checkScenePatchOrdering(t, p, patched)
	})
}
