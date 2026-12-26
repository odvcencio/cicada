package notation

import (
	"bytes"
	_ "embed"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/taproot/walk"
	"m31labs.dev/cicada/internal/applycount"
	"m31labs.dev/cicada/kernel/expression"
	"m31labs.dev/cicada/kernel/seq"
)

// cicada.bin is generated from the grammargen DSL in language/grammar.
//
//go:generate go run ../cmd/cicada-grammar -bin cicada.bin
//go:embed cicada.bin
var grammarBlob []byte

// Language returns the Cicada grammar loaded from the generated parser blob.
func Language() (*gts.Language, error) {
	return walk.LanguageFromBlob("cicada", grammarBlob)
}

var syntaxParsers = sync.OnceValues(func() (*gts.ParserPool, error) {
	lang, err := Language()
	if err != nil {
		return nil, fmt.Errorf("load language %q: %w", "cicada", err)
	}
	return gts.NewParserPool(lang), nil
})

// ParseSyntaxTree returns the lossless syntax tree and its walker. Call
// tree.Release after inspecting the tree, including on a syntax error with
// a partial tree. Keep src unchanged until then. Nodes must not be used
// after release. Use ParseTree for nodes that escape the caller.
func ParseSyntaxTree(src []byte) (*gts.Tree, *walk.Walker, error) {
	parsers, err := syntaxParsers()
	if err != nil {
		return nil, nil, err
	}
	if applycount.Enabled {
		applycount.SyntaxParse(len(src))
	}
	tree, err := parsers.Parse(src)
	if err != nil {
		return nil, nil, fmt.Errorf("parse: %w", err)
	}
	root := tree.RootNode()
	w := walk.NewWalker(parsers.Language(), src)
	if root.HasError() {
		return tree, w, w.SyntaxError(root)
	}
	return tree, w, nil
}

// ParseTree returns the lossless gotreesitter CST for editor and query tools.
// It returns a partial tree alongside syntax errors where possible.
func ParseTree(src []byte) (*gts.Node, *walk.Walker, error) {
	tree, w, err := ParseSyntaxTree(src)
	return tree.RootNode(), w, err
}

// Parse lowers the CST to a typed score and then validates musical references.
func Parse(src []byte) (*Score, []Diagnostic) {
	return parseEdition(src, 0)
}

// ParseEdition parses a score using the edition inherited from its project
// manifest. An explicit source header must match that edition.
func ParseEdition(src []byte, edition int) (*Score, []Diagnostic) {
	if edition != 1 && edition != 2 {
		return nil, []Diagnostic{{Code: "CICADA-VERSION", Severity: "error", Message: "only cicada 1 and 2 are supported", Position: Position{Line: 1, Column: 1}}}
	}
	return parseEdition(src, edition)
}

// ParseSource parses a named loose file, resolving its optional source header.
func ParseSource(file SourceFile) (*Score, []Diagnostic) {
	return parseFiles([]SourceFile{file}, 0)
}

// SourceFile keeps a source's identity and exact bytes for project tooling.
type SourceFile struct {
	Path         string
	Source       []byte
	Library      string
	Bindings     map[string]string
	Root         string
	Edition      int
	Declarations map[string]bool
}

// ParseFiles lowers files in the supplied order into one score. References and
// phrase expansion run only after every declaration has been loaded.
func ParseFiles(files []SourceFile, edition int) (*Score, []Diagnostic) {
	if edition != 1 && edition != 2 {
		return nil, []Diagnostic{{Code: "CICADA-VERSION", Severity: "error", Message: "only cicada 1 and 2 are supported", Position: Position{Line: 1, Column: 1}}}
	}
	return parseFiles(files, edition)
}

func parseEdition(src []byte, edition int) (*Score, []Diagnostic) {
	return parseFiles([]SourceFile{{Source: src}}, edition)
}

type loweringWalker struct {
	*walk.Walker
	file                string
	library             string
	edition             int
	bindings            map[string]string
	origins             map[string]Origin
	diagnostics         *[]Diagnostic
	declarations        map[string]bool
	libraryDeclarations map[string]map[string]bool
}

func (w *loweringWalker) position(n *gts.Node) Position {
	p := pos(w.Walker, n)
	p.File = w.file
	return p
}

// Parsed is one parse of a project's files: the score and diagnostics
// ParseFiles returns, and what a compile of the same score would otherwise
// compute again. Its slices and the score belong to the caller; the parse
// keeps no reference to them.
type Parsed struct {
	Score       *Score
	Diagnostics []Diagnostic
	// Validated reports that the parse reached Validate; Validation is what
	// Validate(Score) returned then, before the parse added file paths to its
	// diagnostics. A compile of Score may use it in place of calling Validate
	// again only while Score is unchanged.
	Validated  bool
	Validation []Diagnostic
	// Outlines holds, for each file the parse read, in order, what
	// DeclarationNames and ReadImports would read from it. It is nil when a
	// file failed to parse.
	Outlines []Outline
}

// Outline is what one file declares at its top level: the text of each
// declaration's name, as DeclarationNames reads it, and the path of each
// import, as ReadImports reads it.
type Outline struct {
	Path    string
	Names   []string
	Imports []string
}

// ParseFilesDetailed is ParseFiles, also returning what the parse saw
// (Parsed). It parses each file once.
func ParseFilesDetailed(files []SourceFile, edition int) Parsed {
	if edition != 1 && edition != 2 {
		score, diagnostics := ParseFiles(files, edition)
		return Parsed{Score: score, Diagnostics: diagnostics}
	}
	return parseFilesDetailed(files, edition)
}

// ParseSourceDetailed is ParseSource, also returning what the parse saw.
func ParseSourceDetailed(file SourceFile) Parsed {
	return parseFilesDetailed([]SourceFile{file}, 0)
}

func parseFiles(files []SourceFile, edition int) (*Score, []Diagnostic) {
	parsed := parseFilesDetailed(files, edition)
	return parsed.Score, parsed.Diagnostics
}

func parseFilesDetailed(files []SourceFile, edition int) (parsed Parsed) {
	outlines := make([]Outline, 0, len(files))
	requestedEdition := edition
	if edition == 0 {
		edition = 1
	}
	s := &Score{Position: Position{Line: 1, Column: 1}, Version: edition, TempoMilli: 130_000, KeyRoot: "a", Scale: "minor"}
	if len(files) > 0 {
		s.Position.File = files[0].Path
	}
	var diagnostics []Diagnostic
	s.Origins = map[string]Origin{}
	if len(files) > 0 {
		s.LibraryAliases = files[0].Bindings
	}
	syntaxFailed := false
	seenDeclarations := map[string]Position{}
	seenNames := map[string]Position{}
	duplicateLocations := map[Position]Position{}
	// Collect names owned by each library before resolving any import reference.
	libraryFiles := map[string][]SourceFile{}
	for _, file := range files {
		if file.Library != "" {
			libraryFiles[file.Library] = append(libraryFiles[file.Library], file)
		}
	}
	libraryDeclarations := map[string]map[string]bool{}
	for library, sources := range libraryFiles {
		libraryDeclarations[strings.ReplaceAll(library, "/", ".")] = DeclarationNames(sources)
	}
	for _, file := range files {
		tree, walker, err := ParseSyntaxTree(file.Source)
		root := tree.RootNode()
		if err != nil {
			syntaxFailed = true
			d := syntaxDiagnostic(root, walker, err, file.Source)
			d.Position.File = file.Path
			diagnostics = append(diagnostics, d)
			tree.Release()
			continue
		}
		w := &loweringWalker{Walker: walker, file: file.Path, library: file.Library, edition: file.Edition, bindings: file.Bindings, origins: s.Origins, diagnostics: &diagnostics, declarations: file.Declarations, libraryDeclarations: libraryDeclarations}
		if w.declarations == nil && (file.Library != "" || file.Bindings != nil) {
			w.declarations = DeclarationNames(files)
		}
		headerEdition := 0
		outline := Outline{Path: file.Path}
		for i := range root.ChildCount() {
			n := root.Child(i)
			if !n.IsNamed() {
				continue
			}
			kind := w.Type(n)
			if applycount.Enabled && kind != "comment" && kind != "integer" {
				applycount.ItemsLowered(1)
			}
			// The same reads as DeclarationNames and ReadImports.
			if name := w.Field(n, "name"); name != nil {
				outline.Names = append(outline.Names, w.Text(name))
			}
			if kind == "import_decl" {
				value, _ := strconv.Unquote(w.Text(w.Field(n, "path")))
				outline.Imports = append(outline.Imports, value)
			}
			switch kind {
			case "title_decl", "tempo_decl", "key_decl", "seed_decl", "song_decl", "master_decl", "live_decl", "midi_decl", "arrange_decl", "meter_decl":
				if first, exists := seenDeclarations[kind]; exists {
					diagnostics = append(diagnostics, Diagnostic{
						Code: "CICADA-DUPLICATE", Severity: "error",
						Message:  "duplicate " + strings.TrimSuffix(kind, "_decl") + " declaration",
						Position: w.position(n), Related: first,
					})
				} else {
					seenDeclarations[kind] = w.position(n)
				}
			}

			if name := w.Field(n, "name"); name != nil {
				namespace := kind
				switch kind {
				case "acid_pattern", "note_pattern", "drum_pattern", "performance_pattern", "clip_decl":
					namespace = "pattern"
				case "instrument_decl", "kit_decl", "sampler_decl", "preset_decl":
					namespace = "voice"
				case "track_decl", "fx_decl", "bus_decl":
					namespace = "mixer"
				case "lfo_decl", "envelope_decl", "sway_decl", "contour_decl":
					namespace = "modulator"
				}
				key := namespace + ":" + w.declaration(name)
				if first, exists := seenNames[key]; exists {
					duplicateLocations[w.position(n)] = first
					if first.File != file.Path {
						diagnostics = append(diagnostics, Diagnostic{Code: "CICADA-DUPLICATE", Severity: "error", Message: "duplicate declaration " + w.Text(name), Position: w.position(n), Related: first})
					}
				} else {
					seenNames[key] = w.position(n)
				}
			}
			switch kind {
			case "import_decl":
				if file.Bindings == nil {
					diagnostics = append(diagnostics, Diagnostic{Code: "CICADA-LIB-IMPORT", Severity: "error", Message: "imports require the project source loader", Position: w.position(n)})
				}
			case "integer":
				headerEdition, _ = strconv.Atoi(w.Text(n))
				if requestedEdition == 0 && file.Library == "" {
					s.Version = headerEdition
				}
			case "title_decl":
				v := childText(w, n, "string")
				s.TitlePosition = w.position(n)
				var unquoteErr error
				s.Title, unquoteErr = strconv.Unquote(v)
				if unquoteErr != nil {
					diagnostics = append(diagnostics, Diagnostic{
						Code: "CICADA-SYNTAX", Severity: "error",
						Message: "invalid title string", Position: s.TitlePosition,
					})
				}
			case "tempo_decl":
				value := childText(w, n, "number")
				s.TempoMilli = parseMilli(value)
				s.TempoPosition = w.position(n)
			case "meter_decl":
				m, code, message := ParseMeter(w.Text(w.Field(n, "meter")), w.Text(w.Field(n, "groups")))
				if code != "" {
					diagnostics = append(diagnostics, Diagnostic{Code: code, Severity: "error", Message: message, Position: w.position(n)})
				} else if s.Meter == nil {
					m.Position = w.position(n)
					s.Meter = &m
				}
			case "key_decl":
				s.KeyRoot = childText(w, n, "key_root")
				s.KeyPosition = w.position(n)
				s.Scale = childText(w, n, "identifier")
			case "seed_decl":
				seed := w.ChildByType(n, "integer")
				s.SeedLiteral = w.Text(seed)
				s.SeedPosition = w.position(seed)
				s.Seed, _ = strconv.ParseUint(s.SeedLiteral, 10, 64)
			case "asset_decl":
				path, _ := strconv.Unquote(w.Text(w.Field(n, "path")))
				s.Assets = append(s.Assets, Asset{Root: file.Root, Name: w.declaration(w.Field(n, "name")), Path: path, Params: audioParams(w, n), Position: w.position(n)})
			case "clip_decl":
				s.Clips = append(s.Clips, Clip{Name: w.declaration(w.Field(n, "name")), Asset: w.reference(w.Field(n, "asset")), Params: audioParams(w, n), Position: w.position(n)})
			case "sampler_decl":
				s.Samplers = append(s.Samplers, Sampler{Name: w.declaration(w.Field(n, "name")), Params: audioParams(w, n), Position: w.position(n)})
			case "instrument_decl":
				s.Instruments = append(s.Instruments, parseInstrument(w, n))
			case "preset_decl":
				s.Presets = append(s.Presets, parsePreset(w, n))
			case "kit_decl":
				s.Kits = append(s.Kits, parseKit(w, n))
			case "live_decl":
				if s.Live != nil {
					diagnostics = append(diagnostics, Diagnostic{Code: "CICADA-LIVE-BLOCK", Severity: "error", Message: "only one live block is allowed", Position: w.position(n)})
				} else {
					s.Live, diagnostics = parseLive(w, n, diagnostics)
				}
			case "midi_decl":
				if s.MIDI == nil {
					s.MIDI = parseMIDI(w, n)
				}
			case "track_decl":
				if s.Live != nil {
					diagnostics = append(diagnostics, Diagnostic{Code: "CICADA-LIVE-BLOCK", Severity: "error", Message: "live block must appear after all tracks", Position: w.position(n)})
				}
				s.Tracks = append(s.Tracks, parseTrack(w, n))
			case "bus_decl":
				s.Buses = append(s.Buses, parseBus(w, n))
			case "master_decl":
				s.HasMaster = true
				s.Master = parseMixBlock(w, n)
			case "export_decl":
				s.Exports = append(s.Exports, parseExport(w, n))
			case "phrase_decl":
				s.Phrases = append(s.Phrases, parsePhrase(w, n))
			case "acid_pattern", "note_pattern", "drum_pattern", "performance_pattern":
				s.Patterns = append(s.Patterns, parsePattern(w, n))
			case "automate_decl":
				lane := Automation{Path: w.parameterPath(w.Text(w.Field(n, "path")), w.position(n)), Position: w.position(n)}
				for j := 0; j < n.NamedChildCount(); j++ {
					point := n.NamedChild(j)
					if w.Type(point) == "automation_point" {
						lane.Points = append(lane.Points, AutomationPoint{At: w.Text(w.Field(point, "at")), Value: w.Text(w.Field(point, "value")), Shape: w.Text(w.Field(point, "shape")), Curve: w.Text(w.Field(point, "curve")), Position: w.position(point)})
					} else if w.Type(point) == "automation_recall" {
						lane.Recalls = append(lane.Recalls, AutomationRecall{At: w.Text(w.Field(point, "at")), Position: w.position(point)})
					}
				}
				s.Automation = append(s.Automation, lane)
			case "scene_decl":
				s.Scenes = append(s.Scenes, parseScene(w, n))
			case "arrange_decl":
				s.Arrange = parseArrangement(w, n)
			case "song_decl":
				s.SongPosition = w.position(n)
				for j := 0; j < n.NamedChildCount(); j++ {
					entry := n.NamedChild(j)
					if w.Type(entry) == "song_entry" {
						s.Song = append(s.Song, parseSongEntry(w, entry))
					}
				}
			case "fx_decl":
				s.Effects = append(s.Effects, parseEffect(w, n))
			case "lfo_decl", "envelope_decl", "sway_decl", "contour_decl":
				s.Modulators = append(s.Modulators, parseModulator(w, n, strings.TrimSuffix(kind, "_decl")))
			case "mod_decl":
				s.Routes = append(s.Routes, parseRoute(w, n))
			}
		}
		expectedEdition := requestedEdition
		if file.Edition != 0 {
			expectedEdition = file.Edition
		}
		if headerEdition != 0 && expectedEdition != 0 && headerEdition != expectedEdition {
			diagnostics = append(diagnostics, Diagnostic{
				Code: "CICADA-VERSION", Severity: "error", Message: "source header does not match the project edition",
				Position: Position{File: file.Path, Line: 1, Column: 1},
			})
		}
		outlines = append(outlines, outline)
		tree.Release()
	}
	if syntaxFailed {
		return Parsed{Diagnostics: diagnostics}
	}
	resolveMeter(s)
	s.Assets, s.Clips, s.Samplers, _ = resolveAudio(s)
	resolveArrangementTicks(s)
	diagnostics = append(diagnostics, expandPhrases(s)...)
	validation := Validate(s)
	diagnostics = append(diagnostics, validation...)
	// diagnostics holds copies, so the loop below leaves validation as
	// Validate returned it.
	parsed = Parsed{Score: s, Validated: true, Validation: validation, Outlines: outlines}

	if len(files) > 0 {
		for i := range diagnostics {
			if diagnostics[i].Code == "CICADA-DUPLICATE" {
				if first, ok := duplicateLocations[diagnostics[i].Position]; ok {
					diagnostics[i].Related = first
				}
			}
			if diagnostics[i].Position.File == "" {
				diagnostics[i].Position.File = files[0].Path
			}
		}
	}
	parsed.Diagnostics = diagnostics
	return parsed
}

func parseTrack(w *loweringWalker, n *gts.Node) Track {
	t := Track{Name: w.declaration(w.Field(n, "name")), Kind: w.reference(w.Field(n, "kind")), Position: w.position(n)}
	for i := 0; i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		if w.Type(c) == "chain_decl" {
			if t.Chain != nil {
				*w.diagnostics = append(*w.diagnostics, Diagnostic{Code: "CICADA-DUPLICATE", Severity: "error", Message: "duplicate track chain", Position: w.position(c)})
			}
			t.Chain = []StepToken{}
			for j := 0; j < c.NamedChildCount(); j++ {
				name := c.NamedChild(j)
				if w.Type(name) == "identifier" || w.Type(name) == "qualified_name" {
					t.Chain = append(t.Chain, StepToken{Text: w.reference(name), Position: w.position(name)})
				}
			}
		}
		if w.Type(c) == "mix_setting" {
			t.Params = append(t.Params, parseMixSetting(w, c))
		}
	}
	return t
}

func parseKit(w *loweringWalker, n *gts.Node) Kit {
	k := Kit{Name: w.declaration(w.Field(n, "name")), Position: w.position(n)}
	for i := 0; i < n.NamedChildCount(); i++ {
		binding := n.NamedChild(i)
		if w.Type(binding) != "kit_binding" {
			continue
		}
		k.Bindings = append(k.Bindings, KitBinding{
			Lane: w.Text(w.Field(binding, "lane")), Target: w.kitTarget(w.Field(binding, "target")), Position: w.position(binding),
		})
	}
	return k
}

func (w *loweringWalker) kitTarget(target *gts.Node) string {
	name := strings.Join(strings.Fields(w.Text(target)), "")
	owner, pitch, dotted := cutLast(name, ".")
	if dotted && w.declarations[owner] && w.bindings[owner] == "" && !w.declarations[name] {
		if _, ok := ParseSamplerPitch(pitch); ok {
			// In shells.c2 the sampler is the declaration and c2 is a note.
			// Adding an unrelated library must not turn shells into an alias.
			return w.referenceText(owner, w.position(target)) + "." + pitch
		}
	}
	return w.reference(target)
}

func isBuiltinEffectKind(kind string) bool {
	switch kind {
	case "drive", "delay", "reverb", "comp", "eq", "transient", "width", "limiter", "convolution", "deesser", "ampcab", "chorus", "tape", "multiband", "phaser", "gate", "bitcrush", "clipper":
		return true
	}
	return false
}

func parseEffect(w *loweringWalker, n *gts.Node) Effect {
	e := Effect{Name: w.declaration(w.Field(n, "name")), Kind: w.reference(w.Field(n, "kind")), Position: w.position(n)}
	if kindNode := w.Field(n, "kind"); kindNode != nil {
		rawKind := w.Text(kindNode)
		if !strings.Contains(rawKind, ".") && isBuiltinEffectKind(rawKind) {
			e.Kind = rawKind
		}
	}
	if e.Kind == "" { // edition-1 shorthand: fx delay { ... }
		e.Kind = w.Text(w.Field(n, "name"))
		// An edition-1 library exports a named effect after scoping. Keep its
		// original kind without applying the importing score's syntax edition.
		e.Legacy = w.library == "" || w.edition != 1
	}
	for i := 0; i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		if w.Type(c) == "param_decl" {
			e.Params = append(e.Params, parseParam(w, c))
		}
	}
	return e
}

func parseBus(w *loweringWalker, n *gts.Node) Bus {
	b := Bus{Name: w.declaration(w.Field(n, "name")), Position: w.position(n)}
	for i := 0; i < n.NamedChildCount(); i++ {
		if w.Type(n.NamedChild(i)) == "mix_setting" {
			b.Params = append(b.Params, parseMixSetting(w, n.NamedChild(i)))
		}
	}
	return b
}

func parseMixBlock(w *loweringWalker, n *gts.Node) []Param {
	var params []Param
	for i := 0; i < n.NamedChildCount(); i++ {
		if w.Type(n.NamedChild(i)) == "mix_setting" {
			params = append(params, parseMixSetting(w, n.NamedChild(i)))
		}
	}
	return params
}

func parseExport(w *loweringWalker, n *gts.Node) Export {
	e := Export{Name: w.declaration(w.Field(n, "name")), Position: w.position(n)}
	for i := 0; i < n.NamedChildCount(); i++ {
		if w.Type(n.NamedChild(i)) == "param_decl" {
			e.Params = append(e.Params, parseParam(w, n.NamedChild(i)))
		}
	}
	return e
}

func parseMixSetting(w *loweringWalker, n *gts.Node) Param {
	for i := 0; i < n.NamedChildCount(); i++ {
		child := n.NamedChild(i)
		switch w.Type(child) {
		case "send_decl":
			level := w.Field(child, "level")
			return Param{Name: "send", Target: w.reference(w.Field(child, "to")), Value: w.Text(level),
				Pre: w.Field(child, "tap") != nil, Position: w.position(child), ValuePosition: w.position(level)}
		case "param_decl":
			return parseParam(w, child)
		}
	}
	return Param{Position: w.position(n)}
}

func parseInstrument(w *loweringWalker, n *gts.Node) Instrument {
	inst := Instrument{Name: w.declaration(w.Field(n, "name")), Octave: 2, Position: w.position(n)}
	for i := 0; i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		switch w.Type(c) {
		case "instrument_octave":
			var err error
			inst.Octave, err = strconv.Atoi(w.Text(w.Field(c, "value")))
			if err != nil {
				inst.Octave = -1
			}
			inst.OctaveSet = true
			inst.OctavePosition = w.position(c)
		case "instrument_param":
			inst.Params = append(inst.Params, InstrumentParam{
				Name: w.Text(w.Field(c, "name")), Unit: w.Text(w.Field(c, "unit")),
				Default: w.Text(w.Field(c, "default")), Position: w.position(c),
			})
		case "instrument_glide":
			value := w.Field(c, "value")
			inst.Glide = append(inst.Glide, Param{Name: "glide", Value: w.Text(value), Position: w.position(c), ValuePosition: w.position(value)})
		case "instrument_vibrato":
			value := w.Field(c, "value")
			inst.Vibrato = append(inst.Vibrato, Param{Name: w.Text(w.Field(c, "name")), Value: w.Text(value), Position: w.position(c), ValuePosition: w.position(value)})
		case "voice_decl":
			inst.Mode = w.Text(w.Field(c, "mode"))
			for j := 0; j < c.NamedChildCount(); j++ {
				stmt := c.NamedChild(j)
				switch w.Type(stmt) {
				case "let_stmt":
					inst.Lets = append(inst.Lets, Let{
						Name:  w.Text(w.Field(stmt, "name")),
						Value: parseExpr(w, w.Field(stmt, "value")), Position: w.position(stmt),
					})
				case "out_stmt":
					inst.Output = parseExpr(w, w.Field(stmt, "value"))
				}
			}
		}
	}
	return inst
}

func parseExpr(w *loweringWalker, n *gts.Node) *Expr {
	if n == nil {
		return nil
	}
	e := &Expr{Position: w.position(n)}
	if left, right := w.Field(n, "left"), w.Field(n, "right"); left != nil && right != nil {
		e.Kind = "binary"
		e.Left, e.Right = parseExpr(w, left), parseExpr(w, right)
		e.Text = strings.TrimSpace(string(w.Src[left.EndByte():right.StartByte()]))
		return e
	}
	for i := 0; i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		switch w.Type(c) {
		case "call_expr":
			e.Kind, e.Text = "call", w.Text(w.Field(c, "function"))
			for j := 0; j < c.NamedChildCount(); j++ {
				arg := c.NamedChild(j)
				if w.Type(arg) == "expression" {
					e.Args = append(e.Args, parseExpr(w, arg))
				}
			}
			return e
		case "number":
			e.Kind, e.Text = "number", w.Text(c)
			return e
		case "identifier":
			e.Kind, e.Text = "name", w.Text(c)
			return e
		case "expression":
			return parseExpr(w, c) // parenthesized expression
		}
	}
	return e
}

func parseParam(w *loweringWalker, n *gts.Node) Param {
	value := w.Field(n, "value")
	var text string
	valPos := w.position(n)
	if value != nil {
		text = strings.Join(strings.Fields(w.Text(value)), " ")
		valPos = w.position(value)
	} else if _, rhs, ok := strings.Cut(w.Text(n), "="); ok {
		text = strings.Join(strings.Fields(rhs), " ")
	}
	name := w.Text(w.Field(n, "name"))
	if name == "asset" || name == "insert" || name == "out" || name == "bus" {
		parts := strings.Split(text, "->")
		for i, part := range parts {
			parts[i] = w.referenceText(strings.TrimSpace(part), valPos)
		}
		text = strings.Join(parts, " -> ")
	}
	return Param{Name: name, Value: text, Position: w.position(n), ValuePosition: valPos}
}

// compactStepText reads grammar leaves, excluding whitespace and comments.
func compactStepText(w *loweringWalker, n *gts.Node) string {
	if w.Type(n) == "comment" {
		return ""
	}
	if n.ChildCount() == 0 {
		return w.Text(n)
	}
	var text strings.Builder
	for i := 0; i < n.ChildCount(); i++ {
		text.WriteString(compactStepText(w, n.Child(i)))
	}
	return text.String()
}

func chordComments(w *loweringWalker, n *gts.Node) []string {
	if w.Type(n) == "comment" {
		return []string{w.Text(n)}
	}
	var comments []string
	for i := 0; i < n.NamedChildCount(); i++ {
		comments = append(comments, chordComments(w, n.NamedChild(i))...)
	}
	return comments
}

func parseStepToken(w *loweringWalker, n *gts.Node) StepToken {
	step := StepToken{Text: w.Text(n), Position: w.position(n)}
	for i := 0; i < n.NamedChildCount(); i++ {
		chord := n.NamedChild(i)
		if w.Type(chord) != "chord_note" {
			continue
		}
		step.ChordComments = chordComments(w, chord)
		for j := 0; j < chord.NamedChildCount(); j++ {
			child := chord.NamedChild(j)
			switch w.Type(child) {
			case "chord_pitch":
				step.ChordPitches = append(step.ChordPitches, ChordPitch{Text: compactStepText(w, child), Start: int(child.StartByte() - n.StartByte()), End: int(child.EndByte() - n.StartByte())})
			case "modifier":
				step.ChordModifiers += compactStepText(w, child)
			}
		}
	}
	return step
}

func parsePattern(w *loweringWalker, n *gts.Node) Pattern {
	p := Pattern{Name: w.declaration(w.Field(n, "name")), Position: w.position(n)}
	if w.Type(n) == "acid_pattern" {
		p.Kind = "acid"
	} else if w.Type(n) == "note_pattern" || w.Type(n) == "performance_pattern" {
		p.Kind = "notes"
	} else {
		p.Kind = "drums"
	}
	if w.Type(n) == "performance_pattern" {
		p.Performance = &seq.Performance{}
	}
	groups := map[string]uint16{}
	if p.Performance != nil {
		for i := 0; i < n.NamedChildCount(); i++ {
			child := n.NamedChild(i)
			if w.Type(child) != "performed_group" {
				continue
			}
			group, err := parsePerformedGroup(w, child)
			if err != nil {
				*w.diagnostics = append(*w.diagnostics, Diagnostic{Code: "CICADA-PERFORMANCE", Severity: "error", Message: err.Error(), Position: w.position(child)})
				continue
			}
			if _, exists := groups[group.Name]; exists {
				*w.diagnostics = append(*w.diagnostics, Diagnostic{Code: "CICADA-DUPLICATE", Severity: "error", Message: "duplicate shared gesture lane " + group.Name, Position: w.position(child)})
				continue
			}
			p.Performance.Groups = append(p.Performance.Groups, group)
			groups[group.Name] = uint16(len(p.Performance.Groups))
		}
	}
	for i := 0; i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		switch w.Type(c) {
		case "pattern_attr":
			param := parseParam(w, c)
			p.Attrs = append(p.Attrs, param)
			if p.Performance != nil && param.Name == "length" {
				p.Performance.LengthTicks, _ = strconv.ParseInt(strings.TrimSuffix(param.Value, "ticks"), 10, 64)
			}
		case "performed_note":
			pitch, pitchErr := strconv.Atoi(w.Text(w.Field(c, "pitch")))
			velocity, velocityErr := strconv.Atoi(w.Text(w.Field(c, "velocity")))
			at, atErr := strconv.ParseInt(strings.TrimSuffix(w.Text(w.Field(c, "at")), "ticks"), 10, 64)
			length, lengthErr := strconv.ParseInt(strings.TrimSuffix(w.Text(w.Field(c, "length")), "ticks"), 10, 64)
			if pitchErr != nil || velocityErr != nil || atErr != nil || lengthErr != nil || pitch < 0 || pitch > 127 || velocity < 1 || velocity > 127 || at < 0 || length < 1 || at > 1<<40 || length > 1<<40 {
				*w.diagnostics = append(*w.diagnostics, Diagnostic{Code: "CICADA-PERFORMANCE", Severity: "error", Message: "performed note needs a MIDI pitch, velocity 1 to 127 and valid tick positions", Position: w.position(c)})
				continue
			}
			note := seq.PerformedNote{Tick: at, EndTick: at + length, Note: uint8(pitch), Velocity: uint8(velocity)}
			if field := w.Field(c, "articulation"); field != nil {
				articulation, ok := expression.ParsePerformanceArticulation(w.Text(field))
				if !ok {
					*w.diagnostics = append(*w.diagnostics, Diagnostic{Code: "CICADA-PERFORMANCE", Severity: "error", Message: expression.PerformanceChoices, Position: w.position(field)})
					continue
				}
				note.Articulation = articulation
			}
			if ref := w.Field(c, "group"); ref != nil {
				name := w.Text(ref)
				id, ok := groups[name]
				if !ok {
					*w.diagnostics = append(*w.diagnostics, Diagnostic{Code: "CICADA-PERFORMANCE", Severity: "error", Message: "unknown shared gesture lane " + name, Position: w.position(ref)})
				} else {
					note.Group = id
				}
			}
			for j := 0; j < c.NamedChildCount(); j++ {
				point := c.NamedChild(j)
				if w.Type(point) != "performed_expression" {
					continue
				}
				value, err := parsePerformedExpression(w, point)
				if err != nil {
					*w.diagnostics = append(*w.diagnostics, Diagnostic{Code: "CICADA-PERFORMANCE", Severity: "error", Message: err.Error(), Position: w.position(point)})
					continue
				}
				note.Expressions = append(note.Expressions, value)
			}
			p.Performance.Notes = append(p.Performance.Notes, note)
		case "acid_step":
			if w.Text(c) != "|" {
				step := parseStepToken(w, c)
				p.Parts = append(p.Parts, PatternPart{Step: &step})
			}
		case "velocity_row":
			if p.Velocity != nil {
				*w.diagnostics = append(*w.diagnostics, Diagnostic{Code: "CICADA-DUPLICATE", Severity: "error", Message: "duplicate velocity row", Position: w.position(c)})
			}
			p.VelocityPosition = w.position(c)
			p.Velocity = []StepToken{}
			for j := 0; j < c.ChildCount(); j++ {
				value := c.Child(j)
				if w.Type(value) == "number" || w.Text(value) == "." {
					p.Velocity = append(p.Velocity, StepToken{Text: w.Text(value), Position: w.position(value)})
				}
			}
		case "phrase_use":
			use := parsePhraseUse(w, c)
			p.Parts = append(p.Parts, PatternPart{Use: &use})
		case "expression_row":
			row := ExpressionRow{Name: strings.TrimSuffix(w.Text(w.Field(c, "name")), ":"), Position: w.position(c)}
			for j := 0; j < c.NamedChildCount(); j++ {
				value := c.NamedChild(j)
				if w.Type(value) == "expression_cell" {
					row.Values = append(row.Values, StepToken{Text: w.Text(value), Position: w.position(value)})
				}
			}
			p.Expression = append(p.Expression, row)
		case "drum_lane":
			lane := Lane{Name: strings.TrimSuffix(w.Text(w.Field(c, "name")), ":"), Position: w.position(c)}
			for j := 0; j < c.NamedChildCount(); j++ {
				hit := c.NamedChild(j)
				if w.Type(hit) == "drum_hit" {
					lane.Hits = append(lane.Hits, StepToken{Text: w.Text(hit), Position: w.position(hit)})
				}
			}
			p.Lanes = append(p.Lanes, lane)
		}
	}
	return p
}

func parsePhrase(w *loweringWalker, n *gts.Node) Phrase {
	p := Phrase{Name: w.declaration(w.Field(n, "name")), Position: w.position(n)}
	for i := 0; i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		if w.Type(c) == "acid_step" && w.Text(c) != "|" {
			p.Steps = append(p.Steps, parseStepToken(w, c))
		}
	}
	return p
}

// parsePhraseUse reads the optional repeat count and transpose of a phrase use.
// The grammar's number token also admits fractions and unit suffixes such as
// 7.5 or 3Hz, so a transpose can fail to be a whole number. A value that fails
// is reported and left at its default; keeping the clamped value that Atoi
// returns for an overflow would make the range check in expandPhrases report a
// second error for the same use.
func parsePhraseUse(w *loweringWalker, n *gts.Node) PhraseUse {
	u := PhraseUse{Name: w.reference(w.Field(n, "name")), Repeat: 1, Position: w.position(n)}
	reject := func(message string) {
		*w.diagnostics = append(*w.diagnostics, Diagnostic{Code: "CICADA-USE", Severity: "error", Message: message, Position: u.Position})
	}
	if count := childText(w, n, "integer"); count != "" {
		if repeat, err := strconv.Atoi(count); err != nil {
			reject("phrase repeat " + strconv.Quote(count) + " must be a whole number from 1 to 64")
		} else {
			u.Repeat = repeat
		}
	}
	if value := childText(w, n, "number"); value != "" {
		if transpose, err := strconv.Atoi(value); err != nil {
			reject("phrase transpose " + strconv.Quote(value) + " must be a whole number of semitones, such as +7 or -12")
		} else {
			u.Transpose = transpose
		}
	}
	return u
}

func parseScene(w *loweringWalker, n *gts.Node) Scene {
	s := Scene{Name: w.declaration(w.Field(n, "name")), Position: w.position(n)}
	for i := 0; i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		if w.Type(c) == "scene_assignment" {
			target := w.Text(w.Field(c, "target"))
			value := w.Field(c, "value")
			if SceneAssignmentIsSetting(target, w.Text(value)) {
				s.Settings = append(s.Settings, SceneSetting{
					Path: w.parameterPath(target, w.position(c)), Value: w.Text(value), Position: w.position(c), ValuePosition: w.position(value),
				})
			} else {
				s.Bindings = append(s.Bindings, Binding{Track: target, Pattern: w.reference(value), Position: w.position(c)})
			}
		}
	}
	return s
}

// SceneAssignmentIsSetting tells a scene setting from a track binding. A dotted
// target is a parameter path. The bare target "tempo" with a numeric value is
// the scene tempo; with a name it is a binding for a track called tempo.
func SceneAssignmentIsSetting(target, value string) bool {
	if strings.Contains(target, ".") {
		return true
	}
	return target == "tempo" && value != "" && value[0] >= '0' && value[0] <= '9'
}

func parseSongEntry(w *loweringWalker, n *gts.Node) SongEntry {
	e := SongEntry{Scene: w.Text(w.Field(n, "scene")), Bars: 1, Position: w.position(n)}
	if bars := childText(w, n, "integer"); bars != "" {
		e.Bars, _ = strconv.Atoi(bars)
	}
	return e
}

func childText(w *loweringWalker, n *gts.Node, typ string) string {
	if c := w.ChildByType(n, typ); c != nil {
		return w.Text(c)
	}
	return ""
}

func pos(w *walk.Walker, n *gts.Node) Position {
	if w == nil || n == nil {
		return Position{Line: 1, Column: 1}
	}
	line, byteColumn := w.Pos(n)
	start := int(n.StartByte())
	lineStart := start - byteColumn + 1
	if lineStart < 0 || start > len(w.Src) {
		return Position{Line: line, Column: byteColumn}
	}
	return Position{Line: line, Column: utf8.RuneCount(w.Src[lineStart:start]) + 1}
}

// syntaxDiagnostic reports a failed parse at the first ERROR or MISSING node of
// the concrete syntax tree. The parser recovers by skipping tokens, so one stray
// bracket leaves error nodes all the way to the end of the file. The walker's own
// message names the last of them, which put a bracket on line 4 at the final
// brace of the file. When the first error node wraps a whole declaration, the
// position is the start of that declaration.
func syntaxDiagnostic(root *gts.Node, w *walk.Walker, err error, src []byte) Diagnostic {
	if node := firstSyntaxError(w, root); node != nil {
		return Diagnostic{Code: "CICADA-SYNTAX", Severity: "error", Message: syntaxErrorMessage(w, node), Position: pos(w, node)}
	}
	return syntaxDiagnosticFromText(err, src)
}

// firstSyntaxError returns the first node in source order that is an ERROR or a
// MISSING node, or nil when the tree has none.
func firstSyntaxError(w *walk.Walker, n *gts.Node) *gts.Node {
	if w == nil || n == nil {
		return nil
	}
	if n.Type(w.Lang) == "ERROR" || n.IsError() || n.IsMissing() {
		return n
	}
	for i := 0; i < n.ChildCount(); i++ {
		if found := firstSyntaxError(w, n.Child(i)); found != nil {
			return found
		}
	}
	return nil
}

// syntaxErrorMessage keeps the wording of the walker's error: a MISSING node
// says what the parser expected, and an ERROR node quotes the first line of the
// source it covers, cut to 30 characters.
func syntaxErrorMessage(w *walk.Walker, n *gts.Node) string {
	if n.IsMissing() {
		return "syntax error: expected " + w.Type(n)
	}
	near := strings.TrimSpace(w.Text(n))
	if first, _, multiline := strings.Cut(near, "\n"); multiline {
		near = strings.TrimSpace(first)
	}
	if runes := []rune(near); len(runes) > 30 {
		near = string(runes[:30]) + "…"
	}
	if near == "" {
		return "syntax error"
	}
	return "syntax error near " + strconv.Quote(near)
}

// syntaxDiagnosticFromText is the fallback when no tree is available. It reads
// the walker's "line:column: message" text, whose column counts bytes.
func syntaxDiagnosticFromText(err error, src []byte) Diagnostic {
	d := Diagnostic{Code: "CICADA-SYNTAX", Severity: "error", Message: err.Error(), Position: Position{Line: 1, Column: 1}}
	parts := strings.SplitN(err.Error(), ":", 3)
	if len(parts) == 3 {
		line, lineErr := strconv.Atoi(parts[0])
		byteColumn, columnErr := strconv.Atoi(parts[1])
		if lineErr == nil && columnErr == nil && line > 0 && byteColumn > 0 {
			d.Position = Position{Line: line, Column: scalarColumn(src, line, byteColumn)}
			d.Message = strings.TrimSpace(parts[2])
		}
	}
	return d
}

// gotreesitter columns are byte offsets; Cicada diagnostics use Unicode
// scalar columns. Syntax errors arrive as line:byte-column strings.
func scalarColumn(src []byte, line, byteColumn int) int {
	start := 0
	for row := 1; row < line; row++ {
		next := bytes.IndexByte(src[start:], '\n')
		if next < 0 {
			return byteColumn
		}
		start += next + 1
	}
	end := len(src)
	if next := bytes.IndexByte(src[start:], '\n'); next >= 0 {
		end = start + next
	}
	offset := start + byteColumn - 1
	if offset > end {
		offset = end
	}
	return utf8.RuneCount(src[start:offset]) + 1
}

// parseMilli accepts up to three BPM decimal places without floating point.
func parseMilli(s string) int64 {
	parts := strings.SplitN(s, ".", 2)
	whole, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || whole < 0 {
		return -1
	}
	frac := int64(0)
	if len(parts) == 2 {
		if len(parts[1]) > 3 || len(parts[1]) == 0 {
			return -1
		}
		v, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			return -1
		}
		for i := len(parts[1]); i < 3; i++ {
			v *= 10
		}
		frac = v
	}
	return whole*1000 + frac
}

func audioParams(w *loweringWalker, n *gts.Node) []Param {
	params := []Param{}
	for i := range n.ChildCount() {
		if child := n.Child(i); w.Type(child) == "param_decl" {
			params = append(params, parseParam(w, child))
		}
	}
	return params
}

func parseLive(w *loweringWalker, n *gts.Node, ds []Diagnostic) (*Live, []Diagnostic) {
	live := &Live{Position: w.position(n)}
	seen := map[string]bool{}
	duplicate := func(kind string, node *gts.Node, settings map[string]bool) {
		if settings[kind] {
			ds = append(ds, Diagnostic{Code: "CICADA-LIVE-BLOCK", Severity: "error", Message: "duplicate " + strings.TrimPrefix(kind, "live_") + " setting", Position: w.position(node)})
		}
		settings[kind] = true
	}
	for i := 0; i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		value := w.Field(c, "value")
		switch w.Type(c) {
		case "live_land":
			duplicate(w.Type(c), c, seen)
			live.Land, live.LandPosition = w.Text(value), w.position(value)
		case "live_phrase":
			duplicate(w.Type(c), c, seen)
			live.PhraseBars, live.PhrasePosition = parseBars(w.Text(value)), w.position(value)
		case "live_count_in":
			duplicate(w.Type(c), c, seen)
			bars := parseBars(w.Text(value))
			live.CountInBars, live.CountInPosition = &bars, w.position(value)
		case "live_record":
			duplicate(w.Type(c), c, seen)
			live.Record, live.RecordPosition = w.Text(value), w.position(value)
		case "live_macro", "live_macro_map":
			smooth := w.Field(c, "smooth")
			ms := float64(0)
			if smooth != nil {
				ms = parseDurationMS(w.Text(smooth))
			}
			macro := LiveMacro{Name: w.Text(w.Field(c, "name")), SmoothMS: ms, Position: w.position(c), ValuePosition: w.position(value), SmoothPosition: w.position(smooth)}
			macro.SmoothSet = smooth != nil
			if value != nil {
				macro.Value = parseLiveNumber(w.Text(value))
			}
			macro.Target, macro.Min, macro.Max, macro.Curve = w.Text(w.Field(c, "target")), w.Text(w.Field(c, "min")), w.Text(w.Field(c, "max")), w.Text(w.Field(c, "curve"))
			live.Macros = append(live.Macros, macro)
		case "live_state":
			live.States = append(live.States, LiveState{Name: w.Text(w.Field(c, "name")), Scene: w.Text(w.Field(c, "scene")), Position: w.position(c)})
		case "live_stinger", "live_transition":
			quantize := w.Text(w.Field(c, "quantize"))
			if quantize == "" {
				quantize = "bar"
			}
			crossfade := float64(0)
			if value := w.Field(c, "crossfade"); value != nil {
				crossfade = parseDurationMS(w.Text(value))
			}
			if w.Type(c) == "live_stinger" {
				live.Stingers = append(live.Stingers, LiveStinger{Name: w.Text(w.Field(c, "name")), Track: w.Text(w.Field(c, "track")), Pattern: w.Text(w.Field(c, "pattern")), Quantize: quantize, CrossfadeMS: crossfade, Position: w.position(c)})
			} else {
				live.Transitions = append(live.Transitions, LiveTransition{From: w.Text(w.Field(c, "from")), To: w.Text(w.Field(c, "to")), Quantize: quantize, CrossfadeMS: crossfade, Position: w.position(c)})
			}
		case "live_layers":
			macro := w.Field(c, "macro")
			layers := LiveLayers{Macro: w.Text(macro), AttackBars: 1, ReleaseBars: 3, Position: w.position(c), MacroPosition: w.position(macro)}
			settings := map[string]bool{}
			for j := 0; j < c.NamedChildCount(); j++ {
				entry := c.NamedChild(j)
				v := w.Field(entry, "value")
				switch w.Type(entry) {
				case "live_layer":
					layers.Rules = append(layers.Rules, LiveLayer{Track: w.Text(w.Field(entry, "track")), Value: parseLiveNumber(w.Text(v)), Position: w.position(entry), ValuePosition: w.position(v)})
				case "live_attack":
					duplicate(w.Type(entry), entry, settings)
					layers.AttackBars, layers.AttackPosition = parseBars(w.Text(v)), w.position(v)
				case "live_release":
					duplicate(w.Type(entry), entry, settings)
					layers.ReleaseBars, layers.ReleasePosition = parseBars(w.Text(v)), w.position(v)
				}
			}
			live.Layers = append(live.Layers, layers)
		}
	}
	return live, ds
}

func parseLiveNumber(text string) float64 {
	value, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return math.NaN()
	}
	return value
}

func parseBars(text string) int {
	value, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSuffix(text, "s"), "bar"))
	if err != nil {
		return -1
	}
	return value
}

func parseDurationMS(text string) float64 {
	if strings.HasSuffix(text, "ms") {
		return parseLiveNumber(strings.TrimSuffix(text, "ms"))
	}
	if strings.HasSuffix(text, "s") {
		return parseLiveNumber(strings.TrimSuffix(text, "s")) * 1000
	}
	return math.NaN()
}

func (w *loweringWalker) parameterPath(value string, position Position) string {
	first, _, _ := strings.Cut(value, ".")
	if _, ok := w.bindings[first]; ok {
		_, rest, _ := strings.Cut(value, ".")
		owner, suffix, _ := strings.Cut(rest, ".")
		if strings.Contains(suffix, ".") {
			*w.diagnostics = append(*w.diagnostics, Diagnostic{Code: "CICADA-LIB-REFERENCE", Severity: "error", Message: "library parameter paths require a directly imported effect owner", Position: position})
			return value
		}
		resolved := w.referenceText(first+"."+owner, position)
		if suffix != "" {
			resolved += "." + suffix
		}
		return resolved
	}
	// Local owners have no dots in their names. A raw library namespace
	// cannot become an owner without a direct import binding.
	if w.bindings != nil && len(strings.Split(value, ".")) > 2 && !w.declarations[first] {
		return w.referenceText(value, position)
	}
	return value
}
