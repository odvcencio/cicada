package project

import (
	"bytes"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
)

func stripProject(t *testing.T, track string) *Project {
	t.Helper()
	src := "cicada 2\ntempo 120\ntrack t drums { " + track + " }\npattern p drums steps=1 { bd: x }\nscene s { t = p }\nsong { s }\n"
	score, ds := notation.Parse([]byte(src))
	p, more := FromScore(score)
	if p == nil {
		t.Fatal(ds, more)
	}
	return p
}

func TestChannelStripCompilesToTheMixer(t *testing.T) {
	p := stripProject(t, "trim = -4dB polarity = invert stereo = dual pan_left = -0.4 pan_right = 0.9")
	m := p.Tracks[0].Mixer
	trim, invert, stereo, left, right := m.StripSettings()
	if trim != -4 || !invert || stereo != 2 || left != -0.4 || right != 0.9 {
		t.Fatalf("strip = %v %v %v %v %v", trim, invert, stereo, left, right)
	}
	if _, ok := p.Tracks[0].Params["trim"]; ok {
		t.Fatal("trim leaked into the voice parameters")
	}
	// Dual with no pans written takes the ends.
	m = stripProject(t, "stereo = dual").Tracks[0].Mixer
	if _, _, _, left, right = m.StripSettings(); left != -1 || right != 1 {
		t.Fatalf("dual defaults = %v %v", left, right)
	}
	// A track with no strip settings has none.
	if stripProject(t, "level = -3dB").Tracks[0].Mixer.HasStrip() {
		t.Fatal("a plain track has a channel strip")
	}
}

func TestChannelStripReachesTheEngineConfig(t *testing.T) {
	p := stripProject(t, "trim = -4dB polarity = invert stereo = mono")
	cfg, err := CompileEngine(p, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Track[0].HasStrip() {
		t.Fatal("the engine config has no channel strip")
	}
	plain, err := CompileEngine(stripProject(t, "level = -3dB"), 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	if plain.Track[0].HasStrip() {
		t.Fatal("a plain track compiled to a channel strip")
	}
}

// The strip survives the JSON form and the score source, and a project with no
// strip writes the same JSON as before the fields existed.
func TestChannelStripRoundTrips(t *testing.T) {
	p := stripProject(t, "trim = -4dB polarity = invert stereo = dual pan_left = -0.4 pan_right = 0.9")
	data, err := CanonicalJSON(p)
	if err != nil {
		t.Fatal(err)
	}
	compact := strings.Join(strings.Fields(string(data)), "")
	for _, want := range []string{`"trim"`, `"polarity":"invert"`, `"stereo":"dual"`, `"pan_left":-0.4`, `"pan_right":0.9`} {
		if !strings.Contains(compact, want) {
			t.Fatalf("project JSON lacks %s:\n%s", want, data)
		}
	}
	back, err := DecodeJSON(data)
	if err != nil {
		t.Fatal(err)
	}
	trim, invert, stereo, left, right := back.Tracks[0].Mixer.StripSettings()
	if trim != -4 || !invert || stereo != 2 || left != -0.4 || right != 0.9 {
		t.Fatalf("after JSON: %v %v %v %v %v", trim, invert, stereo, left, right)
	}
	source, err := ToSource(back)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"trim = -4dB", "polarity = invert", "stereo = dual", "pan_left = -0.4", "pan_right = 0.9"} {
		if !bytes.Contains(source, []byte(want)) {
			t.Fatalf("score source lacks %q:\n%s", want, source)
		}
	}
	plain, err := CanonicalJSON(stripProject(t, "level = -3dB"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"trim", "polarity", "stereo", "pan_left", "pan_right"} {
		if bytes.Contains(plain, []byte(`"`+name+`"`)) {
			t.Fatalf("a track with no strip writes %s:\n%s", name, plain)
		}
	}
}

func TestChannelStripJSONRefusals(t *testing.T) {
	for name, mixer := range map[string]Mixer{
		"trim range":       {Trim: &Value{Unit: "db", Number: floatPointer(30)}},
		"polarity":         {Polarity: "flip"},
		"stereo":           {Stereo: "wide"},
		"pan without dual": {PanLeft: floatPointer(0.5)},
		"dual with pan":    {Stereo: "dual", Pan: 0.5},
		"pan range":        {Stereo: "dual", PanLeft: floatPointer(2)},
	} {
		m := defaultMixer()
		m.Trim, m.Polarity, m.Stereo, m.PanLeft, m.Pan = mixer.Trim, mixer.Polarity, mixer.Stereo, mixer.PanLeft, mixer.Pan
		if err := validateMixer(m); err == nil {
			t.Errorf("%s: validateMixer accepted it", name)
		}
	}
}

// An instrument parameter named like a strip setting stays the instrument's.
func TestInstrumentParameterKeepsAStripName(t *testing.T) {
	for _, name := range []string{"trim", "polarity", "stereo", "pan_left", "pan_right"} {
		src := "cicada 2\ntempo 120\ninstrument bell {\n  param " + name + ": unit = 1\n  voice mono {\n    out = sine(pitch) * env(gate, 600ms) * velocity * 0.3 * " + name + "\n  }\n}\ntrack chime bell { level = -6dB " + name + " = 0.25 }\npattern p { 1 . 5 . }\nscene main { chime = p }\nsong { main }\n"
		score, ds := notation.Parse([]byte(src))
		p, more := FromScore(score)
		if p == nil {
			t.Fatalf("%s: %v %v", name, ds, more)
		}
		for _, d := range append(ds, more...) {
			if d.Severity == "error" {
				t.Fatalf("%s: %s", name, d.Message)
			}
		}
		track := p.Tracks[0]
		if track.Mixer.HasStrip() {
			t.Errorf("%s: the declared parameter became a channel strip setting", name)
		}
		if value, ok := track.Params[name]; !ok || value.Number == nil || *value.Number != 0.25 {
			t.Errorf("%s: instrument parameter = %v", name, track.Params[name])
		}
		cfg, err := CompileEngine(p, 48000, 128)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if cfg.Track[0].HasStrip() {
			t.Errorf("%s: the engine config has a channel strip", name)
		}
	}
}

func projectFromSource(t *testing.T, src string) *Project {
	t.Helper()
	score, ds := notation.Parse([]byte(src))
	p, more := FromScore(score)
	if p == nil {
		t.Fatal(ds, more)
	}
	return p
}

// A project in JSON with a strip field on a bus or the master is refused, as
// the source form refuses it.
func TestChannelStripJSONRefusedOnBusAndMaster(t *testing.T) {
	const tail = "track t drums {}\npattern p drums steps=1 { bd: x }\nscene s { t = p }\nsong { s }\n"
	trim := -3.0
	bus := projectFromSource(t, "cicada 2\ntempo 120\nbus room { level = -3dB }\n"+tail)
	for i := range bus.Buses {
		if bus.Buses[i].ID == "room" {
			bus.Buses[i].Mixer.Trim = &Value{Unit: "db", Number: &trim}
		}
	}
	if err := ValidateProject(bus); err == nil || !strings.Contains(err.Error(), "trim is a track setting") {
		t.Fatalf("bus with trim: %v", err)
	}
	master := projectFromSource(t, "cicada 2\ntempo 120\nmaster { level = -1dB }\n"+tail)
	master.Master.Mixer.Stereo = "mono"
	if err := ValidateProject(master); err == nil || !strings.Contains(err.Error(), "stereo is a track setting") {
		t.Fatalf("master with stereo: %v", err)
	}
}

func TestDualTrackRefusesAPanMoveInProject(t *testing.T) {
	src := "cicada 2\ntempo 120\ntrack t drums {}\npattern p drums steps=1 { bd: x }\nscene s { t = p }\nsong { s }\nautomate t.pan {\n  @1.1.1 -0.5\n  @2.1.1 0.5\n}\n"
	p := projectFromSource(t, src)
	p.Tracks[0].Mixer.Stereo = "dual"
	if err := ValidateProject(p); err == nil || !strings.Contains(err.Error(), "track t") || !strings.Contains(err.Error(), "stereo = dual") {
		t.Fatalf("automation on a dual pan: %v", err)
	}
}

// A score whose instrument declares a strip name does not become project/2
// because of it: it keeps the format and the mixer fields it had before the
// channel strip existed.
func TestDeclaredStripNameKeepsTheProjectFormat(t *testing.T) {
	declared := "cicada 2\ntempo 120\ninstrument bell {\n  param stereo: unit = 1\n  voice mono {\n    out = sine(pitch) * env(gate, 600ms) * velocity * 0.3 * stereo\n  }\n}\ntrack chime bell { level = -6dB stereo = 0.25 }\npattern p { 1 . 5 . }\nscene main { chime = p }\nsong { main }\n"
	plain := strings.Replace(declared, " stereo = 0.25", "", 1)
	declaredScore, _ := notation.Parse([]byte(declared))
	plainScore, _ := notation.Parse([]byte(plain))
	if sourceUsesNamedMixer(declaredScore) != sourceUsesNamedMixer(plainScore) {
		t.Fatal("a declared stereo parameter changes whether the score uses the named mixer")
	}
	got, err := CanonicalJSON(projectFromSource(t, declared))
	if err != nil {
		t.Fatal(err)
	}
	want, err := CanonicalJSON(projectFromSource(t, plain))
	if err != nil {
		t.Fatal(err)
	}
	// Same format and mixer text; only the instrument parameter differs.
	for _, key := range []string{`"format"`, `"mixer"`} {
		if firstLineWith(string(got), key) != firstLineWith(string(want), key) {
			t.Fatalf("%s differs:\n%s\n%s", key, firstLineWith(string(got), key), firstLineWith(string(want), key))
		}
	}
	if strings.Contains(string(got), `"polarity"`) || strings.Contains(string(got), `"stereo": "`) {
		t.Fatalf("a strip field was written:\n%s", got)
	}
}

func firstLineWith(text, key string) string {
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, key) {
			return line
		}
	}
	return ""
}
