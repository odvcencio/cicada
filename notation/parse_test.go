package notation

import (
	"bytes"
	"os"
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
)

func TestFirstAcidScore(t *testing.T) {
	src, err := os.ReadFile("../testdata/edition1/examples/first-acid.cicada")
	if err != nil {
		t.Fatal(err)
	}
	s, ds := Parse(src)
	if len(ds) != 0 {
		t.Fatalf("diagnostics: %+v", ds)
	}
	if s.Version != 1 || s.TempoMilli != 138000 || s.KeyRoot != "a" || s.Scale != "minor" {
		t.Fatalf("wrong header: %+v", s)
	}
	if len(s.Instruments) != 1 || len(s.Tracks) != 3 || len(s.Phrases) != 1 || len(s.Patterns) != 4 || len(s.Scenes) != 2 || len(s.Song) != 2 {
		t.Fatalf("wrong score shape: %+v", s)
	}
	if len(s.Patterns[0].Steps) != 16 || len(s.Patterns[3].Lanes) != 4 {
		t.Fatalf("wrong pattern shape: %+v", s.Patterns)
	}
	for _, lane := range s.Patterns[3].Lanes {
		if len(lane.Hits) != 16 {
			t.Fatalf("lane %s has %d hits", lane.Name, len(lane.Hits))
		}
	}
	if s.Song[0].Scene != "main" || s.Song[0].Bars != 8 || s.Song[1].Scene != "outro" || s.Song[1].Bars != 8 {
		t.Fatalf("wrong song: %+v", s.Song)
	}
	if len(s.Patterns[1].Steps) != 16 || s.Patterns[1].Steps[8].Transpose != 12 || len(s.Patterns[1].Parts) != 2 {
		t.Fatalf("phrase expansion failed: %+v", s.Patterns[1])
	}
	if s.Instruments[0].Name != "glassbass" || len(s.Instruments[0].Lets) != 4 || s.Instruments[0].Output == nil {
		t.Fatalf("custom instrument AST missing: %+v", s.Instruments)
	}
}

func TestOptionalLegacyHeader(t *testing.T) {
	source := []byte("track bass acid {}\npattern pulse acid steps=1 { 1 }\nscene main { bass=pulse }\nsong { main }\n")
	for _, text := range [][]byte{source, append([]byte("cicada 1\n"), source...)} {
		score, diagnostics := Parse(text)
		if len(diagnostics) != 0 || score == nil || score.Version != 1 {
			t.Fatalf("header variant: score=%+v diagnostics=%+v", score, diagnostics)
		}
	}
}

func TestPatternBodySettingsPrecedeCells(t *testing.T) {
	source := []byte("track bass acid {}\npattern p { 1 . swing=56% 3 . }\nscene main { bass=p }\nsong { main }\n")
	_, diagnostics := Parse(source)
	if len(diagnostics) == 0 || diagnostics[0].Code != "CICADA-SYNTAX" {
		t.Fatalf("interleaved setting should be a syntax error: %+v", diagnostics)
	}
}

func TestUnknownParameterHasPosition(t *testing.T) {
	src := []byte("cicada 1\ntrack bass acid {\n  mystery = 42\n}\npattern a acid steps=1 { 1 }\nscene main { bass=a }\nsong { main }\n")
	_, ds := Parse(src)
	if len(ds) != 1 || ds[0].Code != "CICADA-PARAM" || ds[0].Position.Line != 3 {
		t.Fatalf("expected line 3 unknown parameter, got %+v", ds)
	}
}

func TestSlideIntoRestWarning(t *testing.T) {
	src := []byte("cicada 1\ntrack bass acid {}\npattern a acid steps=2 { 1~ . }\nscene main { bass=a }\nsong { main }\n")
	_, ds := Parse(src)
	if len(ds) != 1 || ds[0].Code != "CICADA-SLIDE-REST" || ds[0].Severity != "warning" {
		t.Fatalf("expected slide warning, got %+v", ds)
	}
}

func TestPatternEndSlideWarningAllowsSceneTarget(t *testing.T) {
	src := []byte("cicada 1\ntrack bass acid {}\npattern a acid steps=2 { . 1~ }\npattern b acid steps=2 { 5 . }\nscene first { bass=a }\nscene second { bass=b }\nsong { first second }\n")
	_, ds := Parse(src)
	if len(ds) != 1 || ds[0].Code != "CICADA-SLIDE-REST" || !strings.Contains(ds[0].Message, "switch may supply one") {
		t.Fatalf("expected scene-aware slide warning, got %+v", ds)
	}
}

func TestSyntaxErrorPosition(t *testing.T) {
	src := []byte("cicada 1\ntrack bass acid {\n  cutoff = 620hz\n")
	_, ds := Parse(src)
	if len(ds) != 1 || ds[0].Code != "CICADA-SYNTAX" || !strings.Contains(ds[0].Message, "syntax error") {
		t.Fatalf("expected syntax error, got %+v", ds)
	}
}

func TestUnicodeScalarDiagnosticColumns(t *testing.T) {
	duplicate := []byte("cicada 1\ntitle \"🎵\" title \"second\"\ntrack bass acid {}\npattern p acid steps=1 { 1 }\nscene main { bass=p }\nsong { main }\n")
	_, diagnostics := Parse(duplicate)
	found := false
	for _, diagnostic := range diagnostics {
		if diagnostic.Code == "CICADA-DUPLICATE" && diagnostic.Position == (Position{Line: 2, Column: 11}) {
			found = true
		}
	}
	if !found {
		t.Fatalf("semantic column counted UTF-8 bytes: %+v", diagnostics)
	}
	_, diagnostics = Parse([]byte("cicada 1\ntitle \"🎵\" @\n"))
	if len(diagnostics) != 1 || diagnostics[0].Code != "CICADA-SYNTAX" || diagnostics[0].Position != (Position{Line: 2, Column: 11}) || strings.Contains(diagnostics[0].Message, "2:14:") {
		t.Fatalf("syntax column counted UTF-8 bytes: %+v", diagnostics)
	}
}

func TestSharpKeyAndModifiers(t *testing.T) {
	src := []byte("cicada 1 key c# minor track bass acid {} pattern a acid steps=2 { 1^~*2%50 c#3 } scene main { bass=a } song { main }")
	s, ds := Parse(src)
	if len(ds) != 0 {
		t.Fatalf("diagnostics: %+v", ds)
	}
	if s.KeyRoot != "c#" || s.Patterns[0].Steps[0].Text != "1^~*2%50" {
		t.Fatalf("wrong parsed pitch: %+v", s)
	}
}

func TestDenseDrumRows(t *testing.T) {
	src := []byte("cicada 1 track kit drums {} pattern beat drums steps=8 {\n  bd: Xx..x1x9.x;\n  ch: xxxxxxxx;\n  oh: x*2%50.......;\n}\nscene main { kit=beat } song { main }")
	s, ds := Parse(src)
	if len(ds) != 0 {
		t.Fatalf("diagnostics: %+v", ds)
	}
	var got [][]string
	for _, lane := range s.Patterns[0].Lanes {
		var hits []string
		for _, hit := range lane.Hits {
			hits = append(hits, hit.Text)
		}
		got = append(got, hits)
	}
	want := [][]string{
		{"X", "x", ".", ".", "x1", "x9", ".", "x"},
		{"x", "x", "x", "x", "x", "x", "x", "x"},
		{"x*2%50", ".", ".", ".", ".", ".", ".", "."},
	}
	if strings.Join(flatten(got), " ") != strings.Join(flatten(want), " ") || len(got) != len(want) {
		t.Fatalf("dense rows = %q, want %q", got, want)
	}
	if s.Patterns[0].Lanes[0].Hits[5].Position.Column != 13 {
		t.Fatalf("x9 column = %d, want 13", s.Patterns[0].Lanes[0].Hits[5].Position.Column)
	}
}

func TestFractionValuesParse(t *testing.T) {
	src := []byte("cicada 1 track bass acid {} fx echo { time = 1/8. swing = 1/16t div = 3/4 } pattern a acid steps=1 { 1 } scene main { bass=a } song { main }")
	s, ds := Parse(src)
	if len(ds) != 1 || ds[0].Code != "CICADA-UNSUPPORTED" {
		t.Fatalf("expected only the unsupported effect diagnostic, got %+v", ds)
	}
	var values []string
	for _, param := range s.Effects[0].Params {
		values = append(values, param.Value)
	}
	if strings.Join(values, " ") != "1/8. 1/16t 3/4" {
		t.Fatalf("fraction values = %q", values)
	}
}

func TestEditionTwoNamedMixerAndLegacyAliasGate(t *testing.T) {
	source := []byte("cicada 2\nfx room delay {}\ntrack bass acid { mute = off send room = 0.25 pre }\npattern pulse acid { 1 }\nscene main { bass=pulse }\nsong { main }\n")
	score, diagnostics := Parse(source)
	if score == nil || score.Version != 2 || parseHasErrors(diagnostics) {
		t.Fatalf("edition 2 named mixer score: %+v, %+v", score, diagnostics)
	}
	for _, legacy := range [][]byte{
		[]byte("cicada 2\nfx delay {}\ntrack bass acid { send_a = 0.25 }\npattern pulse acid { 1 }\nscene main { bass=pulse }\nsong { main }\n"),
		[]byte("cicada 2\ntrack bass acid { level = off }\npattern pulse acid { 1 }\nscene main { bass=pulse }\nsong { main }\n"),
	} {
		_, diagnostics := Parse(legacy)
		found := false
		for _, diagnostic := range diagnostics {
			found = found || diagnostic.Code == "CICADA-VERSION"
		}
		if !found {
			t.Fatalf("edition 2 accepted a legacy mixer alias: %+v", diagnostics)
		}
	}
	manifestScore, diagnostics := ParseEdition([]byte("track bass acid {}\npattern pulse acid { 1 }\nscene main { bass=pulse }\nsong { main }\n"), 2)
	if manifestScore == nil || manifestScore.Version != 2 || parseHasErrors(diagnostics) {
		t.Fatalf("manifest edition 2 score: %+v, %+v", manifestScore, diagnostics)
	}
}

func parseHasErrors(diagnostics []Diagnostic) bool {
	for _, diagnostic := range diagnostics {
		if diagnostic.Severity == "error" {
			return true
		}
	}
	return false
}

func flatten(rows [][]string) []string {
	var out []string
	for _, row := range rows {
		out = append(out, row...)
	}
	return out
}

func TestCommentsAndHighlightQuery(t *testing.T) {
	src := []byte("cicada 1\n// notes for the next bar\ntrack bass acid {}\npattern a acid steps=1 { 1 }\nscene main { bass=a }\nsong { main }\n")
	root, walker, err := ParseTree(src)
	if err != nil {
		t.Fatal(err)
	}
	foundComment := false
	for i := 0; i < root.NamedChildCount(); i++ {
		if walker.Type(root.NamedChild(i)) == "comment" {
			foundComment = true
		}
	}
	if !foundComment {
		t.Fatal("comment missing from CST")
	}
	query, err := os.ReadFile("../language/highlights.scm")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gts.NewQuery(string(query), walker.Lang); err != nil {
		t.Fatalf("highlight query: %v", err)
	}
}

func TestUnsupportedAndSeedDiagnostics(t *testing.T) {
	cases := []struct {
		name, source, code string
	}{
		{"large project seed", "seed 4294967296", "CICADA-SEED"},
		{"large pattern seed", "", "CICADA-SEED"},
		{"effect", "fx echo {}", "CICADA-UNSUPPORTED"},
		{"mixer value", "track bass acid { solo = true }", "CICADA-SOLO"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pattern := "pattern a acid steps=1 { 1 }"
			if tc.name == "large pattern seed" {
				pattern = "pattern a acid steps=1 seed=4294967296 { 1 }"
			}
			track := "track bass acid {}"
			prefix := tc.source
			if tc.name == "mixer value" {
				track = tc.source
				prefix = ""
			}
			src := []byte("cicada 1\n" + prefix + "\n" + track + "\n" + pattern + "\nscene main { bass=a }\nsong { main }\n")
			_, ds := Parse(src)
			for _, d := range ds {
				if d.Code == tc.code && d.Position.Line > 0 {
					return
				}
			}
			t.Fatalf("want %s with position, got %+v", tc.code, ds)
		})
	}
}

func TestP2EngineUnsupportedMixerFormsNameTheirConstruct(t *testing.T) {
	cases := []struct {
		name, declarations, mixer, want string
	}{
		{"unknown effect kind", "fx echo echo {}\n", "", "effect kind echo"},
		{"second delay", "fx room delay {}\nfx other delay {}\n", "", "delay"},
		{"bus send", "fx room delay {}\nbus music { send room = 0.2 }\n", "", "music bus send"},
		{"non-fixed music level", "bus music { level = -2dB }\n", "", "music bus level"},
		{"SFX bus level", "bus sfx { level = -3dB }\n", "", "sfx bus level"},
		{"bus pan", "bus music { pan = 0.2 }\n", "", "music bus pan"},
		{"unsupported SFX insert", "fx warm drive {}\nbus sfx { insert = warm }\n", "", "sfx bus insert"},
		{"limiter track insert", "fx brick limiter {}\n", "insert = brick", "limiter as a track insert"},
		{"master insert", "fx wide chorus {}\nmaster { insert = wide }\n", "", "master inserts"},
		{"master send", "fx room delay {}\nmaster { send room = 0.2 }\n", "", "master send"},
		{"master output", "master { out = sfx }\n", "", "master out"},
		{"master pan", "master { pan = 0.2 }\n", "", "master pan"},
		{"compressor SFX insert", "fx glue comp {}\nbus sfx { insert = glue }\n", "", "sfx bus insert"},
		{"send to compressor", "fx glue comp {}\n", "send glue = 0.2", "send to comp effect glue"},
		{"send to bus", "", "send sfx = 0.2", "send to bus sfx"},
		{"custom output bus", "", "out = ambience", "output bus ambience"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := "cicada 1\n" + tc.declarations + "track bass acid { " + tc.mixer + " }\npattern p acid steps=1 { 1 }\nscene main { bass=p }\nsong { main }\n"
			_, diagnostics := Parse([]byte(source))
			for _, diagnostic := range diagnostics {
				if diagnostic.Code == "CICADA-UNSUPPORTED" && strings.Contains(diagnostic.Message, tc.want) {
					return
				}
			}
			t.Fatalf("want CICADA-UNSUPPORTED naming %q, got %+v", tc.want, diagnostics)
		})
	}
}

// A second reverb is a return of its own in edition 2 (slots C to H). Edition
// 1 addresses returns by kind (send_b), so there it reports CICADA-VERSION at
// the second declaration instead of "not implemented" at line 1.
func TestSecondReverbNeedsEditionTwo(t *testing.T) {
	_, diagnostics := Parse([]byte("cicada 1\nfx hall reverb {}\nfx room reverb {}\ntrack bass acid { }\npattern p acid steps=1 { 1 }\nscene main { bass=p }\nsong { main }\n"))
	found := false
	for _, d := range diagnostics {
		if d.Code == "CICADA-UNSUPPORTED" && strings.Contains(d.Message, "reverb") {
			t.Fatalf("edition 1 still calls a second reverb unsupported: %+v", d)
		}
		found = found || d.Code == "CICADA-VERSION" && strings.Contains(d.Message, "second reverb") && d.Position.Line == 3
	}
	if !found {
		t.Fatalf("want CICADA-VERSION at line 3, got %+v", diagnostics)
	}
	_, diagnostics = Parse([]byte("cicada 2\nfx hall reverb {}\nfx room reverb {}\ntrack bass acid { send room = 0.2 }\npattern p { c3 }\nscene main { bass = p }\nsong { main }\n"))
	for _, d := range diagnostics {
		if d.Severity == "error" {
			t.Fatalf("edition 2 refused a second reverb: %+v", d)
		}
	}
}

func TestAllDrumLanesParse(t *testing.T) {
	for _, body := range []string{
		"track kit drums { lt_tune = 1 }\npattern beat drums steps=4 { bd: x...; }",
		"track kit drums {}\npattern beat drums steps=4 { lt: x...; }",
	} {
		source := "cicada 1\ntempo 120\nkey a minor\n" + body + "\nscene main { kit=beat }\nsong { main }\n"
		_, diagnostics := Parse([]byte(source))
		for _, d := range diagnostics {
			if d.Severity == "error" {
				t.Fatalf("drum lane rejected: %s, diagnostics=%+v", body, diagnostics)
			}
		}
	}
}

func TestAuthoredKitKeepsBindingsAndParses(t *testing.T) {
	source, err := os.ReadFile("../testdata/edition1/examples/authored-kit.cicada")
	if err != nil {
		t.Fatal(err)
	}
	document, err := ParseDocument(source)
	if err != nil || !bytes.Equal(Print(document), source) {
		t.Fatalf("kit CST print changed source: %v", err)
	}
	formatted, err := Format(document)
	if err != nil {
		t.Fatal(err)
	}
	reparsed, err := ParseDocument(formatted)
	if err != nil {
		t.Fatalf("formatted kit is not grammar-valid: %v\n%s", err, formatted)
	}
	again, err := Format(reparsed)
	if err != nil || !bytes.Equal(formatted, again) {
		t.Fatalf("kit formatting is not stable: %v\n%s\n%s", err, formatted, again)
	}
	score, diagnostics := Parse(source)
	if score == nil || len(score.Kits) != 1 || len(score.Kits[0].Bindings) != 2 {
		t.Fatalf("kit bindings were not lowered: %+v, diagnostics=%+v", score, diagnostics)
	}
	if kit := score.Kits[0]; kit.Name != "steel" || kit.Bindings[0].Lane != "bd" || kit.Bindings[0].Target != "kick" || kit.Bindings[1].Lane != "ch" || kit.Bindings[1].Target != "builtin.ch" {
		t.Fatalf("kit binding changed: %+v", kit)
	}
	if len(diagnostics) != 0 {
		t.Fatalf("valid authored kit has diagnostics: %+v", diagnostics)
	}
}

func TestAuthoredKitRejectsInvalidBindings(t *testing.T) {
	source, err := os.ReadFile("../testdata/edition1/examples/authored-kit.cicada")
	if err != nil {
		t.Fatal(err)
	}
	kitStart := strings.Index(string(source), "kit steel {")
	if kitStart < 0 {
		t.Fatal("authored-kit fixture has no steel kit")
	}
	kitEnd := strings.IndexByte(string(source[kitStart:]), '}')
	if kitEnd < 0 {
		t.Fatal("authored-kit fixture has no kit close brace")
	}
	kitLine := strings.Count(string(source[:kitStart]), "\n") + 1
	for _, test := range []struct {
		name, bindings, code string
	}{
		{"duplicate lane", "bd=kick; bd=builtin.bd;", "CICADA-DUPLICATE"},
		{"unknown instrument", "bd=missing; ch=builtin.ch;", "CICADA-REFERENCE"},
		{"unknown built-in", "bd=kick; ch=builtin.zz;", "CICADA-REFERENCE"},
		{"unknown lane", "zz=kick; ch=builtin.ch;", "CICADA-REFERENCE"},
	} {
		t.Run(test.name, func(t *testing.T) {
			changed := string(source[:kitStart]) + "kit steel { " + test.bindings + " }" + string(source[kitStart+kitEnd+1:])
			_, diagnostics := Parse([]byte(changed))
			for _, diagnostic := range diagnostics {
				if diagnostic.Code == test.code && diagnostic.Position.Line == kitLine {
					return
				}
			}
			t.Fatalf("want %s at kit line, got %+v", test.code, diagnostics)
		})
	}
}

func TestPentatonicMissingDegreeDiagnostic(t *testing.T) {
	src := []byte("cicada 1\nkey a pent\ntrack bass acid {}\npattern a acid steps=1 { 2 }\nscene main { bass=a }\nsong { main }\n")
	_, ds := Parse(src)
	if len(ds) != 1 || ds[0].Code != "CICADA-SCALE-DEGREE" || ds[0].Position.Line != 4 {
		t.Fatalf("wrong pentatonic diagnostics: %+v", ds)
	}
}

func TestSongMustHaveAnEntryBeforeValidationSucceeds(t *testing.T) {
	for _, tc := range []struct {
		name, ending string
		line         int
	}{
		{"missing declaration", "", 1},
		{"empty declaration", "song {}\n", 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte("cicada 1\ntrack bass acid {}\npattern p acid steps=1 { 1 }\nscene main { bass=p }\n" + tc.ending)
			_, diagnostics := Parse(src)
			for _, d := range diagnostics {
				if d.Code == "CICADA-LIMIT" && d.Severity == "error" && d.Position.Line == tc.line {
					return
				}
			}
			t.Fatalf("empty song was accepted: %+v", diagnostics)
		})
	}
}

func TestDuplicateSingletonDeclarationsAreRejected(t *testing.T) {
	body := "track bass acid {}\npattern p acid steps=1 { 1 }\nscene main { bass=p }\n"
	for _, tc := range []struct {
		name, source string
		line         int
	}{
		{"title", "title \"first\"\ntitle \"second\"\n" + body + "song { main }\n", 3},
		{"tempo", "tempo 120\ntempo 130\n" + body + "song { main }\n", 3},
		{"key", "key a minor\nkey c major\n" + body + "song { main }\n", 3},
		{"seed", "seed 1\nseed 2\n" + body + "song { main }\n", 3},
		{"song", body + "song { main }\nsong { main }\n", 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, diagnostics := Parse([]byte("cicada 1\n" + tc.source))
			for _, d := range diagnostics {
				if d.Code == "CICADA-DUPLICATE" && d.Position.Line == tc.line {
					return
				}
			}
			t.Fatalf("duplicate %s accepted: %+v", tc.name, diagnostics)
		})
	}
}

func TestSourceRecordLimitsMatchProjectFormat(t *testing.T) {
	long := strings.Repeat("a", 65)
	for _, tc := range []struct {
		name, source string
		line         int
	}{
		{"title", "title \"" + strings.Repeat("🎵", 121) + "\"\ntrack bass acid {}\npattern p acid steps=1 { 1 }\nscene main { bass=p }\nsong { main }\n", 2},
		{"track ID", "track " + long + " acid {}\npattern p acid steps=1 { 1 }\nscene main { " + long + "=p }\nsong { main }\n", 2},
		{"pattern ID", "track bass acid {}\npattern " + long + " acid steps=1 { 1 }\nscene main { bass=" + long + " }\nsong { main }\n", 3},
		{"scene ID", "track bass acid {}\npattern p acid steps=1 { 1 }\nscene " + long + " { bass=p }\nsong { " + long + " }\n", 4},
		{"instrument ID", "instrument " + long + " { voice mono { out = saw(pitch); } }\ntrack bass " + long + " {}\npattern p notes steps=1 { 1 }\nscene main { bass=p }\nsong { main }\n", 2},
		{"phrase ID", "track bass acid {}\nphrase " + long + " acid { 1 }\npattern p acid steps=1 { use " + long + " }\nscene main { bass=p }\nsong { main }\n", 3},
		{"instrument parameter", "instrument tone { param " + long + ": hz = 200hz; voice mono { out = saw(pitch); } }\ntrack bass tone {}\npattern p notes steps=1 { 1 }\nscene main { bass=p }\nsong { main }\n", 2},
		{"instrument binding", "instrument tone { voice mono { let " + long + " = saw(pitch); out = " + long + "; } }\ntrack bass tone {}\npattern p notes steps=1 { 1 }\nscene main { bass=p }\nsong { main }\n", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, diagnostics := Parse([]byte("cicada 1\n" + tc.source))
			for _, d := range diagnostics {
				if d.Code == "CICADA-LIMIT" && d.Position.Line == tc.line {
					return
				}
			}
			t.Fatalf("source limit was accepted: %+v", diagnostics)
		})
	}
	valid := []byte("cicada 1\ntitle \"" + strings.Repeat("🎵", 120) + "\"\ntrack bass acid {}\npattern p acid steps=1 { 1 }\nscene main { bass=p }\nsong { main }\n")
	if _, diagnostics := Parse(valid); len(diagnostics) != 0 {
		t.Fatalf("120 Unicode-scalar title was rejected: %+v", diagnostics)
	}
	id := strings.Repeat("a", 64)
	validID := []byte("cicada 1\ntrack " + id + " acid {}\npattern p acid steps=1 { 1 }\nscene main { " + id + "=p }\nsong { main }\n")
	if _, diagnostics := Parse(validID); len(diagnostics) != 0 {
		t.Fatalf("64-byte identifier was rejected: %+v", diagnostics)
	}
	badEscape := []byte("cicada 1\ntitle \"\\q\"\ntrack bass acid {}\npattern p acid steps=1 { 1 }\nscene main { bass=p }\nsong { main }\n")
	_, diagnostics := Parse(badEscape)
	for _, d := range diagnostics {
		if d.Code == "CICADA-SYNTAX" && d.Position.Line == 2 {
			return
		}
	}
	t.Fatalf("invalid title escape was accepted: %+v", diagnostics)
}

// phraseUseScore puts one phrase use on line 4, starting at column 18, so the
// tests below can check the position of the diagnostic it should produce.
func phraseUseScore(use string) []byte {
	return []byte("cicada 1\ntrack bass acid {}\nphrase hook { 1^ . 1~ 5 }\npattern p acid { " + use + " }\nscene main { bass = p }\nsong { main*2 }\n")
}

// A transpose that is not a whole number must be reported. Before the fix the
// parser dropped the strconv error and silently transposed by zero.
func TestPhraseUseRejectsTransposeThatIsNotAWholeNumber(t *testing.T) {
	for _, tc := range []struct{ name, use, literal string }{
		{"fraction", "use hook +7.5", "7.5"},
		{"fraction spelled with transpose", "use hook transpose = 2.5", "2.5"},
		{"whole number with a decimal point", "use hook +7.0", "7.0"},
		{"frequency unit", "use hook transpose = 3Hz", "3Hz"},
		{"percent", "use hook +7%", "7%"},
		{"too large for an int", "use hook +99999999999999999999", "99999999999999999999"},
		{"after a repeat count", "use hook*2 +7.5", "7.5"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, diagnostics := Parse(phraseUseScore(tc.use))
			if len(diagnostics) != 1 {
				t.Fatalf("want exactly one diagnostic, got %+v", diagnostics)
			}
			d := diagnostics[0]
			if d.Code != "CICADA-USE" || d.Severity != "error" {
				t.Fatalf("want a CICADA-USE error, got %+v", d)
			}
			if d.Position != (Position{Line: 4, Column: 18}) {
				t.Fatalf("diagnostic is at %+v, want the use at 4:18", d.Position)
			}
			for _, want := range []string{"transpose", `"` + tc.literal + `"`, "whole number of semitones", "+7", "-12"} {
				if !strings.Contains(d.Message, want) {
					t.Fatalf("message %q does not mention %q", d.Message, want)
				}
			}
			if strings.Contains(d.Message, "strconv") || strings.Contains(d.Message, "invalid syntax") {
				t.Fatalf("message leaks the Go parse error: %q", d.Message)
			}
		})
	}
}

// A repeat count is a digit string, so only a value past the int range can fail.
// It must get its own message instead of relying on the clamped value that a
// failed Atoi returns.
func TestPhraseUseRejectsRepeatCountTooLargeForAnInt(t *testing.T) {
	_, diagnostics := Parse(phraseUseScore("use hook*99999999999999999999"))
	if len(diagnostics) != 1 {
		t.Fatalf("want exactly one diagnostic, got %+v", diagnostics)
	}
	d := diagnostics[0]
	if d.Code != "CICADA-USE" || d.Position != (Position{Line: 4, Column: 18}) {
		t.Fatalf("want CICADA-USE at 4:18, got %+v", d)
	}
	for _, want := range []string{"repeat", `"99999999999999999999"`, "whole number", "1 to 64"} {
		if !strings.Contains(d.Message, want) {
			t.Fatalf("message %q does not mention %q", d.Message, want)
		}
	}
}

// Whole-number transposes and repeat counts keep working, and the value reaches
// the expanded steps.
func TestPhraseUseKeepsWholeNumberTransposeAndRepeat(t *testing.T) {
	for _, tc := range []struct {
		name, use string
		steps     int
		transpose int
	}{
		{"plus form", "use hook +7", 4, 7},
		{"keyword form", "use hook transpose = 12", 4, 12},
		{"negative keyword form", "use hook transpose = -12", 4, -12},
		{"negative plus form", "use hook +-5", 4, -5},
		{"limits", "use hook +24", 4, 24},
		{"repeat and transpose", "use hook*2 +7", 8, 7},
		{"no transpose", "use hook*3", 12, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			score, diagnostics := Parse(phraseUseScore(tc.use))
			if len(diagnostics) != 0 {
				t.Fatalf("unexpected diagnostics: %+v", diagnostics)
			}
			steps := score.Patterns[0].Steps
			if len(steps) != tc.steps {
				t.Fatalf("expanded to %d steps, want %d", len(steps), tc.steps)
			}
			for i, step := range steps {
				if step.Transpose != tc.transpose {
					t.Fatalf("step %d transpose = %d, want %d", i, step.Transpose, tc.transpose)
				}
			}
		})
	}
}

// The edition header and a song entry's bar count are digit strings too. They
// can only fail by overflow, and the existing range checks must still report it.
func TestOverflowingHeaderAndBarCountAreStillReported(t *testing.T) {
	_, diagnostics := Parse([]byte("cicada 99999999999999999999\ntrack bass acid {}\npattern p acid steps=1 { 1 }\nscene main { bass = p }\nsong { main }\n"))
	found := false
	for _, d := range diagnostics {
		found = found || d.Code == "CICADA-VERSION" && d.Position.Line == 1
	}
	if !found {
		t.Fatalf("overflowing edition header was accepted: %+v", diagnostics)
	}
	_, diagnostics = Parse([]byte("cicada 1\ntrack bass acid {}\npattern p acid steps=1 { 1 }\nscene main { bass = p }\nsong { main*99999999999999999999 }\n"))
	found = false
	for _, d := range diagnostics {
		found = found || d.Code == "CICADA-LIMIT" && d.Position.Line == 5
	}
	if !found {
		t.Fatalf("overflowing song bar count was accepted: %+v", diagnostics)
	}
}

// The parser recovers from a syntax error by skipping tokens, and that leaves
// error nodes all the way to the end of the file. The first error node is the
// real spot; the last one used to be reported, so a stray bracket on line 4
// was blamed on the final brace of the file.
func TestSyntaxErrorPointsAtTheFirstErrorNode(t *testing.T) {
	const tail = "pattern p acid { use hook }\nscene main { bass = p }\nsong { main*2 }\n"
	for _, tc := range []struct {
		name, source string
		want         Position
		message      string
	}{
		{
			"stray bracket after a complete declaration",
			"cicada 1\ntrack bass acid {}\nphrase hook { 1^ . 1~ 5 }\nkey a minor ]\n" + tail,
			Position{Line: 4, Column: 13}, `syntax error near "]"`,
		},
		{
			"stray bracket on its own line",
			"cicada 1\ntrack bass acid {}\nphrase hook { 1^ . 1~ 5 }\n]\n" + tail,
			Position{Line: 4, Column: 1}, `syntax error near "]"`,
		},
		{
			"stray bracket after a multibyte character",
			"cicada 1\ntitle \"🎵\" ]\ntrack bass acid {}\nphrase hook { 1^ . 1~ 5 }\n" + tail,
			Position{Line: 2, Column: 11}, `syntax error near "]"`,
		},
		{
			"stray bracket in a scene",
			"cicada 1\ntrack bass acid {}\nphrase hook { 1^ . 1~ 5 }\npattern p acid { use hook }\nscene main { bass = ] p }\nsong { main*2 }\n",
			Position{Line: 5, Column: 21}, `syntax error near "]"`,
		},
		{
			"missing closing brace at the end of the file",
			"cicada 1\ntrack bass acid {}\nphrase hook { 1^ . 1~ 5 }\npattern p acid { use hook }\nscene main { bass = p }\nsong { main*2 \n",
			Position{Line: 6, Column: 14}, "syntax error: expected }",
		},
		{
			"first of two stray brackets",
			"cicada 1\ntrack bass acid {}\n]\nphrase hook { 1^ . 1~ 5 }\n" + tail + "]\n",
			Position{Line: 3, Column: 1}, `syntax error near "]"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, diagnostics := Parse([]byte(tc.source))
			if len(diagnostics) != 1 || diagnostics[0].Code != "CICADA-SYNTAX" || diagnostics[0].Severity != "error" {
				t.Fatalf("want one CICADA-SYNTAX error, got %+v", diagnostics)
			}
			d := diagnostics[0]
			if d.Position != tc.want {
				t.Fatalf("syntax error at %+v, want %+v (%s)", d.Position, tc.want, d.Message)
			}
			if d.Message != tc.message {
				t.Fatalf("message = %q, want %q", d.Message, tc.message)
			}
		})
	}
}

// When the first error node wraps a whole declaration, the report names that
// declaration's line, not the end of the file.
func TestSyntaxErrorInsideADeclarationNamesItsLine(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		line         int
	}{
		{"stray bracket in a pattern", "cicada 1\ntrack bass acid {}\nphrase hook { 1^ . 1~ 5 }\npattern p acid { 1 . 3 ] 5 }\nscene main { bass = p }\nsong { main*2 }\n", 4},
		{"stray bracket in a phrase", "cicada 1\ntrack bass acid {}\nphrase hook { 1^ . ] 1~ 5 }\npattern p acid { use hook }\nscene main { bass = p }\nsong { main*2 }\n", 3},
		{"stray bracket in a song", "cicada 1\ntrack bass acid {}\nphrase hook { 1^ . 1~ 5 }\npattern p acid { use hook }\nscene main { bass = p }\nsong { main*2 ] }\n", 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, diagnostics := Parse([]byte(tc.source))
			if len(diagnostics) != 1 || diagnostics[0].Code != "CICADA-SYNTAX" {
				t.Fatalf("want one CICADA-SYNTAX error, got %+v", diagnostics)
			}
			if diagnostics[0].Position.Line != tc.line {
				t.Fatalf("syntax error on line %d, want line %d: %+v", diagnostics[0].Position.Line, tc.line, diagnostics[0])
			}
		})
	}
}

// A scene that sets a later reverb's send is refused at its path, not sent to
// send.reverb (the first reverb's send).
func TestSceneSendToLaterReverbIsRefused(t *testing.T) {
	_, diagnostics := Parse([]byte("cicada 2\nfx hall reverb {}\nfx room reverb {}\ntrack bass acid { send room = 0.2 }\npattern p { c3 }\nscene main { bass = p bass.send.room = 0.4 }\nsong { main }\n"))
	for _, d := range diagnostics {
		if d.Code == "CICADA-UNSUPPORTED" && strings.Contains(d.Message, "send.reverb is the send to hall") {
			return
		}
	}
	t.Fatalf("want CICADA-UNSUPPORTED naming hall as send.reverb, got %+v", diagnostics)
}

// A return may not take a built-in send path's name unless it is the return
// that path addresses: keys.send.reverb is the send to the first reverb and
// keys.send.delay the send to the delay or tape return. Other names, such as
// echo, level or pan, are not send paths and stay free.
func TestReturnNamesThatCollideWithSendPathsAreRefused(t *testing.T) {
	tail := "track keys acid {}\npattern p { c3 }\nscene main { keys = p }\nsong { main }\n"
	for _, c := range []struct {
		name, effects string
		line          int // 0: accepted
	}{
		{"later reverb named reverb", "fx hall reverb {}\nfx reverb reverb {}\n", 3},
		{"later reverb named delay", "fx hall reverb {}\nfx delay reverb {}\n", 3},
		{"first reverb named delay", "fx delay reverb {}\n", 2},
		{"delay named reverb", "fx reverb delay {}\n", 2},
		{"tape named reverb", "fx reverb tape {}\n", 2},
		{"first reverb named reverb", "fx reverb reverb {}\nfx room reverb {}\n", 0},
		{"delay named delay", "fx delay delay {}\n", 0},
		{"later reverbs named echo, level and pan", "fx hall reverb {}\nfx echo reverb {}\nfx level reverb {}\nfx pan reverb {}\n", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, ds := Parse([]byte("cicada 2\n" + c.effects + tail))
			var found *Diagnostic
			for i := range ds {
				if ds[i].Code == "CICADA-DUPLICATE" && strings.Contains(ds[i].Message, "cannot be named") {
					found = &ds[i]
				}
			}
			switch {
			case c.line == 0 && found != nil:
				t.Fatalf("refused: %+v", *found)
			case c.line != 0 && (found == nil || found.Position.Line != c.line):
				t.Fatalf("want CICADA-DUPLICATE at line %d, got %+v", c.line, ds)
			}
		})
	}
}

func TestLibraryEffectsKeepBuiltinKindsUnqualified(t *testing.T) {
	libSource := `fx d drive {}
fx del delay {}
fx rev reverb {}
fx c comp {}
fx air eq { type = high_shelf frequency = 10kHz q = 0.7 gain = 1.5dB }
fx trans transient {}
fx wid width {}
fx lim limiter {}
fx conv convolution { asset = ir }
fx deess deesser {}
fx amp ampcab {}
fx cho chorus {}
fx echo tape {}
`
	scoreSource := `cicada 2
import "demo/fx"
asset ir "ir.wav" { sha256 = "0000000000000000000000000000000000000000000000000000000000000000" frames = 64 rate = 48000Hz channels = 1 format = wav }
track lead acid { insert = fx.d }
pattern p { c3 }
scene main { lead = p }
song { main }
`
	files := []SourceFile{
		{Path: "main.cicada", Source: []byte(scoreSource), Bindings: map[string]string{"fx": "demo.fx"}, Edition: 2},
		{Path: "lib/demo/fx/fx.cicada", Source: []byte(libSource), Library: "demo/fx", Edition: 2},
	}
	score, _ := ParseFiles(files, 2)
	if score == nil {
		t.Fatal("ParseFiles returned nil score")
	}
	want := map[string]string{
		"demo.fx.d":     "drive",
		"demo.fx.del":   "delay",
		"demo.fx.rev":   "reverb",
		"demo.fx.c":     "comp",
		"demo.fx.air":   "eq",
		"demo.fx.trans": "transient",
		"demo.fx.wid":   "width",
		"demo.fx.lim":   "limiter",
		"demo.fx.conv":  "convolution",
		"demo.fx.deess": "deesser",
		"demo.fx.amp":   "ampcab",
		"demo.fx.cho":   "chorus",
		"demo.fx.echo":  "tape",
	}
	got := map[string]string{}
	for _, effect := range score.Effects {
		got[effect.Name] = effect.Kind
	}
	for name, kind := range want {
		if got[name] != kind {
			t.Errorf("effect %s kind = %q, want %q", name, got[name], kind)
		}
	}
}

func TestDrumLanesWithBarlines(t *testing.T) {
	src := []byte("cicada 2\ntrack kit drums {}\npattern beat drums {\n  bd: X...x...x...x...|x...x...x...x...\n  sd: ....X.......X... | ....X.......X...\n  ch: x.x. x.x. x.x. x.x. | x.x. x.x. x.x. x.x.;\n}\nscene main { kit=beat }\nsong { main }\n")
	s, ds := Parse(src)
	if len(ds) != 0 {
		t.Fatalf("diagnostics: %+v", ds)
	}
	if len(s.Patterns) != 1 || len(s.Patterns[0].Lanes) != 3 {
		t.Fatalf("lanes = %+v", s.Patterns)
	}
	for _, lane := range s.Patterns[0].Lanes {
		if len(lane.Hits) != 32 {
			t.Fatalf("lane %s hits = %d, want 32", lane.Name, len(lane.Hits))
		}
	}
	if got := s.Patterns[0].Lanes[0].Hits[16].Text; got != "x" {
		t.Fatalf("bd hit 16 = %q, want x", got)
	}
	if got := s.Patterns[0].Lanes[0].Hits[16].Position.Column; got != 24 {
		t.Fatalf("bd hit 16 column = %d, want 24", got)
	}
}

func TestInlineTimeFXEditionAndSendRules(t *testing.T) {
	// Edition 2 allows multiple inline delay/tape/reverb inserts on tracks and
	// user group buses without occupying return slots.
	good := "cicada 2\nfx d1 delay {}\nfx d2 delay {}\nfx t1 tape {}\nfx r1 reverb {}\nfx r2 reverb {}\nbus drums { insert = t1 -> r1 }\ntrack bass acid { insert = d1 -> d2 out = drums }\ntrack keys acid { insert = r2 }\npattern p acid steps=1 { c3 }\nscene main { bass=p keys=p }\nsong { main }\n"
	if _, ds := Parse([]byte(good)); len(ds) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", ds)
	}
	// Edition 1 requires CICADA-VERSION for inline delay/tape/reverb.
	ed1 := "cicada 1\nfx d1 delay {}\ntrack bass acid { insert = d1 }\npattern p acid steps=1 { 1 }\nscene main { bass=p }\nsong { main }\n"
	_, ds := Parse([]byte(ed1))
	foundVer := false
	for _, d := range ds {
		foundVer = foundVer || d.Code == "CICADA-VERSION"
	}
	if !foundVer {
		t.Fatalf("expected CICADA-VERSION for ed1 inline delay, got %+v", ds)
	}
	// Sending to an inserted delay/tape/reverb is refused.
	sendInserted := "cicada 2\nfx d1 delay {}\ntrack bass acid { insert = d1 }\ntrack keys acid { send d1 = 0.2 }\npattern p acid steps=1 { c3 }\nscene main { bass=p keys=p }\nsong { main }\n"
	_, ds = Parse([]byte(sendInserted))
	foundSendRefusal := false
	for _, d := range ds {
		foundSendRefusal = foundSendRefusal || d.Code == "CICADA-UNSUPPORTED" && strings.Contains(d.Message, "inserted")
	}
	if !foundSendRefusal {
		t.Fatalf("expected send-to-inserted refusal, got %+v", ds)
	}
}

func TestParseMultilineInstrumentCallsWithTrailingCommas(t *testing.T) {
	src := []byte(`cicada 2
instrument echo {
  voice mono {
    out = delay(
      sine(pitch,),
      20ms,
    );
  }
}
track lead echo {}
pattern pulse notes steps=1 { a3 }
scene main { lead=pulse }
song { main }
`)
	score, diags := Parse(src)
	if len(diags) != 0 || score == nil || len(score.Instruments) != 1 || score.Instruments[0].Output == nil {
		t.Fatalf("multiline instrument call: score=%+v diagnostics=%+v", score, diags)
	}
	output := score.Instruments[0].Output
	if output.Text != "delay" || len(output.Args) != 2 ||
		output.Args[0].Text != "sine" || len(output.Args[0].Args) != 1 {
		t.Fatalf("instrument output = %+v", output)
	}
}
