package wavmeter

import (
	"math"
	"testing"
)

// TestCIC18TruePeakAtFileBoundaries proves a two-sample peak near the first
// or last frame of a file measures the same reconstructed peak as the same
// peak in the middle, including a file shorter than the meter's 24-tap
// interpolation window. The accumulator finishes its meter, so the drain
// with trailing zeros is part of the measurement.
func TestCIC18TruePeakAtFileBoundaries(t *testing.T) {
	pattern := []float64{0.75, 0.75}
	for _, total := range []int{64, 5, 2} {
		peaks := make([]float64, 3)
		samplePeaks := make([]float64, 3)
		for slot, at := range []int{0, (total - len(pattern)) / 2, total - len(pattern)} {
			left := make([]float64, total)
			right := make([]float64, total)
			copy(left[at:], pattern)
			spec := wavSpec{rate: 48_000, bits: 32, float: true, channels: [][]float64{left, right}}
			rep, err := MeasureFile(writeTemp(t, "cic18.wav", wavBytes(spec)))
			if err != nil {
				t.Fatalf("total %d at %d: %v", total, at, err)
			}
			if rep.TruePeakDBTP == nil || rep.SamplePeakDBFS == nil {
				t.Fatalf("total %d at %d: missing peaks in %+v", total, at, rep)
			}
			if rep.Frames == nil || *rep.Frames != int64(total) {
				t.Fatalf("total %d at %d: frames %v", total, at, rep.Frames)
			}
			peaks[slot] = *rep.TruePeakDBTP
			samplePeaks[slot] = *rep.SamplePeakDBFS
		}
		if peaks[0] != peaks[1] || peaks[2] != peaks[1] {
			t.Fatalf("total %d: start %.17g middle %.17g end %.17g dBTP", total, peaks[0], peaks[1], peaks[2])
		}
		if samplePeaks[0] != samplePeaks[1] || samplePeaks[2] != samplePeaks[1] {
			t.Fatalf("total %d: sample peaks differ: %v", total, samplePeaks)
		}
		if sampleDB := 20 * math.Log10(0.75); !(peaks[1] > sampleDB+1) {
			t.Fatalf("total %d: true peak %.17g dBTP does not exceed sample peak %.2f dBFS", total, peaks[1], sampleDB)
		}
	}
}
