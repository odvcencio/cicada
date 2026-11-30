package project

import (
	"math"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/voice/keyboard"
)

const (
	oldStdFXPin      = "06ec933ba9fe6f58b3f5f4c9ff2caae1b82449ee94a3347b893ce3f4ab883b22"
	oldStdPresetsPin = "ab12d7a5ac56f9164e4df9548a79b48bd0561c849d73bf26c2568ffdbd98dce6"
)

var stdProFixtureSources = map[string][]string{
	"fx": {
		`cicada 2
import "std/fx"
track bass acid { insert = fx.warm-drive -> fx.sub-clean -> fx.drum-punch }
track pad piano { insert = fx.wide-chorus }
pattern riff { c3 . e3 . g3 . c4 . }
scene main { bass = riff pad = riff }
song { main }
master { insert = fx.master-air -> fx.master-glue }
`,
		`cicada 2
import "std/fx"
track lead acid { send fx.slap-delay = 0.3 }
pattern riff { c3 . e3 . g3 . c4 . }
scene main { lead = riff }
song { main }
bus music { insert = fx.pump-sidechain }
`,
	},
	"presets": {
		`cicada 2
import "std/presets"
track drums presets.kit-ukg {}
track bells presets.glass-bell {}
track bass presets.m1-organ-bass {}
pattern beat drums { bd: X...x...X...x... sd: ....X.......X... ch: x.x.x.x.x.x.x.x. }
pattern chords notes { c4 . e4 . g4 . c5 . }
pattern riff notes { g2 . g2 . bb2 . c3 . }
scene main { drums = beat bells = chords bass = riff }
song { main }
`,
	},
}

func renderStdTestScore(t *testing.T, source string) (*Project, engine.Config, float64) {
	t.Helper()
	t.Setenv("CICADA_LIBRARY", t.TempDir())
	root := t.TempDir()
	libraryWrite(t, root, "cicada.mod", "project std-pro\ncicada 2\nentry \"main.cicada\"\n")
	libraryWrite(t, root, "main.cicada", source)
	pinLibraryFixture(t, root)
	score, ds, err := LoadScore(filepath.Join(root, "main.cicada"), nil)
	if err != nil || score == nil || hasErrors(ds) {
		t.Fatalf("LoadScore: err=%v ds=%+v\nsource:\n%s", err, ds, source)
	}
	p, ds := FromScore(score)
	if p == nil || hasErrors(ds) {
		t.Fatalf("FromScore: ds=%+v", ds)
	}
	cfg, err := CompileEngine(p, 48000, 128)
	if err != nil {
		t.Fatalf("CompileEngine: %v", err)
	}
	eng, err := engine.New(cfg)
	if err != nil || !eng.Push(cmd.Command{Op: cmd.OpPlay, Track: 255}) {
		t.Fatalf("engine.New/Play: %v", err)
	}
	var bufL, bufR [128]float32
	energy := 0.0
	for block := 0; block < 96; block++ {
		eng.Render(bufL[:], bufR[:])
		for i := range bufL {
			l, r := float64(bufL[i]), float64(bufR[i])
			if math.IsNaN(l) || math.IsInf(l, 0) || math.IsNaN(r) || math.IsInf(r, 0) {
				t.Fatalf("non-finite sample at block=%d frame=%d: (%v, %v)", block, i, l, r)
			}
			energy += l*l + r*r
		}
	}
	if energy == 0 {
		t.Fatal("rendered stereo audio is silent")
	}
	return p, cfg, energy
}

func TestStdProFXPresetsParseValidateAndRender(t *testing.T) {
	cases := []struct {
		name   string
		source string
	}{
		{
			name: "track-insert-chain",
			source: `cicada 2
import "std/fx"
track bass acid { insert = fx.warm-drive -> fx.sub-clean -> fx.drum-punch }
track pad piano { insert = fx.wide-chorus }
pattern riff { c3 . e3 . g3 . c4 . }
scene main { bass = riff pad = riff }
song { main }
`,
		},
		{
			name: "master-insert-chain",
			source: `cicada 2
import "std/fx"
track lead acid { insert = fx.warm-drive }
pattern riff { c3 . e3 . g3 . c4 . }
scene main { lead = riff }
song { main }
master { insert = fx.master-air -> fx.master-glue }
`,
		},
		{
			name: "pump-sidechain-and-slap-delay",
			source: `cicada 2
import "std/fx"
track lead acid { send fx.slap-delay = 0.3 }
pattern riff { c3 . e3 . g3 . c4 . }
scene main { lead = riff }
song { main }
bus music { insert = fx.pump-sidechain }
`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, energy := renderStdTestScore(t, tc.source)
			if energy <= 0 {
				t.Fatalf("%s produced zero energy", tc.name)
			}
		})
	}
}

func TestStdProPresetsParseValidateAndRender(t *testing.T) {
	t.Run("kit-ukg", func(t *testing.T) {
		p, _, _ := renderStdTestScore(t, `cicada 2
import "std/presets"
track drums presets.kit-ukg {}
pattern beat drums { bd: X...x...X...x... sd: ....X.......X... ch: x.x.x.x.x.x.x.x. }
scene main { drums = beat }
song { main }
`)
		if p.Tracks[0].Kind != "drums" {
			t.Fatalf("kit-ukg lowered kind = %q, want drums", p.Tracks[0].Kind)
		}
	})

	t.Run("glass-bell-harmonic", func(t *testing.T) {
		p, cfg, _ := renderStdTestScore(t, `cicada 2
import "std/presets"
track bells presets.glass-bell {}
pattern melody notes { c4 . e4 . g4 . c5 . }
scene main { bells = melody }
song { main }
`)
		if cfg.Track[0].Kind != engine.VoiceKeys || cfg.Track[0].Keys.Patch != keyboard.ID("bell_keys") {
			t.Fatalf("glass-bell native patch = %+v", cfg.Track[0])
		}
		if !p.NeedsKeysEngine() {
			t.Fatal("glass-bell should report NeedsKeysEngine() == true")
		}
		for _, want := range []struct {
			key string
			val float64
		}{
			{"op2_ratio", 2},
			{"op3_pan", 0},
			{"op4_ratio", 4},
			{"op5_ratio", 3},
			{"op5_output", 0},
		} {
			got := p.Tracks[0].Params[want.key]
			if got.Number == nil || *got.Number != want.val {
				t.Fatalf("glass-bell param %s = %+v, want %v", want.key, got, want.val)
			}
		}
	})

	t.Run("m1-organ-bass", func(t *testing.T) {
		p, cfg, _ := renderStdTestScore(t, `cicada 2
import "std/presets"
track bass presets.m1-organ-bass {}
pattern riff notes { g2 . g2 . bb2 . c3 . }
scene main { bass = riff }
song { main }
`)
		if cfg.Track[0].Kind != engine.VoiceKeys || cfg.Track[0].Keys.Patch != keyboard.ID("organ_jazz") {
			t.Fatalf("m1-organ-bass native patch = %+v", cfg.Track[0])
		}
		if !p.NeedsKeysEngine() {
			t.Fatal("m1-organ-bass should report NeedsKeysEngine() == true")
		}
		for _, want := range []struct {
			key string
			val float64
		}{
			{"octave", 2},
			{"drawbar1", 8},
			{"drawbar2", 0},
			{"drawbar3", 8},
			{"drawbar4", 6},
			{"drawbar6", 0},
			{"rotary_mix", 0.10},
		} {
			got := p.Tracks[0].Params[want.key]
			if got.Number == nil || *got.Number != want.val {
				t.Fatalf("m1-organ-bass param %s = %+v, want %v", want.key, got, want.val)
			}
		}
		if got := p.Tracks[0].Params["percussion"].Text; got != "second" {
			t.Fatalf("m1-organ-bass percussion = %q, want second", got)
		}
		if got := p.Tracks[0].Params["percussion_fast"].Text; got != "fast" {
			t.Fatalf("m1-organ-bass percussion_fast = %q, want fast", got)
		}
	})
}

func TestOldStdFXAndPresetsPinsStillLoadAndRejectEdits(t *testing.T) {
	cases := []struct {
		name, imp, body, oldPin, needle, replacement string
	}{
		{
			name:        "std/fx",
			imp:         "std/fx",
			body:        "track bass acid { insert = fx.drive send fx.delay = 0.2 send fx.reverb = 0.2 }\npattern p { c3 . }\nscene main { bass = p }\nsong { main }\nbus music { insert = fx.comp }\n",
			oldPin:      oldStdFXPin,
			needle:      "gain = 9dB",
			replacement: "gain = 10dB",
		},
		{
			name:        "std/presets",
			imp:         "std/presets",
			body:        "track bass presets.acid-squelch {}\npattern p { c3 . }\nscene main { bass = p }\nsong { main }\n",
			oldPin:      oldStdPresetsPin,
			needle:      "cutoff = 620Hz",
			replacement: "cutoff = 700Hz",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CICADA_LIBRARY", t.TempDir())
			root := t.TempDir()
			libraryWrite(t, root, "cicada.mod", "project old-pin\ncicada 2\nentry \"main.cicada\"\n")
			libraryWrite(t, root, "main.cicada", "cicada 2\nimport \""+tc.imp+"\"\n"+tc.body)
			libraryWrite(t, root, "cicada.sum", "# cicada.sum: generated by cicada lib update\n"+tc.imp+" std sha256:"+tc.oldPin+"\n")
			score, ds, err := LoadScore(filepath.Join(root, "main.cicada"), nil)
			if err != nil || score == nil || len(ds) != 0 {
				t.Fatalf("old pin %s failed: err=%v ds=%+v", tc.name, err, ds)
			}
			lib, err := InspectLibrary(t.TempDir(), tc.imp)
			if err != nil {
				t.Fatal(err)
			}
			file := lib.Files[0]
			changed := strings.Replace(string(file.Source), tc.needle, tc.replacement, 1)
			if changed == string(file.Source) {
				t.Fatalf("test overlay did not modify %s", tc.name)
			}
			codes := pinCodes(t, tc.imp, "acid", tc.imp+" std sha256:"+tc.oldPin, map[string][]byte{file.Path: []byte(changed)})
			if !hasCode(codes, "CICADA-LIB-HASH") {
				t.Fatalf("changed %s loaded under old pin: %v", tc.name, codes)
			}
		})
	}
}
