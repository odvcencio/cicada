package edit_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

const timelineAudio = `asset raw "voice.wav" { sha256="aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" format=wav frames=480000 rate=48000Hz channels=1 }
clip voice raw { start=4800frames end=480000frames gain=-2dB fade_in=240frames fade_out=480frames }
track vox audio {}
`

func TestTimelineTimeDuplicatesAllTracksAndControls(t *testing.T) {
	source := `cicada 2
tempo 120
meter 3/4
track piano piano {}
pattern melody { c4 . e4 . }
` + timelineAudio + `
automate piano.level {
  @1.1.1 -12dB step
  @2.1.1 -6dB smooth // Verse swell
  recall @1.3.1
  @3.1.1 -9dB step
}
arrange {
  tempo @1.1.1 120
  tempo @2.1.1 90
  tempo @3.1.1 140
  marker verse { at = @1.1.1 }
  marker chorus { at = @3.1.1 }
  place keys-verse piano melody { at = @1.1.1 length = 2bars }
  place voice-verse vox voice { at = @1.1.1 length = 2bars }
  place keys-chorus piano melody { at = @3.1.1 length = 2bars }
}
`
	result, err := applyMeterIntent(t, source, `{"kind":"edittimelinetime","action":"duplicate","bar":1,"bars":2}`)
	if err != nil {
		t.Fatal(err)
	}
	arr := timelineProject(t, result.Source)
	wantTempo := []project.TempoChange{{Bar: 0, BPMMilli: 120000}, {Bar: 1, BPMMilli: 90000}, {Bar: 2, BPMMilli: 120000}, {Bar: 3, BPMMilli: 90000}, {Bar: 4, BPMMilli: 140000}}
	if !reflect.DeepEqual(arr.Arrange.Tempos, wantTempo) {
		t.Fatalf("tempo after duplicate = %+v", arr.Arrange.Tempos)
	}
	gotPlacement := make(map[string]string)
	for _, p := range arr.Arrange.Placements {
		gotPlacement[p.ID] = fmt.Sprintf("%s/%s/%d/%d", p.Track, p.Content, p.AtTick, p.LengthTicks)
	}
	wantPlacement := map[string]string{
		"keys-verse": "piano/melody/0/5760", "voice-verse": "vox/voice/0/5760",
		"keys-verse-2": "piano/melody/5760/5760", "voice-verse-2": "vox/voice/5760/5760",
		"keys-chorus": "piano/melody/11520/5760",
	}
	if !reflect.DeepEqual(gotPlacement, wantPlacement) {
		t.Fatalf("placements after duplicate = %+v", gotPlacement)
	}
	timelineSourceHas(t, result.Source, "marker verse-2 { at = @3.1.1 }", "marker chorus { at = @5.1.1 }",
		"@2.1.1 -6dB smooth // Verse swell", "@3.1.1 -12dB step", "@4.1.1 -6dB smooth", "@5.1.1 -9dB step", "recall @3.3.1")
}

func TestTimelineTimeCutsAudioAndPerformedNotes(t *testing.T) {
	source := `cicada 2
tempo 120
track keys acid {}
` + timelineAudio + `
pattern played performance length=11520ticks {
  note 60 at=0ticks length=600ticks velocity=80;
  note 62 at=4000ticks length=1200ticks velocity=82 {
    gesture at=100ticks bend=30ct pressure=0.4 timbre=0.5;
  }
  note 64 at=7800ticks length=600ticks velocity=85;
}
automate keys.level {
  @1.1.1 -12dB step
  @2.1.1 -6dB smooth
  @3.1.1 -9dB step
  recall @3.2.1
}
arrange {
  tempo @2.1.1 100
  tempo @3.1.1 90
  marker chorus { at = @3.1.1 }
  place take vox voice { at = @1.1.1 length = 3bars }
  place part keys played { at = @1.1.1 length = 3bars }
}
`
	t.Run("insert at ramp endpoint", func(t *testing.T) {
		result, err := applyMeterIntent(t, source, `{"kind":"edittimelinetime","action":"insert","bar":2,"bars":1}`)
		if err != nil {
			t.Fatal(err)
		}
		timelineSourceHas(t, result.Source, timelineAudio,
			"place take vox voice { at = @1.1.1 length = 3840ticks }",
			"place take-2 vox voice-2 { at = @3.1.1 length = 7680ticks }",
			"clip voice-2 raw { start = 100800frames end = 480000frames gain = -2dB fade_in = 0frames fade_out = 480frames }",
			"tempo @3.1.1 100", "tempo @4.1.1 90", "marker chorus { at = @4.1.1 }",
			"@2.1.1 -6dB smooth", "@3.1.1 -6dB smooth", "@4.1.1 -9dB step", "recall @4.2.1")
		p := timelinePerformance(t, result.Source, "played-2")
		if p.LengthTicks != 7680 || len(p.Notes) != 2 || p.Notes[0].Tick != 160 ||
			len(p.Notes[0].Expressions) != 1 || p.Notes[0].Expressions[0].Tick != 100 || p.Notes[0].Expressions[0].Value.PitchCents != 30 {
			t.Fatalf("retained performance = %+v", p)
		}
	})
	t.Run("recording at a different sample rate", func(t *testing.T) {
		recording := strings.Replace(source, "rate=48000Hz", "rate=32000Hz", 1)
		result, err := applyMeterIntent(t, recording, `{"kind":"edittimelinetime","action":"insert","bar":2,"bars":1}`)
		if err != nil {
			t.Fatal(err)
		}
		timelineSourceHas(t, result.Source, "clip voice-2 raw { start = 68800frames")
	})
	t.Run("delete and close the gap", func(t *testing.T) {
		const ramp = "@2.1.1 -6dB smooth"
		result, err := applyMeterIntent(t, strings.Replace(source, ramp, "@2.1.1 -6dB step", 1),
			`{"kind":"edittimelinetime","action":"delete","bar":2,"bars":1}`)
		if err != nil {
			t.Fatal(err)
		}
		timelineSourceHas(t, result.Source, timelineAudio,
			"place take-2 vox voice-2 { at = @2.1.1 length = 3840ticks }",
			"clip voice-2 raw { start = 216000frames end = 480000frames gain = -2dB fade_in = 0frames fade_out = 480frames }",
			"tempo @2.1.1 90", "marker chorus { at = @2.1.1 }", "@2.1.1 -9dB step", "recall @2.2.1")
		p := timelinePerformance(t, result.Source, "played-2")
		if len(p.Notes) != 1 || p.Notes[0].Tick != 120 || p.Notes[0].Note != 64 || strings.Contains(string(result.Source), "tempo @2.1.1 100") {
			t.Fatalf("delete did not retain the correct material: %s", result.Source)
		}
	})
	t.Run("refuse an inexact curve splice", func(t *testing.T) {
		result, err := applyMeterIntent(t, source, `{"kind":"edittimelinetime","action":"delete","bar":2,"bars":1}`)
		if err == nil || !strings.Contains(err.Error(), "automation keys.level is moving at @2.1.1") || result != nil {
			t.Fatalf("expected an atomic refusal at the ramp endpoint, got result=%v error=%v", result != nil, err)
		}
	})
}

func timelineProject(t *testing.T, source []byte) *project.Project {
	t.Helper()
	score, diagnostics := notation.Parse(source)
	if score == nil {
		t.Fatal(diagnostics)
	}
	p, diagnostics := project.FromScore(score)
	if p == nil {
		t.Fatal(diagnostics)
	}
	return p
}

func timelinePerformance(t *testing.T, source []byte, id string) *project.Performance {
	t.Helper()
	for _, pattern := range timelineProject(t, source).Patterns {
		if pattern.ID == id && pattern.Performance != nil {
			return pattern.Performance
		}
	}
	t.Fatalf("missing performance %s", id)
	return nil
}

func timelineSourceHas(t *testing.T, source []byte, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(string(source), want) {
			t.Errorf("edited score missing %q:\n%s", want, source)
		}
	}
}
