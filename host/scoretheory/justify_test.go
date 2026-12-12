package scoretheory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// ---- helpers ----

// testCompiler compiles a candidate score for edit.Apply, as the edit
// package's own tests do.
type testCompiler struct{}

func (testCompiler) Compile(source []byte, _ map[string][]byte) (*edit.Plan, error) {
	score, ds := notation.Parse(source)
	for _, d := range ds {
		if d.Severity == "error" {
			return nil, fmt.Errorf("%s", d.Message)
		}
	}
	p, ds := project.FromScore(score)
	for _, d := range ds {
		if d.Severity == "error" {
			return nil, fmt.Errorf("%s", d.Message)
		}
	}
	return project.EditPlan(p, source), nil
}

// readText reads a score given as text and sets the revision, as the command does.
func pitchText(t testing.TB, source string, o Options) *Report {
	t.Helper()
	r := mustRead(t, writeScore(t, source), o)
	r.Score.Revision = edit.Revision([]byte(source))
	return r
}

// applyIntents applies intents to a source in process.
func applyIntents(source string, intents []json.RawMessage) (string, error) {
	env := edit.Envelope{}
	body, _ := json.Marshal(EditEnvelope{Version: 1, Revision: edit.Revision([]byte(source)), Intents: intents})
	if err := json.Unmarshal(body, &env); err != nil {
		return "", err
	}
	result, err := edit.Apply([]byte(source), env, edit.Options{Compiler: testCompiler{}})
	if err != nil {
		return "", err
	}
	return string(result.Source), nil
}

// row writes n step tokens: a rest everywhere except the given steps.
func row(n int, at map[int]string) string {
	tokens := make([]string, n)
	for i := range tokens {
		tokens[i] = "."
		if s, ok := at[i]; ok {
			tokens[i] = s
		}
	}
	return strings.Join(tokens, " ")
}

// allRecs lists the reading of every tested event, in event order.
func allRecs(r *Report) []rec {
	m := newPitchModel(r.ctx, r)
	var out []rec
	for k, e := range r.Events {
		if m.tested(e) {
			out = append(out, m.evalAt(k))
		}
	}
	return out
}

// reasonsAt lists the reasons of the events of one pattern on one track at a
// step, in event order.
func reasonsAt(r *Report, track, pattern string, step int) []string {
	var out []string
	for _, rc := range allRecs(r) {
		if rc.ev.TrackID == track && rc.ev.Pattern == pattern && rc.ev.Step == step {
			out = append(out, rc.reason)
		}
	}
	return out
}

func findCode(r *Report, code string) []Finding {
	var out []Finding
	for _, f := range r.Findings {
		if f.Code == code {
			out = append(out, f)
		}
	}
	return out
}

func readFile(t testing.TB, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// ---- the demo ----

func TestDemoReasons(t *testing.T) {
	r := mustRead(t, demoPath(), Options{})
	count := func(track, pattern string) map[string]int {
		out := map[string]int{}
		for _, rc := range allRecs(r) {
			if rc.ev.TrackID == track && rc.ev.Pattern == pattern {
				out[rc.reason]++
			}
		}
		return out
	}
	if got := count("bass", "low"); got[reasonChordTone] != 24 || len(got) != 1 {
		t.Errorf("bass reasons = %v, want 24 chord_tone", got)
	}
	if got := count("keys", "pad"); got[reasonChord] != 8 || len(got) != 1 {
		t.Errorf("keys reasons = %v, want 8 chord", got)
	}
	want := map[int]string{0: reasonChordTone, 2: reasonPassing, 3: reasonChordTone, 6: reasonNone, 8: reasonChordTone, 10: reasonNeighbour, 11: reasonChordTone, 14: reasonFreeScaleTone}
	for step, reason := range want {
		got := reasonsAt(r, "lead", "tune", step)
		if len(got) != 4 {
			t.Fatalf("lead step %d has %d events, want 4", step, len(got))
		}
		for bar, g := range got {
			// The song ends after bar 4, so step 14 has no B there and stays a free scale tone.
			if g != reason {
				t.Errorf("lead step %d bar %d: reason %s, want %s", step, bar+1, g, reason)
			}
		}
	}
	if r.Reasons.Events != 24+8+32+44 || r.Reasons.None != 4 || r.Reasons.ByReason[reasonChordTone] != 24+16 {
		t.Errorf("Reasons = %+v", r.Reasons)
	}
}

func TestDemoFindings(t *testing.T) {
	enableJumpFindings(t)
	r := mustRead(t, demoPath(), Options{})
	if len(r.Findings) != 3 {
		t.Fatalf("%d findings, want 3", len(r.Findings))
	}
	// The spine sorts by code, track, pattern, then step. The two voicing_jump
	// findings are at steps 2 (Am to F) and 0 (F to Am), so F to Am comes
	// first; an earlier plan listed them the other way round.
	f := r.Findings[0]
	if f.Code != "note_outside_key" || f.Severity != "warn" || f.Where.Occurrences != 4 || *f.Where.Step != 6 || f.Where.Bar != 1 || f.Where.Written != "4#" || f.Where.Note != "d#5" {
		t.Errorf("note finding = %+v", f)
	}
	if len(f.Repairs) != 2 || string(f.Repairs[0].Intents[0]) != `{"kind":"setpitch","entity":"step:tune/6","pitch":76}` || string(f.Repairs[1].Intents[0]) != `{"kind":"setpitch","entity":"step:tune/6","pitch":74}` {
		t.Errorf("repairs = %+v", f.Repairs)
	}
	if f.Repairs[0].Label != "move it to e5 (chord tone of Am, 1 semitone up)" || f.Repairs[1].Label != "move it to d5 (escape tone, 1 semitone down)" {
		t.Errorf("labels = %q, %q", f.Repairs[0].Label, f.Repairs[1].Label)
	}
	wantMessage := "lead/tune step 7 (4#, d#5) in bar 1 is outside a minor, is not a tone of Am and does not move by semitone between two notes of the key"
	if f.Message != wantMessage {
		t.Errorf("message = %q", f.Message)
	}
	byStep := map[int]Finding{}
	for _, g := range r.Findings[1:] {
		if g.Code != "voicing_jump" || g.Severity != "info" || *g.Measured != 10 || g.Threshold.Kind != "max" || g.Threshold.Value != 5 {
			t.Errorf("jump finding = %+v", g)
		}
		byStep[*g.Where.Step] = g
	}
	am, fm := byStep[2], byStep[0] // Am to F lands on step 2; F to Am on step 0
	if string(am.Repairs[0].Intents[0]) != `{"kind":"setchord","entity":"step:pad/2","notes":[57,60,65],"hold":2}` || am.Repairs[0].Label != "voice F as a3 c4 f4" {
		t.Errorf("Am to F repair = %+v", am.Repairs[0])
	}
	if string(fm.Repairs[0].Intents[0]) != `{"kind":"setchord","entity":"step:pad/0","notes":[52,57,60],"hold":2}` || fm.Repairs[0].Label != "voice Am as e3 a3 c4" {
		t.Errorf("F to Am repair = %+v", fm.Repairs[0])
	}
	if am.Message != "keys/pad Am to F moves 11 semitones where 1 is enough" || am.Where.Occurrences != 4 || fm.Where.Occurrences != 3 {
		t.Errorf("Am to F = %+v", am)
	}
	if len(am.Repairs) != 2 || !strings.HasPrefix(am.Repairs[1].Label, "revoice pattern pad: motion 22 to 2 semitones") {
		t.Errorf("second repair = %+v", am.Repairs)
	}
}

func TestFixPlanEndToEnd(t *testing.T) {
	enableJumpFindings(t)
	source := readFile(t, demoPath())
	r := pitchText(t, source, Options{})
	plan := r.FixPlan()
	if len(plan.Intents) != 2 {
		t.Fatalf("plan has %d intents: %s", len(plan.Intents), plan.Intents)
	}
	if !strings.Contains(string(plan.Intents[0]), `"step:tune/6"`) || !strings.Contains(string(plan.Intents[1]), `"kind":"revoicechords"`) {
		t.Errorf("plan = %s", plan.Intents)
	}
	edited, err := applyIntents(source, plan.Intents)
	if err != nil {
		t.Fatal(err)
	}
	after := pitchText(t, edited, Options{})
	if len(after.Findings) != 0 {
		t.Errorf("after the plan %d findings remain: %+v", len(after.Findings), after.Findings)
	}
}

// ---- repairs, mechanically ----

func sameFinding(a, b Finding) bool {
	return a.Code == b.Code && a.Where.Track == b.Where.Track && a.Where.Pattern == b.Where.Pattern && stepOf(a.Where) == stepOf(b.Where) &&
		fmt.Sprint(a.Where.Steps) == fmt.Sprint(b.Where.Steps)
}

// checkRepairs applies every repair of every finding of a score, one at a
// time, and reads the result again: the finding must be gone and the count of
// findings must not rise. It returns how many repairs it applied.
func checkPitchRepairs(t *testing.T, name, source string, o Options) int {
	t.Helper()
	r := pitchText(t, source, o)
	applied := 0
	for _, f := range r.Findings {
		for i, repair := range f.Repairs {
			edited, err := applyIntents(source, repair.Intents)
			if err != nil {
				t.Errorf("%s: %s repair %d (%s): apply: %v", name, f.Code, i+1, repair.Label, err)
				continue
			}
			applied++
			after := pitchText(t, edited, o)
			for _, g := range after.Findings {
				if sameFinding(f, g) {
					t.Errorf("%s: %s repair %d (%s) leaves the finding: %s", name, f.Code, i+1, repair.Label, g.Message)
				}
			}
			if len(after.Findings) >= len(r.Findings) {
				t.Errorf("%s: %s repair %d (%s): findings %d before, %d after", name, f.Code, i+1, repair.Label, len(r.Findings), len(after.Findings))
			}
		}
	}
	return applied
}

func TestRepairsApply(t *testing.T) {
	enableJumpFindings(t)
	total := 0
	demo := readFile(t, demoPath())
	for _, profile := range []string{ProfileLoop, ProfileVoices} {
		total += checkPitchRepairs(t, "demo/"+profile, demo, Options{Profile: profile})
	}
	for _, c := range ladderCases() {
		for _, profile := range []string{ProfileLoop, ProfileVoices} {
			total += checkPitchRepairs(t, c.name+"/"+profile, c.source(), Options{Profile: profile})
		}
	}
	files, _ := filepath.Glob("testdata/findings/*.cicada")
	for _, f := range files {
		code := strings.TrimSuffix(filepath.Base(f), ".cicada")
		if profile, ok := pitchFixtures[code]; ok {
			total += checkPitchRepairs(t, code, readFile(t, f), Options{Profile: profile})
		}
	}
	if total < 20 {
		t.Errorf("only %d repairs were applied; the fixtures should offer more", total)
	}
	t.Logf("%d repairs applied and read again", total)
}

// ---- the ladder, one note at a time ----

type ladderCase struct {
	name    string
	meter   string // "4/4" or "7/8 2+2+3"
	pad     string // the chord pattern's steps, "" for none
	lead    string // the lead's steps
	bars    int
	x       int // the step in question
	reason  string
	profile string // "" means loop
}

func (c ladderCase) source() string {
	meter, leadStep, padStep := "meter 4/4", "1/16", "1/4"
	if c.meter != "4/4" {
		meter, leadStep, padStep = "meter "+c.meter, "1/8", "1/8"
	}
	var b strings.Builder
	b.WriteString("cicada 2\ntempo 120\n" + meter + "\nkey c major\n")
	if c.pad != "" {
		b.WriteString("track keys poly_keys { octave = 3 }\n")
	}
	b.WriteString("track lead acid { octave = 4 }\n")
	if c.pad != "" {
		fmt.Fprintf(&b, "pattern pad notes { step = %s gate = 100%% %s }\n", padStep, c.pad)
	}
	fmt.Fprintf(&b, "pattern tune { step = %s %s }\n", leadStep, c.lead)
	if c.pad != "" {
		b.WriteString("scene a { keys = pad lead = tune }\n")
	} else {
		b.WriteString("scene a { lead = tune }\n")
	}
	fmt.Fprintf(&b, "song { a*%d }\n", c.bars)
	return b.String()
}

func ladderCases() []ladderCase {
	const c4, c7 = "[1 3 5] - - -", "[1 3 5] - - - - - -"
	const dm4, dm7 = "[2 4 6 1] - - -", "[2 4 6 1] - - - - - -"
	r16 := func(bars int, at map[int]string) string { return row(16*bars, at) }
	r7 := func(bars int, at map[int]string) string { return row(7*bars, at) }
	return []ladderCase{
		// 4/4: sixteenth steps; beats are steps 0, 4, 8, 12.
		{"passing 4/4", "4/4", c4, r16(1, map[int]string{0: "3", 2: "2", 4: "1"}), 1, 2, reasonPassing, ""},
		{"neighbour 4/4", "4/4", c4, r16(1, map[int]string{0: "3", 2: "4", 4: "3"}), 1, 2, reasonNeighbour, ""},
		{"anticipation 4/4", "4/4", c4 + " [5 7 2] - - -", r16(2, map[int]string{0: "1", 14: "2", 16: "2"}), 2, 14, reasonAnticipation, ""},
		{"chromatic passing 4/4", "4/4", dm4, r16(1, map[int]string{0: "1", 2: "1#", 4: "2"}), 1, 2, reasonChromaticPassing, ""},
		{"chromatic neighbour 4/4", "4/4", dm4, r16(1, map[int]string{0: "2", 2: "2#", 4: "2"}), 1, 2, reasonChromaticNeighbor, ""},
		{"scale tone 4/4", "4/4", "", r16(1, map[int]string{2: "4"}), 1, 2, reasonScaleTone, ""},
		{"suspension 4/4", "4/4", c4 + " [2 4 6] - - -", r16(2, map[int]string{12: "3", 16: "3", 20: "2"}), 2, 16, reasonSuspension, ""},
		{"appoggiatura 4/4", "4/4", c4, r16(1, map[int]string{0: "4", 4: "3"}), 1, 0, reasonAppoggiatura, ""},
		{"appoggiatura after a skip 4/4", "4/4", c4, r16(1, map[int]string{0: "1", 4: "4", 6: "3"}), 1, 4, reasonAppoggiatura, ""},
		{"escape 4/4", "4/4", c4, r16(1, map[int]string{0: "3", 2: "4", 4: "1"}), 1, 2, reasonEscape, ""},
		{"free scale tone 4/4", "4/4", c4, r16(1, map[int]string{2: "4"}), 1, 2, reasonFreeScaleTone, ""},
		// The same notes on a weak position are not an appoggiatura or an escape.
		{"appoggiatura needs a strong beat 4/4", "4/4", c4, r16(1, map[int]string{2: "4", 4: "3"}), 1, 2, reasonFreeScaleTone, ""},
		{"escape needs a weak position 4/4", "4/4", c4, r16(1, map[int]string{0: "3", 4: "4", 8: "1"}), 1, 4, reasonFreeScaleTone, ""},
		{"neighbour on a strong beat 4/4", "4/4", c4, r16(1, map[int]string{0: "1", 4: "2", 8: "1"}), 1, 4, reasonNeighbour, ""},
		// A step to a chord tone of the chord that sounds at the resolution.
		{"passing across a chord change", "4/4", c4 + " [5 7 2] - - -", r16(2, map[int]string{12: "5", 14: "6", 16: "7"}), 2, 14, reasonPassing, ""},
		// A and B are the notes of the line within one bar: a whole bar away still counts.
		{"passing across bar lines", "4/4", c4 + " " + c4 + " " + c4, r16(3, map[int]string{0: "3", 16: "2", 32: "1"}), 3, 16, reasonPassing, ""},
		{"a note more than a bar away is not A", "4/4", c4 + " " + c4, r16(2, map[int]string{0: "3", 20: "2", 24: "1"}), 2, 20, reasonAppoggiatura, ""},
		// At the end of a loop B is the first note of the next pass; in the last pass there is none.
		{"neighbour round the loop", "4/4", c4, r16(1, map[int]string{0: "1", 14: "2"}), 2, 14, reasonNeighbour, ""},

		// 7/8 with groups 2+2+3, eighth steps: strong steps are 0, 2 and 4 (the group starts).
		{"passing 7/8", "7/8 2+2+3", c7, r7(1, map[int]string{0: "3", 1: "2", 2: "1"}), 1, 1, reasonPassing, ""},
		{"neighbour 7/8", "7/8 2+2+3", c7, r7(1, map[int]string{0: "3", 1: "4", 2: "3"}), 1, 1, reasonNeighbour, ""},
		{"anticipation 7/8", "7/8 2+2+3", c7 + " [5 7 2] - - - - - -", r7(2, map[int]string{0: "1", 6: "2", 7: "2"}), 2, 6, reasonAnticipation, ""},
		{"chromatic passing 7/8", "7/8 2+2+3", dm7, r7(1, map[int]string{0: "1", 1: "1#", 2: "2"}), 1, 1, reasonChromaticPassing, ""},
		{"chromatic neighbour 7/8", "7/8 2+2+3", dm7, r7(1, map[int]string{0: "2", 1: "2#", 2: "2"}), 1, 1, reasonChromaticNeighbor, ""},
		{"scale tone 7/8", "7/8 2+2+3", "", r7(1, map[int]string{1: "4"}), 1, 1, reasonScaleTone, ""},
		{"suspension 7/8", "7/8 2+2+3", c7 + " [2 4 6] - - - - - -", r7(2, map[int]string{5: "3", 7: "3", 9: "2"}), 2, 7, reasonSuspension, ""},
		{"appoggiatura on a group start 7/8", "7/8 2+2+3", c7, r7(1, map[int]string{2: "4", 3: "3"}), 1, 2, reasonAppoggiatura, ""},
		{"appoggiatura on the third group start 7/8", "7/8 2+2+3", c7, r7(1, map[int]string{4: "4", 5: "3"}), 1, 4, reasonAppoggiatura, ""},
		{"escape 7/8", "7/8 2+2+3", c7, r7(1, map[int]string{0: "3", 1: "4", 2: "1"}), 1, 1, reasonEscape, ""},
		{"free scale tone 7/8", "7/8 2+2+3", c7, r7(1, map[int]string{1: "4"}), 1, 1, reasonFreeScaleTone, ""},
		{"appoggiatura needs a group start 7/8", "7/8 2+2+3", c7, r7(1, map[int]string{3: "4", 4: "3"}), 1, 3, reasonFreeScaleTone, ""},
		{"escape needs a weak position 7/8", "7/8 2+2+3", c7, r7(1, map[int]string{1: "3", 2: "4", 4: "1"}), 1, 2, reasonFreeScaleTone, ""},
	}
}

func TestLadderFixtures(t *testing.T) {
	for _, c := range ladderCases() {
		t.Run(c.name, func(t *testing.T) {
			r := pitchText(t, c.source(), Options{Profile: c.profile})
			got := reasonsAt(r, "lead", "tune", c.x)
			if len(got) == 0 {
				t.Fatalf("no event at step %d", c.x)
			}
			if got[0] != c.reason {
				t.Errorf("step %d reason = %v, want %s first", c.x, got, c.reason)
			}
			// Exactly one note is in question: every other lead note is a chord tone.
			for _, rc := range allRecs(r) {
				if rc.ev.TrackID != "lead" || rc.ev.Step == c.x {
					continue
				}
				switch rc.reason {
				case reasonChordTone, reasonScaleTone:
				default:
					// The notes next to X may themselves read as a neighbour or
					// passing tone in the fixtures that chain two questions.
					if !strings.Contains(c.name, "chain") && rc.ev.Step != c.x {
						t.Errorf("step %d (%s) has reason %s; only step %d is in question", rc.ev.Step, rc.ev.Written, rc.reason, c.x)
					}
				}
			}
		})
	}
}

// The loop point: the same note is a neighbour tone in the first pass and a
// free scale tone in the last, which has no next note.
func TestLoopPointAndSongEnd(t *testing.T) {
	var c ladderCase
	for _, x := range ladderCases() {
		if x.name == "neighbour round the loop" {
			c = x
		}
	}
	r := pitchText(t, c.source(), Options{})
	got := reasonsAt(r, "lead", "tune", 14)
	if len(got) != 2 || got[0] != reasonNeighbour || got[1] != reasonFreeScaleTone {
		t.Errorf("reasons of step 14 in two passes = %v", got)
	}
	// The finding is reported for the bars where the step has no reason, and none is reported in loop.
	if len(r.Findings) != 0 {
		t.Errorf("findings = %+v", r.Findings)
	}
	v := pitchText(t, c.source(), Options{Profile: ProfileVoices})
	flagged := findCode(v, "nonchord_unresolved")
	if len(flagged) != 1 || flagged[0].Where.Bar != 2 || flagged[0].Where.Occurrences != 1 {
		t.Errorf("voices findings = %+v", v.Findings)
	}
}

func TestStrongPositions(t *testing.T) {
	cases := []struct {
		meter  string
		strong []int64
		weak   []int64
	}{
		{"4/4", []int64{0, 960, 1920, 2880}, []int64{240, 480, 1440, 3360}},
		{"7/8 2+2+3", []int64{0, 960, 1920}, []int64{480, 1440, 2400, 2880}},
		{"6/8", []int64{0, 1440}, []int64{480, 960, 1920, 2400}},
	}
	for _, c := range cases {
		source := "cicada 2\ntempo 120\nmeter " + c.meter + "\nkey c major\ntrack lead acid { octave = 4 }\npattern tune { 1 }\nscene a { lead = tune }\nsong { a }\n"
		r := pitchText(t, source, Options{})
		m := newPitchModel(r.ctx, r)
		for _, offset := range c.strong {
			if !m.strong(Event{Offset: offset}) {
				t.Errorf("%s: offset %d should be strong", c.meter, offset)
			}
		}
		for _, offset := range c.weak {
			if m.strong(Event{Offset: offset}) {
				t.Errorf("%s: offset %d should be weak", c.meter, offset)
			}
		}
	}
}

// ---- profiles ----

// pitchFixtures maps each file of testdata/findings that makes a pitch code to
// the profile it is read under.
var pitchFixtures = map[string]string{
	"note_outside_key":        ProfileLoop,
	"note_outside_mode":       ProfileModal,
	"nonchord_unresolved":     ProfileVoices,
	"bass_off_chord":          ProfileLoop,
	"clash_semitone":          ProfileLoop,
	"chord_outside_modes":     ProfileLoop,
	"voicing_low_close":       ProfileLoop,
	"voicing_jump":            ProfileLoop,
	"parallel_fifths":         ProfileVoices,
	"parallel_octaves":        ProfileVoices,
	"voice_overlap":           ProfileVoices,
	"spacing_wide":            ProfileVoices,
	"seventh_unresolved":      ProfileVoices,
	"leading_tone_unresolved": ProfileVoices,
}

func TestEachPitchCodeFires(t *testing.T) {
	enableJumpFindings(t)
	for code, profile := range pitchFixtures {
		t.Run(code, func(t *testing.T) {
			r := mustRead(t, filepath.Join("testdata", "findings", code+".cicada"), Options{Profile: profile})
			got := findCode(r, code)
			if len(got) != 1 {
				t.Errorf("%s fires %d times, want once: %+v", code, len(got), r.Findings)
			}
			for _, f := range r.Findings {
				if f.Severity == SeverityWarn && f.Code != code {
					t.Errorf("another warn: %s: %s", f.Code, f.Message)
				}
			}
			if len(got) == 1 && got[0].Severity != codeSeverity(code, profile) {
				t.Errorf("severity %s, the table says %s", got[0].Severity, codeSeverity(code, profile))
			}
		})
	}
	if len(pitchFixtures) != 14 {
		t.Errorf("%d pitch codes, want 14", len(pitchFixtures))
	}
}

// Every pitch code of the table of codes has a fixture.
func TestEveryPitchCodeHasAFixture(t *testing.T) {
	pitch := map[string]bool{}
	for _, c := range Codes() {
		if !strings.HasPrefix(c.Code, "timeline_") && c.Code != "hit_outside_cell" {
			pitch[c.Code] = true
		}
	}
	for code := range pitch {
		if _, ok := pitchFixtures[code]; !ok {
			t.Errorf("code %s has no fixture", code)
		}
	}
	for code := range pitchFixtures {
		if !pitch[code] {
			t.Errorf("fixture %s is not a code", code)
		}
	}
}

func TestVoicesProfile(t *testing.T) {
	source := "cicada 2\ntempo 120\nkey c major\ntrack keys poly_keys { octave = 4 }\npattern pad notes { step = 1/4 gate = 100% [1 3 5] - [2 4# 6] - }\nscene a { keys = pad }\nsong { a }\n"
	v := pitchText(t, source, Options{Profile: ProfileVoices})
	fifths := findCode(v, "parallel_fifths")
	if len(fifths) != 1 || !strings.HasSuffix(fifths[0].Message, "voices 1 and 3 move in parallel fifths") || fifths[0].Principle != "tonal fusion and pitch co-modulation" || len(fifths[0].Repairs) != 0 {
		t.Errorf("voices findings = %+v", v.Findings)
	}
	if len(v.Progressions) != 1 || len(v.Progressions[0].Voices) != 3 || v.Progressions[0].Voices[0].Move != 2 {
		t.Errorf("voices = %+v", v.Progressions)
	}
	l := pitchText(t, source, Options{Profile: ProfileLoop})
	if len(l.Findings) != 0 {
		t.Errorf("loop findings = %+v", l.Findings)
	}
	if len(l.Progressions) != 1 || !l.Progressions[0].Planing || len(l.Progressions[0].Voices) != 0 {
		t.Errorf("loop progressions = %+v", l.Progressions)
	}
}

func TestModalProfile(t *testing.T) {
	r := mustRead(t, filepath.Join("testdata", "findings", "note_outside_mode.cicada"), Options{Profile: ProfileModal})
	if len(r.Findings) != 1 || r.Findings[0].Code != "note_outside_mode" || *r.Findings[0].Where.Step != 6 || r.Findings[0].Where.Note != "f#4" {
		t.Fatalf("findings = %+v", r.Findings)
	}
	// The E flat (step 2) is a tone of the mode.
	if got := reasonsAt(r, "lead", "tune", 2); len(got) == 0 || got[0] != reasonScaleTone {
		t.Errorf("eb reasons = %v", got)
	}
	// Modal reads no chords: a chord is a chord, and no chord finding is made.
	if len(r.Harmony) == 0 && len(r.Chords) != 0 {
		t.Errorf("chords without harmony")
	}
}

func TestModalIgnoresChords(t *testing.T) {
	source := readFile(t, demoPath())
	r := pitchText(t, source, Options{Profile: ProfileModal})
	for _, rc := range allRecs(r) {
		if rc.seg != nil {
			t.Fatalf("modal read a chord for %+v", rc.ev)
		}
		switch rc.reason {
		case reasonChord, reasonScaleTone, reasonNone:
		default:
			t.Errorf("modal gave %s to %s step %d", rc.reason, rc.ev.TrackID, rc.ev.Step)
		}
	}
	for _, f := range r.Findings {
		if f.Code != "note_outside_mode" && f.Code != "voicing_low_close" {
			t.Errorf("modal made %s", f.Code)
		}
	}
}

func TestProfileNone(t *testing.T) {
	source := readFile(t, demoPath())
	n := pitchText(t, source, Options{Profile: ProfileNone})
	l := pitchText(t, source, Options{Profile: ProfileLoop})
	if len(n.Findings) != 0 {
		t.Errorf("none made findings: %+v", n.Findings)
	}
	if n.Reasons.Events == 0 || n.Reasons.Events != l.Reasons.Events || n.Reasons.None != l.Reasons.None || n.Reasons.ByReason[reasonPassing] != 4 {
		t.Errorf("none reasons = %+v, loop %+v", n.Reasons, l.Reasons)
	}
}

// One fixture under every profile: the table of codes sets what is made.
func TestProfilesOnOneFixture(t *testing.T) {
	source := readFile(t, demoPath())
	want := map[string]map[string]string{
		ProfileLoop:   {"note_outside_key": "warn"},
		ProfileVoices: {"note_outside_key": "warn", "nonchord_unresolved": "warn", "parallel_fifths": "warn"},
		ProfileModal:  {"note_outside_mode": "warn"},
		ProfileNone:   {},
	}
	for profile, codes := range want {
		r := pitchText(t, source, Options{Profile: profile})
		got := map[string]string{}
		for _, f := range r.Findings {
			got[f.Code] = f.Severity
		}
		if fmt.Sprint(got) != fmt.Sprint(codes) {
			t.Errorf("%s: findings %v, want %v", profile, got, codes)
		}
	}
}

func TestSceneKey(t *testing.T) {
	source := `cicada 2
tempo 120
key a minor
track lead acid { octave = 4 }
pattern tune { 1 . . . 5 . . . 1 . . . 5 . . . }
pattern br { ` + row(16, map[int]string{0: "1", 4: "3#", 8: "6#", 12: "7#"}) + " " + row(16, map[int]string{0: "1", 4: "3", 8: "5", 12: "1"}) + ` }
scene a { lead = tune }
scene bridge { lead = br }
song { a*2 bridge*2 }
`
	plain := pitchText(t, source, Options{})
	var notes []string
	for _, f := range plain.Findings {
		notes = append(notes, f.Where.Note)
	}
	sort.Strings(notes)
	if fmt.Sprint(notes) != "[c#5 f#5 g#5]" {
		t.Errorf("without the flag: %v, want c#5 f#5 g#5", notes)
	}
	flag := Options{SceneKeys: map[string]KeySpec{"bridge": {Root: 9, Scale: "major"}}}
	keyed := pitchText(t, source, flag)
	if len(keyed.Findings) != 1 || keyed.Findings[0].Where.Note != "c5" || !strings.Contains(keyed.Findings[0].Message, "outside a major") {
		t.Errorf("with --scene-key bridge=a-major: %+v", keyed.Findings)
	}
}

// A pattern declared free is not tested; a declared pedal is its own reason.
func TestDeclaredRoles(t *testing.T) {
	source := readFile(t, demoPath())
	free := pitchText(t, source, Options{Roles: map[string]string{"tune": RoleFree}})
	if len(free.Findings) != 0 || free.Reasons.Events != 24+8+44 {
		t.Errorf("free: %d findings, %d events", len(free.Findings), free.Reasons.Events)
	}
	pedal := pitchText(t, source, Options{Roles: map[string]string{"tune": RolePedal}})
	if pedal.Reasons.ByReason[reasonPedal] != 32 || len(findCode(pedal, "note_outside_key")) != 0 {
		t.Errorf("pedal: %+v", pedal.Reasons)
	}
	ostinato := pitchText(t, source, Options{Roles: map[string]string{"tune": RoleOstinato}})
	if ostinato.Reasons.ByReason[reasonOstinato] != 32 {
		t.Errorf("ostinato: %+v", ostinato.Reasons)
	}
}

// A pattern whose notes share one pitch class is a pedal.
func TestPedalByPitchClass(t *testing.T) {
	source := `cicada 2
tempo 120
key c major
track keys poly_keys { octave = 3 }
track bass acid { octave = 2 }
pattern pad notes { step = 1/4 gate = 100% [2 4 6] - - - }
pattern pedal { 1 . . . 1 . . . 1 . . . 1 . . . }
scene a { keys = pad bass = pedal }
song { a }
`
	r := pitchText(t, source, Options{})
	if r.Reasons.ByReason[reasonPedal] != 4 || len(r.Findings) != 0 {
		t.Errorf("reasons %+v findings %+v", r.Reasons, r.Findings)
	}
}

// An event with no written step is read and gets no repair.
func TestUnnamedEventHasNoRepair(t *testing.T) {
	source := `cicada 2
tempo 120
key c major
track lead acid { octave = 4 }
pattern p notes {
  step = 1/8
  arp = up
  arp_rate = 1/16
  arp_octaves = 1
  arp_gate = 70%
  [1 3 5] - - -
}
scene a { lead = p }
song { a }
`
	r := pitchText(t, source, Options{})
	tested := 0
	for _, rc := range allRecs(r) {
		if rc.ev.Origin != "" {
			tested++
		}
	}
	if tested == 0 {
		t.Fatal("the arp made no events")
	}
	for _, f := range r.Findings {
		if len(f.Repairs) != 0 && f.Where.Step == nil {
			t.Errorf("a note with no step has repairs: %+v", f)
		}
	}
}

// A step of a phrase use is repaired with "shared": "detach", and the repair applies.
func TestRepairThroughAPhrase(t *testing.T) {
	source := `cicada 2
tempo 120
key c major
track keys poly_keys { octave = 3 }
track lead acid { octave = 4 }
pattern pad notes { step = 1/4 gate = 100% [1 3 5] - - - }
phrase motif { 1 . . . 3 . . . 4# . . . 5 . . . }
pattern tune { use motif }
scene a { keys = pad lead = tune }
song { a }
`
	r := pitchText(t, source, Options{})
	got := findCode(r, "note_outside_key")
	if len(got) != 1 || len(got[0].Repairs) == 0 || !strings.Contains(string(got[0].Repairs[0].Intents[0]), `"shared":"detach"`) {
		t.Fatalf("findings = %+v", r.Findings)
	}
	if n := checkPitchRepairs(t, "phrase", source, Options{}); n == 0 {
		t.Error("no repair applied")
	}
}

// Findings are the same on two runs, byte for byte, and the JSON is in the
// order the spine sorts.
func TestDeterminism(t *testing.T) {
	sources := []string{readFile(t, demoPath())}
	for _, c := range ladderCases()[:6] {
		sources = append(sources, c.source())
	}
	for _, source := range sources {
		for _, profile := range Profiles {
			var runs [2][]byte
			for i := range runs {
				r := pitchText(t, source, Options{Profile: profile})
				data, err := r.MarshalIndented()
				if err != nil {
					t.Fatal(err)
				}
				runs[i] = data
			}
			if !bytes.Equal(runs[0], runs[1]) {
				t.Errorf("profile %s: two runs differ", profile)
			}
		}
	}
}

// Repairs name the written step the finding names.
func TestRepairEntityMatchesFinding(t *testing.T) {
	r := pitchText(t, readFile(t, demoPath()), Options{})
	for _, f := range r.Findings {
		for _, repair := range f.Repairs {
			for _, raw := range repair.Intents {
				var head struct{ Entity string }
				_ = json.Unmarshal(raw, &head)
				if f.Code == "note_outside_key" && head.Entity != fmt.Sprintf("step:%s/%d", f.Where.Pattern, *f.Where.Step) {
					t.Errorf("entity %s for %+v", head.Entity, f.Where)
				}
			}
		}
	}
}

// voicing_jump is off by the adjusting rule: the demo makes no such finding,
// and the excess stays a fact.
func TestVoicingJumpIsOff(t *testing.T) {
	r := readText(t, readFile(t, demoPath()), Options{Profile: ProfileVoices})
	if len(findCode(r, "voicing_jump")) != 0 {
		t.Error("voicing_jump is made")
	}
	if len(r.Progressions) == 0 || r.Progressions[0].Excess != 10 {
		t.Errorf("progressions = %+v", r.Progressions)
	}
}
