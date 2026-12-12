package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/scoreaudition"
	"m31labs.dev/cicada/internal/styles"
)

// runNew runs `cicada new` with its standard output and error captured.
func runNew(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	outR, outW, e := os.Pipe()
	if e != nil {
		t.Fatal(e)
	}
	errR, errW, e := os.Pipe()
	if e != nil {
		t.Fatal(e)
	}
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outW, errW
	outDone, errDone := make(chan string), make(chan string)
	read := func(r *os.File, done chan string) {
		data, _ := io.ReadAll(r)
		done <- string(data)
	}
	go read(outR, outDone)
	go read(errR, errDone)
	err = newCommand(args)
	_ = outW.Close()
	_ = errW.Close()
	os.Stdout, os.Stderr = oldOut, oldErr
	return <-outDone, <-errDone, err
}

func decodeNew(t *testing.T, out string) newDocument {
	t.Helper()
	var doc newDocument
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("decode cicada.new.v1: %v\n%s", err, out)
	}
	return doc
}

// standInStyles replaces the style catalog for one test.
func standInStyles(t *testing.T, cards ...styles.StyleCard) {
	t.Helper()
	oldLookup, oldList, oldStarter, oldClosest := lookupStyle, listStyles, lookupStyleStarter, closestCardIDs
	t.Cleanup(func() {
		lookupStyle, listStyles, lookupStyleStarter, closestCardIDs = oldLookup, oldList, oldStarter, oldClosest
	})
	lookupStyle = func(id string) (styles.StyleCard, bool) {
		for _, c := range cards {
			if c.ID == id {
				return c, true
			}
		}
		return styles.StyleCard{}, false
	}
	listStyles = func() []styles.StyleCard { return cards }
	lookupStyleStarter = func(id string) ([]byte, bool) {
		if _, ok := lookupStyle(id); !ok {
			return nil, false
		}
		return []byte("title \"Stand-in\"\n\ntempo 100\n\nkey c major\n\ntrack drums drums {}\n\npattern beat drums {\n  bd: X... X... X... X...\n}\n\nscene main {\n  drums = beat\n}\n\nsong {\n  main*2\n}\n"), true
	}
	closestCardIDs = func(string) []string { return nil }
}

func TestNewTemplateAcceptsEveryStyle(t *testing.T) {
	root := inTempWorkingDirectory(t)
	cards := styles.Styles()
	if len(cards) == 0 {
		t.Fatal("no style cards are embedded")
	}
	for _, card := range cards {
		name := "p-" + card.ID
		out, errOut, err := runNew(t, "--template", card.ID, "--json", name)
		if err != nil {
			t.Fatalf("new --template %s: %v\n%s", card.ID, err, errOut)
		}
		doc := decodeNew(t, out)
		if doc.Style != card.ID || doc.Template != card.ID || doc.NativeOnly != card.Starter.NativeOnly || doc.Error != nil {
			t.Errorf("%s: document %+v (native_only want %v)", card.ID, doc, card.Starter.NativeOnly)
		}
		if has := strings.Contains(errOut, nativeOnlyNewNote); has != card.Starter.NativeOnly {
			t.Errorf("%s: native-only note on stderr = %v, want %v\n%s", card.ID, has, card.Starter.NativeOnly, errOut)
		}
		if !doc.AgentsMDWritten || len(doc.Files) != 4 {
			t.Errorf("%s: files %v", card.ID, doc.Files)
		}
		score := filepath.Join(root, name, "main.cicada")
		data, err := os.ReadFile(score)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "title \""+name+"\"") {
			t.Errorf("%s: the score does not carry the project name as its title:\n%s", card.ID, data)
		}
		var checkOut, checkErr bytes.Buffer
		if err := checkPathsProfile([]string{score}, profileDesktop, &checkOut, &checkErr); err != nil {
			t.Errorf("%s: starter fails cicada check: %v\n%s%s", card.ID, err, checkOut.String(), checkErr.String())
		}
	}
}

func TestNewTemplatePrecedence(t *testing.T) {
	// Exact starter id, then exact style id, then keyword aliases.
	standInStyles(t,
		styles.StyleCard{ID: "ukg", Name: "Stand-in ukg", Starter: styles.Starter{TempoBPM: 100, Key: "c major"}},
		styles.StyleCard{ID: "trap", Name: "Stand-in trap", Starter: styles.Starter{TempoBPM: 100, Key: "c major", NativeOnly: true}},
		styles.StyleCard{ID: "drill", Name: "Stand-in drill", Starter: styles.Starter{TempoBPM: 100, Key: "c major"}},
	)
	for _, tc := range []struct{ query, template, style string }{
		{"ukg", "ukg", ""},                               // a starter id beats a style id
		{"trap", "trap", "trap"},                         // a style id beats the alias for midnight-trap
		{"TRAP", "trap", "trap"},                         // case does not matter
		{"drill", "drill", "drill"},                      // as above
		{"808", "midnight-trap", ""},                     // an alias that is no style id still resolves
		{"midnight-trap", "midnight-trap", ""},           // a starter id
		{"jungle", "liquid-jungle", ""},                  // an alias with no style of that id
		{"liquid-jungle", "liquid-jungle", ""},           // a starter id
		{"i want some drill music", "midnight-trap", ""}, // free words still use the aliases
	} {
		starter, card, ok := resolveTemplate(tc.query)
		if !ok || starter.ID != tc.template || (card == nil) != (tc.style == "") || (card != nil && card.ID != tc.style) {
			t.Errorf("resolveTemplate(%q) = %q, style %v, %v; want %q, style %q", tc.query, starter.ID, card, ok, tc.template, tc.style)
		}
	}
	inTempWorkingDirectory(t)
	out, errOut, err := runNew(t, "--template", "trap", "--json", "stand")
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	doc := decodeNew(t, out)
	if doc.Style != "trap" || !doc.NativeOnly || !strings.Contains(errOut, nativeOnlyNewNote) {
		t.Fatalf("stand-in trap: %+v\n%s", doc, errOut)
	}
}

func TestNewTemplateUnknownNamesTheClosestStyle(t *testing.T) {
	inTempWorkingDirectory(t)
	_, _, err := runNew(t, "--template", "polka-core", "bad-proj")
	if err == nil || !strings.HasSuffix(err.Error(), "or a style id from `cicada styles`") || !strings.Contains(err.Error(), `unknown template "polka-core"`) {
		t.Fatalf("unknown template message: %v", err)
	}
	// A near miss of a real style id names it.
	cards := styles.Styles()
	if len(cards) == 0 {
		t.Fatal("no style cards")
	}
	near := cards[0].ID + "x"
	_, _, err = runNew(t, "--template", near, "--json", "bad-proj")
	if err == nil || !strings.Contains(err.Error(), "closest style id: ") || !strings.HasSuffix(err.Error(), "or a style id from `cicada styles`") {
		t.Fatalf("near miss %q: %v", near, err)
	}
	// With the catalog replaced, a name with no near style gets the plain message.
	standInStyles(t)
	err = unknownTemplateError("polka-core")
	if strings.Contains(err.Error(), "closest") {
		t.Fatalf("no styles, yet the message names one: %v", err)
	}
}

func TestNewTemplateJungleStillLiquidJungle(t *testing.T) {
	inTempWorkingDirectory(t)
	out, errOut, err := runNew(t, "--template", "jungle", "--json", "my-dnb")
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	doc := decodeNew(t, out)
	if doc.Template != "liquid-jungle" || doc.Style != "" || doc.NativeOnly {
		t.Fatalf("--template jungle: %+v", doc)
	}
	if _, ok := styles.Style("jungle"); ok {
		t.Fatal("a style card has the id jungle, which would shadow the alias for liquid-jungle")
	}
}

func TestListTemplatesStillTen(t *testing.T) {
	out, _, err := runNew(t, "--list-templates", "--json")
	if err != nil {
		t.Fatal(err)
	}
	doc := decodeNew(t, out)
	if len(doc.Templates) != 10 || len(doc.Templates) != len(createStarters) {
		t.Fatalf("templates: %d", len(doc.Templates))
	}
	for i, s := range createStarters {
		if !reflect.DeepEqual(doc.Templates[i], s.createStarterMeta) {
			t.Errorf("template %d changed: %+v", i, doc.Templates[i])
		}
	}
	cards := styles.Styles()
	if len(doc.Styles) != len(cards) {
		t.Fatalf("styles: %d entries, want %d", len(doc.Styles), len(cards))
	}
	for i, card := range cards {
		want := styleListEntry{ID: card.ID, Name: card.Name, TempoBPM: card.Starter.TempoBPM, Key: card.Starter.Key, NativeOnly: card.Starter.NativeOnly}
		if doc.Styles[i] != want {
			t.Errorf("styles[%d] = %+v, want %+v", i, doc.Styles[i], want)
		}
	}
	// The text list still prints one line per template.
	text, _, err := runNew(t, "--list-templates")
	if err != nil || !strings.Contains(text, "midnight-lofi") || (len(cards) > 0 && !strings.Contains(text, cards[0].ID)) {
		t.Fatalf("text list: %v\n%s", err, text)
	}
}

const styleWiringScore = `cicada 2
title "Style target"
tempo 124
key a dorian
track drums drums {}
track bass fm_bass {}
pattern beat drums {
  bd: X... X... X... X...
  sd: .... X... .... X...
}
pattern riff { 1 . . 1 5, . 1 . }
scene main { drums = beat bass = riff }
song { main*2 }
`

func writeStyleWiringScore(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "main.cicada")
	if err := os.WriteFile(path, []byte(styleWiringScore), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAuditionTargetAcceptsStyle(t *testing.T) {
	path := writeStyleWiringScore(t)
	var card styles.StyleCard
	for _, c := range styles.Styles() {
		if c.MixTarget != "" {
			card = c
			break
		}
	}
	if card.ID == "" {
		t.Fatal("no style card has a mix target")
	}
	var stdout, stderr bytes.Buffer
	if err := auditionCommand([]string{path, "--target", card.ID, "--no-bands", "--json"}, &stdout, &stderr); err != nil {
		t.Fatalf("audition --target %s: %v\n%s", card.ID, err, stderr.String())
	}
	var report scoreaudition.Report
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	want := scoreaudition.TargetStyle{Style: card.ID, MixTarget: card.MixTarget, Fit: card.MixTargetFit}
	if report.TargetStyle == nil || *report.TargetStyle != want || report.Reference == nil || report.Reference.Path != "builtin:"+card.MixTarget {
		t.Fatalf("report: target_style %+v, reference %+v; want %+v and builtin:%s", report.TargetStyle, report.Reference, want, card.MixTarget)
	}
	if !strings.Contains(stdout.String(), `"target_style"`) || !strings.Contains(stdout.String(), `"fit": "`+card.MixTargetFit+`"`) {
		t.Errorf("the JSON lacks target_style:\n%s", stdout.String())
	}

	stdout.Reset()
	if err := auditionCommand([]string{path, "--target", card.ID, "--no-bands"}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	line := "target " + card.MixTarget + " (" + card.MixTargetFit + " fit for style " + card.ID + ")"
	if !strings.Contains(stdout.String(), line) {
		t.Errorf("text report lacks %q:\n%s", line, stdout.String())
	}

	// A genre name wins over a style id of the same name, and sets no target_style.
	standInStyles(t, styles.StyleCard{ID: "house", Name: "Stand-in", MixTarget: "techno", MixTargetFit: "loose"})
	stdout.Reset()
	if err := auditionCommand([]string{path, "--target", "house", "--no-bands", "--json"}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	report = scoreaudition.Report{}
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.TargetStyle != nil || report.Reference == nil || report.Reference.Path != "builtin:house" {
		t.Fatalf("a genre target must win: %+v %+v", report.TargetStyle, report.Reference)
	}
	if strings.Contains(stdout.String(), "target_style") {
		t.Errorf("a genre target must not print target_style:\n%s", stdout.String())
	}
}

func TestAuditionTargetStyleWithoutTarget(t *testing.T) {
	path := writeStyleWiringScore(t)
	standInStyles(t, styles.StyleCard{ID: "reggaeton", Name: "Stand-in"})
	var stdout, stderr bytes.Buffer
	err := auditionCommand([]string{path, "--target", "reggaeton", "--json"}, &stdout, &stderr)
	if err == nil {
		t.Fatal("a style with no mix target must fail")
	}
	var doc auditionErrorDocument
	if e := json.Unmarshal(stdout.Bytes(), &doc); e != nil {
		t.Fatalf("decode: %v\n%s", e, stdout.String())
	}
	want := "style reggaeton has no mix target; pass a genre target (" + strings.Join(scoreaudition.ValidTargetGenres(), ", ") + ")"
	if doc.Error.Code != "style_without_target" || doc.Error.Message != want {
		t.Fatalf("error %+v, want code style_without_target and message %q", doc.Error, want)
	}
	// The pinned unknown-target message is unchanged for a name that is no style.
	stdout.Reset()
	if err := auditionCommand([]string{path, "--target", "dubstep-x", "--json"}, &stdout, &stderr); err == nil {
		t.Fatal("expected unknown_target")
	}
	doc = auditionErrorDocument{}
	if e := json.Unmarshal(stdout.Bytes(), &doc); e != nil || doc.Error.Code != "unknown_target" || !strings.Contains(doc.Error.Message, "acoustic, ambient, house, jungle, lofi, neosoul, synthpop, techno, trap, ukg") {
		t.Fatalf("unknown target: %v %+v", e, doc.Error)
	}
}
