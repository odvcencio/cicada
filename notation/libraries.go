package notation

import (
	"strconv"
	"strings"

	gts "github.com/odvcencio/gotreesitter"
)

type Import struct {
	Path     string
	Position Position
}
type Origin struct {
	Library  string
	Position Position
}

// ReadImports inspects source without requiring a complete song or resolving
// declarations. Imports are collected across a scope before lowering it.
func ReadImports(file SourceFile) []Import {
	tree, walker, _ := ParseSyntaxTree(file.Source)
	defer tree.Release()
	root := tree.RootNode()
	if root == nil || walker == nil {
		return nil
	}
	w := &loweringWalker{Walker: walker, file: file.Path}
	var imports []Import
	for i := 0; i < root.NamedChildCount(); i++ {
		node := root.NamedChild(i)
		if w.Type(node) == "import_decl" {
			value, _ := strconv.Unquote(w.Text(w.Field(node, "path")))
			imports = append(imports, Import{Path: value, Position: w.position(node)})
		}
	}
	return imports
}

// SourceEdition reads the optional edition marker of a loose score.
func SourceEdition(file SourceFile) int {
	tree, w, _ := ParseSyntaxTree(file.Source)
	defer tree.Release()
	root := tree.RootNode()
	if root != nil && w != nil {
		for i := 0; i < root.NamedChildCount(); i++ {
			n := root.NamedChild(i)
			if w.Type(n) == "integer" {
				value, _ := strconv.Atoi(w.Text(n))
				return value
			}
		}
	}
	return 1
}

// CheckLibrary rejects score-only declarations and asset paths outside audio/.
func CheckLibrary(file SourceFile) []Diagnostic {
	tree, walker, err := ParseSyntaxTree(file.Source)
	defer tree.Release()
	root := tree.RootNode()
	if err != nil {
		d := syntaxDiagnostic(root, walker, err, file.Source)
		d.Position.File = file.Path
		return []Diagnostic{d}
	}
	w := &loweringWalker{Walker: walker, file: file.Path}
	var ds []Diagnostic
	for i := 0; i < root.NamedChildCount(); i++ {
		n := root.NamedChild(i)
		kind := w.Type(n)
		switch kind {
		case "integer", "comment", "import_decl", "instrument_decl", "preset_decl", "kit_decl", "fx_decl", "phrase_decl", "acid_pattern", "note_pattern", "drum_pattern", "performance_pattern", "sampler_decl", "asset_decl":
		default:
			ds = append(ds, Diagnostic{Code: "CICADA-LIB-DECL", Severity: "error", Message: strings.TrimSuffix(kind, "_decl") + " cannot be declared in a library", Position: w.position(n)})
		}
		if kind == "asset_decl" {
			value, _ := strconv.Unquote(w.Text(w.Field(n, "path")))
			if !ValidAssetPath(value) || !strings.HasPrefix(value, "audio/") {
				ds = append(ds, Diagnostic{Code: "CICADA-ASSET-PATH", Severity: "error", Message: "library assets must live under audio/", Position: w.position(n)})
			}
		}
		if name := w.Field(n, "name"); name != nil && kind != "preset_decl" && strings.Contains(w.Text(name), ".") {
			ds = append(ds, Diagnostic{Code: "CICADA-LIB-DECL", Severity: "error", Message: "library declaration names must be unqualified", Position: w.position(name)})
		}
	}
	return ds
}

func (w *loweringWalker) declaration(n *gts.Node) string {
	return w.declarationText(n, w.Text(n))
}

func (w *loweringWalker) declarationText(n *gts.Node, raw string) string {
	name := strings.Join(strings.Fields(raw), "")
	if w.library != "" {
		name = strings.ReplaceAll(w.library, "/", ".") + "." + name
	}
	if w.origins != nil && w.library != "" {
		w.origins[name] = Origin{Library: w.library, Position: w.position(n)}
	}
	return name
}

func (w *loweringWalker) reference(n *gts.Node) string {
	if n == nil {
		return ""
	}
	return w.referenceText(w.Text(n), w.position(n))
}
func (w *loweringWalker) referenceText(name string, position Position) string {
	name = strings.Join(strings.Fields(name), "")
	if w.declarations[name] {
		if w.library != "" {
			return strings.ReplaceAll(w.library, "/", ".") + "." + name
		}
		return name
	}
	first, rest, qualified := strings.Cut(name, ".")
	if qualified && first == "builtin" {
		return name
	}
	if qualified {
		if namespace, found := w.bindings[first]; found {
			if strings.Contains(rest, ".") && !w.libraryDeclarations[namespace][rest] {
				*w.diagnostics = append(*w.diagnostics, Diagnostic{Code: "CICADA-LIB-REFERENCE", Severity: "error", Message: "import references must name a declaration directly owned by the bound library: " + name, Position: position})
				return name
			}
			if strings.HasPrefix(rest, "_") {
				*w.diagnostics = append(*w.diagnostics, Diagnostic{Code: "CICADA-LIB-PRIVATE", Severity: "error", Message: "library declaration " + name + " is private", Position: position})
			}
			return namespace + "." + rest
		}
		if w.library != "" && w.declarations[first] {
			return w.referenceText(first, position) + "." + rest
		}
		// model.<piece> names an engine modeled kit piece, which no import supplies,
		// so it resolves in every scope. An import bound to model still owns the name.
		if first == "model" {
			return name
		}
		// Flattened source may contain fully qualified declarations. Only sources
		// loaded with an import scope require explicit import bindings.
		if w.bindings != nil {
			*w.diagnostics = append(*w.diagnostics, Diagnostic{Code: "CICADA-LIB-REFERENCE", Severity: "error", Message: "no import binds namespace " + first, Position: position})
		}
		return name
	}
	if w.library != "" {
		if w.declarations[name] {
			return strings.ReplaceAll(w.library, "/", ".") + "." + name
		}
		switch name {
		case "acid", "drums", "piano", "wavetable", "granular", "audio", "off", "keep", "music", "sfx", "master":
			return name
		}
		return strings.ReplaceAll(w.library, "/", ".") + "." + name
	}
	return name
}

// DeclarationNames collects a scope's global names before references are read.
func DeclarationNames(files []SourceFile) map[string]bool {
	names := map[string]bool{}
	for _, file := range files {
		tree, w, _ := ParseSyntaxTree(file.Source)
		if root := tree.RootNode(); root != nil && w != nil {
			for i := 0; i < root.NamedChildCount(); i++ {
				if name := w.Field(root.NamedChild(i), "name"); name != nil {
					names[w.Text(name)] = true
				}
			}
		}
		tree.Release()
	}
	return names
}

// SourceSymbols reads the names and imports authored in one file. Editors use
// both sets to reserve names, so they can share a single syntax tree.
func SourceSymbols(file SourceFile) (map[string]bool, []Import) {
	names := make(map[string]bool)
	tree, walker, _ := ParseSyntaxTree(file.Source)
	if tree == nil {
		return names, nil
	}
	defer tree.Release()
	root := tree.RootNode()
	if root == nil || walker == nil {
		return names, nil
	}
	w := &loweringWalker{Walker: walker, file: file.Path}
	var imports []Import
	for i := 0; i < root.NamedChildCount(); i++ {
		node := root.NamedChild(i)
		if name := w.Field(node, "name"); name != nil {
			names[w.Text(name)] = true
		}
		if w.Type(node) == "import_decl" {
			value, _ := strconv.Unquote(w.Text(w.Field(node, "path")))
			imports = append(imports, Import{Path: value, Position: w.position(node)})
		}
	}
	return names, imports
}
