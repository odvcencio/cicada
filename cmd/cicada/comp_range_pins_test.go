package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Rule G1 of the radio-ready program: widening the compressor's range (a
// threshold down to -60 dB, a ratio up to 100, an attack down to 0.01 ms) and
// adding its key filter must not move any score that was written before. Each
// score below renders to the bytes it rendered to before the change: the
// SHA-256 values were taken from `cicada render` built from the tree before
// the first edit of this item.
//
//   - comp-ride: an automate lane on glue.threshold (the lane's controls come
//     from project.automationStepRange, which keeps the old range);
//   - compressor-bus: a keyed compressor on the music bus;
//   - macro: a live macro mapped to glue.threshold, glue.ratio and glue.attack
//     (a macro carries its own limits, so a wider row does not move it);
//   - scene: a scene that sets glue.threshold, glue.ratio and glue.attack.
const compPinMacro = `cicada 2
title "Macro on a compressor control"
tempo 120
key a minor
seed 31
fx glue comp { threshold = -20dB ratio = 4 attack = 10ms release = 120ms makeup = auto }
track bass fm_bass { insert = glue }
track kick drums {}
pattern line { 1 . 1 5 1 . 1 3 }
pattern four drums { bd: X... X... X... X... }
scene main { bass = line kick = four }
song { main*2 }
live {
  macro squeeze -> glue.threshold -40dB..-6dB smooth 100ms
  macro grip -> glue.ratio 1..20 smooth 100ms
  macro snap -> glue.attack 0.1ms..40ms curve exp smooth 100ms
}
`

const compPinScene = `cicada 2
title "Scene setting on a compressor control"
tempo 120
key a minor
seed 32
fx glue comp { threshold = -12dB ratio = 3 attack = 8ms release = 100ms makeup = auto }
track bass fm_bass { insert = glue }
track kick drums {}
pattern line { 1 . 1 5 1 . 1 3 }
pattern four drums { bd: X... X... X... X... }
scene main { bass = line kick = four }
scene hard { bass = line kick = four glue.threshold = -38dB glue.ratio = 16 glue.attack = 0.5ms }
song { main hard }
`

func TestCompRangeKeepsExistingRendersUnchanged(t *testing.T) {
	root := repositoryRoot()
	dir := t.TempDir()
	for name, source := range map[string]string{"macro.cicada": compPinMacro, "scene.cicada": compPinScene} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ name, score, want string }{
		{"comp-ride (lane on the threshold)", filepath.Join(root, "examples", "fx", "comp-ride.cicada"), "69238fdc0f5e40f76a1d381e8ea0bbbb8ddba079050fe878eaeafb8c58f8b7c0"},
		{"compressor-bus (keyed music bus)", filepath.Join(root, "examples", "fx", "compressor-bus.cicada"), "65289c20b740152681e83e96a7163daff8fa18d8540e9123b169c1c98d3c60cb"},
		{"macro on the threshold, ratio and attack", filepath.Join(dir, "macro.cicada"), "328da584465419c0eb697d338d3184efe92669d1a04602859b199259856e01b5"},
		{"scene setting on the threshold, ratio and attack", filepath.Join(dir, "scene.cicada"), "522ee31420a319f322cad07bab6498ad58e532d545b920f41e5cbb70fba515a6"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wav := filepath.Join(t.TempDir(), "out.wav")
			if output, status := runMain(t, filepath.Dir(tc.score), "render", tc.score, "-o", wav, "--json"); status != 0 {
				t.Fatalf("render exit %d:\n%s", status, output)
			}
			data, err := os.ReadFile(wav)
			if err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(data)
			if got := hex.EncodeToString(sum[:]); got != tc.want {
				t.Fatalf("render SHA-256 = %s, want %s: the render moved", got, tc.want)
			}
		})
	}
}

// Each refusal of the compressor's key filter and music-bus limits prints one
// diagnostic code, and `check --json` reports that code (not CICADA-PARAM with
// another code inside the text).
func TestCompRefusalsCarryTheirOwnCode(t *testing.T) {
	const tail = "track kick drums {}\ntrack bass acid { insert = duck }\n"
	const song = "pattern p { c3 . }\nscene main { bass = p }\nsong { main }\n"
	for _, tc := range []struct{ name, source, code, message string }{
		{"key on bus music", "cicada 2\nfx duck comp { sidechain = kick key_highpass = 200Hz }\ntrack kick drums {}\ntrack bass acid {}\nbus music { insert = duck }\n", "CICADA-UNSUPPORTED", "effect duck: key_highpass is for a compressor on a track or a group bus"},
		{"key without sidechain", "cicada 2\nfx duck comp { key_highpass = 200Hz }\n" + tail, "CICADA-PARAM", "effect duck: key_highpass needs a sidechain track"},
		{"high-pass above low-pass", "cicada 2\nfx duck comp { sidechain = kick key_highpass = 900Hz key_lowpass = 300Hz }\n" + tail, "CICADA-PARAM", "effect duck: compressor key_highpass must be below key_lowpass"},
		{"threshold on bus music", "cicada 2\nfx duck comp { threshold = -50dB }\ntrack kick drums {}\ntrack bass acid {}\nbus music { insert = duck }\n", "CICADA-PARAM", "effect duck: threshold is -50 dB; the music bus's compressor takes -40 dB to 0 dB; put the compressor on a track or a group bus for -60 dB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "main.cicada")
			if err := os.WriteFile(path, []byte(tc.source+song), 0o600); err != nil {
				t.Fatal(err)
			}
			output, status := runMain(t, filepath.Dir(path), "check", "--json", path)
			if status == 0 {
				t.Fatalf("check accepted the score:\n%s", output)
			}
			var doc struct {
				Scores []struct {
					Diagnostics []struct{ Code, Message string }
				}
			}
			if err := json.Unmarshal([]byte(output[:strings.LastIndex(output, "}")+1]), &doc); err != nil {
				t.Fatalf("check --json: %v\n%s", err, output)
			}
			for _, s := range doc.Scores {
				for _, d := range s.Diagnostics {
					if d.Code == tc.code && strings.Contains(d.Message, tc.message) && !strings.Contains(d.Message, "CICADA-") {
						return
					}
				}
			}
			t.Fatalf("no diagnostic with code %s and message %q in:\n%s", tc.code, tc.message, output)
		})
	}
}

// The music-bus limit refusal is placed on the setting that is out of range,
// names every such setting, and under the browser profile gives no false way
// out: a portable image refuses a track compressor outside the same limits.
func TestMusicBusLimitRefusalIsLocatedAndProfileAware(t *testing.T) {
	const source = "cicada 2\nfx duck comp {\n  threshold = -50dB\n  ratio = 50\n}\ntrack kick drums {}\ntrack bass acid {}\nbus music { insert = duck }\npattern p { c3 . }\nscene main { bass = p }\nsong { main }\n"
	path := filepath.Join(t.TempDir(), "main.cicada")
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	messageFor := func(profile string) (line, column int, message string) {
		output, status := runMain(t, filepath.Dir(path), "check", "--json", "--profile", profile, path)
		if status == 0 {
			t.Fatalf("%s: check accepted the score", profile)
		}
		var doc struct {
			Scores []struct {
				Diagnostics []struct {
					Code, Message string
					Start         struct{ Line, Column int }
				}
			}
		}
		if err := json.Unmarshal([]byte(output[:strings.LastIndex(output, "}")+1]), &doc); err != nil {
			t.Fatalf("%s: %v\n%s", profile, err, output)
		}
		for _, s := range doc.Scores {
			for _, d := range s.Diagnostics {
				if d.Code == "CICADA-PARAM" && strings.Contains(d.Message, "music bus's compressor") {
					return d.Start.Line, d.Start.Column, d.Message
				}
			}
		}
		t.Fatalf("%s: no music-bus refusal in:\n%s", profile, output)
		return
	}
	line, column, message := messageFor("desktop")
	const want = "effect duck: threshold is -50 dB and ratio is 50; the music bus's compressor takes -40 dB to 0 dB and 1 to 20; put the compressor on a track or a group bus for -60 dB and a ratio up to 100"
	if message != want {
		t.Errorf("desktop message %q, want %q", message, want)
	}
	if (line != 3 && line != 4) || column < 3 {
		t.Errorf("the refusal is at %d:%d, want a setting's line (3 or 4), not line 1", line, column)
	}
	_, _, message = messageFor("browser")
	if strings.Contains(message, "put the compressor") || !strings.Contains(message, "portable images take these limits on every compressor (-40 dB to 0 dB, 1 to 20, 0.1 ms to 100 ms)") {
		t.Errorf("browser message %q gives a way out that a portable image refuses", message)
	}
}
