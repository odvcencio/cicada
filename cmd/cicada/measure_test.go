package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// measureTestWAV writes a PCM 16-bit WAV of a 1 kHz sine and returns its path.
// truncate cuts that many bytes off the end, which breaks the RIFF size.
func measureTestWAV(t *testing.T, name string, rate, channels int, seconds, amp float64, truncate int) string {
	t.Helper()
	n := int(seconds * float64(rate))
	var data []byte
	for i := 0; i < n; i++ {
		v := int16(math.Round(amp * 32768 * math.Sin(2*math.Pi*1000*float64(i)/float64(rate))))
		for c := 0; c < channels; c++ {
			data = binary.LittleEndian.AppendUint16(data, uint16(v))
		}
	}
	var f []byte
	f = binary.LittleEndian.AppendUint16(f, 1)
	f = binary.LittleEndian.AppendUint16(f, uint16(channels))
	f = binary.LittleEndian.AppendUint32(f, uint32(rate))
	f = binary.LittleEndian.AppendUint32(f, uint32(rate*channels*2))
	f = binary.LittleEndian.AppendUint16(f, uint16(channels*2))
	f = binary.LittleEndian.AppendUint16(f, 16)
	out := []byte("RIFF\x00\x00\x00\x00WAVEfmt ")
	out = binary.LittleEndian.AppendUint32(out, uint32(len(f)))
	out = append(out, f...)
	out = append(out, "data"...)
	out = binary.LittleEndian.AppendUint32(out, uint32(len(data)))
	out = append(out, data...)
	binary.LittleEndian.PutUint32(out[4:], uint32(len(out)-8))
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, out[:len(out)-truncate], 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func runMeasure(t *testing.T, args ...string) (int, measureDocument, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := measureCommand(args, &stdout, &stderr)
	var doc measureDocument
	asJSON := false
	for _, a := range args {
		asJSON = asJSON || a == "--json"
	}
	if asJSON && stdout.Len() > 0 {
		dec := json.NewDecoder(bytes.NewReader(stdout.Bytes()))
		if err := dec.Decode(&doc); err != nil {
			t.Fatalf("stdout is not JSON: %v\n%s", err, stdout.String())
		}
		if dec.More() {
			t.Fatalf("stdout holds more than one JSON document:\n%s", stdout.String())
		}
	}
	return code, doc, stderr.String()
}

func TestMeasureChecksAndExitCodes(t *testing.T) {
	// A -23 dBFS stereo 1 kHz sine reads -23 LUFS; peak -23 dBFS.
	path := measureTestWAV(t, "tone.wav", 48000, 2, 5, math.Pow(10, -23.0/20), 0)
	code, doc, _ := runMeasure(t, path, "--json", "--lufs", "-23", "--true-peak-max=-20")
	if code != 0 || !doc.OK || doc.Schema != "cicada.measure.v1" || len(doc.Files) != 1 {
		t.Fatalf("code %d, doc %+v", code, doc)
	}
	if got := len(doc.Files[0].Checks); got != 2 {
		t.Fatalf("checks = %d, want 2", got)
	}
	for _, c := range doc.Files[0].Checks {
		if !c.Pass || c.Value == nil {
			t.Errorf("check %+v should pass", c)
		}
	}
	code, doc, _ = runMeasure(t, "--json", path, "--lufs", "-14", "--lufs-tolerance", "0.5")
	if code != 1 || doc.OK || doc.Files[0].Checks[0].Pass {
		t.Fatalf("a loudness miss must exit 1: code %d, %+v", code, doc.Files[0].Checks)
	}
	code, _, _ = runMeasure(t, path, "--true-peak-max", "-30")
	if code != 1 {
		t.Fatalf("a true-peak miss without --json must exit 1, got %d", code)
	}
}

func TestMeasureUsage(t *testing.T) {
	for _, args := range [][]string{{}, {"--json"}, {"a.wav", "--lufs"}, {"a.wav", "--lufs", "loud"}, {"a.wav", "--bogus"}} {
		if code, _, _ := runMeasure(t, args...); code != 2 {
			t.Errorf("args %v: code %d, want 2", args, code)
		}
	}
}

func TestMeasureMonoAndUnsupportedRate(t *testing.T) {
	mono := measureTestWAV(t, "mono.wav", 44100, 1, 2, 0.25, 0)
	code, doc, _ := runMeasure(t, mono, "--json")
	if code != 0 || doc.Files[0].Channels != 1 || doc.Files[0].SampleRate != 44100 {
		t.Fatalf("mono: code %d, %+v", code, doc.Files[0].Report)
	}
	high := measureTestWAV(t, "88.wav", 88200, 2, 1, 0.25, 0)
	code, doc, _ = runMeasure(t, "--json", high)
	if code != 1 || doc.OK || doc.Files[0].Error == nil || doc.Files[0].Error.Code != "unsupported_sample_rate" {
		t.Fatalf("88.2 kHz: code %d, %+v", code, doc.Files[0].Error)
	}
}

func TestMeasureTruncatedFileGivesOneDocument(t *testing.T) {
	cut := measureTestWAV(t, "cut.wav", 48000, 2, 1, 0.25, 500)
	good := measureTestWAV(t, "good.wav", 48000, 2, 1, 0.25, 0)
	code, doc, _ := runMeasure(t, "--json", cut, good)
	if code != 1 || doc.OK || len(doc.Files) != 2 {
		t.Fatalf("code %d, ok %v, files %d", code, doc.OK, len(doc.Files))
	}
	if doc.Files[0].Error == nil || doc.Files[0].Error.Code != "invalid_wav" || doc.Files[1].Error != nil {
		t.Fatalf("errors: %+v / %+v", doc.Files[0].Error, doc.Files[1].Error)
	}
}

func TestMeasureSilenceIsNull(t *testing.T) {
	silent := measureTestWAV(t, "silent.wav", 48000, 2, 1, 0, 0)
	var stdout bytes.Buffer
	if code := measureCommand([]string{silent, "--json"}, &stdout, &bytes.Buffer{}); code != 0 {
		t.Fatalf("code %d", code)
	}
	var raw struct {
		Files []map[string]any `json:"files"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	f := raw.Files[0]
	if f["silent"] != true {
		t.Errorf("silent = %v", f["silent"])
	}
	for _, key := range []string{"integrated_lufs", "true_peak_dbtp", "sample_peak_dbfs", "rms_dbfs", "plr_db"} {
		if v, ok := f[key]; !ok || v != nil {
			t.Errorf("%s = %v (present %v), want null", key, v, ok)
		}
	}
}

func TestMeasureTextOutput(t *testing.T) {
	path := measureTestWAV(t, "t.wav", 48000, 2, 4, 0.1, 0)
	var stdout bytes.Buffer
	if code := measureCommand([]string{path}, &stdout, &bytes.Buffer{}); code != 0 {
		t.Fatalf("code %d", code)
	}
	if !bytes.Contains(stdout.Bytes(), []byte("integrated")) {
		t.Fatalf("text output lacks integrated loudness:\n%s", stdout.String())
	}
}
