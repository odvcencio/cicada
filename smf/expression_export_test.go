package smf

import (
	"bytes"
	"math"
	"testing"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/project"
)

func mustPackStep(t *testing.T, s seq.Step) uint32 {
	t.Helper()
	v, err := seq.PackStep(s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// stepPattern builds a 4-step, 480-tick grid pattern: onset, tie, tie, rest.
func stepPattern(t *testing.T) *seq.Pattern {
	t.Helper()
	p := &seq.Pattern{Len: 4, StepTicks: 480, GatePercent: 100}
	p.Expression = new([64]seq.Expression)
	p.Steps[0] = mustPackStep(t, seq.Step{Note: 60, Gate: true, Ratchet: 1, Probability: 100})
	p.Steps[1] = mustPackStep(t, seq.Step{Gate: true, Tie: true, Ratchet: 1, Probability: 100})
	p.Steps[2] = mustPackStep(t, seq.Step{Gate: true, Tie: true, Ratchet: 1, Probability: 100})
	p.Steps[3] = mustPackStep(t, seq.Step{Ratchet: 1, Probability: 100})
	return p
}

func TestExpressionHasContent(t *testing.T) {
	neutral := seq.Expression{Set: true, Timbre: 0.5}
	if expressionHasContent(neutral) {
		t.Fatal("neutral expression reported as content")
	}
	if expressionHasContent(seq.Expression{Set: false, PitchCents: 100, Pressure: 1, Timbre: 0}) {
		t.Fatal("unset expression reported as content")
	}
	// Vibrato depth without a rate is not audible content.
	if expressionHasContent(seq.Expression{Set: true, Timbre: 0.5, VibratoDepthCents: 50}) {
		t.Fatal("rate-less vibrato reported as content")
	}
	for _, e := range []seq.Expression{
		{Set: true, Timbre: 0.5, PitchCents: 1},
		{Set: true, Timbre: 0.5, PitchCents: -1},
		{Set: true, Timbre: 0.5, Pressure: 0.01},
		{Set: true, Timbre: 0.49},
		{Set: true, Timbre: 0.5, VibratoDepthCents: 1, VibratoRateHz: 5},
	} {
		if !expressionHasContent(e) {
			t.Fatalf("content missed: %+v", e)
		}
	}
}

func TestStepGridOnsetAndTiedExpression(t *testing.T) {
	p := stepPattern(t)
	p.Expression[0] = seq.Expression{Set: true, PitchCents: 100, Pressure: 0.25, Timbre: 0.75, VibratoRateHz: 5}
	p.Expression[1] = seq.Expression{Set: true, PitchCents: -50, Pressure: 0.5, Timbre: 0.4, VibratoRateHz: 5}
	p.Expression[2] = seq.Expression{Set: true, PitchCents: 25, Pressure: 0.75, Timbre: 0.6, VibratoRateHz: 5}
	var track TrackChunk
	var held heldNote
	for step := int64(0); step < 3; step++ {
		appendStep(&track, p, step, 0, 0, 0, 0, false, 0, &held)
	}
	if len(track.Notes) != 1 {
		t.Fatalf("tied steps retriggered: %+v", track.Notes)
	}
	note := track.Notes[0]
	if note.Tick != 0 || note.Dur != 1440 {
		t.Fatalf("tied duration: %+v", note)
	}
	if note.Gesture == nil || len(note.Gesture.Points) != 3 {
		t.Fatalf("gesture points: %+v", note.Gesture)
	}
	want := []seq.PerformedExpression{
		{Tick: 0, Params: p.Expression[0]},
		{Tick: 480, Params: p.Expression[1]},
		{Tick: 960, Params: p.Expression[2]},
	}
	for i, w := range want {
		if note.Gesture.Points[i] != w {
			t.Fatalf("point %d: got %+v want %+v", i, note.Gesture.Points[i], w)
		}
	}
}

func TestStepGridNeutralOnsetStaysNotelessAndNeutralTieResets(t *testing.T) {
	p := stepPattern(t)
	neutral := seq.Expression{Set: true, Timbre: 0.5, VibratoRateHz: 5}
	p.Expression[0] = neutral
	p.Expression[1] = neutral
	var track TrackChunk
	var held heldNote
	appendStep(&track, p, 0, 0, 0, 0, 0, false, 0, &held)
	appendStep(&track, p, 1, 0, 0, 0, 0, false, 0, &held)
	if len(track.Notes) != 1 || track.Notes[0].Gesture != nil {
		t.Fatalf("neutral step-grid expression created a gesture: %+v", track.Notes)
	}

	// An expressive onset followed by a neutral tied step keeps a reset point.
	p.Expression[0] = seq.Expression{Set: true, PitchCents: 100, Timbre: 0.5, VibratoRateHz: 5}
	track, held = TrackChunk{}, heldNote{}
	appendStep(&track, p, 0, 0, 0, 0, 0, false, 0, &held)
	appendStep(&track, p, 1, 0, 0, 0, 0, false, 0, &held)
	g := track.Notes[0].Gesture
	if g == nil || len(g.Points) != 2 || g.Points[1].Tick != 480 || g.Points[1].Params != neutral {
		t.Fatalf("neutral tie did not reset expressive onset: %+v", g)
	}
}

func TestStepGridTiedStepCreatesGestureFromNeutralOnsetWhenTiedHasContent(t *testing.T) {
	p := stepPattern(t)
	p.Expression[0] = seq.Expression{Set: true, Timbre: 0.5, VibratoRateHz: 5}
	p.Expression[1] = seq.Expression{Set: true, PitchCents: -75, Pressure: 0.5, Timbre: 0.5, VibratoRateHz: 5}
	var track TrackChunk
	var held heldNote
	appendStep(&track, p, 0, 0, 0, 0, 0, false, 0, &held)
	appendStep(&track, p, 1, 0, 0, 0, 0, false, 0, &held)
	g := track.Notes[0].Gesture
	if g == nil || len(g.Points) != 2 {
		t.Fatalf("tied content did not create gesture: %+v", g)
	}
	if g.Points[0].Tick != 0 || g.Points[0].Params != (seq.Expression{Set: true, Timbre: 0.5}) {
		t.Fatalf("synthetic onset point: %+v", g.Points[0])
	}
	if g.Points[1].Tick != 480 || g.Points[1].Params != p.Expression[1] {
		t.Fatalf("tied point: %+v", g.Points[1])
	}
}

func TestStepGridChordGesturesDoNotSharePoints(t *testing.T) {
	p := stepPattern(t)
	p.Chords[0] = seq.ChordStep{Notes: [4]uint8{60, 64, 67}, Count: 3}
	p.Expression[0] = seq.Expression{Set: true, PitchCents: 100, Pressure: 0.25, Timbre: 0.75, VibratoRateHz: 5}
	p.Expression[1] = seq.Expression{Set: true, PitchCents: -50, Pressure: 0.5, Timbre: 0.4, VibratoRateHz: 5}
	var track TrackChunk
	var held heldNote
	appendStep(&track, p, 0, 0, 0, 0, 0, false, 0, &held)
	appendStep(&track, p, 1, 0, 0, 0, 0, false, 0, &held)
	if len(track.Notes) != 3 {
		t.Fatalf("chord notes: %+v", track.Notes)
	}
	for i := range track.Notes {
		g := track.Notes[i].Gesture
		if g == nil || len(g.Points) != 2 || g.Points[1].Tick != 480 {
			t.Fatalf("chord note %d gesture: %+v", i, g)
		}
		for j := i + 1; j < len(track.Notes); j++ {
			if track.Notes[i].Gesture == track.Notes[j].Gesture ||
				&track.Notes[i].Gesture.Points[0] == &track.Notes[j].Gesture.Points[0] {
				t.Fatalf("chord notes %d and %d share gesture storage", i, j)
			}
		}
	}
	// Mutating one chord note's points must not leak into the others.
	track.Notes[0].Gesture.Points[0].Params.PitchCents = 999
	track.Notes[0].Gesture.Points = append(track.Notes[0].Gesture.Points,
		seq.PerformedExpression{Tick: 100, Params: seq.Expression{Set: true, Timbre: 0.5}})
	if track.Notes[1].Gesture.Points[0].Params.PitchCents == 999 || len(track.Notes[1].Gesture.Points) != 2 {
		t.Fatalf("chord gesture aliasing leaked: %+v", track.Notes[1].Gesture)
	}
}

func TestCloseAtTrimsGesturePointsBeyondDuration(t *testing.T) {
	mk := func(group int) (*TrackChunk, *heldNote) {
		track := &TrackChunk{Notes: []Note{{Tick: 0, Dur: 1000, Note: 60, Vel: 100,
			Gesture: &NoteGesture{Group: group, Points: []seq.PerformedExpression{
				{Tick: 0, Params: seq.Expression{Set: true, Timbre: 0.5}},
				{Tick: 500, Params: seq.Expression{Set: true, PitchCents: 50, Timbre: 0.5}},
				{Tick: 900, Params: seq.Expression{Set: true, PitchCents: 100, Timbre: 0.5}},
			}}}}}
		return track, &heldNote{index: 0, count: 1, valid: true}
	}
	track, held := mk(0)
	closeAt(track, held, 700)
	if track.Notes[0].Dur != 700 || len(track.Notes[0].Gesture.Points) != 2 {
		t.Fatalf("closeAt trim: %+v", track.Notes[0])
	}
	// A grouped (shared-lane) point exactly at the end is retained; an
	// ungrouped one at the end is dropped.
	track, held = mk(1)
	closeAt(track, held, 500)
	if track.Notes[0].Dur != 500 || len(track.Notes[0].Gesture.Points) != 2 {
		t.Fatalf("grouped endpoint point lost: %+v", track.Notes[0].Gesture)
	}
	track, held = mk(0)
	closeAt(track, held, 500)
	if len(track.Notes[0].Gesture.Points) != 1 {
		t.Fatalf("ungrouped endpoint point kept: %+v", track.Notes[0].Gesture)
	}
}

func TestAppendPlacementPatternTrimsGesturePointsBeyondClampedDuration(t *testing.T) {
	p := stepPattern(t)
	p.SwingPermille = 500
	p.Expression[0] = seq.Expression{Set: true, PitchCents: 100, Timbre: 0.5, VibratoRateHz: 5}
	p.Expression[1] = seq.Expression{Set: true, PitchCents: -50, Timbre: 0.5, VibratoRateHz: 5}
	var track TrackChunk
	appendPlacementPattern(&track, p, 0, 0, 550, 0, 0, 0, false, 0)
	if len(track.Notes) != 1 {
		t.Fatalf("placement notes: %+v", track.Notes)
	}
	note := track.Notes[0]
	if note.Dur != 550 {
		t.Fatalf("placement duration not clamped: %+v", note)
	}
	if note.Gesture == nil || len(note.Gesture.Points) != 1 || note.Gesture.Points[0].Tick != 0 {
		t.Fatalf("points beyond clamped duration kept: %+v", note.Gesture)
	}
	for _, point := range note.Gesture.Points {
		if point.Tick > note.Dur {
			t.Fatalf("point beyond duration: %+v dur %d", point, note.Dur)
		}
	}
}

func TestEncodePitchBend14Asymmetric(t *testing.T) {
	for _, tc := range []struct {
		cents, sensitivity float64
		want               int
	}{
		{0, 2, 8192},
		{100, 2, 12288},
		{-100, 2, 4096},
		{50, 2, 10240},
		{-50, 2, 6144},
		{150, 2, 14335},
		{-150, 2, 2048},
		{200, 2, 16383},
		{-200, 2, 0},
		{1200, 12, 16383},
		{-1200, 12, 0},
		{10000, 2, 16383},
		{-10000, 2, 0},
	} {
		if got := encodePitchBend14(tc.cents, tc.sensitivity); got != tc.want {
			t.Fatalf("encodePitchBend14(%v,%v)=%d want %d", tc.cents, tc.sensitivity, got, tc.want)
		}
	}
}

func decodeTimbreCC74(b byte) float64 {
	if b < 64 {
		return float64(b) / 128
	}
	if b == 64 {
		return 0.5
	}
	return 0.5 + float64(b-64)/126
}

func TestEncodeTimbreCC74RoundTripBijection(t *testing.T) {
	seen := make(map[byte]bool, 128)
	for b := 0; b < 128; b++ {
		enc := encodeTimbreCC74(decodeTimbreCC74(byte(b)))
		if int(enc) != b {
			t.Fatalf("timbre round trip %d -> %v -> %d", b, decodeTimbreCC74(byte(b)), enc)
		}
		if seen[enc] {
			t.Fatalf("timbre encoding not bijective at %d", enc)
		}
		seen[enc] = true
	}
	for v, want := range map[float64]byte{
		-1: 0, 0: 0, 0.25: 32, 0.5: 64, 0.75: 96, 1: 127, 2: 127,
	} {
		if got := encodeTimbreCC74(v); got != want {
			t.Fatalf("encodeTimbreCC74(%v)=%d want %d", v, got, want)
		}
		if v >= 0 && v <= 1 {
			if got := decodeTimbreCC74(encodeTimbreCC74(v)); math.Abs(got-v) > 1.0/126 {
				t.Fatalf("timbre %v decoded as %v", v, got)
			}
		}
	}
	if decodeTimbreCC74(encodeTimbreCC74(1)) != 1 || decodeTimbreCC74(encodeTimbreCC74(0)) != 0 ||
		decodeTimbreCC74(encodeTimbreCC74(0.5)) != 0.5 {
		t.Fatal("timbre endpoints/center not exact")
	}
}

const exprInstrument = "instrument expressive { voice mono { out=sine(pitch)*env(gate,300ms) } }\n"

func exprProject(t *testing.T, source string) *project.Project {
	t.Helper()
	return placementMIDIProject(t, source)
}

func hasChannelEvent(track TrackChunk, tick int64, status, data1, data2 byte) bool {
	for _, e := range track.Events {
		if e.Tick == tick && e.Status == status && e.Data1 == data1 && e.Data2 == data2 {
			return true
		}
	}
	return false
}

func bendValue(e ChannelEvent) int { return int(e.Data1) + int(e.Data2)*128 }

func TestStepGridSceneExpressionExport(t *testing.T) {
	p := exprProject(t, "cicada 2\ntempo 120\n"+exprInstrument+`track lead expressive {}
pattern take { c4 - - .
  bend: 100ct -50ct 25ct .
  pressure: 0.25 0.5 0.75 .
  timbre: 0.75 0.4 0.6 .
}
scene main { lead=take }
song { main }
`)
	file, err := FromProject(p, 1)
	if err != nil {
		t.Fatal(err)
	}
	if file.PPQ == uint16(seq.PPQ) {
		t.Fatal("expressive export kept note-only PPQ")
	}
	factor := int64(file.PPQ) / seq.PPQ
	track := file.Tracks[1]
	if len(track.Notes) == 0 || track.Notes[0].Gesture != nil {
		t.Fatalf("exported notes: %+v", track.Notes)
	}
	ch := track.Notes[0].Chan
	scaled := int64(seq.TicksPerStep) // 240 native ticks per step
	// Onset and tied-step bends (sensitivity 2) plus pressure/CC74.
	for _, tc := range []struct {
		tick                 int64
		bend, pressure, cc74 int
	}{
		{0, 12288, 32, 96},
		{scaled, 6144, 64, 51},
		{2 * scaled, 9216, 95, 77},
	} {
		at := tc.tick * factor
		if !hasChannelEvent(track, at, 0xe0|ch, byte(tc.bend&127), byte(tc.bend>>7)) {
			t.Fatalf("missing bend %d at %d", tc.bend, at)
		}
		if !hasChannelEvent(track, at, 0xd0|ch, byte(tc.pressure), 0) {
			t.Fatalf("missing pressure %d at %d", tc.pressure, at)
		}
		if !hasChannelEvent(track, at, 0xb0|ch, 74, byte(tc.cc74)) {
			t.Fatalf("missing timbre CC74 %d at %d", tc.cc74, at)
		}
	}
	var wire bytes.Buffer
	if err := Encode(file, &wire); err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(bytes.NewReader(wire.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if err := MusicalDiff(file, decoded); err != nil {
		t.Fatal(err)
	}
}

func TestStepGridVibratoExportProducesSampledBends(t *testing.T) {
	p := exprProject(t, "cicada 2\ntempo 120\n"+exprInstrument+`track lead expressive {}
pattern take { c4 - - -
  vibrato: 120ct 120ct 120ct 120ct
}
scene main { lead=take }
song { main }
`)
	file, err := FromProject(p, 1)
	if err != nil {
		t.Fatal(err)
	}
	if file.PPQ == uint16(seq.PPQ) {
		t.Fatal("vibrato-only export kept note-only PPQ")
	}
	track := file.Tracks[1]
	if len(track.Notes) == 0 {
		t.Fatal("no notes")
	}
	bends := 0
	for _, e := range track.Events {
		if e.Status&0xf0 == 0xe0 && bendValue(e) >= 0 && bendValue(e) <= 16383 {
			bends++
		}
	}
	if bends < 20 {
		t.Fatalf("vibrato produced only %d bend samples", bends)
	}
	var wire bytes.Buffer
	if err := Encode(file, &wire); err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(bytes.NewReader(wire.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if err := MusicalDiff(file, decoded); err != nil {
		t.Fatal(err)
	}
}

func TestStepGridNeutralRowsKeepPlainNoteOnlyExport(t *testing.T) {
	p := exprProject(t, "cicada 2\ntempo 120\n"+exprInstrument+`track lead expressive {}
pattern take { c4 - - .
  bend: 0ct 0ct 0ct 0ct
  vibrato: 0ct 0ct 0ct 0ct
  pressure: 0 0 0 0
  timbre: 0.5 0.5 0.5 0.5
}
scene main { lead=take }
song { main }
`)
	file, err := FromProject(p, 1)
	if err != nil {
		t.Fatal(err)
	}
	if file.PPQ != uint16(seq.PPQ) {
		t.Fatalf("neutral expression changed PPQ to %d", file.PPQ)
	}
	for _, note := range file.Tracks[1].Notes {
		if note.Gesture != nil {
			t.Fatalf("neutral note gained gesture: %+v", note)
		}
	}
	var wire bytes.Buffer
	if err := Encode(file, &wire); err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(bytes.NewReader(wire.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if err := MusicalDiff(file, decoded); err != nil {
		t.Fatal(err)
	}
}

func TestStepGridChainExpressionExport(t *testing.T) {
	p := exprProject(t, "cicada 2\ntempo 120\n"+exprInstrument+`track lead expressive { chain = first second }
pattern first { c4 - - .
  bend: 100ct -50ct 0ct .
  pressure: 0.25 0.5 0 .
  timbre: 0.75 0.4 0.5 .
}
pattern second { e4 - - .
  bend: -100ct 50ct 0ct .
  pressure: 0.75 0.25 0 .
  timbre: 0.4 0.75 0.5 .
}
scene main { lead=keep }
song { main*2 }
`)
	file, err := FromProject(p, 2)
	if err != nil {
		t.Fatal(err)
	}
	if file.PPQ == uint16(seq.PPQ) {
		t.Fatal("chained expressive export kept note-only PPQ")
	}
	track := file.Tracks[1]
	found := map[int]bool{}
	for _, e := range track.Events {
		if e.Status&0xf0 == 0xe0 {
			found[bendValue(e)] = true
		}
	}
	for _, want := range []int{12288, 4096} {
		if !found[want] {
			t.Fatalf("chain bend %d missing (bends %v)", want, found)
		}
	}
	var wire bytes.Buffer
	if err := Encode(file, &wire); err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(bytes.NewReader(wire.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if err := MusicalDiff(file, decoded); err != nil {
		t.Fatal(err)
	}
}

func TestStepGridArrangePlacementExpressionExport(t *testing.T) {
	p := exprProject(t, "cicada 2\ntempo 120\n"+exprInstrument+`track lead expressive {}
pattern motif { c4 - - -
  bend: 100ct -50ct 25ct .
  pressure: 0.25 0.5 0.75 .
  timbre: 0.75 0.4 0.6 .
}
arrange {
  place one lead motif { at = 240ticks length = 1000ticks }
}`)
	file, err := FromProject(p, 0)
	if err != nil {
		t.Fatal(err)
	}
	if file.PPQ == uint16(seq.PPQ) {
		t.Fatal("placed expressive export kept note-only PPQ")
	}
	factor := int64(file.PPQ) / seq.PPQ
	track := file.Tracks[1]
	if len(track.Notes) == 0 || track.Notes[0].Tick != 240*factor {
		t.Fatalf("placement notes: %+v", track.Notes)
	}
	end := (240 + 1000) * factor
	for _, e := range track.Events {
		if e.Tick == 0 && e.Status == 0xb0 && (e.Data1 == 101 || e.Data1 == 100 || e.Data1 == 6) {
			continue
		}
		if e.Tick > end {
			t.Fatalf("event beyond placement end: %+v", e)
		}
		if e.Tick < 240*factor {
			t.Fatalf("event before placement: %+v", e)
		}
	}
	ch := track.Notes[0].Chan
	if !hasChannelEvent(track, 240*factor, 0xe0|ch, byte(12288&127), byte(12288>>7)) {
		t.Fatal("placement onset bend missing")
	}
	if !hasChannelEvent(track, 480*factor, 0xe0|ch, byte(6144&127), byte(6144>>7)) {
		t.Fatal("placement tied bend missing")
	}
	var wire bytes.Buffer
	if err := Encode(file, &wire); err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(bytes.NewReader(wire.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if err := MusicalDiff(file, decoded); err != nil {
		t.Fatal(err)
	}
}
