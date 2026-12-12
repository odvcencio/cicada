package styles

import (
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// Document is one card as text, for rankers that read free text.
type Document struct {
	ID    string
	Kind  string
	Title string
	Text  string
	Meta  map[string]string
}

// RecallOptions narrows a recall. Kind is "", "style" or "technique". Limit
// defaults to 5 and is at most 20.
type RecallOptions struct {
	Kind  string
	Limit int
}

// Hit is one ranked card.
type Hit struct {
	Rank    int      `json:"rank"`
	Kind    string   `json:"kind"`
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Score   int      `json:"score"`
	Matched []string `json:"matched"`
	Summary string   `json:"summary"`
}

// Field weights of the lexical ranker.
const (
	weightName    = 8
	weightAlias   = 6
	weightSummary = 3
	weightLink    = 2
	weightText    = 1
)

const (
	defaultLimit = 5
	maxLimit     = 20
	exactBonus   = 10
)

var stopWords = map[string]bool{}

func init() {
	for _, word := range strings.Fields("a an and the of for to in on with like my me is it that this make want how do") {
		stopWords[word] = true
	}
}

// Tokens splits text into the tokens the ranker compares. It lower-cases,
// splits on every rune that is not a letter or digit, keeps tokens of two or
// more runes, drops stop words and strips one final "s" from tokens longer
// than three runes that do not end in "ss". A hyphenated word also gives its
// joined form: "boom-bap" gives boom, bap and boombap.
func Tokens(text string) []string {
	var out []string
	chunks := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return r != '-' && !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for _, chunk := range chunks {
		parts := strings.FieldsFunc(chunk, func(r rune) bool { return r == '-' })
		for _, part := range parts {
			out = appendToken(out, part)
		}
		if len(parts) > 1 {
			out = appendToken(out, strings.Join(parts, ""))
		}
	}
	return out
}

// stem reduces a token to the key the index compares. After Tokens has
// stripped a final "s", it strips "ing" from tokens of 7 or more runes and "ed"
// from tokens of 6 or more, then a final "e" from tokens of 5 or more, so
// "wobbling", "wobble" and "wobbled" share the key "wobbl" and "sidechaining"
// reaches "sidechain". It is integer string slicing with no dictionary, and
// the same on every architecture. Keys are for matching only; Matched shows
// the words as typed.
func stem(token string) string {
	n := utf8.RuneCountInString(token)
	switch {
	case n >= 7 && strings.HasSuffix(token, "ing"):
		token, n = token[:len(token)-3], n-3
	case n >= 6 && strings.HasSuffix(token, "ed"):
		token, n = token[:len(token)-2], n-2
	}
	if n >= 5 && strings.HasSuffix(token, "e") {
		token = token[:len(token)-1]
	}
	return token
}

func appendToken(out []string, token string) []string {
	if utf8.RuneCountInString(token) < 2 || stopWords[token] {
		return out
	}
	if utf8.RuneCountInString(token) > 3 && strings.HasSuffix(token, "s") && !strings.HasSuffix(token, "ss") {
		token = token[:len(token)-1]
	}
	return append(out, token)
}

// normalise is the form used to compare a whole query with an id, a name or
// an alias: lower case, words joined by one space.
func normalise(text string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}), " ")
}

// indexed is one card prepared for ranking.
type indexed struct {
	kind    string
	id      string
	name    string
	summary string
	exact   map[string]bool // normalised id, name and aliases
	best    map[string]int  // token to its highest field weight
	tokens  []string        // best's keys, sorted
}

var (
	indexOnce sync.Once
	index     []indexed
)

func (d *indexed) add(weight int, text string) {
	for _, token := range Tokens(text) {
		token = stem(token)
		if weight > d.best[token] {
			d.best[token] = weight
		}
	}
}

func newIndexed(kind, id, name, summary string, aliases []string) indexed {
	d := indexed{kind: kind, id: id, name: name, summary: summary, exact: map[string]bool{}, best: map[string]int{}}
	d.add(weightName, id)
	d.add(weightName, name)
	d.exact[normalise(id)] = true
	d.exact[normalise(name)] = true
	for _, alias := range aliases {
		d.add(weightAlias, alias)
		d.exact[normalise(alias)] = true
	}
	d.add(weightSummary, summary)
	return d
}

func (d *indexed) finish() {
	for token := range d.best {
		d.tokens = append(d.tokens, token)
	}
	sort.Strings(d.tokens)
}

func buildIndex(c *catalog) []indexed {
	var out []indexed
	for _, card := range c.styles {
		d := newIndexed("style", card.ID, card.Name, card.Summary, card.Aliases)
		for _, id := range card.Techniques {
			d.add(weightLink, id)
		}
		for _, list := range card.StyleFacts() {
			for _, fact := range list.Facts {
				d.add(weightText, fact.Text)
			}
		}
		d.finish()
		out = append(out, d)
	}
	for _, card := range c.techniques {
		d := newIndexed("technique", card.ID, card.Name, card.Summary, card.Aliases)
		for _, id := range card.Styles {
			d.add(weightLink, id)
		}
		for _, fact := range card.When {
			d.add(weightText, fact.Text)
		}
		for _, step := range card.Steps {
			d.add(weightText, step)
		}
		d.finish()
		out = append(out, d)
	}
	return out
}

// Recall ranks the cards against a free-text query with a lexical ranker that
// uses integers only, so the order is the same on every architecture.
//
// Each distinct query token scores the highest field weight at which it
// matches a card token (name and id 8, aliases 6, summary 3, linked card ids
// 2, fact and step text 1) times idf(t) = 1 + 4*(N-df)/N in integer division,
// where N is the number of cards and df the number that hold the token. A
// query token of four or more runes that is a prefix of a card token counts at
// half weight. A query equal to an id, a name or an alias adds 10. Cards sort
// by score descending, styles before techniques, then id; a score of 0 is
// dropped.
func Recall(query string, o RecallOptions) []Hit {
	indexOnce.Do(func() { index = buildIndex(load()) })
	return recallIn(index, query, o)
}

// recallIn ranks the query against an index. Recall passes the shipped one;
// tests pass indexes built from fixture catalogs.
func recallIn(index []indexed, query string, o RecallOptions) []Hit {
	limit := o.Limit
	if limit <= 0 {
		limit = defaultLimit
	}
	if limit > maxLimit {
		limit = maxLimit
	}
	// words are the query tokens as typed (they are what Matched reports);
	// keys are their stems, which is what the index holds.
	var words, keys []string
	seen := map[string]bool{}
	for _, token := range Tokens(query) {
		if key := stem(token); !seen[key] {
			seen[key] = true
			words = append(words, token)
			keys = append(keys, key)
		}
	}
	if len(words) == 0 {
		return nil
	}
	n := len(index)
	if n == 0 {
		return nil
	}
	idf := make([]int, len(words))
	for i, key := range keys {
		df := 0
		for j := range index {
			if index[j].best[key] > 0 {
				df++
			}
		}
		idf[i] = 1 + (4*(n-df))/n
	}
	whole := normalise(query)
	var hits []Hit
	for j := range index {
		d := &index[j]
		if o.Kind != "" && o.Kind != d.kind {
			continue
		}
		score := 0
		matched := []string{}
		for i, token := range words {
			key := keys[i]
			weight := d.best[key]
			if utf8.RuneCountInString(key) >= 4 {
				for _, candidate := range d.tokens {
					if candidate != key && strings.HasPrefix(candidate, key) {
						if half := d.best[candidate] / 2; half > weight {
							weight = half
						}
					}
				}
			}
			if weight > 0 {
				score += weight * idf[i]
				matched = append(matched, token)
			}
		}
		if score > 0 && whole != "" && d.exact[whole] {
			score += exactBonus
		}
		if score > 0 {
			hits = append(hits, Hit{Kind: d.kind, ID: d.id, Name: d.name, Score: score, Matched: matched, Summary: d.summary})
		}
	}
	sort.SliceStable(hits, func(a, b int) bool {
		if hits[a].Score != hits[b].Score {
			return hits[a].Score > hits[b].Score
		}
		if hits[a].Kind != hits[b].Kind {
			return hits[a].Kind == "style"
		}
		return hits[a].ID < hits[b].ID
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	for i := range hits {
		hits[i].Rank = i + 1
	}
	return hits
}

// Documents returns every card as a Document, styles first, each group sorted
// by id. Ids are style:<id> and technique:<id>.
func Documents() []Document {
	c := load()
	var out []Document
	for _, card := range c.styles {
		var text []string
		text = append(text, card.Name, card.Summary, strings.Join(card.Aliases, ", "))
		for _, list := range card.StyleFacts() {
			for _, fact := range list.Facts {
				text = append(text, fact.Text)
			}
		}
		meta := map[string]string{"mix_target": card.MixTarget, "key": card.Starter.Key}
		out = append(out, Document{ID: "style:" + card.ID, Kind: "style", Title: card.Name, Text: strings.Join(text, "\n"), Meta: meta})
	}
	for _, card := range c.techniques {
		var text []string
		text = append(text, card.Name, card.Summary, strings.Join(card.Aliases, ", "))
		for _, fact := range card.When {
			text = append(text, fact.Text)
		}
		text = append(text, card.Steps...)
		out = append(out, Document{ID: "technique:" + card.ID, Kind: "technique", Title: card.Name, Text: strings.Join(text, "\n"), Meta: map[string]string{}})
	}
	return out
}

// editDistance is the byte edit distance of a and b.
func editDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for i := range row {
		row[i] = i
	}
	for i := range a {
		prev := row[0]
		row[0] = i + 1
		for j := range b {
			old := row[j+1]
			cost := 0
			if a[i] != b[j] {
				cost = 1
			}
			row[j+1] = min(row[j]+1, row[j+1]+1, prev+cost)
			prev = old
		}
	}
	return row[len(b)]
}

// Closest suggests up to two card ids for a name that is no card: first the
// cards whose name or alias is that word (a person typing "ukg" means the
// uk-garage card), then the ids within edit distance 3 and no more than half
// the word's length (nearest first, ties by id), then the top two recall
// results, then nothing.
func Closest(id string) []string {
	return closestIn(load(), id)
}

func closestIn(c *catalog, id string) []string {
	type near struct {
		id string
		d  int
	}
	var out []string
	add := func(candidate string) {
		if len(out) < 2 && !contains(out, candidate) {
			out = append(out, candidate)
		}
	}
	word := normalise(id)
	var named []string
	for _, card := range c.styles {
		if cardNamed(word, card.Name, card.Aliases) {
			named = append(named, card.ID)
		}
	}
	for _, card := range c.techniques {
		if cardNamed(word, card.Name, card.Aliases) {
			named = append(named, card.ID)
		}
	}
	sort.Strings(named)
	for _, candidate := range named {
		add(candidate)
	}
	var ids []near
	for _, card := range c.styles {
		ids = append(ids, near{card.ID, editDistance(id, card.ID)})
	}
	for _, card := range c.techniques {
		ids = append(ids, near{card.ID, editDistance(id, card.ID)})
	}
	sort.Slice(ids, func(i, j int) bool {
		if ids[i].d != ids[j].d {
			return ids[i].d < ids[j].d
		}
		return ids[i].id < ids[j].id
	})
	limit := min(3, max(1, len(id)/2))
	for _, n := range ids {
		if n.d <= limit {
			add(n.id)
		}
	}
	if len(out) > 0 {
		return out
	}
	for _, hit := range recallIn(buildIndex(c), id, RecallOptions{Limit: 2}) {
		add(hit.ID)
	}
	return out
}

func cardNamed(word, name string, aliases []string) bool {
	if word == "" {
		return false
	}
	if normalise(name) == word {
		return true
	}
	for _, alias := range aliases {
		if normalise(alias) == word {
			return true
		}
	}
	return false
}
