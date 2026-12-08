package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/schedule"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/render"
)

// The ghost key example: bar 1 plays the bass alone, bars 2 and 3 play the
// kick and the key track, bars 4 and 5 play the key track and no kick. The
// key track plays four hits a bar at 120 BPM, so a hit falls every 0.5 s,
// from 2.0 s on.
const (
	ghostRate      = 48000
	ghostFirstHit  = 2.0 // s: the first hit of bar 2
	ghostHits      = 16  // hits in bars 2 to 5
	ghostGapHit    = 8   // index of the first hit in a bar with no kick
	ghostSongSteps = 5 * 96000
)

func ghostKeyExample(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "examples", "fx", "ghost-key.cicada"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// ghostStems renders source to stems and returns the samples of the named
// stems (a file name without .wav), as the left channel.
func ghostStems(t *testing.T, source string, names ...string) map[string][]float32 {
	t.Helper()
	score, ds := notation.Parse([]byte(source))
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("parse: %s", d.Error())
		}
	}
	dir := filepath.Join(t.TempDir(), "stems")
	if _, err := render.Stems(score, render.Options{SampleRate: ghostRate, Bits: 32}, dir); err != nil {
		t.Fatal(err)
	}
	out := map[string][]float32{}
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(dir, name+".wav"))
		if err != nil {
			t.Fatal(err)
		}
		all := float32WAVSamples(t, data)
		left := make([]float32, len(all)/2)
		for i := range left {
			left[i] = all[2*i]
		}
		out[name] = left
	}
	return out
}

func ghostRMSdB(x []float32, from, frames int) float64 {
	var sum float64
	for i := from; i < from+frames && i < len(x); i++ {
		sum += float64(x[i]) * float64(x[i])
	}
	return 10 * math.Log10(sum/float64(frames)+1e-30)
}

// ghostDucks returns, for each hit, the level of x in the 60 ms after the hit
// minus its level in a 60 ms window that starts 200 ms after the hit (the
// measure TestStdDynamicsRender uses), shifted by lag frames.
func ghostDucks(x []float32, firstHit float64, hits, lag int) []float64 {
	out := make([]float64, hits)
	for h := range out {
		at := int(math.Round((firstHit+0.5*float64(h))*ghostRate)) + lag
		out[h] = ghostRMSdB(x, at, ghostRate*60/1000) - ghostRMSdB(x, at+ghostRate*200/1000, ghostRate*60/1000)
	}
	return out
}

// ghostBare is source with the compressor and its insert removed.
func ghostBare(t *testing.T, source string) string {
	t.Helper()
	bare := source
	if i := strings.Index(bare, "fx duck comp {"); i >= 0 {
		j := strings.Index(bare[i:], "\n}\n")
		bare = bare[:i] + bare[i+j+3:]
	}
	bare = strings.Replace(bare, "  insert = duck\n", "", 1)
	if bare == source {
		t.Fatal("the example no longer has the compressor this test removes")
	}
	return bare
}

// ghostReduction returns, for each of the 16 hits, how many dB lower the bass
// is in the 60 ms window that starts offset seconds after the hit than in the
// same window of a render with no compressor.
func ghostReduction(t *testing.T, source string, offset float64) []float64 {
	t.Helper()
	with := ghostStems(t, source, "03-bass")["03-bass"]
	without := ghostStems(t, ghostBare(t, source), "03-bass")["03-bass"]
	out := make([]float64, ghostHits)
	for h := range out {
		at := int(math.Round((ghostFirstHit + 0.5*float64(h) + offset) * ghostRate))
		out[h] = ghostRMSdB(without, at, ghostRate*60/1000) - ghostRMSdB(with, at, ghostRate*60/1000)
	}
	return out
}

func minMax(x []float64) (lo, hi float64) {
	lo, hi = x[0], x[0]
	for _, v := range x {
		lo, hi = math.Min(lo, v), math.Max(hi, v)
	}
	return lo, hi
}

// TestGhostKeyDucksAndIsSilent: the bass ducks on every hit of a track that is
// routed to a muted bus, in the bars where the kick is silent too, and the
// track is in no output. The duck is measured against a render of the same
// score with no compressor.
func TestGhostKeyDucksAndIsSilent(t *testing.T) {
	source := ghostKeyExample(t)
	s := ghostStems(t, source, "01-kick", "02-trig", "03-bass", "bus-ghost", "master")
	red := ghostReduction(t, source, 0)
	lo, hi := minMax(red)
	t.Logf("bass reduction against no compressor, 16 hits: %.2f to %.2f dB (first hit %.2f)", lo, hi, red[0])
	if lo < 10 {
		t.Errorf("a hit ducks the bass only %.2f dB against the render with no compressor, want at least 10 dB", lo)
	}
	if hi-lo > 0.5 {
		t.Errorf("the hits duck from %.2f to %.2f dB: with a short key every hit ducks alike (within 0.5 dB)", lo, hi)
	}
	// The measure of TestStdDynamicsRender, kept as a second view: the bass in
	// the 60 ms after the hit against its level 200 ms later.
	for h, d := range ghostDucks(s["03-bass"], ghostFirstHit, ghostHits, 0) {
		if d > -3 {
			t.Errorf("hit %d (bar %d): bass is %.2f dB under its level 200 ms later, want at least 3 dB under", h, 2+h/4, -d)
		}
	}
	// The kick is silent for the last two bars (from 6.0 s, after the release
	// of its last hit), and the bass still ducks there (hits 8 to 15 above).
	kick := s["01-kick"]
	for i := ghostGapHit*ghostRate/2 + int(ghostFirstHit*ghostRate) + ghostRate/2; i < len(kick); i++ {
		if kick[i] != 0 {
			t.Fatalf("the kick sounds at sample %d, in a bar where it must be silent", i)
		}
	}
	if peak := peakAbs(s["02-trig"]); peak < 0.05 {
		t.Errorf("the key track's own stem has peak %.4f: it must play for the test to mean anything", peak)
	}
	// The key track is in no output: the bus stem is zeros and the master is
	// the kick and the bass and nothing else.
	if peak := peakAbs(s["bus-ghost"]); peak != 0 {
		t.Errorf("the ghost bus stem has peak %g, want all zeros", peak)
	}
	var worst float64
	for i, m := range s["master"] {
		worst = math.Max(worst, math.Abs(float64(m)-float64(s["01-kick"][i])-float64(s["03-bass"][i])))
	}
	t.Logf("master minus kick minus bass: at most %g", worst)
	if worst > 1e-6 {
		t.Errorf("master differs from kick + bass by %g at most: the key track leaks into the master", worst)
	}

	// Controls: each one can turn the result false.
	t.Run("a bus that is not muted lets the track through", func(t *testing.T) {
		open := strings.Replace(source, "  mute = on\n", "", 1)
		if open == source {
			t.Fatal("the example no longer writes mute = on")
		}
		c := ghostStems(t, open, "bus-ghost")
		if peakAbs(c["bus-ghost"]) == 0 {
			t.Error("without mute the bus stem must carry the key track: the zero check above cannot fail")
		}
	})
	t.Run("without the sidechain the bass does not duck", func(t *testing.T) {
		own := strings.Replace(source, "  sidechain = trig\n", "", 1)
		if own == source {
			t.Fatal("the example no longer writes sidechain = trig")
		}
		// A compressor that keys from its own bass holds it down steadily, so
		// the hits do not move it: the bass in the 60 ms after a hit equals
		// its level 200 ms later.
		c := ghostStems(t, own, "03-bass")
		for h, d := range ghostDucks(c["03-bass"], ghostFirstHit, ghostHits, 0) {
			if math.Abs(d) >= 1 {
				t.Errorf("hit %d: without the key the bass moves %.2f dB with the hit", h, d)
			}
		}
	})
	// What silences the key: the manual says a mute on the key track or a solo
	// on another track stops the duck.
	for name, edit := range map[string][2]string{
		"muting the key track":  {"  out = ghost\n", "  out = ghost\n  mute = on\n"},
		"soloing another track": {"  insert = duck\n", "  insert = duck\n  solo = on\n"},
	} {
		t.Run(name+" stops the duck", func(t *testing.T) {
			src := strings.Replace(source, edit[0], edit[1], 1)
			if src == source {
				t.Fatal("the example changed")
			}
			// With another track soloed or the key muted the bass stem is
			// compared with the same edit and no compressor.
			with := ghostStems(t, src, "03-bass")["03-bass"]
			without := ghostStems(t, ghostBare(t, src), "03-bass")["03-bass"]
			for h := 0; h < ghostHits; h++ {
				at := int(math.Round((ghostFirstHit + 0.5*float64(h)) * ghostRate))
				if level := ghostRMSdB(without, at, ghostRate*60/1000); level < -60 {
					t.Fatalf("hit %d: the bass is silent (%.1f dBFS), so the check proves nothing", h, level)
				}
				if d := ghostRMSdB(without, at, ghostRate*60/1000) - ghostRMSdB(with, at, ghostRate*60/1000); math.Abs(d) > 1 {
					t.Errorf("hit %d: the bass still moves %.2f dB", h, d)
				}
			}
		})
	}
	t.Run("the duck is the key track's hits", func(t *testing.T) {
		quiet := strings.ReplaceAll(source, "trig = trig-a", "trig = stop")
		c := ghostStems(t, quiet, "03-bass")
		for h, d := range ghostDucks(c["03-bass"], ghostFirstHit, ghostHits, 0) {
			if math.Abs(d) >= 1 {
				t.Errorf("hit %d: with no key hits the bass moves %.2f dB", h, d)
			}
		}
	})
}

func peakAbs(x []float32) float64 {
	var p float64
	for _, v := range x {
		p = math.Max(p, math.Abs(float64(v)))
	}
	return p
}

// ghostLoopRender plays source live with LoopSong for three songs and returns
// the left channel and the engine's latency in frames.
func ghostLoopRender(t *testing.T, source string) ([]float32, int, *engine.Engine) {
	t.Helper()
	score, ds := notation.Parse([]byte(source))
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("parse: %s", d.Error())
		}
	}
	p, ds := project.FromScore(score)
	if p == nil {
		t.Fatal(ds)
	}
	cfg, err := schedule.Compile(p, ".", ghostRate, 128)
	if err != nil {
		t.Fatal(err)
	}
	cfg.LoopSong = true
	e, err := engine.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	total := ghostSongSteps*3 + 4096
	left := make([]float32, 0, total)
	var l, r [128]float32
	for len(left) < total {
		e.Render(l[:], r[:])
		left = append(left, l[:]...)
	}
	return left, e.LatencyFrames(), e
}

// TestGhostKeyDucksAfterTheLoopWrap plays the example live with LoopSong
// through three songs: the engine is still playing after each wrap and the
// bass still ducks on the hits of the bars with no kick, in every pass, by at
// least 10 dB against the same score with no compressor. A one-pass render
// does not reach the wrap.
func TestGhostKeyDucksAfterTheLoopWrap(t *testing.T) {
	source := ghostKeyExample(t)
	left, lag, e := ghostLoopRender(t, source)
	bare, _, _ := ghostLoopRender(t, ghostBare(t, source))
	// TransportSample counts every frame rendered and does not reset at a wrap,
	// so the passes are told apart by their frames: each is ghostSongSteps long.
	if e.TransportSample() < 2*ghostSongSteps {
		t.Fatalf("rendered %d frames, fewer than two songs", e.TransportSample())
	}
	if !e.Playing() {
		t.Fatal("the engine stopped playing after the loop wrap")
	}
	if tail := ghostRMSdB(left, len(left)-ghostRate/2, ghostRate/2); tail < -80 {
		t.Errorf("the last half second after the wraps is at %.1f dBFS: no energy", tail)
	}
	// In the bars with no kick the master is the bass alone, so the change
	// against the render with no compressor is the duck. The kick's last hit is
	// at 5.5 s and its tail still sounds at 6.0 s, so the first hit of the first
	// bar with no kick is left out (the stems test covers it).
	for pass := 0; pass < 3; pass++ {
		first := ghostFirstHit + float64(pass*ghostSongSteps)/ghostRate + float64(ghostGapHit+1)*0.5
		for h := 0; h < 7; h++ {
			at := int(math.Round((first+0.5*float64(h))*ghostRate)) + lag
			d := ghostRMSdB(bare, at, ghostRate*60/1000) - ghostRMSdB(left, at, ghostRate*60/1000)
			if d < 10 {
				t.Errorf("pass %d, gap hit %d: the master is %.2f dB under the render with no compressor, want at least 10 dB", pass+1, h, d)
			}
		}
	}
}

// TestAuditionKeepsDocumentsOfScoresWithoutAKeyOnlyTrack: the audition JSON
// of three examples that have no key-only track is byte for byte what the
// previous commit's binary wrote (the digests below come from that binary), and
// none of their tracks carries key_only.
func TestAuditionKeepsDocumentsOfScoresWithoutAKeyOnlyTrack(t *testing.T) {
	cases := []struct{ score, sha string }{
		{"first-acid.cicada", "64483feb1c9cc2179a6e41fbdb8534e77548d17d150a25e4db494ab365140c67"},
		{"fx/aux-bus.cicada", "a4b63feded151063e730bcd9abbd5106d12623db7496bcdf003c48909ab93e7b"},
		{"fx/compressor-bus.cicada", "bdd23e4e1f5195dac52fc753d686ced244da25f9d262a9f1915002318ecf426a"},
	}
	for _, c := range cases {
		t.Run(c.score, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			args := []string{filepath.Join("..", "..", "examples", filepath.FromSlash(c.score)), "-o", t.TempDir(), "--bars", "4", "--json"}
			if err := auditionCommand(args, &stdout, &stderr); err != nil {
				t.Fatalf("%v\n%s", err, stderr.String())
			}
			if bytes.Contains(stdout.Bytes(), []byte("key_only")) {
				t.Error("the document names key_only")
			}
			sum := sha256.Sum256(stdout.Bytes())
			if got := hex.EncodeToString(sum[:]); got != c.sha {
				t.Errorf("audition JSON digest %s, want %s", got, c.sha)
			}
		})
	}
}

// TestAuditionJSONNamesKeyOnly: the example's key track is key_only in the
// JSON, and only it.
func TestAuditionJSONNamesKeyOnly(t *testing.T) {
	var stdout, stderr bytes.Buffer
	args := []string{filepath.Join("..", "..", "examples", "fx", "ghost-key.cicada"), "-o", t.TempDir(), "--json"}
	if err := auditionCommand(args, &stdout, &stderr); err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	if n := bytes.Count(stdout.Bytes(), []byte(`"key_only": true`)); n != 1 {
		if n2 := bytes.Count(stdout.Bytes(), []byte(`"key_only":true`)); n2 != 1 {
			t.Fatalf("key_only true appears %d times, want once", n+n2)
		}
	}
}

func ghostDB(db float64) string { return fmt.Sprintf("%.1f dB", math.Abs(db)) }

// TestGhostKeyManualNumbers pins the numbers that the mix chain manual gives
// for the example. Each is measured here on the example's own text and must
// appear in the manual's section in the place its words name: a table row or a
// whole sentence, so two numbers swapped in the text fail.
func TestGhostKeyManualNumbers(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "audio", "mix-chain.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(data)
	start := strings.Index(doc, "### A key nobody hears")
	if start < 0 {
		t.Fatal("the manual has no section A key nobody hears")
	}
	section := doc[start:]
	if end := strings.Index(section[3:], "\n## "); end >= 0 {
		section = section[:end+3]
	}
	// The score in the section compiles.
	open := strings.Index(section, "```cicada\n")
	if open < 0 {
		t.Fatal("the section has no cicada block")
	}
	block := section[open+len("```cicada\n"):]
	block = block[:strings.Index(block, "```")]
	if p, ds := project.FromScore(mustParse(t, block)); p == nil || hasDiagnosticErrors(ds) {
		t.Fatalf("the manual's score does not compile: %v", ds)
	}
	source := ghostKeyExample(t)
	check := func(what, want string) {
		t.Helper()
		t.Logf("%s: %s", what, want)
		if !strings.Contains(section, want) {
			t.Errorf("%s: the manual's section has no %q", what, want)
		}
	}
	gapMean := func(x []float64) float64 {
		var sum float64
		for _, v := range x[ghostGapHit:] {
			sum += v
		}
		return sum / 8
	}
	with := func(old, new string) string {
		t.Helper()
		out := strings.Replace(source, old, new, 1)
		if out == source && old != new {
			t.Fatalf("the example no longer has %q", old)
		}
		return out
	}

	// The level table.
	row := "| Bass lower by |"
	var atMinus6 float64
	for _, level := range []string{"0dB", "-6dB", "-12dB", "-18dB", "-24dB", "-30dB"} {
		v := gapMean(ghostReduction(t, with("  level = -6dB\n", "  level = "+level+"\n"), 0))
		if level == "-6dB" {
			atMinus6 = v
		}
		row += " " + ghostDB(v) + " |"
	}
	check("the level table", row)
	check("the default level", fmt.Sprintf("A drum track written with no `level` gave the same %s as `-6dB`.", ghostDB(atMinus6)))
	if v := gapMean(ghostReduction(t, with("  level = -6dB\n", ""), 0)); ghostDB(v) != ghostDB(atMinus6) {
		t.Errorf("with no level the bass is lower by %s, and with -6dB by %s", ghostDB(v), ghostDB(atMinus6))
	}

	// Every hit alike with the short key; the long kick for contrast.
	red := ghostReduction(t, source, 0)
	lo, hi := minMax(red)
	check("the spread across hits", fmt.Sprintf("every one of the 16 hits ducks the bass between %s and %s", ghostDB(lo), ghostDB(hi)))
	long := ghostReduction(t, with("  bd_decay = 150ms\n", ""), 0)
	llo, lhi := minMax(long[1:])
	later := ghostDB(llo)
	if ghostDB(lhi) != later {
		later += " to " + ghostDB(lhi)
	}
	check("the long kick", fmt.Sprintf("with the default 400 ms kick the first hit ducks %s and the other 15 hits %s", ghostDB(long[0]), later))

	// The key filter table.
	filters := []struct{ label, setting string }{{"no filter", ""}, {"`key_highpass = 100Hz`", "  key_highpass = 100Hz\n"}, {"`key_highpass = 200Hz`", "  key_highpass = 200Hz\n"}}
	for _, f := range filters {
		src := source
		if f.setting != "" {
			src = with("  makeup = 0dB\n", "  makeup = 0dB\n"+f.setting)
		}
		now, later := gapMean(ghostReduction(t, src, 0)), gapMean(ghostReduction(t, src, 0.2))
		check("the key filter table", fmt.Sprintf("| %s | %s | %s |", f.label, ghostDB(now), ghostDB(later)))
	}

	// The standard dynamics measure (the bass in the 60 ms after a hit against
	// its level in the window starting 200 ms later).
	s := ghostStems(t, source, "01-kick", "03-bass", "master")
	dlo, dhi := minMax(ghostDucks(s["03-bass"], ghostFirstHit, ghostHits, 0))
	check("the standard measure", fmt.Sprintf("gives %s to %s, because", ghostDB(dhi), ghostDB(dlo)))
	var worst float64
	for i, m := range s["master"] {
		worst = math.Max(worst, math.Abs(float64(m)-float64(s["01-kick"][i])-float64(s["03-bass"][i])))
	}
	check("the master residual", fmt.Sprintf("to within %s", strings.Replace(fmt.Sprintf("%.0e", worst), "e-0", "e-", 1)))
}

func mustParse(t *testing.T, source string) *notation.Score {
	t.Helper()
	score, ds := notation.Parse([]byte(source))
	if score == nil || hasDiagnosticErrors(ds) {
		t.Fatalf("parse: %v", ds)
	}
	return score
}
