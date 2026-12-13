package smf

import (
	"bytes"
	"math"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

func parseAndCompilePlayed(t *testing.T, source []byte) *project.Project {
	t.Helper()
	score, ds := notation.Parse(source)
	if score == nil || importErrors(ds) {
		t.Fatalf("parse failed: %+v\n%s", ds, source)
	}
	p, ds := project.FromScore(score)
	if p == nil || importErrors(ds) {
		t.Fatalf("project compile failed: %+v\n%s", ds, source)
	}
	cfg, err := project.CompileEngine(p, 48000, 128)
	if err != nil {
		t.Fatalf("CompileEngine failed: %v\n%s", err, source)
	}
	if _, err := engine.New(cfg); err != nil {
		t.Fatalf("engine.New failed: %v\n%s", err, source)
	}
	return p
}

func TestPlayedImportRoundTripsExpressivePerformanceAndVibrato(t *testing.T) {
	src := []byte(`cicada 2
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
	p := parseAndCompilePlayed(t, src)
	exported, err := FromProject(p, 0)
	if err != nil {
		t.Fatal(err)
	}
	var wire bytes.Buffer
	if err := Encode(exported, &wire); err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(bytes.NewReader(wire.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	// Default grid mode still refuses controllers cleanly.
	if _, _, err := ImportSource(decoded, ImportOptions{}); err == nil {
		t.Fatal("default grid mode unexpectedly accepted MPE controllers")
	}
	// Cannot combine played timing with --quantize.
	if _, _, err := ImportSource(decoded, ImportOptions{Timing: "played", GridTicks: 240}); err == nil {
		t.Fatal("expected error when combining played timing with GridTicks")
	}

	imported, report, err := ImportSource(decoded, ImportOptions{Timing: "played"})
	if err != nil {
		t.Fatalf("played import failed: %v", err)
	}
	if report.Timing != "played" || report.PreservedGestures == 0 || report.PreservedGroups == 0 || report.KeySignature != "d minor" || report.Markers != 1 {
		t.Fatalf("unexpected report: %+v\n%s", report, imported)
	}
	p2 := parseAndCompilePlayed(t, imported)
	if p2.Key.Root != 2 || p2.Key.Scale != "minor" {
		t.Fatalf("key mismatch: %+v", p2.Key)
	}
	if p2.Arrange == nil || len(p2.Arrange.Markers) != 1 || p2.Arrange.Markers[0].AtTick != 3840 {
		t.Fatalf("marker mismatch: %+v", p2.Arrange)
	}
	var foundVibrato, foundChordMicro, foundGroup bool
	for _, pat := range p2.Patterns {
		if pat.Performance == nil {
			continue
		}
		if len(pat.Performance.Groups) > 0 {
			foundGroup = true
		}
		for _, n := range pat.Performance.Notes {
			if n.Tick == 17 && n.EndTick-n.Tick == 4090 {
				foundChordMicro = true
			}
			for _, ex := range pat.Performance.Kernel().Notes {
				for _, pt := range ex.Expressions {
					if pt.Params.VibratoDepthCents > 20 && pt.Params.VibratoRateHz > 2 {
						foundVibrato = true
					}
				}
			}
			_ = n
		}
	}
	if !foundGroup || !foundChordMicro || !foundVibrato {
		t.Fatalf("missing expressive content (group=%v micro=%v vib=%v):\n%s", foundGroup, foundChordMicro, foundVibrato, imported)
	}
}

func TestPlayedImportStepGridExpressionRoundTrip(t *testing.T) {
	src := []byte(`cicada 2
tempo 120
instrument synth { voice poly { out = sine(pitch) * env(gate, 200ms) * velocity * (0.2 + pressure*0.2 + timbre*0.2) } }
track lead synth {}
pattern take { [c4 e4] - - .
  bend: 100ct -50ct 25ct .
  pressure: 0.25 0.5 0.75 .
  timbre: 0.75 0.4 0.6 .
}
scene main { lead=take }
song { main }
`)
	p := parseAndCompilePlayed(t, src)
	exported, err := FromProject(p, 1)
	if err != nil {
		t.Fatal(err)
	}
	var wire bytes.Buffer
	if err := Encode(exported, &wire); err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(bytes.NewReader(wire.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	imported, report, err := ImportSource(decoded, ImportOptions{Timing: "played"})
	if err != nil {
		t.Fatal(err)
	}
	if report.PreservedGestures == 0 {
		t.Fatalf("step-grid expression not preserved on re-import: %+v\n%s", report, imported)
	}
	parseAndCompilePlayed(t, imported)
}

func TestPlayedImportSustainPedalFreezesMPEMember(t *testing.T) {
	// Channel 0 MPE Lower zone, note on ch 1 at tick 0 released at tick 240 while
	// CC64 sustain down, member bend after release must freeze, CC64 up at tick 960.
	file := File{
		Format: 1,
		PPQ:    960,
		Tracks: []TrackChunk{{
			Name:    "MPE Keys",
			EndTick: 1920,
			Notes: []Note{
				{Tick: 0, Dur: 240, Note: 60, Vel: 100, Chan: 1},
			},
			Events: []ChannelEvent{
				{Tick: 0, Status: 0xb0, Data1: 101, Data2: 0},
				{Tick: 0, Status: 0xb0, Data1: 100, Data2: 6},
				{Tick: 0, Status: 0xb0, Data1: 6, Data2: 15},
				{Tick: 0, Status: 0xb0, Data1: 64, Data2: 127}, // pedal down
				{Tick: 120, Status: 0xe1, Data1: 0, Data2: 66}, // ~+150ct while held
				{Tick: 500, Status: 0xe1, Data1: 127, Data2: 127}, // after key release: must be frozen!
				{Tick: 960, Status: 0xb0, Data1: 64, Data2: 0}, // pedal up -> note ends at 960
			},
		}},
	}
	imported, report, err := ImportSource(file, ImportOptions{Timing: "played"})
	if err != nil {
		t.Fatal(err)
	}
	if report.SustainedNotes != 1 {
		t.Fatalf("expected 1 sustained note, got %+v", report)
	}
	p := parseAndCompilePlayed(t, imported)
	note := p.Patterns[0].Performance.Notes[0]
	if note.EndTick != 960 {
		t.Fatalf("expected note extended by sustain to 960, got %d", note.EndTick)
	}
	for _, ex := range note.Expressions {
		if ex.Tick > 240 {
			t.Fatalf("released MPE member accepted post-release expression at tick %d", ex.Tick)
		}
	}
}

func TestPlayedImportPolyAftertouchRapidRetriggersAndGraceNotes(t *testing.T) {
	file := File{
		Format: 0,
		PPQ:    960,
		Tracks: []TrackChunk{{
			Name:    "Lead",
			EndTick: 3840,
			Notes: []Note{
				{Tick: 0, Dur: 30, Note: 60, Vel: 65, Chan: 0},   // grace note / fast flam
				{Tick: 20, Dur: 480, Note: 60, Vel: 110, Chan: 0}, // overlaps by 10 ticks -> truncates grace note to 20, preserves retrigger!
				{Tick: 480, Dur: 480, Note: 64, Vel: 100, Chan: 0},
			},
			Events: []ChannelEvent{
				{Tick: 120, Status: 0xa0, Data1: 60, Data2: 96},
				{Tick: 600, Status: 0xa0, Data1: 64, Data2: 112},
			},
		}},
	}
	imported, report, err := ImportSource(file, ImportOptions{Timing: "played"})
	if err != nil {
		t.Fatal(err)
	}
	if report.Tracks != 1 || report.Notes != 3 || report.PreservedGestures < 2 {
		t.Fatalf("unexpected report: %+v\n%s", report, imported)
	}
	p := parseAndCompilePlayed(t, imported)
	if len(p.Patterns[0].Performance.Notes) != 3 {
		t.Fatalf("expected all 3 retriggers on 1 track, got %+v", p.Patterns[0].Performance.Notes)
	}
}

func TestPlayedImportDrumFlamsAndGMAliases(t *testing.T) {
	file := File{
		Format: 0,
		PPQ:    960,
		Tracks: []TrackChunk{{
			Name:    "Kit",
			EndTick: 3840,
			Notes: []Note{
				{Tick: 0, Dur: 60, Note: 35, Vel: 80, Chan: 9},   // acoustic bass drum alias
				{Tick: 15, Dur: 60, Note: 36, Vel: 127, Chan: 9}, // bd flam (2 hits in 1 step)
				{Tick: 480, Dur: 60, Note: 40, Vel: 100, Chan: 9}, // electric snare alias
				{Tick: 960, Dur: 60, Note: 43, Vel: 95, Chan: 9},  // high floor tom -> lt
				{Tick: 1440, Dur: 60, Note: 51, Vel: 90, Chan: 9}, // ride 1 -> cy
				{Tick: 1920, Dur: 60, Note: 57, Vel: 105, Chan: 9}, // crash 2 -> cy
			},
		}},
	}
	imported, report, err := ImportSource(file, ImportOptions{Timing: "played"})
	if err != nil {
		t.Fatal(err)
	}
	if report.MergedHits != 0 || !strings.Contains(string(imported), "*2") {
		t.Fatalf("expected drum flam emitted as *2 ratchet without merge, got %+v\n%s", report, imported)
	}
	parseAndCompilePlayed(t, imported)
}

func TestPlayedImportMPESpillChunksAndExtendedRangeAndDropControllers(t *testing.T) {
	// 88-key top note 108 on piano + extended synth note 15 + MPESpill chunk re-merge
	// + unrecognized CC7 refused unless DropControllers is true.
	notes := make([]Note, 17)
	for i := range notes {
		notes[i] = Note{Tick: 0, Dur: 480, Note: uint8(48 + i), Vel: 100, Gesture: &NoteGesture{Points: []seq.PerformedExpression{{Tick: 0, Params: seq.Expression{Set: true, PitchCents: 100, Timbre: 0.5}}}}}
	}
	file := File{
		Format: 1,
		PPQ:    960,
		Tracks: []TrackChunk{
			{Name: "TopPiano", EndTick: 3840, Notes: []Note{{Tick: 0, Dur: 480, Note: 108, Vel: 100}}}, // C8 on 88-key piano!
			{Name: "SubSynth", EndTick: 3840, Notes: []Note{{Tick: 0, Dur: 480, Note: 15, Vel: 100}}},  // D#0 -> imported-synth
			{Name: "MPEPad", EndTick: 3840, Notes: notes},
		},
	}
	prepared, err := prepareGestureMIDI(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(prepared.Tracks) < 4 {
		t.Fatalf("expected MPE spill track, got %d tracks", len(prepared.Tracks))
	}
	// Inject an unrecognized CC7 to test DropControllers enforcement alongside MPE.
	prepared.Tracks[0].Events = append(prepared.Tracks[0].Events, ChannelEvent{Tick: 60, Status: 0xb0, Data1: 7, Data2: 100})
	if _, _, err := ImportSource(prepared, ImportOptions{Timing: "played"}); err == nil || !strings.Contains(err.Error(), "--drop-controllers") {
		t.Fatalf("expected refusal naming --drop-controllers, got %v", err)
	}
	imported, report, err := ImportSource(prepared, ImportOptions{Timing: "played", DropControllers: true})
	if err != nil {
		t.Fatal(err)
	}
	if report.Dropped.Controller != 1 || report.Tracks != 3 || report.PreservedGestures != 17 {
		t.Fatalf("unexpected report (spill chunks should merge back to 1 track!): %+v\n%s", report, imported)
	}
	parseAndCompilePlayed(t, imported)

	// Verify grid mode also accepts MIDI 96..108 and 15 (using imported-synth for 15 and piano for 108).
	gridSrc, _, err := ImportSource(File{
		Format: 1,
		PPQ:    960,
		Tracks: []TrackChunk{
			{Name: "TopPiano", EndTick: 3840, Notes: []Note{{Tick: 0, Dur: 480, Note: 108, Vel: 100}}},
			{Name: "SubSynth", EndTick: 3840, Notes: []Note{{Tick: 0, Dur: 480, Note: 15, Vel: 100}}},
		},
	}, ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(gridSrc), "track toppiano piano") || !strings.Contains(string(gridSrc), "track subsynth imported-synth") {
		t.Fatalf("unexpected track voices in grid mode:\n%s", gridSrc)
	}
	parseAndCompilePlayed(t, gridSrc)

	// Verify dense MPE curve stays within the engine controller event ceiling (256/window).
	var denseEvents []ChannelEvent
	for tick := int64(0); tick < 100; tick++ {
		val := byte((tick * 7) % 127)
		denseEvents = append(denseEvents, ChannelEvent{Tick: tick * 34, Status: 0xb0 | 1, Data1: 74, Data2: val})
		denseEvents = append(denseEvents, ChannelEvent{Tick: tick*34 + 17, Status: 0xd0 | 1, Data1: val})
		denseEvents = append(denseEvents, ChannelEvent{Tick: tick*34 + 25, Status: 0xe0 | 1, Data1: val, Data2: 64})
	}
	dense := File{Format: 1, PPQ: 32640, Tracks: []TrackChunk{{
		Name: "Dense", EndTick: 3840 * 34,
		Notes:  []Note{{Tick: 0, Dur: 3840 * 34, Note: 60, Vel: 100, Chan: 1}},
		Events: append([]ChannelEvent{{Tick: 0, Status: 0xb0, Data1: 101, Data2: 0}, {Tick: 0, Status: 0xb0, Data1: 100, Data2: 6}, {Tick: 0, Status: 0xb0, Data1: 6, Data2: 15}}, denseEvents...),
	}}}
	denseSrc, _, err := ImportSource(dense, ImportOptions{Timing: "played"})
	if err != nil {
		t.Fatalf("dense curve import failed: %v", err)
	}
	parseAndCompilePlayed(t, denseSrc)
	_ = math.Abs(0)
}
