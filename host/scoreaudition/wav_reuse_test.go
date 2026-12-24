package scoreaudition

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestMasterReadReusesPitchedBacking(t *testing.T) {
	path := filepath.Join(t.TempDir(), "master.wav")
	master := stereo{L: []float32{0.25, -0.5, 1, 0}, R: []float32{-0.25, 0.75, -1, 0}}
	writeTestFloatStem(t, path, master)
	info, err := inspectFloatWAV(path)
	if err != nil || info.frames() != master.Len() || info.rate != 48000 {
		t.Fatalf("header: %+v, %v", info, err)
	}
	pitched := stereo{L: []float32{1, 2, 3, 4}, R: []float32{-1, -2, -3, -4}}
	// Save independent spectral and RMS measurements before overwriting.
	measure := func(s stereo) ([][]float64, float64) {
		var spectra [][]float64
		magFrames(s, newPlan(8), 2, func(i int) int { return i*4 - 2 }, func(_ int, mag []float64) {
			spectra = append(spectra, append([]float64(nil), mag...))
		})
		return spectra, rmsDB(s)
	}
	spectra, rms := measure(pitched)
	saved := stereo{L: append([]float32(nil), pitched.L...), R: append([]float32(nil), pitched.R...)}
	ptrL, ptrR := &pitched.L[0], &pitched.R[0]
	reader := stemReader{sig: pitched}
	got, err := reader.read(path)
	if err != nil || !reflect.DeepEqual(got, master) {
		t.Fatalf("master: %+v, %v", got, err)
	}
	if ptrL != &got.L[0] || ptrR != &got.R[0] {
		t.Fatal("master did not reuse pitched backing")
	}
	wantSpectra, wantRMS := measure(saved)
	if !reflect.DeepEqual(spectra, wantSpectra) || rms != wantRMS {
		t.Fatal("saved measurements changed after backing was overwritten")
	}
}

func TestFloatWAVHeaderAndReadErrors(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "input.wav")
	writeTestFloatStem(t, path, stereo{})
	info, err := inspectFloatWAV(path)
	if err != nil || info.frames() != 0 {
		t.Fatalf("empty WAV: %+v, %v", info, err)
	}
	writeTestFloatStem(t, path, stereo{L: []float32{1}, R: []float32{-1}})
	valid, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	wrongFormat := append([]byte(nil), valid...)
	wrongFormat[20] = 1 // PCM instead of float.
	for _, tc := range []struct {
		name, message string
		data          []byte
	}{
		{"bad header", "not a WAV file", []byte("bad")},
		{"wrong format", "expected float32 WAV", wrongFormat},
		{"truncated data", "truncated data chunk", valid[:len(valid)-1]},
		{"missing data", "no data chunk", bytes.Clone(valid[:36])},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, tc.data, 0o600); err != nil {
				t.Fatal(err)
			}
			_, inspectErr := inspectFloatWAV(path)
			var reader stemReader
			_, readErr := reader.read(path)
			if inspectErr == nil || readErr == nil || inspectErr.Error() != readErr.Error() || !strings.Contains(readErr.Error(), tc.message) {
				t.Fatalf("inspect: %v, read: %v", inspectErr, readErr)
			}
		})
	}
}
