package render

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
)

// clipperChain is a master block that inserts the named effects in order, with
// their declarations. The clipper declarations sit well under the level the
// score reaches, so a clipper that sees the export gain changes the bytes.
func clipperChain(names ...string) string {
	declarations := map[string]string{
		"tone":     "fx tone eq { type = highpass frequency = 25Hz }",
		"glue":     "fx glue comp { threshold = -18dB }",
		"clip":     "fx clip clipper { ceiling = -9dB }",
		"softclip": "fx softclip clipper { ceiling = -9dB shape = soft knee = 4dB oversample = off mix = 0.8 }",
		"ceiling":  "fx ceiling limiter { ceiling = -1dBTP }",
		"stereo":   "fx stereo width { amount = 1.1 }",
	}
	var lines []string
	for _, name := range names {
		lines = append(lines, declarations[name])
	}
	return strings.Join(lines, "\n") + "\nmaster { insert = " + strings.Join(names, " -> ") + " }"
}

// A score with a clipper in its master chain renders, with the master cache,
// the same bytes and the same report as without it, for every export gain,
// whether the clipper is the gain point, sits behind it or is not next to the
// limiter at all.
func TestMasterCacheWithClipperMatchesFullRender(t *testing.T) {
	for _, test := range []struct {
		name    string
		score   *notation.Score
		base    Options
		atPoint bool
	}{
		{"eq, clipper, limiter", cacheScoreWithMaster(t, clipperChain("tone", "clip", "ceiling")), Options{SampleRate: 48000, Bars: 1, TailSec: .1}, true},
		{"glue, soft clipper, limiter", cacheScoreWithMaster(t, clipperChain("glue", "softclip", "ceiling")), Options{SampleRate: 44100, Bars: 1, TailSec: .1}, true},
		{"clipper, eq, limiter", cacheScoreWithMaster(t, clipperChain("clip", "tone", "ceiling")), Options{SampleRate: 48000, Bars: 1, TailSec: .1}, true},
		{"eq, limiter, clipper", cacheScoreWithMaster(t, clipperChain("tone", "ceiling", "clip")), Options{SampleRate: 48000, Bars: 1, TailSec: .1}, true},
		{"eq, clipper and no limiter", cacheScoreWithMaster(t, clipperChain("tone", "clip")), Options{SampleRate: 48000, Bars: 1, TailSec: .1}, true},
		// The clipper is the first stage, so the gain joins the master level
		// and the cache stores the master input.
		{"clipper, limiter", cacheScoreWithMaster(t, clipperChain("clip", "ceiling")), Options{SampleRate: 48000, Bars: 1, TailSec: .1}, false},
		{"excerpt", cacheScoreWithMaster(t, clipperChain("tone", "clip", "ceiling")), Options{SampleRate: 48000, From: 1, Bars: 1, TailSec: .3}, true},
		{"small blocks", cacheScoreWithMaster(t, clipperChain("tone", "clip", "ceiling")), Options{SampleRate: 48000, Bars: 1, Block: 48, TailSec: .05}, true},
		{"odd blocks", cacheScoreWithMaster(t, clipperChain("tone", "clip", "ceiling")), Options{SampleRate: 48000, Bars: 1, Block: 1000, TailSec: .1}, true},
		{"scheduled, eq, clipper, limiter", scheduledCacheScore(t, clipperChain("tone", "clip", "ceiling")), Options{SampleRate: 48000, Bars: 1, TailSec: .1}, true},
		{"scheduled, clipper, limiter", scheduledCacheScore(t, clipperChain("clip", "ceiling")), Options{SampleRate: 48000, Bars: 1, TailSec: .1}, false},
		{"scheduled, excerpt", scheduledCacheScore(t, clipperChain("glue", "softclip", "ceiling")), Options{SampleRate: 48000, From: 1, Bars: 1, TailSec: .3}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			cache := newProductionMasterCache(t)
			replays := 0
			for i, change := range []func(*Options){
				func(o *Options) {},
				func(o *Options) { o.MasterGainDB = 4.5 },
				func(o *Options) { o.MasterGainDB = -7; o.MasterBiasL, o.MasterBiasR = .002, -.001 },
				func(o *Options) { o.MasterGainDB = 9; o.Bits = 16 },
			} {
				opts := test.base
				change(&opts)
				want, wantReport := renderCacheBytes(t, test.score, opts)
				opts.MasterCache = cache
				got, gotReport := renderCacheBytes(t, test.score, opts)
				if !bytes.Equal(got, want) {
					t.Fatalf("render %d: cached output differs from a full render", i)
				}
				if !reflect.DeepEqual(gotReport, wantReport) {
					t.Fatalf("render %d: cached report differs:\n got %+v\nwant %+v", i, gotReport, wantReport)
				}
				if i > 0 && cache.Replays() <= replays {
					t.Fatalf("render %d did not replay from the cache", i)
				}
				replays = cache.Replays()
				if cache.atPoint != test.atPoint {
					t.Fatalf("the cache stored the gain-point signal = %v, want %v", cache.atPoint, test.atPoint)
				}
			}
		})
	}
}

// The export gain reaches the clipper: a loud export of a clipped chain has a
// lower largest peak than an unclipped chain would reach, and a quieter
// export is not cut at all.
func TestMasterClipperSeesTheExportGain(t *testing.T) {
	clipped := cacheScoreWithMaster(t, clipperChain("tone", "clip", "ceiling"))
	plain := cacheScoreWithMaster(t, clipperChain("tone", "ceiling"))
	render := func(score *notation.Score, gain float64) []byte {
		var out bytes.Buffer
		off := false
		if _, err := WAV(score, Options{SampleRate: 48000, Bars: 1, TailSec: .1, Bits: 32, Dither: &off, MasterGainDB: gain}, &out); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	// At 12 dB of export gain the clipper at -9 dB holds the peak near -9 dB
	// (plus the oversampled ringing) ahead of a limiter at -1 dBTP; the plain
	// chain's limiter takes it to about -1 dBTP.
	loudClipped, loudPlain := peakOfFloatWAV(t, render(clipped, 12)), peakOfFloatWAV(t, render(plain, 12))
	t.Logf("export gain 12 dB: peak %.4f with the clipper, %.4f without", loudClipped, loudPlain)
	if !(loudClipped < loudPlain*.8) || loudClipped > .35481*1.05 {
		t.Fatalf("the clipper did not see the export gain: peak %.4f against %.4f without it (ceiling 0.3548)", loudClipped, loudPlain)
	}
	// At -12 dB of export gain nothing reaches the clipper, which passes the
	// signal bit for bit; the render aligns the clipper's delay, so the two
	// files are the same bytes.
	if !bytes.Equal(render(clipped, -12), render(plain, -12)) {
		t.Fatal("a signal under the ceiling changed: the files differ")
	}
}

// A chain with a master clipper still lines up its stems: the stems verify
// against the mix and the master stem has the length of the render.
func TestStemsWithMasterClipper(t *testing.T) {
	score := cacheScoreWithMaster(t, clipperChain("tone", "clip", "ceiling"))
	off := false
	opts := Options{SampleRate: 48000, Bars: 1, TailSec: .1, Dither: &off}
	dir := filepath.Join(t.TempDir(), "stems")
	stemReport, err := Stems(score, opts, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyStems(score, dir, VerifyStemsOptions{ResidualMaxDB: -80}); err != nil {
		t.Fatal(err)
	}
	var pcm bytes.Buffer
	wavReport, err := WAV(score, opts, &pcm)
	if err != nil {
		t.Fatal(err)
	}
	master, err := os.ReadFile(filepath.Join(dir, "master.wav"))
	if err != nil {
		t.Fatal(err)
	}
	if stemReport.Frames != wavReport.Frames || len(master) < int(stemReport.Frames)*8 {
		t.Fatalf("lengths differ: stems %d frames, render %d frames, master stem %d bytes", stemReport.Frames, wavReport.Frames, len(master))
	}
}

// peakOfFloatWAV returns the largest absolute sample of a 32-bit float WAV.
func peakOfFloatWAV(t *testing.T, wav []byte) float64 {
	t.Helper()
	if len(wav) < 12 || string(wav[:4]) != "RIFF" {
		t.Fatal("not a WAV")
	}
	for at := 12; at+8 <= len(wav); {
		size := int(binary.LittleEndian.Uint32(wav[at+4:]))
		if string(wav[at:at+4]) == "fmt " && binary.LittleEndian.Uint16(wav[at+8:]) != 3 {
			t.Fatalf("WAV format %d is not 32-bit float", binary.LittleEndian.Uint16(wav[at+8:]))
		}
		if string(wav[at:at+4]) == "data" {
			peak := 0.0
			for i := at + 8; i+4 <= at+8+size && i+4 <= len(wav); i += 4 {
				peak = math.Max(peak, math.Abs(float64(math.Float32frombits(binary.LittleEndian.Uint32(wav[i:])))))
			}
			return peak
		}
		at += 8 + size + size&1
	}
	t.Fatal("WAV has no data chunk")
	return 0
}
