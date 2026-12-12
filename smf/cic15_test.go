package smf

import (
	"strings"
	"testing"
)

// CIC-15: file ticks are quantized to the destination grid in one step from
// the exact file ratio, never via an intermediate rounding at 960 PPQ. At
// 2,000 PPQ tick 249 is 119.52 ticks at 960 PPQ, so on a 240-tick grid it
// lands at zero (rounding through 120 would wrongly push it to 240). The
// onset is counted once, and the report agrees with a MIDI re-export.
func TestCIC15QuantizesFileTicksOnce(t *testing.T) {
	f := File{Format: 1, PPQ: 2000, Tracks: []TrackChunk{{Notes: []Note{
		{Tick: 249, Dur: 500, Note: 60, Vel: 100},
	}}}}
	source, report, err := ImportSource(f, ImportOptions{GridTicks: 240})
	if err != nil {
		t.Fatal(err)
	}
	if report.QuantizedOnsets != 1 || report.QuantizedDurations != 0 {
		t.Fatalf("want one onset edit and no duration edit: %+v\n%s", report, source)
	}
	exported := exportScore(t, source)
	if len(exported.Tracks) < 2 || len(exported.Tracks[1].Notes) != 1 {
		t.Fatalf("re-export: %+v", exported.Tracks)
	}
	n := exported.Tracks[1].Notes[0]
	if n.Tick != 0 || n.Dur != 240 {
		t.Fatalf("re-exported note: %+v, want tick 0 dur 240", n)
	}
	// Report agreement: compare the original interval (exact ratios) with
	// the final scheduled interval the re-export carries.
	onsetChanged := int64(249)*960 != n.Tick*2000
	durChanged := int64(500)*960 != n.Dur*2000
	if int(onsetChangedToInt(onsetChanged)) != report.QuantizedOnsets ||
		int(onsetChangedToInt(durChanged)) != report.QuantizedDurations {
		t.Fatalf("report %+v disagrees with re-exported %+v", report, n)
	}

	// A fractional length counts too: 249 file ticks is 119.52 ticks, and
	// the final scheduled length is 120, so the duration changed even
	// though the printed gate happens to land on the rounded length.
	f.Tracks[0].Notes[0] = Note{Tick: 0, Dur: 249, Note: 60, Vel: 100}
	source, report, err = ImportSource(f, ImportOptions{GridTicks: 240})
	if err != nil {
		t.Fatal(err)
	}
	if report.QuantizedOnsets != 0 || report.QuantizedDurations != 1 {
		t.Fatalf("want no onset edit and one duration edit: %+v\n%s", report, source)
	}
	if notes := exportScore(t, source).Tracks[1].Notes; len(notes) != 1 || notes[0].Dur != 120 {
		t.Fatalf("re-exported notes: %+v, want one note of dur 120", notes)
	}
}

func onsetChangedToInt(changed bool) int {
	if changed {
		return 1
	}
	return 0
}

// CIC-15: bar alignment for tempo events is decided in file ticks. Tick
// 7,999 of a two-bar 2,000-PPQ file is one tick before the second bar line:
// rounding it to 960 PPQ first (3,840) would hide that it is off the bar.
func TestCIC15TempoAlignmentInSourceTime(t *testing.T) {
	f := File{Format: 1, PPQ: 2000, TempoMicros: 500000, Tracks: []TrackChunk{
		{Name: "tempo", EndTick: 16000, Meta: []MetaEvent{tempoEvent(0, 120), tempoEvent(7999, 90)}},
		{Name: "lead", EndTick: 16000, Notes: []Note{
			{Tick: 0, Dur: 2000, Note: 60, Vel: 100},
			{Tick: 8000, Dur: 2000, Note: 62, Vel: 100},
		}},
	}}
	_, _, err := ImportSource(f, ImportOptions{})
	if err == nil || !strings.Contains(err.Error(), "bar 1") || !strings.Contains(err.Error(), "tick 7999") || !strings.Contains(err.Error(), "--snap-tempo") {
		t.Fatalf("want a refusal naming bar 1, tick 7999 and --snap-tempo: %v", err)
	}
	source, report, err := ImportSource(f, ImportOptions{SnapTempo: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := tempoChangesOf(t, string(source)); report.SnappedTempoChanges != 1 || report.TempoChanges != 1 || len(got) != 1 || got[0].Bar != 1 || got[0].BPMMilli != 90000 {
		t.Fatalf("%+v %v\n%s", report, got, source)
	}
}

// CIC-15: the scheduled gate has a 30-tick minimum, so a 24-tick note on a
// 240-tick grid plays for 30 ticks. That is a duration edit the report must
// count (once per source note), agreeing with the re-exported interval.
func TestCIC15GateMinimumCountsDuration(t *testing.T) {
	f := File{Format: 1, PPQ: 960, Tracks: []TrackChunk{{Notes: []Note{
		{Tick: 0, Dur: 24, Note: 60, Vel: 100},
	}}}}
	source, report, err := ImportSource(f, ImportOptions{GridTicks: 240})
	if err != nil {
		t.Fatal(err)
	}
	if report.QuantizedOnsets != 0 || report.QuantizedDurations != 1 {
		t.Fatalf("want one duration edit from the 30-tick gate minimum: %+v\n%s", report, source)
	}
	exported := exportScore(t, source)
	notes := exported.Tracks[1].Notes
	if len(notes) != 1 || notes[0].Tick != 0 || notes[0].Dur != 30 {
		t.Fatalf("re-exported notes: %+v, want one note at 0 with dur 30", notes)
	}

	// A chord of two short notes counts the duration edit for each note.
	f.Tracks[0].Notes = append(f.Tracks[0].Notes, Note{Tick: 0, Dur: 24, Note: 64, Vel: 100})
	source, report, err = ImportSource(f, ImportOptions{GridTicks: 240})
	if err != nil {
		t.Fatal(err)
	}
	if report.QuantizedDurations != 2 {
		t.Fatalf("want the gate edit counted once per chord note: %+v\n%s", report, source)
	}
	if notes := exportScore(t, source).Tracks[1].Notes; len(notes) != 2 || notes[0].Dur != 30 || notes[1].Dur != 30 {
		t.Fatalf("re-exported chord: %+v, want two notes of dur 30", notes)
	}

	// Drums schedule through the same gate minimum.
	drums := File{Format: 1, PPQ: 960, Tracks: []TrackChunk{{Notes: []Note{
		{Tick: 0, Dur: 24, Note: 36, Vel: 127, Chan: 9},
	}}}}
	source, report, err = ImportSource(drums, ImportOptions{GridTicks: 240})
	if err != nil {
		t.Fatal(err)
	}
	if report.QuantizedDurations != 1 {
		t.Fatalf("want one drum duration edit from the gate minimum: %+v\n%s", report, source)
	}
	if notes := exportScore(t, source).Tracks[1].Notes; len(notes) != 1 || notes[0].Dur != 30 {
		t.Fatalf("re-exported drum hit: %+v, want dur 30", notes)
	}
}
