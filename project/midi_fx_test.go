package project_test

import (
	"bytes"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/render"
)

func compileMIDIFXScore(t *testing.T, source string) (*notation.Score, *project.Project, []project.CompiledPattern) {
	t.Helper()
	score, diags := notation.Parse([]byte(source))
	for _, d := range diags {
		if d.Severity == "error" {
			t.Fatalf("parse/validate error %s: %s (line %d)\nsource:\n%s", d.Code, d.Message, d.Position.Line, source)
		}
	}
	if len(score.Patterns) == 0 || len(score.Tracks) == 0 {
		t.Fatalf("expected pattern and track")
	}
	compiled, err := project.CompilePattern(score, score.Patterns[0], score.Tracks[0])
	if err != nil {
		t.Fatalf("CompilePattern: %v", err)
	}
	proj, fds := project.FromScore(score)
	for _, d := range fds {
		if d.Severity == "error" {
			t.Fatalf("FromScore diagnostic %s: %s", d.Code, d.Message)
		}
	}
	return score, proj, compiled
}

func TestMIDIFXScaleLock(t *testing.T) {
	// C chromatic notes in C major scale_lock=major should snap to C major pitch classes {0,2,4,5,7,9,11}.
	_, _, compiled := compileMIDIFXScore(t, `
cicada 1
key c minor
track lead wavetable {}
pattern p notes {
  scale_lock = major
  c4 c#4 d#4 f#4
}
scene s { lead = p }
song { s*1 }
`)
	perf := compiled[0].Pattern.Performance
	if perf == nil {
		t.Fatalf("expected MIDI FX to produce Performance")
	}
	// C4=60, C#4=61->60, D#4=63->62 (tie breaks down), F#4=66->65.
	want := []uint8{60, 60, 62, 65}
	if len(perf.Notes) != len(want) {
		t.Fatalf("got %d notes %+v, want %d", len(perf.Notes), perf.Notes, len(want))
	}
	for i, w := range want {
		if perf.Notes[i].Note != w {
			t.Fatalf("note[%d] = %d, want %d", i, perf.Notes[i].Note, w)
		}
	}
}

func TestMIDIFXChordsAllPresets(t *testing.T) {
	cases := map[string][]int{
		"triad":   {60, 64, 67},
		"maj7":    {60, 64, 67, 71},
		"min7":    {60, 63, 67, 70},
		"dom7":    {60, 64, 67, 70},
		"sus2":    {60, 62, 67},
		"sus4":    {60, 65, 67},
		"fifth":   {60, 67},
		"octaves": {60, 72},
		"dim":     {60, 63, 66},
		"aug":     {60, 64, 68},
	}
	for name, want := range cases {
		_, _, compiled := compileMIDIFXScore(t, `
cicada 1
key c major
track keys piano {}
pattern p notes {
  chord = `+name+`
  c4 . . .
}
scene s { keys = p }
song { s*1 }
`)
		perf := compiled[0].Pattern.Performance
		if perf == nil {
			t.Fatalf("%s: expected Performance", name)
		}
		if len(perf.Notes) != len(want) {
			t.Fatalf("%s: got %d notes, want %d (%v)", name, len(perf.Notes), len(want), want)
		}
		for i, w := range want {
			if int(perf.Notes[i].Note) != w {
				t.Fatalf("%s: note[%d]=%d, want %d", name, i, perf.Notes[i].Note, w)
			}
		}
	}
}

func TestMIDIFXArpModesRatesOctavesAndGate(t *testing.T) {
	tests := []struct {
		mode string
		want []uint8
	}{
		{mode: "up", want: []uint8{60, 64, 67, 72}},
		{mode: "down", want: []uint8{79, 76, 72, 67}},
		{mode: "updown", want: []uint8{60, 64, 67, 72}},
	}
	for _, tc := range tests {
		_, _, compiled := compileMIDIFXScore(t, `
cicada 1
key c major
track lead piano {}
pattern p notes {
  chord = triad
  arp = `+tc.mode+`
  arp_rate = 1/16
  arp_octaves = 2
  arp_gate = 50%
  c4 - - -
}
scene s { lead = p }
song { s*1 }
`)
		perf := compiled[0].Pattern.Performance
		if perf == nil {
			t.Fatalf("arp %s: expected Performance", tc.mode)
		}
		if len(perf.Notes) != len(tc.want) {
			t.Fatalf("arp %s: got %d notes, want %d", tc.mode, len(perf.Notes), len(tc.want))
		}
		for i, w := range tc.want {
			n := perf.Notes[i]
			if n.Note != w {
				t.Fatalf("arp %s note[%d]=%d, want %d", tc.mode, i, n.Note, w)
			}
			wantTick := int64(i) * seq.TicksPerStep
			if n.Tick != wantTick {
				t.Fatalf("arp %s note[%d].Tick=%d, want %d", tc.mode, i, n.Tick, wantTick)
			}
			if n.EndTick-n.Tick != 120 {
				t.Fatalf("arp %s note[%d] dur=%d, want 120 (50%% of 240)", tc.mode, i, n.EndTick-n.Tick)
			}
		}
	}

	// Verify arp=random is deterministic per seed and changes when seed changes.
	randomSeq := func(seed string) []uint8 {
		_, _, compiled := compileMIDIFXScore(t, `
cicada 1
key c major
track lead piano {}
pattern p notes {
  chord = maj7
  arp = random
  arp_rate = 1/16
  arp_octaves = 2
  seed = `+seed+`
  c4 - - - - - - -
}
scene s { lead = p }
song { s*1 }
`)
		var out []uint8
		for _, n := range compiled[0].Pattern.Performance.Notes {
			out = append(out, n.Note)
		}
		return out
	}
	a1 := randomSeq("42")
	a2 := randomSeq("42")
	b := randomSeq("99")
	if !bytes.Equal(a1, a2) {
		t.Fatalf("arp=random not deterministic for same seed: %v vs %v", a1, a2)
	}
	if bytes.Equal(a1, b) {
		t.Fatalf("arp=random should vary across seeds, both gave %v", a1)
	}

	// Verify arp=chord retriggers full chord slices cleanly at arp_rate=1/8t (320 ticks).
	_, _, chordArp := compileMIDIFXScore(t, `
cicada 1
key c major
track lead piano {}
pattern p notes {
  chord = fifth
  arp = chord
  arp_rate = 1/8t
  arp_gate = 50%
  c4 - - -
}
scene s { lead = p }
song { s*1 }
`)
	perf := chordArp[0].Pattern.Performance
	if len(perf.Notes) != 6 { // 3 triplet slots * 2 notes each (0, 320, 640 within 960 ticks)
		t.Fatalf("arp=chord 1/8t got %d notes, want 6", len(perf.Notes))
	}
	if perf.Notes[2].Tick != 320 || perf.Notes[2].EndTick != 480 {
		t.Fatalf("arp=chord slot 1 = %+v, want [320, 480)", perf.Notes[2])
	}
}

func TestMIDIFXStrumAndCanonicalOrder(t *testing.T) {
	// Down-strum in ms at 120 BPM: 100ms = 192 ticks across 3 voices -> 0, 96, 192.
	_, _, posStrum := compileMIDIFXScore(t, `
cicada 1
tempo 120
key c minor
track keys piano {}
pattern p notes {
  scale_lock = minor
  chord = triad
  strum = 100ms
  c#4 - . .
}
scene s { keys = p }
song { s*1 }
`)
	perf := posStrum[0].Pattern.Performance
	// Canonical order: c#4 (61) -> scale_lock minor -> c4 (60) -> chord triad {60, 64, 67} -> strum 192 ticks -> {0, 96, 192}.
	wantPitches := []uint8{60, 64, 67}
	wantTicks := []int64{0, 96, 192}
	if len(perf.Notes) != 3 {
		t.Fatalf("got %d notes, want 3", len(perf.Notes))
	}
	for i := range wantPitches {
		if perf.Notes[i].Note != wantPitches[i] || perf.Notes[i].Tick != wantTicks[i] {
			t.Fatalf("posStrum[%d] = (note %d, tick %d), want (%d, %d)", i, perf.Notes[i].Note, perf.Notes[i].Tick, wantPitches[i], wantTicks[i])
		}
	}

	// Up-strum (-120ticks): highest pitch fires first at tick 0, lowest at +120ticks.
	_, _, negStrum := compileMIDIFXScore(t, `
cicada 1
key c major
track keys piano {}
pattern p notes {
  chord = triad
  strum = -120ticks
  c4 . . .
}
scene s { keys = p }
song { s*1 }
`)
	nPerf := negStrum[0].Pattern.Performance
	if nPerf.Notes[0].Note != 67 || nPerf.Notes[0].Tick != 0 ||
		nPerf.Notes[1].Note != 64 || nPerf.Notes[1].Tick != 60 ||
		nPerf.Notes[2].Note != 60 || nPerf.Notes[2].Tick != 120 {
		t.Fatalf("negStrum order = %+v", nPerf.Notes)
	}
}

func TestMIDIFXEngineCompilationAndRenderDeterminism(t *testing.T) {
	source := `
cicada 1
tempo 124
key d dorian
track keys piano {}
pattern lead notes {
  scale_lock = dorian
  chord = min7
  arp = updown
  arp_rate = 1/16
  arp_octaves = 2
  arp_gate = 70%
  d4 - f4 -
}
scene main { keys = lead }
song { main*1 }
`
	score, proj, _ := compileMIDIFXScore(t, source)
	if len(proj.Patterns[0].Data) != 4 {
		t.Fatalf("step pattern Data corrupted: len=%d", len(proj.Patterns[0].Data))
	}
	if proj.Patterns[0].Performance != nil {
		t.Fatalf("step pattern must preserve Performance == nil for step editing")
	}
	if !render.UsesScheduledEngine(score, render.Options{}) {
		t.Fatalf("expected UsesScheduledEngine=true for MIDI FX pattern")
	}
	cfg, err := project.CompileEngine(proj, 48000, 4096)
	if err != nil {
		t.Fatalf("CompileEngine: %v", err)
	}
	if cfg.Patterns[0].Slots[0].Performance == nil {
		t.Fatalf("expected kernel slot pattern to receive compiled MIDI FX Performance")
	}

	var wav1, wav2 bytes.Buffer
	if _, err := render.WAV(score, render.Options{}, &wav1); err != nil {
		t.Fatalf("render 1: %v", err)
	}
	if _, err := render.WAV(score, render.Options{}, &wav2); err != nil {
		t.Fatalf("render 2: %v", err)
	}
	if !bytes.Equal(wav1.Bytes(), wav2.Bytes()) {
		t.Fatalf("MIDI FX render is not deterministic across identical runs")
	}
	if wav1.Len() < 1000 {
		t.Fatalf("rendered WAV unexpectedly small: %d bytes", wav1.Len())
	}

	// Verify drum patterns reject MIDI FX with CICADA-UNSUPPORTED.
	_, diags := notation.Parse([]byte(`
cicada 1
pattern beat drums {
  arp = up
  bd: x...
}
`))
	found := false
	for _, d := range diags {
		if d.Code == "CICADA-UNSUPPORTED" && strings.Contains(d.Message, "arp") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected CICADA-UNSUPPORTED on drum pattern arp attribute, got %+v", diags)
	}
}
