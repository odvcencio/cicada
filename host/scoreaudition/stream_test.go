package scoreaudition

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func writeTestFloatStem(t *testing.T, path string, s stereo) {
	t.Helper()
	var b bytes.Buffer
	put := func(v any) {
		t.Helper()
		if err := binary.Write(&b, binary.LittleEndian, v); err != nil {
			t.Fatal(err)
		}
	}
	b.WriteString("RIFF")
	put(uint32(36 + s.Len()*8))
	b.WriteString("WAVEfmt ")
	put(uint32(16))
	put(uint16(3))
	put(uint16(2))
	put(uint32(48000))
	put(uint32(48000 * 8))
	put(uint16(8))
	put(uint16(32))
	b.WriteString("data")
	put(uint32(s.Len() * 8))
	for i := range s.L {
		put(math.Float32bits(s.L[i]))
		put(math.Float32bits(s.R[i]))
	}
	if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestStemReaderReusesBufferAndMatchesFrameReads(t *testing.T) {
	dir := t.TempDir()
	first := stereo{L: make([]float32, 10001), R: make([]float32, 10001)}
	second := stereo{L: []float32{1, -2, 3}, R: []float32{-1, 2, -3}}
	for i := range first.L {
		first.L[i], first.R[i] = float32(i)/100, -float32(i)/200
	}
	writeTestFloatStem(t, filepath.Join(dir, "01-first.wav"), first)
	writeTestFloatStem(t, filepath.Join(dir, "02-second.wav"), second)
	r := stemReader{dir: dir}
	got, err := r.track(0, "first")
	if err != nil || !reflect.DeepEqual(got, first) {
		t.Fatalf("first read: %v", err)
	}
	frames, err := readFloatWAVFrames(filepath.Join(dir, "01-first.wav"), []int{0, 8192, 10000, 10001})
	if err != nil {
		t.Fatal(err)
	}
	for j, i := range []int{0, 8192, 10000} {
		if frames[j] != [2]float64{float64(got.L[i]), float64(got.R[i])} {
			t.Fatalf("frame %d: %v", i, frames[j])
		}
	}
	ptr := &got.L[0]
	got, err = r.track(1, "second")
	if err != nil || !reflect.DeepEqual(got, second) || ptr != &got.L[0] {
		t.Fatalf("second read or reuse: %v", err)
	}
}

func TestNoPicturesPreservesReport(t *testing.T) {
	full := analyzeWith(t, levels, Options{NoBands: true})
	lean := analyzeWith(t, levels, Options{NoBands: true, NoPictures: true})
	a, err := json.Marshal(full.Report)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(lean.Report)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Fatal("skipping pictures changed the report")
	}
	if len(full.specRows) == 0 || len(lean.specRows) != 0 {
		t.Fatal("unexpected spectrogram retention")
	}
	if _, _, err := lean.Pictures(100); err == nil {
		t.Fatal("Pictures should explain missing rows")
	}
}

func TestPitchStreamingMatchesResidentStem(t *testing.T) {
	s := newSynthTrack(t)
	sig := make([]float32, 48000)
	for i := range sig {
		sig[i] = float32(0.2 * math.Sin(2*math.Pi*440*float64(i)/48000))
	}
	in := s.input(sig, sig, []synthNote{{69, 0, 0.8}}, defaultPitchOptions())
	want, err := measurePitch(in)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writeTestFloatStem(t, filepath.Join(dir, "01-voice.wav"), stereo{sig, sig})
	in.stems = nil
	in.reader = &stemReader{dir: dir}
	got, err := measurePitch(in)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatal("streamed pitch result differs from resident stem")
	}
}
