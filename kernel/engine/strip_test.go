//go:build !tinygo

package engine

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"math"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/fx"
)

// stripClip is a fixed stereo clip with different channels, built from
// integers only so every platform sees the same samples.
func stripClip(n int, left, right bool) (l, r []float32) {
	l, r = make([]float32, n), make([]float32, n)
	for i := range l {
		if left {
			l[i] = float32(i%127)/127 - 0.5
		}
		if right {
			r[i] = float32(i%89)/89 - 0.5
		}
	}
	return l, r
}

// stripRender plays one clip on each track and returns the master.
func stripRender(t *testing.T, left, right []float32, tracks ...TrackConfig) (outL, outR []float32) {
	t.Helper()
	cfg := Config{SampleRate: 48000, MaxBlock: 128, Tracks: len(tracks), MaxVoices: 16, BPMMilli: 120000}
	for i, track := range tracks {
		track.Kind = VoiceAudio
		cfg.Track[i] = track
		cfg.Schedule = append(cfg.Schedule, ScheduleEvent{Tick: 0, EndTick: 1920, Kind: ScheduleClip, Track: uint8(i), Index: 0, ID: uint32(i + 1)})
	}
	for i := range tracks {
		cfg.Schedule = append(cfg.Schedule, ScheduleEvent{Tick: 1920, EndTick: 1920, Kind: ScheduleClipEnd, Track: uint8(i), ID: uint32(i + 1)})
	}
	cfg.Assets = []AudioAsset{{Left: left, Right: right, SampleRate: 48000}}
	cfg.Clips = []ClipConfig{{EndFrame: int64(len(left))}}
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	const frames = 8192
	outL, outR = make([]float32, frames), make([]float32, frames)
	for off := 0; off < frames; off += 128 {
		e.Render(outL[off:off+128], outR[off:off+128])
	}
	if e.faulted {
		t.Fatal("engine faulted")
	}
	return outL, outR
}

func stripOutside(a, b []float32) (worst float64) {
	for i := range a {
		worst = math.Max(worst, math.Abs(float64(a[i])-float64(b[i])))
	}
	return worst
}

func stripPeak(a []float32) (peak float32) {
	for _, v := range a {
		peak = max(peak, float32(math.Abs(float64(v))))
	}
	return peak
}

func TestStripInvertedTrackCancelsItsTwin(t *testing.T) {
	l, r := stripClip(48000, true, true)
	outL, outR := stripRender(t, l, r,
		TrackConfig{GainDB: -6, GainSet: true},
		TrackConfig{GainDB: -6, GainSet: true, trackStripConfig: trackStripConfig{Invert: true}})
	if stripPeak(outL) != 0 || stripPeak(outR) != 0 {
		t.Fatalf("master peaks %v %v, want digital silence", stripPeak(outL), stripPeak(outR))
	}
	// The twin alone is not silent, so the test can fail.
	soloL, _ := stripRender(t, l, r, TrackConfig{GainDB: -6, GainSet: true})
	if stripPeak(soloL) == 0 {
		t.Fatal("the reference render is silent")
	}
}

func TestStripTrimWithoutInsertsIsTheFader(t *testing.T) {
	l, r := stripClip(48000, true, true)
	trimmedL, trimmedR := stripRender(t, l, r, TrackConfig{GainDB: -6, GainSet: true, trackStripConfig: trackStripConfig{TrimDB: -6}})
	fadedL, fadedR := stripRender(t, l, r, TrackConfig{GainDB: -12, GainSet: true})
	if d := math.Max(stripOutside(trimmedL, fadedL), stripOutside(trimmedR, fadedR)); d > 1e-6 {
		t.Fatalf("trim -6 dB differs from a fader 6 dB lower by %g", d)
	}
}

func TestStripTrimChangesWhatACompressorDoes(t *testing.T) {
	l, r := stripClip(48000, true, true)
	comp := fx.DefaultCompParams()
	comp.Threshold, comp.Ratio, comp.MakeupAuto, comp.AttackMs = -20, 8, false, 0.5
	chain := []TrackEffectConfig{{Kind: TrackEffectComp, Comp: &comp}}
	plainL, _ := stripRender(t, l, r, TrackConfig{GainDB: 0, GainSet: true, InsertChain: chain})
	trimL, _ := stripRender(t, l, r, TrackConfig{GainDB: 0, GainSet: true, InsertChain: chain, trackStripConfig: trackStripConfig{TrimDB: -6}})
	ratio := float64(stripPeak(trimL)) / float64(stripPeak(plainL))
	// A linear trim would give 0.5012; the compressor reduces less gain on the
	// quieter signal, so the output falls by less than the trim does.
	if math.Abs(ratio-0.5012) < 0.01 {
		t.Fatalf("peak ratio %.4f: the compressor did not see the trimmed level", ratio)
	}
}

func TestStripMonoFoldsBothChannels(t *testing.T) {
	l, r := stripClip(48000, true, true)
	outL, outR := stripRender(t, l, r, TrackConfig{GainDB: -6, GainSet: true, trackStripConfig: trackStripConfig{Stereo: StereoMono}})
	if stripOutside(outL, outR) != 0 {
		t.Fatal("mono left and right differ at pan 0")
	}
	if stripPeak(outL) == 0 {
		t.Fatal("mono output is silent")
	}
	// Opposite polarity in the two channels folds to silence.
	opposite := make([]float32, len(l))
	for i := range l {
		opposite[i] = -l[i]
	}
	silentL, silentR := stripRender(t, l, opposite, TrackConfig{GainDB: -6, GainSet: true, trackStripConfig: trackStripConfig{Stereo: StereoMono}})
	if stripPeak(silentL) != 0 || stripPeak(silentR) != 0 {
		t.Fatal("opposite-polarity channels did not cancel in mono")
	}
}

func TestStripDualDefaultsMatchBalance(t *testing.T) {
	l, r := stripClip(48000, true, true)
	balL, balR := stripRender(t, l, r, TrackConfig{GainDB: -6, GainSet: true})
	dualL, dualR := stripRender(t, l, r, TrackConfig{GainDB: -6, GainSet: true, trackStripConfig: trackStripConfig{Stereo: StereoDual, PanLeft: -1, PanRight: 1}})
	for i := range balL {
		if balL[i] != dualL[i] || balR[i] != dualR[i] {
			t.Fatalf("dual with default pans differs from balance at frame %d", i)
		}
	}
}

func TestStripDualAtCentreSpreadsEvenly(t *testing.T) {
	l, _ := stripClip(48000, true, false) // the left channel only
	outL, outR := stripRender(t, l, make([]float32, len(l)), TrackConfig{GainDB: -6, GainSet: true, trackStripConfig: trackStripConfig{Stereo: StereoDual}})
	if stripPeak(outL) == 0 || stripOutside(outL, outR) != 0 {
		t.Fatalf("left channel at pan 0 is not equal on both sides (peaks %v %v)", stripPeak(outL), stripPeak(outR))
	}
}

func TestStripDualPlacesChannelsApart(t *testing.T) {
	l, r := stripClip(48000, true, true)
	// Swap the sides: the left channel goes right and the right goes left.
	swapL, swapR := stripRender(t, l, r, TrackConfig{GainDB: -6, GainSet: true, trackStripConfig: trackStripConfig{Stereo: StereoDual, PanLeft: 1, PanRight: -1}})
	balL, balR := stripRender(t, r, l, TrackConfig{GainDB: -6, GainSet: true, trackStripConfig: trackStripConfig{Stereo: StereoDual, PanLeft: -1, PanRight: 1}})
	if stripOutside(swapL, balL) != 0 || stripOutside(swapR, balR) != 0 {
		t.Fatal("pan_left = 1, pan_right = -1 is not the channels swapped")
	}
}

func TestStripDefaultsSkipTheHooks(t *testing.T) {
	var c TrackConfig
	if c.HasStrip() || StripRefusal(&c) != "" {
		t.Fatal("a default track reports a channel strip")
	}
	e := &Engine{}
	v := &voiceSlot{}
	if err := e.initStrip(v, &c); err != nil {
		t.Fatal(err)
	}
	if v.inActive || v.mode != 0 {
		t.Fatal("a default track arms a strip hook")
	}
	c.TrimDB = -3
	if !c.HasStrip() || !strings.Contains(StripRefusal(&c), "trim, polarity or stereo mode") {
		t.Fatal("a trimmed track reports no channel strip")
	}
}

func TestStripRefusesOutOfRangeSettings(t *testing.T) {
	for name, strip := range map[string]trackStripConfig{
		"trim high":  {TrimDB: 24.5},
		"trim low":   {TrimDB: -25},
		"trim NaN":   {TrimDB: math.NaN()},
		"mode":       {Stereo: 3},
		"pan left":   {Stereo: StereoDual, PanLeft: 1.5},
		"pan right":  {Stereo: StereoDual, PanRight: math.NaN()},
		"trim -Inf":  {TrimDB: math.Inf(-1)},
		"pan right-": {Stereo: StereoDual, PanRight: -2},
	} {
		cfg := Config{SampleRate: 48000, MaxBlock: 128, Tracks: 1, MaxVoices: 4, BPMMilli: 120000}
		cfg.Track[0] = TrackConfig{Kind: VoiceOff, trackStripConfig: strip}
		if _, err := New(cfg); err == nil {
			t.Errorf("%s: New accepted the settings", name)
		}
	}
}

// Pinned output of a track that uses trim, polarity and dual mode together. A
// change here changes the sound of every score with a channel strip.
func TestStripDigest(t *testing.T) {
	l, r := stripClip(48000, true, true)
	outL, outR := stripRender(t, l, r,
		TrackConfig{GainDB: -6, GainSet: true, trackStripConfig: trackStripConfig{TrimDB: -3.5, Invert: true, Stereo: StereoDual, PanLeft: -0.4, PanRight: 0.9}},
		TrackConfig{GainDB: -9, GainSet: true, trackStripConfig: trackStripConfig{TrimDB: 4, Stereo: StereoMono}})
	h := sha256.New()
	var word [4]byte
	for i := range outL {
		for _, v := range []float32{outL[i], outR[i]} {
			binary.LittleEndian.PutUint32(word[:], math.Float32bits(v))
			h.Write(word[:])
		}
	}
	got := hex.EncodeToString(h.Sum(nil))
	const want = "14a4000c6d9e1288b784ee13bf1ccdbe4ea4fd32e2775b258ecec229226d461d"
	if got != want {
		t.Fatalf("digest = %s, want %s", got, want)
	}
}
