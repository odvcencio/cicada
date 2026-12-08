package project

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/fx/pro"
	"m31labs.dev/cicada/notation"
)

// compKeyBuild parses, lowers and validates a score and returns the first
// error, with its text, or nil.
func compKeyBuild(t *testing.T, body string) (*Project, error) {
	t.Helper()
	if !strings.Contains(body, "song {") {
		if !strings.Contains(body, "track kick") {
			body += "track kick drums {}\n"
		}
		body += "pattern p drums steps=1 { bd: x }\nscene s { kick = p }\nsong { s }\n"
	}
	score, ds := notation.Parse([]byte("cicada 2\ntempo 120\n" + body))
	for _, d := range ds {
		if d.Severity == "error" {
			return nil, &compKeyError{d.Code + ": " + d.Message}
		}
	}
	p, ds := FromScore(score)
	for _, d := range ds {
		if d.Severity == "error" {
			return nil, &compKeyError{d.Code + ": " + d.Message}
		}
	}
	if p == nil {
		t.Fatal("no project")
	}
	return p, ValidateProject(p)
}

type compKeyError struct{ text string }

func (e *compKeyError) Error() string { return e.text }

func TestCompKeyParams(t *testing.T) {
	// The values: off, hertz, and the ranges.
	key, err := CompKeyFromValues(map[string]Value{"key_highpass": num(200, "hz"), "key_lowpass": {Unit: "enum", Text: "off"}})
	if err != nil || key == nil || key.HighpassHz != 200 || key.LowpassHz != 0 {
		t.Fatalf("key_highpass 200Hz: %+v %v", key, err)
	}
	if key, err = CompKeyFromValues(map[string]Value{"key_lowpass": num(800, "hz")}); err != nil || key == nil || key.LowpassHz != 800 {
		t.Fatalf("key_lowpass 800Hz: %+v %v", key, err)
	}
	// With neither setting, or both off, there is no key filter: the detector
	// is the one that existed before.
	for _, values := range []map[string]Value{nil, {}, {"key_highpass": {Unit: "enum", Text: "off"}}, {"threshold": num(-30, "db")}} {
		if key, err := CompKeyFromValues(values); err != nil || key != nil {
			t.Errorf("%v gives %+v, %v; want no key filter", values, key, err)
		}
	}
	for name, values := range map[string]map[string]Value{
		"key_highpass must be off or 20 to 2000 Hz":  {"key_highpass": num(19, "hz")},
		"key_highpass must be off or 20 to 2000 Hz ": {"key_highpass": num(2001, "hz")},
		"key_lowpass must be off or 200 to 20000 Hz": {"key_lowpass": num(199, "hz")},
		"key_highpass requires off or hertz":         {"key_highpass": num(200, "db")},
		"key_lowpass requires off or hertz":          {"key_lowpass": {Unit: "enum", Text: "on"}},
		"key_highpass must be below key_lowpass":     {"key_highpass": num(900, "hz"), "key_lowpass": num(900, "hz")},
	} {
		_, err := CompKeyFromValues(values)
		if err == nil || !strings.Contains(err.Error(), strings.TrimSpace(name)) {
			t.Errorf("%v: error %v, want %q", values, err, name)
		}
	}
	// CompSpecFromValues takes the names (one setting at a time, as the
	// parser checks them) and leaves them out of fx.CompParams.
	params, _, err := CompSpecFromValues(map[string]Value{"key_highpass": num(200, "hz")})
	if err != nil || params != fx.DefaultCompParams() {
		t.Fatalf("CompSpecFromValues with a key filter changed the compressor: %+v %v", params, err)
	}
	if _, _, err = CompSpecFromValues(map[string]Value{"key_highpass": num(10, "hz")}); err == nil {
		t.Error("CompSpecFromValues accepted a key_highpass of 10 Hz")
	}
}

func TestCompKeyOnATrackAndAGroupBus(t *testing.T) {
	track := `
fx duck comp { sidechain = kick key_highpass = 200Hz key_lowpass = 9kHz threshold = -45dB ratio = 12 attack = 3ms release = 16ms }
track kick drums {}
track bass acid { insert = duck }
pattern line { 1 . 1 5 }
scene main { bass = line }
song { main }
`
	p, err := compKeyBuild(t, track)
	if err != nil {
		t.Fatal(err)
	}
	cfg, sidechain, err := compileTrackEffectWithSidechain(p.Effects[0], 48_000)
	if err != nil || sidechain != "kick" {
		t.Fatalf("compile: sidechain %q, %v", sidechain, err)
	}
	if cfg.CompKey == nil || *cfg.CompKey != (pro.KeyFilterParams{HighpassHz: 200, LowpassHz: 9000}) {
		t.Fatalf("CompKey = %+v", cfg.CompKey)
	}
	if cfg.Comp.Threshold != -45 || cfg.Comp.Ratio != 12 || cfg.Comp.AttackMs != 3 || cfg.Comp.ReleaseMs != 16 {
		t.Fatalf("pump settings = %+v", *cfg.Comp)
	}
	// A compressor without a key filter has none.
	plain := strings.Replace(strings.Replace(track, "key_highpass = 200Hz ", "", 1), "key_lowpass = 9kHz ", "", 1)
	p, err = compKeyBuild(t, plain)
	if err != nil {
		t.Fatal(err)
	}
	if cfg, _, err = compileTrackEffectWithSidechain(p.Effects[0], 48_000); err != nil || cfg.CompKey != nil {
		t.Fatalf("a compressor with no key filter has CompKey %+v, %v", cfg.CompKey, err)
	}
	// A group bus takes the same.
	bus := `
fx duck comp { sidechain = kick key_highpass = 150Hz }
track kick drums {}
track bass acid { out = low }
bus low { out = master insert = duck }
pattern line { 1 . 1 5 }
scene main { bass = line }
song { main }
`
	if _, err = compKeyBuild(t, bus); err != nil {
		t.Fatalf("group bus: %v", err)
	}
}

func TestCompKeyRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, source, want string
	}{
		{"music bus", `
fx duck comp { sidechain = kick key_highpass = 200Hz }
track kick drums {}
bus music { insert = duck }
`, "CICADA-UNSUPPORTED: effect duck: key_highpass is for a compressor on a track or a group bus"},
		{"master", `
fx duck comp { key_lowpass = 5kHz }
track kick drums {}
master { insert = duck }
`, "CICADA-UNSUPPORTED: effect duck: key_lowpass is for a compressor on a track or a group bus"},
		{"declared but not inserted", `
fx duck comp { sidechain = kick key_highpass = 200Hz }
track kick drums {}
`, "CICADA-UNSUPPORTED: effect duck: key_highpass is for a compressor on a track or a group bus"},
		{"no sidechain", `
fx duck comp { key_highpass = 200Hz }
track bass acid { insert = duck }
`, "CICADA-PARAM: effect duck: key_highpass needs a sidechain track"},
		{"out of range", `
fx duck comp { sidechain = kick key_highpass = 5Hz }
track kick drums {}
track bass acid { insert = duck }
`, "compressor key_highpass must be off or 20 to 2000 Hz"},
	} {
		_, err := compKeyBuild(t, tc.source)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error %v, want %q", tc.name, err, tc.want)
		}
	}
}

// The ranges: a threshold of -45 dB, a ratio of 100 and an attack of 0.01 ms
// are written settings on a track or a group bus; the music bus's compressor,
// whose live rows stop at -40 dB, 20 and 0.1 ms, keeps those limits.
func TestCompWrittenRange(t *testing.T) {
	for _, settings := range []string{"threshold = -60dB", "threshold = -45dB ratio = 12 attack = 3ms", "ratio = 100", "attack = 0.01ms", "threshold = -40dB ratio = 20 attack = 0.1ms"} {
		src := "fx duck comp { sidechain = kick " + settings + " }\ntrack kick drums {}\ntrack bass acid { insert = duck }\n"
		if _, err := compKeyBuild(t, src); err != nil {
			t.Errorf("%s refused on a track: %v", settings, err)
		}
		src = "fx duck comp { sidechain = kick " + settings + " }\ntrack kick drums {}\ntrack bass acid {}\nbus low { out = master insert = duck }\ntrack pad acid { out = low }\n"
		if _, err := compKeyBuild(t, src); err != nil {
			t.Errorf("%s refused on a group bus: %v", settings, err)
		}
	}
	for _, settings := range []string{"threshold = -60.1dB", "ratio = 100.1", "attack = 0.009ms"} {
		src := "fx duck comp { " + settings + " }\ntrack bass acid { insert = duck }\n"
		if _, err := compKeyBuild(t, src); err == nil {
			t.Errorf("%s accepted", settings)
		}
	}
}

// The invariant that keeps the loop wrap from faulting: where a live row exists
// for a setting, a written value is inside that row's range. The music bus's
// compressor (live rows fx.comp.*) refuses the wider written range, with the
// value, the limit and the way out; so does the std/dynamics pump.
func TestMusicBusCompressorKeepsTheLiveRowLimits(t *testing.T) {
	for _, tc := range []struct{ settings, want string }{
		{"threshold = -50dB", "CICADA-PARAM: effect duck: threshold is -50 dB; the music bus's compressor takes -40 dB to 0 dB; put the compressor on a track or a group bus for -60 dB"},
		{"ratio = 50", "CICADA-PARAM: effect duck: ratio is 50; the music bus's compressor takes 1 to 20; put the compressor on a track or a group bus for a ratio up to 100"},
		{"attack = 0.05ms", "CICADA-PARAM: effect duck: attack is 0.05 ms; the music bus's compressor takes 0.1 ms to 100 ms; put the compressor on a track or a group bus for 0.01 ms"},
	} {
		for name, placement := range map[string]string{"bus music": "bus music { insert = duck }\n", "inserted nowhere": ""} {
			_, err := compKeyBuild(t, "fx duck comp { "+tc.settings+" }\ntrack kick drums {}\n"+placement)
			if err == nil || err.Error() != tc.want {
				t.Errorf("%s, %s: error %v, want %q", tc.settings, name, err, tc.want)
			}
		}
		// The same settings are fine on a track, and on the master (no live row).
		if _, err := compKeyBuild(t, "fx duck comp { "+tc.settings+" }\ntrack kick drums { insert = duck }\n"); err != nil {
			t.Errorf("%s on a track: %v", tc.settings, err)
		}
	}
	for _, settings := range []string{"threshold = -40dB ratio = 20 attack = 0.1ms", "threshold = -0dB ratio = 1 attack = 100ms"} {
		if _, err := compKeyBuild(t, "fx duck comp { "+settings+" }\ntrack kick drums {}\nbus music { insert = duck }\n"); err != nil {
			t.Errorf("%s at the live row's limits on bus music: %v", settings, err)
		}
	}
}

func TestPortableCompRefusals(t *testing.T) {
	src := `
fx duck comp { sidechain = kick threshold = -45dB ratio = 100 attack = 0.05ms key_highpass = 200Hz }
fx ok comp { sidechain = kick threshold = -40dB ratio = 20 attack = 0.1ms }
fx mastercomp comp { threshold = -50dB }
track kick drums {}
track bass acid { insert = duck }
track pad acid { insert = ok }
master { insert = mastercomp }
`
	p, err := compKeyBuild(t, src)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]Effect{}
	for _, e := range p.Effects {
		byID[e.ID] = e
	}
	got := PortableCompRefusals(p, byID["duck"])
	want := []string{
		"effect duck sets threshold -45 dB; portable images take -40 dB to 0 dB",
		"effect duck sets ratio 100; portable images take 1 to 20",
		"effect duck sets attack 0.05 ms; portable images take 0.1 ms to 100 ms",
		"effect duck filters its key, which portable images do not have",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("duck refusals:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if got := PortableCompRefusals(p, byID["ok"]); len(got) != 0 {
		t.Errorf("a compressor inside the old range is refused: %v", got)
	}
	if got := PortableCompRefusals(p, byID["mastercomp"]); len(got) != 0 {
		t.Errorf("a compressor only on the master chain is not part of the image: %v", got)
	}
}

// A written automation lane on a track compressor control compiles to the same
// controls as before the range widened: the step that earns a control still
// comes from the old range (project/automation.go automationStepRange).
func TestAutomationStepKeepsTheOldRangeOfTheCompressorRows(t *testing.T) {
	for _, tc := range []struct {
		id        string
		low, high float64
	}{
		{"track.comp.threshold", -40, 0}, {"track.comp.ratio", 1, 20}, {"track.comp.attack", 0.1, 100},
		{"track.comp.release", 10, 1000}, {"track.comp.gain", -24, 24},
	} {
		d, ok := paramdefs.Lookup(tc.id)
		if !ok {
			t.Fatalf("no row %s", tc.id)
		}
		low, high := automationStepRange(d)
		if tc.id == "track.comp.release" || tc.id == "track.comp.gain" {
			if low != d.Min || high != d.Max {
				t.Errorf("%s: step range moved to %g..%g", tc.id, low, high)
			}
			continue
		}
		if low != tc.low || high != tc.high {
			t.Errorf("%s: step range %g..%g, want the old %g..%g", tc.id, low, high, tc.low, tc.high)
		}
	}
}

// The key filter is not live: a name for it resolves to no control, so a lane,
// a scene setting or a macro that names it is refused, and the live rows keep
// resolving.
func TestCompKeyFilterIsNotALiveControl(t *testing.T) {
	p, err := compKeyBuild(t, `
fx duck comp { sidechain = kick key_highpass = 200Hz threshold = -45dB }
track kick drums {}
track bass acid { insert = duck }
`)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"duck.key_highpass", "duck.key_lowpass", "bass.comp_key_highpass"} {
		if resolved, err := ResolveParameterPath(p, path); err == nil {
			t.Errorf("%s resolves to %s; the key filter has no live control", path, resolved.Descriptor.ID)
		}
	}
	for path, id := range map[string]string{"duck.threshold": "track.comp.threshold", "bass.comp_ratio": "track.comp.ratio", "duck.attack": "track.comp.attack"} {
		resolved, err := ResolveParameterPath(p, path)
		if err != nil || resolved.Descriptor.ID != id {
			t.Errorf("%s: %v, %+v", path, err, resolved.Descriptor.ID)
		}
	}
	// The live rows reach the new range and no further.
	for _, tc := range []struct {
		id        string
		low, high float64
	}{{"track.comp.threshold", -60, 0}, {"track.comp.ratio", 1, 100}, {"track.comp.attack", 0.01, 100}} {
		d, _ := paramdefs.Lookup(tc.id)
		if d.Min != tc.low || d.Max != tc.high {
			t.Errorf("%s is %g..%g, want %g..%g", tc.id, d.Min, d.Max, tc.low, tc.high)
		}
	}
	// Bus music's live rows keep the range they had: the core table.
	for _, tc := range []struct {
		id        string
		low, high float64
	}{{"fx.comp.threshold", -40, 0}, {"fx.comp.ratio", 1, 20}, {"fx.comp.attack", 0.1, 100}} {
		d, _ := paramdefs.Lookup(tc.id)
		if d.Min != tc.low || d.Max != tc.high {
			t.Errorf("%s is %g..%g, want %g..%g", tc.id, d.Min, d.Max, tc.low, tc.high)
		}
	}
}

// A lane, a scene setting and an authored value at exactly the new minimum
// attack (0.01 ms, which is not a float32) compile, and a lane in the log
// domain that starts on a bound lands on it.
func TestAttackMinimumSurvivesFloat32(t *testing.T) {
	p, err := compKeyBuild(t, `
fx glue comp { threshold = -20dB attack = 0.01ms }
track bass acid { insert = glue }
pattern line { c3 . }
scene main { bass = line }
scene b { bass = line glue.attack = 0.01ms glue.threshold = -60dB glue.ratio = 100 }
automate glue.attack {
  @1.1.1 0.01ms
  @2.1.1 5ms
  @3.1.1 0.01ms
}
song { main b }
`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CompileAutomation(p); err != nil {
		t.Fatalf("lane at the minimum: %v", err)
	}
	min := 0.01
	if c, err := ParameterFloat32Value(min, 100, min); err != nil || float64(c) < min {
		t.Errorf("0.01 compiles to %v, %v", c, err)
	}
	if _, err := ParameterFloat32Value(min, 100, 0.0099); err == nil {
		t.Error("a value under the minimum compiled")
	}
}

// Writing the default, off, is writing nothing: it is accepted wherever a
// compressor is.
func TestKeyFilterOffIsAcceptedEverywhere(t *testing.T) {
	for name, src := range map[string]string{
		"no sidechain": "fx duck comp { key_highpass = off key_lowpass = off }\ntrack bass acid { insert = duck }\n",
		"bus music":    "fx duck comp { key_highpass = off }\ntrack kick drums {}\nbus music { insert = duck }\n",
		"master":       "fx duck comp { key_lowpass = off }\ntrack kick drums {}\nmaster { insert = duck }\n",
	} {
		if _, err := compKeyBuild(t, src); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A high-pass at or above the low-pass is refused at the effect.
	_, err := compKeyBuild(t, "fx duck comp { sidechain = kick key_highpass = 900Hz key_lowpass = 900Hz }\ntrack kick drums {}\ntrack bass acid { insert = duck }\n")
	if err == nil || err.Error() != "CICADA-PARAM: effect duck: compressor key_highpass must be below key_lowpass" {
		t.Errorf("key_highpass not below key_lowpass: %v", err)
	}
}
