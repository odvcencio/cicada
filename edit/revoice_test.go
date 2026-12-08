package edit_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/edit/editlog"
	"m31labs.dev/cicada/internal/musicmath"
	"m31labs.dev/cicada/notation"
)

// revoiceScore builds a score with one chord pattern, in a key, on a track
// whose octave is 3.
func revoiceScore(key, pattern string) string {
	return "cicada 2\ntempo 100\nkey " + key + "\ntrack keys poly_keys { octave = 3 }\npattern pad notes { step = 1/4 gate = 100% " + pattern + " }\nscene a { keys = pad }\nsong { a*2 }\n"
}

const revoiceDemo = "[1 3 5] - [6, 1 3] -"

func revoiceApply(t *testing.T, source string, intents ...edit.Intent) (*edit.Result, error) {
	t.Helper()
	return edit.Apply([]byte(source), edit.Envelope{Version: 1, Revision: edit.Revision([]byte(source)), Intents: intents}, edit.Options{Compiler: gridCompiler{}})
}

func revoiceMust(t *testing.T, source string, intents ...edit.Intent) *edit.Result {
	t.Helper()
	result, err := revoiceApply(t, source, intents...)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// padData compiles a score and returns the pattern's steps.
func padData(t *testing.T, source []byte) []*edit.Step {
	t.Helper()
	plan, err := gridCompiler{}.Compile(source, nil)
	if err != nil {
		t.Fatalf("score does not compile: %v\n%s", err, source)
	}
	for _, p := range plan.Patterns {
		if p.ID == "pad" {
			return p.Data
		}
	}
	t.Fatal("no pattern pad")
	return nil
}

// chordsOf lists the sorted pitches of each chord step, with its index.
func chordsOf(data []*edit.Step) (steps []int, chords [][]int) {
	for i, step := range data {
		if step != nil && !step.Tie && len(step.Notes) > 0 {
			steps = append(steps, i)
			chord := append([]int(nil), step.Notes...)
			sort.Ints(chord)
			chords = append(chords, chord)
		}
	}
	return
}

func classes(chord []int) []int {
	out := make([]int, len(chord))
	for i, p := range chord {
		out[i] = p % 12
	}
	sort.Ints(out)
	return out
}

func cyclic(chords [][]int) int {
	sum := 0
	for i := range chords {
		sum += musicmath.Motion(chords[i], chords[(i+1)%len(chords)])
	}
	return sum
}

// chordPitchTexts lists the spelling of every chord pitch in a score.
func chordPitchTexts(t *testing.T, source []byte) []string {
	t.Helper()
	score, _ := notation.Parse(source)
	var out []string
	for _, p := range score.Patterns {
		for _, step := range p.Steps {
			for _, pitch := range step.ChordPitches {
				out = append(out, pitch.Text)
			}
		}
	}
	return out
}

func TestRevoiceDemo(t *testing.T) {
	source := revoiceScore("a minor", revoiceDemo)
	result := revoiceMust(t, source, &edit.RevoiceChords{Entity: "pattern:pad", Low: 48, High: 72})
	if want := strings.Replace(source, "[6, 1 3]", "[6 1 3]", 1); string(result.Source) != want {
		t.Fatalf("source:\n%s\nwant:\n%s", result.Source, want)
	}
	steps, chords := chordsOf(padData(t, result.Source))
	if len(steps) != 2 || steps[1] != 2 || fmt.Sprint(chords[0]) != "[57 60 64]" || fmt.Sprint(chords[1]) != "[57 60 65]" {
		t.Fatalf("chords at %v: %v, want step 2 to be 57, 60, 65", steps, chords)
	}
	if result.Label != "Chords · pad revoiced: motion 22 to 2 semitones" {
		t.Fatalf("label = %q", result.Label)
	}
	words := result.Warnings[0][0]
	for _, want := range []string{"1 of 2 chords revoiced", "total motion round the loop 22 to 2 semitones", "largest single move 4 to 1 semitones", "the first chord stays as written"} {
		if !strings.Contains(words, want) {
			t.Fatalf("summary %q lacks %q", words, want)
		}
	}
	if result.Response["message"] != words {
		t.Fatalf("response message = %v", result.Response["message"])
	}
}

func TestRevoiceKeepBass(t *testing.T) {
	// Am, F, C, G in root position, key a minor.
	source := revoiceScore("a minor", "[1 3 5] - [6, 1 3] - [3 5 7] - [7, 2 4] -")
	_, written := chordsOf(padData(t, []byte(source)))
	result := revoiceMust(t, source, &edit.RevoiceChords{Entity: "pattern:pad", Low: 45, High: 76, Keep: "bass"})
	_, revoiced := chordsOf(padData(t, result.Source))
	moved := false
	for i := range written {
		if revoiced[i][0]%12 != written[i][0]%12 {
			t.Fatalf("chord %d: lowest pitch class %d, was %d", i, revoiced[i][0]%12, written[i][0]%12)
		}
		moved = moved || fmt.Sprint(revoiced[i]) != fmt.Sprint(written[i])
	}
	if !moved || cyclic(revoiced) >= cyclic(written) {
		t.Fatalf("keep bass gave motion %d from %d", cyclic(revoiced), cyclic(written))
	}
}

func TestRevoiceKeepsHolds(t *testing.T) {
	source := revoiceScore("a minor", "[1 3 5]^ - - . 1~ 5 [6, 1 3]^ - ?  [3 5 7] - .  [7, 2 4]?60 - - .")
	source = strings.Replace(source, " ?  ", " . ", 1)
	before := padData(t, []byte(source))
	result := revoiceMust(t, source, &edit.RevoiceChords{Entity: "pattern:pad", Low: 48, High: 72, Keep: "none"})
	after := padData(t, result.Source)
	if len(after) != len(before) {
		t.Fatalf("length %d, was %d", len(after), len(before))
	}
	changed := 0
	for i := range before {
		b, a := before[i], after[i]
		if (b == nil) != (a == nil) {
			t.Fatalf("step %d: a rest became a note or the reverse", i)
		}
		if b == nil {
			continue
		}
		if b.Tie != a.Tie || b.Accent != a.Accent || b.Slide != a.Slide || b.Ratchet != a.Ratchet || b.Probability != a.Probability || b.Velocity != a.Velocity || len(b.Notes) != len(a.Notes) {
			t.Fatalf("step %d: %+v became %+v", i, b, a)
		}
		if len(b.Notes) == 0 {
			if b.Note != a.Note {
				t.Fatalf("step %d: a single note moved from %d to %d", i, b.Note, a.Note)
			}
			continue
		}
		if fmt.Sprint(classes(b.Notes)) != fmt.Sprint(classes(a.Notes)) {
			t.Fatalf("step %d: pitch classes %v became %v", i, classes(b.Notes), classes(a.Notes))
		}
		if fmt.Sprint(b.Notes) != fmt.Sprint(a.Notes) {
			changed++
		}
	}
	if changed == 0 {
		t.Fatal("no chord moved")
	}
	// The modifiers and the ties are text that stays.
	for _, want := range []string{"]^ - - . 1~ 5 [", "]^ - . [", "]?60 - - ."} {
		if !strings.Contains(string(result.Source), want) {
			t.Fatalf("source lacks %q:\n%s", want, result.Source)
		}
	}
}

// TestRevoicePitchClassesAndNotation proves, in two keys and in both
// notations, that every chord keeps its pitch-class set and the author's
// spelling, that the total motion the label states equals the mathematics,
// and that every note is in range.
func TestRevoicePitchClassesAndNotation(t *testing.T) {
	for _, c := range []struct {
		name, key, pattern string
		degrees            bool
	}{
		{"degrees a minor", "a minor", "[1 3 5] - [6 1 3] - [3 5 7] - [7 2 4] -", true},
		{"degrees d dorian", "d dorian", "[1 3 5 7] - [4 6 1' 3'] - [2, 4 6] - [5 7 2' 4'] -", true},
		{"borrowed degree c major", "c major", "[1 3 5] - [1 3b 5] - [6, 1 3] - [5, 7, 2]", true},
		{"borrowed degree g major", "g major", "[1 3b 5] - [4 6b 1'] - [5, 7b, 2] - [1 3 5] -", true},
		{"letters a minor", "a minor", "[a3 c4 e4] - [f3 a3 c4] - [c4 e4 g4] - [g3 b3 d4] -", false},
		{"letters c major", "c major", "[c3 e3 g3] - [f3 a3 c4] - [g3 b3 d4] - [a3 c4 e4] -", false},
		{"letters with accidentals f major", "f major", "[bb3 d4 f4] - [eb3 g3 bb3] - [c4 e4 g4] - [f#3 a3 c4] -", false},
		{"degrees c majpent", "c majpent", "[1 3 5] - [6, 1 3] - [2 5 6] - [5, 1 3] -", true},
		{"letters c majpent", "c majpent", "[c4 e4 g4] - [a3 c4 e4] - [d4 g4 a4] - [g3 c4 e4] -", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			source := revoiceScore(c.key, c.pattern)
			steps, written := chordsOf(padData(t, []byte(source)))
			for _, keep := range []string{"first", "bass", "none"} {
				in := &edit.RevoiceChords{Entity: "pattern:pad", Low: 40, High: 80, Keep: keep}
				result, err := revoiceApply(t, source, in)
				if err != nil {
					if strings.Contains(err.Error(), "already moves least") {
						continue
					}
					t.Fatalf("keep %s: %v", keep, err)
				}
				data := padData(t, result.Source)
				gotSteps, got := chordsOf(data)
				if fmt.Sprint(gotSteps) != fmt.Sprint(steps) {
					t.Fatalf("keep %s: chord steps %v, were %v", keep, gotSteps, steps)
				}
				for i := range written {
					if fmt.Sprint(classes(got[i])) != fmt.Sprint(classes(written[i])) {
						t.Fatalf("keep %s: chord %d has pitch classes %v, was %v", keep, i, classes(got[i]), classes(written[i]))
					}
					if keep == "bass" && got[i][0]%12 != written[i][0]%12 {
						t.Fatalf("keep bass: chord %d bass moved", i)
					}
					for j, p := range got[i] {
						if keep != "first" || i > 0 {
							if p < 40 || p > 80 {
								t.Fatalf("keep %s: chord %d pitch %d is outside 40 to 80", keep, i, p)
							}
						}
						if j > 0 && p-got[i][j-1] > 12 {
							t.Fatalf("keep %s: chord %d has a gap of %d semitones", keep, i, p-got[i][j-1])
						}
					}
				}
				// The same motion as the mathematics, and the label says it.
				out, wantBefore, wantAfter, err := musicmath.RevoiceSequence(written, musicmath.RevoiceOptions{Low: 40, High: 80, Spacing: 12, Keep: keep})
				if err != nil {
					t.Fatal(err)
				}
				if cyclic(got) != cyclic(out) || cyclic(got) != wantAfter || cyclic(written) != wantBefore {
					t.Fatalf("keep %s: motion %d from %d, the mathematics says %d from %d", keep, cyclic(got), cyclic(written), wantAfter, wantBefore)
				}
				if want := fmt.Sprintf("Chords · pad revoiced: motion %d to %d semitones", wantBefore, wantAfter); result.Label != want {
					t.Fatalf("label %q, want %q", result.Label, want)
				}
				// The author's notation stays: a degree stays a degree and a
				// letter stays a letter; only octave marks and digits move.
				for _, text := range chordPitchTexts(t, result.Source) {
					isDegree := text[0] >= '1' && text[0] <= '7'
					if isDegree != c.degrees {
						t.Fatalf("keep %s: pitch %q is not in the author's notation:\n%s", keep, text, result.Source)
					}
				}
				if _, err := (gridCompiler{}).Compile(result.Source, nil); err != nil {
					t.Fatalf("keep %s: the result does not compile: %v", keep, err)
				}
			}
		})
	}
}

func TestRevoiceWritesOctaveMarks(t *testing.T) {
	// Degrees keep the degree and its accidental; only the octave marks move.
	borrowed := revoiceScore("c major", "[1 3b 5] - [6, 1 3b]")
	result := revoiceMust(t, borrowed, &edit.RevoiceChords{Entity: "pattern:pad", Low: 48, High: 72})
	if want := strings.Replace(borrowed, "[6, 1 3b]", "[6 1 3b]", 1); string(result.Source) != want {
		t.Fatalf("borrowed chord:\n%s\nwant:\n%s", result.Source, want)
	}
	_, chords := chordsOf(padData(t, result.Source))
	if fmt.Sprint(chords[0]) != "[48 51 55]" || fmt.Sprint(chords[1]) != "[48 51 57]" {
		t.Fatalf("chords = %v", chords)
	}
	// A mark goes after the accidental, and the first chord is not touched.
	up := revoiceScore("c major", "[1 3b 5] - [3b, 5, 7b,]")
	moved := revoiceMust(t, up, &edit.RevoiceChords{Entity: "pattern:pad", Low: 48, High: 72})
	if !strings.Contains(string(moved.Source), "[1 3b 5] - [3b 5 7b]") {
		t.Fatalf("marks:\n%s", moved.Source)
	}
	for _, bad := range []string{"'b", ",b"} {
		if strings.Contains(string(moved.Source), bad) {
			t.Fatalf("an accidental came after an octave mark:\n%s", moved.Source)
		}
	}
	// Letters: the octave digit moves, and a mark takes what a digit cannot.
	letters := revoiceScore("a minor", "[a3 c4 e4] - [f2 a2 c3] -")
	lettered := revoiceMust(t, letters, &edit.RevoiceChords{Entity: "pattern:pad", Low: 48, High: 72})
	if !strings.Contains(string(lettered.Source), "[a3 c4 e4] - [f4 a3 c4] -") {
		t.Fatalf("letter chord:\n%s", lettered.Source)
	}
}

func TestRevoicePatternTranspose(t *testing.T) {
	// The limits are the sounding pitches, so a pattern that transposes up 12
	// is revoiced into a register 12 lower on the page.
	source := strings.Replace(revoiceScore("a minor", revoiceDemo), "gate = 100%", "gate = 100% transpose = 12", 1)
	result := revoiceMust(t, source, &edit.RevoiceChords{Entity: "pattern:pad", Low: 60, High: 84})
	_, chords := chordsOf(padData(t, result.Source))
	if fmt.Sprint(chords[1]) != "[57 60 65]" {
		t.Fatalf("written chords = %v", chords)
	}
	if !strings.Contains(result.Warnings[0][0], "sounding pitches, with the pattern's transpose of +12") {
		t.Fatalf("summary = %q", result.Warnings[0][0])
	}
}

func TestRevoiceFourChords(t *testing.T) {
	source := revoiceScore("a minor", "[1 3 5] - [6 1 3] - [3 5 7] - [7 2 4] -")
	_, written := chordsOf(padData(t, []byte(source)))
	result := revoiceMust(t, source, &edit.RevoiceChords{Entity: "pattern:pad", Low: 48, High: 72})
	_, got := chordsOf(padData(t, result.Source))
	if cyclic(got) >= cyclic(written) {
		t.Fatalf("motion %d is not under the written %d", cyclic(got), cyclic(written))
	}
	for _, chord := range got {
		for _, p := range chord {
			if p < 48 || p > 72 {
				t.Fatalf("pitch %d is outside 48 to 72 in %v", p, got)
			}
		}
	}
}

func TestRevoiceUndo(t *testing.T) {
	source := revoiceScore("a minor", revoiceDemo)
	result := revoiceMust(t, source, &edit.RevoiceChords{Entity: "pattern:pad", Low: 48, High: 72})
	scorePath := filepath.Join(t.TempDir(), "main.cicada")
	if err := editlog.RecordApply(scorePath, []byte(source), result.Source, result.Label, "studio", "", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	_, undone, err := editlog.PeekUndo(scorePath, result.Source)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(undone, []byte(source)) {
		t.Fatalf("one Undo did not restore the bytes:\n%s", undone)
	}
}

func TestRevoiceSharedPhrase(t *testing.T) {
	source := "cicada 2\ntempo 100\nkey a minor\ntrack keys poly_keys { octave = 3 }\nphrase two { [1 3 5] - [6, 1 3] - }\npattern pad notes { step = 1/4 gate = 100% use two }\nscene a { keys = pad }\nsong { a }\n"
	in := &edit.RevoiceChords{Entity: "pattern:pad", Low: 48, High: 72}
	if _, err := revoiceApply(t, source, in); err == nil || !strings.Contains(err.Error(), "comes from phrase two") {
		t.Fatalf("a chord from a shared phrase: %v", err)
	}
	def := revoiceMust(t, source, &edit.RevoiceChords{Entity: "pattern:pad", Low: 48, High: 72, Shared: "definition"})
	if !strings.Contains(string(def.Source), "phrase two { [1 3 5] - [6 1 3] - }") {
		t.Fatalf("definition:\n%s", def.Source)
	}
	detached := revoiceMust(t, source, &edit.RevoiceChords{Entity: "pattern:pad", Low: 48, High: 72, Shared: "pattern"})
	if !strings.Contains(string(detached.Source), "phrase two { [1 3 5] - [6, 1 3] - }") || !strings.Contains(string(detached.Source), "[6 1 3]") {
		t.Fatalf("pattern:\n%s", detached.Source)
	}
	// Two uses of one phrase need different voicings: refused for the
	// definition, free after the pattern detaches them.
	twice := strings.Replace(source, "use two }", "use two use two }", 1)
	if _, err := revoiceApply(t, twice, &edit.RevoiceChords{Entity: "pattern:pad", Low: 48, High: 72, Shared: "definition"}); err != nil {
		var reason *edit.ReasonError
		if !errors.As(err, &reason) || reason.Reason != "shared_voicing_differs" {
			t.Fatalf("two uses of a phrase: %v", err)
		}
	}
	if _, err := revoiceApply(t, twice, &edit.RevoiceChords{Entity: "pattern:pad", Low: 48, High: 72, Shared: "pattern"}); err != nil {
		t.Fatalf("two uses, pattern: %v", err)
	}
}

func TestRevoiceRefusals(t *testing.T) {
	good := revoiceScore("a minor", revoiceDemo)
	oneChord := revoiceScore("a minor", "[1 3 5] - - -")
	fx := strings.Replace(good, "gate = 100%", "gate = 100% arp = up", 1)
	performance := `cicada 2
tempo 120
instrument glow { voice poly { out = sine(pitch) * env(gate, 400ms) * velocity } }
track lead glow {}
pattern phrase performance length=3840ticks {
  note 57 at=0ticks length=480ticks velocity=90;
}
scene main { lead = phrase }
song { main }
`
	drums := "cicada 2\ntrack kit drums {}\npattern beat drums { bd: x... }\nscene a { kit = beat }\nsong { a }\n"
	for _, c := range []struct {
		name, source string
		intent       *edit.RevoiceChords
		reason, want string
	}{
		{"drums", drums, &edit.RevoiceChords{Entity: "pattern:beat", Low: 48, High: 72}, "not_chord_pattern", "revoicechords needs a notes pattern with at least 2 chords"},
		{"performance", performance, &edit.RevoiceChords{Entity: "pattern:phrase", Low: 48, High: 72}, "not_chord_pattern", "revoicechords needs a notes pattern with at least 2 chords"},
		{"one chord", oneChord, &edit.RevoiceChords{Entity: "pattern:pad", Low: 48, High: 72}, "not_chord_pattern", "revoicechords needs a notes pattern with at least 2 chords"},
		{"low over high", good, &edit.RevoiceChords{Entity: "pattern:pad", Low: 72, High: 48}, "range_invalid", "low must be under high, both from 0 to 127"},
		{"low equals high", good, &edit.RevoiceChords{Entity: "pattern:pad", Low: 60, High: 60}, "range_invalid", "low must be under high, both from 0 to 127"},
		{"high over 127", good, &edit.RevoiceChords{Entity: "pattern:pad", Low: 48, High: 128}, "range_invalid", "low must be under high, both from 0 to 127"},
		{"low negative", good, &edit.RevoiceChords{Entity: "pattern:pad", Low: -1, High: 72}, "range_invalid", "low must be under high, both from 0 to 127"},
		{"spacing 25", good, &edit.RevoiceChords{Entity: "pattern:pad", Low: 48, High: 72, Spacing: 25}, "spacing_invalid", "spacing must be 1 to 24"},
		{"spacing negative", good, &edit.RevoiceChords{Entity: "pattern:pad", Low: 48, High: 72, Spacing: -1}, "spacing_invalid", "spacing must be 1 to 24"},
		{"no voicing", good, &edit.RevoiceChords{Entity: "pattern:pad", Low: 48, High: 60, Spacing: 2, Keep: "none"}, "no_voicing", "chord at step 1 (" + "[1 3 5]" + ") has no voicing from c3 to c4 with gaps of at most 2 semitones"},
		{"register too narrow", good, &edit.RevoiceChords{Entity: "pattern:pad", Low: 70, High: 74, Keep: "none"}, "no_voicing", "chord at step 1 ([1 3 5]) has no voicing from a#4 to d5 with gaps of at most 12 semitones"},
		{"already least", revoiceScore("a minor", "[1 3 5] - [6 1 3] -"), &edit.RevoiceChords{Entity: "pattern:pad", Low: 48, High: 72}, "already_least", "pattern pad already moves least within these limits"},
		{"midi fx", fx, &edit.RevoiceChords{Entity: "pattern:pad", Low: 48, High: 72}, "midi_fx", "pattern pad has MIDI effects (arp), so the chords as written are not the chords that play; remove them or revoice a copy"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := revoiceApply(t, c.source, c.intent)
			if err == nil {
				t.Fatalf("refusal %q: accepted", c.want)
			}
			var reason *edit.ReasonError
			if !errors.As(err, &reason) {
				t.Fatalf("no reason on %v", err)
			}
			if err.Error() != c.want || reason.Reason != c.reason {
				t.Fatalf("got %q (%s), want %q (%s)", err.Error(), reason.Reason, c.want, c.reason)
			}
		})
	}
	// A bad keep or shared value is a field error; low and high are required in JSON.
	badValues := []*edit.RevoiceChords{
		{Entity: "pattern:pad", Low: 48, High: 72, Keep: "top"},
		{Entity: "pattern:pad", Low: 48, High: 72, Shared: "everywhere"},
	}
	for _, in := range badValues {
		if _, err := revoiceApply(t, good, in); err == nil {
			t.Fatalf("%+v was accepted", in)
		}
	}
	for _, raw := range []string{`{"kind":"revoicechords","entity":"pattern:pad","high":72}`, `{"kind":"revoicechords","entity":"pattern:pad","low":48}`} {
		if _, err := applyGridJSON(t, []byte(good), raw); err == nil || err.Error() != "give low and high, the lowest and highest MIDI pitch a voice may take" {
			t.Fatalf("%s: %v", raw, err)
		}
	}
	// Low 0 is a pitch.
	if _, err := applyGridJSON(t, []byte(good), `{"kind":"revoicechords","entity":"pattern:pad","low":0,"high":72}`); err != nil {
		t.Fatalf("low 0: %v", err)
	}
	// JSON round trip.
	var env edit.Envelope
	if err := json.Unmarshal([]byte(`{"version":1,"intents":[{"kind":"revoicechords","entity":"pattern:pad","low":0,"high":72,"keep":"bass"}]}`), &env); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(env.Intents[0])
	if err != nil || !strings.Contains(string(data), `"low":0`) || !strings.Contains(string(data), `"keep":"bass"`) {
		t.Fatalf("round trip: %s %v", data, err)
	}
}

func TestRevoiceRangeTooWide(t *testing.T) {
	source := revoiceScore("a minor", "[1 3 5 7] - [6 1 3 5] - [3 5 7 2'] - [7 2 4 6] - [1 3 5 7] - [6 1 3 5] -")
	_, err := revoiceApply(t, source, &edit.RevoiceChords{Entity: "pattern:pad", Low: 0, High: 127, Spacing: 24, Keep: "none"})
	var reason *edit.ReasonError
	if !errors.As(err, &reason) || reason.Reason != "range_too_wide" {
		t.Fatalf("a huge search was accepted or failed otherwise: %v", err)
	}
}

// TestRhythmAndRevoiceOwnTheirSource checks, as the catalog requires of every
// kind, that an edit to a pattern declared in another file changes that file
// only.
func TestRhythmAndRevoiceOwnTheirSource(t *testing.T) {
	part := "title \"Foreign\"\ntempo 120\nkey a minor\ntrack kit drums {}\ntrack keys poly_keys { octave = 3 }\n" +
		"pattern beat drums steps=4 { bd: x... }\n" +
		"pattern pad notes steps=4 { [1 3 5] . [6, 1 3] . }\n" +
		"scene main { kit = beat keys = pad }\nsong { main }\n"
	main := "cicada 2\n// entry sentinel\n"
	files := []notation.SourceFile{{Path: "main.cicada", Source: []byte(main)}, {Path: "part.cicada", Source: []byte(part)}}
	compiler := multiFileCompiler{path: "main.cicada", files: files}
	for _, intent := range []edit.Intent{
		&edit.SetRhythm{Entity: "pattern:beat", Lane: "sd", Onsets: 1},
		&edit.VaryRhythm{Entity: "pattern:beat", Lane: "bd", Operation: "complement"},
		&edit.RevoiceChords{Entity: "pattern:pad", Low: 48, High: 72},
	} {
		for _, injected := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/host=%v", intent.Kind(), injected), func(t *testing.T) {
				opts := edit.Options{Compiler: compiler, Path: "main.cicada", Edition: 2, Sources: files}
				if injected {
					opts.ParseProject = compiler.parse
				}
				result, err := edit.Apply([]byte(main), edit.Envelope{Version: 1, Intents: []edit.Intent{intent}}, opts)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(result.Source, []byte(main)) || len(result.Files) != 1 || result.Files[0].Path != "part.cicada" ||
					!bytes.Equal(result.Files[0].Before, []byte(part)) || bytes.Equal(result.Files[0].After, []byte(part)) {
					t.Fatalf("the edit did not change only its owning file: %+v", result.Files)
				}
			})
		}
	}
}

func formatScore(t *testing.T, source []byte) []byte {
	t.Helper()
	document, err := notation.ParseDocument(source)
	if err != nil {
		t.Fatal(err)
	}
	out, err := notation.Format(document)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestRevoiceKeepsAFormattedScoreFormatted: after each intent the score that
// started in canonical form is still in canonical form, including a chord whose
// last pitch ends in an octave comma, which cicada fmt separates from the
// bracket.
func TestRevoiceKeepsAFormattedScoreFormatted(t *testing.T) {
	for _, pattern := range []string{
		"[1 3 5] - [6, 1 3] - [3 5 7] - [7, 2 4] -",
		"[1 3 5] - [6 1' 3'] - [3 5 7'] - [7 2' 4'] -",
		"[a3 c4 e4] - [f4 a4 c5] - [c4 e4 g4] - [g4 b4 d5] -",
	} {
		source := formatScore(t, []byte(revoiceScore("a minor", pattern)))
		for _, keep := range []string{"first", "bass", "none"} {
			result, err := revoiceApply(t, string(source), &edit.RevoiceChords{Entity: "pattern:pad", Low: 40, High: 80, Keep: keep})
			if err != nil {
				t.Fatalf("%s keep %s: %v", pattern, keep, err)
			}
			if got := formatScore(t, result.Source); !bytes.Equal(got, result.Source) {
				t.Fatalf("%s keep %s: the result is not formatted:\n%s\nformatted:\n%s", pattern, keep, result.Source, got)
			}
		}
	}
	for _, intent := range []edit.Intent{
		&edit.SetRhythm{Entity: "pattern:beat", Lane: "rs", Onsets: 5, Rotate: 2},
		&edit.SetRhythm{Entity: "pattern:beat", Lane: "ch", Timeline: "son-clave-3-2", Accent: "first"},
		&edit.VaryRhythm{Entity: "pattern:beat", Lane: "sd", Operation: "reflect"},
		&edit.VaryRhythm{Entity: "pattern:beat", Lane: "bd", Operation: "complement"},
	} {
		source := formatScore(t, []byte(rhythmScoreText))
		result, err := rhythmApply(t, string(source), intent)
		if err != nil {
			t.Fatal(err)
		}
		if got := formatScore(t, result.Source); !bytes.Equal(got, result.Source) {
			t.Fatalf("%s: the result is not formatted:\n%s\nformatted:\n%s", intent.Kind(), result.Source, got)
		}
	}
}
