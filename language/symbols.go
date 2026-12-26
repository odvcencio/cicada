package language

import (
	"sort"
	"strings"
	"unicode/utf8"

	gts "github.com/odvcencio/gotreesitter"

	"m31labs.dev/cicada/notation"
)

// Symbol is a definition or reference that tags.scm finds in a score.
type Symbol struct {
	Role     string            `json:"role"` // definition or reference
	Kind     string            `json:"kind"` // instrument, kit, parameter, binding, track, effect, phrase, pattern, or scene
	Name     string            `json:"name"`
	Position notation.Position `json:"position"`
}

// Symbols returns the definitions and references in src in source order.
// Tracks, patterns, phrases, and scenes have separate namespaces, so Kind
// tells a track called bass from a pattern called bass. A syntax error
// leaves out the symbols the parser could not place.
func Symbols(src []byte) ([]Symbol, error) {
	tree, _, err := parse(src)
	if err != nil {
		return nil, err
	}
	defer tree.Release()
	tagger, err := NewTagger()
	if err != nil {
		return nil, err
	}
	tags := tagger.TagTree(tree)
	sort.SliceStable(tags, func(i, j int) bool { return tags[i].NameRange.StartByte < tags[j].NameRange.StartByte })
	kits := make(map[string]bool)
	samplers := make(map[string]bool)
	clips := make(map[string]bool)
	effects := make(map[string]bool)
	for _, tag := range tags {
		switch tag.Kind {
		case "definition.sampler":
			samplers[tag.Name] = true
		case "definition.clip":
			clips[tag.Name] = true
		case "definition.kit":
			kits[tag.Name] = true
		case "definition.effect":
			effects[tag.Name] = true
		}
	}
	positions := sourcePositions{src: src}
	// Tags are in source order. Track the most recent binding of each name.
	// A reference can see it only if it belongs to the current scope.
	bindings := make(map[string]int)
	var scopes []gts.Range
	symbols := make([]Symbol, 0, len(tags))
	for i, tag := range tags {
		at := tag.NameRange.StartByte
		for len(scopes) > 0 && scopes[len(scopes)-1].EndByte <= at {
			scopes = scopes[:len(scopes)-1]
		}
		role, kind, _ := strings.Cut(tag.Kind, ".")
		switch tag.Kind {
		case "definition.instrument", "definition.pattern":
			scopes = append(scopes, tag.Range)
		case "definition.parameter", "definition.binding":
			bindings[tag.Name] = i
		case "reference.binding":
			if j, ok := bindings[tag.Name]; ok && (len(scopes) == 0 || tags[j].NameRange.StartByte >= scopes[len(scopes)-1].StartByte) {
				kind = strings.TrimPrefix(tags[j].Kind, "definition.")
			}
		case "reference.voice":
			kind = "instrument"
			if samplers[tag.Name] {
				kind = "sampler"
			}
			if kits[tag.Name] {
				kind = "kit"
			}
		case "reference.pattern":
			if clips[tag.Name] {
				kind = "clip"
			}
		case "reference.mixer":
			kind = "bus"
			if effects[tag.Name] {
				kind = "effect"
			}
		}
		line, column := positions.at(int(at))
		symbols = append(symbols, Symbol{Role: role, Kind: kind, Name: tag.Name, Position: notation.Position{Line: line, Column: column}})
	}
	return symbols, nil
}

// sourcePositions follows sorted byte offsets in one pass, counting lines
// and Unicode scalars from one. Stop before a split rune so the next
// token still starts at the correct position.
type sourcePositions struct {
	src                  []byte
	offset, line, column int
}

func (p *sourcePositions) at(offset int) (int, int) {
	offset = min(max(offset, 0), len(p.src))
	if offset < p.offset {
		p.offset, p.line, p.column = 0, 0, 0
	}
	for p.offset < offset {
		r := p.src[p.offset]
		width := 1
		if r >= utf8.RuneSelf {
			_, width = utf8.DecodeRune(p.src[p.offset:])
			if p.offset+width > offset {
				// Each byte of an incomplete UTF-8 prefix counts as one
				// replacement character in utf8.RuneCount.
				return p.line + 1, p.column + 1 + (offset - p.offset)
			}
		}
		p.offset += width
		if r == '\n' {
			p.line++
			p.column = 0
		} else {
			p.column++
		}
	}
	return p.line + 1, p.column + 1
}
