//go:build !tinygo

package instrument

import (
	"math"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/graph"
	"m31labs.dev/cicada/notation"
)

func compileBandWind(t *testing.T, patch Patch) graph.Program {
	t.Helper()
	source, err := patch.Source("band-wind")
	if err != nil {
		t.Fatal(err)
	}
	score, ds := notation.Parse([]byte("cicada 1\n" + source + "track winds band-wind {}\npattern p notes { a3 . }\nscene main { winds=p }\nsong { main }\n"))
	if len(ds) != 0 || score == nil {
		t.Fatalf("%s recipe syntax: %+v", patch.ID, ds)
	}
	program, ds := Compile(score.Instruments[0])
	if len(ds) != 0 || program == nil {
		t.Fatalf("%s recipe graph: %+v", patch.ID, ds)
	}
	if program.Mode != "poly" || len(program.Nodes) > 128 || program.StatefulNodes > 32 {
		t.Fatalf("%s recipe out of bounds: mode=%q nodes=%d stateful=%d", patch.ID, program.Mode, len(program.Nodes), program.StatefulNodes)
	}
	lowered, err := Lower(program, nil)
	if err != nil {
		t.Fatalf("%s recipe lower: %v", patch.ID, err)
	}
	return lowered
}

// bandWindHarmonics renders one held A3 (220 Hz) and returns the power at
// harmonics 1..8 of the written pitch, measured in the sustain after the
// attack transients have settled.
func bandWindHarmonics(t *testing.T, patch Patch) [8]float64 {
	t.Helper()
	voice, err := graph.NewVoice(compileBandWind(t, patch), 48000)
	if err != nil {
		t.Fatal(err)
	}
	voice.NoteOn(57, 110, false)
	data := make([]float32, 96000)
	for i := range data {
		data[i] = voice.Next()
	}
	window := data[72000:] // 1.5 s..2.0 s, after every recipe's decay reaches sustain
	var powers [8]float64
	for k := 1; k <= 8; k++ {
		freq := 220 * float64(k)
		var re, im float64
		for i, x := range window {
			phase := 2 * math.Pi * freq * float64(i) / 48000
			re += float64(x) * math.Cos(phase)
			im += float64(x) * math.Sin(phase)
		}
		powers[k-1] = re*re + im*im
	}
	if powers[0] == 0 && powers[1] == 0 {
		t.Fatalf("%s recipe rendered silence", patch.ID)
	}
	return powers
}

func TestBandWindRecipesCompileToGraph(t *testing.T) {
	for kind, want := range map[string]string{
		"flute":       "flute-band",
		"clarinet":    "clarinet-band",
		"shimmer":     "shimmer-band",
		"piccolo":     "shimmer-band",
		"FLUTE-band":  "flute-band",
		"clarinet_band": "clarinet-band",
	} {
		patch, ok := BandWindRecipe(kind)
		if !ok {
			t.Fatalf("BandWindRecipe(%q) not found", kind)
		}
		if patch.ID != want {
			t.Fatalf("BandWindRecipe(%q) = %q, want %q", kind, patch.ID, want)
		}
		compileBandWind(t, patch)
	}
	for _, kind := range []string{"", "oboe", "brass", "flute-band-extra"} {
		if _, ok := BandWindRecipe(kind); ok {
			t.Fatalf("BandWindRecipe(%q) accepted an unknown wind", kind)
		}
	}
	if FluteBandRecipe().ID != "flute-band" || ClarinetBandRecipe().ID != "clarinet-band" || ShimmerBandRecipe().ID != "shimmer-band" {
		t.Fatal("named band recipes do not match the BandWindRecipe kinds")
	}
	// The flute recipe is authored around its breath chiff; the clarinet
	// recipe documents its odd-harmonic bore in the graph itself.
	fluteSource, err := FluteBandRecipe().Source("f")
	if err != nil || !strings.Contains(fluteSource, "noise()") || !strings.Contains(fluteSource, "chiff") {
		t.Fatalf("flute recipe lost its breath chiff: %v\n%s", err, fluteSource)
	}
}

func TestBandWindRecipesHaveDistinctSpectra(t *testing.T) {
	flute := bandWindHarmonics(t, FluteBandRecipe())
	clarinet := bandWindHarmonics(t, ClarinetBandRecipe())
	shimmer := bandWindHarmonics(t, ShimmerBandRecipe())

	// Clarinet: odd harmonics speak (3rd well above the even floor),
	// 2nd and 4th are essentially absent, and the tone is dark.
	if clarinet[1] >= 0.01*clarinet[0] || clarinet[3] >= 0.01*clarinet[0] {
		t.Fatalf("clarinet even harmonics leaked: 2nd/1st=%.4f 4th/1st=%.4f",
			clarinet[1]/clarinet[0], clarinet[3]/clarinet[0])
	}
	if clarinet[2] <= 0.03*clarinet[0] {
		t.Fatalf("clarinet odd 3rd harmonic missing: 3rd/1st=%.4f", clarinet[2]/clarinet[0])
	}
	// Flute: fundamental-led like the clarinet's written pitch, but with
	// a real even 2nd harmonic the clarinet does not have.
	if flute[0] <= flute[1] {
		t.Fatalf("flute is not fundamental-led: 1st=%v 2nd=%v", flute[0], flute[1])
	}
	if ratio := flute[1] / flute[0]; ratio < 0.02 || ratio > 0.3 {
		t.Fatalf("flute 2nd/1st = %.4f, want a warm even harmonic", ratio)
	}
	if flute[1]/flute[0] <= 10*(clarinet[1]/clarinet[0]) {
		t.Fatalf("flute/clarinet 2nd-harmonic contrast too small: flute=%.4f clarinet=%.4f",
			flute[1]/flute[0], clarinet[1]/clarinet[0])
	}
	// Shimmer/piccolo: the sounding fundamental is the octave above the
	// written pitch, so the 2nd harmonic dominates the written 1st, with
	// real energy in the upper partials (4th, 6th, 8th).
	if shimmer[1] <= shimmer[0] {
		t.Fatalf("shimmer octave fundamental does not dominate: 1st=%v 2nd=%v", shimmer[0], shimmer[1])
	}
	if upper := (shimmer[3] + shimmer[5] + shimmer[7]) / shimmer[1]; upper <= 0.05 {
		t.Fatalf("shimmer upper partials too weak: (4th+6th+8th)/2nd=%.4f", upper)
	}
	if clarinet[5] >= 0.01*clarinet[0] {
		t.Fatalf("clarinet unexpectedly bright at the 6th harmonic: %.4f", clarinet[5]/clarinet[0])
	}
}
