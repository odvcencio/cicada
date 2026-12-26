package main

import (
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
)

type clipSourceRange struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

type clipSourcePattern struct {
	Name string `json:"name"`
	clipSourceRange
	Played    bool              `json:"played,omitempty"`
	Notes     []clipSourceRange `json:"notes,omitempty"`
	Placement string            `json:"placement,omitempty"`
	Track     string            `json:"track,omitempty"`
}

// A file can supply both the clip editor and Code in one response. Keep
// just the immutable syntax ranges, never a parse tree or a private draft.
// Separate files can be parsed in parallel.
type clipSourceCache struct {
	mu    sync.Mutex
	files map[string]func() []clipSourcePattern
}

func (v workspace) savedClipPatterns(source string) []clipSourcePattern {
	source = strings.ReplaceAll(source, "\r\n", "\n")
	cache := v.clipSources
	if cache == nil || v.HasDraft {
		return clipSourcePatterns(source)
	}
	cache.mu.Lock()
	read := cache.files[source]
	if read == nil {
		if cache.files == nil {
			cache.files = make(map[string]func() []clipSourcePattern)
		}
		read = sync.OnceValue(func() []clipSourcePattern { return clipSourcePatterns(source) })
		cache.files[source] = read
	}
	cache.mu.Unlock()
	return read()
}

// Use CST spans, so names in comments and identical pitches elsewhere in
// the score never masquerade as the selected note. A phrase use resolves to
// its declaration until the musician explicitly edits the expanded pattern.
func clipSourcePatterns(source string) []clipSourcePattern {
	tree, walker, err := notation.ParseSyntaxTree([]byte(source))
	if tree == nil {
		return nil
	}
	defer tree.Release()
	root := tree.RootNode()
	if err != nil || root == nil {
		return nil
	}
	cursor := utf16Cursor{source: source}
	var result []clipSourcePattern
	// Indexed access to named children scans the siblings for each index.
	// Raw child indices keep this walk linear even in comment-heavy scores.
	for i := range root.ChildCount() {
		node := root.Child(i)
		kind := walker.Type(node)
		switch kind {
		case "acid_pattern", "note_pattern", "drum_pattern", "performance_pattern":
		default:
			continue
		}
		pattern := clipSourcePattern{Name: walker.Text(walker.Field(node, "name")), Played: kind == "performance_pattern"}
		pattern.Start = cursor.advance(int(node.StartByte()))
		for j := range node.ChildCount() {
			child := node.Child(j)
			switch walker.Type(child) {
			case "phrase_use":
				pattern.Notes = nil
			case "acid_step", "performed_note":
				if source[child.StartByte():child.EndByte()] != "|" {
					pattern.Notes = append(pattern.Notes, clipSourceRange{Start: cursor.advance(int(child.StartByte())), End: cursor.advance(int(child.EndByte()))})
				}
				continue
			default:
				continue
			}
			break
		}
		pattern.End = cursor.advance(int(node.EndByte()))
		result = append(result, pattern)
	}
	return result
}

func clipCodeLink(v workspace, q url.Values, p project.Pattern) gosx.Node {
	if strings.Contains(p.ID, ".") {
		return gosx.Fragment()
	}
	files := v.Files
	if len(files) == 0 {
		files = []projectFile{{Name: v.File, Source: v.Source}}
	}
	for _, file := range files {
		if !strings.Contains(file.Source, "pattern") || !strings.Contains(file.Source, p.ID) {
			continue
		}
		for _, pattern := range v.savedClipPatterns(file.Source) {
			if pattern.Name != p.ID {
				continue
			}
			target := url.Values{"panel": {"code"}, "dock": {"clip"}, "region": {"code"}, "file": {file.Name}, "pattern": {p.ID}, "codePattern": {p.ID}}
			for _, key := range []string{"track", "scene", "placement", "step", "note", "noteAt", "notePitch", "octave"} {
				if value := q.Get(key); value != "" {
					target.Set(key, value)
				}
			}
			return gosx.El("a", gosx.Attrs(gosx.Attr("href", "/?"+target.Encode()), gosx.Attr("class", "button-link"), gosx.BoolAttr("data-clip-show-code")), gosx.Text("Show in Code"))
		}
	}
	return gosx.Fragment()
}

func codeClipLink(v workspace, q url.Values) gosx.Node {
	if v.HasDraft || v.Project == nil || len(v.Project.Patterns) == 0 {
		return gosx.Fragment()
	}
	// Offsets must describe the actual textarea, including indentation.
	patterns := v.savedClipPatterns(v.Source)
	if len(patterns) == 0 {
		return gosx.Fragment()
	}
	if v.Project.Arrange != nil {
		// Placement targets depend on the arrangement, not the source spans.
		// Store one-based indices only for this file, with -1 for ambiguous.
		patterns = slices.Clone(patterns)
		unique := make(map[string]int, len(patterns))
		for i := range patterns {
			unique[patterns[i].Name] = 0
		}
		places := v.Project.Arrange.Placements
		for i := range places {
			name := places[i].Content
			if index, ok := unique[name]; ok && index >= 0 {
				if index == 0 {
					unique[name] = i + 1
				} else {
					unique[name] = -1
				}
			}
		}
		for i := range patterns {
			if index := unique[patterns[i].Name]; index > 0 {
				place := &places[index-1]
				patterns[i].Placement, patterns[i].Track = place.ID, place.Track
			}
		}
	}
	data, _ := json.Marshal(patterns)
	attrs := gosx.Attrs(gosx.Attr("href", "/?panel=patterns&dock=clip&region=detail&pattern="+url.QueryEscape(patterns[0].Name)),
		gosx.Attr("class", "button-link"), gosx.Attr("data-code-show-clip", string(data)))
	for _, pattern := range patterns {
		if pattern.Name != q.Get("codePattern") {
			continue
		}
		span := pattern.clipSourceRange
		index, _ := strconv.Atoi(q.Get("note"))
		if pattern.Played && q.Get("noteAt") != "" && v.Project != nil {
			for _, p := range v.Project.Patterns {
				if p.ID != pattern.Name || p.Performance == nil {
					continue
				}
				for i, n := range p.Performance.Notes {
					if strconv.FormatInt(n.Tick, 10) == q.Get("noteAt") && strconv.Itoa(int(n.Note)) == q.Get("notePitch") {
						index = i
						break
					}
				}
			}
		}
		if !pattern.Played {
			step, _ := strconv.Atoi(q.Get("step"))
			index = max(0, step-1)
		}
		if index >= 0 && index < len(pattern.Notes) {
			span = pattern.Notes[index]
		}
		attrs = append(attrs, gosx.Attr("data-code-jump-start", span.Start), gosx.Attr("data-code-jump-end", span.End))
		break
	}
	return gosx.El("a", attrs, gosx.Text("Show clip at cursor"))
}
