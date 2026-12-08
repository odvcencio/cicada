package render

import (
	"bytes"
	"math"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
)

// masterFadeSource is eight bars at 120 BPM with a steady bass line and a
// master level that falls from 0 dB to -60 dB across all eight bars.
const masterFadeSource = `cicada 2
tempo 120
track bass fm_bass {}
pattern line { 1 . 1 5 1 . 1 5 }
scene main { bass = line }
master { level = 0dB }
LANE
song { main*8 }
`

const masterFadeLane = "automate master.level {\n  @1.1.1 0dB\n  @9.1.1 -60dB\n}\n"

func masterFadeScore(t *testing.T, lane string) *notation.Score {
	t.Helper()
	return parseCacheScore(t, strings.Replace(masterFadeSource, "LANE\n", lane, 1), 2)
}

// barLevelsDB is the RMS of each bar of a 24-bit stereo WAV at 48 kHz, 2 s a
// bar, in dB.
func barLevelsDB(t *testing.T, wav []byte, bars int) []float64 {
	t.Helper()
	at := bytes.Index(wav, []byte("data"))
	if at < 0 {
		t.Fatal("no data chunk")
	}
	pcm := wav[at+8:]
	const frameBytes, barFrames = 6, 96000
	out := make([]float64, bars)
	for bar := range bars {
		var sum float64
		for f := bar * barFrames; f < (bar+1)*barFrames && (f+1)*frameBytes <= len(pcm); f += 3 {
			o := f * frameBytes
			v := int32(pcm[o]) | int32(pcm[o+1])<<8 | int32(int8(pcm[o+2]))<<16
			x := float64(v) / 8388608
			sum += x * x
		}
		out[bar] = 10 * math.Log10(sum/(barFrames/3)+1e-30)
	}
	return out
}

func masterFadeRender(t *testing.T, score *notation.Score, opts Options) []byte {
	t.Helper()
	opts.SampleRate, opts.Bits = 48000, 24
	var out bytes.Buffer
	if _, err := WAV(score, opts, &out); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// A lane on master.level routes the score to the scheduled engine, and the
// rendered level falls bar by bar by the lane's own mean level in each bar.
func TestMasterLevelLaneFadesPerBar(t *testing.T) {
	faded, plain := masterFadeScore(t, masterFadeLane), masterFadeScore(t, "")
	if reason := scheduledEngineReason(faded, Options{}); reason != "master level automation" {
		t.Fatalf("a master level lane routes to the engine for %q", reason)
	}
	if reason := scheduledEngineReason(plain, Options{}); reason != "" {
		t.Fatalf("a score with a static master level routes to the engine for %q", reason)
	}
	fade := barLevelsDB(t, masterFadeRender(t, faded, Options{}), 8)
	flat := barLevelsDB(t, masterFadeRender(t, masterFadeScoreEngine(t), Options{}), 8)
	for bar := 1; bar < 8; bar++ {
		if fade[bar] >= fade[bar-1] {
			t.Errorf("bar %d is %.2f dB, not under bar %d at %.2f dB", bar+1, fade[bar], bar, fade[bar-1])
		}
	}
	for bar := range 8 {
		// The lane's power gain averaged over the bar, in dB.
		var mean float64
		for k := range 1000 {
			db := -60 * (float64(bar) + (float64(k)+.5)/1000) / 8
			mean += math.Pow(10, db/10) / 1000
		}
		want := 10 * math.Log10(mean)
		if got := fade[bar] - flat[bar]; math.Abs(got-want) > 0.5 {
			t.Errorf("bar %d is %.2f dB under the unfaded render, the lane averages %.2f dB", bar+1, got, want)
		}
	}
}

// masterFadeScoreEngine is the unfaded score on the engine path too: a lane
// that holds 0 dB, so the comparison renders through the same engine.
func masterFadeScoreEngine(t *testing.T) *notation.Score {
	return masterFadeScore(t, "automate master.level {\n  @1.1.1 0dB\n}\n")
}

// A loudness gain is an export gain: it adds to the lane and does not replace
// it, and the master cache, which keeps the signal ahead of the master level,
// is not used for a score whose level moves, so every pass fades.
func TestMasterLevelLaneKeepsExportGainAndSkipsTheCache(t *testing.T) {
	score := masterFadeScore(t, masterFadeLane)
	cache := newProductionMasterCache(t)
	var first []float64
	for i, gain := range []float64{0, 6, -4.5} {
		opts := Options{MasterGainDB: gain}
		want := masterFadeRender(t, score, opts)
		opts.MasterCache = cache
		got := masterFadeRender(t, score, opts)
		if !bytes.Equal(got, want) {
			t.Fatalf("pass %d: the render that shares a cache differs from one that does not", i)
		}
		levels := barLevelsDB(t, got, 8)
		if i == 0 {
			first = levels
			continue
		}
		for bar := range levels {
			if d := levels[bar] - first[bar]; math.Abs(d-gain) > 0.2 {
				t.Errorf("pass %d bar %d: export gain moved the bar by %.2f dB, want %.2f", i, bar+1, d, gain)
			}
		}
	}
	if cache.Replays() != 0 {
		t.Fatalf("the cache replayed %d times for a score that fades; a replay would lose the fade", cache.Replays())
	}
}

// A scene setting moves the master level on its scene's first bar.
func TestMasterLevelSceneSettingMovesTheLevel(t *testing.T) {
	src := "cicada 2\ntempo 120\ntrack bass fm_bass {}\npattern line { 1 . 1 5 1 . 1 5 }\nscene main { bass = line }\nscene quiet { bass = line master.level = -12dB }\nmaster { level = 0dB }\nsong { main*2 quiet*2 }\n"
	score := parseCacheScore(t, src, 2)
	if reason := scheduledEngineReason(score, Options{}); reason != "master level automation" {
		t.Fatalf("a master level scene setting routes to the engine for %q", reason)
	}
	levels := barLevelsDB(t, masterFadeRender(t, score, Options{}), 4)
	for bar := 2; bar < 4; bar++ {
		if d := levels[bar] - levels[bar-2]; math.Abs(d+12) > 0.5 {
			t.Errorf("bar %d is %.2f dB from bar %d, want -12", bar+1, d, bar-1)
		}
	}
}
