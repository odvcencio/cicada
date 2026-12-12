package render

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"

	"m31labs.dev/cicada/kernel/loudness"
)

// cic18PCM16WAV builds the smallest stereo 16-bit WAV scanRenderedWAV
// accepts, holding exactly the given frames.
func cic18PCM16WAV(t *testing.T, left, right []float32) []byte {
	t.Helper()
	var data bytes.Buffer
	for i := range left {
		for _, v := range []float32{left[i], right[i]} {
			scaled := int32(math.Round(float64(v) * 32768))
			if scaled > 32767 {
				scaled = 32767
			}
			if scaled < -32768 {
				scaled = -32768
			}
			_ = binary.Write(&data, binary.LittleEndian, int16(scaled))
		}
	}
	var fmtChunk bytes.Buffer
	_ = binary.Write(&fmtChunk, binary.LittleEndian, uint16(1))
	_ = binary.Write(&fmtChunk, binary.LittleEndian, uint16(2))
	_ = binary.Write(&fmtChunk, binary.LittleEndian, uint32(48_000))
	_ = binary.Write(&fmtChunk, binary.LittleEndian, uint32(48_000*4))
	_ = binary.Write(&fmtChunk, binary.LittleEndian, uint16(4))
	_ = binary.Write(&fmtChunk, binary.LittleEndian, uint16(16))

	var body bytes.Buffer
	body.WriteString("WAVE")
	body.WriteString("fmt ")
	_ = binary.Write(&body, binary.LittleEndian, uint32(fmtChunk.Len()))
	body.Write(fmtChunk.Bytes())
	body.WriteString("data")
	_ = binary.Write(&body, binary.LittleEndian, uint32(data.Len()))
	body.Write(data.Bytes())

	var out bytes.Buffer
	out.WriteString("RIFF")
	// RIFF size is everything after the first 8 bytes.
	_ = binary.Write(&out, binary.LittleEndian, uint32(body.Len()))
	out.Write(body.Bytes())
	return out.Bytes()
}

func cic18WriteRenderWAV(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cic18.wav")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestCIC18MeasureRenderedWAVTruePeakAtBoundaries proves the verify path,
// which finishes its meter, measures a two-sample peak at the first, middle
// and last frames of a file identically, on files both longer and shorter
// than the meter's 24-tap interpolation window.
func TestCIC18MeasureRenderedWAVTruePeakAtBoundaries(t *testing.T) {
	pattern := []float32{0.75, 0.75}
	for _, total := range []int{64, 5, 2} {
		peaks := make([]float64, 3)
		for slot, at := range []int{0, (total - len(pattern)) / 2, total - len(pattern)} {
			left, right := make([]float32, total), make([]float32, total)
			copy(left[at:], pattern)
			report, err := MeasureRenderedWAV(cic18WriteRenderWAV(t, cic18PCM16WAV(t, left, right)), 48_000, 16)
			if err != nil {
				t.Fatalf("total %d at %d: %v", total, at, err)
			}
			if !report.Measured || report.Frames != int64(total) {
				t.Fatalf("total %d at %d: report %+v", total, at, report)
			}
			peaks[slot] = report.TruePeakDBTP

			meter, err := loudness.New(48_000)
			if err != nil {
				t.Fatal(err)
			}
			if err := meter.ProcessBlock(left, right); err != nil {
				t.Fatal(err)
			}
			if err := meter.Finish(); err != nil {
				t.Fatal(err)
			}
			if want := meter.Metrics().TruePeakDBTP; report.TruePeakDBTP != want {
				t.Fatalf("total %d at %d: verify true peak %.17g dBTP, direct meter %.17g dBTP", total, at, report.TruePeakDBTP, want)
			}
		}
		if peaks[0] != peaks[1] || peaks[2] != peaks[1] {
			t.Fatalf("total %d: start %.17g middle %.17g end %.17g dBTP", total, peaks[0], peaks[1], peaks[2])
		}
		// The two-sample peak reconstructs well above the 0.75 sample
		// peak (-2.50 dBFS); a boundary-blind meter would report that.
		if sampleDB := 20 * math.Log10(0.75); !(peaks[1] > sampleDB+1) {
			t.Fatalf("total %d: true peak %.17g dBTP does not exceed sample peak %.2f dBFS", total, peaks[1], sampleDB)
		}
	}
}
