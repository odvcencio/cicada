package main

import (
	_ "embed"
	"net/http"
	"sort"
	"sync"
	"unicode/utf8"

	"github.com/evanw/esbuild/pkg/api"
	"m31labs.dev/cicada/language"
)

//go:embed assets/score-highlights.ts
var scoreHighlightsTS string

var scoreHighlightsScript = sync.OnceValue(func() api.TransformResult {
	return api.Transform(scoreHighlightsTS, api.TransformOptions{Loader: api.LoaderTS, Target: api.ES2020, Format: api.FormatIIFE, Sourcefile: "score-highlights.ts"})
})

func serveScoreHighlights(w http.ResponseWriter, r *http.Request) {
	script := scoreHighlightsScript()
	if len(script.Errors) > 0 {
		http.Error(w, script.Errors[0].Text, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(script.Code)
}

type scoreHighlights struct {
	Captures []string `json:"captures"`
	// UTF-16 start, exclusive end, capture index. Relative triples hold
	// the gap from the preceding end, length and the same capture index.
	Ranges    []int `json:"ranges"`
	HasErrors bool  `json:"hasErrors"`
	Relative  bool  `json:"relative,omitempty"`
}

// The parser already gives us disjoint, ordered ranges. Small gaps and
// lengths let HTTP compression reuse the same bytes across repeated phrases.
// Convert only the fresh result owned by this request.
func (s *scoreHighlights) relativeOffsets() {
	end := 0
	for i := 0; i < len(s.Ranges); i += 3 {
		start, next := s.Ranges[i], s.Ranges[i+1]
		s.Ranges[i], s.Ranges[i+1] = start-end, next-start
		end = next
	}
	s.Relative = true
}

// A missing grammar token is marked with one byte, which can fall inside
// a multibyte character. Both renderers must cover the whole character.
// Otherwise the next token's display position drifts from the textarea.
func scoreSpanBounds(text string, span language.Span) (int, int) {
	start, end := min(len(text), max(0, span.Start)), min(len(text), max(0, span.End))
	for start > 0 && start < len(text) && !utf8.RuneStart(text[start]) {
		start--
	}
	for end < len(text) && !utf8.RuneStart(text[end]) {
		end++
	}
	return start, end
}

// A forward scan maps ordered byte boundaries to textarea offsets without
// allocating a position for every byte in a large score.
type utf16Cursor struct {
	source     string
	pos, units int
}

func (c *utf16Cursor) advance(to int) int {
	for _, r := range c.source[c.pos:to] {
		c.units++
		if r > 0xffff {
			c.units++
		}
	}
	c.pos = to
	return c.units
}

// scoreRanges consumes a fresh parser result. Resolve nesting like the GoSX
// initial renderer (shortest first at equal starts, then skip covered text).
// This makes ranges disjoint and searchable. Advance once through the string
// instead of allocating a byte-to-position table for an entire large file.
func scoreRanges(source string, spans []language.Span) scoreHighlights {
	out := scoreHighlights{Captures: []string{}, Ranges: make([]int, 0, 3*len(spans))}
	byName := make(map[string]int)
	cursor := utf16Cursor{source: source}
	for len(spans) > 0 {
		n := 1
		for n < len(spans) && spans[n].Start == spans[0].Start {
			n++
		}
		if n > 1 {
			sort.SliceStable(spans[:n], func(i, j int) bool { return spans[i].End < spans[j].End })
		}
		for _, span := range spans[:n] {
			out.HasErrors = out.HasErrors || span.Capture == language.ErrorCapture
			span.Start, span.End = scoreSpanBounds(source, span)
			if span.End <= cursor.pos {
				continue
			}
			idx, ok := byName[span.Capture]
			if !ok {
				idx = len(out.Captures)
				out.Captures = append(out.Captures, span.Capture)
				byName[span.Capture] = idx
			}
			start := cursor.advance(max(cursor.pos, span.Start))
			end := cursor.advance(span.End)
			out.Ranges = append(out.Ranges, start, end, idx)
		}
		spans = spans[n:]
	}
	return out
}
