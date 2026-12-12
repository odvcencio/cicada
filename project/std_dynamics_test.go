package project

import (
	"math"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/notation"
)

const dynRate = 48000

// dynSetting is one number of one std/dynamics export. A setting that carries
// a research tag is sourced, or derived from that source (the README says
// which); the others are the library's own choice. The test pins them all so a
// change is deliberate.
type dynSetting struct {
	value  string
	source string // research tag, or "" when unsourced
}

// dynTable is the spec's table (B3) as the test reads it. Units are kept in
// the text, so "-24dB" and "-24" are different settings.
//
// "pump" (ratio 12, threshold -45 dB, attack 3 ms, release 16 ms, EDM-sc) takes
// a threshold under the portable kernel's -40 dB, so the browser profile
// refuses it; TestStdDynamicsPump measures it and checks that refusal.
var dynTable = map[string]map[string]dynSetting{
	"pump":       {"ratio": {"12", "EDM-sc"}, "threshold": {"-45dB", "EDM-sc"}, "attack": {"3ms", "EDM-sc"}, "release": {"16ms", "EDM-sc"}, "detect": {"peak", ""}, "makeup": {"0dB", ""}},
	"kick-duck":  {"ratio": {"5", "EDM-sc"}, "attack": {"4ms", "EDM-sc"}, "release": {"60ms", "EDM-sc"}, "detect": {"peak", ""}, "threshold": {"-24dB", ""}},
	"parallel":   {"mix": {"0.3", "EDM-par"}, "ratio": {"8", ""}, "threshold": {"-30dB", ""}, "attack": {"1ms", ""}, "release": {"100ms", ""}},
	"bus-glue":   {"detect": {"rms", ""}, "ratio": {"2", "iZ-master"}, "attack": {"30ms", "iZ-master"}, "release": {"30ms", "iZ-master"}, "threshold": {"-14dB", ""}},
	"ott-drums":  {"low_xover": {"88.3Hz", "EDM-ott"}, "high_xover": {"2500Hz", "EDM-ott"}, "ratio": {"4", "EDM-ott"}, "upward": {"0.5", ""}, "mix": {"0.3", "EDM-ott"}, "low_thresh": {"-24dB", ""}, "mid_thresh": {"-22dB", ""}, "high_thresh": {"-24dB", ""}, "attack": {"5ms", ""}, "release": {"100ms", ""}, "low_gain": {"10.3dB", "EDM-ott"}, "mid_gain": {"5.7dB", "EDM-ott"}, "high_gain": {"10.3dB", "EDM-ott"}},
	"ott-master": {"low_xover": {"88.3Hz", "EDM-ott"}, "high_xover": {"2500Hz", "EDM-ott"}, "ratio": {"4", "EDM-ott"}, "upward": {"0.5", ""}, "mix": {"0.1", "EDM-ott"}, "low_thresh": {"-24dB", ""}, "mid_thresh": {"-22dB", ""}, "high_thresh": {"-24dB", ""}, "attack": {"5ms", ""}, "release": {"100ms", ""}, "low_gain": {"10.3dB", "EDM-ott"}, "mid_gain": {"5.7dB", "EDM-ott"}, "high_gain": {"10.3dB", "EDM-ott"}},
	"soft-clip":  {"shape": {"soft", ""}, "gain": {"2dB", ""}, "tone": {"18kHz", ""}, "mix": {"1", ""}},
	"sp-1200":    {"bits": {"12", "W:E-mu SP-1200"}, "rate": {"26040Hz", "W:E-mu SP-1200"}, "mix": {"1", ""}},
	"limiter":    {"ceiling": {"-1dBTP", "Spotify"}, "lookahead": {"4ms", ""}, "release": {"100ms", ""}},
}

// dynKinds is what each export is declared on.
var dynKinds = map[string]string{
	"kick-duck": "builtin.comp", "pump": "builtin.comp", "parallel": "comp", "bus-glue": "comp",
	"ott-drums": "multiband", "ott-master": "multiband", "soft-clip": "drive",
	"sp-1200": "bitcrush", "limiter": "limiter",
}

func dynLibraryScore(t *testing.T) *notation.Score {
	t.Helper()
	t.Setenv("CICADA_LIBRARY", t.TempDir())
	lib, err := (&Sources{Root: t.TempDir()}).resolveLibrary("std/dynamics", nil)
	if err != nil {
		t.Fatal(err)
	}
	var source []byte
	for _, f := range lib.Files {
		source = append(source, f.Source...)
		source = append(source, '\n')
	}
	// The parser wants a playable score around the declarations.
	tail := "track t acid {}\npattern p { 1 . . . }\nscene m { t = p }\nsong { m }\n"
	score, ds := notation.Parse(append(append([]byte("cicada 2\n"), source...), tail...))
	if score == nil || hasErrors(ds) {
		t.Fatalf("parse std/dynamics: %+v", ds)
	}
	return score
}

func TestStdDynamicsLoad(t *testing.T) {
	t.Setenv("CICADA_LIBRARY", t.TempDir())
	lib, err := (&Sources{Root: t.TempDir()}).resolveLibrary("std/dynamics", nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for name := range notation.DeclarationNames(lib.Files) {
		got = append(got, name)
	}
	sort.Strings(got)
	want := []string{"bus-glue", "kick-duck", "limiter", "ott-drums", "ott-master", "parallel", "pump", "soft-clip", "sp-1200"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("std/dynamics exports %v, want %v", got, want)
	}
}

// dynNumber reads "-24dB", "4ms", "88.3Hz", "18kHz", "-1dBTP" or "0.3" in the
// unit the table writes it: dB, ms, Hz (kHz scaled), or none.
func dynNumber(t *testing.T, text string) float64 {
	t.Helper()
	scale := 1.0
	s := text
	switch {
	case strings.HasSuffix(s, "dBTP"):
		s = strings.TrimSuffix(s, "dBTP")
	case strings.HasSuffix(s, "dB"):
		s = strings.TrimSuffix(s, "dB")
	case strings.HasSuffix(s, "ms"):
		s = strings.TrimSuffix(s, "ms")
	case strings.HasSuffix(s, "kHz"):
		s, scale = strings.TrimSuffix(s, "kHz"), 1000
	case strings.HasSuffix(s, "Hz"):
		s = strings.TrimSuffix(s, "Hz")
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		t.Fatalf("value %q is not a number: %v", text, err)
	}
	return v * scale
}

func TestStdDynamicsNumbers(t *testing.T) {
	score := dynLibraryScore(t)
	type decl struct {
		kind   string
		params []notation.Param
	}
	found := map[string]decl{}
	for _, p := range score.Presets {
		found[p.Name] = decl{p.Target, p.Params}
	}
	for _, e := range score.Effects {
		found[e.Name] = decl{e.Kind, e.Params}
	}
	if len(found) != len(dynTable) {
		t.Fatalf("library declares %d names, table has %d", len(found), len(dynTable))
	}
	for name, settings := range dynTable {
		d, ok := found[name]
		if !ok {
			t.Errorf("%s: not declared", name)
			continue
		}
		kind := d.kind
		if kind != dynKinds[name] {
			// A preset's target is its instrument; the parsed form may
			// carry it as a parameter instead.
			for _, p := range d.params {
				if p.Name == "instrument" {
					kind = p.Value
				}
			}
		}
		if kind != dynKinds[name] {
			t.Errorf("%s: declared on %q, want %q", name, kind, dynKinds[name])
		}
		got := map[string]string{}
		for _, p := range d.params {
			if p.Name != "instrument" {
				got[p.Name] = p.Value
			}
		}
		if len(got) != len(settings) {
			t.Errorf("%s: %d settings %v, table has %d", name, len(got), got, len(settings))
		}
		for key, want := range settings {
			value, ok := got[key]
			if !ok {
				t.Errorf("%s: %s missing", name, key)
				continue
			}
			if _, err := strconv.ParseFloat(strings.TrimRight(want.value, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"), 64); want.source != "" && err == nil {
				// A sourced number is compared as a number, in its unit.
				if g, w := dynNumber(t, value), dynNumber(t, want.value); g != w {
					t.Errorf("%s: sourced %s [%s] is %v, table says %v", name, key, want.source, g, w)
				}
			}
			if value != want.value {
				t.Errorf("%s: %s is %q, table says %q", name, key, value, want.value)
			}
		}
	}
}

// TestStdDynamicsPump measures the sourced pump (ratio 12, threshold -45 dB,
// attack 3 ms, release 16 ms, EDM-sc) as a preset the score keys with the
// kick: the bass is ducked hard in the 60 ms after the kick, and the portable
// browser profile refuses the -45 dB threshold with a sentence that names the
// range.
func TestStdDynamicsPump(t *testing.T) {
	fixture := func(withBass, ducked bool) string {
		insert, declare := " {}", ""
		if ducked {
			insert, declare = " { insert = duck }", "fx duck dynamics.pump { sidechain = kick }\n"
		}
		scene := "kick = four bass = line"
		if !withBass {
			scene = "kick = four"
		}
		return dynPrelude +
			declare +
			"track kick drums {}\n" +
			"track bass acid" + insert + "\n" +
			"pattern four drums { bd: X... .... .... .... }\n" +
			"pattern line {\n  gate = 100%\n  1 - - - - - - - - - - - - - - -\n}\n" +
			"scene main { " + scene + " }\nsong { main*3 }\n"
	}
	stem := func(ducked bool) []float64 {
		full, kick := dynRender(t, fixture(true, ducked), 6), dynRender(t, fixture(false, ducked), 6)
		bass := make([]float64, len(full))
		for i := range full {
			bass[i] = full[i] - kick[i]
		}
		return bass
	}
	ducked, plain := stem(true), stem(false)
	hit, win := 2*dynRate, dynRate*60/1000 // bar 2 starts at 2 s
	reduction := dynDB(dynRMS(ducked[hit:hit+win])) - dynDB(dynRMS(plain[hit:hit+win]))
	t.Logf("pump: the bass is %.1f dB against the same bass without the insert, in the 60 ms after the kick", reduction)
	if reduction > -12 || reduction < -30 {
		t.Errorf("pump ducks the bass %.1f dB in the 60 ms after the kick, want between -30 and -12 dB", reduction)
	}
	// 1.5 s after the kick the pump has let go of the bass: it is the same
	// bass to within 3 dB (makeup = 0dB, so the insert adds no level).
	late := hit + dynRate*3/2
	if got := dynDB(dynRMS(ducked[late:late+dynRate/5])) - dynDB(dynRMS(plain[late:late+dynRate/5])); math.Abs(got) > 3 {
		t.Errorf("1.5 s after the kick the bass is %.1f dB from the unducked bass, want within 3 dB", got)
	}

	t.Setenv("CICADA_LIBRARY", t.TempDir())
	root := t.TempDir()
	libraryWrite(t, root, "cicada.mod", "project std-dynamics\ncicada 2\nentry \"main.cicada\"\n")
	libraryWrite(t, root, "main.cicada", fixture(true, true))
	pinLibraryFixture(t, root)
	score, ds, err := LoadScore(filepath.Join(root, "main.cicada"), nil)
	if err != nil || score == nil || hasErrors(ds) {
		t.Fatalf("LoadScore: err=%v ds=%+v", err, ds)
	}
	p, ds := FromScore(score)
	if p == nil || hasErrors(ds) {
		t.Fatalf("FromScore: %+v", ds)
	}
	// On bus music, whose compressor's live row stops at -40 dB, the pump is
	// refused with the value, the limit and the way out.
	libraryWrite(t, root, "main.cicada", strings.Replace(fixture(true, true), "track bass acid { insert = duck }", "track bass acid {}\nbus music { insert = duck }", 1))
	pinLibraryFixture(t, root)
	const musicWant = "CICADA-PARAM: effect duck: threshold is -45 dB; the music bus's compressor takes -40 dB to 0 dB; put the compressor on a track or a group bus for -60 dB"
	musicScore, ds, err := LoadScore(filepath.Join(root, "main.cicada"), nil)
	if err != nil || musicScore == nil || hasErrors(ds) {
		t.Fatalf("LoadScore of the bus music variant: err=%v ds=%+v", err, ds)
	}
	mp, ds := FromScore(musicScore)
	got := ""
	for _, d := range ds {
		if d.Severity == "error" {
			got = d.Code + ": " + d.Message
		}
	}
	if mp != nil && got == "" {
		if err := ValidateProject(mp); err != nil {
			got = err.Error()
		}
	}
	if got != musicWant && !strings.HasSuffix(got, musicWant[len("CICADA-PARAM: "):]) {
		t.Errorf("pump on bus music: %q, want %q", got, musicWant)
	}
	const want = "effect duck sets threshold -45 dB; portable images take -40 dB to 0 dB"
	for _, e := range p.Effects {
		if e.ID == "duck" {
			if got := PortableCompRefusals(p, e); len(got) != 1 || got[0] != want {
				t.Errorf("browser profile refusals = %q, want [%q]", got, want)
			}
			return
		}
	}
	t.Fatal("no effect duck in the project")
}

// dynRender renders blocks of 128 frames of a score that imports std/dynamics
// and returns the left channel. It refuses non-finite samples.
func dynRender(t *testing.T, source string, seconds float64) []float64 {
	t.Helper()
	t.Setenv("CICADA_LIBRARY", t.TempDir())
	root := t.TempDir()
	libraryWrite(t, root, "cicada.mod", "project std-dynamics\ncicada 2\nentry \"main.cicada\"\n")
	libraryWrite(t, root, "main.cicada", source)
	pinLibraryFixture(t, root)
	score, ds, err := LoadScore(filepath.Join(root, "main.cicada"), nil)
	if err != nil || score == nil || hasErrors(ds) {
		t.Fatalf("LoadScore: err=%v ds=%+v\nsource:\n%s", err, ds, source)
	}
	p, ds := FromScore(score)
	if p == nil || hasErrors(ds) {
		t.Fatalf("FromScore: ds=%+v\nsource:\n%s", ds, source)
	}
	cfg, err := CompileEngine(p, dynRate, 128)
	if err != nil {
		t.Fatalf("CompileEngine: %v", err)
	}
	eng, err := engine.New(cfg)
	if err != nil || !eng.Push(cmd.Command{Op: cmd.OpPlay, Track: 255}) {
		t.Fatalf("engine.New/Play: %v", err)
	}
	var bufL, bufR [128]float32
	blocks := int(seconds * dynRate / 128)
	out := make([]float64, 0, blocks*128)
	for block := 0; block < blocks; block++ {
		eng.Render(bufL[:], bufR[:])
		for i := range bufL {
			l, r := float64(bufL[i]), float64(bufR[i])
			if math.IsNaN(l) || math.IsInf(l, 0) || math.IsNaN(r) || math.IsInf(r, 0) {
				t.Fatalf("non-finite sample at block=%d frame=%d: (%v, %v)", block, i, l, r)
			}
			out = append(out, l)
		}
	}
	return out
}

func dynRMS(x []float64) float64 {
	sum := 0.0
	for _, v := range x {
		sum += v * v
	}
	return math.Sqrt(sum / float64(len(x)))
}

func dynDB(v float64) float64 { return 20 * math.Log10(math.Max(v, 1e-12)) }

const dynPrelude = "cicada 2\nimport \"std/dynamics\"\ntempo 120\nkey a minor\n"

// dynDuckFixture is a kick on the first beat of each 2 s bar (120 BPM) and a
// held bass note. withBass false leaves the bass track out of the scene, so a
// render of it is the kick alone. keyed false drops the sidechain line, which
// leaves the compressor listening to the bass itself.
func dynDuckFixture(withBass, keyed bool) string {
	sidechain := "{ sidechain = kick }"
	if !keyed {
		sidechain = "{}"
	}
	scene := "kick = four bass = line"
	if !withBass {
		scene = "kick = four"
	}
	return dynPrelude +
		"fx duck dynamics.kick-duck " + sidechain + "\n" +
		"track kick drums {}\n" +
		"track bass acid { insert = duck }\n" +
		"pattern four drums { bd: X... .... .... .... }\n" +
		"pattern line {\n  gate = 100%\n  1 - - - - - - - - - - - - - - -\n}\n" +
		"scene main { " + scene + " }\nsong { main*3 }\n"
}

// dynDuckDepth returns, in dB, the bass RMS in the 60 ms after the kick at
// the start of bar 2 minus its RMS in the 60 ms that begin 200 ms later. The
// bass alone is the render with the bass minus the render without it: the mix
// is a sum and the fixtures hold no other effect.
func dynDuckDepth(t *testing.T, keyed bool) (depth, after, later float64) {
	t.Helper()
	full := dynRender(t, dynDuckFixture(true, keyed), 6)
	kick := dynRender(t, dynDuckFixture(false, keyed), 6)
	if len(full) != len(kick) {
		t.Fatalf("lengths differ: %d and %d", len(full), len(kick))
	}
	bass := make([]float64, len(full))
	for i := range full {
		bass[i] = full[i] - kick[i]
	}
	hit := 2 * dynRate // bar 2 starts at 2 s
	win := dynRate * 60 / 1000
	later0 := hit + dynRate*200/1000
	after = dynDB(dynRMS(bass[hit : hit+win]))
	later = dynDB(dynRMS(bass[later0 : later0+win]))
	return after - later, after, later
}

func TestStdDynamicsRender(t *testing.T) {
	fixtures := map[string]string{
		"parallel":   dynPrelude + "track drm drums { insert = dynamics.parallel }\npattern beat drums { bd: X...x...X...x... sd: ....X.......X... ch: x.x.x.x.x.x.x.x. }\nscene main { drm = beat }\nsong { main*2 }\n",
		"bus-glue":   dynPrelude + "track drm drums {}\npattern beat drums { bd: X...x...X...x... sd: ....X.......X... }\nscene main { drm = beat }\nsong { main*2 }\nmaster { insert = dynamics.bus-glue }\n",
		"ott-drums":  dynPrelude + "track drm drums { insert = dynamics.ott-drums }\npattern beat drums { bd: X...x...X...x... sd: ....X.......X... ch: x.x.x.x.x.x.x.x. }\nscene main { drm = beat }\nsong { main*2 }\n",
		"ott-master": dynPrelude + "track drm drums {}\npattern beat drums { bd: X...x...X...x... sd: ....X.......X... }\nscene main { drm = beat }\nsong { main*2 }\nmaster { insert = dynamics.ott-master }\n",
		"soft-clip":  dynPrelude + "track drm drums {}\npattern beat drums { bd: X...x...X...x... sd: ....X.......X... }\nscene main { drm = beat }\nsong { main*2 }\nmaster { insert = dynamics.soft-clip }\n",
		"sp-1200":    dynPrelude + "track drm drums { insert = dynamics.sp-1200 }\npattern beat drums { bd: X...x...X...x... sd: ....X.......X... ch: x.x.x.x.x.x.x.x. }\nscene main { drm = beat }\nsong { main*2 }\n",
		"limiter":    dynPrelude + "track drm drums {}\npattern beat drums { bd: X...x...X...x... sd: ....X.......X... }\nscene main { drm = beat }\nsong { main*2 }\nmaster { insert = dynamics.limiter }\n",
		"chain":      dynPrelude + "track drm drums {}\npattern beat drums { bd: X...x...X...x... sd: ....X.......X... }\nscene main { drm = beat }\nsong { main*2 }\nmaster { insert = dynamics.bus-glue -> dynamics.soft-clip -> dynamics.limiter }\n",
	}
	names := make([]string, 0, len(fixtures))
	for name := range fixtures {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		x := dynRender(t, fixtures[name], 3)
		peak := 0.0
		for _, v := range x {
			peak = math.Max(peak, math.Abs(v))
		}
		t.Logf("%s: peak %.1f dBFS, RMS %.1f dBFS", name, dynDB(peak), dynDB(dynRMS(x)))
		if peak == 0 {
			t.Errorf("%s: silent", name)
		}
	}

	// kick-duck: keyed, the bass must drop at least 3 dB right after the
	// kick; with the sidechain line removed it must not (under 1 dB).
	depth, after, later := dynDuckDepth(t, true)
	t.Logf("kick-duck keyed: bass %.1f dBFS in the 60 ms after the kick, %.1f dBFS 200 ms later: %.2f dB of ducking", after, later, -depth)
	if -depth < 3 {
		t.Errorf("kick-duck ducks the bass %.2f dB, want at least 3 dB", -depth)
	}
	depth, after, later = dynDuckDepth(t, false)
	t.Logf("kick-duck without sidechain: bass %.1f dBFS, then %.1f dBFS: %.2f dB", after, later, -depth)
	if math.Abs(depth) >= 1 {
		t.Errorf("without the sidechain line the bass still moves %.2f dB; the 3 dB check cannot tell", -depth)
	}
}
