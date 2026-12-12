package scoretheory

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/smf"
)

func eventsOf(r *Report, track string) []Event {
	var out []Event
	for _, e := range r.Events {
		if e.TrackID == track {
			out = append(out, e)
		}
	}
	return out
}

// TestDemoEvents reads the demo score: per bar 4 bd, 2
// sd, 5 rs, 6 bass, 2 chord and 8 lead events, and the lead's fourth event of
// bar 1 is pattern tune, step 6, written 4#, pitch 75.
func TestDemoEvents(t *testing.T) {
	r := mustRead(t, demoPath(), Options{})
	if r.Score.BarsRead != 4 || r.Score.FromBar != 1 || r.Score.Meter != "4/4" || r.Score.TempoMilli != 100000 || r.Score.Key != "a minor" {
		t.Fatalf("score info: %+v", r.Score)
	}
	for bar := 1; bar <= 4; bar++ {
		counts := map[string]int{}
		for _, e := range r.Events {
			if e.Bar != bar {
				continue
			}
			switch {
			case e.Lane != "":
				counts[e.Lane]++
			case e.Chord:
				counts["chord"]++
			default:
				counts[e.TrackID]++
			}
		}
		want := map[string]int{"bd": 4, "sd": 2, "rs": 5, "bass": 6, "chord": 2, "lead": 8}
		for k, v := range want {
			if counts[k] != v {
				t.Errorf("bar %d: %s has %d events, want %d (all: %v)", bar, k, counts[k], v, counts)
			}
		}
	}
	var lead []Event
	for _, e := range eventsOf(r, "lead") {
		if e.Bar == 1 {
			lead = append(lead, e)
		}
	}
	e := lead[3]
	if e.Pattern != "tune" || e.Step != 6 || e.Written != "4#" || len(e.Pitches) != 1 || e.Pitches[0] != 75 || !e.Named || e.Scene != "a" {
		t.Fatalf("lead event 4 of bar 1: %+v", e)
	}
	for _, e := range r.Events {
		if !e.Named || e.Origin != "" {
			t.Errorf("event not named: %+v", e)
		}
	}
	if len(r.Limits) != 0 {
		t.Errorf("limits: %v", r.Limits)
	}
	// A chord step is one event of several pitches; the default gate is 55 %
	// of a 240-tick step (the default gate is 55 % of a step).
	for _, e := range eventsOf(r, "keys") {
		if e.Bar == 1 && e.Step == 0 {
			if fmt.Sprint(e.Pitches) != "[57 60 64]" || !e.Chord || e.Notes != 3 || e.End-e.Tick != 1920 {
				t.Errorf("chord event: %+v", e)
			}
		}
	}
	if bd := eventsOf(r, "kit")[0]; bd.End-bd.Tick != 132 {
		t.Errorf("a note at the default gate is %d ticks, want 132", bd.End-bd.Tick)
	}
}

// TestRoles checks the roles of the demo's tracks.
func TestRoles(t *testing.T) {
	r := mustRead(t, demoPath(), Options{})
	want := map[string]string{"kit": "drums", "clave": "drums", "bass": "bass", "keys": "chords", "lead": "line"}
	if len(r.Tracks) != 5 {
		t.Fatalf("tracks: %d", len(r.Tracks))
	}
	for _, track := range r.Tracks {
		if track.Role != want[track.ID] {
			t.Errorf("track %s has role %s, want %s", track.ID, track.Role, want[track.ID])
		}
	}
	// --bass names the bass: here the lead.
	r = mustRead(t, demoPath(), Options{Bass: "lead"})
	for _, track := range r.Tracks {
		if track.ID == "lead" && track.Role != "bass" {
			t.Errorf("lead role %s with --bass lead", track.Role)
		}
		if track.ID == "bass" && track.Role != "line" {
			t.Errorf("bass role %s when lead is the bass", track.Role)
		}
	}
	if _, err := ReadProject(nil, nil, Options{Bass: "nope"}); err == nil {
		t.Errorf("a nil project must be refused")
	}
}

// walkScores lists every score under examples/ and every style starter.
func walkScores(t testing.TB) []string {
	t.Helper()
	var paths []string
	for _, root := range []string{"examples", filepath.Join("internal", "styles", "cards", "styles")} {
		_ = filepath.WalkDir(filepath.Join(repoRoot(), root), func(path string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(path, ".cicada") {
				paths = append(paths, path)
			}
			return nil
		})
	}
	sort.Strings(paths)
	return paths
}

// exportCount is the number of notes the MIDI export writes for the first
// bars of a project, over every chunk.
func exportCount(t testing.TB, p *project.Project, bars int) int {
	t.Helper()
	file, err := smf.FromProject(p, bars)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, chunk := range file.Tracks {
		n += len(chunk.Notes)
	}
	return n
}

// TestEveryNoteNamedOrCounted reads every score under examples/ and every
// style starter that checks. The events' notes equal the export's notes, and
// each event has a written step that agrees with its pattern, or a stated
// origin (a performance pattern, or the MIDI effects that made it). The count
// of unnamed notes is 0.
func TestEveryNoteNamedOrCounted(t *testing.T) {
	read, skipped, named, generated := 0, 0, 0, 0
	for _, path := range walkScores(t) {
		score, p, ok := loadFile(t, path)
		if !ok {
			skipped++
			continue
		}
		r, err := ReadProject(score, p, Options{})
		if err != nil {
			skipped++
			t.Logf("skipped %s: %v", rel(path), err)
			continue
		}
		read++
		total := 0
		for _, e := range r.Events {
			total += e.Notes
			if e.Named {
				named++
			} else if e.Origin != "" {
				generated++
			} else {
				t.Errorf("%s: unnamed event %+v", rel(path), e)
			}
		}
		if want := exportCount(t, p, r.Score.BarsRead); total != want {
			t.Errorf("%s: events hold %d notes, the export writes %d", rel(path), total, want)
		}
		for _, limit := range r.Limits {
			if strings.Contains(limit, "could not be named") {
				t.Errorf("%s: %s", rel(path), limit)
			}
		}
	}
	t.Logf("read %d scores (%d skipped: they do not compile alone); %d named events, %d generated or performed events, 0 unnamed", read, skipped, named, generated)
	if read < 100 {
		t.Errorf("only %d scores read", read)
	}
}

func rel(path string) string {
	if r, err := filepath.Rel(repoRoot(), path); err == nil {
		return r
	}
	return path
}

// TestNamesAgreeWithPattern checks every named event against its pattern,
// from the pattern's own data and not from the code that named it.
func TestNamesAgreeWithPattern(t *testing.T) {
	checked := 0
	for _, path := range walkScores(t) {
		score, p, ok := loadFile(t, path)
		if !ok {
			continue
		}
		r, err := ReadProject(score, p, Options{})
		if err != nil {
			continue
		}
		patterns := map[string]*project.Pattern{}
		for i := range p.Patterns {
			patterns[p.Patterns[i].ID] = &p.Patterns[i]
		}
		for _, e := range r.Events {
			if !e.Named {
				continue
			}
			pat := patterns[e.Pattern]
			if pat == nil || e.Step < 0 || e.Step >= int(pat.Steps) {
				t.Errorf("%s: %+v names no step of its pattern", rel(path), e)
				continue
			}
			checked++
			if e.Drum {
				steps := pat.Lanes[e.Lane]
				if e.Step >= len(steps) || steps[e.Step] == nil {
					t.Errorf("%s: %s/%s step %d has no hit", rel(path), e.Pattern, e.Lane, e.Step)
				}
				laneNote := -1
				for lane := range drum.Names {
					if drum.Names[lane] == e.Lane {
						laneNote = int(drum.MIDINotes[lane])
					}
				}
				if len(e.Pitches) != 1 || e.Pitches[0] != laneNote {
					t.Errorf("%s: lane %s has note %d, event has %v", rel(path), e.Lane, laneNote, e.Pitches)
				}
				continue
			}
			st := pat.Data[e.Step]
			if st == nil {
				t.Errorf("%s: %s step %d is a rest", rel(path), e.Pattern, e.Step)
				continue
			}
			have := map[int]bool{int(uint8(int(st.Note) + int(pat.Transpose))): true}
			for _, n := range st.Notes {
				have[int(uint8(n+int(pat.Transpose)))] = true
			}
			for _, pitch := range e.Pitches {
				if !have[pitch] {
					t.Errorf("%s: %s step %d holds %v, event has pitch %d", rel(path), e.Pattern, e.Step, st, pitch)
				}
			}
		}
	}
	t.Logf("%d named events agree with their pattern step", checked)
}

// TestArrangementSpans reads a score with an arrangement: the performance
// pattern's notes have the origin "performance" and the step pattern's notes
// are named.
func TestArrangementSpans(t *testing.T) {
	r := mustRead(t, filepath.Join(repoRoot(), "examples", "arrangement-audition.cicada"), Options{})
	named, performed := 0, 0
	for _, e := range r.Events {
		switch {
		case e.TrackID == "bed" && e.Named && e.Pattern == "accompaniment":
			named++
		case e.TrackID == "melody" && e.Origin == "performance" && e.Pattern == "picked":
			performed++
		default:
			t.Errorf("unexpected event %+v", e)
		}
	}
	if named == 0 || performed != 2 {
		t.Errorf("named %d, performed %d (the performance pattern has 2 notes in its one placement)", named, performed)
	}
	if want := "pattern picked is a performance pattern: its notes are read, and they have no steps to repair"; !contains(r.Limits, want) {
		t.Errorf("limits %q lack %q", r.Limits, want)
	}
	// The bed plays steps 0 and 2 of 4 every bar: its first event.
	bed := eventsOf(r, "bed")
	if bed[0].Step != 0 || bed[1].Step != 2 || bed[0].Bar != 1 || bed[0].Scene != "" {
		t.Errorf("bed events: %+v %+v", bed[0], bed[1])
	}
}

// TestMIDIEffectsAreGenerated checks, on
// examples/midi-fx.cicada: the project keeps the written steps (Data) of a
// pattern with MIDI effects, and the notes the effects make have the origin
// "generated by <effect>".
func TestMIDIEffectsAreGenerated(t *testing.T) {
	path := filepath.Join(repoRoot(), "examples", "midi-fx.cicada")
	score, p, ok := loadFile(t, path)
	if !ok {
		t.Fatal("midi-fx does not compile")
	}
	for _, pat := range p.Patterns {
		written := 0
		for _, st := range pat.Data {
			if st != nil {
				written++
			}
		}
		if pat.MIDIFX != nil && written == 0 {
			t.Errorf("pattern %s has MIDI effects and no written steps in Data", pat.ID)
		}
	}
	r, err := ReadProject(score, p, Options{})
	if err != nil {
		t.Fatal(err)
	}
	origins := map[string]string{}
	for _, e := range r.Events {
		if e.Origin != "" {
			origins[e.Pattern] = e.Origin
		}
		if !e.Explained() {
			t.Errorf("unexplained event %+v", e)
		}
	}
	t.Logf("origins: %v", origins)
	if origins["run"] != "generated by arp" {
		t.Errorf("run: %q", origins["run"])
	}
	if origins["stack"] != "generated by chord + strum" {
		t.Errorf("stack: %q", origins["stack"])
	}
	if !contains(r.Limits, "pattern run uses arp, chord or strum: the notes it makes are read, and repairs are not offered") {
		t.Errorf("limits: %q", r.Limits)
	}
}

// TestRestsAreNil checks that a rest in Data or Lanes is a nil
// pointer, and each drum lane has its own note.
func TestRestsAreNil(t *testing.T) {
	_, p, ok := loadFile(t, demoPath())
	if !ok {
		t.Fatal("demo")
	}
	var beat, tune *project.Pattern
	for i := range p.Patterns {
		switch p.Patterns[i].ID {
		case "beat":
			beat = &p.Patterns[i]
		case "tune":
			tune = &p.Patterns[i]
		}
	}
	if beat.Lanes["bd"][1] != nil || beat.Lanes["bd"][0] == nil || beat.Lanes["ch"][0] != nil {
		t.Errorf("drum rests are not nil: %v %v", beat.Lanes["bd"][:2], beat.Lanes["ch"][:1])
	}
	if tune.Data[1] != nil || tune.Data[0] == nil {
		t.Errorf("melodic rests are not nil: %v", tune.Data[:2])
	}
	seen := map[uint8]bool{}
	for _, n := range drum.MIDINotes {
		if seen[n] {
			t.Errorf("two lanes share MIDI note %d", n)
		}
		seen[n] = true
	}
}

// TestAuthoredKitIsDrums checks that a kit that binds lanes to
// pitched instruments still counts as a drum track.
func TestAuthoredKitIsDrums(t *testing.T) {
	path := filepath.Join(repoRoot(), "examples", "authored-kit.cicada")
	score, p, ok := loadFile(t, path)
	if !ok {
		t.Fatal("authored-kit does not compile")
	}
	cfg, err := project.CompileNoteSchedule(p)
	if err != nil {
		t.Fatal(err)
	}
	drums := 0
	for _, kind := range cfg.TrackKinds {
		if kind == engine.VoiceDrums {
			drums++
		}
	}
	if drums == 0 {
		t.Fatal("no track of the authored kit example is a drum track")
	}
	r, err := ReadProject(score, p, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, track := range r.Tracks {
		if track.Role == TrackDrums && track.Events == 0 {
			t.Errorf("drum track %s has no events", track.ID)
		}
	}
	for _, e := range r.Events {
		if e.Drum && !e.Named {
			t.Errorf("unnamed drum event %+v", e)
		}
	}
}

// feelScore writes one pitched and one drum pattern, with or without feel.
func feelScore(feel bool) string {
	drumsFeel, lineFeel := "", ""
	if feel {
		drumsFeel = "  swing = 60%\n  swing_ch = 70%\n  nudge_sd = 8ms\n"
		lineFeel = "  swing = 58%\n  nudge = 5ms\n"
	}
	return `cicada 2
tempo 100
key a minor
track kit drums {}
track lead acid { octave = 4 }
pattern beat drums {
` + drumsFeel + `  bd: X... .... X.x. ....
  sd: .... X... .... X...
  ch: xxxx xxxx xxxx xxxx
}
pattern line {
` + lineFeel + `  1 . 3 5 . 6 . 1 . . 2 3 . 5 . .
}
scene main { kit = beat lead = line }
song { main*3 }
`
}

// TestSwingAndNudgeKeepNames checks that a step's name does not depend on
// swing, lane swing or nudge: the same score with and without feel gives the
// same pattern, step, lane and bar for every event, at different ticks.
func TestSwingAndNudgeKeepNames(t *testing.T) {
	plain := mustRead(t, writeScore(t, feelScore(false)), Options{})
	swung := mustRead(t, writeScore(t, feelScore(true)), Options{})
	if len(plain.Events) != len(swung.Events) {
		t.Fatalf("%d events without feel, %d with", len(plain.Events), len(swung.Events))
	}
	key := func(e Event) string {
		return fmt.Sprintf("%s/%s/%s/%d/bar%d/n%d", e.TrackID, e.Pattern, e.Lane, e.Step, e.Bar, e.Nominal)
	}
	var a, b []string
	moved := 0
	for _, e := range plain.Events {
		a = append(a, key(e))
	}
	for _, e := range swung.Events {
		b = append(b, key(e))
		if !e.Named {
			t.Errorf("unnamed with feel: %+v", e)
		}
		if e.Tick != e.Nominal {
			moved++
		}
	}
	sort.Strings(a)
	sort.Strings(b)
	if strings.Join(a, " ") != strings.Join(b, " ") {
		t.Errorf("names differ with feel:\n%v\n%v", a, b)
	}
	if moved == 0 {
		t.Errorf("no event moved off its grid: the feel did nothing")
	}
	t.Logf("%d of %d events play off their grid; every one keeps its name", moved, len(swung.Events))
}

// TestTiesSlidesRatchetsTranspose checks how the export writes ties, slides,
// ratchets and transpose, and how the reading names them.
func TestTiesSlidesRatchetsTranspose(t *testing.T) {
	source := `cicada 2
tempo 120
key c major
track lead acid { octave = 4 }
pattern a steps = 8 {
  transpose = 5
  1 - - 3~ 5 . . 1*3
}
scene main { lead = a }
song { main*2 }
`
	r := mustRead(t, writeScore(t, source), Options{})
	events := eventsOf(r, "lead")
	// An 8-step pattern in a 4/4 bar of sixteenths plays twice a bar.
	var steps []int
	for _, e := range events {
		if e.Bar == 1 {
			steps = append(steps, e.Step)
		}
	}
	if len(steps) != 8 || fmt.Sprint(steps[:4]) != fmt.Sprint(steps[4:]) {
		t.Fatalf("steps of bar 1: %v", steps)
	}
	steps = steps[:4]
	// A tie writes no note of its own: steps 1 and 2 hold step 0's note; a
	// slide (3~) is a note of its own; the rest is silent.
	if fmt.Sprint(steps) != "[0 3 4 7]" {
		t.Fatalf("steps of bar 1: %v", steps)
	}
	tied := events[0]
	// A tied note runs to the end of its last tied step (the gate applies to
	// a note that is not tied on); a slide runs one tick into the next note.
	if tied.End-tied.Tick != 3*240 {
		t.Errorf("the tied note is %d ticks, want 720", tied.End-tied.Tick)
	}
	if slide := events[1]; slide.End-slide.Tick != 240+1 {
		t.Errorf("the slid note is %d ticks, want 241", slide.End-slide.Tick)
	}
	if events[0].Pitches[0] != 60+5 {
		t.Errorf("transpose: pitch %d, want 65", events[0].Pitches[0])
	}
	last := events[3]
	if last.Step != 7 || last.Ratchet != 3 || last.Notes != 3 {
		t.Errorf("ratchet event: %+v", last)
	}
	if events[0].Written != "1" || events[1].Written != "3~" || events[1].Pitches[0] != 64+5 {
		t.Errorf("written text: %+v %+v", events[0], events[1])
	}
}

// TestChainAndSceneWalk reads a chained track and a scene that turns a track
// off and one that keeps it.
func TestChainAndSceneWalk(t *testing.T) {
	r := mustRead(t, filepath.Join(repoRoot(), "examples", "section-chain.cicada"), Options{})
	var seen []string
	for _, e := range r.Events {
		if !e.Named {
			t.Errorf("unnamed %+v", e)
		}
		seen = append(seen, fmt.Sprintf("%s:%d", e.Pattern, e.Step))
	}
	t.Logf("chain: %v", seen)
	if len(seen) == 0 || seen[0] != "intro:0" {
		t.Errorf("chain starts with %v", seen)
	}
	source := `cicada 2
tempo 120
key c major
track a acid { octave = 4 }
track b acid { octave = 3 }
pattern one steps = 4 { 1 . 3 . }
pattern two steps = 4 { 5 . . 5 }
pattern three steps = 4 { 5 . . 5 }
scene s1 { a = one b = two }
scene s2 { b = off }
scene s3 { a = three }
song { s1 s2*2 s3 }
`
	r = mustRead(t, writeScore(t, source), Options{})
	byBar := map[int]map[string]string{}
	for _, e := range r.Events {
		if !e.Named {
			t.Errorf("unnamed %+v", e)
		}
		if byBar[e.Bar] == nil {
			byBar[e.Bar] = map[string]string{}
		}
		byBar[e.Bar][e.TrackID] = e.Pattern + "@" + e.Scene
	}
	want := []map[string]string{
		{"a": "one@s1", "b": "two@s1"},
		{"a": "one@s2"},
		{"a": "one@s2"},
		{"a": "three@s3"},
	}
	for i, w := range want {
		if fmt.Sprint(byBar[i+1]) != fmt.Sprint(w) {
			t.Errorf("bar %d: %v, want %v", i+1, byBar[i+1], w)
		}
	}
}

// TestMeterNineEight reads a 9/8 2+2+2+3 score: bars and beats come from the
// project's meter map.
func TestMeterNineEight(t *testing.T) {
	source := `cicada 2
tempo 120
meter 9/8 2+2+2+3
key c major
track lead acid { octave = 4 }
pattern a steps = 18 { step = 1/16 1 . . . 3 . . . 5 . . . 3 . . . 1 . }
scene main { lead = a }
song { main*3 }
`
	r := mustRead(t, writeScore(t, source), Options{})
	if r.Score.Meter != "9/8" || r.Score.BarsRead != 3 {
		t.Fatalf("score: %+v", r.Score)
	}
	m := r.Meter
	if m.Beats != 9 || m.Unit != 8 || fmt.Sprint(m.Groups) != "[2 2 2 3]" || m.BarTicks != 4320 || m.BeatTicks != 480 || m.TactusTicks != 960 {
		t.Fatalf("meter: %+v", m)
	}
	want := [][]int64{{0}, {0, 960, 1920, 2880}}
	for i, level := range want {
		if fmt.Sprint(m.Levels[i]) != fmt.Sprint(level) {
			t.Errorf("level %d: %v, want %v", i, m.Levels[i], level)
		}
	}
	for _, e := range r.Events {
		bar, offset := int(e.Nominal/4320)+1, e.Nominal%4320
		if e.Bar != bar || e.Offset != offset {
			t.Errorf("event at %d is in bar %d offset %d, want %d and %d", e.Nominal, e.Bar, e.Offset, bar, offset)
		}
	}
	if r.Events[len(r.Events)-1].Bar != 3 {
		t.Errorf("last event bar %d", r.Events[len(r.Events)-1].Bar)
	}
}

// TestMeterDefault checks the default meter: 4/4 with groups 2+2.
func TestMeterDefault(t *testing.T) {
	r := mustRead(t, demoPath(), Options{})
	m := r.Meter
	if m.Beats != 4 || m.Unit != 4 || fmt.Sprint(m.Groups) != "[2 2]" || m.BarTicks != 3840 || m.BeatTicks != 960 || m.TactusTicks != 960 {
		t.Fatalf("meter: %+v", m)
	}
	if len(m.Levels) != 5 || fmt.Sprint(m.Levels[1]) != "[0 1920]" {
		t.Errorf("levels: %v", m.Levels)
	}
	if fmt.Sprint(r.Key.PCs) != "[0 2 4 5 7 9 11]" || r.Key.Root != "a" || r.Key.Scale != "minor" {
		t.Errorf("key: %+v", r.Key)
	}
}

// TestFromAndBars reads part of a song.
func TestFromAndBars(t *testing.T) {
	r := mustRead(t, demoPath(), Options{From: 2, Bars: 2})
	if r.Score.FromBar != 2 || r.Score.BarsRead != 2 {
		t.Fatalf("score: %+v", r.Score)
	}
	for _, e := range r.Events {
		if e.Bar < 2 || e.Bar > 3 {
			t.Errorf("event in bar %d", e.Bar)
		}
	}
	score, p, _ := loadFile(t, demoPath())
	if _, err := ReadProject(score, p, Options{From: 5}); err == nil {
		t.Errorf("--from 5 on a 4-bar song must be refused")
	}
}

// TestLongSongIsCut reads a song of more than 256 bars: the first 256 and the limit.
func TestLongSongIsCut(t *testing.T) {
	source := `cicada 2
tempo 120
key c major
track lead acid { octave = 4 }
pattern a steps = 4 { 1 . 3 . }
scene main { lead = a }
song { main*300 }
`
	r := mustRead(t, writeScore(t, source), Options{})
	if r.Score.BarsRead != 256 || !contains(r.Limits, "read 256 of 300 bars") {
		t.Errorf("bars read %d, limits %q", r.Score.BarsRead, r.Limits)
	}
}

// TestAudioTrackIsLimited checks the limit text for an audio track.
func TestAudioTrackIsLimited(t *testing.T) {
	var found bool
	for _, path := range walkScores(t) {
		score, p, ok := loadFile(t, path)
		if !ok {
			continue
		}
		cfg, err := project.CompileNoteSchedule(p)
		if err != nil {
			continue
		}
		hasAudio := false
		for _, kind := range cfg.TrackKinds {
			hasAudio = hasAudio || kind == engine.VoiceAudio
		}
		if !hasAudio {
			continue
		}
		r, err := ReadProject(score, p, Options{})
		if err != nil {
			continue
		}
		found = true
		ok = false
		for _, limit := range r.Limits {
			ok = ok || strings.HasSuffix(limit, " is audio and is not read")
		}
		if !ok {
			t.Errorf("%s has an audio track and no limit for it: %q", rel(path), r.Limits)
		}
		break
	}
	if !found {
		t.Skip("no example has an audio track that reads alone")
	}
}

// TestDeterministicJSON reads the demo twice and checks the JSON is byte for
// byte the same, that every list is an array and not null, and that the
// document decodes into its own type with no unknown field.
func TestDeterministicJSON(t *testing.T) {
	a, err := mustRead(t, demoPath(), Options{}).MarshalIndented()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := mustRead(t, demoPath(), Options{}).MarshalIndented()
	if string(a) != string(b) {
		t.Fatal("two readings of one score differ")
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(a, &top); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tracks", "rhythms", "cross_rhythms", "polymetre", "chords", "harmony", "progressions", "lines", "doublings", "findings", "limits"} {
		if string(top[name]) == "null" || len(top[name]) == 0 || top[name][0] != '[' {
			t.Errorf("%s is %s, want a list", name, top[name])
		}
	}
	for _, name := range []string{"schema", "ok", "profile", "options", "score", "declared", "meter", "key", "reasons"} {
		if _, ok := top[name]; !ok {
			t.Errorf("document has no %s", name)
		}
	}
	if string(top["schema"]) != `"cicada.theory.v1"` || len(top["findings"]) < 3 || top["findings"][0] != '[' {
		t.Errorf("schema %s findings %s", top["schema"], top["findings"])
	}
	var found []struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(top["findings"], &found)
	if len(found) != 1 || found[0].Code != "note_outside_key" { // voicing_jump is off (see jumpExcess)
		t.Errorf("the demo's findings in loop: %+v", found)
	}
	var reasons struct {
		ByReason map[string]int `json:"by_reason"`
	}
	_ = json.Unmarshal(top["reasons"], &reasons)
	if reasons.ByReason == nil {
		t.Errorf("by_reason is null: %s", top["reasons"])
	}
	var again Report
	dec := json.NewDecoder(strings.NewReader(string(a)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&again); err != nil {
		t.Errorf("the document does not decode into Report: %v", err)
	}
	var meter struct {
		Levels [][]int64 `json:"levels"`
		Groups []int     `json:"groups"`
	}
	_ = json.Unmarshal(top["meter"], &meter)
	if len(meter.Levels) == 0 || len(meter.Groups) == 0 {
		t.Errorf("meter: %s", top["meter"])
	}
}

// TestEveryReadIsDeterministic reads each score of the corpus twice.
func TestEveryReadIsDeterministic(t *testing.T) {
	n := 0
	for i, path := range walkScores(t) {
		if i%7 != 0 { // a spread of about a seventh keeps the test short
			continue
		}
		score, p, ok := loadFile(t, path)
		if !ok {
			continue
		}
		var out [2]string
		for k := range out {
			r, err := ReadProject(score, p, Options{})
			if err != nil {
				break
			}
			data, _ := r.MarshalIndented()
			ev, _ := json.Marshal(r.Events)
			out[k] = string(data) + string(ev)
		}
		if out[0] != out[1] {
			t.Errorf("%s: two readings differ", rel(path))
		}
		n++
	}
	t.Logf("%d scores read twice", n)
}

// TestSectionOrder checks the text report prints its sections in the order of
// the transcript, with the tracks and limits after them.
func TestSectionOrder(t *testing.T) {
	r := mustRead(t, demoPath(), Options{})
	r.Score.Path = "main.cicada"
	var out strings.Builder
	order := func(r *Report, headings []string) string {
		out.Reset()
		r.WriteText(&out)
		text := out.String()
		last := -1
		for _, heading := range headings {
			at := strings.Index(text, heading)
			if at < 0 {
				t.Fatalf("no section %q in\n%s", heading, text)
			}
			if at < last {
				t.Errorf("section %q is out of order", heading)
			}
			last = at
		}
		return text
	}
	// Every section the demo prints, in the order of the transcript: the first
	// line, then rhythm, chords, progressions, lines and tracks. Findings and
	// limits are added by hand below, because they come from later items.
	text := order(r, []string{"\nrhythm\n", "\nchords\n", "\nprogressions\n", "\nlines\n", "\ntracks\n"})
	if !strings.HasPrefix(text, "main.cicada: 4 bars of 4/4 at 100 BPM, key a minor, profile loop. Notes are read as playback plays them; nothing is rendered.\n") {
		t.Errorf("first line: %q", strings.SplitN(text, "\n", 2)[0])
	}
	r.Findings = append(r.Findings, Finding{})
	r.Limits = append(r.Limits, "a limit")
	order(r, []string{"\nrhythm\n", "\nchords\n", "\nprogressions\n", "\nlines\n", "\nfindings\n", "\ntracks\n", "\nlimits\n"})
}

// TestFormatMilli prints tempos.
func TestFormatMilli(t *testing.T) {
	for milli, want := range map[int]string{100000: "100", 98500: "98.5", 120250: "120.25", 90001: "90.001", 20000: "20"} {
		if got := formatMilli(milli); got != want {
			t.Errorf("formatMilli(%d) = %s, want %s", milli, got, want)
		}
	}
}

// TestFixPlan checks the rules of --fix-plan on findings made by hand.
func TestFixPlan(t *testing.T) {
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	step := func(i int) *int { return &i }
	r := &Report{Score: ScoreInfo{Revision: "abc"}, Findings: []Finding{
		{Code: "note_outside_key", Where: Where{Track: "lead", Pattern: "tune", Step: step(6)}, Repairs: []Repair{
			{Label: "a", Intents: []json.RawMessage{raw(`{"kind":"setpitch","entity":"step:tune/6","pitch":76}`)}},
			{Label: "b", Intents: []json.RawMessage{raw(`{"kind":"setpitch","entity":"step:tune/6","pitch":74}`)}}}},
		{Code: "voicing_jump", Where: Where{Track: "keys", Pattern: "pad", Step: step(2)}, Repairs: []Repair{
			{Label: "c", Intents: []json.RawMessage{raw(`{"kind":"setchord","entity":"step:pad/2","notes":[57,60,65],"hold":2}`)}}}},
		{Code: "voicing_jump", Where: Where{Track: "keys", Pattern: "pad", Step: step(0)}, Repairs: []Repair{
			{Label: "d", Intents: []json.RawMessage{raw(`{"kind":"setchord","entity":"step:pad/0","notes":[52,57,60],"hold":2}`)}},
			{Label: "e", Intents: []json.RawMessage{raw(`{"kind":"revoicechords","entity":"pattern:pad","low":48,"high":72}`)}}}},
		{Code: "note_outside_key", Where: Where{Track: "lead", Pattern: "tune", Step: step(6)}, Repairs: []Repair{
			{Label: "dup", Intents: []json.RawMessage{raw(`{"kind":"setpitch","entity":"step:tune/6","pitch":70}`)}}}},
		{Code: "chord_outside_modes", Where: Where{Track: "keys", Pattern: "pad"}},
	}}
	plan := r.FixPlan()
	var kinds []string
	for _, in := range plan.Intents {
		kinds = append(kinds, string(in))
	}
	want := []string{
		`{"kind":"setpitch","entity":"step:tune/6","pitch":76}`,
		`{"kind":"revoicechords","entity":"pattern:pad","low":48,"high":72}`,
	}
	if fmt.Sprint(kinds) != fmt.Sprint(want) || plan.Version != 1 || plan.Revision != "abc" {
		t.Errorf("plan: %+v", plan)
	}
	var sb strings.Builder
	if err := (&Report{Score: ScoreInfo{Revision: "r"}}).WriteFixPlan(&sb); err != nil || !strings.Contains(sb.String(), `"intents": []`) {
		t.Errorf("empty plan: %q %v", sb.String(), err)
	}
	// Findings sort by the order of the table of codes, then track, pattern, step.
	r.Findings = []Finding{{Code: "voicing_jump", Where: Where{Track: "b"}}, {Code: "note_outside_key", Where: Where{Track: "z"}}, {Code: "note_outside_key", Where: Where{Track: "a"}}}
	r.finish()
	if r.Findings[0].Where.Track != "a" || r.Findings[1].Where.Track != "z" || r.Findings[2].Code != "voicing_jump" {
		t.Errorf("order: %+v", r.Findings)
	}
	if r.HasSeverity("warn") {
		t.Errorf("no warn here")
	}
	r.Findings[0].Severity = SeverityInfo
	if r.HasSeverity("warn") || !r.HasSeverity("info") {
		t.Errorf("an info is not a warn but is an info")
	}
}

// TestValidateOptions checks the refusals and their codes.
func TestValidateOptions(t *testing.T) {
	cases := []struct {
		o    Options
		code string
	}{
		{Options{Profile: "wild"}, "unknown_profile"},
		{Options{Timelines: []TimelineDecl{{Track: "c", Lane: "rs", Timeline: "nope"}}}, "unknown_timeline"},
		{Options{Timelines: []TimelineDecl{{Track: "c", Lane: "xx", Timeline: "tresillo"}}}, "usage"},
		{Options{Roles: map[string]string{"p": "wild"}}, "usage"},
		{Options{SceneKeys: map[string]KeySpec{"s": {Root: 0, Scale: "wild"}}}, "bad_key"},
		{Options{From: -1}, "usage"},
		{Options{FailOn: "bad"}, "usage"},
	}
	for _, tc := range cases {
		err := ValidateOptions(tc.o)
		var oe *OptionError
		if err == nil || !asOptionError(err, &oe) || oe.Code != tc.code {
			t.Errorf("%+v: %v, want code %s", tc.o, err, tc.code)
		}
	}
	score, p, _ := loadFile(t, demoPath())
	for name, tc := range map[string]struct {
		o    Options
		code string
	}{
		"unknown track":    {Options{Bass: "nope"}, "unknown_track"},
		"timeline track":   {Options{Timelines: []TimelineDecl{{Track: "nope", Lane: "rs", Timeline: "tresillo"}}}, "unknown_track"},
		"timeline pitched": {Options{Timelines: []TimelineDecl{{Track: "lead", Lane: "rs", Timeline: "tresillo"}}}, "usage"},
		"unknown pattern":  {Options{Roles: map[string]string{"nope": "fill"}}, "unknown_pattern"},
		"unknown scene":    {Options{SceneKeys: map[string]KeySpec{"nope": {Root: 9, Scale: "major"}}}, "unknown_scene"},
	} {
		_, err := ReadProject(score, p, tc.o)
		var oe *OptionError
		if err == nil || !asOptionError(err, &oe) || oe.Code != tc.code {
			t.Errorf("%s: %v, want code %s", name, err, tc.code)
		}
	}
	// Good options are carried in the document.
	r, err := ReadProject(score, p, Options{Profile: ProfileVoices, Style: "afrobeats", Bass: "bass", FailOn: "warn", FixPlan: true,
		Timelines: []TimelineDecl{{Track: "clave", Lane: "rs", Timeline: "son-clave-3-2"}},
		Roles:     map[string]string{"son": "timeline"}, SceneKeys: map[string]KeySpec{"a": {Root: 9, Scale: "major"}}})
	if err != nil {
		t.Fatal(err)
	}
	if r.Profile != "voices" || r.Options.Timelines[0] != "clave/rs=son-clave-3-2" || r.Options.Roles[0] != "son=timeline" || r.Options.SceneKeys[0] != "a=a-major" || !r.Options.FixPlan || r.Options.FailOn != "warn" {
		t.Errorf("options: %+v", r.Options)
	}
	if r.Declared.Timelines[0].From != "flag" || r.Declared.Style != "afrobeats" || r.Declared.Bass != "bass" || r.Declared.SceneKeys[0].Scale != "major" {
		t.Errorf("declared: %+v", r.Declared)
	}
}

func asOptionError(err error, target **OptionError) bool {
	oe, ok := err.(*OptionError)
	if ok {
		*target = oe
	}
	return ok
}

// TestKeyAndNames covers the key helpers.
func TestKeyAndNames(t *testing.T) {
	if NoteName(75) != "d#5" || NoteName(67) != "g4" || NoteName(60) != "c4" || NoteName(0) != "c-1" {
		t.Errorf("names: %s %s %s %s", NoteName(75), NoteName(67), NoteName(60), NoteName(0))
	}
	k, ok := ParseKeySpec("f#-dorian")
	if !ok || k.Root != 6 || k.String() != "f#-dorian" {
		t.Errorf("%+v %v", k, ok)
	}
	for _, bad := range []string{"", "c", "c-", "h-major", "c-wild", "cc-major", "c#b-major"} {
		if _, ok := ParseKeySpec(bad); ok {
			t.Errorf("%q must not parse", bad)
		}
	}
	// A minor and C major share seven notes; harmonic minor adds the leading tone.
	minor, _ := KeySpec{Root: 9, Scale: "minor"}.PCs()
	major, _ := KeySpec{Root: 0, Scale: "major"}.PCs()
	harmonic, _ := KeySpec{Root: 9, Scale: "harmonic"}.PCs()
	if minor != major || harmonic.Len() != 8 {
		t.Errorf("minor %v major %v harmonic %v", minor.Members(), major.Members(), harmonic.Members())
	}
	for _, scale := range Scales {
		if _, ok := (KeySpec{Scale: scale}).PCs(); !ok {
			t.Errorf("scale %s has no note set", scale)
		}
	}
}

// TestCodesAndTimelines checks the tables the command lists.
func TestCodesAndTimelines(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range Codes() {
		if seen[c.Code] || c.Tests == "" || c.Source == "" || c.SourceRef == "" {
			t.Errorf("bad code row %+v", c)
		}
		seen[c.Code] = true
		if c.Severity.None != SeverityOff || c.Severity.Of(ProfileNone) != SeverityOff {
			t.Errorf("%s is on in profile none", c.Code)
		}
	}
	if len(Codes()) != 17 {
		t.Errorf("%d codes, want the 17 codes of the table", len(Codes()))
	}
	table := TimelineTable()
	if len(table) == 0 {
		t.Fatal("no timelines")
	}
	for _, e := range table {
		if e.Steps != len(e.Row) || len(e.Onsets) != e.Euclid.K || e.Euclid.N != e.Steps {
			t.Errorf("timeline %+v", e)
		}
		if e.ID == "son-clave-3-2" && (e.Euclid.Is || e.Euclid.Distance != 1) {
			t.Errorf("son clave: %+v", e.Euclid)
		}
		if e.ID == "tresillo" && !e.Euclid.Is {
			t.Errorf("tresillo: %+v", e.Euclid)
		}
	}
}

var _ = os.Stdout

// TestExpressiveExportIsUndone finds scores whose export is rewritten for
// per-note expression (scaled ticks, extra MPE chunks) and checks the events
// still sit inside the song and all notes are named.
func TestExpressiveExportIsUndone(t *testing.T) {
	scaled, extra := 0, 0
	for _, path := range walkScores(t) {
		score, p, ok := loadFile(t, path)
		if !ok {
			continue
		}
		r, err := ReadProject(score, p, Options{})
		if err != nil {
			continue
		}
		file, err := smf.FromProject(p, r.Score.BarsRead)
		if err != nil || file.PPQ == 960 {
			continue
		}
		scaled++
		if len(file.Tracks) > len(p.Tracks)+1 {
			extra++
		}
		end := p.MeterMap().BarStart(int64(r.Score.BarsRead))
		for _, e := range r.Events {
			if e.Tick >= end || !e.Explained() {
				t.Errorf("%s: event %+v", rel(path), e)
			}
		}
	}
	t.Logf("%d scores export with scaled ticks, %d of them with extra MPE chunks", scaled, extra)
	if scaled == 0 {
		t.Errorf("no example exercises the scaled export")
	}
}
