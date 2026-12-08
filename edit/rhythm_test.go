package edit_test

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/edit/editlog"
	"m31labs.dev/cicada/internal/musicmath"
	"m31labs.dev/cicada/notation"
)

const rhythmScoreText = `cicada 2
tempo 100
key a minor
track kit drums {}
pattern beat drums {
  swing = 56%
  nudge_sd = 4ms
  swing_ch = 60%
  humanize = 3
  bd: X... .... x5... ....
  sd: .... x... .... x...
  ch: xxxx xxxx xxxx xxxx
}
scene a { kit = beat }
song { a*2 }
`

func rhythmApply(t *testing.T, source string, intents ...edit.Intent) (*edit.Result, error) {
	t.Helper()
	return edit.Apply([]byte(source), edit.Envelope{Version: 1, Revision: edit.Revision([]byte(source)), Intents: intents}, edit.Options{Compiler: gridCompiler{}})
}

func rhythmMust(t *testing.T, source string, intents ...edit.Intent) *edit.Result {
	t.Helper()
	result, err := rhythmApply(t, source, intents...)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// laneTokens reads a lane's step texts from a score, one per step.
func laneTokens(t *testing.T, source []byte, pattern, lane string) []string {
	t.Helper()
	score, ds := notation.Parse(source)
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("score does not parse: %s", d.Message)
		}
	}
	for _, p := range score.Patterns {
		if p.Name != pattern {
			continue
		}
		for _, l := range p.Lanes {
			if l.Name == lane {
				var out []string
				for _, h := range l.Hits {
					out = append(out, h.Text)
				}
				return out
			}
		}
	}
	t.Fatalf("no lane %s in pattern %s", lane, pattern)
	return nil
}

// laneRow reads a lane as a rhythm: x for a hit of any spelling.
func laneRow(t *testing.T, source []byte, pattern, lane string) musicmath.Rhythm {
	t.Helper()
	var row strings.Builder
	for _, text := range laneTokens(t, source, pattern, lane) {
		if text == "." {
			row.WriteByte('.')
		} else {
			row.WriteByte('x')
		}
	}
	r, err := musicmath.ParseRow(row.String())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestSetRhythmEuclid(t *testing.T) {
	result := rhythmMust(t, rhythmScoreText, &edit.SetRhythm{Entity: "pattern:beat", Lane: "ch", Onsets: 3, Period: 8})
	if got := laneRow(t, result.Source, "beat", "ch").String(); got != "x..x..x.x..x..x." {
		t.Fatalf("ch lane = %s, want x..x..x.x..x..x.", got)
	}
	want := musicmath.Euclid(3, 8)
	got := laneRow(t, result.Source, "beat", "ch")
	for block := 0; block < 16; block += 8 {
		for i := 0; i < 8; i++ {
			if (got.Bits>>uint(block+i))&1 != (want.Bits>>uint(i))&1 {
				t.Fatalf("step %d differs from E(3,8) repeated", block+i)
			}
		}
	}
	// The other lanes and every pattern attribute stay as written.
	for _, lane := range []string{"bd", "sd"} {
		if !bytes.Equal([]byte(strings.Join(laneTokens(t, result.Source, "beat", lane), " ")), []byte(strings.Join(laneTokens(t, []byte(rhythmScoreText), "beat", lane), " "))) {
			t.Fatalf("lane %s changed", lane)
		}
	}
	for _, attr := range []string{"swing = 56%", "nudge_sd = 4ms", "swing_ch = 60%", "humanize = 3"} {
		if !strings.Contains(string(result.Source), attr) {
			t.Fatalf("attribute %q was lost:\n%s", attr, result.Source)
		}
	}
	if result.Label != "Rhythm · beat / ch set to E(3,8)" {
		t.Fatalf("label = %q", result.Label)
	}
	if len(result.Warnings) != 1 || len(result.Warnings[0]) != 1 {
		t.Fatalf("warnings = %v", result.Warnings)
	}
	words := result.Warnings[0][0]
	for _, want := range []string{"lane ch of pattern beat: E(3,8), repeated 2 times", "6 onsets, was 16", "kept as written: swing, nudge_sd, swing_ch, humanize"} {
		if !strings.Contains(words, want) {
			t.Fatalf("summary %q lacks %q", words, want)
		}
	}
	if result.Response["message"] != words {
		t.Fatalf("response message = %v", result.Response["message"])
	}
}

func TestSetRhythmEuclidRotatedWords(t *testing.T) {
	result := rhythmMust(t, rhythmScoreText, &edit.SetRhythm{Entity: "pattern:beat", Lane: "ch", Onsets: 5, Rotate: 2})
	row := laneRow(t, result.Source, "beat", "ch")
	if want := musicmath.Euclid(5, 16).Rotate(2); row != want {
		t.Fatalf("ch lane = %s, want %s", row, want)
	}
	if ok, _ := row.IsEuclidean(); !ok || row.Necklace() != musicmath.Euclid(5, 16).Necklace() {
		t.Fatalf("written lane %s is not in the necklace of E(5,16)", row)
	}
	if result.Label != "Rhythm · beat / ch set to E(5,16) delayed 2" {
		t.Fatalf("label = %q", result.Label)
	}
	if !strings.Contains(result.Warnings[0][0], "lane ch of pattern beat: E(5,16) delayed by 2; 5 onsets, was 16") {
		t.Fatalf("summary = %q", result.Warnings[0][0])
	}
}

func TestSetRhythmKeepsHitText(t *testing.T) {
	source := strings.Replace(rhythmScoreText, "bd: X... .... x5... ....", "bd: X . . . x5 . . . . . . . . . . .", 1)
	result := rhythmMust(t, source, &edit.SetRhythm{Entity: "pattern:beat", Lane: "bd", Onsets: 4})
	want := "X . . . x5 . . . x . . . x . . ."
	if got := strings.Join(laneTokens(t, result.Source, "beat", "bd"), " "); got != want {
		t.Fatalf("bd lane = %q, want %q", got, want)
	}
	if !strings.Contains(string(result.Source), "bd: "+want+"\n") {
		t.Fatalf("spacing of the lane changed:\n%s", result.Source)
	}
	// Ratchet and chance on a step that stays a hit stay too; a hit that goes
	// away takes its text with it.
	source = strings.Replace(rhythmScoreText, "bd: X... .... x5... ....", "bd: x*2?50 x . . . . . . . . . . . . . .", 1)
	result = rhythmMust(t, source, &edit.SetRhythm{Entity: "pattern:beat", Lane: "bd", Onsets: 2, Period: 8})
	if got := strings.Join(laneTokens(t, result.Source, "beat", "bd"), " ")[:8]; got != "x*2?50 ." {
		t.Fatalf("a kept hit lost its ratchet or chance: %q", got)
	}
}

func TestSetRhythmAccentFirst(t *testing.T) {
	result := rhythmMust(t, rhythmScoreText, &edit.SetRhythm{Entity: "pattern:beat", Lane: "sd", Onsets: 3, Period: 8, Rotate: 2, Accent: "first"})
	got := strings.Join(laneTokens(t, result.Source, "beat", "sd"), "")
	// E(3,8) delayed 2 is x.x..x..; the first hit of each period is X.
	if got != "X.x..x..X.x..x.." {
		t.Fatalf("sd lane = %s", got)
	}
	// An existing hit that becomes the accented first hit keeps its ratchet.
	source := strings.Replace(rhythmScoreText, "sd: .... x... .... x...", "sd: x*3... .... .... ....", 1)
	result = rhythmMust(t, source, &edit.SetRhythm{Entity: "pattern:beat", Lane: "sd", Onsets: 4, Accent: "first"})
	if got := strings.Join(laneTokens(t, result.Source, "beat", "sd"), " "); !strings.HasPrefix(got, "X*3 ") {
		t.Fatalf("accented first hit = %q", got)
	}
}

func TestSetRhythmTimeline(t *testing.T) {
	result := rhythmMust(t, rhythmScoreText, &edit.SetRhythm{Entity: "pattern:beat", Lane: "sd", Timeline: "son-clave-3-2"})
	if got := laneRow(t, result.Source, "beat", "sd").String(); got != "x..x..x...x.x..." {
		t.Fatalf("sd lane = %s, want son clave 3-2", got)
	}
	if result.Label != "Rhythm · beat / sd set to son-clave-3-2" {
		t.Fatalf("label = %q", result.Label)
	}
	rotated := rhythmMust(t, rhythmScoreText, &edit.SetRhythm{Entity: "pattern:beat", Lane: "sd", Timeline: "son-clave-3-2", Rotate: 8})
	if got := laneRow(t, rotated.Source, "beat", "sd").String(); got != "..x.x...x..x..x." {
		t.Fatalf("rotated sd lane = %s, want son clave 2-3", got)
	}

	long := strings.Replace(rhythmScoreText, "bd: X... .... x5... ....", "bd: X... .... x5... .... X... .... x5... ....", 1)
	long = strings.Replace(long, "sd: .... x... .... x...", "sd: .... x... .... x... .... x... .... x...", 1)
	long = strings.Replace(long, "ch: xxxx xxxx xxxx xxxx", "ch: xxxx xxxx xxxx xxxx xxxx xxxx xxxx xxxx", 1)
	twice := rhythmMust(t, long, &edit.SetRhythm{Entity: "pattern:beat", Lane: "sd", Timeline: "son-clave-3-2"})
	if got := laneRow(t, twice.Source, "beat", "sd").String(); got != "x..x..x...x.x...x..x..x...x.x..." {
		t.Fatalf("32-step sd lane = %s, want the clave twice", got)
	}

	twelve := `cicada 2
track kit drums {}
pattern beat drums {
  bd: x... .... ....
}
scene a { kit = beat }
song { a }
`
	_, err := rhythmApply(t, twelve, &edit.SetRhythm{Entity: "pattern:beat", Lane: "bd", Timeline: "son-clave-3-2"})
	if err == nil || err.Error() != "timeline son-clave-3-2 has 16 steps, which does not divide the pattern's 12 steps" {
		t.Fatalf("12 steps: %v", err)
	}
	bell := rhythmMust(t, twelve, &edit.SetRhythm{Entity: "pattern:beat", Lane: "bd", Timeline: "ashanti"})
	if got := laneRow(t, bell.Source, "beat", "bd").String(); got != "x.xx.x.xx.x." {
		t.Fatalf("12-step bell = %s", got)
	}
}

func TestSetRhythmAddsLane(t *testing.T) {
	result := rhythmMust(t, rhythmScoreText, &edit.SetRhythm{Entity: "pattern:beat", Lane: "rs", Onsets: 5})
	if got := laneRow(t, result.Source, "beat", "rs"); got != musicmath.Euclid(5, 16) {
		t.Fatalf("new lane = %s, want %s", got, musicmath.Euclid(5, 16))
	}
	if !strings.Contains(string(result.Source), "  ch: xxxx xxxx xxxx xxxx\n  rs: x..x ..x. .x.. x...\n}") {
		t.Fatalf("the new lane is not on its own line after the last lane, in the same layout:\n%s", result.Source)
	}
	if !strings.Contains(result.Warnings[0][0], "new lane added after the last lane; 5 onsets") {
		t.Fatalf("summary = %q", result.Warnings[0][0])
	}
	// A one-line pattern gets the lane on the same line.
	inline := "cicada 2\ntrack kit drums {}\npattern beat drums { bd: x... x... }\nscene a { kit = beat }\nsong { a }\n"
	added := rhythmMust(t, inline, &edit.SetRhythm{Entity: "pattern:beat", Lane: "sd", Onsets: 1, Period: 4, Accent: "first"})
	if !strings.Contains(string(added.Source), "pattern beat drums { bd: x... x... sd: X... X... }") {
		t.Fatalf("one-line pattern:\n%s", added.Source)
	}
	// A lane the kit lacks is refused.
	_, err := rhythmApply(t, rhythmScoreText, &edit.SetRhythm{Entity: "pattern:beat", Lane: "zz", Onsets: 3})
	if err == nil || err.Error() != "lane zz is not in this track's kit" {
		t.Fatalf("unknown lane: %v", err)
	}
	_, err = rhythmApply(t, rhythmScoreText, &edit.SetRhythm{Entity: "pattern:beat", Lane: "Bad Lane", Onsets: 3})
	if err == nil || err.Error() != "lane Bad Lane is not in this track's kit" {
		t.Fatalf("badly spelled lane: %v", err)
	}
}

func TestSetRhythmUnchanged(t *testing.T) {
	source := strings.Replace(rhythmScoreText, "ch: xxxx xxxx xxxx xxxx", "ch: x... x... x... x...", 1)
	result := rhythmMust(t, source, &edit.SetRhythm{Entity: "pattern:beat", Lane: "ch", Onsets: 4})
	if !result.Unchanged || string(result.Source) != source {
		t.Fatalf("an edit that changes nothing changed the source:\n%s", result.Source)
	}
	if !strings.Contains(result.Warnings[0][0], "already held this rhythm, so nothing changed") {
		t.Fatalf("summary = %q", result.Warnings[0][0])
	}
}

func rhythmSon(t *testing.T) string {
	t.Helper()
	return strings.Replace(rhythmScoreText, "sd: .... x... .... x...", "sd: x..x ..x. ..x. x...", 1)
}

func TestVaryRhythmRotate(t *testing.T) {
	result := rhythmMust(t, rhythmSon(t), &edit.VaryRhythm{Entity: "pattern:beat", Lane: "sd", Operation: "rotate", Amount: 8})
	if got := laneRow(t, result.Source, "beat", "sd").String(); got != "..x.x...x..x..x." {
		t.Fatalf("son clave rotated 8 = %s, want the 2-3 row", got)
	}
	if result.Label != "Rhythm · beat / sd rotated 8 steps" {
		t.Fatalf("label = %q", result.Label)
	}
	// Each step's whole cell moves with it.
	cells := strings.Replace(rhythmScoreText, "bd: X... .... x5... ....", "bd: X*2?50 . . x5 . . . . . . . . . . . .", 1)
	moved := rhythmMust(t, cells, &edit.VaryRhythm{Entity: "pattern:beat", Lane: "bd", Operation: "rotate", Amount: 2})
	if got := strings.Join(laneTokens(t, moved.Source, "beat", "bd"), " "); got != ". . X*2?50 . . x5 . . . . . . . . . ." {
		t.Fatalf("cells = %q", got)
	}
	negative := rhythmMust(t, rhythmSon(t), &edit.VaryRhythm{Entity: "pattern:beat", Lane: "sd", Operation: "rotate", Amount: -8})
	if got := laneRow(t, negative.Source, "beat", "sd").String(); got != "..x.x...x..x..x." {
		t.Fatalf("rotated -8 = %s", got)
	}
}

func TestVaryRhythmRotateOnset(t *testing.T) {
	result := rhythmMust(t, rhythmScoreText, &edit.SetRhythm{Entity: "pattern:beat", Lane: "sd", Onsets: 5}, &edit.VaryRhythm{Entity: "pattern:beat", Lane: "sd", Operation: "rotate-onset", Amount: 2})
	if got := laneRow(t, result.Source, "beat", "sd").String(); got != "x..x..x...x..x.." {
		t.Fatalf("E(5,16) started on onset 2 = %s, want the bossa-nova row", got)
	}
	if result.Labels[1] != "Rhythm · beat / sd started on onset 2" {
		t.Fatalf("label = %q", result.Labels[1])
	}
}

func TestVaryRhythmReflect(t *testing.T) {
	result := rhythmMust(t, rhythmSon(t), &edit.VaryRhythm{Entity: "pattern:beat", Lane: "sd", Operation: "reflect"})
	before, after := laneRow(t, []byte(rhythmSon(t)), "beat", "sd"), laneRow(t, result.Source, "beat", "sd")
	if after.Necklace() != before.Necklace() {
		t.Fatalf("son clave reflected is %s, not in the same necklace as %s", after, before)
	}
	short := "cicada 2\ntrack kit drums {}\npattern beat drums {\n  bd: x.x. ....\n}\nscene a { kit = beat }\nsong { a }\n"
	reflected := rhythmMust(t, short, &edit.VaryRhythm{Entity: "pattern:beat", Lane: "bd", Operation: "reflect"})
	if got := laneRow(t, reflected.Source, "beat", "bd").String(); got != "x.....x." {
		t.Fatalf("x.x..... reflected = %s, want x.....x.", got)
	}
	if reflected.Label != "Rhythm · beat / bd reflected" {
		t.Fatalf("label = %q", reflected.Label)
	}
	// The text moves with the hit.
	text := "cicada 2\ntrack kit drums {}\npattern beat drums {\n  bd: x5*2 . x?30 . . . . .\n}\nscene a { kit = beat }\nsong { a }\n"
	moved := rhythmMust(t, text, &edit.VaryRhythm{Entity: "pattern:beat", Lane: "bd", Operation: "reflect"})
	if got := strings.Join(laneTokens(t, moved.Source, "beat", "bd"), " "); got != "x5*2 . . . . . x?30 ." {
		t.Fatalf("reflected cells = %q", got)
	}
}

func TestVaryRhythmComplement(t *testing.T) {
	result := rhythmMust(t, rhythmScoreText, &edit.VaryRhythm{Entity: "pattern:beat", Lane: "bd", Operation: "complement"})
	if got := strings.Join(laneTokens(t, result.Source, "beat", "bd"), ""); got != ".xxxxxxx.xxxxxxx" {
		t.Fatalf("complement of X... .... x5... .... = %s", got)
	}
	if result.Label != "Rhythm · beat / bd complemented; hit levels, ratchets and chances are not kept" {
		t.Fatalf("label = %q", result.Label)
	}
	if !strings.Contains(result.Warnings[0][0], "14 onsets, was 2") && !strings.Contains(result.Warnings[0][0], "onsets, was 2") {
		t.Fatalf("summary = %q", result.Warnings[0][0])
	}
	// An empty lane complements to a full one.
	empty := strings.Replace(rhythmScoreText, "sd: .... x... .... x...", "sd: .... .... .... ....", 1)
	full := rhythmMust(t, empty, &edit.VaryRhythm{Entity: "pattern:beat", Lane: "sd", Operation: "complement"})
	if got := laneRow(t, full.Source, "beat", "sd").String(); got != "xxxxxxxxxxxxxxxx" {
		t.Fatalf("complement of an empty lane = %s", got)
	}
}

func TestRhythmUndo(t *testing.T) {
	for _, intent := range []edit.Intent{
		&edit.SetRhythm{Entity: "pattern:beat", Lane: "rs", Onsets: 5, Rotate: 1},
		&edit.SetRhythm{Entity: "pattern:beat", Lane: "ch", Timeline: "son-clave-3-2"},
		&edit.VaryRhythm{Entity: "pattern:beat", Lane: "ch", Operation: "complement"},
		&edit.VaryRhythm{Entity: "pattern:beat", Lane: "bd", Operation: "reflect"},
	} {
		result := rhythmMust(t, rhythmScoreText, intent)
		scorePath := filepath.Join(t.TempDir(), "main.cicada")
		if err := editlog.RecordApply(scorePath, []byte(rhythmScoreText), result.Source, result.Label, "studio", "", time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		_, undone, err := editlog.PeekUndo(scorePath, result.Source)
		if err != nil {
			t.Fatalf("%s: PeekUndo: %v", intent.Kind(), err)
		}
		if !bytes.Equal(undone, []byte(rhythmScoreText)) {
			t.Fatalf("%s: one Undo did not restore the bytes:\n%s", intent.Kind(), undone)
		}
	}
}

func TestRhythmRefusals(t *testing.T) {
	notes := "cicada 2\ntrack lead acid {}\npattern riff { 1 . 5 . }\nscene a { lead = riff }\nsong { a }\n"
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
	for _, c := range []struct {
		name, source string
		intent       edit.Intent
		reason, want string
	}{
		{"notes pattern", notes, &edit.SetRhythm{Entity: "pattern:riff", Lane: "bd", Onsets: 2}, "not_drum_pattern", "setrhythm needs a drum pattern"},
		{"notes pattern vary", notes, &edit.VaryRhythm{Entity: "pattern:riff", Lane: "bd", Operation: "reflect"}, "not_drum_pattern", "varyrhythm needs a drum pattern"},
		{"performance pattern", performance, &edit.SetRhythm{Entity: "pattern:phrase", Lane: "bd", Onsets: 2}, "not_drum_pattern", "setrhythm needs a drum pattern"},
		{"both", rhythmScoreText, &edit.SetRhythm{Entity: "pattern:beat", Lane: "bd", Onsets: 3, Timeline: "tresillo"}, "onsets_and_timeline", "give onsets or a timeline, not both"},
		{"neither", rhythmScoreText, &edit.SetRhythm{Entity: "pattern:beat", Lane: "bd"}, "onsets_out_of_range", "choose onsets from 1 to 16 for a period of 16 steps"},
		{"too many onsets", rhythmScoreText, &edit.SetRhythm{Entity: "pattern:beat", Lane: "bd", Onsets: 9, Period: 8}, "onsets_out_of_range", "choose onsets from 1 to 8 for a period of 8 steps"},
		{"negative onsets", rhythmScoreText, &edit.SetRhythm{Entity: "pattern:beat", Lane: "bd", Onsets: -1}, "onsets_out_of_range", "choose onsets from 1 to 16 for a period of 16 steps"},
		{"period", rhythmScoreText, &edit.SetRhythm{Entity: "pattern:beat", Lane: "bd", Onsets: 3, Period: 6}, "period_not_divisor", "period 6 does not divide the pattern's 16 steps"},
		{"period too long", rhythmScoreText, &edit.SetRhythm{Entity: "pattern:beat", Lane: "bd", Onsets: 3, Period: 32}, "period_not_divisor", "period 32 does not divide the pattern's 16 steps"},
		{"negative period", rhythmScoreText, &edit.SetRhythm{Entity: "pattern:beat", Lane: "bd", Onsets: 3, Period: -4}, "period_not_divisor", "period -4 does not divide the pattern's 16 steps"},
		{"rotate", rhythmScoreText, &edit.SetRhythm{Entity: "pattern:beat", Lane: "bd", Onsets: 3, Period: 8, Rotate: 8}, "rotate_out_of_range", "rotate must be 0 to 7"},
		{"rotate negative", rhythmScoreText, &edit.SetRhythm{Entity: "pattern:beat", Lane: "bd", Onsets: 3, Rotate: -1}, "rotate_out_of_range", "rotate must be 0 to 15"},
		{"unknown timeline", rhythmScoreText, &edit.SetRhythm{Entity: "pattern:beat", Lane: "bd", Timeline: "no-such"}, "unknown_timeline", `unknown timeline "no-such"; cicada theory --timelines lists them`},
		{"timeline steps", rhythmScoreText, &edit.SetRhythm{Entity: "pattern:beat", Lane: "bd", Timeline: "aksak"}, "timeline_steps", "timeline aksak has 9 steps, which does not divide the pattern's 16 steps"},
		{"timeline period", rhythmScoreText, &edit.SetRhythm{Entity: "pattern:beat", Lane: "bd", Timeline: "son-clave-3-2", Period: 8}, "period_with_timeline", "timeline son-clave-3-2 sets its own period of 16 steps; leave period out or give 16"},
		{"timeline rotate", rhythmScoreText, &edit.SetRhythm{Entity: "pattern:beat", Lane: "bd", Timeline: "son-clave-3-2", Rotate: 16}, "rotate_out_of_range", "rotate must be 0 to 15"},
		{"kit", rhythmScoreText, &edit.SetRhythm{Entity: "pattern:beat", Lane: "kazoo", Onsets: 3}, "lane_not_in_kit", "lane kazoo is not in this track's kit"},
		{"vary lane", rhythmScoreText, &edit.VaryRhythm{Entity: "pattern:beat", Lane: "rs", Operation: "rotate", Amount: 1}, "unknown_lane", "pattern beat has no lane rs"},
		{"vary empty", strings.Replace(rhythmScoreText, "sd: .... x... .... x...", "sd: .... .... .... ....", 1), &edit.VaryRhythm{Entity: "pattern:beat", Lane: "sd", Operation: "rotate", Amount: 1}, "lane_empty", "lane sd has no hits to vary"},
		{"vary empty onset", strings.Replace(rhythmScoreText, "sd: .... x... .... x...", "sd: .... .... .... ....", 1), &edit.VaryRhythm{Entity: "pattern:beat", Lane: "sd", Operation: "rotate-onset", Amount: 0}, "lane_empty", "lane sd has no hits to vary"},
		{"onset", rhythmScoreText, &edit.VaryRhythm{Entity: "pattern:beat", Lane: "sd", Operation: "rotate-onset", Amount: 2}, "onset_out_of_range", "lane sd has 2 onsets; choose an onset from 0 to 1"},
		{"onset negative", rhythmScoreText, &edit.VaryRhythm{Entity: "pattern:beat", Lane: "sd", Operation: "rotate-onset", Amount: -1}, "onset_out_of_range", "lane sd has 2 onsets; choose an onset from 0 to 1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := rhythmApply(t, c.source, c.intent)
			if err == nil {
				t.Fatalf("refusal %q: the intent was accepted", c.want)
			}
			if err.Error() != c.want {
				t.Fatalf("message = %q, want %q", err.Error(), c.want)
			}
			var located *edit.IntentError
			var reason *edit.ReasonError
			if !errors.As(err, &located) || !errors.As(err, &reason) || reason.Reason != c.reason {
				t.Fatalf("reason = %+v, want %s", reason, c.reason)
			}
		})
	}
	for _, intent := range []edit.Intent{
		&edit.SetRhythm{Entity: "pattern:beat", Lane: "bd", Onsets: 3, Accent: "loud"},
		&edit.VaryRhythm{Entity: "pattern:beat", Lane: "bd", Operation: "melt"},
	} {
		if _, err := rhythmApply(t, rhythmScoreText, intent); err == nil {
			t.Fatalf("%+v was accepted", intent)
		}
	}
	if _, err := rhythmApply(t, rhythmScoreText, &edit.SetRhythm{Entity: "pattern:nope", Lane: "bd", Onsets: 3}); err == nil || !strings.Contains(err.Error(), `unknown pattern "nope"`) {
		t.Fatalf("unknown pattern: %v", err)
	}
}
