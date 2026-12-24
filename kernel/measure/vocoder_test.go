package measure

import (
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/fx/vocoder"
)

// A vocoder should transfer the modulator's spectral envelope to its own
// carrier. Measuring only the modulator's fundamental would miss that work.
func TestVocoderTransfersSpectralEnvelope(t *testing.T) {
	for _, hz := range []int{231, 1361} {
		settings := vocoder.Default()
		settings.Root, settings.Chord, settings.Wave, settings.Clarity = 57, 0, 0, 0
		var v vocoder.Processor
		v.Init(sampleRate, settings)
		var real, imag [3]float64
		frequencies := [3]int{220, 1320, hz}
		for i := 0; i < sampleRate/2; i++ {
			x := float32(.15 * math.Sin(2*math.Pi*float64(hz*i)/sampleRate))
			left, right := v.TickStereo(x, x)
			if left != right {
				t.Fatalf("mono modulator produced unequal channels at %d Hz", hz)
			}
			if i < sampleRate/4 {
				continue
			}
			for j, f := range frequencies {
				a := 2 * math.Pi * float64(i*f) / sampleRate
				real[j] += float64(left) * math.Cos(a)
				imag[j] += float64(left) * math.Sin(a)
			}
		}
		low, high, dry := math.Hypot(real[0], imag[0]), math.Hypot(real[1], imag[1]), math.Hypot(real[2], imag[2])
		if hz == 1361 {
			low, high = high, low
		}
		if !(low > 4*high && low > 4*dry && low > float64(sampleRate)*.0008) {
			t.Fatalf("modulator %d Hz: selected carrier %g, opposite %g, dry %g", hz, low, high, dry)
		}
	}
}
