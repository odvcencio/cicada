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

// writeExpressiveTestMIDI exports an expressive performance score (per-note
// and shared gestures, microtimed onsets) to a Cicada MPE MIDI file.
func writeExpressiveTestMIDI(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	scorePath := filepath.Join(dir, "perf.cicada")
	source := []byte(`cicada 2
title "Expressive Round Trip"
tempo 124
key d minor
instrument lead { voice poly { out = sine(pitch) * env(gate, 250ms) * velocity * (0.2 + pressure*0.2 + timbre*0.2) } }
track keys lead {}
pattern phrase performance length=7680ticks {
  gesture-group swell {
    gesture at=0ticks bend=0ct pressure=0 timbre=0.5;
    gesture at=1400ticks bend=75ct pressure=0.65 timbre=0.8;
    gesture at=5000ticks bend=0ct pressure=0.4 timbre=0.5;
  }
  note 60 at=17ticks length=4090ticks velocity=91 group=swell {
    gesture at=0ticks bend=100ct pressure=0.3 timbre=0.75;
    gesture at=900ticks bend=-120ct pressure=0.8 timbre=0.25;
  }
  note 64 at=19ticks length=2000ticks velocity=103 {
    gesture at=0ticks bend=0ct pressure=0.4 timbre=0.5 vibrato=80ct rate=5Hz;
  }
  note 67 at=23ticks length=1500ticks velocity=77;
  note 71 at=29ticks length=1500ticks velocity=88;
  note 74 at=37ticks length=1500ticks velocity=95;
}
arrange {
  place main keys phrase { at=0ticks length=7680ticks }
  marker chorus { at=3840ticks }
}
`)
	if err := os.WriteFile(scorePath, source, 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := loadProject(scorePath)
	if err != nil {
		t.Fatal(err)
	}
	midPath := filepath.Join(dir, "perf.mid")
	if err := midiFile(p, midiOptions{output: midPath}); err != nil {
		t.Fatal(err)
	}
	return midPath
}

func TestPlayedTimingImportAndVerifyMPE(t *testing.T) {
	midPath := writeExpressiveTestMIDI(t)
	// Without --ppq, a 32640 PPQ MPE gesture export verifies...
	if err := verifyMIDICommand([]string{midPath}); err != nil {
		t.Fatalf("verify-midi without --ppq rejected MPE export: %v", err)
	}
	// ...but an explicit --ppq 960 must still fail on that file.
	if err := verifyMIDICommand([]string{midPath, "--ppq", "960"}); err == nil {
		t.Fatal("verify-midi with explicit --ppq 960 unexpectedly accepted 32640 MPE file")
	}
	out := filepath.Join(t.TempDir(), "played.cicada")
	if err := importMIDICommand([]string{midPath, "-o", out, "--timing", "played"}); err != nil {
		t.Fatal(err)
	}
	p, err := loadProject(out)
	if err != nil {
		t.Fatal(err)
	}
	foundGesture := false
	for _, pattern := range p.Patterns {
		if pattern.Performance == nil {
			continue
		}
		if len(pattern.Performance.Groups) > 0 {
			foundGesture = true
		}
		for _, note := range pattern.Performance.Notes {
			if len(note.Expressions) > 0 {
				foundGesture = true
			}
		}
	}
	if !foundGesture {
		data, _ := os.ReadFile(out)
		t.Fatalf("played import did not preserve gestures:\n%s", data)
	}
}

func TestPlayedTimingReportAndQuantizeRefusal(t *testing.T) {
	input := writeExpressiveTestMIDI(t)
	out := filepath.Join(t.TempDir(), "played.cicada")
	report, err := importReport(t, input, "-o", out, "--timing", "played")
	if err != nil {
		t.Fatal(err)
	}
	if report["timing"] != "played" {
		t.Fatalf("timing: %v", report["timing"])
	}
	gestures, _ := report["preserved_gestures"].(float64)
	if gestures <= 0 {
		t.Fatalf("preserved_gestures: %v", report["preserved_gestures"])
	}
	if _, err := loadProject(out); err != nil {
		t.Fatal(err)
	}
	quantizedOut := filepath.Join(t.TempDir(), "quantized.cicada")
	if _, err := importReport(t, input, "-o", quantizedOut, "--timing", "played", "--quantize", "1/16"); err == nil {
		t.Fatal("--timing played with --quantize unexpectedly accepted")
	}
}
