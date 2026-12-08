package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/scoreaudition"
	"m31labs.dev/cicada/internal/styles"
)

func runStyles(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = stylesCommand(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestStylesCommand(t *testing.T) {
	// The list names both seed cards, in text and in JSON.
	code, out, _ := runStyles(t)
	if code != 0 || !strings.Contains(out, "deep-house") || !strings.Contains(out, "kick-bass-duck") {
		t.Fatalf("list: %d\n%s", code, out)
	}
	code, out, _ = runStyles(t, "--json")
	var list stylesListDocument
	if err := json.Unmarshal([]byte(out), &list); err != nil || code != 0 || list.Schema != stylesSchema || !list.OK {
		t.Fatalf("list --json: %d %v\n%s", code, err, out)
	}
	if len(list.Styles) != len(styles.Styles()) || len(list.Techniques) != len(styles.Techniques()) {
		t.Fatalf("list --json has %d styles and %d techniques", len(list.Styles), len(list.Techniques))
	}
	for i := 1; i < len(list.Styles); i++ {
		if list.Styles[i-1].ID >= list.Styles[i].ID {
			t.Fatalf("styles are not sorted by id: %s before %s", list.Styles[i-1].ID, list.Styles[i].ID)
		}
	}
	found := false
	for _, entry := range list.Styles {
		if entry.ID == "deep-house" {
			found = true
			if entry.TempoBPM != [2]int{110, 125} || entry.MixTarget != "house" || entry.TempoBasis != "sourced" {
				t.Fatalf("deep-house entry: %+v", entry)
			}
		}
	}
	if !found {
		t.Fatal("the list has no deep-house")
	}

	// A style card marks every fact.
	code, out, _ = runStyles(t, "deep-house")
	if code != 0 {
		t.Fatalf("deep-house: %d", code)
	}
	for _, want := range []string{
		"[sourced: A:deep-house https://www.attackmagazine.com/",
		"[unsourced]",
		"110 to 125 BPM [sourced: W:Deep house https://en.wikipedia.org/wiki/Deep_house]; typical 120 [unsourced]",
		"Mix target: house (close fit)",
		"Techniques: kick-bass-duck",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("deep-house text lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "native render only") {
		t.Errorf("a portable starter must not print the native-only line:\n%s", out)
	}

	// A technique card prints its settings with their basis and its snippet.
	code, out, _ = runStyles(t, "kick-bass-duck")
	if code != 0 || !strings.Contains(out, "ratio = 5 [sourced: EDM-sc https://www.edmprod.com/") ||
		!strings.Contains(out, "threshold = -24dB [unsourced]") || !strings.Contains(out, "fx duck comp") {
		t.Fatalf("kick-bass-duck: %d\n%s", code, out)
	}

	// --json of one card carries the card and the sources it names.
	code, out, _ = runStyles(t, "deep-house", "--json")
	var card struct {
		Schema  string           `json:"schema"`
		OK      bool             `json:"ok"`
		Kind    string           `json:"kind"`
		Card    styles.StyleCard `json:"card"`
		Sources []stylesSource   `json:"sources"`
	}
	if err := json.Unmarshal([]byte(out), &card); err != nil || code != 0 || card.Kind != "style" || card.Card.ID != "deep-house" {
		t.Fatalf("card --json: %v\n%s", err, out)
	}
	var keys []string
	for _, source := range card.Sources {
		keys = append(keys, source.Key)
		if source.Key == "W:Deep house" && source.URL != "https://en.wikipedia.org/wiki/Deep_house" {
			t.Errorf("source URL = %q", source.URL)
		}
		if source.Title == "" || !strings.HasPrefix(source.URL, "https://") {
			t.Errorf("source %+v", source)
		}
	}
	if !reflect.DeepEqual(keys, card.Card.CardSources()) || card.Card.Tempo.TypicalBasis != "unsourced" {
		t.Errorf("sources %v, card names %v", keys, card.Card.CardSources())
	}

	// A technique's JSON carries the snippet text.
	_, out, _ = runStyles(t, "kick-bass-duck", "--json")
	var technique struct {
		Card struct {
			Snippets []stylesSnippet `json:"snippets"`
		} `json:"card"`
	}
	duck, _ := styles.Technique("kick-bass-duck")
	if err := json.Unmarshal([]byte(out), &technique); err != nil || len(technique.Card.Snippets) != len(duck.Snippets) || len(duck.Snippets) == 0 {
		t.Fatalf("technique snippets: %v\n%s", err, out)
	}
	for i, snippet := range technique.Card.Snippets {
		text, _ := styles.SnippetSource("kick-bass-duck", duck.Snippets[i].File)
		if snippet.File != duck.Snippets[i].File || snippet.Source != string(text) || snippet.Source == "" {
			t.Errorf("snippet %d: %+v", i, snippet.File)
		}
	}

	// --starter prints the starter score and nothing else.
	code, out, _ = runStyles(t, "deep-house", "--starter")
	want, _ := styles.StarterSource("deep-house")
	if code != 0 || out != string(want) {
		t.Fatalf("--starter: %d\n%s", code, out)
	}
	if code, _, errOut := runStyles(t, "kick-bass-duck", "--starter"); code != 2 || !strings.Contains(errOut, "technique") {
		t.Errorf("--starter on a technique: %d %q", code, errOut)
	}

	// An unknown card is refused, in text and in JSON, with the closest cards.
	code, out, errOut := runStyles(t, "deep-hous", "--json")
	var failure struct {
		OK    bool       `json:"ok"`
		Error *jsonError `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &failure); err != nil || code != 2 || failure.OK || failure.Error == nil || failure.Error.Code != "unknown_card" {
		t.Fatalf("unknown card: %d %v\n%s", code, err, out)
	}
	if !strings.Contains(failure.Error.Message, "no style or technique card is named deep-hous; closest: deep-house") || !strings.Contains(errOut, failure.Error.Message) {
		t.Errorf("message: %q, stderr %q", failure.Error.Message, errOut)
	}

	// A typo near one id names it; a string near none and sharing no word with
	// any card gets the list hint.
	if code, _, errOut := runStyles(t, "drum-and-bas"); code != 2 || !strings.Contains(errOut, "no style or technique card is named drum-and-bas; closest: drum-and-bass\n") {
		t.Errorf("drum-and-bas: %d %q", code, errOut)
	}
	if code, _, errOut := runStyles(t, "qqqqqqqqqqqq"); code != 2 || !strings.Contains(errOut, "named qqqqqqqqqqqq; run cicada styles to list them") {
		t.Errorf("qqqqqqqqqqqq: %d %q", code, errOut)
	}

	// Every usage error, run with --json, prints exactly one document of the
	// schema of its command form and exits 2.
	for _, tc := range []struct {
		args   []string
		schema string
		code   string
	}{
		{[]string{"--bogus"}, stylesSchema, "usage"},
		{[]string{"-x"}, stylesSchema, "usage"},
		{[]string{"a", "b"}, stylesSchema, "usage"},
		{[]string{"--kind", "style"}, stylesSchema, "usage"},
		{[]string{"--starter"}, stylesSchema, "usage"},
		{[]string{"deep-house", "--starter=false"}, stylesSchema, "usage"},
		{[]string{"zzzzzzzzzz"}, stylesSchema, "unknown_card"},
		{[]string{"--recall"}, stylesRecallSchema, "usage"},
		{[]string{"--recall", "--json"}, stylesRecallSchema, "usage"},
		{[]string{"--recall", "house", "--kind", "mood"}, stylesRecallSchema, "usage"},
		{[]string{"--recall", "house", "--kind"}, stylesRecallSchema, "usage"},
		{[]string{"--recall", "house", "--limit", "21"}, stylesRecallSchema, "usage"},
		{[]string{"--recall", "house", "--limit", "x"}, stylesRecallSchema, "usage"},
		{[]string{"--recall", "house", "--semantic"}, stylesRecallSchema, "usage"},
		{[]string{"--recall", "house", "--recall", "bass"}, stylesRecallSchema, "usage"},
		{[]string{"deep-house", "--recall", "house"}, stylesRecallSchema, "usage"},
		{[]string{"--recall", "the of a"}, stylesRecallSchema, "empty_query"},
	} {
		args := append(append([]string(nil), tc.args...), "--json")
		code, out, errOut := runStyles(t, args...)
		decoder := json.NewDecoder(strings.NewReader(out))
		var doc struct {
			Schema string     `json:"schema"`
			OK     bool       `json:"ok"`
			Error  *jsonError `json:"error"`
		}
		if err := decoder.Decode(&doc); err != nil || decoder.More() {
			t.Errorf("styles %v: want one JSON document: %v\n%s", args, err, out)
			continue
		}
		if code != 2 || doc.OK || doc.Schema != tc.schema || doc.Error == nil || doc.Error.Code != tc.code || errOut == "" {
			t.Errorf("styles %v: exit %d, %+v, stderr %q; want schema %s code %s", args, code, doc, errOut, tc.schema, tc.code)
		}
	}
}

func TestStylesRecallJSON(t *testing.T) {
	code, out, errOut := runStyles(t, "--recall", "lush chords for a house track", "--json")
	var doc stylesRecallDocument
	if err := json.Unmarshal([]byte(out), &doc); err != nil || code != 0 || errOut != "" {
		t.Fatalf("recall: %d %v %q\n%s", code, err, errOut, out)
	}
	if doc.Schema != stylesRecallSchema || !doc.OK || doc.Ranker != "lexical" {
		t.Fatalf("header: %+v", doc)
	}
	if len(doc.Results) == 0 || doc.Results[0].ID != "deep-house" || doc.Results[0].Rank != 1 || doc.Results[0].Kind != "style" || len(doc.Results[0].Matched) == 0 {
		t.Fatalf("results: %+v", doc.Results)
	}
	// The raw document keeps every field the contract names.
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"schema", "ok", "query", "ranker", "results"} {
		if _, ok := raw[key]; !ok {
			t.Errorf("document lacks %q", key)
		}
	}
	if _, ok := raw["semantic"]; ok {
		t.Errorf("the document must not carry a semantic object:\n%s", out)
	}

	// --kind narrows, --limit caps, and a query with no match gives an empty list.
	_, out, _ = runStyles(t, "--recall", "bass", "--kind", "technique", "--limit", "1", "--json")
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Results) != 1 || doc.Results[0].Kind != "technique" {
		t.Fatalf("--kind technique --limit 1: %+v", doc.Results)
	}
	code, out, _ = runStyles(t, "--recall", "qqqqqq", "--json")
	if code != 0 || !strings.Contains(out, `"results": []`) {
		t.Fatalf("no match: %d\n%s", code, out)
	}

	// Only stop words give empty_query.
	code, out, _ = runStyles(t, "--recall", "the of a", "--json")
	var failure struct {
		Schema string     `json:"schema"`
		OK     bool       `json:"ok"`
		Error  *jsonError `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &failure); err != nil || code != 2 || failure.Error == nil || failure.Error.Code != "empty_query" || failure.Schema != stylesRecallSchema {
		t.Fatalf("empty query: %d %v\n%s", code, err, out)
	}
	if !strings.Contains(failure.Error.Message, "at least one usable word") {
		t.Errorf("message: %q", failure.Error.Message)
	}

	// The text form lists rank, kind, id and the matched words.
	code, out, _ = runStyles(t, "--recall", "deep house")
	if code != 0 || !strings.HasPrefix(out, "1. style deep-house (Deep house)  score ") || !strings.Contains(out, "matched: deep, house") {
		t.Fatalf("text recall: %d\n%s", code, out)
	}
}

// The mix targets a card may name are the ones audition knows.
func TestStyleMixTargetsMatchAudition(t *testing.T) {
	valid := scoreaudition.ValidTargetGenres()
	if strings.Join(valid, " ") != strings.Join(styles.MixTargets, " ") {
		t.Fatalf("audition has %v, internal/styles has %v", valid, styles.MixTargets)
	}
}

// The shipped set is the 14 styles and 14 techniques of the card rules, no more.
func TestShippedCardSet(t *testing.T) {
	ids := func(list []string) string { sort.Strings(list); return strings.Join(list, " ") }
	var got []string
	for _, card := range styles.Styles() {
		got = append(got, card.ID)
	}
	want := strings.Fields("trap drill boom-bap lofi-hiphop neo-soul pop reggaeton synthwave deep-house tech-house techno drum-and-bass uk-garage dubstep amapiano afro-house afrobeats jersey-club phonk brazilian-funk pluggnb hyperpop hard-techno melodic-house trance")
	if ids(got) != ids(want) {
		t.Errorf("style cards %s, want %s", ids(got), ids(want))
	}
	got = nil
	for _, card := range styles.Techniques() {
		got = append(got, card.ID)
	}
	want = strings.Fields("kick-bass-duck sidechain-pump parallel-compression bus-glue ott-multiband soft-clip-before-limiter mastering-chain mono-low-end sampler-crunch lane-swing nudge-layers riser-and-impact axis-loop tresillo-and-dembow low-band-duck volume-shaper-pump section-cue loudness-lane sub-in-range supersaw-stack gated-reverb top-down-mix reese-bass clipper-on-drums filter-sweep-lane")
	if ids(got) != ids(want) {
		t.Errorf("technique cards %s, want %s", ids(got), ids(want))
	}
	if err := styles.Validate(); err != nil {
		t.Error(err)
	}
	if err := styles.CheckLinks(); err != nil {
		t.Error(err)
	}
}

// Every technique card that the audition's advice names exists, and every
// advice code a card lists is one the audition emits. The audition keeps both
// lists unexported, so the test reads its source file.
func TestAdviceTechniquesExist(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repositoryRoot(), "host", "scoreaudition", "advice.go"))
	if err != nil {
		t.Fatal(err)
	}
	source := string(data)
	named := regexp.MustCompile(`tech\w+\s*=\s*"([a-z-]+)"`).FindAllStringSubmatch(source, -1)
	if len(named) == 0 {
		t.Fatal("advice.go names no technique; the test's pattern is stale")
	}
	for _, match := range named {
		if _, ok := styles.Technique(match[1]); !ok {
			t.Errorf("advice.go names technique %q, which has no card", match[1])
		}
	}
	block := regexp.MustCompile(`(?s)var adviceCodes = \[\]string\{(.*?)\}`).FindStringSubmatch(source)
	if block == nil {
		t.Fatal("advice.go has no adviceCodes list; the test's pattern is stale")
	}
	codes := map[string]bool{}
	for _, match := range regexp.MustCompile(`"([a-z_]+)"`).FindAllStringSubmatch(block[1], -1) {
		codes[match[1]] = true
	}
	for _, card := range styles.Techniques() {
		for _, code := range card.Advice {
			if !codes[code] {
				t.Errorf("technique %s lists advice code %q, which advice.go does not emit", card.ID, code)
			}
		}
	}
}
