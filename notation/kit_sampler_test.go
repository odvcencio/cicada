package notation

import (
	"bytes"
	"strings"
	"testing"
)

const samplerKitSource = `cicada 2
tempo 120
sampler shells { pack = "packs/shells/manifest.json" sha256 = "0000000000000000000000000000000000000000000000000000000000000000" root = c4 voices = 10 }
kit snare_kit {
  sd = shells.d2
  rs = shells.c#2
  cp = shells.eb2
  bd = builtin.bd
}
track snare snare_kit { level = -6dB sd_level = -3dB rs_pan = -0.5 }
pattern drop drums steps = 8 humanize = 6 { rs: .... x8... sd: .... ..x2. }
scene main { snare = drop }
song { main }
`

func TestKitBindsSamplerPitchesWithSharpsAndFlats(t *testing.T) {
	score, diagnostics := Parse([]byte(samplerKitSource))
	if score == nil || len(score.Kits) != 1 {
		t.Fatalf("kit not parsed: %+v", diagnostics)
	}
	want := map[string]string{"sd": "shells.d2", "rs": "shells.c#2", "cp": "shells.eb2", "bd": "builtin.bd"}
	for _, binding := range score.Kits[0].Bindings {
		if want[binding.Lane] != binding.Target {
			t.Errorf("lane %s binds %q, want %q", binding.Lane, binding.Target, want[binding.Lane])
		}
	}
	for _, d := range diagnostics {
		if d.Severity == "error" {
			t.Errorf("unexpected diagnostic: %+v", d)
		}
	}
}

func TestSamplerKitFormatsStably(t *testing.T) {
	document, err := ParseDocument([]byte(samplerKitSource))
	if err != nil {
		t.Fatal(err)
	}
	formatted, err := Format(document)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(formatted), "shells.c#2") {
		t.Fatalf("formatter changed the sharp pitch:\n%s", formatted)
	}
	again, err := ParseDocument(formatted)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Format(again)
	if err != nil || !bytes.Equal(formatted, second) {
		t.Fatalf("formatting is not stable: %v", err)
	}
}

func TestSamplerKitRejectsBadBindings(t *testing.T) {
	for _, test := range []struct{ name, old, new, code, text string }{
		{"unknown sampler", "sd = shells.d2", "sd = drumz.d2", "CICADA-REFERENCE", "no sampler named drumz"},
		{"unknown sampler with sharp", "rs = shells.c#2", "rs = drumz.c#2", "CICADA-REFERENCE", "no sampler named drumz"},
		{"bad pitch", "sd = shells.d2", "sd = shells.h2", "CICADA-PARAM", "not a note name"},
		{"pitch out of range", "sd = shells.d2", "sd = shells.g#9", "CICADA-PARAM", "not a note name"},
		{"unsupported lane control", "sd_level = -3dB", "sd_tune = 1.1", "CICADA-PARAM", "unknown parameter sd_tune"},
		{"humanize too large", "humanize = 6", "humanize = 99", "CICADA-PARAM", "humanize must be"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, diagnostics := Parse([]byte(strings.Replace(samplerKitSource, test.old, test.new, 1)))
			for _, d := range diagnostics {
				if d.Code == test.code && strings.Contains(d.Message, test.text) {
					return
				}
			}
			t.Fatalf("want %s containing %q, got %+v", test.code, test.text, diagnostics)
		})
	}
}

func TestSamplerKitRefusesAnAssetSampler(t *testing.T) {
	source := strings.Replace(samplerKitSource, `pack = "packs/shells/manifest.json" sha256 = "0000000000000000000000000000000000000000000000000000000000000000"`, `asset = wave`, 1)
	source = strings.Replace(source, "sampler shells", `asset wave "wave.wav" { sha256 = "0000000000000000000000000000000000000000000000000000000000000000" format = wav frames = 100 rate = 48000Hz channels = 1 }`+"\nsampler shells", 1)
	_, diagnostics := Parse([]byte(source))
	for _, d := range diagnostics {
		if d.Code == "CICADA-UNSUPPORTED" && strings.Contains(d.Message, "sample packs") {
			return
		}
	}
	t.Fatalf("want an unsupported diagnostic, got %+v", diagnostics)
}

// Only a sharp needs the sampler pitch token, so qualified names that start
// like a flat pitch (bb808, eb2kick) still parse as names, as they did before.
func TestKitTargetsThatStartLikeAFlatPitchStillParse(t *testing.T) {
	source := []byte("cicada 2\ntempo 120\nkit k {\n  sd = tone.bb808\n  rs = tone.ab1_snare\n  cp = tone.eb2kick\n}\n")
	score, diagnostics := Parse(source)
	for _, d := range diagnostics {
		if d.Code == "CICADA-SYNTAX" {
			t.Fatalf("syntax error: %+v", d)
		}
	}
	if score == nil || len(score.Kits) != 1 {
		t.Fatalf("kit not parsed: %+v", diagnostics)
	}
	want := map[string]string{"sd": "tone.bb808", "rs": "tone.ab1_snare", "cp": "tone.eb2kick"}
	for _, binding := range score.Kits[0].Bindings {
		if want[binding.Lane] != binding.Target {
			t.Errorf("lane %s binds %q, want %q", binding.Lane, binding.Target, want[binding.Lane])
		}
	}
}

// Unqualified sharp and flat pitches bind a declared pack sampler. This
// needs the rebuilt grammar, where the sampler part of a sharp pitch is a
// full name rather than a bare identifier.
func TestKitBindsUnqualifiedSharpAndFlatSamplerPitches(t *testing.T) {
	source := strings.Replace(samplerKitSource, "shells.d2", "shells.c#3", 1)
	source = strings.Replace(source, "shells.c#2", "shells.f#4", 1)
	source = strings.Replace(source, "shells.eb2", "shells.bb2", 1)
	score, diagnostics := Parse([]byte(source))
	if score == nil || len(score.Kits) != 1 {
		t.Fatalf("kit not parsed: %+v", diagnostics)
	}
	want := map[string]string{"sd": "shells.c#3", "rs": "shells.f#4", "cp": "shells.bb2", "bd": "builtin.bd"}
	for _, binding := range score.Kits[0].Bindings {
		if want[binding.Lane] != binding.Target {
			t.Errorf("lane %s binds %q, want %q", binding.Lane, binding.Target, want[binding.Lane])
		}
	}
	for _, d := range diagnostics {
		if d.Severity == "error" {
			t.Errorf("unexpected diagnostic: %+v", d)
		}
	}
}

// A library-qualified sampler name keeps its sharp or flat pitch: the
// sampler part of a sharp pitch may itself contain dots, as in
// tone.shells.c#3. Like the flat-start names above, these targets are
// asserted by text so an undeclared sampler adds no syntax error.
func TestKitBindsLibraryQualifiedSharpAndFlatSamplerPitches(t *testing.T) {
	source := []byte("cicada 2\ntempo 120\nkit k {\n  sd = shells.c#3\n  rs = shells.f#4\n  cp = tone.shells.bb2\n  bd = tone.shells.c#3\n}\n")
	score, diagnostics := Parse(source)
	for _, d := range diagnostics {
		if d.Code == "CICADA-SYNTAX" {
			t.Fatalf("syntax error: %+v", d)
		}
	}
	if score == nil || len(score.Kits) != 1 {
		t.Fatalf("kit not parsed: %+v", diagnostics)
	}
	want := map[string]string{"sd": "shells.c#3", "rs": "shells.f#4", "cp": "tone.shells.bb2", "bd": "tone.shells.c#3"}
	for _, binding := range score.Kits[0].Bindings {
		if want[binding.Lane] != binding.Target {
			t.Errorf("lane %s binds %q, want %q", binding.Lane, binding.Target, want[binding.Lane])
		}
	}
}

// A single-asset sampler may carry release alone; attack, decay and
// sustain still need a pack, and release keeps its 1ms..10s range.
func TestSingleAssetSamplerAllowsReleaseOnly(t *testing.T) {
	base := strings.Replace(audioTestScore, "voices = 8 }", "voices = 8 release = 180ms }", 1)
	score, diagnostics := ParseEdition([]byte(base), 2)
	if parseHasErrors(diagnostics) {
		t.Fatalf("single-asset release refused: %+v", diagnostics)
	}
	if score == nil || len(score.Samplers) != 1 {
		t.Fatalf("sampler not parsed: %+v", diagnostics)
	}
	s := score.Samplers[0]
	if s.ReleaseMS == nil || *s.ReleaseMS != 180 || s.AttackMS != nil || s.DecayMS != nil || s.Sustain != nil {
		t.Fatalf("sampler envelope: %+v", s)
	}
	for _, bad := range []string{"release = 0ms", "release = 11s", "attack = 1ms", "decay = 1ms", "sustain = 0.5"} {
		src := strings.Replace(base, "release = 180ms", bad, 1)
		_, diagnostics := ParseEdition([]byte(src), 2)
		found := false
		for _, d := range diagnostics {
			found = found || d.Code == "CICADA-SAMPLER-PARAM"
		}
		if !found {
			t.Errorf("%s admitted on a single-asset sampler: %+v", bad, diagnostics)
		}
	}
}
