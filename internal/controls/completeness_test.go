package controls_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"strconv"
	"testing"

	"m31labs.dev/cicada/internal/controls"
	"m31labs.dev/cicada/kernel/voice/keyboard"
	"m31labs.dev/cicada/kernel/voice/modal"
	"m31labs.dev/cicada/notation"
)

// parserEffectKinds reads the effect kinds the parser accepts from the case
// labels of isBuiltinEffectKind (notation/parse.go), so a kind added there
// without a catalog owner fails this package's tests.
func parserEffectKinds(t *testing.T) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "../../notation/parse.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "isBuiltinEffectKind" {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if clause, ok := n.(*ast.CaseClause); ok {
				for _, expr := range clause.List {
					if lit, ok := expr.(*ast.BasicLit); ok && lit.Kind == token.STRING {
						text, _ := strconv.Unquote(lit.Value)
						kinds = append(kinds, text)
					}
				}
			}
			return true
		})
	}
	if len(kinds) < 15 {
		t.Fatalf("read %d effect kinds from notation/parse.go (%v); isBuiltinEffectKind changed shape", len(kinds), kinds)
	}
	return kinds
}

// Every effect kind the parser accepts has an owner in the catalog, and so
// shows in cicada params and cicada explain.
func TestEveryParserEffectKindHasAnOwner(t *testing.T) {
	catalog := controls.All()
	for _, kind := range parserEffectKinds(t) {
		owner, ok := catalog.Owner(kind)
		switch {
		case !ok:
			t.Errorf("the parser accepts the effect kind %s, but cicada params has no owner for it", kind)
		case owner.Kind != controls.KindEffect:
			t.Errorf("owner %s is a %s, not an effect", kind, owner.Kind)
		case owner.Controls == 0 && len(owner.Bindings) == 0:
			t.Errorf("effect %s has no controls", kind)
		}
	}
}

// Every built-in voice kind a track can play has an owner: the fixed voices,
// every modeled percussion profile (model_<name>) and every keyboard patch.
func TestEveryBuiltinVoiceKindHasAnOwner(t *testing.T) {
	catalog := controls.All()
	kinds := []string{"acid", "drums", "piano", "bowed", "brass", "bass", "pluck", "choir", "wind", "orch", "handperc", "analog", "solo", "guitar", "wavetable", "granular"}
	for _, name := range modal.Names {
		kinds = append(kinds, "model_"+name)
	}
	kinds = append(kinds, keyboard.Names[:]...)
	for _, kind := range kinds {
		if !notation.BuiltinVoice(2, kind) {
			t.Errorf("%s is no longer a built-in voice kind; update this test", kind)
			continue
		}
		owner, ok := catalog.Owner(kind)
		if !ok {
			t.Errorf("the language accepts a %s track, but cicada params has no owner for it", kind)
			continue
		}
		if owner.Kind != controls.KindVoice && owner.Kind != controls.KindPatch {
			t.Errorf("owner %s is a %s, not a voice or patch", kind, owner.Kind)
		}
		if owner.Controls == 0 {
			t.Errorf("voice %s has no controls", kind)
		}
	}
}

// Every voice kind the validator names is covered by the list above: a new
// built-in voice that the list lacks fails here instead of going unlisted.
func TestBuiltinVoiceListIsComplete(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "../../notation/validate.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	named := map[string]bool{}
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == "BuiltinVoice" {
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
					text, _ := strconv.Unquote(lit.Value)
					named[text] = true
				}
				return true
			})
		}
	}
	delete(named, "audio") // a clip track plays recordings; it has no sound controls
	catalog := controls.All()
	var missing []string
	for kind := range named {
		if _, ok := catalog.Owner(kind); !ok {
			missing = append(missing, kind)
		}
	}
	sort.Strings(missing)
	if len(named) < 5 || len(missing) > 0 {
		t.Errorf("BuiltinVoice names %v; no owner for %v", named, missing)
	}
}

// The wavetable and granular voices list every registry row they own, and the
// effect owners added for completeness list every host-only row.
func TestCompletenessOwnersListEveryRow(t *testing.T) {
	catalog := controls.All()
	for owner, want := range map[string]int{"wavetable": 27, "granular": 16, "multiband": 13, "phaser": 9} {
		if got := len(catalog.Of(owner)); got != want {
			t.Errorf("owner %s lists %d controls, want %d", owner, got, want)
		}
	}
	for _, id := range []string{"eq.band2_type", "eq.band3_frequency", "eq.band4_dyn_range", "eq.character", "eq.air", "eq.punch", "eq.warmth", "ampcab.model", "ampcab.presence", "ampcab.spring", "ampcab.mic", "limiter.mode", "limiter.clip", "limiter.link", "phaser.mode", "phaser.warmth", "granular.shimmer", "granular.warmth", "granular.width", "solo.model", "solo.tone", "group_bus.level", "group_bus.pan", "group_bus.out"} {
		if _, ok := catalog.Control(id); !ok {
			t.Errorf("control %s is missing", id)
		}
	}
}

// Bounds the validators enforce, stated by hand from project/master.go and
// kernel/fx/pro, so a drift of the host-only table from the kernel shows here
// as well as in the language: the first value of each pair is accepted and the
// second refused. The catalog walk in accept_test.go checks every control the
// same way from the catalog's own ranges.
func TestNewControlBounds(t *testing.T) {
	type bound struct{ owner, name, ok, bad string }
	cases := []bound{
		{"multiband", "low_xover", "40Hz", "39Hz"}, {"multiband", "low_xover", "800Hz", "801Hz"},
		{"multiband", "high_xover", "12000Hz", "12001Hz"}, {"multiband", "ratio", "20", "21"}, {"multiband", "ratio", "1", "0.5"},
		{"multiband", "low_thresh", "-48dB", "-49dB"}, {"multiband", "mid_gain", "24dB", "25dB"},
		{"multiband", "attack", "0.5ms", "0.4ms"}, {"multiband", "release", "1000ms", "1001ms"}, {"multiband", "mix", "1", "1.1"},
		{"phaser", "rate", "10Hz", "11Hz"}, {"phaser", "rate", "0.05Hz", "0.04Hz"}, {"phaser", "center", "6000Hz", "6001Hz"},
		{"phaser", "feedback", "-0.9", "-0.91"}, {"phaser", "feedback", "0.9", "0.91"}, {"phaser", "stages", "4", "5"}, {"phaser", "stages", "8", "10"},
		{"eq", "band2_gain", "24dB", "24.5dB"}, {"eq", "band3_q", "0.1", "0.09"}, {"eq", "band4_frequency", "19845Hz", "19846Hz"},
	}
	for _, c := range cases {
		source := func(value string) string {
			return "cicada 2\ntempo 120\nfx e " + c.owner + " { " + c.name + " = " + value + " }\ntrack t drums { insert = e }\npattern p drums steps=1 { bd: x }\nscene s { t = p }\nsong { s }\n"
		}
		if errs := build(source(c.ok)); len(errs) > 0 {
			t.Errorf("%s %s = %s is refused: %v", c.owner, c.name, c.ok, errs)
		}
		if errs := build(source(c.bad)); len(errs) == 0 {
			t.Errorf("%s %s = %s is accepted", c.owner, c.name, c.bad)
		}
		catalog := controls.All()
		control, ok := catalog.Control(c.owner + "." + c.name)
		if !ok {
			t.Errorf("%s.%s is not in the catalog", c.owner, c.name)
			continue
		}
		if control.Min == nil || control.Max == nil {
			t.Errorf("%s has no range", control.ID)
		}
	}
	for _, c := range []bound{
		{"wavetable", "unison", "7", "8"}, {"wavetable", "unison", "1", "0"}, {"wavetable", "cutoff", "18000Hz", "18001Hz"},
		{"wavetable", "res", "0.98", "0.99"}, {"wavetable", "env_amt", "-1", "-1.1"}, {"wavetable", "gain", "2", "2.1"},
		{"granular", "density", "60", "61"}, {"granular", "grain_ms", "10ms", "9ms"}, {"granular", "pitch", "-24", "-25"},
		{"granular", "position", "1", "1.1"}, {"granular", "release", "10000ms", "10001ms"},
	} {
		source := func(value string) string {
			return "cicada 2\ntempo 120\ntrack t " + c.owner + " { " + c.name + " = " + value + " }\npattern p notes { c3 . e3 . }\nscene s { t = p }\nsong { s }\n"
		}
		if errs := build(source(c.ok)); len(errs) > 0 {
			t.Errorf("%s %s = %s is refused: %v", c.owner, c.name, c.ok, errs)
		}
		if errs := build(source(c.bad)); len(errs) == 0 {
			t.Errorf("%s %s = %s is accepted", c.owner, c.name, c.bad)
		}
	}
}
