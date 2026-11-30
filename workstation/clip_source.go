package main

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"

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

// Use CST spans, so names in comments and identical pitches elsewhere in
// the score never masquerade as the selected note. A phrase use resolves to
// its declaration until the musician explicitly edits the expanded pattern.
func clipSourcePatterns(source string, namesOnly bool) []clipSourcePattern {
	root, walker, err := notation.ParseTree([]byte(source))
	if err != nil || root == nil {
		return nil
	}
	var offsets []int
	if !namesOnly {
		offsets = utf16Offsets(source)
	}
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
		if namesOnly {
			result = append(result, pattern)
			continue
		}
		pattern.clipSourceRange = clipSourceRange{Start: offsets[node.StartByte()], End: offsets[node.EndByte()]}
		for j := range node.ChildCount() {
			child := node.Child(j)
			switch walker.Type(child) {
			case "phrase_use":
				pattern.Notes = nil
			case "acid_step", "performed_note":
				if walker.Text(child) != "|" {
					pattern.Notes = append(pattern.Notes, clipSourceRange{Start: offsets[child.StartByte()], End: offsets[child.EndByte()]})
				}
				continue
			default:
				continue
			}
			break
		}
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
		for _, pattern := range clipSourcePatterns(file.Source, true) {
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
	lines := strings.Split(v.Source, "\n")
	for i, line := range lines {
		if strings.Trim(line, " \t") == "" {
			lines[i] = ""
		}
	}
	patterns := clipSourcePatterns(strings.Join(lines, "\n"), false)
	if len(patterns) == 0 {
		return gosx.Fragment()
	}
	if v.Project.Arrange != nil {
		unique := make(map[string]project.Placement)
		for _, place := range v.Project.Arrange.Placements {
			if _, seen := unique[place.Content]; seen {
				unique[place.Content] = project.Placement{}
			} else {
				unique[place.Content] = place
			}
		}
		for i := range patterns {
			place := unique[patterns[i].Name]
			patterns[i].Placement, patterns[i].Track = place.ID, place.Track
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
