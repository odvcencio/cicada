package language

import (
	"regexp"
	"strings"

	gts "github.com/odvcencio/gotreesitter"
)

// The general matcher tries every top-level string rule at every node.
// Index only unconditional captures of anonymous tokens. Keep predicates,
// parent rules, escapes and every other construct in the original query.
type highlightQuery struct {
	query    *gts.Query
	patterns []int // positions in highlights.scm, for stable tie breaking
	literals map[string][]literalCapture
}

type literalCapture struct {
	name    string
	pattern int
}

func indexHighlights(full *gts.Query, src string, lang *gts.Language) highlightQuery {
	fallback := highlightQuery{query: full}
	const token = `"[^"\\\s]+"`
	plain := regexp.MustCompile(`^(` + token + `|\[\s*(?:` + token + `\s*)+\])\s+@([\w.-]+)(?:\s|;[^\n]*)*$`)
	var rest strings.Builder
	index := highlightQuery{literals: make(map[string][]literalCapture)}
	for i := range full.PatternCount() {
		a, ok := full.StartByteForPattern(uint32(i))
		b, endOK := full.EndByteForPattern(uint32(i))
		if !ok || !endOK || a >= b || int(b) > len(src) {
			return fallback
		}
		rule := src[a:b]
		match := plain.FindStringSubmatch(rule)
		if match == nil {
			index.patterns = append(index.patterns, i)
			rest.WriteString(rule)
			rest.WriteByte('\n')
			continue
		}
		// The only quoted strings in this form are literal token names.
		parts := strings.Split(match[1], `"`)
		for j := 1; j < len(parts); j += 2 {
			key := parts[j]
			index.literals[key] = append(index.literals[key], literalCapture{match[2], i})
		}
	}
	if len(index.literals) == 0 {
		return fallback
	}
	query, err := gts.NewQuery(rest.String(), lang)
	if err != nil || query.PatternCount() != len(index.patterns) {
		return fallback
	}
	index.query = query
	return index
}

func (h *highlightQuery) appendLiterals(spans []Span, node *gts.Node, lang *gts.Language) []Span {
	if !node.IsNamed() && node.StartByte() < node.EndByte() {
		for _, c := range h.literals[node.Type(lang)] {
			spans = append(spans, Span{Start: int(node.StartByte()), End: int(node.EndByte()), Capture: c.name, pattern: c.pattern})
		}
	}
	for i := 0; i < node.ChildCount(); i++ {
		spans = h.appendLiterals(spans, node.Child(i), lang)
	}
	return spans
}
