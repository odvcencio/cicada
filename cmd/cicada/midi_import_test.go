package main

import (
	"encoding/json"
	"io"
	"m31labs.dev/cicada/smf"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMIDIImportWritesValidScoreAndPreservesExistingOutput(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "idea.mid")
	output := filepath.Join(dir, "idea.cicada")
	f, err := os.Create(input)
	if err != nil {
		t.Fatal(err)
	}
	if err := smf.Encode(smf.File{PPQ: 960, TempoMicros: 500000, Tracks: []smf.TrackChunk{{Notes: []smf.Note{{Tick: 0, Dur: 176, Note: 60, Vel: 64}, {Tick: 320, Dur: 176, Note: 64, Vel: 100}}}}}, f); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := importMIDICommand([]string{input, "-o", output}); err != nil {
		t.Fatal(err)
	}
	if _, err := loadProject(output); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if err := importMIDICommand([]string{input, "-o", output}); err == nil {
		t.Fatal("existing score replaced")
	}
	after, _ := os.ReadFile(output)
	if string(before) != string(after) {
		t.Fatal("existing score changed")
	}
}

func writeTestMIDI(t *testing.T, name string, file smf.File) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if err := smf.Encode(file, out); err != nil {
		t.Fatal(err)
	}
	return path
}

// importReport runs import-midi with --report and returns the JSON report it
// writes to standard error.
func importReport(t *testing.T, args ...string) (map[string]any, error) {
	t.Helper()
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stderr
	os.Stderr = write
	runErr := importMIDICommand(append(args, "--report"))
	os.Stderr = saved
	write.Close()
	data, _ := io.ReadAll(read)
	var report map[string]any
	if runErr == nil {
		if err := json.Unmarshal(data, &report); err != nil {
			t.Fatalf("%v: %s", err, data)
		}
	}
	return report, runErr
}

func midiWithTempo(micros uint32, tick int64) smf.File {
	meta := []smf.MetaEvent{{Type: 0x51, Data: []byte{0x07, 0xa1, 0x20}}, {Tick: tick, Type: 0x51, Data: []byte{byte(micros >> 16), byte(micros >> 8), byte(micros)}}}
	return smf.File{Format: 1, PPQ: 960, TempoMicros: 500000, Tracks: []smf.TrackChunk{
		{Name: "tempo", Meta: meta, EndTick: 3840 * 3},
		{Name: "lead", EndTick: 3840 * 3, Notes: []smf.Note{{Note: 60, Vel: 100, Dur: 480}, {Tick: 3840 * 2, Note: 62, Vel: 100, Dur: 480}}},
	}}
}

func TestMIDIImportDropControllersFlag(t *testing.T) {
	file := midiWithTempo(500000, 0)
	file.Tracks[1].Events = []smf.ChannelEvent{{Status: 0xb0, Data1: 7, Data2: 100}, {Status: 0xc0, Data1: 5}}
	input := writeTestMIDI(t, "cc.mid", file)
	out := filepath.Join(t.TempDir(), "cc.cicada")
	err := importMIDICommand([]string{input, "-o", out})
	if err == nil || !strings.Contains(err.Error(), "--drop-controllers") {
		t.Fatalf("want a refusal that names the flag: %v", err)
	}
	report, err := importReport(t, input, "-o", out, "--drop-controllers")
	if err != nil {
		t.Fatal(err)
	}
	dropped, _ := report["dropped"].(map[string]any)
	if dropped["controller"] != float64(1) || dropped["program"] != float64(1) || dropped["pitch_bend"] != float64(0) {
		t.Fatalf("dropped: %v", report["dropped"])
	}
	if _, err := loadProject(out); err != nil {
		t.Fatal(err)
	}
}

func TestMIDIImportSnapTempoFlag(t *testing.T) {
	input := writeTestMIDI(t, "tempo.mid", midiWithTempo(666667, 3840+900))
	out := filepath.Join(t.TempDir(), "tempo.cicada")
	err := importMIDICommand([]string{input, "-o", out})
	if err == nil || !strings.Contains(err.Error(), "bar 2") || !strings.Contains(err.Error(), "--snap-tempo") {
		t.Fatalf("want a refusal naming bar 2 and --snap-tempo: %v", err)
	}
	report, err := importReport(t, input, "-o", out, "--snap-tempo")
	if err != nil {
		t.Fatal(err)
	}
	if report["snapped_tempo_changes"] != float64(1) || report["tempo_changes"] != float64(1) {
		t.Fatalf("report: %v", report)
	}
	if _, err := loadProject(out); err != nil {
		t.Fatal(err)
	}
}

func TestMIDIImportReportsDecoderRepairs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "drums.mid")
	// A type 0 file: a stray note-off, then a note that never ends, and no
	// end-of-track event.
	data := []byte("MThd\x00\x00\x00\x06\x00\x00\x00\x01\x03\xc0MTrk\x00\x00\x00\x0d" +
		"\x00\x80\x3c\x00" + "\x00\x90\x3e\x64" + "\x83\x00\x90\x40\x64")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	report, err := importReport(t, path, "-o", filepath.Join(t.TempDir(), "x.cicada"), "--quantize", "1/4")
	if err != nil {
		t.Fatal(err)
	}
	repairs, _ := report["decoder_repairs"].(map[string]any)
	if repairs["stray_note_offs"] != float64(1) || repairs["unclosed_notes"] != float64(2) || repairs["missing_end_of_track"] != float64(1) {
		t.Fatalf("repairs: %v", report["decoder_repairs"])
	}
}
