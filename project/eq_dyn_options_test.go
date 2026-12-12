package project

import (
	"fmt"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/fx/pro"
)

const eqDynHead = "cicada 2\ntrack kick drums {}\ntrack bass acid { %s }\npattern p acid { 1 . 3 . }\npattern d drums { bd: x... }\nscene m { bass = p kick = d }\nsong { m }\n"

// eqDynScore is a keyed dynamic EQ on the bass with the given extra settings.
func eqDynScore(extra, master string) string {
	src := strings.Replace(eqDynHead, "%s", "insert = duck", 1)
	return strings.Replace(src, "cicada 2\n", "cicada 2\nfx duck eq { type = low_shelf frequency = 300Hz dyn_thresh = -26dB dyn_range = -9dB sidechain = kick "+extra+" }\n", 1) + master
}

func compiledDynOptions(t *testing.T, extra string) *pro.DynamicOptions {
	t.Helper()
	score, ds := parseForGate(eqDynScore(extra, ""))
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatal(d.Message)
		}
	}
	p, ds := FromScore(score)
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatal(d.Message)
		}
	}
	for _, e := range p.Effects {
		if e.ID == "duck" {
			cfg, err := compileTrackEffect(e, 48000)
			if err != nil {
				t.Fatal(err)
			}
			return cfg.DynOptions
		}
	}
	t.Fatal("no effect")
	return nil
}

// A score that writes none of the three settings compiles to no options (the
// engine's defaults, which render the bytes of before); the bounds are exact in
// float64 on both sides, so the written bound reaches the engine unchanged.
func TestEQDynOptionsCompile(t *testing.T) {
	if got := compiledDynOptions(t, ""); got != nil {
		t.Fatalf("no settings written: options = %+v, want nil", got)
	}
	got := compiledDynOptions(t, "dyn_attack = 0.1ms dyn_release = 1s key_highpass = 20Hz")
	if got == nil || got.AttackMS != 0.1 || got.ReleaseMS != 1000 || got.KeyHighpassHz != 20 {
		t.Fatalf("lower attack and upper release bounds: %+v", got)
	}
	got = compiledDynOptions(t, "dyn_attack = 100ms dyn_release = 10ms key_highpass = 2000Hz")
	if got == nil || got.AttackMS != 100 || got.ReleaseMS != 10 || got.KeyHighpassHz != 2000 {
		t.Fatalf("upper attack and lower release bounds: %+v", got)
	}
	if got = compiledDynOptions(t, "dyn_attack = 5ms dyn_release = 80ms key_highpass = off"); got == nil || *got != pro.DefaultDynamicOptions() {
		t.Fatalf("the defaults written out: %+v", got)
	}
	// The kernel's own bounds are the ones the project reads.
	if err := (pro.DynamicOptions{AttackMS: 0.1, ReleaseMS: 10, KeyHighpassHz: 20}).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestEQDynOptionsRefusals(t *testing.T) {
	const (
		bandless  = "effect duck: dyn_attack needs a dynamic band"
		sidechain = "effect duck: key_highpass needs a sidechain track: add sidechain = <track>"
	)
	// Bounds: just inside is accepted, just outside is refused naming the value.
	for _, tc := range []struct {
		extra string
		ok    bool
		want  string
	}{
		{"dyn_attack = 0.1ms", true, ""}, {"dyn_attack = 100ms", true, ""}, {"dyn_attack = 0.0999ms", false, "eq dyn_attack 0.0999ms"}, {"dyn_attack = 100.01ms", false, "eq dyn_attack 100.01ms"},
		{"dyn_release = 10ms", true, ""}, {"dyn_release = 1s", true, ""}, {"dyn_release = 9.99ms", false, "eq dyn_release 9.99ms"}, {"dyn_release = 1001ms", false, "eq dyn_release 1001ms"},
		{"key_highpass = 20Hz", true, ""}, {"key_highpass = 2000Hz", true, ""}, {"key_highpass = 19.9Hz", false, "eq key_highpass 19.9Hz"}, {"key_highpass = 2001Hz", false, "eq key_highpass 2001Hz"},
		{"key_highpass = off", true, ""}, {"key_highpass = 100", false, "key_highpass"}, {"dyn_attack = 5", false, "dyn_attack requires milliseconds"},
	} {
		got := validateText(t, eqDynScore(tc.extra, ""))
		if tc.ok && got != "" {
			t.Errorf("%s: refused: %s", tc.extra, got)
		}
		if !tc.ok && !strings.Contains(got, tc.want) {
			t.Errorf("%s: got %q, want it to contain %q", tc.extra, got, tc.want)
		}
	}
	// key_highpass needs a sidechain track; off never does.
	noSC := func(extra string) string {
		return strings.Replace(eqDynScore(extra, ""), " sidechain = kick", "", 1)
	}
	if got := validateText(t, noSC("key_highpass = 100Hz")); got != sidechain {
		t.Errorf("key_highpass without sidechain: %q, want %q", got, sidechain)
	}
	if got := validateText(t, noSC("key_highpass = off")); got != "" {
		t.Errorf("key_highpass = off without a sidechain refused: %q", got)
	}
	// On a master EQ the way out is not a sidechain, which the master has none of.
	master := "cicada 2\ntrack bass acid {}\nfx duck eq { type = peak frequency = 100Hz dyn_thresh = -26dB dyn_range = -9dB key_highpass = 100Hz }\npattern p acid { 1 . }\nscene m { bass = p }\nsong { m }\nmaster { insert = duck }\n"
	if got := validateText(t, master); got != "effect duck: key_highpass is for an eq on a track or a group bus; a master eq listens to its own input" {
		t.Errorf("master key_highpass: %q", got)
	}
	// A setting with no dynamic band is refused, unless it is the default.
	static := func(extra string) string {
		return "cicada 2\ntrack bass acid { insert = duck }\nfx duck eq { type = peak frequency = 200Hz gain = 2dB " + extra + " }\npattern p acid { 1 . }\nscene m { bass = p }\nsong { m }\n"
	}
	if got := validateText(t, static("dyn_attack = 10ms")); !strings.Contains(got, bandless) {
		t.Errorf("dyn_attack on a static eq: %q", got)
	}
	for _, def := range []string{"dyn_attack = 5ms", "dyn_release = 80ms", "key_highpass = off"} {
		if got := validateText(t, static(def)); got != "" {
			t.Errorf("%s on a static eq refused: %q", def, got)
		}
	}
	// A dynamic band with channel mid or side stays refused, whichever setting comes with it.
	for _, ch := range []string{"mid", "side"} {
		got := validateText(t, eqDynScore("channel = "+ch+" dyn_release = 200ms", ""))
		if !strings.Contains(got, "sets channel and a dynamic band") {
			t.Errorf("channel = %s with a dynamic band and dyn_release: %q", ch, got)
		}
	}
}

// A lane, a scene setting or a macro on one of the three settings is refused:
// a dynamic EQ has no live controls.
func TestEQDynOptionsAreNotLive(t *testing.T) {
	for _, name := range []string{"dyn_attack", "dyn_release", "key_highpass"} {
		for what, extra := range map[string]string{
			"lane":  fmt.Sprintf("automate duck.%s { @1.1.1 10ms @2.1.1 20ms }\n", name),
			"scene": fmt.Sprintf("scene s2 { bass = p duck.%s = 10ms }\n", name),
		} {
			got := validateText(t, eqDynScore("", "")+extra)
			if !strings.Contains(got, "has no live controls") && !strings.Contains(got, "cannot change while the score plays") {
				t.Errorf("%s on %s: got %q", what, name, got)
			}
		}
	}
}

// The compiler gives the same sentence the check does: CompileEngine, which
// ValidateProject runs first, refuses key_highpass with no sidechain track. The
// project is built from a valid score and then edited, as an API client could.
func TestEQDynOptionsCompilerSentence(t *testing.T) {
	score, ds := parseForGate(eqDynScore("key_highpass = 150Hz", ""))
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatal(d.Message)
		}
	}
	p, _ := FromScore(score)
	if p == nil {
		t.Fatal("no project")
	}
	for i := range p.Effects {
		if p.Effects[i].ID == "duck" {
			delete(p.Effects[i].Params, "sidechain")
		}
	}
	_, err := CompileEngine(p, 48000, 128)
	if err == nil || err.Error() != "CICADA-PARAM: effect duck: key_highpass needs a sidechain track: add sidechain = <track>" {
		t.Fatalf("CompileEngine: %v", err)
	}
}

// EQDynOptionsError names the master on its own: given the project of a master
// dynamic EQ and a key_highpass written on it, it gives the master sentence and
// not the sidechain one (the master has no sidechain to add).
func TestEQDynOptionsErrorNamesTheMaster(t *testing.T) {
	src := "cicada 2\ntrack bass acid {}\nfx duck eq { type = peak frequency = 100Hz dyn_thresh = -26dB dyn_range = -9dB }\npattern p acid { 1 . }\nscene m { bass = p }\nsong { m }\nmaster { insert = duck }\n"
	score, _ := parseForGate(src)
	p, _ := FromScore(score)
	if p == nil {
		t.Fatal("no project")
	}
	hz := 100.0
	effect := Effect{ID: "duck", Kind: "eq", Params: map[string]Value{"dyn_range": {Unit: "db", Number: new(float64)}, "key_highpass": {Unit: "hz", Number: &hz}}}
	*effect.Params["dyn_range"].Number = -9
	err := EQDynOptionsError(p, effect)
	if err == nil || err.Error() != "CICADA-UNSUPPORTED: effect duck: key_highpass is for an eq on a track or a group bus; a master eq listens to its own input" {
		t.Fatalf("EQDynOptionsError on a master eq: %v", err)
	}
}

// TestSceneAndMacroOnAnEQWithNoLiveControlsAllSettings runs the whole parse and
// compile for a scene setting and a macro on dyn_attack, dyn_thresh and
// frequency of a dynamic EQ and of a side EQ: each is refused with "has no live
// controls", and none with the old way out ("the live eq settings are ...").
func TestSceneAndMacroOnAnEQWithNoLiveControlsAllSettings(t *testing.T) {
	const want = "has no live controls: a dynamic EQ, or an EQ on the mid or side channel, has no live controls"
	value := map[string]string{"dyn_attack": "3ms", "dyn_thresh": "-20dB", "frequency": "400Hz"}
	span := map[string]string{"dyn_attack": "1ms..4ms", "dyn_thresh": "-30dB..-10dB", "frequency": "200Hz..800Hz"}
	for name, fx := range map[string]string{
		"dynamic": "fx duck eq { type = low_shelf frequency = 300Hz dyn_thresh = -26dB dyn_range = -9dB sidechain = kick }",
		"side":    "fx duck eq { channel = side type = highpass frequency = 150Hz }",
	} {
		for _, setting := range []string{"dyn_attack", "dyn_thresh", "frequency"} {
			if name == "side" && setting != "frequency" {
				continue // dyn_attack and dyn_thresh are not settings a side EQ takes
			}
			base := strings.Replace(eqDynScore("", ""), "fx duck eq { type = low_shelf frequency = 300Hz dyn_thresh = -26dB dyn_range = -9dB sidechain = kick  }", fx, 1)
			if base == eqDynScore("", "") {
				t.Fatal("the fixture's effect line moved")
			}
			scene := strings.Replace(base, "scene m { bass = p kick = d }", "scene m { bass = p kick = d duck."+setting+" = "+value[setting]+" }", 1)
			macro := base + "live {\n  macro m -> duck." + setting + " " + span[setting] + "\n}\n"
			for what, src := range map[string]string{"scene": scene, "macro": macro} {
				got := validateText(t, src)
				if !strings.Contains(got, want) || strings.Contains(got, "the live eq settings are") {
					t.Errorf("%s on duck.%s of a %s EQ: %q", what, setting, name, got)
				}
			}
		}
	}
}

// The master refusal sits at the value of key_highpass, as the track refusal does.
func TestMasterKeyHighpassRefusalSitsAtTheSetting(t *testing.T) {
	src := "cicada 2\ntrack bass acid {}\nfx duck eq { type = peak frequency = 100Hz dyn_thresh = -26dB dyn_range = -9dB key_highpass = 100Hz }\npattern p acid { 1 . }\nscene m { bass = p }\nsong { m }\nmaster { insert = duck }\n"
	score, _ := parseForGate(src)
	_, ds := FromScore(score)
	if len(ds) != 1 {
		t.Fatalf("diagnostics: %+v", ds)
	}
	want := strings.Index(strings.Split(src, "\n")[2], "100Hz }") + 1
	if ds[0].Position.Line != 3 || ds[0].Position.Column != want {
		t.Fatalf("the master refusal is at %+v, want 3:%d (the value of key_highpass)", ds[0].Position, want)
	}
}

// dyn_thresh alone does not make a band move, so a dyn_attack beside it is
// refused for what it is, with the way out that works (dyn_range); a band that
// moves takes it.
func TestEQDynOptionsNeedABandThatMoves(t *testing.T) {
	static := "cicada 2\ntrack bass acid { insert = duck }\nfx duck eq { type = peak frequency = 200Hz dyn_thresh = -20dB dyn_attack = 10ms }\npattern p acid { 1 . }\nscene m { bass = p }\nsong { m }\n"
	if got := validateText(t, static); !strings.Contains(got, "effect duck: dyn_attack needs a dynamic band: set dyn_range to a value other than 0 on a band") {
		t.Errorf("dyn_attack beside dyn_thresh alone: %q", got)
	}
	if got := validateText(t, strings.Replace(static, "dyn_thresh = -20dB", "dyn_thresh = -20dB dyn_range = -6dB", 1)); got != "" {
		t.Errorf("dyn_attack beside a moving band: %q", got)
	}
	// The meaning of a dynamic band elsewhere is unchanged: dyn_thresh alone
	// still makes the effect a dynamic EQ (no live controls, browser refusal).
	if !EffectHasDynamicEQ(Effect{ID: "duck", Kind: "eq", Params: map[string]Value{"dyn_thresh": {Unit: "db"}}}) {
		t.Error("dyn_thresh alone no longer counts as dynamic for EffectHasDynamicEQ")
	}
}
