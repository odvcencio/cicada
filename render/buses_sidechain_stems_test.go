package render

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
)

func TestGroupBusesStemsAndVerifyStems(t *testing.T) {
	src := `cicada 2
tempo 120

fx room reverb { size = 0.6 mix = 0.2 }
fx warm drive { gain = 6dB }

bus drums {
  level = -2dB
  out = master
  send room = 0.2
}

bus synths {
  level = -1dB
  pan = 0.25
  out = music
  insert = warm
}

track kick acid {
  out = drums
}

track pad acid {
  out = synths
}

pattern p acid steps=4 { 1 . 5 . }
scene main { kick = p pad = p }
song { main }
`
	score, ds := notation.Parse([]byte(src))
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("parse error: %+v", d)
		}
	}
	dir := filepath.Join(t.TempDir(), "stems")
	if _, err := Stems(score, Options{SampleRate: 48_000, Bits: 32}, dir); err != nil {
		t.Fatalf("Stems failed: %v", err)
	}
	for _, name := range []string{"bus-drums.wav", "bus-synths.wav", "music.wav", "sfx.wav", "master.wav"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("missing stem %s: %v", name, err)
		}
	}
	verified, err := VerifyStems(score, dir, VerifyStemsOptions{ResidualMaxDB: -80})
	if err != nil {
		t.Fatalf("VerifyStems failed: %v", err)
	}
	if verified.ResidualPeakDB > -80 {
		t.Fatalf("unexpected residual %g dB", verified.ResidualPeakDB)
	}
}

func TestGroupBusLevelAndPanAutomationAndVerifyStems(t *testing.T) {
	src := `cicada 2
tempo 120

bus drums {
  level = 0dB
  pan = -1
  out = music
}

track kick acid {
  out = drums
}

pattern p acid steps=4 { 1 . 5 . }
scene main { kick = p }
song { main }

automate drums.level { @1.1.1 -24dB @1.1.3 0dB linear }
automate drums.pan { @1.1.1 -1 @1.1.3 1 linear }
`
	score, ds := notation.Parse([]byte(src))
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("parse error: %+v", d)
		}
	}
	dir := filepath.Join(t.TempDir(), "stems")
	if _, err := Stems(score, Options{SampleRate: 48_000, Bits: 32}, dir); err != nil {
		t.Fatalf("Stems with group bus automation failed: %v", err)
	}
	verified, err := VerifyStems(score, dir, VerifyStemsOptions{ResidualMaxDB: -80})
	if err != nil {
		t.Fatalf("VerifyStems failed: %v", err)
	}
	if verified.ResidualPeakDB > -80 {
		t.Fatalf("unexpected residual %g dB", verified.ResidualPeakDB)
	}

	// Built-in music/sfx bus automation remains rejected.
	for _, badBus := range []string{"music.level", "music.pan", "sfx.level", "sfx.pan"} {
		badSrc := "cicada 2\ntrack a acid {}\npattern p { c2 . }\nscene m { a = p }\nsong { m }\nautomate " + badBus + " { @1.1.1 0 }\n"
		badScore, badDS := notation.Parse([]byte(badSrc))
		hasErr := false
		for _, d := range badDS {
			if d.Severity == "error" {
				hasErr = true
			}
		}
		if !hasErr && badScore != nil {
			// Also check project validation catches built-in bus automation.
			// (Render rejects invalid scores too.)
			if _, renderErr := Stems(badScore, Options{SampleRate: 48_000}, filepath.Join(t.TempDir(), "bad")); renderErr == nil {
				t.Fatalf("expected built-in bus automation %s to be rejected", badBus)
			}
		}
	}
}

func TestNestedGroupBusesStemsAndVerifyStems(t *testing.T) {
	src := `cicada 2
tempo 120

fx warm drive { gain = 6dB }

bus drum_bus {
  level = -2dB
  out = master
  insert = warm
}

bus kick_bus {
  level = -1dB
  out = drum_bus
}

bus hat_bus {
  level = -3dB
  out = music
}

bus snare_bus {
  level = -1dB
  out = hat_bus
}

track kick acid {
  out = kick_bus
}

track snare acid {
  out = snare_bus
}

pattern p acid steps=4 { 1 . 5 . }
scene main { kick = p snare = p }
song { main }
`
	score, ds := notation.Parse([]byte(src))
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("parse error: %+v", d)
		}
	}
	dir := filepath.Join(t.TempDir(), "stems")
	if _, err := Stems(score, Options{SampleRate: 48_000, Bits: 32}, dir); err != nil {
		t.Fatalf("Stems failed: %v", err)
	}
	verified, err := VerifyStems(score, dir, VerifyStemsOptions{ResidualMaxDB: -80})
	if err != nil {
		t.Fatalf("VerifyStems failed: %v", err)
	}
	if verified.ResidualPeakDB > -80 {
		t.Fatalf("unexpected residual %g dB", verified.ResidualPeakDB)
	}
}

// A bus with no inserts that other sources send to has input that is not the
// tracks routed to it, so verify-stems cannot check it by the tracks' sum.
func TestVerifyStemsAcceptsASendIntoABusWithoutInserts(t *testing.T) {
	src := `cicada 2
tempo 120
bus par { level = -6dB }
bus sub { send par = -3dB }
track bass acid { send par = -12dB }
track beat drums { send par = -9dB out = sub }
pattern riff { 1 . . . | 5 . . . }
pattern beat-a drums { bd: X...x... sd: ....X... }
scene main { bass = riff beat = beat-a }
song { main }
`
	score, ds := notation.Parse([]byte(src))
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("parse error: %+v", d)
		}
	}
	dir := filepath.Join(t.TempDir(), "stems")
	if _, err := Stems(score, Options{SampleRate: 48_000, Bits: 32}, dir); err != nil {
		t.Fatalf("Stems failed: %v", err)
	}
	manifest, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil || !strings.Contains(string(manifest), `"has_sends": true`) && !strings.Contains(string(manifest), `"has_sends":true`) {
		t.Fatalf("manifest lacks has_sends (%v):\n%s", err, manifest)
	}
	if _, err := VerifyStems(score, dir, VerifyStemsOptions{ResidualMaxDB: -80}); err != nil {
		t.Fatalf("VerifyStems failed: %v", err)
	}
}
