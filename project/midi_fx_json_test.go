package project_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/render"
)

// fxJSONScore wraps one pattern body in a score with one track. The track
// kind and the key vary so that scale_lock = on has a scale to read.
func fxJSONScore(header, body string) string {
	return "cicada 2\ntempo 112\nkey d dorian\ntrack keys poly_keys {}\n" + header + " {\n" + body + "}\nscene main { keys = held }\nsong { main*1 }\n"
}

const fxJSONNotes = "  [d3 f3 a3] - - - [g3 b3 d4] e4 g#4 -\n"

var fxJSONCases = []struct {
	name   string
	score  string
	field  string // a JSON key the pattern must carry
	active bool   // the effect changes the music
}{
	{"arp", fxJSONScore("pattern held notes", "  step = 1/8\n  arp = up\n"+fxJSONNotes), `"arp": "up"`, true},
	{"arp_rate", fxJSONScore("pattern held notes", "  step = 1/8\n  arp = up\n  arp_rate = 1/8t\n"+fxJSONNotes), `"arp_rate": "1/8t"`, true},
	{"arp_octaves", fxJSONScore("pattern held notes", "  step = 1/8\n  arp = down\n  arp_octaves = 3\n"+fxJSONNotes), `"arp_octaves": 3`, true},
	{"arp_gate", fxJSONScore("pattern held notes", "  step = 1/8\n  arp = updown\n  arp_gate = 40%\n"+fxJSONNotes), `"arp_gate": 40`, true},
	{"chord", fxJSONScore("pattern held notes", "  step = 1/8\n  chord = maj7\n"+fxJSONNotes), `"chord": "maj7"`, true},
	{"scale_lock", fxJSONScore("pattern held notes", "  step = 1/8\n  scale_lock = on\n"+fxJSONNotes), `"scale_lock": "on"`, true},
	{"scale_lock_named", fxJSONScore("pattern held notes", "  step = 1/8\n  scale_lock = blues\n"+fxJSONNotes), `"scale_lock": "blues"`, true},
	{"strum_ms", fxJSONScore("pattern held notes", "  step = 1/8\n  strum = 30ms\n"+fxJSONNotes), `"strum": "30ms"`, true},
	{"strum_ticks", fxJSONScore("pattern held notes", "  step = 1/8\n  strum = -40ticks\n"+fxJSONNotes), `"strum": "-40ticks"`, true},
	{"all", fxJSONScore("pattern held notes", "  step = 1/8\n  scale_lock = on\n  chord = min7\n  arp = updown\n  arp_rate = 1/8\n  arp_octaves = 2\n  arp_gate = 60%\n  strum = 20ticks\n"+fxJSONNotes), `"arp_gate": 60`, true},
	{"with_pattern_settings", fxJSONScore("pattern held notes", "  step = 1/8\n  swing = 58%\n  gate = 80%\n  transpose = 2\n  humanize = 6\n  seed = 9\n  chord = triad\n  arp = random\n  d3*2 - f3^ a3?70 [a3 c4 e4] - g3 - c4 - -\n"), `"chord": "triad"`, true},
	{"acid_pattern", "cicada 2\ntempo 112\nkey d dorian\ntrack keys acid {}\npattern held acid {\n  step = 1/8\n  arp = up\n  1 3 5 3 1 - 5 -\n}\nscene main { keys = held }\nsong { main*1 }\n", `"arp": "up"`, true},
	{"performance_pattern", "cicada 2\ntempo 120\ntrack keys poly_keys {}\npattern held performance length=3840ticks arp=up arp_rate=1/8 strum=10ticks {\n note 60 at=0ticks length=1000ticks velocity=100;\n note 64 at=0ticks length=1000ticks velocity=100;\n note 67 at=1920ticks length=1000ticks velocity=90;\n}\nscene main { keys = held }\nsong { main*1 }\n", `"arp_rate": "1/8"`, true},
	{"written_off", fxJSONScore("pattern held notes", "  step = 1/8\n  arp = off\n  chord = off\n  arp_octaves = 1\n"+fxJSONNotes), `"arp": "off"`, false},
}

func fxJSONProject(t *testing.T, source string) (*notation.Score, *project.Project) {
	t.Helper()
	score, ds := notation.Parse([]byte(source))
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("parse %s: %s\n%s", d.Code, d.Message, source)
		}
	}
	p, ds := project.FromScore(score)
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("FromScore %s: %s\n%s", d.Code, d.Message, source)
		}
	}
	return score, p
}

func fxJSONRender(t *testing.T, source string) [32]byte {
	t.Helper()
	score, ds := notation.Parse([]byte(source))
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("parse %s: %s\n%s", d.Code, d.Message, source)
		}
	}
	var wav bytes.Buffer
	if _, err := render.WAV(score, render.Options{}, &wav); err != nil {
		t.Fatalf("render: %v\n%s", err, source)
	}
	return sha256.Sum256(wav.Bytes())
}

func fxJSONFormat(t *testing.T, source []byte) string {
	t.Helper()
	document, err := notation.ParseDocument(source)
	if err != nil {
		t.Fatalf("parse document: %v\n%s", err, source)
	}
	formatted, err := notation.Format(document)
	if err != nil {
		t.Fatalf("format: %v\n%s", err, source)
	}
	return string(formatted)
}

// TestMIDIFXSettingsTravelThroughProjectJSON: score to JSON to project to
// score keeps the effect settings and the music for each attribute.
func TestMIDIFXSettingsTravelThroughProjectJSON(t *testing.T) {
	for _, tc := range fxJSONCases {
		t.Run(tc.name, func(t *testing.T) {
			_, original := fxJSONProject(t, tc.score)
			data, err := project.CanonicalJSON(original)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(data), `"midi_fx"`) {
				t.Fatalf("project JSON has no midi_fx:\n%s", data)
			}
			var indented bytes.Buffer
			if err := json.Indent(&indented, data, "", "  "); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(indented.String(), tc.field) {
				t.Fatalf("project JSON lacks %s:\n%s", tc.field, indented.String())
			}
			decoded, err := project.DecodeJSON(data)
			if err != nil {
				t.Fatalf("DecodeJSON: %v", err)
			}
			again, err := project.CanonicalJSON(decoded)
			if err != nil || !bytes.Equal(data, again) {
				t.Fatalf("canonical JSON changed on decode: %v", err)
			}
			wantSource, err := project.ToSource(original)
			if err != nil {
				t.Fatal(err)
			}
			gotSource, err := project.ToSource(decoded)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(wantSource, gotSource) {
				t.Fatalf("score from the decoded project differs\nwant:\n%s\ngot:\n%s", wantSource, gotSource)
			}
			// The written score is in the form cicada fmt keeps.
			formatted := fxJSONFormat(t, gotSource)
			if fxJSONFormat(t, []byte(formatted)) != formatted {
				t.Fatalf("cicada fmt is not stable on the written score:\n%s", gotSource)
			}
			if fxJSONFormat(t, wantSource) != formatted {
				t.Fatalf("the two written scores differ after cicada fmt")
			}
			// The compiled notes that the engine plays are the same.
			wantCfg, err := project.CompileEngine(original, 48000, 4096)
			if err != nil {
				t.Fatal(err)
			}
			gotCfg, err := project.CompileEngine(decoded, 48000, 4096)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(wantCfg.Patterns, gotCfg.Patterns) {
				t.Fatalf("engine patterns differ after the JSON round trip")
			}
			if tc.active && wantCfg.Patterns[0].Slots[0].Performance == nil {
				t.Fatalf("the effect made no performance, so the case proves nothing")
			}
			// The audio is the same bits.
			if before, after := fxJSONRender(t, tc.score), fxJSONRender(t, string(gotSource)); before != after {
				t.Fatalf("render hash before %x, after the round trip %x", before[:6], after[:6])
			}
		})
	}
}

// TestMIDIFXRenderDiffersFromPlainPattern guards the cases above: each active
// effect changes the audio, so an equal hash after a round trip means the
// effect survived and not that it never mattered.
func TestMIDIFXRenderDiffersFromPlainPattern(t *testing.T) {
	plain := fxJSONRender(t, fxJSONScore("pattern held notes", "  step = 1/8\n"+fxJSONNotes))
	for _, tc := range fxJSONCases {
		if !tc.active || tc.name == "acid_pattern" || tc.name == "performance_pattern" || tc.name == "with_pattern_settings" {
			continue
		}
		if fxJSONRender(t, tc.score) == plain {
			t.Errorf("%s renders like the plain pattern", tc.name)
		}
	}
}

// TestMIDIFXLoadedOldDocumentRendersAsBefore: a document written before this
// field existed has no midi_fx, loads, and plays what it played. The fixture
// is the project JSON that the previous build wrote for a score with arp, chord
// and strum, which dropped them.
func TestMIDIFXLoadedOldDocumentRendersAsBefore(t *testing.T) {
	old, err := os.ReadFile("testdata/midi-fx-before-change.json")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(old, []byte("midi_fx")) {
		t.Fatal("the fixture must predate midi_fx")
	}
	decoded, err := project.DecodeJSON(old)
	if err != nil {
		t.Fatalf("an old document must load: %v", err)
	}
	for _, pattern := range decoded.Patterns {
		if pattern.MIDIFX != nil {
			t.Fatalf("pattern %s gained midi_fx from an old document", pattern.ID)
		}
	}
	again, err := project.CanonicalJSON(decoded)
	if err != nil || !bytes.Equal(old, again) {
		t.Fatalf("an old document changed on load and save: %v", err)
	}
	source, err := project.ToSource(decoded)
	if err != nil {
		t.Fatal(err)
	}
	// The fixture's score is fxJSONCases "all" without its effects.
	plain := fxJSONScore("pattern held notes", "  step = 1/8\n"+fxJSONNotes)
	if got, want := fxJSONRender(t, string(source)), fxJSONRender(t, plain); got != want {
		t.Fatalf("old document renders %x, the plain pattern renders %x", got[:6], want[:6])
	}
}

// TestMIDIFXProjectJSONRefusals: the project JSON refuses the settings that a
// score refuses, and names the pattern.
func TestMIDIFXProjectJSONRefusals(t *testing.T) {
	_, base := fxJSONProject(t, fxJSONCases[0].score)
	data, err := project.CanonicalJSON(base)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, from, to, want string }{
		{"arp value", `"arp": "up"`, `"arp": "sideways"`, "invalid arp"},
		{"octaves range", `"arp": "up"`, `"arp": "up", "arp_octaves": 5`, "arp_octaves"},
		{"gate range", `"arp": "up"`, `"arp": "up", "arp_gate": 5`, "arp_gate"},
		{"strum value", `"arp": "up"`, `"arp": "up", "strum": "300ms"`, "strum"},
		{"unknown key", `"arp": "up"`, `"arp": "up", "swirl": 1`, "swirl"},
		{"nudge", `"midi_fx": {`, `"nudge_ticks": 10, "midi_fx": {`, "nudge"},
		{"drums", `"kind": "notes"`, `"kind": "drums"`, ""},
	} {
		doc := bytes.Replace(data, []byte(tc.from), []byte(tc.to), 1)
		if bytes.Equal(doc, data) {
			// The canonical form may have no space after the colon.
			compact := func(s string) []byte { return []byte(strings.ReplaceAll(s, `": `, `":`)) }
			doc = bytes.Replace(data, compact(tc.from), compact(tc.to), 1)
		}
		if bytes.Equal(doc, data) {
			t.Fatalf("%s: the edit found nothing to change in\n%s", tc.name, data)
		}
		_, err := project.DecodeJSON(doc)
		if err == nil {
			t.Errorf("%s: DecodeJSON accepted the document", tc.name)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error %q does not mention %q", tc.name, err, tc.want)
		}
	}
}

// TestMIDIFXExampleScaleLockMoves: the comments in examples/midi-fx.cicada
// name the notes the scale lock moves.
func TestMIDIFXExampleScaleLockMoves(t *testing.T) {
	score, diagnostics, err := project.LoadScore("../examples/midi-fx.cicada", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range diagnostics {
		if d.Severity == "error" {
			t.Fatalf("%s: %s", d.Code, d.Message)
		}
	}
	var fixed notation.Pattern
	for _, pattern := range score.Patterns {
		if pattern.Name == "fixed" {
			fixed = pattern
		}
	}
	compiled, err := project.CompilePattern(score, fixed, score.Tracks[2])
	if err != nil {
		t.Fatal(err)
	}
	perf := compiled[0].Pattern.Performance
	if perf == nil {
		t.Fatal("the scale lock made no performance")
	}
	var got []int
	for _, n := range perf.Notes {
		got = append(got, int(n.Note))
	}
	// D4 F4 G#4->G4 A4 C#5->C5 A4 F4 D4 in D dorian.
	want := []int{62, 65, 67, 69, 72, 69, 65, 62}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("scale lock notes %v, want %v", got, want)
	}
}
