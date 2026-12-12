package render

import (
	"bytes"
	"math"
	"os"
	"testing"

	"m31labs.dev/cicada/notation"
)

// TestPluckExampleSoundsAtALevelNearItsNeighbours keeps examples/pluck.cicada
// audible. Its 1 ms noise burst carries little energy, and an output factor
// of 0.3 once left the render near -62 dBFS RMS with a -24 dBFS peak, 20 dB
// below the other examples. The bounds sit between that render and its
// neighbours (peaks near -18 to -10 dBFS); they check level, not tone.
func TestPluckExampleSoundsAtALevelNearItsNeighbours(t *testing.T) {
	source, err := os.ReadFile("../examples/pluck.cicada")
	if err != nil {
		t.Fatal(err)
	}
	score, diagnostics := notation.Parse(source)
	if len(diagnostics) != 0 {
		t.Fatalf("parse: %+v", diagnostics)
	}
	var out bytes.Buffer
	report, err := WAV(score, Options{SampleRate: 48000, Bits: 24}, &out)
	if err != nil {
		t.Fatal(err)
	}
	pcm := out.Bytes()[44:]
	var sum float64
	var count int
	for i := 0; i+2 < len(pcm); i += 3 {
		sample := int32(pcm[i]) | int32(pcm[i+1])<<8 | int32(pcm[i+2])<<16
		if sample >= 1<<23 {
			sample -= 1 << 24
		}
		value := float64(sample) / (1 << 23)
		sum += value * value
		count++
	}
	rms := 10 * math.Log10(sum/float64(count))
	peak := 20 * math.Log10(float64(report.OutputPeak))
	t.Logf("pluck.cicada: RMS %.1f dBFS, peak %.1f dBFS", rms, peak)
	if rms < -56 || peak < -20 {
		t.Fatalf("pluck.cicada renders at RMS %.1f dBFS and peak %.1f dBFS; want RMS above -56 and peak above -20", rms, peak)
	}
	if peak > -3 {
		t.Fatalf("pluck.cicada peaks at %.1f dBFS; want headroom under -3", peak)
	}
}
