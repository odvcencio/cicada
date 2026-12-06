package smf

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// exportScore compiles a score to an SMF and writes and reads it back, as a
// file on disk would.
func exportScore(t *testing.T, source []byte) File {
	t.Helper()
	score, ds := notation.Parse(source)
	if importErrors(ds) {
		t.Fatal(ds)
	}
	p, ds := project.FromScore(score)
	if p == nil {
		t.Fatal(ds)
	}
	file, err := FromProject(p, 0)
	if err != nil {
		t.Fatal(err)
	}
	return roundTripFile(t, file)
}

func roundTripFile(t *testing.T, file File) File {
	t.Helper()
	var buffer bytes.Buffer
	if err := Encode(file, &buffer); err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(&buffer)
	if err != nil {
		t.Fatal(err)
	}
	return decoded
}

// requireImportRoundTrip exports a score, imports the file, exports the result
// and requires the two files to say the same music. It returns the imported
// source and report.
func requireImportRoundTrip(t *testing.T, source []byte) (string, ImportReport) {
	t.Helper()
	first := exportScore(t, source)
	imported, report, err := ImportSource(first, ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	second := exportScore(t, imported)
	if err := MusicalDiff(first, second); err != nil {
		t.Fatalf("%v\nimported score:\n%s", err, imported)
	}
	return string(imported), report
}

func TestImportRoundTripsTwoTempoSteps(t *testing.T) {
	source := []byte(`cicada 2
title "Steps"
tempo 120
track lead piano {}
pattern a { step = 1/4 c4 e4 g4 c5 }
scene a { lead = a }
scene b { lead = a tempo = 90 }
scene c { lead = a tempo = 140.5 }
song { a*2 b*2 c*2 }
`)
	imported, report := requireImportRoundTrip(t, source)
	if report.TempoChanges != 2 || report.Meter != "4/4" || report.SnappedTempoChanges != 0 {
		t.Fatalf("%+v", report)
	}
	for _, want := range []string{"tempo = 90.000", "tempo = 140.500", "scene midi-bar-3", "scene midi-bar-5"} {
		if !strings.Contains(imported, want) {
			t.Fatalf("imported score lacks %q:\n%s", want, imported)
		}
	}
	// The tempo returns to the first value: a scene must set it again.
	back := bytes.Replace(source, []byte("song { a*2 b*2 c*2 }"), []byte("scene d { lead = a tempo = 120 }\nsong { a*2 b*2 c*2 d*2 }"), 1)
	imported, report = requireImportRoundTrip(t, back)
	if report.TempoChanges != 3 || !strings.Contains(imported, "tempo = 120.000") {
		t.Fatalf("%+v\n%s", report, imported)
	}
}

func TestImportRoundTripsMeterWaltz(t *testing.T) {
	source, err := os.ReadFile("../examples/meter-waltz.cicada")
	if err != nil {
		t.Fatal(err)
	}
	imported, report := requireImportRoundTrip(t, source)
	if report.Meter != "3/4" || !strings.Contains(imported, "meter 3/4") {
		t.Fatalf("%+v\n%s", report, imported)
	}
}

func TestImportRoundTripsSixEight(t *testing.T) {
	source := []byte(`cicada 2
title "Barcarolle"
tempo 96
meter 6/8
track lead piano {}
pattern a { step = 1/8 c4 e4 g4 c5 g4 e4 }
scene a { lead = a }
scene b { lead = a tempo = 80 }
song { a*2 b*2 }
`)
	imported, report := requireImportRoundTrip(t, source)
	if report.Meter != "6/8" || report.TempoChanges != 1 || !strings.Contains(imported, "meter 6/8") {
		t.Fatalf("%+v\n%s", report, imported)
	}
}

func TestImportKeepsTempoStepsInLongPhrases(t *testing.T) {
	// Nineteen distinct bars need patterns of several bars. The steps at bars 9
	// and 17 must start scenes, so the phrase length drops to 8 bars.
	const bars = 19
	file := File{Format: 1, PPQ: 960, TempoMicros: 600000, Tracks: []TrackChunk{
		{Name: "tempo", EndTick: bars * 3840, Meta: []MetaEvent{tempoEvent(0, 100), tempoEvent(8*3840, 110), tempoEvent(16*3840, 90)}},
		{Name: "flute", EndTick: bars * 3840},
	}}
	for bar := range bars {
		file.Tracks[1].Notes = append(file.Tracks[1].Notes, Note{Tick: int64(bar*3840 + (bar%3)*240), Dur: 240, Note: uint8(52 + bar), Vel: uint8(80 + bar)})
	}
	source, report, err := ImportSource(file, ImportOptions{GridTicks: 240})
	if err != nil || report.TempoChanges != 2 {
		t.Fatalf("%+v: %v", report, err)
	}
	if got := tempoChangesOf(t, string(source)); len(got) != 2 || got[0].Bar != 8 || got[1].Bar != 16 {
		t.Fatalf("%v\n%s", got, source)
	}
	if again := exportScore(t, source); MusicalDiff(file, again) != nil {
		t.Fatalf("%v\n%s", MusicalDiff(file, again), source)
	}
}

func tempoChangesOf(t *testing.T, source string) []project.TempoChange {
	t.Helper()
	score, ds := notation.Parse([]byte(source))
	if importErrors(ds) {
		t.Fatal(ds)
	}
	p, ds := project.FromScore(score)
	if p == nil {
		t.Fatal(ds)
	}
	return project.SongTempoChanges(p)
}

func tempoEvent(tick int64, bpm float64) MetaEvent {
	micros := uint32(60e6/bpm + 0.5)
	return MetaEvent{Tick: tick, Type: 0x51, Data: []byte{byte(micros >> 16), byte(micros >> 8), byte(micros)}}
}

func conductorFile(meta ...MetaEvent) File {
	return File{Format: 1, PPQ: 960, TempoMicros: 500000, Tracks: []TrackChunk{
		{Name: "tempo", Meta: meta, EndTick: 3840 * 4},
		{Name: "lead", EndTick: 3840 * 4, Notes: []Note{{Note: 60, Vel: 100, Dur: 480}, {Tick: 3840 * 3, Note: 62, Vel: 100, Dur: 480}}},
	}}
}

func TestImportRefusesTempoInsideABarThenSnaps(t *testing.T) {
	file := conductorFile(tempoEvent(0, 120), tempoEvent(3840+900, 90))
	_, _, err := ImportSource(file, ImportOptions{})
	if err == nil || !strings.Contains(err.Error(), "bar 2") || !strings.Contains(err.Error(), "tick 4740") || !strings.Contains(err.Error(), "--snap-tempo") {
		t.Fatalf("want a refusal naming bar 2, tick 4740 and --snap-tempo: %v", err)
	}
	source, report, err := ImportSource(file, ImportOptions{SnapTempo: true})
	if err != nil {
		t.Fatal(err)
	}
	// Offset 900 of 3840 is nearer to the bar's start, so it moves to bar 2.
	if got := tempoChangesOf(t, string(source)); report.SnappedTempoChanges != 1 || report.TempoChanges != 1 || len(got) != 1 || got[0].Bar != 1 || got[0].BPMMilli != 90000 {
		t.Fatalf("%+v %v\n%s", report, got, source)
	}
	// Past the middle of the bar it moves to the next bar line.
	late := conductorFile(tempoEvent(0, 120), tempoEvent(3840+2900, 90))
	source, report, err = ImportSource(late, ImportOptions{SnapTempo: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := tempoChangesOf(t, string(source)); report.SnappedTempoChanges != 1 || len(got) != 1 || got[0].Bar != 2 {
		t.Fatalf("%+v %v\n%s", report, got, source)
	}
}

func TestImportRefusesATempoStepThatCannotStartAScene(t *testing.T) {
	// Twenty distinct bars need patterns of several bars. A step at bar 2 cannot
	// start a scene in a 20-bar phrase.
	file := File{Format: 1, PPQ: 960, TempoMicros: 500000, Tracks: []TrackChunk{
		{Name: "tempo", Meta: []MetaEvent{tempoEvent(3840, 90)}, EndTick: 3840 * 20},
		{Name: "lead", EndTick: 3840 * 20},
	}}
	for bar := range 20 {
		file.Tracks[1].Notes = append(file.Tracks[1].Notes, Note{Tick: int64(bar) * 3840, Note: uint8(48 + bar), Vel: 100, Dur: 480})
	}
	_, _, err := ImportSource(file, ImportOptions{})
	if err == nil || !strings.Contains(err.Error(), "bar 2") {
		t.Fatalf("want a refusal naming bar 2: %v", err)
	}
}

func TestImportRefusesAMeterChangeWithItsTick(t *testing.T) {
	file := conductorFile(MetaEvent{Type: 0x58, Data: []byte{4, 2, 24, 8}}, MetaEvent{Tick: 7680, Type: 0x58, Data: []byte{3, 2, 24, 8}})
	_, _, err := ImportSource(file, ImportOptions{})
	if err == nil || !strings.Contains(err.Error(), "tick 7680") || !strings.Contains(err.Error(), "one meter") {
		t.Fatalf("want a refusal naming tick 7680 and the one-meter rule: %v", err)
	}
	// The same signature repeated is not a change.
	same := conductorFile(MetaEvent{Type: 0x58, Data: []byte{3, 2, 24, 8}}, MetaEvent{Tick: 7680, Type: 0x58, Data: []byte{3, 2, 24, 8}})
	if _, report, err := ImportSource(same, ImportOptions{}); err != nil || report.Meter != "3/4" {
		t.Fatalf("%+v: %v", report, err)
	}
	// A signature that first appears after tick 0 changes the 4/4 before it.
	late := conductorFile(MetaEvent{Tick: 3840, Type: 0x58, Data: []byte{7, 3, 24, 8}})
	if _, _, err := ImportSource(late, ImportOptions{}); err == nil || !strings.Contains(err.Error(), "tick 3840") {
		t.Fatalf("want a refusal naming tick 3840: %v", err)
	}
}

func controllerFile() File {
	file := conductorFile()
	file.Tracks[1].Events = []ChannelEvent{
		{Tick: 0, Status: 0xb0, Data1: 7, Data2: 100},
		{Tick: 0, Status: 0xc0, Data1: 5},
	}
	return file
}

func TestImportDropsControllersOnlyWithTheFlag(t *testing.T) {
	_, _, err := ImportSource(controllerFile(), ImportOptions{})
	if err == nil || !strings.Contains(err.Error(), "--drop-controllers") || !strings.Contains(err.Error(), "1 controller") || !strings.Contains(err.Error(), "1 program") {
		t.Fatalf("want a refusal naming --drop-controllers: %v", err)
	}
	_, report, err := ImportSource(controllerFile(), ImportOptions{DropControllers: true})
	if err != nil {
		t.Fatal(err)
	}
	if report.Dropped != (DroppedEvents{Controller: 1, Program: 1}) {
		t.Fatalf("%+v", report.Dropped)
	}
	file := controllerFile()
	file.Tracks[1].Events = append(file.Tracks[1].Events,
		ChannelEvent{Tick: 10, Status: 0xe0, Data1: 0, Data2: 70},
		ChannelEvent{Tick: 20, Status: 0xe0, Data1: 1, Data2: 70},
		ChannelEvent{Tick: 30, Status: 0xd0, Data1: 50},
		ChannelEvent{Tick: 40, Status: 0xa0, Data1: 60, Data2: 50})
	_, report, err = ImportSource(file, ImportOptions{DropControllers: true})
	if err != nil || report.Dropped != (DroppedEvents{Controller: 1, Program: 1, PitchBend: 2, Pressure: 2}) {
		t.Fatalf("%+v: %v", report.Dropped, err)
	}
}

// A file Cicada wrote with CC7 and a program change imports through the encoder
// and decoder, as a file on disk would.
func TestImportDropsControllersFromAnEncodedFile(t *testing.T) {
	decoded := roundTripFile(t, controllerFile())
	if _, _, err := ImportSource(decoded, ImportOptions{}); err == nil {
		t.Fatal("controllers imported without the flag")
	}
	if _, report, err := ImportSource(decoded, ImportOptions{DropControllers: true}); err != nil || report.Dropped.Controller != 1 || report.Dropped.Program != 1 {
		t.Fatalf("%+v: %v", report.Dropped, err)
	}
}

// trackBytes frames raw event bytes as an MTrk chunk of a type 0 file.
func smfWith(events ...byte) []byte {
	out := []byte("MThd\x00\x00\x00\x06\x00\x00\x00\x01\x03\xc0MTrk")
	n := len(events)
	out = append(out, byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
	return append(out, events...)
}

func TestDecodeToleratesCommonFileDefects(t *testing.T) {
	endOfTrack := []byte{0x00, 0xff, 0x2f, 0x00}
	cases := []struct {
		name   string
		events []byte
		want   DecodeRepairs
		check  func(t *testing.T, file File)
	}{
		{"stray note-off",
			append([]byte{0x00, 0x80, 60, 0, 0x00, 0x90, 62, 100, 0x60, 0x80, 62, 0}, endOfTrack...),
			DecodeRepairs{StrayNoteOffs: 1},
			func(t *testing.T, file File) {
				if n := file.Tracks[0].Notes; len(n) != 1 || n[0].Note != 62 || n[0].Dur != 96 {
					t.Fatalf("%+v", n)
				}
			}},
		{"zero-length note",
			append([]byte{0x00, 0x99, 36, 100, 0x00, 0x89, 36, 0, 0x60, 0x99, 38, 100, 0x30, 0x89, 38, 0}, endOfTrack...),
			DecodeRepairs{ZeroLengthNotes: 1},
			func(t *testing.T, file File) {
				n := file.Tracks[0].Notes
				if len(n) != 2 || n[0].Dur != 1 || n[1].Dur != 48 {
					t.Fatalf("%+v", n)
				}
			}},
		{"missing end-of-track",
			[]byte{0x00, 0x90, 60, 100, 0x60, 0x80, 60, 0},
			DecodeRepairs{MissingEndOfTrack: 1},
			func(t *testing.T, file File) {
				if file.Tracks[0].EndTick != 96 || len(file.Tracks[0].Notes) != 1 {
					t.Fatalf("%+v", file.Tracks[0])
				}
			}},
		{"unclosed note",
			append([]byte{0x00, 0x90, 60, 100, 0x60, 0x90, 64, 100, 0x60, 0x90, 67, 100, 0x60, 0x80, 67, 0}, endOfTrack...),
			DecodeRepairs{UnclosedNotes: 2},
			func(t *testing.T, file File) {
				// Notes 60 and 64 end with the track at tick 288.
				got := map[uint8]int64{}
				for _, n := range file.Tracks[0].Notes {
					got[n.Note] = n.Dur
				}
				if len(got) != 3 || got[60] != 288 || got[64] != 192 || got[67] != 96 {
					t.Fatalf("%v", got)
				}
			}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			file, repairs, err := DecodeCounted(bytes.NewReader(smfWith(c.events...)))
			if err != nil {
				t.Fatal(err)
			}
			if repairs != c.want {
				t.Fatalf("repairs %+v, want %+v", repairs, c.want)
			}
			c.check(t, file)
			// Decode stays strict: verify-midi must catch each defect.
			if _, err := Decode(bytes.NewReader(smfWith(c.events...))); err == nil {
				t.Fatal("strict Decode accepted a defective file")
			}
		})
	}
	// A clean file reports no repair.
	clean := append([]byte{0x00, 0x90, 60, 100, 0x60, 0x80, 60, 0}, endOfTrack...)
	if _, repairs, err := DecodeCounted(bytes.NewReader(smfWith(clean...))); err != nil || repairs.Any() {
		t.Fatalf("%+v: %v", repairs, err)
	}
}

// TestDecodeStaysStrictForVerification: verify-midi and compare-midi use
// Decode to check Cicada's own exports, so the cases DecodeCounted repairs
// are still errors there.
func TestDecodeStaysStrictForVerification(t *testing.T) {
	// One track: a note-off with no note-on, then end-of-track.
	track := []byte{0x00, 0x80, 0x3c, 0x40, 0x00, 0xff, 0x2f, 0x00}
	data := append([]byte("MThd\x00\x00\x00\x06\x00\x00\x00\x01\x03\xc0MTrk"), byte(len(track)>>24), byte(len(track)>>16), byte(len(track)>>8), byte(len(track)))
	data = append(data, track...)
	if _, err := Decode(bytes.NewReader(data)); err == nil || !strings.Contains(err.Error(), "note-off without note-on") {
		t.Fatalf("Decode accepted a stray note-off: %v", err)
	}
	_, repairs, err := DecodeCounted(bytes.NewReader(data))
	if err != nil || repairs.StrayNoteOffs != 1 {
		t.Fatalf("DecodeCounted: %v %+v", err, repairs)
	}
}

// TestImportFirstTempoAfterTickZeroIsAChange decodes real SMF bytes with no
// tempo event at tick 0 and one 90 BPM event at bar 2. Until then the file
// plays at the SMF default of 120 BPM.
func TestImportFirstTempoAfterTickZeroIsAChange(t *testing.T) {
	var track bytes.Buffer
	// delta 0: note on C4, delta 480: note off
	track.Write([]byte{0x00, 0x90, 60, 100, 0x83, 0x60, 0x80, 60, 0})
	// delta to tick 3840 from tick 480 is 3360 (0x9A 0x20): tempo 666667 us.
	track.Write([]byte{0x9A, 0x20, 0xff, 0x51, 0x03, 0x0A, 0x2C, 0x2B})
	// note on at tick 3840 for 480 ticks, then end of track.
	track.Write([]byte{0x00, 0x90, 62, 100, 0x83, 0x60, 0x80, 62, 0, 0x00, 0xff, 0x2f, 0x00})
	var data bytes.Buffer
	data.WriteString("MThd")
	data.Write([]byte{0, 0, 0, 6, 0, 0, 0, 1, 0x03, 0xC0})
	data.WriteString("MTrk")
	n := track.Len()
	data.Write([]byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)})
	data.Write(track.Bytes())
	file, err := Decode(&data)
	if err != nil {
		t.Fatal(err)
	}
	source, report, err := ImportSource(file, ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(source), "tempo = 120.000") && !strings.Contains(string(source), "tempo 120.000") {
		t.Fatalf("bar 1 should start at 120 BPM:\n%s", source)
	}
	got := tempoChangesOf(t, string(source))
	if report.TempoChanges != 1 || len(got) != 1 || got[0].Bar != 1 || got[0].BPMMilli != 90000 {
		t.Fatalf("%+v %v\n%s", report, got, source)
	}
}
