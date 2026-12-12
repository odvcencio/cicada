package lsp

import (
	"bytes"
	"regexp"
	"sort"
	"strings"

	gts "github.com/odvcencio/gotreesitter"

	"m31labs.dev/cicada/language"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

var identifier = regexp.MustCompile(`^[a-z_][a-z0-9_-]*$`)

func symbolAt(source []byte, at position) (language.Symbol, []language.Symbol, bool) {
	symbols, err := language.Symbols(source)
	if err != nil {
		return language.Symbol{}, nil, false
	}
	for _, symbol := range symbols {
		if symbol.Kind == "preset-target" {
			score, _ := notation.Parse(source)
			symbols = resolvePresetSymbols(symbols, score)
			break
		}
	}
	offset := byteOffset(source, at)
	for _, symbol := range symbols {
		start := scalarOffset(source, symbol.Position)
		if start <= offset && offset < start+len(symbol.Name) {
			return symbol, symbols, true
		}
	}
	return language.Symbol{}, symbols, false
}

func resolvePresetSymbols(symbols []language.Symbol, score *notation.Score) []language.Symbol {
	if score == nil {
		return symbols
	}
	for i, symbol := range symbols {
		if symbol.Kind != "preset-target" {
			continue
		}
		name := symbol.Name
		if first, rest, ok := strings.Cut(name, "."); ok {
			if namespace, found := score.LibraryAliases[first]; found {
				name = namespace + "." + rest
			}
		}
		kind, found := notation.PresetTarget(score, name)
		if !found {
			continue
		}
		symbols[i].Kind = "voice"
		if kind == "effect" {
			symbols[i].Kind = "effect"
		}
	}
	return symbols
}

type byteRange struct{ start, end int }

func localScope(source []byte, offset int) byteRange {
	root, walker, err := notation.ParseTree(source)
	if err != nil {
		return byteRange{}
	}
	for i := 0; i < root.NamedChildCount(); i++ {
		node := root.NamedChild(i)
		if (walker.Type(node) == "instrument_decl" || walker.Type(node) == "performance_pattern") && int(node.StartByte()) <= offset && offset < int(node.EndByte()) {
			return byteRange{int(node.StartByte()), int(node.EndByte())}
		}
	}
	return byteRange{}
}

func sameSymbol(source []byte, selected, candidate language.Symbol, scope byteRange) bool {
	if selected.Name != candidate.Name || symbolFamily(selected.Kind) != symbolFamily(candidate.Kind) {
		return false
	}
	if selected.Kind == "parameter" || selected.Kind == "binding" {
		at := scalarOffset(source, candidate.Position)
		return scope.end > scope.start && scope.start <= at && at < scope.end
	}
	return true
}

func symbolRegion(source []byte, symbol language.Symbol) region {
	start := scalarOffset(source, symbol.Position)
	return region{Start: utf16Position(source, start), End: utf16Position(source, start+len(symbol.Name))}
}

func definition(uri string, source []byte, at position) any {
	if match, ok := parameterPathAt(source, byteOffset(source, at)); ok {
		return parameterPathDefinition(uri, source, match)
	}
	selected, symbols, ok := symbolAt(source, at)
	if !ok {
		return nil
	}
	scope := localScope(source, scalarOffset(source, selected.Position))
	for _, symbol := range symbols {
		if symbol.Role == "definition" && sameSymbol(source, selected, symbol, scope) {
			return map[string]any{"uri": uri, "range": symbolRegion(source, symbol)}
		}
	}
	return nil
}

type replacement struct {
	start, end int
	text       string
}

// rename returns the legacy unversioned WorkspaceEdit for one file. It is
// kept for callers that have no server (and therefore no document versions
// or client capability) to report against; the server path uses renameEdits
// and renameWorkspaceEdit.
func rename(uri string, source []byte, at position, newName string) any {
	edits, ok := renameEdits(uri, source, at, newName)
	if !ok {
		return nil
	}
	return map[string]any{"changes": map[string]any{uri: edits}}
}

func renameEdits(uri string, source []byte, at position, newName string) ([]map[string]any, bool) {
	if !identifier.MatchString(newName) {
		return nil, false
	}
	selected, symbols, ok := symbolAt(source, at)
	if !ok {
		if match, found := parameterPathAt(source, byteOffset(source, at)); found {
			owner, _, _ := strings.Cut(match.path, ".")
			for _, symbol := range symbols {
				if symbol.Role == "definition" && (symbol.Kind == "track" || symbol.Kind == "effect" || symbol.Kind == "bus") && symbol.Name == owner {
					selected, ok = symbol, true
					break
				}
			}
		}
	}
	if !ok || selected.Name == newName {
		return nil, false
	}
	scope := localScope(source, scalarOffset(source, selected.Position))
	var edits []map[string]any
	var replacements []replacement
	for _, symbol := range symbols {
		if !sameSymbol(source, selected, symbol, scope) {
			continue
		}
		start := scalarOffset(source, symbol.Position)
		edits = append(edits, map[string]any{"range": symbolRegion(source, symbol), "newText": newName})
		replacements = append(replacements, replacement{start, start + len(symbol.Name), newName})
	}
	if selected.Kind == "track" {
		root, walker, err := notation.ParseTree(source)
		if err != nil {
			return nil, false
		}
		var visit func(*gts.Node)
		visit = func(node *gts.Node) {
			if walker.Type(node) == "parameter_path" {
				path := pathRegion{path: walker.Text(node), start: int(node.StartByte()), end: int(node.EndByte())}
				if start, end, found := pathOwnerPrefix(path, selected.Name); found {
					edits = append(edits, map[string]any{"range": region{Start: utf16Position(source, start), End: utf16Position(source, end)}, "newText": newName})
					replacements = append(replacements, replacement{start: start, end: end, text: newName})
				}
			}
			for i := 0; i < node.ChildCount(); i++ {
				visit(node.Child(i))
			}
		}
		visit(root)
	} else if selected.Kind == "effect" || selected.Kind == "bus" {
		root, walker, err := notation.ParseTree(source)
		if err != nil {
			return nil, false
		}
		var visit func(*gts.Node)
		visit = func(node *gts.Node) {
			if walker.Type(node) == "parameter_path" {
				path := pathRegion{path: walker.Text(node), start: int(node.StartByte()), end: int(node.EndByte())}
				if start, end, found := pathOwnerPrefix(path, selected.Name); found {
					edits = append(edits, map[string]any{"range": region{Start: utf16Position(source, start), End: utf16Position(source, end)}, "newText": newName})
					replacements = append(replacements, replacement{start: start, end: end, text: newName})
				}
			}
			for i := 0; i < node.ChildCount(); i++ {
				visit(node.Child(i))
			}
		}
		visit(root)
	}
	edits, replacements = nameUseEdits(source, selected.Kind, selected.Name, newName, edits, replacements)
	if len(edits) == 0 {
		return nil, false
	}
	sort.Slice(replacements, func(i, j int) bool { return replacements[i].start > replacements[j].start })
	changed := bytes.Clone(source)
	for _, edit := range replacements {
		changed = append(append(bytes.Clone(changed[:edit.start]), edit.text...), changed[edit.end:]...)
	}
	score, diagnostics := notation.Parse(changed)
	if score == nil || hasErrors(diagnostics) {
		return nil, false
	}
	if p, extra := project.FromScore(score); p == nil || hasErrors(extra) {
		return nil, false
	}
	return edits, true
}

// nameUseEdits adds, for a track, a pattern or a scene, the references the
// shared finder (notation.NameUses, which the edit intents use too) knows
// and the symbols query does not tag: MIDI track and launch mappings, live
// layers, envelope sources and compressor sidechains, quoted or not.
func nameUseEdits(source []byte, kind, name, newName string, edits []map[string]any, replacements []replacement) ([]map[string]any, []replacement) {
	family := map[string]string{"track": "track", "pattern": "pattern", "clip": "pattern", "scene": "scene"}[kind]
	if family == "" {
		return edits, replacements
	}
	uses, err := notation.NameUses(source)
	if err != nil {
		return edits, replacements
	}
	taken := make(map[int]bool, len(replacements))
	for _, r := range replacements {
		taken[r.start] = true
	}
	for _, use := range notation.UsesOf(uses, family, name) {
		if taken[use.Start] {
			continue
		}
		taken[use.Start] = true
		edits = append(edits, map[string]any{"range": region{Start: utf16Position(source, use.Start), End: utf16Position(source, use.End)}, "newText": newName})
		replacements = append(replacements, replacement{use.Start, use.End, newName})
	}
	return edits, replacements
}
