package styles

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
)

func TestCardsLoad(t *testing.T) {
	if err := Validate(); err != nil {
		t.Fatal(err)
	}
	if len(Styles()) == 0 || len(Techniques()) == 0 {
		t.Fatalf("want styles and techniques, got %d and %d", len(Styles()), len(Techniques()))
	}
	for _, card := range Styles() {
		if got, ok := Style(card.ID); !ok || got.ID != card.ID {
			t.Errorf("Style(%q) = %v, %v", card.ID, got.ID, ok)
		}
		if data, ok := StarterSource(card.ID); !ok || len(data) == 0 {
			t.Errorf("StarterSource(%q) is empty", card.ID)
		}
	}
	for _, card := range Techniques() {
		for _, snippet := range card.Snippets {
			if data, ok := SnippetSource(card.ID, snippet.File); !ok || len(data) == 0 {
				t.Errorf("SnippetSource(%q, %q) is empty", card.ID, snippet.File)
			}
		}
	}
	if _, ok := SnippetSource("kick-bass-duck", "../card.json"); ok {
		t.Error("SnippetSource read a file the card does not list")
	}
	for i := 1; i < len(Styles()); i++ {
		if Styles()[i-1].ID >= Styles()[i].ID {
			t.Error("styles are not sorted by id")
		}
	}
}

func TestCardFactsAreMarked(t *testing.T) {
	check := func(where, basis string, sources []string) {
		t.Helper()
		switch basis {
		case BasisSourced, BasisDerived:
			if len(sources) == 0 {
				t.Errorf("%s: basis %s with no source", where, basis)
			}
		case BasisUnsourced:
			if len(sources) != 0 {
				t.Errorf("%s: unsourced with sources %v", where, sources)
			}
		default:
			t.Errorf("%s: basis %q", where, basis)
		}
	}
	for _, card := range Styles() {
		check(card.ID+" tempo", card.Tempo.Basis, card.Tempo.Sources)
		check(card.ID+" typical tempo", card.Tempo.TypicalBasis, card.Tempo.TypicalSources)
		for _, list := range card.StyleFacts() {
			for _, fact := range list.Facts {
				check(card.ID+" "+list.Name+" "+fact.Text, fact.Basis, fact.Sources)
			}
		}
	}
	for _, card := range Techniques() {
		for _, fact := range card.When {
			check(card.ID+" when "+fact.Text, fact.Basis, fact.Sources)
		}
		for _, setting := range card.Settings {
			check(card.ID+" setting "+setting.Name, setting.Basis, setting.Sources)
		}
	}
}

func TestSourcesResolve(t *testing.T) {
	sources := Sources()
	if len(sources) == 0 {
		t.Fatal("no sources")
	}
	for key, source := range sources {
		if !strings.HasPrefix(source.URL, "https://") || source.Title == "" {
			t.Errorf("source %q: %+v", key, source)
		}
	}
	used := map[string]bool{}
	for _, card := range Styles() {
		for _, key := range card.CardSources() {
			used[key] = true
			if _, ok := sources[key]; !ok {
				t.Errorf("style %s names %q, which sources.json lacks", card.ID, key)
			}
		}
	}
	for _, card := range Techniques() {
		for _, key := range card.CardSources() {
			used[key] = true
			if _, ok := sources[key]; !ok {
				t.Errorf("technique %s names %q, which sources.json lacks", card.ID, key)
			}
		}
	}
	for key := range sources {
		if !used[key] {
			t.Errorf("sources.json holds %q, which no card names", key)
		}
	}
}

func TestTokens(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []string
	}{
		{"boom-bap", []string{"boom", "bap", "boombap"}},
		{"Dusty swung DRUMS, like a 90s record", []string{"dusty", "swung", "drum", "90s", "record"}},
		{"the pass of a hats", []string{"pass", "hat"}},
		{"x 7 of", nil},
	} {
		if got := Tokens(tc.in); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("Tokens(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

// TestRecallGolden pins the ordered top 5 (kind:id=score) of 12 queries
// against the shipped catalogue: 4 that name a card or alias, 4 that describe
// one without its name, 4 that state a task. A card edit that changes a fact
// text can change scores; re-pin after reading each result.
func TestRecallGolden(t *testing.T) {
	for _, tc := range []struct {
		query string
		want  []string
	}{
		{"boom bap", []string{"style:boom-bap=74", "technique:lane-swing=16", "technique:mastering-chain=16", "technique:nudge-layers=16", "technique:sampler-crunch=16"}},
		{"drum and bass", []string{"style:drum-and-bass=26", "style:amapiano=12", "technique:reese-bass=10", "technique:sub-in-range=10", "style:dubstep=9"}},
		{"dnb", []string{"style:drum-and-bass=34", "technique:reese-bass=24"}},
		{"kick pump", []string{"technique:sidechain-pump=50", "technique:volume-shaper-pump=30", "technique:kick-bass-duck=19", "style:hard-techno=15", "style:deep-house=12"}},
		{"dusty swung drums like a 90s rap record", []string{"style:boom-bap=87", "style:trap=25", "style:uk-garage=14", "technique:sampler-crunch=10", "style:drum-and-bass=8"}},
		{"slow hypnotic club track with lush chords", []string{"style:deep-house=46", "style:jersey-club=32", "technique:sidechain-pump=26", "technique:axis-loop=24", "style:amapiano=14"}},
		{"wobbling sub bass drops", []string{"style:dubstep=42", "technique:riser-and-impact=35", "technique:sub-in-range=32", "technique:mono-low-end=24", "style:drum-and-bass=20"}},
		{"eighties neon drum machine and gated reverb", []string{"technique:gated-reverb=65", "style:synthwave=31", "style:drum-and-bass=8", "technique:clipper-on-drums=8", "style:amapiano=6"}},
		{"the bass fights the kick", []string{"technique:kick-bass-duck=24", "technique:sidechain-pump=18", "style:jersey-club=15", "technique:low-band-duck=14", "technique:clipper-on-drums=12"}},
		{"my master is too quiet and clips", []string{"technique:soft-clip-before-limiter=38", "technique:mastering-chain=28", "technique:clipper-on-drums=18", "technique:ott-multiband=18", "technique:loudness-lane=16"}},
		{"make the hats swing more than the snare", []string{"technique:lane-swing=37", "style:boom-bap=24", "style:trap=20", "technique:clipper-on-drums=19", "style:drill=16"}},
		{"build up before the drop", []string{"technique:riser-and-impact=54", "technique:section-cue=49", "technique:soft-clip-before-limiter=27", "technique:nudge-layers=18", "style:tech-house=15"}},
	} {
		var got []string
		for _, hit := range Recall(tc.query, RecallOptions{}) {
			got = append(got, fmt.Sprintf("%s:%s=%d", hit.Kind, hit.ID, hit.Score))
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("Recall(%q) = %v, want %v", tc.query, got, tc.want)
		}
	}
	for _, query := range []string{"the of and", "qqqq"} {
		if hits := Recall(query, RecallOptions{}); len(hits) != 0 {
			t.Errorf("Recall(%q) = %v, want nothing", query, hits)
		}
	}
	if hits := Recall("sidechain", RecallOptions{Kind: "technique"}); len(hits) == 0 || hits[0].Kind != "technique" {
		t.Errorf("--kind technique gave %v", hits)
	}
}

func TestDocuments(t *testing.T) {
	documents := Documents()
	if len(documents) != len(Styles())+len(Techniques()) {
		t.Fatalf("%d documents", len(documents))
	}
	for _, document := range documents {
		if !strings.HasPrefix(document.ID, document.Kind+":") || document.Text == "" || document.Title == "" {
			t.Errorf("bad document %+v", document)
		}
	}
}

func TestLinksResolve(t *testing.T) {
	if err := CheckLinks(); err != nil {
		t.Fatal(err)
	}
}

// A style that lists a technique and a technique that lists the style name
// each other: the two lists are one set of links.
func TestCardLinksAreSymmetric(t *testing.T) {
	linked := map[[2]string]bool{}
	for _, style := range Styles() {
		for _, technique := range style.Techniques {
			linked[[2]string{style.ID, technique}] = true
		}
	}
	for _, technique := range Techniques() {
		for _, style := range technique.Styles {
			if !linked[[2]string{style, technique.ID}] {
				t.Errorf("technique %s lists style %s, which does not list it back", technique.ID, style)
			}
		}
	}
	reverse := map[[2]string]bool{}
	for _, technique := range Techniques() {
		for _, style := range technique.Styles {
			reverse[[2]string{style, technique.ID}] = true
		}
	}
	for pair := range linked {
		if !reverse[pair] {
			t.Errorf("style %s lists technique %s, which does not list it back", pair[0], pair[1])
		}
	}
}

// A card speaks of its sources and of what is unsourced. It never names the
// working documents it was written from, which a user cannot read.
func TestCardTextNamesNoInternalDocument(t *testing.T) {
	banned := []string{"research", "first file", "second file", "t&p"}
	var walk func(card string, path string, value any)
	walk = func(card, path string, value any) {
		switch v := value.(type) {
		case string:
			lower := strings.ToLower(v)
			for _, word := range banned {
				if strings.Contains(lower, word) {
					t.Errorf("card %s %s names %q: %s", card, path, word, v)
				}
			}
		case []any:
			for i, item := range v {
				walk(card, fmt.Sprintf("%s[%d]", path, i), item)
			}
		case map[string]any:
			for key, item := range v {
				walk(card, path+"."+key, item)
			}
		}
	}
	check := func(id string, card any) {
		data, err := json.Marshal(card)
		if err != nil {
			t.Fatal(err)
		}
		var generic any
		if err := json.Unmarshal(data, &generic); err != nil {
			t.Fatal(err)
		}
		walk(id, "", generic)
	}
	for _, card := range Styles() {
		check(card.ID, card)
	}
	for _, card := range Techniques() {
		check(card.ID, card)
	}
}

// Rebuilding the index on every call gives the same answer.
func TestRecallIsStable(t *testing.T) {
	for _, query := range []string{"deep house", "bass ducking", "zzzz"} {
		first := recallIn(buildIndex(load()), query, RecallOptions{})
		for i := 0; i < 100; i++ {
			if again := recallIn(buildIndex(load()), query, RecallOptions{}); !reflect.DeepEqual(first, again) {
				t.Fatalf("%q: call %d returned %v, the first returned %v", query, i, again, first)
			}
		}
	}
}

func TestRecallScoresAreIntegerArithmetic(t *testing.T) {
	// A catalog of two cards, so N = 2; the technique links the style.
	c := fixture([]string{"deep-house"}, []string{"duck"}, "")
	c.styles[0].Name = "Deep house"
	c.styles[0].Summary = "subdued"
	c.techniques[0].Styles = []string{"deep-house"}
	idx := buildIndex(c)
	// "subdued" is in the style summary (3) and nowhere else: df = 1,
	// idf = 1 + 4*(2-1)/2 = 3, so 9.
	if hits := recallIn(idx, "subdued", RecallOptions{}); len(hits) != 1 || hits[0].Score != 9 {
		t.Fatalf("want one hit at 9, got %+v", hits)
	}
	// "deep" is in the style name (8) and in the technique's link (2): df = 2,
	// idf = 1: 8 and 2.
	if hits := recallIn(idx, "deep", RecallOptions{}); len(hits) != 2 || hits[0].Score != 8 || hits[1].Score != 2 {
		t.Fatalf("want 8 and 2, got %+v", hits)
	}
	// "deep house": 8 + 8 at idf 1, and the whole query equals the name: +10.
	if hits := recallIn(idx, "deep house", RecallOptions{}); hits[0].ID != "deep-house" || hits[0].Score != 26 || len(hits[0].Matched) != 2 {
		t.Fatalf("want deep-house at 26, got %+v", hits[0])
	}
}

// fixture builds a catalog of cards with only ids, names, aliases and summaries.
func fixture(styles []string, techniques []string, summary string) *catalog {
	c := &catalog{}
	for _, id := range styles {
		c.styles = append(c.styles, StyleCard{ID: id, Name: id, Summary: summary})
	}
	for _, id := range techniques {
		c.techniques = append(c.techniques, TechniqueCard{ID: id, Name: id, Summary: summary})
	}
	return c
}

func ids(hits []Hit) []string {
	var out []string
	for _, hit := range hits {
		out = append(out, hit.Kind+":"+hit.ID)
	}
	return out
}

func TestRecallTiesAndLimits(t *testing.T) {
	// Every card holds "swing" once in its summary: equal scores, so the order
	// is styles before techniques, then id.
	c := fixture([]string{"zeta", "alpha"}, []string{"beta", "aardvark"}, "swing")
	got := ids(recallIn(buildIndex(c), "swing", RecallOptions{}))
	want := []string{"style:alpha", "style:zeta", "technique:aardvark", "technique:beta"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("tie order %v, want %v", got, want)
	}
	// Default limit 5, cap 20.
	var many []string
	for i := 0; i < 25; i++ {
		many = append(many, fmt.Sprintf("card%02d", i))
	}
	c = fixture(many, nil, "swing")
	idx := buildIndex(c)
	if n := len(recallIn(idx, "swing", RecallOptions{})); n != 5 {
		t.Errorf("default limit gave %d", n)
	}
	if n := len(recallIn(idx, "swing", RecallOptions{Limit: 99})); n != 20 {
		t.Errorf("limit 99 gave %d", n)
	}
	if n := len(recallIn(idx, "swing", RecallOptions{Limit: 3})); n != 3 {
		t.Errorf("limit 3 gave %d", n)
	}
	// An empty catalog gives nothing and does not divide by zero.
	if hits := recallIn(buildIndex(&catalog{}), "swing", RecallOptions{}); hits != nil {
		t.Errorf("empty catalog gave %v", hits)
	}
}

func TestRecallPrefixCountsAtHalfWeight(t *testing.T) {
	// "swin" (4 runes) is a prefix of the summary token "swing" (weight 3):
	// half is 1; idf with N = 2 and df = 0 is 1 + 4*2/2 = 5, so 5.
	c := fixture([]string{"alpha"}, []string{"beta"}, "")
	c.styles[0].Summary = "swing"
	hits := recallIn(buildIndex(c), "swin", RecallOptions{})
	if len(hits) != 1 || hits[0].Score != 5 {
		t.Fatalf("want one hit at 5, got %+v", hits)
	}
	// A 3-rune token is not a prefix match.
	if hits := recallIn(buildIndex(c), "swi", RecallOptions{}); len(hits) != 0 {
		t.Fatalf("swi matched %+v", hits)
	}
}

func TestClosest(t *testing.T) {
	c := fixture([]string{"techno", "tech-house", "trap", "tram"}, []string{"kick-bass-duck"}, "x")
	for _, tc := range []struct {
		in   string
		want []string
	}{
		{"teckno", []string{"techno"}},
		{"trapp", []string{"trap", "tram"}},
		{"trax", []string{"tram", "trap"}},
		{"kick-bass-duk", []string{"kick-bass-duck"}},
		{"zzzzzzzz", nil},
		{"tec", nil},
	} {
		if got := closestIn(c, tc.in); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("closest(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
	// A word that is a card's alias names that card, not a near id.
	c2 := fixture([]string{"uk-garage", "pop"}, nil, "x")
	c2.styles[0].Aliases = []string{"ukg"}
	if got := closestIn(c2, "ukg"); !reflect.DeepEqual(got, []string{"uk-garage"}) {
		t.Errorf("alias: closest(ukg) = %v, want [uk-garage]", got)
	}
	// Past distance 3, recall's top ids stand in.
	c = fixture([]string{"alpha"}, []string{"beta"}, "x")
	c.styles[0].Aliases = []string{"sidechain pumping"}
	if got := closestIn(c, "sidechain"); !reflect.DeepEqual(got, []string{"alpha"}) {
		t.Errorf("recall fallback gave %v", got)
	}
}

func TestSourcesAreInByteOrder(t *testing.T) {
	data, err := fs.ReadFile(cardFS, "cards/sources.json")
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	var keys []string
	depth := 0
	for {
		token, err := decoder.Token()
		if err != nil {
			break
		}
		switch v := token.(type) {
		case json.Delim:
			if v == '{' {
				depth++
			} else {
				depth--
			}
		case string:
			if depth == 1 {
				keys = append(keys, v)
			}
		}
	}
	if !sort.StringsAreSorted(keys) || len(keys) == 0 {
		t.Fatalf("sources.json keys %v are not in byte order", keys)
	}
}

// A catalog from an in-memory copy of the embedded tree, so Validate can be
// shown to refuse a changed copy.
func mapCatalog(t *testing.T, mutate func(files fstest.MapFS)) *catalog {
	t.Helper()
	files := fstest.MapFS{}
	err := fs.WalkDir(cardFS, "cards", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := fs.ReadFile(cardFS, name)
		files[name] = &fstest.MapFile{Data: data}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	mutate(files)
	c := readCatalog(files)
	return &c
}

func replaceIn(files fstest.MapFS, name, old, new string) {
	data := string(files[name].Data)
	if !strings.Contains(data, old) {
		panic("fixture lacks " + old)
	}
	files[name] = &fstest.MapFile{Data: []byte(strings.Replace(data, old, new, 1))}
}

func TestValidateRefuses(t *testing.T) {
	const style = "cards/styles/deep-house/card.json"
	const technique = "cards/techniques/kick-bass-duck/card.json"
	if err := validate(mapCatalog(t, func(fstest.MapFS) {})); err != nil {
		t.Fatalf("the unchanged copy must validate: %v", err)
	}
	for name, tc := range map[string]struct {
		mutate func(fstest.MapFS)
		want   string
	}{
		"same id in both kinds": {func(f fstest.MapFS) {
			replaceIn(f, technique, `"id": "kick-bass-duck"`, `"id": "deep-house"`)
			f["cards/techniques/deep-house/card.json"] = f[technique]
			for name, file := range f {
				if strings.HasPrefix(name, "cards/techniques/kick-bass-duck/") && name != technique {
					f["cards/techniques/deep-house/"+strings.TrimPrefix(name, "cards/techniques/kick-bass-duck/")] = file
				}
			}
			delete(f, technique)
		}, "the id is also a style"},
		"shared alias": {func(f fstest.MapFS) {
			replaceIn(f, technique, `"sidechain bass"`, `"soulful house"`)
		}, "is also the id, name or alias of style deep-house"},
		"starter tempo differs": {func(f fstest.MapFS) {
			replaceIn(f, style, `"tempo_bpm": 120`, `"tempo_bpm": 118`)
		}, "must equal typical_bpm"},
		"unknown lane": {func(f fstest.MapFS) {
			replaceIn(f, style, `"swing_percent": 54,`, `"swing_percent": 54, "lane_swing_percent": {"zz": 60},`)
		}, `lane "zz"`},
		"typical basis missing": {func(f fstest.MapFS) {
			replaceIn(f, style, `, "typical_basis": "unsourced"`, ``)
		}, "typical tempo"},
		"typical unsourced with a source": {func(f fstest.MapFS) {
			replaceIn(f, style, `"typical_basis": "unsourced"`, `"typical_basis": "unsourced", "typical_sources": ["W:Deep house"]`)
		}, "must name no source"},
	} {
		t.Run(name, func(t *testing.T) {
			err := validate(mapCatalog(t, tc.mutate))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want an error with %q, got %v", tc.want, err)
			}
		})
	}
}

// TestCardTheoryBlocksAreWellFormed: every shipped theory block names a
// profile and states its rows with a basis; the validator refuses a bad
// profile, a bad "is", a lane that is no drum lane, a row stated twice and an
// unsourced row that names a source.
func TestCardTheoryBlocksAreWellFormed(t *testing.T) {
	with := func(block string) func(fstest.MapFS) {
		return func(f fstest.MapFS) {
			const name = "cards/styles/deep-house/card.json"
			bare := regexp.MustCompile(`(?s)\s*"theory": \{.*?\},\n(\s*"starter": \{)`).ReplaceAllString(string(f[name].Data), "\n$1")
			f[name] = &fstest.MapFile{Data: []byte(bare)}
			replaceIn(f, name, `"starter": {`, `"theory": `+block+`, "starter": {`)
		}
	}
	good := `{"profile": "loop", "rows": [{"pattern": "beat", "lane": "bd", "is": "E(4,16)", "basis": "unsourced"}], "timelines": [{"lane": "rs", "timeline": "son-clave-3-2"}]}`
	if err := validate(mapCatalog(t, with(good))); err != nil {
		t.Fatalf("a good block is refused: %v", err)
	}
	for name, tc := range map[string]struct{ block, want string }{
		"profile":   {`{"profile": "none", "rows": []}`, "profile"},
		"is":        {`{"profile": "loop", "rows": [{"pattern": "beat", "lane": "bd", "is": "E(4)", "basis": "unsourced"}]}`, "is"},
		"lane":      {`{"profile": "loop", "rows": [{"pattern": "beat", "lane": "zz", "is": "E(4,16)", "basis": "unsourced"}]}`, `lane "zz"`},
		"twice":     {`{"profile": "loop", "rows": [{"pattern": "beat", "is": "pulse:4", "basis": "unsourced"}, {"pattern": "beat", "is": "pulse:2", "basis": "unsourced"}]}`, "stated twice"},
		"source":    {`{"profile": "loop", "rows": [{"pattern": "beat", "is": "pulse:4", "basis": "unsourced", "sources": ["W:Deep house"]}]}`, "must name no source"},
		"no source": {`{"profile": "loop", "rows": [{"pattern": "beat", "is": "pulse:4", "basis": "sourced"}]}`, "needs at least one source"},
		"timeline":  {`{"profile": "loop", "rows": [], "timelines": [{"lane": "rs", "timeline": "Son"}]}`, "timeline"},
	} {
		err := validate(mapCatalog(t, with(tc.block)))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want an error with %q, got %v", name, tc.want, err)
		}
	}
	for _, card := range Styles() {
		if card.Theory != nil && card.Theory.Rows == nil {
			t.Errorf("%s: theory rows must be a list, not null", card.ID)
		}
	}
}
