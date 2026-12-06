//go:build !tinygo

package engine

import (
	"math"
	"testing"
)

// clipFixture builds a one-track audio engine whose clip 0 plays a constant
// 1.0 for frames frames at the output rate.
func clipFixture(t testing.TB, frames int, mutate func(*ClipConfig)) *Engine {
	t.Helper()
	pcm := make([]float32, frames)
	for i := range pcm {
		pcm[i] = 1
	}
	cfg := Config{SampleRate: 48000, MaxBlock: 128, Tracks: 1, MaxVoices: 8, BPMMilli: 120000}
	cfg.Track[0].Kind = VoiceAudio
	cfg.Assets = []AudioAsset{{Left: pcm, Right: pcm, SampleRate: 48000}}
	clip := ClipConfig{EndFrame: int64(frames)}
	if mutate != nil {
		mutate(&clip)
	}
	cfg.Clips = []ClipConfig{clip}
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	e.rawPlaying = true
	return e
}

func clipOutput(e *Engine, n int) []float32 {
	out := make([]float32, n)
	for i := range out {
		out[i], _ = e.nextClipStereo(0)
	}
	return out
}

func TestClipLinearFadesUnchangedByShapeFields(t *testing.T) {
	const frames = 1000
	plain := clipFixture(t, frames, nil)
	plain.startClip(0, 0, 1, 0)
	full := clipOutput(plain, frames)
	e := clipFixture(t, frames, func(c *ClipConfig) {
		c.FadeInFrames, c.FadeOutFrames = 100, 200
		SetClipFadeShapes(c, 0, 0)
	})
	e.startClip(0, 0, 1, 0)
	got := clipOutput(e, frames)
	for i := range got {
		gain := float64(1)
		gain = min(gain, float64(i)/100)
		gain = min(gain, (float64(frames)-float64(i))/200)
		gain = max(0, gain)
		want := float32(float64(full[i]) * gain)
		if got[i] != want {
			t.Fatalf("frame %d: got %v want %v", i, got[i], want)
		}
	}
}

func TestClipFadeShapeMidpoints(t *testing.T) {
	const frames = 1000
	for _, tc := range []struct {
		shape uint8
		want  float64
	}{{1, 0.7071067811865476}, {2, 0.5}, {0, 0.5}} {
		e := clipFixture(t, frames, func(c *ClipConfig) {
			c.FadeInFrames, c.FadeOutFrames = 400, 400
			SetClipFadeShapes(c, tc.shape, tc.shape)
		})
		plain := clipFixture(t, frames, nil)
		plain.startClip(0, 0, 1, 0)
		full := float64(clipOutput(plain, 1)[0])
		e.startClip(0, 0, 1, 0)
		out := clipOutput(e, frames)
		if got := float64(out[200]) / full; math.Abs(got-tc.want) > 1e-6 {
			t.Errorf("shape %d fade-in midpoint %v want %v", tc.shape, got, tc.want)
		}
		if got := float64(out[frames-200]) / full; math.Abs(got-tc.want) > 1e-6 {
			t.Errorf("shape %d fade-out midpoint %v want %v", tc.shape, got, tc.want)
		}
		if out[0] != 0 || out[400] != float32(full) {
			t.Errorf("shape %d ends: %v %v", tc.shape, out[0], out[400])
		}
	}
}

func TestClipFadeShapeAboveTwoIsRefused(t *testing.T) {
	pcm := make([]float32, 100)
	cfg := Config{SampleRate: 48000, MaxBlock: 128, Tracks: 1, MaxVoices: 8, BPMMilli: 120000}
	cfg.Track[0].Kind = VoiceAudio
	cfg.Assets = []AudioAsset{{Left: pcm, SampleRate: 48000}}
	clip := ClipConfig{EndFrame: 100, FadeInFrames: 10}
	SetClipFadeShapes(&clip, 3, 0)
	cfg.Clips = []ClipConfig{clip}
	if e, err := New(cfg); err == nil {
		_ = e.Close()
		t.Fatal("shape 3 accepted")
	}
	if !ClipHasFadeShape(&clip) {
		t.Fatal("ClipHasFadeShape false for shape 3")
	}
}
